package ops

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/analysis"
	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// checkedResumeStamp has nanoseconds so the check cannot pass on a truncated
// stamp.
var checkedResumeStamp = time.Date(2026, 12, 17, 9, 30, 0, 123456789, time.UTC)

// writeCheckedResumeState writes a RUNNING mid-sprint checkpoint opened at
// checkpointAt (nil leaves it unset), lets mutate adjust it, and returns the
// state file path.
func writeCheckedResumeState(t *testing.T, root string, checkpointAt *time.Time, mutate func(*models.State)) string {
	t.Helper()
	stateFile, _ := testhelpers.SetupLizaDir(t, root)
	state := testhelpers.CreateValidState()
	state.Config.Mode = models.SystemModeRunning
	state.Sprint.Status = models.SprintStatusCheckpoint
	state.Sprint.Timeline.CheckpointAt = checkpointAt
	if mutate != nil {
		mutate(state)
	}
	testhelpers.WriteInitialState(t, stateFile, state)
	return stateFile
}

func requireCheckpointMismatch(t *testing.T, err error, wantReason string, wantActual *time.Time) *CheckpointMismatchError {
	t.Helper()
	if err == nil {
		t.Fatal("ResumeAtCheckpoint() error = nil, want checkpoint mismatch")
	}
	if !errors.Is(err, ErrCheckpointMismatch) {
		t.Fatalf("ResumeAtCheckpoint() error = %v, want ErrCheckpointMismatch", err)
	}
	var mismatch *CheckpointMismatchError
	if !errors.As(err, &mismatch) {
		t.Fatalf("ResumeAtCheckpoint() error = %v, want *CheckpointMismatchError", err)
	}
	if mismatch.Reason != wantReason {
		t.Errorf("Reason = %q, want %q", mismatch.Reason, wantReason)
	}
	switch {
	case wantActual == nil && mismatch.Actual != nil:
		t.Errorf("Actual = %v, want none", *mismatch.Actual)
	case wantActual != nil && (mismatch.Actual == nil || !mismatch.Actual.Equal(*wantActual)):
		t.Errorf("Actual = %v, want %v", mismatch.Actual, *wantActual)
	}
	var precondition *PreconditionError
	if !errors.As(err, &precondition) {
		t.Errorf("ResumeAtCheckpoint() error = %v, want a PreconditionError refusal", err)
	}
	return mismatch
}

func TestResumeAtCheckpoint_MatchResumesLikeResume(t *testing.T) {
	t.Parallel()
	stamp := checkedResumeStamp
	plainRoot, checkedRoot := t.TempDir(), t.TempDir()
	plainFile := writeCheckedResumeState(t, plainRoot, &stamp, nil)
	checkedFile := writeCheckedResumeState(t, checkedRoot, &stamp, nil)

	plain, err := Resume(plainRoot, "human")
	if err != nil {
		t.Fatalf("Resume() error: %v", err)
	}
	checked, err := ResumeAtCheckpoint(checkedRoot, "human", stamp)
	if err != nil {
		t.Fatalf("ResumeAtCheckpoint() error: %v", err)
	}
	if *checked != *plain {
		t.Errorf("ResumeAtCheckpoint() result = %+v, want Resume()'s %+v", *checked, *plain)
	}

	plainState, err := db.New(plainFile).Read()
	if err != nil {
		t.Fatalf("read plain state: %v", err)
	}
	checkedState, err := db.New(checkedFile).Read()
	if err != nil {
		t.Fatalf("read checked state: %v", err)
	}
	if checkedState.Sprint.Status != models.SprintStatusInProgress || plainState.Sprint.Status != checkedState.Sprint.Status {
		t.Errorf("sprint status = %s, want IN_PROGRESS like Resume() (%s)", checkedState.Sprint.Status, plainState.Sprint.Status)
	}
	if checkedState.Config.Mode != plainState.Config.Mode {
		t.Errorf("mode = %s, want Resume()'s %s", checkedState.Config.Mode, plainState.Config.Mode)
	}
	if got := checkedState.Sprint.Timeline.CheckpointAt; got == nil || !got.Equal(stamp) {
		t.Errorf("CheckpointAt = %v, want %v kept", got, stamp)
	}
}

func TestResumeAtCheckpoint_EquivalentInstantInAnotherZoneMatches(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	stamp := checkedResumeStamp
	stateFile := writeCheckedResumeState(t, root, &stamp, nil)

	expected := stamp.In(time.FixedZone("UTC+2", 2*60*60))
	if _, err := ResumeAtCheckpoint(root, "human", expected); err != nil {
		t.Fatalf("ResumeAtCheckpoint(%s) error: %v", expected.Format(time.RFC3339Nano), err)
	}
	state, err := db.New(stateFile).Read()
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	if state.Sprint.Status != models.SprintStatusInProgress {
		t.Errorf("sprint status = %s, want IN_PROGRESS", state.Sprint.Status)
	}
}

func TestResumeAtCheckpoint_RefusesWithoutChangingState(t *testing.T) {
	t.Parallel()
	stamp := checkedResumeStamp
	later := stamp.Add(time.Nanosecond)
	tests := []struct {
		name         string
		checkpointAt *time.Time
		mutate       func(*models.State)
		wantReason   string
	}{
		{
			name:         "different checkpoint",
			checkpointAt: &later,
			wantReason:   CheckpointMismatchDifferentCheckpoint,
		},
		{
			name:         "checkpoint without a stamp",
			checkpointAt: nil,
			wantReason:   CheckpointMismatchNoCheckpointAt,
		},
		{
			name:         "sprint in progress while paused",
			checkpointAt: &stamp,
			mutate: func(s *models.State) {
				s.Config.Mode = models.SystemModePaused
				s.Sprint.Status = models.SprintStatusInProgress
			},
			wantReason: CheckpointMismatchNotAtCheckpoint,
		},
		{
			name:         "sprint completed",
			checkpointAt: &stamp,
			mutate: func(s *models.State) {
				s.Sprint.Status = models.SprintStatusCompleted
			},
			wantReason: CheckpointMismatchNotAtCheckpoint,
		},
		{
			name:         "stopped with an active HALT",
			checkpointAt: &stamp,
			mutate: func(s *models.State) {
				s.Config.Mode = models.SystemModeStopped
				s.CircuitBreaker.Status = circuitBreakerStatusTriggered
				s.CircuitBreaker.CurrentTrigger = &models.CircuitBreakerTrigger{Pattern: "retry_cluster", Severity: "HIGH"}
			},
			wantReason: CheckpointMismatchStoppedWithActiveHalt,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			stateFile := writeCheckedResumeState(t, root, tt.checkpointAt, tt.mutate)
			before := readStateBytes(t, stateFile)

			result, err := ResumeAtCheckpoint(root, "human", stamp)
			if result != nil {
				t.Errorf("ResumeAtCheckpoint() result = %+v, want nil on refusal", *result)
			}
			mismatch := requireCheckpointMismatch(t, err, tt.wantReason, tt.checkpointAt)
			if mismatch.Expected == nil || !mismatch.Expected.Equal(stamp) {
				t.Errorf("Expected = %v, want %v", mismatch.Expected, stamp)
			}
			if after := readStateBytes(t, stateFile); !bytes.Equal(before, after) {
				t.Errorf("state.yaml changed on refusal:\nbefore:\n%s\nafter:\n%s", before, after)
			}
		})
	}
}

