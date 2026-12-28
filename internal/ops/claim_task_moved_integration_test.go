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
	"github.com/liza-mas/liza/internal/shellwrite"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// firstStrictClaim is a strict coding task no doer has claimed yet, so it has
// adopted no acceptance source.
type firstStrictClaim struct {
	root, taskID, agentID string
	bb                    *db.Blackboard
}

func newFirstStrictClaim(t *testing.T) firstStrictClaim {
	t.Helper()
	root, taskID, _, agentID, bb := completeAcceptanceScenario(t)
	return resetToFirstStrictClaim(t, root, taskID, agentID, bb)
}

func resetToFirstStrictClaim(t *testing.T, root, taskID, agentID string, bb *db.Blackboard) firstStrictClaim {
	t.Helper()
	f := firstStrictClaim{root: root, taskID: taskID, agentID: agentID, bb: bb}
	if err := git.New(root).RemoveWorktree(taskID); err != nil {
		t.Fatal(err)
	}
	resetAcceptanceTaskForClaim(t, bb, taskID, agentID, func(_ *models.State, task *models.Task) {
		task.Worktree, task.BaseCommit, task.Iteration = nil, nil, 0
	})
	if f.resourcesExist(t) {
		t.Fatal("fixture kept the task's worktree or branch")
	}
	if task := f.task(t); task.AcceptanceSource != nil || task.Worktree != nil {
		t.Fatalf("fixture is not a first claim: source=%v worktree=%v", task.AcceptanceSource, task.Worktree)
	}
	return f
}

func (f firstStrictClaim) task(t *testing.T) *models.Task {
	t.Helper()
	return readAcceptanceState(t, f.bb).FindTask(f.taskID)
}

func (f firstStrictClaim) head(t *testing.T) string {
	t.Helper()
	return testhelpers.MustGit(t, f.root, "rev-parse", "integration")
}

// resourcesExist reports whether the task has a worktree directory or branch.
func (f firstStrictClaim) resourcesExist(t *testing.T) bool {
	t.Helper()
	_, err := os.Stat(git.New(f.root).GetWorktreePath(f.taskID))
	return err == nil || strings.TrimSpace(testhelpers.MustGit(t, f.root, "branch", "--list", paths.TaskBranchPrefix+f.taskID)) != ""
}

// duringSetup runs move once, after a claim captured its evidence and prepared
// the worktree, and before it assigns the task.
func (f firstStrictClaim) duringSetup(t *testing.T, move func()) {
	t.Helper()
	var once sync.Once
	testClaimTaskHooks = &claimTaskTestHooks{beforePhase3Modify: func() { once.Do(move) }}
	t.Cleanup(func() { testClaimTaskHooks = nil })
}

func (f firstStrictClaim) mergeUnrelated(t *testing.T, name string) {
	t.Helper()
	writeAndCommit(t, f.root, name, name+"\n", "test: unrelated merge")
}

func TestClaimTask_UnrelatedMergeDuringFirstClaimIsClaimed(t *testing.T) {
	f := newFirstStrictClaim(t)
	captured := f.head(t)
	f.duringSetup(t, func() { f.mergeUnrelated(t, "unrelated.txt") })

	_, err := ClaimTaskWithAuthority(f.root, f.taskID, acceptanceCoderAuthority(f.agentID))

	if err != nil {
		t.Fatalf("claim refused (counts against the task: %v): %v", claimRefusalCounts(err), err)
	}
	if f.head(t) == captured {
		t.Fatal("integration did not move during the claim")
	}
	task := f.task(t)
	if task.Status != models.TaskStatusImplementing || task.AssignedTo == nil || *task.AssignedTo != f.agentID || task.ClaimRefusal != nil {
		t.Fatalf("task after claim: status=%s assigned=%v refusal=%+v", task.Status, task.AssignedTo, task.ClaimRefusal)
	}
	// The adopted source names the commit the worktree was built from.
	worktreeHead, headErr := git.New(f.root).GetWorktreeHEAD(f.taskID)
	if headErr != nil {
		t.Fatal(headErr)
	}
	if task.AcceptanceSource == nil || task.AcceptanceSource.Commit != captured || task.BaseCommit == nil || *task.BaseCommit != captured || worktreeHead != captured {
		t.Fatalf("claim boundary: source=%+v base=%v worktree=%s, want all at %s", task.AcceptanceSource, task.BaseCommit, worktreeHead, captured)
	}
}

