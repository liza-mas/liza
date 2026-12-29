package agent

import (
	"errors"
	"fmt"
	"time"

	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/providersignal"
)

const (
	// exitCodeGracefulAbort is the provider exit code that asks the
	// supervisor to restart the task (exit-42 restart policy).
	exitCodeGracefulAbort = 42
	// restartTrackerFailureDelay paces the retry when the exit-42 tracker
	// cannot record the restart.
	restartTrackerFailureDelay = 2 * time.Second
)

// executeTurn runs the provider session. A start the halt, a lost review claim
// or lock contention refused, or a session ended because its doer claim was
// lost, is no completed turn: the claim is released
// without charging any loop budget. Otherwise it records the exit code and
// output on the turn.
func (lt *supervisorLifetime) executeTurn(turn *supervisorTurn) (loopFlow, error) {
	config := lt.config
	launch := &sessionLaunch{}
	exitCode, output, abnormalEnd, err := executeLaunch(lt.supervisorCtx, config, turn.prompt, nil, turn.effectiveTask, turn.stateBefore.Config, launch)
	lt.recordPolicyRefusal(turn, launch)
	if errors.Is(err, ops.ErrDeepReviewBudget) {
		if _, pauseErr := ops.Pause(config.ProjectRoot, err.Error(), config.AgentID); pauseErr != nil {
			return flowExit, errors.Join(err, pauseErr)
		}
		return lt.releaseUnstarted(turn, true, false)
	}
	if errors.Is(err, errLaunchQuotaBlocked) {
		// The next loop-top check stops the supervisor, or makes it wait, while
		// the block or another agent's recovery probe holds.
		GetLogger().Info("Provider start refused by quota lifecycle, releasing turn", "agent_id", config.AgentID, "task_id", turn.effectiveTask, "reason", err)
		return lt.releaseUnstarted(turn, false, true)
	}
	if errors.Is(err, errDoerClaimLost) {
		GetLogger().Info("Doer claim lost, checking for more work", "agent_id", config.AgentID, "task_id", turn.effectiveTask)
		return lt.releaseUncompleted(turn, func() error { return resetAgentAfterExit(lt.bb, config.Authority, config.ProjectRoot) })
	}
	if halted := errors.Is(err, errLaunchHalted); halted || errors.Is(err, errReviewOwnershipLost) || errors.Is(err, errLaunchContended) {
		return lt.releaseUnstarted(turn, halted, errors.Is(err, errLaunchContended))
	}
	// Drain before ownership reset; cancellation retains pending verdicts.
	if lt.supervisorCtx.Err() == nil {
		if replayErr := ops.ReplayPendingVerdicts(lt.supervisorCtx, config.ProjectRoot, config.AgentID); replayErr != nil {
			err = errors.Join(err, fmt.Errorf("replay reached verdicts after provider exit: %w", replayErr))
		}
	}
	if err != nil {
		if hbErr := lt.checkHeartbeat(); hbErr != nil {
			return flowExit, errors.Join(err, hbErr)
		}
		return flowExit, fmt.Errorf("agent execution error: %w", err)
	}
	// Preserve completed-turn bookkeeping when cancellation ends the loop.
	if lt.supervisorCtx.Err() != nil {
		lt.switchToCleanupBlackboard()
	}
	turn.exitCode, turn.output, turn.abnormalEnd, turn.sharedCrash = exitCode, output, abnormalEnd, launch.sharedCrash
	return flowProceed, nil
}

func (lt *supervisorLifetime) releaseUnstarted(turn *supervisorTurn, halted, contended bool) (loopFlow, error) {
	return lt.releaseUncompleted(turn, func() error {
		return releaseUnstartedTurn(lt.bb, lt.config, turn.effectiveTask, halted, contended)
	})
}