// A worker that opens a later checkpoint after the preflight read must still
// be refused: the comparison runs inside the resume transaction.
func TestResumeAtCheckpoint_ComparesInsideTheResumeTransaction(t *testing.T) {
	root := t.TempDir()
	stamp := checkedResumeStamp
	later := stamp.Add(time.Minute)
	stateFile := writeCheckedResumeState(t, root, &stamp, nil)

	var moved []byte
	afterResumePreflightTestHook = func() {
		if err := db.For(stateFile).Modify(func(s *models.State) error {
			s.Sprint.Timeline.CheckpointAt = &later
			return nil
		}); err != nil {
			t.Errorf("move checkpoint: %v", err)
		}
		moved = readStateBytes(t, stateFile)
	}
	t.Cleanup(func() { afterResumePreflightTestHook = nil })

	result, err := ResumeAtCheckpoint(root, "human", stamp)
	if result != nil {
		t.Errorf("ResumeAtCheckpoint() result = %+v, want nil on refusal", *result)
	}
	requireCheckpointMismatch(t, err, CheckpointMismatchDifferentCheckpoint, &later)
	if moved == nil {
		t.Fatal("preflight hook did not run")
	}
	if after := readStateBytes(t, stateFile); !bytes.Equal(moved, after) {
		t.Errorf("state.yaml changed by the refused resume:\nbefore:\n%s\nafter:\n%s", moved, after)
	}
}

func TestCheckpointMismatchError_MessageIsStable(t *testing.T) {
	t.Parallel()
	actual := checkedResumeStamp.Add(time.Second)
	expected := checkedResumeStamp.In(time.FixedZone("UTC+2", 2*60*60))
	err := &CheckpointMismatchError{
		Expected:     &expected,
		Actual:       &actual,
		SprintStatus: models.SprintStatusCheckpoint,
		SystemMode:   models.SystemModeRunning,
		Reason:       CheckpointMismatchDifferentCheckpoint,
	}
	want := "checkpoint_mismatch: expected=2026-12-17T09:30:00.123456789Z actual=2026-12-17T09:30:01.123456789Z sprint_status=CHECKPOINT system_mode=RUNNING reason=different_checkpoint"
	if got := err.Error(); got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	err.Actual = nil
	err.Reason = CheckpointMismatchNoCheckpointAt
	want = "checkpoint_mismatch: expected=2026-12-17T09:30:00.123456789Z actual=none sprint_status=CHECKPOINT system_mode=RUNNING reason=no_checkpoint_at"
	if got := err.Error(); got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	err.Expected = nil
	err.Actual = &actual
	err.Reason = CheckpointMismatchCheckpointOpen
	want = "checkpoint_mismatch: expected=none actual=2026-12-17T09:30:01.123456789Z sprint_status=CHECKPOINT system_mode=RUNNING reason=checkpoint_open"
	if got := err.Error(); got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

// pausedMidSprint is the state a caller resumes after pausing a run
// outside any checkpoint: PAUSED, sprint in progress, an earlier checkpoint's
// stamp kept on the timeline.
func pausedMidSprint(s *models.State) {
	s.Config.Mode = models.SystemModePaused
	s.Sprint.Status = models.SprintStatusInProgress
}

func TestResumeChecked_NoCheckpointResumesLikeResume(t *testing.T) {
	t.Parallel()
	stamp := checkedResumeStamp
	plainRoot, checkedRoot := t.TempDir(), t.TempDir()
	plainFile := writeCheckedResumeState(t, plainRoot, &stamp, pausedMidSprint)
	checkedFile := writeCheckedResumeState(t, checkedRoot, &stamp, pausedMidSprint)

	plain, err := Resume(plainRoot, "human")
	if err != nil {
		t.Fatalf("Resume() error: %v", err)
	}
	checked, err := ResumeChecked(checkedRoot, "human", ExpectNoCheckpoint())
	if err != nil {
		t.Fatalf("ResumeChecked(none) error: %v", err)
	}
	if *checked != *plain {
		t.Errorf("ResumeChecked(none) result = %+v, want Resume()'s %+v", *checked, *plain)
	}
	plainState, err := db.New(plainFile).Read()
	if err != nil {
		t.Fatalf("read plain state: %v", err)
	}
	checkedState, err := db.New(checkedFile).Read()
	if err != nil {
		t.Fatalf("read checked state: %v", err)
	}
	if checkedState.Config.Mode != models.SystemModeRunning || checkedState.Config.Mode != plainState.Config.Mode {
		t.Errorf("mode = %s, want RUNNING like Resume() (%s)", checkedState.Config.Mode, plainState.Config.Mode)
	}
	if checkedState.Sprint.Status != plainState.Sprint.Status {
		t.Errorf("sprint status = %s, want Resume()'s %s", checkedState.Sprint.Status, plainState.Sprint.Status)
	}
}

func TestResumeChecked_NoCheckpointRefusesWithoutChangingState(t *testing.T) {
	t.Parallel()
	stamp := checkedResumeStamp
	tests := []struct {
		name         string
		checkpointAt *time.Time
		mutate       func(*models.State)
		wantReason   string
	}{
		{
			name:         "checkpoint open",
			checkpointAt: &stamp,
			wantReason:   CheckpointMismatchCheckpointOpen,
		},
		{
			name:         "checkpoint open while paused",
			checkpointAt: &stamp,
			mutate: func(s *models.State) {
				s.Config.Mode = models.SystemModePaused
			},
			wantReason: CheckpointMismatchCheckpointOpen,
		},
		{
			name:         "checkpoint open without a stamp",
			checkpointAt: nil,
			wantReason:   CheckpointMismatchCheckpointOpen,
		},
		{
			name:         "stopped with an active HALT",
			checkpointAt: &stamp,
			mutate: func(s *models.State) {
				pausedMidSprint(s)
				s.Config.Mode = models.SystemModeStopped
				s.CircuitBreaker.Status = circuitBreakerStatusTriggered
				s.CircuitBreaker.CurrentTrigger = &models.CircuitBreakerTrigger{Pattern: "retry_cluster", Severity: "HIGH"}
			},
			wantReason: CheckpointMismatchStoppedWithActiveHalt,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			stateFile := writeCheckedResumeState(t, root, tt.checkpointAt, tt.mutate)
			before := readStateBytes(t, stateFile)

			result, err := ResumeChecked(root, "human", ExpectNoCheckpoint())
			if result != nil {
				t.Errorf("ResumeChecked(none) result = %+v, want nil on refusal", *result)
			}
			mismatch := requireCheckpointMismatch(t, err, tt.wantReason, tt.checkpointAt)
			if mismatch.Expected != nil {
				t.Errorf("Expected = %v, want none", *mismatch.Expected)
			}
			if after := readStateBytes(t, stateFile); !bytes.Equal(before, after) {
				t.Errorf("state.yaml changed on refusal:\nbefore:\n%s\nafter:\n%s", before, after)
			}
		})
	}
}

// A detached worker that opens a checkpoint K2 after the preflight read of a
// resume expecting none must not have K2 approved: the check runs inside the
// resume transaction.
func TestResumeChecked_NoCheckpointComparesInsideTheResumeTransaction(t *testing.T) {
	root := t.TempDir()
	stamp := checkedResumeStamp
	k2 := stamp.Add(time.Hour)
	stateFile := writeCheckedResumeState(t, root, &stamp, pausedMidSprint)

	var opened []byte
	afterResumePreflightTestHook = func() {
		if err := db.For(stateFile).Modify(func(s *models.State) error {
			s.Sprint.Status = models.SprintStatusCheckpoint
			s.Sprint.Timeline.CheckpointAt = &k2
			return nil
		}); err != nil {
			t.Errorf("open checkpoint: %v", err)
		}
		opened = readStateBytes(t, stateFile)
	}
	t.Cleanup(func() { afterResumePreflightTestHook = nil })

	result, err := ResumeChecked(root, "human", ExpectNoCheckpoint())
	if result != nil {
		t.Errorf("ResumeChecked(none) result = %+v, want nil on refusal", *result)
	}
	requireCheckpointMismatch(t, err, CheckpointMismatchCheckpointOpen, &k2)
	if opened == nil {
		t.Fatal("preflight hook did not run")
	}
	if after := readStateBytes(t, stateFile); !bytes.Equal(opened, after) {
		t.Errorf("state.yaml changed by the refused resume:\nbefore:\n%s\nafter:\n%s", opened, after)
	}
}

