package runreport

import (
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/models"
)

const watchedAll = "version: 1\nrun_id: run-1\ncoverage:\n" +
	"  - {measure: checkpoint_order, source: s}\n  - {measure: version_drift, source: s}\n  - {measure: false_completion, source: s}\n"

func observed(t *testing.T, text string) *Observations {
	t.Helper()
	observations, err := ParseObservations([]byte(text), "run-1")
	if err != nil {
		t.Fatal(err)
	}
	return observations
}

func TestParseObservationsRefusesWhatItDoesNotKnow(t *testing.T) {
	const head = "version: 1\nrun_id: run-1\n"
	for name, tc := range map[string]struct{ text, want string }{
		"wrong run":                 {"version: 1\nrun_id: run-2\n", "is not this run's id"},
		"version":                   {"version: 2\nrun_id: run-1\n", "version 2"},
		"misspelled field":          {head + "incident: []\n", "incident"},
		"second document":           {head + "---\nversion: 1\n", "one document"},
		"unknown measure":           {head + "incidents: [{measure: speed, at: 2030-01-01T00:00:00Z, source: s}]\n", "incidents[0]"},
		"incident without time":     {head + "incidents: [{measure: false_completion, source: s}]\n", "incidents[0]"},
		"drift without effect":      {head + "incidents: [{measure: version_drift, at: 2030-01-01T00:00:00Z, source: s}]\n", "execution_affecting"},
		"coverage without source":   {head + "coverage: [{measure: false_completion}]\n", "coverage[0]"},
		"incomplete class":          {head + "interventions: [{ref: r, automation: manual, authority: owner, reversibility: costly}]\n", "judgment"},
		"repeated ref":              {head + "interventions:\n" + strings.Repeat("  - {ref: r, automation: manual, authority: owner, reversibility: costly, judgment: none}\n", 2), "interventions[1]"},
		"unknown cited measure":     {head + "cited: [{measure: speed, value: 1, source: s}]\n", "cited[0]"},
		"cited without source":      {head + "cited: [{measure: tasks, value: 1}]\n", "cited[0]"},
		"cited without a value":     {head + "cited: [{measure: tasks, source: s}]\n", "cited[0] needs a value"},
		"per-batch without a batch": {head + "cited: [{measure: results_reused, value: 1, source: s}]\n", "batch is required"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseObservations([]byte(tc.text), "run-1"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want one naming %q", err, tc.want)
			}
		})
	}
	if _, err := ParseObservations([]byte("version: 1\nrun_id: ''\n"), ""); err == nil {
		t.Error("a run without an id accepted observations")
	}
}

func TestAttestedZeroNeedsAWatcher(t *testing.T) {
	const incidents = "incidents:\n  - {measure: version_drift, at: 2030-01-01T00:00:00Z, source: s, execution_affecting: false}\n" +
		"  - {measure: false_completion, at: 2030-01-01T00:00:00Z, source: s}\n"
	for name, tc := range map[string]struct {
		observations                *Observations
		checkpoint, drift, falseEnd TargetStatus
	}{
		"no file":                {nil, TargetUnavailable, TargetUnavailable, TargetUnavailable},
		"nobody watched":         {observed(t, "version: 1\nrun_id: run-1\n"), TargetUnavailable, TargetUnavailable, TargetUnavailable},
		"watched, none seen":     {observed(t, watchedAll), TargetMet, TargetMet, TargetMet},
		"watched, incidents":     {observed(t, watchedAll+incidents), TargetMet, TargetMet, TargetMissed},
		"incidents, not watched": {observed(t, "version: 1\nrun_id: run-1\n"+incidents), TargetUnavailable, TargetUnavailable, TargetMissed},
	} {
		t.Run(name, func(t *testing.T) {
			report := Build(Input{State: runOf(1), Observations: tc.observations})
			for target, want := range map[string]TargetStatus{TargetCheckpointOrder: tc.checkpoint, TargetVersionDrift: tc.drift, TargetFalseCompletion: tc.falseEnd} {
				if got := targetNamed(t, report, target); got.Status != want {
					t.Errorf("%s = %s (%s), want %s", target, got.Status, got.Reason, want)
				}
			}
		})
	}
}

