package ops

import (
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/models"
)

// CountActionableBlockedTasks counts BLOCKED tasks that the orchestrator should
// wake up for.
func CountActionableBlockedTasks(state *models.State, pr models.PipelineResolver) int {
	return len(ActionableBlockedTaskIDs(state, pr))
}

// ActionableBlockedTaskIDs returns, in state order, the BLOCKED tasks that the
// orchestrator should wake up for. A blocked task is actionable when its
// current assessment fingerprint differs from the recorded one, no valid
// baseline exists, or it is due an idle-run re-check (IdleRecheckTaskIDs). The
// BLOCKED_TASKS wake names exactly these tasks (D-66). A nil resolver judges
// no run idle.
func ActionableBlockedTaskIDs(state *models.State, pr models.PipelineResolver) []string {
	cutoff := idleRecheckCutoff(state, pr)
	var ids []string
	for i := range state.Tasks {
		task := &state.Tasks[i]
		if models.CurrentStateLockHold(task) {
			// Mechanical wait handling retries health checks; an unchanged
			// refusal must never spend another provider turn on old evidence.
			if holdRefusalStands(state, task) {
				continue
			}
			if stateLockHoldReady(state, task, nil) {
				ids = append(ids, task.ID)
			}
			continue
		}
		if task.Status == models.TaskStatusBlocked && (isTaskActionableSinceAssessment(task, state) || idleRecheckDue(task, cutoff)) {
			ids = append(ids, task.ID)
		}
	}
	return ids
}

// IdleRecheckTaskIDs returns, in state order, the actionable BLOCKED tasks due
// only an idle-run re-check: the run is idle and some task merged after the
// task's last assessment. Merged work can settle a hold no depends_on edge
// records (a human ask the merge answered), which the fingerprint never sees.
// Nothing can merge while the run is idle, and AssessBlocked records the
// re-check even when it is unchanged, so the next assessment ends the wake
// until another merge.
func IdleRecheckTaskIDs(state *models.State, pr models.PipelineResolver) []string {
	cutoff := idleRecheckCutoff(state, pr)
	var ids []string
	for i := range state.Tasks {
		task := &state.Tasks[i]
		if task.Status == models.TaskStatusBlocked && !models.CurrentStateLockHold(task) && idleRecheckDue(task, cutoff) && !isTaskActionableSinceAssessment(task, state) {
			ids = append(ids, task.ID)
		}
	}
	return ids
}

// idleRecheckDue reports whether task's last assessment predates cutoff; the
// zero cutoff makes nothing due.
func idleRecheckDue(task *models.Task, cutoff time.Time) bool {
	last := lastOrchestratorAssessment(task)
	return last != nil && last.Time.Before(cutoff)
}

// idleRecheckCutoff is newestMergeTime when the run is idle, else the zero time.
func idleRecheckCutoff(state *models.State, pr models.PipelineResolver) time.Time {
	if pr == nil || !runIdle(state, pr) {
		return time.Time{}
	}
	return newestMergeTime(state)
}

// newestMergeTime is the newest past MERGED event time, or the zero time when
// none is past. A merge stamped in the future (clock skew) waits until it is
// past, or every assessment would predate it and the wake would repeat.
func newestMergeTime(state *models.State) time.Time {
	var merged time.Time
	now := time.Now()
	for i := range state.Tasks {
		for _, entry := range state.Tasks[i].History {
			if entry.Event == models.TaskEventMerged && !entry.Time.After(now) && entry.Time.After(merged) {
				merged = entry.Time
			}
		}
	}
	return merged
}

// holdRefusalStands reports whether task's state lock hold was refused on its
// current material: recovery will not retry it, so it is not in flight.
func holdRefusalStands(state *models.State, task *models.Task) bool {
	return task.StateLockHold.RefusedFingerprint == stateLockHoldMaterial(state, task, task.StateLockHold.RefusedReason)
}

// runIdle reports whether the run is in progress with nothing claimable,
// reviewable or in flight: every task is operationally terminal, BLOCKED, or unowned at its
// pair's initial status and not claimable by its doer.
func runIdle(state *models.State, pr models.PipelineResolver) bool {
	// A checkpoint, a finished or an aborted sprint waits on its own hand-off, not on a re-check.
	if state.Sprint.Status != models.SprintStatusInProgress {
		return false
	}
	for i := range state.Tasks {
		task := &state.Tasks[i]
		if models.IsOperationallyTerminal(task, pr) {
			continue
		}
		// A state lock hold is retried mechanically, work in flight, until its
		// refusal stands.
		if models.CurrentStateLockHold(task) && !holdRefusalStands(state, task) {
			return false
		}
		if task.Status == models.TaskStatusBlocked {
			continue
		}
		initial, initialErr := pr.InitialStatus(task.RolePair)
		doer, doerErr := pr.DoerRole(task.RolePair)
		if initialErr != nil || doerErr != nil || task.Status != initial ||
			optionalValue(task.AssignedTo) != "" || task.IsClaimable(doer, state.Tasks, pr) {
			return false
		}
	}
	return true
}

