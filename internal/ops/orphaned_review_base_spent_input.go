package ops

import (
	stderrors "errors"
	"fmt"
	"os"

	"github.com/liza-mas/liza/internal/models"
)

// An orphaned-base heal runs its acceptance batch again and may spend
// single_use runtime inputs. These helpers keep a heal that spent them without
// a verdict on the candidate waiting for fresh ones (ADR-0200).

// keepSpentRepair restores the submitted HEAD and keeps the preparation of a
// heal that spent a single_use input without a verdict on the candidate. The
// next invocation then asks for fresh inputs, instead of blaming the candidate
// for the spent ones.
func (h *orphanHeal) keepSpentRepair(oldHead string, cause error) (OrphanedBaseHealOutcome, error) {
	if err := h.undo(oldHead); err != nil {
		return OrphanedBaseHealNotApplicable, stderrors.Join(err, cause)
	}
	// The general acceptance advice, update-review-commit, is no repair here.
	detail := cause.Error()
	var evidence *AcceptanceEvidenceError
	if stderrors.As(cause, &evidence) {
		detail = acceptanceExecutionMask(os.Environ())(fmt.Sprintf("%s: %s", evidence.Field, evidence.Reason))
	}
	return OrphanedBaseHealNotApplicable, &OrphanedBaseHealFencedError{
		TaskID: h.in.TaskID, Err: cause,
		Reason:       "the repair spent its runtime inputs without a verdict on the candidate: " + truncateForDiagnostics(detail, orphanedBaseHealCauseLimit),
		RecoveryHint: "have an operator fix the cause and supply fresh inputs; the next review claim then repeats the repair",
	}
}

// checkSettlementInputs fences a heal that follows an unfinished one until
// every runtime input its acceptance batch needs is available.
func (h *orphanHeal) checkSettlementInputs(state *models.State, task *models.Task) error {
	refusal := checkRuntimeInputReadiness(h.in.ProjectRoot, state, task, false)
	if refusal == nil {
		return nil
	}
	return &OrphanedBaseHealFencedError{
		TaskID: task.ID, Reason: "required runtime inputs are unavailable: " + refusal.Reason,
		RecoveryHint: "have an operator supply fresh inputs before the repair is retried: " + runtimeInputOperatorAction(task.ID, refusal.Input),
	}
}

// inconclusiveHealFailure reports an acceptance failure that is no verdict on
// the candidate: a transient one, a timeout or a command without an ordinary
// failing exit.
func inconclusiveHealFailure(err error) bool {
	var evidence *AcceptanceEvidenceError
	return !deterministicHealRefusal(err) || (stderrors.As(err, &evidence) && evidence.inconclusive)
}
