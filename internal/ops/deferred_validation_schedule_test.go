package ops

import (
	"context"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// A dead runner's record is retired by the next start, which then honours
// the batch interval: a spawned runner would take its first run as explicit
// and execute a batch the schedule does not want yet.
func TestDeferredValidationDeadRunnerRetirementRespectsTheInterval(t *testing.T) {
	t.Parallel()
	// GIVEN coding still in progress, so the gate requires no batch, and a
	// batch every two merges
	f := newDVFixture(t, map[string]string{"value.txt": "ok\n"})
	check, executions := dvCounted(t, dvCheckValue)
	f.modify(func(state *models.State) {
		state.Config.DeferredValidation = &models.DeferredValidationConfig{BatchEveryMerges: 2}
		task := testhelpers.BuildTaskByStatus("task-pending", models.TaskStatusReady, time.Now().UTC())
		state.Tasks = append(state.Tasks, task)
		state.Sprint.Scope.Planned = append(state.Sprint.Scope.Planned, task.ID)
	})
	f.merge("task-1", map[string]string{"a.txt": "a\n"}, check)
	onlyBatch(t, f.run(false))

	// AND one of the two merges since that batch, with a runner that died
	// at its HEAD
	head := f.merge("task-2", map[string]string{"b.txt": "b\n"})
	f.setRunner(&models.DeferredValidationRunner{Token: "dead-runner", PID: 1, Commit: head, StartedAt: time.Now().UTC()})
	state, err := f.bb.Read()
	if err != nil {
		t.Fatal(err)
	}
	if deferredValidationRequired(f.root, state, head) {
		t.Fatal("fixture: the integration gate must not be waiting")
	}
	ran := executions()

	// WHEN the trigger runs
	var spawned bool
	started, err := startDeferredValidationIfDueWith(f.root, func(string) error {
		spawned = true
		f.run(false)
		return nil
	})

	// THEN the dead record is retired as a died attempt, and nothing runs
	// before the interval is reached
	if err != nil || started || spawned {
		t.Fatalf("trigger one merge after a batch = started %t (spawned %t), %v; want nothing started", started, spawned, err)
	}
	if executions() != ran {
		t.Fatal("a batch ran before the interval was reached")
	}
	ledger := f.ledger()
	if ledger.Runner != nil {
		t.Fatalf("runner record = %#v, want it retired", ledger.Runner)
	}
	last := ledger.Batches[len(ledger.Batches)-1]
	if last.Commit != head || last.Status != models.DeferredValidationBatchAborted || last.Reason != string(deferredValidationReasonRunnerDied) {
		t.Fatalf("last batch = %#v, want the dead runner recorded as a died attempt at HEAD", last)
	}
}

// Two scheduled starts can both pass the probe. The second runner then finds
// the first one's dead claim and must still honour the interval, while an
// operator's plain run is explicit.
func TestDeferredValidationScheduledRunnerIsNotExplicit(t *testing.T) {
	t.Parallel()
	// GIVEN one of two merges since the last batch and a claim its runner left
	f := newDVFixture(t, map[string]string{"value.txt": "ok\n"})
	check, executions := dvCounted(t, dvCheckValue)
	f.modify(func(state *models.State) {
		state.Config.DeferredValidation = &models.DeferredValidationConfig{BatchEveryMerges: 2}
		task := testhelpers.BuildTaskByStatus("task-pending", models.TaskStatusReady, time.Now().UTC())
		state.Tasks = append(state.Tasks, task)
		state.Sprint.Scope.Planned = append(state.Sprint.Scope.Planned, task.ID)
	})
	f.merge("task-1", map[string]string{"a.txt": "a\n"}, check)
	onlyBatch(t, f.run(false))
	head := f.merge("task-2", map[string]string{"b.txt": "b\n"})
	f.setRunner(&models.DeferredValidationRunner{Token: "dead-runner", PID: 1, Commit: head, StartedAt: time.Now().UTC()})
	ran := executions()

	// WHEN a scheduled runner starts
	result, err := RunDeferredValidation(context.Background(), f.root, RunDeferredValidationOptions{Scheduled: true})

	// THEN it runs nothing
	if err != nil || len(result.Batches) != 0 || executions() != ran {
		t.Fatalf("scheduled run = %#v, %v; want nothing run before the interval", result, err)
	}

	// AND an operator's plain run still runs
	result, err = RunDeferredValidation(context.Background(), f.root, RunDeferredValidationOptions{})
	if err != nil || len(result.Batches) != 1 {
		t.Fatalf("operator run = %#v, %v; want a batch", result, err)
	}
}