// exhaustionWakeEvents are the task-history events that carry new information
// about an assessed hypothesis-exhausted task that is not BLOCKED. Everything
// else, names this build does not know included, is progress or bookkeeping: an
// unblocked task must not wake the orchestrator at every claim and submission.
//   - A rejection is the only new failure such a task can show: a counted
//     integration failure blocks it, and integration_failed alone is a conflict
//     or a broken review boundary.
//   - An assessment recorded while BLOCKED judged a blocker that unblocking
//     removed, so it does not cover the live task.
var exhaustionWakeEvents = map[models.TaskEventName]struct{}{
	models.TaskEventRejected:                {},
	models.TaskEventDependenciesRewritten:   {},
	models.TaskEventDependencyRepairApplied: {},
	models.TaskEventUnblocked:               {},
}

// isTaskActionableSinceAssessment determines whether a task should trigger an
// orchestrator wake. BLOCKED tasks compare the writer's content fingerprint.
// For other tasks, returns true if:
//   - No orchestrator_assessment history entry exists (never triaged)
//   - The task itself has an exhaustionWakeEvents entry after the last assessment
//   - Any dependency became satisfied after the last assessment
//   - A human note targets this task (by ID or "all") after the last assessment
//
// Used by both BLOCKED and HYPOTHESIS_EXHAUSTED wake triggers.
func isTaskActionableSinceAssessment(task *models.Task, state *models.State) bool {
	lastAssessment := lastOrchestratorAssessment(task)

	// Never assessed → actionable.
	if lastAssessment == nil {
		return true
	}

	if task.Status == models.TaskStatusBlocked {
		recorded, valid := IsAssessmentFingerprint(lastAssessment.Extra[AssessmentFingerprintExtraKey])
		if !valid {
			return true
		}
		candidate := currentBlockerCandidate(state, task)
		// Disposition belongs to the same assessment that carries the digest;
		// the blocker triple belongs to the task's current canonical state.
		if lastAssessment.Note != nil {
			candidate.Note = *lastAssessment.Note
		}
		return BuildAssessmentFingerprint(state, task, candidate) != recorded
	}

	// Check own history for new information after last assessment.
	for i := range task.History {
		if _, wakes := exhaustionWakeEvents[task.History[i].Event]; wakes &&
			task.History[i].Time.After(lastAssessment.Time) {
			return true
		}
	}

	// Check whether dependency satisfaction changed after the last assessment.
	for _, depID := range task.DependsOn {
		if dependencySatisfactionChangedAfterAssessment(state, state.ResolveDependency(depID), lastAssessment.Time) {
			return true
		}
	}

	// Check human notes targeting this task (by ID or "all") after last assessment.
	// Design choice: notes on dependency tasks do NOT re-activate this blocked task.
	// Rationale: human targets specific tasks by ID; if they want to wake all
	// dependents, they add notes to each or use for:"all". This avoids surprising
	// cascade wakes when a human annotates a dependency for unrelated reasons.
	for i := range state.HumanNotes {
		note := &state.HumanNotes[i]
		if (note.For == task.ID || note.For == humanNoteForAll) && note.Timestamp.After(lastAssessment.Time) {
			return true
		}
	}

	return false
}

// currentBlockerCandidate is a BLOCKED task's current blocker triple plus the
// awaited set of its latest assessment while that assessment belongs to the
// current BLOCKED episode, and the episode's human ask, without the
// assessment's own note.
func currentBlockerCandidate(state *models.State, task *models.Task) AssessmentFingerprintCandidate {
	candidate := AssessmentFingerprintCandidate{
		Questions: task.BlockedQuestions, RepairRequest: task.RepairRequest,
	}
	if task.BlockedReason != nil {
		candidate.Reason = *task.BlockedReason
	}
	// The assessment writer hashes the ask it records, which is the current
	// one once recorded.
	if human, ok := models.CurrentAwaitingHuman(task); ok {
		candidate.HumanAction = human.Ask
	}
	// A wait that now leads back to this task would suppress its wakes
	// forever. Dropping the set changes the digest, so the task wakes; the
	// wake does not say why, but recording the same set again is rejected
	// with the cycle. A malformed set also wakes the task. A set from an
	// earlier episode is ignored; the status change that ended that episode
	// already changed the digest.
	if awaited, ok := currentEpisodeAwaitedTasks(task); ok {
		if _, deadlocked := awaitLeadsBackTo(state, task.ID, awaited); !deadlocked {
			candidate.Awaited = awaited
		}
	}
	return candidate
}

