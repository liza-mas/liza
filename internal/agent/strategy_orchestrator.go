package agent

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/pipeline"
	"github.com/liza-mas/liza/internal/prompts"
	"github.com/liza-mas/liza/internal/providersignal"
)

// orchestratorStrategy handles the orchestrator role.
type orchestratorStrategy struct {
	wake             *OrchestratorWakeResult // selection for this invocation only
	resolver         *pipeline.Resolver      // pipeline resolver for context sections
	executionTimeout time.Duration           // from YAML; 0 = use type default
	yamlPollSec      int                     // from YAML; 0 = use type default
	yamlMaxWaitSec   int                     // from YAML; 0 = use type default

	// Blocker material left by the last unresolved BLOCKED_TASKS turn, and the
	// one already alerted; process memory, so a restart forgets them.
	unresolvedBlocked string
	alertedBlocked    string

	// autoTransitionsTriedAt is when the wait last ran a pending auto transition.
	autoTransitionsTriedAt time.Time
}

var (
	orchestratorWaitForWorkDetector = DetectOrchestratorWakeTriggersForProject
	// orchestratorStartDeferredValidation retries a pending deferred-validation
	// batch while integration waits on it; a variable so tests can observe it.
	orchestratorStartDeferredValidation = ops.StartDeferredValidationIfDue
	// orchestratorPreExecutionHook runs at the end of PreExecution, inside the
	// window the supervisor re-reads state in before RevalidateWake. Production
	// leaves it nil. It exists because the pre-loop gates (handleQuotaSignal,
	// handleProviderUnavailableSignal and awaitRoleGate for pause and
	// checkpoint) run before wake selection, so a
	// condition seeded up front never reaches RevalidateWake: appearing inside
	// this window is the only way to exercise cancellation after selection.
	orchestratorPreExecutionHook func() error
)

const defaultOrchestratorTimeout = 4 * time.Hour

// orchestratorProgressSignature returns a string capturing the state dimensions
// the orchestrator is expected to change. Includes sprint metadata, task-status
// distribution, and discovery count so that legitimate progress like resolving
// blocked tasks, superseding exhausted tasks, or triaging discoveries is
// recognized as a signature change and resets the spinning counter.
func orchestratorProgressSignature(state *models.State) string {
	// Task-status distribution: count tasks per status so any status
	// transition (block→ready, ready→superseded, etc.) changes the signature.
	statusCounts := make(map[models.TaskStatus]int)
	for i := range state.Tasks {
		statusCounts[state.Tasks[i].Status]++
	}
	// Sort keys for deterministic output.
	keys := make([]string, 0, len(statusCounts))
	for k := range statusCounts {
		keys = append(keys, string(k))
	}
	sort.Strings(keys)
	var dist strings.Builder
	for _, k := range keys {
		if dist.Len() > 0 {
			dist.WriteByte(',')
		}
		fmt.Fprintf(&dist, "%s=%d", k, statusCounts[models.TaskStatus(k)])
	}

	// Unconverted immediate discovery count — changes when orchestrator triages.
	immediateDisc := 0
	for _, d := range state.Discovered {
		if d.Urgency == models.DiscoveryUrgencyImmediate && d.ConvertedToTask == nil {
			immediateDisc++
		}
	}

	return fmt.Sprintf("sprint:%s:%d:planned:%d:dist:%s:disc:%d",
		state.Sprint.Status, state.Sprint.Number,
		len(state.Sprint.Scope.Planned), dist.String(), immediateDisc)
}

func (s *orchestratorStrategy) DefaultTimeout() time.Duration {
	if s.executionTimeout > 0 {
		return s.executionTimeout
	}
	return defaultOrchestratorTimeout
}

func (s *orchestratorStrategy) WaitConfig(state *models.State) (pollInterval, maxWait time.Duration) {
	poll := nonZeroOr(state.Config.OrchestratorPollInterval, nonZeroOr(s.yamlPollSec, models.DefaultOrchestratorPollInterval))
	max := nonZeroOr(state.Config.OrchestratorMaxWait, nonZeroOr(s.yamlMaxWaitSec, models.DefaultOrchestratorMaxWait))
	return time.Duration(poll) * time.Second, time.Duration(max) * time.Second
}

