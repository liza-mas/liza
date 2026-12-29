package ops

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/pipeline"
	"github.com/liza-mas/liza/internal/testhelpers"
	"github.com/liza-mas/liza/internal/usage"
)

func TestDeepReviewClaimsSharePinnedWorktreeAndPreserveEvidence(t *testing.T) {
	t.Parallel()
	fixture, analyst, reviewer := newDeepReviewFixture(t)
	const taskID = "integration-deep-1"
	moved := integrationSkipCommit(t, fixture, "intervening.go", "package fixture\n")
	testhelpers.MustGit(t, fixture.projectRoot, "update-ref", "refs/heads/integration", moved)
	claim, err := ClaimTaskWithAuthority(fixture.projectRoot, taskID, analyst)
	if err != nil {
		t.Fatal(err)
	}
	if claim.BaseCommit != fixture.head {
		t.Fatalf("claim base = %s, want pinned source %s", claim.BaseCommit, fixture.head)
	}
	recreated, err := CreateWorktree(fixture.projectRoot, taskID, true)
	if err != nil {
		t.Fatal(err)
	}
	if recreated.BaseCommit != fixture.head {
		t.Fatalf("wt-create --fresh base = %s, want pinned source %s", recreated.BaseCommit, fixture.head)
	}
	recovered, err := RecoverTaskWithOptions(fixture.projectRoot, taskID, "exercise restart", RecoverTaskOptions{Force: true, Fresh: true})
	if err != nil || !recovered.FreshReset {
		t.Fatalf("fresh recovery = %+v, %v", recovered, err)
	}
	analyst.Generation = "recovered-analyst"
	fixture.mutateState(t, func(state *models.State) {
		now := time.Now().UTC()
		lease := now.Add(time.Hour)
		state.Agents[analyst.ID] = models.Agent{
			Role: "deep-review-analyst", Status: models.AgentStatusIdle, Generation: analyst.Generation, Provider: "claude",
			PID: os.Getpid(), Heartbeat: now, RegisteredAt: now, LeaseExpires: &lease,
		}
	})
	claim, err = ClaimTaskWithAuthority(fixture.projectRoot, taskID, analyst)
	if err != nil || claim.BaseCommit != fixture.head {
		t.Fatalf("claim after --fresh = %+v, %v, want pinned source %s", claim, err, fixture.head)
	}
	worktree := filepath.Join(fixture.projectRoot, ".worktrees", taskID)
	reportPath := "specs/deep-review/" + taskID + ".md"
	checkpoint := &WriteCheckpointInput{
		TaskID: taskID, AgentID: analyst.ID, Intent: "Review the pinned assembled candidate",
		ValidationPlan: "Read the goal and trace the changed behavior and its consumers",
		FilesToModify:  []string{reportPath},
	}
	if err := WriteCheckpointWithAuthority(fixture.projectRoot, checkpoint, analyst); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(filepath.Join(worktree, reportPath)), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFixtureFile(t, worktree, reportPath, "# Deep Review\n\nNo blockers after checking the goal and its reviewed consumers.\n")
	testhelpers.MustGit(t, worktree, "add", reportPath)
	testhelpers.MustGit(t, worktree, "commit", "-m", "docs: record deep review")
	report := strings.TrimSpace(testhelpers.MustGit(t, worktree, "rev-parse", "HEAD"))
	if _, err := SubmitForReviewWithAuthority(fixture.projectRoot, taskID, report, analyst); err != nil {
		t.Fatal(err)
	}
	review, err := ClaimReviewerTask(ClaimReviewerTaskInput{
		ProjectRoot: fixture.projectRoot, AgentID: reviewer.ID, Role: "deep-review-reviewer", TaskID: taskID, Authority: &reviewer,
	})
	if err != nil {
		t.Fatal(err)
	}
	if review.ReviewCommit != report || filepath.Join(fixture.projectRoot, review.Worktree) != worktree {
		t.Fatalf("review claim did not keep the analyst's submitted worktree and commit: %+v", review)
	}
	if err := RecordDeepReviewEvidence(fixture.projectRoot, taskID, fixture.head, "", "checked assembled behavior", nil, nil, reviewer); err != nil {
		t.Fatal(err)
	}
	persisted, err := db.For(fixture.statePath).Read()
	if err != nil {
		t.Fatal(err)
	}
	if independentDeepAssessment(persisted.Goal.Integration, taskID, fixture.head, reviewer.ID) == nil {
		t.Fatal("reviewer assessment did not survive reloading state")
	}
	if err := RecordDeepReviewEvidence(fixture.projectRoot, taskID, fixture.head, report, "report accounts for both assessments", nil, nil, reviewer); err != nil {
		t.Fatal(err)
	}
	if _, err := SubmitVerdictWithAuthority(fixture.projectRoot, taskID, "APPROVED", "assessed the pinned source", reviewer, "", report); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(testhelpers.MustGit(t, worktree, "rev-parse", "HEAD")); got != report {
		t.Fatalf("the reviewer changed the submitted HEAD: %s", got)
	}
	current := fixture.readState(t)
	if latestDeepReview(current.Goal.Integration).SourceCommit != fixture.head {
		t.Fatal("accepted review lost the original candidate")
	}
	progress, err := EvaluateLiveIntegrationProgress(current, fixture.projectRoot)
	if err != nil || progress.IntegrationComplete {
		t.Fatalf("stale reviewed source authorized completion: %+v, %v", progress, err)
	}
}

