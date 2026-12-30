package tunnel

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"linklan/internal/model"
	"linklan/internal/protocol"
)

type testHTTP func(*http.Request) (*http.Response, error)

func (f testHTTP) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
func reply(code int, content string) (*http.Response, error) {
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(content))}, nil
}

func maintenanceFixture(t *testing.T, handler testHTTP) *Engine {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	a, err := NewDeviceAPI(&Store{}, "http://127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	a.access, a.expires = "old", time.Now().Add(time.Hour)
	a.http = &http.Client{Transport: handler}
	e := &Engine{ctx: ctx, cancel: cancel, api: a, started: time.Now(), lastSync: time.Now(),
		conn: &net.UDPConn{}, relay: &net.UDPAddr{}, stun: &net.UDPAddr{}, wake: make(chan struct{}, 1)}
	t.Cleanup(func() { cancel(); e.wg.Wait() })
	return e
}

func TestSlowHTTPDoesNotBlockHeartbeatOrExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		e := maintenanceFixture(t, func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/members") {
				<-r.Context().Done()
				return nil, r.Context().Err()
			}
			if !strings.HasSuffix(r.URL.Path, "/heartbeat") {
				t.Errorf("unexpected route %s", r.URL.Path)
			}
			switch calls.Add(1) {
			case 1:
				return reply(503, "{}")
			case 2:
				return reply(200, "{}")
			default:
				return reply(409, "{}")
			}
		})
		e.self, e.network = protocol.ID{1}, protocol.ID{11}
		streamPeer(t, e)
		e.relayReady = true
		e.wg.Go(e.keepAlive)
		e.wg.Go(e.maintain)
		e.wg.Go(e.heartbeat)
		synctest.Wait()
		// Expiring membership must not depend on the stalled HTTP request.
		time.Sleep(11 * time.Second)
		synctest.Wait()
		e.mu.Lock()
		probesActive := e.relaySequence >= 5 && len(e.stunTransaction) > 0
		e.mu.Unlock()
		if !probesActive {
			t.Fatal("blocked HTTP request stopped UDP probes or STUN")
		}
		time.Sleep(membershipTTL - 11*time.Second)
		synctest.Wait()
		e.mu.Lock()
		paused := e.syncPaused && len(e.peers) == 0 && e.relayReady
		e.mu.Unlock()
		if !paused {
			t.Fatal("traffic not paused independently of transport")
		}
		time.Sleep(16 * time.Second)
		synctest.Wait()
		if e.ctx.Err() != nil || calls.Load() != 1 {
			t.Fatal("heartbeat stalled or transient 503 terminated the session")
		}
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if e.ctx.Err() != nil || calls.Load() != 2 {
			t.Fatal("heartbeat failed to retry")
		}
		time.Sleep(45 * time.Second)
		synctest.Wait()
		if e.ctx.Err() == nil || calls.Load() != 3 {
			t.Fatal("confirmed replacement did not stop old session")
		}
	})
}

func TestMembershipRestorationDoesNotWaitForRelay(t *testing.T) {
	status := 503
	e := maintenanceFixture(t, func(r *http.Request) (*http.Response, error) {
		return reply(status, "[{\"id\":\""+(protocol.ID{}).String()+"\",\"status\":\"approved\"}]")
	})
	e.relayReady = true
	e.syncPeers()
	if e.ctx.Err() != nil {
		t.Fatal("transient error cancelled session")
	}
	e.checkMembership(e.lastSync.Add(membershipTTL))
	status = 200
	e.syncPeers()
	if e.syncPaused || !e.relayReady || e.errorText != "" || e.ctx.Err() != nil {
		t.Fatal("valid membership failed to resume")
	}
	status = 403
	e.syncPeers()
	if e.ctx.Err() == nil {
		t.Fatal("access denial did not cancel session")
	}
}

func TestParallelUnauthorizedCallsShareRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		held := make(chan struct{})
		release := make(chan struct{})
		var refresh atomic.Int32
		var calls atomic.Int32
		e := maintenanceFixture(t, func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/auth/refresh") {
				refresh.Add(1)
				return reply(200, "{\"access_token\":\"new\",\"refresh_token\":\"rotated\"}")
			}
			if r.Header.Get("Authorization") == "Bearer old" {
				if calls.Add(1) == 2 {
					close(held)
				}
				<-release
				return reply(401, "{}")
			}
			return reply(200, "{}")
		})
		if err := e.api.putProfile(func(p *Profile) { p.Refresh = "initial" }); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			e.wg.Go(func() {
				if err := e.api.Call(e.ctx, "GET", "/test", nil, nil); err != nil {
					t.Error(err)
				}
			})
		}
		synctest.Wait()
		select {
		case <-held:
		default:
			close(release)
			t.Fatal("requests were serialized")
		}
		close(release)
		e.wg.Wait()
		if refresh.Load() != 1 || e.api.Profile().Refresh != "rotated" {
			t.Fatal("concurrent renewal reused a refresh token")
		}
		if err := e.api.authLock.Acquire(t.Context(), 1); err != nil {
			t.Fatal(err)
		}
		defer e.api.authLock.Release(1)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if _, err := e.api.Token(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("cancellation lost waiting for credentials")
		}
	})
}

