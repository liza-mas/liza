package runreport

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"

	"github.com/liza-mas/liza/internal/models"
)

// SafeguardState says whether one run kept a safeguard.
type SafeguardState string

const (
	// SafeguardHeld: the run's records show it.
	SafeguardHeld SafeguardState = "held"
	// SafeguardPartial: the records show it for some of what it covers.
	SafeguardPartial SafeguardState = "partial"
	// SafeguardAbsent: the run did not have it.
	SafeguardAbsent SafeguardState = "absent"
	// SafeguardUnverified: configured, but the records do not show it held.
	SafeguardUnverified SafeguardState = "unverified"
)

// Safeguard is one run's reading of one safeguard.
type Safeguard struct {
	State  SafeguardState `yaml:"state" json:"state"`
	Detail string         `yaml:"detail" json:"detail"`
}

// Safeguards are the checks a faster run must not have traded away.
type Safeguards struct {
	FinalReview    Safeguard `yaml:"final_review" json:"final_review"`
	FullValidation Safeguard `yaml:"full_validation" json:"full_validation"`
	ProofCoverage  Safeguard `yaml:"proof_coverage" json:"proof_coverage"`
	// FinalSuites are the digests of the configured final suites.
	FinalSuites []string `yaml:"final_suites" json:"final_suites"`
	// Proofs counts merged tasks with an acceptance receipt over merged tasks
	// that required one.
	Proofs Count `yaml:"proofs" json:"proofs"`
}

func (r *reader) safeguards() Safeguards {
	out := Safeguards{FinalReview: r.finalReview()}
	required := map[string]bool{}
	for _, command := range r.effectiveCommands() {
		required[command.CommandSHA256] = true
	}
	if config := r.state.Config.DeferredValidation; config != nil && config.FinalSuites != nil {
		for _, suite := range *config.FinalSuites {
			digest := fmt.Sprintf("%x", sha256.Sum256([]byte(suite.Command)))
			out.FinalSuites = append(out.FinalSuites, digest)
			required[digest] = true
		}
	}
	slices.Sort(out.FinalSuites)
	out.FullValidation = r.fullValidation(required, len(out.FinalSuites))
	out.Proofs, out.ProofCoverage = r.proofs()
	return out
}

func (r *reader) effectiveCommands() []models.DeferredValidationCommand {
	if ledger := r.ledger(); ledger != nil {
		return ledger.EffectiveCommands()
	}
	return nil
}

// closureCommit is the commit a clean integration closed at, or "".
func (r *reader) closureCommit() string {
	lifecycle := r.state.Goal.Integration
	if lifecycle == nil || lifecycle.Closure == nil || lifecycle.Closure.Status != models.IntegrationClosureStatusClean {
		return ""
	}
	return lifecycle.Closure.SourceCommit
}

// finalReview holds only when the latest Deep Review generation is clean at
// the closure commit and the reviewer who approved it had recorded an
// assessment of their own for that task and source.
func (r *reader) finalReview() Safeguard {
	if !r.state.Config.DeepReview.IsEnabled() {
		return Safeguard{SafeguardAbsent, "Deep Review is not enabled"}
	}
	unverified := func(detail string) Safeguard { return Safeguard{SafeguardUnverified, detail} }
	commit := r.closureCommit()
	if commit == "" {
		return unverified("integration did not close clean")
	}
	lifecycle := r.state.Goal.Integration
	if len(lifecycle.DeepReviews) == 0 {
		return unverified("Deep Review is enabled but no generation finished")
	}
	latest := lifecycle.DeepReviews[len(lifecycle.DeepReviews)-1]
	if latest.Verdict != models.IntegrationAnalysisVerdictClean {
		return unverified(fmt.Sprintf("the latest Deep Review, generation %d, ended with %s", latest.Generation, latest.Verdict))
	}
	if latest.SourceCommit != commit {
		return unverified("the latest clean Deep Review read another commit than the closure")
	}
	task := r.tasks[latest.AnalysisTaskID]
	if task == nil || task.ApprovedBy == nil || task.ReviewCommit == nil || *task.ReviewCommit != latest.ReportCommit {
		return unverified("the clean Deep Review report has no recorded approval")
	}
	for _, assessment := range lifecycle.DeepAssessments {
		if assessment.TaskID == task.ID && assessment.SourceCommit == commit && assessment.Reviewer == *task.ApprovedBy {
			return Safeguard{SafeguardHeld, fmt.Sprintf("generation %d is clean at the closure commit, assessed by its approver", latest.Generation)}
		}
	}
	return unverified("the approver of the clean Deep Review recorded no independent assessment")
}

