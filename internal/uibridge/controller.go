package uibridge

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"linklan/internal/desktop"
	"linklan/internal/diagnostics"
	"linklan/internal/model"
	"linklan/internal/tunnel"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"
)

type Options struct {
	Preview, Large bool
	Journal        *diagnostics.Client
}
type echo struct {
	Measured, Reachable bool
	RTT                 time.Duration
}
type Controller struct {
	mu                                             sync.Mutex
	operations                                     sync.Mutex
	engineMu                                       sync.Mutex
	startup                                        sync.WaitGroup
	ctx                                            context.Context
	cancel                                         context.CancelFunc
	store                                          *tunnel.Store
	opts                                           Options
	api                                            *tunnel.API
	engine                                         *tunnel.Engine
	views                                          []model.NetworkView
	echoes                                         map[string]echo
	userID, deviceID, activeID, lastError, message string
	revision, serverSerial, connectSerial          uint64
	busy, wanted, reconnecting, probing            bool
	loginRejected                                  bool
	connectCancel                                  context.CancelFunc
}

func New(store *tunnel.Store, opts Options) *Controller {
	ctx, cancel := context.WithCancel(context.Background())
	c := &Controller{ctx: ctx, cancel: cancel, store: store, opts: opts, echoes: map[string]echo{}}
	if opts.Preview {
		c.preview()
		return c
	}
	c.startup.Add(1)
	go func() {
		defer c.startup.Done()
		cfg := store.Snapshot()
		if e := desktop.ApplyAutostart(store, option(cfg.StartAtLogon, true)); e != nil {
			c.fail(e)
		}
	}()
	go c.loop()
	return c
}
func (c *Controller) Close() {
	c.cancel()
	c.disconnect(false)
	c.engineMu.Lock()
	c.engineMu.Unlock()
	c.startup.Wait()
}
func (c *Controller) fail(e error) {
	if e == nil {
		return
	}
	// Transport errors can contain the full URL, including an invitation.
	slog.Warn("ui_operation_failed", "status", apiStatus(e))
	c.mu.Lock()
	c.lastError = e.Error()
	c.revision++
	c.mu.Unlock()
}
func (c *Controller) State() State {
	c.mu.Lock()
	cfg := c.store.Snapshot()
	ports := cfg.Profiles[c.viewerProfileKey()].ViewerPorts
	views := c.views
	e := c.engine
	state := State{Version: model.Version, Revision: c.revision, Settings: publicSettings(cfg), APIReady: c.api != nil, Busy: c.busy, Connected: e != nil, Wanted: c.wanted, Reconnecting: c.reconnecting, Error: c.lastError, Message: c.message, ActiveNetworkID: c.activeID, UserID: c.userID, DeviceID: c.deviceID, Networks: []Network{}}
	if c.opts.Preview {
		state.APIReady = true
		state.Connected = c.wanted
	}
	echoes := make(map[string]echo, len(c.echoes))
	for id, x := range c.echoes {
		echoes[id] = x
	}
	c.mu.Unlock()
	routes := map[string]string{}
	if e != nil {
		for _, p := range e.Status() {
			routes[p.Peer.ID] = p.Route
		}
	}
	for _, v := range views {
		n := v.Network
		out := Network{ID: n.ID, Name: n.Name, Description: n.Description, OwnerID: n.OwnerID, Subnet: n.Subnet, IP: n.IP, Mode: n.Mode, Status: n.Status, Blocked: n.Blocked, GameListed: n.GameListed, MaxMembers: n.MaxMembers, Peers: []Peer{}}
		if n.ID == state.ActiveNetworkID || state.OwnIP == "" && n.ID == cfg.NetworkID {
			state.OwnIP = n.IP
		}
		for _, p := range v.Peers {
			if p.ID == state.DeviceID {
				continue
			}
			x := echoes[p.ID]
			if n.ID != state.ActiveNetworkID {
				x = echo{}
			}
			var rtt *int64
			if x.Measured && x.Reachable {
				ms := x.RTT.Milliseconds()
				rtt = &ms
			}
			fingerprint := ""
			if raw, err := base64.RawStdEncoding.DecodeString(p.PublicKey); err == nil && len(raw) > 0 {
				h := sha256.Sum256(raw)
				fingerprint = hex.EncodeToString(h[:12])
			}
			route := routes[p.ID]
			if n.ID != state.ActiveNetworkID {
				route = ""
			}
			var port int
			if viewerAllowed(n, p) {
				port = int(ports[p.ID])
			}
			out.Peers = append(out.Peers, Peer{p.ID, p.UserID, p.Name, p.IP, p.Online, p.Status, route, x.Measured, x.Reachable, rtt, fingerprint, port})
		}
		state.Networks = append(state.Networks, out)
	}
	return state
}
func (c *Controller) loop() {
	ticker := time.NewTicker(4 * time.Second)
	defer ticker.Stop()
	c.syncServer(true)
	ticks := 0
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			ticks++
			c.probe()
			if ticks%4 == 0 {
				go c.syncServer(ticks%8 == 0)
			}
		}
	}
}

