package agent

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/statevalidate"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// refusalClaimAttempts bounds the claim loops below: well past the threshold,
// so a task that is still claimable afterwards is retried without end.
const refusalClaimAttempts = 6

// setupBrokenWorktreeProject is the acceptance project reduced to a legacy
// coding task (no plan_ref) that owns a real worktree and task branch, so its
// claim reaches the worktree phase. prepare then breaks what it needs.
func setupBrokenWorktreeProject(t *testing.T, prepare func(p acceptanceRefusalProject, task *models.Task)) acceptanceRefusalProject {
	t.Helper()
	project := setupAcceptanceRefusalProject(t, func(task *models.Task) { task.PlanRef = "" })
	worktree := filepath.ToSlash(filepath.Join(".worktrees", project.taskID))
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

// ageRefusals makes the recorded refusals old enough to have lasted the
// minimum duration, instead of waiting for it.
func (p acceptanceRefusalProject) ageRefusals(t *testing.T) {
	t.Helper()
	p.modify(t, func(state *models.State, _ *models.Task) {
		for i := range state.Tasks {
			if refusal := state.Tasks[i].ClaimRefusal; refusal != nil {
				refusal.FirstAt = refusal.FirstAt.Add(-ops.DoerClaimRefusalMinDuration)
			}
		}
	})
}

func (p acceptanceRefusalProject) codingStatus(t *testing.T, resolve func(models.PipelineResolver) (models.TaskStatus, error)) models.TaskStatus {
	t.Helper()
	status, err := resolve(loadResolver(p.root))
	if err != nil {
		t.Fatal(err)
	}
	return status
}

// Issue 233: a claim refused for a permanent reason outside acceptance
// evidence must leave the claimable pool and wake the orchestrator.
func TestDoerClaim_PermanentRefusalBlocks(t *testing.T) {
	for _, tc := range []struct {
		name    string
		prepare func(t *testing.T, p acceptanceRefusalProject, task *models.Task)
		refusal string
	}{
		{
			name: "initial task whose preserved gitfile does not resolve",
			prepare: func(t *testing.T, p acceptanceRefusalProject, _ *models.Task) {
				p.breakGitfile(t)
			},
			refusal: "preserved worktree not healthy",
		},
		{
			name: "rejected task whose gitfile does not resolve",
			prepare: func(t *testing.T, p acceptanceRefusalProject, task *models.Task) {
				task.Status = p.codingStatus(t, func(pr models.PipelineResolver) (models.TaskStatus, error) {
					return pr.RejectedStatus(task.RolePair)
				})
				reason := "missing boundary case"
				task.RejectionReason = &reason
				p.breakGitfile(t)
			},
			refusal: "invalid for REJECTED task",
		},
		{
			name: "integration-failed task whose worktree is gone",
			prepare: func(t *testing.T, p acceptanceRefusalProject, task *models.Task) {
				task.Status = models.TaskStatusIntegrationFailed
				task.History = append(task.History, models.TaskHistoryEntry{Time: time.Now().UTC(), Event: models.TaskEventIntegrationFailed})
				if err := os.RemoveAll(filepath.Join(p.root, *task.Worktree)); err != nil {
					t.Fatal(err)
				}
			},
			refusal: "missing for INTEGRATION_FAILED task",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// GIVEN a claimable task whose worktree no claim can use
			project := setupBrokenWorktreeProject(t, func(p acceptanceRefusalProject, task *models.Task) {
				tc.prepare(t, p, task)
			})
			_, before := project.task(t)

			// WHEN a doer supervisor keeps attempting it
			for attempt := 1; attempt <= refusalClaimAttempts; attempt++ {
				if _, task := project.task(t); task.Status == models.TaskStatusBlocked {
					break
				}
				if err := project.claim(t); !strings.Contains(err.Error(), tc.refusal) {
					t.Fatalf("attempt %d refusal = %v, want %q", attempt, err, tc.refusal)
				}
				project.ageRefusals(t)
			}

			// THEN it is handed to the orchestrator with the refusal it must repair
			state, task := project.task(t)
			if task.Status != models.TaskStatusBlocked {
				t.Fatalf("status = %s after %d identical refusals, want BLOCKED", task.Status, refusalClaimAttempts)
			}
			if task.BlockedReason == nil || !strings.Contains(*task.BlockedReason, tc.refusal) {
				t.Fatalf("blocked_reason = %v, want the refusal %q", task.BlockedReason, tc.refusal)
			}
			if !strings.Contains(strings.Join(task.BlockedQuestions, " "), "unblock-task") {
				t.Fatalf("blocked_questions = %v, want the repair ending in unblock-task", task.BlockedQuestions)
			}
			if task.Worktree == nil || task.BaseCommit == nil || *task.Worktree != *before.Worktree || *task.BaseCommit != *before.BaseCommit {
				t.Fatalf("worktree=%v base_commit=%v, want both preserved for the repair", task.Worktree, task.BaseCommit)
			}
			if got := ops.CountActionableBlockedTasks(state, nil); got != 1 {
				t.Fatalf("CountActionableBlockedTasks = %d, want 1 so the orchestrator wakes", got)
			}
			if err := statevalidate.ValidateState(state, project.root, true, io.Discard); err != nil {
				t.Fatalf("blocked state is invalid: %v", err)
			}
		})
	}
}

