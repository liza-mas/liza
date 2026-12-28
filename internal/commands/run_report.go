package commands

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/db"
	lizaerrors "github.com/liza-mas/liza/internal/errors"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/pipeline"
	"github.com/liza-mas/liza/internal/render"
	"github.com/liza-mas/liza/internal/runreport"
	"github.com/liza-mas/liza/internal/usage"
)

// RunReportOptions contains options for the run-report command.
type RunReportOptions struct {
	RunRoot              string // Directory holding the run's runtime directory
	Observations         string // Observations file, optional
	BaselineRun          string // Directory holding the baseline's runtime directory, optional
	BaselineObservations string // Baseline's observations file, optional
	Format               string // Output format: json, yaml or table
	Internal             bool   // If true, return the runreport.Report (not formatted string)
}

// Validate checks the options before any read.
func (opts *RunReportOptions) Validate() error {
	if opts.Format == "" {
		opts.Format = InspectFormatTable
	}
	if !slices.Contains([]string{InspectFormatTable, string(inspectFormatJSON), string(inspectFormatYAML)}, opts.Format) {
		return &lizaerrors.ValidationError{Message: fmt.Sprintf("invalid format: %s (must be table, json or yaml)", opts.Format)}
	}
	if opts.BaselineObservations != "" && opts.BaselineRun == "" {
		return &lizaerrors.ValidationError{Message: "--baseline-observations needs --baseline-run"}
	}
	return nil
}

// RunReportCommand reads one run's records, and a baseline's when asked, and
// reports on them. It mutates nothing and needs no Git repository, so it also
// reads an archived run. With Internal set it returns the runreport.Report;
// otherwise the rendered string.
func RunReportCommand(opts RunReportOptions) (any, error) {
	if err := opts.Validate(); err != nil {
		return nil, err
	}
	state, err := readRunState(opts.RunRoot)
	if err != nil {
		return nil, fmt.Errorf("failed to read state: %w", err)
	}
	report, err := buildRunReport(opts.RunRoot, opts.Observations, state)
	if err != nil {
		return nil, err
	}
	if opts.BaselineRun != "" {
		// The run's own figures stand without the baseline.
		if state, err := readRunState(opts.BaselineRun); err != nil {
			runreport.Compare(&report, nil, err.Error())
		} else {
			baseline, err := buildRunReport(opts.BaselineRun, opts.BaselineObservations, state)
			if err != nil {
				return nil, fmt.Errorf("baseline: %w", err)
			}
			runreport.Compare(&report, &baseline, "")
		}
	}
	if opts.Internal {
		return report, nil
	}
	if opts.Format != InspectFormatTable {
		return formatOutput(report, inspectFormat(opts.Format))
	}
	return renderRunReport(report), nil
}

func readRunState(root string) (*models.State, error) {
	return db.For(paths.New(root).StatePath()).ReadSnapshot()
}

func buildRunReport(root, observations string, state *models.State) (runreport.Report, error) {
	in := runreport.Input{State: state, Now: time.Now()}
	if observations != "" {
		data, err := os.ReadFile(observations)
		if err != nil {
			return runreport.Report{}, fmt.Errorf("observations: %w", err)
		}
		if in.Observations, err = runreport.ParseObservations(data, runreport.RunID(state)); err != nil {
			return runreport.Report{}, &lizaerrors.ValidationError{Message: err.Error()}
		}
	}
	loadRunInputs(root, &in)
	if unknown := runreport.UnknownInterventionRefs(in); len(unknown) > 0 {
		return runreport.Report{}, &lizaerrors.ValidationError{Message: "observations: no such intervention in this run: " + strings.Join(unknown, ", ")}
	}
	return runreport.Build(in), nil
}

