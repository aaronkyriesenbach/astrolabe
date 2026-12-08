package kinds_test

import (
	"os"
	"strings"
	"testing"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/defaults"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/kinds"
)

func loadSpec(t *testing.T) jsonv.Object {
	t.Helper()
	data, err := os.ReadFile("../../openapi/bookorbit.json")
	if err != nil {
		t.Fatal(err)
	}
	v, err := jsonv.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	return v.(jsonv.Object)
}

func TestEveryOperationUsedExistsInTheVendoredSpec(t *testing.T) {
	spec := loadSpec(t)
	paths := spec["paths"].(jsonv.Object)
	byNormalized := map[string]jsonv.Object{}
	for path, item := range paths {
		byNormalized[kinds.NormalizePath(path)] = item.(jsonv.Object)
	}
	var missing []string
	for _, op := range kinds.Operations() {
		item, ok := byNormalized[kinds.NormalizePath("/api/v1"+op.Path)]
		if !ok {
			missing = append(missing, op.Method+" "+op.Path+" (path)")
			continue
		}
		if _, ok := item[strings.ToLower(op.Method)]; !ok {
			missing = append(missing, op.Method+" "+op.Path+" (method)")
		}
	}
	if len(missing) > 0 {
		t.Fatalf("operations missing from the spec, refresh it with `make spec` or update the kinds:\n%s", strings.Join(missing, "\n"))
	}
}

func TestSpecVersionMatchesDefaultsSnapshot(t *testing.T) {
	spec := loadSpec(t)
	info := spec["info"].(jsonv.Object)
	snap, err := defaults.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	if info["version"] != jsonv.String(snap.Version) {
		t.Fatalf("spec is %v but the defaults snapshot is %q: re-run `make spec snapshot` against the same server", info["version"], snap.Version)
	}
}
