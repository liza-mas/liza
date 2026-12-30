package ops

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/pipeline"
)

// acceptanceBlockedReasonLimit bounds the refusal text a blocked reason carries.
const acceptanceBlockedReasonLimit = 2000

// Blocked-reason classes: a blocked reason starts with its class, which
// operators and the support guide search for.
const (
	acceptanceReasonContentInvalid     = "acceptance_evidence_invalid"
	acceptanceReasonAllocationRepeated = "acceptance_claim_refused_repeatedly"
)

// History Extra keys, and the claim_refusal value, of the blocked entry a
// claim-stage refusal appends.
const (
	claimRefusalExtraKey        = "claim_refusal"
	claimRefusalAcceptanceValue = "acceptance_evidence"
	faultClassExtraKey          = "fault_class"
	integrationCommitExtraKey   = "integration_commit"
)

type acceptanceClaimBlockTestHooks struct {
	afterIntegrationEqualityCheck func()
}

var testAcceptanceClaimBlockHooks *acceptanceClaimBlockTestHooks

// observeAcceptanceClaimRefusal marks an acceptance refusal as claim-stage and
// records what it validated against, so a supervisor can escalate it without
// re-deriving the observation from a later, possibly repaired, state.
func observeAcceptanceClaimRefusal(err error, state *models.State, task *models.Task, integrationCommit string) {
	var refusal *AcceptanceEvidenceError
	if !stderrors.As(err, &refusal) {
		return
	}
	refusal.Claim = &AcceptanceClaimObservation{
		AllocationRef:     acceptanceAllocationRef(task),
		IntegrationCommit: integrationCommit,
		Digest:            AcceptanceObservation(state, task),
	}
}

