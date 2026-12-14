package workspaces

import (
	"path/filepath"
	"strings"
)

type sessionFolder struct{ key, cwd string }

func (inv *inventory) rememberOrigin(key string, item candidate) {
	row := item.record
	if !filepath.IsAbs(row.OriginCwd) || filepath.Clean(row.OriginCwd) != row.OriginCwd || row.OriginCwd == row.Cwd {
		return
	}
	folder := sessionFolder{key, row.Cwd}
	if inv.origins == nil {
		inv.origins = make(map[sessionFolder]candidate)
	}
	if old, ok := inv.origins[folder]; !ok || row.LastActivityAt > old.record.LastActivityAt {
		inv.origins[folder] = item
	}
}

// An empty result leaves a native target alone or uses the imported cwd.
func (inv *inventory) projectOrigin(key string, item candidate, target Source) string {
	row := item.record
	if row.ImportedFrom == "local-1p-code" && (row.OriginCwd == "" || row.OriginCwd == row.Cwd) {
		original, ok := inv.origins[sessionFolder{key, row.Cwd}]
		if !ok {
			return ""
		}
		item = original
	} else if item.target {
		return ""
	}
	origin := item.record.OriginCwd
	if !filepath.IsAbs(origin) || filepath.Clean(origin) != origin {
		return ""
	}
	for _, root := range []string{liveRoot(item.source), item.source.Dir} {
		if within(root, origin) {
			rel, _ := filepath.Rel(root, origin)
			if strings.HasPrefix(rel, "scratch-workspaces"+string(filepath.Separator)) {
				return filepath.Join(liveRoot(target), rel)
			}
			return ""
		}
	}
	return origin
}
