package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// The clean-task sweep runs in the reviewer's PreWork after the loop-top gate;
// a pause committed since must stop its worktree removal until resume.
func TestCleanTaskCleanup_WhilePausedKeepsWorktreeUntilResume(t *testing.T) {
	tmpDir := t.TempDir()
	testhelpers.SetupTestGitRepo(t, tmpDir)
	statePath, _ := testhelpers.SetupLizaDir(t, tmpDir)
	testhelpers.SetupPipelineConfig(t, tmpDir)

	// GIVEN a paused system and a clean-terminal task with a real worktree
	taskID := "integration-global-1"
	testhelpers.CreateTestWorktree(t, tmpDir, taskID)
	worktree := filepath.Join(paths.WorktreesDirName, taskID)
	task := testhelpers.BuildTaskByStatus(taskID, models.TaskStatus("INTEGRATION_ANALYSIS_CLEAN"), time.Now().UTC())
	task.RolePair = "integration-pair"
	task.Worktree = &worktree
	state := testhelpers.CreateValidState()
	state.Tasks = []models.Task{task}
	const orchestratorID = "orchestrator-1"
	state.Agents[orchestratorID] = testhelpers.RegisteredTestAgent("orchestrator")
	bb := testhelpers.WriteInitialState(t, statePath, state)
	authority := testSupervisorAuthority(t, bb, orchestratorID)
	if _, err := ops.Pause(tmpDir, "contain", "human"); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	worktreeDir := filepath.Join(tmpDir, worktree)

	// WHEN the sweep runs while paused
	if err := handleCleanTaskCleanup(tmpDir, authority); err != nil {
		t.Fatalf("paused sweep: %v", err)
	}

	// THEN the worktree stays and the task still records it
	if _, err := os.Stat(worktreeDir); err != nil {
		t.Fatalf("paused sweep removed the worktree: %v", err)
	}
	if after, err := bb.ReadSnapshot(); err != nil {
		t.Fatal(err)
	} else if got := after.FindTask(taskID); got == nil || got.Worktree == nil {
		t.Fatal("paused sweep cleared the recorded worktree")
	}

	// WHEN the operator resumes and the sweep runs again
	if _, err := ops.Resume(tmpDir, "human"); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if err := handleCleanTaskCleanup(tmpDir, authority); err != nil {
		t.Fatalf("sweep after resume: %v", err)
	}

	// THEN the worktree is removed
	if _, err := os.Stat(worktreeDir); !os.IsNotExist(err) {
		t.Fatalf("worktree after resume: stat err=%v, want removed", err)
	}
}

// A cleanup kept while paused can outlive the resume's own drain (its record
// was written after it). The reviewer's PreWork drains it while RUNNING.
func TestReviewerPreWork_DrainDeletesNothingRetained(t *testing.T) {
	tmpDir := t.TempDir()
	testhelpers.SetupTestGitRepo(t, tmpDir)
	statePath, _ := testhelpers.SetupLizaDir(t, tmpDir)
	testhelpers.SetupPipelineConfig(t, tmpDir)

	// GIVEN a task with a worktree and branch, cancelled while paused
	const taskID, reviewerID = "task-1", "code-reviewer-1"
	testhelpers.CreateTestWorktree(t, tmpDir, taskID)
	worktree := filepath.Join(paths.WorktreesDirName, taskID)
	task := testhelpers.BuildTaskByStatus(taskID, models.TaskStatusBlocked, time.Now().UTC())
	task.Worktree = &worktree
	state := testhelpers.CreateValidState()
	state.Tasks = []models.Task{task}
	state.Agents[reviewerID] = testhelpers.RegisteredTestAgent(models.RoleCodeReviewer)
	bb := testhelpers.WriteInitialState(t, statePath, state)
	authority := testSupervisorAuthority(t, bb, reviewerID)
	if _, err := ops.Pause(tmpDir, "contain", "human"); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	if _, err := ops.CancelTask(tmpDir, taskID, "No longer needed", "orchestrator-1"); err != nil {
		t.Fatalf("CancelTask: %v", err)
	}
	worktreeDir := filepath.Join(tmpDir, worktree)
	if _, err := os.Stat(worktreeDir); err != nil {
		t.Fatalf("setup: the paused cancel removed the worktree: %v", err)
	}

	// AND the system runs again without a resume drain
	if err := bb.Modify(func(s *models.State) error {
		s.Config.Mode = models.SystemModeRunning
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// WHEN the reviewer's PreWork runs
	strategy, err := NewRoleStrategy("code-reviewer", testResolver(t))
	if err != nil {
		t.Fatalf("NewRoleStrategy: %v", err)
	}
	if _, err := strategy.PreWork(context.Background(), bb, SupervisorConfig{
		AgentID: reviewerID, Role: models.RoleCodeReviewer, ProjectRoot: tmpDir, Authority: authority,
	}); err != nil {
		t.Fatalf("PreWork: %v", err)
	}

	// THEN the retained record is consumed and nothing is deleted
	if _, err := os.Stat(worktreeDir); err != nil {
		t.Fatalf("PreWork deleted the retained worktree: %v", err)
	}
	if out := testhelpers.MustGit(t, tmpDir, "branch", "--list", paths.TaskBranchPrefix+taskID); out == "" {
		t.Fatalf("PreWork deleted the retained branch %s", paths.TaskBranchPrefix+taskID)
	}
}
