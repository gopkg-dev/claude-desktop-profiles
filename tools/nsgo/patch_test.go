package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// fixtureModule writes a module whose dev build file holds each patched fragment between unrelated code.
func fixtureModule(t *testing.T, dir string) []byte {
	t.Helper()
	source := []byte("before\n" + devSigningPatches[0].original + "between\n" + devSigningPatches[1].original + "after\n")
	path := filepath.Join(dir, "cmd", "nsgo", "macdev.go")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, source, 0o444); err != nil {
		t.Fatal(err)
	}
	return source
}

func TestDevSigningCoversRebuildsAndInPlaceUpdates(t *testing.T) {
	dir := t.TempDir()
	fixtureModule(t, dir)
	files, err := patchSources(dir, devSigningPatches)
	if err != nil {
		t.Fatal(err)
	}
	patched := files["cmd/nsgo/macdev.go"]
	if len(files) != 1 || !bytes.HasPrefix(patched, []byte("before\n")) || !bytes.HasSuffix(patched, []byte("after\n")) ||
		!bytes.Contains(patched, []byte("\nbetween\n")) {
		t.Fatal("unrelated upstream code changed")
	}
	rebuild := bytes.Index(patched, []byte("if err := signMacApp(ctx, p, builtApp); err != nil {\n\t\t*b = macDevBundle{}\n\t\treturn false, err"))
	widgets := bytes.Index(patched, []byte("if len(p.Widgets) > 0"))
	if rebuild < 0 || widgets <= rebuild {
		t.Fatal("a rebuild must finish signing, including failures, before registering widgets")
	}
	inPlace := bytes.Index(patched, []byte("if p.Sign.Identity != \"\" {\n\t\treturn signMacApp(ctx, p, app)"))
	adHoc := bytes.Index(patched, []byte(`stage(ctx, "signing")`))
	if inPlace <= widgets || adHoc <= inPlace {
		t.Fatal("an in-place update must sign with the identity instead of ad hoc")
	}
	for _, changed := range [][]byte{[]byte("changed upstream"), bytes.Repeat(patched, 2), patched} {
		path := filepath.Join(dir, "cmd", "nsgo", "macdev.go")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, changed, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := patchSources(dir, devSigningPatches); err == nil {
			t.Fatal("unknown or already patched upstream must require review")
		}
	}
}

// TestDevSigningMatchesPinnedNSGo applies the patches to the NSGo version go.mod pins and
// compiles the patched CLI, so an upgrade that moves the patched code fails here, not at `make dev`.
func TestDevSigningMatchesPinnedNSGo(t *testing.T) {
	ctx := context.Background()
	module, err := pinnedModule(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := patchSources(module.Dir, devSigningPatches); err != nil {
		t.Fatal(err)
	}
	if testing.Short() {
		t.Skip("compiling the patched NSGo CLI")
	}
	// The dev tool builds from a patched copy of the module, as GOMODCACHE cannot be overlaid.
	cache := t.TempDir()
	fork, err := prepareFork(cache, module)
	if err != nil {
		t.Fatal(err)
	}
	modfile, cleanup, err := prepareModfile(ctx, cache, filepath.Join(module.Dir, "go.mod"), fork, module.Version)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	build := exec.CommandContext(ctx, "go", "build", "-modfile="+modfile, "-o", os.DevNull, upstreamCommand)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("the patched NSGo CLI does not compile: %v\n%s", err, out)
	}
}

func TestDevToolCachePreservesOriginalModuleAndReusesPatchedCopy(t *testing.T) {
	directory := t.TempDir()
	upstream := filepath.Join(directory, "upstream")
	source := fixtureModule(t, upstream)
	sourcePath := filepath.Join(upstream, "cmd", "nsgo", "macdev.go")
	resource := filepath.Join(upstream, "resource.txt")
	if err := os.WriteFile(resource, []byte("embed resource"), 0o444); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(directory, "cache")
	module := moduleInfo{Dir: upstream, Version: "fixture"}
	fork, err := prepareFork(cache, module)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := prepareFork(cache, module); err != nil || again != fork {
		t.Fatal("unchanged dependency regenerated a different tool cache", err)
	}
	original, err := os.ReadFile(sourcePath)
	if err != nil || !bytes.Equal(original, source) {
		t.Fatal("global module source was modified", err)
	}
	info, err := os.Stat(sourcePath)
	if err != nil || info.Mode().Perm() != 0o444 {
		t.Fatal("global module permissions were modified", err)
	}
	patched, err := os.ReadFile(filepath.Join(fork, "cmd", "nsgo", "macdev.go"))
	if err != nil || bytes.Count(patched, []byte("signMacApp(ctx, p, ")) != 2 {
		t.Fatal("configured signing is missing from the local tool copy", err)
	}
	data, err := os.ReadFile(filepath.Join(fork, "resource.txt"))
	if err != nil || string(data) != "embed resource" {
		t.Fatal("tool resource was not copied", err)
	}
}

func TestDevModfileReplacesOnlyToolDependencyWithoutChangingProject(t *testing.T) {
	directory := t.TempDir()
	cache := filepath.Join(directory, "cache")
	if err := os.Mkdir(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	original := []byte("module fixture\n\ngo 1.27.5\n\nrequire " + upstreamModule + " v0.0.0\n" +
		"replace " + upstreamModule + " => ./previous\n")
	projectMod := filepath.Join(directory, "go.mod")
	if err := os.WriteFile(projectMod, original, 0o600); err != nil {
		t.Fatal(err)
	}
	checksums := []byte("example.com/fixture v1.0.0 h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n")
	if err := os.WriteFile(filepath.Join(directory, "go.sum"), checksums, 0o600); err != nil {
		t.Fatal(err)
	}
	fork := filepath.Join(directory, "path with spaces", "nsgo")
	modfile, cleanup, err := prepareModfile(context.Background(), cache, projectMod, fork, "v0.0.0")
	if err != nil {
		t.Fatal(err)
	}
	data, err := exec.Command("go", "mod", "edit", "-modfile="+modfile, "-json").Output()
	if err != nil {
		cleanup()
		t.Fatal(err)
	}
	var result struct {
		Module  struct{ Path string }
		Require []struct{ Path, Version string }
		Replace []struct {
			Old struct{ Path string }
			New struct{ Path string }
		}
	}
	if err := json.Unmarshal(data, &result); err != nil {
		cleanup()
		t.Fatal(err)
	}
	if result.Module.Path != "claudeprofiles-nsgo-tool" || len(result.Require) != 1 ||
		result.Require[0].Path != upstreamModule || result.Require[0].Version != "v0.0.0" ||
		len(result.Replace) != 1 || result.Replace[0].Old.Path != upstreamModule || result.Replace[0].New.Path != fork {
		cleanup()
		t.Fatal("tool override was not correctly isolated")
	}
	data, err = os.ReadFile(projectMod)
	if err != nil || !bytes.Equal(data, original) {
		cleanup()
		t.Fatal("project module configuration was changed", err)
	}
	data, err = os.ReadFile(filepath.Join(filepath.Dir(modfile), "tool.sum"))
	if err != nil || !bytes.Equal(data, checksums) {
		cleanup()
		t.Fatal("upstream dependency checksums were not preserved", err)
	}
	cleanup()
	if _, err := os.Stat(modfile); !os.IsNotExist(err) {
		t.Fatal("temporary module configuration was not cleaned up")
	}
}
