package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/client"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/config"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/defaults"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/engine"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/kinds"
)

var LockoutCooldown = 16 * time.Minute

type Options struct {
	ConfigPath string
	Prune      *bool
	Log        *slog.Logger
	Env        config.Env
}

func OSEnv(key string) (string, bool) {
	return os.LookupEnv(key)
}

func Load(opts Options) (*config.Config, error) {
	env := opts.Env
	if env == nil {
		env = OSEnv
	}
	cfg, err := config.Load(opts.ConfigPath, env)
	if err != nil {
		return nil, err
	}
	if opts.Prune != nil {
		cfg.Reconciler.Prune = *opts.Prune
	}
	return cfg, nil
}

func sectionTree(all []engine.Kind) (leaves map[string]bool, prefixes map[string]bool) {
	leaves = map[string]bool{}
	prefixes = map[string]bool{}
	for _, k := range all {
		path := k.Section()
		leaves[strings.Join(path, ".")] = true
		for i := 1; i < len(path); i++ {
			prefixes[strings.Join(path[:i], ".")] = true
		}
	}
	return leaves, prefixes
}

func ValidateSections(all []engine.Kind, sections jsonv.Object) error {
	leaves, prefixes := sectionTree(all)
	var walk func(path string, v jsonv.Value) error
	walk = func(path string, v jsonv.Value) error {
		if leaves[path] {
			return nil
		}
		if !prefixes[path] {
			return fmt.Errorf("unknown section %q", path)
		}
		obj, ok := v.(jsonv.Object)
		if !ok {
			return fmt.Errorf("section %q must be a mapping", path)
		}
		for _, k := range jsonv.Keys(obj) {
			if err := walk(path+"."+k, obj[k]); err != nil {
				return err
			}
		}
		return nil
	}
	for _, k := range jsonv.Keys(sections) {
		if err := walk(k, sections[k]); err != nil {
			return err
		}
	}
	return nil
}

func Validate(cfg *config.Config, snap defaults.Snapshot, log *slog.Logger) error {
	all := kinds.All()
	if err := ValidateSections(all, cfg.Sections); err != nil {
		return err
	}
	rt := engine.NewRuntime(nil, log, snap.Kinds)
	var problems []string
	for _, k := range all {
		desired, present := engine.SectionOf(cfg.Sections, k.Section())
		if !present {
			continue
		}
		if err := k.Validate(rt, desired); err != nil {
			problems = append(problems, err.Error())
		}
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "\n"))
	}
	return nil
}

type Reconciler struct {
	cfg        *config.Config
	snap       defaults.Snapshot
	log        *slog.Logger
	client     *client.Client
	rt         *engine.Runtime
	ready      bool
	firstPass  bool
	serverInfo string
}

func New(cfg *config.Config, snap defaults.Snapshot, log *slog.Logger) *Reconciler {
	c := client.New(cfg.Server.URL, &http.Client{Timeout: 90 * time.Second}, log)
	rt := engine.NewRuntime(c, log, snap.Kinds)
	kinds.RegisterRefs(rt)
	return &Reconciler{cfg: cfg, snap: snap, log: log, client: c, rt: rt, firstPass: true}
}

func (r *Reconciler) SetConfig(cfg *config.Config) {
	r.cfg = cfg
}

func (r *Reconciler) Client() *client.Client {
	return r.client
}

func parseVersion(v string) (major, minor int, ok bool) {
	parts := strings.Split(strings.TrimPrefix(v, "v"), ".")
	if len(parts) < 2 {
		return 0, 0, false
	}
	ma, err1 := strconv.Atoi(parts[0])
	mi, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return ma, mi, true
}

func (r *Reconciler) checkVersion(serverVersion string) error {
	if r.snap.Version == "" || serverVersion == "" {
		return nil
	}
	smaj, smin, sok := parseVersion(serverVersion)
	bmaj, bmin, bok := parseVersion(r.snap.Version)
	if !sok || !bok {
		return nil
	}
	switch {
	case smaj != bmaj:
		if r.cfg.Reconciler.AllowVersionSkew {
			r.log.Warn("server major version differs from the one this build targets", "server", serverVersion, "built_for", r.snap.Version)
			return nil
		}
		return fmt.Errorf("server %s is a different major version than this build targets (%s); set reconciler.allowVersionSkew to proceed", serverVersion, r.snap.Version)
	case smin != bmin:
		r.log.Warn("server minor version differs from the one this build targets", "server", serverVersion, "built_for", r.snap.Version)
	}
	return nil
}

func (r *Reconciler) Prepare(ctx context.Context, dryRun bool) (bool, error) {
	if r.ready {
		return false, r.client.WaitReady(ctx, 30*time.Second)
	}
	admin := r.cfg.Server.Admin
	result, err := r.client.Bootstrap(ctx, client.BootstrapOptions{
		Admin:        client.Credentials{Username: admin.Username, Password: admin.Password},
		Name:         admin.Name,
		Email:        admin.Email,
		SetupToken:   r.cfg.Server.SetupToken,
		ReadyTimeout: r.cfg.Reconciler.ReadyTimeout,
		DryRun:       dryRun,
	})
	if err != nil {
		return false, err
	}
	if result.NeedsSetup {
		return true, nil
	}
	if err := r.checkVersion(result.Version); err != nil {
		return false, err
	}
	me, err := r.client.JSON(ctx, "GET", "/auth/me", nil)
	if err != nil {
		return false, fmt.Errorf("reading current user: %w", err)
	}
	if obj, ok := me.(jsonv.Object); ok {
		if id, ok := obj["id"]; ok {
			r.rt.AdminID = id
		} else if user, ok := obj["user"].(jsonv.Object); ok {
			r.rt.AdminID = user["id"]
		}
	}
	r.serverInfo = result.Version
	r.ready = true
	return false, nil
}

func (r *Reconciler) Cycle(ctx context.Context, apply bool) (*engine.Report, error) {
	needsSetup, err := r.Prepare(ctx, !apply)
	if err != nil {
		return nil, err
	}
	if needsSetup {
		return &engine.Report{
			Changes: []engine.Change{{Kind: "server", Key: "admin", Action: engine.ActionCreate}},
			Failed:  map[string]error{},
		}, nil
	}
	r.rt.Apply = apply
	r.rt.Prune = r.cfg.Reconciler.Prune
	r.rt.FirstPass = r.firstPass
	r.rt.Refs.Invalidate()
	report, err := engine.Reconcile(ctx, r.rt, kinds.All(), r.cfg.Sections)
	if err != nil {
		return nil, err
	}
	if apply {
		r.firstPass = false
	}
	return report, nil
}

func PrintReport(report *engine.Report, secrets []string, out func(string)) {
	for _, ch := range report.Changes {
		out(config.Redact(ch.String(), secrets))
	}
	failed := make([]string, 0, len(report.Failed))
	for k := range report.Failed {
		failed = append(failed, k)
	}
	sort.Strings(failed)
	for _, k := range failed {
		out(config.Redact(fmt.Sprintf("failed    %s: %v", k, report.Failed[k]), secrets))
	}
	for _, k := range report.Skipped {
		out(fmt.Sprintf("skipped   %s (dependency failed)", k))
	}
	unmanaged := 0
	for _, c := range report.Changes {
		if c.Action == engine.ActionUnmanaged {
			unmanaged++
		}
	}
	out(fmt.Sprintf("summary: %d drift, %d unmanaged, %d failed", report.Drift(), unmanaged, len(report.Failed)))
}
