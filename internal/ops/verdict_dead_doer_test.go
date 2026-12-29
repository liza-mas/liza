package ops

import (
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/statevalidate"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// DEV-1324: a doer that died while its work was under review must not get its
// claim renewed by the rejection. The rework goes to whichever doer claims it
// first, while a live doer keeps its reservation.

const rejectedReworkReason = "count is stale"

// awaitingDoer is a live doer waiting for the verdict on the task.
func awaitingDoer(role, taskID string) models.Agent {
	doer := testhelpers.RegisteredTestAgent(role)
	doer.CurrentTask = &taskID
	return doer
}

// expireRegistration makes the row one whose process died long ago.
func expireRegistration(doer *models.Agent, now time.Time) {
	expired := now.Add(-time.Hour)
	doer.Heartbeat = expired.Add(-30 * time.Minute)
	doer.LeaseExpires = &expired
}

// newReviewingReworkFixture puts the rejected-handoff worktree fixture back
// under review, submitted by coder-1, whose row adjust changes.
func newReviewingReworkFixture(t *testing.T, adjust func(doer *models.Agent, now time.Time)) *rejectedHandoffFixture {
	t.Helper()
	fixture := newRejectedHandoffFixture(t, true)
	if err := db.For(fixture.stateFile).Modify(func(state *models.State) error {
		now := time.Now().UTC()
		task := state.FindTask(fixture.taskID)
		task.Status = models.TaskStatusReviewing
		task.RejectionReason = nil
		task.ReviewCommit = &fixture.branchSHA
		taskLease := now.Add(20 * time.Minute)
		task.LeaseExpires = &taskLease

		doer := awaitingDoer("coder", fixture.taskID)
		adjust(&doer, now)
		state.Agents["coder-1"] = doer
		state.Agents["coder-3"] = testhelpers.RegisteredTestAgent("coder")

		reviewer := state.Agents[fixture.reviewerID]
		reviewer.Status = models.AgentStatusReviewing
		state.Agents[fixture.reviewerID] = reviewer
		return nil
	}); err != nil {
		t.Fatalf("prepare reviewing task: %v", err)
	}
	return fixture
}

func rejectFixtureWork(t *testing.T, fixture *rejectedHandoffFixture, opts LifecycleRequestOptions) error {
	t.Helper()
	authority := models.AgentAuthority{ID: fixture.reviewerID, Generation: testhelpers.TestAgentGeneration}
	_, err := SubmitVerdictWithAuthorityAndOptions(fixture.projectRoot, fixture.taskID, "REJECTED", rejectedReworkReason, authority, "", fixture.branchSHA, opts)
	return err
}

// assertReworkReleased checks the rejection released the dead doer's claim and
// kept everything else the next doer and the reviewer need.
func assertReworkReleased(t *testing.T, before, after *models.State, taskID, holder string, rejected models.TaskStatus) {
	t.Helper()
	was, task := before.FindTask(taskID), after.FindTask(taskID)
	if task.Status != rejected {
		t.Fatalf("status = %s, want %s", task.Status, rejected)
	}
	if task.AssignedTo != nil || task.LeaseExpires != nil {
		t.Fatalf("dead claim survived the rejection: assigned_to=%v lease_expires=%v", optionalValue(task.AssignedTo), task.LeaseExpires)
	}
	if row, ok := after.Agents[holder]; ok {
		if row.CurrentTask != nil || row.Status != models.AgentStatusIdle {
			t.Errorf("dead holder still attached: status=%s current_task=%v", row.Status, optionalValue(row.CurrentTask))
		}
		if models.AgentRegistrationLive(row, time.Now().UTC(), models.AgentLivenessWindow(after.Config)) {
			t.Error("the release made the dead registration look live")
		}
	}
	if got := countHistoryEvents(task, models.TaskEventDoerClaimReleased); got != 1 {
		t.Fatalf("doer_claim_released events = %d, want 1", got)
	}
	release := task.History[len(task.History)-2]
	if release.Event != models.TaskEventDoerClaimReleased || optionalValue(release.PreviousAssignee) != holder || optionalValue(release.Reason) == "" {
		t.Errorf("release entry = %+v, want a reasoned release of %s just before the verdict", release, holder)
	}

	// The verdict, the reviewed revision and the prior work outlive the claim.
	verdict := task.History[len(task.History)-1]
	if verdict.Event != models.TaskEventRejected || optionalValue(verdict.Agent) != *was.ReviewingBy || optionalValue(verdict.Commit) != *was.ReviewCommit {
		t.Errorf("last history entry = %+v, want the reviewer's rejection of %s", verdict, *was.ReviewCommit)
	}
	if optionalValue(task.RejectionReason) != rejectedReworkReason {
		t.Errorf("rejection_reason = %q, want %q", optionalValue(task.RejectionReason), rejectedReworkReason)
	}
	if optionalValue(task.Worktree) != *was.Worktree || optionalValue(task.BaseCommit) != *was.BaseCommit {
		t.Errorf("worktree=%q base_commit=%q, want %q and %q", optionalValue(task.Worktree), optionalValue(task.BaseCommit), *was.Worktree, *was.BaseCommit)
	}
	if !reflect.DeepEqual(task.Output, was.Output) {
		t.Errorf("output = %+v, want %+v", task.Output, was.Output)
	}
	if task.ReviewCyclesTotal != was.ReviewCyclesTotal+1 || task.Iteration != was.Iteration {
		t.Errorf("review cycles = %d, iteration = %d; want %d and %d", task.ReviewCyclesTotal, task.Iteration, was.ReviewCyclesTotal+1, was.Iteration)
	}
}

// assertValidAfterVerdictGrace validates the state as watch sees it once the
// verdict handoff grace is over, when a leftover WAITING doer row is a defect.
func assertValidAfterVerdictGrace(t *testing.T, state *models.State, projectRoot, taskID string) {
	t.Helper()
	task := state.FindTask(taskID)
	for i := range task.History {
		task.History[i].Time = task.History[i].Time.Add(-2 * models.VerdictHandoffGrace)
	}
	if err := statevalidate.ValidateState(state, projectRoot, true, io.Discard); err != nil {
		t.Errorf("state is invalid once the verdict grace passed: %v", err)
	}
}

func TestSubmitVerdict_RejectionReleasesDeadDoer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		remove bool
		adjust func(doer *models.Agent, now time.Time)
	}{
		{name: "registration lease expired", adjust: expireRegistration},
		{name: "heartbeat stale without a lease", adjust: func(doer *models.Agent, now time.Time) {
			doer.LeaseExpires = nil
			doer.Heartbeat = now.Add(-time.Hour)
		}},
		{name: "no longer registered", remove: true, adjust: func(*models.Agent, time.Time) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// GIVEN work under review whose doer died before the verdict
			fixture := newReviewingReworkFixture(t, tc.adjust)
			if err := db.For(fixture.stateFile).Modify(func(state *models.State) error {
				state.FindTask(fixture.taskID).Output = []models.OutputEntry{{Desc: "child", DoneWhen: "done", Scope: "internal/ops", SpecRef: "README.md"}}
				if tc.remove {
					delete(state.Agents, "coder-1")
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			before := readClaimStateForTest(t, fixture.stateFile)

			// WHEN the reviewer rejects it
			if err := rejectFixtureWork(t, fixture, LifecycleRequestOptions{}); err != nil {
				t.Fatalf("reject: %v", err)
			}

			// THEN the claim is released and nothing else is lost
			after := readClaimStateForTest(t, fixture.stateFile)
			assertReworkReleased(t, before, after, fixture.taskID, "coder-1", models.TaskStatusRejected)
			resolver, _, err := loadResolver(fixture.projectRoot)
			if err != nil {
				t.Fatal(err)
			}
			if !models.IsRoleTaskReady(after, after.FindTask(fixture.taskID), "coder", resolver, time.Now().UTC()) {
				t.Error("released rework is not ready doer work, so the pool is not staffed for it")
			}
			assertValidAfterVerdictGrace(t, after, fixture.projectRoot, fixture.taskID)
		})
	}
}

// The run that showed the defect lost a code planner, not a coder.
func TestSubmitVerdict_RejectionReleasesDeadPlanner(t *testing.T) {
	t.Parallel()
	projectRoot := t.TempDir()
	stateFile, _ := testhelpers.SetupLizaDir(t, projectRoot)
	now := time.Now().UTC()
	planner, reviewer, taskID := "code-planner-1", "code-plan-reviewer-1", "plan-1"

	state := testhelpers.CreateValidState()
	task := testhelpers.BuildTaskByStatus(taskID, models.TaskStatusReviewing, now)
	task.Status = models.TaskStatusReviewingCodingPlan
	task.RolePair = "code-planning-pair"
	task.AssignedTo = &planner
	task.ReviewingBy = &reviewer
	taskLease := now.Add(20 * time.Minute)
	task.LeaseExpires = &taskLease
	state.Tasks = []models.Task{task}
	doer := awaitingDoer("code-planner", taskID)
	expireRegistration(&doer, now)
	state.Agents[planner] = doer
	reviewing := awaitingDoer("code-plan-reviewer", taskID)
	reviewing.Status = models.AgentStatusReviewing
	state.Agents[reviewer] = reviewing
	testhelpers.WriteInitialState(t, stateFile, state)
	before := readClaimStateForTest(t, stateFile)

	if _, err := SubmitVerdict(projectRoot, taskID, "REJECTED", rejectedReworkReason, reviewer, ""); err != nil {
		t.Fatalf("reject: %v", err)
	}

	assertReworkReleased(t, before, readClaimStateForTest(t, stateFile), taskID, planner, models.TaskStatusCodingPlanRejected)
}

// A registration that is still live keeps the claim, but the reservation ends
// with it: a stopped heartbeat earns no time the doer did not have.
func TestSubmitVerdict_RejectionNeverOutlastsRegistration(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		adjust func(doer *models.Agent, now time.Time)
	}{
		{name: "stale heartbeat under an unexpired lease", adjust: func(doer *models.Agent, now time.Time) {
			lease := now.Add(10 * time.Minute)
			doer.LeaseExpires = &lease
			doer.Heartbeat = lease.Add(-30 * time.Minute)
		}},
		{name: "heartbeat alone near the end of the window", adjust: func(doer *models.Agent, now time.Time) {
			doer.LeaseExpires = nil
			doer.Heartbeat = now.Add(-models.AgentLivenessWindow(models.Config{}) + time.Minute)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fixture := newReviewingReworkFixture(t, tc.adjust)
			before := readClaimStateForTest(t, fixture.stateFile)
			registration := before.Agents["coder-1"]
			want := registration.Heartbeat.Add(models.AgentLivenessWindow(before.Config))
			if registration.LeaseExpires != nil {
				want = *registration.LeaseExpires
			}

			if err := rejectFixtureWork(t, fixture, LifecycleRequestOptions{}); err != nil {
				t.Fatalf("reject: %v", err)
			}

			state := readClaimStateForTest(t, fixture.stateFile)
			task, doer := state.FindTask(fixture.taskID), state.Agents["coder-1"]
			if !doer.Heartbeat.Equal(registration.Heartbeat) || !reflect.DeepEqual(doer.LeaseExpires, registration.LeaseExpires) {
				t.Fatalf("rejection changed the doer's registration: heartbeat %s -> %s, lease %v -> %v",
					registration.Heartbeat, doer.Heartbeat, registration.LeaseExpires, doer.LeaseExpires)
			}
			if optionalValue(task.AssignedTo) != "coder-1" || task.LeaseExpires == nil {
				t.Fatalf("live registration lost its claim: assigned_to=%q lease=%v", optionalValue(task.AssignedTo), task.LeaseExpires)
			}
			if !task.LeaseExpires.Equal(want) {
				t.Fatalf("reservation ends %s, want the registration's own end %s", task.LeaseExpires, want)
			}
			if countHistoryEvents(task, models.TaskEventDoerClaimReleased) != 0 {
				t.Fatal("a live claim was recorded as released")
			}
		})
	}
}

