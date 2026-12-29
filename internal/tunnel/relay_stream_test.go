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
	if e.Status()[0].Route != "P2P" {
		t.Fatal("direct traffic lost priority")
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
