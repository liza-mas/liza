package agent

import (
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/prompts"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// Commits that reached the branch outside a reviewed task are in no listed
// range, so the first generation must be asked to read all of base..source.
func TestDeepReviewFirstGenerationCoversGoalBaseToSource(t *testing.T) {
	base, source := strings.Repeat("a", 40), strings.Repeat("b", 40)
	for _, role := range []string{"deep-review-analyst", "deep-review-reviewer"} {
		t.Run(role, func(t *testing.T) {
			state := testhelpers.CreateValidState()
			state.Goal.BaseCommit = &base
			state.Goal.Integration = &models.IntegrationLifecycle{ContributingSet: &models.IntegrationContributingSet{}}
			task := &models.Task{ID: "integration-deep-1", IntegrationAnalysis: &models.IntegrationAnalysisMetadata{
				Phase: models.IntegrationAnalysisPhaseDeep, Generation: 1, SourceCommit: source,
			}}
			data := &prompts.RoleContextData{Role: role, RoleType: "doer", TaskID: task.ID}
			if strings.HasSuffix(role, "reviewer") {
				data.RoleType = "reviewer"
			}
			if err := populateDeepReviewContext(task, state, t.TempDir(), data); err != nil {
				t.Fatal(err)
			}
			prompt, err := prompts.BuildRoleContext(role, []string{"deep-review-context"}, data)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(prompt, "every change in "+base+".."+source) {
				t.Fatalf("generation 1 prompt never asks for %s..%s:\n%s", base, source, prompt)
			}
		})
	}
}
