package diagnostics

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
)

func TestClientJournalExportDoesNotIncludeLegacySecrets(t *testing.T) {
	c := New(t.TempDir())
	legacy := "{\"time\":\"2026-03-01T04:05:06+03:00\",\"msg\":\"ui_operation_failed\",\"error\":\"SECRET_URL\",\"operation\":\"SECRET_INVITE\",\"source\":\"SECRET_PASS\",\"relay\":\"SECRET_HOST\",\"status\":503}\n" +
		"{\"time\":\"2026-03-01T04:05:06Z\",\"msg\":\"SECRET_MESSAGE\"}\nSECRET_CRASH\n"
	if err := os.WriteFile(c.path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewJSONHandler(c, nil))
	logger.Info("vpn_connected", "ip", "SECRET_IP", "token", "SECRET_TOKEN")
	logger.Info("vpn_reconnect_scheduled", "status", 503, "retry_ms", 2000, "session_ms", 100000)
	logger.Info("SECRET_EVENT", "name", "SECRET_PC")
	result, err := c.Export()
	if err != nil || strings.Contains(result, "SECRET") ||
		!strings.Contains(result, "2026-03-01T01:05:06Z") || !strings.Contains(result, "vpn_connected") ||
		!strings.Contains(result, "\"retry_ms\":2000") || !strings.Contains(result, "\"status\":503") {
		t.Fatal("unsafe or empty diagnostic export", err)
	}
}

func TestClientJournalRotation(t *testing.T) {
	c := New(t.TempDir())
	for i := range 3 {
		if err := os.WriteFile(c.path, []byte(strings.Repeat("x", maxSize-20)), 0600); err != nil {
			t.Fatal(err)
		}
		logger := slog.New(slog.NewJSONHandler(c, nil))
		logger.Info("vpn_transport", "peers", i, "relay", "udp")
	}
	result, err := c.Export()
	if err != nil || !strings.Contains(result, "\"peers\":2") || strings.Contains(result, "xxxxx") {
		t.Fatal(err, result)
	}
	for _, name := range []string{c.path, c.path + ".1"} {
		if info, err := os.Stat(name); err != nil || info.Size() > maxSize {
			t.Fatal(fmt.Sprint("rotation failed ", err))
		}
	}
}
