package runreport

import (
	"slices"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/models"
)

// Phase is what a task was doing. At any time a task is in one phase only.
type Phase string

const (
	PhaseDependencyWait Phase = "dependency_wait"
	PhaseClaimWait      Phase = "claim_wait"
	PhaseWork           Phase = "work"
	PhaseReviewQueue    Phase = "review_queue"
	PhaseReview         Phase = "review"
	PhaseReworkWait     Phase = "rework_wait"
	PhaseBlocked        Phase = "blocked"
	PhaseMergeWait      Phase = "merge_wait"
)

// Phases returns every phase, in the order a task usually meets them.
func Phases() []Phase {
	return []Phase{PhaseDependencyWait, PhaseClaimWait, PhaseWork, PhaseReviewQueue, PhaseReview, PhaseReworkWait, PhaseBlocked, PhaseMergeWait}
}

// segment is one stay in a phase. closed is false for the phase a task is
// still in at the end of the run. An undated stay has no usable start or end:
// it counts as having happened, and its interval means nothing.
type segment struct {
	phase Phase
	interval
	closed  bool
	undated bool
	// held marks a review a waiting reviewer took without a new claim, which
	// hides when the queue ended and the review began.
	held bool
}

type taskReading struct {
	*models.Task
	history  []models.TaskHistoryEntry
	terminal bool
	settled  time.Time // zero while the task is not terminal, or when no record dates it
	segments []segment
	blocks   int
}

type reader struct {
	in         Input
	state      *models.State
	start, end time.Time
	tasks      map[string]*taskReading
	ordered    []*taskReading
}

func (r *reader) terminal(status models.TaskStatus) bool {
	return closedByEvent(status) || slices.Contains(r.in.Terminals, status)
}

func (r *reader) readTasks() {
	for i := range r.state.Tasks {
		task := &r.state.Tasks[i]
		reading := &taskReading{Task: task, history: slices.Clone(task.History)}
		sortHistory(reading.history)
		if reading.terminal = r.terminal(task.Status); reading.terminal {
			reading.settled = settledAt(task.Status, reading.history)
		}
		r.tasks[task.ID] = reading
		r.ordered = append(r.ordered, reading)
	}
	for _, task := range r.ordered {
		r.readSegments(task)
	}
}

// sortHistory orders entries by time, because concurrent writers can append
// out of order. An entry without a time stays behind the one it followed.
func sortHistory(history []models.TaskHistoryEntry) {
	type dated struct {
		at    time.Time
		entry models.TaskHistoryEntry
	}
	entries := make([]dated, len(history))
	var last time.Time
	for i, entry := range history {
		if !entry.Time.IsZero() {
			last = entry.Time
		}
		entries[i] = dated{last, entry}
	}
	slices.SortStableFunc(entries, func(a, b dated) int { return a.at.Compare(b.at) })
	for i := range entries {
		history[i] = entries[i].entry
	}
}

// settledAt is the event that made a terminal task terminal: its closing
// event, or the last approval of an analysis that ends without a merge.
func settledAt(status models.TaskStatus, history []models.TaskHistoryEntry) time.Time {
	var closed, approved time.Time
	for _, entry := range history {
		switch entry.Event {
		case models.TaskEventMerged, models.TaskEventSuperseded, models.TaskEventAbandoned:
			closed = instant(entry.Time)
		case models.TaskEventApproved:
			approved = instant(entry.Time)
		}
	}
	if closedByEvent(status) {
		return closed
	}
	return approved
}

// dependencies says what a task waited for: when its last dependency settled,
// whether one is still open, and whether a record needed to tell is missing.
func (r *reader) dependencies(task *taskReading) (done time.Time, open, unknown bool) {
	for _, id := range task.DependsOn {
		dependency := r.tasks[id]
		switch {
		case dependency == nil, dependency.terminal && dependency.settled.IsZero():
			unknown = true
		case !dependency.terminal:
			open = true
		case dependency.settled.After(done):
			done = dependency.settled
		}
	}
	return done, open, unknown
}