func (s *orchestratorStrategy) PreWork(ctx context.Context, bb *db.Blackboard, config SupervisorConfig) (bool, error) {
	logger := GetLogger()

	state, err := bb.ReadSnapshot()
	if err != nil {
		logger.Warn("Failed to read state for transition check", "error", err)
		return false, nil
	}
	if ops.HasStateLockHoldCandidates(state) {
		if _, err := ops.RecoverStateLockHolds(ctx, bb, config.ProjectRoot, config.Authority); err != nil {
			return false, fmt.Errorf("recover state lock holds: %w", err)
		}
		state, err = bb.ReadSnapshot()
		if err != nil {
			return false, err
		}
	}

	// Gate: checkpoint was for a pipeline transition AND sprint has been resumed.
	// The checkpoint trigger rules out manual/sprint-complete checkpoints.
	// status == IN_PROGRESS means the human reviewed and resumed.
	if state.Sprint.Status != models.SprintStatusInProgress ||
		!models.IsTransitionCheckpointTrigger(state.Sprint.CheckpointTrigger) {
		return false, nil
	}

	detCtx, detErr := ops.LoadDetectionContext(config.ProjectRoot)
	if detErr != nil {
		logger.Warn("Failed to load detection context", "error", detErr)
		return false, nil
	}

	planningReady := countMergedPlanningTasksWithOutput(state, detCtx.PlanHandoff) > 0
	m2oReady := countReadyManyToOneCohorts(state, detCtx.ManyToOneTransitions) > 0
	if planningReady || m2oReady {
		if err := handleAvailableTransitions(config.ProjectRoot); err != nil {
			logger.Warn("Transition handler error", "error", err)
		}
	}

	// Clear trigger even if transitions failed — the human approved, so don't
	// re-checkpoint. Transition errors are logged; retry is manual.
	if err := ops.ClearResumedTransitionCheckpoint(bb, config.Authority, state.Sprint); err != nil {
		return false, fmt.Errorf("clear checkpoint trigger: %w", err)
	}

	return false, nil
}

func (s *orchestratorStrategy) WaitForWork(ctx context.Context, bb *db.Blackboard, config SupervisorConfig, pollInterval, maxWait time.Duration) (bool, error) {
	s.wake = nil
	detCtx, detErr := ops.LoadDetectionContext(config.ProjectRoot)
	var pipelineTerminals []models.TaskStatus
	var planningPairs map[string]bool
	var m2oTransitions []ops.ManyToOneTransitionInfo
	if detErr == nil {
		pipelineTerminals = detCtx.SprintTerminals
		planningPairs = detCtx.PlanningPairs
		m2oTransitions = detCtx.ManyToOneTransitions
	}

	return waitForWorkEventDriven(ctx, bb, config.ProjectRoot, pollInterval, maxWait,
		func(state *models.State) (bool, string) {
			if ops.HasStateLockHoldCandidates(state) {
				if _, err := ops.RecoverStateLockHolds(ctx, bb, config.ProjectRoot, config.Authority); err != nil {
					logger := GetLogger()
					logger.Warn("State lock hold recovery refused", "error", err)
					return false, ""
				}
				// Recovery may have changed BLOCKED to claimable or recorded a
				// refusal. Wake selection must not use the preceding snapshot.
				fresh, err := bb.ReadSnapshot()
				if err != nil {
					return false, ""
				}
				state = fresh
			}
			if detErr == nil {
				state = s.retryPendingAutoTransitions(bb, config.ProjectRoot, state, detCtx.PlanHandoff, pollInterval)
			}
			// This closure is the orchestrator's only look at fresh state
			// while it waits, and a checkpoint suppresses the wake triggers
			// below — so without this the wait runs to timeout and the
			// supervisor exits having never observed the checkpoint.
			maybeEmitCheckpointSummary(ctx, bb, config.ProjectRoot, "orchestrator", state)

			result := orchestratorWaitForWorkDetector(config.ProjectRoot, state, pipelineTerminals, planningPairs, m2oTransitions)
			if result.ShouldWake() {
				s.wake = &result
				return true, fmt.Sprintf("Orchestrator wake trigger: %s (count: %d)", result.Trigger, result.Count)
			}
			if result.Trigger == WakeTriggerIntegrationWaiting && result.Integration.DeferredValidationRequested {
				// A stable wait never wakes the orchestrator, so its poll is
				// what retries a failed launch or an aborted or infra-failed
				// batch at unchanged HEAD, within the per-commit attempt cap
				// (ADR-0204). The wait may be on the batch itself or on a
				// global analysis it runs alongside (D-230). A live runner or
				// a halt makes it a no-op.
				if _, err := orchestratorStartDeferredValidation(config.ProjectRoot); err != nil {
					GetLogger().Warn("Deferred validation not started", "error", err)
				}
			}
			if result.Trigger != WakeTriggerNone {
				return false, fmt.Sprintf("Orchestrator stable integration outcome: %s (%s)", result.Trigger, result.Integration.ReasonCode)
			}
			return false, ""
		}, nil)
}

