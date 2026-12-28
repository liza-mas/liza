package ops

import (
	"fmt"
	"slices"
	"time"

	"github.com/liza-mas/liza/internal/models"
)

const deepReviewRolePair = "deep-review-pair"

func deepReviewKey(generation int) string {
	return fmt.Sprintf("deep:%d", generation)
}

func latestDeepReview(lifecycle *models.IntegrationLifecycle) *models.IntegrationGlobalGeneration {
	if lifecycle == nil || len(lifecycle.DeepReviews) == 0 {
		return nil
	}
	return &lifecycle.DeepReviews[len(lifecycle.DeepReviews)-1]
}

func currentDeepRecheck(lifecycle *models.IntegrationLifecycle) int {
	latest := latestDeepReview(lifecycle)
	if latest == nil || latest.Verdict != models.IntegrationAnalysisVerdictFindings {
		return 0
	}
	return latest.Generation
}

func (e *integrationProgressEvaluator) deepReviewEnabled() bool {
	return e.state.Config.DeepReview.IsEnabled() && slices.ContainsFunc(e.state.Tasks, func(task models.Task) bool {
		return task.RolePair == codingRolePair
	})
}

func (e *integrationProgressEvaluator) deepRepairsPending(lifecycle *models.IntegrationLifecycle) (*models.IntegrationProgressReason, error) {
	if currentDeepRecheck(lifecycle) == 0 {
		return nil, nil
	}
	latest := latestDeepReview(lifecycle)
	if task := e.tasks[latest.AnalysisTaskID]; task != nil {
		if err := deepRepairAdmission(e.state, task); err != nil && err != ErrDeepReviewTurnPending {
			return &models.IntegrationProgressReason{Code: "deep_review_repairs_held", TaskIDs: []string{task.ID}, Guidance: err.Error()}, nil
		}
	}
	resolution, err := e.resolveAnalysisRepairs(latest.AnalysisTaskID)
	if err != nil {
		return nil, err
	}
	if !resolution.settled {
		return progressReasonWithTasks(integrationProgressWaitingRepairs, resolution.taskIDs...), nil
	}
	return nil, nil
}

func (e *integrationProgressEvaluator) evaluateDeepReview(decision models.IntegrationProgressDecision, lifecycle *models.IntegrationLifecycle, available bool, head string) models.IntegrationProgressDecision {
	decision.IntegrationComplete = false
	if !available {
		decision.Blocked = &models.IntegrationProgressReason{Code: "deep_review_pipeline_upgrade_required", Guidance: "Enable the Deep Review pair and repair transition in the frozen pipeline, or explicitly disable Deep Review."}
		return decision
	}
	policy := e.state.Config.DeepReview.WithDefaults()
	if reason := deepReviewBudgetReason(policy, lifecycle.DeepUsage); reason != "" {
		decision.Blocked = &models.IntegrationProgressReason{Code: "deep_review_token_budget", Guidance: reason}
		return decision
	}
	if lifecycle.DeepUsage != nil && lifecycle.DeepUsage.Pending != nil {
		pending := lifecycle.DeepUsage.Pending
		if !deepReviewTurnInterrupted(e.state, pending, time.Now()) {
			decision.Waiting = &models.IntegrationProgressReason{Code: "deep_review_turn_pending", TaskIDs: []string{pending.TaskID}}
			return decision
		}
		if policy.TokenLimit > 0 {
			decision.Blocked = &models.IntegrationProgressReason{Code: "deep_review_usage_unknown", TaskIDs: []string{pending.TaskID}, Guidance: "An interrupted Deep Review turn has unknown usage. Disable the token limit to resume if usage cannot be recovered."}
			return decision
		}
	}
	latest := latestDeepReview(lifecycle)
	if latest != nil && latest.SourceCommit == head && latest.Verdict == models.IntegrationAnalysisVerdictClean {
		task := e.tasks[latest.AnalysisTaskID]
		if !isDeepReviewTask(task) || task.ReviewCommit == nil || *task.ReviewCommit != latest.ReportCommit ||
			task.IntegrationAnalysis.SourceCommit != head || task.ApprovedBy == nil || len(task.Output) != 0 ||
			validateDeepReviewVerdict(e.state, task, *task.ApprovedBy, true) != nil {
			decision.Blocked = &models.IntegrationProgressReason{Code: "deep_review_evidence_incomplete", TaskIDs: []string{latest.AnalysisTaskID}}
			return decision
		}
		decision.IntegrationComplete = true
		decision.DeepReviewReport = latest.ReportCommit
		return decision
	}
	generation := len(lifecycle.DeepReviews) + 1
	if generation > policy.GenerationLimit {
		decision.Exhausted = true
		decision.Blocked = &models.IntegrationProgressReason{Code: "deep_review_generations_exhausted", Guidance: fmt.Sprintf("Deep Review generation limit %d reached; %s", policy.GenerationLimit, integrationBudgetGuidance())}
		if latest != nil {
			decision.Blocked.TaskIDs = []string{latest.AnalysisTaskID}
		}
		return decision
	}
	key := deepReviewKey(generation)
	if task := e.analysisKeys[key]; task != nil {
		if task.Status == models.TaskStatusBlocked || task.Status == models.TaskStatusAbandoned {
			decision.Blocked = &models.IntegrationProgressReason{Code: "deep_review_blocked", TaskIDs: []string{task.ID}}
		} else {
			decision.Waiting = &models.IntegrationProgressReason{Code: "deep_review_pending", TaskIDs: []string{task.ID}}
		}
		return decision
	}
	decision.DeepReviewRequest = &models.IntegrationAnalysisRequest{
		Key: key, Phase: models.IntegrationAnalysisPhaseDeep, Generation: generation, SourceCommit: head,
	}
	return decision
}

func deepReviewBudgetReason(policy models.DeepReviewConfig, usage *models.DeepReviewUsage) string {
	if policy.TokenLimit <= 0 || usage == nil {
		return ""
	}
	if usage.UnknownTurns > 0 {
		return "Deep Review token usage is unknown. Disable the token limit to resume if the usage cannot be recovered."
	}
	if usage.KnownTokens >= policy.TokenLimit {
		return fmt.Sprintf("Deep Review used %d of %d tokens. Increase or disable the limit to resume.", usage.KnownTokens, policy.TokenLimit)
	}
	return ""
}
