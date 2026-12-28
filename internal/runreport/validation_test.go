package runreport

import (
	"crypto/sha256"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/usage"
)

func digestOf(command string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(command))) }

func resultAt(command string, status models.DeferredValidationResultStatus, from, to int) models.DeferredValidationResult {
	return models.DeferredValidationResult{Command: command, CommandSHA256: digestOf(command), Status: status, StartedAt: minute(from), FinishedAt: minute(to)}
}

func withLedger(ledger models.DeferredValidationLedger) *models.State {
	state := runOf(1000)
	state.Goal.Integration = &models.IntegrationLifecycle{DeferredValidation: &ledger}
	return state
}

const (
	passed  = models.DeferredValidationResultPassed
	failed  = models.DeferredValidationResultFailed
	notRun  = models.DeferredValidationResultNotRun
	carried = models.DeferredValidationResultCarriedForward
)

// GIVEN batches whose every record survives, THEN each figure is exact over a
// complete denominator.
func TestValidationOverCompleteRecords(t *testing.T) {
	report := Build(Input{State: withLedger(models.DeferredValidationLedger{LastBatchID: 4, Batches: []models.DeferredValidationBatch{
		{ID: 1, Commit: "c1", Status: models.DeferredValidationBatchPassed, StartedAt: minute(0), FinishedAt: minute(30), Results: []models.DeferredValidationResult{
			resultAt("a", passed, 2, 12), resultAt("b", passed, 5, 30)}},
		{ID: 2, Commit: "c2", Status: models.DeferredValidationBatchInfraFailed, StartedAt: minute(40), FinishedAt: minute(45), Reason: "prepare batch worktree: timed out after 5m0s: signal: killed",
			Results: []models.DeferredValidationResult{{CommandSHA256: digestOf("a"), Status: notRun}, {CommandSHA256: digestOf("b"), Status: notRun}}},
		{ID: 3, Commit: "c3", Status: models.DeferredValidationBatchFailed, StartedAt: minute(50), FinishedAt: minute(70), Results: []models.DeferredValidationResult{
			resultAt("a", failed, 51, 55), resultAt("b", carried, 50, 50)}},
		{ID: 4, Commit: "c4", Status: models.DeferredValidationBatchInfraFailed, StartedAt: minute(80), FinishedAt: minute(82), Reason: "prepare batch worktree: exit status 128",
			Results: []models.DeferredValidationResult{{CommandSHA256: digestOf("a"), Status: notRun}, {CommandSHA256: digestOf("b"), Status: notRun}}},
	}})}).Validation

	if report.Batches.Coverage != CoverageComplete || report.Batches.Observed != 4 || report.Batches.Lost != 0 {
		t.Errorf("batches = %+v, want 4 of 4", report.Batches)
	}
	wantCount(t, "affected", report.Batches.Affected, 2, 4)
	wantCount(t, "preparation timeouts", report.Batches.PreparationTimeouts, 1, 2)
	if report.Batches.InfraStages[StagePreparation] != 2 || minutes(*report.Batches.InfraTime.MS) != 7 {
		t.Errorf("batches = %+v, want 2 preparation failures over 7 min", report.Batches)
	}
	if want := map[string]int{"passed": 2, "failed": 1, "not_run": 4, "carried_forward": 1}; !reflect.DeepEqual(report.Commands.ByStatus, want) {
		t.Errorf("results = %v, want %v", report.Commands.ByStatus, want)
	}
	if d := report.Duration; d.Observed != 3 || d.Eligible != 3 || minutes(*d.MedianMS) != 10 || minutes(*d.WallClockMS) != 32 {
		t.Errorf("durations = %+v, want 3 of 3, median 10, 32 min of wall clock", d)
	}
	if d := report.StartDelay; d.Observed != 3 || minutes(*d.MedianMS) != 2 || minutes(*d.P95MS) != 5 {
		t.Errorf("start delays = %+v, want 1, 2 and 5 min", d)
	}
	wantCount(t, "reused", report.Proof.Reused, 1, 8)
	wantCount(t, "re-executed passes", report.Proof.Reexecuted, 1, 3)
	wantCount(t, "contaminated", report.Proof.Contaminated, 0, 8) // a measured zero
}