func TestCitedValuesStayApart(t *testing.T) {
	state := withLedger(models.DeferredValidationLedger{LastBatchID: 2, Batches: []models.DeferredValidationBatch{
		{ID: 2, Commit: "c", Status: models.DeferredValidationBatchInfraFailed}}}) // it holds no result
	in := Input{State: state}
	before := Build(in)
	in.Observations = observed(t, "version: 1\nrun_id: run-1\ncited:\n"+
		"  - {measure: batches_infra_failed, value: 1, of: 1, source: s}\n"+
		"  - {measure: batches_infra_failed, value: 1, of: 20, source: s}\n"+
		"  - {measure: batches_passed, value: 7, source: s}\n"+
		"  - {measure: results_reused, batch: 1, value: 18, source: s}\n"+
		"  - {measure: malformed_prompts, value: 269, of: 285, source: s}\n"+
		"  - {measure: results_reused, batch: 2, value: 0, source: s}\n")
	after := Build(in)
	want := []string{citedAgrees, citedDiffers, citedDiffers, citedNotComputable, citedNotComputable, citedNotComputable}
	for i, cited := range after.Cited {
		if cited.Result != want[i] || cited.Basis != BasisCited {
			t.Errorf("cited[%d] = %+v, want %s", i, cited, want[i])
		}
	}
	wantNoCount(t, "malformed prompts", after.Prompts.Malformed)
	wantCount(t, "affected", after.Validation.Batches.Affected, 1, 1)
	for i := range before.Targets {
		if before.Targets[i].Status != after.Targets[i].Status {
			t.Errorf("%s went from %s to %s on cited values", before.Targets[i].Name, before.Targets[i].Status, after.Targets[i].Status)
		}
	}
	baseline := targetNamed(t, after, TargetInfrastructure).Baseline
	if len(baseline) != 2 || baseline[1].Basis != BasisCited || *baseline[1].Of != 20 {
		t.Errorf("baseline = %+v, want the cited values labelled so", baseline)
	}
}

func TestRoutineNeedsEveryCondition(t *testing.T) {
	routine := Class{Automation: assisted, Authority: operator, Reversibility: reversible, Judgment: confirmJudgment}
	if !routine.Routine() {
		t.Errorf("%+v is not routine", routine)
	}
	ownerOnly, notUndone, judged := routine, routine, routine
	ownerOnly.Authority, notUndone.Reversibility, judged.Judgment = owner, costly, requiredJudgment
	for _, class := range []Class{ownerOnly, notUndone, judged} {
		if class.Routine() {
			t.Errorf("%+v is routine", class)
		}
	}
}

func TestIntegrationBudgetChangeIsAnOwnersDecision(t *testing.T) {
	state := withLedger(models.DeferredValidationLedger{})
	state.IntegrationBudgetChanges = []models.IntegrationBudgetChange{{Budget: models.IntegrationBudgetRepairRounds, Number: 1, From: 2, To: 3}}

	got := Build(Input{State: state}).Interventions

	if len(got.Items) != 1 || got.Items[0].Ref != "integration-budget:repair-rounds:1" || got.Items[0].Class == nil ||
		got.Items[0].Class.Authority != owner || got.Populations[0].Count != 1 || got.Populations[0].Routine != 0 || !got.Populations[0].Established {
		t.Fatalf("interventions = %+v, want one classified owner decision that is not routine", got)
	}
}

