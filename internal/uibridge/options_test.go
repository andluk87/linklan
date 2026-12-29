package uibridge

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestProxyProfileRoundtrip(t *testing.T) {
	store := fixtureStore()
	c := New(store, Options{Preview: true})
	defer c.Close()
	save := func(body string) error {
		result, err := c.Handle("proxy", json.RawMessage(body))
		if data, _ := json.Marshal(result); strings.Contains(string(data), "proxy-secret") {
			t.Fatal("proxy credentials leaked to UI")
		}
		return err
	}
	if err := save(`{"enabled":true,"host":"my.proxy","port":8080,"user":"account","password":"proxy-secret"}`); err != nil {
		t.Fatal(err)
	}
	prev := store.Snapshot().Proxy
	if prev.Password != "proxy-secret" || !c.State().Settings.ProxyPasswordSaved {
		t.Fatal("proxy not saved")
	}
	for _, input := range []string{
		`{"enabled":true,"host":"other.proxy","port":8080,"user":"account"}`,
		`{"enabled":true,"host":"user:pwd@proxy","port":8080}`,
		`{"enabled":true,"host":"https://my.proxy","port":8080}`,
		`{"enabled":true,"host":"my.proxy","port":65536}`,
		`{"enabled":true,"host":"my.proxy","port":8080,"password":"wrong"}`,
		`{}`,
	} {
		if save(input) == nil || store.Snapshot().Proxy != prev {
			t.Fatalf("invalid configuration saved: %s", input)
		}
	}
	if err := save(`{"enabled":true,"host":"my.proxy","port":8080,"user":"account","password":null}`); err != nil || store.Snapshot().Proxy != prev {
		t.Fatal("empty edit did not preserve password")
	}
	if err := save(`{"enabled":false}`); err != nil || store.Snapshot().Proxy.Password != "" || c.State().Settings.ProxyHost != "" {
		t.Fatal("disabled proxy retained password")
	}
}
func TestUpdateCheckIsOptInAndUsesOnlyStableVersions(t *testing.T) {
	c := New(fixtureStore(), Options{Preview: true})
	defer c.Close()
	if c.State().Settings.CheckUpdates {
		t.Fatal("unexpected automatic GitHub request")
	}
	if _, err := c.Handle("settings", json.RawMessage(`{"checkUpdates":true}`)); err != nil || !c.State().Settings.CheckUpdates {
		t.Fatal("check preference not saved")
	}
	if _, err := c.Handle("check-updates", nil); err != nil {
		t.Fatal(err)
	}
	if update, err := decodeRelease(strings.NewReader(`{"tag_name":"v9.1.0","html_url":"ignored"}`)); err != nil || !update.Newer || update.Version != "9.1.0" {
		t.Fatal(update, err)
	}
	if update, err := decodeRelease(strings.NewReader(`{"tag_name":"v0.1.0"}`)); err != nil || update.Newer {
		t.Fatal("older release suggested")
	}
	for _, body := range []string{`{"tag_name":"v1.0.0","draft":true}`, `{"tag_name":"v3.0.0","prerelease":true}`, `{"tag_name":"v1.2.3/other"}`, `{}`} {
		if _, err := decodeRelease(strings.NewReader(body)); err == nil {
			t.Fatalf("accepted invalid release %s", body)
		}
	}
}
