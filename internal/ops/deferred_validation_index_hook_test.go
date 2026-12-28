package ops

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/pairingindex"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// installRecordingIndexHooks installs the managed index hooks in root with a
// coordinator that records each request and fails, as a refresh can. It
// returns the record. Not for parallel tests: the coordinator seam is global.
func installRecordingIndexHooks(t *testing.T, root string) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "coordinator.log")
	coordinator := testhelpers.WriteShellStub(t, filepath.Join(dir, "coordinator"),
		fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >> %s\nexit 1\n", testhelpers.ShellArg(filepath.ToSlash(log))))
	t.Cleanup(pairingindex.SetIndexBinaryForTest(coordinator))
	if _, err := pairingindex.InstallActivation(pairingindex.InstallActivationOptions{RepoRoot: root, EnableStacklit: true}); err != nil {
		t.Fatalf("InstallActivation() error = %v", err)
	}
	return log
}

// tryGit runs git in root with an explicit environment, so no Git variable of
// the caller redirects the repository or its hooks. The recording coordinator
// fails and Git may return that, so callers check the effect, not the status.
func tryGit(t *testing.T, root string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
	_ = cmd.Run()
}

func readRecord(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(content)
}

// A lane checkout must not wait for, or fail with, an index refresh of the
// main checkout (DEV-1298): Git returns the post-checkout hook's status.
func TestDeferredValidationLanesRunNoIndexRefresh(t *testing.T) {
	testhelpers.IsolateGitEnv(t)
	f := newDVFixture(t, map[string]string{"value.txt": "ok\n"})
	f.merge("task-1", map[string]string{"a.txt": "a\n"}, dvCommand(dvCheckValue, 60), dvCommand("test -f a.txt", 60))
	log := installRecordingIndexHooks(t, f.root)

	batch := onlyBatch(t, f.run(false))
	if batch.Status != models.DeferredValidationBatchPassed || len(batch.Results) != 2 {
		t.Errorf("batch = %#v, want two passed results", batch)
	}
	if got := readRecord(t, log); got != "" {
		t.Errorf("lanes asked for index refreshes:\n%s", got)
	}

	// The hooks are live: the main checkout still asks for a refresh.
	if err := os.RemoveAll(log); err != nil {
		t.Fatal(err)
	}
	tryGit(t, f.root, "checkout", "-b", "ordinary")
	if got := readRecord(t, log); !strings.Contains(got, "--trigger post-checkout") {
		t.Fatalf("ordinary checkout asked for %q, want a post-checkout refresh", got)
	}
}

// The dispatcher and the runner must agree on what a lane is.
func TestIndexHooksExemptExactlyTheDeferredValidationLanes(t *testing.T) {
	testhelpers.IsolateGitEnv(t)
	f := newDVFixture(t, map[string]string{"value.txt": "ok\n"})
	log := installRecordingIndexHooks(t, f.root)
	lanes := deferredValidationDir(f.root)
	for _, dir := range []string{
		filepath.Join(lanes, "worktree"),
		filepath.Join(lanes, "worktree-1"),
		filepath.Join(lanes, "worktree-19"),
		filepath.Join(lanes, "worktree-0"),
		filepath.Join(lanes, "worktree-01"),
		filepath.Join(lanes, "worktree-1a"),
		filepath.Join(lanes, "worktree-backup"),
		filepath.Join(deferredValidationDir(filepath.Join(f.root, "sandbox")), "worktree-2"),
	} {
		if err := os.RemoveAll(log); err != nil {
			t.Fatal(err)
		}
		tryGit(t, f.root, "worktree", "add", "--detach", dir)
		if _, err := os.Stat(filepath.Join(dir, "value.txt")); err != nil {
			t.Fatalf("worktree %s was not checked out: %v", dir, err)
		}
		exempt := readRecord(t, log) == ""
		if lane := IsDeferredValidationLane(f.root, dir); exempt != lane {
			t.Errorf("%s: hook exempt = %t, IsDeferredValidationLane = %t", dir, exempt, lane)
		}
	}
}
