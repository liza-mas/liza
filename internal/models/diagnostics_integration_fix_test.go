package models

import (
	"testing"
	"time"
)

// Issue 244: an INTEGRATION_FAILED task is offered to no other doer while a live
// doer session still has it as current_task.
func TestIntegrationFixReadinessFollowsTheHoldingSession(t *testing.T) {
	pr := &mockPipelineResolver{
		doer: "coder", reviewer: "code-reviewer",
		initial: TaskStatusReady, rejected: TaskStatusRejected, submitted: TaskStatusReadyForReview,
		reviewing: TaskStatusReviewing, executing: TaskStatusImplementing, approved: TaskStatusApproved,
	}
	now := time.Now().UTC()
	live, expired := now.Add(time.Hour), now.Add(-time.Hour)
	const holder, claimant, taskID = "coder-1", "coder-2", "conflicted"
	onTask, elsewhere := taskID, "other-task"

	tests := []struct {
		name      string
		agent     Agent
		claimant  string
		wantReady bool // offered to the role at large
		wantClaim bool // claimable by claimant
	}{
		{"live holder", Agent{Role: "coder", CurrentTask: &onTask, Heartbeat: now, LeaseExpires: &live}, claimant, false, false},
		{"live by registration lease alone", Agent{Role: "coder", CurrentTask: &onTask, Heartbeat: expired, LeaseExpires: &live}, claimant, false, false},
		{"the holder itself", Agent{Role: "coder", CurrentTask: &onTask, Heartbeat: now, LeaseExpires: &live}, holder, false, true},
		{"holder registration expired", Agent{Role: "coder", CurrentTask: &onTask, Heartbeat: expired, LeaseExpires: &expired}, claimant, true, true},
		{"assignee between tasks", Agent{Role: "coder", Heartbeat: now, LeaseExpires: &live}, claimant, true, true},
		{"assignee moved to another task", Agent{Role: "coder", CurrentTask: &elsewhere, Heartbeat: now, LeaseExpires: &live}, claimant, true, true},
		{"reviewer of the task", Agent{Role: "code-reviewer", CurrentTask: &onTask, Heartbeat: now, LeaseExpires: &live}, claimant, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assignee, worktree, base := holder, ".worktrees/conflicted", "base-sha"
			state := &State{
				Agents: map[string]Agent{holder: tt.agent},
				Tasks: []Task{{
					ID: taskID, Status: TaskStatusIntegrationFailed, RolePair: "coding-pair",
					AssignedTo: &assignee, Worktree: &worktree, BaseCommit: &base,
				}},
			}
			task := &state.Tasks[0]
			if got := IsRoleTaskReady(state, task, RoleCoder, pr, now); got != tt.wantReady {
				t.Errorf("IsRoleTaskReady(coder) = %v, want %v", got, tt.wantReady)
			}
			reason := DoerClaimBlockedReason(state, task, RoleCoder, tt.claimant, pr, now)
			if (reason == "") != tt.wantClaim {
				t.Errorf("DoerClaimBlockedReason(%s) = %q, want claimable=%v", tt.claimant, reason, tt.wantClaim)
			}
		})
	}
}
