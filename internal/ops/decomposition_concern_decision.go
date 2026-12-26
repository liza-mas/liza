package ops

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/pipeline"
)

// DecideDecompositionConcern keeps decision evidence and the resulting fence
// in one transaction. Each report closes independently of overlapping reports.
func DecideDecompositionConcern(root, id string, authority models.AgentAuthority, decision models.ConcernDecision) (models.ConcernReport, error) {
	var result models.ConcernReport
	if strings.TrimSpace(decision.Rationale) == "" || strings.TrimSpace(decision.Evidence) == "" {
		return result, &PreconditionError{Reason: "a concern decision requires rationale and supporting evidence"}
	}
	resolver, _, err := loadResolver(root)
	if err != nil {
		return result, err
	}
	if err := requireOrchestratorType(resolver, authority.ID); err != nil {
		return result, err
	}
	decision.Actor = authority.ID
	decision.At = time.Time{}
	if len(decision.Boundaries) == 0 {
		decision.Boundaries = nil
	}
	if len(decision.Compatibility) == 0 {
		decision.Compatibility = nil
	}
	if len(decision.Followups) == 0 {
		decision.Followups = nil
	}
	bb := db.For(paths.New(root).StatePath())
	err = ModifyWithAgentAuthority(bb, authority, func(state *models.State) error {
		group, report := findConcern(state, id)
		if report == nil {
			return &PreconditionError{Reason: fmt.Sprintf("unknown decomposition concern %q", id)}
		}
		previous := report.LatestDecision()
		previous.At = time.Time{}
		if decision.Correction == nil {
			previous.Correction = nil
		}
		if reflect.DeepEqual(previous, decision) {
			result = *report
			return nil
		}
		if !report.Open() {
			return &PreconditionError{Reason: fmt.Sprintf("decomposition concern %s is already resolved", id)}
		}
		correction := group.Correction
		if decision.Correction != nil {
			if decision.Disposition != models.ConcernCorrecting {
				return &PreconditionError{Reason: "bind a correction with the correcting disposition"}
			}
			if correction != nil && *correction != *decision.Correction {
				old := state.FindTask(correction.TaskID)
				retired := old != nil && (old.Status == models.TaskStatusAbandoned || old.Status == models.TaskStatusSuperseded)
				if !retired && concernCorrectionInUse(group, correction.TaskID) {
					return &PreconditionError{Reason: "the parent decision already has a correction; resolve or retire that work first"}
				}
			}
			correction = decision.Correction
		}
		if err := validateConcernDecision(state, resolver, *report, group.Correction, correction, decision); err != nil {
			return err
		}
		group.Correction = correction
		switch decision.Disposition {
		case models.ConcernCorrecting, models.ConcernReview, models.ConcernReconciled:
			decision.Correction = correction
		}
		decision.At = time.Now().UTC()
		report.Decisions = append(report.Decisions, decision)
		if decision.Disposition == models.ConcernCorrecting && concernNeedsOperator(state, *report, resolver) {
			report.SeenSignal = ""
		} else if decision.Disposition != models.ConcernClarification {
			report.SeenSignal = concernSignal(state, *group, *report, resolver, decision.At)
		}
		result = *report
		return nil
	})
	if err == nil {
		switch decision.Disposition {
		case models.ConcernEscalated:
			err = writeConcernAlert(root, result, "escalated", result.LatestDecision().At.Format(time.RFC3339Nano))
		case models.ConcernAcknowledged:
			err = writeConcernAlert(root, result, "acknowledged and still unresolved", "unresolved")
		}
	}
	return result, err
}

func concernCorrectionInUse(group *models.DecompositionConcern, id string) bool {
	for _, report := range group.Reports {
		if report.Open() {
			for _, decision := range report.Decisions {
				if decision.Correction != nil && decision.Correction.TaskID == id {
					return true
				}
			}
		}
	}
	return false
}

