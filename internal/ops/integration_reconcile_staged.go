package ops

import (
	"bytes"
	"errors"
	"io"
	"os"
	"slices"

	"github.com/liza-mas/liza/internal/db"
	gitpkg "github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
)

// stagedIntegrationReconciliation is a reconciliation computed but not yet
// written: its input snapshot, the candidate projected from it, and the guard
// it was computed under.
type stagedIntegrationReconciliation struct {
	snapshot, candidate *models.State
	guard               func(*models.State) error
	warnings            bytes.Buffer
}

func (staged *stagedIntegrationReconciliation) warningWriter() io.Writer {
	if staged == nil {
		return os.Stderr
	}
	staged.warnings.Reset()
	return &staged.warnings
}

func (staged *stagedIntegrationReconciliation) finishWarnings(w io.Writer, err error) {
	if staged == nil {
		return
	}
	defer staged.warnings.Reset()
	// Changed input is retried with a fresh stage; its warnings are stale.
	if !errors.Is(err, ErrCheckpointMismatch) && !errors.Is(err, errIntegrationReconcileChanged) {
		_, _ = staged.warnings.WriteTo(w)
	}
}

// applyTo writes the staged candidate into current. It refuses with the
// guard's error when the guard rejects current, checked first so a rejection
// is never reported as a changed input, and otherwise with
// errIntegrationReconcileChanged when current is no longer the staged input.
func (staged *stagedIntegrationReconciliation) applyTo(current *models.State) error {
	if staged.guard != nil {
		if err := staged.guard(current); err != nil {
			return err
		}
	}
	if !sameIntegrationReconciliationInput(staged.snapshot, current) {
		return errIntegrationReconcileChanged
	}
	current.Goal = staged.candidate.Goal
	current.Tasks = staged.candidate.Tasks
	current.Sprint.Scope.Planned = slices.Clone(staged.candidate.Sprint.Scope.Planned)
	return nil
}

// result is the state applyTo writes over the staged input, for a decision
// taken before the transaction that writes it.
func (staged *stagedIntegrationReconciliation) result() (*models.State, error) {
	state := db.CloneState(staged.snapshot)
	return state, staged.applyTo(state)
}

// extendStagedIntegrationReconciliation reconciles once more on what stage
// would write, as the next reconciliation would once it is written, and folds
// the result into the stage; it reports whether anything changed. One pass
// takes one step (the clean closure it restores is what unlocks a Deep Review
// request), and a checked resume writes nothing before its own transaction,
// so it stages the steps a written reconciliation would take across calls.
// stage keeps its input snapshot: its transaction applies every step on the
// state that pass was computed from. The caller holds the completion lock.
func extendStagedIntegrationReconciliation(projectRoot string, stage *stagedIntegrationReconciliation) (bool, error) {
	resolver, capability, err := loadIntegrationReconciliationCapability(projectRoot)
	if err != nil {
		return false, err
	}
	input, err := stage.result()
	if err != nil {
		return false, err
	}
	pass, err := evaluateIntegrationReconcilePass(projectRoot, resolver, capability, input, gitpkg.New(projectRoot))
	if err != nil {
		return false, err
	}
	result := &models.ReconcileIntegrationAnalysesResult{}
	previous, baseline, candidate, err := pass.project(projectRoot, result)
	if err != nil || !result.Changed {
		return false, err
	}
	if err := validateIntegrationLifecycleCandidateWithWarnings(projectRoot, func() (*models.State, error) { return baseline, nil }, previous, candidate, &stage.warnings); err != nil {
		return false, err
	}
	stage.candidate = candidate
	return true, nil
}