func TestResumeChecked_PostCommitGate(t *testing.T) {
	cases := []struct {
		name          string
		intervene     func(*testing.T, string, string)
		wantPassed    bool
		wantUndecided bool
		wantLate      bool
	}{
		{name: "unchanged", wantPassed: true, wantUndecided: true},
		{name: "another plan merged", wantPassed: true, wantUndecided: true, intervene: func(t *testing.T, _, file string) {
			modifyCheckedTestTask(t, file, "late", func(task *models.Task) { task.Status = models.TaskStatusMerged })
		}},
		{name: "another plan merged and passed", wantPassed: true, wantUndecided: true, wantLate: true, intervene: func(t *testing.T, _, file string) {
			modifyCheckedTestTask(t, file, "late", func(task *models.Task) {
				*task = withPlanCheck(*task, models.PlanCheckPassed, "")
				task.Status = models.TaskStatusMerged
			})
		}},
		// dependent stays pending with it, or its children would lose the barrier.
		{name: "approved plan amended", wantPassed: true, intervene: func(t *testing.T, _, file string) {
			modifyCheckedTestTask(t, file, "undecided", func(task *models.Task) {
				task.PlanAmendment = &models.PlanAmendment{OriginalOutput: task.Output, Corrections: []string{"fix"}, Applied: []string{"fix"}}
			})
		}},
		{name: "approved plan's output changed", wantPassed: true, intervene: func(t *testing.T, _, file string) {
			modifyCheckedTestTask(t, file, "undecided", func(task *models.Task) { task.Output[0].Scope = "cmd/" })
		}},
		{name: "approved plan retargeted", wantPassed: true, intervene: func(t *testing.T, _, file string) {
			modifyCheckedTestTask(t, file, "undecided", func(task *models.Task) { task.DependsOn = []string{"passed"} })
		}},
		{name: "held plan released", wantPassed: true, wantUndecided: true, intervene: func(t *testing.T, _, file string) {
			modifyCheckedTestTask(t, file, "held", clearCheckedTestHold)
		}},
		{name: "approved plan held and released", wantPassed: true, intervene: func(t *testing.T, _, file string) {
			modifyCheckedTestTask(t, file, "undecided", func(task *models.Task) {
				persistPlanCheck(task, planCheckChange{
					check: &models.PlanCheck{Verdict: models.PlanCheckHeld, Ask: "wait", By: "orchestrator-1", At: time.Now().UTC()},
					note:  "held: wait", changed: true,
				}, "orchestrator-1")
			})
			modifyCheckedTestTask(t, file, "undecided", clearCheckedTestHold)
		}},
		{name: "concern raised on the approved plan and released", wantPassed: true, intervene: func(t *testing.T, _, file string) {
			modifyCheckedTestTask(t, file, "undecided", func(task *models.Task) {
				now := time.Now().UTC()
				task.DecompositionConcerns = []models.DecompositionConcern{{Reports: []models.ConcernReport{{
					Input: models.ConcernInput{ID: "c1", Handoffs: []string{"undecided"}}, ReportedAt: now,
					Decisions: []models.ConcernDecision{{Disposition: models.ConcernDismissed, At: now}},
				}}}}
			})
		}},
		{name: "new sprint checkpoint", intervene: func(t *testing.T, _, file string) {
			moveCheckedTestCheckpoint(t, file, models.SprintStatusCheckpoint)
		}},
		{name: "checkpoint already closed", wantPassed: true, intervene: func(t *testing.T, _, file string) {
			moveCheckedTestCheckpoint(t, file, models.SprintStatusInProgress)
		}},
		{name: "new Analyze checkpoint", intervene: openAnalyzeTestCheckpoint},
		{name: "new HALT", intervene: func(t *testing.T, _, file string) { openCheckedTestHalt(t, file) }},
		{name: "HALT already acknowledged", wantPassed: true, intervene: func(t *testing.T, root, file string) {
			openCheckedTestHalt(t, file)
			if _, err := Resume(root, "recovery"); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			// late is still unmerged when the checkpoint is resumed.
			late := handoffPlan("late", "code-planning-pair")
			late.Status = models.TaskStatusCodingPlanApproved
			stateFile := writeCheckedResumeState(t, root, &checkedResumeStamp, func(s *models.State) {
				s.PipelineVersion = 2
				s.Sprint.CheckpointTrigger = models.CheckpointTriggerPlanningComplete
				s.Tasks = []models.Task{
					withPlanCheck(handoffPlan("passed", "code-planning-pair"), models.PlanCheckPassed, ""),
					handoffPlan("undecided", "code-planning-pair"),
					// Waits on undecided, so only the operator's review expands it.
					withPlanCheck(handoffPlan("dependent", "code-planning-pair", "undecided"), models.PlanCheckPassed, ""),
					withPlanCheck(handoffPlan("held", "code-planning-pair"), models.PlanCheckHeld, "provision the database"),
					late,
				}
				s.Sprint.Scope.Planned = []string{"passed", "undecided", "dependent", "held", "late"}
			})
			var intervened []byte
			afterResumeCommitTestHook = func() {
				afterResumeCommitTestHook = nil // plain recovery may resume inside the hook
				if tc.intervene != nil {
					tc.intervene(t, root, stateFile)
				}
				intervened = readStateBytes(t, stateFile)
			}
			t.Cleanup(func() { afterResumeCommitTestHook = nil })

			result, err := ResumeAtCheckpoint(root, "human", checkedResumeStamp)
			if err != nil || result.TransitionError != "" {
				t.Fatalf("checked resume = %+v, %v", result, err)
			}
			if intervened == nil {
				t.Fatal("post-commit hook did not run")
			}
			if !tc.wantPassed && !bytes.Equal(intervened, readStateBytes(t, stateFile)) {
				t.Error("blocked pass changed state or cleared the trigger")
			}
			after, err := db.For(stateFile).Read()
			if err != nil {
				t.Fatal(err)
			}
			for id, want := range map[string]bool{
				"passed": tc.wantPassed, "undecided": tc.wantUndecided, "dependent": tc.wantUndecided, "held": false, "late": tc.wantLate,
			} {
				if got := after.FindTask(id).TransitionsExecuted["code-plan-to-coding"]; got != want {
					t.Errorf("%s plan expanded = %v, want %v", id, got, want)
				}
			}
		})
	}
}

