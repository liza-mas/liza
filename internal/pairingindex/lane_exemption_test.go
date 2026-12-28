package pairingindex

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// laneHookFixture is a repository with one code commit, the managed hooks
// installed and a coordinator that only records what each hook asked for.
type laneHookFixture struct {
	t    *testing.T
	repo string
	home string
	log  string
}

func newLaneHookFixture(t *testing.T) *laneHookFixture {
	t.Helper()
	testhelpers.IsolateGitEnv(t)
	f := &laneHookFixture{t: t, repo: t.TempDir(), home: t.TempDir(), log: filepath.Join(t.TempDir(), "coordinator.log")}
	f.git("init")
	f.git("config", "user.name", "Test")
	f.git("config", "user.email", "test@example.com")
	writeFile(t, filepath.Join(f.repo, "main.go"), "package main\n", 0o644)
	f.git("add", "main.go")
	f.git("commit", "-m", "feat: base")

	useFakeCoordinator(t)
	result, err := InstallLifecycleHooks(InstallHooksOptions{RepoRoot: f.repo})
	if err != nil {
		t.Fatalf("InstallLifecycleHooks() error = %v", err)
	}
	writeFile(t, filepath.Join(result.HooksDir, scriptName()), "#!/bin/sh\nexit 0\n", 0o755)
	return f
}

// run executes cmd in dir with the coordinator's log wired in. The environment
// is explicit: a Git variable of the caller could redirect the repository or
// its hooks, and a failure prints the command's output.
func (f *laneHookFixture) run(dir string, cmd *exec.Cmd) {
	f.t.Helper()
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + f.home, "LIZA_TEST_COORDINATOR_LOG=" + filepath.ToSlash(f.log)}
	if output, err := cmd.CombinedOutput(); err != nil {
		f.t.Fatalf("%s in %s failed: %v\n%s", strings.Join(cmd.Args, " "), dir, err, output)
	}
}

func (f *laneHookFixture) git(args ...string) {
	f.t.Helper()
	f.run(f.repo, exec.Command("git", args...))
}

// addWorktree checks a linked worktree out at dir, which fires post-checkout,
// then runs every managed hook there.
func (f *laneHookFixture) addWorktree(dir string) {
	f.t.Helper()
	f.git("worktree", "add", "--detach", dir)
	for _, hook := range DefaultLifecycleHooks() {
		args := []string{}
		if hook == "post-checkout" {
			args = []string{"old", "new", "1"}
		}
		f.run(dir, scriptCommand(f.t, filepath.Join(f.repo, ".git", "hooks", hook), args...))
	}
}

// triggers returns the hooks that asked for a refresh, in order.
func (f *laneHookFixture) triggers() []string {
	f.t.Helper()
	content, err := os.ReadFile(f.log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		f.t.Fatal(err)
	}
	var names []string
	for _, line := range strings.Split(strings.TrimSpace(string(content)), "\n") {
		names = append(names, strings.TrimPrefix(line, RefreshCommandName+" --trigger "))
	}
	return names
}

func laneDir(root string) string {
	return filepath.Join(root, brand.RuntimeValues().ProjectDirName, "deferred-validation")
}

func TestManagedHooksSkipDeferredValidationLanes(t *testing.T) {
	for _, lane := range []string{"worktree", "worktree-1", "worktree-12"} {
		t.Run(lane, func(t *testing.T) {
			f := newLaneHookFixture(t)
			f.addWorktree(filepath.Join(laneDir(f.repo), lane))
			if got := f.triggers(); len(got) != 0 {
				t.Fatalf("hooks in lane %s asked for refreshes %q, want none", lane, got)
			}
		})
	}
}

