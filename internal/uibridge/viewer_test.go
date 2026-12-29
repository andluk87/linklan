package uibridge

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"linklan/internal/model"
	"linklan/internal/tunnel"
)

func TestViewerPortLocalProfileAndServerSwitch(t *testing.T) {
	store := fixtureStore()
	server := func() *tunnel.API {
		t.Helper()
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			t.Error("viewer settings triggered a network request")
			w.WriteHeader(500)
		}))
		t.Cleanup(s.Close)
		a, err := tunnel.NewDeviceAPI(store, s.URL)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	first, second := server(), server()
	peer := model.Peer{ID: "peer", Name: "Duplicate", IP: "10.1.1.2", Status: "approved"}
	other := peer
	other.ID = "other"
	c := &Controller{store: store, api: first, deviceID: "self", views: []model.NetworkView{
		{Network: model.Network{ID: "n", Status: "approved"}, Peers: []model.Peer{peer, other}},
		{Network: model.Network{ID: "n2", Status: "approved"}, Peers: []model.Peer{peer}},
	}}
	set := func(port int) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"networkId": "n", "peerId": "peer", "port": port})
		before := c.revision
		reply, err := c.Handle("viewer-port", raw)
		if err != nil {
			t.Fatal(err)
		}
		state := reply.(State)
		if state.Revision <= before || state.Networks[0].Peers[0].ViewerPort != port || state.Networks[0].Peers[1].ViewerPort != 0 || state.Networks[1].Peers[0].ViewerPort != port {
			t.Fatal("manual port did not follow only the selected peer")
		}
		data, _ := json.Marshal(state)
		if strings.Contains(string(data), "viewer_ports") || strings.Contains(string(data), "viewerPort") != (port != 0) {
			t.Fatal("unexpected public port data")
		}
	}
	set(65535)
	c.api = second
	if c.State().Networks[0].Peers[0].ViewerPort != 0 {
		t.Fatal("port leaked across servers")
	}
	set(1)
	c.api = first
	if c.State().Networks[0].Peers[0].ViewerPort != 65535 {
		t.Fatal("previous server lost its port")
	}
	set(0)
	if _, exists := first.Profile().ViewerPorts["peer"]; exists || second.Profile().ViewerPorts["peer"] != 1 {
		t.Fatal("reset affected the wrong profile")
	}
}

func TestViewerPortValidationAndPreview(t *testing.T) {
	store := fixtureStore()
	c := New(store, Options{Preview: true})
	defer c.Close()
	request := func(network, peer string, port any) error {
		raw, _ := json.Marshal(map[string]any{"networkId": network, "peerId": peer, "port": port})
		_, err := c.Handle("viewer-port", raw)
		return err
	}
	const network, peer = "preview-1", "peer-1-0"
	if err := request(network, peer, 5901); err != nil {
		t.Fatal(err)
	}
	before := c.revision
	for _, invalid := range []any{-1, 65536, 1.5, "4899", nil} {
		if request(network, peer, invalid) == nil {
			t.Fatal("invalid port accepted", invalid)
		}
	}
	if _, err := c.Handle("viewer-port", json.RawMessage(`{"networkId":"preview-1","peerId":"peer-1-0"}`)); err == nil {
		t.Fatal("missing port treated as reset")
	}
	if request("preview-0", peer, 0) == nil || request(network, "missing", 0) == nil || request(network, c.deviceID, 0) == nil {
		t.Fatal("foreign peer accepted")
	}
	c.views[1].Peers[0].Status = "pending"
	if request(network, peer, 0) == nil || c.State().Networks[1].Peers[0].ViewerPort != 0 {
		t.Fatal("pending peer exposed viewer settings")
	}
	c.views[1].Peers[0].Status = "approved"
	c.views[1].Network.Blocked = true
	if request(network, peer, 0) == nil || c.State().Networks[1].Peers[0].ViewerPort != 0 {
		t.Fatal("blocked network exposed viewer settings")
	}
	c.views[1].Network.Blocked = false
	store.Save = func(tunnel.Config) error { return io.ErrClosedPipe }
	if request(network, peer, 0) == nil || c.revision != before || c.State().Networks[1].Peers[0].ViewerPort != 5901 {
		t.Fatal("failed write changed viewer settings")
	}
}

func TestViewerBookLocalWindowsPaths(t *testing.T) {
	store := fixtureStore()
	c := New(store, Options{Preview: true})
	defer c.Close()
	save := func(path string) error {
		t.Helper()
		raw, _ := json.Marshal(map[string]string{"viewerBook": path})
		result, err := c.Handle("settings", raw)
		if err == nil && (result.(State).Settings.ViewerBook != path || store.Snapshot().ViewerBook != path) {
			t.Fatal("viewerBook did not round-trip")
		}
		return err
	}
	const book = `d:\Папка с пробелами\Сеть.RpB`
	for _, path := range []string{`C:\radmin.rpb`, book} {
		if err := save(path); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{
		`\\host\share\radmin.rpb`, `\\?\C:\radmin.rpb`, `\\.\NUL.rpb`, `C:\dir:extra\radmin.rpb`,
		`C:\book.rpb:stream.rpb`, `C:\..\book.rpb`, `C:\folder.\book.rpb`, `D:\\\book.rpb`,
		`C:\book.rpb.exe`, `C:\.rpb`, `C:\NUL.rpb`, `C:\com2.rpb`, `D:\LPT¹.rpb`,
		`C:\*.rpb`, `C:\file?.rpb`, `D:/dir/book.rpb`, `C:book.rpb`, `D`, "C:\\bad\nname.rpb",
	} {
		if save(path) == nil || c.State().Settings.ViewerBook != book {
			t.Errorf("invalid book accepted: %q", path)
		}
	}
	if _, err := c.Handle("settings", json.RawMessage(`{"theme":"dark"}`)); err != nil || c.State().Settings.ViewerBook != book {
		t.Fatal("an unrelated preference reset the book")
	}
	if err := save(""); err != nil {
		t.Fatal(err)
	}
}
