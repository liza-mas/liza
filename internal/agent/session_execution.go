package agent

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/filelock"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/providersignal"
	"github.com/liza-mas/liza/internal/usage"
)

// sessionLaunch records what the launch gate observed for one provider session.
// Backends report a gate refusal differently (ACPX masks it as exit 1), so the
// refusal is recorded here rather than recovered from Run's result.
type sessionLaunch struct {
	startAttempted bool
	launchErr      error
	halted         bool
	// providerAnswered is what the backend's own result showed, before the
	// supervisor's classification maps it to a policy exit code (#114).
	providerAnswered bool
	// abnormalEnd is the backend's AbnormalEnd when nothing else ended the
	// session: a watchdog, deadline or ownership outcome outranks it. It is
	// abnormalEndActiveBudget when the deadline ended an active session.
	abnormalEnd string
	// endedAt is when the backend returned, before any lock was waited for.
	endedAt time.Time
	// crash is set when the provider session failed by itself.
	crash *providersignal.SessionCrash
	// sharedCrash is decided once, when the session is settled: the failure is
	// the provider's fleet's (#185), so it spends none of the task's budgets.
	sharedCrash bool
	// policyRefusal is the backend's PolicyRefusal: the provider answered, and
	// refused the content (ADR-0272).
	policyRefusal string
	// unsettledSubmit says why a refused session's own submit has no known
	// outcome, when its deadline ended it around that submit.
	unsettledSubmit string
	// failure is set when the run shows that the provider could not work.
	failure    providersignal.LaunchFailureCode
	deepTurnID string
}

// gate wraps the checked launch gate: it marks the start attempt no later than
// the provider start itself and keeps the gate's own outcome apart from the
// backend's result.
func (l *sessionLaunch) gate(config SupervisorConfig, taskID string, checked LLMAgentLaunchGate) LLMAgentLaunchGate {
	return func(ctx context.Context, start func() error) error {
		err := checked.launch(ctx, func() error {
			if isDeepReviewRole(config.Role) {
				turnID := newSupervisorRunID()
				if err := ops.BeginDeepReviewTurn(db.For(config.StatePath), config.Authority, taskID, turnID, config.ExecutionTimeout); err != nil {
					return err
				}
				l.deepTurnID = turnID
			}
			l.startAttempted = true
			config.sessionActivity.start(taskID)
			if err := start(); err != nil {
				config.sessionActivity.stop()
				return err
			}
			return nil
		})
		l.halted = errors.Is(err, ops.ErrSystemHalted)
		l.launchErr = err
		return releaseFailedValidation(config, taskID, err)
	}
}

// settle turns a state-lock timeout into a coordination retry. Some backends
// mask gate failures as an exit code, and only contention proven to precede
// the provider start is retryable: a callback that may have started the
// provider must never be replayed.
func (l *sessionLaunch) settle(runErr error) error {
	if l.startAttempted {
		return runErr
	}
	// A backend may mask the refusal as an exit code; the gate's own outcome
	// is the authority, as for a halt.
	if errors.Is(l.launchErr, errLaunchQuotaBlocked) {
		return l.launchErr
	}
	if errors.Is(l.launchErr, ops.ErrDeepReviewBudget) {
		return l.launchErr
	}
	if errors.Is(l.launchErr, ops.ErrDeepReviewTurnPending) {
		return fmt.Errorf("%w: %v", errLaunchContended, l.launchErr)
	}
	if filelock.IsLockErrorType(l.launchErr, filelock.LockErrorTimeout) {
		runErr = l.launchErr
	}
	if filelock.IsLockErrorType(runErr, filelock.LockErrorTimeout) {
		runErr = fmt.Errorf("%w: %w", errLaunchContended, runErr)
	}
	return runErr
}

// agentSession is one provider session prepared by executeAgent: its backend,
// validated environment and gated start.
type agentSession struct {
	config        SupervisorConfig
	agent         LLMAgent
	taskID        string
	runtimeConfig models.Config
	environment   *ops.ValidationSession
	validation    *ops.ValidationPreflight
	launch        *sessionLaunch
}

