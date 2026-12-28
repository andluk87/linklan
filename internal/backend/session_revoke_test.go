package backend

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"linklan/internal/auth"
	"linklan/internal/model"
)

func TestRevokeOnlyMatchingNetworkAndGeneration(t *testing.T) {
	m := miniredis.RunT(t)
	rc := redis.NewClient(&redis.Options{Addr: m.Addr()})
	defer rc.Close()
	s := &Server{redis: rc}
	ctx := context.Background()
	id, a, b := auth.UUID(), auth.UUID(), auth.UUID()
	current, _ := json.Marshal(model.RelayAuth{NetworkID: b, Generation: "new"})
	stale, _ := json.Marshal(model.RelayAuth{NetworkID: b, Generation: "old"})
	if err := rc.MSet(ctx, "auth:"+id, current, "endpoint:"+id, "new endpoint").Err(); err != nil {
		t.Fatal(err)
	}
	s.revokeNetworkSession(ctx, a, id)
	s.revokeSessionIfCurrent(ctx, id, b, stale)
	if rc.Get(ctx, "auth:"+id).Val() != string(current) || rc.Get(ctx, "endpoint:"+id).Val() != "new endpoint" {
		t.Fatal("unrelated network or stale generation revoked the active tunnel")
	}
	s.revokeNetworkSession(ctx, strings.ToUpper(b), strings.ToUpper(id))
	if m.Exists("auth:"+id) || m.Exists("endpoint:"+id) {
		t.Fatal("active tunnel was not revoked")
	}
}

func TestMembershipChangesPreserveOtherNetworks(t *testing.T) {
	s, h := integrationServer(t)
	s.cfg.AdminToken = strings.Repeat("test-admin-secret", 4)
	admin := s.cfg.AdminToken
	_, ownerKey, _ := ed25519.GenerateKey(rand.Reader)
	_, guestKey, _ := ed25519.GenerateKey(rand.Reader)
	owner := keyAccess(t, h, ownerKey, "Owner")
	guest := keyAccess(t, h, guestKey, "Guest")
	id := guest.Device.ID
	post := func(path, token string, body, out any, want int) {
		t.Helper()
		if got := request(t, h, "POST", path, token, body, out); got != want {
			t.Fatalf("POST %s got %d, want %d", path, got, want)
		}
	}
	var a, b model.Network
	post("/networks", guest.Access, map[string]string{"name": "Network A", "device_id": id}, &a, 201)
	post("/networks", owner.Access, map[string]string{"name": "Network B", "device_id": owner.Device.ID, "mode": "approval"}, &b, 201)
	devicePath := "/devices/" + id
	connect := func(network string) string {
		t.Helper()
		var challenge struct{ Challenge string }
		post(devicePath+"/challenge", guest.Access, nil, &challenge, 200)
		key, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		ephemeral := base64.RawStdEncoding.EncodeToString(key.PublicKey().Bytes())
		proof := model.SessionProof(challenge.Challenge, id, network, ephemeral, "")
		sig := base64.RawStdEncoding.EncodeToString(ed25519.Sign(guestKey, []byte(proof)))
		var tunnel model.TunnelSession
		post(devicePath+"/session", guest.Access, map[string]string{
			"network_id": network, "challenge": challenge.Challenge, "ephemeral_key": ephemeral, "signature": sig,
		}, &tunnel, 200)
		return tunnel.Generation
	}
	heartbeat := func(generation string, want int) {
		t.Helper()
		post(devicePath+"/heartbeat", guest.Access, map[string]string{"generation": generation}, nil, want)
	}
	generationA := connect(a.ID)
	networkPath := "/networks/" + b.ID
	device := map[string]string{"device_id": id}
	approval := map[string]string{"network": b.ID, "device": id, "action": "approve"}
	post(networkPath+"/join", guest.Access, device, nil, 202)
	post("/admin/member", admin, approval, nil, 200)
	heartbeat(generationA, 200)
	post(networkPath+"/members/"+id+"/block", owner.Access, nil, nil, 200)
	post(networkPath+"/leave", guest.Access, device, nil, 403)
	post(networkPath+"/join", guest.Access, device, nil, 403)
	heartbeat(generationA, 200)
	post("/admin/member", admin, approval, nil, 200)
	post(networkPath+"/leave", guest.Access, device, nil, 200)
	post(networkPath+"/leave", guest.Access, device, nil, 200)
	heartbeat(generationA, 200)

	post(networkPath+"/join", guest.Access, device, nil, 202)
	post("/admin/member", admin, approval, nil, 200)
	for _, block := range []bool{true, false} {
		post("/admin/block", admin, map[string]any{"kind": "network", "id": b.ID, "blocked": block}, nil, 200)
		heartbeat(generationA, 200)
	}
	generationB := connect(b.ID)
	heartbeat(generationA, 409)
	heartbeat(generationB, 200)
	post("/admin/manage", admin, map[string]string{"kind": "network", "id": b.ID, "action": "disconnect"}, nil, 200)
	heartbeat(generationB, 409)

	generationA = connect(a.ID)
	post("/admin/manage", admin, map[string]string{"kind": "user", "id": owner.User.ID, "action": "delete"}, nil, 200)
	heartbeat(generationA, 200)
	post("/admin/block", admin, map[string]any{"kind": "device", "id": id, "blocked": true}, nil, 200)
	if s.redis.Exists(context.Background(), "auth:"+id).Val() != 0 {
		t.Fatal("global device block did not revoke the active tunnel")
	}
}
