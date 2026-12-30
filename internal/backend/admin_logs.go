package backend

import (
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"linklan/internal/model"
)

const diagnosticCapacity = 300

// Keep only route templates and fixed event codes. Never retain a request,
// response, concrete path, error text or identifier in this buffer.
type diagnosticEvent struct {
	Time   time.Time `json:"time"`
	Status int       `json:"status"`
	Action string    `json:"action"`
	Event  string    `json:"event"`
}

type diagnosticLog struct {
	mu    sync.Mutex
	items [diagnosticCapacity]diagnosticEvent
	next  int
	count int
}

func (l *diagnosticLog) add(pattern string, status int, event string) {
	// Requests rejected by the rate limiter haven't reached ServeMux yet.
	if pattern == "" {
		pattern = "API"
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.items[l.next] = diagnosticEvent{time.Now().UTC(), status, pattern, event}
	l.next = (l.next + 1) % len(l.items)
	l.count = min(l.count+1, len(l.items))
}

func (l *diagnosticLog) snapshot() []diagnosticEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]diagnosticEvent, l.count)
	for i := range out {
		out[i] = l.items[(l.next+len(l.items)-1-i)%len(l.items)]
	}
	return out
}

// A failed authorization lookup must deny this request without claiming
// revocation. Clients stop the tunnel on a definitive 401, 403 or 409.
type diagnosticError struct {
	apiError
	event string
}

func (e diagnosticError) Unwrap() error { return e.apiError }

var (
	errPostgresUnavailable = diagnosticError{apiError{503, "Сервис временно недоступен"}, "postgres_unavailable"}
	errRedisUnavailable    = diagnosticError{apiError{503, "Сервис временно недоступен"}, "redis_unavailable"}
	errVPNMissing          = diagnosticError{apiError{409, "Сеанс VPN завершён"}, "vpn_missing"}
	errVPNChanged          = diagnosticError{apiError{409, "Сеанс VPN заменён"}, "vpn_changed"}
)

func failureEvent(status int, err error) string {
	var diagnostic diagnosticError
	if errors.As(err, &diagnostic) {
		return diagnostic.event
	}
	switch status {
	case 401:
		return "auth_rejected"
	case 403:
		return "access_denied"
	case 429:
		return "rate_limited"
	case 503:
		return "service_unavailable"
	default:
		if status >= 500 {
			return "server_error"
		}
		return "request_rejected"
	}
}

type relayCounters struct {
	Online    uint64    `json:"online"`
	Bytes     uint64    `json:"bytes"`
	Packets   uint64    `json:"packets"`
	Dropped   uint64    `json:"dropped"`
	UpdatedAt time.Time `json:"updated_at"`
}

type diagnosticReport struct {
	GeneratedAt time.Time         `json:"generated_at"`
	Version     string            `json:"version"`
	Capacity    int               `json:"capacity"`
	Events      []diagnosticEvent `json:"events"`
	Relay       *relayCounters    `json:"relay,omitempty"`
}

func (s *Server) adminLogs(w http.ResponseWriter, r *http.Request) error {
	report := diagnosticReport{Version: model.Version, Capacity: diagnosticCapacity}
	// Never export the raw Redis object, even if a future relay adds fields.
	var counters relayCounters
	if raw, err := s.redis.Get(r.Context(), "relay:stats").Bytes(); err == nil &&
		json.Unmarshal(raw, &counters) == nil && !counters.UpdatedAt.IsZero() {
		counters.UpdatedAt = counters.UpdatedAt.UTC()
		report.Relay = &counters
	}
	report.Events = s.diagnostics.snapshot()
	report.GeneratedAt = time.Now().UTC()
	output(w, 200, report)
	return nil
}
