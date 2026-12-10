package kinds

import (
	"context"
	"testing"

	"github.com/aaronkyriesenbach/astrolabe/internal/jsonv"
)

func TestSettingEncodingRoundTrips(t *testing.T) {
	cases := []struct {
		kind  valueType
		raw   string
		value jsonv.Value
	}{
		{typeBool, "true", jsonv.Bool(true)},
		{typeBool, "false", jsonv.Bool(false)},
		{typeInt, "4096", jsonv.Number(4096)},
		{typeString, "missing_only", jsonv.String("missing_only")},
		{typeJSON, `{"enabled":false}`, jsonv.Object{"enabled": jsonv.Bool(false)}},
	}
	for _, c := range cases {
		decoded, err := decodeSetting(c.kind, c.raw)
		if err != nil {
			t.Fatalf("decode %q: %v", c.raw, err)
		}
		if !jsonv.Equal(decoded, c.value) {
			t.Fatalf("decode %q = %s", c.raw, jsonv.Describe(decoded))
		}
		encoded, err := encodeSetting(c.kind, c.value)
		if err != nil {
			t.Fatalf("encode %s: %v", jsonv.Describe(c.value), err)
		}
		if encoded != c.raw {
			t.Fatalf("encode = %q, want %q", encoded, c.raw)
		}
	}
}

func TestSettingEncodingRejectsWrongTypes(t *testing.T) {
	if _, err := encodeSetting(typeBool, jsonv.String("yes")); err == nil {
		t.Fatal("expected a type error for a string given to a boolean setting")
	}
	if _, err := decodeSetting(typeInt, "abc"); err == nil {
		t.Fatal("expected an error decoding a non-numeric integer setting")
	}
}

func TestDropResolvedFoldersOnlyWhenLibraryIsSet(t *testing.T) {
	want := jsonv.Object{"destinations": jsonv.Object{
		"ebook":     jsonv.Object{"libraryId": jsonv.Number(1), "folderId": jsonv.Null{}},
		"audiobook": jsonv.Object{"libraryId": jsonv.Null{}, "folderId": jsonv.Null{}},
	}}
	got := dropResolvedFolders(want)["destinations"].(jsonv.Object)
	if _, present := got["ebook"].(jsonv.Object)["folderId"]; present {
		t.Fatal("a null folder next to a library must be left to the server")
	}
	if _, present := got["audiobook"].(jsonv.Object)["folderId"]; !present {
		t.Fatal("without a library the folder must stay explicit")
	}
}

func TestOIDCReorderOnlyWhenOrderDiffers(t *testing.T) {
	observed := func(slugs ...string) []jsonv.Object {
		out := make([]jsonv.Object, len(slugs))
		for i, s := range slugs {
			out[i] = jsonv.Object{"slug": jsonv.String(s), "displayOrder": jsonv.Number(i)}
		}
		return out
	}
	same, err := oidcReorder(context.Background(), nil, []string{"a", "b"}, observed("a", "b"), false)
	if err != nil || len(same) != 0 {
		t.Fatalf("in-sync providers must not be reordered: %v %v", same, err)
	}
	swapped, err := oidcReorder(context.Background(), nil, []string{"b", "a"}, observed("a", "b"), false)
	if err != nil || len(swapped) != 1 {
		t.Fatalf("a swapped order must be reordered: %v %v", swapped, err)
	}
	created, err := oidcReorder(context.Background(), nil, []string{"a", "b"}, observed("a"), true)
	if err != nil || len(created) != 1 {
		t.Fatalf("a newly created provider must be placed: %v %v", created, err)
	}
	single, err := oidcReorder(context.Background(), nil, []string{"a"}, observed("a"), true)
	if err != nil || len(single) != 0 {
		t.Fatalf("a single provider needs no ordering: %v %v", single, err)
	}
}

func TestEveryKindHasAUniqueSection(t *testing.T) {
	seen := map[string]bool{}
	for _, k := range All() {
		name := k.Name()
		if seen[name] {
			t.Fatalf("duplicate kind %q", name)
		}
		seen[name] = true
		if len(k.Section()) == 0 {
			t.Fatalf("kind %q has no section", name)
		}
	}
}
