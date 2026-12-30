package uibridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"linklan/internal/model"
	"linklan/internal/tunnel"
)

func TestLateTunnelResultsCannotReplaceOrCancelNewNetwork(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	current := &tunnel.Engine{}
	c := &Controller{engine: current, connectSerial: 9, activeID: "new", wanted: true, connectCancel: cancel}
	for _, status := range []int{503, 401, 403} {
		err := tunnel.APIError{Status: status, Message: "obsolete"}
		if c.scheduleRetry(ctx, 8, err, 0, time.Second) || c.publishEngine(ctx, 8, &tunnel.Engine{}) {
			t.Fatal("obsolete session accepted")
		}
	}
	if ctx.Err() != nil || c.engine != current || c.activeID != "new" || !c.wanted || c.revision != 0 || c.lastError != "" {
		t.Fatal("old result changed the new connection")
	}
	cancel()
	if c.scheduleRetry(ctx, 9, nil, time.Minute, time.Second) || c.publishEngine(ctx, 9, &tunnel.Engine{}) {
		t.Fatal("cancelled connection restarted")
	}
}

func TestRetryRecoveryAndWrappedRefusal(t *testing.T) {
	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(old)
	for _, status := range []int{401, 403} {
		ctx, cancel := context.WithCancel(t.Context())
		c := &Controller{store: fixtureStore(), wanted: true, activeID: "private-name", connectCancel: cancel}
		const secret = "https://private-host/invite/PRIVATE_TOKEN"
		err := fmt.Errorf("session: %w", tunnel.APIError{Status: 503, Message: secret})
		if !c.scheduleRetry(ctx, 0, err, time.Minute, 2*time.Second) || !c.reconnecting || !c.wanted || c.lastError != "" || ctx.Err() != nil {
			t.Fatal("temporary outage disabled recovery")
		}
		if !c.publishEngine(ctx, 0, &tunnel.Engine{}) || c.reconnecting || !c.wanted || c.lastError != "" {
			t.Fatal("successful retry did not restore online state")
		}
		next := &tunnel.Engine{}
		if !c.publishEngine(ctx, 0, next) || c.engine != next || c.reconnecting || !c.wanted {
			t.Fatal("renewal changed connection state")
		}
		err = fmt.Errorf("session: %w", tunnel.APIError{Status: status, Message: secret})
		if c.scheduleRetry(ctx, 0, err, 0, time.Second) || c.wanted || c.reconnecting || c.engine != nil || c.lastError == "" || ctx.Err() == nil {
			t.Fatal("final refusal kept the connection alive")
		}
		cancel()
	}
	for _, s := range []string{"private-host", "private-name", "PRIVATE_TOKEN"} {
		if strings.Contains(log.String(), s) {
			t.Fatal("sensitive connection details in log")
		}
	}
	if !strings.Contains(log.String(), "session_ms=60000 retry_ms=2000 status=503") || strings.Count(log.String(), "vpn_reconnected") != 2 {
		t.Fatal("missing recovery details or spurious reconnection on rotation")
	}
}

// The test server rejects tunnel setup before any adapter can be created.
type retryServer struct {
	logins, loginStatus, stateStatus, starts atomic.Int32
	blocked                                  atomic.Bool
}

const retryNetwork = "00000000-0000-4000-8000-000000000001"

func (s *retryServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	fail := func(status int32) {
		w.WriteHeader(int(status))
		json.NewEncoder(w).Encode(map[string]string{"error": "failed"})
	}
	switch r.URL.Path {
	case "/api/auth/device/challenge":
		s.logins.Add(1)
		if status := s.loginStatus.Load(); status != 0 {
			fail(status)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"challenge": strings.Repeat("c", 43)})
	case "/api/auth/device":
		var body struct {
			Public string `json:"public_key"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		json.NewEncoder(w).Encode(model.DeviceAccess{
			Tokens: model.Tokens{Access: "token", Refresh: "refresh", User: model.User{ID: "owner"}},
			Device: model.Device{ID: "00000000-0000-4000-8000-000000000002", PublicKey: body.Public, UserID: "owner"},
		})
	case "/api/networks/state":
		if status := s.stateStatus.Load(); status != 0 {
			fail(status)
			return
		}
		json.NewEncoder(w).Encode([]model.NetworkView{{Network: model.Network{ID: retryNetwork, Status: "approved", Blocked: s.blocked.Load()}}})
	default:
		if s.starts.Add(1) == 1 {
			fail(503)
		} else {
			fail(403)
		}
	}
}

func retryFixture(t *testing.T) (*Controller, *retryServer) {
	s := &retryServer{}
	server := httptest.NewServer(s)
	t.Cleanup(server.Close)
	ctx, cancel := context.WithCancel(t.Context())
	store := fixtureStore()
	store.Data.Server = server.URL
	c := &Controller{ctx: ctx, cancel: cancel, store: store}
	t.Cleanup(c.Close)
	return c, s
}

func TestLoginAndStartRetryThenStopOnRefusal(t *testing.T) {
	c, s := retryFixture(t)
	s.loginStatus.Store(503)
	c.syncServer(true)
	if c.State().APIReady || c.State().Error == "" {
		t.Fatal("failed login reported as ready")
	}
	s.loginStatus.Store(0)
	c.syncServer(true)
	if !c.State().APIReady || c.State().Error != "" {
		t.Fatal("login was not retried")
	}
	if err := c.connect(retryNetwork); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(6 * time.Second)
	retrying := false
	for c.State().Wanted && time.Now().Before(deadline) {
		retrying = retrying || c.State().Reconnecting
		time.Sleep(10 * time.Millisecond)
	}
	if !retrying || s.starts.Load() != 2 || c.State().Wanted || c.State().Error == "" {
		t.Fatalf("unexpected start sequence: starts=%d retrying=%t error=%q", s.starts.Load(), retrying, c.State().Error)
	}
}

func TestLoginRefusalStopsAutomaticAttempts(t *testing.T) {
	c, s := retryFixture(t)
	s.loginStatus.Store(403)
	c.syncServer(true)
	s.loginStatus.Store(0)
	c.syncServer(true)
	if s.logins.Load() != 1 || c.State().APIReady {
		t.Fatal("retry after definitive refusal")
	}
	if err := c.attach(t.Context(), c.store.Snapshot().Server, "PC"); err != nil || !c.State().APIReady {
		t.Fatalf("manual login blocked: %v", err)
	}
}

func TestBackgroundSyncRespectsOnlyConfirmedRevocation(t *testing.T) {
	c, s := retryFixture(t)
	c.syncServer(true)
	if !c.State().APIReady {
		t.Fatal("login failed")
	}
	c.activeID, c.wanted, c.store.Data.AutoConnect = retryNetwork, true, true
	for _, status := range []int32{503, 403} {
		s.stateStatus.Store(status)
		c.syncServer(false)
		state := c.State()
		if !state.Wanted || state.Error != "" || !state.Settings.AutoConnect || len(state.Networks) != 1 {
			t.Fatal("background request failure changed the active connection")
		}
	}
	s.stateStatus.Store(0)
	s.blocked.Store(true)
	c.syncServer(false)
	if state := c.State(); state.Wanted || state.Settings.AutoConnect || state.Error != errAccessLost.Error() {
		t.Fatal("confirmed network block was ignored")
	}
}