// lifeReader partitions a task's life, from its creation to its settlement or
// the end of the run, into phases that never overlap. A boundary no record
// dates, or one before the boundary it follows, leaves the stay undated and its
// time unattributed.
type lifeReader struct {
	*taskReading
	end   time.Time
	phase Phase
	since time.Time // zero when unknown

	done          time.Time
	open, unknown bool
}

func (l *lifeReader) add(phase Phase, from, to time.Time, closed, held bool) {
	undated := from.IsZero() || to.IsZero() || to.Before(from)
	l.segments = append(l.segments, segment{phase: phase, interval: interval{from, to}, closed: closed, held: held, undated: undated})
}

// leave ends the current stay at a time, zero when unknown, and enters next.
func (l *lifeReader) leave(at time.Time, next Phase, closed, held bool) {
	if !l.end.IsZero() && at.After(l.end) {
		at, closed = l.end, false
	}
	phase, from := l.phase, l.since
	l.phase, l.since = next, at
	if phase == PhaseClaimWait && len(l.DependsOn) > 0 {
		switch {
		case l.unknown, from.IsZero(), at.IsZero(), at.Before(from):
			// Which part of the stay was which wait cannot be told.
			l.add(PhaseDependencyWait, time.Time{}, time.Time{}, closed, false)
			l.add(PhaseClaimWait, time.Time{}, time.Time{}, closed, false)
			return
		case l.open, l.done.After(from) && !l.done.Before(at):
			// The whole stay was dependency wait: a zero claim wait here
			// would be invented.
			l.add(PhaseDependencyWait, from, at, closed, false)
			return
		case l.done.After(from):
			l.add(PhaseDependencyWait, from, l.done, true, false)
			from = l.done
		}
	}
	l.add(phase, from, at, closed, held)
}

func (r *reader) readSegments(task *taskReading) {
	life := &lifeReader{taskReading: task, end: r.end, phase: PhaseClaimWait, since: instant(task.Created)}
	life.done, life.open, life.unknown = r.dependencies(task)
	var doer, reviewer string
	for i, entry := range task.history {
		at, agent := instant(entry.Time), ""
		if entry.Agent != nil {
			agent = *entry.Agent
		}
		switch entry.Event {
		case models.TaskEventClaimed:
			if life.phase == PhaseReviewQueue {
				life.leave(at, PhaseReview, true, false)
				reviewer = agent
				continue
			}
			life.leave(at, PhaseWork, true, false)
			doer = agent
		case models.TaskEventClaimedForIntegrationFix, models.TaskEventReclaimedAfterRejection,
			models.TaskEventReassignedAfterRejection, models.TaskEventHandoffResumed, models.TaskEventOwnedTaskResumed:
			life.leave(at, PhaseWork, true, false)
			doer = agent
		case models.TaskEventSubmittedForReview:
			life.leave(at, PhaseReviewQueue, true, false)
		case models.TaskEventApproved, models.TaskEventRejected:
			held := life.phase == PhaseReviewQueue
			if held {
				life.phase = PhaseReview
			}
			if entry.Event == models.TaskEventRejected {
				life.leave(at, PhaseReworkWait, true, held)
				continue
			}
			next, known := r.afterApproval(task, i)
			life.leave(at, next, true, held)
			if !known {
				life.since = time.Time{}
			}
		case models.TaskEventIntegrationFailed:
			life.leave(at, PhaseReworkWait, true, false)
		case models.TaskEventBlocked:
			life.blocks++
			life.leave(at, PhaseBlocked, true, false)
		case models.TaskEventRecoveryFreshFailed:
			// It blocks the task without a blocked event of its own.
			if life.phase != PhaseBlocked {
				life.blocks++
				life.leave(at, PhaseBlocked, true, false)
			}
		case models.TaskEventRecoveredFresh:
			// A blocked task stays blocked through it.
			if life.phase != PhaseBlocked {
				life.leave(at, PhaseClaimWait, true, false)
			}
		case models.TaskEventUnblocked, models.TaskEventNewAttempt:
			life.leave(at, PhaseClaimWait, true, false)
		case models.TaskEventClaimReleased, models.TaskEventReviewClaimReleased:
			// A release names the claim it ends; a late one for a claim
			// already gone changes nothing.
			switch {
			case life.phase == PhaseReview && (agent == reviewer || entry.Event == models.TaskEventReviewClaimReleased):
				life.leave(at, PhaseReviewQueue, true, false)
			case life.phase == PhaseWork && agent == doer:
				life.leave(at, PhaseClaimWait, true, false)
			}
		case models.TaskEventDoerClaimReleased:
			if life.phase == PhaseWork {
				life.leave(at, PhaseClaimWait, true, false)
			}
		}
		if !task.settled.IsZero() && !at.Before(task.settled) {
			break
		}
	}
	switch {
	case !task.terminal:
		life.leave(r.end, life.phase, false, false)
	case !task.settled.IsZero():
		if life.since.IsZero() || life.since.Before(task.settled) {
			life.leave(task.settled, life.phase, true, false)
		}
	case life.phase != PhaseMergeWait || closedByEvent(task.Status):
		life.leave(time.Time{}, life.phase, true, false)
	}
}

