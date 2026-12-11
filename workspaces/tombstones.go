package workspaces

import "strings"

func mergeTombstone(tombs map[string]int64, key string, stamp int64) {
	tombs[key] = max(tombs[key], stamp)
}

// Desktop can use either a Desktop session ID or a CLI transcript ID in a
// marker. Expand known aliases before removing records or choosing imports.
func expandTombstones(tombs map[string]int64, ids map[string]string) {
	if len(tombs) == 0 {
		return
	}
	deleted := make(map[string]int64)
	for marker, stamp := range tombs {
		kind, id, _ := strings.Cut(marker, "/")
		mergeTombstone(deleted, kind+"/"+strings.TrimPrefix(id, "local_"), stamp)
		if key, ok := ids[id]; ok {
			mergeTombstone(deleted, key, stamp)
		}
	}
	for key, stamp := range deleted {
		kind, cliID, _ := strings.Cut(key, "/")
		mergeTombstone(tombs, kind+"/local_"+cliID, stamp)
	}
	for id, key := range ids {
		if stamp, ok := deleted[key]; ok {
			kind, _, _ := strings.Cut(key, "/")
			mergeTombstone(tombs, kind+"/"+id, stamp)
		}
	}
}
