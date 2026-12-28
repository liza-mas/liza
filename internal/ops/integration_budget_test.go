package ops

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	gitpkg "github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

func integrationBudgetProject(t *testing.T, mutate func(*models.State)) (string, *db.Blackboard) {
	t.Helper()
	return autoSourceProject(t, func(s *models.State) {
		s.Config.MaxGlobalIntegrationGenerations = 0
		s.Config.DeepReview = &models.DeepReviewConfig{Enabled: true}
		if mutate != nil {
			mutate(s)
		}
	})
}

// approvedInput is the request with the phrase the command asks for, as a
// person would type it back.
func approvedInput(t *testing.T, root string, budget models.IntegrationBudget, value int) SetIntegrationBudgetInput {
	t.Helper()
	input := SetIntegrationBudgetInput{Budget: budget, Value: value, Approver: "Ada Owner", Reason: "one more pass"}
	_, err := SetIntegrationBudget(root, input)
	var refusal *PreconditionError
	if !errors.As(err, &refusal) || refusal.Details["code"] != integrationBudgetApprovalMissing {
		t.Fatalf("request without approval = %v, want %s", err, integrationBudgetApprovalMissing)
	}
	input.Approval, _ = refusal.Details["required_approval"].(string)
	return input
}

func mustSetIntegrationBudget(t *testing.T, root string, budget models.IntegrationBudget, value int) *SetIntegrationBudgetResult {
	t.Helper()
	result, err := SetIntegrationBudget(root, approvedInput(t, root, budget, value))
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func stateBytes(t *testing.T, root string) []byte {
	t.Helper()
	data, err := os.ReadFile(paths.New(root).StatePath())
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func requireIntegrationBudgetRefusal(t *testing.T, root string, input SetIntegrationBudgetInput, code string) {
	t.Helper()
	before := stateBytes(t, root)
	result, err := SetIntegrationBudget(root, input)
	var refusal *PreconditionError
	if !errors.As(err, &refusal) || refusal.Details["code"] != code {
		t.Fatalf("set = %+v, %v; want refusal %s", result, err, code)
	}
	if !bytes.Equal(before, stateBytes(t, root)) {
		t.Fatalf("refusal %s changed the state", code)
	}
}

func TestSetIntegrationBudgetChangesOnlyItsBudget(t *testing.T) {
	t.Parallel()
	defaults := map[models.IntegrationBudget]int{
		models.IntegrationBudgetGlobalGenerations: 3, models.IntegrationBudgetDeepReviewGenerations: 4,
		models.IntegrationBudgetRepairRounds: 2, models.IntegrationBudgetIntegrationRechecks: 3,
	}
	for _, budget := range models.IntegrationBudgets {
		t.Run(string(budget), func(t *testing.T) {
			t.Parallel()
			root, bb := integrationBudgetProject(t, nil)
			before := readBoard(t, bb)

			result := mustSetIntegrationBudget(t, root, budget, defaults[budget]+1)

			after := readBoard(t, bb)
			for _, other := range models.IntegrationBudgets {
				want := defaults[other]
				if other == budget {
					want++
				}
				if got := after.Config.IntegrationBudget(other); got != want {
					t.Errorf("%s = %d, want %d", other, got, want)
				}
			}
			// The untouched budgets stay unset, not pinned to today's default.
			want := before.Config
			policy := *before.Config.DeepReview
			want.DeepReview = &policy
			want.SetIntegrationBudget(budget, defaults[budget]+1)
			if !reflect.DeepEqual(after.Config, want) {
				t.Errorf("config = %+v, want only %s changed", after.Config, budget)
			}
			change := after.IntegrationBudgetChanges[0]
			if len(after.IntegrationBudgetChanges) != 1 || result.Outcome != "replaced" || change.Time.IsZero() ||
				change.Number != 1 || change.From != defaults[budget] || change.To != defaults[budget]+1 ||
				change.Actor != "operator" || change.Approver != "Ada Owner" || change.Reason != "one more pass" ||
				change.RunID != after.Goal.ID || !change.RunCreated.Equal(after.Goal.Created) {
				t.Errorf("record = %+v", change)
			}
			activity, err := os.ReadFile(paths.New(root).LogPath())
			if err != nil || !strings.Contains(string(activity), "approved by Ada Owner: one more pass") {
				t.Errorf("activity log = %q, %v; want the change", activity, err)
			}
		})
	}
}

func TestSetIntegrationBudgetRefusalsWriteNothing(t *testing.T) {
	t.Parallel()
	const budget = models.IntegrationBudgetRepairRounds
	for _, tc := range []struct {
		name   string
		code   string
		state  func(*models.State)
		change func(*SetIntegrationBudgetInput)
	}{
		{name: "approval for another value", code: integrationBudgetApprovalStale, change: func(in *SetIntegrationBudgetInput) { in.Value = 4 }},
		{name: "approval for another budget", code: integrationBudgetApprovalStale, change: func(in *SetIntegrationBudgetInput) {
			in.Budget = models.IntegrationBudgetIntegrationRechecks
			in.Value = 4
		}},
		{name: "loose approval", code: integrationBudgetApprovalStale, change: func(in *SetIntegrationBudgetInput) { in.Approval = "APPROVED" }},
		{name: "blank approval", code: integrationBudgetApprovalMissing, change: func(in *SetIntegrationBudgetInput) { in.Approval = "  " }},
		{name: "no approver", code: integrationBudgetApproverInvalid, change: func(in *SetIntegrationBudgetInput) { in.Approver = " " }},
		{name: "operator as approver", code: integrationBudgetApproverInvalid, change: func(in *SetIntegrationBudgetInput) { in.Approver = "Operator" }},
		{name: "agent as approver", code: integrationBudgetApproverInvalid, change: func(in *SetIntegrationBudgetInput) { in.Approver = "orchestrator-7" }},
		{name: "no reason", code: integrationBudgetReasonInvalid, change: func(in *SetIntegrationBudgetInput) { in.Reason = "\n" }},
		{name: "zero", code: integrationBudgetValueInvalid, change: func(in *SetIntegrationBudgetInput) { in.Value = 0 }},
		{name: "unknown budget", code: integrationBudgetValueInvalid, change: func(in *SetIntegrationBudgetInput) { in.Budget = "token-limit" }},
		{name: "completed goal", code: integrationBudgetGoalCompleted, state: func(s *models.State) { s.Goal.Status = models.GoalStatusCompleted }},
		{name: "no Deep Review policy", code: integrationBudgetNoPolicy, state: func(s *models.State) { s.Config.DeepReview = nil }},
		{name: "no goal id", code: integrationBudgetRunIdentityMissing, state: func(s *models.State) { s.Goal.ID = "" }},
		{name: "no creation time", code: integrationBudgetRunIdentityMissing, state: func(s *models.State) { s.Goal.Created = time.Time{} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// GIVEN a request that is fully approved but for one thing
			root, bb := integrationBudgetProject(t, func(s *models.State) {
				s.Agents["orchestrator-7"] = testhelpers.RegisteredTestAgent("orchestrator")
			})
			input := approvedInput(t, root, budget, 3)
			if tc.state != nil {
				if err := bb.Modify(func(s *models.State) error { tc.state(s); return nil }); err != nil {
					t.Fatal(err)
				}
			}
			if tc.change != nil {
				tc.change(&input)
			}

			requireIntegrationBudgetRefusal(t, root, input, tc.code)
		})
	}
}

// An approval is spent by its change: neither a retry nor a return to the old
// value revives it.
func TestIntegrationBudgetApprovalIsSingleUse(t *testing.T) {
	t.Parallel()
	const budget = models.IntegrationBudgetGlobalGenerations
	root, bb := integrationBudgetProject(t, nil)
	first := approvedInput(t, root, budget, 4)
	if _, err := SetIntegrationBudget(root, first); err != nil {
		t.Fatal(err)
	}

	// A retry after a lost response finds the value in force and publishes
	// nothing, not even a liveness update that was waiting for the next write.
	state := readBoard(t, bb)
	agentID := "coder-1"
	if err := bb.Modify(func(s *models.State) error {
		s.Agents[agentID] = testhelpers.RegisteredTestAgent("coder")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	pendLiveness(t, bb, agentID)
	before := stateBytes(t, root)
	if result, err := SetIntegrationBudget(root, first); err != nil || result.Outcome != "unchanged" || result.Change != nil {
		t.Fatalf("retry = %+v, %v; want unchanged", result, err)
	}
	if !bytes.Equal(before, stateBytes(t, root)) {
		t.Fatal("an unchanged retry wrote the state")
	}

	mustSetIntegrationBudget(t, root, budget, 3)
	requireIntegrationBudgetRefusal(t, root, first, integrationBudgetApprovalStale)
	if got := readBoard(t, bb); len(got.IntegrationBudgetChanges) != len(state.IntegrationBudgetChanges)+1 {
		t.Fatalf("records = %d, want 2", len(got.IntegrationBudgetChanges))
	}
}

// pendLiveness records a heartbeat that the next publishing write folds in.
func pendLiveness(t *testing.T, bb *db.Blackboard, agentID string) {
	t.Helper()
	agent := readBoard(t, bb).Agents[agentID]
	now := time.Now().UTC().Add(time.Minute)
	if err := db.WriteLivenessRecord(bb.GetStatePath(), db.LivenessRecord{
		AgentID: agentID, Generation: agent.Generation, Seq: agent.LivenessSeq + 1, Heartbeat: now, LeaseExpires: now.Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if folded := readBoard(t, bb).Agents[agentID]; !folded.Heartbeat.Equal(now) {
		t.Fatalf("fixture: heartbeat %v is not pending", folded.Heartbeat)
	}
}

func TestConcurrentIntegrationBudgetChangesUseOneApprovalOnce(t *testing.T) {
	t.Parallel()
	root, bb := integrationBudgetProject(t, nil)
	input := approvedInput(t, root, models.IntegrationBudgetRepairRounds, 3)

	var wg sync.WaitGroup
	outcomes := make([]string, 6)
	for i := range outcomes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := SetIntegrationBudget(root, input)
			if err != nil {
				outcomes[i] = err.Error()
				return
			}
			outcomes[i] = result.Outcome
		}()
	}
	wg.Wait()

	slices.Sort(outcomes)
	if want := []string{"replaced", "unchanged", "unchanged", "unchanged", "unchanged", "unchanged"}; !slices.Equal(outcomes, want) {
		t.Fatalf("outcomes = %v, want one change", outcomes)
	}
	if got := len(readBoard(t, bb).IntegrationBudgetChanges); got != 1 {
		t.Fatalf("records = %d, want 1", got)
	}
}

// Goal ids have one-second resolution, so the id alone would let one run's
// approval work on another.
func TestIntegrationBudgetApprovalDoesNotCrossRunsOfTheSameSecond(t *testing.T) {
	t.Parallel()
	second := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	runAt := func(created time.Time) string {
		root, bb := integrationBudgetProject(t, func(s *models.State) {
			initial := composeInitialState(InitialStateInputs{Description: "goal", SpecRef: "README.md", Timestamp: created})
			s.Goal.ID, s.Goal.Created = initial.Goal.ID, initial.Goal.Created
		})
		if got := readBoard(t, bb).Goal.Created; !got.Equal(created) {
			t.Fatalf("persisted creation %v, want %v", got, created)
		}
		return root
	}
	a, b := runAt(second.Add(1*time.Nanosecond)), runAt(second.Add(2*time.Nanosecond))
	reportA, err := IntegrationBudgets(a)
	if err != nil {
		t.Fatal(err)
	}
	reportB, err := IntegrationBudgets(b)
	if err != nil {
		t.Fatal(err)
	}
	if reportA.RunID != reportB.RunID {
		t.Fatalf("fixture: run ids %q and %q differ", reportA.RunID, reportB.RunID)
	}

	approval := approvedInput(t, a, models.IntegrationBudgetRepairRounds, 3)

	requireIntegrationBudgetRefusal(t, b, approval, integrationBudgetApprovalStale)
	if _, err := SetIntegrationBudget(a, approval); err != nil {
		t.Fatalf("the approval must still work on its own run: %v", err)
	}
}

func TestIntegrationBudgetRefusesAnInconsistentHistory(t *testing.T) {
	t.Parallel()
	root, bb := integrationBudgetProject(t, nil)
	mustSetIntegrationBudget(t, root, models.IntegrationBudgetRepairRounds, 3)
	next := approvedInput(t, root, models.IntegrationBudgetRepairRounds, 4)

	// GIVEN a value edited past the last approved one
	setRounds := func(value int) {
		if err := bb.Modify(func(s *models.State) error { s.Config.DeepReview.RepairRoundLimit = value; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	setRounds(9)
	requireIntegrationBudgetRefusal(t, root, next, integrationBudgetLedgerInconsistent)

	// THEN restoring the approved value is the way back
	setRounds(3)
	if _, err := SetIntegrationBudget(root, next); err != nil {
		t.Fatal(err)
	}
}

// Issued work counts before its verdict, so a decrease cannot leave a running
// analysis above its budget.
func TestIntegrationBudgetCannotGoBelowIssuedWork(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		budget  models.IntegrationBudget
		phase   models.IntegrationAnalysisPhase
		recheck bool
	}{
		{models.IntegrationBudgetGlobalGenerations, models.IntegrationAnalysisPhaseGlobal, false},
		{models.IntegrationBudgetIntegrationRechecks, models.IntegrationAnalysisPhaseGlobal, true},
		{models.IntegrationBudgetDeepReviewGenerations, models.IntegrationAnalysisPhaseDeep, false},
	} {
		t.Run(string(tc.budget), func(t *testing.T) {
			t.Parallel()
			root, _ := integrationBudgetProject(t, func(s *models.State) {
				s.Config.SetIntegrationBudget(tc.budget, 5)
				s.Goal.Integration = &models.IntegrationLifecycle{}
				// Two generations have a verdict and the third is only issued.
				for generation := 1; generation <= 3; generation++ {
					key := fmt.Sprintf("%s:%d", tc.phase, generation)
					task := testhelpers.BuildTaskByStatus(integrationAnalysisTaskID(key), models.TaskStatusMerged, time.Now().UTC())
					task.IntegrationAnalysis = &models.IntegrationAnalysisMetadata{Key: key, Phase: tc.phase, Generation: generation, SourceCommit: "source"}
					if tc.recheck {
						task.IntegrationAnalysis.DeepReviewRecheck = 1
					}
					if generation == 3 {
						task.Status = "ANALYZING"
					} else {
						record := models.IntegrationGlobalGeneration{Generation: generation, AnalysisTaskID: task.ID, AnalysisKey: key,
							Verdict: models.IntegrationAnalysisVerdictClean, SourceCommit: "source", ReportCommit: "report"}
						if tc.phase == models.IntegrationAnalysisPhaseDeep {
							s.Goal.Integration.DeepReviews = append(s.Goal.Integration.DeepReviews, record)
						} else {
							s.Goal.Integration.GlobalGenerations = append(s.Goal.Integration.GlobalGenerations, record)
						}
					}
					s.Tasks = append(s.Tasks, task)
				}
			})

			requireIntegrationBudgetRefusal(t, root, SetIntegrationBudgetInput{Budget: tc.budget, Value: 2}, integrationBudgetBelowUsed)
			mustSetIntegrationBudget(t, root, tc.budget, 3)
		})
	}
}

// deepReviewReplay is the PI1a stop (D-74) on a real repository: three accepted
// Deep Review reports with findings, two repair rounds admitted, and a third
// report whose repair and dependent proof wait.
func deepReviewReplay(t *testing.T) *reconcileFixture {
	t.Helper()
	f := newReconcileFixture(t, false)
	reconcile := func() {
		if _, err := ReconcileIntegrationAnalyses(f.projectRoot); err != nil {
			t.Fatal(err)
		}
	}
	reconcile()
	f.installCleanSlice(t)
	reconcile()
	f.mutateState(t, func(s *models.State) {
		s.Sprint.Status = models.SprintStatusInProgress
		s.Config.DeepReview = &models.DeepReviewConfig{Enabled: true}
		lifecycle := s.Goal.Integration
		// The cohort is frozen and its fixture children carry their own ids, so
		// a transition pass must not take the plans for a crashed expansion.
		s.FindTask("plan-single").Output, s.FindTask("plan-multi").Output = nil, nil
		s.FindTask("integration-slice-plan-multi").Status = "SLICE_INTEGRATION_ANALYSIS_CLEAN"
		merged := func(id, rolePair string, metadata models.IntegrationAnalysisMetadata) models.IntegrationGlobalGeneration {
			task := testhelpers.BuildTaskByStatus(id, models.TaskStatusMerged, time.Now().UTC())
			task.Type, task.RolePair, task.IntegrationAnalysis = models.TaskTypeIntegration, rolePair, &metadata
			task.ReviewCommit = testhelpers.StringPtr("report-" + id)
			if i := s.FindTaskIndex(id); i >= 0 {
				s.Tasks[i] = task
			} else {
				s.Tasks = append(s.Tasks, task)
				s.Sprint.Scope.Planned = append(s.Sprint.Scope.Planned, id)
			}
			return models.IntegrationGlobalGeneration{Generation: metadata.Generation, AnalysisTaskID: id, AnalysisKey: metadata.Key,
				Verdict: models.IntegrationAnalysisVerdictClean, SourceCommit: f.head, ReportCommit: "report-" + id}
		}
		for round := 1; round <= 3; round++ {
			key := globalAnalysisKey(round)
			lifecycle.GlobalGenerations = append(lifecycle.GlobalGenerations, merged(integrationAnalysisTaskID(key), globalIntegrationRolePair,
				models.IntegrationAnalysisMetadata{Key: key, Phase: models.IntegrationAnalysisPhaseGlobal, Generation: round, DeepReviewRecheck: round - 1, SourceCommit: f.head}))
			s.FindTask(integrationAnalysisTaskID(key)).Status = "INTEGRATION_ANALYSIS_CLEAN"
			key = deepReviewKey(round)
			report := merged(integrationAnalysisTaskID(key), deepReviewRolePair,
				models.IntegrationAnalysisMetadata{Key: key, Phase: models.IntegrationAnalysisPhaseDeep, Generation: round, SourceCommit: f.head})
			report.Verdict = models.IntegrationAnalysisVerdictFindings
			lifecycle.DeepReviews = append(lifecycle.DeepReviews, report)
			task := s.FindTask(report.AnalysisTaskID)
			task.Output = []models.OutputEntry{
				{Desc: "repair the stale link", DoneWhen: "link repaired", Scope: "a.go", SpecRef: "README.md"},
				{Desc: "prove the repair", DoneWhen: "proof passes", Scope: "b.go", SpecRef: "README.md", DependsOn: []string{"0"}},
			}
			if round < 3 {
				task.TransitionsExecuted = map[string]bool{"deep-review-to-fix": true}
				for output := range task.Output {
					fix := reconcileMergedCoding(time.Now().UTC(), fmt.Sprintf("%s-fix-%d", task.ID, output), task.ID, f.commits["coding-b"], f.head)
					s.Tasks = append(s.Tasks, fix)
					s.Sprint.Scope.Planned = append(s.Sprint.Scope.Planned, fix.ID)
				}
			}
		}
	})
	return f
}

func childrenOf(state *models.State, parent string) []*models.Task {
	var children []*models.Task
	for i := range state.Tasks {
		if slices.Contains(state.Tasks[i].ParentTasks, parent) && state.Tasks[i].IntegrationAnalysis == nil {
			children = append(children, &state.Tasks[i])
		}
	}
	return children
}

func requireRepairRounds(t *testing.T, root string, used int, held ...string) {
	t.Helper()
	budgets, err := IntegrationBudgets(root)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(budgets.Budgets, func(b IntegrationBudgetStatus) bool { return b.Budget == models.IntegrationBudgetRepairRounds })
	if got := budgets.Budgets[i]; got.Used != used || !slices.Equal(got.Held, held) {
		t.Fatalf("repair rounds = %+v, want used %d held %v", got, used, held)
	}
}

// Replan fences an unexpanded report by marking its transitions executed.
func TestRetiredReportSpendsNoRepairRound(t *testing.T) {
	t.Parallel()
	const report = "integration-deep-3"
	f := deepReviewReplay(t)
	requireRepairRounds(t, f.projectRoot, 2, report)

	if _, err := Replan(f.projectRoot, &ReplanInput{TaskID: report, ChangedBy: "human"}); err != nil {
		t.Fatal(err)
	}

	if children := childrenOf(f.readState(t), report); len(children) != 0 {
		t.Fatalf("replan admitted %d repairs", len(children))
	}
	requireRepairRounds(t, f.projectRoot, 2)
	// The two real rounds stay the floor: 3, then back to 2, never 1.
	mustSetIntegrationBudget(t, f.projectRoot, models.IntegrationBudgetRepairRounds, 3)
	mustSetIntegrationBudget(t, f.projectRoot, models.IntegrationBudgetRepairRounds, 2)
	requireIntegrationBudgetRefusal(t, f.projectRoot, SetIntegrationBudgetInput{Budget: models.IntegrationBudgetRepairRounds, Value: 1}, integrationBudgetBelowUsed)
}

func TestApprovedRepairRoundAdmitsTheHeldRepairOnce(t *testing.T) {
	t.Parallel()
	const report = "integration-deep-3"
	f := deepReviewReplay(t)
	root := f.projectRoot
	pass := func() {
		t.Helper()
		if transitions, err := RetryAutoTransitions(root); err != nil || len(transitions.Failures) != 0 {
			t.Fatalf("transition pass = %+v, %v", transitions, err)
		}
	}

	// GIVEN two of two rounds used and a third report held, on every pass
	for range 2 {
		pass()
		result, err := ReconcileIntegrationAnalyses(root)
		if err != nil || len(result.CreatedTaskIDs) != 0 || result.Reason == nil || result.Reason.Code != "deep_review_repairs_held" {
			t.Fatalf("exhausted reconciliation = %+v, %v", result, err)
		}
	}
	if children := childrenOf(f.readState(t), report); len(children) != 0 {
		t.Fatalf("%d repairs admitted beyond the budget", len(children))
	}
	requireRepairRounds(t, root, 2, report)

	// WHEN a person approves one extra round and several passes race for it
	mustSetIntegrationBudget(t, root, models.IntegrationBudgetRepairRounds, 3)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if transitions, err := RetryAutoTransitions(root); err != nil || len(transitions.Failures) != 0 {
				t.Errorf("concurrent pass = %+v, %v", transitions, err)
			}
		}()
	}
	wg.Wait()
	pass()

	// THEN the repair and its dependent proof exist once, in order
	children := childrenOf(f.readState(t), report)
	if len(children) != 2 || !slices.Equal(children[1].DependsOn, []string{children[0].ID}) || children[0].RolePair != codingRolePair {
		t.Fatalf("children = %+v, want one repair and one proof depending on it", children)
	}
	requireRepairRounds(t, root, 3)
	requireIntegrationBudgetRefusal(t, root, SetIntegrationBudgetInput{Budget: models.IntegrationBudgetRepairRounds, Value: 2}, integrationBudgetBelowUsed)

	// AND their merge owes a recheck, then a fourth independent review
	repairID, proofID := children[0].ID, children[1].ID
	writeFixtureFile(t, root, "repair.go", "package fixture\n")
	testhelpers.MustGit(t, root, "add", "repair.go")
	testhelpers.MustGit(t, root, "commit", "-m", "repair the stale link")
	f.head = mustCommit(t, gitpkg.New(root), "HEAD")
	testhelpers.MustGit(t, root, "update-ref", "refs/heads/integration", f.head)
	f.mutateState(t, func(s *models.State) {
		for _, id := range []string{repairID, proofID} {
			s.Tasks[s.FindTaskIndex(id)] = reconcileMergedCoding(time.Now().UTC(), id, report, f.commits["coding-single"], f.head)
		}
	})
	requireOneAnalysis := func(id string) *models.IntegrationAnalysisMetadata {
		t.Helper()
		for range 2 {
			if _, err := ReconcileIntegrationAnalyses(root); err != nil {
				t.Fatal(err)
			}
		}
		state := f.readState(t)
		if countTasks(state, id) != 1 {
			t.Fatalf("%s exists %d times, want once", id, countTasks(state, id))
		}
		return state.FindTask(id).IntegrationAnalysis
	}
	if recheck := requireOneAnalysis("integration-global-4"); recheck.DeepReviewRecheck != 3 || recheck.SourceCommit != f.head {
		t.Fatalf("recheck = %+v, want the third at the repaired HEAD", recheck)
	}
	f.mutateState(t, func(s *models.State) {
		task := s.FindTask("integration-global-4")
		task.Status, task.ReviewCommit = models.TaskStatusMerged, testhelpers.StringPtr("report-global-4")
		s.Goal.Integration.GlobalGenerations = append(s.Goal.Integration.GlobalGenerations, models.IntegrationGlobalGeneration{
			Generation: 4, AnalysisTaskID: task.ID, AnalysisKey: task.IntegrationAnalysis.Key,
			Verdict: models.IntegrationAnalysisVerdictClean, SourceCommit: f.head, ReportCommit: "report-global-4",
		})
		check := dvCommand("test -r repair.go", 60)
		s.Config.DeferredValidation = finalSuiteConfig(check)
		s.Goal.Integration.DeferredValidation = &models.DeferredValidationLedger{Batches: []models.DeferredValidationBatch{{
			ID: 1, Commit: f.head, Status: models.DeferredValidationBatchPassed,
			Results: []models.DeferredValidationResult{{CommandSHA256: check.CommandSHA256, Status: models.DeferredValidationResultPassed}},
		}}}
	})
	if review := requireOneAnalysis("integration-deep-4"); review.SourceCommit != f.head {
		t.Fatalf("fourth review = %+v, want it at the repaired HEAD", review)
	}
	decision, err := EvaluateLiveIntegrationProgress(f.readState(t), root)
	if err != nil || decision.IntegrationComplete || decision.Waiting == nil || decision.Waiting.Code != "deep_review_pending" {
		t.Fatalf("progress = %+v, %v; want the fourth review pending", decision, err)
	}
}

// A ruling retires a report without touching its transition markers.
func TestReportRetiredByRulingIsNeitherUsedNorHeld(t *testing.T) {
	t.Parallel()
	f := deepReviewReplay(t)
	f.mutateState(t, func(s *models.State) {
		s.FindTask("integration-deep-3").PlanCheck = &models.PlanCheck{Verdict: models.PlanCheckRetired, Ruling: "D-1", By: "human", At: time.Now().UTC()}
	})
	requireRepairRounds(t, f.projectRoot, 2)
}

// GH #246: late fixes land after the last global generation.
func TestApprovedGlobalGenerationIsRequestedOnce(t *testing.T) {
	t.Parallel()
	f := deepReviewReplay(t)
	f.mutateState(t, func(s *models.State) {
		// Three ordinary generations at a source HEAD has left, no Deep Review.
		s.Config.DeepReview.Enabled = false
		s.Goal.Integration.DeepReviews = nil
		s.Tasks = slices.DeleteFunc(s.Tasks, func(task models.Task) bool {
			return strings.HasPrefix(task.ID, "integration-deep-")
		})
		s.Sprint.Scope.Planned = taskIDs(s.Tasks)
		for i := range s.Goal.Integration.GlobalGenerations {
			record := &s.Goal.Integration.GlobalGenerations[i]
			record.SourceCommit = f.commits["coding-b"]
			metadata := s.FindTask(record.AnalysisTaskID).IntegrationAnalysis
			metadata.SourceCommit, metadata.DeepReviewRecheck = record.SourceCommit, 0
		}
	})
	for range 2 {
		result, err := ReconcileIntegrationAnalyses(f.projectRoot)
		if err != nil || len(result.CreatedTaskIDs) != 0 || result.Reason == nil || result.Reason.Code != string(integrationProgressBlockedExhausted) {
			t.Fatalf("exhausted reconciliation = %+v, %v", result, err)
		}
	}

	mustSetIntegrationBudget(t, f.projectRoot, models.IntegrationBudgetGlobalGenerations, 4)
	for range 2 {
		if _, err := ReconcileIntegrationAnalyses(f.projectRoot); err != nil {
			t.Fatal(err)
		}
	}

	state := f.readState(t)
	if countTasks(state, "integration-global-4") != 1 || countTasks(state, "integration-global-5") != 0 {
		t.Fatalf("tasks = %v, want exactly one more generation", taskIDs(state.Tasks))
	}
}

// A sprint stopped at a checkpoint when the budget ran out resumes into the
// admitted work, not past it.
func TestRaisedRepairRoundReopensACheckpointedSprint(t *testing.T) {
	t.Parallel()
	f := deepReviewReplay(t)
	f.mutateState(t, func(s *models.State) {
		at := time.Now().UTC()
		s.Sprint.Status, s.Sprint.Timeline.CheckpointAt = models.SprintStatusCheckpoint, &at
	})
	before := f.readState(t)
	if _, err := AutoResume(f.projectRoot, "auto-resume"); err == nil {
		t.Fatal("auto-resume passed a checkpoint whose goal is held by an exhausted budget")
	}
	if after := f.readState(t); after.Sprint.Status != models.SprintStatusCheckpoint || len(after.Tasks) != len(before.Tasks) {
		t.Fatalf("refused auto-resume left sprint %s with %d tasks", after.Sprint.Status, len(after.Tasks))
	}

	mustSetIntegrationBudget(t, f.projectRoot, models.IntegrationBudgetRepairRounds, 3)
	if _, err := AutoResume(f.projectRoot, "auto-resume"); err != nil {
		t.Fatal(err)
	}
	if status := f.readState(t).Sprint.Status; status != models.SprintStatusInProgress {
		t.Fatalf("sprint = %s, want IN_PROGRESS", status)
	}
	if _, err := RetryAutoTransitions(f.projectRoot); err != nil {
		t.Fatal(err)
	}
	if children := childrenOf(f.readState(t), "integration-deep-3"); len(children) != 2 {
		t.Fatalf("%d repairs after the resume, want 2", len(children))
	}
}
