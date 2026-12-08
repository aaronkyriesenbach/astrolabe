package schema

import (
	"sort"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/defaults"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/engine"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/kinds"
)

func typed(t string) jsonv.Object {
	return jsonv.Object{"type": jsonv.String(t)}
}

func alternatives(base jsonv.Object) jsonv.Object {
	return jsonv.Object{"anyOf": jsonv.Array{
		base,
		jsonv.Object{"$ref": jsonv.String("#/$defs/ref")},
		jsonv.Object{"$ref": jsonv.String("#/$defs/secret")},
	}}
}

func valueSchema(v jsonv.Value) jsonv.Object {
	switch t := v.(type) {
	case jsonv.Bool:
		return typed("boolean")
	case jsonv.Number:
		return typed("number")
	case jsonv.String:
		return typed("string")
	case jsonv.Array:
		out := typed("array")
		if len(t) > 0 {
			out["items"] = valueSchema(t[0])
		}
		return out
	case jsonv.Object:
		out := typed("object")
		props := jsonv.Object{}
		for _, k := range jsonv.Keys(t) {
			props[k] = valueSchema(t[k])
		}
		out["properties"] = props
		return out
	}
	return jsonv.Object{}
}

func objectOf(defaults jsonv.Object, extra []string, required []string) jsonv.Object {
	props := jsonv.Object{}
	for _, k := range jsonv.Keys(defaults) {
		props[k] = alternatives(valueSchema(defaults[k]))
	}
	for _, k := range extra {
		if _, present := props[k]; !present {
			props[k] = jsonv.Object{}
		}
	}
	out := typed("object")
	out["properties"] = props
	out["additionalProperties"] = jsonv.Bool(false)
	if len(required) > 0 {
		sort.Strings(required)
		unique := required[:0]
		for i, k := range required {
			if i == 0 || k != required[i-1] {
				unique = append(unique, k)
			}
		}
		out["required"] = jsonv.FromStrings(unique)
	}
	return out
}

func keys(o jsonv.Object) []string {
	return jsonv.Keys(o)
}

func kindSchema(k engine.Kind, snap defaults.Snapshot) jsonv.Object {
	def := snap.Kinds.Object(k.Name())
	switch t := k.(type) {
	case *engine.Collection:
		extra := append(append(append([]string{t.Key}, t.Secrets...), t.Flags...), t.ExtraKeys...)
		extra = append(extra, t.Exclude...)
		extra = append(extra, keys(t.Probe)...)
		required := append([]string{t.Key}, keys(t.Probe)...)
		item := objectOf(def, extra, required)
		props := item["properties"].(jsonv.Object)
		props[t.Key] = typed("string")
		for k, v := range t.Probe {
			props[k] = alternatives(valueSchema(v))
		}
		for _, k := range t.Secrets {
			props[k] = alternatives(jsonv.Object{})
		}
		out := typed("array")
		out["items"] = item
		return out
	case *engine.Singleton:
		if t.Wrap != "" {
			if wrapped, ok := def[t.Wrap]; ok {
				return alternatives(valueSchema(wrapped))
			}
			return jsonv.Object{}
		}
		return objectOf(def, t.ExtraKeys, nil)
	case *engine.PerKey:
		entry := objectOf(def, t.ExtraKeys, nil)
		if t.Exact {
			entry = typed("object")
		}
		out := typed("object")
		out["additionalProperties"] = entry
		return out
	}
	if k.Name() == "settings.general" {
		props := jsonv.Object{}
		for name, typ := range kinds.GeneralSettingTypes() {
			props[name] = alternatives(typed(typ))
		}
		out := typed("object")
		out["properties"] = props
		out["additionalProperties"] = jsonv.Bool(false)
		return out
	}
	return jsonv.Object{}
}

func insert(root jsonv.Object, path []string, schema jsonv.Object) {
	cur := root
	for i, p := range path {
		props, _ := cur["properties"].(jsonv.Object)
		if props == nil {
			props = jsonv.Object{}
			cur["properties"] = props
			cur["type"] = jsonv.String("object")
			cur["additionalProperties"] = jsonv.Bool(false)
		}
		if i == len(path)-1 {
			props[p] = schema
			return
		}
		next, _ := props[p].(jsonv.Object)
		if next == nil {
			next = jsonv.Object{}
			props[p] = next
		}
		cur = next
	}
}

func Generate(snap defaults.Snapshot) []byte {
	root := jsonv.Object{
		"$schema":     jsonv.String("https://json-schema.org/draft/2020-12/schema"),
		"title":       jsonv.String("bookorbit-reconciler configuration"),
		"type":        jsonv.String("object"),
		"$defs":       defs(),
		"properties":  jsonv.Object{"server": serverSchema(), "reconciler": reconcilerSchema()},
		"description": jsonv.String("Sections that are absent are not managed. Sections that are present are fully managed: omitted fields are reset to the server defaults and, with reconciler.prune, extra resources are deleted."),
	}
	root["additionalProperties"] = jsonv.Bool(false)
	for _, k := range kinds.All() {
		insert(root, k.Section(), kindSchema(k, snap))
	}
	return append(jsonv.MarshalIndent(root), '\n')
}

func defs() jsonv.Object {
	return jsonv.Object{
		"ref": jsonv.Object{
			"type": jsonv.String("object"), "additionalProperties": jsonv.Bool(false),
			"properties": jsonv.Object{"ref": typed("string")}, "required": jsonv.FromStrings([]string{"ref"}),
		},
		"secret": jsonv.Object{
			"type": jsonv.String("object"), "additionalProperties": jsonv.Bool(false),
			"properties": jsonv.Object{"env": typed("string"), "file": typed("string")},
			"oneOf":      jsonv.Array{jsonv.Object{"required": jsonv.FromStrings([]string{"env"})}, jsonv.Object{"required": jsonv.FromStrings([]string{"file"})}},
		},
	}
}

func secretOrString() jsonv.Object {
	return jsonv.Object{"anyOf": jsonv.Array{typed("string"), jsonv.Object{"$ref": jsonv.String("#/$defs/secret")}}}
}

func serverSchema() jsonv.Object {
	admin := typed("object")
	admin["additionalProperties"] = jsonv.Bool(false)
	admin["properties"] = jsonv.Object{
		"username": typed("string"), "name": typed("string"), "email": typed("string"), "password": secretOrString(),
	}
	out := typed("object")
	out["additionalProperties"] = jsonv.Bool(false)
	out["properties"] = jsonv.Object{"url": typed("string"), "setupToken": secretOrString(), "admin": admin}
	return out
}

func reconcilerSchema() jsonv.Object {
	out := typed("object")
	out["additionalProperties"] = jsonv.Bool(false)
	out["properties"] = jsonv.Object{
		"prune": typed("boolean"), "interval": typed("string"), "readyTimeout": typed("string"), "allowVersionSkew": typed("boolean"),
	}
	return out
}
