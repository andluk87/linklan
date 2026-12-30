package tunnel

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"linklan/internal/model"
)

// ReadContext stops a session's reader without removing the Windows
// interface, IP, routes or firewall rules. A replacement reader must wait
// until the entire previous session has stopped.
type sessionAdapter interface {
	Adapter
	ReadContext(context.Context, []byte) (int, error)
}

func (e *Engine) stopTransport(keepAdapter bool) {
	e.cancel()
	if e.conn != nil {
		e.conn.Close()
	}
	if !keepAdapter && e.adapter != nil {
		e.adapter.Close()
	}
	e.wg.Wait()
}

func (e *Engine) unregister() {
	if e.session.Generation != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		e.api.Call(ctx, "DELETE", "/devices/"+e.self.String()+"/session", map[string]string{"generation": e.session.Generation}, nil)
	}
}

func (e *Engine) Close() {
	e.closeOnce.Do(func() {
		e.stopTransport(false)
		if !e.started.IsZero() {
			slog.Info("vpn_disconnected", "session_ms", time.Since(e.started).Milliseconds())
		}
		e.unregister()
	})
}

// Renew is called by the session owner after Done. Only the six-hour
// rotation can transfer the adapter. A failure, revocation or manual stop
// follows normal teardown. No keys, peers or packets cross generations.
func (e *Engine) Renew(ctx context.Context) (*Engine, error) {
	e.mu.Lock()
	planned := e.rotationDue
	e.mu.Unlock()
	adapter, reusable := e.adapter.(sessionAdapter)
	if !planned || !reusable || ctx.Err() != nil {
		return nil, nil
	}
	var next *Engine
	var err error
	e.closeOnce.Do(func() {
		e.stopTransport(true)
		previous := e.session.Network
		claimed := false
		next, err = Start(ctx, e.api, previous.ID, func(n model.Network) (Adapter, error) {
			if n.ID != previous.ID || n.IP != previous.IP || n.Subnet != previous.Subnet ||
				n.Status != "approved" || n.Blocked {
				return nil, fmt.Errorf("Параметры сети изменились при обновлении сеанса")
			}
			claimed = true
			return adapter, nil
		}, e.OnStatus)
		if err != nil {
			if !claimed { // Once claimed, Start owns cleanup even on error.
				adapter.Close()
			}
			e.unregister()
			slog.Warn("vpn_rotation_failed")
		} else {
			// The new session already replaced the previous generation.
			slog.Info("vpn_session_rotated")
		}
	})
	return next, err
}
