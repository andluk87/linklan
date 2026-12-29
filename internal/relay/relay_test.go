package relay

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"linklan/internal/model"
	"linklan/internal/protocol"
)

func socket(t *testing.T) *net.UDPConn {
	t.Helper()
	c, e := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { c.Close() })
	return c
}
func read(t *testing.T, c *net.UDPConn) []byte {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(time.Second))
	b := make([]byte, 1600)
	n, _, e := c.ReadFromUDP(b)
	if e != nil {
		t.Fatal(e)
	}
	return b[:n]
}
func register(t *testing.T, r *Relay, server, c *net.UDPConn, id protocol.ID, key []byte) {
	t.Helper()
	nonce := make([]byte, 16)
	rand.Read(nonce)
	hello := make([]byte, 36)
	copy(hello, "LLH1")
	copy(hello[4:20], id[:])
	copy(hello[20:], nonce)
	r.handle(context.Background(), server, hello, c.LocalAddr().(*net.UDPAddr))
	challenge := read(t, c)
	if string(challenge[:4]) != "LLC1" {
		t.Fatal("challenge missing")
	}
	auth := make([]byte, 100)
	copy(auth, "LLA1")
	copy(auth[4:68], challenge[4:])
	copy(auth[68:], protocol.MAC(key, auth[:68]))
	r.handle(context.Background(), server, auth, c.LocalAddr().(*net.UDPAddr))
	ack := read(t, c)
	if string(ack[:4]) != "LLO1" || !protocol.CheckMAC(key, ack[:36], ack[36:]) {
		t.Fatal("relay authentication failed")
	}
}
func TestRelayAuthenticatedForwardingAndReplay(t *testing.T) {
	ctx := context.Background()
	mini := miniredis.RunT(t)
	rc := redis.NewClient(&redis.Options{Addr: mini.Addr()})
	defer rc.Close()
	r, e := New(rc, make([]byte, 32))
	if e != nil {
		t.Fatal(e)
	}
	server, a, b := socket(t), socket(t), socket(t)
	aid, _ := protocol.ParseID("10000000-0000-4000-8000-000000000001")
	bid, _ := protocol.ParseID("10000000-0000-4000-8000-000000000002")
	network, _ := protocol.ParseID("10000000-0000-4000-8000-000000000003")
	keyA, keyB := make([]byte, 32), make([]byte, 32)
	rand.Read(keyA)
	rand.Read(keyB)
	for _, v := range []struct {
		id  protocol.ID
		key []byte
	}{{aid, keyA}, {bid, keyB}} {
		a := model.RelayAuth{Key: base64.RawURLEncoding.EncodeToString(v.key), NetworkID: network.String(), Generation: v.id.String()}
		raw, _ := json.Marshal(a)
		rc.Set(ctx, "auth:"+v.id.String(), raw, time.Minute)
	}
	register(t, r, server, a, aid, keyA)
	register(t, r, server, b, bid, keyB)
	pA, _ := ecdh.X25519().GenerateKey(rand.Reader)
	pB, _ := ecdh.X25519().GenerateKey(rand.Reader)
	chA, _ := protocol.NewChannel(network, aid, bid, pA, pB.PublicKey().Bytes())
	chB, _ := protocol.NewChannel(network, bid, aid, pB, pA.PublicKey().Bytes())
	frame, _ := chA.Seal(protocol.Data, []byte("private IP payload"))
	envelope := protocol.WrapRelay(aid, 1, keyA, frame)
	r.handle(ctx, server, envelope, a.LocalAddr().(*net.UDPAddr))
	received := read(t, b)
	if _, plain, e := chB.Open(received); e != nil || string(plain) != "private IP payload" {
		t.Fatal("ciphertext roundtrip failed", e)
	}
	if r.Packets.Load() != 1 {
		t.Fatal("forwarding metric")
	}
	r.handle(ctx, server, envelope, a.LocalAddr().(*net.UDPAddr))
	if r.Packets.Load() != 1 {
		t.Fatal("replayed envelope forwarded")
	}
	tampered := protocol.WrapRelay(aid, 2, keyA, frame)
	tampered[40] ^= 1
	r.handle(ctx, server, tampered, a.LocalAddr().(*net.UDPAddr))
	if r.Packets.Load() != 1 {
		t.Fatal("bad relay MAC forwarded")
	}
	other, _ := protocol.ParseID("10000000-0000-4000-8000-000000000004")
	raw, _ := json.Marshal(model.RelayAuth{Key: base64.RawURLEncoding.EncodeToString(keyB), NetworkID: other.String(), Generation: bid.String()})
	rc.Set(ctx, "auth:"+bid.String(), raw, time.Minute)
	delete(r.cache, bid)
	r.handle(ctx, server, protocol.WrapRelay(aid, 3, keyA, frame), a.LocalAddr().(*net.UDPAddr))
	if r.Packets.Load() != 1 {
		t.Fatal("cross-network traffic forwarded")
	}
}
func TestCookieBoundToEndpoint(t *testing.T) {
	id, _ := protocol.ParseID("10000000-0000-4000-8000-000000000001")
	secret := make([]byte, 32)
	nonce := make([]byte, 16)
	now := time.Now()
	cookie := protocol.Cookie(secret, "1.2.3.4:5000", id, nonce, now.Unix()/30)
	if !protocol.VerifyCookie(secret, "1.2.3.4:5000", id, nonce, cookie, now) || protocol.VerifyCookie(secret, "1.2.3.5:5000", id, nonce, cookie, now) {
		t.Fatal("cookie endpoint binding failed")
	}
}