func TestDeepReviewRequiresCurrentIntegrationAndIndependentVerdict(t *testing.T) {
	const head = "head-1"
	capability := pipeline.SlicedIntegrationCapability{Available: true, DeepReviewAvailable: true}
	state := integrationProgressState(
		progressPlan("plan", models.TaskStatusMerged, true),
		progressCoding("implementation", "plan"),
		progressAnalysis("global", "global:1", models.IntegrationAnalysisPhaseGlobal, 1, head),
	)
	lifecycle := state.Goal.Integration
	lifecycle.GlobalGenerations = []models.IntegrationGlobalGeneration{
		{Generation: 1, AnalysisTaskID: "global", AnalysisKey: "global:1", SourceCommit: head, ReportCommit: "global-report", Verdict: models.IntegrationAnalysisVerdictClean},
	}
	policy := &models.DeepReviewConfig{Enabled: true}
	state.Config.DeepReview = policy

	progress := evaluateProgress(t, state, capability, head)
	if progress.DeepReviewRequest != nil || progress.IntegrationComplete || progress.CleanClosure == nil {
		t.Fatalf("Deep Review began before integration closure: %+v", progress)
	}
	lifecycle.Closure = progress.CleanClosure
	policy.Enabled = false
	progress = evaluateProgress(t, state, capability, head)
	if !progress.IntegrationComplete || progress.DeepReviewRequest != nil {
		t.Fatalf("explicit opt-out changed integration completion: %+v", progress)
	}
	policy.Enabled = true
	progress = evaluateProgress(t, state, capability, head)
	if progress.IntegrationComplete || progress.DeepReviewRequest == nil || progress.DeepReviewRequest.SourceCommit != head {
		t.Fatalf("wanted a Deep Review request on the integrated commit: %+v", progress)
	}

	report := progressAnalysis("deep-1", "deep:1", models.IntegrationAnalysisPhaseDeep, 1, head)
	report.BaseCommit = progressString(head)
	report.ReviewCommit = progressString("deep-report")
	report.ApprovedBy = progressString("reviewer-b")
	state.Tasks = append(state.Tasks, report)
	lifecycle.DeepReviews = []models.IntegrationGlobalGeneration{
		{Generation: 1, AnalysisTaskID: report.ID, AnalysisKey: "deep:1", SourceCommit: head, ReportCommit: "deep-report", Verdict: models.IntegrationAnalysisVerdictClean},
	}
	progress = evaluateProgress(t, state, capability, head)
	if progress.IntegrationComplete || progress.Blocked == nil {
		t.Fatalf("incomplete independent evidence authorized completion: %+v", progress)
	}
	lifecycle.DeepAssessments = []models.DeepReviewAssessment{
		{TaskID: report.ID, SourceCommit: head, Reviewer: "reviewer-b", Evidence: "traced the changed behavior and its consumer"},
	}
	lifecycle.DeepReconciliations = []models.DeepReviewReconciliation{
		{TaskID: report.ID, Reviewer: "reviewer-b", ReportCommit: "deep-report", Evidence: "reconciled both clean assessments"},
	}
	if progress = evaluateProgress(t, state, capability, head); !progress.IntegrationComplete {
		t.Fatalf("clean current evidence did not authorize completion: %+v", progress)
	}
	if progress = evaluateProgress(t, state, capability, "head-2"); progress.IntegrationComplete || progress.GlobalRequest == nil {
		t.Fatalf("moved integration HEAD reused old approval: %+v", progress)
	}
	policy.GenerationLimit = 1
	addGlobalClean(state, 2, "head-2")
	lifecycle.Closure = &models.IntegrationClosure{
		Status: models.IntegrationClosureStatusClean, Generation: 2, AnalysisKey: "global:2", SourceCommit: "head-2",
	}
	progress = evaluateProgress(t, state, capability, "head-2")
	if !progress.Exhausted || progress.Blocked == nil || progress.Blocked.Code != "deep_review_generations_exhausted" {
		t.Fatalf("expected the generation limit to hold the new source: %+v", progress)
	}
}