// loadRunInputs reads each input on its own: one that is absent or unreadable
// is recorded as missing and takes only its own figures with it.
func loadRunInputs(root string, in *runreport.Input) {
	missing := func(input string, err error, affects string) {
		reason := err.Error()
		if errors.Is(err, fs.ErrNotExist) {
			reason = "absent"
		}
		in.Missing = append(in.Missing, runreport.Missing{Input: input, Reason: reason, Affects: affects})
	}
	runtimeDir := paths.New(root).LizaDir()

	if config, err := pipeline.LoadFrozen(root); err != nil {
		missing("pipeline configuration", err, "tasks in a terminal state only the pipeline defines count as unsettled")
	} else {
		resolver := pipeline.NewResolver(config)
		in.Terminals = resolver.SprintTerminalStates()
		for status, category := range resolver.StateCategories() {
			if category == pipeline.StateCategoryPartiallyApproved {
				in.PartlyApproved = append(in.PartlyApproved, status)
			}
		}
	}

	in.UnverifiableReceipts = map[string]string{}
	for i := range in.State.Tasks {
		// The snapshot is this command's own copy.
		task := &in.State.Tasks[i]
		if err := ops.HydrateArchivedFields(root, task); err != nil {
			in.UnverifiableReceipts[task.ID] = err.Error()
			missing("acceptance receipt of "+task.ID, err, "proof coverage")
		}
	}

	if records, stats, err := usage.Load(root, time.Time{}, time.Time{}); err != nil {
		missing("usage store", err, "tokens, cost and prompt coverage")
	} else if !stats.Available {
		missing("usage store", fs.ErrNotExist, "tokens, cost and prompt coverage")
	} else {
		in.Usage = &runreport.UsageInput{Records: records, Stats: stats}
	}

	if err := loadRunPrompts(filepath.Join(runtimeDir, paths.AgentPromptsDirName), in); err != nil {
		missing("saved prompts", err, "malformed canonical validation blocks")
	}

	if data, err := os.ReadFile(filepath.Join(runtimeDir, paths.AlertsLogFileName)); err != nil {
		missing("alerts log", err, "the alert cross-check")
	} else {
		in.AlertsRead, in.Alerts = true, strings.Split(string(data), "\n")
	}

	validated := in.State.Goal.Integration != nil && in.State.Goal.Integration.DeferredValidation.HighestBatchID() > 0
	if _, err := os.Stat(filepath.Join(runtimeDir, deferredValidationRunnerDir)); err != nil && validated {
		missing("deferred-validation runner directory", err, "nothing: batch figures come from the state")
	}
	if in.Observations == nil {
		in.Missing = append(in.Missing, runreport.Missing{Input: "observations file", Reason: "not given",
			Affects: "writes before a checkpoint, version drift, false completion signals, cited values and the class of free-text interventions"})
	}
}

// deferredValidationRunnerDir holds the batch runner's working files.
const deferredValidationRunnerDir = "deferred-validation"

func loadRunPrompts(dir string, in *runreport.Input) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	check := runreport.NewPromptCheck(in.State)
	for _, entry := range entries {
		agent, ok := runreport.PromptAgent(entry.Name())
		if !ok || entry.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return err
		}
		check.Add(agent, string(data))
	}
	in.Prompts = check
	return nil
}

const reportUnavailable = "unavailable"

func reportMS(ms *int64) string {
	if ms == nil {
		return reportUnavailable
	}
	if *ms > 0 && *ms < 1000 {
		return "<1s"
	}
	return render.FormatDuration(time.Duration(*ms) * time.Millisecond)
}

func reportTime(at *time.Time) string {
	if at == nil {
		return "-"
	}
	return at.UTC().Format(time.RFC3339)
}

func reportCount(c runreport.Count) string {
	switch {
	case c.Value == nil:
		return reportUnavailable
	case c.Of == nil:
		return strconv.Itoa(*c.Value)
	default:
		return fmt.Sprintf("%d of %d", *c.Value, *c.Of)
	}
}

func reportEvidence(e runreport.Evidence) (basis, coverage string) {
	coverage = string(e.Coverage)
	if e.Coverage != runreport.CoverageComplete && e.Eligible > 0 {
		coverage = fmt.Sprintf("%s (%d of %d)", e.Coverage, e.Observed, e.Eligible)
	}
	basis = string(e.Basis)
	if e.Source != "" {
		basis += ", " + e.Source
	}
	return basis, coverage
}

// reportTable collects the rows of one section.
type reportTable struct {
	headers []string
	rows    [][]string
}

func (t *reportTable) add(cells ...string) { t.rows = append(t.rows, cells) }

func (t *reportTable) figure(name, value string, e runreport.Evidence) {
	basis, coverage := reportEvidence(e)
	t.add(name, value, basis, coverage, e.Note)
}

func figures() *reportTable {
	return &reportTable{headers: []string{"FIGURE", "VALUE", "BASIS", "COVERAGE", "NOTE"}}
}

