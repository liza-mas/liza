package agent

import (
	"testing"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/prompts"
)

func TestCodingWakeVerifiesAnAuditedIntegrationSkip(t *testing.T) {
	t.Parallel()
	for _, exhausted := range []bool{false, true} {
		pending := models.IntegrationProgressDecision{
			SkipAssessment: 1,
			GlobalRequest:  &models.IntegrationAnalysisRequest{Key: "global:2"},
		}
		if exhausted {
			pending.Exhausted = true
			pending.Blocked = &models.IntegrationProgressReason{Code: "global_generations_exhausted"}
			pending.GlobalRequest = nil
		}
		wake := projectIntegrationWakeResult(prompts.ProjectEffectiveIntegrationCompletion(pending, nil, nil), 0)
		if wake.Trigger != WakeTriggerCodingComplete {
			t.Fatalf("exhausted=%v candidate must be reconciled, got %s", exhausted, wake.Trigger)
		}
		state := &models.State{}
		state.Goal.Integration = &models.IntegrationLifecycle{
			Closure:       &models.IntegrationClosure{Status: models.IntegrationClosureStatusClean, SkipDecision: 1, SourceCommit: "head"},
			SkipDecisions: []models.IntegrationSkipDecision{{Assessment: 1, SourceCommit: "head"}},
		}
		result := &models.ReconcileIntegrationAnalysesResult{SkippedCommit: "head"}
		if err := verifyEffectiveIntegrationOutcome(state, wake.Integration, result); err != nil {
			t.Fatalf("exhausted=%v verified skip should not require an analysis task: %v", exhausted, err)
		}
		if err := verifyEffectiveIntegrationOutcome(state, wake.Integration, &models.ReconcileIntegrationAnalysesResult{}); err != nil {
			t.Fatalf("concurrent reconciliation of the same skip should be idempotent: %v", err)
		}
		result.SkippedCommit = "another-head"
		if err := verifyEffectiveIntegrationOutcome(state, wake.Integration, result); err == nil {
			t.Fatal("skip result without a matching durable closure passed")
		}
	}
}