// releaseUncompleted releases a turn that is no completed one, charging none of
// its task's loop budgets, and paces the next claim. Work its provider refused
// is settled first.
func (lt *supervisorLifetime) releaseUncompleted(turn *supervisorTurn, release func() error) (loopFlow, error) {
	if _, err := lt.holdPolicyRefusal(turn); err != nil {
		return flowExit, err
	}
	if releaseErr := release(); releaseErr != nil {
		if ops.IsAgentAuthorityError(releaseErr) {
			return flowExit, nil
		}
		return flowExit, releaseErr
	}
	trackers := &lt.trackers
	trackers.spin.refund(spinKey(turn.effectiveTask))
	trackers.crash.reset(turn.effectiveTask)
	trackers.exit42.reset(turn.taskID)
	trackers.runtimeFailure.reset(turn.effectiveTask)
	// Pace repeated claim/launch disagreement; a halt then parks at the gate.
	if err := lt.waitForDelay(lt.pollInterval); err != nil {
		return flowExit, err
	}
	return flowContinue, nil
}

// completeTurn applies the completed-turn policy: work the provider refused is
// held for a person; an observed runtime failure retries; otherwise a prompt
// refused for its size blocks its task, an abnormal end is charged to it and
// quota WIP is committed, all before the release, the release is witnessed, the
// provider audit runs and, unless the provider refused, the exit code selects
// the restart policy.
func (lt *supervisorLifetime) completeTurn(turn *supervisorTurn) (loopFlow, error) {
	config := lt.config
	trackers := &lt.trackers
	policyRefused, err := lt.holdPolicyRefusal(turn)
	if err != nil {
		return flowExit, err // Not released: the exit settles the refusal first.
	}
	if answeredExitCode(turn.exitCode) {
		lt.clearAbnormalEnd(turn)
	}
	if turn.exitCode == 0 && turn.effectiveTask != "" && !policyRefused {
		if failure := detectObservedRuntimeFailure(turn.output); failure != nil {
			handleObservedRuntimeFailureRetry(lt.bb, config, turn.effectiveTask, turn.stateBefore.Config, *failure, trackers.runtimeFailure, trackers.spin)
			if err := resetAgentAfterExit(lt.bb, config.Authority, config.ProjectRoot); err != nil {
				GetLogger().Warn("Failed to reset agent status after runtime failure", "error", err, "agent_id", config.AgentID)
			}
			trackers.exit42.reset(turn.taskID)
			trackers.crash.reset(turn.effectiveTask)
			trackers.consecutiveCrashes = 0
			return flowContinue, nil
		}
	}

	refused := policyRefused || lt.blockRefusedPrompt(turn)
	charged := !refused && lt.chargeAbnormalEnd(turn)
	commitQuotaTerminationWIP(lt.supervisorCtx, config, turn.exitCode, turn.effectiveTask, turn.output)
	// Reset runtime status after CLI exits, but preserve explicit command-driven
	// states such as WAITING and HANDOFF. The loop blocks below act after
	// this release, so they may only block the continuation it left.
	released, err := releaseAgentAfterExit(lt.bb, config.Authority, config.ProjectRoot)
	if err != nil {
		GetLogger().Warn("Failed to reset agent status after exit", "error", err, "agent_id", config.AgentID)
	}
	turn.released = released

	if _, auditErr := handleProviderAuditDegraded(lt.bb, config, turn.effectiveTask, turn.output); auditErr != nil {
		return flowExit, auditErr
	}
	if refused {
		trackers.exit42.reset(turn.taskID)
		trackers.crash.reset(turn.effectiveTask)
		trackers.runtimeFailure.reset(turn.effectiveTask)
		trackers.spin.reset(spinKey(turn.effectiveTask))
		trackers.consecutiveCrashes = 0
		// The hold is about the content. A quota or an outage in the same
		// session is about the provider, and still stops its agents.
		if policyRefused && handleClassifiedProviderCrash(config, turn.output) {
			return flowExit, nil
		}
		return flowContinue, nil
	}

	switch turn.exitCode {
	case 0:
		lt.finishSuccessfulTurn(turn)
		return flowContinue, nil
	case exitCodeGracefulAbort:
		return lt.restartAfterGracefulAbort(turn)
	default:
		return lt.recoverFromCrash(turn, charged)
	}
}

