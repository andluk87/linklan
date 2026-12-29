package backend

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"

	"linklan/internal/model"
)

func TestGameNetworkPublicationAndAdminRestrictions(t *testing.T) {
	s, h := integrationServer(t)
	s.cfg.AdminToken = strings.Repeat("test-admin-secret", 4)
	admin := s.cfg.AdminToken
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	owner := keyAccess(t, h, key, "Owner")
	_, key, _ = ed25519.GenerateKey(rand.Reader)
	guest := keyAccess(t, h, key, "Guest")
	checkDirectory := func(want int) {
		t.Helper()
		var entries []gameNetwork
		networkRequest(t, h, "GET", "/game-networks", guest.Access, nil, &entries, 200)
		if len(entries) != want {
			t.Fatalf("got %d listed networks, want %d", len(entries), want)
		}
	}
	publish := map[string]bool{"game_listed": true}
	var n model.Network
	for _, mode := range []string{"private", "invite", "approval"} {
		networkRequest(t, h, "POST", "/networks", owner.Access, map[string]string{
			"mode": mode, "name": mode, "device_id": owner.Device.ID,
		}, &n, 201)
		if n.GameListed {
			t.Fatal("regular create opted in to directory")
		}
		networkRequest(t, h, "POST", "/game-networks/"+n.ID+"/join", guest.Access, map[string]string{"device_id": guest.Device.ID}, nil, 404)
		if mode != "approval" {
			networkRequest(t, h, "POST", "/networks/"+n.ID+"/listing", owner.Access, publish, nil, 403)
		}
	}
	checkDirectory(0)
	path := "/networks/" + n.ID
	listing := path + "/listing"
	var invite struct{ Token string }
	inviteBody := map[string]any{"network_id": n.ID, "uses": 1}
	networkRequest(t, h, "POST", "/invite", owner.Access, inviteBody, &invite, 201)
	networkRequest(t, h, "POST", listing, owner.Access, publish, nil, 200)
	checkDirectory(1)
	networkRequest(t, h, "POST", "/invite", owner.Access, inviteBody, nil, 403)
	join := map[string]string{"device_id": guest.Device.ID, "token": invite.Token}
	networkRequest(t, h, "POST", path+"/join", guest.Access, join, nil, 202)
	networkRequest(t, h, "GET", "/invite/"+invite.Token, guest.Access, nil, nil, 200)
	networkRequest(t, h, "POST", listing, owner.Access, map[string]bool{"game_listed": false}, nil, 200)
	networkRequest(t, h, "POST", path+"/join", guest.Access, join, nil, 200)
	networkRequest(t, h, "POST", listing, owner.Access, publish, nil, 200)
	networkRequest(t, h, "POST", path+"/password", owner.Access, map[string]string{"password": "do not change mode"}, nil, 403)
	for _, mode := range []string{"private", "approval"} {
		networkRequest(t, h, "POST", "/admin/manage", admin, map[string]string{"kind": "network", "id": n.ID, "action": "mode", "mode": mode}, nil, 200)
		checkDirectory(0)
	}
	networkRequest(t, h, "POST", listing, owner.Access, publish, nil, 200)
	for _, blocked := range []bool{true, false} {
		networkRequest(t, h, "POST", "/admin/block", admin, map[string]any{"kind": "network", "id": n.ID, "blocked": blocked}, nil, 200)
		checkDirectory(0)
		if blocked {
			networkRequest(t, h, "POST", listing, owner.Access, publish, nil, 403)
			networkRequest(t, h, "POST", path+"/rename", owner.Access, map[string]string{"name": "Blocked"}, nil, 403)
		}
	}
	networkRequest(t, h, "POST", listing, owner.Access, publish, nil, 200)
	networkRequest(t, h, "POST", "/admin/manage", admin, map[string]string{"kind": "network", "id": n.ID, "action": "owner", "owner": guest.User.ID}, nil, 200)
	checkDirectory(0)
	networkRequest(t, h, "POST", listing, owner.Access, publish, nil, 403)
	networkRequest(t, h, "POST", "/admin/settings", admin, map[string]bool{"maintenance": true}, nil, 200)
	networkRequest(t, h, "POST", "/auth/register", "", nil, nil, 503)
	networkRequest(t, h, "POST", path+"/join", guest.Access, join, nil, 503)
	networkRequest(t, h, "POST", "/game-networks/"+n.ID+"/join", guest.Access, join, nil, 503)
	networkRequest(t, h, "POST", "/game-networks", owner.Access, map[string]any{
		"device_id": owner.Device.ID, "name": "Maintenance", "mode": "approval", "game_listed": true,
	}, nil, 503)
}