// A run again at the commit that passed, or after a failure, re-does no pass.
func TestReexecutedPassesNeedAnotherCommitAndAStandingPass(t *testing.T) {
	ledger := models.DeferredValidationLedger{LastBatchID: 4}
	for i, run := range []struct {
		commit string
		status models.DeferredValidationResultStatus
	}{{"c1", passed}, {"c1", passed}, {"c2", failed}, {"c3", passed}} {
		ledger.Batches = append(ledger.Batches, models.DeferredValidationBatch{ID: i + 1, Commit: run.commit,
			Results: []models.DeferredValidationResult{resultAt("a", run.status, i, i+1)}})
	}
	// Only the failing run at c2 re-did the pass of c1.
	wantCount(t, "re-executed passes", Build(Input{State: withLedger(ledger)}).Validation.Proof.Reexecuted, 1, 4)
}

// GIVEN records with holes, THEN what is unknown leaves the measured set and
// shows in the coverage instead of reading as zero.
func TestValidationOverPartialRecords(t *testing.T) {
	report := Build(Input{State: withLedger(models.DeferredValidationLedger{LastBatchID: 9,
		PrunedBatches: []models.DeferredValidationOutcome{
			{ID: 7, Status: models.DeferredValidationBatchInfraFailed, Infra: models.DeferredValidationInfraAffected, StartedAt: minute(0), FinishedAt: minute(3)},
		},
		Batches: []models.DeferredValidationBatch{
			{ID: 9, Commit: "c", Status: models.DeferredValidationBatchFailed, StartedAt: minute(10), FinishedAt: minute(20), Results: []models.DeferredValidationResult{
				resultAt("a", passed, 11, 15),
				{Command: "b", CommandSHA256: digestOf("b"), Status: failed}, // no times
				resultAt("c", passed, 18, 12),                                // finishes before it starts
			}},
		}})}).Validation

	if fmt.Sprint(report.Batches.LostIDs) != "[{1 6} {8 8}]" || report.Batches.Lost != 7 || report.Batches.Observed != 2 || report.Batches.Eligible != 9 || report.Batches.Coverage != CoveragePartial {
		t.Errorf("batches = %+v, want 2 of 9 and the lost ids", report.Batches)
	}
	if report.Batches.InfraStages[StageUnknown] != 1 {
		t.Errorf("stages = %v, want the pruned batch's unknown", report.Batches.InfraStages)
	}
	if d := report.Duration; d.Observed != 1 || d.Eligible != 3 || minutes(*d.MedianMS) != 4 {
		t.Errorf("durations = %+v, want one of 4 min out of 3", d)
	}
	if d := report.StartDelay; d.Observed != 2 || d.Eligible != 3 {
		t.Errorf("start delays = %+v, want 2 of 3", d)
	}
	if report.Commands.Observed != 1 || report.Commands.Eligible != 9 {
		t.Errorf("command coverage = %+v, want 1 of 9 batches", report.Commands.Evidence)
	}

	compact := Build(Input{State: withLedger(models.DeferredValidationLedger{LastBatchID: 1, PrunedBatches: []models.DeferredValidationOutcome{
		{ID: 1, Status: models.DeferredValidationBatchPassed, Infra: models.DeferredValidationInfraUnaffected}}})}).Validation
	wantCount(t, "affected, compact outcome only", compact.Batches.Affected, 0, 1)
	wantNoCount(t, "reused, compact outcome only", compact.Proof.Reused)
	if compact.Duration.MedianMS != nil || compact.Duration.Basis != BasisUnavailable {
		t.Errorf("durations without results = %+v, want unavailable", compact.Duration)
	}
}

