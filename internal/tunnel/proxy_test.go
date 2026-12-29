package tunnel

import (
	"net/http"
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
