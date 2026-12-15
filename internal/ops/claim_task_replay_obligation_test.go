package ops

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

func TestFreshClaimRetiresPausedRollbackBeforeFailingSetup(t *testing.T) {
	requirePosixShell(t)
	projectRoot := t.TempDir()
	testhelpers.SetupTestGitRepo(t, projectRoot)
	statePath, _ := testhelpers.SetupLizaDir(t, projectRoot)
	testhelpers.SetupPipelineConfig(t, projectRoot)
	state := testhelpers.CreateValidState()
	registerClaimTaskTestAgents(state)
	countPath := filepath.Join(projectRoot, "setup-count")
	postCmd := fmt.Sprintf("n=$(cat %q 2>/dev/null || echo 0); n=$((n+1)); printf '%%s' \"$n\" > %q; if [ \"$n\" -eq 1 ]; then touch .first-setup; else touch .diagnostic-marker; exit 1; fi", countPath, countPath)
	state.Config.PostWorktreeCmd = &postCmd
	state.Tasks = []models.Task{testhelpers.BuildTaskByStatus("task-1", models.TaskStatusReady, time.Now().UTC())}
	testhelpers.WriteInitialState(t, statePath, state)

	previousHooks := testClaimTaskHooks
	testClaimTaskHooks = &claimTaskTestHooks{beforePhase3Modify: func() {
		if _, err := Pause(projectRoot, "contain", "human"); err != nil {
			t.Errorf("Pause: %v", err)
		}
	}}
	_, firstErr := ClaimTask(projectRoot, "task-1", "coder-1")
	testClaimTaskHooks = previousHooks
	t.Cleanup(func() { testClaimTaskHooks = previousHooks })
	if firstErr == nil {
		t.Fatal("first claim error = nil, want pause refusal")
	}
	if got := retainedRepositoryEffectCount(t, projectRoot); got != 1 {
		t.Fatalf("retained rollback count = %d, want 1", got)
	}
	worktreeDir := filepath.Join(projectRoot, paths.WorktreesDirName, "task-1")
	if _, err := os.Stat(filepath.Join(worktreeDir, ".first-setup")); err != nil {
		t.Fatalf("first setup marker: %v", err)
	}
	baseTip := testhelpers.MustGit(t, projectRoot, "rev-parse", "refs/heads/task/task-1")

	// Resume commits RUNNING before its drain. Let the fresh claim win the
	// task lock in that interval, replacing the stale tree at the same tip.
	if err := db.New(statePath).Modify(func(state *models.State) error {
		state.Config.Mode = models.SystemModeRunning
		if state.Sprint.Status == models.SprintStatusCheckpoint {
			state.Sprint.Status = models.SprintStatusInProgress
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, secondErr := ClaimTask(projectRoot, "task-1", "coder-1")
	if secondErr == nil {
		t.Fatal("fresh claim error = nil, want setup failure")
	}
	if got := testhelpers.MustGit(t, projectRoot, "rev-parse", "refs/heads/task/task-1"); got != baseTip {
		t.Fatalf("replacement branch tip = %s, want same base %s", got, baseTip)
	}
	marker := filepath.Join(worktreeDir, ".diagnostic-marker")
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("failed setup diagnostic marker before drain: %v", err)
	}
	if got := retainedRepositoryEffectCount(t, projectRoot); got != 0 {
		t.Fatalf("obsolete rollback count before drain = %d, want 0", got)
	}

	DrainRetainedRepositoryEffects(projectRoot)
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("drain removed the failed setup diagnostic marker: %v", err)
	}
}
