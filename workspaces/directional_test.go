package workspaces

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSyncFromUsesSourceStateAndPreservesTargetOnlyRecords(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	const targetOnlyID = "local_77777777-7777-4777-8777-777777777777"
	source := writeRecord(t, f.source, codeTree, sessionA, cliA, 20, map[string]any{
		"title": "Source title", "isArchived": false, "originCwd": f.project,
	})
	target := writeRecord(t, f.target, codeTree, sessionB, cliA, 40, map[string]any{
		"title": "Target title", "isArchived": true, "archiveSetAtMs": 50,
		"originCwd": f.root, "envScopeId": "target-environment", "displayParentSessionId": targetOnlyID,
	})
	targetOnly := writeRecord(t, f.target, codeTree, targetOnlyID, cliB, 50, nil)
	targetOnlyBefore, _ := os.ReadFile(targetOnly)
	sourceBefore, _ := os.ReadFile(source)
	writeTestFile(t, filepath.Join(f.source.TranscriptRoot, "slug", cliA+".jsonl"), "fixture")
	report, err := SyncFrom(f.source, f.target, f.backup)
	row := readRecord(t, target)
	if err != nil || report.CodeUpdated != 1 || row["title"] != "Source title" || row["sessionId"] != sessionB ||
		row["isArchived"] != false || row["archiveSetAtMs"] != nil || row["displayParentSessionId"] != nil ||
		row["originCwd"] != f.project || row["envScopeId"] != "target-environment" || row["lastActivityAt"] != float64(20) {
		t.Fatalf("target did not match source portable state: %+v %v %v", report, err, row)
	}
	if data, err := os.ReadFile(targetOnly); err != nil || string(data) != string(targetOnlyBefore) {
		t.Fatalf("target-only record changed: %v", err)
	}
	if data, err := os.ReadFile(source); err != nil || string(data) != string(sourceBefore) {
		t.Fatalf("source record changed: %v", err)
	}
	report, err = SyncFrom(f.source, f.target, f.backup)
	if err != nil || report.CodeUpdated != 0 || report.CodeCopied != 0 {
		t.Fatalf("directional sync was not idempotent: %+v %v", report, err)
	}
}

func TestSyncFromRestoresVerifiedSourceSessionDespiteTargetMarker(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	writeRecord(t, f.source, codeTree, sessionA, cliA, 20, nil)
	writeTestFile(t, filepath.Join(f.source.TranscriptRoot, "slug", cliA+".jsonl"), "fixture")
	dir := filepath.Join(f.target.Dir, codeTree, accountB, orgB)
	marker := filepath.Join(dir, "deleted_local_"+cliA)
	other := filepath.Join(dir, "deleted_"+cliB)
	writeTestFile(t, marker, "30")
	writeTestFile(t, other, "40")
	report, err := SyncFrom(f.source, f.target, f.backup)
	if err != nil || report.CodeCopied != 1 || report.Tombstoned != 0 {
		t.Fatalf("source session could not be restored: %+v %v", report, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("target marker still hides the source session: %v", err)
	}
	if data, err := os.ReadFile(other); err != nil || string(data) != "40" {
		t.Fatalf("unrelated target marker changed: %q %v", data, err)
	}
	backups, _ := filepath.Glob(filepath.Join(f.backup, "workspace-sync-*", codeTree, accountB, orgB, filepath.Base(marker)))
	if len(backups) != 1 {
		t.Fatal("removed target marker was not backed up")
	}
}

func TestSyncFromUsesPreviouslyObservedDesktopAliasForDeletion(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	source := writeRecord(t, f.source, codeTree, sessionA, cliA, 20, nil)
	target := writeRecord(t, f.target, codeTree, sessionB, cliA, 20, nil)
	transcript := filepath.Join(f.source.TranscriptRoot, "slug", cliA+".jsonl")
	writeTestFile(t, transcript, "fixture")
	if _, err := SyncFrom(f.source, f.target, f.backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(filepath.Dir(source), "deleted_"+sessionA[len("local_"):]), "30")
	report, err := SyncFrom(f.source, f.target, f.backup)
	if err != nil || report.Tombstoned != 1 {
		t.Fatalf("source Desktop deletion did not reach the target alias: %+v %v", report, err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("deleted session still visible in target: %v", err)
	}
	if data, err := os.ReadFile(transcript); err != nil || string(data) != "fixture" {
		t.Fatalf("shared transcript changed: %q %v", data, err)
	}
}
