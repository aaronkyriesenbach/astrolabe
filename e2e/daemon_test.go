package e2e

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aaronkyriesenbach/astrolabe/internal/jsonv"
)

const daemonConfig = `
server:
  url: http://localhost:13000
  setupToken: dev-setup-token
  admin:
    username: admin
    name: Admin
    email: admin@example.com
    password: Sup3rSecretPw
astrolabe:
  interval: 1s
settings:
  general:
    opds_enabled: false
`

func waitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func httpBody(url string) (int, string) {
	resp, err := http.Get(url)
	if err != nil {
		return 0, ""
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data)
}

func TestDaemonReconcilesContinuously(t *testing.T) {
	freshServer(t)
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte(daemonConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binaryPath, "run", "-config", path, "-log-format", "text", "-health-addr", "127.0.0.1:18080")
	var logs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		_ = cmd.Process.Signal(syscall.SIGTERM)
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
		}
	}
	defer stop()

	s := newSession(t, daemonConfig, nil)
	opdsValue := func() string {
		rows, err := s.rec.Client().JSON(context.Background(), "GET", "/app-settings", nil)
		if err != nil {
			return ""
		}
		for _, raw := range rows.(jsonv.Array) {
			row := raw.(jsonv.Object)
			if row["key"] == jsonv.String("opds_enabled") {
				return string(row["value"].(jsonv.String))
			}
		}
		return ""
	}

	waitFor(t, "the daemon to apply the config", 60*time.Second, func() bool {
		s.cycle(daemonConfig, false, false)
		return opdsValue() == "false"
	})

	if status, _ := httpBody("http://127.0.0.1:18080/healthz"); status != http.StatusOK {
		t.Fatalf("healthz returned %d", status)
	}
	if _, metrics := httpBody("http://127.0.0.1:18080/metrics"); !strings.Contains(metrics, "astrolabe_up 1") {
		t.Fatalf("unexpected metrics:\n%s", metrics)
	}
	health := exec.Command(binaryPath, "healthcheck", "-addr", "127.0.0.1:18080")
	if out, err := health.CombinedOutput(); err != nil {
		t.Fatalf("healthcheck failed: %v %s", err, out)
	}

	s.send("PATCH", "/app-settings/opds_enabled", jsonv.Object{"value": jsonv.String("true")})
	waitFor(t, "the daemon to revert a manual change", 30*time.Second, func() bool {
		return opdsValue() == "false"
	})

	updated := strings.Replace(daemonConfig, "opds_enabled: false", "opds_enabled: true", 1)
	if err := os.WriteFile(path, []byte(updated), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the daemon to pick up an edited config", 30*time.Second, func() bool {
		return opdsValue() == "true"
	})

	stop()
	if !strings.Contains(logs.String(), "level=INFO") {
		t.Fatalf("daemon produced no logs:\n%s", logs.String())
	}
}
