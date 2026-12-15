package prompts

import (
	"slices"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
)

func TestDefaultArchitectureSkillRouting(t *testing.T) {
	core := readContractFixture(t, "../../contracts/CORE.md")
	if !strings.Contains(core, "For architecture tasks (Multi-Agent or Pairing) or inline structural decisions (Pairing only), use `~/§BRAND_GLOBAL_DIRNAME§/skills/architecture-planning/SKILL.md`") {
		t.Error("CORE must limit architecture planning to architecture tasks and inline design in Pairing")
	}

	resolver := testPipelineResolver(t)
	for role, required := range map[string]string{
		"architect":            "architecture-planning",
		"code-plan-reviewer":   "spec-review",
		"code-reviewer":        "code-review",
		"integration-reviewer": "systemic-thinking",
	} {
		skills, err := resolver.Skills(role)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(skills, required) {
			t.Errorf("%s must load %s", role, required)
		}
		if slices.Contains(skills, "software-architecture-review") {
			t.Errorf("%s must not load a repository-wide assessment for a scoped task", role)
		}
	}
}

func TestScopedArchitectureReview(t *testing.T) {
	skill := readContractFixture(t, "../../skills/software-architecture-review/SKILL.md")
	scope, _, found := strings.Cut(skill, "**REVIEW_FILE**")
	if !found || !strings.Contains(scope, "skip this workflow even if the pipeline lists it") ||
		!strings.Contains(scope, "without writing a report or saving findings") {
		t.Error("scoped tasks must exit before review and persistence, including on frozen pipelines")
	}
}

func TestCodePlannerInheritsStructure(t *testing.T) {
	resolver := testPipelineResolver(t)
	skills, err := resolver.Skills("code-planner")
	if err != nil {
		t.Fatal(err)
	}
	for _, skill := range []string{"architecture-planning", "software-architecture-review"} {
		if slices.Contains(skills, skill) {
			t.Errorf("code-planner must not load %s by default", skill)
		}
	}
	sections, err := resolver.ContextSections("code-planner")
	if err != nil {
		t.Fatal(err)
	}
	for archRef, source := range map[string]string{
		"specs/arch-plan/feature.md": "approved architecture",
		"":                           "supplied technical spec",
	} {
		data := RoleContextData{Role: "code-planner", RoleType: "doer", ArchRef: archRef, Skills: skills}
		prompt, err := BuildRoleContext(data.Role, sections, &data)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{source, "mark-blocked and name the decision and its owner", "skills/shared/references/reference-first-authoring.md"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("ArchRef %q: missing %q in code plan instructions", archRef, want)
			}
		}
	}
}

