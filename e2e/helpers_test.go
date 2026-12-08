package e2e

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/app"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/config"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/defaults"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/engine"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
)

const (
	serverURL  = "http://localhost:13000"
	adminPass  = "Sup3rSecretPw"
	setupToken = "dev-setup-token"
)

var binaryPath string

func TestMain(m *testing.M) {
	if os.Getenv("BOOKORBIT_E2E") == "" {
		fmt.Println("skipping e2e tests: set BOOKORBIT_E2E=1 (needs docker compose and network access to ghcr.io)")
		os.Exit(0)
	}
	dir, err := os.MkdirTemp("", "bookorbit-e2e")
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	binaryPath = filepath.Join(dir, "bookorbit-reconciler")
	build := exec.Command("go", "build", "-o", binaryPath, "../cmd/bookorbit-reconciler")
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		fmt.Println("build failed:", err)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func compose(t *testing.T, args ...string) string {
	t.Helper()
	full := append([]string{"compose", "-f", "../tools/spec/compose.yml"}, args...)
	cmd := exec.Command("docker", full...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out.String())
	}
	return out.String()
}

func freshServer(t *testing.T) {
	t.Helper()
	compose(t, "down", "-v")
	compose(t, "up", "-d")
	deadline := time.Now().Add(3 * time.Minute)
	for {
		resp, err := http.Get(serverURL + "/api/v1/health")
		if err == nil {
			ok := resp.StatusCode == http.StatusOK
			resp.Body.Close()
			if ok {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("BookOrbit did not become healthy")
		}
		time.Sleep(2 * time.Second)
	}
	compose(t, "exec", "-T", "app", "sh", "-c", "mkdir -p /books/ebooks /books/audio /books/comics && chmod -R 777 /books")
	t.Cleanup(func() { compose(t, "down", "-v") })
}

type cliResult struct {
	stdout string
	stderr string
	exit   int
}

func runCLI(t *testing.T, configYAML string, env []string, args ...string) cliResult {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte(configYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	full := append([]string{args[0], "-config", path, "-log-format", "text"}, args[1:]...)
	cmd := exec.Command(binaryPath, full...)
	cmd.Env = append(os.Environ(), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	res := cliResult{stdout: stdout.String(), stderr: stderr.String()}
	if exitErr, ok := err.(*exec.ExitError); ok {
		res.exit = exitErr.ExitCode()
	} else if err != nil {
		t.Fatalf("running CLI: %v", err)
	}
	return res
}

func envFrom(values map[string]string) config.Env {
	return func(key string) (string, bool) {
		v, ok := values[key]
		return v, ok
	}
}

type session struct {
	t    *testing.T
	rec  *app.Reconciler
	snap defaults.Snapshot
	env  config.Env
}

func newSession(t *testing.T, configYAML string, env map[string]string) *session {
	t.Helper()
	snap, err := defaults.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	s := &session{t: t, snap: snap, env: envFrom(env)}
	cfg := s.parse(configYAML)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s.rec = app.New(cfg, snap, log)
	return s
}

func (s *session) parse(configYAML string) *config.Config {
	s.t.Helper()
	cfg, err := config.Parse([]byte(configYAML), s.env)
	if err != nil {
		s.t.Fatal(err)
	}
	return cfg
}

func (s *session) cycle(configYAML string, apply, prune bool) *engine.Report {
	s.t.Helper()
	cfg := s.parse(configYAML)
	return s.run(cfg, apply, prune)
}

func (s *session) cycleMutated(configYAML string, mutate func(sections jsonv.Object), apply, prune bool) *engine.Report {
	s.t.Helper()
	cfg := s.parse(configYAML)
	mutate(cfg.Sections)
	return s.run(cfg, apply, prune)
}

func (s *session) run(cfg *config.Config, apply, prune bool) *engine.Report {
	s.t.Helper()
	cfg.Reconciler.Prune = prune
	s.rec.SetConfig(cfg)
	report, err := s.rec.Cycle(context.Background(), apply)
	if err != nil {
		s.t.Fatal(err)
	}
	if len(report.Failed) > 0 {
		s.t.Fatalf("failures: %v", report.Failed)
	}
	return report
}

func (s *session) get(path string) jsonv.Value {
	s.t.Helper()
	v, err := s.rec.Client().JSON(context.Background(), "GET", path, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	return v
}

func (s *session) send(method, path string, body jsonv.Object) {
	s.t.Helper()
	var payload jsonv.Value
	if body != nil {
		payload = body
	}
	if _, err := s.rec.Client().JSON(context.Background(), method, path, payload); err != nil {
		s.t.Fatal(err)
	}
}

func settingValue(t *testing.T, rows jsonv.Value, key string) string {
	t.Helper()
	for _, raw := range rows.(jsonv.Array) {
		row := raw.(jsonv.Object)
		if row["key"] == jsonv.String(key) {
			return string(row["value"].(jsonv.String))
		}
	}
	t.Fatalf("setting %s not found", key)
	return ""
}

func names(list jsonv.Value, key string) []string {
	var out []string
	for _, raw := range list.(jsonv.Array) {
		if v, ok := raw.(jsonv.Object)[key].(jsonv.String); ok {
			out = append(out, string(v))
		}
	}
	return out
}

func contains(items []string, want string) bool {
	for _, i := range items {
		if i == want {
			return true
		}
	}
	return false
}

func describe(report *engine.Report) string {
	var lines []string
	for _, c := range report.Changes {
		if c.IsDrift() || c.Action == engine.ActionUnmanaged {
			lines = append(lines, c.String())
		}
	}
	return strings.Join(lines, "\n")
}
