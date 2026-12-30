package uibridge

import (
	"fmt"
	"runtime"
	"time"

	"linklan/internal/model"
)

func (c *Controller) diagnostics() (string, error) {
	header := "LinkLAN " + model.Version + "\n"
	if c.opts.Preview {
		return header + "Offline preview\n", nil
	}
	if c.opts.Journal == nil {
		return "", fmt.Errorf("Журнал недоступен")
	}
	state := c.State()
	online, measured, reachable := 0, 0, 0
	for _, network := range state.Networks {
		if network.ID != state.ActiveNetworkID {
			continue
		}
		for _, p := range network.Peers {
			if p.Online {
				online++
			}
			if p.Measured {
				measured++
			}
			if p.Measured && p.Reachable {
				reachable++
			}
		}
	}
	header += fmt.Sprintf("UTC %s · %s/%s\nconnected=%t reconnecting=%t wanted=%t proxy=%t\nonline=%d icmp_measured=%d icmp_reachable=%d\n\n",
		time.Now().UTC().Format(time.RFC3339), runtime.GOOS, runtime.GOARCH, state.Connected, state.Reconnecting, state.Wanted, state.Settings.ProxyHost != "", online, measured, reachable)
	log, err := c.opts.Journal.Export()
	if err != nil || log == "" {
		return "", fmt.Errorf("Журнал недоступен")
	}
	return header + log, nil
}