func TestRoleContextData_CoderPopulation(t *testing.T) {
	handoff := &models.HandoffEvent{
		Agent:     "coder-0",
		Trigger:   models.HandoffTriggerContextExhaustion,
		Succeeded: []string{"Completed phase 1"},
		NextStep:  "Continue with phase 2",
	}

	data := RoleContextData{
		// Identity
		Role:     "coder",
		AgentID:  "coder-1",
		RoleType: "doer",

		// Task
		TaskID:         "task-42",
		Description:    "Implement feature X",
		DoneWhen:       "Tests pass and feature works",
		Scope:          "internal/prompts/role_context.go",
		SpecRef:        "specs/build/3.md",
		Worktree:       "/project/.worktrees/task-42",
		IterationNum:   2,
		AttemptNum:     1,
		PriorRejection: "Missing error handling",

		// Plan scoping
		GoalSpecRef:    "specs/vision.md",
		TotalPlanTasks: 5,
		TaskOrdinal:    2,

		// Task artifact / integration context
		IntegrationBranch: "integration",

		// Coder-specific
		HandoffNote: handoff,

		// Config/state
		ProjectRoot: "/project",
		StatePath:   "/project/" + paths.ProjectDirName() + "/state.yaml",
		SpecsDir:    "/project/specs",
		GoalDesc:    "Build a web API",

		// Declarative
		MandatoryDocs: []string{"docs/arch.md"},
		Skills:        []string{"debugging", "testing", "clean-code"},
	}

	// Verify identity
	if data.Role != "coder" {
		t.Errorf("Role = %q, want %q", data.Role, "coder")
	}
	if data.AgentID != "coder-1" {
		t.Errorf("AgentID = %q, want %q", data.AgentID, "coder-1")
	}
	if data.RoleType != "doer" {
		t.Errorf("RoleType = %q, want %q", data.RoleType, "doer")
	}

	// Verify task fields
	if data.TaskID != "task-42" {
		t.Errorf("TaskID = %q, want %q", data.TaskID, "task-42")
	}
	if data.IterationNum != 2 {
		t.Errorf("IterationNum = %d, want %d", data.IterationNum, 2)
	}
	if data.AttemptNum != 1 {
		t.Errorf("AttemptNum = %d, want %d", data.AttemptNum, 1)
	}
	if data.PriorRejection != "Missing error handling" {
		t.Errorf("PriorRejection = %q, want %q", data.PriorRejection, "Missing error handling")
	}
	if data.Worktree != "/project/.worktrees/task-42" {
		t.Errorf("Worktree = %q, want %q", data.Worktree, "/project/.worktrees/task-42")
	}

	// Verify coder-specific
	if data.IntegrationBranch != "integration" {
		t.Errorf("IntegrationBranch = %q, want %q", data.IntegrationBranch, "integration")
	}
	if data.HandoffNote == nil {
		t.Fatal("HandoffNote is nil, want non-nil")
	}
	if len(data.HandoffNote.Succeeded) != 1 || data.HandoffNote.Succeeded[0] != "Completed phase 1" {
		t.Errorf("HandoffNote.Succeeded = %v, want [Completed phase 1]", data.HandoffNote.Succeeded)
	}
	if data.HandoffNote.NextStep != "Continue with phase 2" {
		t.Errorf("HandoffNote.NextStep = %q, want %q", data.HandoffNote.NextStep, "Continue with phase 2")
	}

	// Verify plan scoping
	if data.GoalSpecRef != "specs/vision.md" {
		t.Errorf("GoalSpecRef = %q, want %q", data.GoalSpecRef, "specs/vision.md")
	}
	if data.TotalPlanTasks != 5 {
		t.Errorf("TotalPlanTasks = %d, want %d", data.TotalPlanTasks, 5)
	}
	if data.TaskOrdinal != 2 {
		t.Errorf("TaskOrdinal = %d, want %d", data.TaskOrdinal, 2)
	}

	// Verify declarative
	if len(data.Skills) != 3 {
		t.Errorf("Skills length = %d, want 3", len(data.Skills))
	}
	if len(data.MandatoryDocs) != 1 {
		t.Errorf("MandatoryDocs length = %d, want 1", len(data.MandatoryDocs))
	}

	// Verify orchestrator fields are zero-valued for coder
	if data.DashboardOutput != "" {
		t.Errorf("DashboardOutput should be empty for coder, got %q", data.DashboardOutput)
	}
	if data.WakeInstruction != "" {
		t.Errorf("WakeInstruction should be empty for coder, got %q", data.WakeInstruction)
	}

	// Verify review fields are zero-valued for coder
	if data.ReviewCycles != 0 {
		t.Errorf("ReviewCycles should be 0 for coder, got %d", data.ReviewCycles)
	}
	if data.ScopeExtensions != nil {
		t.Errorf("ScopeExtensions should be nil for coder, got %v", data.ScopeExtensions)
	}
}