// blockRefusedPrompt blocks the turn's task when the provider refused its
// prompt for its size, and reports whether it did. The same prompt is refused
// every time, so one refusal is enough. The claim is still held here: the task
// goes from held to BLOCKED, and no peer can claim it and start the same prompt
// in between. A block that fails leaves the turn to the crash policy.
func (lt *supervisorLifetime) blockRefusedPrompt(turn *supervisorTurn) bool {
	config := lt.config
	if answeredExitCode(turn.exitCode) {
		return false
	}
	refusal := detectPromptRefusal(config.CLIName, turn.output)
	if refusal == "" {
		return false
	}
	reason := fmt.Sprintf("%s refused the prompt for its size (%d characters; the limit applied before launch is %d): %s. Not retried: the same prompt is refused every time. Largest contributors: %s. Next step: split the work, or shorten the documents behind these sections",
		config.CLIName, promptCharacters(turn.prompt), promptCharacterLimit, refusal, contributionList(promptSections(turn.prompt)))
	GetLogger().Error("Provider refused the prompt for its size", "task_id", turn.effectiveTask, "agent_id", config.AgentID, "characters", promptCharacters(turn.prompt), "message", refusal)
	if alertErr := providersignal.LogAlert(config.ProjectRoot, alertLevelCritical, alertCategoryPromptTooLarge, fmt.Sprintf("%s: %s", config.AgentID, reason)); alertErr != nil {
		GetLogger().Warn("Failed to write prompt-size alert", "error", alertErr)
	}
	if turn.effectiveTask == "" {
		return false
	}
	if err := blockTaskFromSupervisor(lt.bb, config.ProjectRoot, turn.effectiveTask, config.Authority, reason); err != nil {
		GetLogger().Warn("Failed to block task from supervisor", "error", err, "task_id", turn.effectiveTask)
		return false
	}
	return true
}

// detectPromptRefusal returns the provider's message when the output of a
// failed run shows it refused the prompt for its size. A session that answered
// or used a tool accepted its prompt: the same message then means the
// conversation outgrew the context window, which a new session may not reproduce.
func detectPromptRefusal(cliName, output string) string {
	refusal := providersignal.DetectPromptTooLarge(output, cliName)
	if refusal != "" && sessionAnswered(cliName, output) {
		return ""
	}
	return refusal
}

func (lt *supervisorLifetime) finishSuccessfulTurn(turn *supervisorTurn) {
	config := lt.config
	trackers := &lt.trackers
	if turn.effectiveTask != "" {
		trackers.runtimeFailure.reset(turn.effectiveTask)
	}

	if !preserveClaimForBackgroundJob(lt.bb, config, turn.effectiveTask, turn.stateBefore.Config, turn.output, turn.released, trackers.backgroundTask, trackers.spin) {
		GetLogger().Info("Agent completed, checking for more work")
		if err := lt.strategy.PostExecution(lt.bb, config, turn.taskID, turn.claimedTaskID, turn.stateBefore); err != nil {
			GetLogger().Warn("Post-execution error", "error", err)
		}
	}
	trackers.exit42.reset(turn.taskID)
	trackers.crash.reset(turn.effectiveTask)
	trackers.consecutiveCrashes = 0
}

// restartAfterGracefulAbort charges the exit-42 restart budget and paces the
// restart, or leaves the task blocked once the budget is spent.
func (lt *supervisorLifetime) restartAfterGracefulAbort(turn *supervisorTurn) (loopFlow, error) {
	config := lt.config
	trackers := &lt.trackers
	trackers.consecutiveCrashes = 0
	restartTaskID := turn.exit42TaskID()
	trackers.runtimeFailure.reset(restartTaskID)

	outcome, trackErr := trackers.exit42.Handle(lt.bb, config.ProjectRoot, config.Role, restartTaskID, config.Authority)
	if trackErr != nil {
		GetLogger().Warn("Exit-42 tracker failed, using default retry delay",
			"error", trackErr,
			"task_id", restartTaskID)
		return lt.pace(restartTrackerFailureDelay)
	}

	if outcome.BlockedTask {
		GetLogger().Warn("Task transitioned to BLOCKED after repeated exit 42 restarts",
			"task_id", restartTaskID,
			"restart_count", outcome.RestartCount)
		return flowContinue, nil
	}

	GetLogger().Info("Agent aborted gracefully, restarting",
		"exit_code", exitCodeGracefulAbort,
		"task_id", restartTaskID,
		"restart_count", outcome.RestartCount,
		"delay_seconds", int(outcome.Delay/time.Second))
	return lt.pace(outcome.Delay)
}

