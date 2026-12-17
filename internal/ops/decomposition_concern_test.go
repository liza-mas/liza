package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

func installConcernReporter(t *testing.T, bb *db.Blackboard, work, handoffs []string) (models.AgentAuthority, models.ConcernInput) {
	t.Helper()
	now := time.Now().UTC()
	authority := models.AgentAuthority{ID: "code-planner-1", Generation: testhelpers.TestAgentGeneration}
	parent := handoffPlan("parent", "architecture-pair")
	parent.Type = models.TaskTypeArchitecture
	revision := strings.Repeat("a", 40)
	parent.ReviewCommit = &revision
	origin := testhelpers.BuildTaskByStatus("origin", models.TaskStatusCodePlanning, now)
	origin.RolePair = "code-planning-pair"
	origin.Type = models.TaskTypePlanning
	origin.ParentTask = &parent.ID
	origin.AssignedTo = &authority.ID
	lease := now.Add(time.Hour)
	origin.LeaseExpires = &lease
	agent := testhelpers.RegisteredTestAgent("code-planner")
	agent.CurrentTask = &origin.ID
	agent.Status = models.AgentStatusWorking
	if err := bb.Modify(func(state *models.State) error {
		state.Tasks = append(state.Tasks, parent, origin)
		state.Agents[authority.ID] = agent
		state.Agents["orchestrator-1"] = testhelpers.RegisteredTestAgent("orchestrator")
		for i := range state.Tasks {
			task := &state.Tasks[i]
			for _, id := range append(append([]string{}, work...), handoffs...) {
				if task.ID == id {
					task.ParentTask = &parent.ID
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return authority, models.ConcernInput{
		ID: "concern-1", TaskID: origin.ID, ParentID: parent.ID, Revision: revision, Work: work, Handoffs: handoffs,
		Evidence:    "The inherited contract reads the list before taking the lock.",
		Consequence: "A sibling could discard the final pending item.",
		Ask:         "Can the owner recheck the contract across lock acquisition?",
	}
}

func setupConcernHandoffTest(t *testing.T, tasks ...models.Task) (string, string) {
	t.Helper()
	root, stateFile := setupHandoffExecutorTest(t, tasks...)
	testhelpers.SetupTestGitRepo(t, root)
	return root, stateFile
}

// installConcernHoldForTest isolates admission checks from report submission.
func installConcernHoldForTest(t *testing.T, bb *db.Blackboard, input models.ConcernInput) func() {
	t.Helper()
	input.ID = "test-decomposition-concern"
	set := func(concerns []models.DecompositionConcern) {
		t.Helper()
		if err := bb.Modify(func(state *models.State) error {
			state.Tasks[0].DecompositionConcerns = concerns
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	set([]models.DecompositionConcern{{Reports: []models.ConcernReport{{Input: input}}}})
	return func() { set(nil) }
}

func TestDecompositionConcernReplayHoldWakeAndDismissal(t *testing.T) {
	t.Parallel()
	held := withPlanCheck(handoffPlan("held", "code-planning-pair"), models.PlanCheckHeld, "operator ruling")
	held.Type = models.TaskTypePlanning
	affected := testhelpers.BuildTaskByStatus("affected", models.TaskStatusReady, time.Now().UTC())
	independent := testhelpers.BuildTaskByStatus("independent", models.TaskStatusReady, time.Now().UTC())
	root, stateFile := setupConcernHandoffTest(t, held, affected, independent)
	bb := db.For(stateFile)
	authority, input := installConcernReporter(t, bb, []string{affected.ID}, []string{held.ID})
	report, err := ReportDecompositionConcern(root, authority, input)
	if err != nil {
		t.Fatal(err)
	}
	resolver, _, err := loadResolver(root)
	if err != nil {
		t.Fatal(err)
	}
	state := readStateForTest(t, stateFile)
	if state.FindTask(affected.ID).IsClaimable("coder", state.Tasks, resolver) || !state.FindTask(independent.ID).IsClaimable("coder", state.Tasks, resolver) {
		t.Fatal("concern did not fence exactly the affected claim")
	}
	if next := DecompositionConcernAttention(state, resolver); len(next) != 1 || next[0].ReportID != input.ID {
		t.Fatalf("concern attention after reload = %+v", next)
	}
	if err := bb.Modify(func(state *models.State) error {
		newRevision := strings.Repeat("b", 40)
		state.FindTask(input.ParentID).ReviewCommit = &newRevision
		agent := state.Agents[authority.ID]
		agent.CurrentTask = nil
		state.Agents[authority.ID] = agent
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	replayed, err := ReportDecompositionConcern(root, authority, input)
	if err != nil || !replayed.ReportedAt.Equal(report.ReportedAt) {
		t.Fatalf("replay did not return prior report: %v", err)
	}
	different := input
	different.Ask = "A different question"
	_, err = ReportDecompositionConcern(root, authority, different)
	testhelpers.RequireErrorContains(t, err, "already bound")
	_, err = DecideDecompositionConcern(root, input.ID, authority, models.ConcernDecision{
		Disposition: models.ConcernDismissed, Rationale: "ordinary", Evidence: "example",
	})
	if err == nil {
		t.Fatal("reporter obtained orchestrator decision authority")
	}
	if _, err := DecideDecompositionConcern(root, input.ID, *orchestratorAuthority(), models.ConcernDecision{
		Disposition: models.ConcernDismissed, Rationale: "The vulnerable branch is unreachable.",
		Evidence: "The caller refreshes the list on every lock acquisition.",
	}); err != nil {
		t.Fatal(err)
	}
	state = readStateForTest(t, stateFile)
	if !state.FindTask(affected.ID).IsClaimable("coder", state.Tasks, resolver) ||
		state.FindTask(held.ID).PlanCheckVerdictOf() != models.PlanCheckHeld ||
		len(DecompositionConcernAttention(state, resolver)) != 0 {
		t.Fatal("dismissal failed to release concern or changed an operator hold")
	}
}

func TestDecompositionConcernRewakesForSiblingBoundaryAndLostClarificationOwner(t *testing.T) {
	t.Parallel()
	affected := testhelpers.BuildTaskByStatus("affected", models.TaskStatusImplementing, time.Now().UTC())
	root, stateFile := setupConcernHandoffTest(t, affected)
	bb := db.For(stateFile)
	authority, input := installConcernReporter(t, bb, []string{affected.ID}, nil)
	if _, err := ReportDecompositionConcern(root, authority, input); err != nil {
		t.Fatal(err)
	}
	resolver, _, err := loadResolver(root)
	if err != nil {
		t.Fatal(err)
	}
	attend := func() []ConcernAttention {
		return DecompositionConcernAttention(readStateForTest(t, stateFile), resolver)
	}
	observed := attend()
	if err := ConsumeConcernAttention(root, bb, *orchestratorAuthority(), observed, resolver); err != nil {
		t.Fatal(err)
	}
	if len(attend()) != 0 {
		t.Fatal("unchanged concern repeated its wake")
	}
	if err := bb.Modify(func(state *models.State) error {
		task := state.FindTask(affected.ID)
		task.Status = models.TaskStatusReadyForReview
		task.ReviewCommit = &input.Revision
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if next := attend(); len(next) != 1 || next[0].Signal == observed[0].Signal {
		t.Fatalf("existing owner's submission did not renew the wake: %+v", next)
	}
	if _, err := DecideDecompositionConcern(root, input.ID, *orchestratorAuthority(), models.ConcernDecision{
		Disposition: models.ConcernClarification, Rationale: "Confirm the reader timing.", Evidence: "The report cites two possible callers.",
	}); err != nil {
		t.Fatal(err)
	}
	if len(attend()) != 0 {
		t.Fatal("clarification with live reporter woke the orchestrator")
	}
	if err := bb.Modify(func(state *models.State) error {
		agent := state.Agents[authority.ID]
		agent.CurrentTask = nil
		state.Agents[authority.ID] = agent
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if next := attend(); len(next) != 1 || next[0].Signal != "clarification-without-owner" {
		t.Fatalf("abandoned clarification did not renew attention: %+v", next)
	}
}

func TestDecompositionConcernWinsRaceWithClaimAssignment(t *testing.T) {
	root, _, bb, coder := setupOwnershipLifecycleClaim(t)
	authority, input := installConcernReporter(t, bb, []string{"task-1"}, nil)
	testClaimTaskHooks = &claimTaskTestHooks{beforePhase3Modify: func() {
		if _, err := ReportDecompositionConcern(root, authority, input); err != nil {
			t.Fatal(err)
		}
	}}
	t.Cleanup(func() { testClaimTaskHooks = nil })
	_, err := ClaimTaskWithAuthority(root, "task-1", coder)
	testhelpers.RequireErrorContains(t, err, "held by decomposition concern")
	task, err := bb.GetTask("task-1")
	if err != nil {
		t.Fatal(err)
	}
	if task.Status != models.TaskStatusReady || task.AssignedTo != nil {
		t.Fatalf("racing concern still assigned %s", task.ID)
	}
}

func TestDecompositionConcernWinsRaceWithFreshMergePublication(t *testing.T) {
	const taskID = "merge-task"
	const reviewer = "code-reviewer-1"
	root, stateFile := setupMergeTestRepo(t, taskID, reviewer)
	bb := db.For(stateFile)
	authority, input := installConcernReporter(t, bb, []string{taskID}, nil)
	if err := bb.Modify(func(state *models.State) error {
		state.FindTask(taskID).Approvals = []models.Approval{{
			Agent: reviewer, Provider: "test", Timestamp: time.Now().UTC(),
		}}
		state.Agents[reviewer] = testhelpers.RegisteredTestAgent("code-reviewer")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	before := testhelpers.MustGit(t, root, "rev-parse", "refs/heads/integration")
	mergePreparedTestHook = func(string) {
		if _, err := ReportDecompositionConcern(root, authority, input); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { mergePreparedTestHook = nil })
	_, err := MergeWorktree(root, taskID, reviewer)
	testhelpers.RequireErrorContains(t, err, "held by decomposition concern")
	state := readStateForTest(t, stateFile)
	task := state.FindTask(taskID)
	if task.Status != models.TaskStatusApproved || task.Lifecycle != nil && task.Lifecycle.Preparation != nil {
		t.Fatal("concern converted a held approval into failure or stranded its preparation")
	}
	if head := testhelpers.MustGit(t, root, "rev-parse", "refs/heads/integration"); head != before {
		t.Fatalf("held merge changed integration: %s to %s", before, head)
	}
	resolver, _, err := loadResolver(root)
	if err != nil {
		t.Fatal(err)
	}
	if ApprovedMergeRunnable(state, task, resolver) {
		t.Fatal("intentionally held approval remained scheduled")
	}
	if _, err := DecideDecompositionConcern(root, input.ID, *orchestratorAuthority(), models.ConcernDecision{
		Disposition: models.ConcernDismissed, Rationale: "Exact reviewed range remains valid.", Evidence: "Reviewed contract comparison.",
	}); err != nil {
		t.Fatal(err)
	}
	mergePreparedTestHook = nil
	state = readStateForTest(t, stateFile)
	if OwnedPendingMergeFingerprint(state, reviewer, resolver) == "" {
		t.Fatal("dismissal did not reschedule the approved merge")
	}
	if _, err := MergeWorktree(root, taskID, reviewer); err != nil {
		t.Fatal(err)
	}
}

func TestDecompositionConcernPreservesEarlierAttributableMerge(t *testing.T) {
	const taskID = "merge-task"
	const reviewer = "code-reviewer-1"
	root, stateFile := setupMergeTestRepo(t, taskID, reviewer)
	bb := db.For(stateFile)
	reporter, input := installConcernReporter(t, bb, []string{taskID}, nil)
	merger := mergeTestAuthority(t, stateFile, reviewer, "merge-reviewer-generation")
	approved := interruptMergeAfterReceipt(t, root, stateFile, taskID, merger)
	if _, err := ReportDecompositionConcern(root, reporter, input); err != nil {
		t.Fatal(err)
	}
	result, err := MergeWorktreeWithAuthority(root, taskID, merger)
	if err != nil || result.MergeCommit != approved {
		t.Fatalf("concern stranded an attributable publication: %v", err)
	}
	state := readStateForTest(t, stateFile)
	if state.FindTask(taskID).Status != models.TaskStatusMerged || CountOpenDecompositionConcerns(state) != 1 {
		t.Fatal("late publication did not preserve merge attribution and the open concern")
	}
}

func TestDecompositionConcernRestrictsHandoffAndOverlappingReports(t *testing.T) {
	t.Parallel()
	held := handoffPlan("affected-plan", "code-planning-pair")
	held.Type = models.TaskTypePlanning
	independent := handoffPlan("independent-plan", "code-planning-pair")
	root, stateFile := setupConcernHandoffTest(t, held, independent)
	bb := db.For(stateFile)
	authority, input := installConcernReporter(t, bb, nil, []string{held.ID})
	if _, err := ReportDecompositionConcern(root, authority, input); err != nil {
		t.Fatal(err)
	}
	reviewer := models.AgentAuthority{ID: "code-plan-reviewer-1", Generation: testhelpers.TestAgentGeneration}
	if err := bb.Modify(func(state *models.State) error {
		task := *state.FindTask(input.TaskID)
		task.ID = "other-child"
		task.Status = models.TaskStatusReviewingCodingPlan
		task.ReviewCommit = &input.Revision
		task.ReviewingBy, task.ReviewLeaseExpires = &reviewer.ID, task.LeaseExpires
		agent := testhelpers.RegisteredTestAgent("code-plan-reviewer")
		agent.Status, agent.CurrentTask = models.AgentStatusReviewing, &task.ID
		state.Tasks = append(state.Tasks, task)
		state.Agents[reviewer.ID] = agent
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	second := input
	second.ID, second.TaskID = "concern-2", "other-child"
	if _, err := ReportDecompositionConcern(root, reviewer, second); err != nil {
		t.Fatal(err)
	}
	if _, err := DecideDecompositionConcern(root, input.ID, *orchestratorAuthority(), models.ConcernDecision{
		Disposition: models.ConcernDismissed, Rationale: "First scenario is covered.", Evidence: "The targeted case passes.",
	}); err != nil {
		t.Fatal(err)
	}
	report, err := ExecuteAvailableTransitionsReport(root, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := transitionedSources(t, report); !got[independent.ID] || got[held.ID] {
		t.Fatalf("handoff leaked through remaining concern or held unrelated work: %v", got)
	}
	state := readStateForTest(t, stateFile)
	parent := state.FindTask(input.ParentID)
	if len(parent.DecompositionConcerns) != 1 || len(parent.DecompositionConcerns[0].Reports) != 2 {
		t.Fatal("reports on the same parent review were not grouped")
	}
}

func TestDecompositionConcernRequiresAdoptedCorrectionAndCompleteSiblingEvidence(t *testing.T) {
	t.Parallel()
	boundary := testhelpers.BuildTaskByStatus("affected", models.TaskStatusReadyForReview, time.Now().UTC())
	root, stateFile := setupConcernHandoffTest(t, boundary)
	bb := db.For(stateFile)
	authority, input := installConcernReporter(t, bb, []string{boundary.ID}, nil)
	if _, err := ReportDecompositionConcern(root, authority, input); err != nil {
		t.Fatal(err)
	}
	correction := models.ConcernCorrection{Route: models.ConcernAmendment, TaskID: "parent-amend-1"}
	if err := bb.Modify(func(state *models.State) error {
		parent := state.FindTask(input.ParentID)
		base, review, approvedBy := strings.Repeat("b", 40), strings.Repeat("c", 40), "architecture-reviewer-1"
		parent.PlanAmendment = &models.PlanAmendment{
			OriginalOutput: parent.Output, Pending: correction.TaskID, Corrections: []string{correction.TaskID},
		}
		fix := handoffPlan(correction.TaskID, parent.RolePair)
		fix.Type, fix.Output = parent.Type, parent.Output
		fix.AmendsPlan, fix.AmendmentMode = parent.ID, models.PlanAmendmentContract
		fix.BaseCommit, fix.ReviewCommit, fix.MergeCommit, fix.ApprovedBy = &base, &review, &review, &approvedBy
		fix.Approvals = []models.Approval{{Agent: approvedBy, Provider: "test", Timestamp: time.Now().UTC()}}
		author := "architect-1"
		fix.History = []models.TaskHistoryEntry{
			{Event: models.TaskEventSubmittedForReview, Agent: &author, Commit: &review},
			{Event: models.TaskEventApproved, Agent: &approvedBy, Commit: &review},
			{Event: models.TaskEventMerged, Agent: &approvedBy, Commit: &review},
		}
		fix.PlanningChange = models.NewPlanningChange(models.PlanningChangeCorrection, "concern", parent.ID)
		state.Tasks = append(state.Tasks, fix)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	actor := *orchestratorAuthority()
	if _, err := DecideDecompositionConcern(root, input.ID, actor, models.ConcernDecision{
		Disposition: models.ConcernCorrecting, Rationale: "Correct the contract.", Evidence: "Reviewed contract conflict.",
		Correction: &correction,
	}); err != nil {
		t.Fatal(err)
	}
	decision := models.ConcernDecision{Disposition: models.ConcernReconciled, Rationale: "Reconciled.", Evidence: "Review evidence."}
	_, err := DecideDecompositionConcern(root, input.ID, actor, decision)
	testhelpers.RequireErrorContains(t, err, "effective review")
	if err := bb.Modify(func(state *models.State) error {
		amendment := state.FindTask(input.ParentID).PlanAmendment
		amendment.Pending, amendment.Applied = "", []string{correction.TaskID}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	views, err := ListDecompositionConcerns(root, boundary.ID)
	if err != nil || len(views) != 1 {
		t.Fatalf("inspect current sibling evidence: %v", err)
	}
	_, err = DecideDecompositionConcern(root, input.ID, actor, decision)
	testhelpers.RequireErrorContains(t, err, "every affected task")
	decision.Boundaries = views[0].Boundaries
	_, err = DecideDecompositionConcern(root, input.ID, actor, decision)
	testhelpers.RequireErrorContains(t, err, "record compatibility")
	reviewOnly := decision
	reviewOnly.Disposition, reviewOnly.ReviewTask = models.ConcernReview, boundary.ID
	state := readStateForTest(t, stateFile)
	reviewOnly.ReviewSHA = optionalValue(state.FindTask(boundary.ID).ReviewCommit)
	if _, err := DecideDecompositionConcern(root, input.ID, actor, reviewOnly); err != nil {
		t.Fatal(err)
	}
	state = readStateForTest(t, stateFile)
	resolver, _, err := loadResolver(root)
	if err != nil {
		t.Fatal(err)
	}
	task := state.FindTask(boundary.ID)
	if !task.IsClaimable("code-reviewer", state.Tasks, resolver) || models.ConcernHold(state.Tasks, task, resolver, models.ConcernMerge) != input.ID {
		t.Fatal("review authorization did not admit exactly review")
	}
	if err := bb.Modify(func(state *models.State) error {
		state.FindTask(boundary.ID).Status = models.TaskStatusApproved
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	observed := DecompositionConcernAttention(readStateForTest(t, stateFile), resolver)
	if len(observed) != 1 {
		t.Fatalf("wakes after admitted review completed = %d, want 1", len(observed))
	}
	if err := ConsumeConcernAttention(root, bb, actor, observed, resolver); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(paths.New(root).AlertsLogPath())
	if err != nil || strings.Count(string(data), "Decomposition concern "+input.ID) != 1 {
		t.Fatalf("missing single alert after review: %s (%v)", data, err)
	}
	views, err = ListDecompositionConcerns(root, boundary.ID)
	if err != nil || len(views) != 1 {
		t.Fatalf("inspect completed review boundary: %v", err)
	}
	decision.Boundaries = views[0].Boundaries
	decision.Compatibility = map[string]string{boundary.ID: "The corrected contract leaves the submitted implementation valid."}
	if _, err := DecideDecompositionConcern(root, input.ID, actor, decision); err != nil {
		t.Fatal(err)
	}
}

func TestDecompositionConcernStructuralCorrectionRequiresReplacementAndRetarget(t *testing.T) {
	t.Parallel()
	const originalID, successorID, correctionID = "original", "successor", "corrective-plan"
	base, review := strings.Repeat("a", 40), strings.Repeat("b", 40)
	author, approver := "code-planner-1", "code-plan-reviewer-1"
	correction := models.Task{
		ID: correctionID, Status: models.TaskStatusMerged,
		BaseCommit: &base, ReviewCommit: &review, MergeCommit: &review,
		AssignedTo: &author, ApprovedBy: &approver,
		Output: []models.OutputEntry{{Supersedes: originalID}},
	}
	report := models.ConcernReport{Input: models.ConcernInput{Work: []string{originalID, "sibling"}}}
	link := models.ConcernCorrection{Route: models.ConcernReplacement, TaskID: correctionID}
	state := &models.State{Tasks: []models.Task{
		{ID: originalID, Status: models.TaskStatusApproved},
		{ID: "consumer", Status: models.TaskStatusReady, DependsOn: []string{originalID}},
		{ID: "sibling", Status: models.TaskStatusApproved},
	}}
	err := verifyConcernCorrection(state, report, link, &correction, true)
	testhelpers.RequireErrorContains(t, err, "replacement and dependency changes")

	original := state.FindTask(originalID)
	original.Status, original.SupersededBy = models.TaskStatusSuperseded, []string{successorID}
	state.Tasks = append(state.Tasks, models.Task{ID: successorID, ParentTask: &correction.ID, Supersedes: &original.ID})
	err = verifyConcernCorrection(state, report, link, &correction, true)
	testhelpers.RequireErrorContains(t, err, "replacement and dependency changes")

	state.FindTask("consumer").DependsOn = []string{successorID}
	if err := verifyConcernCorrection(state, report, link, &correction, true); err != nil {
		t.Fatal(err)
	}
}

func TestDecompositionConcernHandoffFollowsReviewedReplan(t *testing.T) {
	t.Parallel()
	held := handoffPlan("affected-plan", "code-planning-pair")
	held.Type = models.TaskTypePlanning
	root, stateFile := setupConcernHandoffTest(t, held)
	bb := db.For(stateFile)
	reporter, input := installConcernReporter(t, bb, nil, []string{held.ID})
	testhelpers.CreateSpecFile(t, root, "vision.md", "# Vision\n")
	wt := ".worktrees/" + input.TaskID
	if err := os.MkdirAll(filepath.Join(root, wt), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := bb.Modify(func(state *models.State) error {
		origin := state.FindTask(input.TaskID)
		origin.Worktree, origin.BaseCommit = &wt, &input.Revision
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ReportDecompositionConcern(root, reporter, input); err != nil {
		t.Fatal(err)
	}
	resolver, _, err := loadResolver(root)
	if err != nil {
		t.Fatal(err)
	}
	author, approver, review := "code-planner-2", "code-plan-reviewer-1", strings.Repeat("b", 40)
	latest := held.ID
	for range 2 {
		replan, err := Replan(root, &ReplanInput{TaskID: latest, ChangedBy: "orchestrator-1", Reason: "Review the affected hand-off again."})
		if err != nil {
			t.Fatal(err)
		}
		latest = replan.NewTaskID
		state := readStateForTest(t, stateFile)
		if !state.FindTask(latest).IsClaimable("code-planner", state.Tasks, resolver) {
			t.Fatal("handoff concern prevented authoring the replan")
		}
		if err := bb.Modify(func(state *models.State) error {
			task := state.FindTask(latest)
			task.Status, task.Output = models.TaskStatusMerged, held.Output
			task.AssignedTo, task.ApprovedBy = &author, &approver
			task.BaseCommit, task.ReviewCommit, task.MergeCommit = &input.Revision, &review, &review
			task.PlanCheck = withPlanCheck(*task, models.PlanCheckPassed, "").PlanCheck
			now := time.Now().UTC()
			task.HandoffEvents = []models.HandoffEvent{
				{Timestamp: now, Agent: author, Trigger: models.HandoffTriggerSubmission},
				{Timestamp: now, Agent: approver, Trigger: models.HandoffTriggerCompletion},
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		report, err := ExecuteTransitionsReportWith(root, "", AdmitReviewed)
		if err != nil || transitionedSources(t, report)[latest] {
			t.Fatalf("replan %s escaped the concern before reconciliation: %v", latest, err)
		}
	}
	decideConcernForTest(t, root, input.ID, models.ConcernDecision{
		Disposition: models.ConcernCorrecting,
		Correction:  &models.ConcernCorrection{Route: models.ConcernReplan, TaskID: latest},
	})
	views, err := ListDecompositionConcerns(root, input.TaskID)
	if err != nil || len(views) != 1 {
		t.Fatalf("inspect concern boundaries: %v", err)
	}
	decideConcernForTest(t, root, input.ID, models.ConcernDecision{
		Disposition: models.ConcernReconciled, Boundaries: views[0].Boundaries,
	})
	report, err := ExecuteTransitionsReportWith(root, "", AdmitReviewed)
	if err != nil || !transitionedSources(t, report)[latest] {
		t.Fatalf("reconciled replan did not hand off: %v; failures=%+v", err, report.Failures)
	}
}

func decideConcernForTest(t *testing.T, root, id string, decision models.ConcernDecision) {
	t.Helper()
	decision.Rationale = "Recorded disposition for the affected scope."
	decision.Evidence = "Exact reviewed correction and sibling scope."
	if _, err := DecideDecompositionConcern(root, id, *orchestratorAuthority(), decision); err != nil {
		t.Fatal(err)
	}
}

func TestDecompositionConcernAcknowledgementAndProgressShareOneAlert(t *testing.T) {
	t.Parallel()
	affected := testhelpers.BuildTaskByStatus("affected", models.TaskStatusReady, time.Now().UTC())
	root, stateFile := setupConcernHandoffTest(t, affected)
	bb := db.For(stateFile)
	reporter, input := installConcernReporter(t, bb, []string{affected.ID}, nil)
	if _, err := ReportDecompositionConcern(root, reporter, input); err != nil {
		t.Fatal(err)
	}
	resolver, _, err := loadResolver(root)
	if err != nil {
		t.Fatal(err)
	}
	decideConcernForTest(t, root, input.ID, models.ConcernDecision{Disposition: models.ConcernAcknowledged})
	for i := 0; i < 2; i++ {
		if err := bb.Modify(func(state *models.State) error {
			state.FindTask(affected.ID).Iteration++
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		observed := DecompositionConcernAttention(readStateForTest(t, stateFile), resolver)
		if err := ConsumeConcernAttention(root, bb, *orchestratorAuthority(), observed, resolver); err != nil {
			t.Fatal(err)
		}
	}
	alerts := func() int {
		data, err := os.ReadFile(paths.New(root).AlertsLogPath())
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(data), "Decomposition concern "+input.ID)
	}
	if got := alerts(); got != 1 {
		t.Fatalf("alerts after acknowledgement and routine progress = %d, want 1", got)
	}
	decideConcernForTest(t, root, input.ID, models.ConcernDecision{Disposition: models.ConcernEscalated})
	if got := alerts(); got != 2 {
		t.Fatalf("alerts after explicit escalation = %d, want 2", got)
	}
}

func TestDecompositionConcernAlertsWhenCorrectionFinishesUnreconciled(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	merged := testhelpers.BuildTaskByStatus("affected", models.TaskStatusMerged, now)
	root, stateFile := setupConcernHandoffTest(t, merged)
	bb := db.For(stateFile)
	reporter, input := installConcernReporter(t, bb, []string{merged.ID}, nil)
	if _, err := ReportDecompositionConcern(root, reporter, input); err != nil {
		t.Fatal(err)
	}
	fix := testhelpers.BuildTaskByStatus("fix", models.TaskStatusReady, now)
	fix.DependsOn = []string{merged.ID}
	if err := bb.Modify(func(state *models.State) error {
		state.Tasks = append(state.Tasks, fix)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	decideConcernForTest(t, root, input.ID, models.ConcernDecision{
		Disposition: models.ConcernCorrecting,
		Correction:  &models.ConcernCorrection{Route: models.ConcernFollowup, TaskID: fix.ID},
	})
	resolver, _, err := loadResolver(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []models.TaskStatus{models.TaskStatusImplementing, models.TaskStatusMerged} {
		if err := bb.Modify(func(state *models.State) error {
			state.FindTask(fix.ID).Status = status
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		observed := DecompositionConcernAttention(readStateForTest(t, stateFile), resolver)
		if len(observed) != 1 {
			t.Fatalf("wakes after %s = %d, want 1", status, len(observed))
		}
		if err := ConsumeConcernAttention(root, bb, *orchestratorAuthority(), observed, resolver); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(paths.New(root).AlertsLogPath())
		if status == models.TaskStatusImplementing && !os.IsNotExist(err) {
			t.Fatalf("live correction alerted: %s (%v)", data, err)
		}
		if status == models.TaskStatusMerged && (err != nil || strings.Count(string(data), "Decomposition concern "+input.ID) != 1) {
			t.Fatalf("missing single alert after correction merged: %s (%v)", data, err)
		}
	}
}

func TestDecompositionConcernLaterReportCanBindItsOwnFollowup(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	first := testhelpers.BuildTaskByStatus("merged-1", models.TaskStatusMerged, now)
	second := testhelpers.BuildTaskByStatus("merged-2", models.TaskStatusMerged, now)
	consumer := testhelpers.BuildTaskByStatus("consumer", models.TaskStatusReady, now)
	consumer.DependsOn = []string{first.ID}
	root, stateFile := setupConcernHandoffTest(t, first, second, consumer)
	bb := db.For(stateFile)
	reporter, input := installConcernReporter(t, bb, []string{first.ID, second.ID}, nil)
	for i, ids := range [][3]string{{input.ID, first.ID, "fix-1"}, {"concern-2", second.ID, "fix-2"}} {
		current := input
		current.ID, current.Work = ids[0], []string{ids[1]}
		if _, err := ReportDecompositionConcern(root, reporter, current); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			_, err := DecideDecompositionConcern(root, current.ID, *orchestratorAuthority(), models.ConcernDecision{
				Disposition: models.ConcernCorrecting, Rationale: "Prepare follow-up.",
				Evidence:   "The merged producer needs independent repair.",
				Correction: &models.ConcernCorrection{Route: models.ConcernFollowup, TaskID: consumer.ID},
			})
			testhelpers.RequireErrorContains(t, err, "cannot be its own follow-up")
		}
		fix := testhelpers.BuildTaskByStatus(ids[2], models.TaskStatusMerged, now)
		author, approver, review := "coder-1", "code-reviewer-1", strings.Repeat("b", 40)
		fix.AssignedTo, fix.ApprovedBy = &author, &approver
		fix.BaseCommit, fix.ReviewCommit, fix.MergeCommit = &input.Revision, &review, &review
		fix.DependsOn = []string{ids[1]}
		if err := bb.Modify(func(state *models.State) error {
			state.Tasks = append(state.Tasks, fix)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		decideConcernForTest(t, root, current.ID, models.ConcernDecision{
			Disposition: models.ConcernCorrecting,
			Correction:  &models.ConcernCorrection{Route: models.ConcernFollowup, TaskID: fix.ID},
		})
		views, err := ListDecompositionConcerns(root, ids[1])
		if err != nil || len(views) != 1 {
			t.Fatalf("inspect concern for %s: %v", ids[1], err)
		}
		compatibility := map[string]string{}
		if i == 0 {
			compatibility[consumer.ID] = "Unstarted consumer relies on the repaired producer contract."
		}
		decideConcernForTest(t, root, current.ID, models.ConcernDecision{
			Disposition: models.ConcernReconciled, Boundaries: views[0].Boundaries, Compatibility: compatibility,
		})
	}
	views, err := ListDecompositionConcerns(root, input.ParentID)
	if err != nil || len(views) != 2 {
		t.Fatalf("inspect closed reports: %v", err)
	}
	if views[0].Correction.TaskID != "fix-1" || views[1].Correction.TaskID != "fix-2" ||
		views[0].ReplacementPlanID == views[1].ReplacementPlanID {
		t.Fatal("later repair overwrote the first correction or reused its replacement ID")
	}
}

func TestDecompositionConcernReplacementCanBeSharedAndReused(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	first := testhelpers.BuildTaskByStatus("original-1", models.TaskStatusReady, now)
	second := testhelpers.BuildTaskByStatus("original-2", models.TaskStatusReady, now)
	root, stateFile := setupConcernHandoffTest(t, first, second)
	bb := db.For(stateFile)
	reporter, input := installConcernReporter(t, bb, []string{first.ID, second.ID}, nil)
	author, approver, review := "architect-1", "architecture-reviewer-1", strings.Repeat("b", 40)
	for _, episode := range []struct {
		original string
		reports  []string
	}{
		{first.ID, []string{input.ID, "related"}},
		{second.ID, []string{"later"}},
	} {
		current := input
		current.Work = []string{episode.original}
		for _, id := range episode.reports {
			current.ID = id
			if _, err := ReportDecompositionConcern(root, reporter, current); err != nil {
				t.Fatal(err)
			}
		}
		current.ID = episode.reports[0]
		plan := handoffPlan(concernReplacementPlanID(current), "architecture-pair")
		plan.Type = models.TaskTypeArchitecture
		plan.PlanningChange = models.NewPlanningChange(models.PlanningChangeCorrection, "concern", input.ParentID)
		plan.AssignedTo, plan.ApprovedBy = &author, &approver
		plan.BaseCommit, plan.ReviewCommit, plan.MergeCommit = &input.Revision, &review, &review
		plan.Output[0].Supersedes = episode.original
		successor := testhelpers.BuildTaskByStatus(episode.original+"-replacement", models.TaskStatusReady, now)
		successor.ParentTask, successor.Supersedes = &plan.ID, &episode.original
		if err := bb.Modify(func(state *models.State) error {
			original := state.FindTask(episode.original)
			original.Status, original.SupersededBy = models.TaskStatusSuperseded, []string{successor.ID}
			state.Tasks = append(state.Tasks, plan, successor)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		for _, id := range episode.reports {
			decideConcernForTest(t, root, id, models.ConcernDecision{
				Disposition: models.ConcernCorrecting,
				Correction:  &models.ConcernCorrection{Route: models.ConcernReplacement, TaskID: plan.ID},
			})
		}
		views, err := ListDecompositionConcerns(root, episode.original)
		if err != nil || len(views) != len(episode.reports) {
			t.Fatalf("inspect structural correction: views=%v, err=%v", views, err)
		}
		for _, view := range views {
			decideConcernForTest(t, root, view.Report.Input.ID, models.ConcernDecision{
				Disposition: models.ConcernReconciled, Boundaries: view.Boundaries,
			})
		}
	}
}

func TestDecompositionConcernHoldsSelectedProviderConsumerOnly(t *testing.T) {
	t.Parallel()
	root, _ := setupConcernHandoffTest(t)
	resolver, _, err := loadResolver(root)
	if err != nil {
		t.Fatal(err)
	}
	const provider, transition = "provider", "code-plan-to-coding"
	sel := models.ProviderDependency{ProviderTask: provider, Transition: transition, Outputs: []int{0, 1}}
	_, children, err := models.ProviderDependencyChildren(sel, resolver)
	if err != nil {
		t.Fatal(err)
	}
	tasks := []models.Task{
		{ID: provider, DecompositionConcerns: []models.DecompositionConcern{{Reports: []models.ConcernReport{{
			Input: models.ConcernInput{ID: "concern", Work: []string{children[0]}},
		}}}}},
		{ID: children[0]},
		{ID: children[1]},
		{ID: "affected", ProviderDependencies: []models.ProviderDependency{{ProviderTask: provider, Transition: transition, Outputs: []int{0}}}},
		{ID: "independent", ProviderDependencies: []models.ProviderDependency{{ProviderTask: provider, Transition: transition, Outputs: []int{1}}}},
	}
	if models.ConcernHold(tasks, &tasks[3], resolver, models.ConcernDoerClaim) != "concern" ||
		models.ConcernHold(tasks, &tasks[4], resolver, models.ConcernDoerClaim) != "" {
		t.Fatal("concern skipped the selected consumer or extended to an unselected output")
	}
}
