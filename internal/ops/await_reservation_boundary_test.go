package ops

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/roles"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// Issue 186: a reviewer waiting in await-resubmission holds the task only
// against other reviewers. Taking or dropping that hold must not cancel the
// work its doer has in flight. None of these tests is parallel: they install
// package test hooks.

const (
	boundaryDoer     = "coder-1"
	boundaryReviewer = "code-reviewer-1"
	boundaryTask     = "task-1"
)

// reservationActor is the rejecting reviewer taking and dropping its wait.
type reservationActor struct {
	f           assignmentPreflightFixture
	reservation *reviewReservation
}

func (a *reservationActor) authority() *models.AgentAuthority {
	return &models.AgentAuthority{ID: boundaryReviewer, Generation: lifecycleGenerationA}
}

func (a *reservationActor) acquire(t *testing.T) {
	t.Helper()
	ownership, err := acquireReviewOwnershipSnapshot(a.f.bb, boundaryReviewer, boundaryTask, a.authority(), time.Minute)
	if err != nil {
		t.Fatalf("acquire review ownership: %v", err)
	}
	a.reservation = ownership.reservation
}

func (a *reservationActor) release(t *testing.T) {
	t.Helper()
	lost, err := releaseReviewOwnership(a.f.bb, boundaryReviewer, boundaryTask, a.authority(), a.reservation, false)
	if err != nil || lost != nil {
		t.Fatalf("release review ownership = %+v, %v", lost, err)
	}
}

// newRejectedBoundaryFixture is a task its reviewer rejected, still assigned to
// its doer.
func newRejectedBoundaryFixture(t *testing.T, prerequisites bool) (assignmentPreflightFixture, *reservationActor) {
	t.Helper()
	f := newAssignmentPreflightFixture(t, models.TaskStatusRejected)
	modifyBoundaryTask(t, f, func(task *models.Task) {
		doer, reviewer, now := boundaryDoer, boundaryReviewer, time.Now().UTC()
		if !prerequisites {
			task.ValidationPrerequisites = nil
		}
		task.AssignedTo = &doer
		task.History = append(task.History,
			models.TaskHistoryEntry{Time: now, Event: models.TaskEventSubmittedForReview, Agent: &doer, Commit: task.ReviewCommit},
			models.TaskHistoryEntry{Time: now, Event: models.TaskEventRejected, Agent: &reviewer, Commit: task.ReviewCommit})
	})
	return f, &reservationActor{f: f}
}

