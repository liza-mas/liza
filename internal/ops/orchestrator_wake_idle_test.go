package ops

import (
	"slices"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// A BLOCKED task with no depends_on whose ask merged work settled wakes once
// when the run goes idle, and the next assessment ends that wake.
func TestIdleRunWakesBlockedTaskAfterLaterMerge(t *testing.T) {
	t.Parallel()
	root, stateFile := assessmentIdempotencyFixture(t)
	pr, _, err := loadResolver(root)
	if err != nil {
		t.Fatal(err)
	}
	modify := func(change func(*models.State)) {
		t.Helper()
		if err := db.For(stateFile).Modify(func(state *models.State) error { change(state); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	modify(func(state *models.State) { state.FindTask("target").DependsOn = nil })
	if _, err = AssessBlocked(root, "target", "await the platform owner", "orchestrator-1"); err != nil {
		t.Fatal(err)
	}
	// T0 = assessment, T1 = a later merge of an unrelated task; both in the
	// past so the next assessment lands after T1.
	t0 := time.Now().UTC().Add(-time.Hour)
	modify(func(state *models.State) {
		lastOrchestratorAssessment(state.FindTask("target")).Time = t0
		settler := testhelpers.BuildTaskByStatus("settler", models.TaskStatusMerged, t0.Add(-time.Hour))
		settler.SpecRef = state.Goal.SpecRef
		settler.History = append(settler.History, models.TaskHistoryEntry{Time: t0.Add(time.Minute), Event: models.TaskEventMerged})
		consumer := testhelpers.BuildTaskByStatus("consumer", models.TaskStatusReady, t0.Add(-time.Hour))
		consumer.SpecRef = state.Goal.SpecRef
		consumer.DependsOn = []string{"target"}
		state.Tasks = append(state.Tasks, settler, consumer)
	})

	state := readStateForTest(t, stateFile)
	if !slices.Contains(ActionableBlockedTaskIDs(state, pr), "target") || !slices.Contains(IdleRecheckTaskIDs(state, pr), "target") {
		t.Fatalf("idle run after a later merge must wake target as a re-check: %v", ActionableBlockedTaskIDs(state, pr))
	}
	if slices.Contains(ActionableBlockedTaskIDs(state, nil), "target") {
		t.Fatal("without a pipeline no run is judged idle")
	}

	t.Run("not while work is claimable", func(t *testing.T) {
		busy := readStateForTest(t, stateFile)
		claimable := testhelpers.BuildTaskByStatus("claimable", models.TaskStatusReady, t0)
		busy.Tasks = append(busy.Tasks, claimable)
		if slices.Contains(ActionableBlockedTaskIDs(busy, pr), "target") {
			t.Fatal("a claimable task means the run is not idle")
		}
	})
	t.Run("not for a merge stamped in the future", func(t *testing.T) {
		skewed := readStateForTest(t, stateFile)
		settler := skewed.FindTask("settler")
		settler.History[len(settler.History)-1].Time = time.Now().UTC().Add(time.Hour)
		if slices.Contains(ActionableBlockedTaskIDs(skewed, pr), "target") {
			t.Fatal("every assessment predates a future merge, so its wake would repeat")
		}
	})
	t.Run("a future merge does not hide a past one", func(t *testing.T) {
		skewed := readStateForTest(t, stateFile)
		future := testhelpers.BuildTaskByStatus("future", models.TaskStatusMerged, t0)
		future.SpecRef = skewed.Goal.SpecRef
		future.History = append(future.History, models.TaskHistoryEntry{Time: time.Now().UTC().Add(time.Hour), Event: models.TaskEventMerged})
		skewed.Tasks = append(skewed.Tasks, future)
		if !slices.Contains(ActionableBlockedTaskIDs(skewed, pr), "target") {
			t.Fatal("the past merge after the assessment must still wake target")
		}
	})
	t.Run("not while work is in flight", func(t *testing.T) {
		busy := readStateForTest(t, stateFile)
		owner := "coder-1"
		busy.FindTask("consumer").AssignedTo = &owner
		if slices.Contains(ActionableBlockedTaskIDs(busy, pr), "target") {
			t.Fatal("an owned task means the run is not idle")
		}
	})
	t.Run("only while the sprint is in progress", func(t *testing.T) {
		for _, status := range []models.SprintStatus{models.SprintStatusCheckpoint, models.SprintStatusCompleted, models.SprintStatusAborted} {
			paused := readStateForTest(t, stateFile)
			paused.Sprint.Status = status
			if slices.Contains(ActionableBlockedTaskIDs(paused, pr), "target") {
				t.Fatalf("a %s sprint waits on its own hand-off, not on a re-check", status)
			}
		}
	})
	t.Run("not while a state lock hold is in flight", func(t *testing.T) {
		busy := readStateForTest(t, stateFile)
		held := testhelpers.BuildTaskByStatus("held", models.TaskStatusBlocked, t0)
		reason := "state lock timeout"
		held.BlockedReason = &reason
		busy.Tasks = append(busy.Tasks, held)
		hold := busy.FindTask("held")
		orchestrator := "orchestrator-1"
		hold.History = append(hold.History, models.TaskHistoryEntry{Time: t0, Event: models.TaskEventOrchestratorAssessment, Agent: &orchestrator,
			Extra: map[string]any{AssessmentFingerprintExtraKey: BuildAssessmentFingerprint(busy, hold, currentBlockerCandidate(busy, hold))}})
		installStateLockHold(busy, hold)
		if !models.CurrentStateLockHold(busy.FindTask("held")) {
			t.Fatal("fixture: the hold must be current")
		}
		if slices.Contains(ActionableBlockedTaskIDs(busy, pr), "target") {
			t.Fatal("a state lock hold in flight means the run is not idle")
		}
		hold.StateLockHold.RefusedReason = "human_required"
		hold.StateLockHold.RefusedFingerprint = stateLockHoldMaterial(busy, hold, hold.StateLockHold.RefusedReason)
		if ids := ActionableBlockedTaskIDs(busy, pr); !slices.Contains(ids, "target") || slices.Contains(ids, "held") {
			t.Fatalf("a standing refusal is not in flight and not woken: %v", ids)
		}
		if ids := IdleRecheckTaskIDs(busy, pr); slices.Contains(ids, "held") {
			t.Fatalf("a standing refusal is never an idle re-check: %v", ids)
		}
	})
	t.Run("not while work awaits review", func(t *testing.T) {
		busy := readStateForTest(t, stateFile)
		busy.FindTask("consumer").Status = models.TaskStatusReadyForReview
		if slices.Contains(ActionableBlockedTaskIDs(busy, pr), "target") {
			t.Fatal("a submitted task means the run is not idle")
		}
	})

	// The same note re-assessed must still record, even if work became
	// claimable meanwhile, or the wake would return once the run is idle again.
	modify(func(state *models.State) {
		state.Tasks = append(state.Tasks, testhelpers.BuildTaskByStatus("claimable", models.TaskStatusReady, t0))
	})
	result, err := AssessBlocked(root, "target", "await the platform owner", "orchestrator-1")
	if err != nil || result.Outcome != models.LifecycleCompleted {
		t.Fatalf("the first assessment after a merge must record: %+v %v", result, err)
	}
	modify(func(state *models.State) { state.Tasks = state.Tasks[:len(state.Tasks)-1] })
	after := readStateForTest(t, stateFile)
	if slices.Contains(ActionableBlockedTaskIDs(after, pr), "target") {
		t.Fatal("a new assessment must end the idle wake until another merge")
	}
	result, err = AssessBlocked(root, "target", "await the platform owner", "orchestrator-1")
	if err != nil || result.Outcome != models.LifecycleNoChange {
		t.Fatalf("a re-check with no merge since must stay suppressed: %+v %v", result, err)
	}
}
