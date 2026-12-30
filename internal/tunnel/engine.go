package tunnel

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"syscall"
	"time"

	"linklan/internal/model"
	"linklan/internal/protocol"
	"linklan/internal/stun"
)

type Adapter interface {
	Read([]byte) (int, error)
	Write([]byte) error
	Close() error
}
type AdapterFactory func(model.Network) (Adapter, error)
type PeerStatus struct {
	Peer      model.Peer
	Route     string
	Latency   int64
	LastError string
}
type peer struct {
	info       model.Peer
	ip         netip.Addr
	discovery  packetLimit
	channel    *protocol.Channel
	direct     *net.UDPAddr
	candidate  *net.UDPAddr
	lastDirect time.Time
	probe      []byte
	sent       time.Time
	latency    int64
}

func (p *peer) directReady() bool {
	return p.direct != nil && time.Since(p.lastDirect) < 6*time.Second
}

type Engine struct {
	api             *API
	session         model.TunnelSession
	self            protocol.ID
	network         protocol.ID
	lan             virtualLAN
	private         *ecdh.PrivateKey
	key             []byte
	conn            *net.UDPConn
	relay, stun     *net.UDPAddr
	adapter         Adapter
	cancel          context.CancelFunc
	ctx             context.Context
	wg              sync.WaitGroup
	mu              sync.Mutex
	peers           map[protocol.ID]*peer
	channels        map[string]*peer
	relaySequence   uint64
	nonce           []byte
	relayReady      bool
	lastUDPRelay    time.Time
	stream          *relayStream
	wake            chan struct{}
	started         time.Time
	lastSync        time.Time
	errorText       string
	OnStatus        func(string)
	rotationDue     bool
	syncPaused      bool
	closeOnce       sync.Once
	readFailure     sync.Once
	stunTransaction []byte
	External        string
}