// Git reports a lane by its physical path, which differs from the installed
// one when the runtime directory is a symlink.
func TestManagedHooksSkipLanesUnderASymlinkedRuntimeDirectory(t *testing.T) {
	f := newLaneHookFixture(t)
	link := filepath.Join(f.repo, brand.RuntimeValues().ProjectDirName)
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	f.addWorktree(filepath.Join(laneDir(f.repo), "worktree-1"))
	if got := f.triggers(); len(got) != 0 {
		t.Fatalf("hooks in a lane under a symlinked runtime directory asked for refreshes %q, want none", got)
	}
}

func TestManagedHooksRefreshInCheckoutsThatOnlyResembleLanes(t *testing.T) {
	want := append([]string{"post-checkout"}, DefaultLifecycleHooks()...)
	tests := map[string]func(root string) string{
		"zero":           func(root string) string { return filepath.Join(laneDir(root), "worktree-0") },
		"leading zero":   func(root string) string { return filepath.Join(laneDir(root), "worktree-01") },
		"mixed suffix":   func(root string) string { return filepath.Join(laneDir(root), "worktree-1a") },
		"word suffix":    func(root string) string { return filepath.Join(laneDir(root), "worktree-backup") },
		"empty suffix":   func(root string) string { return filepath.Join(laneDir(root), "worktree-") },
		"other name":     func(root string) string { return filepath.Join(laneDir(root), "checkout-1") },
		"other parent":   func(root string) string { return filepath.Join(laneDir(filepath.Join(root, "sandbox")), "worktree-2") },
		"no runtime dir": func(root string) string { return filepath.Join(root, "deferred-validation", "worktree") },
	}
	for name, dir := range tests {
		t.Run(name, func(t *testing.T) {
			f := newLaneHookFixture(t)
			// The real lane directory exists, so only the comparison decides.
			if err := os.MkdirAll(laneDir(f.repo), 0o755); err != nil {
				t.Fatal(err)
			}
			f.addWorktree(dir(f.repo))
			if got := f.triggers(); !slices.Equal(got, want) {
				t.Fatalf("refresh triggers = %q, want %q", got, want)
			}
		})
	}
}

func TestManagedHooksRefreshOnOrdinaryHistoryChanges(t *testing.T) {
	f := newLaneHookFixture(t)
	if err := os.MkdirAll(laneDir(f.repo), 0o755); err != nil {
		t.Fatal(err)
	}
	f.git("checkout", "-b", "topic")
	writeFile(t, filepath.Join(f.repo, "topic.go"), "package main\n", 0o644)
	f.git("add", "topic.go")
	f.git("commit", "-m", "feat: topic")
	f.git("checkout", "-")
	f.git("merge", "--no-ff", "--no-edit", "topic")

	want := []string{"post-checkout", "post-commit", "post-checkout", "post-merge"}
	if got := f.triggers(); !slices.Equal(got, want) {
		t.Fatalf("refresh triggers = %q, want %q", got, want)
	}
}

// The dispatcher names its installation's lane directory, so one rendered for
// another root exempts the wrong directory and must be repaired.
func TestCheckActivationReportsDispatcherOfAnotherRoot(t *testing.T) {
	testhelpers.IsolateGitEnv(t)
	repo, other := initGitRepo(t), initGitRepo(t)
	for _, root := range []string{repo, other} {
		if _, err := InstallActivation(InstallActivationOptions{RepoRoot: root, EnableStacklit: true}); err != nil {
			t.Fatalf("InstallActivation() error = %v", err)
		}
	}
	opts := InstallActivationOptions{RepoRoot: repo, EnableStacklit: true}
	assertActivationStatus(t, opts, ActivationCurrent)

	dispatcher := filepath.Join(repo, ".git", "hooks", hookDispatcherName())
	writeFile(t, dispatcher, readFile(t, filepath.Join(other, ".git", "hooks", hookDispatcherName())), 0o755)
	assertActivationStatus(t, opts, ActivationDrifted)

	if _, err := InstallActivation(opts); err != nil {
		t.Fatalf("InstallActivation() error = %v", err)
	}
	assertActivationStatus(t, opts, ActivationCurrent)
}
