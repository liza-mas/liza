package embedded

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// treeSnapshot maps every path under root to its mode and content (a symlink
// to its target), so a test can assert nothing under root changed.
func treeSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	snapshot := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			snapshot[rel] = "link:" + target
		case info.IsDir():
			snapshot[rel] = "dir"
		default:
			content, err := os.ReadFile(path)
			if os.IsPermission(err) {
				snapshot[rel] = fmt.Sprintf("%v:<unreadable>", info.Mode().Perm())
				return nil
			}
			if err != nil {
				return err
			}
			snapshot[rel] = fmt.Sprintf("%v:%s", info.Mode().Perm(), content)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func assertSnapshotUnchanged(t *testing.T, root string, before map[string]string) {
	t.Helper()
	after := treeSnapshot(t, root)
	for path, value := range after {
		if before[path] != value {
			t.Errorf("%s changed or was created", path)
		}
	}
	for path := range before {
		if _, ok := after[path]; !ok {
			t.Errorf("%s was removed", path)
		}
	}
}

func writeTestFile(t *testing.T, path, content string, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), perm); err != nil {
		t.Fatal(err)
	}
}

func TestRefreshInstalledHooksLeavesUnpreparedProjectAlone(t *testing.T) {
	cases := map[string]func(t *testing.T, root string){
		// Script names alone prove nothing: a repository can hold its own git-guard.sh.
		"same-named user scripts": func(t *testing.T, root string) {},
		// A registration of a script init also writes, but not of its gate.
		"user registration of a non-gate script": func(t *testing.T, root string) {
			writeTestFile(t, filepath.Join(root, ".claude", "settings.json"),
				`{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"bash \"$CLAUDE_PROJECT_DIR/.claude/hooks/git-guard.sh\""}]}]}}`, 0o644)
		},
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			// GIVEN a project init never prepared, holding user scripts named like ours
			root := t.TempDir()
			writeTestFile(t, filepath.Join(root, ".claude", "hooks", "git-guard.sh"), "#!/bin/bash\n# user guard\n", 0o755)
			writeTestFile(t, filepath.Join(root, ".codex", "hooks", "session-context.sh"), "#!/bin/bash\n# user context\n", 0o755)
			extra(t, root)
			before := treeSnapshot(t, root)

			// WHEN refreshing
			report, err := RefreshInstalledHooks(root)

			// THEN nothing is written or created
			if err != nil {
				t.Fatal(err)
			}
			if report.Installed || len(report.Refreshed) != 0 || len(report.Skipped) != 0 {
				t.Fatalf("report = %+v, want nothing installed or refreshed", report)
			}
			assertSnapshotUnchanged(t, root, before)
		})
	}
}

// hookInstall is one provider's real init writer and the files it installs.
type hookInstall struct {
	install  func(root string) error
	hooksDir func(root string) string
	configs  func(root string) []string
}

var hookInstalls = map[string]hookInstall{
	"claude": {
		func(root string) error {
			return WriteClaudeSettingsWithOptions(root, nil, ConfirmOptions{AutoConfirm: true})
		},
		claudeHooksDir,
		func(root string) []string { return []string{filepath.Join(root, ".claude", "settings.json")} },
	},
	"codex": {
		func(root string) error {
			return WriteCodexProjectHooksWithOptions(root, nil, ConfirmOptions{AutoConfirm: true})
		},
		codexHooksDir,
		func(root string) []string {
			return []string{filepath.Join(codexDir(root), "hooks.json"), filepath.Join(codexDir(root), "config.toml")}
		},
	},
	"copilot": {
		func(root string) error {
			return WriteCopilotProjectHooksWithOptions(root, nil, ConfirmOptions{AutoConfirm: true})
		},
		copilotHooksDir,
		func(root string) []string { return []string{copilotHooksConfigPath(root)} },
	},
}

// dirFiles returns name → mode:content for the regular files in dir.
func dirFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		content, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[entry.Name()] = fmt.Sprintf("%v:%s", info.Mode().Perm(), content)
	}
	return files
}

