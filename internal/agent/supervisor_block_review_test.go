package agent

import (
	"bytes"
	"context"
	stderrors "errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/pipeline"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// Issue 187: a reviewer's crash loop was detected but its block failed, because
// the exit had already released the review claim. The task stayed reviewable
// and the next reviewer crashed on it in turn.

const (
	blockReviewerID      = "code-reviewer-1"
	blockFirstApproverID = "code-reviewer-2"
	statusPartlyApproved = models.TaskStatus("CODE_PARTIALLY_APPROVED")
)

// setUnderReview turns the fixture's executing task into one its doer
// submitted, in the given status and, when reviewing, held by the reviewer.
func (f *watchdogFixture) setUnderReview(t *testing.T, status models.TaskStatus, edit func(*models.State, *models.Task)) {
	t.Helper()
	if err := f.bb.Modify(func(state *models.State) error {
		task := state.FindTask(f.taskID)
		task.Status = status
		task.ReviewCommit = &f.baseCommit
		doer := state.Agents[f.agentID]
		doer.Status, doer.CurrentTask = models.AgentStatusIdle, nil
		state.Agents[f.agentID] = doer
		if status == statusPartlyApproved || status == models.TaskStatusReviewingCode2 {
			approver := blockFirstApproverID
			task.Approvals = []models.Approval{{Agent: approver, Provider: "claude", Timestamp: time.Now().UTC()}}
			task.ApprovedBy = &approver
		}
		if edit != nil {
			edit(state, task)
		}
		return nil
	}); err != nil {
		t.Fatalf("move task under review: %v", err)
	}
}

func (f *watchdogFixture) holdReview(state *models.State, task *models.Task) {
	reviewerID := blockReviewerID
	leaseExpires := time.Now().UTC().Add(30 * time.Minute)
	task.ReviewingBy, task.ReviewLeaseExpires = &reviewerID, &leaseExpires
	reviewer := testhelpers.RegisteredTestAgent(models.RoleCodeReviewer)
	reviewer.Status, reviewer.CurrentTask = models.AgentStatusReviewing, &f.taskID
	state.Agents[reviewerID] = reviewer
}

// skipRestartDelays returns every supervisor delay at once, with the task's
// history moved past the cooldown a reviewer waits before it claims again a
// task it just released.
func (f *watchdogFixture) skipRestartDelays(t *testing.T) {
	t.Helper()
	previous := newSupervisorDelayTimer
	newSupervisorDelayTimer = func(time.Duration) *time.Timer {
		f.moveTask(t, func(_ *models.State, task *models.Task) {
			for i := range task.History {
				task.History[i].Time = task.History[i].Time.Add(-time.Hour)
			}
		})
		return time.NewTimer(0)
	}
	t.Cleanup(func() { newSupervisorDelayTimer = previous })
}

// assertBlockedOutOfReview checks the task is BLOCKED for the given reason, no
// reviewer can claim it, and no approval outlives the review round it ended:
// the task returns through its doer, so a kept approval would count toward the
// quorum of a submission its author never saw.
func assertBlockedOutOfReview(t *testing.T, f *watchdogFixture, reason string) {
	t.Helper()
	task := f.task(t)
	if task.Status != models.TaskStatusBlocked || task.BlockedReason == nil || !strings.Contains(*task.BlockedReason, reason) {
		t.Fatalf("task = %s reason %v, want BLOCKED by %q", task.Status, task.BlockedReason, reason)
	}
	if task.AssignedTo != nil || task.ReviewingBy != nil {
		t.Fatalf("blocked task still owned: assigned %v reviewing %v", task.AssignedTo, task.ReviewingBy)
	}
	if task.ApprovalCount() != 0 || task.ApprovedBy != nil {
		t.Fatalf("blocked task kept approvals %+v (approved_by %v)", task.Approvals, task.ApprovedBy)
	}
	cfg, err := pipeline.LoadFrozen(f.projectRoot)
	if err != nil {
		t.Fatalf("load pipeline: %v", err)
	}
	state, err := f.bb.Read()
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	if task.IsClaimable(models.RoleCodeReviewer, state.Tasks, pipeline.NewResolver(cfg)) {
		t.Fatal("blocked task is still claimable by a reviewer")
	}
	assertWorktreeAndBranchKept(t, f.projectRoot, task)
}

func TestRunSupervisorReviewerCrashLoopBlocksTheTask(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status models.TaskStatus
		edit   func(*models.State, *models.Task)
	}{
		{name: "submitted, doer still recorded", status: models.TaskStatusReadyForReview},
		{name: "submitted, doer gone", status: models.TaskStatusReadyForReview, edit: func(_ *models.State, task *models.Task) {
			task.AssignedTo, task.LeaseExpires = nil, nil
		}},
		{name: "partially approved", status: statusPartlyApproved},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newWatchdogFixture(t)
			f.setUnderReview(t, tc.status, func(state *models.State, task *models.Task) {
				state.Config.ReviewerPollInterval, state.Config.ReviewerMaxWait = 1, 1
				state.Config.LeaseDuration = 300
				state.Config.CrashRestartThreshold = 1
				state.Config.SpinningRestartThreshold = 10
				if tc.edit != nil {
					tc.edit(state, task)
				}
			})
			f.skipRestartDelays(t)
			// A supervisor that fails to block claims the task again; stop it
			// after one session too many.
			ctx, cancel := context.WithTimeout(context.Background(), supervisorRunHangGuard)
			defer cancel()
			sessions := 0
			mock := &MockLLMAgent{ExitCode: 1, ExitError: stderrors.New("provider exit status 1")}
			mock.OnExecute = func(context.Context, string, string, string, string, []string) error {
				if sessions++; sessions > 2 {
					cancel()
				}
				return nil
			}
			var logs bytes.Buffer
			restoreLogger := UseLoggerOutput(&logs)
			defer restoreLogger()

			err := RunSupervisor(ctx, SupervisorConfig{
				AgentID:          blockReviewerID,
				Role:             models.RoleCodeReviewer,
				ProjectRoot:      f.projectRoot,
				StatePath:        f.statePath,
				LogPath:          paths.New(f.projectRoot).LogPath(),
				SpecsDir:         filepath.Join(f.projectRoot, "specs"),
				CLIName:          "codex",
				LLMAgent:         mock,
				ExecutionTimeout: 10 * time.Second,
			})
			if err != nil || sessions != 2 {
				t.Fatalf("RunSupervisor = %v after %d sessions, want the loop blocked after 2\n%s", err, sessions, logs.String())
			}
			assertBlockedOutOfReview(t, f, "crash restart loop detected")
		})
	}
}