func reportTally[K ~string](counts map[K]int) string {
	keys := make([]string, 0, len(counts))
	for key := range counts {
		keys = append(keys, string(key))
	}
	slices.Sort(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%s %d", key, counts[K(key)]))
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, ", ")
}

// reportPage is the text report as it is written.
type reportPage struct{ strings.Builder }

func (p *reportPage) section(title string, table *reportTable) {
	if len(table.rows) == 0 {
		return
	}
	fmt.Fprintf(p, "\n%s\n%s\n", title, render.FormatTable(table.headers, table.rows))
}

func renderRunReport(r runreport.Report) string {
	var page reportPage
	page.outcome(r)
	page.targets(r)
	page.mainFigures(r)
	page.times(r)
	page.reviews(r)
	page.validation(r)
	page.interventions(r)
	page.closing(r)
	return page.String()
}

func (p *reportPage) outcome(r runreport.Report) {
	kind := ""
	if r.Fixture {
		kind = " (fixture, not run evidence)"
	}
	fmt.Fprintf(p, "Run %s%s: %s .. %s\n", r.RunID, kind, reportTime(r.Start), reportTime(r.End))
	goal := "INCOMPLETE"
	if r.Outcome.Complete {
		goal = "COMPLETE"
	}
	fmt.Fprintf(p, "Goal %s (%s), mode %s, sprint %s, integration closure %s, last deep review %s\n", goal, r.Outcome.GoalStatus,
		orDash(r.Outcome.Mode), orDash(r.Outcome.Sprint), orDash(r.Outcome.Closure), orDash(r.Outcome.DeepReview))
	fmt.Fprintf(p, "Tasks by status: %s\n", reportTally(r.Outcome.ByStatus))
}

func (p *reportPage) targets(r runreport.Report) {
	targets := &reportTable{headers: []string{"TARGET", "GOAL", "OBSERVED", "STATUS", "BASELINE", "REASON"}}
	for _, target := range r.Targets {
		baselines := make([]string, 0, len(target.Baseline))
		for _, b := range target.Baseline {
			value := strconv.Itoa(b.Value)
			if b.Of != nil {
				value = fmt.Sprintf("%d of %d", b.Value, *b.Of)
			}
			baselines = append(baselines, fmt.Sprintf("%s (%s, %s)", value, b.Basis, b.Source))
		}
		targets.add(target.Name, target.Goal, reportCount(target.Observed), string(target.Status), orDash(strings.Join(baselines, "; ")), target.Reason)
	}
	p.section("Targets", targets)
	if c := r.Comparison; c != nil {
		fmt.Fprintf(p, "\nAgainst baseline %s: %s\n", orDash(c.BaselineRunID), c.Status)
		if c.BaselineRunID != "" {
			fmt.Fprintf(p, "final review %s, full validation %s, proof coverage %s\n", c.FinalReview, c.FullValidation, c.ProofCoverage)
		}
		if c.Reason != "" {
			fmt.Fprintf(p, "%s\n", c.Reason)
		}
	}
}

func (p *reportPage) mainFigures(r runreport.Report) {
	main := figures()
	main.figure("tasks", reportCount(r.Outcome.Tasks), r.Outcome.Tasks.Evidence)
	main.figure("rejections", reportCount(r.Outcome.Rejections), r.Outcome.Rejections.Evidence)
	main.figure("blocks", reportCount(r.Outcome.Blocks), r.Outcome.Blocks.Evidence)
	main.figure("elapsed", reportMS(r.Time.Elapsed.MS), r.Time.Elapsed.Evidence)
	main.figure("post-implementation", reportMS(r.Time.PostImplementation.MS), r.Time.PostImplementation.Evidence)
	main.figure("first-pass approval", reportCount(r.Reviews.FirstPass), r.Reviews.FirstPass.Evidence)
	main.figure("submissions without a checkpoint", reportCount(r.Checkpoints.Lapses), r.Checkpoints.Lapses.Evidence)
	main.figure("writes before the checkpoint", reportCount(r.Checkpoints.Violations), r.Checkpoints.Violations.Evidence)
	main.figure("malformed validation blocks", reportCount(r.Prompts.Malformed), r.Prompts.Malformed.Evidence)
	main.figure("provider tokens", reportTokens(r.Usage.Tokens), r.Usage.Evidence)
	cost := reportUnavailable
	if r.Usage.Cost.USD != nil {
		cost = fmt.Sprintf("$%.2f", *r.Usage.Cost.USD)
	}
	main.figure("priced cost", cost, r.Usage.Cost.Evidence)
	p.section("Figures", main)
}