func TestRoleContextData_CodeReviewerPopulation(t *testing.T) {
	skills, err := testPipelineResolver(t).Skills("code-reviewer")
	if err != nil {
		t.Fatal(err)
	}
	data := RoleContextData{
		// Identity
		Role:     "code-reviewer",
		AgentID:  "code-reviewer-1",
		RoleType: "reviewer",

		// Task
		TaskID:         "task-42",
		Description:    "Implement feature X",
		DoneWhen:       "Tests pass and feature works",
		Scope:          "internal/prompts/role_context.go",
		SpecRef:        "specs/build/3.md",
		Worktree:       "/project/.worktrees/task-42",
		IterationNum:   1,
		AttemptNum:     1,
		PriorRejection: "",

		// Review
		ReviewCycles: 2,
		ScopeExtensions: []map[string]string{
			{"file": "go.mod", "justification": "New dependency required"},
		},

		// Plan scoping
		GoalSpecRef:    "specs/vision.md",
		TotalPlanTasks: 5,
		TaskOrdinal:    2,

		// Task artifact / integration context
		IntegrationBranch: "integration",

		// Config/state
		ProjectRoot: "/project",
		StatePath:   "/project/" + paths.ProjectDirName() + "/state.yaml",
		SpecsDir:    "/project/specs",
		GoalDesc:    "Build a web API",

		// Declarative
		MandatoryDocs: []string{},
		Skills:        skills,
	}

	// Verify identity
	if data.Role != "code-reviewer" {
		t.Errorf("Role = %q, want %q", data.Role, "code-reviewer")
	}
	if data.RoleType != "reviewer" {
		t.Errorf("RoleType = %q, want %q", data.RoleType, "reviewer")
	}

	// Verify review-specific fields
	if data.ReviewCycles != 2 {
		t.Errorf("ReviewCycles = %d, want %d", data.ReviewCycles, 2)
	}
	if len(data.ScopeExtensions) != 1 {
		t.Fatalf("ScopeExtensions length = %d, want 1", len(data.ScopeExtensions))
	}
	if data.ScopeExtensions[0]["file"] != "go.mod" {
		t.Errorf("ScopeExtensions[0][file] = %q, want %q", data.ScopeExtensions[0]["file"], "go.mod")
	}

	// Verify task artifact / integration context
	if data.IntegrationBranch != "integration" {
		t.Errorf("IntegrationBranch = %q, want %q", data.IntegrationBranch, "integration")
	}

	// Verify coder-specific fields are zero-valued for reviewer
	if data.IntegrationFix {
		t.Error("IntegrationFix should be false for reviewer")
	}
	if data.HandoffNote != nil {
		t.Errorf("HandoffNote should be nil for reviewer, got %v", data.HandoffNote)
	}

	// Verify orchestrator fields are zero-valued for reviewer
	if data.DashboardOutput != "" {
		t.Errorf("DashboardOutput should be empty for reviewer, got %q", data.DashboardOutput)
	}

	// Verify declarative
	if want := []string{"code-review", "systemic-thinking"}; !slices.Equal(data.Skills, want) {
		t.Errorf("Reviewer skills = %v, want %v", data.Skills, want)
	}
	if data.MandatoryDocs == nil {
		t.Error("MandatoryDocs should be non-nil (empty slice), got nil")
	}
}