// Decide what to sync after acquiring the operation lock. An empty refresh
// must never compete with a login retry or queue behind a user's command.
func (c *Controller) syncServer(retryLogin bool) {
	if !c.operations.TryLock() {
		return
	}
	defer c.operations.Unlock()
	if c.ctx.Err() != nil {
		return
	}
	c.mu.Lock()
	attached, rejected := c.api != nil, c.loginRejected
	c.mu.Unlock()
	if !attached {
		if !retryLogin || rejected {
			return
		}
		cfg := c.store.Snapshot()
		if cfg.Server != "" {
			err := c.runOperationLocked(func(ctx context.Context) error {
				return c.attach(ctx, cfg.Server, cfg.DeviceName)
			})
			if accessDenied(err) {
				c.mu.Lock()
				c.loginRejected = true
				c.mu.Unlock()
			}
		}
		return
	}
	ctx, cancel := context.WithTimeout(c.ctx, 75*time.Second)
	defer cancel()
	if err := c.refresh(ctx); err != nil && c.ctx.Err() == nil {
		// A temporary failure to fetch the list is not a tunnel failure.
		if errors.Is(err, errAccessLost) {
			c.fail(err)
		} else {
			slog.Warn("network_sync_failed", "status", apiStatus(err))
		}
	}
}

func (c *Controller) runOperation(f func(context.Context) error) error {
	c.operations.Lock()
	defer c.operations.Unlock()
	return c.runOperationLocked(f)
}

func (c *Controller) runOperationLocked(f func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(c.ctx, 75*time.Second)
	defer cancel()
	if e := ctx.Err(); e != nil {
		return e
	}
	c.mu.Lock()
	c.busy = true
	c.lastError = ""
	c.revision++
	c.mu.Unlock()
	e := f(ctx)
	c.mu.Lock()
	c.busy = false
	c.revision++
	c.mu.Unlock()
	if e != nil {
		c.fail(e)
	}
	return e
}

// Rename updates the existing authenticated identity without replacing the API
// instance or cancelling a running VPN session.
func (c *Controller) rename(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if len(name) < 1 || len(name) > 64 || strings.ContainsAny(name, "|\r\n\x00") {
		return fmt.Errorf("Имя компьютера: 1–64 байта, без управляющих символов")
	}
	c.mu.Lock()
	a := c.api
	c.mu.Unlock()
	if a != nil {
		// A new device login would replace the auth session used by heartbeat.
		// Registering this same key updates its name using the current session.
		if _, e := a.RegisterDevice(ctx, name); e != nil {
			return e
		}
	}
	if e := c.store.Update(func(cfg *tunnel.Config) { cfg.DeviceName = name }); e != nil {
		return e
	}
	c.mu.Lock()
	c.revision++
	c.mu.Unlock()
	return nil
}
func (c *Controller) attach(ctx context.Context, server, name string) error {
	normalized, e := tunnel.NormalizeServer(server)
	if e != nil {
		return e
	}
	name = strings.TrimSpace(name)
	if len(name) < 1 || len(name) > 64 || strings.ContainsAny(name, "|\r\n\x00") {
		return fmt.Errorf("Укажите имя до 64 байт")
	}
	c.mu.Lock()
	sameServer := c.api != nil && c.api.Base == normalized+"/api"
	c.mu.Unlock()
	if sameServer {
		if name != c.store.Snapshot().DeviceName {
			return c.rename(ctx, name)
		}
		return c.refresh(ctx)
	}
	a, e := tunnel.NewDeviceAPI(c.store, normalized)
	if e != nil {
		return e
	}
	if e = a.ConnectDevice(ctx, name); e != nil {
		return e
	}
	var views []model.NetworkView
	if e = a.Call(ctx, "GET", "/networks/state?device_id="+a.Profile().DeviceID, nil, &views); e != nil {
		return e
	}
	if e = c.store.Update(func(cfg *tunnel.Config) { cfg.Server = normalized; cfg.DeviceName = name }); e != nil {
		return e
	}
	c.mu.Lock()
	c.disconnectLocked()
	c.api = a
	c.loginRejected = false
	c.views = views
	c.deviceID = a.Profile().DeviceID
	c.userID = a.User.ID
	c.serverSerial++
	c.revision++
	c.mu.Unlock()
	cfg := c.store.Snapshot()
	if cfg.AutoConnect {
		for _, v := range views {
			if v.Network.ID == cfg.NetworkID && v.Network.Status == "approved" && !v.Network.Blocked {
				return c.connect(v.Network.ID)
			}
		}
	}
	return nil
}