func (p *reportPage) times(r runreport.Report) {
	milestones := r.Outcome.Milestones
	p.section("Milestones", &reportTable{headers: []string{"MILESTONE", "AT"}, rows: [][]string{
		{"implementation settled", reportTime(milestones.ImplementationSettled)},
		{"last task terminal", reportTime(milestones.LastTaskTerminal)},
		{"last passing batch", reportTime(milestones.LastPassingBatch)},
		{"last final review", reportTime(milestones.LastFinalReview)},
		{"goal completed", reportTime(milestones.GoalCompleted)},
	}})

	path := &reportTable{headers: []string{"PHASE", "TIME"}}
	for _, phase := range runreport.Phases() {
		if ms := r.Time.CriticalPath.PhasesMS[phase]; r.Time.CriticalPath.UnattributedMS != nil {
			path.add(string(phase), reportMS(&ms))
		}
	}
	path.add("unattributed", reportMS(r.Time.CriticalPath.UnattributedMS))
	p.section(fmt.Sprintf("Critical path (reconstructed, %d tasks, %d inferred links)", len(r.Time.CriticalPath.Tasks), r.Time.CriticalPath.InferredEdges), path)

	queues := &reportTable{headers: []string{"WAIT", "MEDIAN", "P95", "WALL CLOCK", "COVERAGE", "NOTE"}}
	addDurations := func(name string, d runreport.Durations) {
		_, coverage := reportEvidence(d.Evidence)
		if d.MedianMS == nil && d.Basis == runreport.BasisComputed {
			queues.add(name, "none", "none", "none", coverage, d.Note)
			return
		}
		queues.add(name, reportMS(d.MedianMS), reportMS(d.P95MS), reportMS(d.WallClockMS), coverage, d.Note)
	}
	for _, queue := range r.Queues {
		addDurations(queue.Name, queue.Durations)
	}
	addDurations("command start delay", r.Validation.StartDelay)
	addDurations("command duration", r.Validation.Duration)
	p.section("Waits and durations", queues)
}

func (p *reportPage) reviews(r runreport.Report) {
	rounds := &reportTable{headers: []string{"ROUND", "REJECTIONS", "BLOCKERS", "NEW FILE", "CITED FILE", "NO LOCATION", "UNPARSED"}}
	for _, round := range r.Reviews.Rounds.Rounds {
		rounds.add(strconv.Itoa(round.Round), strconv.Itoa(round.Rejections), strconv.Itoa(round.Blockers), strconv.Itoa(round.AtNewFile),
			strconv.Itoa(round.AtCitedFile), strconv.Itoa(round.WithoutPlace), strconv.Itoa(round.Unparsed))
	}
	p.section("Findings by review round", rounds)
	rolePairs := &reportTable{headers: []string{"ROLE PAIR", "REVIEWED", "FIRST PASS", "REJECTIONS"}}
	for _, role := range r.Reviews.ByRole {
		rolePairs.add(role.RolePair, strconv.Itoa(role.Reviewed), strconv.Itoa(role.FirstPass), strconv.Itoa(role.Rejections))
	}
	p.section("Reviews by role pair", rolePairs)
	fmt.Fprintf(p, "\nRejection causes: %s; %d of %d rejections unclassified\n", reportTally(r.Reviews.Causes.ByCause),
		r.Reviews.Causes.Unclassified, r.Reviews.Causes.Eligible)
	deep := &reportTable{headers: []string{"GENERATION", "FINDINGS", "NEW", "BY PRIORITY"}}
	for _, round := range r.Reviews.Deep {
		deep.add(strconv.Itoa(round.Generation), strconv.Itoa(round.Findings), strconv.Itoa(round.New), reportTally(round.ByPriority))
	}
	p.section("Deep Review", deep)
}

