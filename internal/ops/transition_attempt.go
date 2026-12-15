package ops

import (
	"fmt"
	"log"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/errors"
	"github.com/liza-mas/liza/internal/filelock"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
)

// transitionAttemptOperation names the attempt rollover operation and its lock label.
const transitionAttemptOperation = "transition-attempt"

// TransitionAttemptResult contains the outcome of transitioning to a new attempt.
type TransitionAttemptResult struct {
	models.LifecycleOutcome
	TaskID          string
	NewAttempt      int
	WorktreeDeleted bool
	InitialStatus   models.TaskStatus
}

// transitionSentinelPrefix marks an AssignedTo that is a sentinel, not an agent
// ID: a task carrying one is mid-transition and owned by no agent.
const transitionSentinelPrefix = "$"

// transitioning is the sentinel value for AssignedTo during attempt transition.
const transitioning = transitionSentinelPrefix + "transitioning"

// transitionTestHooks provides injection points for testing intermediate states
// in TransitionToNewAttempt. Nil in production — zero overhead.
type transitionTestHooks struct {
	// afterPhase1 is called after Phase 1 commits to the blackboard,
	// before the final state mutation. Use to inspect intermediate state.
	afterPhase1 func()
}

// testTransitionHooks is nil in production. Tests set it to observe/inject
// behavior between phases.
var testTransitionHooks *transitionTestHooks

// TransitionToNewAttempt implements the 3-phase attempt boundary operation.
//
// Phase 1 (bb.Modify): Set Attempt=2, reset counters, set sentinel, append
// history, release agent. Preserves Status, Worktree, BaseCommit, RejectionReason.
//
// Phase 2 (bb.Modify): Re-check sentinel, clear AssignedTo/RejectionReason/
// Worktree/BaseCommit, transition to initial pipeline status.
//
// Phase 3 (git ops, outside state lock): Delete worktree and branch best-effort.
// The task worktree lock remains held until cleanup finishes, preventing a
// concurrent claim from attaching to artifacts being removed.
func TransitionToNewAttempt(projectRoot, taskID, reason string) (*TransitionAttemptResult, error) {
	return transitionToNewAttemptWithProjectLock(projectRoot, taskID, reason, nil)
}

// TransitionToNewAttemptWithAuthority fences both state phases for an
// authenticated lifecycle caller.
func TransitionToNewAttemptWithAuthority(projectRoot, taskID, reason string, authority models.AgentAuthority) (*TransitionAttemptResult, error) {
	return transitionToNewAttemptWithProjectLock(projectRoot, taskID, reason, &authority)
}

func transitionToNewAttemptWithProjectLock(projectRoot, taskID, reason string, authority *models.AgentAuthority) (*TransitionAttemptResult, error) {
	var result *TransitionAttemptResult
	err := WithProjectLifecycleSharedLock(projectRoot, transitionAttemptOperation, func() error {
		var inner error
		result, inner = transitionToNewAttemptWithOptionalAuthority(projectRoot, taskID, reason, authority)
		return inner
	})
	return result, err
}

func transitionToNewAttemptWithOptionalAuthority(projectRoot, taskID, reason string, authority *models.AgentAuthority) (*TransitionAttemptResult, error) {
	return transitionToNewAttemptAtBoundary(projectRoot, taskID, reason, authority, "", false)
}

// transitionToNewAttemptForClaim is the claim-triggered rollover: like the
// claim, it is new work and is refused in a halt mode. Only phase 1 checks;
// once the sentinel is set the rollover must finish or the task stays stranded.
func transitionToNewAttemptForClaim(projectRoot, taskID, reason string, authority *models.AgentAuthority, options ...LifecycleRequestOptions) (*TransitionAttemptResult, error) {
	return transitionToNewAttemptAtBoundary(projectRoot, taskID, reason, authority, "", true, options...)
}

// transitionToNewAttemptAfterVerdict runs only after the outer verdict review
// lock is released, while its project lifecycle lock remains held. The token
// prevents a delayed rejection follow-up from resetting an intervening claim.
func transitionToNewAttemptAfterVerdict(projectRoot, taskID, reason string, authority *models.AgentAuthority, expectedCompletionToken string, options ...LifecycleRequestOptions) (*TransitionAttemptResult, error) {
	if !lifecycleDigestValid(expectedCompletionToken) {
		return nil, &PreconditionError{Reason: "attempt rollover requires the completed verdict transition token"}
	}
	return transitionToNewAttemptAtBoundary(projectRoot, taskID, reason, authority, expectedCompletionToken, false, options...)
}

