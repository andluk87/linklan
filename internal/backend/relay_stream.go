package backend

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/gorilla/websocket"
	"linklan/internal/auth"
	"linklan/internal/model"
	"linklan/internal/protocol"
)

// A stream is bound to the same user, login, device and VPN generation as
// the authenticated UDP session. Never accept a destination from the client.
func (s *Server) streamCurrent(ctx context.Context, id string, p principal, generation string) bool {
	raw, err := s.redis.Get(ctx, "auth:"+id).Bytes()
	var current model.RelayAuth
	return err == nil && generation != "" && json.Unmarshal(raw, &current) == nil &&
		current.UserID == p.User.ID && current.AuthSession == p.Session && current.Generation == generation
}

func (s *Server) streamRelay(w http.ResponseWriter, r *http.Request) error {
	id, err := protocol.ParseID(r.PathValue("id"))
	if err != nil || r.Header.Get("Origin") != "" || !websocket.IsWebSocketUpgrade(r) {
		return bad("Ожидается канал LinkLAN")
	}
	ctx, p, generation := r.Context(), who(r), r.Header.Get("X-LinkLAN-Generation")
	if !s.streamCurrent(ctx, id.String(), p, generation) {
		return forbidden()
	}

	// Limit to one socket per session even when API replicas share the load.
	lease, owner := "relay-stream:"+id.String()+":"+generation, auth.Random(18)
	if ok, err := s.redis.SetNX(ctx, lease, owner, 30*time.Second).Result(); err != nil || !ok {
		return conflict("Канал уже открыт или недоступен")
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		s.redis.Eval(cleanup, `if redis.call("GET", KEYS[1]) == ARGV[1] then return redis.call("DEL", KEYS[1]) end; return 0`, []string{lease}, owner)
	}()
	address := os.Getenv("RELAY_INTERNAL_ADDRESS")
	if address == "" {
		address = s.cfg.Relay
	}
	udp, err := (&net.Dialer{Timeout: 4 * time.Second}).DialContext(ctx, "udp4", address)
	if err != nil {
		return apiError{503, "Ретранслятор недоступен"}
	}
	defer udp.Close()
	up := websocket.Upgrader{HandshakeTimeout: 5 * time.Second}
	ws, err := up.Upgrade(w, r, nil)
	if err != nil {
		return nil
	}
	defer ws.Close()
	done := make(chan struct{}, 2)
	go func() { streamToRelay(ws, udp, id); done <- struct{}{} }()
	go func() { relayToStream(udp, ws); done <- struct{}{} }()
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return nil
		case <-tick.C:
			renewCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
			if !s.streamCurrent(renewCtx, id.String(), p, generation) {
				cancel()
				return nil
			}
			renewed, err := s.redis.Eval(renewCtx, `if redis.call("GET", KEYS[1]) == ARGV[1] then return redis.call("EXPIRE", KEYS[1], 30) end; return 0`, []string{lease}, owner).Int()
			cancel()
			if err != nil || renewed != 1 {
				return nil
			}
		}
	}
}

func streamToRelay(ws *websocket.Conn, udp net.Conn, id protocol.ID) {
	ws.SetReadLimit(protocol.RelayOverhead + protocol.MaxFrame)
	var epoch time.Time
	var count, handshakes int
	for {
		ws.SetReadDeadline(time.Now().Add(35 * time.Second))
		kind, b, err := ws.ReadMessage()
		if err != nil || kind != websocket.BinaryMessage || len(b) < 20 || string(b[4:20]) != string(id[:]) {
			return
		}
		now := time.Now()
		if now.Sub(epoch) >= time.Second {
			epoch, count, handshakes = now, 0, 0
		}
		count++
		if count > 30000 {
			return
		}
		switch string(b[:4]) {
		case "LLH1":
			if len(b) != 36 {
				return
			}
			handshakes++
		case "LLA1":
			if len(b) != 100 {
				return
			}
			handshakes++
			// Never advertise this API-side UDP socket to peers as a direct path.
			b = append([]byte("LLT1"), b...)
		case "LLR1":
			if len(b) < protocol.RelayOverhead+protocol.HeaderSize+16 {
				return
			}
		default:
			return
		}
		if handshakes > 8 {
			return
		}
		udp.SetWriteDeadline(now.Add(5 * time.Second))
		if _, err = udp.Write(b); err != nil {
			return
		}
	}
}

func relayToStream(udp net.Conn, ws *websocket.Conn) {
	buf := make([]byte, protocol.MaxFrame+1)
	for {
		udp.SetReadDeadline(time.Now().Add(35 * time.Second))
		n, err := udp.Read(buf)
		if err != nil || n < 4 || n > protocol.MaxFrame {
			return
		}
		switch string(buf[:4]) {
		case "LLC1", "LLO1":
			if n != 68 {
				return
			}
		case "LLP1":
			if n < protocol.HeaderSize+16 {
				return
			}
		default:
			return
		}
		ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if ws.WriteMessage(websocket.BinaryMessage, buf[:n]) != nil {
			return
		}
	}
}
