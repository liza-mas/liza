package ops

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// GH #260: auto transitions and checkpoints.

// autoSourceProject persists an IN_PROGRESS sprint planning exactly tasks.
func autoSourceProject(t *testing.T, mutate func(*models.State), tasks ...models.Task) (string, *db.Blackboard) {
	t.Helper()
	root, statePath := setupReplanTest(t)
	state := testhelpers.CreateValidState()
	state.Sprint.Status = models.SprintStatusInProgress
	state.Tasks = tasks
	state.Sprint.Scope.Planned = nil
	for _, task := range tasks {
		state.Sprint.Scope.Planned = append(state.Sprint.Scope.Planned, task.ID)
	}
	if mutate != nil {
		mutate(state)
	}
	return root, testhelpers.WriteInitialState(t, statePath, state)
}

func readBoard(t *testing.T, bb *db.Blackboard) *models.State {
	t.Helper()
	state, err := bb.Read()
	if err != nil {
		t.Fatal(err)
	}
	return state
}

// A hard checkpoint can be open while an auto source merges. Every planned task
// is then terminal, but the sprint still owes the source's children.
func TestResumeWithPendingAutoTransitionContinuesSprint(t *testing.T) {
	// GIVEN a hard checkpoint over a merged source its auto transition has not expanded
	root, bb := autoSourceProject(t, func(s *models.State) {
		at := time.Now().UTC()
		s.Sprint.Status = models.SprintStatusCheckpoint
		s.Sprint.Timeline.CheckpointAt = &at
	}, handoffPlan("auto", "architecture-main-pair"))

	// WHEN the operator resumes
	if _, err := Resume(root, "human"); err != nil {
		t.Fatal(err)
	}

	// THEN the sprint stays open for the next automatic pass (a hard checkpoint's
	// resume runs none itself), which plans the child
	if status := readBoard(t, bb).Sprint.Status; status != models.SprintStatusInProgress {
		t.Fatalf("sprint = %s, want IN_PROGRESS", status)
	}
	if _, err := ExecuteTransitionsReportWith(root, "auto", AdmitReviewed); err != nil {
		t.Fatal(err)
	}
	state := readBoard(t, bb)
	if !state.FindTask("auto").TransitionsExecuted["arch-decompose"] || len(state.Sprint.Scope.Planned) != 2 {
		t.Fatalf("transitions %v, planned %v; want arch-decompose and its child", state.FindTask("auto").TransitionsExecuted, state.Sprint.Scope.Planned)
	}
}

// A refused auto transition reaches no checkpoint a human reads, so it alerts,
// once however often the pass retries.
func TestRefusedAutoTransitionAlertsOnce(t *testing.T) {
	badOutput := handoffPlan("auto", "integration-pair")
	badOutput.Output[0].DependsOn = []string{"7"}

	retired := testhelpers.BuildTaskByStatus("retired", models.TaskStatusSuperseded, time.Now().UTC())
	retired.SupersededBy = []string{"missing"}
	badDependency := handoffPlan("auto", "integration-pair", "retired")

	for name, tasks := range map[string][]models.Task{
		"refused by the transition":        {badOutput},
		"refused by dependency resolution": {badDependency, retired},
	} {
		t.Run(name, func(t *testing.T) {
			root, _ := autoSourceProject(t, nil, tasks...)
			for pass := 1; pass <= 2; pass++ {
				report, err := ExecuteTransitionsReportWith(root, "auto", AdmitReviewed)
				if err != nil {
					t.Fatal(err)
				}
				if len(report.Failures) != 1 || report.Failures[0].SourceTaskID != "auto" || len(report.Results) != 0 {
					t.Fatalf("fixture: pass %d report = %+v, want one refusal of auto", pass, report)
				}
				if alerts := d172Alerts(t, root); strings.Count(alerts, "task auto transition integration-to-fix") != 1 {
					t.Fatalf("pass %d alerts = %q, want exactly one naming the refused transition", pass, alerts)
				}
			}
		})
	}
}

