package workspaces

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
)

// Restore only markers that conflict with a verified import from the outgoing
// profile. Markers for target-only sessions stay put.
func restoreTargetSessions(tx *transaction, inv *inventory, target Source, destinations map[string]codeDestination, history aliasHistory) error {
	aliases := history[aliasScope(target.Identity)]
	for marker := range inv.targetTombs {
		kind, id, _ := strings.Cut(marker, "/")
		raw := strings.TrimPrefix(id, "local_")
		asTranscript := kind + "/" + raw
		asSession := inv.ids[id]
		if cliID := aliases[id]; cliID != "" {
			asSession = kind + "/" + cliID
		}
		_, transcriptExists := inv.best[asTranscript]
		if asSession != "" && transcriptExists && asTranscript != asSession {
			continue
		}
		if asSession == "" {
			asSession = asTranscript
		}
		if destinations[asSession].importCwd == "" {
			continue
		}
		namespace, err := targetNamespace(target, kind)
		if err != nil {
			return err
		}
		for _, suffix := range []string{raw, id} {
			rel, _ := filepath.Rel(target.Dir, filepath.Join(namespace, "deleted_"+suffix))
			if err := tx.remove(rel); err != nil {
				return err
			}
		}
	}
	return nil
}

func replacePortableFields(tx *transaction, rel string, existing candidate, source map[string]any) (bool, error) {
	data, err := readBounded(existing.indexPath, maxIndexBytes)
	if err != nil {
		return false, err
	}
	var row map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if decoder.Decode(&row) != nil || row == nil {
		return false, ErrIO
	}
	before, err := json.Marshal(row)
	if err != nil {
		return false, ErrIO
	}
	// Optional display fields follow the outgoing record even when absent.
	for _, key := range []string{
		"titleSetAtMs", "lastFocusedAt", "model", "effort", "archiveSetAtMs", "archivedInTerminalAtMs",
		"spawnedFrom", "displayParentSessionId", "forkedFromSessionId", "lineageDetached", "lineageDetachedBy",
	} {
		if _, present := source[key]; !present {
			delete(row, key)
		}
	}
	if _, changesMode := source["permissionMode"]; changesMode {
		delete(row, "autoChosenInApp")
		delete(row, "bypassChosenInApp")
	}
	for key, value := range source {
		if key == "importedFrom" || (key == "resumeConfirmed" && existing.record.ImportedFrom == "") {
			continue
		}
		if parent, ok := value.(localParent); key == "spawnedFrom" && ok && existing.record.SpawnedFrom != nil && *existing.record.SpawnedFrom == parent {
			continue
		}
		row[key] = value
	}
	after, err := json.Marshal(row)
	if err != nil {
		return false, ErrIO
	}
	if bytes.Equal(before, after) {
		return false, nil
	}
	if err := putJSON(tx, rel, row); err != nil {
		return false, err
	}
	return true, nil
}
