package tunnel

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProxyForAPIAndWebSocket(t *testing.T) {
	s := &Store{Data: Config{Proxy: ProxyConfig{Host: "proxy.example", Port: 3128, User: "user", Password: "secret @/?:"}}}
	a, err := NewDeviceAPI(s, "https://linklan.example")
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("GET", a.Base, nil)
	d := a.websocketDialer()
	u, err := a.http.Transport.(*http.Transport).Proxy(req)
	if err != nil || u.Host != "proxy.example:3128" || u.Scheme != "http" || u.User.Username() != "user" {
		t.Fatal("API ignored proxy")
	}
	if password, ok := u.User.Password(); !ok || password != "secret @/?:" {
		t.Fatal("password encoding changed")
	}
	ws, err := d.Proxy(req)
	if err != nil || ws.String() != u.String() {
		t.Fatal("different WebSocket proxy")
	}
	if s.Update(func(p *Config) { p.Proxy = ProxyConfig{Host: "::1", Port: 8181} }) != nil {
		t.Fatal("save")
	}
	ws, err = d.Proxy(req)
	if err != nil || ws.Host != "[::1]:8181" || ws.User != nil {
		t.Fatal("proxy change was not applied")
	}
}

func TestProxyConnectWithoutReason(t *testing.T) {
	// Some HTTP proxies send a status code without a reason phrase.
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || r.Host != "vpn.example:443" || r.Header.Get("Proxy-Authorization") != "Basic dXNlcjpwdw==" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected proxy request")
		}
		c, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer c.Close()
		io.WriteString(c, "HTTP/1.1 407\r\nContent-Length: 0\r\n\r\n")
	}))
	defer proxy.Close()
	port := proxy.Listener.Addr().(*net.TCPAddr).Port
	s := &Store{Data: Config{Proxy: ProxyConfig{Host: "127.0.0.1", Port: port, User: "user", Password: "pw"}}}
	a, err := NewDeviceAPI(s, "https://vpn.example")
	if err != nil {
		t.Fatal(err)
	}
	// Both transports must contact the same local proxy. Never copy a VPN
	// access token into the proxy request or a private invite into logs.
	err = a.raw(t.Context(), "GET", "/invite/private-code", "test-access", nil, nil)
	if err == nil || strings.Contains(err.Error(), "private-code") {
		t.Fatalf("API error: %v", err)
	}
	d := a.websocketDialer()
	ws, _, err := d.DialContext(t.Context(), "wss://vpn.example/api/ws", http.Header{"Authorization": []string{"Bearer test-access"}})
	if ws != nil {
		ws.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "Proxy Authentication Required") {
		t.Fatalf("proxy refusal: %v", err)
	}
}