// The status precondition holds for the state that is written, not only for the
// one first read.
func TestSprintCheckpointKeepsCompetingCheckpoint(t *testing.T) {
	// GIVEN a transition checkpoint committed between the first read and the write
	root, bb := autoSourceProject(t, nil, testhelpers.BuildTaskByStatus("active", models.TaskStatusImplementing, time.Now().UTC()))
	at := time.Now().UTC().Add(-time.Second).Truncate(time.Millisecond)
	sprintCheckpointBeforeModifyTestHook = func() {
		if err := bb.Modify(func(s *models.State) error {
			s.Sprint.Status = models.SprintStatusCheckpoint
			s.Sprint.CheckpointTrigger = models.CheckpointTriggerPlanningComplete
			s.Sprint.Timeline.CheckpointAt = &at
			return nil
		}); err != nil {
			t.Errorf("competing checkpoint: %v", err)
		}
	}
	t.Cleanup(func() { sprintCheckpointBeforeModifyTestHook = nil })

	// WHEN another checkpoint reaches its write
	_, err := SprintCheckpoint(root, "")

	// THEN it is refused and the competing one is intact
	if !errors.Is(err, ErrSprintAlreadyCheckpoint) {
		t.Errorf("err = %v, want ErrSprintAlreadyCheckpoint", err)
	}
	sprint := readBoard(t, bb).Sprint
	if sprint.CheckpointTrigger != models.CheckpointTriggerPlanningComplete || sprint.Timeline.CheckpointAt == nil || !sprint.Timeline.CheckpointAt.Equal(at) {
		t.Errorf("checkpoint = %q at %v, want the competing PLANNING_COMPLETE at %v", sprint.CheckpointTrigger, sprint.Timeline.CheckpointAt, at)
	}
}

// allSettledTask is a delivered task that owes nothing.
func allSettledTask() models.Task {
	task := testhelpers.BuildTaskByStatus("done", models.TaskStatusMerged, time.Now().UTC())
	task.RolePair = "coding-pair"
	return task
}

// An agent's checkpoint is written for the reason it was admitted for, or not
// at all: both reads can admit it for different reasons.
func TestAgentSprintCheckpointBindsReasonToWrite(t *testing.T) {
	planReady := func(s *models.State) {
		s.Tasks = append(s.Tasks, handoffPlan("manual", "code-planning-pair"))
		s.Sprint.Scope.Planned = append(s.Sprint.Scope.Planned, "manual")
	}
	planExpanded := func(s *models.State) {
		s.FindTask("manual").TransitionsExecuted = map[string]bool{"code-plan-to-coding": true}
	}
	for _, tc := range []struct {
		name           string
		tasks          []models.Task
		transitionOnly bool
		between        func(*models.State)
		want           error
	}{
		{name: "complete sprint gains a pending plan", tasks: []models.Task{allSettledTask()}, between: planReady, want: ErrCheckpointReasonChanged},
		{name: "pending plan expands, leaving a complete sprint", tasks: []models.Task{handoffPlan("manual", "code-planning-pair")}, between: planExpanded, want: ErrCheckpointReasonChanged},
		{name: "pending plan expands, hand-off request", tasks: []models.Task{handoffPlan("manual", "code-planning-pair")}, transitionOnly: true, between: planExpanded, want: ErrNoCheckpointDue},
		{name: "complete sprint gains work", tasks: []models.Task{allSettledTask()}, between: func(s *models.State) {
			s.Tasks = append(s.Tasks, testhelpers.BuildTaskByStatus("new", models.TaskStatusImplementing, time.Now().UTC()))
			s.Sprint.Scope.Planned = append(s.Sprint.Scope.Planned, "new")
		}, want: ErrNoCheckpointDue},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// GIVEN a state change committed between the first read and the write
			root, bb := autoSourceProject(t, nil, tc.tasks...)
			reached := false
			sprintCheckpointBeforeModifyTestHook = func() {
				reached = true
				if err := bb.Modify(func(s *models.State) error { tc.between(s); return nil }); err != nil {
					t.Errorf("competing write: %v", err)
				}
			}
			t.Cleanup(func() { sprintCheckpointBeforeModifyTestHook = nil })

			// WHEN the agent checkpoints
			_, err := AgentSprintCheckpoint(root, tc.transitionOnly)

			// THEN nothing is published
			if !reached {
				t.Fatalf("fixture: the first read already refused (%v)", err)
			}
			if !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
			if sprint := readBoard(t, bb).Sprint; sprint.Status != models.SprintStatusInProgress || sprint.Timeline.CheckpointAt != nil {
				t.Errorf("sprint = %s at %v, want no checkpoint", sprint.Status, sprint.Timeline.CheckpointAt)
			}
			if _, err := os.Stat(paths.New(root).SprintSummaryPath()); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("summary published (stat: %v)", err)
			}
		})
	}
}