func TestRefreshInstalledHooksConvergesRealInstallationsToFreshInit(t *testing.T) {
	for name, provider := range hookInstalls {
		t.Run(name, func(t *testing.T) {
			// GIVEN a fresh init as the oracle, and an older installation by the same writer
			fresh := t.TempDir()
			if err := provider.install(fresh); err != nil {
				t.Fatal(err)
			}
			want := dirFiles(t, provider.hooksDir(fresh))
			names := slices.Sorted(maps.Keys(want))
			if len(names) < 4 {
				t.Fatalf("fresh init installed %v, want at least 4 scripts", names)
			}

			root := t.TempDir()
			if err := provider.install(root); err != nil {
				t.Fatal(err)
			}
			dir := provider.hooksDir(root)
			stale, missing, notExecutable := filepath.Join(dir, names[0]), filepath.Join(dir, names[1]), filepath.Join(dir, names[2])
			writeTestFile(t, stale, "#!/bin/bash\n# an older release\n", 0o755)
			if err := os.Remove(missing); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(notExecutable, 0o644); err != nil {
				t.Fatal(err)
			}
			// A git checkout under umask 002 leaves current scripts 0775.
			groupWritable := filepath.Join(dir, names[3])
			if err := os.Chmod(groupWritable, 0o775); err != nil {
				t.Fatal(err)
			}
			userScript := filepath.Join(dir, "my-hook.sh")
			writeTestFile(t, userScript, "#!/bin/bash\n# mine\n", 0o700)
			configs := map[string]string{}
			for _, path := range provider.configs(root) {
				configs[path] = readFile(t, path)
			}
			userScriptBefore := dirFiles(t, dir)["my-hook.sh"]

			// WHEN planning, then refreshing
			before := dirFiles(t, dir)
			plan, planErr := PlanHookRefresh(root)
			if planErr != nil {
				t.Fatal(planErr)
			}
			if !maps.Equal(dirFiles(t, dir), before) {
				t.Fatal("PlanHookRefresh wrote to the hooks directory")
			}
			report, err := RefreshInstalledHooks(root)

			// THEN the plan named exactly what the refresh wrote
			if !slices.Equal(plan.Refreshed, report.Refreshed) || len(plan.Skipped) != 0 {
				t.Fatalf("plan = %+v, refresh = %+v", plan, report)
			}

			// THEN the managed scripts equal a fresh init, and only the changed ones are listed
			if err != nil {
				t.Fatal(err)
			}
			posixModes := runtime.GOOS != "windows"
			wantRefreshed := []string{stale, missing}
			if posixModes {
				// Windows has no executable bit: the chmod leaves nothing to refresh.
				wantRefreshed = append(wantRefreshed, notExecutable)
			}
			slices.Sort(wantRefreshed)
			if !report.Installed || !slices.Equal(report.Refreshed, wantRefreshed) {
				t.Fatalf("report = %+v, want installed with refreshed %v", report, wantRefreshed)
			}
			got := dirFiles(t, dir)
			for _, name := range names {
				if name == names[3] && posixModes {
					// Current bytes and executable: left as the checkout made it.
					if wantContent := strings.SplitN(want[name], ":", 2)[1]; got[name] != "-rwxrwxr-x:"+wantContent {
						t.Errorf("%s was rewritten or changed: %q", name, got[name])
					}
					continue
				}
				if got[name] != want[name] {
					t.Errorf("%s differs from a fresh init", name)
				}
			}
			if got["my-hook.sh"] != userScriptBefore {
				t.Errorf("user script changed: %q", got["my-hook.sh"])
			}
			for path, content := range configs {
				if readFile(t, path) != content {
					t.Errorf("hook config %s was written", path)
				}
			}

			// AND a second run changes nothing
			again, err := RefreshInstalledHooks(root)
			if err != nil || len(again.Refreshed) != 0 {
				t.Fatalf("second run refreshed %v err=%v", again.Refreshed, err)
			}
		})
	}
}

func TestRefreshInstalledHooksRecognisesObsoleteCodexRegistration(t *testing.T) {
	// GIVEN a Codex install from a release that registered the gate without the root guard
	fresh := t.TempDir()
	if err := WriteCodexHooks(fresh); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	writeTestFile(t, filepath.Join(codexDir(root), "hooks.json"),
		`{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"bash \"$(git rev-parse --show-toplevel)/.codex/hooks/enforce-init.sh\""}]}]}}`, 0o644)
	writeTestFile(t, filepath.Join(codexHooksDir(root), "enforce-init.sh"), "#!/bin/bash\nexit 2\n", 0o755)

	// WHEN refreshing
	report, err := RefreshInstalledHooks(root)

	// THEN the set counts as installed and its scripts equal a fresh install
	if err != nil || !report.Installed {
		t.Fatalf("report = %+v err=%v, want installed", report, err)
	}
	want, got := dirFiles(t, codexHooksDir(fresh)), dirFiles(t, codexHooksDir(root))
	if len(got) != len(want) {
		t.Fatalf("installed %d scripts, want %d", len(got), len(want))
	}
	for name, content := range want {
		if got[name] != content {
			t.Errorf("%s differs from a fresh install", name)
		}
	}
}

