package ops

import (
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/roles"
)

// SupervisorBlockOwner names the ownership a supervisor block expects the task
// to still be in when it commits.
type SupervisorBlockOwner int

const (
	// SupervisorBlockOwnerDoer expects the agent to hold the doer slot.
	SupervisorBlockOwnerDoer SupervisorBlockOwner = iota + 1
	// SupervisorBlockOwnerReviewer expects the agent to hold the reviewer slot.
	SupervisorBlockOwnerReviewer
	// SupervisorBlockOwnerReleased expects an unowned continuation: the task
	// whose claim the agent's exit just released, with no doer and no reviewer.
	SupervisorBlockOwnerReleased
	// SupervisorBlockOwnerReleasedReview expects the submission whose review
	// the agent's exit just released (ReleasedTaskClaim.Review), with no
	// reviewer. Its doer may still be recorded: a submission keeps assigned_to.
	SupervisorBlockOwnerReleasedReview
)

// isReview reports whether the block is decided on a review claim, held or
// just released.
func (o SupervisorBlockOwner) isReview() bool {
	return o == SupervisorBlockOwnerReviewer || o == SupervisorBlockOwnerReleasedReview
}

// LoadSupervisorBlockTransitions loads the transition map a supervisor block
// runs on. For a block decided on a review claim it adds BLOCKED to every
// status that claim is held in or released to, taking the latter from the
// release rule itself. The general map must not carry these edges: a doer
// stays recorded on its submission, and only their absence keeps the doer's
// supervisor from pulling submitted work out of review.
func LoadSupervisorBlockTransitions(projectRoot string, owner SupervisorBlockOwner) (map[models.TaskStatus][]models.TaskStatus, error) {
	resolver, _, err := loadResolver(projectRoot)
	if err != nil {
		return nil, err
	}
	transitions := BuildPipelineTransitions(resolver)
	if !owner.isReview() {
		return transitions, nil
	}
	for _, rolePair := range resolver.RolePairNames() {
		reviewing, err := resolver.ReviewingStatus(rolePair)
		if err != nil {
			return nil, err
		}
		held := []models.TaskStatus{reviewing}
		if reviewing2, err := resolver.Reviewing2Status(rolePair); err == nil {
			held = append(held, reviewing2)
		}
		for _, status := range held {
			_, released, err := ResolveReviewerReleaseStatus(&models.Task{RolePair: rolePair, Status: status}, resolver)
			if err != nil {
				return nil, err
			}
			transitions[status] = append(transitions[status], models.TaskStatusBlocked)
			transitions[released] = append(transitions[released], models.TaskStatusBlocked)
		}
	}
	return transitions, nil
}

// SupervisorBlockExpectation is the owner slot and lifecycle token the caller
// observed before deciding to block. The block applies only while the locked
// task still shows both, so a stale observation never becomes a new block.
type SupervisorBlockExpectation struct {
	Owner        SupervisorBlockOwner
	TransitionID string
}

// SupervisorBlockOutcome reports what a supervisor block did.
type SupervisorBlockOutcome int

const (
	// SupervisorBlockApplied: the task moved to BLOCKED.
	SupervisorBlockApplied SupervisorBlockOutcome = iota + 1
	// SupervisorBlockTaskMissing: the task no longer exists; nothing changed.
	SupervisorBlockTaskMissing
	// SupervisorBlockStale: the task's owner or lifecycle moved before the
	// block; it is left to its current owner and nothing changed.
	SupervisorBlockStale
)

// SupervisorTaskSlot names the ownership agentID holds on task: ClaimDoer
// (assigned_to), ClaimReviewer (reviewing_by), or "" for none.
func SupervisorTaskSlot(task *models.Task, agentID string) roles.ClaimType {
	switch {
	case task.AssignedTo != nil && *task.AssignedTo == agentID:
		return roles.ClaimDoer
	case task.ReviewingBy != nil && *task.ReviewingBy == agentID:
		return roles.ClaimReviewer
	}
	return ""
}

func (e SupervisorBlockExpectation) holds(task *models.Task, agentID string) bool {
	if models.TaskTransitionID(task) != e.TransitionID {
		return false
	}
	switch e.Owner {
	case SupervisorBlockOwnerDoer:
		return SupervisorTaskSlot(task, agentID) == roles.ClaimDoer
	case SupervisorBlockOwnerReviewer:
		return SupervisorTaskSlot(task, agentID) == roles.ClaimReviewer
	case SupervisorBlockOwnerReleased:
		return task.AssignedTo == nil && task.ReviewingBy == nil
	case SupervisorBlockOwnerReleasedReview:
		// The token covers assigned_to, so a changed doer is stale already.
		return task.ReviewingBy == nil
	}
	return false
}

// BlockSupervisorTask moves the task to BLOCKED with reason when the
// expectation still holds inside the generation-fenced transaction, releasing
// its owners and their agent rows' claims. A block decided on a review claim
// also drops the approvals given so far: the task returns through its doer, and
// nothing later would stop them counting toward the next submission's quorum.
// Any WIP save happens before the call, outside the state lock.
func BlockSupervisorTask(bb *db.Blackboard, pipelineTransitions map[models.TaskStatus][]models.TaskStatus, authority models.AgentAuthority, taskID, reason string, expected SupervisorBlockExpectation) (SupervisorBlockOutcome, error) {
	return BlockSupervisorTaskForHuman(bb, pipelineTransitions, authority, taskID, reason, "", expected)
}

// BlockSupervisorTaskForHuman is BlockSupervisorTask for a block only a person
// can clear. humanAction, when set, is the one-line ask recorded on the blocked
// entry, which raises AWAITING HUMAN once (ADR-0172).
func BlockSupervisorTaskForHuman(bb *db.Blackboard, pipelineTransitions map[models.TaskStatus][]models.TaskStatus, authority models.AgentAuthority, taskID, reason, humanAction string, expected SupervisorBlockExpectation) (SupervisorBlockOutcome, error) {
	agentID := authority.ID
	outcome := SupervisorBlockTaskMissing
	err := ModifyWithAgentAuthority(bb, authority, keepReleasedWork(bb, isTask(taskID), func(s *models.State) error {
		outcome = SupervisorBlockTaskMissing
		task := s.FindTask(taskID)
		if task == nil {
			return nil
		}
		if !expected.holds(task, agentID) {
			outcome = SupervisorBlockStale
			return nil
		}
		if err := task.TransitionWith(models.TaskStatusBlocked, pipelineTransitions); err != nil {
			return err
		}
		now := time.Now().UTC()
		task.BlockedReason = &reason
		task.BlockedQuestions = []string{
			"Is the task spec unclear or incomplete?",
			"Is there an environment or tooling issue preventing progress?",
		}
		var extra map[string]any
		if humanAction != "" {
			task.BlockedQuestions = []string{humanAction}
			extra = map[string]any{models.AwaitingHumanExtraKey: humanAction}
		}
		task.AssignedTo = nil
		task.LeaseExpires = nil
		models.AdvanceLifecycle(task)
		task.ReviewingBy = nil
		task.ReviewLeaseExpires = nil
		if expected.Owner.isReview() {
			task.ApprovedBy = nil
			task.ClearApprovals()
		}
		ReleaseAgentsForTask(s, taskID)
		task.History = append(task.History, models.TaskHistoryEntry{
			Time:   now,
			Event:  models.TaskEventBlocked,
			Agent:  &agentID,
			Reason: &reason,
			Extra:  extra,
		})
		outcome = SupervisorBlockApplied
		return nil
	}))
	if err != nil {
		return 0, err
	}
	return outcome, nil
}