// executeAgent is executeSession for callers that need only the exit code.
func executeAgent(ctx context.Context, config SupervisorConfig, prompt string, additionalDirs []string, taskID string, runtimeConfig models.Config) (exitCode int, output string, runErr error) {
	exitCode, output, _, runErr = executeSession(ctx, config, prompt, additionalDirs, taskID, runtimeConfig)
	return exitCode, output, runErr
}

// executeSession executes the CLI with timeout. abnormalEnd is set, with a
// non-zero exit code, when the provider exited 0 without finishing the session
// or the session was still active at its execution cap.
func executeSession(ctx context.Context, config SupervisorConfig, prompt string, additionalDirs []string, taskID string, runtimeConfig models.Config) (exitCode int, output, abnormalEnd string, runErr error) {
	return executeLaunch(ctx, config, prompt, additionalDirs, taskID, runtimeConfig, &sessionLaunch{})
}

// executeLaunch is executeSession for a caller that reads what the settled
// session left on launch.
func executeLaunch(ctx context.Context, config SupervisorConfig, prompt string, additionalDirs []string, taskID string, runtimeConfig models.Config, launch *sessionLaunch) (exitCode int, output, abnormalEnd string, runErr error) {
	if config.Interactive && isDeepReviewRole(config.Role) {
		return 0, "", "", fmt.Errorf("deep review requires a supervised execution deadline")
	}
	defer config.sessionActivity.stop()
	defer func() {
		// If the backend did not supply a terminal usage event, retain the
		// missing usage in authoritative state. A prior settlement is a no-op.
		if launch.deepTurnID != "" {
			settleDeepReviewTurn(config, launch.deepTurnID, usage.Record{})
		}
		runErr = launch.settle(runErr)
		recordReviewerLaunch(config, launch.failure, launch.providerAnswered, launch.endedAt)
		if launch.startAttempted {
			settleSharedCrash(config, launch, output)
			settleQuotaProbe(config, launch.providerAnswered, output)
		} else {
			// The gate can refuse a start after it was admitted as the probe.
			releaseAbandonedProbe(config)
		}
	}()

	session, err := prepareAgentSession(ctx, config, taskID, runtimeConfig, launch)
	if err != nil {
		return 0, "", "", err
	}
	// Interactive mode: launch CLI without -p so user can paste the prompt
	if config.Interactive {
		exitCode, output, runErr = session.runInteractive(ctx, additionalDirs)
	} else {
		exitCode, output, runErr = session.runWatched(ctx, prompt, additionalDirs)
	}
	return exitCode, output, launch.abnormalEnd, runErr
}

// prepareAgentSession resolves the backend and validates the session context
// before any provider start.
func prepareAgentSession(ctx context.Context, config SupervisorConfig, taskID string, runtimeConfig models.Config, launch *sessionLaunch) (*agentSession, error) {
	agent, err := resolveLLMAgent(config)
	if err != nil {
		return nil, err
	}
	environment, err := prepareSupervisorSession(config, runtimeConfig)
	if err != nil {
		return nil, err
	}
	// A provider start always probes freshly. Claim-loop failures alone are
	// rate-limited; repaired dependency files need not change the environment.
	environment.ForceCheck = true
	var validation *ops.ValidationPreflight
	if taskID != "" {
		validation, err = ops.PrepareValidationPreflightContext(ctx, config.ProjectRoot, taskID, config.AgentID, "", environment)
		if err != nil {
			if errors.Is(err, ops.ErrSystemHalted) {
				return nil, errLaunchHalted
			}
			return nil, releaseFailedValidation(config, taskID, err)
		}
	} else if environment.PreparationError != nil {
		return nil, environment.PreparationError
	}
	return &agentSession{
		config:        config,
		agent:         agent,
		taskID:        taskID,
		runtimeConfig: runtimeConfig,
		environment:   environment,
		validation:    validation,
		launch:        launch,
	}, nil
}

