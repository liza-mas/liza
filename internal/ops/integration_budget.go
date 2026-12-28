package ops

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/log"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/secretmask"
	"github.com/liza-mas/liza/internal/statehygiene"
	"github.com/liza-mas/liza/internal/statevalidate"
)

const (
	integrationBudgetOperation = "integration-budget"

	// maxIntegrationBudgetApproverBytes bounds a person's name.
	maxIntegrationBudgetApproverBytes = 200
)

// Refusal codes of SetIntegrationBudget, in the error details.
const (
	integrationBudgetApprovalMissing    = "approval_missing"
	integrationBudgetApprovalStale      = "approval_stale"
	integrationBudgetApproverInvalid    = "approver_invalid"
	integrationBudgetReasonInvalid      = "reason_invalid"
	integrationBudgetBelowUsed          = "below_used"
	integrationBudgetGoalCompleted      = "goal_completed"
	integrationBudgetLedgerInconsistent = "ledger_inconsistent"
	integrationBudgetNoPolicy           = "deep_review_not_configured"
	integrationBudgetRunIdentityMissing = "run_identity_missing"
	integrationBudgetValueInvalid       = "value_invalid"
)

// errIntegrationBudgetUnchanged leaves the transaction without publishing anything,
// a pending liveness fold included.
var errIntegrationBudgetUnchanged = errors.New("integration budget already has the requested value")

// IntegrationBudgetStatus is one budget as a person needs it to decide on a change.
type IntegrationBudgetStatus struct {
	Budget  models.IntegrationBudget `json:"budget"`
	Current int                      `json:"current"`
	Default int                      `json:"default"`
	// Used counts issued work, finished or not: a change cannot go below it.
	Used    int `json:"used"`
	Changes int `json:"changes"`
	// Held names accepted Deep Review reports whose repairs the repair-round
	// limit refuses. They are not used rounds.
	Held []string `json:"held,omitempty"`
}

// IntegrationBudgetsReport is the read-only view of a run's integration budgets.
type IntegrationBudgetsReport struct {
	RunID      string                           `json:"run_id"`
	RunCreated time.Time                        `json:"run_created"`
	Budgets    []IntegrationBudgetStatus        `json:"budgets"`
	Changes    []models.IntegrationBudgetChange `json:"changes,omitempty"`
}

// IntegrationBudgets reads the four budgets of the run.
func IntegrationBudgets(projectRoot string) (*IntegrationBudgetsReport, error) {
	state, err := db.For(paths.New(projectRoot).StatePath()).ReadSnapshot()
	if err != nil {
		return nil, fmt.Errorf("read integration budgets: %w", err)
	}
	report := &IntegrationBudgetsReport{RunID: state.RunID(), RunCreated: state.Goal.Created.UTC(), Changes: state.IntegrationBudgetChanges}
	var defaults models.Config
	for _, budget := range models.IntegrationBudgets {
		status := IntegrationBudgetStatus{
			Budget: budget, Current: state.Config.IntegrationBudget(budget), Default: defaults.IntegrationBudget(budget),
			Used: integrationBudgetUsed(state, budget), Changes: state.IntegrationBudgetChangeCount(budget),
		}
		if budget == models.IntegrationBudgetRepairRounds {
			status.Held = heldDeepReviewReports(state)
		}
		report.Budgets = append(report.Budgets, status)
	}
	return report, nil
}

// SetIntegrationBudgetInput is one requested change with the approval a person typed
// for exactly that change.
type SetIntegrationBudgetInput struct {
	Budget   models.IntegrationBudget
	Value    int
	Approval string
	Approver string
	Reason   string
}

// SetIntegrationBudgetResult reports a committed change, or the value already in
// force (outcome unchanged, nothing written).
type SetIntegrationBudgetResult struct {
	Outcome  string                          `json:"outcome"`
	Budget   models.IntegrationBudget        `json:"budget"`
	Value    int                             `json:"value"`
	Change   *models.IntegrationBudgetChange `json:"change,omitempty"`
	Warnings []string                        `json:"warnings,omitempty"`
}

