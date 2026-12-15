package ops

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// repositoryEffectFixture is a project with a BLOCKED task-1 that owns a real
// worktree and branch, and a SUPERSEDED pred-1 whose branch task-1, its only
// successor, releases once terminal.
func repositoryEffectFixture(t *testing.T) (string, string) {
	t.Helper()
	projectRoot := t.TempDir()
	testhelpers.SetupTestGitRepo(t, projectRoot)
	statePath, _ := testhelpers.SetupLizaDir(t, projectRoot)
	testhelpers.CreateTestWorktree(t, projectRoot, "task-1")
	testhelpers.MustGit(t, projectRoot, "branch", paths.TaskBranchPrefix+"pred-1", "integration")

	now := time.Now().UTC()
	state := testhelpers.CreateValidState()
	task := testhelpers.BuildTaskByStatus("task-1", models.TaskStatusBlocked, now)
	worktree := filepath.Join(paths.WorktreesDirName, "task-1")
	task.Worktree = &worktree
	predecessor := testhelpers.BuildTaskByStatus("pred-1", models.TaskStatusSuperseded, now)
	predecessor.SupersededBy = []string{"task-1"}
	state.Tasks = []models.Task{task, predecessor}
	testhelpers.WriteInitialState(t, statePath, state)
	return projectRoot, statePath
}

func worktreeDirExists(t *testing.T, projectRoot, taskID string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(projectRoot, paths.WorktreesDirName, taskID))
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("stat worktree %s: %v", taskID, err)
	}
	return err == nil
}

func taskBranchExists(t *testing.T, projectRoot, taskID string) bool {
	t.Helper()
	exists, err := git.New(projectRoot).BranchExists(paths.TaskBranchPrefix + taskID)
	if err != nil {
		t.Fatalf("branch %s: %v", taskID, err)
	}
	return exists
}

func retainedRepositoryEffectCount(t *testing.T, projectRoot string) int {
	t.Helper()
	records, warnings := listRetainedRepositoryEffects(projectRoot)
	if len(warnings) > 0 {
		t.Fatalf("list retained repository effects: %v", warnings)
	}
	return len(records)
}

func TestCancelTask_WhilePausedRetainsRepositoryCleanupUntilResume(t *testing.T) {
	// GIVEN a paused system and a task with a worktree, a branch and a
	// predecessor branch it releases
	projectRoot, statePath := repositoryEffectFixture(t)
	if _, err := Pause(projectRoot, "contain", "human"); err != nil {
		t.Fatalf("Pause: %v", err)
	}

	// WHEN the task is cancelled while paused
	if _, err := CancelTask(projectRoot, "task-1", "No longer needed", "orchestrator-1"); err != nil {
		t.Fatalf("CancelTask: %v", err)
	}

	// THEN the state commits, but no Git effect runs and the cleanup is retained
	if got := readTaskForHaltTest(t, statePath, "task-1"); got.Status != models.TaskStatusAbandoned {
		t.Fatalf("status = %s, want ABANDONED", got.Status)
	}
	if !worktreeDirExists(t, projectRoot, "task-1") || !taskBranchExists(t, projectRoot, "task-1") || !taskBranchExists(t, projectRoot, "pred-1") {
		t.Fatal("a paused cancel removed a worktree or deleted a branch")
	}
	if retainedRepositoryEffectCount(t, projectRoot) == 0 {
		t.Fatal("refused cleanup was not retained")
	}

	// WHEN the operator resumes
	if _, err := Resume(projectRoot, "human"); err != nil {
		t.Fatalf("Resume: %v", err)
	}

	// THEN the retained cleanup has run and nothing remains retained
	if worktreeDirExists(t, projectRoot, "task-1") || taskBranchExists(t, projectRoot, "task-1") || taskBranchExists(t, projectRoot, "pred-1") {
		t.Fatal("retained cleanup did not run after resume")
	}
	if n := retainedRepositoryEffectCount(t, projectRoot); n != 0 {
		t.Fatalf("%d repository effects still retained after resume", n)
	}
}