var errAccessLost = errors.New("Доступ к сети прекращён")

func (c *Controller) refresh(ctx context.Context) error {
	c.mu.Lock()
	a, serial, connection := c.api, c.serverSerial, c.connectSerial
	c.mu.Unlock()
	if a == nil {
		return nil
	}
	var views []model.NetworkView
	if e := a.Call(ctx, "GET", "/networks/state?device_id="+a.Profile().DeviceID, nil, &views); e != nil {
		return e
	}
	c.mu.Lock()
	if serial != c.serverSerial || connection != c.connectSerial {
		c.mu.Unlock()
		return nil
	}
	c.views = views
	c.revision++
	if c.wanted {
		for _, v := range views {
			if v.Network.ID == c.activeID && v.Network.Status == "approved" && !v.Network.Blocked {
				c.mu.Unlock()
				return nil
			}
		}
		c.disconnectLocked()
		c.mu.Unlock()
		c.disableAutoConnect()
		return errAccessLost
	}
	c.mu.Unlock()
	return nil
}
func (c *Controller) disconnect(save bool) {
	c.mu.Lock()
	c.disconnectLocked()
	c.mu.Unlock()
	if save {
		c.disableAutoConnect()
	}
}

func (c *Controller) disableAutoConnect() {
	if e := c.store.Update(func(cfg *tunnel.Config) { cfg.AutoConnect = false }); e != nil {
		c.fail(e)
	}
}

