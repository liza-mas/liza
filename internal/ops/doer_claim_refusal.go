package ops

import (
	"crypto/sha256"
	"encoding/hex"
	stderrors "errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"time"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/filelock"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/pipeline"
	"github.com/liza-mas/liza/internal/sessionvalidation"
)

// Bounds of the doer claim escalation (ADR-0259). Like the reviewer claim
// breaker's (ADR-0140) they describe the supervisor loop, not the user's
// stack, so they are constants.
const (
	// DoerClaimRefusalThreshold is how many identical refusals of one task
	// escalate it.
	DoerClaimRefusalThreshold = 3
	// DoerClaimRefusalMinDuration is how long identical refusals must have
	// lasted as well, so that several doers refused by one momentary fault do
	// not block a healthy task. Allocation refusals, whose block re-checks what
	// they observed, escalate on the threshold alone.
	DoerClaimRefusalMinDuration = time.Minute

	// claimRefusalReasonLimit bounds the refusal text a blocked reason carries.
	claimRefusalReasonLimit = 2000

	// claimReasonRefusedRepeatedly is the blocked-reason class operators and
	// the support guide search for.
	claimReasonRefusedRepeatedly = "claim_refused_repeatedly"
	// claimRefusalRepeatedValue is the claim_refusal history value of that block.
	claimRefusalRepeatedValue = "repeated"
)

// claimNotTaskFaultError marks a claim failure that says nothing about the
// task: a fault of the project or of the claimant, or a boundary another actor
// moved during the claim. Refusals count against the task unless something
// excludes them, so the site that knows better marks its own. The marker adds
// no text and hides nothing from errors.Is or errors.As.
type claimNotTaskFaultError struct{ err error }

func (e *claimNotTaskFaultError) Error() string { return e.err.Error() }

func (e *claimNotTaskFaultError) Unwrap() error { return e.err }

func claimNotTaskFault(err error) error {
	if err == nil {
		return nil
	}
	return &claimNotTaskFaultError{err: err}
}

// claimRefusalCounts reports whether a failed claim can be the task's fault,
// judged by type only. What only current state can tell is decided in the
// counting transaction.
func claimRefusalCounts(err error) bool {
	var marked *claimNotTaskFaultError
	var lock *filelock.LockError
	var setup *PostWorktreeSetupError
	return !stderrors.As(err, &marked) &&
		!stderrors.As(err, &lock) &&
		!stderrors.As(err, &setup) && // Project-wide command; degrades the agent.
		!stderrors.Is(err, ErrSystemHalted) &&
		!stderrors.Is(err, ErrAgentDegraded) &&
		!stderrors.Is(err, sessionvalidation.ErrPreflight) && // Launch environment; has its own cooldown and alert.
		!IsAgentAuthorityError(err)
}

// claimRefusalCommitID matches the commit IDs a refusal quotes. A refusal that
// names the integration commit is the same refusal after the next merge.
var claimRefusalCommitID = regexp.MustCompile(`\b[0-9a-f]{7,64}\b`)

// claimRefusalDigest identifies a refusal for comparison with the previous one.
// It is never used to classify it.
func claimRefusalDigest(err error) string {
	sum := sha256.Sum256([]byte(claimRefusalCommitID.ReplaceAllString(err.Error(), "<commit>")))
	return hex.EncodeToString(sum[:])
}

// DoerClaimRefusalInput is one refused doer claim.
type DoerClaimRefusalInput struct {
	ProjectRoot string
	Authority   models.AgentAuthority
	Role        string
	TaskID      string
	// Boundary is ReviewClaimBoundaryVersion of the candidate before its claim.
	Boundary string
	Err      error
}

