package tunnel

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/binary"
	"net"
	"net/netip"
	"testing"
	"time"

	"linklan/internal/model"
	"linklan/internal/protocol"
)

func testLAN(network protocol.ID, ip string) virtualLAN {
	return newVirtualLAN(network, model.Network{ID: network.String(), IP: ip, Subnet: "10.32.0.0/24", Status: "approved"})
}

func testAnnouncement(src, dst string, port uint16) []byte {
	b := make([]byte, 32)
	b[0], b[6], b[8], b[9] = 0x45, 0x40, 1, 17
	binary.BigEndian.PutUint16(b[2:], uint16(len(b)))
	copy(b[12:], net.ParseIP(src).To4())
	copy(b[16:], net.ParseIP(dst).To4())
	binary.BigEndian.PutUint16(b[20:], 23000)
	binary.BigEndian.PutUint16(b[22:], port)
	binary.BigEndian.PutUint16(b[24:], uint16(len(b)-20))
	copy(b[28:], "game")
	return b
}

func TestDiscoveryUsesExistingPeerChannels(t *testing.T) {
	// Both routes terminate on a local socket. No Wintun, external servers
	// or real broadcast/multicast packets are required.
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	sender := protocol.ID{1}
	network := protocol.ID{11}
	e := &Engine{self: sender, network: network, ctx: t.Context(), lan: testLAN(network, "10.32.0.2"),
		conn: conn, relay: conn.LocalAddr().(*net.UDPAddr), key: make([]byte, 32), relayReady: true,
		peers: map[protocol.ID]*peer{}, channels: map[string]*peer{}}
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	receivers := map[protocol.ID]*protocol.Channel{}
	for i, ip := range []string{"10.32.0.3", "10.32.0.4"} {
		id := protocol.ID{byte(i + 2)}
		remote, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		tx, err := protocol.NewChannel(network, sender, id, key, remote.PublicKey().Bytes())
		if err != nil {
			t.Fatal(err)
		}
		receivers[id], err = protocol.NewChannel(network, id, sender, remote, key.PublicKey().Bytes())
		if err != nil {
			t.Fatal(err)
		}
		e.peers[id] = &peer{info: model.Peer{IP: ip, Status: "approved", Online: true}, ip: netip.MustParseAddr(ip), channel: tx}
	}
	// Presence flaps retain channels for replay protection, never for routing.
	e.channels["stale"] = e.peers[protocol.ID{2}]
	for _, tt := range []struct {
		dst  string
		port uint16
	}{
		{"255.255.255.255", 27015},
		{"10.32.0.255", 27015},
		{"224.0.2.60", 4445},
	} {
		packet := testAnnouncement("10.32.0.2", tt.dst, tt.port)
		before := e.relaySequence
		e.forwardIPv4(packet)
		if e.relaySequence != before+2 {
			t.Fatalf("%s: expected one copy per active peer", tt.dst)
		}
		seen := map[protocol.ID]bool{}
		for range 2 {
			var buf [1600]byte
			conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			n, err := conn.Read(buf[:])
			if err != nil {
				t.Fatal(err)
			}
			from, _, frame, ok := protocol.UnwrapRelay(buf[:n], e.key)
			h, err := protocol.Parse(frame)
			rx := receivers[h.Destination]
			if !ok || from != sender || err != nil || h.Kind != protocol.Data || rx == nil || seen[h.Destination] {
				t.Fatalf("unexpected or duplicate discovery recipient: %+v", h)
			}
			seen[h.Destination] = true
			_, payload, err := rx.Open(frame)
			lan := testLAN(network, e.peers[h.Destination].info.IP)
			source := &peer{ip: e.lan.local, channel: rx, info: model.Peer{Online: true, Status: "approved"}}
			if err != nil || !bytes.Equal(payload, packet) || !lan.accepts(source, payload) {
				t.Fatalf("recipient rejected valid %s datagram: %v", tt.dst, err)
			}
			if _, _, err := rx.Open(frame); err == nil {
				t.Fatal("duplicate processed twice")
			}
			// A receiving adapter echo must not produce another announcement.
			receiver := &Engine{ctx: t.Context(), lan: lan, peers: map[protocol.ID]*peer{sender: source}}
			receiver.forwardIPv4(payload)
			if receiver.lan.sent.used != 0 {
				t.Fatal("reflected packet sent again")
			}
		}
	}
	// Exhaustion of the discovery budget must not block ordinary unicast.
	e.lan.sent = packetLimit{start: time.Now(), used: discoveryPerPeer}
	before := e.relaySequence
	e.forwardIPv4(testAnnouncement("10.32.0.2", "255.255.255.255", 27015))
	if e.relaySequence != before {
		t.Fatal("broadcast rate limit ignored")
	}
	unicast := testAnnouncement("10.32.0.2", "10.32.0.3", 2345)
	unicast[9] = 1 // ICMP
	e.forwardIPv4(unicast)
	if e.relaySequence != before+1 {
		t.Fatal("unicast no longer routes to exactly one peer")
	}
}