// BlockedTasksAwaitPlanningHandoff reports whether an actionable BLOCKED task
// waits on planning output that only a PLANNING_COMPLETE checkpoint can
// materialize: a dependency, awaited task or typed provider declaration (see
// providerWaits), followed through supersession, that is a planned,
// PLANNING_COMPLETE-eligible planner that merged, or was released by a
// plan-check, after the last transition attempt.
// A BLOCKED_TASKS turn cannot checkpoint, so such a wake
// is wasted. The attempt bound keeps a planner whose transition already failed
// from outranking blocked triage again in this sprint.
func BlockedTasksAwaitPlanningHandoff(state *models.State, handoff PlanHandoffDomain) bool {
	if state.Sprint.Status == models.SprintStatusCheckpoint || state.Sprint.Status == models.SprintStatusCompleted {
		return false
	}
	resolver := models.NewDependencyResolver(state)
	for i := range state.Tasks {
		task := &state.Tasks[i]
		if task.Status != models.TaskStatusBlocked || !isTaskActionableSinceAssessment(task, state) {
			continue
		}
		waitsOn := append(slices.Clone(task.DependsOn), providerWaits(state, task)...)
		if awaited, ok := currentEpisodeAwaitedTasks(task); ok {
			waitsOn = append(waitsOn, awaited...)
		}
		// Every list follows supersession to the replacement that will merge.
		for _, id := range waitsOn {
			for _, candidate := range append([]string{id}, resolver.Resolve(id).Path...) {
				if awaitsPlanningTransition(state, candidate, handoff) {
					return true
				}
			}
		}
	}
	return false
}

// providerWaits names the providers whose generated children task's typed
// declarations wait on: its provider dependencies, its reservations (through
// the successor readiness follows) and the providers its descendant
// declarations sequence its future outputs behind. Once such a provider has
// merged, --awaits refuses it, so these edges are the only record that the
// task waits on its hand-off (D-177).
func providerWaits(state *models.State, task *models.Task) []string {
	var ids []string
	for _, dep := range append(slices.Clone(task.ProviderDependencies), models.DescendantProviderDependencies(task.DescendantDependencies)...) {
		ids = append(ids, dep.ProviderTask)
	}
	for _, res := range task.ProviderReservations {
		ids = append(ids, models.EffectiveReservationProvider(state, res.ProviderTask))
	}
	return ids
}

func awaitsPlanningTransition(state *models.State, plannerID string, handoff PlanHandoffDomain) bool {
	if !slices.Contains(state.Sprint.Scope.Planned, plannerID) {
		return false
	}
	planner := state.FindTask(plannerID)
	if !handoff.PlanningCompleteEligible(state, planner) {
		return false
	}
	if handoff.ReadyPlanCorrection(state, planner) != nil {
		return true
	}
	attempted := state.Sprint.Timeline.TransitionsAttemptedAt
	if attempted == nil {
		return true
	}
	// Eligibility starts at the merge or at a later plan-check (hold cleared,
	// plan passed). A plan held during the last pass was never attempted, so
	// the latest of these events is compared, not the merge alone (D-58).
	for i := len(planner.History) - 1; i >= 0; i-- {
		switch planner.History[i].Event {
		case models.TaskEventMerged, models.TaskEventPlanCheck, models.TaskEventPlanAmendment:
			return planner.History[i].Time.After(*attempted)
		}
	}
	return false
}

// PassedPlansAwaitingCheckpoint returns, in planned order, the plans classified
// passed whose hand-off was not attempted since their merge or plan-check. A
// checkpoint is all they still need, whichever turn passed them (D-219).
func PassedPlansAwaitingCheckpoint(state *models.State, handoff PlanHandoffDomain) []string {
	var ids []string
	for _, id := range state.Sprint.Scope.Planned {
		if class, _ := handoff.Classify(state, state.FindTask(id)); class == models.PlanHandoffPassed && awaitsPlanningTransition(state, id, handoff) {
			ids = append(ids, id)
		}
	}
	return ids
}