// eventSink is the usage sink of this session's turn.
func (s *agentSession) eventSink() LLMAgentEventSink {
	return NewUsageEventSink(UsageSinkConfig{
		ProjectRoot:     s.config.ProjectRoot,
		AgentID:         s.config.AgentID,
		Role:            s.config.Role,
		Provider:        s.config.CLIName,
		SessionID:       s.taskID,
		TaskID:          s.taskID,
		SupervisorRunID: supervisorRunID(),
		Settle: func(record usage.Record) {
			if s.launch.deepTurnID != "" {
				settleDeepReviewTurn(s.config, s.launch.deepTurnID, record)
			}
		},
	})
}

func isDeepReviewRole(role string) bool {
	return role == "deep-review-analyst" || role == "deep-review-reviewer"
}

func settleDeepReviewTurn(config SupervisorConfig, turnID string, record usage.Record) {
	if err := ops.SettleDeepReviewTurn(db.For(config.StatePath), turnID, record); err != nil {
		GetLogger().Warn("Deep Review usage settlement failed; pending turn retained", "task_id", record.TaskID, "error", err)
	}
}

func (s *agentSession) launchGate() LLMAgentLaunchGate {
	return s.launch.gate(s.config, s.taskID, newTaskProviderLaunchGate(s.config, s.taskID, s.validation))
}

// runInteractive hands the terminal to the provider; there is no watchdog,
// deadline or output to classify.
func (s *agentSession) runInteractive(ctx context.Context, additionalDirs []string) (int, string, error) {
	fmt.Println("=== INTERACTIVE MODE ===")
	fmt.Println("Paste the prompt from the file above into the CLI session.")
	fmt.Printf("Launching: %s\n", s.config.CLIName)
	exitCode, err := s.agent.RunInteractive(ctx, LLMAgentInteractiveRequest{
		BackendName:    s.config.CLIName,
		AgentID:        s.config.AgentID,
		Generation:     s.config.Authority.Generation,
		TaskID:         s.taskID,
		SessionID:      s.taskID,
		ProfileName:    s.config.ProfileName,
		ProfileVars:    s.config.ProfileVars,
		Model:          s.config.Model,
		ProjectRoot:    s.config.ProjectRoot,
		AdditionalDirs: additionalDirs,
		RuntimeConfig:  s.runtimeConfig,
		EventSink:      s.eventSink(),
		LaunchGate:     s.launchGate(),
		Environment:    s.environment.Environment,
		SessionScope:   s.validation.SessionScope(),
	})
	if s.launch.halted {
		return 0, "", errLaunchHalted
	}
	s.launch.endedAt = time.Now()
	s.observe(sessionRun{result: LLMAgentRunResult{ExitCode: exitCode}, err: err, execCtx: ctx})
	return exitCode, "", err
}

// observe records what the backend's own result says about the provider.
func (s *agentSession) observe(run sessionRun) {
	s.launch.providerAnswered = run.providerAnswered()
	s.launch.policyRefusal = run.policyRefusal()
	s.launch.failure = s.launch.launchFailure(run, s.config.CLIName)
	if run.crashed() {
		s.launch.crash = &providersignal.SessionCrash{
			AgentID: s.config.AgentID, TaskID: s.taskID, ExitCode: run.result.ExitCode,
			Diagnostic: run.lastDiagnostic(), EndedAt: s.launch.endedAt,
		}
	}
}

// sessionRun is a finished backend run and what the watchdogs concluded.
type sessionRun struct {
	result     LLMAgentRunResult
	err        error
	execCtx    context.Context
	progress   executionProgressWatchdogResult
	reviewLost bool
	doerLost   bool
}

