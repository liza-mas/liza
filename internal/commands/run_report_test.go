package commands

import (
	"crypto/sha256"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/runreport"
	"github.com/liza-mas/liza/internal/testhelpers"
	"github.com/liza-mas/liza/internal/usage"
)

const runReportFixture = "../runreport/testdata/pi1a"

// archivedRun lays the PI1a projection out as an archived run: a directory
// that is not a Git repository and holds only the runtime directory.
func archivedRun(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	testhelpers.SetupPipelineConfig(t, root)
	runtimeDir := paths.New(root).LizaDir()
	for _, name := range []string{"state.yaml", "alerts.log"} {
		data, err := os.ReadFile(filepath.Join(runReportFixture, name))
		if err != nil {
			t.Fatal(err)
		}
		writeRunFile(t, filepath.Join(runtimeDir, name), string(data))
	}
	writeRunFile(t, filepath.Join(runtimeDir, "agent-prompts", "coder-1-20010101-000000.txt"), "\nCANONICAL VALIDATION:\nx\n\n- unknown\n")
	writeRunFile(t, filepath.Join(runtimeDir, "agent-prompts", ".blobs", "x"), "ignored")
	price := 0.5
	if err := usage.Append(root, usage.Record{AgentID: "coder-1", Role: "coder", Provider: "p", StartedAt: time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC),
		OutputTokens: 1, Provenance: usage.ProvenanceTerminalAuthoritative, CostUSD: &price}); err != nil {
		t.Fatal(err)
	}
	return root
}

func writeRunFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func runReport(t *testing.T, opts RunReportOptions) runreport.Report {
	t.Helper()
	opts.Internal = true
	result, err := RunReportCommand(opts)
	if err != nil {
		t.Fatal(err)
	}
	return result.(runreport.Report)
}

func treeDigest(t *testing.T, root string) map[string][32]byte {
	t.Helper()
	files := map[string][32]byte{}
	if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			files[path] = [32]byte{}
			return err
		}
		data, err := os.ReadFile(path)
		files[path] = sha256.Sum256(data)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return files
}

func TestRunReportReadsAnArchivedRunWithoutTouchingIt(t *testing.T) {
	root := archivedRun(t)
	before := treeDigest(t, root)
	opts := RunReportOptions{RunRoot: root, Observations: filepath.Join(runReportFixture, "observations.yaml")}
	report := runReport(t, opts)
	if *report.Outcome.Tasks.Value != 212 || *report.Outcome.Rejections.Value != 176 || *report.Outcome.Blocks.Value != 40 || report.Outcome.Complete {
		t.Errorf("outcome = %+v, want 212 tasks, 176 rejections, 40 blocks and an incomplete goal", report.Outcome)
	}
	// The pipeline names the analysis states terminal; without it the path is shorter.
	if merge := report.Queues[4]; merge.Coverage != runreport.CoverageComplete {
		t.Errorf("merge wait = %+v, want complete coverage", merge)
	}
	if *report.Usage.Cost.USD != 0.5 || report.Prompts.Unrecognized != 1 || report.Validation.Alerts.Lines != 29 {
		t.Errorf("usage %+v, prompts %+v, alerts %+v: an input was not loaded", report.Usage.Cost, report.Prompts, report.Validation.Alerts)
	}
	for _, format := range []string{"", "table", "json", "yaml"} {
		opts.Format = format
		if text, err := RunReportCommand(opts); err != nil || !strings.Contains(text.(string), "infra_failed") {
			t.Errorf("format %q: %v", format, err)
		}
	}
	if after := treeDigest(t, root); !reflect.DeepEqual(before, after) {
		t.Error("the report changed the run's files")
	}
}

