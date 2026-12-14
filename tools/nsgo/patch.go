package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// sourcePatch replaces one fragment of a file in the NSGo module. Fragments are deliberately exact:
// an upstream change must be reviewed, not silently left unsigned.
type sourcePatch struct {
	file     string // slash-separated, relative to the module
	original string
	patched  string
}

// devSigningPatches make `nsgo dev` sign macOS builds with nsgo.yaml's sign.identity, as release
// builds do: macOS keeps the permissions it grants an app signed by an identity across builds and
// drops them with each ad hoc signature. A dev build reaches the app in two ways, a full rebuild,
// signed before its widgets are registered, and an in-place swap of the binary; both are covered.
var devSigningPatches = []sourcePatch{
	{
		file: "cmd/nsgo/macdev.go",
		original: `	builtApp, err := buildMacApp(ctx, p, dir, arch)
	if err != nil {
		*b = macDevBundle{}
		return false, err
	}
	if len(p.Widgets) > 0 {
`,
		patched: `	builtApp, err := buildMacApp(ctx, p, dir, arch)
	if err != nil {
		*b = macDevBundle{}
		return false, err
	}
	if err := signMacApp(ctx, p, builtApp); err != nil {
		*b = macDevBundle{}
		return false, err
	}
	if len(p.Widgets) > 0 {
`,
	},
	{
		file: "cmd/nsgo/macdev.go",
		original: `	if err := os.Rename(tmpPath, bin); err != nil {
		return err
	}
	stage(ctx, "signing")
	return run(ctx, "codesign", "--force", "--sign", "-", app)
`,
		patched: `	if err := os.Rename(tmpPath, bin); err != nil {
		return err
	}
	if p.Sign.Identity != "" {
		return signMacApp(ctx, p, app)
	}
	stage(ctx, "signing")
	return run(ctx, "codesign", "--force", "--sign", "-", app)
`,
	},
}

type moduleInfo struct {
	Dir     string
	Version string
}

// pinnedModule locates the source of the NSGo version the project pins.
func pinnedModule(ctx context.Context) (moduleInfo, error) {
	data, err := exec.CommandContext(ctx, "go", "list", "-m", "-json", upstreamModule).Output()
	if err != nil {
		return moduleInfo{}, fmt.Errorf("无法定位项目锁定的 NSGo 模块：%w", err)
	}
	var module moduleInfo
	if err := json.Unmarshal(data, &module); err == nil && module.Dir == "" && module.Version != "" {
		// `go tool` can run from the build cache without the module's source, as on CI after a
		// cache restore; download it so its go.mod and sources can be read.
		// A failed download leaves Dir empty, which is reported below.
		module = moduleInfo{}
		if data, err := exec.CommandContext(ctx, "go", "mod", "download", "-json", upstreamModule).Output(); err == nil {
			_ = json.Unmarshal(data, &module)
		}
	}
	if module.Dir == "" || module.Version == "" {
		return moduleInfo{}, errors.New("NSGo 模块路径不可用，请先下载项目依赖")
	}
	return module, nil
}

func prepareTool(ctx context.Context, development bool) (string, func(), error) {
	module, err := pinnedModule(ctx)
	if err != nil {
		return "", nil, err
	}
	data, err := exec.CommandContext(ctx, "go", "env", "GOMOD").Output()
	if err != nil {
		return "", nil, err
	}
	projectMod := strings.TrimSpace(string(data))
	if projectMod == "" || projectMod == os.DevNull {
		return "", nil, errors.New("请在项目模块内运行 go tool nsgo dev")
	}
	cache := filepath.Join(filepath.Dir(projectMod), ".nsgo", "tools")
	if err := os.MkdirAll(cache, 0o700); err != nil {
		return "", nil, err
	}
	source := module.Dir
	if development {
		source, err = prepareFork(cache, module)
		if err != nil {
			return "", nil, err
		}
	}
	return prepareModfile(ctx, cache, filepath.Join(module.Dir, "go.mod"), source, module.Version)
}

// patchSources applies patches to the module in dir and returns the new content of each file they change.
func patchSources(dir string, patches []sourcePatch) (map[string][]byte, error) {
	files := map[string][]byte{}
	for _, patch := range patches {
		source, ok := files[patch.file]
		if !ok {
			data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(patch.file)))
			if err != nil {
				return nil, fmt.Errorf("NSGo 开发签名适配与当前上游版本不匹配，请检查 tools/nsgo/patch.go：%w", err)
			}
			source = data
		}
		if bytes.Count(source, []byte(patch.original)) != 1 {
			return nil, fmt.Errorf("NSGo 开发签名适配与当前上游版本不匹配（%s），请检查 tools/nsgo/patch.go", patch.file)
		}
		files[patch.file] = bytes.Replace(source, []byte(patch.original), []byte(patch.patched), 1)
	}
	return files, nil
}

func prepareFork(cache string, module moduleInfo) (string, error) {
	files, err := patchSources(module.Dir, devSigningPatches)
	if err != nil {
		return "", err
	}
	digest := sha256.New()
	fmt.Fprintf(digest, "%s\n%s\n", module.Version, module.Dir)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		fmt.Fprintf(digest, "%s\n%d\n", name, len(files[name]))
		digest.Write(files[name])
	}
	fork := filepath.Join(cache, fmt.Sprintf("nsgo-%x", digest.Sum(nil)[:12]))
	if forkHolds(fork, files) {
		return fork, nil
	}
	if err := os.MkdirAll(cache, 0o700); err != nil {
		return "", err
	}
	staging, err := os.MkdirTemp(cache, ".nsgo-signing-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(staging)
	if err := os.CopyFS(staging, os.DirFS(module.Dir)); err != nil {
		return "", err
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(staging, filepath.FromSlash(name)), data, 0o644); err != nil {
			return "", err
		}
	}
	if err := os.Rename(staging, fork); err != nil && !forkHolds(fork, files) {
		return "", err
	}
	return fork, nil
}

// forkHolds reports whether fork already holds files, as a copy made earlier or concurrently does.
func forkHolds(fork string, files map[string][]byte) bool {
	for name, data := range files {
		existing, err := os.ReadFile(filepath.Join(fork, filepath.FromSlash(name)))
		if err != nil || !bytes.Equal(existing, data) {
			return false
		}
	}
	return true
}

// prepareModfile gives the CLI its upstream dependency graph without changing the app's go.mod.
func prepareModfile(ctx context.Context, cache, originalMod, source, version string) (string, func(), error) {
	directory, err := os.MkdirTemp(cache, "session-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(directory) }
	modfile := filepath.Join(directory, "tool.mod")
	for _, extension := range []string{".mod", ".sum"} {
		from := strings.TrimSuffix(originalMod, ".mod") + extension
		data, err := os.ReadFile(from)
		if errors.Is(err, os.ErrNotExist) && extension == ".sum" {
			continue
		}
		if err != nil {
			cleanup()
			return "", nil, err
		}
		if err := os.WriteFile(filepath.Join(directory, "tool"+extension), data, 0o600); err != nil {
			cleanup()
			return "", nil, err
		}
	}
	command := exec.CommandContext(ctx, "go", "mod", "edit", "-modfile="+modfile,
		"-module=claudeprofiles-nsgo-tool", "-require="+upstreamModule+"@"+version,
		"-replace="+upstreamModule+"="+source)
	if data, err := command.CombinedOutput(); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("无法准备 NSGo 开发签名工具：%w\n%s", err, data)
	}
	return modfile, cleanup, nil
}
