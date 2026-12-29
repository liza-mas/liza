package prompts

import (
	"slices"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/pipeline"
)

// A provider session starts in the project root, not in its task worktree, so
// every task role must be told so and be given a way to run a command that has
// no directory flag there (issue 268).
func TestTaskRolesLearnWhereTheirShellStarts(t *testing.T) {
	const (
		projectRoot = "/tmp/a project"
		worktree    = projectRoot + "/.worktrees/task-1"
	)
	config, err := pipeline.LoadEmbeddedReference()
	if err != nil {
		t.Fatal(err)
	}
	resolver := pipeline.NewResolver(config)
	taskRoles := append(resolver.DoerRoleNames(), resolver.ReviewerRoleNames()...)
	if len(taskRoles) == 0 {
		t.Fatal("the default pipeline has no doer or reviewer role")
	}

	for _, role := range taskRoles {
		t.Run(role, func(t *testing.T) {
			roleType, err := resolver.RoleType(role)
			if err != nil {
				t.Fatal(err)
			}
			sections, err := resolver.ContextSections(role)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(sections, "worktree-rules") {
				t.Fatalf("sections %v do not deliver the worktree rules", sections)
			}
			rules, err := BuildRoleContext(role, []string{"worktree-rules"}, &RoleContextData{
				Role: role, RoleType: string(roleType), TaskID: "task-1",
				ProjectRoot: projectRoot, Worktree: worktree, BaseCommit: "abc1234",
			})
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{
				"Your shell starts in " + projectRoot + ", the main checkout, NOT in this worktree.",
				"naming a script by its absolute path does not change its working directory",
				"execution tool's working-directory option",
				// Quoted, because the path holds a space; alone, because the base
				// prompt bans `cd <path> && ...`.
				"run `cd '" + worktree + "'` alone in one call and `pwd` in the next",
				"only once `pwd` shows the worktree",
				"If none of these works, do not run it.",
				"A declared check is refused in any other checkout.",
				"Rerun it if an edit or a rebase changes the files.",
			} {
				if !strings.Contains(strings.Join(strings.Fields(rules), " "), want) {
					t.Errorf("worktree rules lack %q:\n%s", want, rules)
				}
			}
		})
	}
}
