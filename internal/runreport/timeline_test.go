package runreport

import (
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/models"
)

var epoch = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)

func minute(m int) time.Time { return epoch.Add(time.Duration(m) * time.Minute) }

func event(m int, name models.TaskEventName, agent string) models.TaskHistoryEntry {
	entry := models.TaskHistoryEntry{Time: minute(m), Event: name}
	if agent != "" {
		entry.Agent = &agent
	}
	return entry
}

// runOf is a stopped run of the given length in minutes.
func runOf(length int, tasks ...models.Task) *models.State {
	stopped := minute(length)
	return &models.State{
		Extra: map[string]any{"run": map[string]any{"id": "run-1"}},
		Goal:  models.Goal{Created: epoch, Status: models.GoalStatusInProgress},
		Tasks: tasks, Config: models.Config{Mode: models.SystemModeStopped, ModeChangedAt: &stopped},
	}
}

func merged(id string, created, claimed, done int, dependsOn ...string) models.Task {
	return models.Task{ID: id, Status: models.TaskStatusMerged, Created: minute(created), DependsOn: dependsOn, History: []models.TaskHistoryEntry{
		event(claimed, models.TaskEventClaimed, "coder-1"), event(done, models.TaskEventMerged, "coder-1"),
	}}
}

func minutes(ms int64) int { return int(ms / time.Minute.Milliseconds()) }

// Each history below puts every phase boundary at a distinct minute, so a
// phase given the wrong events gets the wrong length.
func TestTaskLifeIsPartitionedIntoPhases(t *testing.T) {
	for _, tc := range []struct {
		name string
		task models.Task
		want map[Phase]int
	}{
		{"reviewer claims, rejects, then holds the second review", models.Task{ID: "a", Status: models.TaskStatusMerged, Created: minute(0), History: []models.TaskHistoryEntry{
			event(1, models.TaskEventClaimed, "coder-1"),
			event(4, models.TaskEventSubmittedForReview, "coder-1"),
			event(9, models.TaskEventClaimed, "code-reviewer-1"),
			event(16, models.TaskEventRejected, "code-reviewer-1"),
			event(27, models.TaskEventReclaimedAfterRejection, "coder-1"),
			event(40, models.TaskEventSubmittedForReview, "coder-1"),
			event(57, models.TaskEventApproved, "code-reviewer-1"),
			event(76, models.TaskEventMerged, "coder-1"),
		}}, map[Phase]int{PhaseClaimWait: 1, PhaseWork: 16, PhaseReviewQueue: 5, PhaseReview: 24, PhaseReworkWait: 11, PhaseMergeWait: 19}},
		{"releases and a block", models.Task{ID: "a", Status: models.TaskStatusSuperseded, Created: minute(0), History: []models.TaskHistoryEntry{
			event(1, models.TaskEventClaimed, "coder-1"),
			event(3, models.TaskEventClaimReleased, "coder-2"), // another agent's late release
			event(6, models.TaskEventClaimReleased, "coder-1"),
			event(13, models.TaskEventClaimed, "coder-2"),
			event(24, models.TaskEventBlocked, "coder-2"),
			event(41, models.TaskEventUnblocked, "operator"),
			event(60, models.TaskEventSuperseded, "orchestrator-1"),
		}}, map[Phase]int{PhaseClaimWait: 1 + 7 + 19, PhaseWork: 5 + 11, PhaseBlocked: 17}},
		{"two reviewers", models.Task{ID: "a", Status: models.TaskStatusMerged, Created: minute(0), History: []models.TaskHistoryEntry{
			event(0, models.TaskEventClaimed, "coder-1"),
			event(3, models.TaskEventSubmittedForReview, "coder-1"),
			event(5, models.TaskEventClaimed, "code-reviewer-1"),
			event(9, models.TaskEventApproved, "code-reviewer-1"),
			event(9, models.TaskEventClaimReleased, "code-reviewer-1"),
			event(20, models.TaskEventClaimed, "code-reviewer-2"),
			event(37, models.TaskEventApproved, "code-reviewer-2"),
			event(70, models.TaskEventMerged, "coder-1"),
		}}, map[Phase]int{PhaseWork: 3, PhaseReviewQueue: 2 + 11, PhaseReview: 4 + 17, PhaseMergeWait: 33}},
		{"failed fresh recovery", models.Task{ID: "a", Status: models.TaskStatusSuperseded, Created: minute(0), History: []models.TaskHistoryEntry{
			event(1, models.TaskEventClaimed, "coder-1"),
			event(4, models.TaskEventRecoveryFreshFailed, ""),
			event(9, models.TaskEventRecoveredFresh, ""), // recreates the worktree of a task that stays blocked
			event(20, models.TaskEventUnblocked, "operator"),
			event(37, models.TaskEventSuperseded, "orchestrator-1"),
		}}, map[Phase]int{PhaseClaimWait: 1 + 17, PhaseWork: 3, PhaseBlocked: 16}},
		{"out-of-order history", models.Task{ID: "a", Status: models.TaskStatusMerged, Created: minute(0), History: []models.TaskHistoryEntry{
			event(5, models.TaskEventMerged, "coder-1"), event(2, models.TaskEventClaimed, "coder-1"),
		}}, map[Phase]int{PhaseClaimWait: 2, PhaseWork: 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := Build(Input{State: runOf(100, tc.task)})
			got := map[Phase]int{}
			for phase, ms := range report.Time.CriticalPath.PhasesMS {
				got[phase] = minutes(ms)
			}
			for _, phase := range Phases() {
				if got[phase] != tc.want[phase] {
					t.Errorf("%s = %d min, want %d", phase, got[phase], tc.want[phase])
				}
			}
			wantPathToCoverElapsed(t, report)
		})
	}
}

