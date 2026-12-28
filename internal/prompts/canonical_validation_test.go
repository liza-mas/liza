package prompts

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/embedded"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/pipeline"
	"github.com/liza-mas/liza/internal/roles"
)

// mixedValidationCommands crosses the runners a task declares with the text
// that could be mistaken for list structure: quotes, " - " and a shared prefix.
var mixedValidationCommands = []string{
	`go test -race -count=1 ./internal/prompts/...`,
	`uv run pytest tests/test_api.py -k "create and not delete" --timeout=120`,
	`bun test --timeout 30000 src/app.test.ts`,
	`bunx playwright test e2e/login.spec.ts --grep "signs in - twice"`,
	`sh -c 'printf "%s\n" "- a" && go vet ./...'`,
	`go test -race -count=1 ./internal/prompts/... -run 'Test(A|B)$'`,
}

// renderedValidationLists returns the commands of every canonical list in
// output, read as an agent reads them: one "- " line per command, in the
// paragraph after the guidance.
func renderedValidationLists(t *testing.T, output string) [][]string {
	t.Helper()
	sections := strings.Split(output, "\n\nCANONICAL VALIDATION:\n")[1:]
	if headings := strings.Count(output, "CANONICAL VALIDATION:"); headings != len(sections) {
		t.Errorf("%d of %d canonical headings stand alone after a blank line", len(sections), headings)
	}
	var lists [][]string
	for _, section := range sections {
		_, rest, found := strings.Cut(section, "\n\n- ")
		if !found {
			t.Fatalf("canonical section has no command list:\n%s", section)
		}
		var list []string
		for _, line := range strings.Split("- "+rest, "\n") {
			command, isItem := strings.CutPrefix(line, "- ")
			if !isItem {
				break
			}
			list = append(list, command)
		}
		lists = append(lists, list)
	}
	return lists
}

// A joined line is not a runnable command and a second list invites a second
// run, so every task prompt carries each declared command once, on its own
// line, with the guidance that governs running it.
func TestCanonicalValidationRoundTripsOncePerTaskPrompt(t *testing.T) {
	cfg, err := pipeline.LoadFromBytes(embedded.PipelineConfigContent())
	if err != nil {
		t.Fatal(err)
	}
	resolver := pipeline.NewResolver(cfg)
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)

	covered := map[string]bool{}
	for role := range cfg.Pipeline.Roles {
		roleType, err := resolver.RoleType(role)
		if err != nil {
			t.Fatal(err)
		}
		if roleType != roles.RoleTypeDoer && roleType != roles.RoleTypeReviewer {
			continue
		}
		covered[role] = true
		t.Run(role, func(t *testing.T) {
			sections, err := resolver.ContextSections(role)
			if err != nil {
				t.Fatal(err)
			}
			data := &RoleContextData{
				Role: role, RoleType: string(roleType), AgentID: role + "-1", TaskID: "task-1",
				Worktree: "/project/.worktrees/task-1", ProjectRoot: "/project", IterationNum: 1,
				BaseCommit: "base", ReviewCommit: "review", IntegrationBranch: "integration",
				ValidationCommands: slices.Clone(mixedValidationCommands),
				ValidationPlan:     "doer plan",
				AdmissionMatches:   []string{"playwright"},
				RuntimeInputs: []models.RuntimeInput{
					{ID: "principals", Commands: mixedValidationCommands[1:2], Consumption: models.RuntimeInputReusable},
				},
				AcceptanceSource: &models.AcceptanceSource{Ref: "specs/plan.md#Task"},
			}
			if role == roles.CodeReviewer {
				data.AcceptanceReceipt = &models.AcceptanceReceipt{
					Commands: []models.AcceptanceCommandResult{
						{Command: mixedValidationCommands[0], StartedAt: now, FinishedAt: now},
					},
					Deferred: []models.AcceptanceDeferredCommand{
						{Index: 3, Command: mixedValidationCommands[3], Authority: models.AcceptanceDeferralContract},
					},
					TimeoutRetry: &models.AcceptanceTimeoutRetry{TimeoutSeconds: 600, RetryTimeoutSeconds: 1200, ConfiguredTimeoutSeconds: 1200, Ruling: "D1"},
				}
			}

			// The heading follows either done-when or the advisory notes.
			output, err := BuildRoleContext(role, sections, data)
			if err != nil {
				t.Fatal(err)
			}
			withoutNotes := renderedValidationLists(t, output)
			data.ValidationNotes = []models.ValidationNote{{ParentTask: "plan-1", Message: "advisory note"}}
			if output, err = BuildRoleContext(role, sections, data); err != nil {
				t.Fatal(err)
			}

			lists := renderedValidationLists(t, output)
			if role == "deep-review-reviewer" {
				// Its prompt has no task block: the engine creates its tasks
				// without validation commands.
				if len(lists) != 0 {
					t.Errorf("got %d canonical lists, want none", len(lists))
				}
				return
			}
			if len(lists) != 1 || len(withoutNotes) != 1 {
				t.Errorf("got %d canonical lists with notes and %d without, want 1", len(lists), len(withoutNotes))
			}
			for i, list := range slices.Concat(withoutNotes, lists) {
				if !slices.Equal(list, mixedValidationCommands) {
					t.Errorf("list %d does not round-trip:\ngot  %q\nwant %q", i, list, mixedValidationCommands)
				}
			}

			once := []string{
				"ADMISSION LIMITS: run any local command containing `playwright` as",
				"RUNTIME INPUTS: never in this session or its files.",
				"- principals: reusable, used by 1 command(s)",
			}
			switch role {
			case roles.Coder:
				once = append(once, "timeout_seconds; its stderr reports what it waits for.")
			case roles.CodeReviewer:
				// The receipt is evidence of what ran, not a second list.
				once = append(once,
					"- command[0]: "+mixedValidationCommands[0]+"; exit 0;",
					"- command[3]: "+mixedValidationCommands[3]+"; deferred by contract",
					"timed out at command[0] after 600 s and these results come from one full re-run at 1200 s",
					"DOER VALIDATION PLAN: doer plan",
				)
			}
			for _, want := range once {
				if got := strings.Count(output, want); got != 1 {
					t.Errorf("%q rendered %d times, want 1", want, got)
				}
			}
		})
	}
	for _, role := range []string{roles.Coder, roles.CodeReviewer} {
		if !covered[role] {
			t.Errorf("embedded pipeline has no %s to check", role)
		}
	}
}

func TestCanonicalValidationOmittedWithoutCommands(t *testing.T) {
	resolver := testPipelineResolver(t)
	for _, role := range []string{roles.Coder, roles.CodeReviewer} {
		sections, err := resolver.ContextSections(role)
		if err != nil {
			t.Fatal(err)
		}
		output, err := BuildRoleContext(role, sections, &RoleContextData{Role: role, TaskID: "task-1", AdmissionMatches: []string{"playwright"}})
		if err != nil {
			t.Fatal(err)
		}
		for _, absent := range []string{"CANONICAL VALIDATION:", "ADMISSION LIMITS:"} {
			if strings.Contains(output, absent) {
				t.Errorf("%s renders %q for a task without commands", role, absent)
			}
		}
	}
}
