package agent

import (
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/pipeline"
	"github.com/liza-mas/liza/internal/prompts"
)

// A master code planner's outputs are planning tasks, not coding tasks: its
// prompt, composed as the supervisor composes it, carries the mandate to
// define cross-scope interfaces and none of the coding-child instructions.
func TestCodePlanningRootOwnsInterfacesNotCodingContracts(t *testing.T) {
	cfg, err := pipeline.LoadEmbeddedReference()
	if err != nil {
		t.Fatal(err)
	}
	resolver := pipeline.NewResolver(cfg)
	render := func(pair string) string {
		t.Helper()
		sections, err := resolver.ContextSections(models.RoleCodePlanner)
		if err != nil {
			t.Fatal(err)
		}
		data := &prompts.RoleContextData{Role: models.RoleCodePlanner, RoleType: "doer", TaskID: "plan-1",
			DeclareValidationPrerequisites: true, DeclareRuntimeInputs: true}
		sections, err = TaskContextSections(sections, &models.Task{ID: "plan-1", RolePair: pair}, data, resolver)
		if err != nil {
			t.Fatal(err)
		}
		prompt, err := prompts.BuildRoleContext(models.RoleCodePlanner, sections, data)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(strings.Fields(prompt), " ")
	}

	const mandate = "Define the interfaces, boundaries and shared-file ownership between this task's scopes"
	const specialistLimit = "Decide only local implementation and allocation"
	const routing = "mark-blocked and name the decision and its owner"
	codingOnly := []string{"Acceptance Contract", "`deferred`", "acceptance-evidence.md", "code-planning-examples.md"}

	master := render("code-planning-main-pair")
	for _, want := range []string{mandate, "supplied technical spec or other assigned source", routing} {
		if !strings.Contains(master, want) {
			t.Errorf("master prompt missing %q", want)
		}
	}
	for _, absent := range append([]string{specialistLimit}, codingOnly...) {
		if strings.Contains(master, absent) {
			t.Errorf("master prompt carries specialist instruction %q", absent)
		}
	}

	specialized := render("code-planning-pair")
	for _, want := range append([]string{specialistLimit, routing}, codingOnly...) {
		if !strings.Contains(specialized, want) {
			t.Errorf("specialized prompt missing %q", want)
		}
	}
	if strings.Contains(specialized, mandate) {
		t.Error("specialized prompt carries the master mandate")
	}
}