func (c *Controller) disconnectLocked() {
	c.connectSerial++
	if c.connectCancel != nil {
		c.connectCancel()
		c.connectCancel = nil
	}
	c.engine = nil
	c.wanted = false
	c.reconnecting = false
	c.activeID = ""
	c.message = ""
	c.echoes = map[string]echo{}
	c.revision++
}
func (c *Controller) connect(id string) error {
	c.mu.Lock()
	a := c.api
	views := c.views
	if c.activeID == id && c.wanted {
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()
	if a == nil {
		return fmt.Errorf("Укажите сервер в настройках")
	}
	var n model.Network
	for _, v := range views {
		if v.Network.ID == id {
			n = v.Network
		}
	}
	if n.ID == "" || n.Blocked || n.Status != "approved" {
		return fmt.Errorf("Выберите доступную сеть")
	}
	if e := c.store.Update(func(cfg *tunnel.Config) { cfg.NetworkID = id; cfg.AutoConnect = true }); e != nil {
		return e
	}
	ctx, cancel := context.WithCancel(c.ctx)
	c.mu.Lock()
	if ctx.Err() != nil {
		c.mu.Unlock()
		cancel()
		return ctx.Err()
	}
	c.disconnectLocked()
	c.connectCancel = cancel
	c.wanted = true
	c.activeID = id
	c.lastError = ""
	serial := c.connectSerial
	c.revision++
	c.mu.Unlock()
	go c.runConnection(ctx, serial, a, id, c.store.Snapshot().FirewallAllowed)
	return nil
}
func (c *Controller) probe() {
	c.mu.Lock()
	if c.probing || c.engine == nil {
		c.mu.Unlock()
		return
	}
	active, serial := c.activeID, c.connectSerial
	var source string
	var peers []model.Peer
	for _, v := range c.views {
		if v.Network.ID == active {
			source = v.Network.IP
			peers = append(peers, v.Peers...)
		}
	}
	c.probing = true
	own := c.deviceID
	c.mu.Unlock()
	go func() {
		defer func() { c.mu.Lock(); c.probing = false; c.mu.Unlock() }()
		ctx, cancel := context.WithTimeout(c.ctx, 12*time.Second)
		defer cancel()
		jobs := make(chan model.Peer, len(peers))
		for _, p := range peers {
			if p.ID != own && p.Online && p.IP != "" {
				jobs <- p
			}
		}
		close(jobs)
		var workers sync.WaitGroup
		for i := 0; i < 8; i++ {
			workers.Add(1)
			go func() {
				defer workers.Done()
				for p := range jobs {
					rtt, e := tunnel.PingIPv4(ctx, source, p.IP, 1500*time.Millisecond)
					c.mu.Lock()
					if serial == c.connectSerial {
						c.echoes[p.ID] = echo{true, e == nil, rtt}
						c.revision++
					}
					c.mu.Unlock()
				}
			}()
		}
		workers.Wait()
	}()
}
func (c *Controller) preferences(p Preferences) error {
	if p.ViewerBook != nil && !validViewerBook(*p.ViewerBook) {
		return fmt.Errorf("Укажите локальный путь к файлу адресной книги .rpb")
	}
	if p.Theme != nil && *p.Theme != "light" && *p.Theme != "dark" && *p.Theme != "auto" {
		return fmt.Errorf("Некорректная тема")
	}
	if p.Language != nil && *p.Language != "ru" && *p.Language != "en" {
		return fmt.Errorf("Некорректный язык")
	}
	if p.Window != nil && (p.Window.Width < 250 || p.Window.Height < 350 || p.Window.Width > 5000 || p.Window.Height > 5000) {
		return fmt.Errorf("Некорректный размер окна")
	}
	if p.StartAtLogon != nil && !c.opts.Preview {
		if e := desktop.ApplyAutostart(c.store, *p.StartAtLogon); e != nil {
			return e
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.store.Update(func(cfg *tunnel.Config) {
		if p.ViewerBook != nil {
			cfg.ViewerBook = *p.ViewerBook
		}
		if p.CheckUpdates != nil {
			cfg.CheckUpdates = *p.CheckUpdates
		}
		if p.Theme != nil {
			cfg.Theme = *p.Theme
		}
		if p.Language != nil {
			cfg.Language = *p.Language
		}
		if p.AutoConnect != nil {
			cfg.AutoConnect = *p.AutoConnect
		}
		if p.StartAtLogon != nil {
			v := *p.StartAtLogon
			cfg.StartAtLogon = &v
		}
		if p.StartInTray != nil {
			v := *p.StartInTray
			cfg.StartInTray = &v
		}
		if p.NotifyDesktop != nil {
			v := *p.NotifyDesktop
			cfg.NotifyDesktop = &v
		}
		if p.NotifySound != nil {
			v := *p.NotifySound
			cfg.NotifySound = &v
		}
		if p.RespectFocus != nil {
			v := *p.RespectFocus
			cfg.RespectFocus = &v
		}
		if p.Window != nil {
			cfg.Window = *p.Window
			cfg.WindowDIP = true
			cfg.WindowLayoutVersion = 1
		}
		if p.Expanded != nil {
			cfg.ExpandedNetworks = p.Expanded
		}
	})
	if e == nil {
		c.revision++
	}
	return e
}
func (c *Controller) call(ctx context.Context, method, path string, body, out any) error {
	c.mu.Lock()
	a := c.api
	c.mu.Unlock()
	if a == nil {
		return fmt.Errorf("Укажите сервер в настройках")
	}
	return a.Call(ctx, method, path, body, out)
}
func (c *Controller) Handle(method string, raw json.RawMessage) (any, error) {
	var b command
	if len(raw) > 0 && string(raw) != "null" {
		if e := json.Unmarshal(raw, &b); e != nil {
			return nil, e
		}
	}
	switch method {
	case "diagnostics":
		return c.diagnostics()
	case "check-updates":
		if c.opts.Preview {
			return releaseInfo{Version: model.Version}, nil
		}
		return c.latestRelease()
	case "proxy":
		return c.changeProxy(raw)
	case "viewer-port":
		if e := c.changeViewerPort(raw); e != nil {
			return nil, e
		}
		return c.State(), nil
	case "games":
		return c.games(b.Query)
	case "state":
		return c.State(), nil
	case "settings":
		var p Preferences
		if e := json.Unmarshal(raw, &p); e != nil {
			return nil, e
		}
		if e := c.preferences(p); e != nil {
			return nil, e
		}
		return c.State(), nil
	case "rename":
		e := c.runOperation(func(ctx context.Context) error { return c.rename(ctx, b.DeviceName) })
		if e != nil {
			return nil, e
		}
		return c.State(), nil
	case "shutdown":
		return true, nil
	}
	if c.opts.Preview {
		switch method {
		case "connect":
			c.mu.Lock()
			c.wanted = true
			c.activeID = b.NetworkID
			c.revision++
			c.mu.Unlock()
			return c.State(), nil
		case "disconnect":
			c.disconnect(false)
			return c.State(), nil
		case "refresh":
			return c.State(), nil
		}
		return nil, fmt.Errorf("Это автономный предпросмотр: подключения не выполняются")
	}
	var result any
	e := c.runOperation(func(ctx context.Context) error {
		switch method {
		case "server":
			return c.attach(ctx, b.Server, b.DeviceName)
		case "refresh":
			return c.refresh(ctx)
		case "connect":
			return c.connect(b.NetworkID)
		case "disconnect":
			c.disconnect(true)
			return nil
		case "firewall":
			if e := tunnel.EnsureClientFirewall(ctx); e != nil {
				return e
			}
			if e := c.store.Update(func(cfg *tunnel.Config) { cfg.FirewallAllowed = true }); e != nil {
				return e
			}
			c.mu.Lock()
			id, wanted := c.activeID, c.wanted
			c.mu.Unlock()
			if wanted {
				c.disconnect(false)
				return c.connect(id)
			}
			return nil
		case "listing", "network-password", "rename-network":
			return c.manage(ctx, method, b)
		case "create", "join":
			c.mu.Lock()
			a, device := c.api, c.deviceID
			c.mu.Unlock()
			if a == nil {
				return fmt.Errorf("Укажите сервер в настройках")
			}
			var n model.Network
			if b.Mode == "game" {
				if e := c.gameMember(ctx, method, b, device, &n); e != nil {
					return e
				}
			} else if method == "create" {
				b.Name = strings.TrimSpace(b.Name)
				if len(b.Name) < 2 || len(b.Name) > 80 {
					return fmt.Errorf("Имя сети: 2–80 байт")
				}
				if b.Mode != "invite" {
					b.Mode = "password"
					if len(b.Password) < 12 || len(b.Password) > 256 || b.Password != b.Confirm {
						return fmt.Errorf("Введите пароль от 12 символов и одинаковое подтверждение")
					}
				} else {
					b.Password = ""
				}
				if e := a.Call(ctx, "POST", "/networks", map[string]any{"name": b.Name, "password": b.Password, "mode": b.Mode, "max_members": 32, "device_id": device}, &n); e != nil {
					return e
				}
			} else {
				b.Name = strings.TrimSpace(b.Name)
				if b.Mode == "invite" || (b.Mode == "" && b.Invite != "") {
					b.Invite = strings.TrimSpace(b.Invite)
					if b.Invite == "" {
						return fmt.Errorf("Введите код приглашения")
					}
					b.Password = ""
					var invite struct {
						ID string `json:"network_id"`
					}
					if e := a.Call(ctx, "GET", "/invite/"+url.PathEscape(b.Invite), nil, &invite); e != nil {
						return e
					}
					b.Name = invite.ID
				} else {
					b.Invite = ""
				}
				if b.Name == "" {
					return fmt.Errorf("Введите имя сети или код приглашения")
				}
				if e := a.Call(ctx, "POST", "/networks/"+url.PathEscape(b.Name)+"/join", map[string]string{"device_id": device, "password": b.Password, "token": b.Invite}, &n); e != nil {
					return e
				}
			}
			if e := c.refresh(ctx); e != nil {
				return e
			}
			result = n.ID
			if n.Status == "approved" {
				return c.connect(n.ID)
			}
			return nil
		case "invite":
			var v struct{ Token string }
			if e := c.call(ctx, "POST", "/invite", map[string]any{"network_id": b.NetworkID, "uses": 10, "hours": 24}, &v); e != nil {
				return e
			}
			result = v.Token
			return nil
		case "leave", "delete":
			if b.NetworkID == "" {
				return fmt.Errorf("Выберите сеть")
			}
			c.mu.Lock()
			active, device := c.activeID, c.deviceID
			c.mu.Unlock()
			verb, path, body := "DELETE", "/networks/"+url.PathEscape(b.NetworkID), any(nil)
			if method == "leave" {
				verb = "POST"
				path += "/leave"
				body = map[string]string{"device_id": device}
			}
			if e := c.call(ctx, verb, path, body, nil); e != nil {
				return e
			}
			if active == b.NetworkID {
				c.disconnect(true)
			}
			return c.refresh(ctx)

		case "remove-member", "block-member", "approve-member":
			verb := "POST"
			path := "/networks/" + url.PathEscape(b.NetworkID) + "/members/" + url.PathEscape(b.PeerID)
			if method == "remove-member" {
				verb = "DELETE"
			} else if method == "block-member" {
				path += "/block"
			} else {
				path += "/approve"
			}
			if e := c.call(ctx, verb, path, map[string]string{}, nil); e != nil {
				return e
			}
			return c.refresh(ctx)
		default:
			return fmt.Errorf("Неизвестная команда интерфейса")
		}
	})
	if e != nil {
		return nil, e
	}
	if result != nil {
		return result, nil
	}
	return c.State(), nil
}
