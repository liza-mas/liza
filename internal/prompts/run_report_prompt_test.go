package prompts

import (
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/roles"
	"github.com/liza-mas/liza/internal/runreport"
)

// The run report reads the canonical list back from saved prompts. A block the
// current templates render must be recognized as listed: neither malformed nor
// unknown, or a run could never show zero malformed prompts.
func TestRunReportRecognizesRenderedValidationBlocks(t *testing.T) {
	resolver := testPipelineResolver(t)
	for name, commands := range map[string][]string{"several": mixedValidationCommands, "one": mixedValidationCommands[:1]} {
		// The guidance then holds a list of its own.
		inputs := []models.RuntimeInput{{ID: "principals", Commands: commands[:1], Consumption: models.RuntimeInputReusable}}
		check := runreport.NewPromptCheck(&models.State{Tasks: []models.Task{{ID: "task-1", Validation: commands}}})
		for _, role := range []string{roles.Coder, roles.CodeReviewer} {
			sections, err := resolver.ContextSections(role)
			if err != nil {
				t.Fatal(err)
			}
			output, err := BuildRoleContext(role, sections, &RoleContextData{
				Role: role, TaskID: "task-1", DoneWhen: "done", Scope: "scope", ValidationCommands: commands,
				AcceptanceSource: &models.AcceptanceSource{Ref: "specs/plan.md#Task"}, RuntimeInputs: inputs,
			})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(output, "- principals: reusable") {
				t.Fatal("the prompt lists no runtime input")
			}
			check.Add(role+"-1", output)
			if got := check.Roles[role]; got.Checked != 1 || got.Malformed != 0 || got.Unrecognized != 0 {
				t.Errorf("%s, %s command(s): %+v, want one listed block", role, name, *got)
			}
		}
	}
}
