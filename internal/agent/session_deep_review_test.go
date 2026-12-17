package agent

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/testhelpers"
	"github.com/liza-mas/liza/internal/usage"
)

func TestDeepReviewLaunchAndUsageSettlement(t *testing.T) {
	for _, reportUsage := range []bool{true, false} {
		name := "missing usage after deadline"
		if reportUsage {
			name = "terminal overrun even when telemetry cannot be written"
		}
		t.Run(name, func(t *testing.T) {
			const taskID = "integration-deep-1"
			const role = "deep-review-reviewer"
			agentID := role + "-1"
			root := t.TempDir()
			statePath, _ := testhelpers.SetupLizaDir(t, root)
			if err := os.WriteFile(usage.Dir(root), nil, 0600); err != nil {
				t.Fatal(err)
			}
			state := testhelpers.CreateValidState()
			state.Config.DeepReview = &models.DeepReviewConfig{Enabled: true, TokenLimit: 100}
			source, report := strings.Repeat("a", 40), strings.Repeat("b", 40)
			worktree := ".worktrees/" + taskID
			assessment := models.DeepReviewAssessment{TaskID: taskID, SourceCommit: source, Reviewer: agentID, At: time.Now().UTC(), Evidence: "independent check"}
			state.Goal.Integration = &models.IntegrationLifecycle{DeepAssessments: []models.DeepReviewAssessment{assessment}}
			owner := testhelpers.RegisteredTestAgent(role)
			owner.Status, owner.CurrentTask = models.AgentStatusReviewing, testhelpers.StringPtr(taskID)
			state.Agents[agentID] = owner
			task := testhelpers.BuildTaskByStatus(taskID, models.TaskStatusReviewing, time.Now().UTC())
			task.RolePair, task.Status = "deep-review-pair", "REVIEWING_DEEP_REVIEW"
			task.BaseCommit, task.ReviewCommit, task.Worktree = &source, &report, &worktree
			task.ReviewingBy = &agentID
			task.IntegrationAnalysis = &models.IntegrationAnalysisMetadata{
				Key: "deep:1", Phase: models.IntegrationAnalysisPhaseDeep, Generation: 1, SourceCommit: source,
			}
			state.Tasks = []models.Task{task}
			bb := testhelpers.WriteInitialState(t, statePath, state)
			config := SupervisorConfig{
				Role: role, AgentID: agentID, CLIName: "claude", ProjectRoot: root, StatePath: statePath, ExecutionTimeout: time.Hour,
				Authority: models.AgentAuthority{ID: agentID, Generation: owner.Generation},
			}
			ctx := context.Background()
			launch := &sessionLaunch{}
			if err := launch.gate(config, taskID, immediateLaunchGate)(ctx, func() error { return nil }); err != nil {
				t.Fatal(err)
			}
			session := &agentSession{config: config, taskID: taskID, launch: launch}
			sink := session.eventSink()
			sink.RecordLLMAgentEvent(ctx, LLMAgentEvent{Kind: LLMAgentEventStarted})
			if reportUsage {
				sink.RecordLLMAgentEvent(ctx, LLMAgentEvent{Kind: LLMAgentEventUsage, Payload: map[string]any{
					"usage": LLMAgentUsage{InputTokens: 80, CachedReadTokens: 15, OutputTokens: 10},
				}})
			}
			sink.RecordLLMAgentEvent(ctx, LLMAgentEvent{Kind: LLMAgentEventCompleted})
			next := &sessionLaunch{}
			err := next.gate(config, taskID, immediateLaunchGate)(ctx, func() error {
				t.Error("provider started despite the settled budget")
				return nil
			})
			if !errors.Is(err, ops.ErrDeepReviewBudget) || !errors.Is(next.settle(errors.New("masked backend exit")), ops.ErrDeepReviewBudget) {
				t.Fatalf("provider gate lost the budget refusal: %v", err)
			}
			if !reportUsage {
				if _, _, err := session.classify(sessionRun{execCtx: ctx, err: context.DeadlineExceeded}); err != nil {
					t.Fatal(err)
				}
			}
			got, err := bb.Read()
			if err != nil {
				t.Fatal(err)
			}
			budget := got.Goal.Integration.DeepUsage
			if budget.Pending != nil || budget.UnpricedTurns != 1 {
				t.Fatalf("turn did not settle without a price: %+v", budget)
			}
			if reportUsage && (budget.KnownTokens != 105 || budget.UnknownTurns != 0) {
				t.Fatalf("terminal usage was not charged: %+v", budget)
			}
			if !reportUsage {
				blocked := got.FindTask(taskID)
				if budget.UnknownTurns != 1 || blocked.Status != models.TaskStatusBlocked ||
					blocked.Worktree == nil || *blocked.Worktree != worktree || len(got.Goal.Integration.DeepAssessments) != 1 {
					t.Fatalf("deadline failed to preserve evidence: status=%s, usage=%+v", blocked.Status, budget)
				}
			}
		})
	}
}

func TestDeepReviewRefusesInteractiveExecution(t *testing.T) {
	config := SupervisorConfig{Role: "deep-review-analyst", Interactive: true}
	if _, _, err := executeAgent(context.Background(), config, "", nil, "integration-deep-1", models.Config{}); err == nil ||
		!strings.Contains(err.Error(), "supervised execution deadline") {
		t.Fatalf("interactive Deep Review returned %v", err)
	}
}
