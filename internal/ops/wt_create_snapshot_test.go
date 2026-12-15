package ops

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

func TestProvisionWorktreeEnvFilesReadsStateWhileStateLockHeld(t *testing.T) {
	root := t.TempDir()
	testhelpers.SetupTestGitRepo(t, root)
	commitEnvIgnoreForWorktreeTest(t, root)
	writeRootFileForWorktreeTest(t, root, ".env", "SAFE_FIXTURE=1\n")
	writeRootFileForWorktreeTest(t, root, ".env.local", "WITHHELD_FIXTURE=2\n")
	statePath, _ := testhelpers.SetupLizaDir(t, root)
	restoreLockTimeout := db.SetDefaultLockTimeoutForTest(30 * time.Millisecond)
	defer restoreLockTimeout()
	state := testhelpers.CreateValidState()
	state.Config.AgentEnvDeny = []string{"WITHHELD_FIXTURE"}
	bb := testhelpers.WriteInitialState(t, statePath, state)
	if _, err := git.New(root).CreateWorktree("task-1", "integration"); err != nil {
		t.Fatalf("CreateWorktree() setup error: %v", err)
	}
	worktreeDir := filepath.Join(root, paths.WorktreesDirName, "task-1")

	locked := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unlock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unlock()
	modifyDone := make(chan error, 1)
	go func() {
		modifyDone <- bb.Modify(func(*models.State) error {
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked

	type provisionResult struct {
		warnings []string
	}
	provisionDone := make(chan provisionResult, 1)
	go func() {
		warnings := ProvisionWorktreeEnvFiles(root, worktreeDir)
		provisionDone <- provisionResult{warnings: warnings}
	}()

	var result provisionResult
	select {
	case result = <-provisionDone:
	case <-time.After(5 * time.Second):
		unlock()
		t.Fatal("ProvisionWorktreeEnvFiles waited for the held state lock")
	}
	if len(result.warnings) != 1 || !strings.Contains(result.warnings[0], "WITHHELD_FIXTURE") {
		t.Fatalf("ProvisionWorktreeEnvFiles warnings = %v, want withheld-name warning", result.warnings)
	}
	assertWorktreeFileExists(t, worktreeDir, ".env")
	assertWorktreeFileMissing(t, worktreeDir, ".env.local")

	unlock()
	if err := <-modifyDone; err != nil {
		t.Fatalf("state lock holder Modify() error: %v", err)
	}
}

func TestProvisionWorktreeEnvFilesFailsClosedWhenStateUnreadable(t *testing.T) {
	root := t.TempDir()
	testhelpers.SetupTestGitRepo(t, root)
	commitEnvIgnoreForWorktreeTest(t, root)
	writeRootFileForWorktreeTest(t, root, ".env", "SAFE_FIXTURE=1\n")
	statePath, _ := testhelpers.SetupLizaDir(t, root)
	if err := os.WriteFile(statePath, []byte("not: [valid"), 0o600); err != nil {
		t.Fatalf("write malformed state fixture: %v", err)
	}
	if _, err := git.New(root).CreateWorktree("task-1", "integration"); err != nil {
		t.Fatalf("CreateWorktree() setup error: %v", err)
	}
	worktreeDir := filepath.Join(root, paths.WorktreesDirName, "task-1")

	warnings := ProvisionWorktreeEnvFiles(root, worktreeDir)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "no env file copied") {
		t.Fatalf("ProvisionWorktreeEnvFiles warnings = %v, want fail-closed state-read warning", warnings)
	}
	assertWorktreeFileMissing(t, worktreeDir, ".env")
}