// Issue 233: the count belongs to the task and the error. Neither a merge that
// moves integration nor a restarted supervisor may reset it.
func TestDoerClaim_AllocationRefusalCountSurvivesMergesAndRestarts(t *testing.T) {
	// GIVEN a task that no reviewed merged planning parent allocates
	project := setupAcceptanceRefusalProject(t, func(*models.Task) {})

	for attempt := 1; attempt <= 3; attempt++ {
		if _, task := project.task(t); task.Status == models.TaskStatusBlocked {
			t.Fatalf("blocked before attempt %d", attempt)
		}
		// WHEN every refusal comes from a fresh supervisor at a new integration commit
		strategy, err := NewRoleStrategy(models.RoleCoder, testResolver(t))
		if err != nil {
			t.Fatal(err)
		}
		project.strategy = strategy
		testhelpers.MustGit(t, project.root, "commit", "--allow-empty", "-m", "test: unrelated merge")
		testhelpers.MustGit(t, project.root, "branch", "-f", "integration", "HEAD")
		if err := project.claim(t); !strings.Contains(err.Error(), "requires allocation") {
			t.Fatalf("attempt %d refusal = %v, want the allocation refusal", attempt, err)
		}
	}

	// THEN the third identical refusal still escalates
	project.requireEscalatedToOrchestrator(t, acceptanceRefusalPlanRef, "acceptance_claim_refused_repeatedly:", "allocation")
}