func (p *reportPage) validation(r runreport.Report) {
	validation, batches := figures(), r.Validation.Batches
	validation.figure("batches", reportKnown(batches.Evidence, reportTally(batches.ByStatus)), batches.Evidence)
	validation.figure("infrastructure-affected", fmt.Sprintf("%s, %d undetermined", reportCount(batches.Affected), batches.Undetermined), batches.Affected.Evidence)
	validation.figure("infra_failed stages", reportKnown(batches.Evidence, reportTally(batches.InfraStages)), batches.Evidence)
	validation.figure("preparation timeouts", reportCount(batches.PreparationTimeouts), batches.PreparationTimeouts.Evidence)
	validation.figure("infra_failed time", reportMS(batches.InfraTime.MS), batches.InfraTime.Evidence)
	validation.figure("command results", reportKnown(r.Validation.Commands.Evidence, reportTally(r.Validation.Commands.ByStatus)), r.Validation.Commands.Evidence)
	validation.figure("results reused", reportCount(r.Validation.Proof.Reused), r.Validation.Proof.Reused.Evidence)
	validation.figure("passes re-executed", reportCount(r.Validation.Proof.Reexecuted), r.Validation.Proof.Reexecuted.Evidence)
	validation.figure("contaminated results", reportCount(r.Validation.Proof.Contaminated), r.Validation.Proof.Contaminated.Evidence)
	validation.figure("proofs reaffirmed", reportCount(r.Validation.Proof.Reaffirmed), r.Validation.Proof.Reaffirmed.Evidence)
	validation.figure("failures named by alerts", reportCount(r.Validation.Alerts.Failures), r.Validation.Alerts.Failures.Evidence)
	p.section("Validation", validation)
	if unrecorded := r.Validation.Alerts.UnrecordedBatches; len(unrecorded) > 0 {
		fmt.Fprintf(p, "Alerts name batches no record holds: %v\n", unrecorded)
	}

	cited := &reportTable{headers: []string{"CITED FIGURE", "CITED", "SOURCE", "COMPUTED", "RESULT"}}
	for _, check := range r.Cited {
		name, value := string(check.Measure), strconv.Itoa(*check.Value)
		if check.Batch > 0 {
			name = fmt.Sprintf("%s, batch %d", name, check.Batch)
		}
		if check.Of != nil {
			value = fmt.Sprintf("%d of %d", *check.Value, *check.Of)
		}
		cited.add(name, value, check.Source, reportCount(check.Computed), check.Result)
	}
	p.section("Values cited from written reports", cited)
}

func (p *reportPage) interventions(r runreport.Report) {
	interventions := &reportTable{headers: []string{"INTERVENTION", "COUNT", "ROUTINE", "UNCLASSIFIED"}}
	for _, row := range r.Interventions.Kinds {
		interventions.add(row.Kind, strconv.Itoa(row.Count), strconv.Itoa(row.Routine), strconv.Itoa(row.Unclassified))
	}
	p.section("Operator interventions", interventions)
	for _, population := range r.Interventions.Populations {
		standing := "established"
		if !population.Established {
			standing = "provisional, " + population.Gap
		}
		fmt.Fprintf(p, "%s: %d routine of %d (%s)\n", population.Population, population.Routine, population.Count, standing)
	}
	if entries := r.Interventions.JournalCostEntries; entries != nil {
		fmt.Fprintf(p, "Journal Cost entries, counted separately: %d\n", *entries)
	}
}

func (p *reportPage) closing(r runreport.Report) {
	safeguards := &reportTable{headers: []string{"SAFEGUARD", "STATE", "DETAIL"}}
	safeguards.add("final review", string(r.Safeguards.FinalReview.State), r.Safeguards.FinalReview.Detail)
	safeguards.add("full validation", string(r.Safeguards.FullValidation.State), r.Safeguards.FullValidation.Detail)
	safeguards.add("proof coverage", string(r.Safeguards.ProofCoverage.State), r.Safeguards.ProofCoverage.Detail)
	p.section("Safeguards", safeguards)

	absent := &reportTable{headers: []string{"MISSING", "REASON", "AFFECTS"}}
	for _, missing := range r.Missing {
		absent.add(missing.Input, missing.Reason, missing.Affects)
	}
	p.section("Missing", absent)
}

func reportKnown(e runreport.Evidence, value string) string {
	if e.Basis == runreport.BasisUnavailable {
		return reportUnavailable
	}
	return value
}

func reportTokens(t *runreport.Tokens) string {
	if t == nil {
		return reportUnavailable
	}
	return fmt.Sprintf("%d fresh, %d cache read, %d cache write, %d output", t.FreshInput, t.CacheRead, t.CacheWrite, t.Output)
}

func orDash(value string) string {
	if value == "" {
		return "-"
	}
	return value
}
