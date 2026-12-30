package uibridge

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"linklan/internal/model"
	"linklan/internal/tunnel"
)

func apiStatus(err error) int {
	var apiErr tunnel.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Status
	}
	return 0
}

func accessDenied(err error) bool {
	status := apiStatus(err)
	return status == http.StatusUnauthorized || status == http.StatusForbidden
}

// Keep the reconnecting indicator for outages. Local setup errors (for
// example, adapter installation) still need an actionable error in the UI.
func temporaryOutage(err error) bool {
	status := apiStatus(err)
	var op *net.OpError
	var networkError net.Error
	return status >= 500 || status == http.StatusTooManyRequests ||
		status == http.StatusRequestTimeout || errors.As(err, &op) ||
		errors.As(err, &networkError) && networkError.Timeout()
}

func (c *Controller) runConnection(ctx context.Context, serial uint64, a *tunnel.API, id string, firewall bool) {
	// Only one session may own the adapter, including during renewal.
	c.engineMu.Lock()
	defer c.engineMu.Unlock()
	adapter := func(n model.Network) (tunnel.Adapter, error) {
		return tunnel.NewAdapterWithFirewall(n, firewall)
	}
	note := func(message string) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if serial == c.connectSerial && ctx.Err() == nil {
			c.message = message
			c.revision++
		}
	}
	const first, limit = 2 * time.Second, 30 * time.Second
	delay := first
	for ctx.Err() == nil {
		engine, err := tunnel.Start(ctx, a, id, adapter, note)
		var elapsed time.Duration
		for engine != nil && err == nil {
			if !c.publishEngine(ctx, serial, engine) {
				engine.Close()
				return
			}
			started := time.Now()
			<-engine.Done()
			elapsed = time.Since(started)
			if ctx.Err() != nil {
				engine.Close()
				return
			}
			// A scheduled credential rotation can hand the adapter directly
			// to the next engine. Keep the online state until the result.
			previous := engine
			engine, err = previous.Renew(ctx)
			if engine == nil && err == nil {
				previous.Close()
			}
		}
		if elapsed >= limit {
			delay = first
		}
		if !c.scheduleRetry(ctx, serial, err, elapsed, delay) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(2*delay, limit)
	}
}

func (c *Controller) publishEngine(ctx context.Context, serial uint64, engine *tunnel.Engine) bool {
	c.mu.Lock()
	if serial != c.connectSerial || ctx.Err() != nil {
		c.mu.Unlock()
		return false
	}
	recovered := c.reconnecting
	c.engine = engine
	c.reconnecting = false
	c.lastError = ""
	c.revision++
	c.mu.Unlock()
	if recovered {
		slog.Info("vpn_reconnected")
	}
	return true
}

func (c *Controller) scheduleRetry(ctx context.Context, serial uint64, err error, elapsed, delay time.Duration) bool {
	denied := accessDenied(err)
	c.mu.Lock()
	// The check and the disconnect must be atomic. A late refusal from a
	// previous network must never cancel the newly selected one.
	if serial != c.connectSerial || ctx.Err() != nil {
		c.mu.Unlock()
		return false
	}
	if denied {
		c.disconnectLocked()
		c.lastError = err.Error()
	} else {
		c.engine = nil
		c.reconnecting = true
		c.echoes = map[string]echo{}
		c.lastError = ""
		if err != nil && !temporaryOutage(err) {
			c.lastError = err.Error()
		}
		c.revision++
	}
	c.mu.Unlock()
	// Never log the raw error, network name, server, or credentials.
	if denied {
		slog.Warn("vpn_access_denied", "session_ms", elapsed.Milliseconds(), "status", apiStatus(err))
		return false
	}
	slog.Warn("vpn_reconnect_scheduled", "session_ms", elapsed.Milliseconds(), "retry_ms", delay.Milliseconds(), "status", apiStatus(err))
	return true
}