type renewableNIC struct{ reads, closed atomic.Int32 }

func (a *renewableNIC) Read([]byte) (int, error) { panic("must use cancellable reader") }
func (a *renewableNIC) ReadContext(ctx context.Context, _ []byte) (int, error) {
	if a.reads.Add(1) > 1 {
		panic("two adapter readers")
	}
	defer a.reads.Add(-1)
	<-ctx.Done()
	return 0, ctx.Err()
}
func (a *renewableNIC) Close() error       { a.closed.Add(1); return nil }
func (a *renewableNIC) Write([]byte) error { return nil }

func TestRenewalDeadlineDuringControlOutage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := maintenanceFixture(t, nil)
		e.started = time.Now().Add(-sessionLifetime + time.Minute)
		e.wg.Go(e.keepAlive)
		time.Sleep(59 * time.Second)
		synctest.Wait()
		if e.ctx.Err() != nil {
			t.Fatal("session ended before the six-hour limit")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if !e.rotationDue || e.ctx.Err() == nil {
			t.Fatal("scheduled rotation postponed by outage")
		}
	})
}

func TestScheduledRenewalRetainsOnlyUnchangedAdapter(t *testing.T) {
	for _, change := range []bool{false, true} {
		t.Run(map[bool]string{false: "same", true: "reassigned"}[change], func(t *testing.T) {
			device := "10000000-0000-4000-8000-000000000001"
			network := model.Network{ID: "10000000-0000-4000-8000-000000000002", IP: "10.32.0.2", Subnet: "10.32.0.0/24", Status: "approved"}
			var starts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/challenge"):
					json.NewEncoder(w).Encode(map[string]string{"challenge": "example"})
				case r.Method == "DELETE":
					w.WriteHeader(200)
				case strings.HasSuffix(r.URL.Path, "/session"):
					n := network
					count := starts.Add(1)
					if change && count > 1 {
						n.IP = "10.32.0.9"
					}
					json.NewEncoder(w).Encode(model.TunnelSession{Network: n, Generation: "generation-" + string(rune('0'+count)), RelayAddress: "127.0.0.1:1", STUNAddress: "127.0.0.1:2", RelayKey: base64.RawURLEncoding.EncodeToString(make([]byte, 32))})
				case strings.HasSuffix(r.URL.Path, "/members"):
					json.NewEncoder(w).Encode([]model.Peer{{ID: device, IP: network.IP, Status: "approved"}})
				default:
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			api, err := NewDeviceAPI(&Store{}, server.URL)
			if err != nil {
				t.Fatal(err)
			}
			_, key, _ := ed25519.GenerateKey(rand.Reader)
			if err = api.putProfile(func(p *Profile) { p.DeviceID = device; p.PrivateKey = base64.RawStdEncoding.EncodeToString(key) }); err != nil {
				t.Fatal(err)
			}
			api.access, api.expires = "active", time.Now().Add(time.Hour)
			nic := &renewableNIC{}
			old, err := Start(t.Context(), api, network.ID, func(model.Network) (Adapter, error) { return nic, nil }, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer old.Close()
			old.mu.Lock()
			old.rotationDue = true
			old.cancel()
			old.mu.Unlock()
			next, err := old.Renew(t.Context())
			old.Close()
			if change {
				if next != nil || err == nil || nic.closed.Load() != 1 {
					t.Fatal("stale network reused adapter or leaked it")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if next == nil {
				t.Fatal("no successor")
			}
			defer next.Close()
			if starts.Load() != 2 || next.private == old.private || next.session.Generation == old.session.Generation ||
				next.adapter != nic || nic.closed.Load() != 0 || next.ctx.Err() != nil {
				t.Fatal("rotation did not retain the interface with a fresh session")
			}
			next.Close()
			if nic.closed.Load() != 1 || nic.reads.Load() != 0 {
				t.Fatal("adapter lifecycle error")
			}
		})
	}
}