// fullValidation reads the newest batch at the closure commit alone, as the
// engine's completion gate does: it holds only when that batch passed and
// passed or carried forward every required command. An earlier batch never
// stands in for it, and an excused failure is not a pass.
func (r *reader) fullValidation(required map[string]bool, suites int) Safeguard {
	if suites == 0 {
		return Safeguard{SafeguardAbsent, "no final suite is configured"}
	}
	unverified := func(detail string) Safeguard { return Safeguard{SafeguardUnverified, detail} }
	commit := r.closureCommit()
	if commit == "" {
		return unverified("integration did not close clean")
	}
	ledger := r.ledger()
	batches := ledger.BatchesAt(commit)
	if len(batches) == 0 {
		return unverified("no retained batch ran at the closure commit")
	}
	batch := batches[len(batches)-1]
	later := 0
	for _, outcome := range ledger.Outcomes() {
		if outcome.ID <= batch.ID {
			continue
		}
		later++
		if outcome.Commit == commit {
			return unverified(fmt.Sprintf("batch %d ran last at the closure commit and its results are gone", outcome.ID))
		}
	}
	if lost := ledger.HighestBatchID() - batch.ID - later; lost > 0 {
		return unverified(fmt.Sprintf("the record of %d batches after batch %d is lost", lost, batch.ID))
	}

	passed, exceptions := map[string]bool{}, map[string]bool{}
	for _, result := range batch.Results {
		switch {
		case !required[result.CommandSHA256]:
		case result.Status == models.DeferredValidationResultPassed, result.Status == models.DeferredValidationResultCarriedForward:
			passed[result.CommandSHA256] = true
		case slices.ContainsFunc(ledger.ExcusedFailures, func(excuse models.FinalValidationExcuse) bool { return excuse.Matches(batch, result) }):
			exceptions[result.CommandSHA256] = true
		}
	}
	detail := fmt.Sprintf("batch %d, the newest at the closure commit, %s: %d of %d required commands pass", batch.ID, batch.Status, len(passed), len(required))
	if len(exceptions) > 0 {
		detail += fmt.Sprintf(", %d failed and were excused", len(exceptions))
	}
	if batch.Status != models.DeferredValidationBatchPassed || len(passed) < len(required) {
		return unverified(detail)
	}
	return Safeguard{SafeguardHeld, detail}
}

func (r *reader) proofs() (Count, Safeguard) {
	eligible, receipts, unverifiable := 0, 0, 0
	for _, task := range r.ordered {
		if task.Status != models.TaskStatusMerged || task.AcceptanceSource == nil {
			continue
		}
		eligible++
		switch {
		case r.in.UnverifiableReceipts[task.ID] != "":
			unverifiable++
		case task.AcceptanceReceipt != nil:
			receipts++
		}
	}
	if eligible == 0 {
		return noCount("no merged task required a receipt"), Safeguard{SafeguardUnverified, "no merged task required a receipt"}
	}
	proofs := countOf(receipts, eligible, computed(sourceReceipts, eligible-unverifiable, eligible))
	detail := fmt.Sprintf("%d of %d merged tasks that required a receipt have one", receipts, eligible)
	if unverifiable > 0 {
		return proofs, Safeguard{SafeguardUnverified, fmt.Sprintf("%s, %d cannot be read", detail, unverifiable)}
	}
	if receipts < eligible {
		return proofs, Safeguard{SafeguardPartial, detail}
	}
	return proofs, Safeguard{SafeguardHeld, detail}
}

// Preservation compares one safeguard between two runs.
type Preservation string

const (
	Preserved              Preservation = "preserved"
	Weakened               Preservation = "weakened"
	PreservationUnverified Preservation = "unverified"
)

