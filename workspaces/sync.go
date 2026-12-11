package workspaces

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Sync unions offline local histories into target. The caller must stop Desktop and
// hold its profile mutation lock. Only files beneath target.Dir are changed; existing
// files are moved to backupRoot before replacement. TranscriptRoot is a projects
// directory, not a home directory. Sources should exclude target.
func Sync(sources []Source, target Source, backupRoot string) (Report, error) {
	return sync(sources, target, backupRoot, "")
}

// SyncFrom applies the outgoing profile's portable session state to the target
// before a switch. Sessions unique to the target keep their state.
func SyncFrom(source, target Source, backupRoot string) (Report, error) {
	if !validIdentity(source.Identity) {
		return Report{}, ErrInvalidIdentity
	}
	if source.Dir == target.Dir {
		return Report{}, ErrUnsafePath
	}
	return sync([]Source{source}, target, backupRoot, source.Dir)
}

func sync(sources []Source, target Source, backupRoot, outgoing string) (Report, error) {
	report, err := syncOffline(sources, target, backupRoot, outgoing)
	if err != nil {
		report.CodeCopied, report.CodeUpdated = 0, 0
		report.Tombstoned = 0
	}
	return report, err
}

func syncOffline(sources []Source, target Source, backupRoot, outgoing string) (Report, error) {
	report := Report{Reasons: make(map[string]int)}
	if !validIdentity(target.Identity) {
		return report, ErrInvalidIdentity
	}
	if err := checkPath(target.Dir); err != nil {
		return report, err
	}
	inv := newInventory()
	inv.outgoing = outgoing
	if err := inv.scan(target, true, &report); err != nil {
		return report, err
	}
	seen := map[string]bool{target.Dir: true}
	for _, source := range sources {
		if seen[source.Dir] {
			continue
		}
		seen[source.Dir] = true
		if !validIdentity(source.Identity) {
			report.skip("source_identity_missing")
			continue
		}
		if err := checkPath(source.Dir); err != nil {
			return report, err
		}
		if err := inv.scan(source, false, &report); err != nil {
			return report, err
		}
	}
	var history aliasHistory
	if outgoing != "" {
		var err error
		history, err = inv.loadAliasHistory(target)
		if err != nil {
			return report, err
		}
		history.addTranscriptTombstones(inv.tombs, inv.ids, sources[0].Identity)
	}
	expandTombstones(inv.tombs, inv.ids)
	tx, err := newTransaction(target.Dir, backupRoot)
	if err != nil {
		return report, err
	}
	defer tx.close()
	if err := applyTombstones(tx, inv, target, &report); err != nil {
		return report, err
	}
	if err := mergePermissionPrefs(tx, sources, target); err != nil {
		return report, err
	}
	keys := make([]string, 0, len(inv.best))
	for key := range inv.best {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	destinations, err := planCodeImports(tx, inv, keys, target, &report)
	if err != nil {
		return report, err
	}
	if outgoing != "" {
		for key, destination := range destinations {
			if destination.importCwd != "" {
				history.remember(target.Identity, destination.id, inv.best[key].record.CLISessionID)
			}
		}
		if err := restoreTargetSessions(tx, inv, target, destinations, history); err != nil {
			return report, err
		}
		if err := history.save(tx, target); err != nil {
			return report, err
		}
	}
	for _, key := range keys {
		item := inv.best[key]
		destination, present := destinations[key]
		if !present {
			continue
		}
		archive, hasArchive := inv.archives[key]
		if item.target {
			if outgoing != "" {
				continue
			}
			layout := inv.layoutFields(key, item, target, item.record.Cwd, destinations)
			if err := repairTarget(tx, item, target, inv.trusted[key], inv.modes[key], archive, layout, &report); err != nil {
				return report, err
			}
			continue
		}
		if destination.importCwd == "" {
			continue
		}
		if hasArchive && outgoing == "" {
			item.record.archiveState = archive
		}
		layout := inv.layoutFields(key, item, target, destination.importCwd, destinations)
		existing := inv.targets[key]
		err = importCode(tx, item, target, destination, existing, inv.trusted[key], inv.modes[key], layout, outgoing != "", &report)
		if err != nil {
			return report, err
		}
	}
	if err := tx.commit(); err != nil {
		return report, err
	}
	return report, nil
}

type codeDestination struct {
	id        string
	importCwd string
}

// Resolve destinations before writing children, so a parent can be mapped to
// an existing target record or a verified import regardless of sort order.
func planCodeImports(tx *transaction, inv *inventory, keys []string, target Source, report *Report) (map[string]codeDestination, error) {
	destinations := make(map[string]codeDestination)
	for _, key := range keys {
		item := inv.best[key]
		if _, deleted := inv.tombs[item.kind+"/"+item.record.SessionID]; deleted {
			continue
		}
		if existing, hasTarget := inv.targets[key]; hasTarget {
			destinations[key] = codeDestination{id: existing.record.SessionID}
		}
		if item.target {
			continue
		}
		// The accounts share CLI transcripts. Only index records with a usable
		// local transcript and working directory can be newly imported.
		if _, err := findTranscript(target.TranscriptRoot, item.record.CLISessionID); errors.Is(err, os.ErrNotExist) {
			report.skip("code_transcript_missing")
			continue
		} else if err != nil {
			return nil, err
		}
		cwd, supported, err := codeWorkspace(tx, item, target, report)
		if err != nil {
			return nil, err
		}
		if supported {
			destination := destinations[key]
			if destination.id == "" {
				destination.id = item.record.SessionID
			}
			destination.importCwd = cwd
			destinations[key] = destination
		}
	}
	return destinations, nil
}

func applyTombstones(tx *transaction, inv *inventory, target Source, report *Report) error {
	keys := make([]string, 0, len(inv.tombs))
	for key := range inv.tombs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		parts := strings.SplitN(key, "/", 2)
		kind, id := parts[0], parts[1]
		namespace, err := targetNamespace(target, kind)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(target.Dir, namespace)
		marker := filepath.Join(rel, "deleted_"+strings.TrimPrefix(id, "local_"))
		var data []byte
		if stamp := inv.tombs[key]; stamp > 0 {
			data = strconv.AppendInt(nil, stamp, 10)
		}
		if err := tx.put(marker, data); err != nil {
			return err
		}
		for _, path := range namespaces(target, kind) {
			index := filepath.Join(path, id+".json")
			if _, err := os.Lstat(index); errors.Is(err, os.ErrNotExist) {
				continue
			} else if err != nil {
				return ErrIO
			}
			relative, _ := filepath.Rel(target.Dir, index)
			if err := tx.remove(relative); err != nil {
				return err
			}
			report.Tombstoned++
		}
	}
	return nil
}

