package engine

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
)

func typeName(v jsonv.Value) string {
	switch v.(type) {
	case jsonv.Bool:
		return "boolean"
	case jsonv.Number:
		return "number"
	case jsonv.String:
		return "string"
	case jsonv.Array:
		return "list"
	case jsonv.Object:
		return "mapping"
	}
	return "null"
}

func ValidateObject(path string, obj jsonv.Object, known map[string]bool, defaults jsonv.Object) error {
	var unknown []string
	for _, k := range jsonv.Keys(obj) {
		if !known[k] {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		options := make([]string, 0, len(known))
		for k := range known {
			options = append(options, k)
		}
		sort.Strings(options)
		return fmt.Errorf("%s: unknown field(s) %s (known: %s)", path, strings.Join(unknown, ", "), strings.Join(options, ", "))
	}
	for _, k := range jsonv.Keys(obj) {
		def, ok := defaults[k]
		if !ok || jsonv.IsNull(def) || jsonv.IsNull(obj[k]) {
			continue
		}
		if isRef(obj[k]) {
			continue
		}
		if typeName(def) != typeName(obj[k]) {
			return fmt.Errorf("%s.%s: expected %s, got %s", path, k, typeName(def), typeName(obj[k]))
		}
	}
	return nil
}

func isRef(v jsonv.Value) bool {
	obj, ok := v.(jsonv.Object)
	if !ok || len(obj) != 1 {
		return false
	}
	_, ok = obj["ref"].(jsonv.String)
	return ok
}

type Singleton struct {
	KindName     string
	Path         []string
	Dependencies []string
	Read         string
	Write        string
	Method       string
	Wrap         string
	Project      func(view jsonv.Value) (jsonv.Object, error)
	Exclude      []string
	ExtraKeys    []string
	FullBody     bool
	Normalize    func(want jsonv.Object) jsonv.Object
}

func (s *Singleton) Name() string      { return s.KindName }
func (s *Singleton) Section() []string { return s.Path }
func (s *Singleton) Deps() []string    { return s.Dependencies }

func (s *Singleton) known(defaults jsonv.Object) map[string]bool {
	known := map[string]bool{}
	for k := range defaults {
		known[k] = true
	}
	for _, k := range s.ExtraKeys {
		known[k] = true
	}
	return known
}

func (s *Singleton) shape(desired jsonv.Value) (jsonv.Object, error) {
	if s.Wrap != "" {
		if obj, ok := desired.(jsonv.Object); ok && !isRef(desired) {
			if _, wrapped := obj[s.Wrap]; wrapped && len(obj) == 1 {
				return obj, nil
			}
		}
		return jsonv.Object{s.Wrap: desired}, nil
	}
	obj, ok := desired.(jsonv.Object)
	if !ok {
		return nil, fmt.Errorf("%s must be a mapping", s.KindName)
	}
	return obj, nil
}

func (s *Singleton) Validate(rt *Runtime, desired jsonv.Value) error {
	obj, err := s.shape(desired)
	if err != nil {
		return err
	}
	defaults := rt.Defaults.Object(s.KindName)
	return ValidateObject(s.KindName, obj, s.known(defaults), defaults)
}

func (s *Singleton) observed(ctx context.Context, rt *Runtime) (jsonv.Object, error) {
	view, err := rt.Client.JSON(ctx, "GET", s.Read, nil)
	if err != nil {
		return nil, err
	}
	if s.Project != nil {
		return s.Project(view)
	}
	obj, ok := view.(jsonv.Object)
	if !ok {
		return nil, fmt.Errorf("GET %s: unexpected response shape", s.Read)
	}
	return obj, nil
}

func (s *Singleton) Plan(ctx context.Context, rt *Runtime, desired jsonv.Value) ([]Change, error) {
	if err := s.Validate(rt, desired); err != nil {
		return nil, err
	}
	obj, _ := s.shape(desired)
	resolved, err := rt.Refs.Resolve(ctx, rt.Apply, obj)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", s.KindName, err)
	}
	want := jsonv.Merge(rt.Defaults.Object(s.KindName), resolved).(jsonv.Object)
	if s.Normalize != nil {
		want = s.Normalize(want)
	}
	have, err := s.observed(ctx, rt)
	if err != nil {
		return nil, err
	}
	diff := jsonv.DiffKeys(want, have)
	if len(diff) == 0 {
		return nil, nil
	}
	body := pick(want, diff)
	if s.FullBody {
		body = want
	}
	method := s.Method
	path := s.Write
	return []Change{{
		Kind: s.KindName, Action: ActionUpdate, Fields: diff,
		Run: func(ctx context.Context) error {
			_, err := rt.Write(ctx, method, path, body)
			return err
		},
	}}, nil
}

func (s *Singleton) Capture(ctx context.Context, rt *Runtime) (jsonv.Value, error) {
	have, err := s.observed(ctx, rt)
	if err != nil {
		return nil, err
	}
	body := without(have, s.Exclude)
	_, stripped, err := rt.Client.JSONStrip(ctx, s.Method, s.Write, body)
	if err != nil {
		return nil, fmt.Errorf("roundtrip: %w", err)
	}
	return without(body, stripped), nil
}

type PerKey struct {
	KindName     string
	Path         []string
	Dependencies []string
	RefType      string
	Fetch        func(ctx context.Context, rt *Runtime, id jsonv.Value, key string) (jsonv.Object, error)
	Write        func(ctx context.Context, rt *Runtime, id jsonv.Value, key string, body jsonv.Object) error
	Reset        func(ctx context.Context, rt *Runtime, id jsonv.Value, key string) error
	IsDefault    func(observed jsonv.Object) bool
	CaptureFn    func(ctx context.Context, rt *Runtime) (jsonv.Value, error)
	ExtraKeys    []string
	FullBody     bool
	Exact        bool
}