func TestClaimTask_CompetingFirstClaimsWithUnrelatedMergeKeepOneOwner(t *testing.T) {
	f := newFirstStrictClaim(t)
	claimants := []string{f.agentID, "coder-2"}
	modifyAcceptanceState(t, f.bb, func(state *models.State) {
		state.Agents["coder-2"] = testhelpers.RegisteredTestAgent(models.RoleCoder)
	})
	// The hook runs on a claimant's goroutine, so the merge is built beforehand
	// and the hook only moves the ref.
	captured := f.head(t)
	f.mergeUnrelated(t, "unrelated.txt")
	merged := f.head(t)
	testhelpers.MustGit(t, f.root, "reset", "--hard", captured)
	var moveErr error
	f.duringSetup(t, func() {
		moveErr = git.New(f.root).UpdateRef("refs/heads/integration", merged, captured)
	})

	start := make(chan struct{})
	errs := make([]error, len(claimants))
	var workers sync.WaitGroup
	for i, claimant := range claimants {
		workers.Go(func() {
			<-start
			_, errs[i] = ClaimTaskWithAuthority(f.root, f.taskID, acceptanceCoderAuthority(claimant))
		})
	}
	close(start)
	workers.Wait()

	if moveErr != nil || f.head(t) != merged {
		t.Fatalf("integration = %s, %v; want it moved to %s during a claim", f.head(t), moveErr, merged)
	}
	if (errs[0] == nil) == (errs[1] == nil) {
		t.Fatalf("claims = %v, want exactly one success", errs)
	}
	winner, loser := claimants[0], claimants[1]
	if errs[0] != nil {
		winner, loser = loser, winner
	}
	state := readAcceptanceState(t, f.bb)
	task := state.FindTask(f.taskID)
	if task.AssignedTo == nil || *task.AssignedTo != winner || state.Agents[winner].CurrentTask == nil || *state.Agents[winner].CurrentTask != f.taskID {
		t.Fatalf("assigned=%v winner agent=%+v, want %s to own the task", task.AssignedTo, state.Agents[winner], winner)
	}
	// A winner at the merged commit would mean the first claimant was refused as
	// stale and the other one claimed after it.
	if task.AcceptanceSource == nil || task.AcceptanceSource.Commit != captured {
		t.Fatalf("source = %+v, want the commit captured before the merge, %s (claims: %v)", task.AcceptanceSource, captured, errs)
	}
	if held := state.Agents[loser]; held.CurrentTask != nil || held.LeaseExpires != nil && held.Status == models.AgentStatusWorking {
		t.Fatalf("losing claimant kept ownership: %+v", held)
	}
	if task.Lifecycle != nil && task.Lifecycle.Preparation != nil {
		t.Fatalf("claim left a preparation: %+v", task.Lifecycle.Preparation)
	}
	if err := git.New(f.root).ValidateWorktreeHealth(f.taskID); err != nil {
		t.Fatalf("the winner's worktree: %v", err)
	}
}

// A first claim that loses the race and is retried starts without a checkpoint:
// one from an earlier claim authorizes no write, before, between or after.
func TestClaimTask_RetriedFirstClaimNeedsItsOwnCheckpoint(t *testing.T) {
	f := newFirstStrictClaim(t)
	edit := func() string {
		return CheckWorktreeWrite(f.root, WorktreeWriteAttempt{Authority: registered(f.agentID), Tool: "Edit",
			Writes: []shellwrite.Write{{Path: filepath.Join(git.New(f.root).GetWorktreePath(f.taskID), "a.txt")}}})
	}
	modifyAcceptanceState(t, f.bb, func(state *models.State) {
		task, earlier := state.FindTask(f.taskID), time.Now().UTC().Add(-time.Hour)
		task.History = append(task.History,
			models.TaskHistoryEntry{Time: earlier, Event: models.TaskEventClaimed, Agent: &f.agentID},
			models.TaskHistoryEntry{Time: earlier.Add(time.Minute), Event: models.TaskEventPreExecutionCheckpoint, Agent: &f.agentID,
				Extra: map[string]any{"files_to_modify": []string{"a.txt"}}})
	})
	if !HasCurrentCheckpoint(f.task(t).History, f.agentID) {
		t.Fatal("fixture's earlier checkpoint was never in force")
	}
	f.duringSetup(t, func() {
		f.mergeUnrelated(t, "unrelated.txt")
		reviewed := f.head(t)
		modifyAcceptanceState(t, f.bb, func(state *models.State) {
			parent := state.FindTask("acceptance-parent")
			parent.ReviewCommit, parent.MergeCommit = &reviewed, &reviewed
		})
	})

	if _, err := ClaimTaskWithAuthority(f.root, f.taskID, acceptanceCoderAuthority(f.agentID)); err == nil {
		t.Fatal("the first claim was meant to be refused")
	}
	requireRefused(t, "write after the refused claim", edit(), "do not currently hold")

	if _, err := ClaimTaskWithAuthority(f.root, f.taskID, acceptanceCoderAuthority(f.agentID)); err != nil {
		t.Fatalf("retry: %v", err)
	}
	requireRefused(t, "write after the retry", edit(), noCheckpoint)

	if err := WriteCheckpointWithAuthority(f.root, &WriteCheckpointInput{TaskID: f.taskID, AgentID: f.agentID, Intent: "x",
		ValidationPlan: "check", FilesToModify: []string{"a.txt"}}, acceptanceCoderAuthority(f.agentID)); err != nil {
		t.Fatal(err)
	}
	requireAllowed(t, "write after the claim's own checkpoint", edit())
}