// retryPendingAutoTransitions expands sources whose auto transition no reviewer
// ran, so a wait without reviewers does not hold the sprint open for them. It
// returns the state to detect work on. The gate seen here is only a hint;
// RetryAutoTransitions judges it again under the lock. A refused attempt still
// writes its attempt stamp, which re-evaluates this wait, so the interval is
// what bounds the retry.
func (s *orchestratorStrategy) retryPendingAutoTransitions(bb *db.Blackboard, projectRoot string, state *models.State, handoff ops.PlanHandoffDomain, interval time.Duration) *models.State {
	if state.Sprint.Status != models.SprintStatusInProgress || RolePauseReason(state, "orchestrator") != "" ||
		!handoff.HasPendingAutoHandoff(state) || time.Since(s.autoTransitionsTriedAt) < interval {
		return state
	}
	s.autoTransitionsTriedAt = time.Now()
	report, err := ops.RetryAutoTransitions(projectRoot)
	switch {
	case errors.Is(err, ops.ErrAutoTransitionsGated):
		GetLogger().Debug("Pending auto transitions not run", "reason", err)
	case err != nil:
		GetLogger().Warn("Pending auto transitions failed", "error", err)
	default:
		logAutoTransitions(report)
	}
	fresh, err := bb.ReadSnapshot()
	if err != nil {
		return state
	}
	return fresh
}

func (s *orchestratorStrategy) ClaimTask(_ SupervisorConfig, _ *db.Blackboard) (string, string, error) {
	return "", "", nil
}

func (s *orchestratorStrategy) PreExecution(bb *db.Blackboard, config SupervisorConfig) error {
	if err := ops.EnterOrchestration(bb, config.Authority); err != nil {
		return err
	}
	if orchestratorPreExecutionHook != nil {
		return orchestratorPreExecutionHook()
	}
	return nil
}

func (s *orchestratorStrategy) BuildPrompt(state *models.State, config SupervisorConfig, _ string) (string, error) {
	return buildOrchestratorPromptForWake(state, config, s.resolver, s.wake)
}

// RevalidateWake runs after pre-execution and the state re-read, before the
// prompt build and any turn/spin accounting. Gate
// effects remain owned by the supervisor loop; cancellation just returns there.
func (s *orchestratorStrategy) RevalidateWake(ctx context.Context, bb *db.Blackboard, state *models.State, config SupervisorConfig) (launch bool, err error) {
	defer func() {
		if !launch {
			err = errors.Join(err, resetAgentAfterExit(bb, config.Authority, config.ProjectRoot))
		}
	}()
	selected := OrchestratorWakeResult{Trigger: WakeTriggerNone}
	if s.wake != nil {
		selected = *s.wake
	}
	s.wake = nil
	det, err := ops.LoadDetectionContext(config.ProjectRoot)
	if err != nil {
		GetLogger().Warn("Failed to load detection context", "error", err)
		det = &ops.PipelineDetectionContext{}
	}
	var projection *prompts.EffectiveIntegrationCompletion
	result, fresh := revalidateOrchestratorWake(state, selected, det.SprintTerminals, det.PlanningPairs, det.PlanHandoff, det.ManyToOneTransitions, func() prompts.EffectiveIntegrationCompletion {
		if projection == nil {
			decision, evaluationErr := ops.EvaluateLiveIntegrationProgress(state, config.ProjectRoot)
			value := prompts.ProjectEffectiveIntegrationCompletion(decision, nil, evaluationErr)
			projection = &value
		}
		return *projection
	})
	stopped, _ := isSystemStopped(state)
	if ctx.Err() != nil || stopped || RolePauseReason(state, "orchestrator") != "" ||
		providersignal.CheckProviderUnavailableSignal(config.ProjectRoot, config.CLIName, providerKeysOfConfig(state.Config)) || providersignal.CheckQuotaSignal(config.ProjectRoot, config.CLIName) || !result.ShouldWake() {
		GetLogger().Info("Skipping orchestrator launch after revalidation", "selected_trigger", selected.Trigger, "fresh_trigger", fresh.Trigger)
		return false, nil
	}
	s.wake = &result
	return true, nil
}

