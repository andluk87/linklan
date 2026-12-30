package tunnel

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"linklan/internal/model"
	"linklan/internal/protocol"
	"linklan/internal/stun"
)

type relayAdapter chan []byte

func (a relayAdapter) Read([]byte) (int, error) { return 0, io.EOF }
func (a relayAdapter) Write(b []byte) error {
	a <- bytes.Clone(b)
	return nil
}
func (a relayAdapter) Close() error { return nil }

func streamFixture(t *testing.T, handler http.Handler) *Engine {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	api, err := NewDeviceAPI(&Store{}, server.URL)
	if err != nil {
		t.Fatal(err)
	}
	api.access, api.expires = "test-token", time.Now().Add(time.Hour)
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	e := &Engine{
		api: api, ctx: ctx, cancel: cancel, self: protocol.ID{1}, network: protocol.ID{11},
		started: time.Now().Add(-time.Minute), conn: conn, relay: conn.LocalAddr().(*net.UDPAddr),
		stun: conn.LocalAddr().(*net.UDPAddr), wake: make(chan struct{}, 1),
		nonce: make([]byte, 16), key: make([]byte, 32), adapter: make(relayAdapter, 4),
	}
	e.lan = testLAN(e.network, "10.32.0.2")
	e.session.Generation = "test-generation"
	t.Cleanup(func() {
		cancel()
		conn.Close()
		e.wg.Wait()
	})
	return e
}

func streamAck(e *Engine) []byte {
	b := e.relayHello()
	copy(b, "LLO1")
	return append(b, protocol.MAC(e.key, b)...)
}

func readStreamFrame(t *testing.T, c *websocket.Conn, magic string) []byte {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(4 * time.Second))
	kind, b, err := c.ReadMessage()
	if err != nil || kind != websocket.BinaryMessage || !bytes.HasPrefix(b, []byte(magic)) {
		t.Fatalf("expected binary %s, got kind %d, %d bytes: %v", magic, kind, len(b), err)
	}
	return b
}

func readTestUDP(t *testing.T, c *net.UDPConn) []byte {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(4 * time.Second))
	b := make([]byte, 1600)
	n, err := c.Read(b)
	if err != nil {
		t.Fatal(err)
	}
	return b[:n]
}

func streamPeer(t *testing.T, e *Engine) (model.Peer, *protocol.Channel) {
	t.Helper()
	local, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	remote, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := protocol.ID{2}
	tx, err := protocol.NewChannel(e.network, e.self, id, local, remote.PublicKey().Bytes())
	if err != nil {
		t.Fatal(err)
	}
	rx, err := protocol.NewChannel(e.network, id, e.self, remote, local.PublicKey().Bytes())
	if err != nil {
		t.Fatal(err)
	}
	p := model.Peer{ID: id.String(), Online: true, Status: "approved", IP: "10.32.0.3"}
	e.peers = map[protocol.ID]*peer{id: {info: p, ip: netip.MustParseAddr(p.IP), channel: tx}}
	e.session.Peers = []model.Peer{p}
	return p, rx
}

