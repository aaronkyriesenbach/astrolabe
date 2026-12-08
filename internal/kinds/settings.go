package kinds

import (
	"context"
	"fmt"
	"sort"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/engine"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
)

func getObject(ctx context.Context, rt *engine.Runtime, path string) (jsonv.Object, error) {
	v, err := rt.Client.JSON(ctx, "GET", path, nil)
	if err != nil {
		return nil, err
	}
	obj, ok := v.(jsonv.Object)
	if !ok {
		return nil, fmt.Errorf("GET %s: unexpected response shape", path)
	}
	return obj, nil
}

func getArray(ctx context.Context, rt *engine.Runtime, path string) (jsonv.Array, error) {
	v, err := rt.Client.JSON(ctx, "GET", path, nil)
	if err != nil {
		return nil, err
	}
	arr, ok := v.(jsonv.Array)
	if !ok {
		return nil, fmt.Errorf("GET %s: expected a list", path)
	}
	return arr, nil
}

func field(obj jsonv.Object, keys ...string) jsonv.Value {
	v, ok := jsonv.Get(obj, keys...)
	if !ok {
		return jsonv.Null{}
	}
	return v
}

type valueType int

const (
	typeBool valueType = iota
	typeInt
	typeString
	typeJSON
)

var generalSettings = map[string]valueType{
	"allow_registration":                 typeBool,
	"opds_enabled":                       typeBool,
	"update_check_enabled":               typeBool,
	"max_upload_size_mb":                 typeInt,
	"audit_retention_days":               typeInt,
	"authors_auto_enrichment_enabled":    typeBool,
	"authors_auto_enrichment_write_mode": typeString,
	"authors_auto_enrichment_config":     typeJSON,
	"authors_provider_audnexus_enabled":  typeBool,
}

func decodeSetting(t valueType, raw string) (jsonv.Value, error) {
	switch t {
	case typeBool:
		switch raw {
		case "true":
			return jsonv.Bool(true), nil
		case "false":
			return jsonv.Bool(false), nil
		}
		return nil, fmt.Errorf("not a boolean: %q", raw)
	case typeInt:
		v, err := jsonv.Parse([]byte(raw))
		if err != nil {
			return nil, fmt.Errorf("not a number: %q", raw)
		}
		if _, ok := v.(jsonv.Number); !ok {
			return nil, fmt.Errorf("not a number: %q", raw)
		}
		return v, nil
	case typeString:
		return jsonv.String(raw), nil
	default:
		return jsonv.Parse([]byte(raw))
	}
}

func encodeSetting(t valueType, v jsonv.Value) (string, error) {
	switch t {
	case typeBool:
		b, ok := v.(jsonv.Bool)
		if !ok {
			return "", fmt.Errorf("expected a boolean")
		}
		if b {
			return "true", nil
		}
		return "false", nil
	case typeInt:
		n, ok := v.(jsonv.Number)
		if !ok {
			return "", fmt.Errorf("expected a number")
		}
		return string(jsonv.Marshal(n)), nil
	case typeString:
		s, ok := v.(jsonv.String)
		if !ok {
			return "", fmt.Errorf("expected a string")
		}
		return string(s), nil
	default:
		return string(jsonv.Marshal(v)), nil
	}
}

type generalKind struct{}

func (generalKind) Name() string      { return "settings.general" }
func (generalKind) Section() []string { return []string{"settings", "general"} }
func (generalKind) Deps() []string    { return nil }

func settingRows(ctx context.Context, rt *engine.Runtime) (map[string]string, error) {
	rows, err := getArray(ctx, rt, "/app-settings")
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, row := range rows {
		obj, ok := row.(jsonv.Object)
		if !ok {
			continue
		}
		key, _ := obj["key"].(jsonv.String)
		value, _ := obj["value"].(jsonv.String)
		out[string(key)] = string(value)
	}
	return out, nil
}

func (g generalKind) Validate(rt *engine.Runtime, desired jsonv.Value) error {
	obj, ok := desired.(jsonv.Object)
	if !ok {
		return fmt.Errorf("settings.general must be a mapping")
	}
	known := map[string]bool{}
	for k := range generalSettings {
		known[k] = true
	}
	if err := engine.ValidateObject("settings.general", obj, known, nil); err != nil {
		return err
	}
	for _, k := range jsonv.Keys(obj) {
		if _, err := encodeSetting(generalSettings[k], obj[k]); err != nil {
			return fmt.Errorf("settings.general.%s: %w", k, err)
		}
	}
	return nil
}

