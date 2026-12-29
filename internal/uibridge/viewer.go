package uibridge

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"linklan/internal/model"
)

// Called with c.mu held, using the API that owns the current network list.
func (c *Controller) viewerProfileKey() string {
	if c.opts.Preview {
		return "preview"
	}
	if c.api != nil {
		return c.api.ProfileKey()
	}
	return ""
}

func viewerAllowed(n model.Network, p model.Peer) bool {
	return !n.Blocked && n.Status == "approved" && p.Status == "approved"
}

func (c *Controller) changeViewerPort(raw json.RawMessage) error {
	var request struct {
		NetworkID, PeerID string
		Port              *uint16
	}
	if err := json.Unmarshal(raw, &request); err != nil || request.Port == nil {
		return fmt.Errorf("Укажите порт от 1 до 65535 или 0 для сброса")
	}
	c.operations.Lock()
	defer c.operations.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	key := c.viewerProfileKey()
	if key == "" || !validID(request.NetworkID) || !validID(request.PeerID) || request.PeerID == c.deviceID {
		return fmt.Errorf("Участник сети недоступен")
	}
	for _, v := range c.views {
		if v.Network.ID != request.NetworkID {
			continue
		}
		for _, p := range v.Peers {
			if p.ID == request.PeerID && viewerAllowed(v.Network, p) {
				if err := c.store.SetViewerPort(key, p.ID, *request.Port); err != nil {
					return err
				}
				c.revision++
				return nil
			}
		}
	}
	return fmt.Errorf("Участник сети недоступен")
}

var viewerReservedName = regexp.MustCompile(`(?i)^(CON|PRN|AUX|NUL|CONIN\$|CONOUT\$|(COM|LPT)[1-9¹²³]) *(\.|$)`)

// This validates Windows path syntax only. The desktop app owns file access.
func validViewerBook(path string) bool {
	if path == "" {
		return true
	}
	if len(path) < 3 || path[1:3] != ":\\" || !(path[0] >= 'a' && path[0] <= 'z' || path[0] >= 'A' && path[0] <= 'Z') {
		return false
	}
	if strings.ContainsAny(path[3:], `<>:"/|?*`) || strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return false
	}
	parts := strings.Split(path[3:], `\`)
	for _, part := range parts {
		if part == "" || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || viewerReservedName.MatchString(part) {
			return false
		}
	}
	file := parts[len(parts)-1]
	return len(file) > 4 && strings.EqualFold(file[len(file)-4:], ".rpb")
}
