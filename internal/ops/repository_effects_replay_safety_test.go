package ops

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

func advanceTaskBranch(t *testing.T, projectRoot, branch string) string {
	t.Helper()
	ref := "refs/heads/" + branch
	old := testhelpers.MustGit(t, projectRoot, "rev-parse", ref)
	tree := testhelpers.MustGit(t, projectRoot, "rev-parse", old+"^{tree}")
	rescued := testhelpers.MustGit(t, projectRoot, "commit-tree", tree, "-p", old, "-m", "operator rescue")
	testhelpers.MustGit(t, projectRoot, "update-ref", ref, rescued)
	return rescued
}

func TestDrainRetainedRepositoryEffects_PreservesRescuedOwnAndPredecessorBranches(t *testing.T) {
	projectRoot, _ := repositoryEffectFixture(t)
	if _, err := Pause(projectRoot, "contain", "human"); err != nil {
		t.Fatal(err)
	}
	if _, err := CancelTask(projectRoot, "task-1", "No longer needed", "orchestrator-1"); err != nil {
		t.Fatal(err)
	}
	own := advanceTaskBranch(t, projectRoot, paths.TaskBranchPrefix+"task-1")
	predecessor := advanceTaskBranch(t, projectRoot, paths.TaskBranchPrefix+"pred-1")
	if _, err := Resume(projectRoot, "human"); err != nil {
		t.Fatal(err)
	}
	for branch, want := range map[string]string{
		paths.TaskBranchPrefix + "task-1": own,
		paths.TaskBranchPrefix + "pred-1": predecessor,
	} {
		got := testhelpers.MustGit(t, projectRoot, "rev-parse", "refs/heads/"+branch)
		if got != want {
			t.Errorf("branch %s tip = %s, want rescued commit %s", branch, got, want)
		}
	}
}