func TestDeepReviewAcceptedRepairsRemainSubjectToLimitAfterOptOut(t *testing.T) {
	first := progressAnalysis("deep-1", "deep:1", models.IntegrationAnalysisPhaseDeep, 1, "source-1")
	second := progressAnalysis("deep-2", "deep:2", models.IntegrationAnalysisPhaseDeep, 2, "source-2")
	state := integrationProgressState(first, second)
	policy := &models.DeepReviewConfig{Enabled: false, RepairRoundLimit: 1}
	state.Config.DeepReview = policy
	state.Goal.Integration.DeepReviews = []models.IntegrationGlobalGeneration{
		{AnalysisTaskID: first.ID, Verdict: models.IntegrationAnalysisVerdictFindings},
		{AnalysisTaskID: second.ID, Verdict: models.IntegrationAnalysisVerdictFindings},
	}
	if err := deepRepairAdmission(state, &first); err != nil {
		t.Fatal(err)
	}
	if err := deepRepairAdmission(state, &second); err == nil {
		t.Fatal("opt-out bypassed the admission limit for an accepted review's repairs")
	}
	policy.RepairRoundLimit = 2
	if err := deepRepairAdmission(state, &second); err != nil {
		t.Fatalf("raising the repair limit did not release an accepted review's repairs: %v", err)
	}
}