// Once a capped reservation has lapsed without another heartbeat, the dead
// holder's WAITING row must not make the next doer's claim invalid.
func TestClaimTask_LapsedRejectedReworkDetachesDeadHolder(t *testing.T) {
	t.Parallel()
	fixture := newReviewingReworkFixture(t, func(*models.Agent, time.Time) {})
	if err := rejectFixtureWork(t, fixture, LifecycleRequestOptions{}); err != nil {
		t.Fatalf("reject: %v", err)
	}
	// GIVEN the holder died after the verdict and its reservation lapsed
	if err := db.For(fixture.stateFile).Modify(func(state *models.State) error {
		now := time.Now().UTC()
		doer := state.Agents["coder-1"]
		expireRegistration(&doer, now)
		state.Agents["coder-1"] = doer
		state.FindTask(fixture.taskID).LeaseExpires = doer.LeaseExpires
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := ClaimTask(fixture.projectRoot, fixture.taskID, "coder-2"); err != nil {
		t.Fatalf("ClaimTask(coder-2) on lapsed rework = %v", err)
	}

	assertReworkClaimedOnce(t, fixture, "coder-2")
}

// assertReworkClaimedOnce checks claimant is the only one that took the
// rework, in a valid state, on the branch the reviewer rejected.
func assertReworkClaimedOnce(t *testing.T, fixture *rejectedHandoffFixture, claimant string) {
	t.Helper()
	state := readClaimStateForTest(t, fixture.stateFile)
	task := state.FindTask(fixture.taskID)
	if task.Status != models.TaskStatusImplementing || optionalValue(task.AssignedTo) != claimant {
		t.Fatalf("task = %s assigned to %q, want IMPLEMENTING for %s", task.Status, optionalValue(task.AssignedTo), claimant)
	}
	if got := countHistoryEvents(task, models.TaskEventReassignedAfterRejection); got != 1 {
		t.Errorf("reassigned_after_rejection events = %d, want 1", got)
	}
	if row := state.Agents["coder-1"]; row.CurrentTask != nil {
		t.Errorf("previous holder still attached: %+v", row)
	}
	assertRejectedRecoveryMetadata(t, task, fixture)
	if head := strings.TrimSpace(testhelpers.MustGit(t, fixture.projectRoot, "rev-parse", fixture.branchName)); head != fixture.branchSHA {
		t.Errorf("task branch = %s, want the rejected revision %s", head, fixture.branchSHA)
	}
	if err := statevalidate.ValidateState(state, fixture.projectRoot, true, io.Discard); err != nil {
		t.Errorf("claimed state is invalid: %v", err)
	}
}

func TestClaimTask_ConcurrentClaimsOfReleasedReworkHaveOneWinner(t *testing.T) {
	t.Parallel()
	fixture := newReviewingReworkFixture(t, expireRegistration)
	if err := rejectFixtureWork(t, fixture, LifecycleRequestOptions{}); err != nil {
		t.Fatalf("reject: %v", err)
	}

	claimants := []string{"coder-2", "coder-3"}
	errs := make([]error, len(claimants))
	var wg sync.WaitGroup
	for i, claimant := range claimants {
		wg.Go(func() { _, errs[i] = ClaimTask(fixture.projectRoot, fixture.taskID, claimant) })
	}
	wg.Wait()

	if (errs[0] == nil) == (errs[1] == nil) {
		t.Fatalf("claims = %v, want exactly one winner", errs)
	}
	winner := claimants[0]
	if errs[0] != nil {
		winner = claimants[1]
	}
	assertReworkClaimedOnce(t, fixture, winner)
}

// A reviewer retrying its verdict call must not touch the doer that has since
// claimed the released rework.
func TestSubmitVerdict_ReplayAfterReclaimKeepsNewOwner(t *testing.T) {
	t.Parallel()
	fixture := newReviewingReworkFixture(t, expireRegistration)
	reviewing := readClaimStateForTest(t, fixture.stateFile).FindTask(fixture.taskID)
	request := LifecycleRequestOptions{RequestID: "verdict-1", ExpectedTransition: models.TaskTransitionID(reviewing)}
	if err := rejectFixtureWork(t, fixture, request); err != nil {
		t.Fatalf("reject: %v", err)
	}
	if _, err := ClaimTask(fixture.projectRoot, fixture.taskID, "coder-2"); err != nil {
		t.Fatalf("ClaimTask(coder-2) = %v", err)
	}
	before := snapshotClaimOwnership(t, fixture.stateFile, fixture.taskID)

	// Replayed or refused are both acceptable; changing the claim is not.
	replayErr := rejectFixtureWork(t, fixture, request)

	after := snapshotClaimOwnership(t, fixture.stateFile, fixture.taskID)
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("retried verdict (error %v) changed the new claim:\nbefore %+v\nafter  %+v", replayErr, before, after)
	}
	assertReworkClaimedOnce(t, fixture, "coder-2")
}

// Guard: a live doer keeps its rework from others and reclaims it itself.
func TestSubmitVerdict_RejectionKeepsLiveDoerRework(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		adjust func(doer *models.Agent, now time.Time)
	}{
		{name: "fresh lease", adjust: func(*models.Agent, time.Time) {}},
		{name: "heartbeat alone after submit", adjust: func(doer *models.Agent, _ time.Time) { doer.LeaseExpires = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fixture := newReviewingReworkFixture(t, tc.adjust)
			if err := rejectFixtureWork(t, fixture, LifecycleRequestOptions{}); err != nil {
				t.Fatalf("reject: %v", err)
			}
			rejected := snapshotClaimOwnership(t, fixture.stateFile, fixture.taskID)

			if _, err := ClaimTask(fixture.projectRoot, fixture.taskID, "coder-2"); err == nil {
				t.Fatal("another doer took rework reserved for a live doer")
			}
			if after := snapshotClaimOwnership(t, fixture.stateFile, fixture.taskID); !reflect.DeepEqual(after.task, rejected.task) {
				t.Fatalf("refused claim changed the task:\nbefore %+v\nafter  %+v", rejected.task, after.task)
			}

			// The waiting doer's next heartbeat extends the reservation.
			beat := time.Now().UTC().Add(30 * time.Minute)
			if err := db.WriteLivenessRecord(fixture.stateFile, db.LivenessRecord{
				AgentID: "coder-1", Generation: testhelpers.TestAgentGeneration, Seq: 1, Heartbeat: time.Now().UTC(), LeaseExpires: beat,
			}); err != nil {
				t.Fatal(err)
			}
			if lease := readClaimStateForTest(t, fixture.stateFile).FindTask(fixture.taskID).LeaseExpires; lease == nil || !lease.Equal(beat) {
				t.Fatalf("reservation after a heartbeat = %v, want %s", lease, beat)
			}

			if _, err := ClaimTask(fixture.projectRoot, fixture.taskID, "coder-1"); err != nil {
				t.Fatalf("live doer cannot reclaim its own rework: %v", err)
			}
			state := readClaimStateForTest(t, fixture.stateFile)
			task := state.FindTask(fixture.taskID)
			if optionalValue(task.AssignedTo) != "coder-1" || countHistoryEvents(task, models.TaskEventReclaimedAfterRejection) != 1 {
				t.Fatalf("rework = %s for %q, want one reclaim by coder-1", task.Status, optionalValue(task.AssignedTo))
			}
		})
	}
}

