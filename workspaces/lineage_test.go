package workspaces

import (
	"path/filepath"
	"testing"
)

func TestSyncKeepsNativeLineageOverLegacyImport(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.source.LiveDir, f.target.LiveDir = f.source.Dir, f.source.Dir
	const parentB = "local_77777777-7777-4777-8777-777777777777"
	const parentA = "local_99999999-9999-4999-8999-999999999999"
	for _, id := range []string{cliA, cliB} {
		writeTestFile(t, filepath.Join(f.source.TranscriptRoot, "slug", id+".jsonl"), "fixture")
	}
	writeRecord(t, f.target, codeTree, parentB, cliB, 10, nil)
	child := writeRecord(t, f.target, codeTree, sessionB, cliA, 20, map[string]any{
		"spawnedFrom":         map[string]any{"sessionId": parentB, "sideSession": true},
		"forkedFromSessionId": parentB, "displayParentSessionId": parentB,
	})
	writeRecord(t, f.source, codeTree, parentA, cliB, 10, map[string]any{"importedFrom": "local-1p-code"})
	writeRecord(t, f.source, codeTree, sessionA, cliA, 30, map[string]any{"importedFrom": "local-1p-code"})
	if _, err := Sync([]Source{f.source}, f.target, f.backup); err != nil {
		t.Fatal(err)
	}
	row := readRecord(t, child)
	parent, _ := row["spawnedFrom"].(map[string]any)
	if parent["sessionId"] != parentB || row["forkedFromSessionId"] != parentB || row["displayParentSessionId"] != parentB {
		t.Fatalf("native lineage was lost: %v", row)
	}
	writeRecord(t, f.source, codeTree, sessionA, cliA, 40, map[string]any{
		"spawnedFrom":            map[string]any{"sessionId": parentA, "sideSession": true, "wakeParent": true},
		"displayParentSessionId": parentA,
	})
	if _, err := Sync([]Source{f.source}, f.target, f.backup); err != nil {
		t.Fatal(err)
	}
	row = readRecord(t, child)
	parent, _ = row["spawnedFrom"].(map[string]any)
	if parent["sessionId"] != parentB || parent["wakeParent"] != nil || row["displayParentSessionId"] != parentB {
		t.Fatalf("parent was not mapped safely: %v", row)
	}
}

func TestSyncLinksParentOnlyWhenAvailableInTarget(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.source.LiveDir, f.target.LiveDir = f.target.Dir, f.target.Dir
	writeRecord(t, f.source, codeTree, sessionA, cliA, 20, map[string]any{
		"spawnedFrom": map[string]any{"sessionId": sessionB, "sideSession": true},
	})
	writeRecord(t, f.source, codeTree, sessionB, cliB, 20, nil)
	writeTestFile(t, filepath.Join(f.source.TranscriptRoot, "project", cliA+".jsonl"), "child transcript")
	if _, err := Sync([]Source{f.source}, f.target, f.backup); err != nil {
		t.Fatal(err)
	}
	child := expectedIndex(f.target, codeTree, sessionA)
	if row := readRecord(t, child); row["spawnedFrom"] != nil {
		t.Fatalf("child references an unavailable parent: %v", row)
	}
	writeTestFile(t, filepath.Join(f.source.TranscriptRoot, "project", cliB+".jsonl"), "parent transcript")
	if _, err := Sync([]Source{f.source}, f.target, f.backup); err != nil {
		t.Fatal(err)
	}
	row := readRecord(t, child)
	parent, _ := row["spawnedFrom"].(map[string]any)
	if parent["sessionId"] != sessionB {
		t.Fatalf("child was not linked after the parent became available: %v", row)
	}
}

func TestSyncUsesActiveProfilesExplicitParentAtEqualActivity(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.source.LiveDir, f.target.LiveDir = f.source.Dir, f.source.Dir
	const otherParent = "local_77777777-7777-4777-8777-777777777777"
	const otherTranscript = "88888888-8888-4888-8888-888888888888"
	writeRecord(t, f.target, codeTree, sessionB, cliB, 10, nil)
	writeRecord(t, f.target, codeTree, otherParent, otherTranscript, 10, nil)
	writeRecord(t, f.source, codeTree, sessionA, cliA, 20, map[string]any{"displayParentSessionId": otherParent})
	child := writeRecord(t, f.target, codeTree, sessionA, cliA, 20, map[string]any{"displayParentSessionId": sessionB})
	report, err := Sync([]Source{f.source}, f.target, f.backup)
	if err != nil || report.CodeUpdated != 1 || readRecord(t, child)["displayParentSessionId"] != otherParent {
		t.Fatalf("active profile's parent change did not sync: %+v %v", report, err)
	}
	writeRecord(t, f.source, codeTree, sessionA, cliA, 20, map[string]any{
		"lineageDetached": true, "lineageDetachedBy": "user",
	})
	report, err = Sync([]Source{f.source}, f.target, f.backup)
	row := readRecord(t, child)
	if err != nil || report.CodeUpdated != 1 || row["displayParentSessionId"] != nil || row["lineageDetached"] != true {
		t.Fatalf("active profile's detach did not sync: %+v %v, %v", report, err, row)
	}
}

func TestSyncRespectsClearedDisplayParentWithoutDetachFlag(t *testing.T) {
	t.Parallel()
	for _, active := range []string{"source", "target"} {
		t.Run(active, func(t *testing.T) {
			f := newFixture(t)
			live, parked := f.source, f.target
			if active == "target" {
				live, parked = parked, live
			}
			f.source.LiveDir, f.target.LiveDir = live.Dir, live.Dir
			writeTestFile(t, filepath.Join(f.source.TranscriptRoot, "project", cliA+".jsonl"), "fixture")
			writeRecord(t, f.target, codeTree, sessionB, cliB, 10, nil)
			writeRecord(t, live, codeTree, sessionA, cliA, 20, nil)
			writeRecord(t, parked, codeTree, sessionA, cliA, 30, map[string]any{"displayParentSessionId": sessionB})
			report, err := Sync([]Source{f.source}, f.target, f.backup)
			row := readRecord(t, expectedIndex(f.target, codeTree, sessionA))
			if err != nil || row["displayParentSessionId"] != nil || row["lineageDetached"] != nil {
				t.Fatalf("restored a cleared display parent: %+v %v %v", report, err, row)
			}
		})
	}
}
