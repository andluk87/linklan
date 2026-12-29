package uibridge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"linklan/internal/model"
	"linklan/internal/tunnel"
	"linklan/internal/updates"
)

func (c *Controller) changeProxy(raw json.RawMessage) (any, error) {
	var p struct {
		Host, User string
		Port       int
		Password   *string
		Enabled    *bool
	}
	if err := json.Unmarshal(raw, &p); err != nil || p.Enabled == nil {
		return nil, fmt.Errorf("Проверьте параметры прокси")
	}
	c.operations.Lock()
	defer c.operations.Unlock()
	prev := c.store.Snapshot().Proxy
	next := tunnel.ProxyConfig{}
	if *p.Enabled {
		next = tunnel.ProxyConfig{Host: strings.TrimSpace(p.Host), Port: p.Port, User: strings.TrimSpace(p.User)}
		if next.Host == "" {
			return nil, fmt.Errorf("Укажите адрес прокси без схемы и порт от 1 до 65535")
		}
		if p.Password != nil {
			next.Password = *p.Password
		} else if prev.Host == next.Host && prev.User == next.User && prev.Port == next.Port {
			next.Password = prev.Password
		} else if prev.Password != "" && next.User != "" {
			return nil, fmt.Errorf("Введите пароль для нового прокси")
		}
		if err := next.Validate(); err != nil {
			return nil, err
		}
	}
	if next == prev {
		return c.State(), nil
	}
	if err := c.store.Update(func(cfg *tunnel.Config) { cfg.Proxy = next }); err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.revision++
	api, wanted, id := c.api, c.wanted, c.activeID
	c.mu.Unlock()
	if api != nil {
		api.CloseIdleConnections()
		if wanted && !c.opts.Preview {
			c.disconnect(false)
			if err := c.connect(id); err != nil {
				return nil, err
			}
		}
	}
	return c.State(), nil
}

type releaseInfo struct {
	Version string `json:"version"`
	Newer   bool   `json:"newer"`
}

func decodeRelease(reader io.Reader) (releaseInfo, error) {
	var r struct {
		Tag               string `json:"tag_name"`
		Draft, Prerelease bool
	}
	if err := json.NewDecoder(io.LimitReader(reader, 512*1024)).Decode(&r); err != nil || r.Draft || r.Prerelease || !strings.HasPrefix(r.Tag, "v") {
		return releaseInfo{}, fmt.Errorf("Некорректный ответ GitHub")
	}
	v := strings.TrimPrefix(r.Tag, "v")
	if !updates.Newer(v, "0.0.0") {
		return releaseInfo{}, fmt.Errorf("Некорректный ответ GitHub")
	}
	return releaseInfo{v, updates.Newer(v, model.Version)}, nil
}

// Check the published version only. Never fetch or execute code from a
// manifest or from a URL supplied in a release response.
func (c *Controller) latestRelease() (releaseInfo, error) {
	ctx, cancel := context.WithTimeout(c.ctx, 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", "https://api.github.com/repos/andluk87/linklan/releases/latest", nil)
	if err != nil {
		return releaseInfo{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "LinkLAN/"+model.Version)
	client := http.Client{Transport: &http.Transport{Proxy: c.store.Proxy}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return releaseInfo{}, fmt.Errorf("Не удалось проверить обновления")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return releaseInfo{}, fmt.Errorf("Не удалось проверить обновления")
	}
	return decodeRelease(resp.Body)
}
