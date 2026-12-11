package workspaces

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

const codeTree = "claude-code-sessions"

type archiveState struct {
	IsArchived     bool  `json:"isArchived,omitempty"`
	ArchiveSetAtMs int64 `json:"archiveSetAtMs,omitempty"`
}

func (state archiveState) apply(row map[string]any) {
	row["isArchived"] = state.IsArchived
	if state.ArchiveSetAtMs > 0 {
		row["archiveSetAtMs"] = state.ArchiveSetAtMs
	}
}

type record struct {
	SessionID      string `json:"sessionId"`
	CLISessionID   string `json:"cliSessionId"`
	Title          string `json:"title,omitempty"`
	TitleSetAtMs   int64  `json:"titleSetAtMs,omitempty"`
	CreatedAt      int64  `json:"createdAt"`
	LastActivityAt int64  `json:"lastActivityAt"`
	LastFocusedAt  int64  `json:"lastFocusedAt,omitempty"`
	Model          string `json:"model,omitempty"`
	Effort         string `json:"effort,omitempty"`
	Cwd            string `json:"cwd,omitempty"`
	OriginCwd      string `json:"originCwd,omitempty"`
	sessionLineage
	archiveState
	ArchivedInTerminalAtMs int64 `json:"archivedInTerminalAtMs,omitempty"`
	// importedFrom and resumeConfirmed say whether Desktop asks before resuming the session.
	ImportedFrom    string `json:"importedFrom,omitempty"`
	ResumeConfirmed bool   `json:"resumeConfirmed,omitempty"`
	// The session's permission mode, and whether auto or bypass was chosen in the app, as Desktop requires.
	PermissionMode    string          `json:"permissionMode,omitempty"`
	AutoChosenInApp   json.RawMessage `json:"autoChosenInApp,omitempty"`
	BypassChosenInApp *bool           `json:"bypassChosenInApp,omitempty"`
}

type candidate struct {
	source    Source
	kind      string
	namespace string
	indexPath string
	record    record
	target    bool
}

type inventory struct {
	outgoing    string
	best        map[string]candidate
	targets     map[string]candidate
	tombs       map[string]int64
	targetTombs map[string]int64
	ids         map[string]string
	seenAliases aliasHistory
	// trusted marks sessions the user created or already agreed to resume under one of their accounts.
	trusted map[string]bool
	// modes is the most recently active record of each session that carries a permission mode.
	modes map[string]record
	// archives tracks explicit Desktop archive and restore actions independently of activity.
	archives map[string]archiveState
	origins  map[sessionFolder]candidate
	lineages map[string]lineageCandidate
	count    int
}

func newInventory() *inventory {
	return &inventory{
		best: make(map[string]candidate), targets: make(map[string]candidate),
		tombs: make(map[string]int64), ids: make(map[string]string), targetTombs: make(map[string]int64),
		seenAliases: make(aliasHistory),
		trusted:     make(map[string]bool), modes: make(map[string]record), archives: make(map[string]archiveState),
		origins: make(map[sessionFolder]candidate), lineages: make(map[string]lineageCandidate),
	}
}

func validIdentity(identity Identity) bool {
	return uuidPattern.MatchString(identity.AccountID) && uuidPattern.MatchString(identity.OrganizationID)
}

func validSession(id string) bool {
	return strings.HasPrefix(id, "local_") && uuidPattern.MatchString(strings.TrimPrefix(id, "local_"))
}

func namespaces(source Source, kind string) []string {
	return []string{filepath.Join(source.Dir, kind, source.Identity.AccountID, source.Identity.OrganizationID)}
}

func targetNamespace(target Source, kind string) (string, error) {
	paths := namespaces(target, kind)
	for _, path := range paths {
		if err := checkPath(path); err != nil {
			return "", err
		}
		info, err := os.Lstat(path)
		if err == nil {
			if !info.IsDir() {
				return "", ErrUnsafePath
			}
			return path, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", ErrIO
		}
	}
	return paths[len(paths)-1], nil
}

func (inv *inventory) scan(source Source, isTarget bool, report *Report) error {
	for _, kind := range []string{codeTree} {
		for _, namespace := range namespaces(source, kind) {
			if err := inv.scanNamespace(source, kind, namespace, isTarget, report); err != nil {
				return err
			}
		}
	}
	return nil
}