func queueNamed(t *testing.T, report Report, phase Phase) Queue {
	t.Helper()
	for _, queue := range report.Queues {
		if queue.Name == string(phase) {
			return queue
		}
	}
	t.Fatalf("no queue %s", phase)
	return Queue{}
}

// GIVEN overlapping work, WHEN the critical path is walked, THEN only the
// predecessor that finished last is on it and no minute is counted twice.
func TestCriticalPathCountsConcurrentWorkOnce(t *testing.T) {
	state := runOf(100,
		merged("short", 0, 1, 10),
		merged("long", 0, 2, 30),
		merged("last", 5, 35, 60, "short", "long"),
	)
	report := Build(Input{State: state})
	path := report.Time.CriticalPath
	var ids []string
	for _, step := range path.Tasks {
		ids = append(ids, step.Task)
	}
	if strings.Join(ids, " ") != "long last" || path.InferredEdges != 0 {
		t.Fatalf("path = %v with %d inferred links, want long last", ids, path.InferredEdges)
	}
	if work, wait := minutes(path.PhasesMS[PhaseWork]), minutes(path.PhasesMS[PhaseClaimWait]); work != 28+25 || wait != 2+5 {
		t.Errorf("work %d and claim wait %d min, want 53 and 7", work, wait)
	}
	if got := minutes(*path.UnattributedMS); got != 40 {
		t.Errorf("unattributed = %d min, want the 40 after the last task", got)
	}
	wantPathToCoverElapsed(t, report)

	// The dependency wait of "last" ends with "long"; it was not a claim wait.
	dependency := queueNamed(t, report, PhaseDependencyWait)
	if dependency.Eligible != 1 || minutes(*dependency.MedianMS) != 25 {
		t.Errorf("dependency wait = %+v, want one of 25 min", dependency)
	}
}