// AcceptanceObservation digests every state input acceptance validation reads
// for task: the whole task record, the whole record of each effective parent
// (a missing parent is recorded as such), the proof reaffirmations recorded
// against those parents and the runtime-input instances bound to task. The
// refusal count is not an input and is left out: counting a refusal must not
// invalidate the observation it carries. Whole records rather than a field list
// keep it conservative: any change to them, including a repair, yields a
// different digest. It returns "" when the records cannot be encoded, which
// never matches.
func AcceptanceObservation(state *models.State, task *models.Task) string {
	if state == nil || task == nil {
		return ""
	}
	observed := *task
	observed.ClaimRefusal = nil
	parentIDs := task.EffectiveParentTasks()
	parents := planEvidenceRecords(state, parentIDs)
	var reaffirmations []models.ProofReaffirmation
	for _, reaffirmation := range state.ProofReaffirmations {
		if slices.Contains(parentIDs, reaffirmation.ParentTask) {
			reaffirmations = append(reaffirmations, reaffirmation)
		}
	}
	// Recording or binding an instance repairs a runtime-input refusal, so the
	// task's ledger instances are part of what the refusal observed.
	var instances map[string]models.RuntimeInputInstance
	for id, instance := range state.RuntimeInputs {
		if instance.BoundTo(task.ID) {
			if instances == nil {
				instances = map[string]models.RuntimeInputInstance{}
			}
			instances[id] = instance
		}
	}
	payload, err := json.Marshal(struct {
		Task           *models.Task
		Parents        []*models.Task
		Reaffirmations []models.ProofReaffirmation
		RuntimeInputs  map[string]models.RuntimeInputInstance `json:",omitempty"`
	}{&observed, parents, reaffirmations, instances})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// BlockAcceptanceRefusedTask escalates a claim-stage acceptance refusal to
// BLOCKED so the orchestrator is woken to repair it, instead of the task
// staying claimable and being refused on every poll (D63). It blocks only when
// the refusal is still current: integration has not moved from the commit the
// refusal validated against — checked under the same linearization integration
// merges take, and released before the state write — and the task, its parents
// and their reaffirmations are unchanged. A stale refusal returns false with no
// effect. Only content and allocation refusals escalate; the caller decides
// when an allocation refusal has repeated enough.
func BlockAcceptanceRefusedTask(projectRoot string, authority models.AgentAuthority, refusal *AcceptanceEvidenceError) (bool, error) {
	if refusal == nil || refusal.Claim == nil || refusal.Claim.Digest == "" {
		return false, nil
	}
	reason, question, ok := acceptanceRefusalBlockText(refusal)
	if !ok {
		return false, nil
	}
	resolver, _, err := loadResolver(projectRoot)
	if err != nil {
		return false, err
	}
	pipelineTransitions := BuildPipelineTransitions(resolver)
	bb := db.For(paths.New(projectRoot).StatePath())
	state, err := bb.Read()
	if err != nil {
		return false, err
	}
	integrationBranch := state.Config.IntegrationBranch
	taskID := refusal.TaskID

	blocked := false
	err = withEffectiveIntegrationCompletionLinearization(projectRoot, "block acceptance-refused task "+taskID, func() error {
		var current string
		if lockErr := withIntegrationMutationLock(projectRoot, "verify acceptance refusal integration "+taskID, func() error {
			var resolveErr error
			current, resolveErr = git.New(projectRoot).GetCommitSHA(integrationBranch)
			return resolveErr
		}); lockErr != nil {
			return fmt.Errorf("verify acceptance refusal integration ref: %w", lockErr)
		}
		if current != refusal.Claim.IntegrationCommit {
			return nil
		}
		if testAcceptanceClaimBlockHooks != nil && testAcceptanceClaimBlockHooks.afterIntegrationEqualityCheck != nil {
			testAcceptanceClaimBlockHooks.afterIntegrationEqualityCheck()
		}
		return lifecycleMutation(bb, &authority)(func(state *models.State) error {
			// Reset per attempt: a re-run transaction reports its own outcome.
			blocked = false
			task := state.FindTask(taskID)
			if task == nil || !doerClaimStartStatus(task, resolver) {
				return nil
			}
			if AcceptanceObservation(state, task) != refusal.Claim.Digest {
				return nil
			}
			extra := map[string]any{
				claimRefusalExtraKey:      claimRefusalAcceptanceValue,
				faultClassExtraKey:        string(refusal.Class),
				integrationCommitExtraKey: refusal.Claim.IntegrationCommit,
			}
			// Only the operator can provision a runtime input, so the question
			// is the episode's human ask; other classes are agent repairs.
			if refusal.Class == AcceptanceFaultRuntimeInput {
				extra[models.AwaitingHumanExtraKey] = runtimeInputHumanAsk(refusal)
			}
			if err := blockRefusedClaim(state, task, pipelineTransitions, models.TaskHistoryEntry{
				Time:   time.Now().UTC(),
				Agent:  &authority.ID,
				Reason: &reason,
				Extra:  extra,
			}, question); err != nil {
				return err
			}
			blocked = true
			return nil
		})
	})
	if err != nil {
		return false, err
	}
	return blocked, nil
}

// acceptanceRefusalBlockText renders the blocked reason and the orchestrator's
// question. A content refusal asserts the allocation is invalid; an allocation
// refusal only reports that it repeated, since its helpers cannot tell an
// invalid allocation from a failed read.
func acceptanceRefusalBlockText(refusal *AcceptanceEvidenceError) (string, string, bool) {
	fault := fmt.Sprintf("%s (%s): %s", refusal.Field, refusal.Claim.AllocationRef, refusal.Reason)
	unblock := brand.Command("unblock-task", refusal.TaskID)
	var reason, question string
	switch refusal.Class {
	case AcceptanceFaultContent:
		reason = acceptanceReasonContentInvalid + ": " + fault
		question = fmt.Sprintf("Correct the task's acceptance allocation (plan_ref/spec_ref, validation, parent tasks) to match the reviewed section — normally with %s, which supersedes this task — or repair its integration-side cause and, keeping this task, run %s to restore it for a new claim.", brand.Command("replace-task"), unblock)
	case AcceptanceFaultRuntimeInput:
		reason, question = runtimeInputBlockText(refusal)
		return truncateForDiagnostics(reason, acceptanceBlockedReasonLimit), question, true
	case AcceptanceFaultAllocation:
		if refusal.DriftedReference != "" {
			reason = fmt.Sprintf("%s: %d identical refusals, the last at %s: %s", acceptanceReasonAllocationRepeated, DoerClaimRefusalThreshold, refusal.Claim.IntegrationCommit, fault)
			question = fmt.Sprintf("Does approved-proof reference %q still hold on its changed content? If it does, %s. Then run %s --reason \"<what was reaffirmed>\" to restore the task for a new claim. If it does not, supersede this task and plan the changed requirement again.",
				refusal.DriftedReference, reaffirmProofSteps(refusal.TaskID), unblock)
			break
		}
		reason = fmt.Sprintf("%s: %d identical refusals, the last at %s: %s — may be an invalid allocation or a persistent repository read failure", acceptanceReasonAllocationRepeated, DoerClaimRefusalThreshold, refusal.Claim.IntegrationCommit, fault)
		question = fmt.Sprintf("Check the allocation (parent tasks and their approval and output, plan_ref, validation, proof reaffirmations) and repository health; replace this task with %s, or repair the cause and, keeping this task, run %s to restore it for a new claim.", brand.Command("replace-task"), unblock)
	default:
		return "", "", false
	}
	reason = truncateForDiagnostics(acceptanceExecutionMask(os.Environ())(reason), acceptanceBlockedReasonLimit)
	return reason, question, true
}

// doerClaimStartStatus reports whether task is where a fresh doer claim finds
// it: its role-pair initial status, rejected awaiting a reclaim, or failed
// integration awaiting its fix. Both claim-refusal blocks start from here.
func doerClaimStartStatus(task *models.Task, resolver *pipeline.Resolver) bool {
	if task.Status == models.TaskStatusIntegrationFailed {
		return true
	}
	if task.RolePair == "" {
		return task.Status == models.TaskStatusReady || task.Status == models.TaskStatusRejected
	}
	if initial, err := resolver.InitialStatus(task.RolePair); err == nil && task.Status == initial {
		return true
	}
	rejected, err := resolver.RejectedStatus(task.RolePair)
	return err == nil && task.Status == rejected
}

// runtimeInputBlockText is the blocked reason and operator question for a
// runtime-input refusal, at claim or at the submission gate. It names input
// ids only, never artifact paths.
func runtimeInputBlockText(refusal *AcceptanceEvidenceError) (string, string) {
	return string(runtimeInputCodeUnavailable) + ": " + refusal.Reason, runtimeInputQuestion(refusal, refusal.Reason)
}

func runtimeInputQuestion(refusal *AcceptanceEvidenceError, refused string) string {
	return fmt.Sprintf("Operator: %s for each refused input (%s), then run %s to restore it.",
		runtimeInputOperatorAction(refusal.TaskID, refusal.Input), refused, brand.Command("unblock-task", refusal.TaskID))
}

// runtimeInputHumanAskLimit bounds the AWAITING HUMAN ask a runtime-input
// refusal records, well inside the 4096-byte human_action bound: a refusal can
// list up to 64 inputs with 128-byte IDs. The blocked question keeps them all.
const runtimeInputHumanAskLimit = 1024

// runtimeInputHumanAsk is the blocked question, with the refused inputs cut to
// as many whole codes as fit the limit and a count of the rest.
func runtimeInputHumanAsk(refusal *AcceptanceEvidenceError) string {
	codes := strings.Split(refusal.Reason, ", ")
	for shown := len(codes); shown > 0; shown-- {
		refused := strings.Join(codes[:shown], ", ")
		if shown < len(codes) {
			refused += fmt.Sprintf(" and %d more listed in blocked_questions", len(codes)-shown)
		}
		if ask := runtimeInputQuestion(refusal, refused); len(ask) <= runtimeInputHumanAskLimit {
			return ask
		}
	}
	return truncateForDiagnostics(runtimeInputQuestion(refusal, fmt.Sprintf("%d inputs listed in blocked_questions", len(codes))), runtimeInputHumanAskLimit)
}
