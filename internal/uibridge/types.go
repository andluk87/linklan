// Package uibridge exposes a restricted, parent/child stdio API to the WPF UI.
// Device credentials remain in Go's DPAPI store and never enter a UI response.
package uibridge

import "linklan/internal/tunnel"

type Settings struct {
	CheckUpdates        bool               `json:"checkUpdates"`
	ViewerBook          string             `json:"viewerBook"`
	ProxyHost           string             `json:"proxyHost"`
	ProxyPort           int                `json:"proxyPort"`
	ProxyUser           string             `json:"proxyUser"`
	ProxyPasswordSaved  bool               `json:"proxyPasswordSaved"`
	Server              string             `json:"server"`
	DeviceName          string             `json:"deviceName"`
	Theme               string             `json:"theme"`
	Language            string             `json:"language"`
	AutoConnect         bool               `json:"autoConnect"`
	StartAtLogon        bool               `json:"startAtLogon"`
	StartInTray         bool               `json:"startInTray"`
	NotifyDesktop       bool               `json:"notifyDesktop"`
	NotifySound         bool               `json:"notifySound"`
	RespectFocus        bool               `json:"respectFocus"`
	FirewallAllowed     bool               `json:"firewallAllowed"`
	Window              tunnel.WindowState `json:"window"`
	WindowDIP           bool               `json:"windowDip"`
	WindowLayoutVersion int                `json:"windowLayoutVersion"`
	Expanded            map[string]bool    `json:"expanded"`
}
type Peer struct {
	ID          string `json:"id"`
	UserID      string `json:"userId"`
	Name        string `json:"name"`
	IP          string `json:"ip"`
	Online      bool   `json:"online"`
	Status      string `json:"status"`
	Route       string `json:"route"`
	Measured    bool   `json:"measured"`
	Reachable   bool   `json:"reachable"`
	RTT         *int64 `json:"rttMs"`
	Fingerprint string `json:"fingerprint"`
	ViewerPort  int    `json:"viewerPort,omitempty"`
}
type Network struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	OwnerID     string `json:"ownerId"`
	Description string `json:"description"`
	Subnet      string `json:"subnet"`
	IP          string `json:"ip"`
	Mode        string `json:"mode"`
	Status      string `json:"status"`
	Blocked     bool   `json:"blocked"`
	GameListed  bool   `json:"gameListed"`
	MaxMembers  int    `json:"maxMembers"`
	Peers       []Peer `json:"peers"`
}
type State struct {
	Version         string    `json:"version"`
	Revision        uint64    `json:"revision"`
	Settings        Settings  `json:"settings"`
	APIReady        bool      `json:"apiReady"`
	Busy            bool      `json:"busy"`
	Connected       bool      `json:"connected"`
	Wanted          bool      `json:"wanted"`
	Reconnecting    bool      `json:"reconnecting"`
	Error           string    `json:"error"`
	Message         string    `json:"message"`
	ActiveNetworkID string    `json:"activeNetworkId"`
	UserID          string    `json:"userId"`
	DeviceID        string    `json:"deviceId"`
	OwnIP           string    `json:"ownIp"`
	Networks        []Network `json:"networks"`
}
type Preferences struct {
	CheckUpdates  *bool               `json:"checkUpdates"`
	ViewerBook    *string             `json:"viewerBook"`
	Theme         *string             `json:"theme"`
	Language      *string             `json:"language"`
	AutoConnect   *bool               `json:"autoConnect"`
	StartAtLogon  *bool               `json:"startAtLogon"`
	StartInTray   *bool               `json:"startInTray"`
	NotifyDesktop *bool               `json:"notifyDesktop"`
	NotifySound   *bool               `json:"notifySound"`
	RespectFocus  *bool               `json:"respectFocus"`
	Window        *tunnel.WindowState `json:"window"`
	Expanded      map[string]bool     `json:"expanded"`
}

func option(v *bool, otherwise bool) bool {
	if v == nil {
		return otherwise
	}
	return *v
}
func publicSettings(c tunnel.Config) Settings {
	return Settings{
		ViewerBook:   c.ViewerBook,
		CheckUpdates: c.CheckUpdates, ProxyHost: c.Proxy.Host, ProxyPort: c.Proxy.Port, ProxyUser: c.Proxy.User, ProxyPasswordSaved: c.Proxy.Password != "",
		Server: c.Server, DeviceName: c.DeviceName, Theme: c.Theme, Language: c.Language, AutoConnect: c.AutoConnect,
		StartAtLogon: option(c.StartAtLogon, true), StartInTray: option(c.StartInTray, true), NotifyDesktop: option(c.NotifyDesktop, true), NotifySound: option(c.NotifySound, true),
		RespectFocus: option(c.RespectFocus, true), FirewallAllowed: c.FirewallAllowed, Window: c.Window, WindowDIP: c.WindowDIP, WindowLayoutVersion: c.WindowLayoutVersion, Expanded: c.ExpandedNetworks,
	}
}