// closedByEvent is false for an analysis whose approval ended it.
func closedByEvent(status models.TaskStatus) bool {
	return status == models.TaskStatusMerged || status == models.TaskStatusSuperseded || status == models.TaskStatusAbandoned
}

// afterApproval is the phase the approval at index i led to. A task that needs
// two reviewers goes back to the review queue after the first. The record does
// not say which approval was the last, but what follows does; known is false
// when it does not.
func (r *reader) afterApproval(task *taskReading, i int) (next Phase, known bool) {
	for _, entry := range task.history[i+1:] {
		switch entry.Event {
		case models.TaskEventClaimed, models.TaskEventApproved, models.TaskEventRejected:
			return PhaseReviewQueue, true
		case models.TaskEventMerged, models.TaskEventIntegrationFailed, models.TaskEventClaimedForIntegrationFix:
			return PhaseMergeWait, true
		case models.TaskEventSubmittedForReview, models.TaskEventBlocked, models.TaskEventRecoveryFreshFailed, models.TaskEventRecoveredFresh,
			models.TaskEventSuperseded, models.TaskEventAbandoned:
			return PhaseMergeWait, false
		}
	}
	if slices.Contains(r.in.PartlyApproved, task.Status) {
		return PhaseReviewQueue, true
	}
	return PhaseMergeWait, true
}

// Time is how long the run took and where its longest chain of work spent it.
type Time struct {
	Elapsed            Span         `yaml:"elapsed" json:"elapsed"`
	PostImplementation Span         `yaml:"post_implementation" json:"post_implementation"`
	CriticalPath       CriticalPath `yaml:"critical_path" json:"critical_path"`
}

// CriticalPath is a reconstruction: from the last task to settle back through
// the predecessor that finished last. Phases plus UnattributedMS equal the
// run's elapsed time exactly, so nothing concurrent is counted twice. Without
// an elapsed time there is no path.
type CriticalPath struct {
	Tasks          []PathStep      `yaml:"tasks" json:"tasks"`
	PhasesMS       map[Phase]int64 `yaml:"phases_ms" json:"phases_ms"`
	UnattributedMS *int64          `yaml:"unattributed_ms" json:"unattributed_ms"`
	InferredEdges  int             `yaml:"inferred_edges" json:"inferred_edges"`
	Evidence       `yaml:",inline"`
}

// PathStep is one task of the path and the interval it answers for. Inferred
// steps wait for work no record links them to.
type PathStep struct {
	Task     string    `yaml:"task" json:"task"`
	From     time.Time `yaml:"from" json:"from"`
	To       time.Time `yaml:"to" json:"to"`
	Inferred bool      `yaml:"inferred,omitempty" json:"inferred,omitempty"`
}

func (r *reader) time(settled *time.Time) Time {
	t := Time{Elapsed: Span{Evidence: unavailable(noWindow)}, CriticalPath: r.criticalPath()}
	if window, ok := measured(r.start, r.end); ok {
		elapsed := window.ms()
		t.Elapsed = Span{MS: &elapsed, Evidence: computed(sourceState, 1, 1)}
	}
	if settled == nil {
		t.PostImplementation = Span{Evidence: unavailable("no dated settlement precedes a dated global integration analysis")}
		return t
	}
	after, ok := measured(*settled, r.end)
	if !ok {
		t.PostImplementation = Span{Evidence: unavailable(noWindow)}
		return t
	}
	terminal, dated := 0, 0
	for _, task := range r.ordered {
		if task.terminal {
			terminal++
			if !task.settled.IsZero() {
				dated++
			}
		}
	}
	post := after.ms()
	t.PostImplementation = Span{MS: &post, Evidence: computed(sourceHistory, dated, terminal)}
	return t
}