func TestRunReportSurvivesEachMissingDirectory(t *testing.T) {
	for name, tc := range map[string]struct {
		remove string
		lost   func(runreport.Report) *int
	}{
		"usage":         {"usage", func(r runreport.Report) *int { return usdSet(r.Usage.Cost.USD) }},
		"saved prompts": {"agent-prompts", func(r runreport.Report) *int { return r.Prompts.Malformed.Value }},
		"alerts log":    {"alerts.log", func(r runreport.Report) *int { return r.Validation.Alerts.Failures.Value }},
	} {
		t.Run(name, func(t *testing.T) {
			root := archivedRun(t)
			if tc.lost(runReport(t, RunReportOptions{RunRoot: root})) == nil {
				t.Fatal("the figure is unavailable before the removal")
			}
			if err := os.RemoveAll(filepath.Join(paths.New(root).LizaDir(), tc.remove)); err != nil {
				t.Fatal(err)
			}
			report := runReport(t, RunReportOptions{RunRoot: root})
			if got := tc.lost(report); got != nil {
				t.Errorf("figure = %d, want unavailable", *got)
			}
			if *report.Outcome.Rejections.Value != 176 || *report.Validation.Batches.Affected.Value != 15 {
				t.Error("figures that do not rest on it changed")
			}
			named := false
			for _, missing := range report.Missing {
				named = named || strings.Contains(missing.Input, name) && missing.Reason == "absent"
			}
			if !named {
				t.Errorf("missing = %+v, want the %s named absent", report.Missing, name)
			}
		})
	}
}

func usdSet(usd *float64) *int {
	if usd == nil {
		return nil
	}
	return new(int)
}

// strictRun is a run with one merged task whose receipt is inline.
func strictRun(t *testing.T) (root, statePath string) {
	t.Helper()
	root = t.TempDir()
	testhelpers.SetupTestGitRepo(t, root)
	statePath, _ = testhelpers.SetupLizaDir(t, root)
	testhelpers.SetupPipelineConfig(t, root)
	state := testhelpers.CreateValidState()
	state.Extra = map[string]any{"run": map[string]any{"id": "run-1"}}
	task := testhelpers.BuildTaskByStatus("strict", models.TaskStatusMerged, time.Now().UTC())
	task.AcceptanceSource = &models.AcceptanceSource{Ref: "plan.md#x", Commit: strings.Repeat("a", 40), Blob: strings.Repeat("b", 40), ParentTask: "p", ParentReviewCommit: strings.Repeat("c", 40)}
	task.AcceptanceReceipt = &models.AcceptanceReceipt{Version: 1, ReviewCommit: strings.Repeat("d", 40), Source: *task.AcceptanceSource}
	state.Tasks = []models.Task{task}
	testhelpers.WriteInitialState(t, statePath, state)
	return root, statePath
}

func TestRunReportReadsArchivedReceiptsLikeInlineOnes(t *testing.T) {
	root, statePath := strictRun(t)
	inline := runReport(t, RunReportOptions{RunRoot: root}).Safeguards
	if inline.ProofCoverage.State != runreport.SafeguardHeld {
		t.Fatalf("inline proof = %+v", inline.ProofCoverage)
	}
	if _, err := ops.ArchiveTerminalAcceptanceReceipts(root, nil, ops.DefaultArchiveLimit); err != nil {
		t.Fatal(err)
	}
	state, err := db.For(statePath).ReadSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if state.Tasks[0].AcceptanceReceipt != nil || len(state.Tasks[0].Archived) != 1 {
		t.Fatal("the receipt was not archived")
	}
	if archived := runReport(t, RunReportOptions{RunRoot: root}).Safeguards; !reflect.DeepEqual(archived, inline) {
		t.Errorf("archived = %+v, want the inline reading %+v", archived, inline)
	}

	if err := os.RemoveAll(paths.New(root).ArchiveDir()); err != nil {
		t.Fatal(err)
	}
	report := runReport(t, RunReportOptions{RunRoot: root})
	if report.Safeguards.ProofCoverage.State != runreport.SafeguardUnverified || *report.Outcome.Tasks.Value != 1 {
		t.Errorf("proof = %+v, want unverified with the rest of the report intact", report.Safeguards.ProofCoverage)
	}
	if report.Missing[0].Input != "acceptance receipt of strict" {
		t.Errorf("missing = %+v, want the receipt named", report.Missing)
	}
}