// runWatched runs the provider under the execution deadline, the ownership
// watchdog of its role and the progress watchdog, then classifies the result.
// The watchdogs and the deadline outlive the classification, which reads the
// deadline's cause.
func (s *agentSession) runWatched(ctx context.Context, prompt string, additionalDirs []string) (int, string, error) {
	config := s.config
	// Create timeout context for CLI execution
	progress := &progressClock{}
	execCtx, cancelExec := withExecutionDeadline(ctx, config.ExecutionTimeout, s.taskID, sessionInflightSubmit(config, s.taskID), sessionSubmitRunning(config, s.taskID), sessionRecentlyActive(config, progress))
	defer cancelExec()
	ownershipInterval := models.NormalizeHeartbeatInterval(s.runtimeConfig.HeartbeatInterval)
	stopReviewWatchdog, err := startReviewExecutionWatchdog(execCtx, config, s.taskID, ownershipInterval, cancelExec)
	if err != nil {
		return 0, "", err
	}
	defer stopReviewWatchdog()
	stopDoerWatchdog, err := startDoerExecutionWatchdog(execCtx, config, s.taskID, ownershipInterval, cancelExec)
	if err != nil {
		return 0, "", err
	}
	defer stopDoerWatchdog()
	execCtx = withExecutionProgressCallback(execCtx, progress.mark)
	stopWatchdog := startExecutionProgressWatchdog(execCtx, config, s.taskID, progress, cancelExec)
	defer stopWatchdog()

	// Heartbeat is managed by RunSupervisor for the full supervisor lifetime,
	// so we don't start one here.

	// Execute CLI with timeout
	result, runErr := s.agent.Run(execCtx, LLMAgentRunRequest{
		BackendName:    config.CLIName,
		AgentID:        config.AgentID,
		Generation:     config.Authority.Generation,
		TaskID:         s.taskID,
		SessionID:      s.taskID,
		WarmSession:    false,
		ProfileName:    config.ProfileName,
		ProfileVars:    config.ProfileVars,
		Model:          config.Model,
		Prompt:         prompt,
		ProjectRoot:    config.ProjectRoot,
		AdditionalDirs: additionalDirs,
		RuntimeConfig:  s.runtimeConfig,
		EventSink:      s.eventSink(),
		LaunchGate:     s.launchGate(),
		Environment:    s.environment.Environment,
		SessionScope:   s.validation.SessionScope(),
	})
	s.launch.endedAt = time.Now()
	run := sessionRun{result: result, err: runErr, execCtx: execCtx, progress: stopWatchdog()}
	if s.launch.halted {
		return 0, "", errLaunchHalted
	}
	run.reviewLost = stopReviewWatchdog()
	run.doerLost = stopDoerWatchdog()
	s.observe(run)
	return s.classify(run)
}

// providerAnswered reports whether the backend's own result shows that the
// provider answered the turn: no backend error, a normal or graceful-abort
// exit, and no watchdog, deadline, cancellation or ownership loss ending it.
// classify's policy codes are not answers: a session the progress watchdog
// killed is classified 0 to settle its task, not because the provider spoke.
func (r sessionRun) providerAnswered() bool {
	return r.err == nil && !r.stoppedByUs() && answeredExitCode(r.result.ExitCode)
}

// stoppedByUs reports whether a watchdog, deadline, cancellation or ownership
// loss ended the session, whatever its exit code says.
func (r sessionRun) stoppedByUs() bool {
	return r.reviewLost || r.doerLost || r.progress.Blocked || executionTimedOut(r.execCtx) || context.Cause(r.execCtx) != nil
}

// crashed reports whether the provider session failed by itself. A session that
// exited 0 without finishing is not a crash here: its provider answered, and
// the end is charged to its task (#257).
func (r sessionRun) crashed() bool {
	return !r.stoppedByUs() && r.result.AbnormalEnd == "" && !answeredExitCode(r.result.ExitCode)
}

// policyRefusal is the refusal of a session that did not finish its turn. It is
// read with the provider's own exit code, so no code that classify returns can
// drop it.
func (r sessionRun) policyRefusal() string {
	if answeredExitCode(r.result.ExitCode) {
		return ""
	}
	return r.result.PolicyRefusal
}

// lastDiagnostic is what the session printed last about its failure. A backend
// that withholds unclassified output reports it in its masked error.
func (r sessionRun) lastDiagnostic() string {
	if line := providersignal.LastDiagnostic(r.result.Output); line != "" || r.err == nil {
		return line
	}
	return providersignal.LastDiagnostic(r.err.Error())
}

