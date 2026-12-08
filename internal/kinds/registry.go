package kinds

import (
	"context"
	"strings"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/engine"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
)

func All() []engine.Kind {
	var out []engine.Kind
	out = append(out, generalKind{})
	out = append(out, policySingletons()...)
	out = append(out, oidcProviders(), libraries(), emailProviders())
	out = append(out, metadataKinds()...)
	out = append(out, dockKinds()...)
	out = append(out, aiKinds()...)
	out = append(out, requestKinds()...)
	return out
}

func RegisterRefs(rt *engine.Runtime) {
	rt.Refs.Register("library", func(ctx context.Context) (map[string]jsonv.Value, error) {
		libs, err := getArray(ctx, rt, "/libraries")
		if err != nil {
			return nil, err
		}
		out := map[string]jsonv.Value{}
		for _, raw := range libs {
			if lib, ok := raw.(jsonv.Object); ok {
				if name, ok := lib["name"].(jsonv.String); ok {
					out[string(name)] = lib["id"]
				}
			}
		}
		return out, nil
	})
	rt.Refs.Register("libraryFolder", func(ctx context.Context) (map[string]jsonv.Value, error) {
		libs, err := getArray(ctx, rt, "/libraries")
		if err != nil {
			return nil, err
		}
		out := map[string]jsonv.Value{}
		for _, raw := range libs {
			lib, ok := raw.(jsonv.Object)
			if !ok {
				continue
			}
			name, _ := lib["name"].(jsonv.String)
			folders, _ := lib["folders"].(jsonv.Array)
			for _, f := range folders {
				if folder, ok := f.(jsonv.Object); ok {
					if path, ok := folder["path"].(jsonv.String); ok {
						out[strings.Join([]string{string(name), string(path)}, ":")] = folder["id"]
					}
				}
			}
		}
		return out, nil
	})
	rt.Refs.Register("aiConnection", func(ctx context.Context) (map[string]jsonv.Value, error) {
		conns, err := getArray(ctx, rt, "/admin/ai/connections")
		if err != nil {
			return nil, err
		}
		out := map[string]jsonv.Value{}
		for _, raw := range conns {
			if conn, ok := raw.(jsonv.Object); ok {
				if name, ok := conn["name"].(jsonv.String); ok {
					out[string(name)] = conn["id"]
				}
			}
		}
		return out, nil
	})
	rt.Refs.Register("aiFeature", func(ctx context.Context) (map[string]jsonv.Value, error) {
		settings, err := aiSettings(ctx, rt)
		if err != nil {
			return nil, err
		}
		out := map[string]jsonv.Value{}
		features, _ := settings["features"].(jsonv.Array)
		for _, raw := range features {
			if entry, ok := raw.(jsonv.Object); ok {
				if id, ok := entry["id"].(jsonv.String); ok {
					out[string(id)] = id
				}
			}
		}
		return out, nil
	})
}
