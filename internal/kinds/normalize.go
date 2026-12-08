package kinds

import "github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"

func dropResolvedFolders(want jsonv.Object) jsonv.Object {
	destinations, ok := want["destinations"].(jsonv.Object)
	if !ok {
		return want
	}
	for medium, raw := range destinations {
		dest, ok := raw.(jsonv.Object)
		if !ok {
			continue
		}
		if !jsonv.IsNull(dest["libraryId"]) && jsonv.IsNull(dest["folderId"]) {
			delete(dest, "folderId")
		}
		destinations[medium] = dest
	}
	return want
}