// Guard: a lapsed task lease alone never detaches a holder whose registration
// is live.
func TestClaimTask_LiveHolderIsNotDetachedFromRejectedRework(t *testing.T) {
	t.Parallel()
	fixture := newReviewingReworkFixture(t, func(*models.Agent, time.Time) {})
	if err := rejectFixtureWork(t, fixture, LifecycleRequestOptions{}); err != nil {
		t.Fatalf("reject: %v", err)
	}
	if err := db.For(fixture.stateFile).Modify(func(state *models.State) error {
		lapsed := time.Now().UTC().Add(-time.Minute)
		state.FindTask(fixture.taskID).LeaseExpires = &lapsed
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := ClaimTask(fixture.projectRoot, fixture.taskID, "coder-2"); err == nil {
		t.Fatal("claim displaced a live doer waiting on the task")
	}

	state := readClaimStateForTest(t, fixture.stateFile)
	if holder := state.Agents["coder-1"]; optionalValue(holder.CurrentTask) != fixture.taskID || holder.Status != models.AgentStatusWaiting {
		t.Fatalf("live holder was detached: %+v", holder)
	}
	if owner := optionalValue(state.FindTask(fixture.taskID).AssignedTo); owner != "coder-1" {
		t.Fatalf("assigned_to = %q, want coder-1", owner)
	}
}