func TestSharedIPRenewalsForOneDay(t *testing.T) {
	mini := miniredis.RunT(t)
	rc := redis.NewClient(&redis.Options{Addr: mini.Addr()})
	defer rc.Close()
	r, err := New(rc, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	server := socket(t)
	clients := make(map[protocol.ID]*net.UDPConn)
	key := make([]byte, 32)
	rand.Read(key)
	for i := range 48 {
		// Initial connections arrive in separate groups below the IP limit.
		if i%12 == 0 {
			clear(r.limits)
		}
		id := protocol.ID{byte(i + 1)}
		clients[id] = socket(t)
		raw, _ := json.Marshal(model.RelayAuth{Generation: id.String(), Key: base64.RawURLEncoding.EncodeToString(key)})
		if err := rc.Set(t.Context(), "auth:"+id.String(), raw, 0).Err(); err != nil {
			t.Fatal(err)
		}
		register(t, r, server, clients[id], id, key)
	}
	// Exercise both real handshake rounds with the new-client budget full.
	ip := server.LocalAddr().(*net.UDPAddr).IP.String()
	r.limits[ip] = sourceLimit{at: time.Now(), count: 30}
	for id, c := range clients {
		register(t, r, server, c, id, key)
	}
	if r.limits[ip].count != 30 {
		t.Fatal("renewal used the new-client budget")
	}

	// Advance the limiter clock alone for 8,640 simultaneous renewal cycles.
	clear(r.limits)
	start := time.Now()
	for elapsed := 10 * time.Second; elapsed <= 24*time.Hour; elapsed += 10 * time.Second {
		now := start.Add(elapsed)
		for id, b := range r.bindings {
			for _, hello := range []bool{true, false} {
				if current, ok := r.allowRegistration(id, b.addr, hello, now); !ok || current != b {
					t.Fatalf("renewal failed at %v for %v", elapsed, id)
				}
			}
			b.last = now // successful authenticated response
		}
	}
	if len(r.limits) != 0 {
		t.Fatal("renewals exhausted shared IP budget")
	}
}

func TestRenewalLimitedToLiveEndpoint(t *testing.T) {
	r, err := New(nil, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	id := protocol.ID{1}
	addr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 5500}
	now := time.Now()
	b := &binding{addr: addr, last: now}
	r.bindings[id] = b
	for _, hello := range []bool{true, false} {
		for _, delay := range []time.Duration{0, time.Second, 5*time.Second - 1, 5 * time.Second} {
			_, ok := r.allowRegistration(id, addr, hello, now.Add(delay))
			if ok != (delay == 0 || delay == 5*time.Second) {
				t.Fatalf("unexpected renewal limit at %v", delay)
			}
		}
	}
	if len(r.limits) != 0 {
		t.Fatal("excess renewals borrowed from the shared limit")
	}
	newPort := &net.UDPAddr{IP: addr.IP, Port: 5501}
	for i := range 31 {
		current, ok := r.allowRegistration(id, newPort, i%2 == 0, now)
		if current != nil || ok != (i < 30) {
			t.Fatalf("shared limit changed for new port at %d", i)
		}
	}
	if _, ok := r.allowRegistration(protocol.ID{2}, addr, true, now); ok {
		t.Fatal("a different device bypassed the shared limit")
	}
	newIP := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 2), Port: addr.Port}
	if current, ok := r.allowRegistration(id, newIP, true, now.Add(10*time.Second)); !ok || current != nil {
		t.Fatal("changed IP treated as an existing binding")
	}
	if current, ok := r.allowRegistration(id, addr, true, now.Add(40*time.Second)); !ok || current != nil {
		t.Fatal("expired binding renewed")
	}
}

func TestNewGenerationUsesSharedIPBudget(t *testing.T) {
	mini := miniredis.RunT(t)
	rc := redis.NewClient(&redis.Options{Addr: mini.Addr()})
	defer rc.Close()
	r, err := New(rc, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	server, client := socket(t), socket(t)
	id := protocol.ID{1}
	addr := client.LocalAddr().(*net.UDPAddr)
	r.bindings[id] = &binding{addr: addr, last: time.Now(), generation: "old"}
	key := make([]byte, 32)
	rand.Read(key)
	raw, _ := json.Marshal(model.RelayAuth{Generation: "new", Key: base64.RawURLEncoding.EncodeToString(key)})
	if err := rc.Set(t.Context(), "auth:"+id.String(), raw, 0).Err(); err != nil {
		t.Fatal(err)
	}
	register(t, r, server, client, id, key)
	if r.bindings[id].generation != "new" || r.limits[addr.IP.String()].count != 2 {
		t.Fatal("replacement session counted as a renewal")
	}
}
