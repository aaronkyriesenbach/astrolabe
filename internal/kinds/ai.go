package kinds

import (
	"context"
	"fmt"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/engine"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
)

func aiSettings(ctx context.Context, rt *engine.Runtime) (jsonv.Object, error) {
	return getObject(ctx, rt, "/admin/ai/settings")
}

func aiKinds() []engine.Kind {
	return []engine.Kind{
		&engine.Collection{
			KindName: "ai.connections", Path: []string{"ai", "connections"},
			List: "/admin/ai/connections", Key: "name", IDField: "id",
			Create: "/admin/ai/connections", Update: "/admin/ai/connections/{id}", UpdateMethod: "PATCH",
			Delete:      "/admin/ai/connections/{id}",
			Secrets:     []string{"key", "headers"},
			SecretFlags: map[string]string{"key": "hasKey"},
			Probe: jsonv.Object{
				"name": jsonv.String("capture-probe"), "apiType": jsonv.String("openai-chat"),
				"baseUrl": jsonv.String("http://localhost:11434/v1"),
			},
		},
		&engine.Singleton{
			KindName: "ai.slots", Path: []string{"ai", "slots"},
			Dependencies: []string{"ai.connections"},
			Read:         "/admin/ai/settings", Write: "/admin/ai/settings/slots", Method: "PUT",
			Project: func(view jsonv.Value) (jsonv.Object, error) {
				obj, ok := view.(jsonv.Object)
				if !ok {
					return nil, fmt.Errorf("ai settings: unexpected response shape")
				}
				slots, ok := obj["slots"].(jsonv.Object)
				if !ok {
					return nil, fmt.Errorf("ai settings: response has no slots")
				}
				return slots, nil
			},
		},
		&engine.Singleton{
			KindName: "ai.budget", Path: []string{"ai", "budget"},
			Read: "/admin/ai/settings", Write: "/admin/ai/settings/budget", Method: "PUT",
			Project: func(view jsonv.Value) (jsonv.Object, error) {
				obj, ok := view.(jsonv.Object)
				if !ok {
					return nil, fmt.Errorf("ai settings: unexpected response shape")
				}
				budget, ok := obj["budget"].(jsonv.Object)
				if !ok {
					return nil, fmt.Errorf("ai settings: response has no budget")
				}
				return budget, nil
			},
		},
		&engine.PerKey{
			KindName: "ai.features", Path: []string{"ai", "features"},
			Dependencies: []string{"ai.slots", "ai.budget"}, RefType: "aiFeature",
			ExtraKeys: []string{"confirmPrivacy", "readerMonthlyBudget", "readerRequestsPerMonth"},
			Fetch:     fetchAIFeature,
			Write: func(ctx context.Context, rt *engine.Runtime, id jsonv.Value, key string, body jsonv.Object) error {
				_, err := rt.Write(ctx, "PUT", "/admin/ai/settings/features/"+engine.PathID(id), body)
				return err
			},
			CaptureFn: captureAIFeatures,
		},
	}
}

func featureEntry(settings jsonv.Object, id jsonv.Value) (jsonv.Object, bool) {
	features, _ := settings["features"].(jsonv.Array)
	for _, raw := range features {
		obj, ok := raw.(jsonv.Object)
		if ok && jsonv.Equal(obj["id"], id) {
			return obj, true
		}
	}
	return nil, false
}

func featureBody(entry jsonv.Object) jsonv.Object {
	out := jsonv.Object{}
	if settings, ok := entry["settings"].(jsonv.Object); ok {
		for k, v := range settings {
			out[k] = v
		}
	}
	out["confirmPrivacy"] = jsonv.Bool(!jsonv.IsNull(entry["privacy"]))
	return out
}

func fetchAIFeature(ctx context.Context, rt *engine.Runtime, id jsonv.Value, key string) (jsonv.Object, error) {
	settings, err := aiSettings(ctx, rt)
	if err != nil {
		return nil, err
	}
	entry, ok := featureEntry(settings, id)
	if !ok {
		return nil, fmt.Errorf("AI feature %q not found", key)
	}
	return featureBody(entry), nil
}

