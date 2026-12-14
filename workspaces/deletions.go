package workspaces

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const aliasHistoryName = "claude-profiles-session-aliases.json"

type aliasHistory map[Identity]map[string]string

type deletionMarker struct {
	owner    Identity
	kind, id string
	stamp    int64
}

type deletionIndex struct {
	records []candidate
	markers []deletionMarker
	stamps  map[string]int64
}

func readDeletion(path string, entry os.DirEntry) (int64, error) {
	if !entry.Type().IsRegular() {
		return 0, ErrUnsafePath
	}
	data, err := readBounded(filepath.Join(path, entry.Name()), 64)
	if err != nil && !errors.Is(err, ErrLimit) {
		return 0, err
	}
	stamp, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil || stamp < 0 {
		return 0, nil
	}
	return stamp, nil
}

// A marker with no usable timestamp only applies to its exact Desktop ID.
// A newer Desktop session can reuse a deleted session's transcript.
func (index *deletionIndex) resolve(history aliasHistory) {
	index.stamps = make(map[string]int64)
	if len(index.markers) == 0 {
		return
	}
	live := make(map[string]string)
	activity := make(map[string]int64)
	for _, item := range index.records {
		row := item.record
		live[row.SessionID] = row.CLISessionID
		activity[row.SessionID] = max(activity[row.SessionID], row.LastActivityAt)
	}
	byTranscript := make(map[string]int64)
	for _, marker := range index.markers {
		id := marker.id
		cli := history[marker.owner][id]
		if cli == "" || live[id] == "" || live[id] == cli {
			key := marker.kind + "/" + id
			index.stamps[key] = max(index.stamps[key], marker.stamp)
		}
		if cli == "" {
			cli = live[id]
		}
		if cli == "" {
			cli = strings.TrimPrefix(id, "local_")
		}
		byTranscript[cli] = max(byTranscript[cli], marker.stamp)
	}
	for id, cli := range live {
		if stamp := byTranscript[cli]; stamp > 0 && activity[id] <= stamp {
			key := codeTree + "/" + id
			index.stamps[key] = max(index.stamps[key], stamp)
		}
	}
}

func readAliases(target Source) (aliasHistory, error) {
	dir, err := targetNamespace(target, codeTree)
	if err != nil {
		return nil, err
	}
	data, err := readBounded(filepath.Join(dir, aliasHistoryName), maxIndexBytes)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrLimit) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var saved map[string]map[string]string
	if json.Unmarshal(data, &saved) != nil {
		return nil, nil
	}
	history := make(aliasHistory)
	for scope, ids := range saved {
		account, org, _ := strings.Cut(scope, "/")
		owner := Identity{AccountID: account, OrganizationID: org}
		if !validIdentity(owner) {
			continue
		}
		for id, cli := range ids {
			if !validSession(id) || !uuidPattern.MatchString(cli) {
				delete(ids, id)
			}
		}
		history[owner] = ids
	}
	return history, nil
}

// Replace the snapshot rather than appending to a log. Historical IDs can
// explain a marker on the next sync but cannot keep accumulating forever.
func (index *deletionIndex) saveAliases(tx *transaction, target Source) error {
	dir, err := targetNamespace(target, codeTree)
	if err != nil {
		return err
	}
	rel, _ := filepath.Rel(target.Dir, filepath.Join(dir, aliasHistoryName))
	current := make(map[string]map[string]string)
	for _, item := range index.records {
		id := item.record.SessionID
		if _, deleted := index.stamps[item.kind+"/"+id]; deleted {
			continue
		}
		owner := item.source.Identity
		scope := owner.AccountID + "/" + owner.OrganizationID
		if current[scope] == nil {
			current[scope] = make(map[string]string)
		}
		current[scope][id] = item.record.CLISessionID
	}
	if len(current) == 0 {
		if _, err := os.Lstat(filepath.Join(dir, aliasHistoryName)); os.IsNotExist(err) {
			return nil
		}
	}
	return putJSON(tx, rel, current)
}