// The second quorum review is as blockable as the first by the reviewer that
// holds it (prompt-context, spinning and tool-failure blocks).
func TestSupervisorBlockBySecondQuorumReviewer(t *testing.T) {
	f := newWatchdogFixture(t)
	f.setUnderReview(t, models.TaskStatusReviewingCode2, f.holdReview)

	if err := blockTaskFromSupervisor(f.bb, f.projectRoot, f.taskID, testSupervisorAuthority(t, f.bb, blockReviewerID), "prompt context build failed"); err != nil {
		t.Fatalf("blockTaskFromSupervisor: %v", err)
	}
	assertBlockedOutOfReview(t, f, "prompt context build failed")
}

// A doer stays recorded on the work it submitted, but the work is the
// reviewers' from then on: no block by the doer's supervisor may pull it out of
// review, whether the doer is merely recorded or was waiting on the verdict.
func TestSupervisorBlockByDoerLeavesSubmittedWorkInReview(t *testing.T) {
	assertStillInReview := func(t *testing.T, f *watchdogFixture) {
		t.Helper()
		if task := f.task(t); task.Status != models.TaskStatusReadyForReview || task.BlockedReason != nil {
			t.Fatalf("task = %s blocked %v, want the submission left in review", task.Status, task.BlockedReason)
		}
	}

	t.Run("recorded submitter", func(t *testing.T) {
		f := newWatchdogFixture(t)
		f.setUnderReview(t, models.TaskStatusReadyForReview, nil)
		err := blockTaskFromSupervisor(f.bb, f.projectRoot, f.taskID, testSupervisorAuthority(t, f.bb, f.agentID), "tool failure retry loop detected")
		if err == nil || !strings.Contains(err.Error(), "invalid task transition") {
			t.Fatalf("blockTaskFromSupervisor error = %v, want the transition refused", err)
		}
		assertStillInReview(t, f)
	})

	t.Run("released verdict wait", func(t *testing.T) {
		f := newWatchdogFixture(t)
		f.setUnderReview(t, models.TaskStatusReadyForReview, func(state *models.State, _ *models.Task) {
			doer := state.Agents[f.agentID]
			doer.Status, doer.CurrentTask = models.AgentStatusWaiting, &f.taskID
			state.Agents[f.agentID] = doer
		})
		authority := testSupervisorAuthority(t, f.bb, f.agentID)
		released, err := releaseAgentAfterExit(f.bb, authority, f.projectRoot)
		if err != nil || released.TaskID != f.taskID {
			t.Fatalf("releaseAgentAfterExit = (%+v, %v), want the task released", released, err)
		}
		err = blockReleasedTaskFromSupervisor(f.bb, f.projectRoot, f.taskID, authority, released, "crash restart loop detected")
		if err == nil || !strings.Contains(err.Error(), "invalid task transition") {
			t.Fatalf("blockReleasedTaskFromSupervisor error = %v, want the transition refused", err)
		}
		assertStillInReview(t, f)
	})
}

