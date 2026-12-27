package agent

import (
	"fmt"
	"time"

	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/providersignal"
)

// abnormalEndActiveBudget is the supervisor's own reason for a session that was
// still active at its execution cap (#258). The colon keeps it outside
// terminalReasonToken: no provider output can produce it.
const abnormalEndActiveBudget = "supervisor:active_budget_exhausted"

// chargeAbnormalEnd counts a session that exited 0 without finishing, or that
// was still active at its execution cap, against its task and blocks the task
// once the same end has repeated. It runs while the claim is still held, so no
// peer can start the task in between and a doer's work is saved. The count is the task's: the crash trackers count per
// supervisor, and a released task goes to any agent (ADR-0053).
//
// It reports whether the task was charged. A turn it did not charge, because
// the provider itself failed, the task had moved on or a write failed, is left
// to the crash policy.
func (lt *supervisorLifetime) chargeAbnormalEnd(turn *supervisorTurn) bool {
	config := lt.config
	if turn.abnormalEnd == "" || providerEndedSession(turn.output, config.CLIName) {
		return false
	}
	logger := GetLogger()
	if !turn.activeBudgetExhausted() {
		logger.Error("Agent session ended abnormally with exit code 0", "terminal_reason", turn.abnormalEnd, "agent_id", config.AgentID, "task_id", turn.effectiveTask)
	}
	if turn.effectiveTask == "" {
		return false
	}
	end, err := ops.RecordAbnormalEnd(lt.bb, config.Authority, config.ProjectRoot, turn.effectiveTask, turn.abnormalEnd)
	if err != nil {
		logger.Warn("Failed to count abnormal session end", "error", err, "task_id", turn.effectiveTask, "agent_id", config.AgentID)
		return false
	}
	if end.Count < ops.AbnormalEndThreshold {
		return end.Count > 0
	}

	reason := fmt.Sprintf("abnormal_end_repeated: %d sessions on this task ended with terminal_reason=%s (exit code 0) since %s, without progress. Next step: find what stopped them at the end of the agent output logs, fix it, then unblock the task",
		end.Count, turn.abnormalEnd, end.FirstAt.Format(time.RFC3339))
	if turn.activeBudgetExhausted() {
		reason = fmt.Sprintf("execution_budget_exhausted: %d sessions on this task were still active at their execution cap (%s, %d times the role's timeouts.execution) since %s, without a submission or a handoff. Next step: split the task, or raise timeouts.execution for %s and its paired role alike and restart their supervisors, then unblock the task",
			end.Count, activeSessionBudgetFactor*config.ExecutionTimeout, activeSessionBudgetFactor, end.FirstAt.Format(time.RFC3339), config.Role)
	}
	applied, err := blockObservedTaskFromSupervisor(lt.bb, config.ProjectRoot, turn.effectiveTask, config.Authority, reason, end.Observed)
	if err != nil {
		logger.Warn("Failed to block task from supervisor", "error", err, "task_id", turn.effectiveTask)
	}
	if !applied {
		return false
	}
	if alertErr := providersignal.LogAlert(config.ProjectRoot, alertLevelCritical, alertCategoryAbnormalEndLoop, fmt.Sprintf("%s: %s", turn.effectiveTask, reason)); alertErr != nil {
		logger.Warn("Failed to write abnormal session end alert", "error", alertErr)
	}
	lt.trackers.crash.reset(turn.effectiveTask)
	lt.trackers.spin.reset(turn.effectiveTask)
	return true
}

// clearAbnormalEnd ends the task's streak after a session that finished. Only
// the holder adds to the streak, so the state its prompt was built from shows
// whether there is one.
func (lt *supervisorLifetime) clearAbnormalEnd(turn *supervisorTurn) {
	if turn.effectiveTask == "" {
		return
	}
	if task := turn.stateBefore.FindTask(turn.effectiveTask); task == nil || task.AbnormalEnd == nil {
		return
	}
	if err := ops.ClearAbnormalEnd(lt.bb, lt.config.Authority, lt.config.ProjectRoot, turn.effectiveTask); err != nil {
		GetLogger().Warn("Failed to clear abnormal session end count", "error", err, "task_id", turn.effectiveTask, "agent_id", lt.config.AgentID)
	}
}
