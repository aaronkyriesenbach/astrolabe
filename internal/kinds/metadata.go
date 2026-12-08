package kinds

import (
	"context"
	"fmt"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/engine"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
)

func overridesBody(key string) func(ctx context.Context, rt *engine.Runtime, id jsonv.Value, name string, body jsonv.Object) error {
	return func(ctx context.Context, rt *engine.Runtime, id jsonv.Value, name string, body jsonv.Object) error {
		path := "/metadata-preferences/libraries/" + engine.PathID(id)
		if len(body) == 0 {
			_, err := rt.Client.JSON(ctx, "DELETE", path, nil)
			return err
		}
		_, err := rt.Write(ctx, "PUT", path, jsonv.Object{key: body})
		return err
	}
}

func metadataKinds() []engine.Kind {
	return []engine.Kind{
		&engine.Singleton{
			KindName: "metadata.providers", Path: []string{"metadata", "providers"},
			Read: "/metadata-preferences/providers", Write: "/metadata-preferences/providers", Method: "PUT",
			Project: func(view jsonv.Value) (jsonv.Object, error) {
				obj, ok := view.(jsonv.Object)
				if !ok {
					return nil, fmt.Errorf("metadata providers: unexpected response shape")
				}
				cfg, ok := obj["config"].(jsonv.Object)
				if !ok {
					return nil, fmt.Errorf("metadata providers: response has no config")
				}
				return cfg, nil
			},
		},
		&engine.Singleton{
			KindName: "metadata.global", Path: []string{"metadata", "global"},
			Read: "/metadata-preferences/global", Write: "/metadata-preferences/global", Method: "PUT", FullBody: true,
		},
		&engine.PerKey{
			KindName: "metadata.libraries", Path: []string{"metadata", "libraries"},
			Dependencies: []string{"libraries"}, RefType: "library", Exact: true,
			Fetch: func(ctx context.Context, rt *engine.Runtime, id jsonv.Value, key string) (jsonv.Object, error) {
				view, err := getObject(ctx, rt, "/metadata-preferences/libraries/"+engine.PathID(id))
				if err != nil {
					return nil, err
				}
				if overrides, ok := view["overrides"].(jsonv.Object); ok {
					return overrides, nil
				}
				return jsonv.Object{}, nil
			},
			Write: overridesBody("overrides"),
			Reset: func(ctx context.Context, rt *engine.Runtime, id jsonv.Value, key string) error {
				return overridesBody("overrides")(ctx, rt, id, key, jsonv.Object{})
			},
			IsDefault: func(observed jsonv.Object) bool { return len(observed) == 0 },
			ExtraKeys: []string{"title", "subtitle", "description", "cover", "audioCover", "authors", "publisher", "isbn", "publishedYear", "originalPublishedYear", "language", "pageCount", "communityRating", "seriesName", "seriesIndex", "genres", "narrators", "duration", "abridged"},
		},
		&engine.Singleton{
			KindName: "metadata.scoreWeights", Path: []string{"metadata", "scoreWeights"},
			Read: "/metadata-score/weights", Write: "/metadata-score/weights", Method: "PATCH", FullBody: true,
		},
		&engine.Singleton{
			KindName: "autoFetch.global", Path: []string{"autoFetch", "global"},
			Read: "/book-metadata-fetch/config", Write: "/book-metadata-fetch/config", Method: "PUT", FullBody: true,
		},
		&engine.PerKey{
			KindName: "autoFetch.libraries", Path: []string{"autoFetch", "libraries"},
			Dependencies: []string{"libraries"}, RefType: "library", Exact: true,
			ExtraKeys: []string{"enabled", "triggerOnImport", "conditions"},
			Fetch: func(ctx context.Context, rt *engine.Runtime, id jsonv.Value, key string) (jsonv.Object, error) {
				view, err := getObject(ctx, rt, "/book-metadata-fetch/config/libraries/"+engine.PathID(id))
				if err != nil {
					return nil, err
				}
				if override, ok := view["override"].(jsonv.Object); ok {
					return override, nil
				}
				return jsonv.Object{}, nil
			},
			Write: func(ctx context.Context, rt *engine.Runtime, id jsonv.Value, key string, body jsonv.Object) error {
				_, err := rt.Write(ctx, "PUT", "/book-metadata-fetch/config/libraries/"+engine.PathID(id), body)
				return err
			},
			Reset: func(ctx context.Context, rt *engine.Runtime, id jsonv.Value, key string) error {
				_, err := rt.Write(ctx, "PUT", "/book-metadata-fetch/config/libraries/"+engine.PathID(id), jsonv.Object{})
				return err
			},
			IsDefault: func(observed jsonv.Object) bool { return len(observed) == 0 },
		},
	}
}