func TestDiscoveryRejectsNonGameTraffic(t *testing.T) {
	lan := testLAN(protocol.ID{1}, "10.32.0.2")
	p := &peer{ip: netip.MustParseAddr("10.32.0.3"), channel: &protocol.Channel{}, info: model.Peer{Online: true, Status: "approved"}}
	for _, tc := range []struct {
		dst  string
		port uint16
	}{
		{"10.32.0.4", 27015}, {"10.32.1.255", 27015}, {"224.0.2.60", 4446},
		{"224.0.0.251", 5353}, {"239.255.255.250", 1900}, {"255.255.255.255", 137},
	} {
		if lan.accepts(p, testAnnouncement("10.32.0.3", tc.dst, tc.port)) {
			t.Errorf("accepted unexpected destination %s:%d", tc.dst, tc.port)
		}
	}
	for _, tc := range []struct {
		name string
		at   int
		b    byte
	}{
		{"spoofed source", 15, 4}, {"wrong IP version", 0, 0x65}, {"options", 0, 0x46},
		{"more fragments", 6, 0x20}, {"fragment offset", 7, 1}, {"reserved flag", 6, 0x80},
		{"zero TTL", 8, 0}, {"TCP", 9, 6}, {"ICMP", 9, 1}, {"bad UDP length", 25, 10},
		{"bad IP length", 3, 29}, {"system source port", 20, 0},
	} {
		packet := testAnnouncement("10.32.0.3", "10.32.0.255", 27015)
		packet[tc.at] = tc.b
		if lan.accepts(p, packet) {
			t.Error("accepted", tc.name)
		}
	}
	packet := testAnnouncement("10.32.0.3", "10.32.0.255", 27015)
	for size := 0; size < 28; size++ {
		binary.BigEndian.PutUint16(packet[2:], uint16(size))
		if lan.accepts(p, packet[:size]) {
			t.Errorf("accepted truncated packet of %d bytes", size)
		}
	}
	if lan.received.used != 0 {
		t.Fatal("bad packets consumed the discovery budget")
	}
}

func TestDiscoveryRequiresActiveMembership(t *testing.T) {
	network := protocol.ID{11}
	lan := testLAN(network, "10.32.0.2")
	p := peer{ip: netip.MustParseAddr("10.32.0.3"), channel: &protocol.Channel{}, info: model.Peer{Online: true, Status: "approved"}}
	packet := testAnnouncement("10.32.0.3", "255.255.255.255", 27015)
	for _, change := range []func(*peer){
		func(p *peer) { p.info.Status = "pending" },
		func(p *peer) { p.info.Status = "blocked" },
		func(p *peer) { p.info.Online = false },
		func(p *peer) { p.channel = nil },
		func(p *peer) { p.ip = lan.local },
		func(p *peer) { p.ip = netip.MustParseAddr("10.32.1.3") },
		func(p *peer) { p.ip = netip.MustParseAddr("10.32.0.255") },
		func(p *peer) { p.ip = netip.MustParseAddr("10.32.0.0") },
	} {
		other := p
		change(&other)
		if lan.member(&other) || lan.accepts(&other, testAnnouncement(other.ip.String(), "255.255.255.255", 27015)) {
			t.Errorf("accepted ineligible peer %+v", other.info)
		}
	}
	for _, change := range []func(*model.Network){
		func(n *model.Network) { n.Status = "pending" },
		func(n *model.Network) { n.Blocked = true },
		func(n *model.Network) { n.ID = "other" },
		func(n *model.Network) { n.Subnet = "10.32.1.0/24" },
		func(n *model.Network) { n.Subnet = "10.32.0.0/16" },
		func(n *model.Network) { n.Subnet = "invalid" },
	} {
		n := model.Network{ID: network.String(), IP: "10.32.0.2", Subnet: "10.32.0.0/24", Status: "approved"}
		change(&n)
		other := newVirtualLAN(network, n)
		if other.accepts(&p, packet) {
			t.Errorf("accepted discovery in invalid network %+v", n)
		}
	}
}

func TestDiscoveryLimits(t *testing.T) {
	now := time.Now()
	var copies packetLimit
	if !copies.take(now, 250, discoveryPerLAN) || copies.take(now, 7, discoveryPerLAN) ||
		!copies.take(now, 6, discoveryPerLAN) || copies.take(now.Add(999*time.Millisecond), 1, discoveryPerLAN) ||
		!copies.take(now.Add(time.Second), 250, discoveryPerLAN) {
		t.Fatal("incorrect copy budget or window reset")
	}
	lan := testLAN(protocol.ID{1}, "10.32.0.2")
	p := &peer{ip: netip.MustParseAddr("10.32.0.3"), channel: &protocol.Channel{}, info: model.Peer{Online: true, Status: "approved"}}
	packet := testAnnouncement("10.32.0.3", "255.255.255.255", 27015)
	for range discoveryPerPeer {
		if !lan.accepts(p, packet) {
			t.Fatal("legitimate burst dropped too early")
		}
	}
	if lan.accepts(p, packet) || !lan.accepts(p, testAnnouncement("10.32.0.3", "10.32.0.2", 27015)) {
		t.Fatal("peer limit ignored or applied to unicast")
	}
	other := &peer{ip: netip.MustParseAddr("10.32.0.4"), channel: &protocol.Channel{}, info: model.Peer{Online: true, Status: "approved"}}
	if !lan.accepts(other, testAnnouncement("10.32.0.4", "10.32.0.255", 27015)) {
		t.Fatal("one peer exhausted another peer's budget")
	}
	lan.received = packetLimit{start: now, used: discoveryPerLAN}
	if lan.accepts(other, testAnnouncement("10.32.0.4", "10.32.0.255", 27015)) {
		t.Fatal("aggregate receive limit ignored")
	}
}