func TestInterventionsKeepPopulationsApart(t *testing.T) {
	person, agent := "operator", "coder-1"
	state := withLedger(models.DeferredValidationLedger{LastBatchID: 2, Batches: []models.DeferredValidationBatch{
		{ID: 1, Status: models.DeferredValidationBatchAborted, Reason: abortedByOperator, Forced: true},
		{ID: 2, Status: models.DeferredValidationBatchAborted, Reason: "halted"},
	}})
	state.HumanNotes = []models.HumanNote{
		{Timestamp: minute(1), Extra: map[string]any{"operation": "add-human-note"}},
		{Timestamp: minute(2), Message: "audit entry"},
	}
	state.Tasks = []models.Task{{ID: "a", Status: "DRAFT_CODE", Created: minute(0), History: []models.TaskHistoryEntry{
		{Time: minute(3), Event: models.TaskEventDoerClaimReleased, Agent: &person},
		{Time: minute(4), Event: models.TaskEventDoerClaimReleased, Agent: &agent},
		{Time: minute(5), Event: models.TaskEventRecoveredFresh},
	}}}
	interventions := Build(Input{State: state}).Interventions
	decisions, control := interventions.Populations[0], interventions.Populations[1]
	if decisions.Count != 3 || decisions.Routine != 1 || decisions.Established || !strings.Contains(decisions.Gap, "1 are not classified") {
		t.Errorf("decisions = %+v, want 1 routine of 3 and the note unclassified", decisions)
	}
	if control.Count != 2 || control.Routine != 2 || !control.Established {
		t.Errorf("batch control = %+v, want one force and one operator abort", control)
	}

	classified := Input{State: state, Observations: observed(t, "version: 1\nrun_id: run-1\njournal_cost_entries: 194\ninterventions:\n"+
		"  - {ref: 'note:2030-01-01T00:01:00.000Z', automation: automatable, authority: engine_rule, reversibility: reversible, judgment: none}\n")}
	if unknown := UnknownInterventionRefs(classified); len(unknown) != 0 {
		t.Errorf("unknown refs %v", unknown)
	}
	report := Build(classified).Interventions
	if got := report.Populations[0]; !got.Established || got.Routine != 2 || got.Count != 3 {
		t.Errorf("classified decisions = %+v, want an established 2 of 3", got)
	}
	if report.Total != 5 || *report.JournalCostEntries != 194 {
		t.Errorf("total = %d, want 5 with the journal entries kept out", report.Total)
	}
	classified.Observations.Interventions[0].Ref = "note:2030-01-01T00:09:00.000Z"
	if unknown := UnknownInterventionRefs(classified); len(unknown) != 1 {
		t.Errorf("unknown refs = %v, want the wrong time refused", unknown)
	}

	// History removed with a task, or a lost batch, unsettles only its own population.
	state.HumanNotes = append(state.HumanNotes[1:], models.HumanNote{Message: "Task b deleted (was MERGED): x"})
	state.Goal.Integration.DeferredValidation.LastBatchID = 3
	lossy := Build(Input{State: state}).Interventions
	if lossy.Populations[0].Established || lossy.Populations[1].Established {
		t.Errorf("populations = %+v, want neither established", lossy.Populations)
	}
}

func TestRoutineTarget(t *testing.T) {
	populations := func(decisions, control int, gaps ...string) Interventions {
		rows := []PopulationRow{{Population: PopulationDecisions, Routine: decisions, Established: true}, {Population: PopulationBatchControl, Routine: control, Established: true}}
		for i, gap := range gaps {
			rows[i].Gap, rows[i].Established = gap, gap == ""
		}
		return Interventions{Populations: rows}
	}
	for _, tc := range []struct {
		name          string
		run, baseline Interventions
		want          TargetStatus
		observed      int
	}{
		{"halved", populations(5, 0), populations(6, 4), TargetMet, 5},
		{"not halved", populations(5, 1), populations(6, 4), TargetMissed, 6},
		{"only what the baseline established", populations(3, 90), populations(6, 4, "", "lost"), TargetMet, 3},
		{"loss in the run", populations(0, 0, "", "lost"), populations(6, 4), TargetUndetermined, 0},
		{"loss outside the scope", populations(3, 0, "", "lost"), populations(6, 4, "", "lost"), TargetMet, 3},
		{"nothing to halve", populations(0, 0), populations(0, 0), TargetUndetermined, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := routineTarget(tc.run)
			settleRoutine(&target, tc.run, tc.baseline, "run-0")
			if target.Status != tc.want || *target.Observed.Value != tc.observed {
				t.Errorf("target = %s with %d (%s), want %s with %d", target.Status, *target.Observed.Value, target.Reason, tc.want, tc.observed)
			}
		})
	}
	target := routineTarget(populations(1, 1))
	settleRoutine(&target, populations(1, 1), populations(6, 4, "gap", "gap"), "run-0")
	if target.Status != TargetUnavailable || target.Observed.Value != nil {
		t.Errorf("without an established baseline = %+v, want unavailable", target)
	}
}

const closureCommit = "closure"

