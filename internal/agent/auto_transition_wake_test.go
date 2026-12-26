package agent

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/prompts"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// GH #260: a merged source whose applicable transitions are all auto is
// expanded by an automatic pass, not by an orchestrator checkpoint.

// autoSourceTask is a merged task whose only applicable transition is auto:
// integration-to-fix for integration-pair, arch-decompose for
// architecture-main-pair.
func autoSourceTask(id, rolePair string) models.Task {
	task := handoffPlanTask(id)
	task.RolePair = rolePair
	return task
}

func activeCodingTask(id string) models.Task {
	task := testhelpers.BuildTaskByStatus(id, models.TaskStatusImplementing, time.Now().UTC())
	task.RolePair = "coding-pair"
	return task
}

func writeHandoffProject(t *testing.T, tasks ...models.Task) (string, *db.Blackboard) {
	t.Helper()
	root := t.TempDir()
	statePath, _ := testhelpers.SetupLizaDir(t, root)
	return root, testhelpers.WriteInitialState(t, statePath, handoffState(tasks...))
}

func TestAutoExpandingSourceDoesNotWakePlanningComplete(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra []models.Task
		want  OrchestratorWakeTrigger
		count int
	}{
		{name: "beside active work", extra: []models.Task{activeCodingTask("active")}, want: WakeTriggerNone},
		{name: "beside a manually gated plan", extra: []models.Task{activeCodingTask("active"), handoffPlanTask("manual")}, want: WakeTriggerPlanningComplete, count: 1},
	} {
		for _, rolePair := range []string{"slice-integration-pair", "integration-pair", "architecture-main-pair", "code-planning-main-pair"} {
			t.Run(tc.name+"/"+rolePair, func(t *testing.T) {
				// GIVEN a merged source that only an auto transition expands
				root, bb := writeHandoffProject(t, append([]models.Task{autoSourceTask("auto", rolePair)}, tc.extra...)...)

				// WHEN the orchestrator looks for work before that transition ran
				result := persistedWake(t, root, bb)

				// THEN only plans it must hand off count
				if result.Trigger != tc.want || result.Count != tc.count {
					t.Fatalf("wake = %s (count %d), want %s (count %d)", result.Trigger, result.Count, tc.want, tc.count)
				}
			})
		}
	}
}

// Without the PLANNING_COMPLETE wake, a sprint holding only such a source must
// not read as complete: its children do not exist yet.
func TestPendingAutoTransitionKeepsSprintOpen(t *testing.T) {
	// GIVEN a sprint whose only planned task is a merged, unexpanded auto source
	root, bb := writeHandoffProject(t, autoSourceTask("auto", "architecture-main-pair"))
	state := mustReadState(t, bb)
	detCtx, err := ops.LoadDetectionContext(root)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("wake selection", func(t *testing.T) {
		if result := persistedWake(t, root, bb); result.ShouldWake() {
			t.Fatalf("wake = %s, want none before the auto transition ran", result.Trigger)
		}
	})
	t.Run("revalidation of a selected completion wake", func(t *testing.T) {
		for _, selected := range []OrchestratorWakeTrigger{WakeTriggerSprintComplete, WakeTriggerCodingComplete} {
			result, _ := revalidateOrchestratorWake(state, OrchestratorWakeResult{Trigger: selected, Count: 1},
				detCtx.SprintTerminals, detCtx.PlanningPairs, detCtx.PlanHandoff, detCtx.ManyToOneTransitions, nil)
			if result.ShouldWake() {
				t.Errorf("selected %s revalidated to %s, want none", selected, result.Trigger)
			}
		}
	})
	t.Run("standalone dashboard selection", func(t *testing.T) {
		trigger := prompts.SelectOrchestratorWake(resolveOrchestratorDashboardInput(state, root, "orchestrator-1"))
		if slices.Contains([]prompts.WakeTrigger{prompts.WakePlanningComplete, prompts.WakeSprintComplete, prompts.WakeCodingComplete}, trigger) {
			t.Fatalf("dashboard wake = %s, want no hand-off or completion wake", trigger)
		}
	})
}