// Comparison says whether this run can be read against a baseline run. Neither
// size nor outcome decides it, and it never removes a run's own figures.
type Comparison struct {
	BaselineRunID  string       `yaml:"baseline_run_id" json:"baseline_run_id"`
	Status         string       `yaml:"status" json:"status"`
	FinalReview    Preservation `yaml:"final_review,omitempty" json:"final_review,omitempty"`
	FullValidation Preservation `yaml:"full_validation,omitempty" json:"full_validation,omitempty"`
	ProofCoverage  Preservation `yaml:"proof_coverage,omitempty" json:"proof_coverage,omitempty"`
	Reason         string       `yaml:"reason,omitempty" json:"reason,omitempty"`
}

const (
	statusComparable    = "comparable"
	statusNotComparable = "not_comparable"
	statusUndetermined  = "undetermined"
	statusUnavailable   = "unavailable"
)

// Compare reads report against baseline and settles the targets that need
// both. A nil baseline is one that could not be read, for the given reason.
func Compare(report *Report, baseline *Report, reason string) {
	if baseline == nil {
		report.Comparison = &Comparison{Status: statusUnavailable, Reason: reason}
		for i := range report.Targets {
			if report.Targets[i].Name == TargetRoutineInterventions {
				report.Targets[i].Status, report.Targets[i].Reason = TargetUnavailable, "the baseline run could not be read"
			}
		}
		return
	}
	comparison := compareSafeguards(report.Safeguards, baseline.Safeguards)
	comparison.BaselineRunID = baseline.RunID
	report.Comparison = &comparison

	for i := range report.Targets {
		target := &report.Targets[i]
		if target.Name == TargetRoutineInterventions {
			settleRoutine(target, report.Interventions, baseline.Interventions, baseline.RunID)
		} else {
			target.Baseline = baselineValues(target.Name, *baseline)
		}
		if target.Status != TargetMet {
			continue
		}
		// A target met by giving up a safeguard is not met.
		switch comparison.Status {
		case statusNotComparable:
			target.Status, target.Reason = TargetNotComparable, comparison.Reason
		case statusUndetermined:
			target.Status, target.Reason = TargetUndetermined, comparison.Reason
		}
	}
}

func compareSafeguards(run, baseline Safeguards) Comparison {
	out := Comparison{Status: statusComparable}
	weakened, unverified := []string{}, []string{}
	settle := func(into *Preservation, name string, value Preservation, detail string) {
		*into = value
		switch value {
		case Weakened:
			weakened = append(weakened, name+": "+detail)
		case PreservationUnverified:
			unverified = append(unverified, name+": "+detail)
		}
	}

	review := PreservationUnverified
	switch {
	case baseline.FinalReview.State == SafeguardAbsent, run.FinalReview.State == SafeguardHeld:
		review = Preserved
	case run.FinalReview.State == SafeguardAbsent:
		review = Weakened
	}
	settle(&out.FinalReview, "final review", review, run.FinalReview.Detail)

	validation, detail := PreservationUnverified, run.FullValidation.Detail
	dropped := 0
	for _, suite := range baseline.FinalSuites {
		if !slices.Contains(run.FinalSuites, suite) {
			dropped++
		}
	}
	switch {
	case dropped > 0:
		validation, detail = Weakened, fmt.Sprintf("%d of the baseline's %d final suites are not configured", dropped, len(baseline.FinalSuites))
	case run.FullValidation.State == SafeguardHeld, baseline.FullValidation.State == SafeguardAbsent:
		validation = Preserved
	}
	settle(&out.FullValidation, "full validation", validation, detail)

	proof, detail := PreservationUnverified, run.ProofCoverage.Detail
	if baseline.ProofCoverage.State == SafeguardUnverified {
		detail = "baseline: " + baseline.ProofCoverage.Detail
	} else if run.ProofCoverage.State != SafeguardUnverified {
		proof = Preserved
		if *run.Proofs.Value**baseline.Proofs.Of < *baseline.Proofs.Value**run.Proofs.Of {
			proof, detail = Weakened, fmt.Sprintf("%s; the baseline has %d of %d", detail, *baseline.Proofs.Value, *baseline.Proofs.Of)
		}
	}
	settle(&out.ProofCoverage, "proof coverage", proof, detail)

	switch {
	case len(weakened) > 0:
		out.Status, out.Reason = statusNotComparable, strings.Join(weakened, "; ")
	case len(unverified) > 0:
		out.Status, out.Reason = statusUndetermined, strings.Join(unverified, "; ")
	}
	return out
}

// TargetStatus is where one target stands.
type TargetStatus string

