package agent

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// exhaustedRepairProject is the PI1a stop (D-74): two repair rounds ran and a
// third accepted Deep Review report waits with a repair and its proof.
func exhaustedRepairProject(t *testing.T, repairTrigger models.TransitionTrigger) (string, *db.Blackboard) {
	t.Helper()
	root := t.TempDir()
	statePath, _ := testhelpers.SetupLizaDir(t, root)
	if err := os.WriteFile(root+"/README.md", []byte("# Goal\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pipelinePath := paths.New(root).FrozenPipelinePath()
	pipeline, err := os.ReadFile(pipelinePath)
	if err != nil {
		t.Fatal(err)
	}
	before, after, found := strings.Cut(string(pipeline), "- name: deep-review-to-fix\n")
	if !found {
		t.Fatal("fixture: no deep-review-to-fix transition")
	}
	after = strings.Replace(after, "trigger: auto", "trigger: "+string(repairTrigger), 1)
	if err := os.WriteFile(pipelinePath, []byte(before+"- name: deep-review-to-fix\n"+after), 0o600); err != nil {
		t.Fatal(err)
	}

	state := handoffState()
	state.Config.DeepReview = &models.DeepReviewConfig{Enabled: true}
	state.Goal.Integration = &models.IntegrationLifecycle{}
	for round := 1; round <= 3; round++ {
		report := testhelpers.BuildTaskByStatus(fmt.Sprintf("deep-%d", round), models.TaskStatusMerged, time.Now().UTC())
		report.RolePair = "deep-review-pair"
		report.IntegrationAnalysis = &models.IntegrationAnalysisMetadata{
			Key: fmt.Sprintf("deep:%d", round), Phase: models.IntegrationAnalysisPhaseDeep, Generation: round, SourceCommit: "source",
		}
		if round < 3 {
			// Rounds one and two are archived as run; only their count matters.
			report.TransitionsExecuted = map[string]bool{"deep-review-to-fix": true}
		} else {
			report.Output = []models.OutputEntry{
				{Desc: "repair", DoneWhen: "repaired", Scope: "pkg/a", SpecRef: "README.md"},
				{Desc: "prove", DoneWhen: "proved", Scope: "pkg/b", SpecRef: "README.md", DependsOn: []string{"0"}},
			}
		}
		state.Tasks = append(state.Tasks, report)
		state.Sprint.Scope.Planned = append(state.Sprint.Scope.Planned, report.ID)
		state.Goal.Integration.DeepReviews = append(state.Goal.Integration.DeepReviews, models.IntegrationGlobalGeneration{
			Generation: round, AnalysisTaskID: report.ID, AnalysisKey: report.IntegrationAnalysis.Key,
			Verdict: models.IntegrationAnalysisVerdictFindings, SourceCommit: "source", ReportCommit: "report",
		})
	}
	return root, testhelpers.WriteInitialState(t, statePath, state)
}

func approveRepairRounds(t *testing.T, root string, rounds int) {
	t.Helper()
	report, err := ops.IntegrationBudgets(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ops.SetIntegrationBudget(root, ops.SetIntegrationBudgetInput{
		Budget: models.IntegrationBudgetRepairRounds, Value: rounds, Approver: "Ada Owner", Reason: "third report",
		Approval: fmt.Sprintf("APPROVED: run %s created %s, repair-rounds change 1, from %d to %d",
			report.RunID, report.RunCreated.Format(time.RFC3339Nano), rounds-1, rounds),
	}); err != nil {
		t.Fatal(err)
	}
}

// With the repair budget spent, no wait launches the orchestrator: it could
// only checkpoint, be resumed and find the same report again. An approved round
// ends that in the way the pipeline's own transition runs.
func TestExhaustedRepairBudgetWakesNoOneUntilItChanges(t *testing.T) {
	withAbortTickInterval(t, 10*time.Millisecond)
	for _, tc := range []struct {
		trigger models.TransitionTrigger
		want    OrchestratorWakeTrigger
		repairs int
	}{
		{trigger: models.TransitionTriggerAuto, want: WakeTriggerNone, repairs: 2},
		{trigger: models.TransitionTriggerManual, want: WakeTriggerPlanningComplete},
	} {
		t.Run(string(tc.trigger), func(t *testing.T) {
			root, bb := exhaustedRepairProject(t, tc.trigger)
			strategy := &orchestratorStrategy{}
			wait := func() OrchestratorWakeTrigger {
				t.Helper()
				woke, err := strategy.WaitForWork(context.Background(), bb, orchestratorScipConfig(root), time.Millisecond, 200*time.Millisecond)
				if err != nil {
					t.Fatal(err)
				}
				if !woke {
					return WakeTriggerNone
				}
				return strategy.wake.Trigger
			}
			tasks := len(mustReadState(t, bb).Tasks)

			// GIVEN the loop D-74 recorded: a hand-off checkpoint, auto-resumed
			if err := bb.Modify(func(s *models.State) error { checkpointed(s); return nil }); err != nil {
				t.Fatal(err)
			}
			result, err := ops.AutoResume(root, "auto-resume")
			if err != nil || result.TransitionsExecuted != 0 {
				t.Fatalf("auto-resume = %+v, %v; want no transition", result, err)
			}
			if _, err := strategy.PreWork(context.Background(), bb, orchestratorScipConfig(root)); err != nil {
				t.Fatal(err)
			}

			// WHEN it waits again and again, THEN nothing wakes it or is created
			for range 3 {
				if got := wait(); got != WakeTriggerNone {
					t.Fatalf("woke %s with the repair budget spent", got)
				}
			}
			if got := mustReadState(t, bb); len(got.Tasks) != tasks || got.Sprint.Status != models.SprintStatusInProgress {
				t.Fatalf("sprint %s with %d tasks, want IN_PROGRESS with %d", got.Sprint.Status, len(got.Tasks), tasks)
			}

			approveRepairRounds(t, root, 3)

			for range 3 {
				if got := wait(); got != tc.want {
					t.Fatalf("after the approved round: wake %s, want %s", got, tc.want)
				}
			}
			after := mustReadState(t, bb)
			repairs := 0
			for _, task := range after.Tasks {
				if slices.Contains(task.ParentTasks, "deep-3") {
					repairs++
				}
			}
			if repairs != tc.repairs {
				t.Fatalf("%d repair tasks, want %d", repairs, tc.repairs)
			}
		})
	}
}
