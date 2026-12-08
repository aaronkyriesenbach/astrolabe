package engine_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/client"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/engine"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/fakeserver"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
)

func parse(t *testing.T, doc string) jsonv.Value {
	t.Helper()
	v, err := jsonv.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func itemsKind() *engine.Collection {
	return &engine.Collection{
		KindName: "items", Path: []string{"items"},
		List: "/items", Key: "name", IDField: "id",
		Create: "/items", Update: "/items/{id}", UpdateMethod: "PUT", Delete: "/items/{id}",
		Secrets:     []string{"password"},
		SecretFlags: map[string]string{"password": "hasPassword"},
		Exclude:     []string{"hasPassword"},
		ExtraKeys:   []string{"host"},
	}
}

type harness struct {
	server *fakeserver.Server
	rt     *engine.Runtime
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	s := fakeserver.New()
	t.Cleanup(s.Close)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	c := client.New(s.URL, &http.Client{Timeout: 5 * time.Second}, log)
	_, err := c.Bootstrap(context.Background(), client.BootstrapOptions{
		Admin:        client.Credentials{Username: "admin", Password: s.Password},
		ReadyTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defaults := engine.Defaults{"items": parse(t, `{"port":25}`)}
	rt := engine.NewRuntime(c, log, defaults)
	rt.Apply = true
	return &harness{server: s, rt: rt}
}

func (h *harness) reconcile(t *testing.T, doc string) *engine.Report {
	t.Helper()
	sections := parse(t, doc).(jsonv.Object)
	report, err := engine.Reconcile(context.Background(), h.rt, []engine.Kind{itemsKind()}, sections)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Failed) > 0 {
		t.Fatalf("reconcile failures: %v", report.Failed)
	}
	return report
}

func countAction(report *engine.Report, action engine.Action) int {
	n := 0
	for _, c := range report.Changes {
		if c.Action == action {
			n++
		}
	}
	return n
}

func TestCollectionCreatesWithDefaultsThenSettles(t *testing.T) {
	h := newHarness(t)
	report := h.reconcile(t, `{"items":[{"name":"a","host":"h1"}]}`)
	if countAction(report, engine.ActionCreate) != 1 {
		t.Fatalf("expected one create, got %v", report.Changes)
	}
	items := h.server.Snapshot()
	if len(items) != 1 || items[1]["port"] != jsonv.Number(25) {
		t.Fatalf("defaults were not applied on create: %v", items)
	}
	h.rt.FirstPass = false
	again := h.reconcile(t, `{"items":[{"name":"a","host":"h1"}]}`)
	if again.Drift() != 0 {
		t.Fatalf("second run should be clean, got %v", again.Changes)
	}
}

func TestCollectionStrictResetsOmittedFieldsToDefaults(t *testing.T) {
	h := newHarness(t)
	h.server.Seed(jsonv.Object{"name": jsonv.String("a"), "host": jsonv.String("h1"), "port": jsonv.Number(999)})
	report := h.reconcile(t, `{"items":[{"name":"a","host":"h1"}]}`)
	if countAction(report, engine.ActionUpdate) != 1 {
		t.Fatalf("expected the drifted port to be reset: %v", report.Changes)
	}
	if got := h.server.Snapshot()[1]["port"]; got != jsonv.Number(25) {
		t.Fatalf("port should be reset to the default, got %v", got)
	}
}

func TestCollectionUpdatesOnlyChangedFields(t *testing.T) {
	h := newHarness(t)
	h.server.Seed(jsonv.Object{"name": jsonv.String("a"), "host": jsonv.String("old"), "port": jsonv.Number(25)})
	report := h.reconcile(t, `{"items":[{"name":"a","host":"new"}]}`)
	var fields []string
	for _, c := range report.Changes {
		if c.Action == engine.ActionUpdate {
			fields = c.Fields
		}
	}
	if len(fields) != 1 || fields[0] != "host" {
		t.Fatalf("expected only host to change, got %v", fields)
	}
}

func TestExtraItemsAreLeftAloneWithoutPrune(t *testing.T) {
	h := newHarness(t)
	h.server.Seed(jsonv.Object{"name": jsonv.String("keep-me")})
	report := h.reconcile(t, `{"items":[]}`)
	if countAction(report, engine.ActionUnmanaged) != 1 || countAction(report, engine.ActionDelete) != 0 {
		t.Fatalf("unexpected changes %v", report.Changes)
	}
	if len(h.server.Snapshot()) != 1 {
		t.Fatal("an unmanaged item was deleted without prune")
	}
}

func TestExtraItemsAreDeletedWithPrune(t *testing.T) {
	h := newHarness(t)
	h.rt.Prune = true
	h.server.Seed(jsonv.Object{"name": jsonv.String("stale")})
	h.server.Seed(jsonv.Object{"name": jsonv.String("wanted"), "port": jsonv.Number(25)})
	h.reconcile(t, `{"items":[{"name":"wanted"}]}`)
	items := h.server.Snapshot()
	if len(items) != 1 || items[2]["name"] != jsonv.String("wanted") {
		t.Fatalf("prune should leave only the wanted item: %v", items)
	}
}

func TestAbsentSectionIsNotManaged(t *testing.T) {
	h := newHarness(t)
	h.rt.Prune = true
	h.server.Seed(jsonv.Object{"name": jsonv.String("untouched")})
	h.reconcile(t, `{}`)
	if len(h.server.Snapshot()) != 1 {
		t.Fatal("a section missing from the config must not be managed")
	}
}

func TestSecretsAreWrittenOnFirstPassOnly(t *testing.T) {
	h := newHarness(t)
	h.server.Seed(jsonv.Object{"name": jsonv.String("a"), "host": jsonv.String("h"), "port": jsonv.Number(25), "password": jsonv.String("old")})
	doc := `{"items":[{"name":"a","host":"h","password":"new"}]}`

	h.rt.FirstPass = true
	first := h.reconcile(t, doc)
	if countAction(first, engine.ActionSecret) != 1 {
		t.Fatalf("first pass should refresh the secret: %v", first.Changes)
	}
	if h.server.Snapshot()[1]["password"] != jsonv.String("new") {
		t.Fatal("the secret was not written")
	}

	h.rt.FirstPass = false
	second := h.reconcile(t, doc)
	if len(second.Changes) != 0 {
		t.Fatalf("an unchanged secret must not be rewritten: %v", second.Changes)
	}

	changed := h.reconcile(t, `{"items":[{"name":"a","host":"h","password":"rotated"}]}`)
	if countAction(changed, engine.ActionSecret) != 1 {
		t.Fatalf("a rotated secret should be rewritten: %v", changed.Changes)
	}
}

func TestMissingSecretOnServerForcesWrite(t *testing.T) {
	h := newHarness(t)
	h.server.Seed(jsonv.Object{"name": jsonv.String("a"), "host": jsonv.String("h"), "port": jsonv.Number(25)})
	h.rt.FirstPass = false
	report := h.reconcile(t, `{"items":[{"name":"a","host":"h","password":"pw"}]}`)
	if countAction(report, engine.ActionSecret) != 1 {
		t.Fatalf("a secret the server lacks must be written: %v", report.Changes)
	}
}

func TestPlanDoesNotMutate(t *testing.T) {
	h := newHarness(t)
	h.rt.Apply = false
	before := len(h.server.RequestLog())
	h.reconcile(t, `{"items":[{"name":"a","host":"h"}]}`)
	for _, line := range h.server.RequestLog()[before:] {
		if strings.HasPrefix(line, "POST") || strings.HasPrefix(line, "PUT") || strings.HasPrefix(line, "DELETE") {
			t.Fatalf("plan mode issued a write: %s", line)
		}
	}
}

func TestDuplicateKeysAreRejected(t *testing.T) {
	h := newHarness(t)
	sections := parse(t, `{"items":[{"name":"a"},{"name":"a"}]}`).(jsonv.Object)
	report, err := engine.Reconcile(context.Background(), h.rt, []engine.Kind{itemsKind()}, sections)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Failed) != 1 {
		t.Fatalf("expected the kind to fail planning, got %v", report.Failed)
	}
}

func TestUnknownFieldsAreRejected(t *testing.T) {
	h := newHarness(t)
	sections := parse(t, `{"items":[{"name":"a","hots":"typo"}]}`).(jsonv.Object)
	report, err := engine.Reconcile(context.Background(), h.rt, []engine.Kind{itemsKind()}, sections)
	if err != nil {
		t.Fatal(err)
	}
	failure := report.Failed["items"]
	if failure == nil || !strings.Contains(failure.Error(), "hots") {
		t.Fatalf("expected an unknown-field failure, got %v", failure)
	}
}

type stubKind struct {
	name string
	deps []string
	fail bool
	ran  *[]string
}

func (s stubKind) Name() string      { return s.name }
func (s stubKind) Section() []string { return []string{s.name} }
func (s stubKind) Deps() []string    { return s.deps }
func (s stubKind) Validate(*engine.Runtime, jsonv.Value) error {
	return nil
}
func (s stubKind) Plan(context.Context, *engine.Runtime, jsonv.Value) ([]engine.Change, error) {
	return []engine.Change{{
		Kind: s.name, Action: engine.ActionUpdate,
		Run: func(context.Context) error {
			*s.ran = append(*s.ran, s.name)
			if s.fail {
				return errors.New("boom")
			}
			return nil
		},
	}}, nil
}
func (s stubKind) Capture(context.Context, *engine.Runtime) (jsonv.Value, error) {
	return nil, nil
}

func TestOrderRespectsDependencies(t *testing.T) {
	var ran []string
	kinds := []engine.Kind{
		stubKind{name: "c", deps: []string{"b"}, ran: &ran},
		stubKind{name: "a", ran: &ran},
		stubKind{name: "b", deps: []string{"a"}, ran: &ran},
	}
	ordered, err := engine.Order(kinds)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, k := range ordered {
		names = append(names, k.Name())
	}
	if strings.Join(names, ",") != "a,b,c" {
		t.Fatalf("got %v", names)
	}
}

func TestOrderDetectsCycles(t *testing.T) {
	var ran []string
	kinds := []engine.Kind{
		stubKind{name: "a", deps: []string{"b"}, ran: &ran},
		stubKind{name: "b", deps: []string{"a"}, ran: &ran},
	}
	if _, err := engine.Order(kinds); err == nil {
		t.Fatal("expected a cycle error")
	}
}

func TestFailedKindSkipsItsDependents(t *testing.T) {
	var ran []string
	kinds := []engine.Kind{
		stubKind{name: "a", fail: true, ran: &ran},
		stubKind{name: "b", deps: []string{"a"}, ran: &ran},
		stubKind{name: "c", ran: &ran},
	}
	h := newHarness(t)
	sections := parse(t, `{"a":{},"b":{},"c":{}}`).(jsonv.Object)
	report, err := engine.Reconcile(context.Background(), h.rt, kinds, sections)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(ran, ",") != "a,c" {
		t.Fatalf("expected b to be skipped, ran %v", ran)
	}
	if len(report.Skipped) != 1 || report.Skipped[0] != "b" {
		t.Fatalf("skipped = %v", report.Skipped)
	}
}