func transitionToNewAttemptAtBoundary(projectRoot, taskID, reason string, authority *models.AgentAuthority, expectedCompletionToken string, requireAdmitted bool, options ...LifecycleRequestOptions) (*TransitionAttemptResult, error) {
	// Claim invokes rollover before taking this same task lock; verdict invokes
	// it only after releasing its final state transaction.
	lock := filelock.New(claimTaskWorktreeLockPath(paths.New(projectRoot).StatePath(), taskID))
	var result *TransitionAttemptResult
	err := lock.WithLockOperation(transitionAttemptOperation, func() error {
		var inner error
		result, inner = transitionToNewAttemptLocked(projectRoot, taskID, reason, authority, expectedCompletionToken, requireAdmitted, options...)
		return inner
	})
	return result, err
}

func transitionToNewAttemptLocked(projectRoot, taskID, reason string, authority *models.AgentAuthority, expectedCompletionToken string, requireAdmitted bool, options ...LifecycleRequestOptions) (*TransitionAttemptResult, error) {
	lp := paths.New(projectRoot)
	var opts LifecycleRequestOptions
	if len(options) > 0 {
		opts = options[0]
	}
	bb := RequestBlackboard(lp.StatePath(), authority, opts)

	pb, err := loadPipelineBundle(projectRoot)
	if err != nil {
		return nil, fmt.Errorf("failed to load pipeline config: %w", err)
	}

	var (
		boundary         attemptBoundary
		lifecycleOutcome models.LifecycleOutcome
	)

	// Phase 1: mark attempt boundary, block claims via sentinel.
	err = lifecycleMutation(bb, authority)(func(state *models.State) error {
		var markErr error
		boundary, markErr = markAttemptBoundary(state, pb, taskID, reason, expectedCompletionToken, requireAdmitted)
		return markErr
	})
	if err != nil {
		return nil, err
	}

	// Test hook: inspect intermediate state before finalization.
	if testTransitionHooks != nil && testTransitionHooks.afterPhase1 != nil {
		testTransitionHooks.afterPhase1()
	}

	// Add attempt-boundary transition: original status → initial status.
	// This transition is specific to the attempt boundary and not part of
	// the standard pipeline transitions (e.g. REJECTED → initial).
	pb.transitions[boundary.originalStatus] = append(pb.transitions[boundary.originalStatus], boundary.initialStatus)

	// Finalize state before destructive cleanup. A failed state write retains
	// both the sentinel and the reviewed Git evidence for recover-task.
	err = lifecycleMutation(bb, authority)(func(state *models.State) error {
		var finalizeErr error
		lifecycleOutcome, finalizeErr = finalizeAttemptBoundary(state, pb, taskID, boundary.initialStatus)
		return finalizeErr
	})
	if err != nil {
		return nil, fmt.Errorf("state finalization failed: %w", err)
	}

	return &TransitionAttemptResult{
		LifecycleOutcome: lifecycleOutcome,
		TaskID:           taskID,
		NewAttempt:       models.MaxTaskAttempt,
		WorktreeDeleted:  cleanupAttemptWorktree(projectRoot, taskID, boundary.worktreePath),
		InitialStatus:    boundary.initialStatus,
	}, nil
}

// attemptBoundary is the evidence the sentinel phase captures for finalisation
// and cleanup.
type attemptBoundary struct {
	worktreePath   string
	originalStatus models.TaskStatus
	initialStatus  models.TaskStatus
}