func TestRelayStreamHandshakeDataAndShutdown(t *testing.T) {
	streams := make(chan *websocket.Conn, 2)
	e := streamFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/devices/"+(protocol.ID{1}).String()+"/relay" ||
			r.Header.Get("Authorization") != "Bearer test-token" || r.Header.Get("X-LinkLAN-Generation") != "test-generation" {
			t.Error("missing relay identity or session")
			http.Error(w, "forbidden", 403)
			return
		}
		var up websocket.Upgrader
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		streams <- ws
	}))
	p, rx := streamPeer(t, e)
	e.wg.Go(e.relayFallback)
	open := func() *websocket.Conn {
		t.Helper()
		select {
		case ws := <-streams:
			t.Cleanup(func() { ws.Close() })
			if !bytes.Equal(readStreamFrame(t, ws, "LLH1"), e.relayHello()) {
				t.Fatal("incorrect stream hello")
			}
			return ws
		case <-time.After(5 * time.Second):
			t.Fatal("relay did not connect")
			return nil
		}
	}
	ws := open()
	// Late UDP confirmations and unauthenticated stream replies cannot
	// switch the current transport into the ready state.
	e.handleFrame(streamAck(e), e.relay)
	bad := streamAck(e)
	bad[67] ^= 1
	ws.WriteMessage(websocket.BinaryMessage, bad)
	challenge := append(e.relayHello(), make([]byte, 32)...)
	copy(challenge, "LLC1")
	ws.WriteMessage(websocket.BinaryMessage, challenge)
	answer := readStreamFrame(t, ws, "LLA1")
	if len(answer) != 100 || !bytes.Equal(answer[4:68], challenge[4:]) || !protocol.CheckMAC(e.key, answer[:68], answer[68:]) {
		t.Fatal("incorrect stream registration")
	}
	if e.Status()[0].Route != "Подключение" {
		t.Fatal("unconfirmed stream was used")
	}
	ws.WriteMessage(websocket.BinaryMessage, streamAck(e))
	select {
	case <-e.wake:
	case <-time.After(4 * time.Second):
		t.Fatal("missing relay acknowledgement")
	}
	if e.Status()[0].Route != "Relay TCP" {
		t.Fatal("stream route not visible")
	}
	e.hello()
	if !stun.Is(readTestUDP(t, e.conn)) {
		t.Fatal("UDP registration continued while stream was active")
	}
	packet := testAnnouncement("10.32.0.2", p.IP, 27015)
	e.forwardIPv4(packet)
	_, _, frame, ok := protocol.UnwrapRelay(readStreamFrame(t, ws, "LLR1"), e.key)
	_, payload, err := rx.Open(frame)
	if !ok || err != nil || !bytes.Equal(payload, packet) {
		t.Fatal("outgoing stream packet differs from UDP wire format")
	}
	for _, src := range []string{"10.32.0.9", p.IP} {
		frame, err := rx.Seal(protocol.Data, testAnnouncement(src, "10.32.0.2", 27015))
		if err != nil {
			t.Fatal(err)
		}
		ws.WriteMessage(websocket.BinaryMessage, frame)
	}
	select {
	case b := <-e.adapter.(relayAdapter):
		if !bytes.Equal(b, testAnnouncement(p.IP, "10.32.0.2", 27015)) || e.Status()[0].Route != "Relay TCP" {
			t.Fatal("invalid source delivered or relay incorrectly became direct")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("stream did not deliver valid peer traffic")
	}
	direct, _ := rx.Seal(protocol.Data, testAnnouncement(p.IP, "10.32.0.2", 27015))
	e.handleFrame(direct, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1})
	if e.Status()[0].Route != "Relay TCP" {
		t.Fatal("incoming data replaced a confirmed stream without checking the return path")
	}
	// A broken stream first retries UDP, then reconnects if UDP is silent.
	ws.WriteMessage(websocket.TextMessage, []byte("not a datagram"))
	if !bytes.Equal(readTestUDP(t, e.conn), e.relayHello()) {
		t.Fatal("UDP registration was not resumed")
	}
	open()
	e.cancel()
	done := make(chan struct{})
	go func() { e.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("relay shutdown blocked on stream input")
	}
}

func TestRelayFallbackDeadlinesAndOldServer(t *testing.T) {
	e := streamFixture(t, http.NotFoundHandler())
	if e.udpDeadline().Sub(e.started) != 8*time.Second {
		t.Fatal("incorrect initial grace period")
	}
	e.wg.Go(e.relayFallback)
	done := make(chan struct{})
	go func() { e.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("old server caused repeated WebSocket attempts")
	}
	e.udpHello()
	if !bytes.Equal(readTestUDP(t, e.conn), e.relayHello()) {
		t.Fatal("old server cannot receive UDP hello")
	}
	e.handleFrame(streamAck(e), e.relay)
	if !e.relayReady || e.stream != nil || e.udpDeadline().Sub(e.lastUDPRelay) != 25*time.Second {
		t.Fatal("UDP was not usable after 404")
	}
}

func TestRelayStreamBackpressure(t *testing.T) {
	stream := &relayStream{data: make(chan []byte, 1), control: make(chan []byte, 1)}
	e := &Engine{stream: stream}
	stream.data <- []byte("LLR1")
	done := make(chan struct{})
	go func() {
		e.writeRelay([]byte("LLR1"))
		e.writeRelay([]byte("LLA1"))
		close(done)
	}()
	select {
	case <-done:
		if len(stream.control) != 1 || len(stream.data) != 1 {
			t.Fatal("data displaced a registration")
		}
	case <-time.After(time.Second):
		t.Fatal("a full queue blocked the engine")
	}
}