// An approved plan expands only after every plan it depends on has: expanded
// first, its children would lose the dependency on that upstream's children.
// That holds wherever the upstream sits in the task list, and whether the plan
// names it or the superseded plan it replaced.
func TestResumeChecked_ApprovedPlanWaitsForItsUpstream(t *testing.T) {
	const transition = "code-plan-to-coding"
	pass := func(task *models.Task) {
		persistPlanCheck(task, planCheckChange{
			check: &models.PlanCheck{Verdict: models.PlanCheckPassed, By: "orchestrator-1", At: time.Now().UTC()}, note: "passed", changed: true,
		}, "orchestrator-1")
	}
	breakOutput := func(task *models.Task) { task.Output[0].InheritInputs = invalidHandoffPlan().Output[0].InheritInputs }
	cases := []struct {
		name        string
		upstream    func(*models.Task) // as the resume finds it
		refusedOnce bool               // refused by an earlier pass, then held
		intervene   func(*models.Task)
		wantExpands bool
		wantError   bool // the upstream's own refusal is reported
	}{
		{name: "approved with it", wantExpands: true},
		{name: "merged late and passed", wantExpands: true,
			upstream:  func(up *models.Task) { up.Status = models.TaskStatusCodingPlanApproved },
			intervene: func(up *models.Task) { up.Status = models.TaskStatusMerged; pass(up) }},
		{name: "still unmerged",
			upstream: func(up *models.Task) { up.Status = models.TaskStatusCodingPlanApproved }},
		{name: "approved but refused", wantError: true,
			upstream: func(up *models.Task) { breakOutput(up) }},
		{name: "merged late, passed and refused", wantError: true,
			upstream: func(up *models.Task) {
				breakOutput(up)
				up.Status = models.TaskStatusCodingPlanApproved
			},
			intervene: func(up *models.Task) { up.Status = models.TaskStatusMerged; pass(up) }},
		{name: "refused before, then released and passed",
			upstream: func(up *models.Task) { breakOutput(up); pass(up) }, refusedOnce: true,
			intervene: func(up *models.Task) { clearCheckedTestHold(up); pass(up) }},
		{name: "held", upstream: func(up *models.Task) { *up = withPlanCheck(*up, models.PlanCheckHeld, "wait") }},
		{name: "replanned since", intervene: func(up *models.Task) {
			up.TransitionsExecuted = map[string]bool{models.ReplannedTransition: true, transition: true}
		}},
		{name: "retired since", intervene: func(up *models.Task) {
			*up = withPlanCheck(*up, models.PlanCheckRetired, "")
			up.PlanCheck.Ruling = "D-1"
		}},
	}
	for i := range 4 * len(cases) {
		tc, superseded, last := cases[i/4], i%2 == 1, i/2%2 == 1
		t.Run(fmt.Sprintf("%s/superseded edge %v/upstream last %v", tc.name, superseded, last), func(t *testing.T) {
			root := t.TempDir()
			up := handoffPlan("up", "code-planning-pair")
			if tc.upstream != nil {
				tc.upstream(&up)
			}
			file := writeCheckedResumeState(t, root, &checkedResumeStamp, func(s *models.State) {
				s.PipelineVersion = 2
				s.Sprint.CheckpointTrigger = models.CheckpointTriggerPlanningComplete
				edge := "up"
				if superseded {
					edge = "old"
					old := testhelpers.BuildTaskByStatus("old", models.TaskStatusSuperseded, time.Now().UTC())
					old.RolePair, old.SupersededBy, up.Supersedes = up.RolePair, []string{"up"}, &old.ID
					s.Tasks = []models.Task{old}
				} else {
					s.Tasks = nil
				}
				s.Tasks = append(s.Tasks, up, handoffPlan("down", "code-planning-pair", edge), handoffPlan("tail", "code-planning-pair", "down"))
				if last {
					slices.Reverse(s.Tasks)
				}
				s.Sprint.Scope.Planned = []string{"up", "down", "tail"}
			})
			if tc.refusedOnce {
				if _, err := ExecuteTransitionsReportWith(root, "", AdmitReviewed); err != nil {
					t.Fatal(err)
				}
				modifyCheckedTestTask(t, file, "up", func(task *models.Task) {
					if handoffFailureCount(task) != 1 {
						t.Fatal("fixture recorded no refusal")
					}
					*task = withPlanCheck(*task, models.PlanCheckHeld, "wait")
				})
			}
			afterResumeCommitTestHook = func() {
				if tc.intervene != nil {
					modifyCheckedTestTask(t, file, "up", tc.intervene)
				}
			}
			t.Cleanup(func() { afterResumeCommitTestHook = nil })

			result, err := ResumeAtCheckpoint(root, "human", checkedResumeStamp)
			if err != nil || (result.TransitionError != "") != tc.wantError {
				t.Fatalf("checked resume = %+v, %v, want a transition error: %v", result, err, tc.wantError)
			}
			after, err := db.For(file).Read()
			if err != nil {
				t.Fatal(err)
			}
			for id, upstream := range map[string]string{"down": "up", "tail": "down"} {
				if got := after.FindTask(id).TransitionsExecuted[transition]; got != tc.wantExpands {
					t.Errorf("%s expanded = %v, want %v", id, got, tc.wantExpands)
				}
				child, want := after.FindTask(perSubtaskChildID(id, "code", 0)), []string{perSubtaskChildID(upstream, "code", 0)}
				if (child != nil) != tc.wantExpands {
					t.Errorf("%s has a child = %v, want %v", id, child != nil, tc.wantExpands)
				} else if child != nil && !slices.Equal(child.DependsOn, want) {
					t.Errorf("%s child depends on %v, want %v", id, child.DependsOn, want)
				}
			}
		})
	}
}

// A plan expanded earlier in the pass may supersede the upstream itself.
func TestResumeChecked_ApprovedPlanWaitsForAnUpstreamSupersededInThePass(t *testing.T) {
	root := t.TempDir()
	file := writeCheckedResumeState(t, root, &checkedResumeStamp, func(s *models.State) {
		s.PipelineVersion = 2
		s.Sprint.CheckpointTrigger = models.CheckpointTriggerPlanningComplete
		up := handoffPlan("up", "code-planning-pair")
		up.Status, up.Output = models.TaskStatusDraftCodingPlan, nil
		arch := handoffPlan("arch", "architecture-pair")
		arch.Output[0].Supersedes = "up"
		s.Tasks = []models.Task{arch, up, handoffPlan("down", "code-planning-pair", "up")}
		s.Sprint.Scope.Planned = []string{"arch", "up", "down"}
	})

	result, err := ResumeAtCheckpoint(root, "human", checkedResumeStamp)
	if err != nil || result.TransitionError != "" {
		t.Fatalf("checked resume = %+v, %v", result, err)
	}
	after, err := db.For(file).Read()
	if err != nil {
		t.Fatal(err)
	}
	if got := after.FindTask("up").Status; got != models.TaskStatusSuperseded {
		t.Fatalf("fixture: up is %s, want it superseded by arch's child", got)
	}
	if after.FindTask("down").TransitionsExecuted["code-plan-to-coding"] {
		t.Error("down expanded before the plan that replaced its upstream")
	}
}

