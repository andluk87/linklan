package uibridge

import (
	"log/slog"
	"strings"
	"testing"

	"linklan/internal/diagnostics"
	"linklan/internal/model"
)

func TestShareableReport(t *testing.T) {
	journal := diagnostics.New(t.TempDir())
	logger := slog.New(slog.NewJSONHandler(journal, nil))
	logger.Info("vpn_reconnected")
	store := fixtureStore()
	store.Data.Server = "https://private.example"
	store.Data.DeviceName = "SensitiveName"
	store.Data.ViewerBook = "SensitivePath"
	c := &Controller{store: store, activeID: "hiddenID", opts: Options{Journal: journal}, views: []model.NetworkView{
		{Network: model.Network{ID: "hiddenID", Name: "SensitiveName"}, Peers: []model.Peer{{ID: "hiddenID2", Name: "SensitivePeer", Online: true, IP: "10.32.0.83"}}},
	}}
	result, err := c.Handle("diagnostics", nil)
	if err != nil {
		t.Fatal(err)
	}
	text := result.(string)
	for _, s := range []string{"Sensitive", "hiddenID", "10.32.", "private.example", "SECRET_", "PINNED_KEY"} {
		if strings.Contains(text, s) {
			t.Fatal("included private field", s)
		}
	}
	if !strings.Contains(text, "vpn_reconnected") || !strings.Contains(text, "online=1") {
		t.Fatal("missing counters or journal")
	}
	c.opts.Preview = true
	if v, err := c.Handle("diagnostics", nil); err != nil || v != "LinkLAN "+model.Version+"\nOffline preview\n" {
		t.Fatal("preview exposed profile")
	}
}
