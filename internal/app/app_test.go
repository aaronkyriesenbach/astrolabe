package app

import (
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/config"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/defaults"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/kinds"
)

func parseConfig(t *testing.T, body string) *config.Config {
	t.Helper()
	doc := "server:\n  url: http://x\n  admin: {username: a, password: p}\n" + body
	cfg, err := config.Parse([]byte(doc), func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func validate(t *testing.T, body string) error {
	t.Helper()
	snap, err := defaults.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	return Validate(parseConfig(t, body), snap, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestValidateAcceptsKnownSections(t *testing.T) {
	body := `
settings:
  general:
    opds_enabled: false
  uploadFilePattern: "{title}"
libraries:
  - name: Books
    icon: book
    folders: [/books]
metadata:
  providers:
    google: {enabled: true}
`
	if err := validate(t, body); err != nil {
		t.Fatal(err)
	}
}

func TestValidateRejectsUnknownSection(t *testing.T) {
	err := validate(t, "bogus: {}\n")
	if err == nil || !strings.Contains(err.Error(), "bogus") {
		t.Fatalf("expected an unknown section error, got %v", err)
	}
}

func TestValidateRejectsUnknownNestedSection(t *testing.T) {
	err := validate(t, "settings:\n  nope: 1\n")
	if err == nil || !strings.Contains(err.Error(), "settings.nope") {
		t.Fatalf("expected an unknown section error, got %v", err)
	}
}

func TestValidateRejectsTypoedField(t *testing.T) {
	err := validate(t, "libraries:\n  - name: Books\n    icon: book\n    folders: [/b]\n    wach: true\n")
	if err == nil || !strings.Contains(err.Error(), "wach") {
		t.Fatalf("expected an unknown field error, got %v", err)
	}
}

func TestValidateRejectsWrongFieldType(t *testing.T) {
	err := validate(t, "libraries:\n  - name: Books\n    icon: book\n    folders: [/b]\n    watch: \"yes\"\n")
	if err == nil || !strings.Contains(err.Error(), "watch") {
		t.Fatalf("expected a type error, got %v", err)
	}
}

func TestValidateRejectsUnknownGeneralSetting(t *testing.T) {
	err := validate(t, "settings:\n  general:\n    not_a_setting: true\n")
	if err == nil || !strings.Contains(err.Error(), "not_a_setting") {
		t.Fatalf("expected an unknown setting error, got %v", err)
	}
}

func TestValidateRejectsMissingCollectionKey(t *testing.T) {
	err := validate(t, "libraries:\n  - icon: book\n")
	if err == nil || !strings.Contains(err.Error(), "name") {
		t.Fatalf("expected a missing key error, got %v", err)
	}
}

func TestEverySectionPathIsReachableFromTheTree(t *testing.T) {
	all := kinds.All()
	leaves, prefixes := sectionTree(all)
	for _, k := range all {
		if !leaves[strings.Join(k.Section(), ".")] {
			t.Fatalf("%s is not registered as a leaf", k.Name())
		}
	}
	if !prefixes["settings"] || !prefixes["metadata"] {
		t.Fatal("nested sections must be registered as prefixes")
	}
	if err := ValidateSections(all, jsonv.Object{}); err != nil {
		t.Fatal(err)
	}
}

func TestVersionGate(t *testing.T) {
	r := &Reconciler{
		cfg:  parseConfig(t, ""),
		snap: defaults.Snapshot{Version: "v3.12.0"},
		log:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if err := r.checkVersion("v3.12.4"); err != nil {
		t.Fatalf("patch differences are fine: %v", err)
	}
	if err := r.checkVersion("v3.14.0"); err != nil {
		t.Fatalf("minor differences only warn: %v", err)
	}
	if err := r.checkVersion("v4.0.0"); err == nil {
		t.Fatal("a major version difference must be refused")
	}
	r.cfg.Reconciler.AllowVersionSkew = true
	if err := r.checkVersion("v4.0.0"); err != nil {
		t.Fatalf("allowVersionSkew should permit it: %v", err)
	}
}