func TestDeepReviewReplacementCannotDropEarlierBlocker(t *testing.T) {
	task := progressAnalysis("deep-1", "deep:1", models.IntegrationAnalysisPhaseDeep, 1, "source")
	task.BaseCommit, task.ReviewCommit = progressString("source"), progressString("report")
	state := integrationProgressState(task)
	lifecycle := state.Goal.Integration
	lifecycle.DeepAssessments = []models.DeepReviewAssessment{
		{TaskID: task.ID, SourceCommit: "source", Reviewer: "reviewer-a", Evidence: "read the unchanged consumer",
			Findings: []models.DeepReviewFinding{{ID: "consumer-drops-result", Priority: "P1", Evidence: "the old consumer drops the new result status"}}},
	}
	if err := validateDeepReviewVerdict(state, &task, "reviewer-b", false); err == nil {
		t.Fatal("replacement rejected after reconciliation without an independent assessment")
	}
	lifecycle.DeepAssessments = append(lifecycle.DeepAssessments, models.DeepReviewAssessment{
		TaskID: task.ID, SourceCommit: "source", Reviewer: "reviewer-b", Evidence: "my independent assessment was clean",
	})
	lifecycle.DeepReconciliations = []models.DeepReviewReconciliation{
		{TaskID: task.ID, Reviewer: "reviewer-b", ReportCommit: "report", Evidence: "compared the reports"},
	}
	if err := validateDeepReviewVerdict(state, &task, "reviewer-b", true); err == nil || !strings.Contains(err.Error(), "consumer-drops-result") {
		t.Fatalf("approval with an earlier open P1 returned %v", err)
	}
	task.Output = []models.OutputEntry{{SpecRef: "specs/deep-review/deep-1.md#consumer-drops-result"}}
	if err := validateDeepReviewVerdict(state, &task, "reviewer-b", true); err != nil {
		t.Fatalf("approval with an attributed repair returned %v", err)
	}
}

func TestDeepReviewRepairsUseSeparateIntegrationRechecks(t *testing.T) {
	const integrated = "initial-integration-clean"
	state := readyGlobalProgressState(integrated)
	state.Config.MaxGlobalIntegrationGenerations = 2
	state.Config.DeepReview = &models.DeepReviewConfig{Enabled: true, IntegrationRecheckLimit: 2}
	addGlobalClean(state, 1, "original")
	state.Goal.Integration.GlobalGenerations[0].Verdict = models.IntegrationAnalysisVerdictFindings
	state.Tasks = append(state.Tasks, progressCoding("initial-repair", "global-1"))
	addGlobalClean(state, 2, integrated)
	lifecycle := state.Goal.Integration
	capability := pipeline.SlicedIntegrationCapability{Available: true, DeepReviewAvailable: true}

	source := integrated
	for generation := 1; generation <= 2; generation++ {
		id := fmt.Sprintf("deep-%d", generation)
		candidate := fmt.Sprintf("deep-repair-head-%d", generation)
		report := progressAnalysis(id, deepReviewKey(generation), models.IntegrationAnalysisPhaseDeep, generation, source)
		state.Tasks = append(state.Tasks, report, progressCoding("repair-"+id, id))
		lifecycle.DeepReviews = append(lifecycle.DeepReviews, models.IntegrationGlobalGeneration{
			Generation: generation, AnalysisTaskID: id, AnalysisKey: deepReviewKey(generation),
			SourceCommit: source, ReportCommit: "report-" + id, Verdict: models.IntegrationAnalysisVerdictFindings,
		})
		progress := evaluateProgress(t, state, capability, candidate)
		if progress.IntegrationComplete || progress.DeepReviewRequest != nil || progress.GlobalRequest == nil ||
			progress.GlobalRequest.Generation != generation+2 || progress.GlobalRequest.DeepReviewRecheck != generation {
			t.Fatalf("recheck %d did not use its separate allowance: %+v", generation, progress)
		}
		addGlobalClean(state, generation+2, candidate)
		latest := lifecycle.GlobalGenerations[len(lifecycle.GlobalGenerations)-1]
		state.FindTask(latest.AnalysisTaskID).IntegrationAnalysis.DeepReviewRecheck = generation
		lifecycle.Closure = &models.IntegrationClosure{
			Status: models.IntegrationClosureStatusClean, Generation: latest.Generation, AnalysisKey: latest.AnalysisKey, SourceCommit: candidate,
		}
		progress = evaluateProgress(t, state, capability, candidate)
		if progress.IntegrationComplete || progress.DeepReviewRequest != nil || progress.Blocked == nil ||
			progress.Blocked.Code != string(integrationProgressBlockedFinalSuiteConfig) {
			t.Fatalf("recheck %d skipped required final suite configuration: %+v", generation, progress)
		}
		check := dvCommand("test -r source.go", 60)
		state.Config.DeferredValidation = finalSuiteConfig(check)
		lifecycle.DeferredValidation = &models.DeferredValidationLedger{Batches: []models.DeferredValidationBatch{{
			ID: generation, Commit: source, Status: models.DeferredValidationBatchPassed,
			Results: []models.DeferredValidationResult{{CommandSHA256: check.CommandSHA256, Status: models.DeferredValidationResultPassed}},
		}}}
		progress = evaluateProgress(t, state, capability, candidate)
		if progress.IntegrationComplete || progress.DeepReviewRequest != nil {
			t.Fatalf("stale suites authorized Deep Review after recheck %d: %+v", generation, progress)
		}
		lifecycle.DeferredValidation.Batches[0].Commit = candidate
		progress = evaluateProgress(t, state, capability, candidate)
		if progress.IntegrationComplete || progress.DeepReviewRequest == nil || progress.DeepReviewRequest.Generation != generation+1 {
			t.Fatalf("recheck %d did not resume Deep Review: %+v", generation, progress)
		}
		source = candidate
		state.Config.DeferredValidation = nil
	}
	progress := evaluateProgress(t, state, capability, "head-after-rechecks")
	if !progress.Exhausted || progress.Blocked == nil || progress.Blocked.Code != "deep_review_rechecks_exhausted" ||
		len(lifecycle.GlobalGenerations) != 4 || len(lifecycle.DeepReviews) != 2 {
		t.Fatalf("exhausted rechecks did not preserve the accepted evidence: %+v", progress)
	}
}

