package commands

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/jsonout"
	"github.com/liza-mas/liza/internal/pairingindex"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// preCommitStub writes a fake pre-commit that records its arguments, leaves a
// ran-here file in its working directory and exits with code, and points init's lookup at it.
func preCommitStub(t *testing.T, code string) (record string) {
	t.Helper()
	dir := t.TempDir()
	record = filepath.Join(dir, "calls")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + filepath.ToSlash(record) + "'\n: > ran-here\necho 'stub output'\nexit " + code + "\n"
	bin := testhelpers.WriteShellStub(t, filepath.Join(dir, "pre-commit"), script)
	t.Cleanup(SetInitPreCommitLookPathForTest(func(string) (string, error) { return bin, nil }))
	return record
}

const wantPreCommitArgs = "install --hook-type pre-commit --allow-missing-config"

// isolateGitConfig keeps the developer's global and system git config, a global
// core.hooksPath above all, out of the test.
func isolateGitConfig(t *testing.T) {
	t.Helper()
	empty := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", empty)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func repoWithPreCommitConfig(t *testing.T) string {
	t.Helper()
	isolateGitConfig(t)
	root := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(root, preCommitConfigFileName), []byte("repos: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestInstallPairingPreCommitRunsInstallInTheRepo(t *testing.T) {
	record := preCommitStub(t, "0")
	root := repoWithPreCommitConfig(t)
	report := &jsonout.Report{}

	stderr, _ := captureStderrForTest(func() error { installPairingPreCommit(root, report); return nil })

	calls, err := os.ReadFile(record)
	if err != nil {
		t.Fatalf("pre-commit was not run: %v", err)
	}
	if !strings.Contains(stderr, "stub output") {
		t.Fatalf("stderr = %q, want the install output telling where the hook went", stderr)
	}
	if args := strings.TrimSpace(string(calls)); args != wantPreCommitArgs {
		t.Fatalf("pre-commit args = %q, want %q", args, wantPreCommitArgs)
	}
	if _, err := os.Stat(filepath.Join(root, "ran-here")); err != nil {
		t.Fatalf("pre-commit did not run in the repo root: %v", err)
	}
	if len(report.Checks) != 0 {
		t.Fatalf("unexpected checks: %+v", report.Checks)
	}
}

func TestInstallPairingPreCommitSkipsRepoWithoutConfig(t *testing.T) {
	record := preCommitStub(t, "0")
	report := &jsonout.Report{}

	isolateGitConfig(t)
	installPairingPreCommit(t.TempDir(), report)
	installPairingPreCommit("", report)

	if _, err := os.Stat(record); !os.IsNotExist(err) {
		t.Fatalf("pre-commit ran for a repo without %s", preCommitConfigFileName)
	}
	if len(report.Checks) != 0 {
		t.Fatalf("unexpected checks: %+v", report.Checks)
	}
}

func TestInstallPairingPreCommitSkippedWhenOptedOut(t *testing.T) {
	record := preCommitStub(t, "0")
	root := repoWithPreCommitConfig(t)
	t.Setenv(EnvSkipPreCommitHook, "1")
	report := &jsonout.Report{}

	stderr, _ := captureStderrForTest(func() error { installPairingPreCommit(root, report); return nil })

	if _, err := os.Stat(record); !os.IsNotExist(err) {
		t.Fatalf("pre-commit ran although %s is set", EnvSkipPreCommitHook)
	}
	if len(report.Checks) != 0 || stderr != "" {
		t.Fatalf("checks = %+v, stderr = %q, want neither when opted out", report.Checks, stderr)
	}
}

func TestInstallPairingPreCommitWarnsWhenToolIsMissing(t *testing.T) {
	t.Cleanup(SetInitPreCommitLookPathForTest(func(string) (string, error) { return "", errors.New("not found") }))
	report := &jsonout.Report{}

	installPairingPreCommit(repoWithPreCommitConfig(t), report)

	if len(report.Checks) != 1 || report.Checks[0].Status != jsonout.CheckFailed ||
		!strings.Contains(report.Checks[0].Message, "pre-commit is not on PATH") {
		t.Fatalf("checks = %+v, want one failed check naming the missing tool", report.Checks)
	}
}

func TestInstallPairingPreCommitWarnsWithInstallOutputOnFailure(t *testing.T) {
	preCommitStub(t, "3")
	report := &jsonout.Report{}

	installPairingPreCommit(repoWithPreCommitConfig(t), report)

	if len(report.Checks) != 1 || !strings.Contains(report.Checks[0].Message, "exited 3: stub output") {
		t.Fatalf("checks = %+v, want one failed check carrying the exit code and output", report.Checks)
	}
}

func TestInstallPairingPreCommitWarnsWithoutInstallingUnderCoreHooksPath(t *testing.T) {
	record := preCommitStub(t, "0")
	root := repoWithPreCommitConfig(t)
	if out, err := exec.Command("git", "-C", root, "config", "core.hooksPath", ".husky").CombinedOutput(); err != nil {
		t.Fatalf("git config: %v: %s", err, out)
	}
	report := &jsonout.Report{}

	stderr, _ := captureStderrForTest(func() error { installPairingPreCommit(root, report); return nil })

	if _, err := os.Stat(record); !os.IsNotExist(err) {
		t.Fatal("pre-commit install ran although core.hooksPath is set")
	}
	if len(report.Checks) != 0 {
		t.Fatalf("checks = %+v, want none: core.hooksPath is the user's choice", report.Checks)
	}
	if !strings.Contains(stderr, "core.hooksPath is set to .husky") || strings.Contains(stderr, "unset") {
		t.Fatalf("stderr = %q, want a warning naming core.hooksPath and no hint to unset it", stderr)
	}
}

func TestInitPairingCommandInstallsRepoPreCommit(t *testing.T) {
	testhelpers.RequireSymlinkCapability(t)
	isolateGitConfig(t)
	useTestProviderCatalog(t)
	gitDir := setupGitRepoWithoutPreCommitConfig(t)
	setupGlobalLiza(t)
	if err := os.WriteFile(filepath.Join(gitDir, preCommitConfigFileName), []byte("repos: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	record := preCommitStub(t, "0")
	originalDir, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(originalDir) })
	if err := os.Chdir(gitDir); err != nil {
		t.Fatal(err)
	}

	if err := InitPairingCommand(InitPairingParams{Agents: []string{"qwen"}}); err != nil {
		t.Fatalf("InitPairingCommand() error = %v", err)
	}

	calls, err := os.ReadFile(record)
	if err != nil || strings.TrimSpace(string(calls)) != wantPreCommitArgs {
		t.Fatalf("pairing init did not run %q: calls=%q err=%v", wantPreCommitArgs, calls, err)
	}
}

// Whether a custom hook runs pre-commit cannot be read from its text (comments,
// echo, quoting), so init always warns under core.hooksPath, worded to hold
// either way.
func TestInstallPairingPreCommitWarnsUnderCoreHooksPathWhateverTheCustomHook(t *testing.T) {
	record := preCommitStub(t, "0")
	root := repoWithPreCommitConfig(t)
	if out, err := exec.Command("git", "-C", root, "config", "core.hooksPath", ".husky").CombinedOutput(); err != nil {
		t.Fatalf("git config: %v: %s", err, out)
	}
	if err := os.MkdirAll(filepath.Join(root, ".husky"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".husky", "pre-commit"), []byte("#!/bin/sh\npre-commit run\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	report := &jsonout.Report{}

	stderr, _ := captureStderrForTest(func() error { installPairingPreCommit(root, report); return nil })

	if _, err := os.Stat(record); !os.IsNotExist(err) {
		t.Fatal("pre-commit install ran although core.hooksPath is set")
	}
	if len(report.Checks) != 0 || !strings.Contains(stderr, "core.hooksPath is set to .husky") ||
		!strings.Contains(stderr, "unless the pre-commit hook") {
		t.Fatalf("checks = %+v, stderr = %q, want no check and the conditional warning", report.Checks, stderr)
	}
}

// TestInstallPairingPreCommitWithRealToolKeepsIndexHooks runs the real
// pre-commit, when the host has it, to pin what the stubs cannot: the install
// leaves a managed post-* index hook alone and keeps an existing pre-commit
// hook running as pre-commit.legacy.
func TestInstallPairingPreCommitWithRealToolKeepsIndexHooks(t *testing.T) {
	if _, err := exec.LookPath("pre-commit"); err != nil {
		t.Skip("pre-commit is not installed on this host")
	}
	t.Cleanup(SetInitPreCommitLookPathForTest(exec.LookPath))
	t.Setenv("PRE_COMMIT_HOME", t.TempDir())
	root := repoWithPreCommitConfig(t)
	out, err := exec.Command("git", "-C", root, "rev-parse", "--absolute-git-dir").Output()
	if err != nil {
		t.Fatalf("git rev-parse: %v", err)
	}
	hooks := filepath.Join(strings.TrimSpace(string(out)), "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	indexHook := "#!/bin/sh\n" + pairingindex.ManagedHookMarker + "\nexit 0\n"
	if err := os.WriteFile(filepath.Join(hooks, "post-commit"), []byte(indexHook), 0o755); err != nil {
		t.Fatal(err)
	}
	userHook := "#!/bin/sh\necho user hook\n"
	if err := os.WriteFile(filepath.Join(hooks, "pre-commit"), []byte(userHook), 0o755); err != nil {
		t.Fatal(err)
	}
	report := &jsonout.Report{}

	installPairingPreCommit(root, report)

	if len(report.Checks) != 0 {
		t.Fatalf("unexpected checks: %+v", report.Checks)
	}
	if got, _ := os.ReadFile(filepath.Join(hooks, "post-commit")); string(got) != indexHook {
		t.Fatalf("post-commit index hook changed: %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(hooks, "pre-commit.legacy")); string(got) != userHook {
		t.Fatalf("pre-commit.legacy = %q, want the user's hook", got)
	}
	if got, _ := os.ReadFile(filepath.Join(hooks, "pre-commit")); !strings.Contains(string(got), "hook-impl") {
		t.Fatalf("pre-commit hook was not written by pre-commit install: %q", got)
	}
}

// TestInstallPairingPreCommitWithRealToolKeepsBothHooksOnCollision pins, with
// the real installer when the host has it, that an unmanaged hook mentioning
// hook-impl beside an existing pre-commit.legacy survives with it byte for byte.
func TestInstallPairingPreCommitWithRealToolKeepsBothHooksOnCollision(t *testing.T) {
	if _, err := exec.LookPath("pre-commit"); err != nil {
		t.Skip("pre-commit is not installed on this host")
	}
	t.Cleanup(SetInitPreCommitLookPathForTest(exec.LookPath))
	t.Setenv("PRE_COMMIT_HOME", t.TempDir())
	root := repoWithPreCommitConfig(t)
	hooks := filepath.Join(root, ".git", "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	active, legacy := "#!/bin/sh\n# hook-impl\necho active\n", "#!/bin/sh\necho legacy\n"
	if err := os.WriteFile(filepath.Join(hooks, "pre-commit"), []byte(active), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooks, "pre-commit.legacy"), []byte(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	report := &jsonout.Report{}

	installPairingPreCommit(root, report)

	if len(report.Checks) != 1 {
		t.Fatalf("checks = %+v, want one collision check", report.Checks)
	}
	for name, want := range map[string]string{"pre-commit": active, "pre-commit.legacy": legacy} {
		if got, _ := os.ReadFile(filepath.Join(hooks, name)); string(got) != want {
			t.Fatalf("%s changed: %q", name, got)
		}
	}
}

// TestInstallPairingPreCommitWithRealToolReinitKeepsMigrationMode pins, with
// the real installer, that a re-init of a clone installed in migration mode
// (pre-commit's hook in front of the user's pre-commit.legacy) reports nothing
// and changes neither file: the header check matches the real template.
func TestInstallPairingPreCommitWithRealToolReinitKeepsMigrationMode(t *testing.T) {
	if _, err := exec.LookPath("pre-commit"); err != nil {
		t.Skip("pre-commit is not installed on this host")
	}
	t.Cleanup(SetInitPreCommitLookPathForTest(exec.LookPath))
	t.Setenv("PRE_COMMIT_HOME", t.TempDir())
	root := repoWithPreCommitConfig(t)
	hooks := filepath.Join(root, ".git", "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	userHook := "#!/bin/sh\necho user hook\n"
	if err := os.WriteFile(filepath.Join(hooks, "pre-commit"), []byte(userHook), 0o755); err != nil {
		t.Fatal(err)
	}
	first := &jsonout.Report{}
	installPairingPreCommit(root, first)
	if len(first.Checks) != 0 {
		t.Fatalf("first init checks = %+v, want none", first.Checks)
	}
	managed, err := os.ReadFile(filepath.Join(hooks, "pre-commit"))
	if err != nil {
		t.Fatal(err)
	}
	second := &jsonout.Report{}

	installPairingPreCommit(root, second)

	if len(second.Checks) != 0 {
		t.Fatalf("re-init checks = %+v, want none", second.Checks)
	}
	if got, _ := os.ReadFile(filepath.Join(hooks, "pre-commit.legacy")); string(got) != userHook {
		t.Fatalf("pre-commit.legacy = %q, want the user's hook", got)
	}
	if got, _ := os.ReadFile(filepath.Join(hooks, "pre-commit")); string(got) != string(managed) {
		t.Fatalf("the managed hook changed on re-init: %q", got)
	}
}

// A hook under core.hooksPath may run pre-commit from its own virtualenv and
// need none on PATH: nothing is installed there, so a missing tool is no check.
func TestInstallPairingPreCommitReportsNoMissingToolUnderCoreHooksPath(t *testing.T) {
	t.Cleanup(SetInitPreCommitLookPathForTest(func(string) (string, error) { return "", errors.New("not found") }))
	root := repoWithPreCommitConfig(t)
	if out, err := exec.Command("git", "-C", root, "config", "core.hooksPath", ".husky").CombinedOutput(); err != nil {
		t.Fatalf("git config: %v: %s", err, out)
	}
	if err := os.MkdirAll(filepath.Join(root, ".husky"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".husky", "pre-commit"), []byte("#!/bin/sh\n.venv/bin/pre-commit run\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	report := &jsonout.Report{}

	stderr, _ := captureStderrForTest(func() error { installPairingPreCommit(root, report); return nil })

	if len(report.Checks) != 0 || !strings.Contains(stderr, "core.hooksPath is set to .husky") {
		t.Fatalf("checks = %+v, stderr = %q, want no check and the core.hooksPath warning", report.Checks, stderr)
	}
}

// A hooks directory that is a link is shared beyond this clone: pre-commit
// would write through it and replace the hook every sharing clone runs.
func TestInstallPairingPreCommitWarnsWithoutInstallingThroughLinkedHooksDir(t *testing.T) {
	testhelpers.RequireSymlinkCapability(t)
	record := preCommitStub(t, "0")
	shared := t.TempDir()
	sharedHook := "#!/bin/sh\necho shared hook\n"
	if err := os.WriteFile(filepath.Join(shared, "pre-commit"), []byte(sharedHook), 0o755); err != nil {
		t.Fatal(err)
	}
	var roots []string
	for range 2 {
		root := repoWithPreCommitConfig(t)
		hooks := filepath.Join(root, ".git", "hooks")
		if err := os.RemoveAll(hooks); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(shared, hooks); err != nil {
			t.Fatal(err)
		}
		roots = append(roots, root)
	}
	report := &jsonout.Report{}

	stderr, _ := captureStderrForTest(func() error { installPairingPreCommit(roots[0], report); return nil })

	if _, err := os.Stat(record); !os.IsNotExist(err) {
		t.Fatal("pre-commit install ran through a linked hooks directory")
	}
	if len(report.Checks) != 0 || !strings.Contains(stderr, "is a link") {
		t.Fatalf("checks = %+v, stderr = %q, want no check and a warning naming the link", report.Checks, stderr)
	}
	if got, _ := os.ReadFile(filepath.Join(roots[1], ".git", "hooks", "pre-commit")); string(got) != sharedHook {
		t.Fatalf("the other clone's hook changed: %q", got)
	}
}

func TestInstallPairingPreCommitRunsFromLinkedWorktree(t *testing.T) {
	record := preCommitStub(t, "0")
	root := repoWithPreCommitConfig(t)
	worktree := filepath.Join(t.TempDir(), "wt")
	for _, args := range [][]string{
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init"},
		{"worktree", "add", "-q", worktree},
	} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(worktree, preCommitConfigFileName), []byte("repos: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	report := &jsonout.Report{}

	installPairingPreCommit(worktree, report)

	if calls, err := os.ReadFile(record); err != nil || strings.TrimSpace(string(calls)) != wantPreCommitArgs {
		t.Fatalf("install did not run from the linked worktree: calls=%q err=%v", calls, err)
	}
	if len(report.Checks) != 0 {
		t.Fatalf("unexpected checks: %+v", report.Checks)
	}
}

// pre-commit moves an unmanaged hook to pre-commit.legacy, over any file
// already there: init reports the collision and changes neither file.
func TestInstallPairingPreCommitReportsLegacyCollision(t *testing.T) {
	record := preCommitMovingStub(t)
	root := repoWithPreCommitConfig(t)
	hooks := filepath.Join(root, ".git", "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	active, legacy := "#!/bin/sh\n# not hook-impl\necho active\n", "#!/bin/sh\necho legacy\n"
	if err := os.WriteFile(filepath.Join(hooks, "pre-commit"), []byte(active), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooks, "pre-commit.legacy"), []byte(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	report := &jsonout.Report{}

	installPairingPreCommit(root, report)

	if len(report.Checks) != 1 || report.Checks[0].Status != jsonout.CheckFailed ||
		!strings.Contains(report.Checks[0].Message, "pre-commit.legacy") {
		t.Fatalf("checks = %+v, want one failed check naming pre-commit.legacy", report.Checks)
	}
	for name, want := range map[string]string{"pre-commit": active, "pre-commit.legacy": legacy} {
		if got, _ := os.ReadFile(filepath.Join(hooks, name)); string(got) != want {
			t.Fatalf("%s changed: %q", name, got)
		}
	}
	if _, err := os.Stat(record); !os.IsNotExist(err) {
		t.Fatal("pre-commit install ran although pre-commit.legacy exists")
	}
}

// A re-init over pre-commit's own hook leaves both files alone and reports nothing.
func TestInstallPairingPreCommitKeepsLegacyBesideManagedHook(t *testing.T) {
	record := preCommitMovingStub(t)
	root := repoWithPreCommitConfig(t)
	hooks := filepath.Join(root, ".git", "hooks")
	legacy := "#!/bin/sh\necho legacy\n"
	if err := os.WriteFile(filepath.Join(hooks, "pre-commit"), []byte(stubManagedHook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooks, "pre-commit.legacy"), []byte(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	report := &jsonout.Report{}

	installPairingPreCommit(root, report)

	if len(report.Checks) != 0 {
		t.Fatalf("unexpected checks: %+v", report.Checks)
	}
	if got, _ := os.ReadFile(filepath.Join(hooks, "pre-commit.legacy")); string(got) != legacy {
		t.Fatalf("pre-commit.legacy changed: %q", got)
	}
	if _, err := os.Stat(record); !os.IsNotExist(err) {
		t.Fatal("pre-commit install ran although pre-commit.legacy exists")
	}
}

// pre-commit on Windows writes its hook in text mode, so with CRLF endings:
// that is still its own hook in migration mode, not a collision.
func TestInstallPairingPreCommitKeepsLegacyBesideCRLFManagedHook(t *testing.T) {
	record := preCommitMovingStub(t)
	root := repoWithPreCommitConfig(t)
	hooks := filepath.Join(root, ".git", "hooks")
	managed := strings.ReplaceAll(stubManagedHook, "\n", "\r\n")
	if err := os.WriteFile(filepath.Join(hooks, "pre-commit"), []byte(managed), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooks, "pre-commit.legacy"), []byte("#!/bin/sh\necho legacy\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	report := &jsonout.Report{}

	installPairingPreCommit(root, report)

	if len(report.Checks) != 0 {
		t.Fatalf("unexpected checks: %+v", report.Checks)
	}
	if _, err := os.Stat(record); !os.IsNotExist(err) {
		t.Fatal("pre-commit install ran although pre-commit.legacy exists")
	}
}

// Git ignores a hook without the executable bit (outside Windows), so pre-commit's
// own hook in that state runs neither it nor the legacy file: a check, no install.
func TestInstallPairingPreCommitReportsNonExecutableManagedHook(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Git for Windows ignores the executable bit")
	}
	record := preCommitMovingStub(t)
	root := repoWithPreCommitConfig(t)
	hooks := filepath.Join(root, ".git", "hooks")
	legacy := "#!/bin/sh\necho legacy\n"
	if err := os.WriteFile(filepath.Join(hooks, "pre-commit"), []byte(stubManagedHook), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooks, "pre-commit.legacy"), []byte(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	report := &jsonout.Report{}

	installPairingPreCommit(root, report)

	if len(report.Checks) != 1 || report.Checks[0].Status != jsonout.CheckFailed ||
		!strings.Contains(report.Checks[0].Message, "not executable") {
		t.Fatalf("checks = %+v, want one failed check naming the missing executable bit", report.Checks)
	}
	if _, err := os.Stat(record); !os.IsNotExist(err) {
		t.Fatal("pre-commit install ran although pre-commit.legacy exists")
	}
	for name, want := range map[string]string{"pre-commit": stubManagedHook, "pre-commit.legacy": legacy} {
		if got, _ := os.ReadFile(filepath.Join(hooks, name)); string(got) != want {
			t.Fatalf("%s changed: %q", name, got)
		}
	}
}

// Git runs a hook only when the current user may execute it, as access(X_OK)
// says: mode 0655 leaves the owner without the bit, so Git ignores the hook
// although group and others have it.
func TestInstallPairingPreCommitReportsManagedHookOwnerCannotExecute(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Git for Windows ignores the executable bit")
	}
	if os.Geteuid() == 0 {
		t.Skip("root passes access(X_OK) when any execute bit is set, as Git does")
	}
	record := preCommitMovingStub(t)
	root := repoWithPreCommitConfig(t)
	hooks := filepath.Join(root, ".git", "hooks")
	legacy := "#!/bin/sh\necho legacy\n"
	hook := filepath.Join(hooks, "pre-commit")
	if err := os.WriteFile(hook, []byte(stubManagedHook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(hook, 0o655); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooks, "pre-commit.legacy"), []byte(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	report := &jsonout.Report{}

	installPairingPreCommit(root, report)

	if len(report.Checks) != 1 || !strings.Contains(report.Checks[0].Message, "not executable") {
		t.Fatalf("checks = %+v, want one check naming the hook Git will not run", report.Checks)
	}
	if _, err := os.Stat(record); !os.IsNotExist(err) {
		t.Fatal("pre-commit install ran although pre-commit.legacy exists")
	}
	for name, want := range map[string]string{"pre-commit": stubManagedHook, "pre-commit.legacy": legacy} {
		if got, _ := os.ReadFile(filepath.Join(hooks, name)); string(got) != want {
			t.Fatalf("%s changed: %q", name, got)
		}
	}
}

// stubManagedHook carries the header of the hook pre-commit generates.
const stubManagedHook = "#!/usr/bin/env bash\n# File generated by pre-commit: https://pre-commit.com\n# ID: 138fd403232d2ddd5efb44317e38bf03\n"

// preCommitMovingStub stands in for pre-commit install's file moves, recording
// each call: a hook that is not its own goes to pre-commit.legacy, replacing
// what is there, so an install that should not have run shows as damage too.
func preCommitMovingStub(t *testing.T) (record string) {
	t.Helper()
	dir := t.TempDir()
	record = filepath.Join(dir, "calls")
	script := "#!/bin/sh\necho called >> '" + filepath.ToSlash(record) + "'\nh=.git/hooks/pre-commit\n" +
		"if [ -e \"$h\" ] && ! grep -q 'File generated by pre-commit' \"$h\"; then mv -f \"$h\" \"$h.legacy\"; fi\n" +
		"printf '#!/usr/bin/env bash\\n# File generated by pre-commit: https://pre-commit.com\\n' > \"$h\"\n"
	bin := testhelpers.WriteShellStub(t, filepath.Join(dir, "pre-commit"), script)
	t.Cleanup(SetInitPreCommitLookPathForTest(func(string) (string, error) { return bin, nil }))
	return record
}

// A hook file that is a link to another clone's managed hook: pre-commit
// would take it for its own and write the new script through the link.
func TestInstallPairingPreCommitWarnsWithoutInstallingThroughLinkedHookFile(t *testing.T) {
	testhelpers.RequireSymlinkCapability(t)
	record := preCommitStub(t, "0")
	other := filepath.Join(t.TempDir(), "pre-commit")
	if err := os.WriteFile(other, []byte(stubManagedHook), 0o755); err != nil {
		t.Fatal(err)
	}
	root := repoWithPreCommitConfig(t)
	hooks := filepath.Join(root, ".git", "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(hooks, "pre-commit")); err != nil {
		t.Fatal(err)
	}
	report := &jsonout.Report{}

	stderr, _ := captureStderrForTest(func() error { installPairingPreCommit(root, report); return nil })

	if _, err := os.Stat(record); !os.IsNotExist(err) {
		t.Fatal("pre-commit install ran through a linked hook file")
	}
	if len(report.Checks) != 0 || !strings.Contains(stderr, "is a link") {
		t.Fatalf("checks = %+v, stderr = %q, want no check and a warning naming the link", report.Checks, stderr)
	}
	if got, _ := os.ReadFile(other); string(got) != stubManagedHook {
		t.Fatalf("the linked hook changed: %q", got)
	}
}
