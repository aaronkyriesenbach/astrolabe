package schema

import (
	"testing"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/defaults"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
)

func generated(t *testing.T) jsonv.Object {
	t.Helper()
	snap, err := defaults.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	v, err := jsonv.Parse(Generate(snap))
	if err != nil {
		t.Fatalf("schema is not valid JSON: %v", err)
	}
	return v.(jsonv.Object)
}

func TestSchemaCoversEverySection(t *testing.T) {
	root := generated(t)
	for _, path := range [][]string{
		{"properties", "server"},
		{"properties", "reconciler"},
		{"properties", "libraries"},
		{"properties", "oidcProviders"},
		{"properties", "settings", "properties", "general"},
		{"properties", "email", "properties", "providers"},
		{"properties", "ai", "properties", "connections"},
		{"properties", "bookRequests", "properties", "downloadClients"},
		{"properties", "libraryDock", "properties", "libraries"},
	} {
		if _, ok := jsonv.Get(root, path...); !ok {
			t.Fatalf("schema is missing %v", path)
		}
	}
}

func TestSchemaIsDeterministic(t *testing.T) {
	snap, err := defaults.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	if string(Generate(snap)) != string(Generate(snap)) {
		t.Fatal("schema output must be stable")
	}
}

func TestSchemaLibraryItemRequiresItsKeyFields(t *testing.T) {
	root := generated(t)
	items, ok := jsonv.Get(root, "properties", "libraries", "items")
	if !ok {
		t.Fatal("libraries items schema missing")
	}
	required, ok := jsonv.Strings(items.(jsonv.Object)["required"])
	if !ok {
		t.Fatal("libraries items declare no required fields")
	}
	want := map[string]bool{"name": true, "icon": true, "folders": true}
	for _, r := range required {
		delete(want, r)
	}
	if len(want) != 0 {
		t.Fatalf("required fields missing from the schema: %v", want)
	}
}