// A source no pass will expand must not hold the sprint open.
func TestCycleBlockedAutoSourceDoesNotKeepSprintOpen(t *testing.T) {
	blocked := autoSourceTask("auto", "architecture-main-pair")
	blocked.History = append(blocked.History, models.TaskHistoryEntry{
		Time: time.Now().UTC(), Event: models.TaskEventTransitionCycleBlocked,
		Extra: map[string]any{"transition": "arch-decompose", "cycle_members": []string{"auto"}},
	})
	root, bb := writeHandoffProject(t, blocked)

	if result := persistedWake(t, root, bb); result.Trigger != WakeTriggerSprintComplete {
		t.Fatalf("wake = %s, want SPRINT_COMPLETE", result.Trigger)
	}
}

// The self-heal repeats a checkpoint request the turn did not honor. When the
// hand-off it was for no longer exists, there is nothing to repeat.
func TestTransitionSelfHealWithoutPendingHandoffMakesNoCheckpoint(t *testing.T) {
	merged := testhelpers.BuildTaskByStatus("done", models.TaskStatusMerged, time.Now().UTC())
	merged.RolePair = "coding-pair"
	for name, task := range map[string]models.Task{"active scope": activeCodingTask("active"), "all-terminal scope": merged} {
		for _, trigger := range []OrchestratorWakeTrigger{WakeTriggerPlanningComplete, WakeTriggerManyToOneReady} {
			t.Run(name+"/"+string(trigger), func(t *testing.T) {
				root, bb := writeHandoffProject(t, task)

				selfHealCheckpoint(root, trigger)

				if sprint := mustReadState(t, bb).Sprint; sprint.Status != models.SprintStatusInProgress || sprint.Timeline.CheckpointAt != nil {
					t.Fatalf("sprint = %s, checkpoint_trigger %q; want no checkpoint", sprint.Status, sprint.CheckpointTrigger)
				}
			})
		}
	}
}

func TestSelfHealStillCheckpointsDueWork(t *testing.T) {
	merged := testhelpers.BuildTaskByStatus("done", models.TaskStatusMerged, time.Now().UTC())
	merged.RolePair = "coding-pair"
	for _, tc := range []struct {
		name        string
		task        models.Task
		wake        OrchestratorWakeTrigger
		wantTrigger string
		wantResumed models.SprintStatus
	}{
		{name: "pending manual plan", task: handoffPlanTask("manual"), wake: WakeTriggerPlanningComplete, wantTrigger: models.CheckpointTriggerPlanningComplete, wantResumed: models.SprintStatusInProgress},
		{name: "complete sprint", task: merged, wake: WakeTriggerSprintComplete, wantResumed: models.SprintStatusCompleted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, bb := writeHandoffProject(t, tc.task)

			if !selfHealCheckpoint(root, tc.wake) {
				t.Fatal("self-heal reported no checkpoint")
			}
			sprint := mustReadState(t, bb).Sprint
			if sprint.Status != models.SprintStatusCheckpoint || sprint.CheckpointTrigger != tc.wantTrigger {
				t.Fatalf("sprint = %s/%q, want CHECKPOINT/%q", sprint.Status, sprint.CheckpointTrigger, tc.wantTrigger)
			}
			if _, err := ops.Resume(root, "human"); err != nil {
				t.Fatal(err)
			}
			if got := mustReadState(t, bb).Sprint.Status; got != tc.wantResumed {
				t.Fatalf("resumed sprint = %s, want %s", got, tc.wantResumed)
			}
		})
	}
}