func TestDeepReviewBudgetSurvivesInterruptedTurn(t *testing.T) {
	path := t.TempDir() + "/state.yaml"
	bb := db.For(path)
	task := progressAnalysis("deep-1", "deep:1", models.IntegrationAnalysisPhaseDeep, 1, "source")
	state := integrationProgressState(task)
	state.Config.DeepReview = &models.DeepReviewConfig{Enabled: true, TokenLimit: 100}
	authority := models.AgentAuthority{ID: "deep-review-analyst-1", Generation: "run-1"}
	state.Agents = map[string]models.Agent{
		authority.ID: {Generation: authority.Generation, CurrentTask: &task.ID},
	}
	if err := bb.Write(state); err != nil {
		t.Fatal(err)
	}
	if err := BeginDeepReviewTurn(bb, authority, task.ID, "turn-1", time.Hour); err != nil {
		t.Fatal(err)
	}
	bb = db.For(path)
	if err := BeginDeepReviewTurn(bb, authority, task.ID, "turn-2", time.Hour); !errors.Is(err, ErrDeepReviewTurnPending) {
		t.Fatalf("launch during unsettled usage returned %v", err)
	}
	if err := SettleDeepReviewTurn(bb, "turn-1", usage.Record{}); err != nil {
		t.Fatal(err)
	}
	if err := BeginDeepReviewTurn(bb, authority, task.ID, "turn-2", time.Hour); !errors.Is(err, ErrDeepReviewBudget) {
		t.Fatalf("unknown usage after restart returned %v", err)
	}
}