// markAttemptBoundary is the sentinel phase: admission, token and attempt
// checks, then the attempt-2 counters, the transitioning sentinel and the
// release of the previous agent. Status, worktree, base commit and rejection
// reason are preserved for recovery until finalisation.
func markAttemptBoundary(state *models.State, pb *pipelineBundle, taskID, reason, expectedCompletionToken string, requireAdmitted bool) (attemptBoundary, error) {
	if requireAdmitted {
		if err := RequireWorkAdmitted(state, claimTaskOperation); err != nil {
			return attemptBoundary{}, err
		}
	}
	task := state.FindTask(taskID)
	if task == nil {
		return attemptBoundary{}, &errors.NotFoundError{Entity: notFoundEntityTask, ID: taskID}
	}
	if expectedCompletionToken != "" && models.TaskTransitionID(task) != expectedCompletionToken {
		return attemptBoundary{}, &PreconditionError{Reason: "task boundary changed after verdict completion; attempt rollover was not applied"}
	}

	if task.EffectiveAttempt() != 1 {
		return attemptBoundary{}, &PreconditionError{
			Reason: fmt.Sprintf("task %s is on attempt %d, only attempt 1 can transition", taskID, task.EffectiveAttempt()),
		}
	}

	// Resolve initial status for the task's role-pair.
	initialStatus, resolveErr := pb.pr.InitialStatus(task.RolePair)
	if resolveErr != nil {
		return attemptBoundary{}, fmt.Errorf("failed to resolve initial status for role-pair %s: %w", task.RolePair, resolveErr)
	}

	// Capture fields for finalisation and cleanup.
	boundary := attemptBoundary{originalStatus: task.Status, initialStatus: initialStatus}
	if task.Worktree != nil {
		boundary.worktreePath = *task.Worktree
	}
	previousAgent := ""
	if task.AssignedTo != nil {
		previousAgent = *task.AssignedTo
	}

	// Capture rejection feedback before mutations for history preservation.
	var rejectionNote *string
	if task.RejectionReason != nil && *task.RejectionReason != "" {
		rr := *task.RejectionReason
		rejectionNote = &rr
	}

	// Mutations.
	models.AdvanceLifecycle(task)
	task.Attempt = models.MaxTaskAttempt
	task.Iteration = 0
	task.ReviewCyclesCurrent = 0
	task.LeaseExpires = nil

	sentinel := transitioning
	task.AssignedTo = &sentinel

	now := time.Now().UTC()
	task.History = append(task.History, models.TaskHistoryEntry{
		Time:   now,
		Event:  models.TaskEventNewAttempt,
		Reason: &reason,
		Note:   rejectionNote,
	})

	if previousAgent != "" {
		state.ReleaseAgent(previousAgent)
	}

	// Preserved: Status, Worktree, BaseCommit, RejectionReason.
	return boundary, nil
}

// finalizeAttemptBoundary rechecks the sentinel, releases the reviewer and moves
// the task to its initial status with the attempt evidence cleared.
func finalizeAttemptBoundary(state *models.State, pb *pipelineBundle, taskID string, initialStatus models.TaskStatus) (models.LifecycleOutcome, error) {
	task := state.FindTask(taskID)
	if task == nil {
		return models.LifecycleOutcome{}, &errors.NotFoundError{Entity: notFoundEntityTask, ID: taskID}
	}

	// Re-check sentinel — concurrent modification detection.
	if task.AssignedTo == nil || *task.AssignedTo != transitioning {
		actual := "<nil>"
		if task.AssignedTo != nil {
			actual = *task.AssignedTo
		}
		return models.LifecycleOutcome{}, fmt.Errorf("sentinel replaced: expected %s, got %s (concurrent modification)", transitioning, actual)
	}

	// Release reviewer agent before clearing task fields (same transaction).
	if task.ReviewingBy != nil {
		state.ReleaseAgent(*task.ReviewingBy)
	}

	task.AssignedTo = nil
	models.AdvanceLifecycle(task)
	task.RejectionReason = nil
	task.Worktree = nil
	task.BaseCommit = nil
	task.ReviewingBy = nil
	task.ReviewLeaseExpires = nil
	clearAttemptState(task, attemptStateInitialReset)

	if err := task.TransitionWith(initialStatus, pb.transitions); err != nil {
		return models.LifecycleOutcome{}, err
	}
	return NewLifecycleOutcome(transitionAttemptOperation, task, models.LifecycleCompleted, LifecycleSafeActionContinue, LifecycleEffectsCommitted), nil
}

// cleanupAttemptWorktree removes the task worktree after the state is final,
// under the halt fence; a halt retains it for the next drain. It is
// best-effort: a failure only warns, as the committed state no longer refers
// to the worktree.
func cleanupAttemptWorktree(projectRoot, taskID, worktreePath string) bool {
	if worktreePath == "" {
		return false
	}
	bb := db.For(paths.New(projectRoot).StatePath())
	ran, warnings := runRepositoryEffects(bb, projectRoot, []repositoryEffect{{TaskID: taskID, Kind: repositoryEffectAttemptWorktree}})
	for _, warning := range warnings {
		log.Printf("WARNING: %s", warning)
	}
	return ran && len(warnings) == 0
}