func modifyBoundaryTask(t *testing.T, f assignmentPreflightFixture, change func(*models.Task)) {
	t.Helper()
	if err := f.bb.Modify(func(s *models.State) error {
		change(s.FindTask(boundaryTask))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// rootCause unwraps to the refusal that submit-for-review reports only as details.
func rootCause(err error) error {
	for next := errors.Unwrap(err); next != nil; next = errors.Unwrap(err) {
		err = next
	}
	return err
}

func installClaimHooks(t *testing.T, hooks *claimTaskTestHooks) {
	t.Helper()
	previous := testClaimTaskHooks
	testClaimTaskHooks = hooks
	t.Cleanup(func() { testClaimTaskHooks = previous })
}

func requireDoerReclaimed(t *testing.T, f assignmentPreflightFixture) {
	t.Helper()
	task := f.state(t).FindTask(boundaryTask)
	if task.Status != models.TaskStatusImplementing || optionalValue(task.AssignedTo) != boundaryDoer {
		t.Fatalf("task = %s assigned to %q, want %s assigned to %s",
			task.Status, optionalValue(task.AssignedTo), models.TaskStatusImplementing, boundaryDoer)
	}
}

// The reported case, through both public awaits: the reviewer rejects and waits
// while the doer's await-verdict is still re-claiming.
func TestReservationBoundary_AwaitVerdictReclaimsWhileReviewerStartsWaiting(t *testing.T) {
	f, _ := newRejectedBoundaryFixture(t, false)
	ctx, cancel := context.WithCancel(context.Background())
	reviewerDone := make(chan struct{})
	started := false
	installClaimHooks(t, &claimTaskTestHooks{beforePhase3Modify: func() {
		started = true
		go func() {
			defer close(reviewerDone)
			_, _ = AwaitResubmissionWithAuthority(ctx, f.root, boundaryTask,
				models.AgentAuthority{ID: boundaryReviewer, Generation: lifecycleGenerationA}, time.Minute)
		}()
		waitForReviewOwnership(t, f.bb, boundaryTask, boundaryReviewer, nil, 10*time.Second)
	}})
	defer func() {
		cancel()
		if started {
			<-reviewerDone
		}
	}()

	result, err := AwaitVerdictWithAuthority(context.Background(), f.root, boundaryTask, f.authority, time.Minute)

	if err != nil {
		t.Fatalf("await-verdict error = %v, want the rejection with the task re-claimed", err)
	}
	if result.Verdict != string(VerdictRejected) {
		t.Fatalf("verdict = %s (%s), want %s", result.Verdict, result.Reason, VerdictRejected)
	}
	requireDoerReclaimed(t, f)
	if held := optionalValue(f.state(t).FindTask(boundaryTask).ReviewingBy); held != boundaryReviewer {
		t.Fatalf("reviewing_by = %q, want the waiting reviewer to keep its hold", held)
	}
}

func TestReservationBoundary_ClaimSurvivesWaitStartingOrEnding(t *testing.T) {
	for _, prerequisites := range []bool{false, true} {
		for _, window := range []string{"before-preparation", "before-finalization"} {
			for _, action := range []string{"acquire", "release"} {
				name := window + "/" + action
				if prerequisites {
					name = "prerequisites/" + name
				}
				t.Run(name, func(t *testing.T) {
					f, reviewer := newRejectedBoundaryFixture(t, prerequisites)
					act := func() { reviewer.acquire(t) }
					if action == "release" {
						reviewer.acquire(t)
						act = func() { reviewer.release(t) }
					}
					hooks := &claimTaskTestHooks{beforePhase3Modify: act}
					if window == "before-preparation" {
						hooks = &claimTaskTestHooks{afterInitialAdmission: act}
					}
					installClaimHooks(t, hooks)

					_, err := ClaimTaskWithAuthority(f.root, boundaryTask, f.authority, f.session(true))

					if err != nil {
						t.Fatalf("claim error = %v, want success", err)
					}
					requireDoerReclaimed(t, f)
				})
			}
		}
	}
}

func TestReservationBoundary_SubmitSurvivesWaitStartingOrEnding(t *testing.T) {
	for _, action := range []string{"acquire", "release"} {
		t.Run(action, func(t *testing.T) {
			root, taskID, commit, doer, bb := setupSuccessfulSubmitScenario(t)
			registerAcceptanceReviewer(t, bb, boundaryReviewer)
			var reservation *reviewReservation
			acquire := func() {
				ownership, err := acquireReviewOwnershipSnapshot(bb, boundaryReviewer, taskID, nil, time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				reservation = ownership.reservation
			}
			act := acquire
			if action == "release" {
				acquire()
				act = func() {
					if lost, err := releaseReviewOwnership(bb, boundaryReviewer, taskID, nil, reservation, false); err != nil || lost != nil {
						t.Fatalf("release = %+v, %v", lost, err)
					}
				}
			}
			previous := submitReviewBeforeModifyTestHook
			t.Cleanup(func() { submitReviewBeforeModifyTestHook = previous })
			submitReviewBeforeModifyTestHook = act

			if _, err := SubmitForReview(root, taskID, commit, doer); err != nil {
				t.Fatalf("submit error = %v (cause: %v), want success", err, rootCause(err))
			}
			task, err := bb.GetTask(taskID)
			if err != nil || task.Status != models.TaskStatusReadyForReview {
				t.Fatalf("task = %v, %v; want %s", task.Status, err, models.TaskStatusReadyForReview)
			}
		})
	}
}

// A paused doer drops its assignment against the task it observed earlier.
func TestReservationBoundary_DepartedReleaseSurvivesWaitStartingOrEnding(t *testing.T) {
	for _, action := range []string{"acquire", "release"} {
		t.Run(action, func(t *testing.T) {
			f, reviewer := newRejectedBoundaryFixture(t, false)
			if action == "release" {
				reviewer.acquire(t)
			}
			observed := f.state(t).FindTask(boundaryTask)
			submission, ok := latestSubmissionByAgent(observed, boundaryDoer)
			if !ok {
				t.Fatal("fixture has no submission")
			}
			if action == "acquire" {
				reviewer.acquire(t)
			} else {
				reviewer.release(t)
			}

			result, err := finishPausedAwaitVerdict(f.root, observed, boundaryDoer, &f.authority, models.SystemModePaused, submission.index)

			if err != nil || result.Verdict != string(VerdictPaused) {
				t.Fatalf("paused exit error = %v, want none with PAUSED; result %+v", err, result)
			}
			if owner := f.state(t).FindTask(boundaryTask).AssignedTo; owner != nil {
				t.Fatalf("assigned_to = %s, want the departed doer released", *owner)
			}
		})
	}
}

// A crashed reviewer's expired wait is cleared by the stale-claim sweep.
func TestReservationBoundary_ClaimSurvivesOrphanedWaitCleanup(t *testing.T) {
	f, reviewer := newRejectedBoundaryFixture(t, false)
	reviewer.acquire(t)
	modifyBoundaryTask(t, f, func(task *models.Task) {
		expired := time.Now().UTC().Add(-time.Minute)
		task.ReviewLeaseExpires = &expired
	})
	installClaimHooks(t, &claimTaskTestHooks{beforePhase3Modify: func() {
		if cleared, err := ClearStaleReviewClaims(f.root); err != nil || cleared != 1 {
			t.Fatalf("ClearStaleReviewClaims = %d, %v; want the orphaned wait cleared", cleared, err)
		}
	}})

	if _, err := ClaimTaskWithAuthority(f.root, boundaryTask, f.authority); err != nil {
		t.Fatalf("claim error = %v, want success", err)
	}
	requireDoerReclaimed(t, f)
}

// The hold still does its job. Only a claim with validation prerequisites is
// prepared ahead of its final transaction, where both the eligibility recheck
// and the preflight refuse it.
func TestReservationBoundary_WaitStillRefusesAnotherReviewersPreparedClaim(t *testing.T) {
	f := newAssignmentPreflightFixture(t, models.TaskStatusReadyForReview)
	other := models.AgentAuthority{ID: "code-reviewer-2", Generation: lifecycleGenerationA}
	worktree := filepath.Join(f.root, paths.WorktreesDirName, boundaryTask)
	marker := filepath.Join(worktree, ".review-setup-started")
	proceed := filepath.Join(worktree, ".review-setup-release")
	t.Cleanup(func() { _ = os.WriteFile(proceed, nil, 0o600) })
	setup := "touch .review-setup-started; while [ ! -f .review-setup-release ]; do sleep 0.02; done"
	if err := f.bb.Modify(func(s *models.State) error {
		s.Config.PostWorktreeCmd = &setup
		s.Agents[other.ID] = s.Agents[boundaryReviewer]
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	claimed := make(chan error, 1)
	go func() {
		_, err := ClaimReviewerTask(ClaimReviewerTaskInput{
			ProjectRoot: f.root, TaskID: boundaryTask, AgentID: other.ID, Authority: &other, Session: f.session(true),
		})
		claimed <- err
	}()
	waitForFile(t, marker, 10*time.Second)

	(&reservationActor{f: f}).acquire(t)
	if err := os.WriteFile(proceed, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := <-claimed; err == nil {
		t.Fatal("a reviewer claim prepared before the wait took the held task")
	}
	task := f.state(t).FindTask(boundaryTask)
	if task.Status != models.TaskStatusReadyForReview || optionalValue(task.ReviewingBy) != boundaryReviewer {
		t.Fatalf("task = %s reviewed by %q, want the wait untouched", task.Status, optionalValue(task.ReviewingBy))
	}
}

// Without prerequisites the eligibility check is the only refusal.
func TestReservationBoundary_WaitRefusesAnotherReviewersClaim(t *testing.T) {
	f := newAssignmentPreflightFixture(t, models.TaskStatusReadyForReview)
	modifyBoundaryTask(t, f, func(task *models.Task) { task.ValidationPrerequisites = nil })
	other := models.AgentAuthority{ID: "code-reviewer-2", Generation: lifecycleGenerationA}
	if err := f.bb.Modify(func(s *models.State) error {
		s.Agents[other.ID] = s.Agents[boundaryReviewer]
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	(&reservationActor{f: f}).acquire(t)

	_, err := ClaimReviewerTask(ClaimReviewerTaskInput{ProjectRoot: f.root, TaskID: boundaryTask, AgentID: other.ID, Authority: &other})

	testhelpers.RequireErrorContains(t, err, "not reviewable by code-reviewer")
	if held := optionalValue(f.state(t).FindTask(boundaryTask).ReviewingBy); held != boundaryReviewer {
		t.Fatalf("reviewing_by = %q, want the wait untouched", held)
	}
}

func TestReservationBoundary_ForcedReleaseChecksWaitBeforeEitherRole(t *testing.T) {
	f, reviewer := newRejectedBoundaryFixture(t, false)
	opts := ownershipRequestOptions(t, f.bb, "release-both")
	reviewer.acquire(t)
	release := func() error {
		_, err := ReleaseClaimWithRequest(f.root, boundaryTask, "both", true, "operator recovery", "human", nil, opts)
		return err
	}
	testhelpers.RequireErrorContains(t, release(), "review wait changed")
	task := f.state(t).FindTask(boundaryTask)
	opts.ExpectedWait = boundaryReviewer + "@" + task.ReviewLeaseExpires.Format(time.RFC3339Nano)
	reviewer.release(t)
	reviewer.acquire(t)
	testhelpers.RequireErrorContains(t, release(), "review wait changed")
	task = f.state(t).FindTask(boundaryTask)
	if optionalValue(task.AssignedTo) != boundaryDoer || optionalValue(task.ReviewingBy) != boundaryReviewer {
		t.Fatal("stale release changed ownership")
	}
}

// A completed reviewer request replayed while that reviewer waits reports an
// ended claim, not the wait it started since.
func TestReservationBoundary_ReviewerReplayDuringWaitStops(t *testing.T) {
	requireStop := func(t *testing.T, outcome models.LifecycleOutcome) {
		t.Helper()
		if outcome.Outcome != models.LifecycleAlreadyCompleted || outcome.SafeAction != string(LifecycleSafeActionStop) {
			t.Fatalf("replay = %s/%s, want %s/%s", outcome.Outcome, outcome.SafeAction, models.LifecycleAlreadyCompleted, LifecycleSafeActionStop)
		}
	}
	t.Run("submit-verdict", func(t *testing.T) {
		f := newAssignmentPreflightFixture(t, models.TaskStatusReviewing)
		modifyBoundaryTask(t, f, func(task *models.Task) { task.ValidationPrerequisites = nil })
		reviewer := &reservationActor{f: f}
		commit := *f.state(t).FindTask(boundaryTask).ReviewCommit
		opts := ownershipRequestOptions(t, f.bb, "rejection")
		reject := func() *VerdictResult {
			result, err := SubmitVerdictWithAuthorityAndOptions(f.root, boundaryTask, "REJECTED", "needs rework", *reviewer.authority(), "", commit, opts)
			if err != nil {
				t.Fatalf("submit-verdict: %v", err)
			}
			return result
		}
		reject()
		reviewer.acquire(t)
		requireStop(t, reject().LifecycleOutcome)
	})
	t.Run("release-claim", func(t *testing.T) {
		f, reviewer := newRejectedBoundaryFixture(t, false)
		reviewer.acquire(t)
		opts := ownershipRequestOptions(t, f.bb, "release")
		task := f.state(t).FindTask(boundaryTask)
		opts.ExpectedWait = boundaryReviewer + "@" + task.ReviewLeaseExpires.Format(time.RFC3339Nano)
		release := func() *ReleaseClaimResult {
			result, err := ReleaseClaimWithRequest(f.root, boundaryTask, string(roles.ClaimReviewer), true, "stop waiting", boundaryReviewer, reviewer.authority(), opts)
			if err != nil {
				t.Fatalf("release-claim: %v", err)
			}
			return result
		}
		release()
		reviewer.acquire(t)
		requireStop(t, release().LifecycleOutcome)
	})
}

// A reviewer's own readiness check stays bound to who holds the review.
func TestReservationBoundary_ReviewerPreflightRefusesChangedReviewer(t *testing.T) {
	f := newAssignmentPreflightFixture(t, models.TaskStatusReadyForReview)
	preflight, err := PrepareValidationPreflight(f.root, boundaryTask, boundaryReviewer, "", f.session(true))
	if err != nil {
		t.Fatal(err)
	}
	modifyBoundaryTask(t, f, func(task *models.Task) { task.ReviewingBy = strPtr("code-reviewer-2") })

	if err := preflight.CheckCurrent(f.state(t)); err == nil || err.Error() != validationError(validationCodeOwnershipChanged).Error() {
		t.Fatalf("reviewer preflight = %v, want %v", err, validationError(validationCodeOwnershipChanged))
	}
}

// Starting or ending an active review remains a boundary, including release and
// reacquisition by the same reviewer.
func TestReservationBoundary_ActiveReviewChangesTransition(t *testing.T) {
	f := newAssignmentPreflightFixture(t, models.TaskStatusReadyForReview)
	modifyBoundaryTask(t, f, func(task *models.Task) { task.ValidationPrerequisites = nil })
	reviewer := &reservationActor{f: f}
	seen := map[string]string{}
	record := func(step string) {
		t.Helper()
		token := models.TaskTransitionID(f.state(t).FindTask(boundaryTask))
		if earlier, dup := seen[token]; dup {
			t.Fatalf("transition after %q equals the one after %q", step, earlier)
		}
		seen[token] = step
	}
	claim := func(step string) {
		t.Helper()
		if _, err := ClaimReviewerTask(ClaimReviewerTaskInput{ProjectRoot: f.root, TaskID: boundaryTask, AgentID: boundaryReviewer, Authority: reviewer.authority()}); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		record(step)
	}
	release := func(step string) {
		t.Helper()
		if _, err := ReleaseClaimWithAuthority(f.root, boundaryTask, string(roles.ClaimReviewer), true, step, *reviewer.authority()); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		record(step)
	}

	record("submission")
	claim("first claim")
	release("first release")
	modifyBoundaryTask(t, f, func(task *models.Task) { // Step past the reviewer claim cooldown.
		task.History[len(task.History)-1].Time = time.Now().UTC().Add(-2 * defaultReviewClaimCooldown)
	})
	claim("same reviewer claims again")
	release("second release")

	// The await's reclaim writes no history, so only the revision and status
	// separate it from the wait it ends.
	reviewer.acquire(t)
	waiting := models.TaskTransitionID(f.state(t).FindTask(boundaryTask))
	resolver, _, err := loadResolver(f.root)
	if err != nil {
		t.Fatal(err)
	}
	result, err := reclaimForReview(f.root, f.bb, boundaryTask, boundaryReviewer, reviewer.authority(), resolver, "coding-pair", reviewer.reservation)
	if err != nil || result.Verdict != string(ResubmissionResubmitted) {
		t.Fatalf("reclaim = %+v, %v; want RESUBMITTED", result, err)
	}
	record("reclaim on resubmission")
	if token := models.TaskTransitionID(f.state(t).FindTask(boundaryTask)); token == waiting {
		t.Fatal("reclaiming a resubmission kept the waiting boundary")
	}
}

// killClaimBeforeFinalization leaves what a killed claim leaves: its persisted
// preparation. completeClaimTaskAfterValidation keeps the marker on a panic.
func killClaimBeforeFinalization(t *testing.T, f assignmentPreflightFixture) {
	t.Helper()
	previous := testClaimTaskHooks
	testClaimTaskHooks = &claimTaskTestHooks{beforePhase3Modify: func() { panic("killed claim") }}
	defer func() {
		testClaimTaskHooks = previous
		if recovered := recover(); recovered != "killed claim" {
			t.Fatalf("claim ended with %v, want the simulated kill", recovered)
		}
		if task := f.state(t).FindTask(boundaryTask); task.Lifecycle == nil || task.Lifecycle.Preparation == nil {
			t.Fatal("killed claim left no preparation")
		}
	}()
	_, _ = AwaitVerdictWithAuthority(context.Background(), f.root, boundaryTask, f.authority, time.Minute)
}

func boundaryReleasePipeline(t *testing.T, root string) ClaimReleasePipeline {
	t.Helper()
	resolver, _, err := loadResolver(root)
	if err != nil {
		t.Fatal(err)
	}
	return ClaimReleasePipeline{Transitions: BuildPipelineTransitions(resolver), Resolver: resolver}
}

// A re-claim on await-verdict's fast path takes no WAITING hold, so the exit
// cannot find the task through current_task.
func TestReservationBoundary_SessionExitFreesKilledReclaim(t *testing.T) {
	for _, reviewerActs := range []bool{false, true} {
		name := "no reviewer action"
		if reviewerActs {
			name = "reviewer wait ends after the kill"
		}
		t.Run(name, func(t *testing.T) {
			f, reviewer := newRejectedBoundaryFixture(t, false)
			if reviewerActs {
				reviewer.acquire(t)
			}
			killClaimBeforeFinalization(t, f)
			if reviewerActs {
				reviewer.release(t)
			}
			released, err := ReleaseAgentAfterExit(f.bb, f.authority, boundaryReleasePipeline(t, f.root))
			if err != nil || released != (ReleasedTaskClaim{}) {
				t.Fatalf("ReleaseAgentAfterExit = %+v, %v; want no released claim", released, err)
			}
			if task := f.state(t).FindTask(boundaryTask); task.Status != models.TaskStatusRejected || optionalValue(task.AssignedTo) != boundaryDoer {
				t.Fatalf("task = %s assigned to %q, want the rejection kept by its doer", task.Status, optionalValue(task.AssignedTo))
			}

			if _, err := ClaimTaskWithAuthority(f.root, boundaryTask, f.authority); err != nil {
				t.Fatalf("next session's claim error = %v, want success", err)
			}
			requireDoerReclaimed(t, f)
		})
	}
}

func TestReservationBoundary_SessionExitKeepsOtherPreparations(t *testing.T) {
	own := models.AgentAuthority{ID: boundaryDoer, Generation: lifecycleGenerationA}
	for _, tc := range []struct {
		name      string
		operation string
		authority models.AgentAuthority
	}{
		{"another agent", claimTaskOperation, models.AgentAuthority{ID: "coder-2", Generation: lifecycleGenerationA}},
		{"another generation", claimTaskOperation, models.AgentAuthority{ID: boundaryDoer, Generation: lifecycleGenerationB}},
		{"another operation", "recover-task", own},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := newRejectedBoundaryFixture(t, false)
			modifyBoundaryTask(t, f, func(task *models.Task) {
				request, err := NewLifecycleRequest(tc.operation, task, tc.authority.ID, &tc.authority, LifecycleRequestOptions{}, nil)
				if err != nil {
					t.Fatal(err)
				}
				if err := PrepareLifecycleRequest(task, request, nil); err != nil {
					t.Fatal(err)
				}
			})
			before := f.state(t).FindTask(boundaryTask).Lifecycle

			if _, err := ReleaseAgentAfterExit(f.bb, own, boundaryReleasePipeline(t, f.root)); err != nil {
				t.Fatal(err)
			}

			if after := f.state(t).FindTask(boundaryTask).Lifecycle; !reflect.DeepEqual(before, after) {
				t.Fatalf("lifecycle = %+v, want unchanged %+v", after, before)
			}
		})
	}
}