func TestIntegrationAnalysisWaitsForTheLastMerge(t *testing.T) {
	analysis := merged("analysis", 50, 51, 60)
	analysis.ParentTasks = []string{"early"}
	analysis.IntegrationAnalysis = &models.IntegrationAnalysisMetadata{Phase: models.IntegrationAnalysisPhaseGlobal}
	report := Build(Input{State: runOf(100, merged("early", 0, 1, 10), merged("late", 0, 1, 45), analysis)})
	path := report.Time.CriticalPath
	if len(path.Tasks) != 2 || path.Tasks[0].Task != "late" || !path.Tasks[1].Inferred {
		t.Fatalf("path = %+v, want late then an inferred link", path.Tasks)
	}
	if got := minutes(*path.UnattributedMS); got != 5+40 {
		t.Errorf("unattributed = %d min, want the 5 before the analysis existed and the 40 after it", got)
	}
	if got := minutes(*report.Time.PostImplementation.MS); got != 55 {
		t.Errorf("post-implementation = %d min, want 55 from the last merge before the analysis", got)
	}
}

// A damaged record can place a task's creation after its own settlement, which
// must not make the task its own predecessor.
func TestCriticalPathEndsOnContradictoryTimes(t *testing.T) {
	report := Build(Input{State: runOf(20, merged("a", 15, 2, 10), merged("b", 0, 1, 5))})
	if steps := report.Time.CriticalPath.Tasks; len(steps) != 2 || steps[0].Task != "b" || steps[1].Task != "a" {
		t.Errorf("path = %+v, want b then a", steps)
	}
}

func TestBlocksCountEveryEntryIntoBlocked(t *testing.T) {
	task := models.Task{ID: "a", Status: models.TaskStatusBlocked, Created: minute(0), History: []models.TaskHistoryEntry{
		event(1, models.TaskEventRecoveryFreshFailed, ""), event(2, models.TaskEventUnblocked, "operator"),
		event(3, models.TaskEventBlocked, "coder-1"), event(4, models.TaskEventRecoveryFreshFailed, ""), // still the same block
	}}
	wantCount(t, "blocks", Build(Input{State: runOf(10, task)}).Outcome.Blocks, 2, -1)
}

// The queue a task is still in shows which reviewer it waits for.
func TestApprovalThatMayNotBeTheLast(t *testing.T) {
	task := models.Task{ID: "a", Status: "HALF_APPROVED", Created: minute(0), History: []models.TaskHistoryEntry{
		event(0, models.TaskEventClaimed, "coder-1"), event(1, models.TaskEventSubmittedForReview, "coder-1"),
		event(2, models.TaskEventClaimed, "code-reviewer-1"), event(3, models.TaskEventApproved, "code-reviewer-1"),
	}}
	report := Build(Input{State: runOf(10, task), PartlyApproved: []models.TaskStatus{"HALF_APPROVED"}})
	if queue, merge := queueNamed(t, report, PhaseReviewQueue), queueNamed(t, report, PhaseMergeWait); queue.Eligible != 2 || merge.Eligible != 0 {
		t.Errorf("review queue %+v, merge wait %+v, want the task queued for its second reviewer", queue, merge)
	}

	// Superseded after an approval: nothing says what it was waiting for.
	task.Status = models.TaskStatusSuperseded
	task.History = append(task.History, event(9, models.TaskEventSuperseded, "orchestrator-1"))
	report = Build(Input{State: runOf(10, task)})
	if merge := queueNamed(t, report, PhaseMergeWait); merge.MedianMS != nil || merge.Eligible != 1 {
		t.Errorf("merge wait = %+v, want one stay of unknown length", merge)
	}
	if got := minutes(*report.Time.CriticalPath.UnattributedMS); got != 6+1 {
		t.Errorf("unattributed = %d min, want the 6 nobody can place and the 1 after", got)
	}
	wantPathToCoverElapsed(t, report)
}