func TestNetworkOwnerRenameAndPassword(t *testing.T) {
	s, h := integrationServer(t)
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	owner := keyAccess(t, h, key, "Owner")
	_, key, _ = ed25519.GenerateKey(rand.Reader)
	guest := keyAccess(t, h, key, "Guest")
	old, next := "old network password", "replacement password"
	var n model.Network
	networkRequest(t, h, "POST", "/networks", owner.Access, map[string]string{
		"device_id": owner.Device.ID, "name": "Friends", "mode": "password", "password": old,
	}, &n, 201)
	networkRequest(t, h, "POST", "/networks", owner.Access, map[string]string{"device_id": owner.Device.ID, "name": "Other"}, nil, 201)
	path := "/networks/" + n.ID
	name := map[string]string{"name": " New name "}
	change := map[string]string{"password": next}
	networkRequest(t, h, "POST", path+"/listing", owner.Access, map[string]bool{"game_listed": true}, nil, 403)
	networkRequest(t, h, "POST", path+"/rename", guest.Access, name, nil, 403)
	networkRequest(t, h, "POST", path+"/password", guest.Access, change, nil, 403)
	networkRequest(t, h, "POST", path+"/password", owner.Access, map[string]string{"password": "short"}, nil, 400)
	networkRequest(t, h, "POST", path+"/rename", owner.Access, map[string]string{"name": "OTHER"}, nil, 409)
	for _, invalid := range []string{" ", "line\nbreak", strings.Repeat("я", 51)} {
		networkRequest(t, h, "POST", path+"/rename", owner.Access, map[string]string{"name": invalid}, nil, 400)
	}
	networkRequest(t, h, "POST", path+"/rename", owner.Access, name, nil, 200)
	networkRequest(t, h, "POST", path+"/password", owner.Access, change, nil, 200)
	join := map[string]string{"device_id": guest.Device.ID, "password": old}
	networkRequest(t, h, "POST", path+"/join", guest.Access, join, nil, 403)
	join["password"] = next
	var joined model.Network
	networkRequest(t, h, "POST", "/networks/New%20name/join", guest.Access, join, &joined, 200)
	if joined.ID != n.ID || joined.Name != "New name" || joined.Mode != "password" || joined.Status != "approved" || joined.GameListed {
		t.Fatal("owner edits changed network identity, access mode or visibility")
	}
	var changes, leaks int
	if err := s.db.QueryRow(context.Background(), `
		SELECT count(*) FILTER (WHERE user_id=$1 AND object_id=$2 AND action IN ('network_password_changed','network_renamed')),
		       count(*) FILTER (WHERE strpos(action||object_id,$3)>0 OR strpos(action||object_id,$4)>0)
		FROM audit_log`, owner.User.ID, n.ID, old, next).Scan(&changes, &leaks); err != nil || changes != 2 || leaks != 0 {
		t.Fatal("network audit", changes, leaks, err)
	}
	s.cfg.AdminToken = strings.Repeat("test-admin-secret", 4)
	networkRequest(t, h, "POST", "/admin/block", s.cfg.AdminToken, map[string]any{"kind": "network", "id": n.ID, "blocked": true}, nil, 200)
	networkRequest(t, h, "POST", path+"/password", owner.Access, change, nil, 403)
}