func Start(parent context.Context, api *API, network string, factory AdapterFactory, status func(string)) (*Engine, error) {
	ctx, cancel := context.WithCancel(parent)
	e := &Engine{api: api, ctx: ctx, cancel: cancel, peers: map[protocol.ID]*peer{}, channels: map[string]*peer{}, wake: make(chan struct{}, 1), OnStatus: status}
	cleanup := func(err error) (*Engine, error) { e.Close(); return nil, err }
	var err error
	e.private, err = ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return cleanup(err)
	}
	profile := api.Profile()
	e.self, err = protocol.ParseID(profile.DeviceID)
	if err != nil {
		return cleanup(err)
	}
	e.network, err = protocol.ParseID(network)
	if err != nil {
		return cleanup(err)
	}
	e.conn, err = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return cleanup(err)
	}
	e.conn.SetReadBuffer(4 * 1024 * 1024)
	// Discover the local IPv4 used toward the server without leaking VPN packets.
	u := strings.TrimPrefix(strings.TrimPrefix(api.Base, "https://"), "http://")
	u = strings.Split(u, "/")[0]
	host, _, splitErr := net.SplitHostPort(u)
	if splitErr != nil {
		host = u
	}
	localEndpoint := ""
	probeConn, err := (&net.Dialer{}).DialContext(ctx, "udp4", net.JoinHostPort(host, "3478"))
	if err == nil {
		local := probeConn.LocalAddr().(*net.UDPAddr).IP
		probeConn.Close()
		if local.IsPrivate() {
			localEndpoint = net.JoinHostPort(local.String(), fmt.Sprint(e.conn.LocalAddr().(*net.UDPAddr).Port))
		}
	}
	var challenge struct{ Challenge string }
	if err = api.Call(ctx, "POST", "/devices/"+profile.DeviceID+"/challenge", map[string]string{}, &challenge); err != nil {
		return cleanup(err)
	}
	ephemeral := base64.RawStdEncoding.EncodeToString(e.private.PublicKey().Bytes())
	private, err := base64.RawStdEncoding.DecodeString(profile.PrivateKey)
	if err != nil || len(private) != 64 {
		return cleanup(fmt.Errorf("Некорректный ключ устройства"))
	}
	proof := model.SessionProof(challenge.Challenge, profile.DeviceID, network, ephemeral, localEndpoint)
	sig := base64.RawStdEncoding.EncodeToString(ed25519.Sign(ed25519.PrivateKey(private), []byte(proof)))
	body := map[string]string{"network_id": network, "challenge": challenge.Challenge, "signature": sig, "ephemeral_key": ephemeral, "local_endpoint": localEndpoint}
	if err = api.Call(ctx, "POST", "/devices/"+profile.DeviceID+"/session", body, &e.session); err != nil {
		return cleanup(err)
	}
	e.lan = newVirtualLAN(e.network, e.session.Network)
	e.key, err = base64.RawURLEncoding.DecodeString(e.session.RelayKey)
	if err != nil || len(e.key) != 32 {
		return cleanup(fmt.Errorf("Некорректный ключ relay"))
	}
	e.relay, err = net.ResolveUDPAddr("udp4", e.session.RelayAddress)
	if err != nil {
		return cleanup(err)
	}
	e.stun, err = net.ResolveUDPAddr("udp4", e.session.STUNAddress)
	if err != nil {
		return cleanup(err)
	}
	e.adapter, err = factory(e.session.Network)
	if err != nil {
		return cleanup(err)
	}
	if err = e.update(e.session.Peers); err != nil {
		return cleanup(err)
	}
	e.nonce = make([]byte, 16)
	rand.Read(e.nonce)
	e.started = time.Now()
	e.lastSync = e.started
	slog.Info("vpn_connected")
	e.say("VPN подключён · " + e.session.Network.IP)
	e.wg.Go(e.receive)
	e.wg.Go(e.readAdapter)
	e.wg.Go(e.keepAlive)
	e.wg.Go(e.maintain)
	e.wg.Go(e.heartbeat)
	e.wg.Go(e.realtime)
	e.wg.Go(e.relayFallback)
	return e, nil
}
func (e *Engine) say(s string) {
	if e.OnStatus != nil {
		e.OnStatus(s)
	}
}
func (e *Engine) update(peers []model.Peer) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	next := map[protocol.ID]*peer{}
	var errors []string
	for _, p := range peers {
		if p.ID == e.self.String() || !p.Online || p.Status != "approved" {
			continue
		}
		id, err := protocol.ParseID(p.ID)
		if err != nil {
			continue
		}
		pub, err := base64.RawStdEncoding.DecodeString(p.PublicKey)
		if err != nil || len(pub) != 32 {
			continue
		}
		sig, err := base64.RawStdEncoding.DecodeString(p.SessionSignature)
		if err != nil || !ed25519.Verify(pub, []byte(model.SessionProof(p.SessionChallenge, p.ID, e.network.String(), p.EphemeralKey, p.LocalEndpoint)), sig) {
			errors = append(errors, "Неверная подпись "+p.Name)
			continue
		}
		if err = e.api.Pin(p.ID, p.PublicKey); err != nil {
			errors = append(errors, err.Error())
			continue
		}
		if e.channels == nil {
			e.channels = map[string]*peer{}
		}
		cacheKey := p.ID + "|" + p.EphemeralKey
		old := e.channels[cacheKey]
		ip, _ := netip.ParseAddr(p.IP)
		if old != nil && old.info.EphemeralKey == p.EphemeralKey {
			old.info = p
			old.ip = ip
			next[id] = old
			continue
		}
		remote, err := base64.RawStdEncoding.DecodeString(p.EphemeralKey)
		if err != nil {
			continue
		}
		ch, err := protocol.NewChannel(e.network, e.self, id, e.private, remote)
		if err != nil {
			continue
		}
		if len(e.channels) >= 8192 {
			e.cancel()
			return fmt.Errorf("Ротация ключей сеанса")
		}
		current := &peer{info: p, ip: ip, channel: ch, latency: -1}
		next[id] = current
		e.channels[cacheKey] = current
	}
	e.peers = next
	e.lastSync = time.Now()
	e.session.Peers = peers
	if len(errors) > 0 {
		e.errorText = strings.Join(errors, "; ")
	}
	return nil
}
func (e *Engine) Status() []PeerStatus {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := []PeerStatus{}
	for _, info := range e.session.Peers {
		route := "Offline"
		lat := int64(-1)
		if info.ID == e.self.String() {
			route = "Это устройство"
		}
		id, _ := protocol.ParseID(info.ID)
		if p := e.peers[id]; p != nil {
			if p.directReady() {
				route = "P2P"
				lat = p.latency
			} else if e.relayReady {
				route = "Relay"
				if e.stream != nil {
					route = "Relay TCP"
				}
				lat = p.latency
			} else {
				route = "Подключение"
			}
		}
		out = append(out, PeerStatus{info, route, lat, e.errorText})
	}
	return out
}
func (e *Engine) sendRelay(p *peer, frame []byte) {
	if !e.relayReady {
		return
	}
	e.relaySequence++
	wrapped := protocol.WrapRelay(e.self, e.relaySequence, e.key, frame)
	e.writeRelay(wrapped)
}
func (e *Engine) route(p *peer, kind byte, payload []byte) {
	frame, err := p.channel.Seal(kind, payload)
	if err != nil {
		e.errorText = "Требуется новый сеанс VPN"
		return
	}
	if p.directReady() {
		if _, err := e.conn.WriteToUDP(frame, p.direct); err == nil {
			return
		}
		// Keep the address for the next probe, but stop routing data to it.
		p.lastDirect = time.Time{}
	}
	e.sendRelay(p, frame)
}
func validEndpoint(s string) (*net.UDPAddr, bool) {
	a, err := net.ResolveUDPAddr("udp4", s)
	if err != nil || a.IP == nil || a.Port < 1024 || a.IP.IsLoopback() || a.IP.IsLinkLocalUnicast() || a.IP.IsMulticast() || a.IP.IsUnspecified() {
		return nil, false
	}
	return a, true
}
func (e *Engine) probePeer(p *peer) {
	payload := make([]byte, 16)
	rand.Read(payload)
	p.probe = payload
	p.sent = time.Now()
	targets := map[string]*net.UDPAddr{}
	for _, s := range []string{p.info.Endpoint, p.info.LocalEndpoint} {
		if a, ok := validEndpoint(s); ok {
			targets[a.String()] = a
		}
	}
	if p.direct != nil {
		targets[p.direct.String()] = p.direct
	}
	if p.candidate != nil {
		targets[p.candidate.String()] = p.candidate
		p.candidate = nil
	}
	for _, a := range targets {
		frame, err := p.channel.Seal(protocol.Probe, payload)
		if err == nil {
			e.conn.WriteToUDP(frame, a)
		}
	}
	// Relay probes report remote liveness; they never mark a connection as P2P.
	frame, err := p.channel.Seal(protocol.Probe, payload)
	if err == nil {
		e.sendRelay(p, frame)
	}
}