// GIVEN a boundary no record dates, or one that contradicts the record before
// it, THEN the stay is counted but not measured and its time has no phase.
func TestUndatedBoundariesAreNotMeasured(t *testing.T) {
	undated := time.Time{}
	for _, tc := range []struct {
		name         string
		created      time.Time
		claimed      time.Time
		wait, work   int // -1 when unknown
		unattributed int
	}{
		{"all dated", minute(0), minute(4), 4, 6, 0},
		{"a claim at the creation is a measured zero", minute(4), minute(4), 0, 6, 4},
		{"no claim time", minute(0), undated, -1, -1, 10},
		{"no creation time", undated, minute(4), -1, 6, 4},
		{"created after the claim", minute(7), minute(4), -1, 6, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agent := "coder-1"
			report := Build(Input{State: runOf(10, models.Task{ID: "a", Status: models.TaskStatusMerged, Created: tc.created, History: []models.TaskHistoryEntry{
				{Time: tc.claimed, Event: models.TaskEventClaimed, Agent: &agent}, event(10, models.TaskEventMerged, "coder-1"),
			}})})
			claim := queueNamed(t, report, PhaseClaimWait)
			if claim.Eligible != 1 {
				t.Errorf("claim wait = %+v, want one stay", claim)
			}
			if tc.wait < 0 && (claim.MedianMS != nil || claim.Basis != BasisUnavailable) || tc.wait >= 0 && (claim.MedianMS == nil || minutes(*claim.MedianMS) != tc.wait) {
				t.Errorf("claim wait = %+v, want %d min", claim, tc.wait)
			}
			if got := minutes(report.Time.CriticalPath.PhasesMS[PhaseWork]); got != max(tc.work, 0) {
				t.Errorf("work = %d min, want %d", got, tc.work)
			}
			if got := minutes(*report.Time.CriticalPath.UnattributedMS); got != tc.unattributed {
				t.Errorf("unattributed = %d min, want %d", got, tc.unattributed)
			}
			wantPathToCoverElapsed(t, report)
		})
	}
}

func TestUndatedMergeIsNotDatedByItsApproval(t *testing.T) {
	task := models.Task{ID: "a", Status: models.TaskStatusMerged, Created: minute(0), History: []models.TaskHistoryEntry{
		event(0, models.TaskEventClaimed, "coder-1"), event(1, models.TaskEventSubmittedForReview, "coder-1"),
		event(2, models.TaskEventClaimed, "code-reviewer-1"), event(4, models.TaskEventApproved, "code-reviewer-1"),
		{Event: models.TaskEventMerged},
	}}
	report := Build(Input{State: runOf(10, task)})
	if last := report.Outcome.Milestones.LastTaskTerminal; last != nil {
		t.Errorf("last settlement = %s, want none recorded", last)
	}
	if merge := queueNamed(t, report, PhaseMergeWait); merge.MedianMS != nil || merge.Eligible != 1 {
		t.Errorf("merge wait = %+v, want one stay of unknown length", merge)
	}
}

func TestUndatedDependencyLeavesTheWaitUnknown(t *testing.T) {
	dependency := merged("dep", 0, 1, 3)
	dependency.History[1].Time = time.Time{}
	for name, tasks := range map[string][]models.Task{
		"undated": {dependency, merged("a", 0, 5, 9, "dep")},
		"deleted": {merged("a", 0, 5, 9, "dep")},
	} {
		report := Build(Input{State: runOf(10, tasks...)})
		if wait := queueNamed(t, report, PhaseDependencyWait); wait.MedianMS != nil || wait.Eligible != 1 {
			t.Errorf("%s: dependency wait = %+v, want one of unknown length", name, wait)
		}
		wantPathToCoverElapsed(t, report)
	}
}

func TestRunWithoutABoundHasNoElapsedTime(t *testing.T) {
	stopped := minute(20)
	for name, change := range map[string]func(*models.State){
		"no start":           func(s *models.State) { s.Goal.Created = time.Time{} },
		"stopped, no time":   func(s *models.State) { s.Config.ModeChangedAt = nil },
		"stopped at zero":    func(s *models.State) { s.Config.ModeChangedAt = &time.Time{} },
		"completed, no time": func(s *models.State) { s.Goal.Status, s.Config = models.GoalStatusCompleted, models.Config{} },
		"ends before it starts": func(s *models.State) {
			s.Goal.Created, s.Config.ModeChangedAt = minute(30), &stopped
		},
	} {
		t.Run(name, func(t *testing.T) {
			state := runOf(100, merged("a", 0, 1, 10))
			change(state)
			report := Build(Input{State: state, Now: minute(500)})
			if report.Time.Elapsed.MS != nil || report.Time.CriticalPath.UnattributedMS != nil || len(report.Time.CriticalPath.PhasesMS) != 0 {
				t.Errorf("time = %+v, want no elapsed time and no path", report.Time)
			}
			wantCount(t, "tasks", report.Outcome.Tasks, 1, -1)
		})
	}
}