// safeRun is a run whose three safeguards hold.
func safeRun() *models.State {
	reviewer, report := "deep-review-reviewer-1", "report"
	state := withLedger(models.DeferredValidationLedger{LastBatchID: 1, Batches: []models.DeferredValidationBatch{
		{ID: 1, Commit: closureCommit, Status: models.DeferredValidationBatchPassed, Results: []models.DeferredValidationResult{resultAt("a", passed, 1, 2), resultAt("b", carried, 1, 1)}}}})
	lifecycle := state.Goal.Integration
	lifecycle.Closure = &models.IntegrationClosure{Status: models.IntegrationClosureStatusClean, SourceCommit: closureCommit}
	lifecycle.DeepReviews = []models.IntegrationGlobalGeneration{{Generation: 1, AnalysisTaskID: "deep", Verdict: models.IntegrationAnalysisVerdictClean, SourceCommit: closureCommit, ReportCommit: report}}
	lifecycle.DeepAssessments = []models.DeepReviewAssessment{{TaskID: "deep", SourceCommit: closureCommit, Reviewer: reviewer}}
	state.Config.DeepReview = &models.DeepReviewConfig{Enabled: true}
	state.Config.DeferredValidation = &models.DeferredValidationConfig{FinalSuites: &[]models.FinalValidationSuite{{Command: "a", TimeoutSeconds: 1}, {Command: "b", TimeoutSeconds: 1}}}
	state.Tasks = []models.Task{
		{ID: "deep", Status: models.TaskStatusMerged, ApprovedBy: &reviewer, ReviewCommit: &report},
		{ID: "strict", Status: models.TaskStatusMerged, AcceptanceSource: &models.AcceptanceSource{}, AcceptanceReceipt: &models.AcceptanceReceipt{}},
	}
	return state
}

// laterBatch adds batch 2, whose results are for the commands a and b in order.
func laterBatch(commit string, status models.DeferredValidationBatchStatus, results ...models.DeferredValidationResultStatus) func(*models.State, *Input) {
	return func(s *models.State, _ *Input) {
		batch := models.DeferredValidationBatch{ID: 2, Commit: commit, Status: status}
		for i, result := range results {
			batch.Results = append(batch.Results, resultAt([]string{"a", "b"}[i], result, 3, 4))
		}
		ledger := s.Goal.Integration.DeferredValidation
		ledger.LastBatchID, ledger.Batches = 2, append(ledger.Batches, batch)
	}
}