func TestRefreshInstalledHooksSkipsMalformedConfig(t *testing.T) {
	// GIVEN a Claude install whose settings no longer parse
	root := t.TempDir()
	if err := WriteClaudeSettingsWithOptions(root, nil, ConfirmOptions{AutoConfirm: true}); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(root, ".claude", "settings.json")
	writeTestFile(t, settings, "{", 0o644)
	writeTestFile(t, filepath.Join(claudeHooksDir(root), "enforce-init.sh"), "#!/bin/bash\nexit 2\n", 0o755)
	before := treeSnapshot(t, root)

	// WHEN refreshing
	report, err := RefreshInstalledHooks(root)

	// THEN nothing is written and the config is named
	if err != nil {
		t.Fatal(err)
	}
	if report.Installed || !slices.Equal(report.MalformedConfigs, []string{settings}) {
		t.Fatalf("report = %+v, want not installed with %s malformed", report, settings)
	}
	assertSnapshotUnchanged(t, root, before)
}

func TestRefreshInstalledHooksIgnoresBrokenConfigsItDoesNotOwn(t *testing.T) {
	cases := map[string]func(t *testing.T, config string){
		"malformed": func(t *testing.T, config string) { writeTestFile(t, config, "{", 0o644) },
		"unreadable": func(t *testing.T, config string) {
			if os.Geteuid() == 0 {
				t.Skip("root reads any file")
			}
			writeTestFile(t, config, "{}", 0o000)
		},
	}
	for name, breakConfig := range cases {
		t.Run(name, func(t *testing.T) {
			// GIVEN a project init never prepared, whose own Claude and Codex configs are broken
			root := t.TempDir()
			for _, config := range []string{filepath.Join(root, ".claude", "settings.json"), filepath.Join(codexDir(root), "hooks.json")} {
				breakConfig(t, config)
			}
			before := treeSnapshot(t, root)

			// WHEN refreshing
			report, err := RefreshInstalledHooks(root)

			// THEN nothing is reported and nothing is written
			if err != nil {
				t.Fatal(err)
			}
			if report.Installed || len(report.MalformedConfigs) != 0 || len(report.Refreshed) != 0 {
				t.Fatalf("report = %+v, want nothing", report)
			}
			assertSnapshotUnchanged(t, root, before)
		})
	}
}