const noWindow = "the run's start or end is not recorded"

func (r *reader) criticalPath() CriticalPath {
	path := CriticalPath{PhasesMS: map[Phase]int64{}}
	window, ok := measured(r.start, r.end)
	if !ok {
		path.Evidence = unavailable(noWindow)
		path.Eligible = len(r.ordered)
		return path
	}
	var last *taskReading
	settled := 0
	for _, task := range r.ordered {
		if task.settled.IsZero() || task.settled.After(r.end) || task.settled.Before(r.start) {
			continue
		}
		settled++
		if last == nil || task.settled.After(last.settled) {
			last = task
		}
	}
	if last == nil {
		unattributed := window.ms()
		path.UnattributedMS = &unattributed
		path.Evidence = unavailable("no task settled")
		path.Eligible = len(r.ordered)
		return path
	}
	path.Evidence = computed(sourceHistory, settled, len(r.ordered))

	unattributed := interval{last.settled, r.end}.ms()
	for task := last; task != nil; {
		previous, inferred := r.predecessor(task)
		from := r.start
		if previous != nil {
			from = previous.settled
		}
		step := interval{from, task.settled}
		covered := int64(0)
		for _, segment := range task.segments {
			if segment.undated {
				continue
			}
			clipped := segment.interval
			if clipped.from.Before(step.from) {
				clipped.from = step.from
			}
			if clipped.to.After(step.to) {
				clipped.to = step.to
			}
			if clipped.to.After(clipped.from) {
				path.PhasesMS[segment.phase] += clipped.ms()
				covered += clipped.ms()
			}
		}
		unattributed += step.ms() - covered
		path.Tasks = append(path.Tasks, PathStep{Task: task.ID, From: step.from, To: step.to, Inferred: inferred})
		if inferred {
			path.InferredEdges++
		}
		task = previous
	}
	path.UnattributedMS = &unattributed
	slices.Reverse(path.Tasks)
	return path
}

// predecessor is the task that finished last among those this one waited for
// or came from. An integration analysis starts once every merge before it has
// settled but records only some of them, and a task the orchestrator added
// records nothing, so for those the last task settled before the creation
// counts too. The link is inferred when only that rule supplies it.
func (r *reader) predecessor(task *taskReading) (*taskReading, bool) {
	ids := slices.Concat(task.DependsOn, task.EffectiveParentTasks())
	if task.Supersedes != nil {
		ids = append(ids, *task.Supersedes)
	}
	if task.AmendsPlan != "" {
		ids = append(ids, task.AmendsPlan)
	}
	latest := func(latest, candidate *taskReading, limit time.Time) *taskReading {
		if candidate == nil || candidate.settled.IsZero() || !candidate.settled.Before(limit) || candidate.settled.Before(r.start) ||
			(latest != nil && !candidate.settled.After(latest.settled)) {
			return latest
		}
		return candidate
	}
	var recorded *taskReading
	for _, id := range ids {
		recorded = latest(recorded, r.tasks[id], task.settled)
	}
	if recorded != nil && task.IntegrationAnalysis == nil {
		return recorded, false
	}
	last := recorded
	for _, candidate := range r.ordered {
		if candidate.settled.Before(task.settled) {
			last = latest(last, candidate, instant(task.Created))
		}
	}
	return last, last != recorded
}

// implementationSettled is the last settlement before the first global
// integration analysis: from then on the run only checks and repairs. An
// undated analysis could be the first, so it leaves the time unknown.
func (r *reader) implementationSettled() *time.Time {
	var first time.Time
	for _, task := range r.ordered {
		if task.IntegrationAnalysis != nil && task.IntegrationAnalysis.Phase == models.IntegrationAnalysisPhaseGlobal {
			created := instant(task.Created)
			if created.IsZero() {
				return nil
			}
			if first.IsZero() || created.Before(first) {
				first = created
			}
		}
	}
	var settled *time.Time
	for _, task := range r.ordered {
		if !task.settled.IsZero() && task.settled.Before(first) && (settled == nil || task.settled.After(*settled)) {
			settled = &task.settled
		}
	}
	return settled
}