func TestDeepReviewBudgetChargesTerminalOverrunWithoutPricing(t *testing.T) {
	bb := db.For(t.TempDir() + "/state.yaml")
	task := progressAnalysis("deep-2", "deep:2", models.IntegrationAnalysisPhaseDeep, 2, "source")
	state := integrationProgressState(task)
	state.Config.DeepReview = &models.DeepReviewConfig{Enabled: true, TokenLimit: 100}
	authority := models.AgentAuthority{ID: "deep-review-reviewer-1", Generation: "run-2"}
	state.Agents = map[string]models.Agent{
		authority.ID: {Generation: authority.Generation, CurrentTask: &task.ID},
	}
	if err := bb.Write(state); err != nil {
		t.Fatal(err)
	}
	if err := BeginDeepReviewTurn(bb, authority, task.ID, "turn-1", time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := SettleDeepReviewTurn(bb, "turn-1", usage.Record{
		TaskID: task.ID, AgentID: authority.ID, Provenance: usage.ProvenanceTerminalAuthoritative,
		FreshInputTokens: 48, CacheReadTokens: 45, OutputTokens: 12, ReasoningTokens: 10,
	}); err != nil {
		t.Fatal(err)
	}
	got, err := bb.Read()
	if err != nil {
		t.Fatal(err)
	}
	budget := got.Goal.Integration.DeepUsage
	if budget.KnownTokens != 105 || budget.UnknownTurns != 0 || budget.UnpricedTurns != 1 {
		t.Fatalf("settled budget = %+v, want 105 tokens and unknown price", budget)
	}
	if err := BeginDeepReviewTurn(bb, authority, task.ID, "turn-2", time.Hour); !errors.Is(err, ErrDeepReviewBudget) {
		t.Fatalf("launch after terminal token overrun returned %v", err)
	}
}

// submitClaimedDeepReviewReport has the analyst holding the Deep Review task
// submit its report, and returns the report commit.
func submitClaimedDeepReviewReport(t *testing.T, fixture *reconcileFixture, taskID string, analyst models.AgentAuthority) string {
	t.Helper()
	worktree := filepath.Join(fixture.projectRoot, ".worktrees", taskID)
	reportPath := "specs/deep-review/" + taskID + ".md"
	checkpoint := &WriteCheckpointInput{
		TaskID: taskID, AgentID: analyst.ID, Intent: "Review the pinned assembled candidate",
		ValidationPlan: "Read the goal and trace the changed behavior and its consumers",
		FilesToModify:  []string{reportPath},
	}
	if err := WriteCheckpointWithAuthority(fixture.projectRoot, checkpoint, analyst); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(filepath.Join(worktree, reportPath)), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFixtureFile(t, worktree, reportPath, "# Deep Review\n\nNo blockers after checking the goal and its reviewed consumers.\n")
	testhelpers.MustGit(t, worktree, "add", reportPath)
	testhelpers.MustGit(t, worktree, "commit", "-m", "docs: record deep review")
	report := strings.TrimSpace(testhelpers.MustGit(t, worktree, "rev-parse", "HEAD"))
	if _, err := SubmitForReviewWithAuthority(fixture.projectRoot, taskID, report, analyst); err != nil {
		t.Fatal(err)
	}
	return report
}

// newDeepReviewFixture registers a Deep Review analyst and reviewer on a clean
// integration closure, so the Deep Review task integration-deep-1 is claimable.
func newDeepReviewFixture(t *testing.T) (*reconcileFixture, models.AgentAuthority, models.AgentAuthority) {
	t.Helper()
	fixture := newReconcileFixture(t, false)
	if _, err := reconcileIntegrationAnalyses(fixture.projectRoot, false); err != nil {
		t.Fatal(err)
	}
	fixture.installCleanSlice(t)
	if _, err := reconcileIntegrationAnalyses(fixture.projectRoot, false); err != nil {
		t.Fatal(err)
	}
	analyst := models.AgentAuthority{ID: "deep-review-analyst-1", Generation: "analyst-generation"}
	reviewer := models.AgentAuthority{ID: "deep-review-reviewer-1", Generation: "reviewer-generation"}
	fixture.mutateState(t, func(state *models.State) {
		state.Config.DeepReview = &models.DeepReviewConfig{Enabled: true}
		now := time.Now().UTC()
		lease := now.Add(time.Hour)
		state.Agents[analyst.ID] = models.Agent{
			Role: "deep-review-analyst", Status: models.AgentStatusIdle, Generation: analyst.Generation, Provider: "claude",
			PID: os.Getpid(), Heartbeat: now, RegisteredAt: now, LeaseExpires: &lease,
		}
		state.Agents[reviewer.ID] = models.Agent{
			Role: "deep-review-reviewer", Status: models.AgentStatusIdle, Generation: reviewer.Generation, Provider: "codex",
			PID: os.Getpid(), Heartbeat: now, RegisteredAt: now, LeaseExpires: &lease,
		}
		global := state.FindTask("integration-global-1")
		global.ReviewCommit = &fixture.head
		global.Status = "INTEGRATION_ANALYSIS_CLEAN"
		state.Goal.Integration.GlobalGenerations = []models.IntegrationGlobalGeneration{{
			Generation: 1, AnalysisTaskID: global.ID, AnalysisKey: "global:1", Verdict: models.IntegrationAnalysisVerdictClean,
			SourceCommit: fixture.head, ReportCommit: fixture.head,
		}}
		state.Goal.Integration.Closure = &models.IntegrationClosure{
			Status: models.IntegrationClosureStatusClean, Generation: 1, AnalysisKey: "global:1", SourceCommit: fixture.head,
		}
	})
	if _, err := reconcileIntegrationAnalyses(fixture.projectRoot, false); err != nil {
		t.Fatal(err)
	}
	return fixture, analyst, reviewer
}

func TestPreserveDeepReviewReportRefusesAFileMovedOntoTheReport(t *testing.T) {
	t.Parallel()
	const reportPath = "specs/deep-review/integration-deep-1.md"
	for _, tc := range []struct {
		name    string
		moved   bool
		wantErr string
	}{
		{name: "report added"},
		{name: "repository file moved onto the report", moved: true, wantErr: "must change only its report"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			testhelpers.SetupTestGitRepo(t, root)
			testhelpers.MustGit(t, root, "config", "diff.renames", "true")
			content := strings.Repeat("A line of the existing document.\n", 30)
			writeFixtureFile(t, root, "guide.md", content)
			testhelpers.MustGit(t, root, "add", "guide.md")
			testhelpers.MustGit(t, root, "commit", "-m", "docs: add the guide")
			source := testhelpers.MustGit(t, root, "rev-parse", "HEAD")
			if err := os.MkdirAll(filepath.Dir(filepath.Join(root, reportPath)), 0o700); err != nil {
				t.Fatal(err)
			}
			writeFixtureFile(t, root, reportPath, content+"\nNo blockers.\n")
			testhelpers.MustGit(t, root, "add", reportPath)
			if tc.moved {
				testhelpers.MustGit(t, root, "rm", "guide.md")
			}
			testhelpers.MustGit(t, root, "commit", "-m", "docs: record deep review")
			report := testhelpers.MustGit(t, root, "rev-parse", "HEAD")

			err := preserveDeepReviewReport(root, &models.Task{
				ID: "integration-deep-1", BaseCommit: &source, ReviewCommit: &report,
				IntegrationAnalysis: &models.IntegrationAnalysisMetadata{Phase: models.IntegrationAnalysisPhaseDeep, SourceCommit: source},
			})
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("a submission of the report alone was refused: %v", err)
				}
				return
			}
			testhelpers.RequireErrorContains(t, err, tc.wantErr)
		})
	}
}