// pace waits out a restart delay, then ends the iteration.
func (lt *supervisorLifetime) pace(delay time.Duration) (loopFlow, error) {
	if err := lt.waitForDelay(delay); err != nil {
		return flowExit, err
	}
	return flowContinue, nil
}

// recoverFromCrash handles a non-zero, non-42 exit: a provider-scoped failure
// stops the supervisor, anything else backs off and, past the per-task crash
// threshold without progress, blocks the task. An end already charged to the
// task has its own limit and is only paced here, as is a crash shared by the
// provider's fleet, which also gives back the spinning charge of its launch. A
// session still active at its execution cap is no crash: it restarts after the
// base delay.
func (lt *supervisorLifetime) recoverFromCrash(turn *supervisorTurn, charged bool) (loopFlow, error) {
	config := lt.config
	trackers := &lt.trackers
	trackers.exit42.reset(turn.taskID)
	trackers.runtimeFailure.reset(turn.effectiveTask)

	// Check if crash was caused by a provider-scoped failure.
	if handleClassifiedProviderCrash(config, turn.output) {
		return flowExit, nil
	}
	if turn.activeBudgetExhausted() {
		GetLogger().Info("Restarting after a session that used its whole execution budget",
			"task_id", turn.effectiveTask,
			"delay_seconds", int(crashRestartBaseDelay/time.Second))
		return lt.pace(crashRestartBaseDelay)
	}
	trackers.consecutiveCrashes++
	delay := crashRestartDelay(trackers.consecutiveCrashes)

	if turn.sharedCrash {
		trackers.spin.refund(spinKey(turn.effectiveTask))
		GetLogger().Error("Agent crashed as other agents of its provider did, not charged to its task",
			"exit_code", turn.exitCode,
			"task_id", turn.effectiveTask,
			"provider", config.CLIName,
			"delay_seconds", int(delay/time.Second))
		return lt.pace(delay)
	}

	// Track crash restarts per task.
	if turn.effectiveTask != "" && !charged && lt.crashLoopBlocked(turn) {
		// Blocking the task does not clear a failure shared by
		// every task; pace the next claim as any other crash.
		return lt.pace(delay)
	}

	GetLogger().Error("Agent crashed, restarting",
		"exit_code", turn.exitCode,
		"consecutive_crashes", trackers.consecutiveCrashes,
		"delay_seconds", int(delay/time.Second))
	return lt.pace(delay)
}

// crashLoopBlocked charges one crash to the task and, past the threshold
// without progress, alerts and blocks the continuation the release left.
func (lt *supervisorLifetime) crashLoopBlocked(turn *supervisorTurn) bool {
	config := lt.config
	taskID := turn.effectiveTask
	var sig string
	if s, rErr := lt.bb.ReadSnapshot(); rErr == nil {
		if task := s.FindTask(taskID); task != nil {
			sig = exit42TaskProgressSignature(task)
		}
	}
	crashCount := lt.trackers.crash.Increment(taskID, sig)
	crashThreshold := effectiveCrashRestartThreshold(turn.stateBefore.Config)
	if crashCount <= crashThreshold {
		return false
	}
	reason := fmt.Sprintf("crash restart loop detected: %d consecutive crashes for task %s without progress (threshold=%d, last exit code=%d)",
		crashCount, taskID, crashThreshold, turn.exitCode)
	GetLogger().Error("Crash restart loop detected, blocking task",
		"task_id", taskID,
		"agent_id", config.AgentID,
		"crash_count", crashCount,
		"exit_code", turn.exitCode)
	if alertErr := providersignal.LogAlert(config.ProjectRoot, alertLevelCritical, alertCategoryCrashRestartLoop, reason); alertErr != nil {
		GetLogger().Warn("Failed to write crash alert", "error", alertErr)
	}
	if blockErr := blockReleasedTaskFromSupervisor(lt.bb, config.ProjectRoot, taskID, config.Authority, turn.released, reason); blockErr != nil {
		GetLogger().Warn("Failed to block task from supervisor", "error", blockErr, "task_id", taskID)
	}
	lt.trackers.crash.reset(taskID)
	return true
}