func TestRefreshInstalledHooksSkipsScriptsInLinkedHooksDir(t *testing.T) {
	// GIVEN a Claude install whose .claude/hooks is a link to a hooks
	// directory shared with other repositories, holding older scripts
	root := t.TempDir()
	if err := WriteClaudeSettingsWithOptions(root, nil, ConfirmOptions{AutoConfirm: true}); err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(t.TempDir(), "shared-hooks")
	if err := os.MkdirAll(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(shared, "enforce-init.sh"), "#!/bin/bash\n# old\n", 0o755)
	writeTestFile(t, filepath.Join(shared, "session-context.sh"), string(renderEmbeddedAsset(claudeHookContents["session-context.sh"])), 0o755)
	if err := os.RemoveAll(claudeHooksDir(root)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(shared, claudeHooksDir(root)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	sharedBefore := treeSnapshot(t, shared)

	// WHEN refreshing
	report, err := RefreshInstalledHooks(root)

	// THEN every managed script below the link is skipped, and every one but
	// the up-to-date session-context.sh is named, present or not; the shared
	// directory is not written
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, name := range slices.Sorted(maps.Keys(claudeHookContents)) {
		if name != "session-context.sh" {
			want = append(want, filepath.Join(claudeHooksDir(root), name))
		}
	}
	if !report.Installed || !slices.Equal(report.Skipped, want) || len(report.Refreshed) != 0 {
		t.Fatalf("report = %+v, want %v skipped and nothing refreshed", report, want)
	}
	assertSnapshotUnchanged(t, shared, sharedBefore)
}

func TestClassifyProjectEntry(t *testing.T) {
	cases := []struct {
		name string
		mode os.FileMode
		leaf bool
		want projectPathState
	}{
		{"regular file", 0o644, true, projectPathRegular},
		{"symlinked file", os.ModeSymlink | 0o777, true, projectPathForeign},
		{"irregular file", os.ModeIrregular | 0o644, true, projectPathForeign},
		{"directory as leaf", os.ModeDir | 0o755, true, projectPathForeign},
		{"directory", os.ModeDir | 0o755, false, projectPathDescend},
		// Windows marks a directory reparse point that is not a link (a
		// OneDrive folder) ModeDir|ModeIrregular: it is a real directory.
		{"irregular directory", os.ModeDir | os.ModeIrregular | 0o755, false, projectPathDescend},
		{"symlinked directory", os.ModeSymlink | 0o777, false, projectPathForeign},
		// Windows reports a junction ModeIrregular without ModeDir.
		{"junction", os.ModeIrregular, false, projectPathForeign},
		{"file in the way", 0o644, false, projectPathAbsent},
	}
	for _, c := range cases {
		if got := classifyProjectEntry(c.mode, c.leaf); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestIrregularLeafIsFile(t *testing.T) {
	// GIVEN a file, another file, a directory and a link to the first file
	dir := t.TempDir()
	file := filepath.Join(dir, "enforce-init.sh")
	other := filepath.Join(dir, "other.sh")
	writeTestFile(t, file, "a", 0o755)
	writeTestFile(t, other, "b", 0o755)
	stat := func(path string) os.FileInfo {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	fileInfo := stat(file)

	// THEN only Stat landing on the same file, not a directory, counts
	if !irregularLeafIsFile(fileInfo, stat(file), nil) {
		t.Error("same file: want true")
	}
	if irregularLeafIsFile(fileInfo, stat(other), nil) {
		t.Error("another file: want false")
	}
	if irregularLeafIsFile(fileInfo, stat(dir), nil) {
		t.Error("a directory: want false")
	}
	if irregularLeafIsFile(fileInfo, nil, os.ErrNotExist) {
		t.Error("stat error: want false")
	}
}

func TestRefreshInstalledHooksDoesNotReportLinkToRefreshedCopy(t *testing.T) {
	// GIVEN Claude and Codex installs whose Claude enforce-init.sh links to a
	// stale Codex copy, refreshed later in the same run
	root := t.TempDir()
	if err := WriteClaudeSettingsWithOptions(root, nil, ConfirmOptions{AutoConfirm: true}); err != nil {
		t.Fatal(err)
	}
	if err := WriteCodexProjectHooksWithOptions(root, nil, ConfirmOptions{AutoConfirm: true}); err != nil {
		t.Fatal(err)
	}
	codexGate := filepath.Join(codexHooksDir(root), "enforce-init.sh")
	writeTestFile(t, codexGate, "#!/bin/bash\nexit 2\n", 0o755)
	claudeGate := filepath.Join(claudeHooksDir(root), "enforce-init.sh")
	if err := os.Remove(claudeGate); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "..", ".codex", "hooks", "enforce-init.sh"), claudeGate); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	// WHEN planning: the link is judged as the refresh will leave it
	plan, err := PlanHookRefresh(root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(plan.Refreshed, codexGate) || len(plan.Skipped) != 0 || !slices.Equal(plan.Pending, []string{claudeGate}) {
		t.Fatalf("plan = %+v, want %s to refresh, nothing skipped and %s pending", plan, codexGate, claudeGate)
	}
	if readFile(t, codexGate) != "#!/bin/bash\nexit 2\n" {
		t.Fatal("PlanHookRefresh wrote the Codex copy")
	}

	// WHEN refreshing
	report, err := RefreshInstalledHooks(root)

	// THEN the Codex copy is refreshed and the link to it is not reported
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(report.Refreshed, codexGate) || len(report.Skipped) != 0 {
		t.Fatalf("report = %+v, want %s refreshed and nothing skipped", report, codexGate)
	}
	if info, err := os.Lstat(claudeGate); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("claude link replaced: %v err=%v", info, err)
	}
}

func TestPlanHookRefreshJudgesLinksAsTheRefreshLeavesThem(t *testing.T) {
	cases := map[string]func(t *testing.T, root string){
		// git-guard.sh links to a stale rtk-guard.sh: refreshed, it still holds
		// rtk-guard's script, so the link stays out of date.
		"link to another refreshed script": func(t *testing.T, root string) {
			hooks := claudeHooksDir(root)
			writeTestFile(t, filepath.Join(hooks, "rtk-guard.sh"), "#!/bin/bash\n# an older release\n", 0o755)
			gitGuard := filepath.Join(hooks, "git-guard.sh")
			if err := os.Remove(gitGuard); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("rtk-guard.sh", gitGuard); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
		},
		// The Claude gate links to a Codex gate the refresh creates, in a
		// hooks directory it creates too.
		"dangling link into a created directory": func(t *testing.T, root string) {
			if err := os.RemoveAll(codexHooksDir(root)); err != nil {
				t.Fatal(err)
			}
			claudeGate := filepath.Join(claudeHooksDir(root), "enforce-init.sh")
			if err := os.Remove(claudeGate); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join("..", "..", ".codex", "hooks", "enforce-init.sh"), claudeGate); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
		},
		// The Claude gate links to a hard link of a stale Codex gate: the
		// refresh replaces the Codex entry, so the hard link keeps old bytes.
		"link to a hard link of a refreshed script": func(t *testing.T, root string) {
			codexGate := filepath.Join(codexHooksDir(root), "enforce-init.sh")
			writeTestFile(t, codexGate, "#!/bin/bash\nexit 2\n", 0o755)
			shared := filepath.Join(root, "shared-gate.sh")
			if err := os.Link(codexGate, shared); err != nil {
				t.Skipf("hard links unavailable: %v", err)
			}
			claudeGate := filepath.Join(claudeHooksDir(root), "enforce-init.sh")
			if err := os.Remove(claudeGate); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(shared, claudeGate); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
		},
		// The Codex hooks directory links to the Claude one, which is missing:
		// the refresh creates the Claude scripts the Codex ones lead to.
		"hooks directory linked to a missing one": func(t *testing.T, root string) {
			if err := os.RemoveAll(codexHooksDir(root)); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join("..", ".claude", "hooks"), codexHooksDir(root)); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			if err := os.RemoveAll(claudeHooksDir(root)); err != nil {
				t.Fatal(err)
			}
		},
		// The Claude gate links to a Codex gate the refresh creates.
		"dangling link to a created script": func(t *testing.T, root string) {
			codexGate := filepath.Join(codexHooksDir(root), "enforce-init.sh")
			if err := os.Remove(codexGate); err != nil {
				t.Fatal(err)
			}
			claudeGate := filepath.Join(claudeHooksDir(root), "enforce-init.sh")
			if err := os.Remove(claudeGate); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join("..", "..", ".codex", "hooks", "enforce-init.sh"), claudeGate); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
		},
	}
	for name, arrange := range cases {
		t.Run(name, func(t *testing.T) {
			// GIVEN Claude and Codex installs arranged as named
			root := t.TempDir()
			if err := WriteClaudeSettingsWithOptions(root, nil, ConfirmOptions{AutoConfirm: true}); err != nil {
				t.Fatal(err)
			}
			if err := WriteCodexProjectHooksWithOptions(root, nil, ConfirmOptions{AutoConfirm: true}); err != nil {
				t.Fatal(err)
			}
			arrange(t, root)

			// WHEN planning, then refreshing
			plan, err := PlanHookRefresh(root)
			if err != nil {
				t.Fatal(err)
			}
			report, err := RefreshInstalledHooks(root)
			if err != nil {
				t.Fatal(err)
			}

			// THEN the plan names what the refresh writes and leaves out of date
			if !slices.Equal(plan.Refreshed, report.Refreshed) || !slices.Equal(plan.Skipped, report.Skipped) || len(report.Pending) != 0 {
				t.Fatalf("plan = %+v, refresh = %+v", plan, report)
			}
		})
	}
}

func TestRefreshInstalledHooksSkipsSymlinkedScript(t *testing.T) {
	// GIVEN a Claude install whose session-context.sh links to a user script
	root := t.TempDir()
	if err := WriteClaudeSettingsWithOptions(root, nil, ConfirmOptions{AutoConfirm: true}); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "my-context.sh")
	writeTestFile(t, target, "#!/bin/bash\n# mine\n", 0o755)
	link := filepath.Join(claudeHooksDir(root), "session-context.sh")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	before := treeSnapshot(t, root)

	// WHEN refreshing
	report, err := RefreshInstalledHooks(root)

	// THEN the link and its target are left alone and the link is named
	if err != nil {
		t.Fatal(err)
	}
	if !report.Installed || !slices.Equal(report.Skipped, []string{link}) || len(report.Refreshed) != 0 {
		t.Fatalf("report = %+v, want %s skipped and nothing refreshed", report, link)
	}
	assertSnapshotUnchanged(t, root, before)
	if readFile(t, target) != "#!/bin/bash\n# mine\n" {
		t.Fatal("symlink target was written")
	}
}
