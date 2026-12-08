package engine_test

import (
	"context"
	"strings"
	"testing"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/engine"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
)

type mixedKind struct {
	name string
	deps []string
	ran  *[]string
}

func (m mixedKind) Name() string      { return m.name }
func (m mixedKind) Section() []string { return []string{m.name} }
func (m mixedKind) Deps() []string    { return m.deps }
func (m mixedKind) Validate(*engine.Runtime, jsonv.Value) error {
	return nil
}
func (m mixedKind) Capture(context.Context, *engine.Runtime) (jsonv.Value, error) {
	return nil, nil
}
func (m mixedKind) Plan(context.Context, *engine.Runtime, jsonv.Value) ([]engine.Change, error) {
	record := func(label string) func(context.Context) error {
		return func(context.Context) error {
			*m.ran = append(*m.ran, m.name+":"+label)
			return nil
		}
	}
	return []engine.Change{
		{Kind: m.name, Key: "x", Action: engine.ActionDelete, Run: record("delete")},
		{Kind: m.name, Key: "y", Action: engine.ActionUpdate, Run: record("update")},
	}, nil
}

func TestDeletesRunLastAndInReverseDependencyOrder(t *testing.T) {
	var ran []string
	kinds := []engine.Kind{
		mixedKind{name: "parent", ran: &ran},
		mixedKind{name: "child", deps: []string{"parent"}, ran: &ran},
	}
	h := newHarness(t)
	sections := parse(t, `{"parent":{},"child":{}}`).(jsonv.Object)
	if _, err := engine.Reconcile(context.Background(), h.rt, kinds, sections); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(ran, ",")
	want := "parent:update,child:update,child:delete,parent:delete"
	if got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}