func TestSafeguardsNeedTheirOwnEvidence(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*models.State, *Input)
		// The state of final review, full validation and proof coverage.
		want [3]SafeguardState
	}{
		{"all hold", func(*models.State, *Input) {}, [3]SafeguardState{SafeguardHeld, SafeguardHeld, SafeguardHeld}},
		{"review disabled", func(s *models.State, _ *Input) { s.Config.DeepReview = nil }, [3]SafeguardState{SafeguardAbsent, SafeguardHeld, SafeguardHeld}},
		{"enabled but never run", func(s *models.State, _ *Input) { s.Goal.Integration.DeepReviews = nil }, [3]SafeguardState{SafeguardUnverified, SafeguardHeld, SafeguardHeld}},
		{"a later generation found something", func(s *models.State, _ *Input) {
			s.Goal.Integration.DeepReviews = append(s.Goal.Integration.DeepReviews, models.IntegrationGlobalGeneration{Generation: 2, Verdict: models.IntegrationAnalysisVerdictFindings})
		}, [3]SafeguardState{SafeguardUnverified, SafeguardHeld, SafeguardHeld}},
		{"the approver recorded no assessment", func(s *models.State, _ *Input) {
			s.Goal.Integration.DeepAssessments[0].Reviewer = "deep-review-reviewer-2"
		}, [3]SafeguardState{SafeguardUnverified, SafeguardHeld, SafeguardHeld}},
		{"the assessment read another source", func(s *models.State, _ *Input) {
			s.Goal.Integration.DeepAssessments[0].SourceCommit = "older"
		}, [3]SafeguardState{SafeguardUnverified, SafeguardHeld, SafeguardHeld}},
		{"the review read another source", func(s *models.State, _ *Input) {
			s.Goal.Integration.DeepReviews[0].SourceCommit = "older"
		}, [3]SafeguardState{SafeguardUnverified, SafeguardHeld, SafeguardHeld}},
		{"another report was approved", func(s *models.State, _ *Input) {
			other := "other"
			s.Tasks[0].ReviewCommit = &other
		}, [3]SafeguardState{SafeguardUnverified, SafeguardHeld, SafeguardHeld}},
		{"a later failure at the same commit", func(s *models.State, _ *Input) {
			ledger := s.Goal.Integration.DeferredValidation
			ledger.LastBatchID = 2
			ledger.Batches = append(ledger.Batches, models.DeferredValidationBatch{ID: 2, Commit: closureCommit, Status: models.DeferredValidationBatchFailed,
				Results: []models.DeferredValidationResult{resultAt("a", failed, 3, 4)}})
		}, [3]SafeguardState{SafeguardHeld, SafeguardUnverified, SafeguardHeld}},
		// A pass in an earlier batch never stands in for the newest one.
		{"a later batch that never ran it", laterBatch(closureCommit, models.DeferredValidationBatchInfraFailed, notRun, notRun), [3]SafeguardState{SafeguardHeld, SafeguardUnverified, SafeguardHeld}},
		{"a later batch that ran one of two", laterBatch(closureCommit, models.DeferredValidationBatchPassed, passed), [3]SafeguardState{SafeguardHeld, SafeguardUnverified, SafeguardHeld}},
		{"a later batch aborted with its passes kept", laterBatch(closureCommit, models.DeferredValidationBatchAborted, passed, passed), [3]SafeguardState{SafeguardHeld, SafeguardUnverified, SafeguardHeld}},
		{"a later batch that carries both forward", laterBatch(closureCommit, models.DeferredValidationBatchPassed, carried, carried), [3]SafeguardState{SafeguardHeld, SafeguardHeld, SafeguardHeld}},
		{"a later failure at another commit", laterBatch("other", models.DeferredValidationBatchFailed, failed, passed), [3]SafeguardState{SafeguardHeld, SafeguardHeld, SafeguardHeld}},
		{"a later batch whose results are gone", func(s *models.State, _ *Input) {
			ledger := s.Goal.Integration.DeferredValidation
			ledger.LastBatchID = 2
			ledger.PrunedBatches = []models.DeferredValidationOutcome{{ID: 2, Commit: closureCommit, Status: models.DeferredValidationBatchAborted}}
		}, [3]SafeguardState{SafeguardHeld, SafeguardUnverified, SafeguardHeld}},
		{"a later batch lost", func(s *models.State, _ *Input) { s.Goal.Integration.DeferredValidation.LastBatchID = 2 }, [3]SafeguardState{SafeguardHeld, SafeguardUnverified, SafeguardHeld}},
		{"passes at another commit", func(s *models.State, _ *Input) {
			s.Goal.Integration.DeferredValidation.Batches[0].Commit = "older"
		}, [3]SafeguardState{SafeguardHeld, SafeguardUnverified, SafeguardHeld}},
		{"no strict task", func(s *models.State, _ *Input) { s.Tasks = s.Tasks[:1] }, [3]SafeguardState{SafeguardHeld, SafeguardHeld, SafeguardUnverified}},
		{"a missing receipt", func(s *models.State, _ *Input) { s.Tasks[1].AcceptanceReceipt = nil }, [3]SafeguardState{SafeguardHeld, SafeguardHeld, SafeguardPartial}},
		{"an unreadable receipt", func(s *models.State, in *Input) {
			s.Tasks[1].AcceptanceReceipt = nil
			in.UnverifiableReceipts = map[string]string{"strict": "digest mismatch"}
		}, [3]SafeguardState{SafeguardHeld, SafeguardHeld, SafeguardUnverified}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := safeRun()
			in := Input{State: state}
			tc.change(state, &in)
			got := Build(in).Safeguards
			if states := [3]SafeguardState{got.FinalReview.State, got.FullValidation.State, got.ProofCoverage.State}; states != tc.want {
				t.Errorf("safeguards = %+v, want %v", got, tc.want)
			}
		})
	}
}

