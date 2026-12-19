package agent

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// setupBrokenWorktreeProject is the acceptance project reduced to a legacy
// coding task (no plan_ref) that owns a real worktree and task branch, so its
// claim reaches the worktree phase. prepare then breaks what it needs.
func setupBrokenWorktreeProject(t *testing.T, prepare func(p acceptanceRefusalProject, task *models.Task)) acceptanceRefusalProject {
	t.Helper()
	project := setupAcceptanceRefusalProject(t, func(task *models.Task) { task.PlanRef = "" })
	worktree := filepath.Join(".worktrees", project.taskID)
	testhelpers.MustGit(t, project.root, "worktree", "add", "-b", "task/"+project.taskID, worktree, "integration")
	base := testhelpers.MustGit(t, project.root, "rev-parse", "integration")
	project.modify(t, func(_ *models.State, task *models.Task) {
		task.Worktree = &worktree
		task.BaseCommit = &base
		prepare(project, task)
	})
	return project
}

func (p acceptanceRefusalProject) modify(t *testing.T, mutate func(state *models.State, task *models.Task)) {
	t.Helper()
	if err := p.bb.Modify(func(state *models.State) error {
		mutate(state, state.FindTask(p.taskID))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// breakGitfile leaves the worktree directory in place with a .git file that
// resolves to nothing, as a lost .git/worktrees entry does.
func (p acceptanceRefusalProject) breakGitfile(t *testing.T) {
	t.Helper()
	gitfile := filepath.Join(p.root, ".worktrees", p.taskID, ".git")
	if err := os.WriteFile(gitfile, []byte("gitdir: "+filepath.Join(p.root, "gone")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Issue 233: a refused top tier must not idle a doer that has other work.
func TestDoerClaim_FallsThroughToLowerTier(t *testing.T) {
	// GIVEN an unclaimable priority 1 task and healthy tasks at priorities 2 and 3
	project := setupBrokenWorktreeProject(t, func(p acceptanceRefusalProject, task *models.Task) {
		task.Priority = 1
		p.breakGitfile(t)
	})
	project.modify(t, func(state *models.State, refused *models.Task) {
		for priority, id := range map[int]string{3: "task-third-tier", 2: "task-second-tier"} {
			healthy := testhelpers.BuildTaskByStatus(id, models.TaskStatusReady, time.Now().UTC())
			healthy.Status = refused.Status
			healthy.SpecRef = refused.SpecRef
			healthy.Priority = priority
			state.Tasks = append(state.Tasks, healthy)
		}
	})

	// WHEN a doer supervisor runs one claim pass
	taskID, _, err := project.strategy.ClaimTask(project.config, project.bb)

	// THEN it claims the next tier down, not the lowest one
	if err != nil || taskID != "task-second-tier" {
		t.Fatalf("ClaimTask() = %q, %v; want task-second-tier claimed in the same pass", taskID, err)
	}
}

// A lost registration ends the pass: no other candidate is claimable by it.
func TestClaimDoerCandidate_LostAuthorityStopsThePass(t *testing.T) {
	project := setupAcceptanceRefusalProject(t, func(task *models.Task) { task.PlanRef = "" })
	stale := project.config.Authority
	stale.Generation = "superseded-generation"
	_, task := project.task(t)

	_, claimErr, stopErr := claimDoerCandidate(project.root, stale.ID, models.RoleCoder, &stale, nil, nil, task, []string{task.ID})

	if claimErr != nil || !ops.IsAgentAuthorityError(stopErr) {
		t.Fatalf("claimDoerCandidate() = claimErr %v, stopErr %v; want the authority loss to stop the pass", claimErr, stopErr)
	}
}
