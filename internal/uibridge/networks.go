package uibridge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"linklan/internal/model"
	"linklan/internal/tunnel"
)

// Only expose the public catalogue fields, even if a future server includes more.
type game struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Members    int    `json:"members"`
	MaxMembers int    `json:"maxMembers"`
}

func featureError(err error, games bool) error {
	var ae tunnel.APIError
	if errors.As(err, &ae) && (ae.Status == http.StatusMethodNotAllowed || ae.Status == http.StatusNotFound && strings.Contains(ae.Message, "HTTP 404")) {
		if games {
			return fmt.Errorf("Сервер не поддерживает игровые сети")
		}
		return fmt.Errorf("Обновите сервер LinkLAN для управления сетью")
	}
	return err
}

func (c *Controller) games(query string) ([]game, error) {
	query = strings.TrimSpace(query)
	if len(query) > 100 {
		return nil, fmt.Errorf("Слишком длинный запрос")
	}
	out := []game{}
	if c.opts.Preview {
		for _, g := range []game{{"arena", "LinkLAN Arena", 7, 32}, {"demo", "LAN Club", 15, 32}} {
			if strings.Contains(strings.ToLower(g.Name), strings.ToLower(query)) {
				out = append(out, g)
			}
		}
		return out, nil
	}
	// Searching must not change the main connection status or block disconnect.
	ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
	defer cancel()
	var rows []model.Network
	if err := c.call(ctx, "GET", "/game-networks?q="+url.QueryEscape(query), nil, &rows); err != nil {
		return nil, featureError(err, true)
	}
	for _, n := range rows {
		if len(out) == 50 {
			break
		}
		if n.ID != "" && n.Name != "" {
			out = append(out, game{n.ID, n.Name, n.Members, n.MaxMembers})
		}
	}
	return out, nil
}

type command struct {
	Name, Password, Confirm, Mode, Invite, Server, DeviceName, NetworkID, PeerID, Query string
	Listed                                                                              *bool
}

func (c *Controller) gameMember(ctx context.Context, method string, b command, device string, n *model.Network) error {
	path := "/game-networks"
	payload := map[string]any{"device_id": device}
	if method == "create" {
		name := strings.TrimSpace(b.Name)
		if len(name) < 2 || len(name) > 80 {
			return fmt.Errorf("Имя сети: 2–80 байт")
		}
		payload["name"] = name
		payload["mode"] = "approval"
		payload["max_members"] = 32
		payload["game_listed"] = true
	} else {
		if !validID(b.NetworkID) {
			return fmt.Errorf("Выберите сеть")
		}
		path += "/" + url.PathEscape(b.NetworkID) + "/join"
	}
	if err := c.call(ctx, "POST", path, payload, n); err != nil {
		return featureError(err, true)
	}
	if n.ID == "" || (method == "join" && n.ID != b.NetworkID) {
		return fmt.Errorf("Некорректный ответ сервера")
	}
	return nil
}

func validID(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\\?#\x00")
}

func (c *Controller) manage(ctx context.Context, method string, b command) error {
	if !validID(b.NetworkID) {
		return fmt.Errorf("Выберите сеть")
	}
	path := "/networks/" + url.PathEscape(b.NetworkID)
	var body any
	switch method {
	case "listing":
		if b.Listed == nil {
			return fmt.Errorf("Выберите режим публикации")
		}
		path += "/listing"
		body = map[string]bool{"game_listed": *b.Listed}
	case "rename-network":
		name := strings.TrimSpace(b.Name)
		if name == "" || len(name) > 100 || strings.ContainsAny(name, "\r\n\x00") {
			return fmt.Errorf("Имя сети должно занимать от 1 до 100 байт")
		}
		path += "/rename"
		body = map[string]string{"name": name}
	case "network-password":
		if b.Password != b.Confirm || len(b.Password) < 12 || len(b.Password) > 256 {
			return fmt.Errorf("Введите пароль от 12 символов и одинаковое подтверждение")
		}
		path += "/password"
		body = map[string]string{"password": b.Password}
	default:
		return fmt.Errorf("Неизвестная команда интерфейса")
	}
	var result struct {
		OK     bool  `json:"ok"`
		Listed *bool `json:"game_listed"`
	}
	if err := c.call(ctx, "POST", path, body, &result); err != nil {
		return featureError(err, method == "listing")
	}
	if method == "listing" && (result.Listed == nil || *result.Listed != *b.Listed) || method != "listing" && !result.OK {
		return fmt.Errorf("Некорректный ответ сервера")
	}
	return c.refresh(ctx)
}