const (
	TargetMet    TargetStatus = "met"
	TargetMissed TargetStatus = "missed"
	// TargetPending: too few comparable units exist yet.
	TargetPending TargetStatus = "pending"
	// TargetUnavailable: nothing supplies the figure.
	TargetUnavailable TargetStatus = "unavailable"
	// TargetUndetermined: the figure exists but cannot settle the target.
	TargetUndetermined TargetStatus = "undetermined"
	// TargetNotComparable: met, but with a weaker safeguard than the baseline.
	TargetNotComparable TargetStatus = "not_comparable"
)

// Target names.
const (
	TargetCheckpointOrder      = "checkpoint_order"
	TargetMalformedPrompts     = "malformed_prompts"
	TargetInfrastructure       = "infrastructure_affected_batches"
	TargetVersionDrift         = "execution_affecting_version_drift"
	TargetFalseCompletion      = "false_completion_signals"
	TargetRoutineInterventions = "routine_interventions"
)

// Target is one experimental target with the figure it was read from.
type Target struct {
	Name     string          `yaml:"name" json:"name"`
	Goal     string          `yaml:"goal" json:"goal"`
	Observed Count           `yaml:"observed" json:"observed"`
	Status   TargetStatus    `yaml:"status" json:"status"`
	Reason   string          `yaml:"reason,omitempty" json:"reason,omitempty"`
	Baseline []BaselineValue `yaml:"baseline,omitempty" json:"baseline,omitempty"`
}

// BaselineValue is a figure the target is read against, labelled by origin.
type BaselineValue struct {
	RunID  string `yaml:"run_id" json:"run_id"`
	Value  int    `yaml:"value" json:"value"`
	Of     *int   `yaml:"of,omitempty" json:"of,omitempty"`
	Basis  Basis  `yaml:"basis" json:"basis"`
	Source string `yaml:"source" json:"source"`
}

func (r *reader) targets(report Report) []Target {
	targets := []Target{
		zeroTarget(TargetCheckpointOrder, "0 writes before the checkpoint", report.Checkpoints.Violations),
		promptTarget(report.Prompts),
		r.infrastructureTarget(report.Fixture),
		zeroTarget(TargetVersionDrift, "0 execution-affecting version changes", r.attested(MeasureVersionDrift, true)),
		zeroTarget(TargetFalseCompletion, "0 false completion signals", r.attested(MeasureFalseCompletion, false)),
		routineTarget(report.Interventions),
	}
	for i := range targets {
		if targets[i].Name == TargetInfrastructure {
			targets[i].Baseline = citedBaseline(report)
		}
	}
	return targets
}

func zeroTarget(name, goal string, observed Count) Target {
	target := Target{Name: name, Goal: goal, Observed: observed, Status: TargetMissed}
	switch {
	case observed.Value == nil:
		target.Status, target.Reason = TargetUnavailable, observed.Note
	case *observed.Value > 0:
	case observed.Coverage != CoverageComplete:
		target.Status, target.Reason = TargetUndetermined, "none found, but not everything was observed"
	default:
		target.Status = TargetMet
	}
	return target
}

func promptTarget(prompts Prompts) Target {
	target := zeroTarget(TargetMalformedPrompts, "0 malformed canonical validation blocks", prompts.Malformed)
	if target.Status != TargetMet {
		return target
	}
	switch {
	case *prompts.Malformed.Of == 0:
		target.Status, target.Reason = TargetUndetermined, "no saved prompt carries the block"
	case prompts.Unrecognized > 0:
		target.Status, target.Reason = TargetUndetermined, fmt.Sprintf("%d blocks match no task's commands", prompts.Unrecognized)
	}
	return target
}

const (
	// infraWindow is how many consecutive batches the target is read over.
	infraWindow = 40
	// infraAllowed is how many of them infrastructure may affect.
	infraAllowed = 1
)