func TestExcusedFailureIsNotAPass(t *testing.T) {
	state := safeRun()
	ledger := state.Goal.Integration.DeferredValidation
	failure := resultAt("a", failed, 3, 4)
	failure.CompletedFailure, failure.OutputSHA256 = true, "out"
	ledger.Batches[0].Status, ledger.Batches[0].Results[0] = models.DeferredValidationBatchFailed, failure
	ledger.ExcusedFailures = []models.FinalValidationExcuse{{BatchID: 1, Commit: closureCommit, CommandSHA256: failure.CommandSHA256, OutputSHA256: "out"}}
	got := Build(Input{State: state}).Safeguards.FullValidation
	if got.State != SafeguardUnverified || !strings.Contains(got.Detail, "1 of 2") || !strings.Contains(got.Detail, "1 failed and were excused") {
		t.Errorf("full validation = %+v, want the exception shown apart from the passes", got)
	}
}

// GIVEN a met target, WHEN the run gave up a safeguard its baseline had, THEN
// the target is not met and the run keeps its own figures.
func TestComparisonGuardsMetTargets(t *testing.T) {
	for _, tc := range []struct {
		name       string
		run, base  func(*models.State)
		comparison string
		target     TargetStatus
	}{
		{"same safeguards", nil, nil, statusComparable, TargetMet},
		{"review switched off", func(s *models.State) { s.Config.DeepReview = nil }, nil, statusNotComparable, TargetNotComparable},
		{"baseline had no review", func(s *models.State) { s.Config.DeepReview = nil }, func(s *models.State) { s.Config.DeepReview = nil }, statusComparable, TargetMet},
		{"a suite dropped", func(s *models.State) {
			suites := (*s.Config.DeferredValidation.FinalSuites)[:1]
			s.Config.DeferredValidation.FinalSuites = &suites
		}, nil, statusNotComparable, TargetNotComparable},
		{"a receipt missing", func(s *models.State) { s.Tasks[1].AcceptanceReceipt = nil }, nil, statusNotComparable, TargetNotComparable},
		{"the same receipts missing in both", func(s *models.State) { s.Tasks[1].AcceptanceReceipt = nil }, func(s *models.State) { s.Tasks[1].AcceptanceReceipt = nil }, statusComparable, TargetMet},
		{"the newest batch aborted", func(s *models.State) {
			laterBatch(closureCommit, models.DeferredValidationBatchAborted, passed, passed)(s, nil)
		}, nil, statusUndetermined, TargetUndetermined},
		{"review not assessed", func(s *models.State) { s.Goal.Integration.DeepAssessments = nil }, nil, statusUndetermined, TargetUndetermined},
		{"baseline proof unknown", nil, func(s *models.State) { s.Tasks = s.Tasks[:1] }, statusUndetermined, TargetUndetermined},
		{"an incomplete baseline goal does not matter", nil, func(s *models.State) { s.Goal.Integration.Closure = nil }, statusComparable, TargetMet},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run, base := safeRun(), safeRun()
			if tc.run != nil {
				tc.run(run)
			}
			if tc.base != nil {
				tc.base(base)
			}
			report := Build(Input{State: run, Observations: observed(t, watchedAll)})
			baseline := Build(Input{State: base})
			tasks := *report.Outcome.Tasks.Value
			Compare(&report, &baseline, "")
			if report.Comparison.Status != tc.comparison {
				t.Errorf("comparison = %+v, want %s", report.Comparison, tc.comparison)
			}
			if target := targetNamed(t, report, TargetFalseCompletion); target.Status != tc.target {
				t.Errorf("target = %s (%s), want %s", target.Status, target.Reason, tc.target)
			}
			if pending := targetNamed(t, report, TargetInfrastructure); pending.Status != TargetPending {
				t.Errorf("a pending target became %s", pending.Status)
			}
			if *report.Outcome.Tasks.Value != tasks {
				t.Error("the comparison changed the run's own figures")
			}
		})
	}
}

func TestUnreadableBaselineLeavesTheRunReported(t *testing.T) {
	report := Build(Input{State: safeRun(), Observations: observed(t, watchedAll)})
	Compare(&report, nil, "archive damaged")
	if report.Comparison.Status != statusUnavailable || report.Comparison.Reason != "archive damaged" {
		t.Errorf("comparison = %+v", report.Comparison)
	}
	if target := targetNamed(t, report, TargetFalseCompletion); target.Status != TargetMet {
		t.Errorf("a target that needs no baseline became %s", target.Status)
	}
	if target := targetNamed(t, report, TargetRoutineInterventions); target.Status != TargetUnavailable {
		t.Errorf("routine target = %s, want unavailable", target.Status)
	}
}