func TestCancelTask_RunningCleansUpImmediately(t *testing.T) {
	// GIVEN a running system
	projectRoot, _ := repositoryEffectFixture(t)

	// WHEN the task is cancelled
	if _, err := CancelTask(projectRoot, "task-1", "No longer needed", "orchestrator-1"); err != nil {
		t.Fatalf("CancelTask: %v", err)
	}

	// THEN the cleanup runs at once and nothing is retained
	if worktreeDirExists(t, projectRoot, "task-1") || taskBranchExists(t, projectRoot, "task-1") || taskBranchExists(t, projectRoot, "pred-1") {
		t.Fatal("running cancel left a worktree or branch")
	}
	if n := retainedRepositoryEffectCount(t, projectRoot); n != 0 {
		t.Fatalf("%d repository effects retained while running", n)
	}
}

// TestPause_WaitsForInFlightRepositoryCleanup proves the barrier covers a
// non-merge cleanup admitted before the halt: pause returns only after the
// cleanup's last Git effect.
func TestPause_WaitsForInFlightRepositoryCleanup(t *testing.T) {
	// GIVEN a cancel whose cleanup was admitted and is held inside the fence
	projectRoot, _ := repositoryEffectFixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	testRepositoryEffectHook = func() {
		close(entered)
		<-release
	}
	t.Cleanup(func() { testRepositoryEffectHook = nil })
	cancelDone := make(chan error, 1)
	go func() {
		_, err := CancelTask(projectRoot, "task-1", "No longer needed", "orchestrator-1")
		cancelDone <- err
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("cancel cleanup never entered the halt fence")
	}

	// WHEN the operator pauses
	pauseDone := make(chan error, 1)
	go func() {
		_, err := Pause(projectRoot, "contain", "human")
		pauseDone <- err
	}()

	// THEN pause waits for the cleanup
	select {
	case err := <-pauseDone:
		t.Fatalf("pause returned while an admitted cleanup was in flight: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	if err := <-pauseDone; err != nil {
		t.Fatalf("Pause: %v", err)
	}

	// AND when pause returns, every Git effect of the cleanup has happened
	if worktreeDirExists(t, projectRoot, "task-1") || taskBranchExists(t, projectRoot, "task-1") || taskBranchExists(t, projectRoot, "pred-1") {
		t.Fatal("pause returned before the cleanup's last Git effect")
	}
	if err := <-cancelDone; err != nil {
		t.Fatalf("CancelTask: %v", err)
	}
	if n := retainedRepositoryEffectCount(t, projectRoot); n != 0 {
		t.Fatalf("%d repository effects retained for an admitted cleanup", n)
	}
}

func TestTransitionToNewAttempt_WhilePausedRetainsWorktreeUntilResume(t *testing.T) {
	// GIVEN a paused system and a rejected attempt with a real worktree
	projectRoot, statePath := setupTransitionTest(t)
	testhelpers.CreateTestWorktree(t, projectRoot, "task-1")
	worktree := filepath.Join(paths.WorktreesDirName, "task-1")
	if err := db.New(statePath).Modify(func(s *models.State) error {
		s.FindTask("task-1").Worktree = &worktree
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := Pause(projectRoot, "contain", "human"); err != nil {
		t.Fatalf("Pause: %v", err)
	}

	// WHEN the verdict's rollover runs while paused
	result, err := TransitionToNewAttempt(projectRoot, "task-1", "review cycle limit reached")
	if err != nil {
		t.Fatalf("TransitionToNewAttempt: %v", err)
	}

	// THEN the rollover commits but its worktree removal is retained
	if result.WorktreeDeleted {
		t.Fatal("rollover reported a deleted worktree while paused")
	}
	if !worktreeDirExists(t, projectRoot, "task-1") || !taskBranchExists(t, projectRoot, "task-1") {
		t.Fatal("a paused rollover removed the attempt's worktree or branch")
	}

	// WHEN the operator resumes
	if _, err := Resume(projectRoot, "human"); err != nil {
		t.Fatalf("Resume: %v", err)
	}

	// THEN the retained removal has run
	if worktreeDirExists(t, projectRoot, "task-1") || taskBranchExists(t, projectRoot, "task-1") {
		t.Fatal("retained attempt cleanup did not run after resume")
	}
	if n := retainedRepositoryEffectCount(t, projectRoot); n != 0 {
		t.Fatalf("%d repository effects still retained after resume", n)
	}
}

// A retained attempt removal must never remove a worktree a later claim of the
// same task created.
func TestDrainRetainedRepositoryEffects_SkipsReclaimedAttempt(t *testing.T) {
	// GIVEN a retained attempt removal whose task was claimed again
	projectRoot, statePath := setupTransitionTest(t)
	testhelpers.CreateTestWorktree(t, projectRoot, "task-1")
	worktree := filepath.Join(paths.WorktreesDirName, "task-1")
	assignee := "coder-2"
	if err := db.New(statePath).Modify(func(s *models.State) error {
		task := s.FindTask("task-1")
		task.Worktree, task.AssignedTo = &worktree, &assignee
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := retainRepositoryEffect(projectRoot, repositoryEffect{TaskID: "task-1", Kind: repositoryEffectAttemptWorktree}); err != nil {
		t.Fatal(err)
	}

	// WHEN retained effects drain
	DrainRetainedRepositoryEffects(projectRoot)

	// THEN the live worktree stays and the obsolete obligation is dropped
	if !worktreeDirExists(t, projectRoot, "task-1") || !taskBranchExists(t, projectRoot, "task-1") {
		t.Fatal("drain removed the worktree of a reclaimed attempt")
	}
	if n := retainedRepositoryEffectCount(t, projectRoot); n != 0 {
		t.Fatalf("%d repository effects still retained", n)
	}
}

func TestCleanupRetiredOriginals_WhilePausedRetainedUntilResume(t *testing.T) {
	// GIVEN a paused system and a retired original whose state no longer
	// records its worktree
	projectRoot, statePath := repositoryEffectFixture(t)
	if err := db.New(statePath).Modify(func(s *models.State) error {
		task := s.FindTask("task-1")
		task.Status, task.Worktree = models.TaskStatusSuperseded, nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := Pause(projectRoot, "contain", "human"); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	results := []ProceedResult{{RetiredTaskIDs: []string{"task-1"}, retiredWorktrees: []string{"task-1"}}}

	// WHEN the transition pass cleans up after its commit
	cleanupRetiredOriginals(db.New(statePath), projectRoot, results)

	// THEN nothing is removed while paused
	if !worktreeDirExists(t, projectRoot, "task-1") || !taskBranchExists(t, projectRoot, "pred-1") {
		t.Fatal("paused transition pass removed a worktree or deleted a branch")
	}

	// WHEN the operator resumes
	if _, err := Resume(projectRoot, "human"); err != nil {
		t.Fatalf("Resume: %v", err)
	}

	// THEN the directory is gone and the predecessor branch released; the
	// retired original's own branch is kept, as before
	if worktreeDirExists(t, projectRoot, "task-1") || taskBranchExists(t, projectRoot, "pred-1") {
		t.Fatal("retained transition-pass cleanup did not run after resume")
	}
	if !taskBranchExists(t, projectRoot, "task-1") {
		t.Fatal("retained cleanup deleted the retired original's branch")
	}
}

// The automatic resume reads the mode before its transaction; a pause
// committed in between must not be lifted by it.
func TestAutoResume_RefusesHaltCommittedBeforeItsTransaction(t *testing.T) {
	// GIVEN a system paused at a checkpoint
	projectRoot := t.TempDir()
	testhelpers.SetupTestGitRepo(t, projectRoot)
	statePath, _ := testhelpers.SetupLizaDir(t, projectRoot)
	state := testhelpers.CreateValidState()
	state.Config.Mode = models.SystemModePaused
	state.Sprint.Status = models.SprintStatusCheckpoint
	testhelpers.WriteInitialState(t, statePath, state)

	// WHEN the gate's automatic resume runs
	_, err := AutoResume(projectRoot, "auto-resume")

	// THEN it is refused and the halt stays committed
	if !errors.Is(err, ErrSystemHalted) {
		t.Fatalf("AutoResume on a paused system: err=%v, want system halted", err)
	}
	after, readErr := db.New(statePath).ReadSnapshot()
	if readErr != nil {
		t.Fatal(readErr)
	}
	if after.Config.Mode != models.SystemModePaused || after.Sprint.Status != models.SprintStatusCheckpoint {
		t.Fatalf("mode=%s sprint=%s, want PAUSED at CHECKPOINT", after.Config.Mode, after.Sprint.Status)
	}
}