func TestDrainRetainedRepositoryEffects_PreservesMovedAttemptAndDirectory(t *testing.T) {
	projectRoot, statePath := repositoryEffectFixture(t)
	if err := db.New(statePath).Modify(func(state *models.State) error {
		task := state.FindTask("task-1")
		task.Status = models.TaskStatusImplementing
		task.Worktree = nil
		task.AssignedTo = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := Pause(projectRoot, "contain", "human"); err != nil {
		t.Fatal(err)
	}
	if _, kept, err := retainRepositoryEffect(projectRoot, repositoryEffect{TaskID: "task-1", Kind: repositoryEffectAttemptWorktree}); err != nil || !kept {
		t.Fatalf("retain attempt cleanup: kept=%v err=%v", kept, err)
	}
	rescued := advanceTaskBranch(t, projectRoot, paths.TaskBranchPrefix+"task-1")
	if _, err := Resume(projectRoot, "human"); err != nil {
		t.Fatal(err)
	}
	got := testhelpers.MustGit(t, projectRoot, "rev-parse", "refs/heads/task/task-1")
	if got != rescued {
		t.Fatalf("attempt branch tip = %s, want rescued commit %s", got, rescued)
	}
	if !worktreeDirExists(t, projectRoot, "task-1") {
		t.Fatal("moved attempt branch lost its worktree directory")
	}
}

func TestReplayRetainedRepositoryEffects_StaleCopiesCannotConsumeReplacement(t *testing.T) {
	projectRoot, _ := repositoryEffectFixture(t)
	effect := repositoryEffect{TaskID: "task-1", Kind: repositoryEffectWorktreeDir}
	first, kept, err := retainRepositoryEffect(projectRoot, effect)
	if err != nil || !kept {
		t.Fatalf("retain effect: kept=%v err=%v", kept, err)
	}
	records, warnings := listRetainedRepositoryEffects(projectRoot)
	if len(warnings) != 0 || len(records) != 1 {
		t.Fatalf("collect record: records=%d warnings=%v", len(records), warnings)
	}
	stale := records[0]
	if _, _, err := replayRetainedRepositoryEffect(db.For(paths.New(projectRoot).StatePath()), projectRoot, first); err != nil {
		t.Fatal(err)
	}
	second, kept, err := retainRepositoryEffect(projectRoot, effect)
	if err != nil || !kept {
		t.Fatalf("replace cleared record: kept=%v err=%v", kept, err)
	}
	if stale.id == second.id {
		t.Fatal("identical replacement reused the prior record identity")
	}
	if _, _, err := replayRetainedRepositoryEffect(db.For(paths.New(projectRoot).StatePath()), projectRoot, stale); err != nil {
		t.Fatal(err)
	}
	if n := retainedRepositoryEffectCount(t, projectRoot); n != 1 {
		t.Fatalf("stale copy consumed replacement; retained count = %d", n)
	}
}

func TestDeleteBranchIfMatches_RefusesMovedTip(t *testing.T) {
	projectRoot := t.TempDir()
	testhelpers.SetupTestGitRepo(t, projectRoot)
	branch := paths.TaskBranchPrefix + "conditional"
	testhelpers.MustGit(t, projectRoot, "branch", branch)
	expected := testhelpers.MustGit(t, projectRoot, "rev-parse", "refs/heads/"+branch)
	rescued := advanceTaskBranch(t, projectRoot, branch)
	if err := git.New(projectRoot).DeleteBranchIfMatches(branch, expected); err == nil {
		t.Fatal("conditional deletion succeeded after the branch tip moved")
	}
	got := testhelpers.MustGit(t, projectRoot, "rev-parse", "refs/heads/"+branch)
	if got != rescued {
		t.Fatalf("branch tip = %s, want rescued commit %s", got, rescued)
	}
}

func TestListRetainedRepositoryEffects_IncludesLockOwnerSuffixTaskID(t *testing.T) {
	projectRoot, _ := repositoryEffectFixture(t)
	effect := repositoryEffect{TaskID: "rollover.lock.owner", Kind: repositoryEffectWorktreeDir}
	if _, kept, err := retainRepositoryEffect(projectRoot, effect); err != nil || !kept {
		t.Fatalf("retain effect: kept=%v err=%v", kept, err)
	}
	records, warnings := listRetainedRepositoryEffects(projectRoot)
	if len(warnings) != 0 || len(records) != 1 || records[0].effect.TaskID != effect.TaskID {
		t.Fatalf("records=%v warnings=%v; want the suffix-shaped task record", records, warnings)
	}
}

func TestListRetainedRepositoryEffects_DoesNotQuarantineValidReplacement(t *testing.T) {
	projectRoot, _ := repositoryEffectFixture(t)
	dir := repositoryEffectsDir(projectRoot)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	effect := repositoryEffect{TaskID: "task-1", Kind: repositoryEffectWorktreeDir}
	path := repositoryEffectFile(projectRoot, effect)
	if err := os.WriteFile(path, []byte("not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	var replacement retainedRepositoryEffect
	records, warnings := listRetainedRepositoryEffectsWithHook(projectRoot, func(string) {
		var kept bool
		var err error
		replacement, kept, err = retainRepositoryEffect(projectRoot, effect)
		if err != nil || !kept {
			t.Fatalf("replace unreadable record: kept=%v err=%v", kept, err)
		}
	})
	if len(warnings) != 0 || len(records) != 1 || records[0].id != replacement.id {
		t.Fatalf("replacement was not retained: records=%v warnings=%v", records, warnings)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("valid replacement was quarantined: %v", err)
	}
	if _, err := os.Stat(path + unreadableRepositoryEffectSuffix); !os.IsNotExist(err) {
		t.Fatalf("unexpected quarantine path: %v", err)
	}
}

func TestReplayRetainedRepositoryEffects_MissingCapturedTipsFailsClosed(t *testing.T) {
	projectRoot, statePath := repositoryEffectFixture(t)
	if err := db.New(statePath).Modify(func(state *models.State) error {
		task := state.FindTask("task-1")
		task.Status = models.TaskStatusAbandoned
		task.Worktree = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	branch := paths.TaskBranchPrefix + "task-1"
	oldTip := testhelpers.MustGit(t, projectRoot, "rev-parse", "refs/heads/"+branch)
	rescuedTip := advanceTaskBranch(t, projectRoot, branch)
	if err := git.New(projectRoot).RemoveWorktreeDir("task-1"); err != nil {
		t.Fatal(err)
	}
	effect := repositoryEffect{TaskID: "task-1", Kind: repositoryEffectOwnBranch}
	path := repositoryEffectFile(projectRoot, effect)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	data := []byte(`{"record_id":"legacy-record","effect":{"task_id":"task-1","kind":"own-branch","branch_tip":"` + oldTip + `"}}`)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	records, warnings := listRetainedRepositoryEffects(projectRoot)
	if len(warnings) != 0 || len(records) != 1 {
		t.Fatalf("records=%v warnings=%v", records, warnings)
	}
	applied, _, err := replayRetainedRepositoryEffect(db.For(paths.New(projectRoot).StatePath()), projectRoot, records[0])
	if err != nil {
		t.Fatal(err)
	}
	if !applied {
		t.Fatal("retained attempt effect was not eligible for replay")
	}
	if got := testhelpers.MustGit(t, projectRoot, "rev-parse", "refs/heads/"+branch); got != rescuedTip {
		t.Fatalf("record missing the captured flag deleted rescued branch: tip=%s, want %s", got, rescuedTip)
	}
}