func TestWaitsKeepUnknownApartFromZero(t *testing.T) {
	held := models.Task{ID: "held", Status: models.TaskStatusMerged, Created: minute(0), History: []models.TaskHistoryEntry{
		event(0, models.TaskEventClaimed, "coder-1"), event(5, models.TaskEventSubmittedForReview, "coder-1"),
		event(9, models.TaskEventApproved, "code-reviewer-1"), event(9, models.TaskEventMerged, "coder-1"),
	}}
	waiting := models.Task{ID: "waiting", Status: "DRAFT_CODE", Created: minute(90)}
	report := Build(Input{State: runOf(100, held, waiting)})

	review := queueNamed(t, report, PhaseReviewQueue)
	if review.MedianMS != nil || review.Basis != BasisUnavailable || review.Eligible != 1 {
		t.Errorf("review queue = %+v, want one eligible and none measured", review)
	}
	claim := queueNamed(t, report, PhaseClaimWait)
	if *claim.MedianMS != 0 || claim.Observed != 1 || claim.Eligible != 2 || claim.Coverage != CoveragePartial {
		t.Errorf("claim wait = %+v, want a measured zero for 1 of 2", claim)
	}
	rework := queueNamed(t, report, PhaseReworkWait)
	if rework.MedianMS != nil || rework.Coverage != CoverageComplete || rework.Eligible != 0 {
		t.Errorf("rework wait = %+v, want nothing to measure", rework)
	}
}

func TestDurationsUseTheUnionForWallClock(t *testing.T) {
	d := durations([]interval{{minute(0), minute(10)}, {minute(5), minute(12)}, {minute(20), minute(21)}, {minute(6), minute(7)}}, computed("x", 4, 4))
	if minutes(*d.WallClockMS) != 13 || minutes(*d.MedianMS) != 1 || minutes(*d.P95MS) != 10 {
		t.Errorf("durations = %d wall, %d median, %d p95 min, want 13, 1 and 10", minutes(*d.WallClockMS), minutes(*d.MedianMS), minutes(*d.P95MS))
	}
}

func TestRunEnd(t *testing.T) {
	ended := minute(30)
	state := runOf(50)
	if got := Build(Input{State: state}).End; !got.Equal(minute(50)) {
		t.Errorf("a stopped run ends at %s, want the stop", got)
	}
	state.Goal.Status, state.Sprint.Timeline.Ended = models.GoalStatusCompleted, &ended
	report := Build(Input{State: state})
	if !report.End.Equal(ended) || !report.Outcome.Complete || report.Outcome.Milestones.GoalCompleted == nil {
		t.Errorf("a completed run = %s, %+v, want the completion", report.End, report.Outcome)
	}
	state.Goal.Status, state.Sprint.Timeline.Ended, state.Config.Mode = models.GoalStatusInProgress, nil, models.SystemModeRunning
	if got := Build(Input{State: state, Now: minute(77)}).End; !got.Equal(minute(77)) {
		t.Errorf("a running run ends at %s, want now", got)
	}
}

