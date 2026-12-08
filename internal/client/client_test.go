package client_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/client"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/fakeserver"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
)

func newClient(s *fakeserver.Server) *client.Client {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return client.New(s.URL, &http.Client{Timeout: 5 * time.Second}, log)
}

func options(s *fakeserver.Server) client.BootstrapOptions {
	return client.BootstrapOptions{
		Admin:        client.Credentials{Username: "admin", Password: "Sup3rSecretPw"},
		Name:         "Admin",
		Email:        "admin@example.com",
		SetupToken:   s.SetupToken,
		ReadyTimeout: 5 * time.Second,
	}
}

func TestBootstrapCreatesAdminOnFreshServer(t *testing.T) {
	s := fakeserver.New()
	defer s.Close()
	s.SetNeedsSetup(true)
	c := newClient(s)
	result, err := c.Bootstrap(context.Background(), options(s))
	if err != nil {
		t.Fatal(err)
	}
	if !result.CreatedAdmin || result.Version != "v3.12.0" {
		t.Fatalf("unexpected result %+v", result)
	}
	logins, setups, _ := s.Counts()
	if setups != 1 || logins != 0 {
		t.Fatalf("setup should hand out a session without a login: logins=%d setups=%d", logins, setups)
	}
}

func TestBootstrapDryRunDoesNotCreateAdmin(t *testing.T) {
	s := fakeserver.New()
	defer s.Close()
	s.SetNeedsSetup(true)
	opts := options(s)
	opts.DryRun = true
	result, err := newClient(s).Bootstrap(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if !result.NeedsSetup || result.CreatedAdmin {
		t.Fatalf("unexpected result %+v", result)
	}
	if _, setups, _ := s.Counts(); setups != 0 {
		t.Fatal("dry run created the administrator")
	}
}

func TestBootstrapLogsInWhenAlreadySetUp(t *testing.T) {
	s := fakeserver.New()
	defer s.Close()
	result, err := newClient(s).Bootstrap(context.Background(), options(s))
	if err != nil {
		t.Fatal(err)
	}
	if result.CreatedAdmin {
		t.Fatal("must not report a created admin")
	}
	if logins, setups, _ := s.Counts(); logins != 1 || setups != 0 {
		t.Fatalf("logins=%d setups=%d", logins, setups)
	}
}

func TestBootstrapWrongPasswordLogsInExactlyOnce(t *testing.T) {
	s := fakeserver.New()
	defer s.Close()
	opts := options(s)
	opts.Admin.Password = "wrong-password"
	c := newClient(s)
	if _, err := c.Bootstrap(context.Background(), opts); !errors.Is(err, client.ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials, got %v", err)
	}
	if logins, _, _ := s.Counts(); logins != 1 {
		t.Fatalf("a rejected login must not be retried, saw %d attempts", logins)
	}
}

func TestBootstrapRejectsWrongSetupToken(t *testing.T) {
	s := fakeserver.New()
	defer s.Close()
	s.SetNeedsSetup(true)
	opts := options(s)
	opts.SetupToken = "nope"
	if _, err := newClient(s).Bootstrap(context.Background(), opts); !errors.Is(err, client.ErrSetupTokenRejected) {
		t.Fatalf("expected ErrSetupTokenRejected, got %v", err)
	}
}

func TestBootstrapNeedsSetupInputs(t *testing.T) {
	s := fakeserver.New()
	defer s.Close()
	s.SetNeedsSetup(true)
	opts := options(s)
	opts.SetupToken = ""
	if _, err := newClient(s).Bootstrap(context.Background(), opts); err == nil {
		t.Fatal("expected an error when setup inputs are missing")
	}
}

func TestBootstrapRefusesWhenLocalAuthDisabled(t *testing.T) {
	s := fakeserver.New()
	defer s.Close()
	s.LocalAuth = false
	if _, err := newClient(s).Bootstrap(context.Background(), options(s)); !errors.Is(err, client.ErrLocalAuthDisabled) {
		t.Fatalf("expected ErrLocalAuthDisabled, got %v", err)
	}
}

func TestJSONStripDropsRejectedFields(t *testing.T) {
	s := fakeserver.New()
	defer s.Close()
	c := newClient(s)
	if _, err := c.Bootstrap(context.Background(), options(s)); err != nil {
		t.Fatal(err)
	}
	body := jsonv.Object{"name": jsonv.String("x"), "createdAt": jsonv.String("now"), "lastTestOk": jsonv.Null{}}
	_, stripped, err := c.JSONStrip(context.Background(), "POST", "/items", body)
	if err != nil {
		t.Fatal(err)
	}
	if len(stripped) != 2 {
		t.Fatalf("expected two stripped fields, got %v", stripped)
	}
	if len(s.Snapshot()) != 1 {
		t.Fatal("the item should have been created once after stripping")
	}
	if _, present := body["createdAt"]; !present {
		t.Fatal("JSONStrip must not mutate the caller's body")
	}
}

func TestJSONStripStopsOnOtherErrors(t *testing.T) {
	s := fakeserver.New()
	defer s.Close()
	c := newClient(s)
	if _, err := c.Bootstrap(context.Background(), options(s)); err != nil {
		t.Fatal(err)
	}
	_, _, err := c.JSONStrip(context.Background(), "PUT", "/items/99", jsonv.Object{"name": jsonv.String("x")})
	if !client.IsStatus(err, 404) {
		t.Fatalf("expected a 404, got %v", err)
	}
}

func TestExpiredTokenIsRenewedThroughTheRefreshCookie(t *testing.T) {
	s := fakeserver.New()
	defer s.Close()
	s.ExpiresAt = "2000-01-01T00:00:00.000Z"
	c := newClient(s)
	if _, err := c.Bootstrap(context.Background(), options(s)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.JSON(context.Background(), "GET", "/items", nil); err != nil {
		t.Fatal(err)
	}
	logins, _, refreshes := s.Counts()
	if refreshes == 0 {
		t.Fatal("an expired token should be renewed through /auth/refresh")
	}
	if logins != 1 {
		t.Fatalf("renewal must not fall back to a fresh login, saw %d logins", logins)
	}
}
