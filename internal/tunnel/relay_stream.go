package tunnel

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"linklan/internal/protocol"
)

const (
	// One retry before switching transports, respecting the relay's 5s
	// per-binding renewal interval even when only the first ACK was lost.
	firstHelloRetry = 5 * time.Second
	firstRelayAck   = 8 * time.Second
	relayAckTTL     = 25 * time.Second
)

// Each connection has its own queues. A slow stream can drop a datagram, but
// must never stall the adapter, direct UDP traffic or membership updates.
type relayStream struct {
	control   chan []byte
	data      chan []byte
	confirmed time.Time // only updated by this stream's reader after a valid LLO1
}

func (e *Engine) relayHello() []byte {
	out := make([]byte, 36)
	copy(out, "LLH1")
	copy(out[4:20], e.self[:])
	copy(out[20:], e.nonce)
	return out
}

func (e *Engine) udpHello() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.stream == nil && e.ctx.Err() == nil {
		e.conn.WriteToUDP(e.relayHello(), e.relay)
	}
}

// Called with Engine.mu held. Both the LLA1 response and LLR1 wrapper own
// their buffers, so the stream writer can use them after the caller returns.
func (e *Engine) writeRelay(b []byte) {
	if e.stream == nil {
		e.conn.WriteToUDP(b, e.relay)
		return
	}
	queue := e.stream.data
	if string(b[:4]) == "LLA1" {
		queue = e.stream.control
	}
	select {
	case queue <- b:
	default:
	}
}

func (e *Engine) udpDeadline() time.Time {
	if e.lastUDPRelay.IsZero() {
		return e.started.Add(firstRelayAck)
	}
	return e.lastUDPRelay.Add(relayAckTTL)
}

// Keep trying UDP while a connection is being established. Once a stream
// takes over, only that transport may register this device with the relay.
func (e *Engine) relayFallback() {
	if time.Since(e.started) < firstRelayAck {
		select {
		case <-e.ctx.Done():
			return
		case <-time.After(time.Until(e.started.Add(firstHelloRetry))):
			e.mu.Lock()
			if e.ctx.Err() == nil && e.stream == nil && e.lastUDPRelay.IsZero() {
				e.conn.WriteToUDP(e.relayHello(), e.relay)
			}
			e.mu.Unlock()
		}
	}
	backoff := 2 * time.Second
	for e.ctx.Err() == nil {
		e.mu.Lock()
		wait := time.Until(e.udpDeadline())
		if wait <= 0 {
			e.relayReady = false
		}
		e.mu.Unlock()
		if wait > 0 {
			select {
			case <-e.ctx.Done():
				return
			case <-time.After(wait):
				backoff = 2 * time.Second
				continue // A newer UDP acknowledgement can extend the deadline.
			}
		}
		slog.Info("vpn_relay_fallback")
		ws, unsupported := e.dialRelay()
		if unsupported {
			return // Older API. Continue with the ordinary UDP maintenance loop.
		}
		if ws != nil {
			if e.useRelayStream(ws) {
				backoff = 2 * time.Second
			}
			e.udpHello()
		}
		// Avoid repeating the same burst of registrations behind a shared
		// relay address. Keep retries spread out even at the 30s cap.
		span := min(backoff, 30*time.Second-backoff/2)
		select {
		case <-e.ctx.Done():
			return
		case <-time.After(backoff/2 + rand.N(span)):
			backoff = min(30*time.Second, backoff*2)
		}
	}
}

func (e *Engine) dialRelay() (ws *websocket.Conn, unsupported bool) {
	token, err := e.api.Token(e.ctx)
	if err != nil {
		return nil, false
	}
	address := "ws" + strings.TrimPrefix(e.api.Base, "http") + "/devices/" + e.self.String() + "/relay"
	headers := make(http.Header)
	headers.Set("Authorization", "Bearer "+token)
	headers.Set("X-LinkLAN-Generation", e.session.Generation)
	d := e.api.websocketDialer()
	ws, resp, err := d.DialContext(e.ctx, address, headers)
	if err != nil && resp != nil {
		resp.Body.Close()
		return nil, resp.StatusCode == http.StatusNotFound
	}
	return ws, false
}

func (e *Engine) useRelayStream(ws *websocket.Conn) bool {
	s := &relayStream{control: make(chan []byte, 4), data: make(chan []byte, 128)}
	e.mu.Lock()
	if e.ctx.Err() != nil || time.Now().Before(e.udpDeadline()) {
		e.mu.Unlock()
		ws.Close()
		return false
	}
	e.stream, e.relayReady = s, false
	e.mu.Unlock()

	ctx, cancel := context.WithCancel(e.ctx)
	stop := context.AfterFunc(e.ctx, func() { ws.Close() })
	retry := time.NewTimer(firstHelloRetry)
	defer retry.Stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer ws.Close() // interrupt the reader on a write failure
		s.write(ctx, ws, e.relayHello(), retry.C)
	}()
	ws.SetReadLimit(protocol.MaxFrame)
	deadline := time.Now().Add(firstRelayAck)
	for ctx.Err() == nil && time.Now().Before(deadline) {
		ws.SetReadDeadline(deadline)
		kind, b, err := ws.ReadMessage()
		if err != nil || kind != websocket.BinaryMessage {
			break
		}
		first := s.confirmed.IsZero()
		e.handleFrame(b, nil)
		if !s.confirmed.IsZero() {
			if first {
				retry.Stop()
			}
			deadline = s.confirmed.Add(relayAckTTL)
		}
	}
	stop()
	cancel()
	ws.Close()
	<-done
	e.mu.Lock()
	e.stream, e.relayReady = nil, false
	e.mu.Unlock()
	if e.ctx.Err() == nil {
		slog.Warn("vpn_relay_stream_closed")
	}
	return !s.confirmed.IsZero()
}

func (s *relayStream) write(ctx context.Context, ws *websocket.Conn, hello []byte, retry <-chan time.Time) {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	b := hello
	for ctx.Err() == nil {
		ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if ws.WriteMessage(websocket.BinaryMessage, b) != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-retry:
			tick.Reset(10 * time.Second)
			b = hello
		case <-tick.C:
			b = hello
		case b = <-s.control:
		case b = <-s.data:
		}
	}
}
