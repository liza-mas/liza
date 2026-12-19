package ops

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/errors"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/testhelpers"
)

func TestAssessHypothesisExhausted_Validation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		taskID      string
		agentID     string
		errContains string
	}{
		{
			name:        "empty task ID",
			agentID:     "orchestrator-1",
			errContains: "task ID is required",
		},
		{
			name:        "empty agent ID",
			taskID:      "task-1",
			errContains: "agent ID is required",
		},
		{
			name:        "non-orchestrator agent ID",
			taskID:      "task-1",
			agentID:     "coder-1",
			errContains: "only orchestrator agents can assess hypothesis-exhausted tasks",
		},
		{
			name:        "reviewer agent ID",
			taskID:      "task-1",
			agentID:     "code-reviewer-1",
			errContains: "only orchestrator agents can assess hypothesis-exhausted tasks",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := AssessHypothesisExhausted("/nonexistent", tt.taskID, "", tt.agentID)
			if err == nil {
				t.Fatal("Expected error, got nil")
			}
			if !strings.Contains(err.Error(), tt.errContains) {
				t.Errorf("Error = %q, want to contain %q", err.Error(), tt.errContains)
			}
		})
	}
}

func TestAssessHypothesisExhausted_TaskNotFound(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	stateFile, _ := testhelpers.SetupLizaDir(t, tmpDir)

	state := testhelpers.CreateValidState()
	testhelpers.WriteInitialState(t, stateFile, state)

	_, err := AssessHypothesisExhausted(tmpDir, "nonexistent", "", "orchestrator-1")
	if err == nil {
		t.Fatal("Expected error for nonexistent task")
	}
	if !errors.IsNotFound(err) {
		t.Errorf("expected NotFoundError, got %T: %v", err, err)
	}
}

func TestAssessHypothesisExhausted_InsufficientFailures(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	stateFile, _ := testhelpers.SetupLizaDir(t, tmpDir)

	now := time.Now().UTC()
	state := testhelpers.CreateValidState()
	task := testhelpers.BuildTaskByStatus("task-1", models.TaskStatusReady, now)
	task.FailedBy = []string{"coder-1"} // only 1, need 2+
	state.Tasks = []models.Task{task}
	testhelpers.WriteInitialState(t, stateFile, state)

	_, err := AssessHypothesisExhausted(tmpDir, "task-1", "", "orchestrator-1")
	if err == nil {
		t.Fatal("Expected error for task with <2 failures")
	}
	if !strings.Contains(err.Error(), "failed_by") {
		t.Errorf("Error = %q, want to contain 'failed_by'", err.Error())
	}
}

func TestAssessHypothesisExhausted_TerminalStatus(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	stateFile, _ := testhelpers.SetupLizaDir(t, tmpDir)

	now := time.Now().UTC()
	state := testhelpers.CreateValidState()
	task := testhelpers.BuildTaskByStatus("task-1", models.TaskStatusMerged, now)
	task.FailedBy = []string{"coder-1", "coder-2"}
	state.Tasks = []models.Task{task}
	testhelpers.WriteInitialState(t, stateFile, state)

	_, err := AssessHypothesisExhausted(tmpDir, "task-1", "", "orchestrator-1")
	if err == nil {
		t.Fatal("Expected error for terminal task")
	}
	if !strings.Contains(err.Error(), "terminal status") {
		t.Errorf("Error = %q, want to contain 'terminal status'", err.Error())
	}
}

// Issue 234: the assessment is a record. It must not undo an unblock or take a
// live task from its doer.
func TestAssessHypothesisExhausted_KeepsStatusAndOwnership(t *testing.T) {
	t.Parallel()
	for _, status := range []models.TaskStatus{models.TaskStatusReady, models.TaskStatusImplementing, models.TaskStatusBlocked} {
		t.Run(string(status), func(t *testing.T) {
			t.Parallel()
			tmpDir := t.TempDir()
			stateFile, _ := testhelpers.SetupLizaDir(t, tmpDir)
			now := time.Now().UTC()
			state := testhelpers.CreateValidState()
			task := testhelpers.BuildTaskByStatus("task-1", status, now)
			task.FailedBy = []string{"coder-1", "coder-2"}
			state.Tasks = []models.Task{task}
			if task.AssignedTo != nil {
				state.Agents[*task.AssignedTo] = workingAgentForTask("task-1", now)
			}
			testhelpers.WriteInitialState(t, stateFile, state)
			before := readStateForTest(t, stateFile)

			result, err := AssessHypothesisExhausted(tmpDir, "task-1", "Needs spec revision", "orchestrator-1")
			if err != nil {
				t.Fatalf("AssessHypothesisExhausted() error: %v", err)
			}
			if result.TaskID != "task-1" {
				t.Errorf("TaskID = %q, want %q", result.TaskID, "task-1")
			}

			after := readStateForTest(t, stateFile)
			want, got := before.FindTask("task-1"), after.FindTask("task-1")
			if got.Status != want.Status {
				t.Errorf("assessment moved the task from %s to %s", want.Status, got.Status)
			}
			if len(got.History) != len(want.History)+1 {
				t.Fatalf("history grew by %d entries, want 1", len(got.History)-len(want.History))
			}
			entry := got.History[len(got.History)-1]
			if entry.Event != models.TaskEventOrchestratorAssessment || entry.Agent == nil || *entry.Agent != "orchestrator-1" ||
				entry.Note == nil || *entry.Note != "Needs spec revision" {
				t.Errorf("recorded entry = %+v, want the orchestrator's assessment with its note", entry)
			}
			// Apart from the record and its lifecycle receipt, nothing moved.
			unrecorded := *got
			unrecorded.History, unrecorded.Lifecycle = want.History, want.Lifecycle
			if !reflect.DeepEqual(&unrecorded, want) {
				t.Errorf("assessment changed the task: status %s -> %s, assigned_to %v -> %v", want.Status, got.Status, want.AssignedTo, got.AssignedTo)
			}
			if !reflect.DeepEqual(after.Agents, before.Agents) {
				t.Error("assessment changed an agent row")
			}
		})
	}
}