// EscalateDoerClaimRefusal records a refused doer claim and moves the task to
// BLOCKED once the refusal has proved permanent, which wakes the orchestrator;
// a refusal writes nothing else, so the task would otherwise stay claimable and
// be refused on every poll (ADR-0259). It reports whether it blocked the task.
//
// Content and runtime-input acceptance refusals are deterministic at their
// origin and block at once (ADR-0160). Every other refusal is counted on the
// task, where merges, supervisor restarts and other doers find the same count.
func EscalateDoerClaimRefusal(input DoerClaimRefusalInput) (bool, error) {
	if input.Err == nil || !claimRefusalCounts(input.Err) {
		return false, nil
	}
	var acceptance *AcceptanceEvidenceError
	if stderrors.As(input.Err, &acceptance) && acceptance.Claim != nil {
		switch acceptance.Class {
		case AcceptanceFaultContent, AcceptanceFaultRuntimeInput:
			return escalateAcceptanceRefusal(input, acceptance)
		case AcceptanceFaultAllocation:
			reached, err := countDoerClaimRefusal(input, 0, nil)
			if err != nil || !reached {
				return false, err
			}
			return escalateAcceptanceRefusal(input, acceptance)
		}
	}
	return countDoerClaimRefusal(input, DoerClaimRefusalMinDuration, blockRepeatedlyRefusedTask)
}

// escalateAcceptanceRefusal logs a block that was dropped, which otherwise looks
// like a refusal nobody tried to escalate.
func escalateAcceptanceRefusal(input DoerClaimRefusalInput, acceptance *AcceptanceEvidenceError) (bool, error) {
	blocked, err := BlockAcceptanceRefusedTask(input.ProjectRoot, input.Authority, acceptance)
	if err == nil && !blocked {
		log.Printf("claim-task %s: %s acceptance refusal not escalated: integration or the records it validated have changed since", input.TaskID, acceptance.Class)
	}
	return blocked, err
}

// errClaimRefusalNotRecorded aborts a counting transaction that changes nothing.
var errClaimRefusalNotRecorded = stderrors.New("claim refusal not recorded")

// blockRefusedTask moves task to BLOCKED inside the counting transaction.
type blockRefusedTask func(state *models.State, task *models.Task, input DoerClaimRefusalInput, transitions map[models.TaskStatus][]models.TaskStatus, now time.Time) error

// countDoerClaimRefusal records one refusal on its task and reports whether the
// identical refusals have reached the threshold and lasted minDuration. block,
// when set, then blocks the task in the same generation-fenced transaction;
// otherwise the caller does, and is told so again on every further refusal.
//
// The refusal is dropped, leaving any earlier count as it is, when current
// state shows it is stale or not the task's fault. A count write touches
// claim_refusal only: advancing the lifecycle would retire the preparation of a
// concurrent claim.
func countDoerClaimRefusal(input DoerClaimRefusalInput, minDuration time.Duration, block blockRefusedTask) (bool, error) {
	resolver, _, err := loadResolver(input.ProjectRoot)
	if err != nil {
		return false, err
	}
	transitions := BuildPipelineTransitions(resolver)
	digest := claimRefusalDigest(input.Err)
	reached := false
	err = lifecycleMutation(db.For(paths.New(input.ProjectRoot).StatePath()), &input.Authority)(func(state *models.State) error {
		reached = false // Reset per attempt: a re-run transaction reports its own outcome.
		if err := RequireWorkAdmitted(state, claimTaskOperation); err != nil {
			return err
		}
		now := time.Now().UTC()
		task := state.FindTask(input.TaskID)
		if task == nil || !claimRefusalCurrent(state, task, input, resolver, now) {
			return errClaimRefusalNotRecorded
		}
		refusal := models.DoerClaimRefusal{ErrorDigest: digest, Boundary: input.Boundary, FirstAt: now}
		if previous := task.ClaimRefusal; previous != nil && previous.ErrorDigest == digest && previous.Boundary == input.Boundary {
			refusal = *previous
		}
		reached = refusal.Count+1 >= DoerClaimRefusalThreshold && now.Sub(refusal.FirstAt) >= minDuration
		if reached && block != nil {
			task.ClaimRefusal = &refusal
			return block(state, task, input, transitions, now)
		}
		if refusal.Count >= DoerClaimRefusalThreshold {
			return errClaimRefusalNotRecorded // Nothing left to learn but the time.
		}
		refusal.Count++
		refusal.LastAt = now
		task.ClaimRefusal = &refusal
		return nil
	})
	if stderrors.Is(err, errClaimRefusalNotRecorded) {
		err = nil
	}
	if err != nil {
		return false, err
	}
	return reached, nil
}

