package workspaces

import (
	"path/filepath"
	"strings"
)

const sharedCodeImport = "local-1p-code"

type sessionFolder struct {
	key string
	cwd string
}

type sessionLineage struct {
	SpawnedFrom            *localParent `json:"spawnedFrom,omitempty"`
	DisplayParentSessionID string       `json:"displayParentSessionId,omitempty"`
	ForkedFromSessionID    string       `json:"forkedFromSessionId,omitempty"`
	LineageDetached        bool         `json:"lineageDetached,omitempty"`
	LineageDetachedBy      string       `json:"lineageDetachedBy,omitempty"`
}

type lineageCandidate struct {
	lineage  sessionLineage
	activity int64
	active   bool
}

func (candidate lineageCandidate) newerThan(other lineageCandidate) bool {
	if candidate.active != other.active {
		return candidate.active
	}
	return candidate.activity > other.activity
}

// localParent carries lineage, without flags that dispatch work to the parent.
type localParent struct {
	SessionID    string `json:"sessionId"`
	TaskID       string `json:"taskId,omitempty"`
	Title        string `json:"title,omitempty"`
	Name         string `json:"name,omitempty"`
	SideSession  bool   `json:"sideSession,omitempty"`
	SharedFolder bool   `json:"sharedFolder,omitempty"`
	UserFork     bool   `json:"userFork,omitempty"`
	BTW          bool   `json:"btw,omitempty"`
}

func (lineage sessionLineage) present() bool {
	return lineage.SpawnedFrom != nil || lineage.DisplayParentSessionID != "" || lineage.ForkedFromSessionID != "" || lineage.LineageDetached
}

func validFolder(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path
}

func (inv *inventory) layoutFields(key string, item candidate, target Source, cwd string, destinations map[string]codeDestination) map[string]any {
	row := item.record
	fields := make(map[string]any)
	origin := row.OriginCwd
	lineage := row.sessionLineage
	repair := row.ImportedFrom == sharedCodeImport
	if repair && (origin == "" || origin == row.Cwd) {
		if original, ok := inv.origins[sessionFolder{key: key, cwd: row.Cwd}]; ok {
			origin = mappedOrigin(original.record.OriginCwd, original.source, target, cwd)
		}
	}
	if !item.target {
		fields["originCwd"] = mappedOrigin(origin, item.source, target, cwd)
	} else if origin != row.OriginCwd {
		fields["originCwd"] = origin
	}
	preferred := inv.lineages[key]
	if inv.outgoing == "" && (preferred.active || (repair && !lineage.present())) {
		lineage = preferred.lineage
	} else if item.target {
		return fields
	}
	parentID := func(id string) string {
		parentKey := inv.ids[id]
		if parentKey == key {
			return ""
		}
		return destinations[parentKey].id
	}
	if lineage.SpawnedFrom != nil {
		parent := *lineage.SpawnedFrom
		if parent.SessionID = parentID(parent.SessionID); parent.SessionID != "" {
			if !item.target || row.SpawnedFrom == nil || *row.SpawnedFrom != parent {
				fields["spawnedFrom"] = parent
			}
		}
	}
	if id := parentID(lineage.DisplayParentSessionID); id != "" {
		if !item.target || row.DisplayParentSessionID != id {
			fields["displayParentSessionId"] = id
		}
	} else if item.target && preferred.active && lineage.DisplayParentSessionID == "" && row.DisplayParentSessionID != "" {
		fields["displayParentSessionId"] = nil
	}
	if id := parentID(lineage.ForkedFromSessionID); id != "" {
		if !item.target || row.ForkedFromSessionID != id {
			fields["forkedFromSessionId"] = id
		}
	}
	if lineage.LineageDetached && (!item.target || !row.LineageDetached) {
		fields["lineageDetached"] = true
	} else if item.target && preferred.active && !lineage.LineageDetached && row.LineageDetached {
		fields["lineageDetached"] = nil
	}
	if lineage.LineageDetached && (lineage.LineageDetachedBy == "user" || lineage.LineageDetachedBy == "agent") {
		if !item.target || row.LineageDetachedBy != lineage.LineageDetachedBy {
			fields["lineageDetachedBy"] = lineage.LineageDetachedBy
		}
	} else if item.target && preferred.active && row.LineageDetachedBy != "" {
		fields["lineageDetachedBy"] = nil
	}
	return fields
}

func mappedOrigin(origin string, source, target Source, cwd string) string {
	if !validFolder(origin) {
		return cwd
	}
	for _, root := range []string{liveRoot(source), source.Dir} {
		if within(root, origin) {
			rel, _ := filepath.Rel(root, origin)
			if strings.HasPrefix(rel, "scratch-workspaces"+string(filepath.Separator)) {
				return filepath.Join(liveRoot(target), rel)
			}
			return cwd
		}
	}
	return origin
}
