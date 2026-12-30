package backend

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
	"linklan/internal/model"
)

func TestAdminLogsArePrivateAndContainOnlyDiagnosticFields(t *testing.T) {
	m := miniredis.RunT(t)
	rc := redis.NewClient(&redis.Options{Addr: m.Addr()})
	defer rc.Close()
	s := &Server{redis: rc}
	router := s.Router()
	token := strings.Repeat("secret-admin-token", 3)
	call := func(method, path, bearer string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(`{"password":"secret-password","name":"secret-name"}`))
		r.RemoteAddr = "192.0.2.77:45678"
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("got status %d, want %d with no-store", w.Code, want)
		}
		if want == 401 && strings.Contains(w.Body.String(), "events") {
			t.Fatal("unauthorized diagnostic export")
		}
		return w.Body.String()
	}
	const logs = "/admin/logs"
	call("GET", logs, token, 401) // Disabled when no admin token is configured.
	s.cfg.AdminToken = token
	call("GET", logs, "", 401)
	call("GET", logs, "secret-wrong-token", 401)
	call("GET", "/invite/secret-invite?token=secret-query", "secret-user-token", 401)
	call("POST", "/devices/secret-device/heartbeat", "secret-user-token", 401)
	if err := m.Set("relay:stats", `{"online":2,"packets":4,"bytes":10,"dropped":1,"updated_at":"2026-01-01T04:30:00+03:00","address":"secret-address","unexpected":"secret-extra"}`); err != nil {
		t.Fatal(err)
	}
	raw := call("GET", logs, token, 200)
	if strings.Contains(raw, "secret-") || strings.Contains(raw, "192.0.2.77") {
		t.Fatal("sensitive request or relay metadata in log")
	}
	var report diagnosticReport
	if err := json.Unmarshal([]byte(raw), &report); err != nil {
		t.Fatal(err)
	}
	if report.Capacity != 300 || report.Version != model.Version || report.GeneratedAt.IsZero() || report.GeneratedAt.Location() != time.UTC {
		t.Fatal("invalid diagnostic metadata")
	}
	if report.Relay == nil || report.Relay.Online != 2 || report.Relay.Dropped != 1 || report.Relay.UpdatedAt.Location() != time.UTC {
		t.Fatal("missing or invalid relay counters")
	}
	if len(report.Events) != 5 || report.Events[0].Action != "POST /devices/{id}/heartbeat" || report.Events[1].Action != "GET /invite/{token}" {
		t.Fatal("expected most recent, templated routes first")
	}
	for _, event := range report.Events {
		if event.Event != "auth_rejected" || event.Status != 401 || event.Time.IsZero() || event.Time.Location() != time.UTC {
			t.Fatal("invalid rejection event")
		}
	}
	m.Del("relay:stats")
	if raw := call("GET", logs, token, 200); strings.Contains(raw, `"relay"`) || len(s.diagnostics.snapshot()) != 5 {
		t.Fatal("export must work without relay stats and not log itself")
	}
}

func TestDiagnosticLogBoundedAndNewestFirst(t *testing.T) {
	var log diagnosticLog
	for i := 0; i < 2*diagnosticCapacity+1; i++ {
		log.add("GET /me", 400+i%17, "request_rejected")
	}
	events := log.snapshot()
	log.add("GET /ws", 101, "ws_opened")
	if len(events) != diagnosticCapacity {
		t.Fatalf("wrong ring size: %d", len(events))
	}
	for i, event := range events {
		if event.Status != 400+(2*diagnosticCapacity-i)%17 {
			t.Fatalf("snapshot order or contents changed at index %d", i)
		}
	}
}

func TestAdminLogsWebSocketLifecycle(t *testing.T) {
	s, h := integrationServer(t)
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	access := keyAccess(t, h, key, "Test PC")
	headers := http.Header{"Authorization": {"Bearer " + access.Access}}
	ws, _, err := websocket.DefaultDialer.DialContext(t.Context(), "ws"+strings.TrimPrefix(h.URL, "http")+"/ws", headers)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, _, err := ws.ReadMessage(); err != nil {
		t.Fatal(err)
	}
	ws.Close()
	for until := time.Now().Add(3 * time.Second); time.Now().Before(until); {
		events := s.diagnostics.snapshot()
		if len(events) == 2 && events[0].Event == "ws_closed" && events[1].Event == "ws_opened" &&
			events[0].Action == "GET /ws" && events[1].Action == "GET /ws" && events[0].Status == 101 && events[1].Status == 101 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("missing websocket lifecycle events")
}
