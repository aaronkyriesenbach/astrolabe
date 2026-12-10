package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/aaronkyriesenbach/astrolabe/internal/app"
	"github.com/aaronkyriesenbach/astrolabe/internal/client"
	"github.com/aaronkyriesenbach/astrolabe/internal/defaults"
	"github.com/aaronkyriesenbach/astrolabe/internal/schema"
)

var version = "dev"

const usage = `astrolabe reconciles a BookOrbit server to a YAML file.

Usage:
  astrolabe <command> [flags]

Commands:
  validate     check the config file without contacting the server
  plan         show what apply would change (exit 2 when there is drift)
  apply        reconcile once and exit
  run          reconcile continuously (default for containers)
  schema       print the JSON Schema of the config file
  healthcheck  probe the health listener of a running instance
  version      print version information

Flags (validate, plan, apply, run):
  -config path   config file (default $BOOKORBIT_CONFIG or /config/config.yml)
  -prune         delete server resources that are not in the config
  -no-prune      never delete (overrides astrolabe.prune)
  -log-format    json or text (default json)
  -health-addr   listen address for /healthz and /metrics in run mode
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

type commonFlags struct {
	config     string
	prune      bool
	noPrune    bool
	logFormat  string
	healthAddr string
}

func newFlagSet(name string, stderr io.Writer) (*flag.FlagSet, *commonFlags) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	cf := &commonFlags{}
	defaultConfig := os.Getenv("BOOKORBIT_CONFIG")
	if defaultConfig == "" {
		defaultConfig = "/config/config.yml"
	}
	fs.StringVar(&cf.config, "config", defaultConfig, "config file")
	fs.BoolVar(&cf.prune, "prune", false, "delete resources absent from the config")
	fs.BoolVar(&cf.noPrune, "no-prune", false, "never delete resources")
	fs.StringVar(&cf.logFormat, "log-format", envOr("BOOKORBIT_LOG_FORMAT", "json"), "json or text")
	fs.StringVar(&cf.healthAddr, "health-addr", os.Getenv("BOOKORBIT_HEALTH_ADDR"), "health listener address")
	return fs, cf
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func newLogger(format string, w io.Writer) *slog.Logger {
	if format == "text" {
		return slog.New(slog.NewTextHandler(w, nil))
	}
	return slog.New(slog.NewJSONHandler(w, nil))
}

func (cf *commonFlags) options(log *slog.Logger) (app.Options, error) {
	opts := app.Options{ConfigPath: cf.config, Log: log}
	if cf.prune && cf.noPrune {
		return opts, errors.New("-prune and -no-prune are mutually exclusive")
	}
	if cf.prune {
		t := true
		opts.Prune = &t
	}
	if cf.noPrune {
		f := false
		opts.Prune = &f
	}
	return opts, nil
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprint(stderr, usage)
		return 64
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "help", "-h", "--help":
		_, _ = fmt.Fprint(stdout, usage)
		return 0
	case "version":
		_, _ = fmt.Fprintln(stdout, version)
		return 0
	case "healthcheck":
		return healthcheck(rest, stderr)
	case "schema":
		return printSchema(stdout, stderr)
	case "validate", "plan", "apply", "run":
		return runConfigured(cmd, rest, stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "unknown command %q\n\n%s", cmd, usage)
		return 64
	}
}

func printSchema(stdout, stderr io.Writer) int {
	snap, err := defaults.Embedded()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	if _, err := stdout.Write(schema.Generate(snap)); err != nil {
		_, _ = fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	return 0
}

func healthcheck(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("healthcheck", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("addr", envOr("BOOKORBIT_HEALTH_ADDR", "127.0.0.1:8080"), "health listener address")
	if err := fs.Parse(args); err != nil {
		return 64
	}
	target := *addr
	if len(target) > 0 && target[0] == ':' {
		target = "127.0.0.1" + target
	}
	hc := &http.Client{Timeout: 3 * time.Second}
	resp, err := hc.Get("http://" + target + "/healthz")
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "unhealthy:", err)
		return 1
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = fmt.Fprintln(stderr, "unhealthy: HTTP "+strconv.Itoa(resp.StatusCode))
		return 1
	}
	return 0
}

func runConfigured(cmd string, args []string, stdout, stderr io.Writer) int {
	fs, cf := newFlagSet(cmd, stderr)
	if err := fs.Parse(args); err != nil {
		return 64
	}
	log := newLogger(cf.logFormat, stderr)
	opts, err := cf.options(log)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "error:", err)
		return 64
	}
	snap, err := defaults.Embedded()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if cmd == "run" {
		if err := app.Run(ctx, opts, snap, cf.healthAddr); err != nil {
			return reportFailure(err, stderr)
		}
		return 0
	}

	cfg, err := app.Load(opts)
	if err != nil {
		return reportFailure(err, stderr)
	}
	if err := app.Validate(cfg, snap, log); err != nil {
		_, _ = fmt.Fprintln(stderr, "invalid config:")
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	if cmd == "validate" {
		_, _ = fmt.Fprintln(stdout, "config is valid")
		return 0
	}

	rec := app.New(cfg, snap, log)
	report, err := rec.Cycle(ctx, cmd == "apply")
	if err != nil {
		return reportFailure(err, stderr)
	}
	app.PrintReport(report, cfg.Secrets, func(line string) { _, _ = fmt.Fprintln(stdout, line) })
	if len(report.Failed) > 0 {
		return 1
	}
	if cmd == "plan" && report.Drift() > 0 {
		return 2
	}
	return 0
}

func reportFailure(err error, stderr io.Writer) int {
	switch {
	case errors.Is(err, client.ErrInvalidCredentials):
		_, _ = fmt.Fprintln(stderr, "error:", err, "(not retrying: repeated failures lock the account for 15 minutes)")
	default:
		_, _ = fmt.Fprintln(stderr, "error:", err)
	}
	return 1
}