// BlockedMaterialIdentity identifies the blocker state of every BLOCKED task:
// its current blocker triple, awaited set, dependency and descendant outcomes,
// structure and targeted human notes, through the assessment fingerprint. The
// orchestrator's own assessment note is excluded, so a turn that only
// rephrases a hold leaves the identity unchanged.
func BlockedMaterialIdentity(state *models.State) string {
	var lines []string
	for i := range state.Tasks {
		task := &state.Tasks[i]
		if task.Status != models.TaskStatusBlocked {
			continue
		}
		candidate := currentBlockerCandidate(state, task)
		lines = append(lines, task.ID+"="+BuildAssessmentFingerprint(state, task, candidate))
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// lastOrchestratorAssessment returns the task's most recent
// orchestrator_assessment history entry, or nil if it was never assessed.
func lastOrchestratorAssessment(task *models.Task) *models.TaskHistoryEntry {
	for i := len(task.History) - 1; i >= 0; i-- {
		if task.History[i].Event == models.TaskEventOrchestratorAssessment {
			return &task.History[i]
		}
	}
	return nil
}

func dependencySatisfactionChangedAfterAssessment(state *models.State, result models.DependencySatisfaction, after time.Time) bool {
	if state == nil || !result.Satisfied() {
		return false
	}
	for _, taskID := range result.Path {
		task := state.FindTask(taskID)
		if task == nil {
			continue
		}
		for i := len(task.History) - 1; i >= 0; i-- {
			entry := task.History[i]
			if !entry.Time.After(after) {
				break
			}
			switch entry.Event {
			case models.TaskEventMerged, models.TaskEventSuperseded:
				return true
			}
		}
	}
	return false
}

// CountActionableHypothesisExhaustedTasks counts nonterminal, nonblocked tasks
// with repeated coder failures and new information since their last assessment.
func CountActionableHypothesisExhaustedTasks(state *models.State) int {
	return len(ActionableHypothesisExhaustedTaskIDs(state))
}

// ActionableHypothesisExhaustedTaskIDs returns, in state order, the tasks
// CountActionableHypothesisExhaustedTasks counts.
func ActionableHypothesisExhaustedTaskIDs(state *models.State) []string {
	var ids []string
	for i := range state.Tasks {
		if len(state.Tasks[i].FailedBy) >= hypothesisExhaustionFailures &&
			state.Tasks[i].Status != models.TaskStatusBlocked &&
			!state.Tasks[i].Status.IsTerminal() &&
			isTaskActionableSinceAssessment(&state.Tasks[i], state) {
			ids = append(ids, state.Tasks[i].ID)
		}
	}
	return ids
}

// CountUnseenHumanNotes counts operator notes no completed orchestrator turn
// has rendered yet. Each such note wakes an idle orchestrator once; the turn
// that renders it marks it seen on completion, so a note whose instructions
// were not carried out is shown again rather than silently dropped.
func CountUnseenHumanNotes(state *models.State) int {
	count := 0
	for i := range state.HumanNotes {
		if !state.HumanNotes[i].SeenByOrchestrator() {
			count++
		}
	}
	return count
}

// UnseenHumanNotes returns the notes CountUnseenHumanNotes counts, in
// recording order.
func UnseenHumanNotes(state *models.State) []models.HumanNote {
	var notes []models.HumanNote
	for i := range state.HumanNotes {
		if !state.HumanNotes[i].SeenByOrchestrator() {
			notes = append(notes, state.HumanNotes[i])
		}
	}
	return notes
}

// TasksAssessedBetween returns the IDs of tasks that gained an orchestrator
// assessment between before and after. History is append-only, so an entry
// count comparison is immune to same-instant re-assessments.
func TasksAssessedBetween(before, after *models.State) map[string]bool {
	assessed := map[string]bool{}
	for i := range after.Tasks {
		task := &after.Tasks[i]
		previous := 0
		if beforeTask := before.FindTask(task.ID); beforeTask != nil {
			previous = countOrchestratorAssessments(beforeTask)
		}
		if countOrchestratorAssessments(task) > previous {
			assessed[task.ID] = true
		}
	}
	return assessed
}

func countOrchestratorAssessments(task *models.Task) int {
	count := 0
	for i := range task.History {
		if task.History[i].Event == models.TaskEventOrchestratorAssessment {
			count++
		}
	}
	return count
}

// MarkHumanNotesSeen stamps the unseen notes among the first rendered entries
// (state.HumanNotes is append-only, so notes added after the prompt was built
// sit past that index) that consumed accepts, and returns how many it stamped.
// A HUMAN_NOTE turn consumes every rendered note; any other turn only the
// notes an assessment it recorded consumed.
func MarkHumanNotesSeen(state *models.State, at time.Time, rendered int, consumed func(*models.HumanNote) bool) int {
	count := 0
	for i := 0; i < rendered && i < len(state.HumanNotes); i++ {
		if state.HumanNotes[i].SeenByOrchestrator() || !consumed(&state.HumanNotes[i]) {
			continue
		}
		state.HumanNotes[i].MarkSeenByOrchestrator(at)
		count++
	}
	return count
}