// GIVEN evidence that is known to be gone, THEN no figure reads as a zero or
// as complete.
func TestLostEvidenceIsNotZero(t *testing.T) {
	infra := models.DeferredValidationOutcome{ID: 1, Status: models.DeferredValidationBatchInfraFailed, Infra: models.DeferredValidationInfraAffected, StartedAt: minute(0), FinishedAt: minute(3)}
	compact := Build(Input{State: withLedger(models.DeferredValidationLedger{LastBatchID: 1, PrunedBatches: []models.DeferredValidationOutcome{infra}})}).Validation.Batches
	wantNoCount(t, "preparation timeouts of a batch without its reason", compact.PreparationTimeouts)
	if compact.PreparationTimeouts.Eligible != 1 || minutes(*compact.InfraTime.MS) != 3 {
		t.Errorf("batches = %+v, want the failure and its time kept", compact)
	}

	// The second batch's runner died: its record holds no result.
	mixed := Build(Input{State: withLedger(models.DeferredValidationLedger{LastBatchID: 2, Batches: []models.DeferredValidationBatch{
		{ID: 1, Commit: "c", Status: models.DeferredValidationBatchPassed, StartedAt: minute(0), FinishedAt: minute(9), Results: []models.DeferredValidationResult{resultAt("a", passed, 1, 9)}},
		{ID: 2, Commit: "c", Status: models.DeferredValidationBatchAborted},
	}})}).Validation
	for name, d := range map[string]Durations{"duration": mixed.Duration, "start delay": mixed.StartDelay} {
		if d.Coverage != CoveragePartial || d.Observed != 1 || d.Eligible != 1 || !strings.Contains(d.Note, "1 of 2 batches") {
			t.Errorf("%s = %+v, want a partial figure over the one batch with results", name, d)
		}
	}
	if mixed.Commands.Observed != 1 || mixed.Commands.Eligible != 2 {
		t.Errorf("commands = %+v, want 1 of 2 batches", mixed.Commands.Evidence)
	}
	wantCount(t, "a measured zero beside it", mixed.Batches.PreparationTimeouts, 0, 0)
}

// A damaged ledger can name a huge id; the gap must cost nothing to report.
func TestSparseLedgerReportsItsGapsAsRanges(t *testing.T) {
	const newest = 1 << 40
	outcome := func(id int) models.DeferredValidationOutcome {
		return models.DeferredValidationOutcome{ID: id, Status: models.DeferredValidationBatchPassed, Infra: models.DeferredValidationInfraUnaffected}
	}
	batches := Build(Input{State: withLedger(models.DeferredValidationLedger{LastBatchID: newest, PrunedBatches: []models.DeferredValidationOutcome{outcome(2), outcome(3), outcome(7)}})}).Validation.Batches
	if want := []IDRange{{1, 1}, {4, 6}, {8, newest}}; !reflect.DeepEqual(batches.LostIDs, want) || batches.Lost != newest-3 {
		t.Errorf("lost = %d in %v, want %d in %v", batches.Lost, batches.LostIDs, newest-3, want)
	}
	all := Build(Input{State: withLedger(models.DeferredValidationLedger{LastBatchID: newest})}).Validation.Batches
	wantNoCount(t, "affected with every record lost", all.Affected)
	if all.Basis != BasisUnavailable || all.Lost != newest {
		t.Errorf("batches = %+v, want none known", all)
	}
}

func TestValidationWithoutRecordsIsUnavailable(t *testing.T) {
	for name, state := range map[string]*models.State{"no lifecycle": runOf(10), "empty ledger": withLedger(models.DeferredValidationLedger{})} {
		t.Run(name, func(t *testing.T) {
			// Alerts name batches, but they are not a batch history.
			report := Build(Input{State: state, AlertsRead: true, Alerts: []string{alertLine("DEFERRED VALIDATION FAILED", "", 3, "a")}})
			validation := report.Validation
			for figure, got := range map[string]Count{"affected": validation.Batches.Affected, "timeouts": validation.Batches.PreparationTimeouts,
				"reused": validation.Proof.Reused, "contaminated": validation.Proof.Contaminated, "re-executed": validation.Proof.Reexecuted} {
				wantNoCount(t, figure, got)
			}
			if validation.Batches.Basis != BasisUnavailable || validation.Batches.Eligible != 0 || validation.Duration.MedianMS != nil || validation.Batches.InfraTime.MS != nil {
				t.Errorf("validation = %+v, want nothing measured", validation)
			}
			wantCount(t, "alerted failures", validation.Alerts.Failures, 1, -1)
			if target := targetNamed(t, report, TargetInfrastructure); target.Status != TargetUnavailable || target.Observed.Value != nil {
				t.Errorf("target = %+v, want unavailable", target)
			}
		})
	}
}