// The session owner waits for Done and closes both readers. Calling Close
// from a reader would wait for that same goroutine to exit.
func (e *Engine) failRead(source string, err error) {
	e.readFailure.Do(func() {
		if e.ctx.Err() == nil {
			e.cancel()
			code, _ := errors.AsType[syscall.Errno](err)
			slog.Warn("vpn_read_failed", "source", source, "code", int(code))
			e.say(fmt.Sprintf("VPN: ошибка чтения %s: %v", source, err))
		}
	})
}
func (e *Engine) readAdapter() {
	buf := make([]byte, protocol.MTU)
	read := e.adapter.Read
	if a, ok := e.adapter.(sessionAdapter); ok {
		read = func(b []byte) (int, error) { return a.ReadContext(e.ctx, b) }
	}
	for e.ctx.Err() == nil {
		n, err := read(buf)
		if err != nil {
			e.failRead("адаптера", err)
			return
		}
		e.forwardIPv4(buf[:n])
	}
}
func (e *Engine) receive() {
	buf := make([]byte, 1600)
	for e.ctx.Err() == nil {
		n, remote, err := e.conn.ReadFromUDP(buf)
		if err != nil {
			if datagramError(err) {
				continue
			}
			e.failRead("UDP", err)
			return
		}
		b := buf[:n]
		if remote.String() == e.stun.String() && stun.Is(b) {
			e.mu.Lock()
			transaction := append([]byte{}, e.stunTransaction...)
			e.mu.Unlock()
			if a, err := stun.ParseResponse(b, transaction); err == nil {
				e.mu.Lock()
				e.External = a.String()
				e.mu.Unlock()
			}
			continue
		}
		e.handleFrame(b, remote)
	}
}

