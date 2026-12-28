package agent

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/pipeline"
	"github.com/liza-mas/liza/internal/prompts"
)

// Every role the shipped pipeline lets write in a task worktree must read that
// the current iteration needs its checkpoint before the first edit, on a fresh
// claim, after a rejection, on a merge conflict and when resuming a handoff.
func TestWriterPromptsRequireCheckpointBeforeFirstEdit(t *testing.T) {
	config, err := pipeline.LoadEmbeddedReference()
	if err != nil {
		t.Fatal(err)
	}
	resolver := pipeline.NewResolver(config)
	afterTheFact := regexp.MustCompile(`(?i)checkpoint[^.\n]*(required )?before (submission|submitting)`)

	var writers []string
	for name, role := range config.Pipeline.Roles {
		if role.Type == "doer" {
			writers = append(writers, name)
		}
	}
	slices.Sort(writers)
	want := []string{"architect", "code-planner", "coder", "deep-review-analyst", "epic-planner", "integration-analyst", "us-writer"}
	if !slices.Equal(writers, want) {
		t.Fatalf("writer roles = %v, want %v: check the new role's checkpoint instruction here", writers, want)
	}

	for _, role := range writers {
		t.Run(role, func(t *testing.T) {
			sections, err := resolver.ContextSections(role)
			if err != nil {
				t.Fatal(err)
			}
			render := func(situation func(*prompts.RoleContextData)) string {
				t.Helper()
				data := &prompts.RoleContextData{
					Role: role, RoleType: "doer", AgentID: role + "-1", TaskID: "task-1", CLIName: "claude",
					Worktree: "/repo/.worktrees/task-1", ProjectRoot: "/repo", IntegrationBranch: "integration", IterationNum: 1,
				}
				situation(data)
				prompt, err := prompts.BuildRoleContext(role, sections, data)
				if err != nil {
					t.Fatal(err)
				}
				for _, required := range []string{
					brand.RuntimeValues().BinaryName + " write-checkpoint task-1 --agent-id " + role + "-1",
					"REQUIRED before its first edit, uncommitted drafts included",
					"An earlier iteration's or claim's checkpoint does not count",
					"Reading, checks, git-ignored output and scratch files outside the worktree need none",
				} {
					if n := strings.Count(prompt, required); n != 1 {
						t.Errorf("%q appears %d times, want once", required, n)
					}
				}
				if stale := afterTheFact.FindString(prompt); stale != "" {
					t.Errorf("prompt still presents the checkpoint as a submission step: %q", stale)
				}
				return prompt
			}
			render(func(*prompts.RoleContextData) {}) // a fresh claim
			prompt := render(func(data *prompts.RoleContextData) {
				data.IterationNum, data.PriorRejection, data.IntegrationFix = 2, "a finding", true
				data.HandoffNote = &models.HandoffEvent{Agent: role + "-0", NextStep: "continue"}
			})
			for section, instruction := range map[string]string{
				"prior-rejection": "Write a new checkpoint before the first edit",
				"handoff-resume":  "Write your own checkpoint before the first edit",
			} {
				if slices.Contains(sections, section) && !strings.Contains(prompt, instruction) {
					t.Errorf("section %s lacks %q", section, instruction)
				}
			}
			if slices.Contains(sections, "integration-fix") {
				checkpoint, rebase := strings.Index(prompt, "write-checkpoint before the rebase"), strings.Index(prompt, "rebase FETCH_HEAD")
				if checkpoint < 0 || rebase < checkpoint {
					t.Error("the conflict workflow rebases before the checkpoint")
				}
			}
		})
	}
}

func TestSetAsideDraftsReachThePromptOnlyWhenPresent(t *testing.T) {
	root := t.TempDir()
	if got := setAsideDraftsDir(root, "task-1"); got != "" {
		t.Fatalf("no drafts, got %q", got)
	}
	dir := filepath.Join(paths.New(root).SetAsideDir(), "task-1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, drafts := range []string{"", setAsideDraftsDir(root, "task-1")} {
		prompt, err := prompts.BuildRoleContext("coder", []string{"worktree-rules"}, &prompts.RoleContextData{
			Role: "coder", RoleType: "doer", TaskID: "task-1", SetAsideDrafts: drafts,
		})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(prompt, "were moved to "+dir) != (drafts != "") {
			t.Fatalf("drafts %q: wrong set-aside line in:\n%s", drafts, prompt)
		}
	}
}
