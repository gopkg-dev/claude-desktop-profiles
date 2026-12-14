package workspaces

import (
	"bytes"
	"encoding/json"
	"maps"
	"path/filepath"
	"reflect"
	"strconv"
)

// SyncFrom limits a profile switch to the outgoing and incoming accounts.
func SyncFrom(source, target Source, backupRoot string) (Report, error) {
	if !validIdentity(source.Identity) {
		return Report{}, ErrInvalidIdentity
	}
	if source.Dir == target.Dir {
		return Report{}, ErrUnsafePath
	}
	return syncProfiles([]Source{source}, target, backupRoot, true)
}

func switchIndex(path string) (map[string]any, error) {
	data, err := readBounded(path, maxIndexBytes)
	if err != nil {
		return nil, err
	}
	var row map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if decoder.Decode(&row) != nil || row == nil {
		return nil, ErrIO
	}
	return row, nil
}

func actionTime(row map[string]any, field string) int64 {
	n, _ := row[field].(json.Number)
	stamp, err := n.Int64()
	if err != nil || stamp < 0 {
		return 0
	}
	return stamp
}

// Sharing can be paused, or a switch can skip sync while signed out.
// Activity, title edits and archive actions therefore have independent clocks.
func mergeActions(row, source, target map[string]any) {
	for _, action := range []struct{ stamp, field string }{
		{"titleSetAtMs", "title"}, {"archiveSetAtMs", "isArchived"},
	} {
		src, dst := actionTime(source, action.stamp), actionTime(target, action.stamp)
		if src == 0 && dst == 0 {
			continue
		}
		winner := target
		if src > dst {
			winner = source
		}
		row[action.stamp] = winner[action.stamp]
		if value, ok := winner[action.field]; ok {
			row[action.field] = value
		} else {
			delete(row, action.field)
		}
	}
	terminal := max(actionTime(source, "archivedInTerminalAtMs"), actionTime(target, "archivedInTerminalAtMs"))
	if terminal > actionTime(row, "archiveSetAtMs") {
		row["archivedInTerminalAtMs"] = json.Number(strconv.FormatInt(terminal, 10))
	} else {
		delete(row, "archivedInTerminalAtMs")
	}
}

// Keep the verified import as the only source of portable fields. Preserve
// target-local environment settings and never write through deletion markers.
func (inv *inventory) reconcileSwitch(tx *transaction, target Source, key string, report *Report) error {
	src, ok := inv.moving[key]
	if !ok || inv.tombs[src.kind+"/"+src.record.SessionID] {
		return nil
	}
	dst, exists := inv.targets[key]
	id := src.record.SessionID
	if exists {
		id = dst.record.SessionID
	}
	if inv.tombs[src.kind+"/"+id] {
		return nil
	}
	rel := filepath.Join(src.kind, target.Identity.AccountID, target.Identity.OrganizationID, id+".json")
	n, staged := tx.planned[rel]
	if (!exists && !staged) || (staged && tx.changes[n].remove) {
		return nil
	}
	source, err := switchIndex(src.indexPath)
	if err != nil {
		return err
	}
	var original map[string]any
	if exists {
		original, err = switchIndex(dst.indexPath)
		if err != nil {
			return err
		}
	}
	row := maps.Clone(original)
	if staged {
		update, err := switchIndex(tx.changes[n].staged)
		if err != nil {
			return err
		}
		if !exists {
			row = update
		} else {
			if dst.record.ImportedFrom == "" {
				delete(update, "importedFrom")
				delete(update, "resumeConfirmed")
			}
			maps.Copy(row, update)
		}
	}
	mergeActions(row, source, original)
	if !staged && reflect.DeepEqual(row, original) {
		return nil
	}
	if err := putJSON(tx, rel, row); err != nil {
		return err
	}
	if !staged {
		report.CodeUpdated++
	}
	return nil
}