func (inv *inventory) scanNamespace(
	source Source,
	kind, namespace string,
	isTarget bool,
	report *Report,
) error {
	if err := checkPath(namespace); err != nil {
		return err
	}
	entries, err := os.ReadDir(namespace)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return ErrIO
	}
	if len(entries) > maxFiles {
		return ErrLimit
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, "deleted_") {
			id := strings.TrimPrefix(strings.TrimPrefix(name, "deleted_"), "local_")
			if uuidPattern.MatchString(id) {
				if !entry.Type().IsRegular() {
					return ErrUnsafePath
				}
				data, err := readBounded(filepath.Join(namespace, name), 64)
				if err != nil && !errors.Is(err, ErrLimit) {
					return err
				}
				stamp, parseErr := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
				if parseErr != nil {
					stamp = 0
				}
				tombs := inv.tombs
				if inv.outgoing != "" && isTarget {
					tombs = inv.targetTombs
				}
				mergeTombstone(tombs, kind+"/local_"+id, stamp)
			}
			continue
		}
		if !strings.HasSuffix(name, ".json") || !validSession(strings.TrimSuffix(name, ".json")) {
			continue
		}
		inv.count++
		if inv.count > maxIndices {
			return ErrLimit
		}
		path := filepath.Join(namespace, name)
		data, err := readBounded(path, maxIndexBytes)
		if err != nil {
			return err
		}
		var row record
		if json.Unmarshal(data, &row) != nil || row.SessionID != strings.TrimSuffix(name, ".json") ||
			!uuidPattern.MatchString(row.CLISessionID) || row.CreatedAt < 0 || row.LastActivityAt < 0 {
			report.skip("invalid_session_metadata")
			continue
		}
		key := kind + "/" + row.CLISessionID
		idKey := row.SessionID
		if previous, exists := inv.ids[idKey]; exists && previous != key {
			report.skip("conflicting_session_identity")
			continue
		}
		inv.ids[idKey] = key
		if inv.outgoing != "" {
			inv.seenAliases.remember(source.Identity, idKey, row.CLISessionID)
		}
		item := candidate{
			source: source, kind: kind, namespace: namespace, indexPath: path, record: row, target: isTarget,
		}
		if isTarget {
			if existing, ok := inv.targets[key]; !ok || row.LastActivityAt > existing.record.LastActivityAt {
				inv.targets[key] = item
			}
		}
		if existing, ok := inv.best[key]; !ok || row.LastActivityAt > existing.record.LastActivityAt ||
			(source.Dir == inv.outgoing && existing.target) {
			inv.best[key] = item
		}
		if row.ArchiveSetAtMs > inv.archives[key].ArchiveSetAtMs {
			inv.archives[key] = row.archiveState
		}
		if validFolder(row.OriginCwd) && row.OriginCwd != row.Cwd {
			folder := sessionFolder{key: key, cwd: row.Cwd}
			if existing, ok := inv.origins[folder]; !ok || row.LastActivityAt > existing.record.LastActivityAt {
				inv.origins[folder] = item
			}
		}
		if row.sessionLineage.present() {
			link := lineageCandidate{lineage: row.sessionLineage, activity: row.LastActivityAt, active: source.Dir == source.LiveDir}
			if existing, ok := inv.lineages[key]; !ok || link.newerThan(existing) {
				inv.lineages[key] = link
			}
		}
		if row.ImportedFrom == "" || row.ResumeConfirmed {
			inv.trusted[key] = true
		}
		if len(permissionFields(row)) > 0 {
			if existing, ok := inv.modes[key]; !ok || row.LastActivityAt > existing.LastActivityAt {
				inv.modes[key] = row
			}
		}
	}
	return nil
}

func findTranscript(root, id string) (string, error) {
	if root == "" {
		return "", os.ErrNotExist
	}
	if err := checkPath(root); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", os.ErrNotExist
		}
		return "", ErrIO
	}
	if len(entries) > maxFiles {
		return "", ErrLimit
	}
	var found []string
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
			continue
		}
		path := filepath.Join(root, entry.Name(), id+".jsonl")
		if err := checkPath(path); err != nil {
			return "", err
		}
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() {
			if info.Size() > maxFileBytes {
				return "", ErrLimit
			}
			found = append(found, path)
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", ErrIO
		}
	}
	if len(found) == 0 {
		return "", os.ErrNotExist
	}
	// Multiple slugs can retain a transcript after a project rename; newest wins.
	sort.SliceStable(found, func(left, right int) bool {
		a, errA := os.Stat(found[left])
		b, errB := os.Stat(found[right])
		return errA == nil && errB == nil && a.ModTime().After(b.ModTime())
	})
	return found[0], nil
}
