package uibridge

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"linklan/internal/model"
	"linklan/internal/tunnel"
)

// Exercise the actual device/API client through UI commands, without a Windows
// adapter. Pending memberships must never start a tunnel or imply online state.
func TestUICommandsUseAuthenticatedAPIAndKeepSavedServerOnFailure(t *testing.T) {
	seen := map[string]int{}
	public := ""
	password := "long-test-password"
	network := model.Network{ID: "network-1", Name: "Friends", Status: "pending", OwnerID: "owner"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		seen[r.Method+" "+r.URL.Path]++
		switch r.URL.Path {
		case "/api/auth/device/challenge":
			var body struct {
				Public string `json:"public_key"`
			}
			json.NewDecoder(r.Body).Decode(&body)
			public = body.Public
			json.NewEncoder(w).Encode(map[string]string{"challenge": strings.Repeat("c", 43)})
			return
		case "/api/auth/device":
			var body struct {
				Name, Version, Signature, Challenge string
				Public                              string `json:"public_key"`
			}
			json.NewDecoder(r.Body).Decode(&body)
			pub, _ := base64.RawStdEncoding.DecodeString(body.Public)
			signature, _ := base64.RawStdEncoding.DecodeString(body.Signature)
			if public != body.Public || !ed25519.Verify(pub, []byte(model.DeviceProof(body.Challenge, body.Public, body.Name, body.Version)), signature) {
				t.Error("missing signed device proof")
				w.WriteHeader(403)
				return
			}
			json.NewEncoder(w).Encode(model.DeviceAccess{Tokens: model.Tokens{Access: "private-api-token", Refresh: "private-refresh-token", User: model.User{ID: "owner"}}, Device: model.Device{ID: "device", Name: body.Name, UserID: "owner", PublicKey: body.Public}})
			return
		}
		if r.Header.Get("Authorization") != "Bearer private-api-token" {
			t.Error("UI operation did not use authenticated engine API")
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/api/devices/register":
			var body struct {
				Name, Signature string
				Public          string `json:"public_key"`
			}
			json.NewDecoder(r.Body).Decode(&body)
			pub, _ := base64.RawStdEncoding.DecodeString(body.Public)
			sig, _ := base64.RawStdEncoding.DecodeString(body.Signature)
			if body.Public != public || !ed25519.Verify(pub, []byte("LinkLAN registration|"+body.Name+"|"+body.Public), sig) {
				t.Error("rename did not use existing device")
				w.WriteHeader(403)
				return
			}
			json.NewEncoder(w).Encode(model.Device{ID: "device", Name: body.Name, UserID: "owner", PublicKey: public})
		case "/api/networks/state":
			if r.URL.Query().Get("device_id") != "device" {
				t.Error("wrong device identity")
			}
			json.NewEncoder(w).Encode([]model.NetworkView{{Network: network}})
		case "/api/networks":
			var body struct {
				Name, Password, Mode string
				Device               string `json:"device_id"`
			}
			json.NewDecoder(r.Body).Decode(&body)
			if body.Password != password || body.Device != "device" || body.Mode != "password" {
				t.Errorf("incorrect network payload %#v", body)
			}
			json.NewEncoder(w).Encode(network)
		case "/api/game-networks", "/api/game-networks/network-1/join":
			if r.Method == "GET" {
				if r.URL.Query().Get("q") == "legacy" {
					http.NotFound(w, r)
					return
				}
				if r.URL.Query().Get("q") != "games & friends" {
					t.Error("game search was not escaped")
				}
				json.NewEncoder(w).Encode([]model.Network{{ID: network.ID, Name: network.Name, MaxMembers: 32, Members: 4, OwnerID: "private-owner"}})
				return
			}
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			if body["device_id"] != "device" || body["password"] != nil || body["token"] != nil {
				t.Error("wrong credentials in game request")
			}
			if r.URL.Path == "/api/game-networks" && (body["mode"] != "approval" || body["game_listed"] != true || body["name"] != network.Name) {
				t.Error("creation did not request listing explicitly")
			}
			network.GameListed = true
			json.NewEncoder(w).Encode(network)
		case "/api/networks/network-1/listing", "/api/networks/network-1/password", "/api/networks/network-1/rename":
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			switch {
			case strings.HasSuffix(r.URL.Path, "/listing"):
				if body["game_listed"] != false {
					t.Error("unlisting changed consent")
				}
				network.GameListed = false
				json.NewEncoder(w).Encode(body)
				return
			case strings.HasSuffix(r.URL.Path, "/password"):
				if body["password"] != password || len(body) != 1 {
					t.Error("wrong password payload")
				}
			case strings.HasSuffix(r.URL.Path, "/rename"):
				if body["name"] != "Renamed network" {
					t.Error("wrong rename payload")
				}
			}
			json.NewEncoder(w).Encode(map[string]bool{"ok": true})
		case "/api/invite":
			json.NewEncoder(w).Encode(map[string]string{"token": "invitation-token"})
		case "/api/invite/invitation-token":
			json.NewEncoder(w).Encode(map[string]string{"network_id": network.ID})
		case "/api/networks/network-1/join":
			var values map[string]string
			json.NewDecoder(r.Body).Decode(&values)
			if values["token"] != "invitation-token" || values["device_id"] != "device" || values["password"] != "" {
				t.Errorf("invalid join payload %#v", values)
			}
			json.NewEncoder(w).Encode(network)
		case "/api/networks/refused/leave", "/api/networks/refused":
			w.WriteHeader(http.StatusForbidden)
			json.NewEncoder(w).Encode(map[string]string{"error": "refused"})
		case "/api/networks/network-1/members/peer/approve", "/api/networks/network-1/members/peer/block", "/api/networks/network-1/members/peer", "/api/networks/network-1/leave", "/api/networks/network-1":
			json.NewEncoder(w).Encode(map[string]bool{"ok": true})
		default:
			t.Errorf("unexpected API operation %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	store := fixtureStore()
	ctx, cancel := context.WithCancel(context.Background())
	c := &Controller{ctx: ctx, cancel: cancel, store: store, echoes: map[string]echo{}}
	defer c.Close()
	call := func(method string, body any) any {
		t.Helper()
		raw, _ := json.Marshal(body)
		result, err := c.Handle(method, raw)
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		return result
	}
	call("server", map[string]string{"server": server.URL, "deviceName": "Migrated PC"})
	if !c.State().APIReady || c.State().DeviceID != "device" || c.State().Connected {
		t.Fatal("incorrect authenticated state")
	}
	beforeProfile := store.Snapshot().Profiles
	beforeSerial := c.connectSerial
	call("rename", map[string]string{"deviceName": "Renamed inline"})
	if store.Snapshot().DeviceName != "Renamed inline" || c.connectSerial != beforeSerial || c.State().DeviceID != "device" {
		t.Fatal("rename reset identity/session")
	}
	call("server", map[string]string{"server": server.URL + "/api", "deviceName": "Renamed in settings"})
	if store.Snapshot().DeviceName != "Renamed in settings" || c.connectSerial != beforeSerial || seen["POST /api/auth/device"] != 1 || seen["POST /api/devices/register"] != 2 {
		t.Fatal("rename replaced the heartbeat session or reconnected the VPN")
	}
	for key, p := range beforeProfile {
		if store.Snapshot().Profiles[key].PrivateKey != p.PrivateKey {
			t.Fatal("rename replaced private key")
		}
	}

	call("create", map[string]string{"name": "Friends", "password": password, "confirm": password})
	if c.State().Wanted || c.State().Connected {
		t.Fatal("pending membership started VPN")
	}
	if token := call("invite", map[string]string{"networkId": network.ID}); token != "invitation-token" {
		t.Fatalf("incorrect invitation result %v", token)
	}
	emptyInvite := json.RawMessage(`{"mode":"invite","invite":"  ","name":"network-1","password":"old-password"}`)
	if _, err := c.Handle("join", emptyInvite); err == nil || seen["POST /api/networks/network-1/join"] != 0 {
		t.Fatal("empty invitation used stale credentials")
	}
	call("join", map[string]string{"mode": "invite", "invite": " invitation-token ", "password": "old-password"})
	call("join", map[string]string{"invite": "invitation-token"})
	if seen["POST /api/networks/network-1/join"] != 2 {
		t.Fatal("explicit or legacy invitation failed")
	}
	games := call("games", map[string]string{"query": "games & friends"}).([]game)
	if len(games) != 1 || games[0].MaxMembers != 32 || games[0].Members != 4 {
		t.Fatal(games)
	}
	if _, err := c.Handle("games", json.RawMessage(`{"query":"legacy"}`)); err == nil || err.Error() != "Сервер не поддерживает игровые сети" || c.State().Error != "" {
		t.Fatal("search failure contaminated connection status")
	}
	call("create", map[string]string{"mode": "game", "name": "Friends", "password": "stale"})
	call("join", map[string]string{"mode": "game", "networkId": network.ID, "invite": "stale"})
	if c.State().Wanted || !c.State().Networks[0].GameListed {
		t.Fatal("pending game activated or listing lost")
	}
	call("listing", map[string]any{"networkId": network.ID, "listed": false})
	if c.State().Networks[0].GameListed {
		t.Fatal("listing change not reflected")
	}
	call("rename-network", map[string]string{"networkId": network.ID, "name": "Renamed network"})
	call("network-password", map[string]string{"networkId": network.ID, "password": password, "confirm": password})
	if _, err := c.Handle("network-password", json.RawMessage(`{"networkId":"network-1","password":"does-not-match"}`)); err == nil || seen["POST /api/networks/network-1/password"] != 1 {
		t.Fatal("missing confirmation sent")
	}
	c.activeID, c.wanted = "refused", true
	if err := store.Update(func(cfg *tunnel.Config) { cfg.NetworkID = "refused"; cfg.AutoConnect = true }); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"leave", "delete"} {
		if _, err := c.Handle(method, json.RawMessage(`{"networkId":"refused"}`)); err == nil || err.Error() != "refused" {
			t.Fatalf("%s: expected server refusal, got %v", method, err)
		}
		if !c.wanted || c.activeID != "refused" || !store.Snapshot().AutoConnect || c.connectSerial != beforeSerial {
			t.Fatalf("failed %s interrupted the VPN or changed autoconnect", method)
		}
	}
	c.activeID = network.ID
	call("leave", map[string]string{"networkId": network.ID})
	if c.wanted || c.activeID != "" || store.Snapshot().AutoConnect {
		t.Fatal("leaving the active network did not disconnect")
	}
	for _, method := range []string{"approve-member", "block-member", "remove-member", "delete"} {
		call(method, map[string]string{"networkId": network.ID, "peerId": "peer"})
	}
	cfg := store.Snapshot()
	raw, _ := json.Marshal(c.State())
	if strings.Contains(string(raw), "private-api-token") || strings.Contains(string(raw), "private-refresh-token") {
		t.Fatal("API secrets reached UI")
	}
	invalid, _ := json.Marshal(map[string]string{"server": "https://user:password@example.test", "deviceName": "bad"})
	if _, err := c.Handle("server", invalid); err == nil {
		t.Fatal("unsafe server accepted")
	}
	after := store.Snapshot()
	if after.Server != cfg.Server || after.DeviceName != cfg.DeviceName || !c.State().APIReady {
		t.Fatal("failed server change destroyed working configuration")
	}
	for _, path := range []string{"POST /api/networks", "POST /api/networks/network-1/members/peer/approve", "POST /api/networks/network-1/members/peer/block", "DELETE /api/networks/network-1/members/peer", "POST /api/networks/network-1/leave", "DELETE /api/networks/network-1"} {
		if seen[path] != 1 {
			t.Errorf("missing or duplicated action %s: %d", path, seen[path])
		}
	}
}