func alertLine(category, prefix string, batch int, command string) string {
	return fmt.Sprintf("[2030-01-01T00:00:00Z] 🚨 %s: %sDeferred-validation batch %d at abc: %q fails; unattributed (x).", category, prefix, batch, command)
}

func TestRepeatedAlertsCountOnce(t *testing.T) {
	state := withLedger(models.DeferredValidationLedger{LastBatchID: 2, Batches: []models.DeferredValidationBatch{{ID: 2, Status: models.DeferredValidationBatchFailed}}})
	lines := []string{
		alertLine("DEFERRED VALIDATION FAILED", "", 2, `run "x" --a`),
		alertLine("IMMEDIATE DISCOVERY", "deferred-validation-2-1 — ", 2, `run "x" --a`),
		alertLine("DEFERRED VALIDATION FAILED", "", 2, `run "x" --a`),
		alertLine("DEFERRED VALIDATION FAILED", "", 2, `run "x" --b`),
		alertLine("DEFERRED VALIDATION FAILED", "", 1, `run "x" --a`),
		"[2030-01-01T00:00:00Z] 🚨 BLOCKED: t: Deferred work", "not an alert", "",
	}
	alerts := Build(Input{State: state, AlertsRead: true, Alerts: lines}).Validation.Alerts
	wantCount(t, "failures", alerts.Failures, 3, -1)
	if alerts.Lines != 5 || fmt.Sprint(alerts.UnrecordedBatches) != "[1]" {
		t.Errorf("alerts = %+v, want 5 lines and batch 1 unrecorded", alerts)
	}
	wantNoCount(t, "failures without a log", Build(Input{State: state}).Validation.Alerts.Failures)
}

func batchesOf(impacts ...models.DeferredValidationInfraImpact) *models.State {
	ledger := models.DeferredValidationLedger{LastBatchID: len(impacts)}
	for i, impact := range impacts {
		ledger.PrunedBatches = append(ledger.PrunedBatches, models.DeferredValidationOutcome{ID: i + 1, Status: models.DeferredValidationBatchPassed, Infra: impact})
	}
	return withLedger(ledger)
}

func TestInfrastructureTargetWindow(t *testing.T) {
	const ok, bad, aborted = models.DeferredValidationInfraUnaffected, models.DeferredValidationInfraAffected, models.DeferredValidationInfraUndetermined
	window := func(n int, at map[int]models.DeferredValidationInfraImpact) []models.DeferredValidationInfraImpact {
		impacts := make([]models.DeferredValidationInfraImpact, n)
		for i := range impacts {
			impacts[i] = ok
			if impact, set := at[i+1]; set {
				impacts[i] = impact
			}
		}
		return impacts
	}
	type at = map[int]models.DeferredValidationInfraImpact
	for _, tc := range []struct {
		name     string
		impacts  []models.DeferredValidationInfraImpact
		drop     int
		affected int
		of       int
		want     TargetStatus
	}{
		{"39 clean batches", window(39, nil), 0, 0, 39, TargetPending},
		{"39 with many affected", window(39, at{1: bad, 2: bad, 3: bad}), 0, 3, 39, TargetPending},
		{"40 clean", window(40, nil), 0, 0, 40, TargetMet},
		{"40 with one affected", window(40, at{7: bad}), 0, 1, 40, TargetMet},
		{"40 with two affected", window(40, at{7: bad, 9: bad}), 0, 2, 40, TargetMissed},
		{"one affected and one aborted", window(40, at{7: bad, 9: aborted}), 0, 1, 40, TargetUndetermined},
		{"one aborted", window(40, at{9: aborted}), 0, 0, 40, TargetMet},
		{"the 41st oldest is outside", window(41, at{1: bad, 2: bad}), 0, 1, 40, TargetMet},
		{"a lost batch ends the window", window(50, nil), 20, 0, 30, TargetPending},
		{"the newest batch is lost", window(41, nil), 41, 0, 0, TargetPending},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := batchesOf(tc.impacts...)
			if tc.drop > 0 {
				ledger := state.Goal.Integration.DeferredValidation
				ledger.PrunedBatches = append(ledger.PrunedBatches[:tc.drop-1:tc.drop-1], ledger.PrunedBatches[tc.drop:]...)
			}
			target := targetNamed(t, Build(Input{State: state}), TargetInfrastructure)
			wantCount(t, "observed", target.Observed, tc.affected, tc.of)
			if target.Status != tc.want {
				t.Errorf("status = %s (%s), want %s", target.Status, target.Reason, tc.want)
			}
		})
	}
}

