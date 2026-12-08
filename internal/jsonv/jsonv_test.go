package jsonv

import (
	"testing"
)

func mustParse(t *testing.T, s string) Value {
	t.Helper()
	v, err := Parse([]byte(s))
	if err != nil {
		t.Fatalf("parse %q: %v", s, err)
	}
	return v
}

func TestParseMarshalRoundTrip(t *testing.T) {
	in := `{"b":[1,2.5,"x",null,true],"a":{"n":null}}`
	v := mustParse(t, in)
	got := string(Marshal(v))
	want := `{"a":{"n":null},"b":[1,2.5,"x",null,true]}`
	if got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestParseRejectsTrailingData(t *testing.T) {
	if _, err := Parse([]byte(`{} {}`)); err == nil {
		t.Fatal("expected an error for trailing data")
	}
}

func TestSubsetTreatsNullAsMissing(t *testing.T) {
	want := mustParse(t, `{"a":null,"b":1}`)
	have := mustParse(t, `{"b":1,"extra":true}`)
	if !Subset(want, have) {
		t.Fatal("null in want should match a missing key")
	}
	if Subset(mustParse(t, `{"a":1}`), mustParse(t, `{"a":null}`)) {
		t.Fatal("a value must not match null")
	}
}

func TestSubsetArraysAreElementwiseAndExactLength(t *testing.T) {
	want := mustParse(t, `[{"p":"/a"}]`)
	if !Subset(want, mustParse(t, `[{"p":"/a","id":1}]`)) {
		t.Fatal("array elements should be compared as subsets")
	}
	if Subset(want, mustParse(t, `[{"p":"/a"},{"p":"/b"}]`)) {
		t.Fatal("array length must match")
	}
}

func TestDiffKeys(t *testing.T) {
	want := mustParse(t, `{"a":1,"b":{"c":2},"d":null,"e":[1]}`).(Object)
	have := mustParse(t, `{"a":1,"b":{"c":3,"x":1},"e":[1]}`).(Object)
	got := DiffKeys(want, have)
	if len(got) != 1 || got[0] != "b" {
		t.Fatalf("got %v, want [b]", got)
	}
}

func TestMergeDeepObjectsReplaceArrays(t *testing.T) {
	base := mustParse(t, `{"a":{"x":1,"y":2},"l":[1,2],"keep":true}`)
	over := mustParse(t, `{"a":{"y":9},"l":[3]}`)
	got := string(Marshal(Merge(base, over)))
	want := `{"a":{"x":1,"y":9},"keep":true,"l":[3]}`
	if got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestMergeDoesNotAliasInputs(t *testing.T) {
	base := mustParse(t, `{"a":{"x":1}}`).(Object)
	merged := Merge(base, mustParse(t, `{"a":{"y":2}}`)).(Object)
	merged["a"].(Object)["x"] = Number(99)
	if base["a"].(Object)["x"] != Number(1) {
		t.Fatal("merge mutated its input")
	}
}

func TestTransformVisitsNestedValues(t *testing.T) {
	v := mustParse(t, `{"a":[{"s":"x"}],"b":"y"}`)
	var paths []string
	_, err := Transform(v, "", func(path string, val Value) (Value, bool, error) {
		if _, ok := val.(String); ok {
			paths = append(paths, path)
		}
		return val, false, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 2 || paths[0] != "a[0].s" || paths[1] != "b" {
		t.Fatalf("unexpected paths %v", paths)
	}
}

func TestEqualNumbers(t *testing.T) {
	if !Equal(mustParse(t, `1`), mustParse(t, `1.0`)) {
		t.Fatal("1 and 1.0 should be equal")
	}
}
