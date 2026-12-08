package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/client"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/config"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/defaults"
)

type Health struct {
	mu          sync.Mutex
	healthy     bool
	lastSuccess time.Time
	lastDrift   int
	lastErrors  int
	cycles      int
}

func NewHealth() *Health {
	return &Health{healthy: true}
}

func (h *Health) Record(ok bool, drift, errs int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.healthy = ok
	h.cycles++
	h.lastDrift = drift
	h.lastErrors = errs
	if ok {
		h.lastSuccess = time.Now()
	}
}

func (h *Health) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.healthy {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok\n"))
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("last reconcile failed\n"))
	})
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		up := 0
		if h.healthy {
			up = 1
		}
		fmt.Fprintf(w, "bookorbit_reconciler_up %d\n", up)
		fmt.Fprintf(w, "bookorbit_reconciler_cycles_total %d\n", h.cycles)
		fmt.Fprintf(w, "bookorbit_reconciler_last_drift %d\n", h.lastDrift)
		fmt.Fprintf(w, "bookorbit_reconciler_last_errors %d\n", h.lastErrors)
		fmt.Fprintf(w, "bookorbit_reconciler_last_success_timestamp_seconds %d\n", h.lastSuccess.Unix())
	})
	return mux
}

func Serve(ctx context.Context, addr string, h *Health, log *slog.Logger) {
	if addr == "" {
		return
	}
	srv := &http.Server{Addr: addr, Handler: h.Handler(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("health listener failed", "error", err.Error())
		}
	}()
}

func Run(ctx context.Context, opts Options, snap defaults.Snapshot, healthAddr string) error {
	log := opts.Log
	cfg, err := Load(opts)
	if err != nil {
		return err
	}
	if err := Validate(cfg, snap, log); err != nil {
		return fmt.Errorf("invalid config:\n%w", err)
	}
	health := NewHealth()
	Serve(ctx, healthAddr, health, log)

	rec := New(cfg, snap, log)
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)

	for {
		drift, errs, fatal := runCycle(ctx, rec, cfg, log, health)
		health.Record(errs == 0, drift, errs)
		if fatal != nil {
			return fatal
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-hup:
			log.Info("SIGHUP received; reconciling now")
		case <-time.After(cfg.Reconciler.Interval):
		}
		next, err := Load(opts)
		if err != nil {
			log.Error("could not reload config; keeping the previous one", "error", err.Error())
			continue
		}
		if err := Validate(next, snap, log); err != nil {
			log.Error("reloaded config is invalid; keeping the previous one", "error", err.Error())
			continue
		}
		cfg = next
		rec.SetConfig(cfg)
	}
}

func runCycle(ctx context.Context, rec *Reconciler, cfg *config.Config, log *slog.Logger, health *Health) (drift, errs int, fatal error) {
	report, err := rec.Cycle(ctx, true)
	switch {
	case errors.Is(err, client.ErrInvalidCredentials):
		log.Error("login rejected; pausing before exit so a restart cannot lock the admin account", "cooldown", LockoutCooldown.String())
		health.Record(false, 0, 1)
		select {
		case <-ctx.Done():
		case <-time.After(LockoutCooldown):
		}
		return 0, 1, err
	case err != nil:
		log.Error("reconcile cycle failed", "error", config.Redact(err.Error(), cfg.Secrets))
		return 0, 1, nil
	}
	PrintReport(report, cfg.Secrets, func(line string) { log.Info(line) })
	return report.Drift(), len(report.Failed), nil
}
