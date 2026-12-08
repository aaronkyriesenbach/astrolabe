package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/client"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/defaults"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/fakeserver"
)

func writeConfig(t *testing.T, url, password string) string {
	t.Helper()
	doc := "server:\n  url: " + url + "\n  admin:\n    username: admin\n    password: " + password + "\nreconciler:\n  interval: 50ms\n"
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRunStopsAfterOneRejectedLogin(t *testing.T) {
	s := fakeserver.New()
	defer s.Close()
	previous := LockoutCooldown
	LockoutCooldown = 50 * time.Millisecond
	defer func() { LockoutCooldown = previous }()

	snap, err := defaults.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{ConfigPath: writeConfig(t, s.URL, "wrong-password"), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err = Run(ctx, opts, snap, "")
	if !errors.Is(err, client.ErrInvalidCredentials) {
		t.Fatalf("expected the rejected login to end the run, got %v", err)
	}
	if logins, _, _ := s.Counts(); logins != 1 {
		t.Fatalf("a rejected login must be attempted exactly once, saw %d", logins)
	}
}

func TestRunKeepsReconcilingWhenCycleErrorsAreTransient(t *testing.T) {
	s := fakeserver.New()
	defer s.Close()
	snap, err := defaults.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{ConfigPath: writeConfig(t, s.URL, "Sup3rSecretPw"), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	if err := Run(ctx, opts, snap, ""); err != nil {
		t.Fatalf("a healthy run should stop cleanly when cancelled: %v", err)
	}
	if logins, _, _ := s.Counts(); logins != 1 {
		t.Fatalf("the session must be reused between cycles, saw %d logins", logins)
	}
}
