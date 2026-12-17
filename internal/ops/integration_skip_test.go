package ops

import (
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/prompts"
	"github.com/liza-mas/liza/internal/testhelpers"
)

func TestIntegrationSkipReconcilesThroughTheCodingWake(t *testing.T) {
	for _, sample := range []struct {
		name        string
		limit       int
		assessed    bool
		foreign     bool
		stale       bool
		twoRepairs  bool
		merge       bool
		changeTree  bool
		seam        bool
		deep        bool
		wantSkip    bool
		wantExhaust bool
	}{
		{name: "clean test repair", limit: 3, assessed: true, wantSkip: true},
		{name: "clean test repair at limit", limit: 1, assessed: true, wantSkip: true},
		{name: "clean Deep Review repair after report merge", limit: 1, assessed: true, deep: true, wantSkip: true},
		{name: "no assessment", limit: 3},
		{name: "unattributed intervening change", limit: 3, assessed: true, foreign: true},
		{name: "unattributed intervening change at limit", limit: 1, assessed: true, foreign: true, wantExhaust: true},
		{name: "head moves after assessed repair", limit: 3, assessed: true, stale: true},
		{name: "two sequential repairs", limit: 3, assessed: true, twoRepairs: true, wantSkip: true},
		{name: "two-parent merge keeps the reviewed tree", limit: 3, assessed: true, merge: true, wantSkip: true},
		{name: "two-parent merge changes the reviewed tree", limit: 3, assessed: true, merge: true, changeTree: true},
		{name: "approved repair touches a shared seam", limit: 3, assessed: true, seam: true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			t.Parallel()
			f := newReconcileFixture(t, false)
			if sample.seam {
				f.mutateState(t, func(state *models.State) {
					state.FindTask("coding-single").BaseCommit = &f.base
				})
			}
			if _, err := reconcileIntegrationAnalyses(f.projectRoot, false); err != nil {
				t.Fatal(err)
			}
			f.installCleanSlice(t)
			if _, err := reconcileIntegrationAnalyses(f.projectRoot, false); err != nil {
				t.Fatal(err)
			}
			parent := f.head
			if sample.deep {
				parent = integrationSkipCommit(t, f, "deep-report.md", "# Accepted Deep Review findings\n")
				testhelpers.MustGit(t, f.projectRoot, "update-ref", "refs/heads/integration", parent)
			}
			if sample.twoRepairs {
				parent = integrationSkipCommit(t, f, "other_harness_test.go", "package fixture\n")
				testhelpers.MustGit(t, f.projectRoot, "update-ref", "refs/heads/integration", parent)
			}
			if sample.foreign {
				parent = integrationSkipCommit(t, f, "unowned.go", "package fixture\n")
				testhelpers.MustGit(t, f.projectRoot, "update-ref", "refs/heads/integration", parent)
			}
			path := "harness_test.go"
			if sample.seam {
				path = "a.go"
			}
			review := integrationSkipCommit(t, f, path, "package fixture\n// assessed repair\n")
			const taskID = "repair-harness"
			const reviewer = "code-reviewer-1"
			const doer = "coder-1"
			f.mutateState(t, func(state *models.State) {
				state.Config.MaxGlobalIntegrationGenerations = sample.limit
				global := state.FindTask("integration-global-1")
				global.Status = models.TaskStatusMerged
				global.ReviewCommit = &f.head
				global.Output = []models.OutputEntry{{Desc: "repair leak guard", DoneWhen: "test order is isolated", Scope: "harness_test.go", SpecRef: "README.md"}}
				global.TransitionsExecuted = map[string]bool{"integration-to-fix": true}
				if sample.twoRepairs {
					global.Output = append(global.Output, models.OutputEntry{Desc: "repair fixture", DoneWhen: "fixture is restored", Scope: "other_harness_test.go", SpecRef: "README.md"})
					earlier := reconcileMergedCoding(time.Now().UTC(), "repair-other", global.ID, f.head, parent)
					earlier.ApprovedBy = testhelpers.StringPtr("code-reviewer-2")
					state.Tasks = append(state.Tasks, earlier)
					state.Sprint.Scope.Planned = append(state.Sprint.Scope.Planned, earlier.ID)
					state.Goal.Integration.MutationReceipts = append(state.Goal.Integration.MutationReceipts, models.IntegrationMutationReceipt{
						TaskID: earlier.ID, BeforeCommit: f.head, AfterCommit: parent,
					})
				}
				state.Goal.Integration.GlobalGenerations = []models.IntegrationGlobalGeneration{{
					Generation: 1, AnalysisTaskID: global.ID, AnalysisKey: global.IntegrationAnalysis.Key,
					SourceCommit: f.head, ReportCommit: f.head, Verdict: models.IntegrationAnalysisVerdictFindings,
				}}
				analysisID := global.ID
				if sample.deep {
					const deepID = "integration-deep-1"
					analysisID = deepID
					deep := progressAnalysis(deepID, "deep:1", models.IntegrationAnalysisPhaseDeep, 1, f.head)
					deep.RolePair, deep.Status = deepReviewRolePair, models.TaskStatusMerged
					deep.ReviewCommit, deep.MergeCommit = &parent, &parent
					deep.Output = global.Output
					deep.TransitionsExecuted = map[string]bool{"deep-review-to-fix": true}
					global.Status, global.Output, global.TransitionsExecuted = "INTEGRATION_ANALYSIS_CLEAN", nil, nil
					state.Tasks = append(state.Tasks, deep)
					state.Config.DeepReview = &models.DeepReviewConfig{Enabled: true, IntegrationRecheckLimit: 1}
					lifecycle := state.Goal.Integration
					lifecycle.GlobalGenerations[0].Verdict = models.IntegrationAnalysisVerdictClean
					lifecycle.DeepReviews = []models.IntegrationGlobalGeneration{{
						Generation: 1, AnalysisTaskID: deepID, AnalysisKey: "deep:1", SourceCommit: f.head,
						ReportCommit: parent, Verdict: models.IntegrationAnalysisVerdictFindings,
					}}
					lifecycle.MutationReceipts = append(lifecycle.MutationReceipts, models.IntegrationMutationReceipt{
						TaskID: deepID, BeforeCommit: f.head, AfterCommit: parent,
					})
				}
				task := reconcileMergedCoding(time.Now().UTC(), taskID, analysisID, parent, review)
				task.Status = models.TaskStatusReviewing
				task.AssignedTo, task.ReviewingBy = testhelpers.StringPtr(doer), testhelpers.StringPtr(reviewer)
				state.Tasks = append(state.Tasks, task)
				state.Sprint.Scope.Planned = append(state.Sprint.Scope.Planned, taskID)
				agent := testhelpers.RegisteredTestAgent("code-reviewer")
				agent.Status, agent.CurrentTask = models.AgentStatusReviewing, testhelpers.StringPtr(taskID)
				state.Agents[reviewer] = agent
			})
			if sample.assessed {
				const evidence = "isolated harness order; both orders passed, no production or contract changes in the reviewed repair"
				authority := models.AgentAuthority{ID: reviewer, Generation: testhelpers.TestAgentGeneration}
				f.mutateState(t, func(state *models.State) {
					state.FindTask(taskID).AssignedTo = testhelpers.StringPtr(reviewer)
				})
				if err := RecordIntegrationRepairAssessment(f.projectRoot, taskID, parent, review, evidence, authority); err == nil {
					t.Fatal("repair author recorded a no-impact assessment")
				}
				f.mutateState(t, func(state *models.State) {
					state.FindTask(taskID).AssignedTo = testhelpers.StringPtr(doer)
					a := state.Agents[reviewer]
					a.Role = "coder"
					state.Agents[reviewer] = a
				})
				if err := RecordIntegrationRepairAssessment(f.projectRoot, taskID, parent, review, evidence, authority); err == nil {
					t.Fatal("a caller with the wrong registered role recorded an assessment")
				}
				f.mutateState(t, func(state *models.State) {
					a := state.Agents[reviewer]
					a.Role = "code-reviewer"
					state.Agents[reviewer] = a
				})
				if err := RecordIntegrationRepairAssessment(f.projectRoot, taskID, parent, f.head, evidence, authority); err == nil {
					t.Fatal("reviewer recorded evidence for a stale review commit")
				}
				if err := RecordIntegrationRepairAssessment(f.projectRoot, taskID, parent, review, evidence, authority); err != nil {
					t.Fatal(err)
				}
			}
			merged := review
			if sample.merge {
				testhelpers.MustGit(t, f.projectRoot, "checkout", "--detach", parent)
				testhelpers.MustGit(t, f.projectRoot, "merge", "--no-ff", "--no-commit", review)
				if sample.changeTree {
					writeFixtureFile(t, f.projectRoot, path, "package fixture\n// unreviewed resolution\n")
					testhelpers.MustGit(t, f.projectRoot, "add", path)
				}
				testhelpers.MustGit(t, f.projectRoot, "commit", "-m", "merge assessed repair")
				merged = testhelpers.MustGit(t, f.projectRoot, "rev-parse", "HEAD")
			}
			testhelpers.MustGit(t, f.projectRoot, "update-ref", "refs/heads/integration", merged)
			head := merged
			if sample.stale {
				head = integrationSkipCommit(t, f, "changed-contract.txt", "changed\n")
				testhelpers.MustGit(t, f.projectRoot, "update-ref", "refs/heads/integration", head)
			}
			f.mutateState(t, func(state *models.State) {
				// Supply the immutable result of the ordinary coding review and
				// the update-ref operation just performed by the fixture.
				task := state.FindTask(taskID)
				task.Status, task.ApprovedBy = models.TaskStatusMerged, testhelpers.StringPtr(reviewer)
				task.MergeCommit = &merged
				task.ReviewingBy = nil
				delete(state.Agents, reviewer)
				state.Goal.Integration.MutationReceipts = append(state.Goal.Integration.MutationReceipts, models.IntegrationMutationReceipt{
					TaskID: taskID, BeforeCommit: parent, AfterCommit: merged,
				})
				state.Config.DeferredValidation = finalSuiteConfig(dvCommand("test -r harness_test.go", 60))
			})

			decision, err := EvaluateLiveIntegrationProgress(f.readState(t), f.projectRoot)
			if err != nil {
				t.Fatal(err)
			}
			wake := prompts.ProjectEffectiveIntegrationCompletion(decision, nil, nil)
			if wake.WakeTrigger != prompts.WakeCodingComplete {
				t.Fatalf("candidate or fallback did not wake reconciliation: %#v", wake)
			}
			result, err := reconcileIntegrationAnalyses(f.projectRoot, false)
			if err != nil {
				t.Fatal(err)
			}
			state := f.readState(t)
			if sample.wantSkip {
				if result.SkippedCommit != head || len(result.CreatedTaskIDs) != 0 ||
					state.Goal.Integration.Closure == nil || state.Goal.Integration.Closure.SkipDecision != 1 {
					t.Fatalf("want an audited skip at live HEAD, got %#v", result)
				}
				decision, err = EvaluateLiveIntegrationProgress(state, f.projectRoot)
				if err != nil || decision.IntegrationComplete || decision.DeferredValidationRequest != head && deferredValidationPlatformSupported() {
					t.Fatalf("a skipped analysis must keep final-suite obligations: %#v err=%v", decision, err)
				}
				if sample.name == "clean test repair" {
					testFinalSuiteClosureRecovery(t, f, head)
					return
				}
				f.mutateState(t, func(state *models.State) {
					check := dvCommand("test -r harness_test.go", 60)
					state.Goal.Integration.DeferredValidation = &models.DeferredValidationLedger{Batches: []models.DeferredValidationBatch{{
						ID: 1, Commit: head, Status: models.DeferredValidationBatchPassed,
						Results: []models.DeferredValidationResult{{CommandSHA256: check.CommandSHA256, Status: models.DeferredValidationResultPassed}},
					}}}
				})
				decision, err = EvaluateLiveIntegrationProgress(f.readState(t), f.projectRoot)
				if sample.deep {
					if err != nil || decision.IntegrationComplete || decision.DeepReviewRequest == nil ||
						decision.DeepReviewRequest.Generation != 2 || decision.DeepReviewRequest.SourceCommit != head ||
						len(state.Goal.Integration.GlobalGenerations) != 1 {
						t.Fatalf("Deep Review repair skip consumed the recheck allowance or lost the next review: %#v err=%v", decision, err)
					}
					return
				}
				if err != nil || !decision.IntegrationComplete {
					t.Fatalf("matching final-suite evidence did not release a skip: %#v err=%v", decision, err)
				}
				return
			}
			if result.SkippedCommit != "" {
				t.Fatalf("unproven candidate skipped analysis: %#v", result)
			}
			if sample.wantExhaust {
				if state.Goal.Integration.Closure == nil || state.Goal.Integration.Closure.Status != models.IntegrationClosureStatusExhausted {
					t.Fatalf("invalid skip at generation limit must exhaust: %#v", result)
				}
				return
			}
			if len(result.CreatedTaskIDs) != 1 || result.CreatedTaskIDs[0] != "integration-global-2" {
				t.Fatalf("expected fallback global analysis: %#v", result)
			}
		})
	}
}

