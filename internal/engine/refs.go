package engine

import (
	"context"
	"fmt"
	"strings"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
)

type Loader func(ctx context.Context) (map[string]jsonv.Value, error)

type Refs struct {
	loaders map[string]Loader
	cache   map[string]map[string]jsonv.Value
	pending bool
}

func NewRefs() *Refs {
	return &Refs{loaders: map[string]Loader{}, cache: map[string]map[string]jsonv.Value{}}
}

func (r *Refs) Register(typ string, loader Loader) {
	r.loaders[typ] = loader
}

func (r *Refs) Invalidate() {
	r.cache = map[string]map[string]jsonv.Value{}
}

func (r *Refs) Lookup(ctx context.Context, typ, key string) (jsonv.Value, bool, error) {
	loader, ok := r.loaders[typ]
	if !ok {
		return nil, false, fmt.Errorf("unknown reference type %q", typ)
	}
	table, cached := r.cache[typ]
	if !cached {
		loaded, err := loader(ctx)
		if err != nil {
			return nil, false, fmt.Errorf("loading %s references: %w", typ, err)
		}
		r.cache[typ] = loaded
		table = loaded
	}
	id, found := table[key]
	return id, found, nil
}

func (r *Refs) Keys(ctx context.Context, typ string) ([]string, error) {
	if _, _, err := r.Lookup(ctx, typ, ""); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(r.cache[typ]))
	for k := range r.cache[typ] {
		out = append(out, k)
	}
	return out, nil
}

func (r *Refs) HasPending() bool {
	return r.pending
}

func (r *Refs) ResetPending() {
	r.pending = false
}

func (r *Refs) Resolve(ctx context.Context, apply bool, v jsonv.Value) (jsonv.Value, error) {
	return jsonv.Transform(v, "", func(path string, val jsonv.Value) (jsonv.Value, bool, error) {
		obj, ok := val.(jsonv.Object)
		if !ok || len(obj) != 1 {
			return val, false, nil
		}
		ref, ok := obj["ref"].(jsonv.String)
		if !ok {
			return val, false, nil
		}
		typ, key, found := strings.Cut(string(ref), ":")
		if !found {
			return nil, false, fmt.Errorf("%s: reference %q must look like type:name", path, ref)
		}
		id, exists, err := r.Lookup(context.WithoutCancel(ctx), typ, key)
		if err != nil {
			return nil, false, fmt.Errorf("%s: %w", path, err)
		}
		if exists {
			return id, true, nil
		}
		if apply {
			return nil, false, fmt.Errorf("%s: no %s named %q exists", path, typ, key)
		}
		r.pending = true
		return jsonv.Number(-1), true, nil
	})
}