func TestResumeChecked_NamedCorrection(t *testing.T) {
	original := handoffPlan("original", "code-planning-pair")
	correction := handoffPlan("correction", original.RolePair, original.ID)
	root, file := setupPlanCheckTest(t, original, correction)
	if _, err := RecordPlanCheck(root, PlanCheckInput{
		TaskID: original.ID, Action: PlanCheckActionReplace, ReplacedBy: correction.ID, ChangedBy: "operator",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordPlanCheck(root, PlanCheckInput{
		TaskID: correction.ID, Action: PlanCheckActionPass, Authority: orchestratorAuthority(),
	}); err != nil {
		t.Fatal(err)
	}
	checkpoint, err := SprintCheckpoint(root, models.CheckpointTriggerPlanningComplete)
	if err != nil {
		t.Fatal(err)
	}
	result, err := ResumeAtCheckpoint(root, "human", checkpoint.CheckpointAt)
	if err != nil || result.TransitionError != "" {
		t.Fatalf("checked resume = %+v, %v", result, err)
	}
	after, err := db.For(file).Read()
	if err != nil {
		t.Fatal(err)
	}
	if after.FindTask("correction-code-0") == nil || after.FindTask("original-code-0") != nil {
		t.Fatal("only the named correction should create a child")
	}
}

func clearCheckedTestHold(task *models.Task) {
	persistPlanCheck(task, planCheckChange{note: "cleared held", changed: true}, "human")
}

func modifyCheckedTestTask(t *testing.T, file, id string, change func(*models.Task)) {
	t.Helper()
	if err := db.For(file).Modify(func(s *models.State) error {
		change(s.FindTask(id))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func moveCheckedTestCheckpoint(t *testing.T, file string, status models.SprintStatus) {
	t.Helper()
	if err := db.For(file).Modify(func(s *models.State) error {
		s.Sprint.Status = status
		s.Sprint.Timeline.CheckpointAt = ptrTime(checkedResumeStamp.Add(time.Hour))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func openCheckedTestHalt(t *testing.T, file string) {
	t.Helper()
	if err := db.For(file).Modify(func(s *models.State) error {
		applyCircuitBreakerResponse(s, analysis.PatternResult{
			Pattern: "retry_cluster", Severity: "HIGH", Response: models.CircuitBreakerResponseHalt,
		}, time.Now().UTC(), "")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestResumeChecked_ActiveHaltBeforeAndAfterPreflight(t *testing.T) {
	for name, expectation := range map[string]CheckpointExpectation{
		"none": ExpectNoCheckpoint(), "stamped": ExpectCheckpointAt(checkedResumeStamp),
	} {
		for stage, race := range map[string]bool{"preflight": false, "locked mutation": true} {
			t.Run(name+"/"+stage, func(t *testing.T) {
				root := t.TempDir()
				file := writeCheckedResumeState(t, root, &checkedResumeStamp, func(s *models.State) {
					s.Sprint.CheckpointTrigger = models.CheckpointTriggerPlanningComplete
					if expectation.At == nil {
						pausedMidSprint(s)
					}
				})
				var halted []byte
				open := func() {
					openCheckedTestHalt(t, file)
					halted = readStateBytes(t, file)
				}
				if race {
					afterResumePreflightTestHook = open
				} else {
					open()
				}
				t.Cleanup(func() { afterResumePreflightTestHook = nil })

				_, err := ResumeChecked(root, "human", expectation)
				requireCheckpointMismatch(t, err, CheckpointMismatchActiveHalt, &checkedResumeStamp)
				if !bytes.Equal(halted, readStateBytes(t, file)) {
					t.Error("checked resume changed HALT state")
				}
			})
		}
	}
}

// A tripped mode with no HALT response and no trigger (an older engine's halt,
// or one a provider checkpoint covered) is still a halt: only a plain resume
// acknowledges it.
func TestResumeChecked_TrippedModeAloneRefuses(t *testing.T) {
	t.Parallel()
	checkpoint := models.CircuitBreakerResponseCheckpoint
	covered := func(s *models.State) {
		pattern := "retry_cluster"
		s.CircuitBreaker.CurrentResponse = &models.CircuitBreakerResponse{
			Timestamp: checkedResumeStamp, Pattern: pattern, Severity: "HIGH", Response: checkpoint,
		}
		s.CircuitBreaker.History = append(s.CircuitBreaker.History, models.CircuitBreakerHistory{
			Timestamp: checkedResumeStamp, Pattern: &pattern, Result: circuitBreakerStatusTriggered, Response: checkpoint,
		})
	}
	for name, mutate := range map[string]func(*models.State){"no trigger": nil, "under a provider checkpoint": covered} {
		for form, expectation := range map[string]CheckpointExpectation{
			"none": ExpectNoCheckpoint(), "stamped": ExpectCheckpointAt(checkedResumeStamp),
		} {
			t.Run(name+"/"+form, func(t *testing.T) {
				t.Parallel()
				root := t.TempDir()
				file := writeCheckedResumeState(t, root, &checkedResumeStamp, func(s *models.State) {
					s.Config.Mode = models.SystemModeCircuitBreakerTripped
					if expectation.At == nil {
						s.Sprint.Status = models.SprintStatusInProgress
					}
					if mutate != nil {
						mutate(s)
					}
				})
				before := readStateBytes(t, file)

				_, err := ResumeChecked(root, "human", expectation)
				requireCheckpointMismatch(t, err, CheckpointMismatchActiveHalt, &checkedResumeStamp)
				if !bytes.Equal(before, readStateBytes(t, file)) {
					t.Error("checked resume changed a tripped run")
				}

				if _, err := Resume(root, "human"); err != nil {
					t.Fatalf("Resume() error: %v", err)
				}
				state, err := db.New(file).Read()
				if err != nil {
					t.Fatal(err)
				}
				if state.Config.Mode != models.SystemModeRunning {
					t.Errorf("mode after plain Resume() = %s, want RUNNING", state.Config.Mode)
				}
			})
		}
	}
}

// The checked resume's post-commit pass stops on the same halt.
func TestCheckedTransitionBlocked_TrippedModeAlone(t *testing.T) {
	t.Parallel()
	state := testhelpers.CreateValidState()
	state.Sprint.Status = models.SprintStatusInProgress
	state.Config.Mode = models.SystemModeCircuitBreakerTripped
	if !checkedTransitionBlocked(state) {
		t.Error("checkedTransitionBlocked() = false on a tripped run, want true")
	}
}

func TestSprintMovedSinceResume(t *testing.T) {
	t.Parallel()
	stamp := checkedResumeStamp
	later := stamp.Add(time.Minute)
	sprint := func(status models.SprintStatus, at *time.Time) models.Sprint {
		s := models.Sprint{ID: "sprint-1", Number: 1, Status: status}
		s.Timeline.CheckpointAt = at
		return s
	}
	cases := []struct {
		name             string
		current, resumed models.Sprint
		want             bool
	}{
		{"still in progress", sprint(models.SprintStatusInProgress, &stamp), sprint(models.SprintStatusInProgress, &stamp), false},
		{"checkpoint opened and resumed since", sprint(models.SprintStatusInProgress, &later), sprint(models.SprintStatusInProgress, &stamp), true},
		{"another sprint", models.Sprint{ID: "sprint-2", Number: 2, Status: models.SprintStatusInProgress}, sprint(models.SprintStatusInProgress, &stamp), true},
		{"completed", sprint(models.SprintStatusCompleted, &stamp), sprint(models.SprintStatusInProgress, &stamp), false},
		{"checkpoint opened since", sprint(models.SprintStatusCheckpoint, &later), sprint(models.SprintStatusInProgress, &stamp), true},
		{"same open checkpoint", sprint(models.SprintStatusCheckpoint, &stamp), sprint(models.SprintStatusCheckpoint, &stamp), false},
		{"same checkpoint in another zone", sprint(models.SprintStatusCheckpoint, ptrTime(stamp.In(time.FixedZone("UTC+2", 7200)))), sprint(models.SprintStatusCheckpoint, &stamp), false},
		{"checkpoint replaced", sprint(models.SprintStatusCheckpoint, &later), sprint(models.SprintStatusCheckpoint, &stamp), true},
		{"stamp appeared", sprint(models.SprintStatusCheckpoint, &stamp), sprint(models.SprintStatusCheckpoint, nil), true},
	}
	for _, tc := range cases {
		if got := sprintMovedSinceResume(tc.current, tc.resumed); got != tc.want {
			t.Errorf("%s: sprintMovedSinceResume() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func ptrTime(t time.Time) *time.Time { return &t }

// The integration completion authorization runs before the resume
// transaction and reconciles integration analyses, which writes state. A
// checkpoint replaced after the preflight is refused before that write: the
// refusal is the checkpoint mismatch and state.yaml stays byte-identical.
func TestResumeAtCheckpoint_ReplacedCheckpointWinsOverCompletionRefusal(t *testing.T) {
	stamp := checkedResumeStamp
	later := stamp.Add(time.Minute)
	fixture := newEffectiveCompletionFixture(t, false) // stale clean evidence: reconciliation would write
	fixture.mutateState(t, func(state *models.State) {
		state.Sprint.Status = models.SprintStatusCheckpoint
		state.Sprint.CheckpointTrigger = ""
		state.Sprint.Scope.Planned = []string{fixture.terminalID}
		state.Sprint.Timeline.CheckpointAt = &stamp
	})
	var replaced []byte
	afterResumePreflightTestHook = func() {
		fixture.mutateState(t, func(state *models.State) { state.Sprint.Timeline.CheckpointAt = &later })
		replaced = readStateBytes(t, fixture.stateFile)
	}
	t.Cleanup(func() { afterResumePreflightTestHook = nil })

	result, err := ResumeAtCheckpoint(fixture.projectRoot, "tester", stamp)
	if replaced == nil {
		t.Fatal("preflight hook did not run")
	}
	if result != nil {
		t.Errorf("ResumeAtCheckpoint() result = %+v, want nil on refusal", *result)
	}
	requireCheckpointMismatch(t, err, CheckpointMismatchDifferentCheckpoint, &later)
	if after := readStateBytes(t, fixture.stateFile); !bytes.Equal(replaced, after) {
		t.Errorf("state.yaml changed on refusal:\n--- after the replacement\n%s\n--- after the refused resume\n%s", replaced, after)
	}
}

// A checkpoint replaced while the reconciliation prepares its write makes that
// write retry, and the retry refuses before writing: state.yaml stays
// byte-identical.
func TestResumeAtCheckpoint_CheckpointReplacedDuringReconciliationWritesNothing(t *testing.T) {
	stamp := checkedResumeStamp
	later := stamp.Add(time.Minute)
	fixture := newEffectiveCompletionFixture(t, false)
	fixture.mutateState(t, func(state *models.State) {
		state.Sprint.Status = models.SprintStatusCheckpoint
		state.Sprint.CheckpointTrigger = ""
		state.Sprint.Scope.Planned = []string{fixture.terminalID}
		state.Sprint.Timeline.CheckpointAt = &stamp
	})
	var replaced []byte
	previousHooks := testReconcileIntegrationAnalysesHooks
	testReconcileIntegrationAnalysesHooks = &reconcileIntegrationAnalysesTestHooks{
		beforeValidation: func(*models.State) {
			if replaced != nil {
				return
			}
			fixture.mutateState(t, func(state *models.State) { state.Sprint.Timeline.CheckpointAt = &later })
			replaced = readStateBytes(t, fixture.stateFile)
		},
	}
	t.Cleanup(func() { testReconcileIntegrationAnalysesHooks = previousHooks })

	_, err := ResumeAtCheckpoint(fixture.projectRoot, "tester", stamp)
	if replaced == nil {
		t.Fatal("reconciliation hook did not run")
	}
	requireCheckpointMismatch(t, err, CheckpointMismatchDifferentCheckpoint, &later)
	if after := readStateBytes(t, fixture.stateFile); !bytes.Equal(replaced, after) {
		t.Errorf("state.yaml changed on refusal:\n--- after the replacement\n%s\n--- after the refused resume\n%s", replaced, after)
	}
}

// A refusal the transaction decided after its checkpoint check passed stands:
// a checkpoint opened once the transaction ended does not turn it into a
// checkpoint mismatch.
func TestResumeChecked_TransactionRefusalIsNotReclassified(t *testing.T) {
	root := t.TempDir()
	stamp := checkedResumeStamp
	stateFile := writeCheckedResumeState(t, root, &stamp, func(s *models.State) {
		s.Config.Mode = models.SystemModeStopped // no active HALT: resume refuses STOPPED
		s.Sprint.Status = models.SprintStatusInProgress
	})
	afterResumeMutationTestHook = func() {
		if err := db.For(stateFile).Modify(func(s *models.State) error {
			s.Sprint.Status = models.SprintStatusCheckpoint
			return nil
		}); err != nil {
			t.Errorf("open checkpoint: %v", err)
		}
	}
	t.Cleanup(func() { afterResumeMutationTestHook = nil })

	_, err := ResumeChecked(root, "human", ExpectNoCheckpoint())
	if errors.Is(err, ErrCheckpointMismatch) {
		t.Fatalf("error = %v, want the STOPPED refusal, not a checkpoint mismatch", err)
	}
	var precondition *PreconditionError
	if !errors.As(err, &precondition) || !strings.Contains(precondition.Reason, "STOPPED") {
		t.Fatalf("error = %v, want the STOPPED PreconditionError", err)
	}
}

// A checked resume leaves a receipt of the checkpoint it applied in its own
// transaction; a plain resume or a refusal leaves none, and a later checkpoint
// keeps it until a checked resume of that checkpoint replaces it.
func TestResumeAtCheckpoint_WritesApplicationReceipt(t *testing.T) {
	t.Parallel()
	stamp := checkedResumeStamp.In(time.FixedZone("UTC+2", 7200))
	root := t.TempDir()
	stateFile := writeCheckedResumeState(t, root, &stamp, nil)

	before := time.Now().UTC()
	if _, err := ResumeAtCheckpoint(root, "operator-1", stamp); err != nil {
		t.Fatalf("ResumeAtCheckpoint() error: %v", err)
	}
	state, err := db.For(stateFile).Read()
	if err != nil {
		t.Fatal(err)
	}
	receipt := state.Sprint.Timeline.CheckedResume
	if receipt == nil {
		t.Fatal("no checked_resume receipt after an applied checked resume")
	}
	if !receipt.CheckpointAt.Equal(stamp) || receipt.CheckpointAt.Location() != time.UTC {
		t.Errorf("receipt checkpoint_at = %v, want %v in UTC", receipt.CheckpointAt, stamp.UTC())
	}
	if receipt.ResumedAt.Before(before) || receipt.ResumedAt.Location() != time.UTC || receipt.ResumedBy != "operator-1" {
		t.Errorf("receipt = %+v, want resumed_at in UTC at or after %v by operator-1", *receipt, before)
	}
	applied := *receipt

	// a later checkpoint keeps the receipt
	later := stamp.Add(time.Hour)
	if err := db.For(stateFile).Modify(func(s *models.State) error {
		s.Sprint.Status = models.SprintStatusCheckpoint
		s.Sprint.Timeline.CheckpointAt = &later
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if state, err = db.For(stateFile).Read(); err != nil {
		t.Fatal(err)
	}
	if got := state.Sprint.Timeline.CheckedResume; got == nil || *got != applied {
		t.Fatalf("receipt after a later checkpoint = %+v, want %+v", got, applied)
	}

	// a refused checked resume of the old checkpoint writes nothing
	refusedBefore := readStateBytes(t, stateFile)
	_, err = ResumeAtCheckpoint(root, "operator-1", stamp)
	requireCheckpointMismatch(t, err, CheckpointMismatchDifferentCheckpoint, &later)
	if !bytes.Equal(refusedBefore, readStateBytes(t, stateFile)) {
		t.Error("state.yaml changed on refusal")
	}

	// a checked resume of the later checkpoint replaces the receipt
	if _, err := ResumeAtCheckpoint(root, "operator-2", later); err != nil {
		t.Fatalf("ResumeAtCheckpoint(later) error: %v", err)
	}
	if state, err = db.For(stateFile).Read(); err != nil {
		t.Fatal(err)
	}
	if got := state.Sprint.Timeline.CheckedResume; got == nil || !got.CheckpointAt.Equal(later) || got.ResumedBy != "operator-2" {
		t.Errorf("receipt after resuming the later checkpoint = %+v, want checkpoint_at %v by operator-2", got, later.UTC())
	}
}

// Only a resume that names a checkpoint records one: a plain resume and
// --expect-checkpoint none apply no checkpoint and write no receipt.
func TestResume_UncheckedOrNoneWritesNoReceipt(t *testing.T) {
	t.Parallel()
	stamp := checkedResumeStamp
	for name, run := range map[string]func(root string) error{
		"plain": func(root string) error { _, err := Resume(root, "human"); return err },
		"none":  func(root string) error { _, err := ResumeChecked(root, "human", ExpectNoCheckpoint()); return err },
	} {
		root := t.TempDir()
		stateFile := writeCheckedResumeState(t, root, &stamp, func(s *models.State) {
			if name == "none" {
				s.Config.Mode = models.SystemModePaused
				s.Sprint.Status = models.SprintStatusInProgress
			}
		})
		if err := run(root); err != nil {
			t.Fatalf("%s resume error: %v", name, err)
		}
		state, err := db.For(stateFile).Read()
		if err != nil {
			t.Fatal(err)
		}
		if state.Sprint.Timeline.CheckedResume != nil {
			t.Errorf("%s resume wrote a receipt: %+v", name, *state.Sprint.Timeline.CheckedResume)
		}
	}
}

// An integration completion refusal decided on the named checkpoint, after its
// reconciliation wrote, is not reported as a checkpoint mismatch when the
// checkpoint is replaced afterwards: a mismatch means nothing was written.
func TestResumeAtCheckpoint_CompletionRefusalOnNamedCheckpointIsNotReclassified(t *testing.T) {
	stamp := checkedResumeStamp
	later := stamp.Add(time.Minute)
	fixture := newEffectiveCompletionFixture(t, true)
	fixture.installPendingReplacement(t) // completion refuses; no planned work opens
	fixture.mutateState(t, func(state *models.State) {
		state.Sprint.Status = models.SprintStatusCheckpoint
		state.Sprint.CheckpointTrigger = ""
		state.Sprint.Scope.Planned = []string{fixture.terminalID}
		state.Sprint.Timeline.CheckpointAt = &stamp
	})
	hookRan := false
	afterResumeMutationTestHook = func() {
		hookRan = true
		fixture.mutateState(t, func(state *models.State) { state.Sprint.Timeline.CheckpointAt = &later })
	}
	t.Cleanup(func() { afterResumeMutationTestHook = nil })

	_, err := ResumeAtCheckpoint(fixture.projectRoot, "tester", stamp)
	if !hookRan {
		t.Fatal("post-mutation hook did not run")
	}
	if err == nil || errors.Is(err, ErrCheckpointMismatch) {
		t.Fatalf("error = %v, want the integration completion refusal, not a checkpoint mismatch", err)
	}
	if !strings.Contains(err.Error(), "integration is not effectively complete") {
		t.Errorf("error = %v, want the integration completion refusal", err)
	}
}

// The completion authorization of a checked resume can reconcile a write (a
// clean closure restored) and succeed; a checkpoint replaced after that, before
// the resume transaction, is refused as a checkpoint mismatch, so nothing the
// resume prepared may have been written: state.yaml differs from the original
// only by the replacement.
func TestResumeAtCheckpoint_CheckpointReplacedAfterAuthorizationWritesNothing(t *testing.T) {
	stamp := checkedResumeStamp
	later := stamp.Add(time.Minute)
	fixture := newEffectiveCompletionFixture(t, true)
	fixture.mutateState(t, func(state *models.State) {
		state.Goal.Integration.Closure = nil // reconciliation restores it
		state.Sprint.Status = models.SprintStatusCheckpoint
		state.Sprint.CheckpointTrigger = ""
		state.Sprint.Scope.Planned = []string{fixture.terminalID}
		state.Sprint.Timeline.CheckpointAt = &stamp
	})
	replace := func(state *models.State) error {
		state.Sprint.Timeline.CheckpointAt = &later
		return nil
	}
	expectedFile := filepath.Join(t.TempDir(), "state.yaml")
	if err := os.WriteFile(expectedFile, readStateBytes(t, fixture.stateFile), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := db.For(expectedFile).Modify(replace); err != nil {
		t.Fatal(err)
	}
	expected := readStateBytes(t, expectedFile)

	hookRan := false
	beforeEffectiveIntegrationProgressionMutationTestHook = func() {
		if hookRan {
			return
		}
		hookRan = true
		if err := db.For(fixture.stateFile).Modify(replace); err != nil {
			t.Errorf("replace checkpoint: %v", err)
		}
	}
	t.Cleanup(func() { beforeEffectiveIntegrationProgressionMutationTestHook = nil })

	_, err := ResumeAtCheckpoint(fixture.projectRoot, "tester", stamp)
	if !hookRan {
		t.Fatal("authorization did not succeed: progression hook did not run")
	}
	requireCheckpointMismatch(t, err, CheckpointMismatchDifferentCheckpoint, &later)
	if after := readStateBytes(t, fixture.stateFile); !bytes.Equal(expected, after) {
		t.Errorf("state.yaml differs from the original plus the replacement:\n--- want\n%s\n--- got\n%s", expected, after)
	}
}

// Without a replacement, the same checked resume applies what its
// authorization reconciled together with the resume.
func TestResumeAtCheckpoint_StagedReconciliationCommitsWithResume(t *testing.T) {
	stamp := checkedResumeStamp
	fixture := newEffectiveCompletionFixture(t, true)
	fixture.mutateState(t, func(state *models.State) {
		state.Goal.Integration.Closure = nil
		state.Sprint.Status = models.SprintStatusCheckpoint
		state.Sprint.CheckpointTrigger = ""
		state.Sprint.Scope.Planned = []string{fixture.terminalID}
		state.Sprint.Timeline.CheckpointAt = &stamp
	})
	if _, err := ResumeAtCheckpoint(fixture.projectRoot, "tester", stamp); err != nil {
		t.Fatalf("ResumeAtCheckpoint() error: %v", err)
	}
	state := fixture.readState(t)
	if state.Goal.Integration.Closure == nil || state.Goal.Integration.Closure.Status != models.IntegrationClosureStatusClean {
		t.Errorf("closure = %+v, want the reconciled clean closure", state.Goal.Integration.Closure)
	}
	if state.Sprint.Status == models.SprintStatusCheckpoint || state.Sprint.Timeline.CheckedResume == nil {
		t.Errorf("sprint status = %s, receipt = %v: want the resume applied", state.Sprint.Status, state.Sprint.Timeline.CheckedResume)
	}
}

// With Deep Review enabled, the restored clean closure is what unlocks the
// first Deep Review: one checked resume stages both, commits them with its
// receipt and resumes IN_PROGRESS, instead of refusing on every call because
// nothing it staged is written.
func TestResumeAtCheckpoint_StagedClosureSchedulesDeepReviewWithResume(t *testing.T) {
	stamp := checkedResumeStamp
	fixture := newEffectiveCompletionFixture(t, true)
	fixture.mutateState(t, func(state *models.State) {
		state.Config.DeepReview = &models.DeepReviewConfig{Enabled: true}
		state.Goal.Integration.Closure = nil
		state.Sprint.Status = models.SprintStatusCheckpoint
		state.Sprint.CheckpointTrigger = ""
		state.Sprint.Scope.Planned = []string{fixture.terminalID}
		state.Sprint.Timeline.CheckpointAt = &stamp
	})
	if _, err := ResumeAtCheckpoint(fixture.projectRoot, "tester", stamp); err != nil {
		t.Fatalf("ResumeAtCheckpoint() error: %v", err)
	}
	state := fixture.readState(t)
	if state.Goal.Integration.Closure == nil || state.Goal.Integration.Closure.Status != models.IntegrationClosureStatusClean {
		t.Errorf("closure = %+v, want the reconciled clean closure", state.Goal.Integration.Closure)
	}
	if state.FindTask("integration-deep-1") == nil || !slices.Contains(state.Sprint.Scope.Planned, "integration-deep-1") {
		t.Errorf("planned = %v: want integration-deep-1 scheduled with the resume", state.Sprint.Scope.Planned)
	}
	if state.Sprint.Status != models.SprintStatusInProgress || state.Sprint.Timeline.CheckedResume == nil {
		t.Errorf("sprint status = %s, receipt = %v: want an IN_PROGRESS resume with its receipt", state.Sprint.Status, state.Sprint.Timeline.CheckedResume)
	}
}

// A deferred-validation failure linked to a fix task while a checked resume
// stages its reconciliation makes the final suites required: the resume
// retries on that changed input and ends as one that found the link already
// recorded, rather than committing the Deep Review it staged without it.
func TestResumeAtCheckpoint_ConcurrentFinalSuiteRequirementIsChangedInput(t *testing.T) {
	stamp := checkedResumeStamp
	newFixture := func() *effectiveCompletionFixture {
		fixture := newEffectiveCompletionFixture(t, true)
		fixture.mutateState(t, func(state *models.State) {
			state.Config.DeepReview = &models.DeepReviewConfig{Enabled: true}
			state.Goal.Integration.Closure = nil
			state.Sprint.Status = models.SprintStatusCheckpoint
			state.Sprint.CheckpointTrigger = ""
			state.Sprint.Scope.Planned = []string{fixture.terminalID}
			state.Sprint.Timeline.CheckpointAt = &stamp
			state.Discovered = append(state.Discovered, models.Discovery{
				ID: "deferred-failure-1", By: models.DeferredValidationDiscoveryBy, During: "deferred-validation",
				Description: "suite failed after coding-single", Recommendation: "fix coding-single",
				Severity: models.DiscoverySeverityHigh, Urgency: models.DiscoveryUrgencyImmediate, Created: stamp,
			})
		})
		return fixture
	}
	link := func(state *models.State) {
		fix := "coding-single"
		state.Discovered[len(state.Discovered)-1].ConvertedToTask = &fix
	}
	outcome := func(fixture *effectiveCompletionFixture, err error) string {
		state := fixture.readState(t)
		return fmt.Sprintf("err=%v status=%s planned=%v", err, state.Sprint.Status, state.Sprint.Scope.Planned)
	}

	// The link recorded before the resume.
	recorded := newFixture()
	recorded.mutateState(t, link)
	_, err := ResumeAtCheckpoint(recorded.projectRoot, "tester", stamp)
	want := outcome(recorded, err)

	// The same link recorded while the resume stages its reconciliation.
	concurrent := newFixture()
	linked := false
	previousHooks := testReconcileIntegrationAnalysesHooks
	testReconcileIntegrationAnalysesHooks = &reconcileIntegrationAnalysesTestHooks{beforeValidation: func(*models.State) {
		if !linked {
			linked = true
			concurrent.mutateState(t, link)
		}
	}}
	t.Cleanup(func() { testReconcileIntegrationAnalysesHooks = previousHooks })
	_, err = ResumeAtCheckpoint(concurrent.projectRoot, "tester", stamp)
	if !linked {
		t.Fatal("reconciliation hook did not run")
	}
	if got := outcome(concurrent, err); got != want {
		t.Fatalf("resume with a concurrent link:\n got %s\nwant %s (the link recorded before the resume)", got, want)
	}
}

// A checked resume whose reconciliation opens planned work (a new global
// analysis for stale evidence) no longer needs completion: it commits the
// reconciliation with an IN_PROGRESS resume, as a plain resume does on its
// second call, instead of refusing on every call.
func TestResumeAtCheckpoint_ReconciliationOpeningWorkResumesInProgress(t *testing.T) {
	stamp := checkedResumeStamp
	fixture := newEffectiveCompletionFixture(t, false) // stale clean evidence
	fixture.mutateState(t, func(state *models.State) {
		state.Sprint.Status = models.SprintStatusCheckpoint
		state.Sprint.CheckpointTrigger = ""
		state.Sprint.Scope.Planned = []string{fixture.terminalID}
		state.Sprint.Timeline.CheckpointAt = &stamp
	})
	if _, err := ResumeAtCheckpoint(fixture.projectRoot, "tester", stamp); err != nil {
		t.Fatalf("ResumeAtCheckpoint() error: %v", err)
	}
	state := fixture.readState(t)
	if state.Sprint.Status != models.SprintStatusInProgress || state.Sprint.Timeline.CheckedResume == nil {
		t.Errorf("sprint status = %s, receipt = %v: want an IN_PROGRESS resume with its receipt", state.Sprint.Status, state.Sprint.Timeline.CheckedResume)
	}
	if !slices.Contains(state.Sprint.Scope.Planned, "integration-global-2") || state.FindTask("integration-global-2") == nil {
		t.Errorf("planned = %v: want the reconciled global analysis committed with the resume", state.Sprint.Scope.Planned)
	}
}

// A checkpoint replaced while the last allowed reconciliation attempt is
// staged is a checkpoint mismatch, not "reconciliation input changed": the
// stage checks the checkpoint before its input, on every attempt.
func TestResumeAtCheckpoint_CheckpointReplacedOnLastReconcileAttemptIsAMismatch(t *testing.T) {
	stamp := checkedResumeStamp
	later := stamp.Add(time.Minute)
	fixture := newEffectiveCompletionFixture(t, true)
	fixture.mutateState(t, func(state *models.State) {
		state.Goal.Integration.Closure = nil // reconciliation restores it
		state.Sprint.Status = models.SprintStatusCheckpoint
		state.Sprint.CheckpointTrigger = ""
		state.Sprint.Scope.Planned = []string{fixture.terminalID}
		state.Sprint.Timeline.CheckpointAt = &stamp
	})
	nudge := func(state *models.State) error { // an input change the guard accepts
		state.Sprint.Timeline.Deadline = state.Sprint.Timeline.Deadline.Add(time.Hour)
		return nil
	}
	replace := func(state *models.State) error {
		state.Sprint.Timeline.CheckpointAt = &later
		return nil
	}
	expectedFile := filepath.Join(t.TempDir(), "state.yaml")
	if err := os.WriteFile(expectedFile, readStateBytes(t, fixture.stateFile), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*models.State) error{nudge, nudge, replace} {
		if err := db.For(expectedFile).Modify(change); err != nil {
			t.Fatal(err)
		}
	}
	expected := readStateBytes(t, expectedFile)

	attempts := 0
	testReconcileIntegrationAnalysesHooks = &reconcileIntegrationAnalysesTestHooks{beforeValidation: func(*models.State) {
		attempts++
		change := nudge
		if attempts == maxIntegrationReconcileAttempts {
			change = replace
		}
		if attempts <= maxIntegrationReconcileAttempts {
			if err := db.For(fixture.stateFile).Modify(change); err != nil {
				t.Errorf("change state: %v", err)
			}
		}
	}}
	t.Cleanup(func() { testReconcileIntegrationAnalysesHooks = nil })

	_, err := ResumeAtCheckpoint(fixture.projectRoot, "tester", stamp)
	if attempts != maxIntegrationReconcileAttempts {
		t.Fatalf("reconciliation attempts = %d, want %d", attempts, maxIntegrationReconcileAttempts)
	}
	requireCheckpointMismatch(t, err, CheckpointMismatchDifferentCheckpoint, &later)
	if after := readStateBytes(t, fixture.stateFile); !bytes.Equal(expected, after) {
		t.Errorf("state.yaml differs from the original plus the test's changes:\n--- want\n%s\n--- got\n%s", expected, after)
	}
}