func TestDirectRouteNeedsFirstMatchingProbeAck(t *testing.T) {
	e := streamFixture(t, http.NotFoundHandler())
	info, rx := streamPeer(t, e)
	id, _ := protocol.ParseID(info.ID)
	p := e.peers[id]
	e.relayReady = true
	remote, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	addr := remote.LocalAddr().(*net.UDPAddr)
	receive := func(kind byte, payload []byte, from *net.UDPAddr) {
		t.Helper()
		b, err := rx.Seal(kind, payload)
		if err != nil {
			t.Fatal(err)
		}
		e.handleFrame(b, from)
	}
	incoming := testAnnouncement(info.IP, e.lan.local.String(), 27015)
	receive(protocol.Data, incoming, addr)
	if e.Status()[0].Route != "Relay" {
		t.Fatal("one-way traffic promoted unconfirmed endpoint")
	}
	e.probePeer(p)
	h, nonce, err := rx.Open(readTestUDP(t, remote))
	if err != nil || h.Kind != protocol.Probe {
		t.Fatal("candidate endpoint did not receive a probe")
	}
	_ = readTestUDP(t, e.conn) // parallel relay probe
	receive(protocol.ProbeAck, []byte("wrong nonce"), addr)
	receive(protocol.ProbeAck, nonce, e.relay)
	if p.directReady() {
		t.Fatal("an unrelated or relayed ack established P2P")
	}
	receive(protocol.ProbeAck, nonce, addr)
	later := &net.UDPAddr{IP: addr.IP, Port: 1}
	receive(protocol.ProbeAck, nonce, later)
	if e.Status()[0].Route != "P2P" || p.direct != addr {
		t.Fatal("slow acknowledgement displaced first direct response")
	}
	outgoing := testAnnouncement(e.lan.local.String(), info.IP, 27015)
	e.forwardIPv4(outgoing)
	if h, b, err := rx.Open(readTestUDP(t, remote)); err != nil || h.Kind != protocol.Data || !bytes.Equal(b, outgoing) {
		t.Fatal("confirmed P2P path not used")
	}
	p.lastDirect = time.Now().Add(-7 * time.Second)
	receive(protocol.Data, incoming, addr)
	if e.Status()[0].Route != "Relay" {
		t.Fatal("one-way traffic kept an expired route alive")
	}
	e.forwardIPv4(outgoing)
	_, _, frame, ok := protocol.UnwrapRelay(readTestUDP(t, e.conn), e.key)
	if _, b, err := rx.Open(frame); !ok || err != nil || !bytes.Equal(b, outgoing) {
		t.Fatal("expired direct path did not fall back to UDP relay")
	}

	// A synchronous UDP error should immediately preserve the current packet
	// on an established relay stream, without waiting for the six-second TTL.
	e.stream = &relayStream{data: make(chan []byte, 1)}
	p.lastDirect = time.Now()
	e.conn.Close()
	e.forwardIPv4(outgoing)
	if e.Status()[0].Route != "Relay TCP" || len(e.stream.data) != 1 {
		t.Fatal("failed direct write did not switch to stream")
	}
	_, _, frame, ok = protocol.UnwrapRelay(<-e.stream.data, e.key)
	if _, b, err := rx.Open(frame); !ok || err != nil || !bytes.Equal(b, outgoing) {
		t.Fatal("failed direct write lost the packet")
	}
}

func TestUDPRegistrationRetryAndWake(t *testing.T) {
	e := streamFixture(t, http.NotFoundHandler())
	e.started = time.Now().Add(-firstHelloRetry)
	e.wg.Go(e.relayFallback)
	if !bytes.Equal(readTestUDP(t, e.conn), e.relayHello()) {
		t.Fatal("missing retry during UDP grace period")
	}
	ack := streamAck(e)
	e.handleFrame(ack, e.relay)
	select {
	case <-e.wake:
	default:
		t.Fatal("new relay did not trigger a membership refresh")
	}
	e.mu.Lock()
	e.lastUDPRelay = time.Now().Add(-time.Second)
	e.mu.Unlock()
	e.handleFrame(ack, e.relay)
	e.mu.Lock()
	defer e.mu.Unlock()
	if time.Since(e.lastUDPRelay) >= time.Second || len(e.wake) != 0 {
		t.Fatal("routine renewal must refresh the deadline without another membership request")
	}
}

func TestStreamRegistrationRetriesBeforeDeadline(t *testing.T) {
	t.Parallel()
	connected := make(chan *websocket.Conn, 1)
	e := streamFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var up websocket.Upgrader
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		connected <- ws
	}))
	e.wg.Go(e.relayFallback)
	select {
	case ws := <-connected:
		defer ws.Close()
		readStreamFrame(t, ws, "LLH1")
		// Drop the first exchange. The same socket should retry once before
		// fallback closes it, rather than waiting for the normal 10s ticker.
		ws.SetReadDeadline(time.Now().Add(firstRelayAck))
		kind, b, err := ws.ReadMessage()
		if err != nil || kind != websocket.BinaryMessage || !bytes.Equal(b, e.relayHello()) {
			t.Fatalf("no handshake retry on existing connection: %v", err)
		}
		if err := ws.WriteMessage(websocket.BinaryMessage, streamAck(e)); err != nil {
			t.Fatal(err)
		}
		select {
		case <-e.wake:
		case <-time.After(2 * time.Second):
			t.Fatal("retry failed to confirm the relay")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("stream not opened")
	}
}