// SetIntegrationBudget changes one integration budget under an approval bound to the run,
// the budget, its next change number, the current value and the requested value.
// All of it is judged on the locked state, and a refusal writes nothing.
//
// The approval is an attestation: it makes the decision explicit, single-use
// and attributable, and cannot authenticate who typed it. The CLI owns the
// operator boundary (ADR-0267).
func SetIntegrationBudget(projectRoot string, input SetIntegrationBudgetInput) (*SetIntegrationBudgetResult, error) {
	if !input.Budget.IsValid() {
		return nil, integrationBudgetRefusal(integrationBudgetValueInvalid, fmt.Sprintf("unknown integration budget %q", input.Budget))
	}
	if input.Value < 1 {
		return nil, integrationBudgetRefusal(integrationBudgetValueInvalid, fmt.Sprintf("%s must be at least 1", input.Budget))
	}
	input.Approval = strings.TrimSpace(input.Approval)
	input.Approver = strings.TrimSpace(input.Approver)
	input.Reason = strings.TrimSpace(secretmask.New().MaskText(input.Reason))

	lp := paths.New(projectRoot)
	bb := db.For(lp.StatePath())
	var change models.IntegrationBudgetChange
	err := bb.Modify(func(state *models.State) error {
		if state.Config.IntegrationBudget(input.Budget) == input.Value {
			return errIntegrationBudgetUnchanged
		}
		var err error
		if change, err = approvedIntegrationBudgetChange(state, input, time.Now().UTC()); err != nil {
			return err
		}
		if !state.Config.SetIntegrationBudget(input.Budget, input.Value) {
			return integrationBudgetRefusal(integrationBudgetNoPolicy, fmt.Sprintf("this run has no Deep Review policy, so it has no %s budget", input.Budget))
		}
		state.IntegrationBudgetChanges = append(state.IntegrationBudgetChanges, change)
		return statevalidate.ValidateCandidate(state, bb.ReadSnapshot, projectRoot, false, os.Stderr)
	})
	if errors.Is(err, errIntegrationBudgetUnchanged) {
		return &SetIntegrationBudgetResult{Outcome: string(configSetUnchanged), Budget: input.Budget, Value: input.Value}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("set integration budget: %w", err)
	}

	result := &SetIntegrationBudgetResult{Outcome: string(configSetReplaced), Budget: input.Budget, Value: input.Value, Change: &change}
	if err := log.New(lp.LogPath()).Append(log.Entry{
		Timestamp: change.Time,
		Agent:     change.Actor,
		Action:    "integration_budget_changed",
		Detail:    fmt.Sprintf("%s change %d from %d to %d, approved by %s: %s", change.Budget, change.Number, change.From, change.To, change.Approver, change.Reason),
	}); err != nil {
		result.Warnings = append(result.Warnings, "change persisted; activity log write failed. Do not retry the change.")
	}
	return result, nil
}

// approvedIntegrationBudgetChange judges the request on the locked state and returns
// the record to append.
func approvedIntegrationBudgetChange(state *models.State, input SetIntegrationBudgetInput, now time.Time) (models.IntegrationBudgetChange, error) {
	refuse := func(code, reason string) (models.IntegrationBudgetChange, error) {
		return models.IntegrationBudgetChange{}, integrationBudgetRefusal(code, reason)
	}
	if state.Goal.Status == models.GoalStatusCompleted {
		return refuse(integrationBudgetGoalCompleted, "the goal is COMPLETED; its integration budgets no longer admit work")
	}
	if input.Budget != models.IntegrationBudgetGlobalGenerations && state.Config.DeepReview == nil {
		return refuse(integrationBudgetNoPolicy, fmt.Sprintf("this run has no Deep Review policy, so it has no %s budget", input.Budget))
	}
	if state.RunID() == "" || state.Goal.Created.IsZero() {
		return refuse(integrationBudgetRunIdentityMissing, "the state has no goal id or creation time to bind an approval to")
	}
	// ValidateCandidate tolerates violations already present, so a broken
	// history is refused here before anything is added to it.
	if violations := models.IntegrationBudgetViolations(state); len(violations) > 0 {
		return refuse(integrationBudgetLedgerInconsistent, fmt.Sprintf("recorded integration budget changes are inconsistent: %v; restore the last approved value first", violations[0]))
	}
	change := models.IntegrationBudgetChange{
		Time: now, RunID: state.RunID(), RunCreated: state.Goal.Created.UTC(),
		Budget: input.Budget, Number: state.IntegrationBudgetChangeCount(input.Budget) + 1,
		From: state.Config.IntegrationBudget(input.Budget), To: input.Value,
		Actor: actorOperator, Approver: input.Approver, Reason: input.Reason,
	}
	if used := integrationBudgetUsed(state, input.Budget); input.Value < used {
		return refuse(integrationBudgetBelowUsed, fmt.Sprintf("%s cannot be %d: %d already issued", input.Budget, input.Value, used))
	}

	required := integrationBudgetApproval(change)
	if input.Approval != required {
		code, reason := integrationBudgetApprovalStale, "the approval does not match this change on the current state"
		if input.Approval == "" {
			code, reason = integrationBudgetApprovalMissing, "this change needs a person's explicit approval"
		}
		refusal := integrationBudgetRefusal(code, fmt.Sprintf("%s; the person must type: %s", reason, required))
		refusal.Details["required_approval"] = required
		return models.IntegrationBudgetChange{}, refusal
	}
	if err := validateIntegrationBudgetApprover(state, input.Approver); err != nil {
		return models.IntegrationBudgetChange{}, err
	}
	if input.Reason == "" || len(input.Reason) > statehygiene.MaxStateTextBytes {
		return refuse(integrationBudgetReasonInvalid, fmt.Sprintf("a reason of at most %d bytes is required", statehygiene.MaxStateTextBytes))
	}
	return change, nil
}

