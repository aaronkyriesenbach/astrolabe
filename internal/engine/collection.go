package engine

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
)

type IDBox struct {
	V jsonv.Value
}

type ExtrasFunc func(ctx context.Context, rt *Runtime, full jsonv.Object, observed jsonv.Object, id *IDBox) ([]Change, error)

type FinishFunc func(ctx context.Context, rt *Runtime, wanted []string, observed []jsonv.Object, created bool) ([]Change, error)

type Collection struct {
	KindName     string
	Path         []string
	Dependencies []string
	List         string
	ListKey      string
	Key          string
	IDField      string
	Create       string
	Update       string
	UpdateMethod string
	Delete       string
	Project      func(item jsonv.Object) jsonv.Object
	Secrets      []string
	SecretFlags  map[string]string
	OrderKey     string
	Protected    func(rt *Runtime, item jsonv.Object) bool
	Extras       ExtrasFunc
	Finish       FinishFunc
	PreDelete    func(ctx context.Context, rt *Runtime, observed jsonv.Object) error
	Probe        jsonv.Object
	ExtraKeys    []string
	Exclude      []string
	Flags        []string
	FullBody     bool
	Destructive  bool
}

func (c *Collection) Name() string      { return c.KindName }
func (c *Collection) Section() []string { return c.Path }
func (c *Collection) Deps() []string    { return c.Dependencies }

func (c *Collection) project(item jsonv.Object) jsonv.Object {
	if c.Project == nil {
		return item
	}
	return c.Project(item)
}

func (c *Collection) known(defaults jsonv.Object) map[string]bool {
	known := map[string]bool{c.Key: true}
	for k := range defaults {
		known[k] = true
	}
	for k := range c.Probe {
		known[k] = true
	}
	for _, k := range c.Secrets {
		known[k] = true
	}
	for _, k := range c.ExtraKeys {
		known[k] = true
	}
	for _, k := range c.Exclude {
		known[k] = true
	}
	for _, k := range c.Flags {
		known[k] = true
	}
	return known
}

func (c *Collection) Validate(rt *Runtime, desired jsonv.Value) error {
	items, ok := desired.(jsonv.Array)
	if !ok {
		return fmt.Errorf("%s must be a list", c.KindName)
	}
	defaults := rt.Defaults.Object(c.KindName)
	known := c.known(defaults)
	seen := map[string]bool{}
	for i, raw := range items {
		path := fmt.Sprintf("%s[%d]", c.KindName, i)
		obj, ok := raw.(jsonv.Object)
		if !ok {
			return fmt.Errorf("%s must be a mapping", path)
		}
		key, ok := obj[c.Key].(jsonv.String)
		if !ok || key == "" {
			return fmt.Errorf("%s.%s is required and must be a string", path, c.Key)
		}
		if seen[string(key)] {
			return fmt.Errorf("%s: duplicate %s %q", c.KindName, c.Key, key)
		}
		seen[string(key)] = true
		if err := ValidateObject(path, obj, known, defaults); err != nil {
			return err
		}
	}
	return nil
}

func (c *Collection) list(ctx context.Context, rt *Runtime) ([]jsonv.Object, error) {
	raw, err := rt.Client.JSON(ctx, "GET", c.List, nil)
	if err != nil {
		return nil, err
	}
	if c.ListKey != "" {
		obj, ok := raw.(jsonv.Object)
		if !ok {
			return nil, fmt.Errorf("GET %s: unexpected response shape", c.List)
		}
		raw = obj[c.ListKey]
	}
	arr, ok := raw.(jsonv.Array)
	if !ok {
		return nil, fmt.Errorf("GET %s: expected a list", c.List)
	}
	out := make([]jsonv.Object, 0, len(arr))
	for _, item := range arr {
		obj, ok := item.(jsonv.Object)
		if !ok {
			return nil, fmt.Errorf("GET %s: unexpected list item", c.List)
		}
		out = append(out, obj)
	}
	return out, nil
}

func PathID(v jsonv.Value) string {
	switch t := v.(type) {
	case jsonv.Number:
		return strconv.FormatInt(int64(t), 10)
	case jsonv.String:
		return url.PathEscape(string(t))
	}
	return ""
}

func (c *Collection) itemPath(template string, id jsonv.Value) string {
	return strings.ReplaceAll(template, "{id}", PathID(id))
}

