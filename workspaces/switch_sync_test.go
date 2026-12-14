package workspaces

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSyncFromReconcilesIndependentChangesAfterSkippedSwitch(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	writeTestFile(t, filepath.Join(f.source.TranscriptRoot, "slug", cliA+".jsonl"), "fixture")
	source := map[string]any{"title": "old", "titleSetAtMs": 10, "isArchived": false, "archiveSetAtMs": 10}
	writeRecord(t, f.source, codeTree, sessionA, cliA, 10, source)
	index := writeRecord(t, f.target, codeTree, sessionB, cliA, 40, map[string]any{
		"title": "target", "titleSetAtMs": 50, "isArchived": true, "archiveSetAtMs": 60, "envScopeId": "local",
	})
	syncOnce := func() map[string]any {
		t.Helper()
		if _, err := SyncFrom(f.source, f.target, f.backup); err != nil {
			t.Fatal(err)
		}
		return readRecord(t, index)
	}
	row := syncOnce()
	if row["title"] != "target" || row["lastActivityAt"] != float64(40) || row["isArchived"] != true {
		t.Fatalf("stale source won: %v", row)
	}
	writeRecord(t, f.source, codeTree, sessionA, cliA, 70, source)
	row = syncOnce()
	if row["title"] != "target" || row["titleSetAtMs"] != float64(50) || row["lastActivityAt"] != float64(70) ||
		row["isArchived"] != true || row["archiveSetAtMs"] != float64(60) || row["envScopeId"] != "local" {
		t.Fatalf("activity clobbered later actions or local settings: %v", row)
	}
	source["title"], source["titleSetAtMs"], source["archiveSetAtMs"] = "new", 80, 90
	writeRecord(t, f.source, codeTree, sessionA, cliA, 70, source)
	row = syncOnce()
	if row["title"] != "new" || row["titleSetAtMs"] != float64(80) || row["lastActivityAt"] != float64(70) ||
		row["isArchived"] != false || row["archiveSetAtMs"] != float64(90) {
		t.Fatalf("lost newer actions at equal activity: %v", row)
	}
	if report, err := SyncFrom(f.source, f.target, f.backup); err != nil || report.CodeUpdated != 0 {
		t.Fatalf("not idempotent: %+v %v", report, err)
	}
}

func TestSyncFromDoesNotResurrectTargetDeletion(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	writeTestFile(t, filepath.Join(f.source.TranscriptRoot, "slug", cliA+".jsonl"), "fixture")
	writeRecord(t, f.source, codeTree, sessionA, cliA, 10, nil)
	index := expectedIndex(f.target, codeTree, sessionA)
	marker := filepath.Join(filepath.Dir(index), "deleted_"+sessionA[len("local_"):])
	writeTestFile(t, marker, "40")
	if report, err := SyncFrom(f.source, f.target, f.backup); err != nil || report.CodeCopied != 0 {
		t.Fatalf("target deletion ignored: %+v %v", report, err)
	}
	if _, err := os.Stat(index); !os.IsNotExist(err) {
		t.Fatal("restored deleted target index")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("removed target marker")
	}
}
