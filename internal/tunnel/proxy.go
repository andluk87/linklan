package tunnel

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// Proxy credentials are stored in the same DPAPI profile as device credentials.
// The UI gets the username and whether a password exists, never the password.
type ProxyConfig struct {
	Host     string
	Port     int
	User     string
	Password string
}

func (p ProxyConfig) Validate() error {
	if p == (ProxyConfig{}) {
		return nil
	}
	if p.Port < 1 || p.Port > 65535 || len(p.Host) == 0 || len(p.Host) > 253 || strings.ContainsAny(p.Host, "/?#%@\\[] \t\r\n") || (strings.Contains(p.Host, ":") && net.ParseIP(p.Host) == nil) {
		return fmt.Errorf("Укажите адрес прокси без схемы и порт от 1 до 65535")
	}
	if net.ParseIP(p.Host) == nil {
		for _, label := range strings.Split(p.Host, ".") {
			if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' || strings.Trim(label, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-") != "" {
				return fmt.Errorf("Укажите адрес прокси без схемы и порт от 1 до 65535")
			}
		}
	}
	if len(p.User) > 128 || len(p.Password) > 512 || strings.ContainsAny(p.User, ":\r\n\x00") || strings.ContainsAny(p.Password, "\r\n\x00") || p.Password != "" && p.User == "" {
		return fmt.Errorf("Проверьте имя пользователя и пароль прокси")
	}
	return nil
}

func (s *Store) Proxy(req *http.Request) (*url.URL, error) {
	s.mu.Lock()
	p := s.Data.Proxy
	s.mu.Unlock()
	if p == (ProxyConfig{}) {
		return http.ProxyFromEnvironment(req)
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	u := &url.URL{Scheme: "http", Host: net.JoinHostPort(p.Host, strconv.Itoa(p.Port))}
	if p.User != "" {
		u.User = url.UserPassword(p.User, p.Password)
	}
	return u, nil
}
func (a *API) websocketDialer() websocket.Dialer {
	transport := a.http.Transport.(*http.Transport)
	return websocket.Dialer{HandshakeTimeout: 10 * time.Second, TLSClientConfig: transport.TLSClientConfig, Proxy: transport.Proxy}
}

func (a *API) CloseIdleConnections() { a.http.CloseIdleConnections() }
