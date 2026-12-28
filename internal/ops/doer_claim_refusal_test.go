package ops

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/filelock"
	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/sessionvalidation"
	"github.com/liza-mas/liza/internal/statevalidate"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// refusalFixture is one claimable task and the doer whose claims it refuses.
type refusalFixture struct {
	root      string
	bb        *db.Blackboard
	authority models.AgentAuthority
}

func newRefusalFixture(t *testing.T) refusalFixture {
	t.Helper()
	root, _, bb, authority := setupOwnershipLifecycleClaim(t)
	return refusalFixture{root: root, bb: bb, authority: authority}
}

func (f refusalFixture) task(t *testing.T) *models.Task {
	t.Helper()
	task, err := f.bb.GetTask("task-1")
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func (f refusalFixture) modify(t *testing.T, mutate func(state *models.State, task *models.Task)) {
	t.Helper()
	modifyAcceptanceState(t, f.bb, func(state *models.State) { mutate(state, state.FindTask("task-1")) })
}

func (f refusalFixture) age(t *testing.T) {
	t.Helper()
	f.modify(t, func(_ *models.State, task *models.Task) {
		if task.ClaimRefusal != nil {
			task.ClaimRefusal.FirstAt = task.ClaimRefusal.FirstAt.Add(-DoerClaimRefusalMinDuration)
		}
	})
}

// refuse reports one refusal of the task as it is now.
func (f refusalFixture) refuse(t *testing.T, refusal error) bool {
	t.Helper()
	return f.refuseAt(t, f.authority, ReviewClaimBoundaryVersion(f.task(t)), refusal)
}

func (f refusalFixture) refuseAt(t *testing.T, authority models.AgentAuthority, boundary string, refusal error) bool {
	t.Helper()
	blocked, err := EscalateDoerClaimRefusal(DoerClaimRefusalInput{
		ProjectRoot: f.root, Authority: authority, Role: models.RoleCoder, TaskID: "task-1", Boundary: boundary, Err: refusal,
	})
	if err != nil {
		t.Fatalf("EscalateDoerClaimRefusal() error = %v", err)
	}
	return blocked
}

// requireCount asserts the recorded count; 0 means nothing is recorded.
func (f refusalFixture) requireCount(t *testing.T, want int) {
	t.Helper()
	got := 0
	if refusal := f.task(t).ClaimRefusal; refusal != nil {
		got = refusal.Count
	}
	if got != want {
		t.Fatalf("recorded refusals = %d, want %d", got, want)
	}
}

func TestEscalateDoerClaimRefusal_IdenticalMeansSameTextWithoutCommitIDs(t *testing.T) {
	t.Parallel()
	f := newRefusalFixture(t)
	const head = "preserved worktree HEAD %s does not descend from captured integration commit %s"

	f.refuse(t, fmt.Errorf(head, strings.Repeat("a", 40), strings.Repeat("b", 40)))
	f.refuse(t, fmt.Errorf(head, strings.Repeat("a", 40), "0123abc"))
	f.requireCount(t, 2)

	f.refuse(t, errors.New("worktree .worktrees/task-1 missing"))
	f.requireCount(t, 1)
}

func TestEscalateDoerClaimRefusal_DoersShareOneCount(t *testing.T) {
	t.Parallel()
	f := newRefusalFixture(t)
	other := models.AgentAuthority{ID: "coder-2", Generation: "ownership-generation-2"}
	f.modify(t, func(state *models.State, _ *models.Task) {
		agent := testhelpers.RegisteredTestAgent(models.RoleCoder)
		agent.Generation = other.Generation
		state.Agents[other.ID] = agent
	})
	boundary := ReviewClaimBoundaryVersion(f.task(t))
	refusal := errors.New("worktree broken")

	f.refuseAt(t, f.authority, boundary, refusal)
	f.refuseAt(t, other, boundary, refusal)
	f.age(t)
	if !f.refuseAt(t, other, boundary, refusal) {
		t.Fatal("third identical refusal did not block across doers")
	}
}

// What the type or the refusing site says is not the task's fault neither
// counts nor disturbs the count of refusals that are.
func TestEscalateDoerClaimRefusal_ExcludedRefusalsLeaveCountAlone(t *testing.T) {
	t.Parallel()
	f := newRefusalFixture(t)
	counted := errors.New("worktree broken")
	f.refuse(t, counted)
	f.refuse(t, counted)
	f.age(t)
	before := f.task(t).ClaimRefusal

	for name, refusal := range map[string]error{
		"lock":          &filelock.LockError{Type: filelock.LockErrorTimeout, Message: "state lock"},
		"halt":          ErrSystemHalted,
		"degraded":      ErrAgentDegraded,
		"setup command": &PostWorktreeSetupError{},
		"preflight":     sessionvalidation.ErrPreflight,
		"authority":     &AgentAuthorityError{AgentID: "coder-1"},
		"marked":        claimNotTaskFault(errors.New("integration branch missing")),
	} {
		if f.refuse(t, fmt.Errorf("claim-task: %w", refusal)) {
			t.Fatalf("%s refusal blocked the task", name)
		}
		if got := f.task(t).ClaimRefusal; !reflect.DeepEqual(got, before) {
			t.Fatalf("%s refusal changed the count: %+v, want %+v", name, got, before)
		}
	}
	if !f.refuse(t, counted) {
		t.Fatal("the third counted refusal did not block")
	}
}

// Current state can show a refusal is stale or someone else's doing.
func TestEscalateDoerClaimRefusal_StateThatDropsARefusal(t *testing.T) {
	t.Parallel()
	prepare := func(state *models.State, task *models.Task, actor, generation string) {
		task.Lifecycle = &models.TaskLifecycle{Revision: 1}
		task.Lifecycle.Preparation = &models.LifecyclePreparation{
			LifecycleIdentity: models.LifecycleIdentity{
				Operation: claimTaskOperation, Actor: actor, GenerationDigest: lifecycleDigest([]byte(generation)),
				ExpectedTransition: models.TaskTransitionID(task), PayloadDigest: lifecycleDigest(nil),
			},
			Boundary: models.TaskTransitionID(task),
		}
	}
	registerOther := func(state *models.State, lease time.Duration) {
		agent := testhelpers.RegisteredTestAgent(models.RoleCoder)
		agent.Generation = "other-generation"
		expires := time.Now().UTC().Add(lease)
		agent.LeaseExpires = &expires
		state.Agents["coder-2"] = agent
	}
	for _, tc := range []struct {
		name   string
		change func(state *models.State, task *models.Task)
		want   int
	}{
		{"nothing changed", func(*models.State, *models.Task) {}, 1},
		{"the task moved", func(_ *models.State, task *models.Task) {
			task.History = append(task.History, models.TaskHistoryEntry{Time: time.Now().UTC(), Event: models.TaskEventUnblocked})
		}, 0},
		{"a live doer is preparing its claim", func(state *models.State, task *models.Task) {
			registerOther(state, time.Hour)
			prepare(state, task, "coder-2", "other-generation")
		}, 0},
		{"the preparing doer is dead", func(state *models.State, task *models.Task) {
			registerOther(state, -time.Hour)
			prepare(state, task, "coder-2", "other-generation")
		}, 1},
		{"the preparing doer restarted", func(state *models.State, task *models.Task) {
			registerOther(state, time.Hour)
			prepare(state, task, "coder-2", "earlier-generation")
		}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRefusalFixture(t)
			boundary := ReviewClaimBoundaryVersion(f.task(t))
			f.modify(t, tc.change)

			f.refuseAt(t, f.authority, boundary, errors.New("worktree broken"))

			f.requireCount(t, tc.want)
		})
	}

	t.Run("a dependency is no longer satisfied", func(t *testing.T) {
		f := newRefusalFixture(t)
		boundary := ReviewClaimBoundaryVersion(f.task(t))
		f.modify(t, func(state *models.State, task *models.Task) {
			task.DependsOn = []string{"task-2"}
			state.Tasks = append(state.Tasks, testhelpers.BuildTaskByStatus("task-2", models.TaskStatusReady, time.Now().UTC()))
		})

		f.refuseAt(t, f.authority, boundary, errors.New("worktree broken"))

		f.requireCount(t, 0)
	})
}

