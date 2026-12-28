package runreport

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/usage"
	"gopkg.in/yaml.v3"
)

// pi1aInput loads the projection of the PI1a run: 212 tasks and the 20 batches
// its ledger retained, with synthetic ids, commands and files.
func pi1aInput(t *testing.T) Input {
	t.Helper()
	read := func(name string) []byte {
		data, err := os.ReadFile(filepath.Join("testdata", "pi1a", name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	in := Input{
		State: &models.State{}, AlertsRead: true, Alerts: strings.Split(string(read("alerts.log")), "\n"),
		Terminals: []models.TaskStatus{"INTEGRATION_ANALYSIS_CLEAN", "SLICE_INTEGRATION_ANALYSIS_CLEAN"},
	}
	if err := yaml.Unmarshal(read("state.yaml"), in.State); err != nil {
		t.Fatal(err)
	}
	var err error
	if in.Observations, err = ParseObservations(read("observations.yaml"), RunID(in.State)); err != nil {
		t.Fatal(err)
	}

	var turns struct {
		Records []struct {
			Provider, Role string
			Provenance     usage.Provenance
			Priced         bool
			Count          int
		}
		Prompts []struct {
			Role                  string
			Saved, Joined, Listed int
		}
	}
	if err := yaml.Unmarshal(read("turns.yaml"), &turns); err != nil {
		t.Fatal(err)
	}
	in.Usage = &UsageInput{}
	cent := 0.01
	for _, row := range turns.Records {
		for range row.Count {
			record := usage.Record{Provider: row.Provider, Role: row.Role, Provenance: row.Provenance, OutputTokens: 1}
			if row.Priced {
				record.CostUSD = &cent
			}
			in.Usage.Records = append(in.Usage.Records, record)
		}
	}
	in.Prompts = NewPromptCheck(in.State)
	var several, single []string
	for _, task := range in.State.Tasks {
		switch n := len(task.Validation); {
		case n == 1:
			single = task.Validation
		case n > 1:
			several = task.Validation
		}
	}
	for _, row := range turns.Prompts {
		for i := range row.Saved {
			text := "no block"
			switch {
			case i < row.Joined:
				text = promptWith("- " + strings.Join(several, "- "))
			case i < row.Joined+row.Listed:
				text = promptWith("- " + single[0])
			}
			in.Prompts.Add(row.Role+"-1", text)
		}
	}
	return in
}

func promptWith(commands string) string {
	return "TASK\n\nCANONICAL VALIDATION:\nguidance.\n\n" + commands + "\n\nSCOPE:\nx\n"
}

func wantCount(t *testing.T, name string, got Count, value, of int) {
	t.Helper()
	if got.Value == nil {
		t.Errorf("%s is unavailable (%s), want %d", name, got.Note, value)
		return
	}
	gotOf := -1
	if got.Of != nil {
		gotOf = *got.Of
	}
	if *got.Value != value || gotOf != of {
		t.Errorf("%s = %d of %d, want %d of %d", name, *got.Value, gotOf, value, of)
	}
}

func wantNoCount(t *testing.T, name string, got Count) {
	t.Helper()
	if got.Value != nil || got.Basis != BasisUnavailable {
		t.Errorf("%s = %+v, want unavailable", name, got)
	}
}

func targetNamed(t *testing.T, report Report, name string) Target {
	t.Helper()
	for _, target := range report.Targets {
		if target.Name == name {
			return target
		}
	}
	t.Fatalf("no target %s", name)
	return Target{}
}

// GIVEN the PI1a records, WHEN they are replayed, THEN the report reconciles
// with the figures counted by hand in the retrospective and keeps the goal
// incomplete.
func TestReplayReconcilesPI1a(t *testing.T) {
	in := pi1aInput(t)
	if unknown := UnknownInterventionRefs(in); len(unknown) != 0 {
		t.Fatalf("unknown refs: %v", unknown)
	}
	report := Build(in)

	if report.Outcome.Complete || report.Outcome.GoalStatus != "IN_PROGRESS" || report.Outcome.Milestones.GoalCompleted != nil {
		t.Errorf("outcome = %+v, want an incomplete goal", report.Outcome)
	}
	wantCount(t, "tasks", report.Outcome.Tasks, 212, -1)
	wantCount(t, "rejections", report.Outcome.Rejections, 176, -1)
	wantCount(t, "blocks", report.Outcome.Blocks, 40, -1)
	wantCount(t, "first pass", report.Reviews.FirstPass, 81, 209)
	wantCount(t, "checkpoint lapses", report.Checkpoints.Lapses, 4, 383)
	wantCount(t, "checkpoint violations", report.Checkpoints.Violations, 5, -1)
	wantCount(t, "malformed prompts", report.Prompts.Malformed, 269, 285)
	wantCount(t, "proofs", report.Safeguards.Proofs, 76, 76)
	if got := time.Duration(*report.Time.PostImplementation.MS) * time.Millisecond; got.Truncate(time.Minute) != 49*time.Hour+time.Minute {
		t.Errorf("post-implementation = %s, want 49h1m", got)
	}
	// 383 submissions, five claims given back and three second reviews.
	if queue := queueNamed(t, report, PhaseReviewQueue); queue.Observed != 251 || queue.Eligible != 391 {
		t.Errorf("review queue = %+v, want 251 of 391 measured", queue)
	}
	if causes := report.Reviews.Causes; causes.Classified != 12 || causes.Unclassified != 164 {
		t.Errorf("causes = %+v, want 12 classified and 164 not", causes)
	}
	if rounds := report.Reviews.Rounds; rounds.Observed != 169 || rounds.Eligible != 176 {
		t.Errorf("parsed rejections = %d of %d, want 169 of 176", rounds.Observed, rounds.Eligible)
	}

	batches := report.Validation.Batches
	if batches.Observed != 20 || batches.Eligible != 43 || batches.FirstID != 24 || batches.Lost != 23 || fmt.Sprint(batches.LostIDs) != "[{1 23}]" {
		t.Errorf("batches = %+v, want 20 of 43 from 24 on", batches)
	}
	for status, want := range map[string]int{"passed": 4, "failed": 4, "infra_failed": 11, "aborted": 1} {
		if batches.ByStatus[status] != want {
			t.Errorf("%s batches = %d, want %d", status, batches.ByStatus[status], want)
		}
	}
	wantCount(t, "affected batches", batches.Affected, 15, 20)
	if batches.Undetermined != 1 || batches.InfraStages[StageSetup] != 1 {
		t.Errorf("batches = %+v, want 1 undetermined and 1 setup failure", batches)
	}
	wantCount(t, "preparation timeouts", batches.PreparationTimeouts, 10, 11)
	wantCount(t, "alerted failures", report.Validation.Alerts.Failures, 15, -1)
	if alerts := report.Validation.Alerts; alerts.Lines != 29 || fmt.Sprint(alerts.UnrecordedBatches) != "[7 11 17 21]" {
		t.Errorf("alerts = %+v, want 29 lines naming batches 7, 11, 17 and 21 beyond the record", alerts)
	}

	if len(report.Cited) != 12 {
		t.Errorf("%d cited values, want 12", len(report.Cited))
	}
	for _, cited := range report.Cited {
		if cited.Basis != BasisCited || cited.Result != citedAgrees {
			t.Errorf("cited %s (batch %d) = %+v, want it to agree", cited.Measure, cited.Batch, cited)
		}
	}
	if usage := report.Usage; usage.Cost.Observed != 264 || usage.Cost.Eligible != 720 || usage.Cost.Coverage != CoveragePartial || usage.Observed != 717 {
		t.Errorf("usage = %+v, want 717 authoritative and 264 priced of 720 turns", usage)
	}
	populations := report.Interventions.Populations
	if len(populations) != 2 {
		t.Fatalf("populations = %+v, want decisions and batch control", populations)
	}
	if got := populations[0]; got.Population != PopulationDecisions || !got.Established || got.Routine != 35 || got.Count != 77 {
		t.Errorf("decisions = %+v, want an established 35 routine of 77", got)
	}
	if got := populations[1]; got.Population != PopulationBatchControl || got.Established || got.Routine != 5 || got.Count != 5 {
		t.Errorf("batch control = %+v, want a provisional 5 of 5", got)
	}
	if report.Interventions.Total != 82 || *report.Interventions.JournalCostEntries != 194 {
		t.Errorf("interventions = %d, want 82 beside 194 journal entries", report.Interventions.Total)
	}
	for name, want := range map[string]TargetStatus{
		TargetCheckpointOrder: TargetMissed, TargetMalformedPrompts: TargetMissed, TargetVersionDrift: TargetMissed,
		TargetFalseCompletion: TargetMissed, TargetInfrastructure: TargetPending, TargetRoutineInterventions: TargetUnavailable,
	} {
		if target := targetNamed(t, report, name); target.Status != want {
			t.Errorf("target %s = %s, want %s", name, target.Status, want)
		}
	}
	if report.Safeguards.FinalReview.State != SafeguardUnverified || report.Safeguards.FullValidation.State != SafeguardHeld {
		t.Errorf("safeguards = %+v", report.Safeguards)
	}
	wantPathToCoverElapsed(t, report)
}

// Committed run projections must not count toward the 40-batch target, and
// their run id is what keeps them out.
func TestFixturesAreNotComparableEvidence(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("testdata", "*", "state.yaml"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("fixtures = %v, %v", paths, err)
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		state := &models.State{}
		if err := yaml.Unmarshal(data, state); err != nil {
			t.Fatal(err)
		}
		report := Build(Input{State: state})
		target := targetNamed(t, report, TargetInfrastructure)
		if !report.Fixture || target.Status != TargetPending {
			t.Errorf("%s: fixture = %t, target = %+v", path, report.Fixture, target)
		}
		wantCount(t, path, target.Observed, 0, 0)

		// The same batches of a run that is not a fixture do count.
		state.Extra["run"] = map[string]any{"id": "run-1"}
		wantCount(t, path+" as a run", targetNamed(t, Build(Input{State: state}), TargetInfrastructure).Observed, 15, 20)
	}
}

func wantPathToCoverElapsed(t *testing.T, report Report) {
	t.Helper()
	unattributed := *report.Time.CriticalPath.UnattributedMS
	total := unattributed
	for _, ms := range report.Time.CriticalPath.PhasesMS {
		total += ms
	}
	if total != *report.Time.Elapsed.MS || unattributed < 0 {
		t.Errorf("critical path covers %d ms (%d unattributed), want exactly %d", total, unattributed, *report.Time.Elapsed.MS)
	}
}
