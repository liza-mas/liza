package main

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/testhelpers"
)

func TestContractAmendmentAfterPlannerReplacement(t *testing.T) {
	root, statePath := setupArchitectureAmendmentCLI(t)
	const transition = "architecture-to-code-plan"
	if err := db.For(statePath).Modify(func(s *models.State) error {
		planner := testhelpers.BuildTaskByStatus("old-planner", models.TaskStatusBlocked, time.Now().UTC())
		planner.Type, planner.RolePair = models.TaskTypePlanning, "code-planning-pair"
		planner.AssignedTo, planner.Worktree = nil, nil
		entry := &s.FindTask("original").Output[0]
		entry.Supersedes, entry.Changed = planner.ID, "Use the clarified interface boundary"
		s.Tasks = append(s.Tasks, planner)
		s.Sprint.Scope.Planned = append(s.Sprint.Scope.Planned, planner.ID)
		s.Sprint.Status = models.SprintStatusCompleted
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ops.Proceed(root, "original", transition); err != nil {
		t.Fatal(err)
	}
	if err := db.For(statePath).Modify(func(s *models.State) error {
		s.Sprint.Status = models.SprintStatusInProgress
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	before := readState(t, statePath)
	parent := mustFindTask(t, before, "original")
	old := mustFindTask(t, before, "old-planner")
	child := mustFindTask(t, before, "original-cp-0")
	if old.Status != models.TaskStatusSuperseded || !reflect.DeepEqual(old.SupersededBy, []string{child.ID}) ||
		child.Supersedes == nil || *child.Supersedes != old.ID || !parent.TransitionsExecuted[transition] {
		t.Fatal("generation did not record the planner replacement")
	}

	correction := beginAmendmentCLI(t, root, statePath, "--contract", "--trigger", "interface-correction")
	prepareArchitectureCorrectionCLI(t, root, statePath, correction)
	pending := readState(t, statePath)
	for _, tc := range []struct {
		name, want string
		change     func(*models.State, *models.OutputEntry)
	}{
		{"altered manifest", "complete output manifest unchanged", func(_ *models.State, entry *models.OutputEntry) {
			entry.Supersedes, entry.Changed = "", ""
		}},
		{"fresh request", "supersedes references terminal task", func(s *models.State, _ *models.OutputEntry) {
			writer := s.FindTask(correction)
			writer.AmendsPlan, writer.AmendmentMode = "", ""
			s.FindTask(parent.ID).PlanAmendment = nil
		}},
		{"another plan replaced it", "supersedes references terminal task", func(s *models.State, _ *models.OutputEntry) {
			s.FindTask(child.ID).ParentTasks = []string{"another-plan"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output := []models.OutputEntry{parent.Output[0]}
			dir, path := setupMutationTestProject(t, func(s *models.State) {
				s.Tasks = db.CloneState(pending).Tasks
				tc.change(s, &output[0])
			})
			snapshot := readStateBytes(t, path)
			err := ops.SetTaskOutput(dir, &ops.SetTaskOutputInput{TaskID: correction, AgentID: "architect-1", Output: output})
			testhelpers.RequireErrorContains(t, err, tc.want)
			if readStateBytes(t, path) != snapshot {
				t.Fatal("refusal changed persisted state")
			}
		})
	}

	applyArchitectureCorrectionCLI(t, root, statePath, correction)
	after := readState(t, statePath)
	got := mustFindTask(t, after, parent.ID)
	if len(after.Tasks) != len(before.Tasks)+1 || got.PlanAmendment == nil || got.PlanAmendment.Pending != "" ||
		!reflect.DeepEqual(got.PlanAmendment.Applied, []string{correction}) {
		t.Fatal("expected only the reviewed correction to be added and applied")
	}
	if !reflect.DeepEqual(got.Output, parent.Output) || !reflect.DeepEqual(got.TransitionsExecuted, parent.TransitionsExecuted) ||
		!reflect.DeepEqual(got.ReviewCommit, parent.ReviewCommit) || !reflect.DeepEqual(got.Approvals, parent.Approvals) ||
		len(got.History) < len(parent.History) || !reflect.DeepEqual(got.History[:len(parent.History)], parent.History) {
		t.Fatal("amendment rewrote the original allocation, expansion or review history")
	}
	for _, id := range []string{old.ID, child.ID, "started-consumer"} {
		if !reflect.DeepEqual(before.FindTask(id), after.FindTask(id)) {
			t.Fatalf("amendment changed %s", id)
		}
	}
}

func TestPendingAmendmentBlocksConsumerCheckpointWithoutInvalidatingExecution(t *testing.T) {
	root, statePath := setupAmendmentCLI(t)
	correction := beginAmendmentCLI(t, root, statePath)
	before := readStateBytes(t, statePath)
	stdout, err := executeRootCommandCapture(t, root, "write-checkpoint", "ordinary",
		"--intent", "Continue existing implementation",
		"--validation-plan", "Run boundary tests",
		"--files-to-modify", "README.md",
		"--agent-id", "coder-2", "--json")
	if err == nil {
		t.Fatalf("consumer checkpoint escaped pending amendment: %s", stdout)
	}
	envelope := parseEnvelope(t, stdout)
	if envelope["ok"] != false || !strings.Contains(envelope["error"].(map[string]any)["message"].(string), "reviewed plan amendment pending for original") {
		t.Fatalf("consumer checkpoint refusal did not identify pending amendment: %s", stdout)
	}
	if readStateBytes(t, statePath) != before {
		t.Fatal("refused consumer checkpoint changed existing execution")
	}
	// The repair's real checkpoint, independent review and merge must proceed.
	mergeAmendmentCLI(t, root, statePath, correction, readState(t, statePath).FindTask("original").Output)
}

func TestReplanCLI_PreservesReviewedOutputIdentityThroughAdoption(t *testing.T) {
	root, statePath := setupAmendmentCLI(t)
	if err := db.For(statePath).Modify(func(state *models.State) error {
		// The reviewed whole-file planning reference permits handoff prose
		// changes; the output's strict Task 1 allocation remains frozen.
		state.FindTask("original").PlanRef = "specs/acceptance-plan.md"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	before := readState(t, statePath)
	runAmendmentCLI(t, root, "replan", "original", "--preserve-output-identity", "--trigger", "selector-equivalence", "--reason", "Correct handoff prose with unchanged selectors")
	pending := readState(t, statePath)
	correctionID := pending.FindTask("original").PlanAmendment.Pending
	correction := mustFindTask(t, pending, correctionID)
	if correctionID != "original-replan-1" || correction.AmendmentMode != models.PlanAmendmentPreserveIdentity || correction.PlanningChange == nil || correction.PlanningChange.Trigger != "selector-equivalence" {
		t.Fatalf("preserved replan metadata: %+v", correction)
	}
	output := before.FindTask("original").Output
	mergeAmendmentCLI(t, root, statePath, correctionID, output)
	runAmendmentCLI(t, root, "amend-plan", "original", "--apply", correctionID, "--agent-id", "orchestrator-1", "--json")
	after := readState(t, statePath)
	original := mustFindTask(t, after, "original")
	if original.TransitionsExecuted["replanned"] || original.PlanAmendment.Pending != "" || !reflect.DeepEqual(output, original.Output) || *original.ReviewCommit != *before.FindTask("original").ReviewCommit {
		t.Fatalf("original identity/review facts changed: %+v", original)
	}
	for _, id := range []string{"started-consumer", "ordinary"} {
		if !reflect.DeepEqual(before.FindTask(id), after.FindTask(id)) {
			t.Fatalf("preserved replan changed consumer %s", id)
		}
	}
}