func TestAssessHypothesisExhausted_PreservesBlockedDisposition(t *testing.T) {
	for _, key := range []string{models.AwaitingHumanExtraKey, AwaitedTasksExtraKey} {
		t.Run(key, func(t *testing.T) {
			root := t.TempDir()
			file, _ := testhelpers.SetupLizaDir(t, root)
			state := testhelpers.CreateValidState()
			now := time.Now().UTC()
			task := testhelpers.BuildTaskByStatus("task-1", models.TaskStatusBlocked, now)
			task.FailedBy = []string{"coder-1", "coder-2"}
			entry := models.TaskHistoryEntry{Time: now, Event: models.TaskEventBlocked,
				Extra: map[string]any{models.AwaitingHumanExtraKey: "confirm scope"}}
			if key == AwaitedTasksExtraKey {
				entry.Event = models.TaskEventOrchestratorAssessment
				entry.Extra = map[string]any{AwaitedTasksExtraKey: []string{"other"}, AssessmentFingerprintExtraKey: strings.Repeat("a", 64)}
			}
			task.History = append(task.History, entry)
			state.Tasks = []models.Task{task}
			testhelpers.WriteInitialState(t, file, state)
			before := readStateForTest(t, file)
			_, err := AssessHypothesisExhausted(root, task.ID, "stale guidance", "orchestrator-1")
			testhelpers.RequireErrorContains(t, err, "blocked disposition")
			if !reflect.DeepEqual(before.FindTask(task.ID), readStateForTest(t, file).FindTask(task.ID)) {
				t.Fatal("stale assessment changed the blocked task")
			}
		})
	}
}

func TestAssessHypothesisExhausted_SuccessWithoutNote(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	stateFile, _ := testhelpers.SetupLizaDir(t, tmpDir)

	now := time.Now().UTC()
	state := testhelpers.CreateValidState()
	task := testhelpers.BuildTaskByStatus("task-1", models.TaskStatusReady, now)
	task.FailedBy = []string{"coder-1", "coder-2"}
	state.Tasks = []models.Task{task}
	testhelpers.WriteInitialState(t, stateFile, state)

	_, err := AssessHypothesisExhausted(tmpDir, "task-1", "", "orchestrator-1")
	if err != nil {
		t.Fatalf("AssessHypothesisExhausted() error: %v", err)
	}

	bb := db.New(stateFile)
	readState, err := bb.Read()
	if err != nil {
		t.Fatalf("Failed to read state: %v", err)
	}

	readTask := readState.FindTask("task-1")
	lastHistory := readTask.History[len(readTask.History)-1]
	if lastHistory.Note != nil {
		t.Errorf("Expected nil note, got %v", lastHistory.Note)
	}
}

func TestAssessHypothesisExhausted_Idempotent(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	stateFile, _ := testhelpers.SetupLizaDir(t, tmpDir)

	now := time.Now().UTC()
	state := testhelpers.CreateValidState()
	task := testhelpers.BuildTaskByStatus("task-1", models.TaskStatusReady, now)
	task.FailedBy = []string{"coder-1", "coder-2"}
	state.Tasks = []models.Task{task}
	testhelpers.WriteInitialState(t, stateFile, state)

	// First assessment
	_, err := AssessHypothesisExhausted(tmpDir, "task-1", "first", "orchestrator-1")
	if err != nil {
		t.Fatalf("First AssessHypothesisExhausted() error: %v", err)
	}

	// Second assessment
	_, err = AssessHypothesisExhausted(tmpDir, "task-1", "second", "orchestrator-1")
	if err != nil {
		t.Fatalf("Second AssessHypothesisExhausted() error: %v", err)
	}

	// Verify two entries
	bb := db.New(stateFile)
	readState, err := bb.Read()
	if err != nil {
		t.Fatalf("Failed to read state: %v", err)
	}

	readTask := readState.FindTask("task-1")
	assessmentCount := 0
	for _, entry := range readTask.History {
		if entry.Event == models.TaskEventOrchestratorAssessment {
			assessmentCount++
		}
	}
	if assessmentCount != 2 {
		t.Errorf("Expected 2 assessment entries, got %d", assessmentCount)
	}
}
