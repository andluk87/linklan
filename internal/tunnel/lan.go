package tunnel

import (
	"encoding/binary"
	"net/netip"
	"time"

	"linklan/internal/model"
	"linklan/internal/protocol"
)

const (
	discoveryPerPeer = 8
	discoveryPerLAN  = 256 // Includes all copies of an outgoing announcement.
)

// All counters are owned by the active session and protected by Engine.mu.
type packetLimit struct {
	start time.Time
	used  int
}

func (l *packetLimit) take(now time.Time, count, limit int) bool {
	if now.Sub(l.start) >= time.Second {
		l.start, l.used = now, 0
	}
	if count <= 0 || count > limit-l.used {
		return false
	}
	l.used += count
	return true
}

type virtualLAN struct {
	local                  netip.Addr
	subnet                 netip.Prefix
	sent, copies, received packetLimit
}

func newVirtualLAN(id protocol.ID, n model.Network) virtualLAN {
	local, _ := netip.ParseAddr(n.IP)
	lan := virtualLAN{local: local}
	subnet, err := netip.ParsePrefix(n.Subnet)
	// Keep unicast compatible with older sessions. Enable discovery only for
	// the approved private /24 assigned by the coordinator for this session.
	if err == nil && n.ID == id.String() && n.Status == "approved" && !n.Blocked &&
		subnet.Bits() == 24 && subnet == subnet.Masked() && subnet.Contains(local) &&
		local.Is4() && local.IsPrivate() && local.As4()[3] != 0 && local.As4()[3] != 255 {
		lan.subnet = subnet
	}
	return lan
}

func (l *virtualLAN) member(p *peer) bool {
	return p.info.Online && p.info.Status == "approved" && p.channel != nil &&
		p.ip != l.local && l.subnet.Contains(p.ip) && p.ip.As4()[3] != 0 && p.ip.As4()[3] != 255
}

// Call after protocol.IPv4 validates the IPv4 version, length and MTU.
// Only complete, ordinary UDP datagrams on application ports qualify.
func (l *virtualLAN) discovery(packet []byte, dst netip.Addr) bool {
	if !l.subnet.IsValid() || len(packet) < 28 || packet[0] != 0x45 || packet[8] == 0 || packet[9] != 17 ||
		binary.BigEndian.Uint16(packet[6:8]) & ^uint16(0x4000) != 0 { // only DF may be set
		return false
	}
	udp := packet[20:]
	port := binary.BigEndian.Uint16(udp[2:4])
	if binary.BigEndian.Uint16(udp[:2]) < 1024 || port < 1024 || int(binary.BigEndian.Uint16(udp[4:6])) != len(udp) {
		return false
	}
	switch dst.As4() {
	case [4]byte{255, 255, 255, 255}:
		return true
	case [4]byte{224, 0, 2, 60}: // Minecraft Java LAN announcements only
		return port == 4445
	default:
		return dst.As4()[3] == 255 && l.subnet.Contains(dst)
	}
}

func (e *Engine) forwardIPv4(packet []byte) {
	source, destination, err := protocol.IPv4(packet)
	// Inbound packets keep their remote source even when sent to a group.
	// They cannot be sent back out if the OS reflects them into Wintun.
	if err != nil || netip.AddrFrom4(source) != e.lan.local {
		return
	}
	dst := netip.AddrFrom4(destination)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ctx.Err() != nil {
		return
	}
	if destination[3] != 255 && !dst.IsMulticast() {
		for _, p := range e.peers {
			if p.ip == dst {
				e.route(p, protocol.Data, packet)
				break
			}
		}
		return
	}
	if !e.lan.discovery(packet, dst) {
		return
	}
	now := time.Now()
	if !e.lan.sent.take(now, 1, discoveryPerPeer) || !e.lan.copies.take(now, len(e.peers), discoveryPerLAN) {
		return
	}
	// Never use the historical channel cache. Each live recipient gets one
	// ordinary, independently authenticated frame through its existing route.
	for id, p := range e.peers {
		if id != e.self && e.lan.member(p) {
			e.route(p, protocol.Data, packet)
		}
	}
}

// Called only for a frame opened by the current peer's channel, under Engine.mu.
// Deliver to the local adapter only, never fan out packets received from peers.
func (l *virtualLAN) accepts(p *peer, packet []byte) bool {
	source, destination, err := protocol.IPv4(packet)
	if err != nil || netip.AddrFrom4(source) != p.ip || p.ip == l.local {
		return false
	}
	dst := netip.AddrFrom4(destination)
	if dst == l.local {
		return true
	}
	if !l.discovery(packet, dst) || !l.member(p) {
		return false
	}
	now := time.Now()
	return p.discovery.take(now, 1, discoveryPerPeer) && l.received.take(now, 1, discoveryPerLAN)
}