// A reviewer's released-claim block acts only on the continuation its own
// release left: a review another reviewer started since is not touched.
func TestReleasedReviewBlockLeavesANewReview(t *testing.T) {
	f := newWatchdogFixture(t)
	f.setUnderReview(t, models.TaskStatusReviewing, f.holdReview)
	authority := testSupervisorAuthority(t, f.bb, blockReviewerID)
	released, err := releaseAgentAfterExit(f.bb, authority, f.projectRoot)
	if err != nil || released.TaskID != f.taskID {
		t.Fatalf("releaseAgentAfterExit = (%+v, %v), want the review released", released, err)
	}
	nextReviewer := blockFirstApproverID
	setBlockInterleaving(t, func() {
		f.moveTask(t, func(_ *models.State, task *models.Task) {
			task.Status, task.ReviewingBy = models.TaskStatusReviewing, &nextReviewer
			models.AdvanceLifecycle(task)
		})
	})

	if err := blockReleasedTaskFromSupervisor(f.bb, f.projectRoot, f.taskID, authority, released, "crash restart loop detected"); err != nil {
		t.Fatalf("blockReleasedTaskFromSupervisor: %v", err)
	}
	if task := f.task(t); task.Status != models.TaskStatusReviewing || task.ReviewingBy == nil || *task.ReviewingBy != nextReviewer {
		t.Fatalf("task = %s reviewing %v, want the new review untouched", task.Status, task.ReviewingBy)
	}
}

// A reviewer waiting for a resubmission is recorded on a task its doer works
// on. Its released wait is not a released review: the block leaves the task and
// its doer alone.
func TestReleasedResubmissionWaitLeavesTheDoerWorking(t *testing.T) {
	for _, status := range []models.TaskStatus{models.TaskStatusImplementing, models.TaskStatusRejected} {
		t.Run(string(status), func(t *testing.T) {
			f := newWatchdogFixture(t)
			f.moveTask(t, func(state *models.State, task *models.Task) {
				task.Status = status
				f.holdReview(state, task)
				reviewer := state.Agents[blockReviewerID]
				reviewer.Status = models.AgentStatusWaiting
				state.Agents[blockReviewerID] = reviewer
			})
			authority := testSupervisorAuthority(t, f.bb, blockReviewerID)
			released, err := releaseAgentAfterExit(f.bb, authority, f.projectRoot)
			if err != nil || released.TaskID != f.taskID || released.TransitionID == "" {
				t.Fatalf("releaseAgentAfterExit = (%+v, %v), want the wait released", released, err)
			}

			if err := blockReleasedTaskFromSupervisor(f.bb, f.projectRoot, f.taskID, authority, released, "abandoned background job loop detected"); err != nil {
				t.Fatalf("blockReleasedTaskFromSupervisor: %v", err)
			}
			task := f.task(t)
			if task.Status != status || task.BlockedReason != nil || task.AssignedTo == nil || *task.AssignedTo != f.agentID {
				t.Fatalf("task = %s blocked %v assigned %v, want %s left to its doer", task.Status, task.BlockedReason, task.AssignedTo, status)
			}
			state, err := f.bb.Read()
			if err != nil {
				t.Fatalf("read state: %v", err)
			}
			if doer := state.Agents[f.agentID]; doer.Status != models.AgentStatusWorking || doer.CurrentTask == nil {
				t.Fatalf("doer = %s on %v, want it still working", doer.Status, doer.CurrentTask)
			}
		})
	}
}
