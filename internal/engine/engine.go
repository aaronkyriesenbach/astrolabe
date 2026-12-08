package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/client"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
)

type Action string

const (
	ActionCreate    Action = "create"
	ActionUpdate    Action = "update"
	ActionDelete    Action = "delete"
	ActionSecret    Action = "secret"
	ActionUnmanaged Action = "unmanaged"
)

type Change struct {
	Kind        string
	Key         string
	Action      Action
	Fields      []string
	Destructive bool
	Run         func(ctx context.Context) error
}

func (c Change) IsDrift() bool {
	return c.Action != ActionUnmanaged && c.Action != ActionSecret
}

func (c Change) String() string {
	label := c.Kind
	if c.Key != "" {
		label += "/" + c.Key
	}
	if len(c.Fields) > 0 {
		return fmt.Sprintf("%-9s %s (%s)", c.Action, label, strings.Join(c.Fields, ", "))
	}
	return fmt.Sprintf("%-9s %s", c.Action, label)
}

type Defaults map[string]jsonv.Value

func (d Defaults) Object(kind string) jsonv.Object {
	if obj, ok := d[kind].(jsonv.Object); ok {
		return obj
	}
	return jsonv.Object{}
}

type Runtime struct {
	Client       *client.Client
	Prune        bool
	Apply        bool
	FirstPass    bool
	AdminID      jsonv.Value
	Defaults     Defaults
	Refs         *Refs
	Log          *slog.Logger
	secretState  map[string]string
	pendingState map[string]string
}

func NewRuntime(c *client.Client, log *slog.Logger, defaults Defaults) *Runtime {
	rt := &Runtime{
		Client:       c,
		Log:          log,
		Defaults:     defaults,
		secretState:  map[string]string{},
		pendingState: map[string]string{},
	}
	rt.Refs = NewRefs()
	return rt
}

func Fingerprint(values ...jsonv.Value) string {
	h := sha256.New()
	for _, v := range values {
		h.Write(jsonv.Marshal(v))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (rt *Runtime) SecretNeedsWrite(id, fingerprint string) bool {
	rt.pendingState[id] = fingerprint
	if rt.FirstPass {
		return true
	}
	return rt.secretState[id] != fingerprint
}

func (rt *Runtime) CommitSecret(id string) {
	if fp, ok := rt.pendingState[id]; ok {
		rt.secretState[id] = fp
	}
}

func (rt *Runtime) DeleteRetry(ctx context.Context, path string) error {
	var err error
	for attempt := 0; attempt < 15; attempt++ {
		_, err = rt.Client.JSON(ctx, "DELETE", path, nil)
		if err == nil || !client.IsStatus(err, 409) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return err
}

func (rt *Runtime) Write(ctx context.Context, method, path string, body jsonv.Object) (jsonv.Value, error) {
	out, stripped, err := rt.Client.JSONStrip(ctx, method, path, body)
	if len(stripped) > 0 {
		rt.Log.Debug("server rejected unknown fields; dropped them", "path", path, "fields", strings.Join(stripped, ","))
	}
	return out, err
}

type Kind interface {
	Name() string
	Section() []string
	Deps() []string
	Validate(rt *Runtime, desired jsonv.Value) error
	Plan(ctx context.Context, rt *Runtime, desired jsonv.Value) ([]Change, error)
	Capture(ctx context.Context, rt *Runtime) (jsonv.Value, error)
}

type Report struct {
	Changes []Change
	Failed  map[string]error
	Skipped []string
}

func (r *Report) Drift() int {
	n := 0
	for _, c := range r.Changes {
		if c.IsDrift() {
			n++
		}
	}
	return n
}

func Order(kinds []Kind) ([]Kind, error) {
	byName := map[string]Kind{}
	for _, k := range kinds {
		byName[k.Name()] = k
	}
	var out []Kind
	state := map[string]int{}
	var visit func(name string, trail []string) error
	visit = func(name string, trail []string) error {
		switch state[name] {
		case 2:
			return nil
		case 1:
			return fmt.Errorf("dependency cycle: %s", strings.Join(append(trail, name), " -> "))
		}
		k, ok := byName[name]
		if !ok {
			return fmt.Errorf("unknown dependency %q", name)
		}
		state[name] = 1
		deps := append([]string(nil), k.Deps()...)
		sort.Strings(deps)
		for _, d := range deps {
			if err := visit(d, append(trail, name)); err != nil {
				return err
			}
		}
		state[name] = 2
		out = append(out, k)
		return nil
	}
	names := make([]string, 0, len(byName))
	for n := range byName {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if err := visit(n, nil); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func SectionOf(sections jsonv.Object, path []string) (jsonv.Value, bool) {
	return jsonv.Get(sections, path...)
}

func Reconcile(ctx context.Context, rt *Runtime, kinds []Kind, sections jsonv.Object) (*Report, error) {
	ordered, err := Order(kinds)
	if err != nil {
		return nil, err
	}
	report := &Report{Failed: map[string]error{}}
	failed := map[string]bool{}
	var deferred []Change
	for _, k := range ordered {
		desired, present := SectionOf(sections, k.Section())
		if !present {
			continue
		}
		if blocker := firstFailedDep(k, failed); blocker != "" {
			report.Skipped = append(report.Skipped, k.Name())
			failed[k.Name()] = true
			rt.Log.Warn("skipping kind: dependency failed", "kind", k.Name(), "dependency", blocker)
			continue
		}
		changes, err := k.Plan(ctx, rt, desired)
		if err != nil {
			report.Failed[k.Name()] = err
			failed[k.Name()] = true
			rt.Log.Error("planning failed", "kind", k.Name(), "error", err.Error())
			continue
		}
		report.Changes = append(report.Changes, changes...)
		if !rt.Apply {
			continue
		}
		ok := true
		for _, ch := range changes {
			if ch.Run == nil {
				continue
			}
			if ch.Action == ActionDelete {
				deferred = append(deferred, ch)
				continue
			}
			if err := runChange(ctx, rt, report, ch); err != nil {
				ok = false
			}
		}
		if len(changes) > 0 {
			rt.Refs.Invalidate()
		}
		if !ok {
			failed[k.Name()] = true
		}
	}
	for i := len(deferred) - 1; i >= 0; i-- {
		_ = runChange(ctx, rt, report, deferred[i])
	}
	if len(deferred) > 0 {
		rt.Refs.Invalidate()
	}
	return report, nil
}

func runChange(ctx context.Context, rt *Runtime, report *Report, ch Change) error {
	rt.Log.Info("applying", "change", ch.String())
	err := ch.Run(ctx)
	if err != nil {
		report.Failed[ch.Kind+"/"+ch.Key] = err
		rt.Log.Error("apply failed", "change", ch.String(), "error", err.Error())
	}
	return err
}

func firstFailedDep(k Kind, failed map[string]bool) string {
	for _, d := range k.Deps() {
		if failed[d] {
			return d
		}
	}
	return ""
}