// Advancing the lifecycle would retire a concurrent claim's preparation, so a
// count write must change nothing but the count.
func TestEscalateDoerClaimRefusal_CountWriteTouchesOnlyTheCount(t *testing.T) {
	t.Parallel()
	f := newRefusalFixture(t)
	before := f.task(t)

	f.refuse(t, errors.New("worktree broken"))

	after := f.task(t)
	if after.ClaimRefusal == nil {
		t.Fatal("refusal was not counted")
	}
	after.ClaimRefusal = nil
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("count write changed the task:\n got %+v\nwant %+v", after, before)
	}
}

func TestEscalateDoerClaimRefusal_HaltedSystemBlocksNothing(t *testing.T) {
	t.Parallel()
	f := newRefusalFixture(t)
	refusal := errors.New("worktree broken")
	f.refuse(t, refusal)
	f.refuse(t, refusal)
	f.age(t)
	f.modify(t, func(state *models.State, _ *models.Task) { state.Config.Mode = models.SystemModePaused })

	blocked, err := EscalateDoerClaimRefusal(DoerClaimRefusalInput{
		ProjectRoot: f.root, Authority: f.authority, Role: models.RoleCoder, TaskID: "task-1",
		Boundary: ReviewClaimBoundaryVersion(f.task(t)), Err: refusal,
	})

	if blocked || !errors.Is(err, ErrSystemHalted) {
		t.Fatalf("EscalateDoerClaimRefusal() while paused = %v, %v; want the halt", blocked, err)
	}
	f.requireCount(t, 2)
}

