// Command render prints, as JSON, the instructions each evaluated role gets
// from the tree it is run in: its own prompt sections, rendered by the
// production templates, and the files it must read. run.py runs it once per
// compared revision, so an arm is exactly what that revision tells its agents.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/liza-mas/liza/internal/agent"
	"github.com/liza-mas/liza/internal/pipeline"
	"github.com/liza-mas/liza/internal/prompts"
	"github.com/liza-mas/liza/internal/prompts/rolebudget"
)

type instructions struct {
	Prompt string   `json:"prompt"`
	Reads  []string `json:"reads"`
}

var (
	authors   = []string{"epic-planner", "us-writer", "architect", "code-planner"}
	reviewers = []string{"epic-plan-reviewer", "us-reviewer", "architecture-reviewer", "code-plan-reviewer"}
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	config, err := pipeline.LoadEmbeddedReference()
	if err != nil {
		return err
	}
	resolver := pipeline.NewResolver(config)
	report, err := rolebudget.Measure(".")
	if err != nil {
		return err
	}
	reads := map[string][]string{}
	for _, variant := range report.Variants {
		reads[variant.Variant] = variant.Reads
	}
	out := map[string]instructions{}
	render := func(role string, sections ...string) error {
		roleType, err := resolver.RoleType(role)
		if err != nil {
			return err
		}
		// References and commits are placeholders: the runner supplies the
		// sources and the document under review as text.
		data := &prompts.RoleContextData{
			Role: role, RoleType: string(roleType), AgentID: role + "-1", TaskID: "task-1",
			Description: "as given below", DoneWhen: "as given below", Scope: "as given below",
			SpecRef: "specs/goal.md", GoalSpecRef: "specs/goal.md",
			Worktree: "/worktree", IntegrationBranch: "integration", IterationNum: 1,
			BaseCommit: strings.Repeat("a", 40), ReviewCommit: strings.Repeat("b", 40),
			TestFilePatterns: agent.SubmissionTestPatternsText(),
		}
		prompt, err := prompts.BuildRoleContext(role, sections, data)
		if err != nil {
			return fmt.Errorf("render %s: %w", role, err)
		}
		if len(reads[role]) == 0 {
			return fmt.Errorf("no mandatory reads measured for %s", role)
		}
		out[role] = instructions{Prompt: prompt, Reads: reads[role]}
		return nil
	}
	for _, role := range authors {
		if err := render(role, "implementation-phase"); err != nil {
			return err
		}
	}
	for _, role := range reviewers {
		if err := render(role, "review-instructions", "rejection-format", "verdict-submission"); err != nil {
			return err
		}
	}
	return json.NewEncoder(os.Stdout).Encode(out)
}