func TestRoleContextData_OrchestratorPopulation(t *testing.T) {
	data := RoleContextData{
		// Identity
		Role:     "orchestrator",
		AgentID:  "orchestrator-1",
		RoleType: "orchestrator",

		// Orchestrator-specific
		DashboardOutput:   "Sprint 3: 5/10 tasks complete",
		WakeInstruction:   "Plan next sprint",
		AgentStates:       "coder-1: active, reviewer-1: idle",
		SprintMetrics:     "velocity: 3.2 tasks/day",
		ActivePolicies:    "max-parallel: 3",
		BlockedTasks:      "task-99: missing spec",
		CheckpointSummary: "Last checkpoint: 2h ago",
		PipelineConfig:    "pipeline v2 loaded",
		ScipIndexes: []ScipIndexRef{
			{Language: "go", Path: "/project/" + paths.ProjectDirName() + "/scip/go.scip"},
		},

		// Config/state
		ProjectRoot: "/project",
		StatePath:   "/project/" + paths.ProjectDirName() + "/state.yaml",
		SpecsDir:    "/project/specs",
		GoalDesc:    "Build a web API",

		// Declarative
		MandatoryDocs: []string{},
		Skills:        []string{"systemic-thinking"},
	}

	// Verify identity
	if data.Role != "orchestrator" {
		t.Errorf("Role = %q, want %q", data.Role, "orchestrator")
	}
	if data.RoleType != "orchestrator" {
		t.Errorf("RoleType = %q, want %q", data.RoleType, "orchestrator")
	}

	// Verify orchestrator-specific fields
	if data.DashboardOutput != "Sprint 3: 5/10 tasks complete" {
		t.Errorf("DashboardOutput = %q, want %q", data.DashboardOutput, "Sprint 3: 5/10 tasks complete")
	}
	if data.WakeInstruction != "Plan next sprint" {
		t.Errorf("WakeInstruction = %q, want %q", data.WakeInstruction, "Plan next sprint")
	}
	if data.AgentStates != "coder-1: active, reviewer-1: idle" {
		t.Errorf("AgentStates = %q, want %q", data.AgentStates, "coder-1: active, reviewer-1: idle")
	}
	if data.SprintMetrics != "velocity: 3.2 tasks/day" {
		t.Errorf("SprintMetrics = %q, want %q", data.SprintMetrics, "velocity: 3.2 tasks/day")
	}
	if data.ActivePolicies != "max-parallel: 3" {
		t.Errorf("ActivePolicies = %q, want %q", data.ActivePolicies, "max-parallel: 3")
	}
	if data.BlockedTasks != "task-99: missing spec" {
		t.Errorf("BlockedTasks = %q, want %q", data.BlockedTasks, "task-99: missing spec")
	}
	if data.CheckpointSummary != "Last checkpoint: 2h ago" {
		t.Errorf("CheckpointSummary = %q, want %q", data.CheckpointSummary, "Last checkpoint: 2h ago")
	}
	if data.PipelineConfig != "pipeline v2 loaded" {
		t.Errorf("PipelineConfig = %q, want %q", data.PipelineConfig, "pipeline v2 loaded")
	}
	if len(data.ScipIndexes) != 1 {
		t.Fatalf("ScipIndexes length = %d, want 1", len(data.ScipIndexes))
	}
	if data.ScipIndexes[0].Language != "go" {
		t.Errorf("ScipIndexes[0].Language = %q, want go", data.ScipIndexes[0].Language)
	}
	if data.ScipIndexes[0].Path != "/project/"+paths.ProjectDirName()+"/scip/go.scip" {
		t.Errorf("ScipIndexes[0].Path = %q, want project-root SCIP path", data.ScipIndexes[0].Path)
	}

	// Verify task fields are zero-valued for orchestrator
	if data.TaskID != "" {
		t.Errorf("TaskID should be empty for orchestrator, got %q", data.TaskID)
	}
	if data.Worktree != "" {
		t.Errorf("Worktree should be empty for orchestrator, got %q", data.Worktree)
	}
	if data.IterationNum != 0 {
		t.Errorf("IterationNum should be 0 for orchestrator, got %d", data.IterationNum)
	}

	// Verify coder-specific fields are zero-valued
	if data.IntegrationBranch != "" {
		t.Errorf("IntegrationBranch should be empty for orchestrator, got %q", data.IntegrationBranch)
	}
	if data.HandoffNote != nil {
		t.Errorf("HandoffNote should be nil for orchestrator, got %v", data.HandoffNote)
	}

	// Verify review fields are zero-valued
	if data.ReviewCycles != 0 {
		t.Errorf("ReviewCycles should be 0 for orchestrator, got %d", data.ReviewCycles)
	}

	// Verify declarative
	if len(data.Skills) != 1 {
		t.Errorf("Skills length = %d, want 1", len(data.Skills))
	}
}