// What the first claim was judged on still fences it: only the integration
// commit may differ, and only forward.
func TestClaimTask_ChangedReviewedInputsDuringFirstClaimAreRefused(t *testing.T) {
	const changed = "allocation or reviewed source changed during validation"
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T) (f firstStrictClaim, move func())
		want  string
	}{
		{"allocation withdrawn", func(t *testing.T) (firstStrictClaim, func()) {
			f := newFirstStrictClaim(t)
			return f, func() {
				f.mergeUnrelated(t, "unrelated.txt")
				modifyAcceptanceState(t, f.bb, func(state *models.State) { dropParentAllocation(state, nil) })
			}
		}, "requires allocation"},
		{"reviewed section edited", func(t *testing.T) (firstStrictClaim, func()) {
			f := newFirstStrictClaim(t)
			return f, func() { rewriteAcceptanceCarrier(t, f.root, `"timeout_seconds":10`, `"timeout_seconds":20`) }
		}, "requires allocation"},
		{"parent reviewed again", func(t *testing.T) (firstStrictClaim, func()) {
			f := newFirstStrictClaim(t)
			return f, func() {
				f.mergeUnrelated(t, "unrelated.txt")
				reviewed := f.head(t)
				modifyAcceptanceState(t, f.bb, func(state *models.State) {
					parent := state.FindTask("acceptance-parent")
					parent.ReviewCommit, parent.MergeCommit = &reviewed, &reviewed
				})
			}
		}, changed},
		{"approved proof moved and reaffirmed", func(t *testing.T) (firstStrictClaim, func()) {
			root, taskID, agentID, bb := proofDriftScenario(t)
			f := resetToFirstStrictClaim(t, root, taskID, agentID, bb)
			drifted := f.head(t)
			reviewed := *readAcceptanceState(t, bb).FindTask("acceptance-parent").ReviewCommit
			testhelpers.MustGit(t, root, "reset", "--hard", reviewed)
			return f, func() {
				testhelpers.MustGit(t, root, "reset", "--hard", drifted)
				recordTestReaffirmation(t, root, bb, taskID, "identity")
			}
		}, changed},
		{"integration rewritten", func(t *testing.T) (firstStrictClaim, func()) {
			f := newFirstStrictClaim(t)
			f.mergeUnrelated(t, "dropped.txt")
			return f, func() {
				testhelpers.MustGit(t, f.root, "reset", "--hard", "HEAD~1")
				f.mergeUnrelated(t, "unrelated.txt")
			}
		}, changed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, move := tc.setup(t)
			f.duringSetup(t, move)

			_, err := ClaimTaskWithAuthority(f.root, f.taskID, acceptanceCoderAuthority(f.agentID))

			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("claim = %v, want %q", err, tc.want)
			}
			task := f.task(t)
			if task.Status != models.TaskStatusReady || task.AssignedTo != nil || task.AcceptanceSource != nil || task.Worktree != nil {
				t.Fatalf("refused claim published state: status=%s assigned=%v source=%v worktree=%v", task.Status, task.AssignedTo, task.AcceptanceSource, task.Worktree)
			}
			if f.resourcesExist(t) {
				t.Fatal("refused claim left its worktree or branch")
			}
		})
	}
}