// Observation IDs name one discovery per Deep Review task: an exact replay is
// idempotent, but a different record under a taken ID is refused rather than
// dropped, so a critical observation never vanishes behind a low one.
func TestDeepReviewObservationIDConflictIsRefused(t *testing.T) {
	t.Parallel()
	fixture, analyst, reviewer := newDeepReviewFixture(t)
	const taskID = "integration-deep-1"
	if _, err := ClaimTaskWithAuthority(fixture.projectRoot, taskID, analyst); err != nil {
		t.Fatal(err)
	}
	low := DeepReviewObservation{ID: "obs-1", Description: "naming drift", Recommendation: "rename later", Severity: models.DiscoverySeverityLow}
	critical := DeepReviewObservation{ID: "obs-1", Description: "data loss on retry", Recommendation: "stop and repair", Severity: models.DiscoverySeverityCritical}
	discoveries := func() []models.Discovery {
		var found []models.Discovery
		for _, discovery := range fixture.readState(t).Discovered {
			if discovery.During == taskID {
				found = append(found, discovery)
			}
		}
		return found
	}

	if err := RecordDeepReviewObservations(fixture.projectRoot, taskID, fixture.head, []DeepReviewObservation{low}, analyst); err != nil {
		t.Fatalf("first observation: %v", err)
	}
	if err := RecordDeepReviewObservations(fixture.projectRoot, taskID, fixture.head, []DeepReviewObservation{low}, analyst); err != nil {
		t.Fatalf("exact replay: %v", err)
	}
	if got := discoveries(); len(got) != 1 || got[0].Severity != models.DiscoverySeverityLow {
		t.Fatalf("discoveries after replay = %+v, want the one low observation", got)
	}

	requireConflict := func(name string, authority models.AgentAuthority, observations ...DeepReviewObservation) {
		t.Helper()
		err := RecordDeepReviewObservations(fixture.projectRoot, taskID, fixture.head, observations, authority)
		var precondition *PreconditionError
		if !errors.As(err, &precondition) {
			t.Errorf("%s: err = %v, want a conflict refusal", name, err)
		}
	}
	// Each content field alone makes a different record, so a comparison
	// that skipped one would let it through.
	for _, changed := range []struct {
		name   string
		change func(*DeepReviewObservation)
	}{
		{"description", func(o *DeepReviewObservation) { o.Description = "data loss on retry" }},
		{"recommendation", func(o *DeepReviewObservation) { o.Recommendation = "stop and repair" }},
		{"severity", func(o *DeepReviewObservation) { o.Severity = models.DiscoverySeverityCritical }},
	} {
		variant := low
		changed.change(&variant)
		requireConflict("same author changes the "+changed.name, analyst, variant)
	}
	requireConflict("one call repeats an ID", analyst,
		DeepReviewObservation{ID: "obs-2", Description: "a", Recommendation: "b", Severity: models.DiscoverySeverityLow},
		DeepReviewObservation{ID: "obs-2", Description: "c", Recommendation: "d", Severity: models.DiscoverySeverityCritical})

	// The reviewer, reviewing the submitted report, reuses the analyst's ID.
	report := submitClaimedDeepReviewReport(t, fixture, taskID, analyst)
	if review, err := ClaimReviewerTask(ClaimReviewerTaskInput{
		ProjectRoot: fixture.projectRoot, AgentID: reviewer.ID, Role: "deep-review-reviewer", TaskID: taskID, Authority: &reviewer,
	}); err != nil || review.ReviewCommit != report {
		t.Fatalf("review claim = %+v, %v", review, err)
	}
	// The same content from another author is another record.
	requireConflict("reviewer reuses the analyst's ID", reviewer, low)
	if got := discoveries(); len(got) != 1 || got[0].Severity != models.DiscoverySeverityLow {
		t.Fatalf("discoveries after refused conflicts = %+v, want the one low observation unchanged", got)
	}

	distinct := critical
	distinct.ID = "obs-3"
	if err := RecordDeepReviewObservations(fixture.projectRoot, taskID, fixture.head, []DeepReviewObservation{distinct}, reviewer); err != nil {
		t.Fatalf("critical observation under its own ID: %v", err)
	}
	if got := discoveries(); len(got) != 2 || got[1].Severity != models.DiscoverySeverityCritical || got[1].Urgency != models.DiscoveryUrgencyImmediate {
		t.Fatalf("discoveries = %+v, want the critical observation escalated", got)
	}
}