func TestFinalSuiteRestoresAcceptedGlobalClosure(t *testing.T) {
	t.Parallel()
	f := newReconcileFixture(t, false)
	if _, err := reconcileIntegrationAnalyses(f.projectRoot, false); err != nil {
		t.Fatal(err)
	}
	f.installCleanSlice(t)
	if _, err := reconcileIntegrationAnalyses(f.projectRoot, false); err != nil {
		t.Fatal(err)
	}
	f.mutateState(t, func(state *models.State) {
		report := state.FindTask("integration-global-1")
		report.ReviewCommit = &f.head
		report.Status = models.TaskStatus("INTEGRATION_ANALYSIS_CLEAN")
		state.Goal.Integration.GlobalGenerations = []models.IntegrationGlobalGeneration{{
			Generation: 1, AnalysisTaskID: report.ID, AnalysisKey: "global:1",
			Verdict: models.IntegrationAnalysisVerdictClean, SourceCommit: f.head, ReportCommit: f.head,
		}}
		state.Goal.Integration.Closure = &models.IntegrationClosure{
			Status: models.IntegrationClosureStatusClean, Generation: 1, AnalysisKey: "global:1", SourceCommit: f.head,
		}
	})
	testFinalSuiteClosureRecovery(t, f, f.head)
}