func TestRoleContextData_Architect(t *testing.T) {
	data := RoleContextData{
		// Identity
		Role:     "architect",
		AgentID:  "architect-1",
		RoleType: "doer",

		// Task
		TaskID:      "arch-task-1",
		Description: "Design component boundaries for feature X",
		DoneWhen:    "Architecture document produced",
		Scope:       "specs/arch-plan/",
		SpecRef:     "specs/goals/feature-x.md",
		Worktree:    "/project/.worktrees/arch-task-1",

		// Architecture-specific
		ArchRef: "specs/arch-plan/feature-x.md",
		ParentTaskContexts: []ParentTaskContext{
			{
				ID:          "us-1",
				Description: "User can sign up",
				DoneWhen:    "Signup flow works end-to-end",
				SpecRef:     "specs/goals/feature-x.md",
				PlanRef:     "specs/plans/signup.md",
			},
			{
				ID:          "us-2",
				Description: "User can reset password",
				DoneWhen:    "Password reset sends email",
				SpecRef:     "specs/goals/feature-x.md",
				PlanRef:     "",
			},
		},

		// Config/state
		ProjectRoot: "/project",
		StatePath:   "/project/" + paths.ProjectDirName() + "/state.yaml",
		SpecsDir:    "/project/specs",
		GoalDesc:    "Build user management",
	}

	// Verify ArchRef is populated
	if data.ArchRef != "specs/arch-plan/feature-x.md" {
		t.Errorf("ArchRef = %q, want %q", data.ArchRef, "specs/arch-plan/feature-x.md")
	}

	// Verify ParentTaskContexts populated with 2 entries
	if len(data.ParentTaskContexts) != 2 {
		t.Fatalf("ParentTaskContexts length = %d, want 2", len(data.ParentTaskContexts))
	}
	if data.ParentTaskContexts[0].ID != "us-1" {
		t.Errorf("ParentTaskContexts[0].ID = %q, want %q", data.ParentTaskContexts[0].ID, "us-1")
	}
	if data.ParentTaskContexts[0].Description != "User can sign up" {
		t.Errorf("ParentTaskContexts[0].Description = %q, want %q", data.ParentTaskContexts[0].Description, "User can sign up")
	}
	if data.ParentTaskContexts[0].DoneWhen != "Signup flow works end-to-end" {
		t.Errorf("ParentTaskContexts[0].DoneWhen = %q, want %q", data.ParentTaskContexts[0].DoneWhen, "Signup flow works end-to-end")
	}
	if data.ParentTaskContexts[0].SpecRef != "specs/goals/feature-x.md" {
		t.Errorf("ParentTaskContexts[0].SpecRef = %q, want %q", data.ParentTaskContexts[0].SpecRef, "specs/goals/feature-x.md")
	}
	if data.ParentTaskContexts[0].PlanRef != "specs/plans/signup.md" {
		t.Errorf("ParentTaskContexts[0].PlanRef = %q, want %q", data.ParentTaskContexts[0].PlanRef, "specs/plans/signup.md")
	}
	if data.ParentTaskContexts[1].ID != "us-2" {
		t.Errorf("ParentTaskContexts[1].ID = %q, want %q", data.ParentTaskContexts[1].ID, "us-2")
	}
	if data.ParentTaskContexts[1].PlanRef != "" {
		t.Errorf("ParentTaskContexts[1].PlanRef = %q, want empty", data.ParentTaskContexts[1].PlanRef)
	}

	// Verify orchestrator and review fields are zero-valued for architect
	if data.DashboardOutput != "" {
		t.Errorf("DashboardOutput should be empty for architect, got %q", data.DashboardOutput)
	}
	if data.ReviewCycles != 0 {
		t.Errorf("ReviewCycles should be 0 for architect, got %d", data.ReviewCycles)
	}
}

func TestRoleContextData_PlanRefAndValidationPlan(t *testing.T) {
	// Coder gets PlanRef but not ValidationPlan
	coderData := RoleContextData{
		Role:               "coder",
		RoleType:           "doer",
		PlanRef:            "specs/plans/20260317-plan.md",
		ValidationCommands: []string{"make test"},
	}
	if coderData.PlanRef != "specs/plans/20260317-plan.md" {
		t.Errorf("Coder PlanRef = %q, want %q", coderData.PlanRef, "specs/plans/20260317-plan.md")
	}
	if coderData.ValidationPlan != "" {
		t.Errorf("Coder ValidationPlan should be empty, got %q", coderData.ValidationPlan)
	}
	if len(coderData.ValidationCommands) != 1 || coderData.ValidationCommands[0] != "make test" {
		t.Errorf("Coder ValidationCommands = %v, want [make test]", coderData.ValidationCommands)
	}

	// Reviewer gets both PlanRef and ValidationPlan
	reviewerData := RoleContextData{
		Role:               "code-reviewer",
		RoleType:           "reviewer",
		PlanRef:            "specs/plans/20260317-plan.md",
		ValidationCommands: []string{"make test"},
		ValidationPlan:     "run go test ./... and verify all pass",
	}
	if reviewerData.PlanRef != "specs/plans/20260317-plan.md" {
		t.Errorf("Reviewer PlanRef = %q, want %q", reviewerData.PlanRef, "specs/plans/20260317-plan.md")
	}
	if reviewerData.ValidationPlan != "run go test ./... and verify all pass" {
		t.Errorf("Reviewer ValidationPlan = %q, want %q", reviewerData.ValidationPlan, "run go test ./... and verify all pass")
	}
	if len(reviewerData.ValidationCommands) != 1 || reviewerData.ValidationCommands[0] != "make test" {
		t.Errorf("Reviewer ValidationCommands = %v, want [make test]", reviewerData.ValidationCommands)
	}
}
