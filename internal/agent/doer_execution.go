package agent

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/roles"
)

// errDoerClaimLost reports a doer turn ended because its task is no longer its
// own: a coordination outcome, not a provider crash.
var errDoerClaimLost = errors.New("doer claim lost")

// startDoerExecutionWatchdog cancels a doer's turn once doerTurnLost holds. For
// any other role, or a turn without a task, it watches nothing. The returned
// func stops the observer and reports whether it ended the turn.
func startDoerExecutionWatchdog(ctx context.Context, config SupervisorConfig, taskID string, interval time.Duration, cancelExec context.CancelFunc) (func() bool, error) {
	unwatched := func() bool { return false }
	if taskID == "" {
		return unwatched, nil
	}
	resolver, err := ops.LoadResolverForModels(config.ProjectRoot)
	if err != nil {
		return nil, err
	}
	if roleType, err := resolver.RoleType(config.Role); err != nil || roleType != roles.RoleTypeDoer {
		return unwatched, nil
	}
	current := func(state *models.State, _ time.Time) bool { return !doerTurnLost(state, taskID, config.AgentID) }
	return watchTurnOwnership(ctx, db.For(config.StatePath), interval, current, func() {
		GetLogger().Warn("Doer claim lost; cancelling provider turn", "task_id", taskID, "agent_id", config.AgentID)
		cancelExec()
	}, taskID), nil
}

// doerTurnLost reports whether a doer's session must stop working on its task:
// another agent is assigned, or its own submission met a conflict and the task
// waits for this session to end. A task without an owner is no loss: a doer
// that submitted or blocked its task still finishes its turn.
func doerTurnLost(state *models.State, taskID, agentID string) bool {
	task := state.FindTask(taskID)
	if task == nil {
		return false
	}
	if owner := task.AssignedTo; owner != nil && *owner != "" && *owner != agentID && !strings.HasPrefix(*owner, "$") {
		return true
	}
	return models.HoldsSubmitConflict(task, agentID, state.Agents[agentID])
}