func TestCostIsCompleteOnlyWhenEveryKnownTurnIsPriced(t *testing.T) {
	price := 1.5
	priced := usage.Record{Provider: "p", Role: "coder", Provenance: usage.ProvenanceTerminalAuthoritative, CostUSD: &price}
	unknown := usage.Record{Provider: "p", Role: "coder", Provenance: usage.ProvenanceUnknown, CostUSD: &price}
	prompts := func(n int) *PromptCheck { return &PromptCheck{Saved: n, Roles: map[string]*PromptRole{}} }
	for _, tc := range []struct {
		name      string
		records   []usage.Record
		malformed int
		prompts   *PromptCheck
		want      Coverage
		turns     int
	}{
		{"all priced", []usage.Record{priced, priced}, 0, prompts(2), CoverageComplete, 2},
		{"an unknown record", []usage.Record{priced, unknown}, 0, nil, CoveragePartial, 2},
		{"a malformed line", []usage.Record{priced}, 1, nil, CoveragePartial, 2},
		{"a prompt without a record", []usage.Record{priced}, 0, prompts(3), CoveragePartial, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cost := Build(Input{State: runOf(1), Prompts: tc.prompts, Usage: &UsageInput{Records: tc.records, Stats: usage.LoadStats{MalformedLines: tc.malformed}}}).Usage.Cost
			if cost.Coverage != tc.want || cost.Eligible != tc.turns {
				t.Errorf("cost = %+v, want %s over %d turns", cost, tc.want, tc.turns)
			}
			if want := 1.5 * float64(cost.Observed); *cost.USD != want {
				t.Errorf("cost = %v, want %v: an unknown record's price is not authoritative", *cost.USD, want)
			}
		})
	}
	unpriced := Build(Input{State: runOf(1), Usage: &UsageInput{Records: []usage.Record{unknown}}}).Usage.Cost
	if unpriced.USD != nil || unpriced.Basis != BasisUnavailable {
		t.Errorf("cost without a price = %+v, want unavailable rather than 0", unpriced)
	}
}

func TestMalformedPrompts(t *testing.T) {
	state := runOf(1, models.Task{ID: "a", Validation: []string{"one", "two", "three"}}, models.Task{ID: "b", Validation: []string{"only"}})
	coder := usage.Record{Role: "coder"}
	reviewer := usage.Record{Role: "code-reviewer"}
	const withInput = "TASK\n\nCANONICAL VALIDATION:\nguidance.\nRUNTIME INPUTS: guidance.\n- principals: reusable, used by 1 command(s)\n\n"
	good, joined := promptWith("- one\n- two\n- three"), promptWith("- one- two- three")
	for _, tc := range []struct {
		name      string
		coder     []string
		reviewer  []string
		usage     *UsageInput
		malformed int
		of        int
		want      TargetStatus
	}{
		{"all listed", []string{good, promptWith("- only")}, []string{good}, &UsageInput{Records: []usage.Record{coder, coder, reviewer}}, 0, 3, TargetMet},
		{"joined", []string{good}, []string{joined}, &UsageInput{Records: []usage.Record{coder, reviewer}}, 1, 2, TargetMissed},
		{"partly joined", []string{promptWith("- one\n- two- three")}, nil, nil, 1, 1, TargetMissed},
		{"one bad block of two", []string{good + joined}, nil, nil, 1, 1, TargetMissed},
		{"unrecognized commands", []string{promptWith("- four")}, nil, &UsageInput{Records: []usage.Record{coder}}, 0, 1, TargetUndetermined},
		{"an extra command", []string{promptWith("- one\n- two\n- three\n- four")}, nil, &UsageInput{Records: []usage.Record{coder}}, 0, 1, TargetUndetermined},
		{"a list in the guidance", []string{withInput + "- one\n- two\n- three\n"}, nil, &UsageInput{Records: []usage.Record{coder}}, 0, 1, TargetMet},
		{"joined after a list in the guidance", []string{withInput + "- one- two- three\n"}, nil, &UsageInput{Records: []usage.Record{coder}}, 1, 1, TargetMissed},
		{"a longer command is not the listed one", []string{promptWith("- only --fast")}, nil, &UsageInput{Records: []usage.Record{coder}}, 0, 1, TargetUndetermined},
		{"a coder prompt is missing", []string{good}, []string{good, good, good}, &UsageInput{Records: []usage.Record{coder, coder, reviewer}}, 0, 4, TargetUndetermined},
		{"no usage to check against", []string{good}, nil, nil, 0, 1, TargetUndetermined},
		{"no prompt has a block", []string{"nothing"}, nil, &UsageInput{Records: []usage.Record{coder}}, 0, 0, TargetUndetermined},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check := NewPromptCheck(state)
			for _, text := range tc.coder {
				check.Add("coder-1", text)
			}
			for _, text := range tc.reviewer {
				check.Add("code-reviewer-2", text)
			}
			report := Build(Input{State: state, Prompts: check, Usage: tc.usage})
			wantCount(t, "malformed", report.Prompts.Malformed, tc.malformed, tc.of)
			if target := targetNamed(t, report, TargetMalformedPrompts); target.Status != tc.want {
				t.Errorf("target = %s (%s), want %s", target.Status, target.Reason, tc.want)
			}
		})
	}
	wantNoCount(t, "without prompts", Build(Input{State: state}).Prompts.Malformed)
}

