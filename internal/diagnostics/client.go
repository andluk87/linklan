// Package diagnostics keeps a bounded client journal that can be shared
// without including account details, addresses or raw exception messages.
package diagnostics

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const maxSize = 256 << 10

type Client struct {
	mu   sync.Mutex
	path string
}

func New(dir string) *Client {
	return &Client{path: filepath.Join(dir, "client.log")}
}

// Both the writer and exporter use an allowlist. Existing installations may
// still have arbitrary error strings and runtime crash dumps in client.log.
type event struct {
	Time      time.Time `json:"time"`
	Msg       string    `json:"msg"`
	Status    int       `json:"status,omitempty"`
	Operation string    `json:"operation,omitempty"`
	Source    string    `json:"source,omitempty"`
	SessionMS int64     `json:"session_ms,omitempty"`
	RetryMS   int64     `json:"retry_ms,omitempty"`
	Code      int       `json:"code,omitempty"`
	Peers     int       `json:"peers,omitempty"`
	Direct    int       `json:"direct,omitempty"`
	Relay     string    `json:"relay,omitempty"`
}

func sanitized(line []byte) []byte {
	var e event
	if len(line) > 4096 || json.Unmarshal(line, &e) != nil || e.Time.IsZero() {
		return nil
	}
	switch e.Msg {
	case "client_started", "client_stopped", "vpn_connected", "vpn_disconnected",
		"vpn_reconnected", "vpn_reconnect_scheduled", "vpn_access_denied",
		"vpn_session_denied", "vpn_membership_revoked", "vpn_membership_delayed",
		"vpn_membership_stale", "vpn_membership_restored", "vpn_heartbeat_delayed",
		"vpn_heartbeat_restored", "vpn_read_failed", "vpn_session_rotated", "vpn_rotation_failed",
		"vpn_transport", "vpn_relay_fallback", "vpn_relay_stream_closed",
		"network_sync_failed", "ui_operation_failed":
	default:
		return nil
	}
	e.Time = e.Time.UTC()
	if e.Operation != "heartbeat" && e.Operation != "members" {
		e.Operation = ""
	}
	if e.Source != "UDP" && e.Source != "адаптера" {
		e.Source = ""
	}
	if e.Relay != "udp" && e.Relay != "tcp" && e.Relay != "pending" {
		e.Relay = ""
	}
	data, err := json.Marshal(e)
	if err != nil {
		return nil
	}
	return append(data, '\n')
}

// Write receives a single JSON record from slog. Close each append so the
// file can also be opened or rotated on Windows while the client is running.
func (c *Client) Write(p []byte) (int, error) {
	data := sanitized(p)
	if data == nil {
		return len(p), nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if fi, err := os.Lstat(c.path); err == nil {
		if !fi.Mode().IsRegular() {
			return 0, fmt.Errorf("invalid client log file")
		}
		if fi.Size()+int64(len(data)) > maxSize {
			if err = os.Rename(c.path, c.path+".1"); err != nil {
				return 0, err
			}
		}
	} else if !os.IsNotExist(err) {
		return 0, err
	}
	file, err := os.OpenFile(c.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return 0, err
	}
	_, err = file.Write(data)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	return len(p), err
}

func appendLog(out *strings.Builder, path string) error {
	fi, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("invalid client log file")
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	if fi.Size() > maxSize {
		if _, err = file.Seek(-maxSize, io.SeekEnd); err != nil {
			return err
		}
	}
	scan := bufio.NewScanner(io.LimitReader(file, maxSize))
	scan.Buffer(nil, maxSize+1)
	for scan.Scan() {
		out.Write(sanitized(scan.Bytes()))
	}
	return scan.Err()
}

func (c *Client) Export() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out strings.Builder
	for _, path := range []string{c.path + ".1", c.path} {
		if err := appendLog(&out, path); err != nil {
			return "", err
		}
	}
	return out.String(), nil
}