func validateConcernDecision(state *models.State, resolver *pipeline.Resolver, report models.ConcernReport, active, correction *models.ConcernCorrection, decision models.ConcernDecision) error {
	switch decision.Disposition {
	case models.ConcernAcknowledged, models.ConcernClarification, models.ConcernEscalated, models.ConcernDismissed:
		return nil
	case models.ConcernCorrecting, models.ConcernReview, models.ConcernReconciled:
	default:
		return &PreconditionError{Reason: fmt.Sprintf("unknown concern disposition %q", decision.Disposition)}
	}
	corrected, err := concernCorrectionTask(state, resolver, report, active, correction)
	if err != nil || decision.Disposition == models.ConcernCorrecting {
		return err
	}
	if err := verifyConcernCorrection(state, report, *correction, corrected, decision.Disposition == models.ConcernReconciled); err != nil {
		return err
	}
	boundaries := concernWorkBoundaries(state, report, correction, resolver)
	if decision.Disposition == models.ConcernReview {
		task := state.FindTask(decision.ReviewTask)
		boundary, affected := boundaries[decision.ReviewTask]
		if task == nil || !affected || decision.Boundaries[task.ID] != boundary ||
			decision.ReviewSHA == "" || optionalValue(task.ReviewCommit) != decision.ReviewSHA {
			return &PreconditionError{Reason: "review admission requires the current affected task boundary and exact submitted commit"}
		}
		submitted, _ := resolver.SubmittedStatus(task.RolePair)
		partial, _ := resolver.PartiallyApprovedStatus(task.RolePair)
		if task.Status != submitted && task.Status != partial {
			return &PreconditionError{Reason: "review admission requires a submitted task awaiting review"}
		}
		return nil
	}
	if !maps.Equal(boundaries, decision.Boundaries) {
		return &PreconditionError{Reason: "reconciliation requires every affected task at its current boundary; list the concern again"}
	}
	work := models.AffectedConcernWork(state.Tasks, report, resolver)
	for _, id := range slices.Sorted(maps.Keys(boundaries)) {
		if err := verifyConcernWork(state, resolver, *correction, decision, id, work[id]); err != nil {
			return err
		}
	}
	return nil
}

func concernCorrectionTask(state *models.State, resolver *pipeline.Resolver, report models.ConcernReport, active, correction *models.ConcernCorrection) (*models.Task, error) {
	if correction == nil {
		return nil, &PreconditionError{Reason: "a reviewed correction route and task are required"}
	}
	parent := state.FindTask(report.Input.ParentID)
	task := state.FindTask(correction.TaskID)
	if task == nil || parent == nil || task.ID == parent.ID || task.ID == report.Input.TaskID || slices.Contains(report.Input.Work, task.ID) || slices.Contains(report.Input.Handoffs, task.ID) {
		return nil, &PreconditionError{Reason: "correction must identify distinct work for this parent decision"}
	}
	linked := planningConcernTask(task, resolver) && task.RolePair == parent.RolePair &&
		task.PlanningChange != nil && task.PlanningChange.OriginalTaskID == parent.ID
	switch correction.Route {
	case models.ConcernAmendment:
		if linked && task.AmendsPlan == parent.ID && parent.PlanAmendment != nil &&
			(parent.PlanAmendment.Pending == task.ID || slices.Contains(parent.PlanAmendment.Applied, task.ID)) {
			return task, nil
		}
	case models.ConcernReplan:
		source := state.FindTask(optionalValue(task.Supersedes))
		if source != nil && (source.ID == parent.ID || models.ConcernHandoffSources(state.Tasks, report)[source.ID]) &&
			planningConcernTask(task, resolver) && task.RolePair == source.RolePair &&
			task.PlanningChange != nil && task.PlanningChange.Kind == models.PlanningChangeReplan &&
			task.PlanningChange.OriginalTaskID == source.ID && task.AmendsPlan == "" &&
			source.TransitionsExecuted[models.ReplannedTransition] {
			return task, nil
		}
	case models.ConcernReplacement:
		if linked && task.PlanningChange.Kind == models.PlanningChangeCorrection && task.AmendsPlan == "" &&
			(task.ID == concernReplacementPlanID(report.Input) || active != nil && *active == *correction) &&
			!models.AffectedConcernWork(state.Tasks, report, resolver)[task.ID] {
			return task, nil
		}
	case models.ConcernFollowup:
		if slices.Contains(report.AffectedWork, task.ID) {
			return nil, &PreconditionError{Reason: "an already affected consumer cannot be its own follow-up correction"}
		}
		for _, id := range task.DependsOn {
			source := state.FindTask(id)
			if source != nil && source.Status == models.TaskStatusMerged && slices.Contains(report.AffectedWork, id) {
				return task, nil
			}
		}
	}
	return nil, &PreconditionError{Reason: "correction route does not match the recorded planning or follow-up lineage"}
}