func (s *orchestratorStrategy) PostExecution(bb *db.Blackboard, config SupervisorConfig, _, _ string, stateBefore *models.State) error {
	defer func() { s.wake = nil }()
	detCtx, detErr := ops.LoadDetectionContext(config.ProjectRoot)
	var pipelineTerminals []models.TaskStatus
	var planningPairs map[string]bool
	var m2oTransitions []ops.ManyToOneTransitionInfo
	if detErr != nil {
		GetLogger().Warn("Failed to load detection context", "error", detErr)
	} else {
		pipelineTerminals = detCtx.SprintTerminals
		planningPairs = detCtx.PlanningPairs
		m2oTransitions = detCtx.ManyToOneTransitions
	}
	var result OrchestratorWakeResult
	if s.wake != nil {
		result = *s.wake
	} else {
		// Snapshot-only callers have no live invocation to retain.
		result = DetectOrchestratorWakeTriggersForProject(config.ProjectRoot, stateBefore, pipelineTerminals, planningPairs, m2oTransitions)
	}

	// A HUMAN_NOTE turn rendered every pre-turn note. Any other turn consumed only the notes whose
	// target it assessed: the blocked-task instructions read human_notes before
	// recording an assessment, so re-rendering those as fresh requests would
	// execute them twice. Only notes that existed when the prompt was built
	// qualify. A turn that exits non-zero never reaches here and the notes
	// wake the orchestrator again.
	if ops.CountUnseenHumanNotes(stateBefore) > 0 {
		trigger := result.Trigger
		stamped, err := ops.ConsumeRenderedHumanNotes(bb, config.Authority, stateBefore, len(stateBefore.HumanNotes), trigger == WakeTriggerHumanNote)
		if err != nil {
			GetLogger().Warn("Failed to mark operator notes as seen", "error", err)
		} else if stamped > 0 {
			GetLogger().Info("Marked operator notes as seen by orchestrator", "count", stamped, "trigger", trigger)
		}
	}
	if result.Trigger == WakeTriggerDecompositionConcern {
		var pr models.PipelineResolver
		if detCtx != nil {
			pr = detCtx.PlanHandoff.Resolver()
		}
		if err := ops.ConsumeConcernAttention(config.ProjectRoot, bb, config.Authority, result.Concerns, pr); err != nil {
			GetLogger().Warn("Failed to record decomposition concern attention", "error", err)
		}
	}

	if err := verifyOrchestratorWakeChanges(bb, stateBefore, result); err != nil {
		GetLogger().Warn("Orchestrator state verification failed",
			"error", err,
			"hint", "Agent may not have executed required commands - attempting self-heal")

		// An undecided plan is recorded so the unchanged plan does not re-wake
		// (D-49); a checkpoint cannot expand it, so self-heal only checkpoints
		// admissible plans the turn left behind.
		var undecided *undecidedPlansError
		heal := true
		if errors.As(err, &undecided) {
			recordUndecidedPlans(bb, config, stateBefore, undecided.Plans)
			heal = undecided.CheckpointMissing
		}

		// Self-healing: for mechanical checkpoint operations, perform the
		// expected state change directly instead of relying on the LLM.
		// This breaks the re-wake loop where the orchestrator keeps
		// executing without calling sprint_checkpoint.
		if !heal {
			GetLogger().Info("Self-heal skipped: no admissible plan awaits a checkpoint", "trigger", result.Trigger)
		} else if healed := selfHealCheckpoint(config.ProjectRoot, result.Trigger); healed {
			GetLogger().Info("Self-healed: checkpoint created after agent failed to do so",
				"trigger", result.Trigger)
		}
	}

	// D-219: a plan passed in any turn hands off now, not at the next
	// PLANNING_COMPLETE wake, which higher-ranked triggers can postpone.
	checkpointPassedPlans(config.ProjectRoot, result.Trigger)

	if result.Trigger == WakeTriggerBlocked {
		s.observeBlockedTurn(bb, config.ProjectRoot, stateBefore)
	}

	return nil
}

// checkpointPassedPlans creates the checkpoint for plans the turn left passed
// and unattempted. Its admission is judged under the checkpoint's lock; a
// refusal or failure leaves the PLANNING_COMPLETE wake as the fallback.
func checkpointPassedPlans(projectRoot string, trigger OrchestratorWakeTrigger) {
	ids, err := ops.CheckpointPassedPlans(projectRoot)
	var precondition *ops.PreconditionError
	switch {
	case err == nil:
		GetLogger().Info("Checkpointed passed plans after orchestrator turn", "trigger", trigger, "plans", ids)
	case errors.Is(err, ops.ErrNoPassedPlanCheckpoint), errors.Is(err, ops.ErrSprintAlreadyCheckpoint), errors.As(err, &precondition):
	default:
		GetLogger().Warn("Passed-plan checkpoint failed", "trigger", trigger, "error", err)
	}
}