func (g generalKind) Plan(ctx context.Context, rt *engine.Runtime, desired jsonv.Value) ([]engine.Change, error) {
	if err := g.Validate(rt, desired); err != nil {
		return nil, err
	}
	want := jsonv.Merge(rt.Defaults.Object(g.Name()), desired).(jsonv.Object)
	rows, err := settingRows(ctx, rt)
	if err != nil {
		return nil, err
	}
	var changes []engine.Change
	for _, key := range jsonv.Keys(want) {
		raw, present := rows[key]
		if !present {
			if _, explicit := desired.(jsonv.Object)[key]; explicit {
				return nil, fmt.Errorf("settings.general.%s: the server has no such setting", key)
			}
			continue
		}
		have, err := decodeSetting(generalSettings[key], raw)
		if err != nil {
			return nil, fmt.Errorf("settings.general.%s: %w", key, err)
		}
		if jsonv.Equal(want[key], have) {
			continue
		}
		encoded, err := encodeSetting(generalSettings[key], want[key])
		if err != nil {
			return nil, err
		}
		settingKey := key
		changes = append(changes, engine.Change{
			Kind: g.Name(), Key: key, Action: engine.ActionUpdate,
			Run: func(ctx context.Context) error {
				_, err := rt.Write(ctx, "PATCH", "/app-settings/"+settingKey, jsonv.Object{"value": jsonv.String(encoded)})
				return err
			},
		})
	}
	return changes, nil
}

func (g generalKind) Capture(ctx context.Context, rt *engine.Runtime) (jsonv.Value, error) {
	rows, err := settingRows(ctx, rt)
	if err != nil {
		return nil, err
	}
	out := jsonv.Object{}
	names := make([]string, 0, len(generalSettings))
	for k := range generalSettings {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		raw, present := rows[k]
		if !present {
			continue
		}
		v, err := decodeSetting(generalSettings[k], raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}
		out[k] = v
	}
	return out, nil
}

func policySingletons() []engine.Kind {
	pattern := func(name, path string) engine.Kind {
		return &engine.Singleton{
			KindName: "settings." + name, Path: []string{"settings", name},
			Read: path, Write: path, Method: "PUT", Wrap: "pattern",
		}
	}
	return []engine.Kind{
		pattern("uploadFilePattern", "/app-settings/upload-pattern"),
		pattern("uploadFilePatternFolder", "/app-settings/upload-pattern-folder"),
		pattern("downloadFilePattern", "/app-settings/download-pattern"),
		&engine.Singleton{
			KindName: "settings.crossPlatformPathSanitization", Path: []string{"settings", "crossPlatformPathSanitization"},
			Read: "/app-settings/cross-platform-path-sanitization", Write: "/app-settings/cross-platform-path-sanitization",
			Method: "PUT", Wrap: "enabled",
		},
		&engine.Singleton{
			KindName: "settings.invitationLifetimeMinutes", Path: []string{"settings", "invitationLifetimeMinutes"},
			Read: "/app-settings/invitation-lifetime", Write: "/app-settings/invitation-lifetime",
			Method: "PUT", Wrap: "minutes",
		},
		&engine.Singleton{
			KindName: "settings.startingPermissions", Path: []string{"settings", "startingPermissions"},
			Read: "/app-settings/starting-permissions", Write: "/app-settings/starting-permissions",
			Method: "PUT", Wrap: "permissionNames", FullBody: true,
			Project: func(view jsonv.Value) (jsonv.Object, error) {
				arr, ok := view.(jsonv.Array)
				if !ok {
					return nil, fmt.Errorf("starting permissions: expected a list")
				}
				return jsonv.Object{"permissionNames": arr}, nil
			},
		},
		&engine.Singleton{
			KindName: "settings.defaultLibraryAccess", Path: []string{"settings", "defaultLibraryAccess"},
			Dependencies: []string{"libraries"},
			Read:         "/app-settings/default-library-access", Write: "/app-settings/default-library-access",
			Method: "PUT", Wrap: "libraryIds", FullBody: true,
		},
		&engine.Singleton{
			KindName: "settings.apiKeys", Path: []string{"settings", "apiKeys"},
			Read: "/app-settings/api-keys", Write: "/app-settings/api-keys",
			Method: "PUT", FullBody: true,
		},
	}
}