// A run as initialization publishes it has an id that a report shows and an
// observations file can name, before and after it is archived.
func TestRunReportIdentifiesAnOrdinaryRun(t *testing.T) {
	root := t.TempDir()
	statePath := paths.New(root).StatePath()
	if err := os.MkdirAll(filepath.Dir(statePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ops.PublishInitialState(statePath, ops.InitialStateInputs{Description: "goal", SpecRef: "spec.md", Branch: "integration", Timestamp: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)}); err != nil {
		t.Fatal(err)
	}
	id := runReport(t, RunReportOptions{RunRoot: root}).RunID
	if id == "" {
		t.Fatal("the run has no id")
	}
	archive := t.TempDir()
	if err := os.CopyFS(archive, os.DirFS(root)); err != nil {
		t.Fatal(err)
	}
	observations := filepath.Join(t.TempDir(), "observations.yaml")
	writeRunFile(t, observations, "version: 1\nrun_id: "+id+"\ncoverage: [{measure: false_completion, source: watcher}]\n")
	for _, dir := range []string{root, archive} {
		report := runReport(t, RunReportOptions{RunRoot: dir, Observations: observations})
		if report.RunID != id || report.Targets[4].Status != runreport.TargetMet {
			t.Errorf("run %q, target %+v, want run %q with its attested zero", report.RunID, report.Targets[4], id)
		}
	}
	writeRunFile(t, observations, "version: 1\nrun_id: "+id+"0\n")
	if _, err := RunReportCommand(RunReportOptions{RunRoot: root, Observations: observations}); err == nil || !strings.Contains(err.Error(), "is not this run's id") {
		t.Errorf("another run's observations: %v, want a refusal", err)
	}
}

func TestRunReportBaseline(t *testing.T) {
	root, _ := strictRun(t)
	baseline := archivedRun(t)
	report := runReport(t, RunReportOptions{RunRoot: root, BaselineRun: baseline, BaselineObservations: filepath.Join(runReportFixture, "observations.yaml")})
	if report.Comparison == nil || report.Comparison.BaselineRunID != "fixture-pi1a" || report.Comparison.Status != "not_comparable" {
		t.Errorf("comparison = %+v, want a run without the baseline's suites refused", report.Comparison)
	}
	unreadable := runReport(t, RunReportOptions{RunRoot: root, BaselineRun: t.TempDir()})
	if unreadable.Comparison.Status != "unavailable" || *unreadable.Outcome.Tasks.Value != 1 {
		t.Errorf("comparison = %+v, want the run reported without its baseline", unreadable.Comparison)
	}
}

func TestRunReportRefusesBadInput(t *testing.T) {
	root := archivedRun(t)
	observations, err := os.ReadFile(filepath.Join(runReportFixture, "observations.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	wrongRef := filepath.Join(t.TempDir(), "wrong.yaml")
	writeRunFile(t, wrongRef, strings.Replace(string(observations), "note:2001-01-01T00:18", "note:2001-01-01T00:19", 1))
	for name, tc := range map[string]struct {
		opts RunReportOptions
		want string
	}{
		"format":                 {RunReportOptions{RunRoot: root, Format: "value"}, "invalid format"},
		"baseline observations":  {RunReportOptions{RunRoot: root, BaselineObservations: "x"}, "--baseline-run"},
		"no state":               {RunReportOptions{RunRoot: t.TempDir()}, "failed to read state"},
		"no observations file":   {RunReportOptions{RunRoot: root, Observations: filepath.Join(root, "none.yaml")}, "observations"},
		"unknown intervention":   {RunReportOptions{RunRoot: root, Observations: wrongRef}, "no such intervention in this run: note:2001-01-01T00:19"},
		"observations elsewhere": {RunReportOptions{RunRoot: root, Observations: filepath.Join(runReportFixture, "turns.yaml")}, "observations"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := RunReportCommand(tc.opts); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want one naming %q", err, tc.want)
			}
		})
	}
}

func TestRunReportTextCarriesNoDefaultBrand(t *testing.T) {
	name, title, binary := brand.NameLower, brand.NameTitle, brand.BinaryName
	brand.NameLower, brand.NameTitle, brand.BinaryName = "acme", "Acme", "acme"
	t.Cleanup(func() { brand.NameLower, brand.NameTitle, brand.BinaryName = name, title, binary })
	root := archivedRun(t)
	text, err := RunReportCommand(RunReportOptions{RunRoot: root, Observations: filepath.Join(runReportFixture, "observations.yaml")})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(text.(string)), "liza") {
		t.Error("the report names the default brand")
	}
	for _, want := range []string{"11 of 20 (cited, log-analysis.md §6)", "fixture, not run evidence", "Goal INCOMPLETE", "35 routine of 77 (established)"} {
		if !strings.Contains(text.(string), want) {
			t.Errorf("the report does not say %q", want)
		}
	}
}
