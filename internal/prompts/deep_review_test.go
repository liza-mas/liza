package prompts

import (
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/models"
)

func TestDeepReviewPromptOrdersIndependentAssessmentBeforeReconciliation(t *testing.T) {
	base, err := BuildBasePrompt(BasePromptConfig{
		Role: "deep-review-reviewer", TaskID: "integration-deep-2", ProjectRoot: "/repo",
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(base, "Query your assigned task:") || !strings.Contains(base, "Avoid task records") {
		t.Fatalf("bootstrapping a Deep Review reviewer exposed the submitted output before assessment")
	}
	data := &RoleContextData{
		Role: "deep-review-reviewer", RoleType: "reviewer", TaskID: "integration-deep-2",
		ReviewCommit: "current-report", SpecRef: "specs/goal.md", Worktree: "/repo/.worktrees/integration-deep-2",
		IntegrationGeneration: 2, IntegrationSourceCommit: "this-source", IntegrationPreviousSourceCommit: "previous-source",
		DeepPriorReviews: []models.IntegrationGlobalGeneration{
			{Generation: 1, SourceCommit: "previous-source", ReportCommit: "previous-report"},
		},
	}
	prompt, err := BuildRoleContext(data.Role, []string{"deep-review-context", "verdict-submission"}, data)
	if err != nil {
		t.Fatal(err)
	}
	assessment := strings.Index(prompt, "--source this-source --input")
	reconciliation := strings.Index(prompt, "Then inspect and reconcile the submission at current-report")
	if assessment < 0 || reconciliation <= assessment || !strings.Contains(prompt, "previous-report") ||
		strings.Contains(prompt[:assessment], "current-report") {
		t.Fatalf("prompt did not separate the initial assessment from current report reconciliation:\n%s", prompt)
	}
}