func importCode(
	tx *transaction,
	item candidate,
	target Source,
	destination codeDestination,
	existing candidate,
	trusted bool,
	mode record,
	layout map[string]any,
	directional bool,
	report *Report,
) error {
	namespace, err := targetNamespace(target, codeTree)
	if err != nil {
		return err
	}
	row := map[string]any{
		"sessionId": destination.id, "cliSessionId": item.record.CLISessionID,
		"cwd": destination.importCwd, "title": item.record.Title,
		"createdAt": item.record.CreatedAt, "lastActivityAt": item.record.LastActivityAt,
		"importedFrom": sharedCodeImport,
	}
	for key, value := range layout {
		row[key] = value
	}
	item.record.archiveState.apply(row)
	if directional && item.record.TitleSetAtMs > 0 {
		row["titleSetAtMs"] = item.record.TitleSetAtMs
	}
	if directional && item.record.ArchivedInTerminalAtMs > 0 {
		row["archivedInTerminalAtMs"] = item.record.ArchivedInTerminalAtMs
	}
	if item.record.LastFocusedAt > 0 {
		row["lastFocusedAt"] = item.record.LastFocusedAt
	}
	if item.record.Model != "" {
		row["model"] = item.record.Model
	}
	if item.record.Effort != "" {
		row["effort"] = item.record.Effort
	}
	// The session keeps the mode it was last used in, and does not ask again before resuming
	// when the user created it, or already agreed to resume it, under one of their accounts.
	fields := permissionFields(item.record)
	if item.record.PermissionMode == "" {
		fields = permissionFields(mode)
	}
	for key, value := range fields {
		row[key] = value
	}
	if trusted {
		row["resumeConfirmed"] = true
	}
	rel, _ := filepath.Rel(target.Dir, filepath.Join(namespace, destination.id+".json"))
	if directional && existing.target {
		changed, err := replacePortableFields(tx, rel, existing, row)
		if err != nil || !changed {
			return err
		}
	} else {
		if err := putJSON(tx, rel, row); err != nil {
			return err
		}
	}
	if existing.target {
		report.CodeUpdated++
	} else {
		report.CodeCopied++
	}
	return nil
}

func liveRoot(source Source) string {
	if source.LiveDir != "" {
		return source.LiveDir
	}
	return source.Dir
}

func codeWorkspace(tx *transaction, item candidate, target Source, report *Report) (string, bool, error) {
	cwd := item.record.Cwd
	if cwd == "" {
		cwd = item.record.OriginCwd
	}
	if !filepath.IsAbs(cwd) || filepath.Clean(cwd) != cwd {
		report.skip("code_workspace_invalid")
		return "", false, nil
	}
	for _, root := range []string{liveRoot(item.source), item.source.Dir} {
		if !within(root, cwd) {
			continue
		}
		rel, _ := filepath.Rel(root, cwd)
		if !strings.HasPrefix(rel, "scratch-workspaces"+string(filepath.Separator)) {
			report.skip("unsupported_managed_code_workspace")
			return "", false, nil
		}
		src := filepath.Join(item.source.Dir, rel)
		if _, err := os.Stat(src); errors.Is(err, os.ErrNotExist) {
			report.skip("code_scratch_workspace_missing")
			return "", false, nil
		} else if err != nil {
			return "", false, ErrIO
		}
		if err := tx.copyWorkTree(src, rel, report); err != nil {
			return "", false, err
		}
		return filepath.Join(liveRoot(target), rel), true, nil
	}
	if _, err := os.Stat(cwd); errors.Is(err, os.ErrNotExist) {
		report.Reasons["code_workspace_no_longer_exists"]++
	} else if err != nil {
		report.Reasons["code_workspace_not_accessible"]++
	}
	return cwd, true, nil
}

func putJSON(tx *transaction, rel string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return ErrIO
	}
	if int64(len(data))+1 > maxIndexBytes {
		return ErrLimit
	}
	return tx.put(rel, append(data, '\n'))
}