func TestPromptAgent(t *testing.T) {
	if agent, ok := PromptAgent("code-reviewer-1-20261222-203818.txt"); !ok || agent != "code-reviewer-1" || roleOf(agent) != "code-reviewer" {
		t.Errorf("agent = %q, %t", agent, ok)
	}
	for _, name := range []string{".blobs", "notes.txt", "coder-1-20261222-203818.txt.tmp"} {
		if agent, ok := PromptAgent(name); ok {
			t.Errorf("%s read as a prompt of %q", name, agent)
		}
	}
}

// GIVEN the full PI1a inputs, WHEN one is absent, THEN only the sections that
// rest on it change.
func TestEachMissingInputTakesOnlyItsOwnFigures(t *testing.T) {
	full := Build(pi1aInput(t))
	for name, tc := range map[string]struct {
		remove  func(*Input)
		changes string
	}{
		"usage":        {func(in *Input) { in.Usage = nil }, "Usage Prompts Targets Cited"},
		"prompts":      {func(in *Input) { in.Prompts = nil }, "Prompts Targets Cited Usage"},
		"alerts":       {func(in *Input) { in.Alerts, in.AlertsRead = nil, false }, "Validation"},
		"observations": {func(in *Input) { in.Observations = nil }, "Checkpoints Interventions Targets Cited"},
		"ledger":       {func(in *Input) { in.State.Goal.Integration.DeferredValidation = nil }, "Validation Interventions Safeguards Targets Cited Outcome"},
	} {
		t.Run(name, func(t *testing.T) {
			in := pi1aInput(t)
			tc.remove(&in)
			got, want := reflect.ValueOf(Build(in)), reflect.ValueOf(full)
			changed := 0
			for i := range want.NumField() {
				field := want.Type().Field(i).Name
				if reflect.DeepEqual(got.Field(i).Interface(), want.Field(i).Interface()) {
					continue
				}
				changed++
				if !strings.Contains(" "+tc.changes+" ", " "+field+" ") {
					t.Errorf("%s changed without %s", field, name)
				}
			}
			if changed == 0 {
				t.Error("nothing changed: the input is not used")
			}
		})
	}
}

func TestStageOf(t *testing.T) {
	for reason, want := range map[string]struct {
		stage    InfraStage
		timedOut bool
	}{
		"prepare batch worktree: timed out after 5m0s: signal: killed": {StagePreparation, true},
		"prepare batch worktree: exit status 1":                        {StagePreparation, false},
		"setup: timed out after 5m0s: signal: killed":                  {StageSetup, true},
		"something else timed out after 5m0s":                          {StageOther, false},
		"":                                                             {StageOther, false},
	} {
		if stage, timedOut := StageOf(reason); stage != want.stage || timedOut != want.timedOut {
			t.Errorf("StageOf(%q) = %s, %t, want %s, %t", reason, stage, timedOut, want.stage, want.timedOut)
		}
	}
}