func captureAIFeatures(ctx context.Context, rt *engine.Runtime) (jsonv.Value, error) {
	settings, err := aiSettings(ctx, rt)
	if err != nil {
		return nil, err
	}
	features, _ := settings["features"].(jsonv.Array)
	var bodies []jsonv.Object
	for _, raw := range features {
		if entry, ok := raw.(jsonv.Object); ok {
			bodies = append(bodies, featureBody(entry))
		}
	}
	merged := jsonv.Object{}
	if len(bodies) == 0 {
		return merged, nil
	}
	for k, v := range bodies[0] {
		common := true
		for _, other := range bodies[1:] {
			if _, present := other[k]; !present {
				common = false
			}
		}
		if !common {
			continue
		}
		if _, isObject := v.(jsonv.Object); isObject {
			merged[k] = jsonv.Object{}
			continue
		}
		merged[k] = v
	}
	return merged, nil
}

func requestKinds() []engine.Kind {
	return []engine.Kind{
		&engine.Singleton{
			KindName: "bookRequests.automation", Path: []string{"bookRequests", "automation"},
			Dependencies: []string{"libraries"},
			Read:         "/admin/book-request-automation", Write: "/admin/book-request-automation", Method: "PUT",
			Normalize: dropResolvedFolders,
		},
		&engine.Collection{
			KindName: "bookRequests.indexerManagers", Path: []string{"bookRequests", "indexerManagers"},
			List: "/admin/request-indexer-managers", ListKey: "managers", Key: "name", IDField: "id",
			Create: "/admin/request-indexer-managers", Update: "/admin/request-indexer-managers/{id}", UpdateMethod: "PUT",
			Delete:      "/admin/request-indexer-managers/{id}",
			Secrets:     []string{"credential"},
			SecretFlags: map[string]string{"credential": "hasCredential"},
			Exclude:     []string{"color"},
			Probe: jsonv.Object{
				"name": jsonv.String("capture-probe"), "type": jsonv.String("prowlarr"),
				"baseUrl": jsonv.String("http://localhost:1"), "credential": jsonv.String("probe"),
				"allowPrivateAddress": jsonv.Bool(true),
			},
		},
		&engine.Collection{
			KindName: "bookRequests.indexers", Path: []string{"bookRequests", "indexers"},
			List: "/admin/request-indexers", ListKey: "indexers", Key: "name", IDField: "id",
			Create: "/admin/request-indexers", Update: "/admin/request-indexers/{id}", UpdateMethod: "PUT",
			Delete:      "/admin/request-indexers/{id}",
			Secrets:     []string{"credential"},
			SecretFlags: map[string]string{"credential": "hasCredential"},
			Exclude:     []string{"color"},
			Probe: jsonv.Object{
				"name": jsonv.String("capture-probe"), "adapterType": jsonv.String("torznab"),
				"baseUrl": jsonv.String("http://localhost:1/api"), "allowPrivateAddress": jsonv.Bool(true),
			},
		},
		&engine.Collection{
			KindName: "bookRequests.downloadClients", Path: []string{"bookRequests", "downloadClients"},
			List: "/admin/download-clients", ListKey: "clients", Key: "name", IDField: "id",
			Create: "/admin/download-clients", Update: "/admin/download-clients/{id}", UpdateMethod: "PUT",
			Delete:      "/admin/download-clients/{id}",
			Secrets:     []string{"password"},
			SecretFlags: map[string]string{"password": "hasPassword"},
			Exclude:     []string{"color", "priority", "username"},
			Probe: jsonv.Object{
				"name": jsonv.String("capture-probe"), "adapterType": jsonv.String("qbittorrent"),
				"baseUrl": jsonv.String("http://localhost:1"), "allowPrivateAddress": jsonv.Bool(true),
				"pathMappings": jsonv.Array{jsonv.Object{"remotePath": jsonv.String("/downloads"), "localPath": jsonv.String("/downloads")}},
			},
		},
	}
}
