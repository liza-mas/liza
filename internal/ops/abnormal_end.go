package ops

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	stderrors "errors"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/pipeline"
	"github.com/liza-mas/liza/internal/roles"
)

// AbnormalEndThreshold is how many abnormal ends for the same reason block a
// task when no session finished and nothing progressed between them. An ordinary
// crash between them neither counts nor resets. Like DoerClaimRefusalThreshold
// it bounds the supervisor loop, not the user's stack, so it is a constant.
const AbnormalEndThreshold = 3

// CountedAbnormalEnd is the streak after one abnormal end. Count is 0 when the
// end was not charged. Observed is the ownership and lifecycle the decision was
// taken on: a block may act on exactly that and on nothing read later.
type CountedAbnormalEnd struct {
	Count    int
	FirstAt  time.Time
	Observed SupervisorBlockExpectation
}

// errAbnormalEndUnchanged aborts a transaction that has nothing to write.
var errAbnormalEndUnchanged = stderrors.New("abnormal end streak unchanged")

// RecordAbnormalEnd counts on the task a session that ended for reason without
// finishing, so that every agent and supervisor process shares one count. An end
// is charged only while the agent still holds the task and is working on it: a
// task submitted, blocked or handed off during the session has progressed.
//
// Another reason, or progress, starts a new count. The write touches nothing
// else, so Observed still holds after it.
func RecordAbnormalEnd(bb *db.Blackboard, authority models.AgentAuthority, projectRoot, taskID, reason string) (CountedAbnormalEnd, error) {
	var counted CountedAbnormalEnd
	err := withHeldTask(bb, authority, projectRoot, taskID, func(task *models.Task, owner SupervisorBlockOwner) error {
		counted = CountedAbnormalEnd{}
		if task.HandoffPending {
			return errAbnormalEndUnchanged
		}
		now := time.Now().UTC()
		end := models.AbnormalEnd{Reason: reason, Boundary: abnormalEndBoundary(task), FirstAt: now}
		if previous := task.AbnormalEnd; previous != nil && previous.Reason == end.Reason && previous.Boundary == end.Boundary {
			end = *previous
		}
		end.Count++
		end.LastAt = now
		task.AbnormalEnd = &end
		counted = CountedAbnormalEnd{
			Count:    end.Count,
			FirstAt:  end.FirstAt,
			Observed: SupervisorBlockExpectation{Owner: owner, TransitionID: models.TaskTransitionID(task)},
		}
		return nil
	})
	if err != nil {
		return CountedAbnormalEnd{}, err
	}
	return counted, nil
}

// ClearAbnormalEnd ends the streak after a session of the holder that finished.
func ClearAbnormalEnd(bb *db.Blackboard, authority models.AgentAuthority, projectRoot, taskID string) error {
	return withHeldTask(bb, authority, projectRoot, taskID, func(task *models.Task, _ SupervisorBlockOwner) error {
		if task.AbnormalEnd == nil {
			return errAbnormalEndUnchanged
		}
		task.AbnormalEnd = nil
		return nil
	})
}

// withHeldTask runs mutate in a generation-fenced transaction while the agent
// holds the task in its executing status or in a reviewing one, and does
// nothing otherwise.
func withHeldTask(bb *db.Blackboard, authority models.AgentAuthority, projectRoot, taskID string, mutate func(*models.Task, SupervisorBlockOwner) error) error {
	resolver, _, err := loadResolver(projectRoot)
	if err != nil {
		return err
	}
	err = ModifyWithAgentAuthority(bb, authority, func(state *models.State) error {
		task := state.FindTask(taskID)
		if task == nil {
			return errAbnormalEndUnchanged
		}
		owner, held := heldTaskOwner(task, authority.ID, resolver)
		if !held {
			return errAbnormalEndUnchanged
		}
		return mutate(task, owner)
	})
	if stderrors.Is(err, errAbnormalEndUnchanged) {
		return nil
	}
	return err
}

// heldTaskOwner names the slot the agent works the task in. Holding the slot is
// not enough: a submission keeps its doer, and a reviewer waiting for a
// resubmission stays recorded.
func heldTaskOwner(task *models.Task, agentID string, resolver *pipeline.Resolver) (SupervisorBlockOwner, bool) {
	switch SupervisorTaskSlot(task, agentID) {
	case roles.ClaimDoer:
		return SupervisorBlockOwnerDoer, models.IsExecutingStatus(task, resolver)
	case roles.ClaimReviewer:
		if reviewing, err := resolver.ReviewingStatus(task.RolePair); err == nil && task.Status == reviewing {
			return SupervisorBlockOwnerReviewer, true
		}
		reviewing2, err := resolver.Reviewing2Status(task.RolePair)
		return SupervisorBlockOwnerReviewer, err == nil && task.Status == reviewing2
	}
	return 0, false
}

// abnormalEndBoundary digests what changes when a task progresses. It leaves
// out what every claim or merge moves without progress: the iteration, the base
// commit and the history, where a stopped session may have written a checkpoint.
func abnormalEndBoundary(task *models.Task) string {
	data, _ := json.Marshal(struct { // Fixed scalars only; no unmarshalable payloads.
		Status       models.TaskStatus
		Attempt      int
		ReviewCommit *string
		ReviewCycles int
	}{task.Status, task.EffectiveAttempt(), task.ReviewCommit, task.ReviewCyclesTotal})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
