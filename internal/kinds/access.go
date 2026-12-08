package kinds

import (
	"context"
	"fmt"
	"sort"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/engine"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
)

func oidcProviders() engine.Kind {
	return &engine.Collection{
		KindName: "oidcProviders", Path: []string{"oidcProviders"},
		List: "/app-settings/oidc/providers", Key: "slug", IDField: "slug",
		Create: "/app-settings/oidc/providers", Update: "/app-settings/oidc/providers/{id}", UpdateMethod: "PUT",
		Delete:  "/app-settings/oidc/providers/{id}",
		Probe:   jsonv.Object{"slug": jsonv.String("capture-probe"), "displayName": jsonv.String("Probe"), "issuerUri": jsonv.String("http://localhost:1/"), "clientId": jsonv.String("probe")},
		Exclude: []string{"displayOrder"},
		Flags:   []string{"groupMappings"},
		Extras:  oidcGroupMappings,
		Finish:  oidcReorder,
	}
}

func mappingKey(obj jsonv.Object) string {
	claim, _ := obj["oidcGroupClaim"].(jsonv.String)
	perm, _ := obj["permissionName"].(jsonv.String)
	return string(claim) + "\x00" + string(perm)
}

func oidcGroupMappings(ctx context.Context, rt *engine.Runtime, full jsonv.Object, observed jsonv.Object, id *engine.IDBox) ([]engine.Change, error) {
	wantList, _ := full["groupMappings"].(jsonv.Array)
	want := map[string]jsonv.Object{}
	for i, raw := range wantList {
		obj, ok := raw.(jsonv.Object)
		if !ok {
			return nil, fmt.Errorf("groupMappings[%d] must be a mapping", i)
		}
		if _, ok := obj["oidcGroupClaim"].(jsonv.String); !ok {
			return nil, fmt.Errorf("groupMappings[%d].oidcGroupClaim is required", i)
		}
		if _, ok := obj["permissionName"].(jsonv.String); !ok {
			return nil, fmt.Errorf("groupMappings[%d].permissionName is required", i)
		}
		want[mappingKey(obj)] = obj
	}
	slug, _ := full["slug"].(jsonv.String)
	have := map[string]jsonv.Object{}
	if observed != nil {
		arr, err := getArray(ctx, rt, "/app-settings/oidc/providers/"+string(slug)+"/group-mappings")
		if err != nil {
			return nil, err
		}
		for _, raw := range arr {
			if obj, ok := raw.(jsonv.Object); ok {
				have[mappingKey(obj)] = obj
			}
		}
	}
	var changes []engine.Change
	keys := make([]string, 0, len(want))
	for k := range want {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, present := have[k]; present {
			continue
		}
		body := jsonv.Object{"oidcGroupClaim": want[k]["oidcGroupClaim"], "permissionName": want[k]["permissionName"]}
		label := fmt.Sprintf("%s:%s", string(want[k]["oidcGroupClaim"].(jsonv.String)), string(want[k]["permissionName"].(jsonv.String)))
		changes = append(changes, engine.Change{
			Kind: "oidcProviders", Key: string(slug) + "/mapping/" + label, Action: engine.ActionCreate,
			Run: func(ctx context.Context) error {
				_, err := rt.Write(ctx, "POST", "/app-settings/oidc/providers/"+string(slug)+"/group-mappings", body)
				return err
			},
		})
	}
	var stale []string
	for k := range have {
		if _, wanted := want[k]; !wanted {
			stale = append(stale, k)
		}
	}
	sort.Strings(stale)
	for _, k := range stale {
		obj := have[k]
		label := fmt.Sprintf("%s:%s", string(obj["oidcGroupClaim"].(jsonv.String)), string(obj["permissionName"].(jsonv.String)))
		if !rt.Prune {
			changes = append(changes, engine.Change{Kind: "oidcProviders", Key: string(slug) + "/mapping/" + label, Action: engine.ActionUnmanaged})
			continue
		}
		mappingID := engine.PathID(obj["id"])
		changes = append(changes, engine.Change{
			Kind: "oidcProviders", Key: string(slug) + "/mapping/" + label, Action: engine.ActionDelete,
			Run: func(ctx context.Context) error {
				_, err := rt.Client.JSON(ctx, "DELETE", "/app-settings/oidc/providers/"+string(slug)+"/group-mappings/"+mappingID, nil)
				return err
			},
		})
	}
	return changes, nil
}

