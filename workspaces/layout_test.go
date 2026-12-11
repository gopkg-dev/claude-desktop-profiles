package workspaces

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSyncPreservesWorktreeOriginAndMapsParent(t *testing.T) {
	t.Parallel()
	for _, legacy := range []bool{false, true} {
		name := "first import"
		if legacy {
			name = "repair existing import"
		}
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			const parentTarget = "local_77777777-7777-4777-8777-777777777777"
			cwd := filepath.Join(f.root, "worktrees", "worktree-name")
			writeTestFile(t, filepath.Join(cwd, "file"), "workspace")
			writeRecord(t, f.source, codeTree, sessionB, cliB, 10, nil)
			writeRecord(t, f.target, codeTree, parentTarget, cliB, 10, nil)
			writeRecord(t, f.source, codeTree, sessionA, cliA, 20, map[string]any{
				"cwd": cwd, "originCwd": f.project, "displayParentSessionId": sessionB,
				"spawnedFrom": map[string]any{"sessionId": sessionB, "sideSession": true, "name": "child", "wakeParent": true},
			})
			writeTestFile(t, filepath.Join(f.source.TranscriptRoot, "project", cliA+".jsonl"), "fixture")
			if legacy {
				writeRecord(t, f.target, codeTree, sessionA, cliA, 20, map[string]any{
					"cwd": cwd, "originCwd": cwd, "importedFrom": sharedCodeImport, "targetOnly": true,
				})
			}
			report, err := Sync([]Source{f.source}, f.target, f.backup)
			if err != nil {
				t.Fatal(err)
			}
			row := readRecord(t, expectedIndex(f.target, codeTree, sessionA))
			parent, _ := row["spawnedFrom"].(map[string]any)
			if row["cwd"] != cwd || row["originCwd"] != f.project || row["displayParentSessionId"] != parentTarget ||
				parent["sessionId"] != parentTarget || parent["sideSession"] != true || parent["wakeParent"] != nil {
				t.Fatalf("layout mismatch: %v", row)
			}
			if legacy && (report.CodeUpdated != 1 || row["targetOnly"] != true) {
				t.Fatalf("existing target fields were lost: %+v %v", report, row)
			}
			report, err = Sync([]Source{f.source}, f.target, f.backup)
			if err != nil || report.CodeCopied != 0 || report.CodeUpdated != 0 {
				t.Fatalf("repeated sync changed the target: %+v %v", report, err)
			}
		})
	}
}

func TestSyncLinksParentOnlyWhenAvailableInTarget(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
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