func (p *PerKey) Name() string      { return p.KindName }
func (p *PerKey) Section() []string { return p.Path }
func (p *PerKey) Deps() []string    { return p.Dependencies }

func (p *PerKey) known(defaults jsonv.Object) map[string]bool {
	known := map[string]bool{}
	for k := range defaults {
		known[k] = true
	}
	for _, k := range p.ExtraKeys {
		known[k] = true
	}
	return known
}

func (p *PerKey) Validate(rt *Runtime, desired jsonv.Value) error {
	entries, ok := desired.(jsonv.Object)
	if !ok {
		return fmt.Errorf("%s must be a mapping keyed by %s", p.KindName, p.RefType)
	}
	defaults := rt.Defaults.Object(p.KindName)
	for _, key := range jsonv.Keys(entries) {
		entry, ok := entries[key].(jsonv.Object)
		if !ok {
			return fmt.Errorf("%s.%s must be a mapping", p.KindName, key)
		}
		if err := ValidateObject(p.KindName+"."+key, entry, p.known(defaults), defaults); err != nil {
			return err
		}
	}
	return nil
}

func (p *PerKey) Plan(ctx context.Context, rt *Runtime, desired jsonv.Value) ([]Change, error) {
	if err := p.Validate(rt, desired); err != nil {
		return nil, err
	}
	entries := desired.(jsonv.Object)
	defaults := rt.Defaults.Object(p.KindName)
	var changes []Change
	for _, key := range jsonv.Keys(entries) {
		id, found, err := rt.Refs.Lookup(ctx, p.RefType, key)
		if err != nil {
			return nil, err
		}
		if !found {
			if rt.Apply {
				return nil, fmt.Errorf("%s: no %s named %q exists", p.KindName, p.RefType, key)
			}
			changes = append(changes, Change{Kind: p.KindName, Key: key, Action: ActionCreate, Fields: []string{"pending " + p.RefType}})
			continue
		}
		resolved, err := rt.Refs.Resolve(ctx, rt.Apply, entries[key])
		if err != nil {
			return nil, fmt.Errorf("%s.%s: %w", p.KindName, key, err)
		}
		want := jsonv.Merge(defaults, resolved).(jsonv.Object)
		have, err := p.Fetch(ctx, rt, id, key)
		if err != nil {
			return nil, fmt.Errorf("%s.%s: %w", p.KindName, key, err)
		}
		diff := p.diff(want, have)
		if len(diff) == 0 {
			continue
		}
		body := pick(want, diff)
		if p.FullBody || p.Exact {
			body = want
		}
		entryKey, entryID := key, id
		changes = append(changes, Change{
			Kind: p.KindName, Key: key, Action: ActionUpdate, Fields: diff,
			Run: func(ctx context.Context) error {
				return p.Write(ctx, rt, entryID, entryKey, body)
			},
		})
	}
	return p.planUnconfigured(ctx, rt, entries, changes)
}

func (p *PerKey) planUnconfigured(ctx context.Context, rt *Runtime, entries jsonv.Object, changes []Change) ([]Change, error) {
	keys, err := rt.Refs.Keys(ctx, p.RefType)
	if err != nil {
		return nil, err
	}
	sort.Strings(keys)
	for _, key := range keys {
		if _, configured := entries[key]; configured {
			continue
		}
		id, _, err := rt.Refs.Lookup(ctx, p.RefType, key)
		if err != nil {
			return nil, err
		}
		have, err := p.Fetch(ctx, rt, id, key)
		if err != nil {
			return nil, fmt.Errorf("%s.%s: %w", p.KindName, key, err)
		}
		if p.isDefault(rt, have) {
			continue
		}
		if !rt.Prune {
			changes = append(changes, Change{Kind: p.KindName, Key: key, Action: ActionUnmanaged})
			continue
		}
		entryKey, entryID := key, id
		changes = append(changes, Change{
			Kind: p.KindName, Key: key, Action: ActionDelete,
			Run: func(ctx context.Context) error {
				if p.Reset != nil {
					return p.Reset(ctx, rt, entryID, entryKey)
				}
				return p.Write(ctx, rt, entryID, entryKey, rt.Defaults.Object(p.KindName))
			},
		})
	}
	return changes, nil
}

func (p *PerKey) diff(want, have jsonv.Object) []string {
	if !p.Exact {
		return jsonv.DiffKeys(want, have)
	}
	if jsonv.Equal(want, have) {
		return nil
	}
	keys := map[string]jsonv.Value{}
	for k := range want {
		keys[k] = jsonv.Null{}
	}
	for k := range have {
		keys[k] = jsonv.Null{}
	}
	var out []string
	for _, k := range jsonv.Keys(keys) {
		if !jsonv.Equal(want[k], have[k]) {
			out = append(out, k)
		}
	}
	return out
}

func (p *PerKey) isDefault(rt *Runtime, have jsonv.Object) bool {
	if p.IsDefault != nil {
		return p.IsDefault(have)
	}
	defaults := rt.Defaults.Object(p.KindName)
	if len(defaults) == 0 {
		return true
	}
	return len(jsonv.DiffKeys(defaults, have)) == 0
}

func (p *PerKey) Capture(ctx context.Context, rt *Runtime) (jsonv.Value, error) {
	if p.CaptureFn == nil {
		return nil, nil
	}
	return p.CaptureFn(ctx, rt)
}
