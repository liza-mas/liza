package main

import (
	"bytes"
	"os"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// checkpointProject persists an IN_PROGRESS sprint planning exactly tasks.
func checkpointProject(t *testing.T, tasks ...models.Task) (root, statePath string) {
	t.Helper()
	root = t.TempDir()
	testhelpers.SetupTestGitRepo(t, root)
	statePath, _ = testhelpers.SetupLizaDir(t, root)
	state := testhelpers.CreateValidState()
	state.Sprint.Status = models.SprintStatusInProgress
	state.Agents["orchestrator-1"] = testhelpers.RegisteredTestAgent("orchestrator")
	state.Tasks = tasks
	state.Sprint.Scope.Planned = nil
	for _, task := range tasks {
		state.Sprint.Scope.Planned = append(state.Sprint.Scope.Planned, task.ID)
	}
	testhelpers.WriteInitialState(t, statePath, state)
	return root, statePath
}

func mergedSource(id, rolePair string) models.Task {
	task := testhelpers.BuildTaskByStatus(id, models.TaskStatusMerged, time.Now().UTC())
	task.RolePair = rolePair
	task.Output = []models.OutputEntry{{Desc: "fix", DoneWhen: "tests pass", Scope: "pkg", SpecRef: "README.md"}}
	return task
}

func asCaller(t *testing.T, agentID string) {
	t.Helper()
	t.Setenv(brand.EnvName("AGENT_ID"), agentID)
	t.Setenv(brand.LegacyEnvName("AGENT_ID"), agentID)
}

// GH #260: by the time the orchestrator asked for its checkpoint, the auto
// transition had run. The request has no purpose left and must not pause anyone.
func TestAgentSprintCheckpointAfterAutoTransitionIsNoOp(t *testing.T) {
	// GIVEN an integration analysis its auto transition already expanded
	root, statePath := checkpointProject(t, mergedSource("analysis", "integration-pair"))
	report, err := ops.ExecuteTransitionsReportWith(root, "auto", ops.AdmitReviewed)
	if err != nil || len(report.Results) != 1 {
		t.Fatalf("fixture: auto pass = %+v, %v; want one executed transition", report, err)
	}
	before, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}

	// WHEN the orchestrator agent runs sprint-checkpoint
	asCaller(t, "orchestrator-1")
	stdout, err := executeRootCommandCapture(t, root, "sprint-checkpoint", "--json")

	// THEN it succeeds, says nothing was due, and changes nothing
	if err != nil {
		t.Fatalf("sprint-checkpoint: %v\n%s", err, stdout)
	}
	envelope := parseEnvelope(t, stdout)
	result, _ := envelope["result"].(map[string]any)
	if message, _ := result["message"].(string); envelope["ok"] != true || result["no_op"] != true || message == "" {
		t.Errorf("envelope = %v, want ok with a no_op result and a message", envelope)
	}
	after, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		sprint := readState(t, statePath).Sprint
		t.Errorf("state changed: sprint = %s, checkpoint_trigger %q", sprint.Status, sprint.CheckpointTrigger)
	}
	if _, err := os.Stat(paths.New(root).SprintSummaryPath()); !os.IsNotExist(err) {
		t.Errorf("sprint summary written by a no-op (stat: %v)", err)
	}
}

func TestSprintCheckpointStillCheckpoints(t *testing.T) {
	active := testhelpers.BuildTaskByStatus("active", models.TaskStatusImplementing, time.Now().UTC())
	merged := testhelpers.BuildTaskByStatus("done", models.TaskStatusMerged, time.Now().UTC())
	merged.RolePair = "coding-pair"
	for _, tc := range []struct {
		name, agentID string
		task          models.Task
		wantTrigger   string
	}{
		{name: "operator forces a pause of unfinished work", task: active},
		{name: "agent gates a pending manual plan", agentID: "orchestrator-1", task: mergedSource("plan", "code-planning-pair"), wantTrigger: models.CheckpointTriggerPlanningComplete},
		{name: "agent closes a complete sprint", agentID: "orchestrator-1", task: merged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, statePath := checkpointProject(t, tc.task)
			asCaller(t, tc.agentID)

			if stdout, err := executeRootCommandCapture(t, root, "sprint-checkpoint", "--json"); err != nil {
				t.Fatalf("sprint-checkpoint: %v\n%s", err, stdout)
			}
			if sprint := readState(t, statePath).Sprint; sprint.Status != models.SprintStatusCheckpoint || sprint.CheckpointTrigger != tc.wantTrigger {
				t.Fatalf("sprint = %s/%q, want CHECKPOINT/%q", sprint.Status, sprint.CheckpointTrigger, tc.wantTrigger)
			}
		})
	}
}
