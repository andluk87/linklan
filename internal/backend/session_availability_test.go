package backend

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/alicebob/miniredis/v2/server"
	"github.com/jackc/pgx/v5"
	"linklan/internal/model"
)

// A temporary failure after authentication must not look like a revoked
// membership, a replaced tunnel or a rejected refresh token to the client.
func TestSessionSurvivesStorageErrors(t *testing.T) {
	if raw := os.Getenv("LINKLAN_TEST_DATABASE"); raw != "" {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		q.Set("lock_timeout", "150ms")
		q.Set("pool_max_conns", "4")
		u.RawQuery = q.Encode()
		t.Setenv("LINKLAN_TEST_DATABASE", u.String())
	}
	cache := miniredis.RunT(t)
	t.Setenv("LINKLAN_TEST_REDIS", "redis://"+cache.Addr())
	s, h := integrationServer(t)
	ctx := t.Context()
	// Each table belongs to integrationServer's isolated schema. The blocked
	// query times out while the other checks in the same request still work.
	locked := func(table string, check func()) {
		t.Helper()
		tx, err := s.db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if _, err := tx.Exec(ctx, "LOCK TABLE "+pgx.Identifier{table}.Sanitize()+" IN ACCESS EXCLUSIVE MODE"); err != nil {
			t.Fatal(err)
		}
		check()
	}
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	public := base64.RawStdEncoding.EncodeToString(pub)
	challengeBody := map[string]string{"public_key": public}
	cache.SetError("ERR temporary failure")
	networkRequest(t, h, "POST", "/auth/device/challenge", "", challengeBody, nil, 503)
	cache.SetError("")
	var challenge struct{ Challenge string }
	networkRequest(t, h, "POST", "/auth/device/challenge", "", challengeBody, &challenge, 200)
	proof := model.DeviceProof(challenge.Challenge, public, "Test PC", model.Version)
	login := deviceAccessRequest{Name: "Test PC", PublicKey: public, Challenge: challenge.Challenge, Version: model.Version,
		Signature: base64.RawStdEncoding.EncodeToString(ed25519.Sign(key, []byte(proof)))}
	locked("devices", func() {
		networkRequest(t, h, "POST", "/auth/device", "", login, nil, 503)
	})
	// The failed login already consumed its proof. Retry with a fresh challenge.
	networkRequest(t, h, "POST", "/auth/device", "", login, nil, 403)
	client := keyAccess(t, h, key, "Test PC")
	user := account(t, h, "test-recovery")
	credentials := map[string]string{"email": user.User.Email, "password": "long integration password"}
	locked("users", func() {
		networkRequest(t, h, "POST", "/auth/login", "", credentials, nil, 503)
	})
	networkRequest(t, h, "POST", "/auth/login", "", credentials, nil, 200)
	credentials["password"] = "wrong password"
	networkRequest(t, h, "POST", "/auth/login", "", credentials, nil, 401)
	var network model.Network
	id := client.Device.ID
	device := "/devices/" + id
	networkRequest(t, h, "POST", "/networks", client.Access, map[string]string{"name": "Availability", "device_id": id}, &network, 201)
	members := "/networks/" + network.ID + "/members"
	connect := func(want int) string {
		t.Helper()
		var challenge struct{ Challenge string }
		networkRequest(t, h, "POST", device+"/challenge", client.Access, nil, &challenge, 200)
		private, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		public := base64.RawStdEncoding.EncodeToString(private.PublicKey().Bytes())
		proof := model.SessionProof(challenge.Challenge, id, network.ID, public, "")
		body := map[string]string{"network_id": network.ID, "challenge": challenge.Challenge,
			"ephemeral_key": public, "signature": base64.RawStdEncoding.EncodeToString(ed25519.Sign(key, []byte(proof)))}
		var session model.TunnelSession
		networkRequest(t, h, "POST", device+"/session", client.Access, body, &session, want)
		return session.Generation
	}
	generation := connect(200)
	if generation == "" {
		t.Fatal("tunnel did not start")
	}
	heartbeat := func(want int) {
		t.Helper()
		networkRequest(t, h, "POST", device+"/heartbeat", client.Access, map[string]string{"generation": generation}, nil, want)
	}
	locked("session_families", func() {
		networkRequest(t, h, "GET", "/me", client.Access, nil, nil, 503)
		networkRequest(t, h, "GET", "/me", "invalid", nil, nil, 401)
	})
	locked("network_members", func() {
		networkRequest(t, h, "GET", members, client.Access, nil, nil, 503)
		heartbeat(503)
		connect(503)
	})
	heartbeat(200)
	networkRequest(t, h, "GET", members, client.Access, nil, nil, 200)

	// Fail only the session lookups. The rate limiter still has Redis access.
	cache.Server().SetPreHook(func(p *server.Peer, cmd string, args ...string) bool {
		if (cmd == "GET" || cmd == "GETDEL") && len(args) == 1 &&
			(args[0] == "auth:"+id || strings.HasPrefix(args[0], "challenge:"+id+":")) {
			p.WriteError("ERR temporary read failure")
			return true
		}
		return false
	})
	heartbeat(503)
	connect(503)
	cache.Server().SetPreHook(nil)
	heartbeat(200)

	// An empty Redis after restart loses the tunnel, but the same login
	// and approved device can start a fresh session on the original network.
	cache.FlushAll()
	heartbeat(409)
	var peers []model.Peer
	networkRequest(t, h, "GET", members, client.Access, nil, &peers, 200)
	if len(peers) != 1 || peers[0].ID != id || peers[0].UserID != client.User.ID ||
		peers[0].Status != "approved" || peers[0].IP != network.IP || peers[0].Online {
		t.Fatal("expected the original approved device to remain a member and appear offline")
	}
	previous := generation
	generation = connect(200)
	if generation == "" || generation == previous {
		t.Fatal("reconnecting after Redis restart did not issue a fresh generation")
	}
	heartbeat(200)

	refresh := map[string]string{"refresh_token": client.Refresh}
	locked("refresh_tokens", func() {
		networkRequest(t, h, "POST", "/auth/refresh", "", refresh, nil, 503)
	})
	var next model.Tokens
	networkRequest(t, h, "POST", "/auth/refresh", "", refresh, &next, 200)
	client.Access = next.Access
	heartbeat(200)
	replacement := connect(200)
	heartbeat(409)
	generation = replacement
	heartbeat(200)
	networkRequest(t, h, "DELETE", device+"/session", client.Access, map[string]string{"generation": generation}, nil, 200)
	heartbeat(409)
	generation = connect(200)
	networkRequest(t, h, "POST", "/auth/refresh", "", refresh, nil, 401)
	heartbeat(401)
	if cache.Exists("auth:" + id) {
		t.Fatal("refresh replay did not revoke the actual tunnel")
	}
	counts := map[string]int{}
	for _, event := range s.diagnostics.snapshot() {
		counts[event.Event]++
		if event.Status == 200 && event.Action == "POST /devices/{id}/heartbeat" {
			t.Fatal("routine heartbeats should not fill the log")
		}
	}
	for event, want := range map[string]int{
		"vpn_started": 3, "vpn_replaced": 1, "vpn_ended": 1, "vpn_missing": 2,
		"vpn_changed": 1, "redis_unavailable": 3, "postgres_unavailable": 7,
	} {
		if counts[event] != want {
			t.Errorf("%s: got %d events, want %d", event, counts[event], want)
		}
	}
}
