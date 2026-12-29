package ops

import (
	"fmt"
	"time"

	"github.com/liza-mas/liza/internal/models"
)

// LeaseDurationSeconds is the effective agent and review lease length in
// seconds: the configured lease_duration, or models.DefaultLeaseDurationSeconds
// when it is not positive. Convert to time.Duration only where a duration is
// taken, so the unit stays visible.
func LeaseDurationSeconds(cfg models.Config) int {
	if cfg.LeaseDuration <= 0 {
		return models.DefaultLeaseDurationSeconds
	}
	return cfg.LeaseDuration
}

// renewLease sets a fresh lease expiry on task based on the configured duration.
//
// A lease is one half of the ownership tuple: `assigned_to` and `lease_expires`
// are valid only together (statevalidate.validate_task.go). An unassigned task
// therefore gets no lease, and a lease left behind by a doer that is already
// gone is cleared rather than refreshed — a verdict landing on a task whose
// agent exited between submission and review would otherwise renew a lease
// nobody holds and fail global validation from then on.
func renewLease(s *models.State, t *models.Task) {
	if t.AssignedTo == nil {
		t.LeaseExpires = nil
		return
	}
	dur := s.Config.LeaseDuration
	if dur <= 0 {
		dur = models.DefaultLeaseDurationSeconds
	}
	exp := time.Now().UTC().Add(time.Duration(dur) * time.Second)
	t.LeaseExpires = &exp
}

// renewOrReleaseDoerClaim settles the doer's claim when another agent's
// transition hands the task back to its doer. renewLease trusts the assignment
// alone, but actorID cannot vouch for the doer: only a live registration can. A
// live doer gets a fresh lease that never outlasts its registration, so a doer
// whose heartbeat has stopped gains no time; its next beat extends both. A doer
// without a live registration loses the claim, and the task goes to whichever
// doer claims it first.
//
// The clock is read here, under the state lock, because the caller may have
// waited for that lock; at only stamps the history entry.
func renewOrReleaseDoerClaim(state *models.State, task *models.Task, actorID string, at time.Time) {
	if task.AssignedTo == nil {
		renewLease(state, task) // Clears a dangling lease.
		return
	}
	holder := *task.AssignedTo
	agent, registered := state.Agents[holder]
	window := models.AgentLivenessWindow(state.Config)
	if registered && models.AgentRegistrationLive(agent, time.Now().UTC(), window) {
		renewLease(state, task)
		if expires := models.AgentRegistrationExpires(agent, window); expires.Before(*task.LeaseExpires) {
			task.LeaseExpires = &expires
		}
		return
	}

	reason := fmt.Sprintf("holder %s has no live registration", holder)
	if !registered {
		reason = fmt.Sprintf("holder %s is no longer registered", holder)
	}
	task.AssignedTo = nil
	task.LeaseExpires = nil
	idleDeadHolder(state, holder, task.ID)
	task.History = append(task.History, models.TaskHistoryEntry{
		Time:             at,
		Event:            models.TaskEventDoerClaimReleased,
		Agent:            &actorID,
		Reason:           &reason,
		PreviousAssignee: &holder,
	})
}
