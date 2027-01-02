package ops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// Halt-fenced Git writes beyond the retirement cleanups (ADR-0173 decision 7):
// claim rollback, the orphaned-base heal, deferred-validation lane steps, and
// the replay of retained records. Tests that install package hooks or pause a
// shared fixture do not run in parallel.

// retainedRecordFiles lists the record files under the state directory.
func retainedRecordFiles(t *testing.T, projectRoot, ext string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(paths.New(projectRoot).LizaDir(), repositoryEffectsDirName))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) == ext {
			names = append(names, entry.Name())
		}
	}
	return names
}

func waitForPausedMode(t *testing.T, bb *db.Blackboard) {
	t.Helper()
	watcher, err := bb.WatchForChanges()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = watcher.Close() }()
	deadline := time.After(10 * time.Second)
	for {
		state, err := bb.ReadSnapshot()
		if err != nil {
			t.Fatal(err)
		}
		if state.Config.Mode == models.SystemModePaused {
			return
		}
		select {
		case <-watcher.Events():
		case watchErr := <-watcher.Errors():
			t.Fatalf("watch pause mode: %v", watchErr)
		case <-deadline:
			t.Fatal("pause did not commit while repository setup was admitted")
		}
	}
}

func TestClaimTask_PauseWaitsThroughPostWorktreeSetupAndIndexRefresh(t *testing.T) {
	requirePosixShell(t)
	projectRoot := t.TempDir()
	testhelpers.SetupTestGitRepo(t, projectRoot)
	if err := os.WriteFile(filepath.Join(projectRoot, "tracked.txt"), []byte("before\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testhelpers.MustGit(t, projectRoot, "add", "tracked.txt")
	testhelpers.MustGit(t, projectRoot, "commit", "-m", "add tracked setup target")
	statePath, _ := testhelpers.SetupLizaDir(t, projectRoot)
	testhelpers.SetupPipelineConfig(t, projectRoot)
	state := testhelpers.CreateValidState()
	registerClaimTaskTestAgents(state)
	postCmd := "touch .post-worktree-started; " + testhelpers.ShellPoll("[ -f .post-worktree-release ]") + "; printf 'setup-complete\\n' >> tracked.txt"
	state.Config.PostWorktreeCmd = &postCmd
	state.Tasks = []models.Task{testhelpers.BuildTaskByStatus("task-1", models.TaskStatusReady, time.Now().UTC())}
	testhelpers.WriteInitialState(t, statePath, state)
	bb := db.For(statePath)
	marker := filepath.Join(projectRoot, paths.WorktreesDirName, "task-1", ".post-worktree-started")
	releaseFile := filepath.Join(projectRoot, paths.WorktreesDirName, "task-1", ".post-worktree-release")
	t.Cleanup(func() { _ = os.WriteFile(releaseFile, nil, 0o600) })

	claimDone := make(chan error, 1)
	go func() {
		_, err := ClaimTask(projectRoot, "task-1", "coder-1")
		claimDone <- err
	}()
	waitForFile(t, marker, 10*time.Second)

	pauseDone := make(chan error, 1)
	go func() {
		_, err := Pause(projectRoot, "contain", "human")
		pauseDone <- err
	}()
	waitForPausedMode(t, bb)
	select {
	case err := <-pauseDone:
		t.Fatalf("pause returned while post-worktree command could still mutate tracked content: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := os.WriteFile(releaseFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := <-pauseDone; err != nil {
		t.Fatalf("Pause: %v", err)
	}
	claimErr := <-claimDone
	if !errors.Is(claimErr, ErrSystemHalted) {
		t.Fatalf("ClaimTask() error = %v, want halt refusal after setup drains", claimErr)
	}
	if _, err := os.Stat(filepath.Join(projectRoot, paths.WorktreesDirName, "task-1", ".post-worktree-started")); err != nil {
		t.Fatalf("post-worktree command did not start: %v", err)
	}
	tracked, err := os.ReadFile(filepath.Join(projectRoot, paths.WorktreesDirName, "task-1", "tracked.txt"))
	if err != nil || !strings.Contains(string(tracked), "setup-complete") {
		t.Fatalf("tracked setup result = %q, %v; want final post-command mutation before pause returns", tracked, err)
	}
	if got := readTaskForHaltTest(t, statePath, "task-1"); got.Status != models.TaskStatusReady || got.AssignedTo != nil || got.Worktree != nil {
		t.Fatalf("halted claim state = status %s, assigned %v, worktree %v; want an unclaimed task", got.Status, got.AssignedTo, got.Worktree)
	}
	if !worktreeDirExists(t, projectRoot, "task-1") || !taskBranchExists(t, projectRoot, "task-1") {
		t.Fatal("halted claim removed its just-created worktree before resume")
	}
	if got := retainedRepositoryEffectCount(t, projectRoot); got != 1 {
		t.Fatalf("retained cleanup count = %d, want the fresh claim rollback", got)
	}
	if _, err := Resume(projectRoot, "human"); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if !worktreeDirExists(t, projectRoot, "task-1") || !taskBranchExists(t, projectRoot, "task-1") {
		t.Fatal("resume deleted the rolled-back claim's worktree or branch")
	}
	if got := retainedRepositoryEffectCount(t, projectRoot); got != 0 {
		t.Fatalf("retained cleanup count after resume = %d, want 0", got)
	}
}

func TestClaimTask_FailedAssignmentWhilePausedKeepsWorktreeAfterResume(t *testing.T) {
	// GIVEN a READY task whose claim provisions a worktree and branch
	projectRoot := t.TempDir()
	testhelpers.SetupTestGitRepo(t, projectRoot)
	statePath, _ := testhelpers.SetupLizaDir(t, projectRoot)
	testhelpers.SetupPipelineConfig(t, projectRoot)
	state := testhelpers.CreateValidState()
	registerClaimTaskTestAgents(state)
	state.Tasks = []models.Task{testhelpers.BuildTaskByStatus("task-1", models.TaskStatusReady, time.Now().UTC())}
	testhelpers.WriteInitialState(t, statePath, state)

	// AND a pause that commits and returns before the assignment
	previous := testClaimTaskHooks
	testClaimTaskHooks = &claimTaskTestHooks{beforePhase3Modify: func() {
		if _, err := Pause(projectRoot, "contain", "human"); err != nil {
			t.Errorf("Pause: %v", err)
		}
	}}
	t.Cleanup(func() { testClaimTaskHooks = previous })

	// WHEN the claim runs
	_, err := ClaimTask(projectRoot, "task-1", "coder-1")
	testClaimTaskHooks = previous

	// THEN the assignment is refused, and its rollback leaves the worktree
	// and branch in place, retained as one record
	if !errors.Is(err, ErrSystemHalted) {
		t.Fatalf("claim err = %v, want a system-halted refusal", err)
	}
	if !worktreeDirExists(t, projectRoot, "task-1") || !taskBranchExists(t, projectRoot, "task-1") {
		t.Fatal("a claim rollback removed its worktree or branch after pause returned")
	}
	if records := retainedRecordFiles(t, projectRoot, ".json"); len(records) != 1 {
		t.Fatalf("retained records = %v, want one", records)
	}

	// WHEN the operator resumes
	if _, err := Resume(projectRoot, "human"); err != nil {
		t.Fatalf("Resume: %v", err)
	}

	// THEN nothing is deleted
	if !worktreeDirExists(t, projectRoot, "task-1") || !taskBranchExists(t, projectRoot, "task-1") {
		t.Fatal("resume deleted the rolled-back claim's worktree or branch")
	}
	if records := retainedRecordFiles(t, projectRoot, ".json"); len(records) != 0 {
		t.Fatalf("records still retained after resume: %v", records)
	}
}

func TestHealOrphanedReviewBase_PauseBeforeRebaseKeepsBranchUntilResume(t *testing.T) {
	// GIVEN an orphaned review base and a pause that commits after the heal
	// reserved its attempt
	fx := setupOrphanHeal(t, 2, false)
	orphanHealBeforeRebaseTestHook = func() {
		if _, err := Pause(fx.root, "contain", "human"); err != nil {
			t.Errorf("Pause: %v", err)
		}
	}
	t.Cleanup(func() { orphanHealBeforeRebaseTestHook = nil })

	// WHEN the heal reaches its rebase
	_, err := fx.heal(t)
	orphanHealBeforeRebaseTestHook = nil

	// THEN the rebase is refused: the branch tip is unchanged and the
	// preparation stays pending
	if !errors.Is(err, ErrSystemHalted) {
		t.Fatalf("heal err = %v, want a system-halted refusal", err)
	}
	if head := fx.worktreeHead(t); head != fx.head {
		t.Fatalf("worktree HEAD = %s, want the submitted %s", head, fx.head)
	}
	if !orphanedBaseHealPending(fx.task(t)) {
		t.Fatal("the refused heal retired its preparation")
	}

	// WHEN the operator resumes and the heal runs again
	if _, err := Resume(fx.root, "human"); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	outcome, err := fx.heal(t)

	// THEN it settles the preparation and completes
	if err != nil || outcome != OrphanedBaseHealed {
		t.Fatalf("heal after resume = %s, %v; want healed", outcome, err)
	}
	assertHealPublished(t, fx, 2)
}

func TestDeferredValidationGitStepHoldsTheHaltBarrier(t *testing.T) {
	t.Parallel()
	// GIVEN a lane Git step admitted while RUNNING and still in progress
	f := newDVFixture(t, map[string]string{"value.txt": "ok\n"})
	signal := t.TempDir()
	started, release := filepath.Join(signal, "started"), filepath.Join(signal, "release")
	r := &deferredValidationRunner{
		root: f.root, bb: f.bb, log: io.Discard,
		mask: func(s string) string { return s },
		reap: func(int, time.Duration) bool { return true },
	}
	slow := fmt.Sprintf("alias.slow=!touch %q; %s", started, testhelpers.ShellPoll(fmt.Sprintf("[ -f %q ]", release)))
	done := make(chan execResult, 1)
	go func() { done <- r.git(context.Background(), f.root, "-c", slow, "slow") }()
	waitForFile(t, started, time.Minute)

	// WHEN a halt commits and awaits its barrier
	f.modify(func(state *models.State) { state.Config.Mode = models.SystemModePaused })
	barrier := make(chan error, 1)
	go func() { barrier <- AwaitWorkAdmissionBarrier(f.root, "pause") }()

	// THEN the barrier waits for the Git step
	select {
	case err := <-barrier:
		t.Fatalf("barrier returned while an admitted lane Git step ran: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := os.WriteFile(release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if res := <-done; res.err != nil {
		t.Fatalf("lane Git step: %v", res.err)
	}
	if err := <-barrier; err != nil {
		t.Fatalf("barrier after the Git step: %v", err)
	}
}

func TestDrainRetainedAttemptOfRetiredTaskDeletesNothing(t *testing.T) {
	// GIVEN a rollover whose worktree removal a pause retained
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
	if _, err := TransitionToNewAttempt(projectRoot, "task-1", "review cycle limit reached"); err != nil {
		t.Fatalf("TransitionToNewAttempt: %v", err)
	}

	// AND the task is superseded by a successor before resume
	if _, err := SupersedeTask(projectRoot, "task-1", []string{"task-2"}, "replaced", "orchestrator-1"); err != nil {
		t.Fatalf("SupersedeTask: %v", err)
	}

	// WHEN the operator resumes
	if _, err := Resume(projectRoot, "human"); err != nil {
		t.Fatalf("Resume: %v", err)
	}

	// THEN both stay
	if !worktreeDirExists(t, projectRoot, "task-1") {
		t.Fatal("resume deleted the retired attempt's worktree directory")
	}
	if !taskBranchExists(t, projectRoot, "task-1") {
		t.Fatal("the replay deleted a superseded task's branch")
	}
}

func TestDrainRetainedRepositoryEffects_SetsAsideUnreadableRecord(t *testing.T) {
	// GIVEN an abandoned task whose worktree removal is retained, after an
	// empty record that sorts first
	projectRoot, statePath := repositoryEffectFixture(t)
	if err := db.New(statePath).Modify(func(s *models.State) error {
		s.FindTask("task-1").Status = models.TaskStatusAbandoned
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(paths.New(projectRoot).LizaDir(), repositoryEffectsDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "0-attempt-worktree--empty.json"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "1-worktree-dir--task-1.json"), []byte(`{"task_id":"task-1","kind":"worktree-dir"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// WHEN retained effects drain
	warnings := DrainRetainedRepositoryEffects(projectRoot)

	// THEN the valid record drains with a warning and deletes nothing, and the
	// empty one is set aside
	if !worktreeDirExists(t, projectRoot, "task-1") || !strings.Contains(strings.Join(warnings, "\n"), "worktree remove") {
		t.Fatalf("a valid record behind an unreadable one did not drain (warnings %v)", warnings)
	}
	if records := retainedRecordFiles(t, projectRoot, ".json"); len(records) != 0 {
		t.Fatalf("records left = %v, want none", records)
	}
	if bad := retainedRecordFiles(t, projectRoot, unreadableRepositoryEffectSuffix); len(bad) != 1 {
		t.Fatalf("set-aside records = %v, want the empty one", bad)
	}
	if len(warnings) == 0 || !strings.Contains(strings.Join(warnings, "\n"), "0-attempt-worktree--empty.json") {
		t.Fatalf("warnings = %v, want one naming the unreadable record", warnings)
	}
}

func TestResume_KeepsRetainedBranchThatMovedWhilePaused(t *testing.T) {
	// GIVEN a paused cancel that retained the deletion of the task's branch
	projectRoot, _ := repositoryEffectFixture(t)
	if _, err := Pause(projectRoot, "contain", "human"); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	if _, err := CancelTask(projectRoot, "task-1", "No longer needed", "orchestrator-1"); err != nil {
		t.Fatalf("CancelTask: %v", err)
	}

	// AND a commit lands on the kept branch while paused
	worktreeDir := filepath.Join(projectRoot, paths.WorktreesDirName, "task-1")
	if err := os.WriteFile(filepath.Join(worktreeDir, "rescued.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testhelpers.MustGit(t, worktreeDir, "add", "rescued.txt")
	testhelpers.MustGit(t, worktreeDir, "commit", "-m", "rescue work while paused")
	tip := testhelpers.MustGit(t, projectRoot, "rev-parse", paths.TaskBranchPrefix+"task-1")

	// WHEN the operator resumes
	if _, err := Resume(projectRoot, "human"); err != nil {
		t.Fatalf("Resume: %v", err)
	}

	// THEN the moved branch is kept at its new tip
	if !taskBranchExists(t, projectRoot, "task-1") {
		t.Fatal("the replay deleted a branch that moved since its deletion was retained")
	}
	if got := testhelpers.MustGit(t, projectRoot, "rev-parse", paths.TaskBranchPrefix+"task-1"); got != tip {
		t.Fatalf("branch tip = %s, want %s", got, tip)
	}
}
