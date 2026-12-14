package workspaces

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSyncRejectsDirectoryInPlaceOfDeletionMarker(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	marker := filepath.Join(f.source.Dir, codeTree, accountA, orgA, "deleted_"+cliA)
	if err := os.MkdirAll(marker, 0o700); err != nil {
		t.Fatal(err)
	}
	index := writeRecord(t, f.target, codeTree, sessionA, cliA, 10, nil)
	if _, err := Sync([]Source{f.source}, f.target, f.backup); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("directory used as deletion marker: %v", err)
	}
	if _, err := os.Stat(index); err != nil {
		t.Fatalf("lost target index: %v", err)
	}
}

func TestDesktopTombstoneKeepsLaterSessionOnSameTranscript(t *testing.T) {
	t.Parallel()
	for _, stamp := range []string{"", "30"} {
		t.Run("stamp="+stamp, func(t *testing.T) {
			f := newFixture(t)
			ns := filepath.Join(f.source.Dir, codeTree, accountA, orgA)
			writeTestFile(t, filepath.Join(ns, "deleted_"+sessionA[len("local_"):]), stamp)
			old := writeRecord(t, f.target, codeTree, sessionA, cliA, 10, nil)
			report, err := Sync([]Source{f.source}, f.target, f.backup)
			if err != nil || report.Tombstoned != 1 {
				t.Fatalf("initial deletion: %+v %v", report, err)
			}
			fresh := writeRecord(t, f.target, codeTree, sessionB, cliA, 99, nil)
			report, err = Sync([]Source{f.source}, f.target, f.backup)
			if _, statErr := os.Stat(fresh); err != nil || statErr != nil || report.Tombstoned != 0 {
				t.Fatalf("new session removed: %+v %v %v", report, err, statErr)
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(old), "deleted_"+cliA)); !os.IsNotExist(err) {
				t.Fatal("a Desktop deletion created a transcript-wide marker")
			}
		})
	}
}

func TestSyncImportsReopenedTranscriptWithoutReusingDeletedID(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	writeTestFile(t, filepath.Join(f.source.Dir, codeTree, accountA, orgA, "deleted_"+cliA), "30")
	writeTestFile(t, filepath.Join(f.source.TranscriptRoot, "slug", cliA+".jsonl"), "fixture")
	old := writeRecord(t, f.target, codeTree, sessionA, cliA, 30, map[string]any{
		"isArchived": true, "archiveSetAtMs": 25,
	})
	writeRecord(t, f.source, codeTree, sessionB, cliA, 99, nil)
	sessions, err := List([]Source{f.source, f.target})
	if err != nil || len(sessions) != 1 || sessions[0].Present[1] {
		t.Errorf("deleted alias still contributes to list: %+v %v", sessions, err)
	}
	report, err := Sync([]Source{f.source}, f.target, f.backup)
	if err != nil || report.Tombstoned != 1 || report.CodeCopied != 1 {
		t.Fatalf("expected old alias removed and new session imported: %+v %v", report, err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("reused the deleted Desktop ID")
	}
	row := readRecord(t, expectedIndex(f.target, codeTree, sessionB))
	if row["isArchived"] != false || row["archiveSetAtMs"] != nil {
		t.Fatalf("inherited the old alias's archive: %v", row)
	}
}

func TestTranscriptDeletionPropagatesToOtherDesktopIDs(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	const stamp = "1796990400000"
	writeTestFile(t, filepath.Join(f.source.Dir, codeTree, accountA, orgA, "deleted_"+cliA), stamp)
	live := writeRecord(t, f.target, codeTree, sessionB, cliA, 20, nil)
	transcript := filepath.Join(f.source.TranscriptRoot, "project", cliA+".jsonl")
	writeTestFile(t, transcript, "shared history")
	sessions, err := List([]Source{f.target, f.source})
	if err != nil || len(sessions) != 0 {
		t.Fatalf("deleted transcript still listed: %+v %v", sessions, err)
	}
	report, err := Sync([]Source{f.source}, f.target, f.backup)
	if err != nil || report.Tombstoned != 1 {
		t.Fatalf("sync did not remove the alias: %+v %v", report, err)
	}
	if _, err := os.Stat(live); !os.IsNotExist(err) {
		t.Fatalf("deleted session index still present: %v", err)
	}
	marker := filepath.Join(filepath.Dir(live), "deleted_"+sessionB[len("local_"):])
	if data, err := os.ReadFile(marker); err != nil || string(data) != stamp {
		t.Fatalf("native deletion time was not propagated: %q %v", data, err)
	}
	if data, err := os.ReadFile(transcript); err != nil || string(data) != "shared history" {
		t.Fatalf("shared transcript changed: %q %v", data, err)
	}
}

func TestSyncRebuildsOversizedAliasHistory(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	source := writeRecord(t, f.source, codeTree, sessionA, cliA, 10, nil)
	target := writeRecord(t, f.target, codeTree, sessionB, cliA, 10, nil)
	writeTestFile(t, filepath.Join(f.source.TranscriptRoot, "slug", cliA+".jsonl"), "fixture")
	history := filepath.Join(filepath.Dir(target), "claude-profiles-session-aliases.json")
	writeTestFile(t, history, "{}")
	if err := os.Truncate(history, maxIndexBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err := Sync([]Source{f.source}, f.target, f.backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(filepath.Dir(source), "deleted_"+sessionA), "30")
	if report, err := Sync([]Source{f.source}, f.target, f.backup); err != nil || report.Tombstoned != 1 {
		t.Fatalf("current aliases were not rebuilt: %+v %v", report, err)
	}
}

func TestSyncUsesPreviouslyObservedDesktopAliasForDeletion(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	source := writeRecord(t, f.source, codeTree, sessionA, cliA, 20, nil)
	target := writeRecord(t, f.target, codeTree, sessionB, cliA, 20, nil)
	transcript := filepath.Join(f.source.TranscriptRoot, "slug", cliA+".jsonl")
	writeTestFile(t, transcript, "fixture")
	if _, err := Sync([]Source{f.source}, f.target, f.backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(filepath.Dir(source), "deleted_"+sessionA[len("local_"):]), "30")
	if list, err := List([]Source{f.source, f.target}); err != nil || len(list) != 0 {
		t.Fatalf("listed a deleted historical alias: %+v %v", list, err)
	}
	report, err := Sync([]Source{f.source}, f.target, f.backup)
	if err != nil || report.Tombstoned != 1 {
		t.Fatalf("source Desktop deletion did not reach the target alias: %+v %v", report, err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("deleted session still visible in target: %v", err)
	}
	if history := readRecord(t, filepath.Join(filepath.Dir(target), aliasHistoryName)); len(history) != 0 {
		t.Fatalf("obsolete alias was retained: %v", history)
	}
	if data, err := os.ReadFile(transcript); err != nil || string(data) != "fixture" {
		t.Fatalf("shared transcript changed: %q %v", data, err)
	}
	const reopened = "local_77777777-7777-4777-8777-777777777777"
	fresh := writeRecord(t, f.target, codeTree, reopened, cliA, 99, nil)
	report, err = Sync([]Source{f.source}, f.target, f.backup)
	if _, statErr := os.Stat(fresh); err != nil || statErr != nil || report.Tombstoned != 0 {
		t.Fatalf("historical alias removed a new session: %+v %v %v", report, err, statErr)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(fresh), "deleted_"+cliA)); !os.IsNotExist(err) {
		t.Fatal("historical alias created a transcript-wide marker")
	}
}