// Acceptance is validated for an integration fix too, so its refusals escalate
// from INTEGRATION_FAILED at the same thresholds as from the initial status.
func TestDoerClaim_AcceptanceRefusalOfIntegrationFixBlocks(t *testing.T) {
	for _, tc := range []struct {
		name         string
		validation   []string
		attempts     int
		reasonPrefix string
		faultClass   string
	}{
		{"content", []string{"sh boundary_test.sh", "ruff check ."}, 1, "acceptance_evidence_invalid:", "content"},
		{"allocation", []string{"sh boundary_test.sh"}, ops.DoerClaimRefusalThreshold, "acceptance_claim_refused_repeatedly:", "allocation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// GIVEN a healthy integration-fix candidate whose acceptance is refused
			project := setupBrokenWorktreeProject(t, func(_ acceptanceRefusalProject, task *models.Task) {
				task.Status = models.TaskStatusIntegrationFailed
				task.PlanRef = acceptanceRefusalPlanRef
				task.Validation = tc.validation
				task.History = append(task.History, models.TaskHistoryEntry{Time: time.Now().UTC(), Event: models.TaskEventIntegrationFailed})
			})

			// WHEN it is refused as often as its class requires, and not before
			for attempt := 1; attempt <= tc.attempts; attempt++ {
				if _, task := project.task(t); task.Status != models.TaskStatusIntegrationFailed {
					t.Fatalf("status = %s before attempt %d", task.Status, attempt)
				}
				if err := project.claim(t); !strings.Contains(err.Error(), "acceptance") {
					t.Fatalf("attempt %d refusal = %v, want the acceptance refusal", attempt, err)
				}
			}

			// THEN it is escalated, and is still an integration fix once restored
			project.requireEscalatedToOrchestrator(t, acceptanceRefusalPlanRef, tc.reasonPrefix, tc.faultClass)
			project.modify(t, func(state *models.State, _ *models.Task) {
				state.Agents["orchestrator-1"] = testhelpers.RegisteredTestAgent(models.RoleOrchestrator)
			})
			if _, err := ops.UnblockTask(project.root, project.taskID, "", "allocation corrected", "orchestrator-1"); err != nil {
				t.Fatal(err)
			}
			if _, task := project.task(t); !task.IntegrationFix {
				t.Fatal("restored task is no longer an integration fix")
			}
		})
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

// Repetition alone or age alone does not prove a refusal permanent.
func TestDoerClaim_RefusalNeedsThresholdAndDuration(t *testing.T) {
	newProject := func(t *testing.T) acceptanceRefusalProject {
		return setupBrokenWorktreeProject(t, func(p acceptanceRefusalProject, _ *models.Task) { p.breakGitfile(t) })
	}
	requireClaimable := func(t *testing.T, p acceptanceRefusalProject, context string) *models.Task {
		t.Helper()
		_, task := p.task(t)
		if task.Status == models.TaskStatusBlocked {
			t.Fatalf("%s: task is BLOCKED", context)
		}
		return task
	}

	t.Run("two old refusals do not block, the third does", func(t *testing.T) {
		project := newProject(t)
		for range ops.DoerClaimRefusalThreshold - 1 {
			project.claim(t)
			project.ageRefusals(t)
			requireClaimable(t, project, "below the threshold")
		}
		project.claim(t)
		if _, task := project.task(t); task.Status != models.TaskStatusBlocked || task.ClaimRefusal != nil {
			t.Fatalf("status = %s claim_refusal = %+v, want BLOCKED with the count cleared", task.Status, task.ClaimRefusal)
		}
	})

	t.Run("many refusals within the minimum duration do not block, the next one after it does", func(t *testing.T) {
		project := newProject(t)
		for range 2 * ops.DoerClaimRefusalThreshold {
			project.claim(t)
		}
		if task := requireClaimable(t, project, "within the minimum duration"); task.ClaimRefusal == nil || task.ClaimRefusal.Count != ops.DoerClaimRefusalThreshold {
			t.Fatalf("claim_refusal = %+v, want the count held at the threshold", task.ClaimRefusal)
		}
		project.ageRefusals(t)
		project.claim(t)
		if _, task := project.task(t); task.Status != models.TaskStatusBlocked {
			t.Fatalf("status = %s, want BLOCKED on the first refusal after the minimum duration", task.Status)
		}
	})
}

// A fault that refuses every task alike, here a failing checkout hook, must not
// walk the tiers and block the backlog.
func TestDoerClaim_WorktreeCreationFaultBlocksNothing(t *testing.T) {
	t.Run("silent", func(t *testing.T) { checkSharedCheckoutFailure(t, "exit 1") })
	t.Run("misleading diagnostic", func(t *testing.T) {
		checkSharedCheckoutFailure(t, "echo 'cache already exists' >&2\nexit 1")
	})
}

func checkSharedCheckoutFailure(t *testing.T, script string) {
	// GIVEN fresh tasks in three tiers and a repository hook that fails every checkout
	project := setupAcceptanceRefusalProject(t, func(task *models.Task) { task.PlanRef, task.Priority = "", 1 })
	project.modify(t, func(state *models.State, first *models.Task) {
		for priority, id := range map[int]string{2: "task-second-tier", 3: "task-third-tier"} {
			other := *first
			other.ID, other.Priority = id, priority
			state.Tasks = append(state.Tasks, other)
		}
	})
	hook := filepath.Join(project.root, ".git", "hooks", "post-checkout")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// WHEN doers keep trying for longer than the escalation needs
	for range refusalClaimAttempts {
		if err := project.claim(t); !strings.Contains(err.Error(), "all 3 claimable candidates") || !strings.Contains(err.Error(), "failed to create worktree") {
			t.Fatalf("claim error = %v, want worktree creation failing for all 3 tasks", err)
		}
		project.ageRefusals(t)
	}

	// THEN no task was blocked or charged
	state, _ := project.task(t)
	for _, task := range state.Tasks {
		if task.Status == models.TaskStatusBlocked || task.ClaimRefusal != nil {
			t.Errorf("task %s: status = %s claim_refusal = %+v, want claimable and uncounted", task.ID, task.Status, task.ClaimRefusal)
		}
	}

	// AND work resumes once the fault clears
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	if taskID, _, err := project.strategy.ClaimTask(project.config, project.bb); err != nil || taskID != project.taskID {
		t.Fatalf("ClaimTask() after the fault = %q, %v; want %q", taskID, err, project.taskID)
	}
}

// A lost registration ends the pass: no other candidate is claimable by it.
func TestClaimDoerCandidate_LostAuthorityStopsThePass(t *testing.T) {
	project := setupAcceptanceRefusalProject(t, func(task *models.Task) { task.PlanRef = "" })
	stale := project.config.Authority
	stale.Generation = "superseded-generation"
	_, task := project.task(t)

	_, claimErr, stopErr := claimDoerCandidate(project.root, stale.ID, models.RoleCoder, &stale, nil, task, []string{task.ID})

	if claimErr != nil || !ops.IsAgentAuthorityError(stopErr) {
		t.Fatalf("claimDoerCandidate() = claimErr %v, stopErr %v; want the authority loss to stop the pass", claimErr, stopErr)
	}
}