func verifyConcernCorrection(state *models.State, report models.ConcernReport, correction models.ConcernCorrection, task *models.Task, reconciled bool) error {
	if !independentlyReviewedMerge(task) {
		return &PreconditionError{Reason: fmt.Sprintf("correction %s needs an independently reviewed merge", task.ID)}
	}
	if correction.Route == models.ConcernAmendment {
		parent := state.FindTask(report.Input.ParentID)
		effective, err := EffectivePlanReview(state, parent)
		if err != nil {
			return fmt.Errorf("read correction review lineage: %w", err)
		}
		if effective.ID != task.ID {
			return &PreconditionError{Reason: "the named amendment has not become the parent's effective review"}
		}
	}
	// Review of an in-flight original may be needed before it is eligible
	// for replacement. Only release requires the generation receipts.
	if reconciled && correction.Route == models.ConcernReplacement {
		replaced := false
		for _, entry := range task.Output {
			if entry.Supersedes == "" {
				continue
			}
			if !concernReplacementRecorded(state, entry.Supersedes, task) {
				return &PreconditionError{Reason: fmt.Sprintf("reviewed replacement and dependency changes for %s are not recorded", entry.Supersedes)}
			}
			replaced = true
		}
		if !replaced {
			return &PreconditionError{Reason: "structural correction has no reviewed replacement"}
		}
	}
	return nil
}

// independentlyReviewedMerge reports whether task merged with complete reviewed
// change attribution and an approver other than its author.
func independentlyReviewedMerge(task *models.Task) bool {
	if task == nil || task.Status != models.TaskStatusMerged {
		return false
	}
	base, review, reviewed, err := MergedReviewedRange(task)
	if err != nil || !reviewed || !models.IsFullReviewCommit(base) ||
		!models.IsFullReviewCommit(review) || !models.IsFullReviewCommit(*task.MergeCommit) {
		return false
	}
	author := acceptanceParentAuthor(task)
	approver := task.LastApprover()
	if approver == "" {
		approver = optionalValue(task.ApprovedBy)
	}
	return author != "" && approver != "" && approver != author
}

func concernReplacementRecorded(state *models.State, id string, correction *models.Task) bool {
	original := state.FindTask(id)
	if original == nil || original.Status != models.TaskStatusSuperseded || len(original.SupersededBy) == 0 {
		return false
	}
	expected := 0
	for _, entry := range correction.Output {
		if entry.Supersedes == id {
			expected++
		}
	}
	if expected != len(original.SupersededBy) {
		return false
	}
	for _, replacementID := range original.SupersededBy {
		task := state.FindTask(replacementID)
		if task == nil || optionalValue(task.Supersedes) != id || !slices.Contains(task.EffectiveParentTasks(), correction.ID) {
			return false
		}
	}
	for i := range state.Tasks {
		task := &state.Tasks[i]
		if !task.Status.IsTerminal() && slices.Contains(task.DependsOn, id) {
			return false
		}
	}
	return true
}

func verifyConcernWork(state *models.State, resolver *pipeline.Resolver, correction models.ConcernCorrection, decision models.ConcernDecision, id string, work bool) error {
	task := state.FindTask(id)
	if task == nil {
		return &PreconditionError{Reason: fmt.Sprintf("reconcile missing affected task %s before release", id)}
	}
	executing, _ := resolver.ExecutingStatus(task.RolePair)
	if task.Status == executing {
		return &PreconditionError{Reason: fmt.Sprintf("affected task %s has no stable submission boundary yet", id)}
	}
	if !work || task.Status == models.TaskStatusSuperseded || task.Status == models.TaskStatusAbandoned {
		return nil
	}
	if strings.TrimSpace(decision.Compatibility[id]) != "" {
		return nil
	}
	if task.Status != models.TaskStatusMerged {
		return &PreconditionError{Reason: fmt.Sprintf("record compatibility or required rework for affected task %s", id)}
	}
	followupID := decision.Followups[id]
	if followupID == "" && correction.Route == models.ConcernFollowup {
		followupID = correction.TaskID
	}
	followup := state.FindTask(followupID)
	if followupID != id && independentlyReviewedMerge(followup) &&
		(slices.Contains(followup.DependsOn, id) || concernDescendsFrom(state, followupID, id)) {
		return nil
	}
	return &PreconditionError{Reason: fmt.Sprintf("merged affected task %s requires an attributable reviewed follow-up or reasoned dismissal", id)}
}
