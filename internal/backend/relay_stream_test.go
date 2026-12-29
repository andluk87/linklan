package backend

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"linklan/internal/model"
	"linklan/internal/relay"
	"linklan/internal/tunnel"
)

type memoryNIC struct {
	read, write chan []byte
	done        chan struct{}
	once        sync.Once
}

func (m *memoryNIC) Read(b []byte) (int, error) {
	select {
	case <-m.done:
		return 0, io.EOF
	case packet := <-m.read:
		return copy(b, packet), nil
	}
}
func (m *memoryNIC) Write(b []byte) error {
	select {
	case <-m.done:
		return io.EOF
	case m.write <- bytes.Clone(b):
		return nil
	}
}
func (m *memoryNIC) Close() error { m.once.Do(func() { close(m.done) }); return nil }

// Run real clients, the HTTP router, database and relay. Only the two Wintun
// adapters are replaced. Neither client can reach the public UDP endpoint.
func TestGameDiscoveryOverTCPRelay(t *testing.T) {
	s, _ := integrationServer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 42*time.Second)
	defer cancel()
	listen := func() *net.UDPConn {
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return conn
	}
	blackhole := listen()
	s.cfg.Relay = blackhole.LocalAddr().String()
	s.cfg.STUN = s.cfg.Relay
	hub := listen()
	t.Setenv("RELAY_INTERNAL_ADDRESS", hub.LocalAddr().String())
	r, err := relay.New(s.redis, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- r.ServeUDP(ctx, hub) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	apiServer := httptest.NewServer(http.StripPrefix("/api", s.Router()))
	defer apiServer.Close()
	client := func(name string) *tunnel.API {
		store := &tunnel.Store{Data: tunnel.Config{DeviceName: name}}
		a, err := tunnel.NewDeviceAPI(store, apiServer.URL)
		if err != nil {
			t.Fatal(err)
		}
		if err := a.ConnectDevice(ctx, name); err != nil {
			t.Fatal(err)
		}
		return a
	}
	owner := client("Host")
	guest := client("Guest")
	var network, joined model.Network
	if err := owner.Call(ctx, "POST", "/game-networks", map[string]any{"device_id": owner.Profile().DeviceID, "name": "Game room", "game_listed": true, "mode": "approval", "max_members": 32}, &network); err != nil {
		t.Fatal(err)
	}
	if err := guest.Call(ctx, "POST", "/game-networks/"+network.ID+"/join", map[string]string{"device_id": guest.Profile().DeviceID}, &joined); err != nil || joined.Status != "pending" {
		t.Fatal(joined.Status, err)
	}
	if err := owner.Call(ctx, "POST", "/networks/"+network.ID+"/members/"+guest.Profile().DeviceID+"/approve", map[string]string{}, nil); err != nil {
		t.Fatal(err)
	}
	start := func(a *tunnel.API) (*tunnel.Engine, *memoryNIC) {
		nic := &memoryNIC{read: make(chan []byte, 1), write: make(chan []byte, 1), done: make(chan struct{})}
		engine, err := tunnel.Start(ctx, a, network.ID, func(model.Network) (tunnel.Adapter, error) { return nic, nil }, nil)
		if err != nil {
			t.Fatal(err)
		}
		return engine, nic
	}
	first, source := start(owner)
	defer first.Close()
	second, target := start(guest)
	defer second.Close()
	// Reject a foreign device and a stale generation, before allocating a socket.
	token, err := owner.Token(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var access model.RelayAuth
	raw, err := s.redis.Get(ctx, "auth:"+guest.Profile().DeviceID).Bytes()
	if err != nil || json.Unmarshal(raw, &access) != nil {
		t.Fatal("missing relay authorization")
	}
	for _, id := range []string{owner.Profile().DeviceID, guest.Profile().DeviceID} {
		hdr := http.Header{}
		hdr.Set("Authorization", "Bearer "+token)
		hdr.Set("X-LinkLAN-Generation", access.Generation)
		ws, resp, err := websocket.DefaultDialer.DialContext(ctx, "ws"+strings.TrimPrefix(apiServer.URL, "http")+"/api/devices/"+id+"/relay", hdr)
		if ws != nil {
			ws.Close()
		}
		if err == nil || resp == nil || resp.StatusCode != 403 {
			t.Fatalf("foreign connection accepted: %v %v", resp, err)
		}
		resp.Body.Close()
	}
	ready := func(e *tunnel.Engine) bool {
		for _, p := range e.Status() {
			if p.Route == "Relay TCP" {
				return true
			}
		}
		return false
	}
	for !ready(first) || !ready(second) {
		select {
		case <-ctx.Done():
			t.Fatalf("no TCP fallback: %v", ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	for _, a := range []*tunnel.API{owner, guest} {
		var endpoint struct{ Address string }
		raw, err := s.redis.Get(ctx, "endpoint:"+a.Profile().DeviceID).Bytes()
		if err != nil || json.Unmarshal(raw, &endpoint) != nil || endpoint.Address != "" {
			t.Fatal("unexpected direct address for relay stream")
		}
	}
	packet := make([]byte, 32)
	packet[0], packet[8], packet[9] = 0x45, 64, 17
	binary.BigEndian.PutUint16(packet[2:], uint16(len(packet)))
	copy(packet[12:16], net.ParseIP(network.IP).To4())
	copy(packet[16:20], net.IPv4bcast.To4())
	binary.BigEndian.PutUint16(packet[20:], 27015)
	binary.BigEndian.PutUint16(packet[22:], 27016)
	binary.BigEndian.PutUint16(packet[24:], 12)
	copy(packet[28:], "game")
	source.read <- packet
	select {
	case received := <-target.write:
		if !bytes.Equal(received, packet) {
			t.Fatal("packet changed in transit")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("broadcast did not cross TCP relay")
	}
	if r.Packets.Load() == 0 {
		t.Fatal("relay was not used")
	}
}