func TestClaimTask_SuccessClearsRefusalCount(t *testing.T) {
	t.Parallel()
	f := newRefusalFixture(t)
	f.refuse(t, errors.New("worktree broken"))
	f.requireCount(t, 1)

	if _, err := ClaimTaskWithAuthority(f.root, "task-1", f.authority); err != nil {
		t.Fatal(err)
	}

	f.requireCount(t, 0)
}

// Faults of the project or the claimant are marked where they are refused, so
// the claims below fail without charging the task.
func TestClaimTask_FaultsOutsideTheTaskAreNotCounted(t *testing.T) {
	for _, tc := range []struct {
		name    string
		breakIt func(t *testing.T, f refusalFixture)
		want    string
	}{
		{"integration branch does not resolve", func(t *testing.T, f refusalFixture) {
			f.modify(t, func(state *models.State, _ *models.Task) { state.Config.IntegrationBranch = "no-such-branch" })
		}, "failed to get integration branch commit"},
		{"claimant is busy", func(t *testing.T, f refusalFixture) {
			f.modify(t, func(state *models.State, _ *models.Task) {
				agent := state.Agents[f.authority.ID]
				agent.CurrentTask = testhelpers.StringPtr("task-other")
				state.Agents[f.authority.ID] = agent
			})
		}, "is already working on task"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRefusalFixture(t)
			tc.breakIt(t, f)

			_, err := ClaimTaskWithAuthority(f.root, "task-1", f.authority)

			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ClaimTaskWithAuthority() = %v, want %q", err, tc.want)
			}
			f.refuse(t, err)
			f.requireCount(t, 0)
		})
	}
}

// Integration moving during a preserved claim refuses it in a busy run however
// healthy the task is.
func TestClaimTask_IntegrationMoveDuringPreservedClaimIsNotCounted(t *testing.T) {
	fixture := newPreservedInitialClaimFixture(t)
	later := advancePreservedClaimIntegration(t, fixture.projectRoot, "later.txt", "later\n", "Advance integration later")
	testhelpers.MustGit(t, fixture.projectRoot, "branch", "-f", "integration", later+"~1")
	testClaimTaskHooks = &claimTaskTestHooks{beforePhase3Modify: func() {
		testhelpers.MustGit(t, fixture.projectRoot, "branch", "-f", "integration", later)
	}}
	t.Cleanup(func() { testClaimTaskHooks = nil })

	_, err := ClaimTask(fixture.projectRoot, fixture.taskID, fixture.agentID)

	if err == nil || !strings.Contains(err.Error(), "integration ref changed") {
		t.Fatalf("ClaimTask() = %v, want the moved integration ref", err)
	}
	if claimRefusalCounts(err) {
		t.Fatalf("refusal %v counts against the task", err)
	}
}

// The marker must stay invisible to every classification of the wrapped error.
func TestClaimNotTaskFault_KeepsTextAndCause(t *testing.T) {
	t.Parallel()
	cause := fmt.Errorf("failed to create worktree: %w", ErrSystemHalted)
	marked := claimNotTaskFault(cause)
	if marked.Error() != cause.Error() || !errors.Is(marked, ErrSystemHalted) {
		t.Fatalf("marked error = %v, want the text and cause of %v", marked, cause)
	}
	if claimNotTaskFault(nil) != nil {
		t.Fatal("marking no error produced one")
	}
}