func testFinalSuiteClosureRecovery(t *testing.T, f *reconcileFixture, head string) {
	t.Helper()
	initial := f.readState(t)
	command := dvCommand("test -r README.md", 60)
	for _, mode := range []string{"excused failure", "configured suites", "forced pass"} {
		t.Run(mode, func(t *testing.T) {
			f.mutateState(t, func(state *models.State) {
				*state = *db.CloneState(initial)
				state.Config.DeferredValidation = finalSuiteConfig(command)
				if mode == "configured suites" {
					state.Config.DeferredValidation = finalSuiteConfig()
					return
				}
				state.Goal.Integration.DeferredValidation = &models.DeferredValidationLedger{}
				state.Goal.Integration.DeferredValidation.AppendBatch(models.DeferredValidationBatch{
					Commit: head, Status: models.DeferredValidationBatchFailed,
					Results: []models.DeferredValidationResult{{
						CommandSHA256: command.CommandSHA256, Status: models.DeferredValidationResultFailed,
						ExitCode: 1, CompletedFailure: true, OutputSHA256: strings.Repeat("a", 64),
					}},
				})
			})
			if result, err := reconcileIntegrationAnalyses(f.projectRoot, false); err != nil || result.Reason == nil {
				t.Fatalf("want persisted blocked closure, result=%#v err=%v", result, err)
			}
			f.mutateState(t, func(state *models.State) {
				if mode == "excused failure" {
					state.Goal.Integration.DeferredValidation.ExcusedFailures = []models.FinalValidationExcuse{{
						BatchID: 1, Commit: head, CommandSHA256: command.CommandSHA256, OutputSHA256: strings.Repeat("a", 64),
						Reviewer: "reviewer", Evidence: "the complete unrelated failure also occurs on the baseline",
					}}
					return
				}
				state.Config.DeferredValidation = finalSuiteConfig(command)
				if state.Goal.Integration.DeferredValidation == nil {
					state.Goal.Integration.DeferredValidation = &models.DeferredValidationLedger{}
				}
				state.Goal.Integration.DeferredValidation.AppendBatch(models.DeferredValidationBatch{
					Commit: head, Status: models.DeferredValidationBatchPassed, Forced: mode == "forced pass",
					Results: []models.DeferredValidationResult{{CommandSHA256: command.CommandSHA256, Status: models.DeferredValidationResultPassed}},
				})
			})
			decision, err := EvaluateLiveIntegrationProgress(f.readState(t), f.projectRoot)
			if err != nil || decision.CleanClosure == nil ||
				prompts.ProjectEffectiveIntegrationCompletion(decision, nil, nil).WakeTrigger != prompts.WakeCodingComplete {
				t.Fatalf("covered HEAD must wake closure restoration: decision=%#v err=%v", decision, err)
			}
			if _, err := reconcileIntegrationAnalyses(f.projectRoot, false); err != nil {
				t.Fatal(err)
			}
			decision, err = EvaluateLiveIntegrationProgress(f.readState(t), f.projectRoot)
			if err != nil || !decision.IntegrationComplete {
				t.Fatalf("restored closure did not complete HEAD: decision=%#v err=%v", decision, err)
			}
		})
	}
}

func integrationSkipCommit(t *testing.T, f *reconcileFixture, name, contents string) string {
	t.Helper()
	writeFixtureFile(t, f.projectRoot, name, contents)
	testhelpers.MustGit(t, f.projectRoot, "add", name)
	testhelpers.MustGit(t, f.projectRoot, "commit", "-m", "fixture "+name)
	return testhelpers.MustGit(t, f.projectRoot, "rev-parse", "HEAD")
}