func oidcReorder(ctx context.Context, rt *engine.Runtime, wanted []string, observed []jsonv.Object, created bool) ([]engine.Change, error) {
	sort.SliceStable(observed, func(i, j int) bool {
		a, _ := observed[i]["displayOrder"].(jsonv.Number)
		b, _ := observed[j]["displayOrder"].(jsonv.Number)
		return a < b
	})
	wantedSet := map[string]bool{}
	for _, k := range wanted {
		wantedSet[k] = true
	}
	var current []string
	for _, obj := range observed {
		if slug, ok := obj["slug"].(jsonv.String); ok && wantedSet[string(slug)] {
			current = append(current, string(slug))
		}
	}
	inSync := !created && len(current) == len(wanted)
	for i := 0; inSync && i < len(wanted); i++ {
		inSync = current[i] == wanted[i]
	}
	if inSync || len(wanted) < 2 {
		return nil, nil
	}
	body := jsonv.Object{"slugs": jsonv.FromStrings(wanted)}
	return []engine.Change{{
		Kind: "oidcProviders", Key: "order", Action: engine.ActionUpdate,
		Run: func(ctx context.Context) error {
			_, err := rt.Write(ctx, "PUT", "/app-settings/oidc/providers/reorder", body)
			return err
		},
	}}, nil
}

func libraries() engine.Kind {
	return &engine.Collection{
		KindName: "libraries", Path: []string{"libraries"},
		List: "/libraries", Key: "name", IDField: "id",
		Create: "/libraries", Update: "/libraries/{id}", UpdateMethod: "PATCH", Delete: "/libraries/{id}",
		OrderKey: "displayOrder", Destructive: true,
		Probe: jsonv.Object{
			"name":    jsonv.String("capture-probe"),
			"icon":    jsonv.String("book"),
			"folders": jsonv.Array{jsonv.String("/books/capture-probe")},
		},
		Exclude: []string{"metadataFetchPreferences", "bookMetadataFetchConfig", "bookMetadataFetchLastRunAt", "bookMetadataFetchLastQueuedCount", "koreaderHashRevision"},
		Project: func(item jsonv.Object) jsonv.Object {
			out := jsonv.Clone(item).(jsonv.Object)
			if folders, ok := item["folders"].(jsonv.Array); ok {
				paths := jsonv.Array{}
				for _, f := range folders {
					if obj, ok := f.(jsonv.Object); ok {
						if p, ok := obj["path"].(jsonv.String); ok {
							paths = append(paths, p)
						}
					}
				}
				out["folders"] = paths
			}
			return out
		},
	}
}

func emailProviders() engine.Kind {
	return &engine.Collection{
		KindName: "email.providers", Path: []string{"email", "providers"},
		List: "/email/providers", Key: "name", IDField: "id",
		Create: "/email/providers", Update: "/email/providers/{id}", UpdateMethod: "PUT", Delete: "/email/providers/{id}",
		Secrets:     []string{"password"},
		SecretFlags: map[string]string{"password": "hasPassword"},
		Flags:       []string{"isDefault", "isSystemProvider", "isShared"},
		Probe: jsonv.Object{
			"name": jsonv.String("capture-probe"), "host": jsonv.String("smtp.example.com"), "port": jsonv.Number(587),
			"auth": jsonv.Bool(false), "ssl": jsonv.Bool(false), "startTls": jsonv.Bool(false), "tlsRejectUnauthorized": jsonv.Bool(true),
		},
		Protected: func(rt *engine.Runtime, item jsonv.Object) bool {
			return !jsonv.Equal(item["userId"], rt.AdminID)
		},
		Extras: emailFlags,
		PreDelete: func(ctx context.Context, rt *engine.Runtime, observed jsonv.Object) error {
			if observed["isSystemProvider"] != jsonv.Bool(true) {
				return nil
			}
			_, err := rt.Client.JSON(ctx, "DELETE", "/email/providers/system", nil)
			return err
		},
	}
}

func flagValue(full, observed jsonv.Object, key string) (want bool, have bool) {
	if v, ok := full[key].(jsonv.Bool); ok {
		want = bool(v)
	}
	if v, ok := observed[key].(jsonv.Bool); ok {
		have = bool(v)
	}
	return want, have
}

func emailFlags(ctx context.Context, rt *engine.Runtime, full jsonv.Object, observed jsonv.Object, id *engine.IDBox) ([]engine.Change, error) {
	name, _ := full["name"].(jsonv.String)
	label := string(name)
	var changes []engine.Change
	patch := func(kind, suffix, method string) engine.Change {
		return engine.Change{
			Kind: "email.providers", Key: label + "/" + kind, Action: engine.ActionUpdate,
			Run: func(ctx context.Context) error {
				path := "/email/providers/" + engine.PathID(id.V) + suffix
				if method == "DELETE" {
					path = "/email/providers/system"
				}
				_, err := rt.Client.JSON(ctx, method, path, nil)
				return err
			},
		}
	}
	wantDefault, haveDefault := flagValue(full, observed, "isDefault")
	if wantDefault && !haveDefault {
		changes = append(changes, patch("isDefault", "/default", "PATCH"))
	}
	wantSystem, haveSystem := flagValue(full, observed, "isSystemProvider")
	switch {
	case wantSystem && !haveSystem:
		changes = append(changes, patch("isSystemProvider", "/system", "PATCH"))
	case !wantSystem && haveSystem:
		changes = append(changes, patch("isSystemProvider", "", "DELETE"))
	}
	wantShared, haveShared := flagValue(full, observed, "isShared")
	if wantShared != haveShared {
		changes = append(changes, patch("isShared", "/share", "PATCH"))
	}
	return changes, nil
}