// A nil remote denotes the authenticated relay stream, never a direct peer.
// Both transports use the same LL* handshake, peer verification and IP checks.
func (e *Engine) handleFrame(b []byte, remote *net.UDPAddr) {
	isRelay := remote == nil || remote.Port == e.relay.Port && remote.IP.Equal(e.relay.IP)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ctx.Err() != nil || (isRelay && (remote == nil) != (e.stream != nil)) {
		return
	}
	if isRelay && len(b) == 68 {
		if string(b[4:20]) != string(e.self[:]) || string(b[20:36]) != string(e.nonce) {
			return
		}
		switch string(b[:4]) {
		case "LLC1":
			out := make([]byte, 100)
			copy(out, "LLA1")
			copy(out[4:68], b[4:68])
			copy(out[68:], protocol.MAC(e.key, out[:68]))
			e.writeRelay(out)
		case "LLO1":
			if !protocol.CheckMAC(e.key, b[:36], b[36:]) {
				return
			}
			if e.stream == nil {
				e.lastUDPRelay = time.Now()
			} else {
				e.stream.confirmed = time.Now()
			}
			if !e.relayReady {
				e.relayReady = true
				select {
				case e.wake <- struct{}{}:
				default:
				}
			}
		}
		return
	}
	h, err := protocol.Parse(b)
	if err != nil {
		return
	}
	p := e.peers[h.Source]
	if p == nil {
		return
	}
	h, payload, err := p.channel.Open(b)
	if err != nil {
		return
	}
	switch h.Kind {
	case protocol.Probe:
		frame, err := p.channel.Seal(protocol.ProbeAck, payload)
		if err == nil {
			if isRelay {
				e.sendRelay(p, frame)
			} else {
				p.candidate = remote
				e.conn.WriteToUDP(frame, remote)
			}
		}
	case protocol.ProbeAck:
		if string(payload) == string(p.probe) && !p.sent.IsZero() {
			if !isRelay {
				p.direct = remote
				p.lastDirect = time.Now()
				p.latency = time.Since(p.sent).Milliseconds()
				// Multiple endpoints may answer the same probe. Keep the first
				// direct answer instead of switching on each slower one.
				p.sent = time.Time{}
			} else if !p.directReady() {
				p.latency = time.Since(p.sent).Milliseconds()
			}
		}
	case protocol.Data:
		if e.lan.accepts(p, payload) {
			if !isRelay {
				// Receiving data proves only one direction. Check the return
				// path during the next probe round before using it for data.
				p.candidate = remote
			}
			e.adapter.Write(payload)
		}
	}
}

func (e *Engine) hello() {
	e.udpHello()
	request, err := stun.Request()
	if err == nil {
		e.mu.Lock()
		e.stunTransaction = append([]byte{}, request[8:20]...)
		e.mu.Unlock()
		e.conn.WriteToUDP(request, e.stun)
	}
}
func (e *Engine) realtime() {
	backoff := time.Second
	for {
		if e.ctx.Err() != nil {
			return
		}
		token, err := e.api.Token(e.ctx)
		if err != nil {
			select {
			case <-e.ctx.Done():
				return
			case <-time.After(backoff):
			}
			continue
		}
		address := strings.Replace(strings.Replace(e.api.Base, "https://", "wss://", 1), "http://", "ws://", 1) + "/ws"
		d := e.api.websocketDialer()
		conn, _, err := d.DialContext(e.ctx, address, http.Header{"Authorization": []string{"Bearer " + token}})
		if err == nil {
			backoff = time.Second
			conn.SetReadLimit(8192)
			finished := make(chan struct{})
			go func() {
				select {
				case <-e.ctx.Done():
					conn.Close()
				case <-finished:
				}
			}()
			for {
				if _, _, err = conn.ReadMessage(); err != nil {
					break
				}
				select {
				case e.wake <- struct{}{}:
				default:
				}
			}
			close(finished)
			conn.Close()
		}
		select {
		case <-e.ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}
func (e *Engine) Done() <-chan struct{} { return e.ctx.Done() }
func ProbeTimestamp(p []byte) uint64 {
	if len(p) < 8 {
		return 0
	}
	return binary.BigEndian.Uint64(p)
}
