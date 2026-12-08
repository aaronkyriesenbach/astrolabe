package defaults

import (
	"fmt"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/engine"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
)

type Snapshot struct {
	Version string
	Kinds   engine.Defaults
}

func Embedded() (Snapshot, error) {
	return Parse(raw)
}

func Parse(data []byte) (Snapshot, error) {
	v, err := jsonv.Parse(data)
	if err != nil {
		return Snapshot{}, fmt.Errorf("parsing defaults snapshot: %w", err)
	}
	root, ok := v.(jsonv.Object)
	if !ok {
		return Snapshot{}, fmt.Errorf("defaults snapshot: unexpected shape")
	}
	snap := Snapshot{Kinds: engine.Defaults{}}
	if version, ok := root["version"].(jsonv.String); ok {
		snap.Version = string(version)
	}
	if kinds, ok := root["kinds"].(jsonv.Object); ok {
		for k, val := range kinds {
			snap.Kinds[k] = val
		}
	}
	return snap, nil
}

func Marshal(snap Snapshot) []byte {
	kinds := jsonv.Object{}
	for k, v := range snap.Kinds {
		kinds[k] = v
	}
	root := jsonv.Object{"version": jsonv.String(snap.Version), "kinds": kinds}
	return append(jsonv.MarshalIndent(root), '\n')
}