// Reviewer PreWork normally runs auto transitions. With no reviewer left, a
// source merged while the orchestrator already waits is expanded from the wait.
func TestOrchestratorWaitExpandsAutoSourceMergedWhileWaiting(t *testing.T) {
	withAbortTickInterval(t, 20*time.Millisecond)

	// GIVEN an orchestrator waiting on a sprint whose only task is still executing
	executing := autoSourceTask("auto", "architecture-main-pair")
	executing.Status = "ARCHITECTING_MAIN"
	root, bb := writeHandoffProject(t, executing)
	testhelpers.CreateSpecFile(t, root, "arch.md", "# Architecture\n")

	waiting := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	var woken []OrchestratorWakeTrigger
	detect := orchestratorWaitForWorkDetector
	t.Cleanup(func() { orchestratorWaitForWorkDetector = detect })
	orchestratorWaitForWorkDetector = func(projectRoot string, state *models.State, terminals []models.TaskStatus, pairs map[string]bool, m2o []ops.ManyToOneTransitionInfo) OrchestratorWakeResult {
		result := detect(projectRoot, state, terminals, pairs, m2o)
		if result.ShouldWake() {
			mu.Lock()
			woken = append(woken, result.Trigger)
			mu.Unlock()
		}
		once.Do(func() { close(waiting) })
		return result
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = (&orchestratorStrategy{}).WaitForWork(ctx, bb, orchestratorScipConfig(root), 20*time.Millisecond, 10*time.Second)
	}()
	// Registered after the detector's restore, so it runs first.
	t.Cleanup(func() { cancel(); <-done })
	select {
	case <-waiting:
	case <-done:
		t.Fatal("the wait ended before it looked for work")
	case <-ctx.Done():
		t.Fatal("the wait never looked for work")
	}

	// WHEN the task merges and no reviewer runs its auto transition
	if err := db.New(bb.GetStatePath()).Modify(func(s *models.State) error {
		s.FindTask("auto").Status = models.TaskStatusMerged
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// THEN the wait itself creates the children, without waking a model
	deadline := time.After(5 * time.Second)
	for {
		state := mustReadState(t, bb)
		if state.FindTask("auto").TransitionsExecuted["arch-decompose"] && len(state.Tasks) == 2 {
			break
		}
		select {
		case <-done:
			mu.Lock()
			defer mu.Unlock()
			t.Fatalf("the wait ended with wake %v before the auto transition ran", woken)
		case <-deadline:
			t.Fatalf("auto source still unexpanded: %d tasks", len(state.Tasks))
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	if len(woken) != 0 {
		t.Fatalf("orchestrator woke %v, want no wake", woken)
	}
}

// A refused attempt still commits its attempt stamp, and that write re-evaluates
// the wait. Only the interval keeps one refusal from becoming a loop.
func TestOrchestratorWaitRetriesRefusedAutoSourceOncePerInterval(t *testing.T) {
	withAbortTickInterval(t, 10*time.Millisecond)
	refused := autoSourceTask("auto", "integration-pair")
	refused.Output[0].DependsOn = []string{"7"} // no such sibling output
	root, bb := writeHandoffProject(t, refused)
	start := mustReadState(t, bb).MutationSequence

	wait := func(s *orchestratorStrategy, interval time.Duration) {
		t.Helper()
		if hasWork, err := s.WaitForWork(context.Background(), bb, orchestratorScipConfig(root), interval, 400*time.Millisecond); hasWork || err != nil {
			t.Fatalf("wait = %v, %v; want no work", hasWork, err)
		}
	}

	// WHEN one interval outlasts the wait, across its many ticks
	strategy := &orchestratorStrategy{}
	wait(strategy, time.Hour)
	state := mustReadState(t, bb)
	if state.Sprint.Timeline.TransitionsAttemptedAt == nil || len(state.Tasks) != 1 {
		t.Fatalf("fixture: attempted at %v, %d tasks; want one refused attempt", state.Sprint.Timeline.TransitionsAttemptedAt, len(state.Tasks))
	}
	if attempts := state.MutationSequence - start; attempts != 1 {
		t.Fatalf("attempts = %d within one interval, want 1", attempts)
	}

	// THEN a new wait of the same orchestrator inside the interval adds none
	wait(strategy, time.Hour)
	if attempts := mustReadState(t, bb).MutationSequence - start; attempts != 1 {
		t.Fatalf("attempts = %d after a second wait, want still 1", attempts)
	}
	// AND an elapsed interval retries
	wait(strategy, time.Millisecond)
	if attempts := mustReadState(t, bb).MutationSequence - start; attempts < 2 {
		t.Fatalf("attempts = %d after the interval elapsed, want a retry", attempts)
	}
}
