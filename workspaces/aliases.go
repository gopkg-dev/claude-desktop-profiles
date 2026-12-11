package workspaces

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const aliasHistoryName = "claude-profiles-session-aliases.json"

// Alias history is scoped to the account and organization that owned the
// index. It retains only Desktop and CLI IDs for later deletion matching.
type aliasHistory map[string]map[string]string

func aliasScope(identity Identity) string {
	return identity.AccountID + "/" + identity.OrganizationID
}

func (history aliasHistory) remember(identity Identity, id, cliID string) {
	scope := aliasScope(identity)
	if history[scope] == nil {
		history[scope] = make(map[string]string)
	}
	history[scope][id] = cliID
}

func (inv *inventory) loadAliasHistory(target Source) (aliasHistory, error) {
	namespace, err := targetNamespace(target, codeTree)
	if err != nil {
		return nil, err
	}
	data, err := readBounded(filepath.Join(namespace, aliasHistoryName), maxIndexBytes)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var saved aliasHistory
	if len(data) != 0 && json.Unmarshal(data, &saved) != nil {
		// Rebuild a damaged index using current records. An unreadable ID
		// mapping must never supply evidence for a deletion.
		saved = nil
	}
	history := make(aliasHistory)
	for scope, aliases := range saved {
		account, organization, _ := strings.Cut(scope, "/")
		identity := Identity{AccountID: account, OrganizationID: organization}
		if !validIdentity(identity) {
			continue
		}
		for id, cliID := range aliases {
			if validSession(id) && uuidPattern.MatchString(cliID) {
				history.remember(identity, id, cliID)
			}
		}
	}
	for scope, current := range inv.seenAliases {
		if history[scope] == nil {
			history[scope] = make(map[string]string)
		}
		for id, cliID := range current {
			history[scope][id] = cliID
		}
	}
	return history, nil
}

func (history aliasHistory) save(tx *transaction, target Source) error {
	if len(history) == 0 {
		return nil
	}
	namespace, err := targetNamespace(target, codeTree)
	if err != nil {
		return err
	}
	rel, _ := filepath.Rel(target.Dir, filepath.Join(namespace, aliasHistoryName))
	return putJSON(tx, rel, history)
}

func (history aliasHistory) addTranscriptTombstones(tombs map[string]int64, live map[string]string, source Identity) {
	aliases := history[aliasScope(source)]
	byTranscript := make(map[string]int64)
	for marker, stamp := range tombs {
		kind, id, _ := strings.Cut(marker, "/")
		if cliID := aliases[id]; cliID != "" {
			if key := live[id]; key != "" && key != kind+"/"+cliID {
				// The same Desktop ID now names a different transcript.
				// Keep that target session and match only the known transcript.
				delete(tombs, marker)
			}
			mergeTombstone(byTranscript, kind+"/local_"+cliID, stamp)
		}
	}
	for marker, stamp := range byTranscript {
		mergeTombstone(tombs, marker, stamp)
	}
}