func pick(obj jsonv.Object, keys []string) jsonv.Object {
	out := jsonv.Object{}
	for _, k := range keys {
		if v, ok := obj[k]; ok {
			out[k] = v
		}
	}
	return out
}

func without(obj jsonv.Object, keys []string) jsonv.Object {
	drop := map[string]bool{}
	for _, k := range keys {
		drop[k] = true
	}
	out := jsonv.Object{}
	for k, v := range obj {
		if !drop[k] {
			out[k] = v
		}
	}
	return out
}

func (c *Collection) Plan(ctx context.Context, rt *Runtime, desired jsonv.Value) ([]Change, error) {
	if err := c.Validate(rt, desired); err != nil {
		return nil, err
	}
	items := desired.(jsonv.Array)
	defaults := rt.Defaults.Object(c.KindName)

	observed, err := c.list(ctx, rt)
	if err != nil {
		return nil, err
	}
	byKey := map[string]jsonv.Object{}
	for _, obs := range observed {
		key, _ := obs[c.Key].(jsonv.String)
		if _, dup := byKey[string(key)]; dup {
			return nil, fmt.Errorf("%s: server has more than one item with %s %q", c.KindName, c.Key, key)
		}
		byKey[string(key)] = obs
	}

	var changes []Change
	var wantKeys []string
	created := false
	for i, raw := range items {
		obj := raw.(jsonv.Object)
		key := string(obj[c.Key].(jsonv.String))
		wantKeys = append(wantKeys, key)
		resolved, err := rt.Refs.Resolve(ctx, rt.Apply, obj)
		if err != nil {
			return nil, fmt.Errorf("%s %q: %w", c.KindName, key, err)
		}
		full := jsonv.Merge(defaults, resolved).(jsonv.Object)
		if c.OrderKey != "" {
			if _, explicit := obj[c.OrderKey]; !explicit {
				full[c.OrderKey] = jsonv.Number(i)
			}
		}
		obs, exists := byKey[key]
		box := &IDBox{}
		if !exists {
			created = true
			changes = append(changes, c.createChange(rt, key, full, box))
		} else {
			box.V = obs[c.IDField]
			change, ok := c.updateChange(rt, key, full, obs)
			if ok {
				changes = append(changes, change)
			}
		}
		if c.Extras != nil {
			var obsForExtras jsonv.Object
			if exists {
				obsForExtras = obs
			}
			extra, err := c.Extras(ctx, rt, full, obsForExtras, box)
			if err != nil {
				return nil, fmt.Errorf("%s %q: %w", c.KindName, key, err)
			}
			changes = append(changes, extra...)
		}
	}

	inOrder := make([]jsonv.Object, len(observed))
	copy(inOrder, observed)
	if c.Finish != nil {
		extra, err := c.Finish(ctx, rt, wantKeys, inOrder, created)
		if err != nil {
			return nil, err
		}
		changes = append(changes, extra...)
	}

	var stale []string
	wanted := map[string]bool{}
	for _, k := range wantKeys {
		wanted[k] = true
	}
	for k := range byKey {
		if !wanted[k] {
			stale = append(stale, k)
		}
	}
	sort.Strings(stale)
	for _, key := range stale {
		obs := byKey[key]
		if c.Protected != nil && c.Protected(rt, obs) {
			continue
		}
		if !rt.Prune {
			changes = append(changes, Change{Kind: c.KindName, Key: key, Action: ActionUnmanaged})
			continue
		}
		id := obs[c.IDField]
		observed := obs
		changes = append(changes, Change{
			Kind: c.KindName, Key: key, Action: ActionDelete, Destructive: c.Destructive,
			Run: func(ctx context.Context) error {
				if c.PreDelete != nil {
					if err := c.PreDelete(ctx, rt, observed); err != nil {
						return err
					}
				}
				return rt.DeleteRetry(ctx, c.itemPath(c.Delete, id))
			},
		})
	}
	return changes, nil
}