// Queue is the time tasks spent waiting in one phase.
type Queue struct {
	Name      string `yaml:"name" json:"name"`
	Durations `yaml:",inline"`
}

var queuePhases = []Phase{PhaseDependencyWait, PhaseClaimWait, PhaseReviewQueue, PhaseReworkWait, PhaseMergeWait}

func (r *reader) queues() []Queue {
	var out []Queue
	for _, phase := range queuePhases {
		var measured []interval
		eligible, held := 0, 0
		for _, task := range r.ordered {
			for _, segment := range task.segments {
				if phase == PhaseReviewQueue && segment.held {
					eligible++
					held++
					continue
				}
				if segment.phase != phase {
					continue
				}
				eligible++
				if segment.closed && !segment.undated {
					measured = append(measured, segment.interval)
				}
			}
		}
		queue := Queue{Name: string(phase), Durations: durations(measured, computed(sourceHistory, len(measured), eligible))}
		if held > 0 {
			queue.Note = "a submission taken by a waiting reviewer has no claim, so its wait is unknown"
		}
		out = append(out, queue)
	}
	return append(out, Queue{Name: "admission_and_setup", Durations: Durations{Evidence: unavailable("the engine does not record stage timings")}})
}

func (r *reader) outcome() Outcome {
	state := r.state
	out := Outcome{
		GoalStatus: string(state.Goal.Status), Complete: state.Goal.Status == models.GoalStatusCompleted,
		Mode: string(state.Config.Mode), Sprint: string(state.Sprint.Status), ByStatus: map[string]int{},
		Milestones: Milestones{ImplementationSettled: r.implementationSettled()},
	}
	rejections, blocks := 0, 0
	for _, task := range r.ordered {
		out.ByStatus[string(task.Status)]++
		blocks += task.blocks
		for _, entry := range task.history {
			if entry.Event == models.TaskEventRejected {
				rejections++
			}
		}
		if last := out.Milestones.LastTaskTerminal; !task.settled.IsZero() && (last == nil || task.settled.After(*last)) {
			out.Milestones.LastTaskTerminal = &task.settled
		}
	}
	tasks := len(r.ordered)
	out.Tasks = count(tasks, computed(sourceState, tasks, tasks))
	out.Rejections = count(rejections, computed(sourceHistory, tasks, tasks))
	out.Blocks = count(blocks, computed(sourceHistory, tasks, tasks))
	if out.Complete {
		if ended := state.Sprint.Timeline.Ended; dated(ended) {
			out.Milestones.GoalCompleted = ended
		}
	}
	lifecycle := state.Goal.Integration
	if lifecycle == nil {
		return out
	}
	if lifecycle.Closure != nil {
		out.Closure = string(lifecycle.Closure.Status)
	}
	if n := len(lifecycle.DeepReviews); n > 0 {
		out.DeepReview = string(lifecycle.DeepReviews[n-1].Verdict)
	}
	for i := range lifecycle.DeepAssessments {
		at := instant(lifecycle.DeepAssessments[i].At)
		if at.IsZero() {
			continue
		}
		if last := out.Milestones.LastFinalReview; last == nil || at.After(*last) {
			out.Milestones.LastFinalReview = &at
		}
	}
	for _, batch := range lifecycle.DeferredValidation.Outcomes() {
		if batch.Status == models.DeferredValidationBatchPassed && !batch.FinishedAt.IsZero() {
			at := instant(batch.FinishedAt)
			out.Milestones.LastPassingBatch = &at
		}
	}
	return out
}

// roleOf drops the instance number of an agent id.
func roleOf(agentID string) string {
	if i := strings.LastIndexByte(agentID, '-'); i > 0 && strings.Trim(agentID[i+1:], "0123456789") == "" {
		return agentID[:i]
	}
	return agentID
}