// observeBlockedTurn alerts once when consecutive BLOCKED_TASKS turns leave the
// blocker material exactly as before: the turns resolved nothing, so the
// orchestrator is looping. A hold whose inputs changed has a new identity.
func (s *orchestratorStrategy) observeBlockedTurn(bb *db.Blackboard, projectRoot string, stateBefore *models.State) {
	stateAfter, err := bb.ReadCached()
	if err != nil {
		GetLogger().Warn("Failed to read state for blocked-turn tracking", "error", err)
		return
	}
	blocked := blockedTaskIDs(stateAfter)
	identity := ""
	if len(blocked) >= len(blockedTaskIDs(stateBefore)) {
		identity = ops.BlockedMaterialIdentity(stateAfter)
	}
	if identity == "" {
		s.unresolvedBlocked, s.alertedBlocked = "", ""
		return
	}
	if identity == s.unresolvedBlocked && identity != s.alertedBlocked {
		message := fmt.Sprintf("consecutive BLOCKED_TASKS turns ended with unchanged blocker state for %s; the turns resolved nothing — blocks may require human intervention",
			strings.Join(blocked, ", "))
		if err := providersignal.LogAlert(projectRoot, alertLevelWarning, alertCategoryBlockedTasksUnresolved, message); err != nil {
			GetLogger().Warn("Failed to write blocked-turn alert", "error", err)
		} else {
			s.alertedBlocked = identity
		}
	}
	s.unresolvedBlocked = identity
}

// recordUndecidedPlans persists the plans a PLANNING_COMPLETE turn left
// undecided, judged against the wake-time state, then alerts once per
// recorded observation. Failures only warn: the turn already completed.
func recordUndecidedPlans(bb *db.Blackboard, config SupervisorConfig, stateBefore *models.State, planIDs []string) {
	domain, err := ops.LoadPlanHandoffDomain(config.ProjectRoot)
	if err != nil {
		GetLogger().Warn("Failed to load plan hand-off domain for undecided plans", "error", err)
		return
	}
	now := time.Now().UTC()
	observations, err := ops.RecordUndecidedPlans(bb, config.Authority, domain, stateBefore, planIDs, now)
	if err != nil {
		GetLogger().Warn("Failed to record undecided plans", "error", err, "plans", planIDs)
		return
	}
	for _, r := range observations {
		GetLogger().Warn("Plan left undecided; PLANNING_COMPLETE waits for new input", "task_id", r.Observation.TaskID, "class", r.Observation.Class)
		if err := domain.WriteUndecidedAlert(config.ProjectRoot, &r.Task, r.Observation, now); err != nil {
			GetLogger().Warn("Failed to write undecided-plan alert", "error", err, "task_id", r.Observation.TaskID)
		}
	}
}

func blockedTaskIDs(state *models.State) []string {
	var ids []string
	for i := range state.Tasks {
		if state.Tasks[i].Status == models.TaskStatusBlocked {
			ids = append(ids, state.Tasks[i].ID)
		}
	}
	sort.Strings(ids)
	return ids
}

// selfHealCheckpoint calls sprint_checkpoint directly when the orchestrator
// agent failed to do so. Returns true if a checkpoint was successfully created.
// Only acts on checkpoint triggers (SPRINT_COMPLETE, PLANNING_COMPLETE,
// MANY_TO_ONE_READY) — these are mechanical operations that don't require
// LLM creativity.
func selfHealCheckpoint(projectRoot string, trigger OrchestratorWakeTrigger) bool {
	switch trigger {
	case WakeTriggerSprintComplete, WakeTriggerPlanningComplete, WakeTriggerManyToOneReady:
	default:
		return false
	}

	// A hand-off wake whose hand-off is gone must not become a sprint checkpoint.
	_, err := ops.AgentSprintCheckpoint(projectRoot, trigger != WakeTriggerSprintComplete)
	if err != nil {
		if errors.Is(err, ops.ErrSprintAlreadyCheckpoint) {
			return true // already done, count as healed
		}
		if errors.Is(err, ops.ErrNoCheckpointDue) {
			GetLogger().Info("Self-heal skipped: no checkpoint is due any more", "trigger", trigger)
			return false
		}
		GetLogger().Warn("Self-heal checkpoint failed", "error", err)
		return false
	}
	return true
}
