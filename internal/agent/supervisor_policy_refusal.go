package agent

import (
	"errors"
	"fmt"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/providersignal"
)

// policyRefusalHoldAttempts bounds how often a hold follows a task that changes
// under it while this agent still has it.
const policyRefusalHoldAttempts = 3

// errPolicyRefusalNotHeld: this agent still has the refused task and could not
// block it.
var errPolicyRefusalNotHeld = errors.New("the refused task kept changing while it was being held")

// recordPolicyRefusal keeps the refusal of the session that just ended until it
// is settled. From here every path that gives up the turn's claim, the
// supervisor's own exit included, settles it first (holdPolicyRefusal),
// whatever exit code or error the session was classified as.
func (lt *supervisorLifetime) recordPolicyRefusal(turn *supervisorTurn, launch *sessionLaunch) {
	if launch.policyRefusal == "" {
		return
	}
	turn.policyRefusal, turn.unsettledSubmit = launch.policyRefusal, launch.unsettledSubmit
	lt.refusedTurn = turn
}

// holdPolicyRefusal keeps work a provider refused under its usage policy from
// being sent again before a person decides (ADR-0272), and reports whether the
// turn was refused. It runs while the claim is still held, so no peer can claim
// the task in between:
//
//   - the task this agent still has is BLOCKED with the ask, which raises
//     AWAITING HUMAN once;
//   - with no task, or one that cannot be blocked, the run is paused;
//   - a task that already moved on, such as a submission, is left alone.
//
// Only the first notifies through the task, so the others raise one alert. An
// error means that neither the task nor the run could be held: nobody was told,
// and the refusal stays recorded for the supervisor's exit to settle.
func (lt *supervisorLifetime) holdPolicyRefusal(turn *supervisorTurn) (bool, error) {
	if turn.policyRefusal == "" {
		return false, nil
	}
	if err := lt.settlePolicyRefusal(turn); err != nil {
		return true, err
	}
	lt.refusedTurn = nil
	return true, nil
}

func (lt *supervisorLifetime) settlePolicyRefusal(turn *supervisorTurn) error {
	config := lt.config
	refusal := fmt.Sprintf("%s refused this work under its usage policy (%s)", config.CLIName, turn.policyRefusal)
	GetLogger().Error("Provider refused the work under its usage policy", "task_id", turn.effectiveTask, "agent_id", config.AgentID, "refusal", turn.policyRefusal)

	var holdErr error
	if turn.effectiveTask != "" {
		held, err := lt.holdRefusedTask(turn, refusal)
		if held {
			return nil
		}
		if err == nil {
			lt.alertPolicyRefusal(fmt.Sprintf("%s: %s after %s had moved on: nothing was held. Read the session's output log", config.AgentID, refusal, turn.effectiveTask))
			return nil
		}
		holdErr = fmt.Errorf("hold %s: %w", turn.effectiveTask, err)
		GetLogger().Warn("Failed to hold the refused task, pausing the run", "error", err, "task_id", turn.effectiveTask, "agent_id", config.AgentID)
	}

	// The pause leaves a run that already offers no work in its own mode.
	if _, err := ops.PauseRunning(lt.bb, refusal, config.AgentID); err != nil {
		return errors.Join(holdErr, fmt.Errorf("pause the run after a policy refusal: %w", err))
	}
	message := fmt.Sprintf("%s: %s. The run is held: read the session's output log and decide before resuming it", config.AgentID, refusal)
	if turn.effectiveTask != "" {
		message += fmt.Sprintf("; %s could not be blocked, so resuming offers it again", turn.effectiveTask)
	}
	if turn.unsettledSubmit != "" {
		message += ". Also, " + turn.unsettledSubmit
	}
	lt.alertPolicyRefusal(message)
	return nil
}

// settleRefusalAtExit settles a refusal that an error or a cancellation left
// recorded, before the exit releases the claim. It reports whether the claim
// may be released: while the state cannot be written the refused work is not
// offered to anyone, and one alert says so.
func (lt *supervisorLifetime) settleRefusalAtExit() bool {
	turn := lt.refusedTurn
	if turn == nil {
		return true
	}
	if _, err := lt.holdPolicyRefusal(turn); err != nil {
		GetLogger().Error("Refused work could not be held at exit, keeping its claim", "error", err, "task_id", turn.effectiveTask, "agent_id", lt.config.AgentID)
		lt.alertPolicyRefusal(fmt.Sprintf("%s: %s refused its work under its usage policy (%s), and neither the task nor the run could be held. Its claim was not released: stop the run before the claim's lease ends", lt.config.AgentID, lt.config.CLIName, turn.policyRefusal))
		return false
	}
	return true
}

// holdRefusedTask blocks the task for a person while this agent still executes
// or reviews it. held is false without an error once the task has moved on. A
// block refused because the task changed under it proves nothing about who has
// it, such as after a late checkpoint, so the task is read again.
func (lt *supervisorLifetime) holdRefusedTask(turn *supervisorTurn, refusal string) (held bool, err error) {
	config, taskID := lt.config, turn.effectiveTask
	resolver, err := ops.LoadResolverForModels(config.ProjectRoot)
	if err != nil {
		return false, fmt.Errorf("load pipeline resolver: %w", err)
	}
	reason := refusal + ". Not retried, and not offered to another agent or provider"
	ask := refusal + ". Read the session's output log, then decide: change the task, or unblock it to send the same work again"
	if turn.unsettledSubmit != "" {
		reason += ". Also, " + turn.unsettledSubmit
		ask += ". Check its last submission first: the outcome is unknown"
	}
	for range policyRefusalHoldAttempts {
		state, err := lt.bb.Read()
		if err != nil {
			return false, err
		}
		expected, has := refusedTaskClaim(state, taskID, config.AgentID, resolver)
		if !has {
			return false, nil
		}
		applied, err := blockObservedTaskForHuman(lt.bb, config.ProjectRoot, taskID, config.Authority, reason, ask, expected)
		if applied || err != nil {
			return applied, err
		}
	}
	return false, errPolicyRefusalNotHeld
}

// refusedTaskClaim observes the claim under which the agent still works the
// task. The slot alone does not show it: a submission keeps its doer, and a
// reviewer waiting for a resubmission stays recorded on its doer's work.
func refusedTaskClaim(state *models.State, taskID, agentID string, resolver models.PipelineResolver) (ops.SupervisorBlockExpectation, bool) {
	task := state.FindTask(taskID)
	if task == nil {
		return ops.SupervisorBlockExpectation{}, false
	}
	owner, held := ops.HeldTaskOwner(task, agentID, resolver)
	return ops.SupervisorBlockExpectation{Owner: owner, TransitionID: models.TaskTransitionID(task)}, held
}

func (lt *supervisorLifetime) alertPolicyRefusal(message string) {
	if err := providersignal.LogAlert(lt.config.ProjectRoot, alertLevelCritical, alertCategoryPolicyRefusal, message); err != nil {
		GetLogger().Warn("Failed to write policy refusal alert", "error", err)
	}
}