// answeredExitCode reports whether a provider exit code is a finished turn.
func answeredExitCode(exitCode int) bool {
	return exitCode == 0 || exitCode == exitCodeGracefulAbort
}

// classify maps a finished run to the supervisor's exit code, output and error.
// A gate refusal outranks the backend's result, and a coordination outcome
// outranks provider-failure handling.
func (s *agentSession) classify(run sessionRun) (int, string, error) {
	if run.reviewLost || errors.Is(run.err, errReviewOwnershipLost) {
		// Cancellation can surface as an exit code, WaitDelay or a pipe error.
		// Preserve the coordination outcome before provider-failure handling.
		return 0, run.result.Output, errReviewOwnershipLost
	}
	if run.doerLost {
		return 0, run.result.Output, errDoerClaimLost
	}
	if run.progress.Blocked {
		return s.classifyStalled(run)
	}

	// A session held past its timeout for its own submit ends with that
	// submit's task settled, never silently released (D-174).
	if cause := context.Cause(run.execCtx); errors.Is(cause, errInflightSubmitInterrupted) || errors.Is(cause, errSubmitHandbackEnded) {
		if run.policyRefusal() != "" {
			// The hold that follows blocks the task, asks a person and carries this.
			s.launch.unsettledSubmit = submitDeadlineBlockReason(cause)
			return 1, run.result.Output, nil
		}
		return endSessionAfterInflightSubmit(s.config, s.taskID, cause), run.result.Output, nil
	}

	// Check if execution timed out, or its context was cancelled even though
	// Execute returned successfully.
	if errors.Is(run.err, context.DeadlineExceeded) || executionTimedOut(run.execCtx) {
		// A refused session that hung keeps its claim for the hold that follows.
		if isDeepReviewRole(s.config.Role) && run.policyRefusal() == "" {
			reason := "Deep Review execution deadline reached; review evidence and worktree were preserved."
			err := blockTaskFromSupervisor(db.For(s.config.StatePath), s.config.ProjectRoot, s.taskID, s.config.Authority, reason)
			return 0, run.result.Output, err
		}
		if errors.Is(context.Cause(run.execCtx), errActiveBudgetExhausted) {
			GetLogger().Warn("Agent execution budget exhausted while active",
				"agent_id", s.config.AgentID,
				"task_id", s.taskID,
				"timeout", s.config.ExecutionTimeout,
				"cap", activeSessionBudgetFactor*s.config.ExecutionTimeout)
			s.launch.abnormalEnd = abnormalEndActiveBudget
			return 1, run.result.Output, nil
		}
		GetLogger().Error("Agent execution timeout",
			"agent_id", s.config.AgentID,
			"timeout", s.config.ExecutionTimeout,
			"hint", "no recent progress, CLI may be hung, will retry")
		return 1, run.result.Output, nil // Return failure code to trigger retry
	}
	if run.err != nil && run.result.ExitCode != 0 {
		// A provider/CLI failure must reach RunSupervisor's non-zero exit path.
		// Returning it as a Go error exits the supervisor, resets its in-memory
		// loop tracker, and lets auto-repair respawn into the same task session.
		GetLogger().Warn("Agent process failed", "agent_id", s.config.AgentID, "exit_code", run.result.ExitCode, "error", run.err)
		return run.result.ExitCode, run.result.Output, nil
	}

	s.launch.abnormalEnd = run.result.AbnormalEnd
	return run.result.ExitCode, run.result.Output, run.err
}