// An allocation block is dropped when integration moves after the refusal. The
// next refusal must try again although the count already passed the threshold.
func TestEscalateDoerClaimRefusal_DroppedAllocationBlockIsRetried(t *testing.T) {
	t.Parallel()
	root, taskID, _, agentID, bb := completeAcceptanceScenario(t)
	resetAcceptanceTaskForClaim(t, bb, taskID, agentID, dropParentAllocation)
	escalate := func(beforeEscalation func()) bool {
		t.Helper()
		boundary := ReviewClaimBoundaryVersion(readAcceptanceState(t, bb).FindTask(taskID))
		refusal := refuseAcceptanceClaim(t, root, taskID, agentID)
		beforeEscalation()
		blocked, err := EscalateDoerClaimRefusal(DoerClaimRefusalInput{
			ProjectRoot: root, Authority: acceptanceCoderAuthority(agentID), Role: models.RoleCoder, TaskID: taskID, Boundary: boundary, Err: refusal,
		})
		if err != nil {
			t.Fatal(err)
		}
		return blocked
	}
	unchanged := func() {}
	for attempt := 1; attempt < DoerClaimRefusalThreshold; attempt++ {
		if escalate(unchanged) {
			t.Fatalf("blocked on attempt %d", attempt)
		}
	}

	if escalate(func() { testhelpers.MustGit(t, root, "commit", "--allow-empty", "-m", "test: advance integration") }) {
		t.Fatal("blocked on a refusal observed at an older integration commit")
	}
	if !escalate(unchanged) {
		t.Fatal("the refusal after a dropped block did not block")
	}
}

// A failed Git read of the carrier stays unclassified, and is now counted like
// any other refusal.
func TestEscalateDoerClaimRefusal_UnclassifiedAcceptanceRefusalIsCounted(t *testing.T) {
	t.Parallel()
	f := newRefusalFixture(t)
	refusal := &AcceptanceEvidenceError{TaskID: "task-1", Field: "acceptance.source", Reason: "cannot read carrier", Claim: &AcceptanceClaimObservation{Digest: "observed"}}
	for range DoerClaimRefusalThreshold - 1 {
		f.refuse(t, refusal)
	}
	f.age(t)
	if !f.refuse(t, refusal) {
		t.Fatal("repeated unclassified acceptance refusal did not block")
	}
	if reason := f.task(t).BlockedReason; reason == nil || !strings.HasPrefix(*reason, "claim_refused_repeatedly: ") || !strings.Contains(*reason, "cannot read carrier") {
		t.Fatalf("blocked_reason = %v", reason)
	}
}

// After block, repair and unblock, a task that failed integration is claimed
// from its initial status and must still be an integration fix.
func TestEscalateDoerClaimRefusal_IntegrationFixSurvivesBlockAndUnblock(t *testing.T) {
	t.Parallel()
	t.Run("claim", func(t *testing.T) { checkRefusedIntegrationFix(t, "") })
	t.Run("direct", func(t *testing.T) { checkRefusedIntegrationFix(t, "coder-1") })
}

