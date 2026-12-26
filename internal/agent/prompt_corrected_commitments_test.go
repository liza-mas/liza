package agent

import (
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/prompts"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// A task resumed with commitment_correction shows its doer and its reviewer
// which findings of the prior rejection the correction lifted, and only those.
func TestPromptNamesCorrectedCommitments(t *testing.T) {
	resolver := testResolver(t)
	now := time.Now().UTC()
	reason := "recorder misses symlinks; the parser drops the last row"
	root := t.TempDir()
	testhelpers.SetupTestGitRepo(t, root)
	testhelpers.CreateTestWorktree(t, root, "task-1")
	commit := testhelpers.MustGit(t, root, "rev-parse", "integration")
	build := func(role string, path models.RecoveryPath, rejections int) string {
		t.Helper()
		worktree := ".worktrees/task-1"
		task := models.Task{
			ID: "task-1", RolePair: "coding-pair", Description: "Test task", Status: models.TaskStatusImplementing, Priority: 1, Iteration: 5,
			ReviewCyclesTotal: rejections, RejectionReason: &reason, DoneWhen: "Done", Created: now,
			Worktree: &worktree, BaseCommit: &commit, ReviewCommit: &commit,
			RejectionRCA: &models.RejectionRCARecord{
				RejectionCount: 4, Disposition: &models.RejectionRCADisposition{RecoveryPath: path},
				Commitments: []models.RejectionRCACommitment{
					{Statement: "the parser keeps every row", OwnerDocument: "specs/parser.md", Answer: models.CommitmentHolds,
						Findings: []models.RejectionRCAFinding{{RejectionIndex: 4, Finding: "drops the last row"}}},
					{Statement: "the recorder lists every opened file", OwnerDocument: "specs/recorder.md", Answer: models.CommitmentShouldChange,
						Findings:   []models.RejectionRCAFinding{{RejectionIndex: 4, Finding: "misses symlinks"}},
						Correction: &models.CommitmentCorrection{Kind: models.CorrectionReviewed, Reference: "plan-fix"}},
					{Statement: "the recorder runs in process", OwnerDocument: "specs/arch.md", Answer: models.CommitmentShouldChange,
						Findings:   []models.RejectionRCAFinding{{RejectionIndex: 3, Finding: "slows the suite"}},
						Correction: &models.CommitmentCorrection{Kind: models.CorrectionReplacement, Reference: "ruling-7"}},
				},
			},
		}
		if role == models.RoleCodeReviewer {
			task.Status = models.TaskStatusReviewing
		}
		state := &models.State{Version: 1, Goal: models.Goal{ID: "goal-1", SpecRef: "spec.md", Status: models.GoalStatusInProgress, Created: now},
			Tasks: []models.Task{task}, Agents: map[string]models.Agent{}, Config: models.Config{IntegrationBranch: "integration"}}
		data, err := buildTaskRoleContextData(&state.Tasks[0], state, SupervisorConfig{Role: role, AgentID: role + "-1", ProjectRoot: root}, resolver)
		if err != nil {
			t.Fatalf("buildTaskRoleContextData: %v", err)
		}
		prompt, err := prompts.BuildRoleContext(role, []string{"prior-rejection"}, data)
		if err != nil {
			t.Fatalf("BuildRoleContext: %v", err)
		}
		return prompt
	}

	for _, role := range []string{models.RoleCoder, models.RoleCodeReviewer} {
		prompt := build(role, models.RecoveryCommitmentCorrection, 4)
		for _, want := range []string{
			"CORRECTED COMMITMENTS", "Every other finding still applies.",
			"the recorder lists every opened file (specs/recorder.md) → corrected by merged task plan-fix\n  - rejection 4: misses symlinks\n",
			"the recorder runs in process (specs/arch.md) → replaced by authorized decision ruling-7\n  - rejection 3: slows the suite\n",
			reason,
		} {
			if !strings.Contains(prompt, want) {
				t.Errorf("%s prompt lacks %q:\n%s", role, want, prompt)
			}
		}
		if strings.Contains(prompt, "the parser keeps every row") {
			t.Errorf("%s prompt lifts a finding whose commitment holds", role)
		}
		for name, other := range map[string]string{
			"another recovery path":        build(role, models.RecoveryImplementationCorrection, 4),
			"a rejection since the resume": build(role, models.RecoveryCommitmentCorrection, 5),
		} {
			if strings.Contains(other, "CORRECTED COMMITMENTS") || !strings.Contains(other, reason) {
				t.Errorf("%s prompt after %s = %s, want the rejection alone", role, name, other)
			}
		}
	}
}