// The trigger written is the admitted reason. Resolving it again from a pipeline
// file that no longer loads would turn a hand-off gate into a hard pause.
func TestAgentSprintCheckpointWritesAdmittedTrigger(t *testing.T) {
	// GIVEN a pending plan admitted with a pipeline that then becomes unreadable
	root, bb := autoSourceProject(t, nil, handoffPlan("manual", "code-planning-pair"))
	detCtx, err := LoadDetectionContext(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.New(root).FrozenPipelinePath(), []byte("pipeline: ["), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadDetectionContext(root); err == nil {
		t.Fatal("fixture: the pipeline still loads")
	}

	// WHEN the agent checkpoints
	result, err := agentSprintCheckpoint(root, detCtx, false)

	// THEN the hand-off gate is written
	if err != nil {
		t.Fatal(err)
	}
	if sprint := readBoard(t, bb).Sprint; result.Trigger != models.CheckpointTriggerPlanningComplete || sprint.CheckpointTrigger != result.Trigger {
		t.Errorf("trigger = %q, written %q; want PLANNING_COMPLETE", result.Trigger, sprint.CheckpointTrigger)
	}
}

// Each auto transition of a source owes its own children: one that ran does not
// settle another that was refused.
func TestSourceWithTwoAutoTransitionsStaysPendingUntilBothRan(t *testing.T) {
	const first, second = "integration-to-fix", "integration-to-audit"
	for _, tc := range []struct {
		name     string
		executed []string
		mutate   func(*models.Task)
		want     bool
	}{
		{name: "none ran", want: true},
		{name: "first ran", executed: []string{first}, want: true},
		{name: "second ran", executed: []string{second}, want: true},
		{name: "both ran", executed: []string{first, second}},
		{name: "first ran, then replanned", executed: []string{first, models.ReplannedTransition}},
		{name: "first ran, then retired", executed: []string{first}, mutate: func(task *models.Task) {
			task.PlanCheck = &models.PlanCheck{Verdict: models.PlanCheckRetired, By: "human", At: time.Now().UTC()}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// GIVEN a merged source, its delivered children and a finished sprint
			source := handoffPlan("auto", "integration-pair")
			for _, name := range tc.executed {
				if source.TransitionsExecuted == nil {
					source.TransitionsExecuted = map[string]bool{}
				}
				source.TransitionsExecuted[name] = true
			}
			if tc.mutate != nil {
				tc.mutate(&source)
			}
			root, bb := autoSourceProject(t, nil, source, allSettledTask())
			addSecondIntegrationTransition(t, root, second)
			detCtx, err := LoadDetectionContext(root)
			if err != nil {
				t.Fatal(err)
			}

			// THEN the sprint is complete only when no auto transition is left
			state := readBoard(t, bb)
			if got := detCtx.PlanHandoff.HasPendingAutoHandoff(state); got != tc.want {
				t.Errorf("HasPendingAutoHandoff = %t, want %t", got, tc.want)
			}
			if got := allPlannedTasksSettled(state, detCtx); got == tc.want {
				t.Errorf("allPlannedTasksSettled = %t, want %t", got, !tc.want)
			}
		})
	}

	t.Run("the retry runs the one left", func(t *testing.T) {
		source := handoffPlan("auto", "integration-pair")
		root, bb := autoSourceProject(t, nil, source)
		if _, err := RetryAutoTransitions(root); err != nil {
			t.Fatal(err)
		}
		addSecondIntegrationTransition(t, root, second)

		report, err := RetryAutoTransitions(root)
		if err != nil {
			t.Fatal(err)
		}
		if len(report.Results) != 1 || !readBoard(t, bb).FindTask("auto").TransitionsExecuted[second] {
			t.Fatalf("report = %+v, want %s executed", report, second)
		}
	})
}

// addSecondIntegrationTransition gives integration-pair another auto transition.
func addSecondIntegrationTransition(t *testing.T, root, name string) {
	t.Helper()
	path := paths.New(root).FrozenPipelinePath()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const anchor = "        - name: integration-to-fix\n"
	if strings.Count(string(data), anchor) != 1 {
		t.Fatalf("fixture: %q not found once in the pipeline", anchor)
	}
	added := "        - name: " + name + "\n" + `          task-slug: audit
          from: integration-pair.approved
          to: coding-pair.initial
          trigger: auto
          cardinality: per-subtask
`
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), anchor, added+anchor, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A Deep Review report past its repair limit is never expanded. It must neither
// hold the sprint open nor pass for a finished goal.
func TestExhaustedDeepReviewIsNeitherPendingNorComplete(t *testing.T) {
	first := progressAnalysis("deep-1", "deep:1", models.IntegrationAnalysisPhaseDeep, 1, "source-1")
	second := progressAnalysis("deep-2", "deep:2", models.IntegrationAnalysisPhaseDeep, 2, "source-2")
	first.TransitionsExecuted = map[string]bool{"deep-review-to-fix": true}
	for _, task := range []*models.Task{&first, &second} {
		task.RolePair = "deep-review-pair"
		task.Status = models.TaskStatusMerged
		task.Output = handoffPlan("x", "deep-review-pair").Output
	}
	root, statePath := setupReplanTest(t)
	testhelpers.SetupTestGitRepo(t, root)
	base := "0123456789012345678901234567890123456789"
	state := testhelpers.CreateValidState()
	state.Sprint.Status = models.SprintStatusInProgress
	state.Tasks = []models.Task{first, second}
	state.Sprint.Scope.Planned = []string{first.ID, second.ID}
	state.Config.DeepReview = &models.DeepReviewConfig{Enabled: true, RepairRoundLimit: 1}
	state.Goal.BaseCommit = &base
	state.Goal.Integration = &models.IntegrationLifecycle{DeepReviews: []models.IntegrationGlobalGeneration{
		{AnalysisTaskID: first.ID, Verdict: models.IntegrationAnalysisVerdictFindings},
		{AnalysisTaskID: second.ID, Verdict: models.IntegrationAnalysisVerdictFindings},
	}}
	bb := testhelpers.WriteInitialState(t, statePath, state)
	domain, err := LoadPlanHandoffDomain(root)
	if err != nil {
		t.Fatal(err)
	}

	if domain.HasPendingAutoHandoff(state) {
		t.Error("a report whose repairs are refused is pending")
	}
	if _, err := AgentSprintCheckpoint(root, false); !errors.Is(err, ErrNoCheckpointDue) {
		t.Errorf("agent checkpoint = %v, want ErrNoCheckpointDue", err)
	}
	if status := readBoard(t, bb).Sprint.Status; status != models.SprintStatusInProgress {
		t.Errorf("sprint = %s, want IN_PROGRESS", status)
	}
	// The limit alone decides: raised, the same report is pending again.
	state.Config.DeepReview.RepairRoundLimit = 2
	if !domain.HasPendingAutoHandoff(state) {
		t.Error("the report is not pending under a raised repair limit")
	}
}

// RetryAutoTransitions acts on a snapshot; a gate that closed since then must
// win, before the attempt stamp and before any child.
func TestRetryAutoTransitionsJudgesGateUnderLock(t *testing.T) {
	open := func(*models.State) {}
	for _, tc := range []struct {
		name  string
		gate  func(*models.State)
		gated bool
	}{
		{name: "running", gate: open},
		{name: "paused", gate: func(s *models.State) { s.Config.Mode = models.SystemModePaused }, gated: true},
		{name: "stopped", gate: func(s *models.State) { s.Config.Mode = models.SystemModeStopped }, gated: true},
		{name: "tripped", gate: func(s *models.State) { s.Config.Mode = models.SystemModeCircuitBreakerTripped }, gated: true},
		{name: "active HALT", gate: func(s *models.State) {
			s.CircuitBreaker.CurrentResponse = &models.CircuitBreakerResponse{Response: models.CircuitBreakerResponseHalt, Timestamp: time.Now().UTC()}
		}, gated: true},
		{name: "breaker checkpoint", gate: func(s *models.State) {
			s.CircuitBreaker.CurrentResponse = &models.CircuitBreakerResponse{Response: models.CircuitBreakerResponseCheckpoint, Timestamp: time.Now().UTC()}
		}, gated: true},
		{name: "sprint checkpoint", gate: func(s *models.State) { s.Sprint.Status = models.SprintStatusCheckpoint }, gated: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root, bb := autoSourceProject(t, tc.gate, handoffPlan("auto", "integration-pair"))
			before := readBoard(t, bb)

			_, err := RetryAutoTransitions(root)

			after := readBoard(t, bb)
			if !tc.gated {
				if err != nil || len(after.Tasks) != 2 {
					t.Fatalf("open gate: err %v, %d tasks; want the child", err, len(after.Tasks))
				}
				return
			}
			if !errors.Is(err, ErrAutoTransitionsGated) {
				t.Errorf("err = %v, want ErrAutoTransitionsGated", err)
			}
			if len(after.Tasks) != 1 || after.Sprint.Timeline.TransitionsAttemptedAt != nil || after.MutationSequence != before.MutationSequence {
				t.Errorf("gated pass wrote: %d tasks, attempted at %v, sequence %d -> %d",
					len(after.Tasks), after.Sprint.Timeline.TransitionsAttemptedAt, before.MutationSequence, after.MutationSequence)
			}

			// Reviewer PreWork's pass keeps its own semantics: no gate of its own.
			if report, err := ExecuteTransitionsReportWith(root, "auto", AdmitReviewed); err != nil || len(report.Results) != 1 {
				t.Errorf("ungated pass = %+v, %v; want one transition", report, err)
			}
		})
	}
}
