package app

import (
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/config"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/defaults"
)

func TestExampleConfigsAreValid(t *testing.T) {
	snap, err := defaults.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	ignored := map[string]bool{
		"BOOKORBIT_URL": true, "BOOKORBIT_ADMIN_USERNAME": true, "BOOKORBIT_ADMIN_NAME": true,
		"BOOKORBIT_ADMIN_EMAIL": true, "BOOKORBIT_RECONCILER_PRUNE": true, "BOOKORBIT_RECONCILER_INTERVAL": true,
	}
	anyEnv := func(key string) (string, bool) {
		if ignored[key] || strings.HasSuffix(key, "_FILE") {
			return "", false
		}
		return "placeholder-secret", true
	}
	for _, path := range []string{
		"../../deploy/example-full.yml",
		"../../deploy/compose/config.yml",
	} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		doc := string(data)
		if path == "../../deploy/compose/config.yml" {
			doc = "server:\n  url: http://x\n  admin:\n    password: p\n" + doc[len("server:\n  admin:\n"):]
		}
		cfg, err := config.Parse([]byte(doc), anyEnv)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if err := Validate(cfg, snap, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
}