// classifyStalled settles a session the progress watchdog ended.
func (s *agentSession) classifyStalled(run sessionRun) (int, string, error) {
	config, taskID, logger := s.config, s.taskID, GetLogger()
	// A session the provider ended (quota, outage) looks stalled when a
	// background job keeps the CLI alive. That is a provider failure, not
	// a stalled task: the non-zero exit sends it down the supervisor's
	// provider-failure path with the claim still held (D-101). So does a
	// session the provider refused, whose task is then held for a person.
	if run.policyRefusal() != "" || providerEndedSession(run.result.Output, config.CLIName) {
		logger.Warn("Execution progress timeout after the provider ended the session; handling it as a provider failure",
			"agent_id", config.AgentID,
			"task_id", taskID)
		return 1, run.result.Output, nil
	}
	if blockErr := blockTaskFromSupervisor(db.For(config.StatePath), config.ProjectRoot, taskID, config.Authority, run.progress.Reason); blockErr != nil {
		logger.Warn("Failed to block task from execution watchdog", "error", blockErr, "task_id", taskID)
	}
	logger.Error("Agent execution stopped after stale progress",
		"agent_id", config.AgentID,
		"task_id", taskID,
		"reason", run.progress.Reason)
	return 0, run.result.Output, nil
}

// settleSharedCrash tells the provider's crash evidence how this start ended
// (#185). A failure some classifier recognises keeps its own path, and a policy
// refusal is about the content, not the provider. It runs
// before settleQuotaProbe: a probe that failed as the block's sessions did
// renews the block and is then settled.
func settleSharedCrash(config SupervisorConfig, launch *sessionLaunch, output string) {
	var err error
	switch {
	case launch.providerAnswered:
		err = providersignal.RecordSessionAnswer(config.ProjectRoot, config.CLIName, config.AgentID, launch.endedAt)
	case launch.crash != nil && launch.policyRefusal == "" && !providerEndedSession(output, config.CLIName) && !refusedForSize(config.CLIName, output, launch.crash.Diagnostic):
		launch.sharedCrash, err = providersignal.RecordSessionCrash(config.ProjectRoot, config.CLIName, *launch.crash)
	}
	if err != nil {
		GetLogger().Warn("Failed to record how the provider session ended", "error", err, "agent_id", config.AgentID, "provider", config.CLIName)
	}
}

// refusedForSize reports whether a crashed session was refused for its size,
// before or after it worked: either way the task is too big, not the provider
// down. A backend that withholds its output names the refusal in its diagnostic.
func refusedForSize(cliName, output, diagnostic string) bool {
	return providersignal.DetectPromptTooLarge(output, cliName) != "" ||
		providersignal.DetectPromptTooLarge(diagnostic, cliName) != ""
}

// releaseAbandonedProbe frees the recovery probe this agent holds while no
// provider session runs for it: its start was refused after the admission, or
// an earlier cleanup failed. The lease lasts as long as this process, so the
// agent would otherwise wait for itself, and its peers for it. Another agent's
// probe is not touched.
func releaseAbandonedProbe(config SupervisorConfig) {
	if err := providersignal.ResolveQuotaProbe(config.ProjectRoot, config.CLIName, config.AgentID, providersignal.QuotaProbeAbandoned); err != nil {
		GetLogger().Warn("Failed to release an abandoned recovery probe, retrying at the next supervisor pass", "error", err, "agent_id", config.AgentID, "provider", config.CLIName)
	}
}

// settleQuotaProbe settles the recovery probe this start held, if any (#114).
// Only a provider answer, as the backend reported it, proves recovery.
// Renewed exhaustion is left to the crash path, whose raise re-blocks the
// provider before it drops this agent's probe. Anything else frees the probe
// for the next attempt. It is a no-op for a start that held no probe.
func settleQuotaProbe(config SupervisorConfig, providerAnswered bool, output string) {
	if providersignal.DetectQuotaExhaustion(output, config.CLIName) != nil {
		return
	}
	outcome := providersignal.QuotaProbeInconclusive
	if providerAnswered {
		outcome = providersignal.QuotaProbeRecovered
	}
	if err := providersignal.ResolveQuotaProbe(config.ProjectRoot, config.CLIName, config.AgentID, outcome); err != nil {
		GetLogger().Warn("Failed to settle quota recovery probe", "error", err, "agent_id", config.AgentID, "provider", config.CLIName)
	}
}