func checkRefusedIntegrationFix(t *testing.T, assignTo string) {
	const reviewer = "code-reviewer-1"
	// GIVEN an INTEGRATION_FAILED task whose worktree is gone, blocked by its refusals
	f := newRefusalFixture(t)
	g := git.New(f.root)
	worktree, approved := createClaimReviewWorktree(t, f.root, "task-1")
	base := testhelpers.MustGit(t, f.root, "rev-parse", "integration")
	f.modify(t, func(state *models.State, task *models.Task) {
		*task = testhelpers.BuildTaskByStatus(task.ID, models.TaskStatusApproved, time.Now().UTC())
		task.Worktree, task.BaseCommit, task.ReviewCommit = &worktree, &base, &approved
		task.ApprovedBy = testhelpers.StringPtr(reviewer)
		task.Approvals = []models.Approval{{Agent: reviewer, Provider: "fixture", Timestamp: time.Now().UTC()}}
		task.Iteration = 1
		task.History = append(task.History, models.TaskHistoryEntry{Time: time.Now().UTC(), Event: models.TaskEventPreExecutionCheckpoint, Agent: &f.authority.ID,
			Extra: map[string]any{"intent": "repair review text", "validation_plan": "check review.txt", "tdd_not_required": "text-only conflict in review.txt"}})
		state.Agents["orchestrator-1"] = testhelpers.RegisteredTestAgent(models.RoleOrchestrator)
	})
	pb, err := loadPipelineBundle(f.root)
	if err != nil {
		t.Fatal(err)
	}
	if err := markIntegrationFailed(f.bb, "task-1", reviewer, IntegrationReasonMergeConflict, "", pb); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(f.root, worktree)); err != nil {
		t.Fatal(err)
	}
	for attempt := 1; attempt <= DoerClaimRefusalThreshold; attempt++ {
		boundary := ReviewClaimBoundaryVersion(f.task(t))
		_, claimErr := ClaimTaskWithAuthority(f.root, "task-1", f.authority)
		if claimErr == nil {
			t.Fatal("claim succeeded without a worktree")
		}
		f.refuseAt(t, f.authority, boundary, claimErr)
		f.age(t)
	}
	if task := f.task(t); task.Status != models.TaskStatusBlocked {
		t.Fatalf("status = %s, want BLOCKED", task.Status)
	}

	// WHEN the orchestrator re-attaches the worktree and unblocks, and a doer claims
	if err := g.RemoveWorktreeDir("task-1"); err != nil {
		t.Fatal(err)
	}
	if err := g.AttachWorktree("task-1", "task/task-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := UnblockTask(f.root, "task-1", assignTo, "worktree re-attached", "orchestrator-1"); err != nil {
		t.Fatal(err)
	}
	if assignTo == "" {
		if _, err := ClaimTaskWithAuthority(f.root, "task-1", f.authority); err != nil {
			t.Fatalf("claim after the repair: %v", err)
		}
	}

	// THEN the doer still gets integration-fix work, in a valid state
	if task := f.task(t); !task.IntegrationFix || task.ClaimRefusal != nil {
		t.Fatalf("integration_fix = %v claim_refusal = %+v, want an integration fix with no count", task.IntegrationFix, task.ClaimRefusal)
	}
	state, err := f.bb.Read()
	if err != nil {
		t.Fatal(err)
	}
	if err := statevalidate.ValidateState(state, f.root, true, io.Discard); err != nil {
		t.Fatalf("state after the claim is invalid: %v", err)
	}
	task := state.FindTask("task-1")
	if task.ReviewCommit != nil || task.ApprovedBy != nil || task.ApprovalCount() != 0 || task.IntegrationFailure != nil || task.MergeCommit != nil {
		t.Fatal("resumed repair inherited stale submission evidence")
	}
	if err := WriteCheckpointWithAuthority(f.root, &WriteCheckpointInput{TaskID: task.ID, AgentID: f.authority.ID,
		Intent: "repair the conflict", ValidationPlan: "check review.txt", TDDNotRequired: "text-only edit", FilesToModify: []string{"review.txt"}}, f.authority); err != nil {
		t.Fatal(err)
	}
	wt := g.GetWorktreePath(task.ID)
	if err := os.WriteFile(filepath.Join(wt, "review.txt"), []byte("repaired\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testhelpers.MustGit(t, wt, "commit", "-am", "Repair the conflict")
	repaired := testhelpers.MustGit(t, wt, "rev-parse", "HEAD")
	_, err = SubmitForReviewWithAuthority(f.root, task.ID, repaired, f.authority)
	if err != nil {
		t.Fatal(err)
	}
	registerAcceptanceReviewer(t, f.bb, reviewer)
	claim, err := ClaimReviewerTask(ClaimReviewerTaskInput{ProjectRoot: f.root, TaskID: task.ID, AgentID: reviewer})
	if err != nil {
		t.Fatal(err)
	}
	if claim.ReviewCommit != repaired || f.task(t).ApprovalCount() != 0 {
		t.Fatal("the previous reviewer must review the repaired commit with a fresh quorum")
	}
}

// Without the history event validation requires, setting the flag would refuse
// the block itself and leave the task retried forever.
func TestEscalateDoerClaimRefusal_IntegrationFailedWithoutEventStillBlocks(t *testing.T) {
	t.Parallel()
	f := newRefusalFixture(t)
	f.modify(t, func(_ *models.State, task *models.Task) { task.Status = models.TaskStatusIntegrationFailed })
	refusal := errors.New("worktree broken")
	f.refuse(t, refusal)
	f.refuse(t, refusal)
	f.age(t)
	if !f.refuse(t, refusal) {
		t.Fatal("task was not blocked")
	}
	if f.task(t).IntegrationFix {
		t.Fatal("integration_fix set without an INTEGRATION_FAILED event")
	}
}
