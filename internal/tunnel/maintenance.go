package tunnel

import (
	"log/slog"
	"net/http"
	"time"

	"linklan/internal/model"
	"linklan/internal/protocol"
)

const (
	sessionLifetime    = 6 * time.Hour
	membershipTTL      = 30 * time.Second
	controlUnavailable = "Нет связи с управлением; трафик приостановлен"
)

// These timers must run even when the coordinator or an HTTP proxy is slow.
func (e *Engine) keepAlive() {
	probes := time.NewTicker(2 * time.Second)
	hello := time.NewTicker(10 * time.Second)
	membership := time.NewTimer(membershipTTL)
	defer membership.Stop()
	rotate := time.NewTimer(time.Until(e.started.Add(sessionLifetime)))
	defer probes.Stop()
	defer hello.Stop()
	defer rotate.Stop()
	e.hello()
	var last transportSummary
	var logged time.Time
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-membership.C:
			e.checkMembership(time.Now())
			e.mu.Lock()
			delay := time.Until(e.lastSync.Add(membershipTTL))
			if e.syncPaused {
				delay = membershipTTL
			}
			e.mu.Unlock()
			membership.Reset(delay)
		case <-rotate.C:
			e.mu.Lock()
			if e.ctx.Err() == nil {
				e.rotationDue = true
				e.cancel()
			}
			e.mu.Unlock()
			return
		case <-hello.C:
			e.hello()
			current := e.transport()
			if current != last || time.Since(logged) >= time.Minute {
				slog.Info("vpn_transport", "peers", current.peers, "direct", current.direct, "relay", current.relay)
				last, logged = current, time.Now()
			}
		case <-probes.C:
			e.mu.Lock()
			for _, p := range e.peers {
				e.probePeer(p)
			}
			e.mu.Unlock()
		}
	}
}

// A slow response or a burst of realtime events cannot queue overlapping
// membership requests. Leave at most one follow-up request pending.
func (e *Engine) maintain() {
	const poll = 5 * time.Second
	for e.ctx.Err() == nil {
		started := time.Now()
		e.syncPeers()
		select {
		case <-e.ctx.Done():
			return
		case <-time.After(time.Until(started.Add(poll))):
		case <-e.wake:
			select {
			case <-e.ctx.Done():
				return
			case <-time.After(time.Until(started.Add(time.Second))):
			}
			select {
			case <-e.wake:
			default:
			}
		}
	}
}

func (e *Engine) heartbeat() {
	const interval = 45 * time.Second
	next := interval
	failed := false
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-time.After(next):
		}
		err := e.api.Call(e.ctx, "POST", "/devices/"+e.self.String()+"/heartbeat", map[string]string{"generation": e.session.Generation}, nil)
		if e.ctx.Err() != nil {
			return
		}
		if err == nil {
			if failed {
				slog.Info("vpn_heartbeat_restored")
			}
			next, failed = interval, false
			continue
		}
		ae, _ := err.(APIError)
		switch ae.Status {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusConflict:
			slog.Warn("vpn_session_denied", "operation", "heartbeat", "status", ae.Status)
			e.cancel()
			e.say("VPN: " + err.Error())
			return
		}
		if !failed {
			slog.Warn("vpn_heartbeat_delayed", "status", ae.Status)
		}
		// The server lease lasts 180s. Retry transient errors before the
		// next regular heartbeat, with a bounded delay during an outage.
		if failed {
			next = min(2*next, 20*time.Second)
		} else {
			next, failed = 5*time.Second, true
		}
	}
}

func (e *Engine) syncPeers() {
	var peers []model.Peer
	err := e.api.Call(e.ctx, "GET", "/networks/"+e.network.String()+"/members", nil, &peers)
	if e.ctx.Err() != nil {
		return
	}
	if err != nil {
		ae, _ := err.(APIError)
		if ae.Status == http.StatusUnauthorized || ae.Status == http.StatusForbidden {
			slog.Warn("vpn_session_denied", "operation", "members", "status", ae.Status)
			e.cancel()
		} else {
			slog.Warn("vpn_membership_delayed", "status", ae.Status)
		}
		return
	}
	for _, p := range peers {
		if p.ID == e.self.String() && p.Status == "approved" && p.IP == e.session.Network.IP {
			if err := e.update(peers); err != nil {
				e.cancel()
				return
			}
			e.mu.Lock()
			paused := e.syncPaused
			e.syncPaused = false
			if e.errorText == controlUnavailable {
				e.errorText = ""
			}
			e.mu.Unlock()
			if paused {
				slog.Info("vpn_membership_restored")
				e.say("VPN подключён · " + e.session.Network.IP)
			}
			return
		}
	}
	slog.Warn("vpn_membership_revoked")
	e.cancel()
	e.say("Доступ устройства к сети отозван")
}

// Expiry is independent of request completion. A working transport is not
// authorization: no packets can be sent or accepted until members are fresh.
func (e *Engine) checkMembership(now time.Time) {
	e.mu.Lock()
	if e.syncPaused || now.Sub(e.lastSync) < membershipTTL {
		e.mu.Unlock()
		return
	}
	e.syncPaused = true
	e.peers = map[protocol.ID]*peer{}
	e.errorText = controlUnavailable
	e.mu.Unlock()
	slog.Warn("vpn_membership_stale")
	e.say("Нет связи с сервером. Ожидание восстановления…")
}

type transportSummary struct {
	peers, direct int
	relay         string
}

func (e *Engine) transport() transportSummary {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := transportSummary{peers: len(e.peers), relay: "pending"}
	if e.relayReady {
		out.relay = "udp"
		if e.stream != nil {
			out.relay = "tcp"
		}
	}
	for _, p := range e.peers {
		if p.directReady() {
			out.direct++
		}
	}
	return out
}