// infrastructureTarget reads the consecutive batches up to the newest id ever
// given, whatever their outcome, aborted ones included. A lost batch ends the
// window, the newest one included: what happened in it is unknown.
func (r *reader) infrastructureTarget(fixture bool) Target {
	target := Target{Name: TargetInfrastructure, Goal: fmt.Sprintf("at most %d of %d consecutive batches", infraAllowed, infraWindow)}
	outcomes, newest := r.ledger().Outcomes(), r.ledger().HighestBatchID()
	if fixture {
		target.Observed = countOf(0, 0, computed(sourceLedger, 0, infraWindow))
		target.Status, target.Reason = TargetPending, "fixture batches are not comparable evidence"
		return target
	}
	if len(outcomes) == 0 {
		target.Observed, target.Status, target.Reason = noCount(noLedger), TargetUnavailable, noLedger
		return target
	}
	batches, affected, unsettled := 0, 0, 0
	for i := len(outcomes) - 1; i >= 0 && batches < infraWindow && outcomes[i].ID == newest-batches; i-- {
		batches++
		switch outcomes[i].Infra {
		case models.DeferredValidationInfraAffected:
			affected++
		case models.DeferredValidationInfraUndetermined:
			unsettled++
		}
	}
	target.Observed = countOf(affected, batches, computed(sourceLedger, batches, infraWindow))
	switch {
	case batches == 0:
		target.Status, target.Reason = TargetPending, fmt.Sprintf("the record of batch %d, the newest, is lost", newest)
	case batches < infraWindow:
		target.Status, target.Reason = TargetPending, fmt.Sprintf("%d of the %d consecutive batches needed", batches, infraWindow)
	case affected > infraAllowed:
		target.Status = TargetMissed
	case affected+unsettled > infraAllowed:
		target.Status, target.Reason = TargetUndetermined, fmt.Sprintf("%d aborted batches could have been affected", unsettled)
	default:
		target.Status = TargetMet
	}
	return target
}

func citedBaseline(report Report) []BaselineValue {
	var out []BaselineValue
	for _, cited := range report.Cited {
		if cited.Measure == CitedBatchesInfraFailed {
			out = append(out, BaselineValue{RunID: report.RunID, Value: *cited.Value, Of: cited.Of, Basis: BasisCited, Source: cited.Source})
		}
	}
	return out
}

func baselineValues(name string, baseline Report) []BaselineValue {
	var out []BaselineValue
	if name == TargetInfrastructure {
		out = citedBaseline(baseline)
	}
	for _, target := range baseline.Targets {
		if target.Name == name && target.Observed.Value != nil {
			out = append(out, BaselineValue{RunID: baseline.RunID, Value: *target.Observed.Value, Of: target.Observed.Of, Basis: target.Observed.Basis, Source: target.Observed.Source})
		}
	}
	return out
}

func routineTarget(interventions Interventions) Target {
	target := Target{Name: TargetRoutineInterventions, Goal: "half the baseline's routine interventions", Status: TargetUnavailable}
	established := []string{}
	for _, population := range interventions.Populations {
		if population.Established {
			established = append(established, string(population.Population))
		}
	}
	target.Observed = noCount("needs a baseline run")
	target.Reason = "needs a baseline run"
	if len(established) > 0 {
		target.Reason += "; this run can be one for: " + strings.Join(established, ", ")
	}
	return target
}

// settleRoutine compares only the populations the baseline established, and
// only when this run established them too: losing records must never look like
// fewer interventions.
func settleRoutine(target *Target, run, baseline Interventions, baselineRunID string) {
	var scope []string
	before, now, provisional := 0, 0, ""
	for i, population := range baseline.Populations {
		if !population.Established {
			continue
		}
		scope = append(scope, string(population.Population))
		before += population.Routine
		now += run.Populations[i].Routine
		if gap := run.Populations[i].Gap; gap != "" {
			provisional = fmt.Sprintf("%s: %s", population.Population, gap)
		}
	}
	if len(scope) == 0 {
		target.Reason = "the baseline run establishes no routine count"
		return
	}
	covered := strings.Join(scope, ", ")
	target.Observed = count(now, computed(sourceHistory, len(scope), len(baseline.Populations)))
	target.Observed.Note = "covers " + covered
	target.Baseline = []BaselineValue{{RunID: baselineRunID, Value: before, Basis: BasisComputed, Source: "populations: " + covered}}
	switch {
	case provisional != "":
		target.Status, target.Reason = TargetUndetermined, "this run's count is provisional; "+provisional
	case before == 0:
		target.Status, target.Reason = TargetUndetermined, "the baseline has no routine intervention to halve"
	case 2*now <= before:
		target.Status, target.Reason = TargetMet, ""
	default:
		target.Status, target.Reason = TargetMissed, ""
	}
}
