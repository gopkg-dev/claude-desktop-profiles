package workspaces

import (
	"bytes"
	"encoding/json"
	"path/filepath"
)

type sessionLineage struct {
	SpawnedFrom            *localParent `json:"spawnedFrom,omitempty"`
	DisplayParentSessionID string       `json:"displayParentSessionId,omitempty"`
	ForkedFromSessionID    string       `json:"forkedFromSessionId,omitempty"`
	LineageDetached        bool         `json:"lineageDetached,omitempty"`
	LineageDetachedBy      string       `json:"lineageDetachedBy,omitempty"`
}

type lineageCopies struct {
	active *record
	linked *record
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

func (inv *inventory) observeLineage(key string, item candidate) {
	copies := inv.links[key]
	row := &item.record
	if item.source.Dir == item.source.LiveDir && (copies.active == nil || row.LastActivityAt > copies.active.LastActivityAt) {
		copies.active = row
	}
	if row.sessionLineage.present() && (copies.linked == nil || row.LastActivityAt > copies.linked.LastActivityAt) {
		copies.linked = row
	}
	inv.links[key] = copies
}

func (copies lineageCopies) choose(best record) sessionLineage {
	if copies.active != nil {
		best = *copies.active
	}
	// Old imports omitted every relationship, including display-only links.
	// Without a detach flag, prefer the last available lineage in this case.
	if best.ImportedFrom == "local-1p-code" && !best.sessionLineage.present() && copies.linked != nil {
		return copies.linked.sessionLineage
	}
	return best.sessionLineage
}

// Resolve links only after imports have succeeded. A child may sort before
// its parent, or its parent may have been skipped or marked for deletion.
func (inv *inventory) linkSessions(tx *transaction, target Source, keys []string, report *Report) error {
	if len(keys) == 0 {
		return nil
	}
	dir, err := targetNamespace(target, codeTree)
	if err != nil {
		return err
	}
	base, _ := filepath.Rel(target.Dir, dir)
	ids := make(map[string]string)
	for _, key := range keys {
		item := inv.best[key]
		existing, found := inv.targets[key]
		id := item.record.SessionID
		if found {
			id = existing.record.SessionID
		}
		n, staged := tx.planned[filepath.Join(base, id+".json")]
		if (staged && !tx.changes[n].remove) || (!staged && found) {
			ids[key] = id
		}
	}
	for _, key := range keys {
		id := ids[key]
		copies := inv.links[key]
		if id == "" || copies.linked == nil {
			continue
		}
		rel := filepath.Join(base, id+".json")
		path := filepath.Join(target.Dir, rel)
		n, staged := tx.planned[rel]
		if staged {
			path = tx.changes[n].staged
		}
		data, err := readBounded(path, maxIndexBytes)
		if err != nil {
			return err
		}
		var row map[string]any
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		if decoder.Decode(&row) != nil || row == nil {
			return ErrIO
		}
		before, err := json.Marshal(row)
		if err != nil {
			return ErrIO
		}
		parentID := func(ref string) string {
			parent := inv.ids[ref]
			if parent == key || inv.tombs[codeTree+"/"+ref] {
				return ""
			}
			return ids[parent]
		}
		link := copies.choose(inv.best[key].record)
		if link.SpawnedFrom != nil {
			parent := *link.SpawnedFrom
			if parent.SessionID = parentID(parent.SessionID); parent.SessionID != "" {
				old := inv.targets[key].record.SpawnedFrom
				if old == nil || *old != parent || row["spawnedFrom"] == nil {
					row["spawnedFrom"] = parent
				}
			}
		}
		if parent := parentID(link.ForkedFromSessionID); parent != "" {
			row["forkedFromSessionId"] = parent
		}
		if parent := parentID(link.DisplayParentSessionID); parent != "" {
			row["displayParentSessionId"] = parent
		} else if copies.active != nil && link.DisplayParentSessionID == "" {
			delete(row, "displayParentSessionId")
		}
		if link.LineageDetached {
			row["lineageDetached"] = true
			if link.LineageDetachedBy == "user" || link.LineageDetachedBy == "agent" {
				row["lineageDetachedBy"] = link.LineageDetachedBy
			}
		} else if copies.active != nil && link.present() {
			delete(row, "lineageDetached")
			delete(row, "lineageDetachedBy")
		}
		after, err := json.Marshal(row)
		if err != nil {
			return ErrIO
		}
		if !bytes.Equal(before, after) {
			if err := putJSON(tx, rel, row); err != nil {
				return err
			}
			if !staged {
				report.CodeUpdated++
			}
		}
	}
	return nil
}