func (c *Collection) createChange(rt *Runtime, key string, full jsonv.Object, box *IDBox) Change {
	return Change{
		Kind: c.KindName, Key: key, Action: ActionCreate,
		Run: func(ctx context.Context) error {
			out, err := rt.Write(ctx, "POST", c.Create, without(full, c.Flags))
			if err != nil {
				return err
			}
			if obj, ok := out.(jsonv.Object); ok {
				box.V = obj[c.IDField]
			}
			if len(c.Secrets) > 0 {
				rt.CommitSecret(c.KindName + "/" + key)
			}
			return nil
		},
	}
}

func (c *Collection) secretValues(full jsonv.Object) jsonv.Object {
	return pick(full, c.Secrets)
}

func (c *Collection) updateChange(rt *Runtime, key string, full jsonv.Object, obs jsonv.Object) (Change, bool) {
	have := c.project(obs)
	want := without(full, append(append([]string(nil), c.Secrets...), c.Flags...))
	diff := jsonv.DiffKeys(want, have)
	secrets := c.secretValues(full)
	secretID := c.KindName + "/" + key
	needSecret := false
	if len(secrets) > 0 {
		needSecret = rt.SecretNeedsWrite(secretID, Fingerprint(secrets))
		for secretKey, flagKey := range c.SecretFlags {
			if flag, ok := obs[flagKey].(jsonv.Bool); ok && !bool(flag) && !jsonv.IsNull(secrets[secretKey]) && secrets[secretKey] != jsonv.String("") {
				needSecret = true
			}
		}
	}
	id := obs[c.IDField]
	path := c.itemPath(c.Update, id)
	method := c.UpdateMethod
	if len(diff) > 0 {
		body := pick(want, diff)
		if c.FullBody {
			body = want
		}
		if needSecret {
			for k, v := range secrets {
				body[k] = v
			}
		}
		return Change{
			Kind: c.KindName, Key: key, Action: ActionUpdate, Fields: diff,
			Run: func(ctx context.Context) error {
				if _, err := rt.Write(ctx, method, path, body); err != nil {
					return err
				}
				rt.CommitSecret(secretID)
				return nil
			},
		}, true
	}
	if needSecret {
		return Change{
			Kind: c.KindName, Key: key, Action: ActionSecret, Fields: jsonv.Keys(secrets),
			Run: func(ctx context.Context) error {
				if _, err := rt.Write(ctx, method, path, secrets); err != nil {
					return err
				}
				rt.CommitSecret(secretID)
				return nil
			},
		}, true
	}
	return Change{}, false
}

func (c *Collection) Capture(ctx context.Context, rt *Runtime) (jsonv.Value, error) {
	if c.Probe == nil {
		return nil, nil
	}
	created, err := rt.Write(ctx, "POST", c.Create, c.Probe)
	if err != nil {
		return nil, fmt.Errorf("probe create: %w", err)
	}
	createdObj, ok := created.(jsonv.Object)
	if !ok {
		return nil, fmt.Errorf("probe create returned an unexpected shape")
	}
	id := createdObj[c.IDField]
	defer func() {
		if err := rt.DeleteRetry(ctx, c.itemPath(c.Delete, id)); err != nil {
			rt.Log.Warn("could not remove capture probe", "kind", c.KindName, "error", err.Error())
		}
	}()
	listed, err := c.list(ctx, rt)
	if err != nil {
		return nil, err
	}
	var item jsonv.Object
	for _, obs := range listed {
		if jsonv.Equal(obs[c.IDField], id) {
			item = obs
		}
	}
	if item == nil {
		return nil, fmt.Errorf("probe item not found after create")
	}
	projected := c.project(item)
	updatePath := c.itemPath(c.Update, id)
	_, stripped, err := rt.Client.JSONStrip(ctx, c.UpdateMethod, updatePath, projected)
	if err != nil {
		nonNull := jsonv.Object{}
		for k, v := range projected {
			if !jsonv.IsNull(v) {
				nonNull[k] = v
			}
		}
		_, more, retryErr := rt.Client.JSONStrip(ctx, c.UpdateMethod, updatePath, nonNull)
		if retryErr != nil {
			return nil, fmt.Errorf("probe roundtrip: %w", retryErr)
		}
		stripped = append(stripped, more...)
	}
	drop := append(append(append([]string(nil), stripped...), c.Exclude...), c.Key)
	drop = append(drop, c.Secrets...)
	for k := range c.Probe {
		drop = append(drop, k)
	}
	defaults := without(projected, drop)
	return defaults, nil
}
