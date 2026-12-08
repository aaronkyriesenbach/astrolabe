package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func envFrom(values map[string]string) Env {
	return func(key string) (string, bool) {
		v, ok := values[key]
		return v, ok
	}
}

const baseConfig = `
server:
  url: http://bookorbit:3000/
  admin:
    username: admin
    name: Admin
    email: admin@example.com
    password: { env: ADMIN_PW }
  setupToken: { env: SETUP }
reconciler:
  prune: true
  interval: 30s
libraries:
  - name: Books
`

func TestParseResolvesSecretsAndSections(t *testing.T) {
	cfg, err := Parse([]byte(baseConfig), envFrom(map[string]string{"ADMIN_PW": "Passw0rd!", "SETUP": "tok-12345"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.URL != "http://bookorbit:3000" {
		t.Fatalf("url not normalised: %q", cfg.Server.URL)
	}
	if cfg.Server.Admin.Password != "Passw0rd!" || cfg.Server.SetupToken != "tok-12345" {
		t.Fatal("secret references were not resolved")
	}
	if !cfg.Reconciler.Prune || cfg.Reconciler.Interval.Seconds() != 30 {
		t.Fatalf("reconciler block misread: %+v", cfg.Reconciler)
	}
	if _, ok := cfg.Sections["libraries"]; !ok {
		t.Fatal("libraries section missing")
	}
	if _, ok := cfg.Sections["server"]; ok {
		t.Fatal("server must not leak into sections")
	}
}

func TestPruneDefaultsToOff(t *testing.T) {
	cfg, err := Parse([]byte("server:\n  url: http://x\n  admin: {username: a, password: p}\n"), envFrom(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Reconciler.Prune {
		t.Fatal("prune must default to false")
	}
}

func TestMissingSecretEnvIsAnError(t *testing.T) {
	_, err := Parse([]byte(baseConfig), envFrom(map[string]string{"SETUP": "tok"}))
	if err == nil || !strings.Contains(err.Error(), "ADMIN_PW") {
		t.Fatalf("expected an error naming ADMIN_PW, got %v", err)
	}
}

func TestSecretFromFileTrimsNewline(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pw")
	if err := os.WriteFile(path, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc := "server:\n  url: http://x\n  admin:\n    username: a\n    password: { file: " + path + " }\n"
	cfg, err := Parse([]byte(doc), envFrom(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Admin.Password != "from-file" {
		t.Fatalf("got %q", cfg.Server.Admin.Password)
	}
}

func TestEnvOverridesAndFileVariants(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tok")
	if err := os.WriteFile(path, []byte("file-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := envFrom(map[string]string{
		"BOOKORBIT_URL":                 "http://override:1",
		"BOOKORBIT_ADMIN_USERNAME":      "root",
		"BOOKORBIT_ADMIN_PASSWORD":      "env-pass",
		"BOOKORBIT_SETUP_TOKEN_FILE":    path,
		"BOOKORBIT_RECONCILER_PRUNE":    "true",
		"BOOKORBIT_RECONCILER_INTERVAL": "2m",
	})
	cfg, err := Parse([]byte("libraries: []\n"), env)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.URL != "http://override:1" || cfg.Server.Admin.Username != "root" || cfg.Server.Admin.Password != "env-pass" {
		t.Fatalf("env overrides not applied: %+v", cfg.Server)
	}
	if cfg.Server.SetupToken != "file-token" {
		t.Fatalf("_FILE variant not applied: %q", cfg.Server.SetupToken)
	}
	if !cfg.Reconciler.Prune || cfg.Reconciler.Interval.Minutes() != 2 {
		t.Fatalf("reconciler env overrides not applied: %+v", cfg.Reconciler)
	}
}

func TestUnknownServerFieldIsRejected(t *testing.T) {
	doc := "server:\n  url: http://x\n  nope: 1\n  admin: {username: a, password: p}\n"
	if _, err := Parse([]byte(doc), envFrom(nil)); err == nil || !strings.Contains(err.Error(), "server.nope") {
		t.Fatalf("expected unknown field error, got %v", err)
	}
}

func TestAdminCredentialsAreRequired(t *testing.T) {
	if _, err := Parse([]byte("server:\n  url: http://x\n"), envFrom(nil)); err == nil {
		t.Fatal("expected an error when admin credentials are missing")
	}
}

func TestRedactMasksSecrets(t *testing.T) {
	out := Redact("password=hunter2-long and token=abc", []string{"hunter2-long", "ab"})
	if strings.Contains(out, "hunter2-long") {
		t.Fatalf("secret leaked: %s", out)
	}
	if !strings.Contains(out, "token=abc") {
		t.Fatal("values shorter than four characters must not be masked")
	}
}