// claimRefusalCurrent reports whether the refusal still describes a task this
// doer could claim: its boundary has not moved since the candidate was read
// (which also drops a failed claim that moved the task itself), it is claimable
// from a status a claim starts from, and no live agent holds a preparation on
// it. The last is a concurrent claim, whose worktree setup can run for minutes
// while every other doer is refused identically.
func claimRefusalCurrent(state *models.State, task *models.Task, input DoerClaimRefusalInput, resolver *pipeline.Resolver, now time.Time) bool {
	if ReviewClaimBoundaryVersion(task) != input.Boundary ||
		models.DoerClaimBlockedReason(state, task, input.Role, input.Authority.ID, resolver, now) != "" {
		return false
	}
	if !doerClaimStartStatus(task, resolver) {
		return false
	}
	return !livePreparationHeld(state, task, now)
}

// livePreparationHeld reports whether task carries a claim preparation whose
// preparing agent is still registered, live and in the same generation. One
// left by a dead agent refuses every claim until it is repaired, so it does not
// count as held.
func livePreparationHeld(state *models.State, task *models.Task, now time.Time) bool {
	if task.Lifecycle == nil || task.Lifecycle.Preparation == nil {
		return false
	}
	prepared := task.Lifecycle.Preparation.LifecycleIdentity
	agent, registered := state.Agents[prepared.Actor]
	return registered &&
		!preparingGenerationRetired(prepared, state.Agents) &&
		models.AgentRegistrationLive(agent, now, models.AgentLivenessWindow(state.Config))
}

// blockRepeatedlyRefusedTask keeps the worktree, base commit and acceptance
// source: they are what the repair inspects and the next claim resumes from.
func blockRepeatedlyRefusedTask(state *models.State, task *models.Task, input DoerClaimRefusalInput, transitions map[models.TaskStatus][]models.TaskStatus, now time.Time) error {
	reason := fmt.Sprintf("%s: at least %d identical refusals since %s: %s", claimReasonRefusedRepeatedly, DoerClaimRefusalThreshold,
		task.ClaimRefusal.FirstAt.Format(time.RFC3339), boundedMaskedErrorString(input.Err, claimRefusalReasonLimit))
	question := fmt.Sprintf("Repair the cause the refusal names (for a broken worktree, in place with Git), or deliberately discard the preserved work with %s. Then, in either case, run %s to restore the task for a new claim.",
		brand.Command(recoverTaskOperation, task.ID)+" --fresh", brand.Command("unblock-task", task.ID))

	return blockRefusedClaim(state, task, transitions, models.TaskHistoryEntry{
		Time:   now,
		Agent:  &input.Authority.ID,
		Reason: &reason,
		Extra:  map[string]any{claimRefusalExtraKey: claimRefusalRepeatedValue},
	}, question)
}

// blockRefusedClaim moves a task whose doer claim was refused to BLOCKED, with
// entry's reason, and appends entry as its blocked history.
func blockRefusedClaim(state *models.State, task *models.Task, transitions map[models.TaskStatus][]models.TaskStatus, entry models.TaskHistoryEntry, question string) error {
	integrationFailed := task.Status == models.TaskStatusIntegrationFailed
	if err := task.TransitionWith(models.TaskStatusBlocked, transitions); err != nil {
		return err
	}
	// unblock-task restores the initial status, so record here what the refused
	// integration-fix claim would have, or the next doer is not told it is one.
	// Validation requires the matching history event.
	if integrationFailed {
		clearAttemptState(task, attemptStateIntegrationFixClaim)
		task.IntegrationFix = slices.ContainsFunc(task.History, func(past models.TaskHistoryEntry) bool {
			return past.Event == models.TaskEventIntegrationFailed
		})
	}
	task.BlockedReason = entry.Reason
	task.BlockedQuestions = []string{question}
	task.AssignedTo = nil
	task.LeaseExpires = nil
	task.ClaimRefusal = nil
	models.AdvanceLifecycle(task)
	releaseAgentsForTask(state, task.ID)
	entry.Event = models.TaskEventBlocked
	task.History = append(task.History, entry)
	return nil
}
