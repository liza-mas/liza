package ops

import (
	stderrors "errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/pipeline"
	"github.com/liza-mas/liza/internal/statevalidate"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// Issue 244: submit-for-review runs inside the submitter's provider session, so
// a conflict it reports must not free the worktree while that session lives.

const (
	conflictSubmitter  = "coder-1"
	conflictClaimant   = "coder-2"
	conflictGeneration = "submitter-generation"
)

type submitConflictFixture struct {
	root, taskID, commit string
	bb                   *db.Blackboard
	authority            models.AgentAuthority
	release              ClaimReleasePipeline
}

// newSubmitConflictFixture registers both doers on a task whose submission
// meets a merge conflict. submitter adjusts coder-1's row before submission.
func newSubmitConflictFixture(t *testing.T, submitter func(*models.Agent)) *submitConflictFixture {
	t.Helper()
	root, taskID, commit, agentID, bb := setupRebaseConflictScenario(t)
	if agentID != conflictSubmitter {
		t.Fatalf("fixture submitter = %s, want %s", agentID, conflictSubmitter)
	}
	testhelpers.AssertNoError(t, bb.Modify(func(state *models.State) error {
		agent := testhelpers.RegisteredTestAgent("coder")
		agent.Generation = conflictGeneration
		agent.Status = models.AgentStatusWorking
		agent.CurrentTask = &taskID
		if submitter != nil {
			submitter(&agent)
		}
		state.Agents[conflictSubmitter] = agent
		state.Agents[conflictClaimant] = testhelpers.RegisteredTestAgent("coder")
		return nil
	}))
	cfg, err := pipeline.LoadFrozen(root)
	testhelpers.AssertNoError(t, err)
	resolver := pipeline.NewResolver(cfg)
	return &submitConflictFixture{
		root: root, taskID: taskID, commit: commit, bb: bb,
		authority: models.AgentAuthority{ID: conflictSubmitter, Generation: conflictGeneration},
		release:   ClaimReleasePipeline{Transitions: BuildPipelineTransitions(resolver), Resolver: resolver},
	}
}

func (f *submitConflictFixture) submit(t *testing.T) error {
	t.Helper()
	_, err := SubmitForReviewWithAuthority(f.root, f.taskID, f.commit, f.authority)
	var failed *IntegrationFailedError
	if !stderrors.As(err, &failed) || failed.Reason != IntegrationReasonMergeConflict {
		t.Fatalf("submit error = %v, want a merge conflict", err)
	}
	return err
}

func (f *submitConflictFixture) read(t *testing.T) (*models.State, *models.Task) {
	t.Helper()
	state, err := f.bb.Read()
	testhelpers.AssertNoError(t, err)
	task := state.FindTask(f.taskID)
	if task == nil {
		t.Fatalf("task %s not found", f.taskID)
	}
	return state, task
}

func (f *submitConflictFixture) assertSecondClaimRefused(t *testing.T) {
	t.Helper()
	_, err := ClaimTask(f.root, f.taskID, conflictClaimant)
	if err == nil {
		t.Fatalf("%s claimed the task while %s's session still held its worktree", conflictClaimant, conflictSubmitter)
	}
	if !strings.Contains(err.Error(), conflictSubmitter) {
		t.Errorf("refusal = %v, want it to name the holder %s", err, conflictSubmitter)
	}
	state, task := f.read(t)
	if task.Status != models.TaskStatusIntegrationFailed {
		t.Errorf("task status after a refused claim = %s, want INTEGRATION_FAILED", task.Status)
	}
	if current := state.Agents[conflictClaimant].CurrentTask; current != nil {
		t.Errorf("refused claimant holds %s", *current)
	}
}

func TestSubmitConflictHoldsTaskUntilSubmitterSessionEnds(t *testing.T) {
	t.Parallel()
	f := newSubmitConflictFixture(t, nil)
	f.submit(t)

	// WHEN the submitter's session is still live, its supervisor beating
	f.assertSecondClaimRefused(t)

	// WHEN that session ends but the same supervisor keeps running
	_, err := ReleaseAgentAfterExit(f.bb, f.authority, f.release)
	testhelpers.AssertNoError(t, err)
	released, freed := f.read(t)
	if submitter := released.Agents[conflictSubmitter]; freed.AssignedTo != nil || freed.LeaseExpires != nil || submitter.CurrentTask != nil || submitter.Status != models.AgentStatusIdle {
		t.Errorf("after the exit release: assigned %v, lease %v, submitter %s on %v, want all released", freed.AssignedTo, freed.LeaseExpires, submitter.Status, submitter.CurrentTask)
	}
	now := time.Now().UTC()
	testhelpers.AssertNoError(t, db.WriteLivenessRecord(f.bb.GetStatePath(), db.LivenessRecord{
		AgentID: conflictSubmitter, Generation: conflictGeneration,
		Seq: now.UnixNano(), Heartbeat: now, LeaseExpires: now.Add(30 * time.Minute),
	}))

	// THEN any doer may take the integration fix
	result, err := ClaimTask(f.root, f.taskID, conflictClaimant)
	if err != nil {
		t.Fatalf("claim after the submitter's session ended: %v", err)
	}
	if !result.IntegrationFix {
		t.Error("claim is not an integration fix")
	}
	state, task := f.read(t)
	if !state.Agents[conflictSubmitter].Heartbeat.Equal(now) {
		t.Fatal("the submitter's later heartbeat did not apply; the test no longer covers a live supervisor")
	}
	if task.AssignedTo == nil || *task.AssignedTo != conflictClaimant {
		t.Errorf("assigned_to = %v, want %s", task.AssignedTo, conflictClaimant)
	}
}

// A submitter that died without its exit release holds nothing once its
// registration expires, and the claim that takes over leaves a valid state.
func TestIntegrationFixClaimClearsExpiredSubmitterHold(t *testing.T) {
	t.Parallel()
	for _, retained := range []bool{false, true} {
		t.Run(map[bool]string{false: "free claimant", true: "claimant releases another assignment"}[retained], func(t *testing.T) {
			t.Parallel()
			f := newSubmitConflictFixture(t, nil)
			f.submit(t)
			expired := time.Now().UTC().Add(-time.Hour)
			testhelpers.AssertNoError(t, f.bb.Modify(func(state *models.State) error {
				full := testhelpers.CreateValidState()
				full.Config.IntegrationBranch = state.Config.IntegrationBranch
				full.Tasks, full.Agents = state.Tasks, state.Agents
				*state = *full
				task := state.FindTask(f.taskID)
				task.DoneWhen, task.Scope, task.SpecRef = "done", "scope", "specs/vision.md"
				submitter := state.Agents[conflictSubmitter]
				submitter.Heartbeat, submitter.LeaseExpires = expired, &expired
				state.Agents[conflictSubmitter] = submitter
				if retained {
					other := testhelpers.BuildTaskByStatus("retained", models.TaskStatusRejected, time.Now().UTC())
					other.AssignedTo, other.BaseCommit = testhelpers.StringPtr(conflictClaimant), task.BaseCommit
					state.Tasks = append(state.Tasks, other)
				}
				return nil
			}))

			if _, err := ClaimTask(f.root, f.taskID, conflictClaimant); err != nil {
				t.Fatalf("claim after the submitter's registration expired: %v", err)
			}

			state, task := f.read(t)
			if task.AssignedTo == nil || *task.AssignedTo != conflictClaimant || task.Status != models.TaskStatusImplementing {
				t.Errorf("task = %s assigned %v, want IMPLEMENTING by %s", task.Status, task.AssignedTo, conflictClaimant)
			}
			submitter := state.Agents[conflictSubmitter]
			if submitter.Status != models.AgentStatusIdle || submitter.CurrentTask != nil {
				t.Errorf("dead submitter = %s on %v, want IDLE with no task", submitter.Status, submitter.CurrentTask)
			}
			if submitter.LeaseExpires == nil || !submitter.LeaseExpires.Equal(expired) || !submitter.Heartbeat.Equal(expired) {
				t.Errorf("dead submitter lease %v heartbeat %v, want both still %v", submitter.LeaseExpires, submitter.Heartbeat, expired)
			}
			if retained && state.FindTask("retained").AssignedTo != nil {
				t.Error("claimant kept its other assignment")
			}
			if err := statevalidate.ValidateState(state, f.root, true, io.Discard); err != nil {
				t.Errorf("state after the takeover is invalid: %v", err)
			}
		})
	}
}

// The submitter keeps assigned_to so that recovery finds its running process.
func TestRecoverTaskRefusesConflictHeldByRunningSubmitter(t *testing.T) {
	t.Parallel()
	f := newSubmitConflictFixture(t, nil)
	f.submit(t)

	_, err := RecoverTask(f.root, f.taskID, false, "operator recovery")
	if err == nil || !strings.Contains(err.Error(), "still running") {
		t.Fatalf("recover-task = %v, want a refusal naming the running submitter", err)
	}
	if _, task := f.read(t); task.Status != models.TaskStatusIntegrationFailed || task.AssignedTo == nil {
		t.Errorf("task after the refusal = %s assigned %v, want it unchanged", task.Status, task.AssignedTo)
	}
}

// An unexpired registration lease alone keeps the submitter live: the conflict
// must not drop that lease and leave only an old heartbeat behind the hold.
func TestSubmitConflictKeepsRegistrationLeaseBehindHold(t *testing.T) {
	t.Parallel()
	lease := time.Now().UTC().Add(20 * time.Minute)
	f := newSubmitConflictFixture(t, func(agent *models.Agent) {
		agent.Heartbeat = time.Now().UTC().Add(-10 * time.Minute)
		agent.LeaseExpires = &lease
	})
	f.submit(t)

	state, _ := f.read(t)
	if got := state.Agents[conflictSubmitter].LeaseExpires; got == nil || !got.Equal(lease) {
		t.Errorf("registration lease after the conflict = %v, want %v", got, lease)
	}
	f.assertSecondClaimRefused(t)
}

func TestSubmitConflictTellsSubmitterToStop(t *testing.T) {
	t.Parallel()
	f := newSubmitConflictFixture(t, nil)
	err := f.submit(t)

	var lifecycle *LifecycleError
	if !stderrors.As(err, &lifecycle) {
		t.Fatalf("submit error = %v, want a lifecycle result", err)
	}
	got := lifecycle.Outcome
	if got.Outcome != models.LifecycleAlreadyTransitioned || got.SafeAction != string(LifecycleSafeActionStop) || got.Effects != string(LifecycleEffectsCommitted) {
		t.Errorf("result = %s/%s effects=%s, want ALREADY_TRANSITIONED/stop effects=committed", got.Outcome, got.SafeAction, got.Effects)
	}
	_, task := f.read(t)
	if got.TaskStatus != models.TaskStatusIntegrationFailed || got.TransitionID != models.TaskTransitionID(task) {
		t.Errorf("observed task = %s at %s, want the committed INTEGRATION_FAILED at %s", got.TaskStatus, got.TransitionID, models.TaskTransitionID(task))
	}
	if got.RequestID != "" {
		t.Errorf("request_id = %q, want none: the caller supplied no request", got.RequestID)
	}
}

// The result names the request of a caller that supplied one, so the caller
// can match the two.
func TestSubmitConflictReportsExplicitRequestID(t *testing.T) {
	t.Parallel()
	f := newSubmitConflictFixture(t, nil)
	_, task := f.read(t)
	request := LifecycleRequestOptions{RequestID: "conflicting-submission", ExpectedTransition: models.TaskTransitionID(task)}

	_, err := SubmitForReviewWithAuthorityAndOptions(f.root, f.taskID, f.commit, f.authority, request)

	var lifecycle *LifecycleError
	if !stderrors.As(err, &lifecycle) {
		t.Fatalf("submit error = %v, want a lifecycle result", err)
	}
	if got := lifecycle.Outcome; got.Outcome != models.LifecycleAlreadyTransitioned || got.RequestID != request.RequestID {
		t.Errorf("result = %s for request %q, want ALREADY_TRANSITIONED for %q", got.Outcome, got.RequestID, request.RequestID)
	}
}

// A session that outlived its claim must not release the next owner's.
func TestReleaseAgentAfterExitKeepsAnotherDoersClaim(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	lease := now.Add(30 * time.Minute)
	f := newC6Fixture(t, func(s *models.State) {
		task := testhelpers.BuildTaskByStatus("task-1", models.TaskStatusImplementing, now)
		task.AssignedTo, task.LeaseExpires = testhelpers.StringPtr(conflictClaimant), &lease
		s.Tasks = []models.Task{task}
		for id, status := range map[string]models.AgentStatus{
			conflictSubmitter: models.AgentStatusWaiting, conflictClaimant: models.AgentStatusWorking,
		} {
			agent := c6LiveAgent("coder", now)
			agent.Status, agent.CurrentTask = status, testhelpers.StringPtr("task-1")
			agent.PID = os.Getpid()
			s.Agents[id] = agent
		}
	})
	before := *f.read(t).FindTask("task-1")

	released, err := ReleaseAgentAfterExit(f.bb, c6Authority(conflictSubmitter), f.release)
	testhelpers.AssertNoError(t, err)

	state := f.read(t)
	task := state.FindTask("task-1")
	if task.Status != before.Status || task.AssignedTo == nil || *task.AssignedTo != conflictClaimant || task.LeaseExpires == nil {
		t.Errorf("task = status %s assigned %v lease %v, want %s's claim intact", task.Status, task.AssignedTo, task.LeaseExpires, conflictClaimant)
	}
	if got, want := models.TaskTransitionID(task), models.TaskTransitionID(&before); got != want {
		t.Errorf("task boundary moved from %s to %s", want, got)
	}
	if released != (ReleasedTaskClaim{}) {
		t.Errorf("released = %+v, want none", released)
	}
	if agent := state.Agents[conflictSubmitter]; agent.Status != models.AgentStatusIdle || agent.CurrentTask != nil {
		t.Errorf("departed agent = %s on %v, want IDLE with no task", agent.Status, agent.CurrentTask)
	}
}
