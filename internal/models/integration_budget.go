package models

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// IntegrationBudget names one limit on how much integration and Deep Review work a
// run may issue. Each is enforced and changed on its own (ADR-0267).
type IntegrationBudget string

const (
	IntegrationBudgetGlobalGenerations     IntegrationBudget = "global-generations"
	IntegrationBudgetDeepReviewGenerations IntegrationBudget = "deep-review-generations"
	IntegrationBudgetRepairRounds          IntegrationBudget = "repair-rounds"
	IntegrationBudgetIntegrationRechecks   IntegrationBudget = "integration-rechecks"
)

// IntegrationBudgets lists the budgets in display order.
var IntegrationBudgets = []IntegrationBudget{
	IntegrationBudgetGlobalGenerations, IntegrationBudgetDeepReviewGenerations,
	IntegrationBudgetRepairRounds, IntegrationBudgetIntegrationRechecks,
}

// IsValid reports whether the budget is one of IntegrationBudgets.
func (budget IntegrationBudget) IsValid() bool { return slices.Contains(IntegrationBudgets, budget) }

// ConfigKey is where the state file stores the budget.
func (budget IntegrationBudget) ConfigKey() string {
	switch budget {
	case IntegrationBudgetGlobalGenerations:
		return "config.max_global_integration_generations"
	case IntegrationBudgetDeepReviewGenerations:
		return "config.deep_review.generation_limit"
	case IntegrationBudgetRepairRounds:
		return "config.deep_review.repair_round_limit"
	case IntegrationBudgetIntegrationRechecks:
		return "config.deep_review.integration_recheck_limit"
	}
	return ""
}

// IntegrationBudget returns the value in force, defaults applied.
func (config *Config) IntegrationBudget(budget IntegrationBudget) int {
	deep := config.DeepReview.WithDefaults()
	switch budget {
	case IntegrationBudgetGlobalGenerations:
		return NormalizeGlobalIntegrationGenerationLimit(config.MaxGlobalIntegrationGenerations)
	case IntegrationBudgetDeepReviewGenerations:
		return deep.GenerationLimit
	case IntegrationBudgetRepairRounds:
		return deep.RepairRoundLimit
	case IntegrationBudgetIntegrationRechecks:
		return deep.IntegrationRecheckLimit
	}
	return 0
}

// SetIntegrationBudget stores one budget and leaves the others in their stored
// form. It reports false, changing nothing, when the run has no Deep Review
// policy to hold the value.
func (config *Config) SetIntegrationBudget(budget IntegrationBudget, value int) bool {
	if budget == IntegrationBudgetGlobalGenerations {
		config.MaxGlobalIntegrationGenerations = value
		return true
	}
	if config.DeepReview == nil {
		return false
	}
	switch budget {
	case IntegrationBudgetDeepReviewGenerations:
		config.DeepReview.GenerationLimit = value
	case IntegrationBudgetRepairRounds:
		config.DeepReview.RepairRoundLimit = value
	case IntegrationBudgetIntegrationRechecks:
		config.DeepReview.IntegrationRecheckLimit = value
	default:
		return false
	}
	return true
}

// IntegrationBudgetChange records one approved change. The list is append-only and
// Number counts the changes of one budget, from 1.
type IntegrationBudgetChange struct {
	Time       time.Time         `yaml:"time" json:"time"`
	RunID      string            `yaml:"run_id" json:"run_id"`
	RunCreated time.Time         `yaml:"run_created" json:"run_created"`
	Budget     IntegrationBudget `yaml:"budget" json:"budget"`
	Number     int               `yaml:"number" json:"number"`
	From       int               `yaml:"from" json:"from"`
	To         int               `yaml:"to" json:"to"`
	Actor      string            `yaml:"actor" json:"actor"`
	Approver   string            `yaml:"approver" json:"approver"`
	Reason     string            `yaml:"reason" json:"reason"`
}

// RunID returns the run's identity: run.id when a state carries one, else the
// id of its goal, which initialization writes and an archive keeps. A goal id
// has one-second resolution; what must tell two runs apart also uses
// Goal.Created.
func (s *State) RunID() string {
	run, _ := s.Extra["run"].(map[string]any)
	if id, _ := run["id"].(string); id != "" {
		return id
	}
	return s.Goal.ID
}

// IntegrationBudgetChangeCount returns how many changes of budget are recorded.
func (s *State) IntegrationBudgetChangeCount(budget IntegrationBudget) int {
	count := 0
	for _, change := range s.IntegrationBudgetChanges {
		if change.Budget == budget {
			count++
		}
	}
	return count
}

// IntegrationBudgetViolations reports records that are incomplete, belong to another
// run or do not chain, and a value in force that differs from the last approved
// one, as a hand edit leaves it.
func IntegrationBudgetViolations(state *State) []error {
	var violations []error
	last := make(map[IntegrationBudget]IntegrationBudgetChange)
	for i, change := range state.IntegrationBudgetChanges {
		fail := func(format string, args ...any) {
			violations = append(violations, fmt.Errorf("integration_budget_changes[%d]: %s", i, fmt.Sprintf(format, args...)))
		}
		if !change.Budget.IsValid() {
			fail("unknown budget %q", change.Budget)
			continue
		}
		if change.Time.IsZero() || strings.TrimSpace(change.Actor) == "" ||
			strings.TrimSpace(change.Approver) == "" || strings.TrimSpace(change.Reason) == "" {
			fail("time, actor, approver and reason are required")
		}
		if change.RunID != state.RunID() || !change.RunCreated.Equal(state.Goal.Created) {
			fail("%s change %d was approved for another run", change.Budget, change.Number)
		}
		if change.To < 1 || change.From == change.To {
			fail("%s change %d goes from %d to %d", change.Budget, change.Number, change.From, change.To)
		}
		previous, exists := last[change.Budget]
		if change.Number != previous.Number+1 || exists && change.From != previous.To {
			fail("%s change %d from %d does not follow change %d", change.Budget, change.Number, change.From, previous.Number)
		}
		last[change.Budget] = change
	}
	for _, budget := range IntegrationBudgets {
		if change, exists := last[budget]; exists && state.Config.IntegrationBudget(budget) != change.To {
			violations = append(violations, fmt.Errorf("%s is %d but its last approved change set %d",
				budget.ConfigKey(), state.Config.IntegrationBudget(budget), change.To))
		}
	}
	return violations
}