func dockKinds() []engine.Kind {
	return []engine.Kind{
		&engine.Singleton{
			KindName: "libraryDock.settings", Path: []string{"libraryDock", "settings"},
			Dependencies: []string{"libraries"},
			Read:         "/book-dock/settings", Write: "/book-dock/settings", Method: "PUT", FullBody: true,
		},
		&engine.PerKey{
			KindName: "libraryDock.libraries", Path: []string{"libraryDock", "libraries"},
			Dependencies: []string{"libraries"}, RefType: "library",
			ExtraKeys: []string{"enabled", "folderName", "targetFolderId"},
			Fetch:     fetchDock,
			Write: func(ctx context.Context, rt *engine.Runtime, id jsonv.Value, key string, body jsonv.Object) error {
				_, err := rt.Write(ctx, "PUT", "/book-dock/docks/"+engine.PathID(id), body)
				return err
			},
			Reset: func(ctx context.Context, rt *engine.Runtime, id jsonv.Value, key string) error {
				_, err := rt.Write(ctx, "PUT", "/book-dock/docks/"+engine.PathID(id), jsonv.Object{"enabled": jsonv.Bool(false)})
				return err
			},
			IsDefault: func(observed jsonv.Object) bool {
				enabled, ok := observed["enabled"].(jsonv.Bool)
				return len(observed) == 0 || (ok && !bool(enabled))
			},
			CaptureFn: captureDock,
		},
	}
}

func dockBody(dock jsonv.Object) jsonv.Object {
	out := jsonv.Object{}
	for _, k := range []string{"enabled", "folderName", "targetFolderId", "autoJoin", "keepOriginal"} {
		if v, ok := dock[k]; ok {
			out[k] = v
		}
	}
	if overrides, ok := dock["overrides"].(jsonv.Object); ok {
		for k, v := range overrides {
			out[k] = v
		}
	}
	return out
}

func fetchDock(ctx context.Context, rt *engine.Runtime, id jsonv.Value, key string) (jsonv.Object, error) {
	view, err := getObject(ctx, rt, "/book-dock/docks/admin")
	if err != nil {
		return nil, err
	}
	libs, _ := view["libraries"].(jsonv.Array)
	for _, raw := range libs {
		lib, ok := raw.(jsonv.Object)
		if !ok || !jsonv.Equal(lib["libraryId"], id) {
			continue
		}
		if dock, ok := lib["dock"].(jsonv.Object); ok {
			return dockBody(dock), nil
		}
		return jsonv.Object{}, nil
	}
	return nil, fmt.Errorf("library %q is not listed by the dock admin endpoint", key)
}

func captureDock(ctx context.Context, rt *engine.Runtime) (jsonv.Value, error) {
	id, found, err := rt.Refs.Lookup(ctx, "library", captureLibrary)
	if err != nil || !found {
		return nil, fmt.Errorf("capture library %q is missing: %v", captureLibrary, err)
	}
	folder, found, err := rt.Refs.Lookup(ctx, "libraryFolder", captureLibrary+":"+captureLibraryPath)
	if err != nil || !found {
		return nil, fmt.Errorf("capture library folder is missing: %v", err)
	}
	path := "/book-dock/docks/" + engine.PathID(id)
	probe := jsonv.Object{"enabled": jsonv.Bool(true), "folderName": jsonv.String("capture-dock"), "targetFolderId": folder}
	if _, err := rt.Write(ctx, "PUT", path, probe); err != nil {
		return nil, fmt.Errorf("probe dock: %w", err)
	}
	have, err := fetchDock(ctx, rt, id, captureLibrary)
	if err != nil {
		return nil, err
	}
	for k := range probe {
		delete(have, k)
	}
	have["enabled"] = jsonv.Bool(true)
	if _, err := rt.Write(ctx, "PUT", path, jsonv.Object{"enabled": jsonv.Bool(false)}); err != nil {
		return nil, err
	}
	return have, nil
}

const (
	captureLibrary     = "capture-library"
	captureLibraryPath = "/books/capture-library"
)

func CaptureLibrary() (string, string) {
	return captureLibrary, captureLibraryPath
}
