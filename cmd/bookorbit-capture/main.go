package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/client"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/defaults"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/engine"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/kinds"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	url := flag.String("url", "http://localhost:13000", "BookOrbit base URL (a fresh instance)")
	username := flag.String("username", "admin", "admin username to create")
	password := flag.String("password", "Sup3rSecretPw", "admin password to create")
	token := flag.String("setup-token", "dev-setup-token", "SETUP_BOOTSTRAP_TOKEN of the instance")
	out := flag.String("out", "internal/defaults/data.go", "Go file to write")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	c := client.New(*url, &http.Client{Timeout: 60 * time.Second}, log)
	result, err := c.Bootstrap(ctx, client.BootstrapOptions{
		Admin:        client.Credentials{Username: *username, Password: *password},
		Name:         "Capture Admin",
		Email:        "capture@example.com",
		SetupToken:   *token,
		ReadyTimeout: 2 * time.Minute,
	})
	if err != nil {
		return err
	}
	if !result.CreatedAdmin {
		return fmt.Errorf("the instance at %s was already set up; capture needs a fresh server", *url)
	}

	rt := engine.NewRuntime(c, log, engine.Defaults{})
	rt.Apply = true
	kinds.RegisterRefs(rt)

	libName, libPath := kinds.CaptureLibrary()
	probe := jsonv.Object{"name": jsonv.String(libName), "icon": jsonv.String("book"), "folders": jsonv.Array{jsonv.String(libPath)}}
	created, err := c.JSON(ctx, "POST", "/libraries", probe)
	if err != nil {
		return fmt.Errorf("creating capture library (does %s exist in the container?): %w", libPath, err)
	}
	rt.Refs.Invalidate()

	snap := defaults.Snapshot{Version: result.Version, Kinds: engine.Defaults{}}
	ordered, err := engine.Order(kinds.All())
	if err != nil {
		return err
	}
	failures := 0
	for _, k := range ordered {
		value, err := k.Capture(ctx, rt)
		if err != nil {
			failures++
			log.Error("capture failed", "kind", k.Name(), "error", err.Error())
			continue
		}
		rt.Refs.Invalidate()
		if value == nil {
			log.Info("no defaults captured", "kind", k.Name())
			continue
		}
		snap.Kinds[k.Name()] = value
		log.Info("captured", "kind", k.Name())
	}
	if obj, ok := created.(jsonv.Object); ok {
		if err := rt.DeleteRetry(ctx, "/libraries/"+engine.PathID(obj["id"])); err != nil {
			log.Warn("could not remove capture library", "error", err.Error())
		}
	}
	source := "package defaults\n\nvar raw = []byte(" + strconv.Quote(string(defaults.Marshal(snap))) + ")\n"
	if err := os.WriteFile(*out, []byte(source), 0o644); err != nil {
		return err
	}
	log.Info("wrote defaults snapshot", "file", *out, "version", result.Version, "kinds", len(snap.Kinds), "failures", failures)
	if failures > 0 {
		return fmt.Errorf("%d kind(s) failed to capture", failures)
	}
	return nil
}