func TestFindingsByRound(t *testing.T) {
	reject := func(m int, reason string) models.TaskHistoryEntry {
		entry := event(m, models.TaskEventRejected, "code-reviewer-1")
		entry.Reason = &reason
		return entry
	}
	task := models.Task{ID: "a", RolePair: "coding-pair", Status: models.TaskStatusMerged, Created: minute(0), History: []models.TaskHistoryEntry{
		event(1, models.TaskEventSubmittedForReview, "coder-1"),
		reject(2, "Blockers: 3\n- [blocker] a/x.go:10 — one\n- [blocker] a/x.go:90 — two\n- [blocker] something global\n\nConcerns: 1\n- [concern] b.go:1 — no"),
		reject(3, "Blockers: 2\n- [blocker] a/x.go:12 — moved\n- [blocker] plan.md#Task 1 — new"),
		reject(4, "Blockers: 2\n- [blocker] only.go:1 — one listed"),
		reject(5, "prose"),
		event(6, models.TaskEventApproved, "code-reviewer-1"), event(7, models.TaskEventMerged, "coder-1"),
	}}
	rounds := Build(Input{State: runOf(10, task)}).Reviews.Rounds
	want := []Round{
		{Round: 1, Rejections: 1, Blockers: 3, AtNewFile: 2, WithoutPlace: 1},
		{Round: 2, Rejections: 1, Blockers: 2, AtNewFile: 1, AtCitedFile: 1},
		{Round: 3, Rejections: 1, Unparsed: 1},
		{Round: 4, Rejections: 1, Unparsed: 1},
	}
	if len(rounds.Rounds) != len(want) || rounds.Observed != 2 || rounds.Eligible != 4 {
		t.Fatalf("rounds = %+v", rounds)
	}
	for i := range want {
		if rounds.Rounds[i] != want[i] {
			t.Errorf("round %d = %+v, want %+v", i+1, rounds.Rounds[i], want[i])
		}
	}
}

// A generation can repeat an earlier finding, and two assessments of one
// generation can share one.
func TestDeepReviewCountsEachFindingOnce(t *testing.T) {
	assessed := func(task string, findings ...string) models.DeepReviewAssessment {
		assessment := models.DeepReviewAssessment{TaskID: task}
		for _, id := range findings {
			assessment.Findings = append(assessment.Findings, models.DeepReviewFinding{ID: id, Priority: "P1"})
		}
		return assessment
	}
	state := runOf(10)
	state.Goal.Integration = &models.IntegrationLifecycle{
		DeepReviews:     []models.IntegrationGlobalGeneration{{Generation: 1, AnalysisTaskID: "g1"}, {Generation: 2, AnalysisTaskID: "g2"}},
		DeepAssessments: []models.DeepReviewAssessment{assessed("g1", "x", "y"), assessed("g1", "y"), assessed("g2", "y", "z")},
	}
	deep := Build(Input{State: state}).Reviews.Deep
	if len(deep) != 2 || deep[0].Findings != 2 || deep[0].New != 2 || deep[1].Findings != 2 || deep[1].New != 1 || deep[1].ByPriority["P1"] != 2 {
		t.Errorf("deep review = %+v, want 2 findings, then 2 of which 1 new", deep)
	}
}

// GIVEN a checkpoint made for the doer's claim, THEN a reviewer's claim leaves
// it standing and only a new doer claim asks for another.
func TestCheckpointLapsesFollowTheDoersClaim(t *testing.T) {
	task := models.Task{ID: "a", Status: "DRAFT_CODE", Created: minute(0), History: []models.TaskHistoryEntry{
		event(1, models.TaskEventClaimed, "coder-1"), event(2, models.TaskEventPreExecutionCheckpoint, "coder-1"),
		event(3, models.TaskEventSubmittedForReview, "coder-1"), event(4, models.TaskEventClaimed, "code-reviewer-1"),
		event(5, models.TaskEventRejected, "code-reviewer-1"), event(6, models.TaskEventSubmittedForReview, "coder-1"),
	}}
	wantCount(t, "same claim", Build(Input{State: runOf(10, task)}).Checkpoints.Lapses, 0, 2)
	task.History = append(task.History, event(7, models.TaskEventRejected, "code-reviewer-1"),
		event(8, models.TaskEventReclaimedAfterRejection, "coder-1"), event(9, models.TaskEventSubmittedForReview, "coder-1"))
	wantCount(t, "new claim", Build(Input{State: runOf(10, task)}).Checkpoints.Lapses, 1, 3)
}
