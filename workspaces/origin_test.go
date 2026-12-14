package workspaces

import (
	"path/filepath"
	"testing"
)

func TestSyncMapsRecoveredProjectOriginOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.source.LiveDir = filepath.Join(f.root, "live")
	f.target.LiveDir = filepath.Join(f.source.LiveDir, "profile")
	rel := filepath.Join("scratch-workspaces", accountB, orgB, "original")
	writeRecord(t, f.source, codeTree, sessionA, cliA, 30, map[string]any{
		"cwd": f.project, "originCwd": f.project, "importedFrom": "local-1p-code",
	})
	target := writeRecord(t, f.target, codeTree, sessionB, cliA, 10, map[string]any{
		"cwd": f.project, "originCwd": filepath.Join(f.target.Dir, rel),
	})
	writeTestFile(t, filepath.Join(f.source.TranscriptRoot, "slug", cliA+".jsonl"), "fixture")
	if _, err := Sync([]Source{f.source}, f.target, f.backup); err != nil {
		t.Fatal(err)
	}
	if row := readRecord(t, target); row["originCwd"] != filepath.Join(f.target.LiveDir, rel) || row["cwd"] != f.project {
		t.Fatalf("recovered origin remapped: %v", row)
	}
}

func TestSyncPreservesProjectOriginAndRepairsOldImports(t *testing.T) {
	t.Parallel()
	for _, tc := range []string{"new", "legacy", "different workspace", "native"} {
		t.Run(tc, func(t *testing.T) {
			f := newFixture(t)
			worktree := filepath.Join(f.root, "worktree")
			sourceCwd, want := worktree, f.project
			if tc != "new" {
				extra := map[string]any{"cwd": worktree, "originCwd": worktree, "importedFrom": "local-1p-code"}
				if tc == "different workspace" {
					sourceCwd, want = f.root, worktree
				}
				if tc == "native" {
					delete(extra, "importedFrom")
					want = worktree
				}
				writeRecord(t, f.target, codeTree, sessionA, cliA, 20, extra)
			}
			writeRecord(t, f.source, codeTree, sessionA, cliA, 20, map[string]any{"cwd": sourceCwd, "originCwd": f.project})
			writeTestFile(t, filepath.Join(f.source.TranscriptRoot, "slug", cliA+".jsonl"), "fixture")
			if _, err := Sync([]Source{f.source}, f.target, f.backup); err != nil {
				t.Fatal(err)
			}
			row := readRecord(t, expectedIndex(f.target, codeTree, sessionA))
			if row["cwd"] != worktree || row["originCwd"] != want {
				t.Fatalf("wrong project directory: %v", row)
			}
			if r, err := Sync([]Source{f.source}, f.target, f.backup); err != nil || r.CodeUpdated != 0 {
				t.Fatalf("repeated sync changed the target: %+v %v", r, err)
			}
		})
	}
}
