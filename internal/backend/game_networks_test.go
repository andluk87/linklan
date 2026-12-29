package backend

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"linklan/internal/model"
)

func networkRequest(t *testing.T, h *httptest.Server, method, path, token string, body, out any, want int) {
	t.Helper()
	if got := request(t, h, method, path, token, body, out); got != want {
		t.Fatalf("%s %s got %d, want %d", method, path, got, want)
	}
}

func TestGameNetworkConsentAndApproval(t *testing.T) {
	s, h := integrationServer(t)
	_, ownerKey, _ := ed25519.GenerateKey(rand.Reader)
	_, guestKey, _ := ed25519.GenerateKey(rand.Reader)
	_, otherKey, _ := ed25519.GenerateKey(rand.Reader)
	owner := keyAccess(t, h, ownerKey, "Owner")
	guest := keyAccess(t, h, guestKey, "Guest")
	other := keyAccess(t, h, otherKey, "Other")
	const directory = "/game-networks"
	networkRequest(t, h, "GET", directory, "", nil, nil, 401)
	create := map[string]any{"device_id": owner.Device.ID, "name": "Игра", "mode": "approval", "description": "private text"}
	networkRequest(t, h, "POST", directory, owner.Access, create, nil, 400)
	create["game_listed"] = true
	networkRequest(t, h, "POST", directory, guest.Access, create, nil, 403)
	networkRequest(t, h, "POST", "/networks", owner.Access, create, nil, 400)
	for _, mode := range []string{"private", "invite", "password", ""} {
		create["mode"] = mode
		networkRequest(t, h, "POST", directory, owner.Access, create, nil, 400)
	}
	create["mode"] = "approval"
	var n model.Network
	networkRequest(t, h, "POST", directory, owner.Access, create, &n, 201)
	if !n.GameListed || n.Mode != "approval" {
		t.Fatal("listed network did not require approval")
	}
	path := "/networks/" + n.ID
	join := directory + "/" + n.ID + "/join"
	listing := path + "/listing"
	off := map[string]bool{"game_listed": false}
	networkRequest(t, h, "POST", listing, guest.Access, off, nil, 403)
	networkRequest(t, h, "POST", listing, owner.Access, map[string]bool{}, nil, 400)
	networkRequest(t, h, "POST", join, guest.Access, map[string]string{"device_id": other.Device.ID}, nil, 403)
	networkRequest(t, h, "POST", join, guest.Access, map[string]string{"device_id": guest.Device.ID, "token": "ignored"}, nil, 400)
	for _, applicant := range []model.DeviceAccess{guest, guest, other} {
		var pending model.Network
		networkRequest(t, h, "POST", join, applicant.Access, map[string]string{"device_id": applicant.Device.ID}, &pending, 202)
		if pending.Status != "pending" || pending.IP != "" {
			t.Fatal("joining the directory granted immediate access")
		}
	}
	checkCount := func(want int) {
		t.Helper()
		var items []map[string]any
		networkRequest(t, h, "GET", directory+"?q="+url.QueryEscape("ИГР"), guest.Access, nil, &items, 200)
		if len(items) != 1 || len(items[0]) != 5 || items[0]["id"] != n.ID || items[0]["name"] != n.Name ||
			items[0]["mode"] != "approval" || items[0]["members"] != float64(want) || items[0]["max_members"] != float64(32) {
			t.Fatalf("unexpected directory entry: %v", items)
		}
	}
	checkCount(1)
	var views []model.NetworkView
	networkRequest(t, h, "GET", "/networks/state?device_id="+guest.Device.ID, guest.Access, nil, &views, 200)
	if len(views) != 1 || len(views[0].Peers) != 0 || views[0].Network.Status != "pending" {
		t.Fatal("pending applicant received peers")
	}
	networkRequest(t, h, "GET", path+"/members", guest.Access, nil, nil, 403)
	networkRequest(t, h, "GET", "/networks/state?device_id="+owner.Device.ID, owner.Access, nil, &views, 200)
	if len(views) != 1 || !views[0].Network.GameListed || len(views[0].Peers) != 3 {
		t.Fatal("owner cannot see listing or requests")
	}
	connect := func(want int) model.TunnelSession {
		t.Helper()
		id := guest.Device.ID
		var challenge struct{ Challenge string }
		networkRequest(t, h, "POST", "/devices/"+id+"/challenge", guest.Access, nil, &challenge, 200)
		key, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		ephemeral := base64.RawStdEncoding.EncodeToString(key.PublicKey().Bytes())
		proof := model.SessionProof(challenge.Challenge, id, n.ID, ephemeral, "")
		var session model.TunnelSession
		networkRequest(t, h, "POST", "/devices/"+id+"/session", guest.Access, map[string]string{
			"network_id": n.ID, "challenge": challenge.Challenge, "ephemeral_key": ephemeral,
			"signature": base64.RawStdEncoding.EncodeToString(ed25519.Sign(guestKey, []byte(proof))),
		}, &session, want)
		return session
	}
	connect(403)
	approve := path + "/members/" + guest.Device.ID + "/approve"
	networkRequest(t, h, "POST", approve, guest.Access, nil, nil, 403)
	networkRequest(t, h, "POST", approve, owner.Access, nil, nil, 200)
	checkCount(2)
	session := connect(200)
	if len(session.Peers) != 2 {
		t.Fatal("ordinary member received other requests during VPN startup")
	}
	networkRequest(t, h, "POST", listing, owner.Access, off, nil, 200)
	networkRequest(t, h, "POST", join, guest.Access, map[string]string{"device_id": guest.Device.ID}, nil, 404)
	networkRequest(t, h, "POST", "/devices/"+guest.Device.ID+"/heartbeat", guest.Access, map[string]string{"generation": session.Generation}, nil, 200)
	var entries []gameNetwork
	networkRequest(t, h, "GET", directory, guest.Access, nil, &entries, 200)
	if entries == nil || len(entries) != 0 {
		t.Fatal("unlisted network remained in the directory")
	}
	var count int
	if err := s.db.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE user_id=$1 AND object_id=$2 AND action IN ('network_listed','network_unlisted')`, owner.User.ID, n.ID).Scan(&count); err != nil || count != 2 {
		t.Fatal("listing audit", count, err)
	}
}

func TestGameNetworkSearchAndLimit(t *testing.T) {
	s, h := integrationServer(t)
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	owner := keyAccess(t, h, key, "Owner")
	if _, err := s.db.Exec(context.Background(), `
		WITH inserted AS (
			INSERT INTO networks(id,name,owner_id,subnet,mode,max_members,game_listed)
			SELECT gen_random_uuid(),'Game '||lpad(i::text,2,'0'),$1,('10.77.'||i||'.0/24')::cidr,'approval',32,true
			FROM generate_series(1,55) i RETURNING id,subnet
		)
		INSERT INTO network_members(network_id,device_id,status,virtual_ip)
		SELECT id,$2,'approved',subnet::inet+2 FROM inserted`, owner.User.ID, owner.Device.ID); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		q    string
		want int
	}{{"", 50}, {"gaMe 55", 1}, {"%", 0}, {"_", 0}, {"' OR true --", 0}, {"\\", 0}} {
		var items []gameNetwork
		networkRequest(t, h, "GET", "/game-networks?q="+url.QueryEscape(test.q), owner.Access, nil, &items, 200)
		if len(items) != test.want || (test.q == "" && (items[0].Name != "Game 01" || items[49].Name != "Game 50")) {
			t.Fatalf("search %q returned %d entries or wrong order", test.q, len(items))
		}
	}
	for _, q := range []string{"%00", "%ff", "x&q=y", strings.Repeat("x", 101)} {
		networkRequest(t, h, "GET", "/game-networks?q="+q, owner.Access, nil, nil, 400)
	}
}

func TestDeviceNetworkLimitSerializesCreateAndJoin(t *testing.T) {
	s, h := integrationServer(t)
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	owner := keyAccess(t, h, key, "Owner")
	_, key, _ = ed25519.GenerateKey(rand.Reader)
	guest := keyAccess(t, h, key, "Guest")
	id := guest.Device.ID
	var game model.Network
	networkRequest(t, h, "POST", "/game-networks", owner.Access, map[string]any{
		"name": "Room", "mode": "approval", "game_listed": true, "device_id": owner.Device.ID,
	}, &game, 201)
	if _, err := s.db.Exec(context.Background(), `
		WITH inserted AS (
			INSERT INTO networks(id,name,owner_id,subnet,mode,max_members)
			SELECT gen_random_uuid(),'Pending '||i,$1,('10.78.'||i||'.0/24')::cidr,'approval',32
			FROM generate_series(1,127) i RETURNING id
		)
		INSERT INTO network_members(network_id,device_id,status)
		SELECT id,$2,'pending' FROM inserted`, owner.User.ID, id); err != nil {
		t.Fatal(err)
	}

	// Both requests use different network rows but compete for the last slot
	// on one device. Neither outcome may break the desktop state endpoint.
	device := map[string]string{"device_id": id}
	create := map[string]string{"device_id": id, "name": "Last slot"}
	var status [2]int
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i, path := range []string{"/networks", "/game-networks/" + game.ID + "/join"} {
		body, _ := json.Marshal([]map[string]string{create, device}[i])
		r := httptest.NewRequest("POST", path, strings.NewReader(string(body)))
		r.Header.Set("Authorization", "Bearer "+guest.Access)
		wg.Go(func() {
			<-start
			w := httptest.NewRecorder()
			h.Config.Handler.ServeHTTP(w, r)
			status[i] = w.Code
		})
	}
	close(start)
	wg.Wait()
	if status != [2]int{201, 409} && status != [2]int{409, 202} {
		t.Fatal("only one operation should have claimed the last slot", status)
	}
	var views []model.NetworkView
	networkRequest(t, h, "GET", "/networks/state?device_id="+id, guest.Access, nil, &views, 200)
	if len(views) != 128 {
		t.Fatalf("got %d networks", len(views))
	}
	room := map[string]any{"device_id": id, "name": "New room", "mode": "approval", "game_listed": true}
	networkRequest(t, h, "POST", "/game-networks", guest.Access, room, nil, 409)
	var pending string
	for _, v := range views {
		if v.Network.Status == "pending" {
			pending = "/networks/" + v.Network.ID
			break
		}
	}
	networkRequest(t, h, "POST", pending+"/join", guest.Access, device, nil, 202)
	networkRequest(t, h, "POST", pending+"/leave", guest.Access, device, nil, 200)
	networkRequest(t, h, "POST", "/game-networks", guest.Access, room, nil, 201)
}