// integrationBudgetApproval is the phrase a person types for one change. The change
// number makes it single-use: returning to an earlier value does not revive it.
// The creation instant separates runs whose ids share a second.
func integrationBudgetApproval(change models.IntegrationBudgetChange) string {
	return fmt.Sprintf("APPROVED: run %s created %s, %s change %d, from %d to %d",
		change.RunID, change.RunCreated.UTC().Format(time.RFC3339Nano), change.Budget, change.Number, change.From, change.To)
}

func validateIntegrationBudgetApprover(state *models.State, approver string) error {
	if approver == "" || len(approver) > maxIntegrationBudgetApproverBytes || strings.ContainsFunc(approver, unicode.IsControl) {
		return integrationBudgetRefusal(integrationBudgetApproverInvalid, fmt.Sprintf("the approver must be a person's name on one line of at most %d bytes", maxIntegrationBudgetApproverBytes))
	}
	if strings.EqualFold(approver, actorOperator) {
		return integrationBudgetRefusal(integrationBudgetApproverInvalid, "the approver must be a person, not the operator role that applies the change")
	}
	for id := range state.Agents {
		if strings.EqualFold(approver, id) {
			return integrationBudgetRefusal(integrationBudgetApproverInvalid, fmt.Sprintf("the approver must be a person; %s is an agent of this run", id))
		}
	}
	return nil
}

func integrationBudgetRefusal(code, reason string) *PreconditionError {
	return &PreconditionError{Reason: reason, Details: map[string]any{"code": code}}
}

// integrationBudgetUsed counts the work a budget has already issued. An analysis
// counts from its creation, since its evidence is recorded only at the verdict.
func integrationBudgetUsed(state *models.State, budget models.IntegrationBudget) int {
	switch budget {
	case models.IntegrationBudgetGlobalGenerations:
		return issuedAnalyses(state, func(analysis *models.IntegrationAnalysisMetadata) bool {
			// A prematurely recovered generation consumed no budget.
			return analysis.Phase == models.IntegrationAnalysisPhaseGlobal && analysis.DeepReviewRecheck == 0 &&
				analysis.Generation >= state.Goal.Integration.FirstGlobalGeneration()
		})
	case models.IntegrationBudgetIntegrationRechecks:
		return issuedAnalyses(state, func(analysis *models.IntegrationAnalysisMetadata) bool {
			return analysis.Phase == models.IntegrationAnalysisPhaseGlobal && analysis.DeepReviewRecheck > 0
		})
	case models.IntegrationBudgetDeepReviewGenerations:
		return issuedAnalyses(state, func(analysis *models.IntegrationAnalysisMetadata) bool {
			return analysis.Phase == models.IntegrationAnalysisPhaseDeep
		})
	case models.IntegrationBudgetRepairRounds:
		used := 0
		for i, report := range deepReportsWithFindings(state) {
			if deepRepairsAdmitted(state.FindTask(report)) {
				used = i + 1
			}
		}
		return used
	}
	return 0
}

func issuedAnalyses(state *models.State, counts func(*models.IntegrationAnalysisMetadata) bool) int {
	issued := 0
	for i := range state.Tasks {
		if analysis := state.Tasks[i].IntegrationAnalysis; analysis != nil && counts(analysis) {
			issued++
		}
	}
	return issued
}

// heldDeepReviewReports returns the accepted reports whose repairs the
// repair-round limit refuses. A retired report is not held: no budget releases it.
func heldDeepReviewReports(state *models.State) []string {
	var held []string
	for _, id := range deepReportsWithFindings(state) {
		task := state.FindTask(id)
		if task == nil || task.TransitionsExecuted[models.ReplannedTransition] || task.PlanHandoffRetired() {
			continue
		}
		if deepRepairLimitReached(state, id) && !deepRepairsAdmitted(task) {
			held = append(held, id)
		}
	}
	return held
}

// deepReportsWithFindings returns the analysis tasks of accepted reports with
// findings, in round order.
func deepReportsWithFindings(state *models.State) []string {
	if state.Goal.Integration == nil {
		return nil
	}
	var ids []string
	for _, report := range state.Goal.Integration.DeepReviews {
		if report.Verdict == models.IntegrationAnalysisVerdictFindings {
			ids = append(ids, report.AnalysisTaskID)
		}
	}
	return ids
}

// deepRepairsAdmitted reports whether the report's repair transition ran. A
// replan marks every transition of an unexpanded report as executed to fence
// it, so those markers admitted nothing.
func deepRepairsAdmitted(task *models.Task) bool {
	return task != nil && !task.TransitionsExecuted[models.ReplannedTransition] && hasExecutedOutputTransition(task.TransitionsExecuted)
}

// integrationBudgetGuidance tells whoever reads an exhausted budget how it changes.
func integrationBudgetGuidance() string {
	return fmt.Sprintf("a person can approve a change: %s", brand.Command(integrationBudgetOperation, "show"))
}
