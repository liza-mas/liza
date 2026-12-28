package runreport

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/alerts"
	"github.com/liza-mas/liza/internal/models"
)

// Validation is the deferred-validation record: whole batches first, then the
// commands of the batches whose results were kept.
type Validation struct {
	Batches Batches `yaml:"batches" json:"batches"`
	// Commands counts results by status over retained batches.
	Commands CommandResults `yaml:"commands" json:"commands"`
	// Duration is a command's own run time.
	Duration Durations `yaml:"command_duration" json:"command_duration"`
	// StartDelay runs from the batch's start to the command's. It holds the
	// worktree preparation as well as the wait for a lane.
	StartDelay Durations   `yaml:"command_start_delay" json:"command_start_delay"`
	Proof      Proof       `yaml:"proof" json:"proof"`
	Alerts     AlertsCheck `yaml:"alerts" json:"alerts"`
}

// Batches counts batches whose outcome is known, against every id ever given.
type Batches struct {
	ByStatus map[string]int `yaml:"by_status" json:"by_status"`
	// InfraStages says where infrastructure-failed batches stopped.
	InfraStages map[InfraStage]int `yaml:"infra_failed_stages" json:"infra_failed_stages"`
	// PreparationTimeouts are the preparation failures that hit their deadline.
	PreparationTimeouts Count `yaml:"preparation_timeouts" json:"preparation_timeouts"`
	// Affected counts batches infrastructure kept from observing something,
	// including those whose status a failing command decided.
	Affected     Count `yaml:"infrastructure_affected" json:"infrastructure_affected"`
	Undetermined int   `yaml:"infrastructure_undetermined" json:"infrastructure_undetermined"`
	InfraTime    Span  `yaml:"infra_failed_time" json:"infra_failed_time"`
	// Lost counts the ids no record holds, which LostIDs lists as ranges.
	Lost     int       `yaml:"lost" json:"lost"`
	LostIDs  []IDRange `yaml:"lost_ids,omitempty" json:"lost_ids,omitempty"`
	FirstID  int       `yaml:"first_id" json:"first_id"`
	LastID   int       `yaml:"last_id" json:"last_id"`
	Evidence `yaml:",inline"`
}

// IDRange is a run of consecutive batch ids, both ends included.
type IDRange struct {
	From int `yaml:"from" json:"from"`
	To   int `yaml:"to" json:"to"`
}

// CommandResults counts command results. Results of batches known only by
// their compact outcome are gone, which the coverage shows in batches.
type CommandResults struct {
	ByStatus map[string]int `yaml:"by_status" json:"by_status"`
	Total    int            `yaml:"total" json:"total"`
	Evidence `yaml:",inline"`
}

// Proof is validation evidence used again, and evidence that had to be redone.
type Proof struct {
	// Reused results rest on an earlier execution: a pass carried forward or a
	// failure still owned by a fix.
	Reused Count `yaml:"reused_results" json:"reused_results"`
	// Contaminated results ran in a tree another process changed.
	Contaminated Count `yaml:"contaminated_results" json:"contaminated_results"`
	// Reexecuted results ran a command again at another commit although an
	// earlier batch had passed it.
	Reexecuted Count `yaml:"passes_reexecuted" json:"passes_reexecuted"`
	// Reaffirmed counts task proofs re-adopted without a new run.
	Reaffirmed Count `yaml:"proofs_reaffirmed" json:"proofs_reaffirmed"`
}

// AlertsCheck reads the alerts log as a cross-check only. One failure raises
// several alerts, so it is identified by batch and command; no count, coverage
// or target rests on it.
type AlertsCheck struct {
	Lines    int   `yaml:"lines" json:"lines"`
	Failures Count `yaml:"distinct_failures" json:"distinct_failures"`
	// UnrecordedBatches are named by an alert but by no surviving record.
	UnrecordedBatches []int `yaml:"unrecorded_batches,omitempty" json:"unrecorded_batches,omitempty"`
}

// InfraStage is where an infrastructure failure stopped a batch.
type InfraStage string

const (
	StagePreparation InfraStage = "preparation"
	StageSetup       InfraStage = "setup"
	StageOther       InfraStage = "other"
	// StageUnknown is a batch whose reason retention dropped.
	StageUnknown InfraStage = "unknown"
)

// StageOf classifies the reason the engine recorded, and says whether the
// stage hit its deadline.
func StageOf(reason string) (InfraStage, bool) {
	for prefix, stage := range map[string]InfraStage{"prepare batch worktree: ": StagePreparation, "setup: ": StageSetup} {
		if rest, ok := strings.CutPrefix(reason, prefix); ok {
			return stage, strings.HasPrefix(rest, "timed out after ")
		}
	}
	return StageOther, false
}

func (r *reader) ledger() *models.DeferredValidationLedger {
	if r.state.Goal.Integration == nil {
		return nil
	}
	return r.state.Goal.Integration.DeferredValidation
}

const noLedger = "the state holds no validation batch"

func (r *reader) validation() Validation {
	validation := Validation{Alerts: r.alerts()}
	ledger := r.ledger()
	outcomes := ledger.Outcomes()
	if len(outcomes) == 0 && ledger.HighestBatchID() == 0 {
		none := unavailable(noLedger)
		validation.Batches = Batches{Evidence: none, PreparationTimeouts: noCount(noLedger), Affected: noCount(noLedger), InfraTime: Span{Evidence: none}}
		validation.Commands = CommandResults{Evidence: none}
		validation.Duration, validation.StartDelay = Durations{Evidence: none}, Durations{Evidence: none}
		validation.Proof = Proof{Reused: noCount(noLedger), Contaminated: noCount(noLedger), Reexecuted: noCount(noLedger), Reaffirmed: r.reaffirmed()}
		return validation
	}
	validation.Batches = batches(ledger, outcomes)
	r.readCommands(&validation, ledger, ledger.HighestBatchID())
	validation.Proof.Reaffirmed = r.reaffirmed()
	return validation
}

func batches(ledger *models.DeferredValidationLedger, outcomes []models.DeferredValidationOutcome) Batches {
	total := ledger.HighestBatchID()
	out := Batches{
		ByStatus: map[string]int{}, InfraStages: map[InfraStage]int{}, LastID: total,
		Evidence: computed(sourceLedger, len(outcomes), total),
	}
	reasons := map[int]string{}
	for _, batch := range ledger.Batches {
		reasons[batch.ID] = batch.Reason
	}
	if len(outcomes) == 0 {
		reason := fmt.Sprintf("the record of all %d batches is lost", total)
		out.Evidence = unavailable(reason)
		out.Eligible, out.Lost, out.LostIDs = total, total, []IDRange{{1, total}}
		out.Affected, out.PreparationTimeouts, out.InfraTime = noCount(reason), noCount(reason), Span{Evidence: unavailable(reason)}
		return out
	}
	next := 1 // the lowest id not yet accounted for
	affected, timeouts, staged, infraFailed := 0, 0, 0, 0
	var infraTime []interval
	for i, outcome := range outcomes {
		if i == 0 {
			out.FirstID = outcome.ID
		}
		if outcome.ID > next {
			out.LostIDs = append(out.LostIDs, IDRange{next, outcome.ID - 1})
		}
		next = outcome.ID + 1
		out.ByStatus[string(outcome.Status)]++
		switch outcome.Infra {
		case models.DeferredValidationInfraAffected:
			affected++
		case models.DeferredValidationInfraUndetermined:
			out.Undetermined++
		}
		if outcome.Status != models.DeferredValidationBatchInfraFailed {
			continue
		}
		infraFailed++
		if span, ok := measured(outcome.StartedAt, outcome.FinishedAt); ok {
			infraTime = append(infraTime, span)
		}
		reason, retained := reasons[outcome.ID]
		if !retained {
			out.InfraStages[StageUnknown]++
			continue
		}
		staged++
		stage, timedOut := StageOf(reason)
		out.InfraStages[stage]++
		if stage == StagePreparation && timedOut {
			timeouts++
		}
	}
	if next <= total {
		out.LostIDs = append(out.LostIDs, IDRange{next, total})
	}
	out.Lost = total - len(outcomes)
	out.Affected = countOf(affected, len(outcomes), computed(sourceLedger, len(outcomes), total))
	// A lost batch may have been another infrastructure failure.
	out.PreparationTimeouts = countOf(timeouts, staged, computed(sourceLedger, staged, infraFailed).partialIf(out.Lost > 0))
	if staged == 0 && infraFailed > 0 {
		out.PreparationTimeouts = noCount("retention dropped the reason of every infrastructure failure")
		out.PreparationTimeouts.Eligible = infraFailed
	}
	wall := union(infraTime)
	out.InfraTime = Span{MS: &wall, Evidence: computed(sourceLedger, len(infraTime), infraFailed).partialIf(out.Lost > 0)}
	if len(infraTime) == 0 && infraFailed > 0 {
		out.InfraTime = Span{Evidence: unavailable("no infrastructure-failed batch has usable times")}
	}
	return out
}

func (r *reader) readCommands(validation *Validation, ledger *models.DeferredValidationLedger, total int) {
	results := CommandResults{ByStatus: map[string]int{}}
	held := 0 // batches whose results survive
	var ran, delays []interval
	executed, reused, contaminated, reexecuted := 0, 0, 0, 0
	passed := map[string]string{} // command digest to the commit of its latest pass
	for _, batch := range ledger.Batches {
		if len(batch.Results) > 0 {
			held++
		}
		for _, result := range batch.Results {
			results.Total++
			results.ByStatus[string(result.Status)]++
			if result.Status.ReusesExecution() {
				reused++
				continue
			}
			if result.Status == models.DeferredValidationResultContaminated {
				contaminated++
			}
			if !result.Status.Executed() {
				continue
			}
			executed++
			if span, ok := measured(result.StartedAt, result.FinishedAt); ok {
				ran = append(ran, span)
			}
			if span, ok := measured(batch.StartedAt, result.StartedAt); ok {
				delays = append(delays, span)
			}
			if commit, ok := passed[result.CommandSHA256]; ok && commit != batch.Commit {
				reexecuted++
			}
			if result.Status == models.DeferredValidationResultPassed {
				passed[result.CommandSHA256] = batch.Commit
			} else {
				delete(passed, result.CommandSHA256)
			}
		}
	}
	batchCoverage := computed(sourceLedger, held, total)
	results.Evidence = batchCoverage
	validation.Commands = results
	if results.Total == 0 {
		reason := "no retained batch holds a command result"
		validation.Commands.Evidence = unavailable(reason)
		validation.Duration, validation.StartDelay = Durations{Evidence: unavailable(reason)}, Durations{Evidence: unavailable(reason)}
		validation.Proof = Proof{Reused: noCount(reason), Contaminated: noCount(reason), Reexecuted: noCount(reason)}
		return
	}
	// How many commands the other batches ran is unknown, so it cannot enter
	// the denominator.
	validation.Duration = durations(ran, computed(sourceLedger, len(ran), executed).partialIf(held < total))
	validation.StartDelay = durations(delays, computed(sourceLedger, len(delays), executed).partialIf(held < total))
	split := "includes worktree preparation; the engine does not record the split"
	if held < total {
		kept := fmt.Sprintf("commands of the %d of %d batches whose results are kept", held, total)
		split = kept + "; " + split
		if validation.Duration.MedianMS != nil {
			validation.Duration.Note = kept
		}
	}
	if validation.StartDelay.MedianMS != nil {
		validation.StartDelay.Note = split
	}
	validation.Proof.Reused = countOf(reused, results.Total, batchCoverage)
	validation.Proof.Contaminated = countOf(contaminated, results.Total, batchCoverage)
	validation.Proof.Reexecuted = countOf(reexecuted, executed, batchCoverage)
}

// measured is a usable pair of timestamps. A missing one, or a finish before
// its start, is an unknown length and not a zero.
func measured(from, to time.Time) (interval, bool) {
	if from.IsZero() || to.IsZero() || to.Before(from) {
		return interval{}, false
	}
	return interval{instant(from), instant(to)}, true
}

func (r *reader) reaffirmed() Count {
	n := len(r.state.ProofReaffirmations)
	return count(n, computed(sourceState, n, n))
}

// alertedFailure matches the text of both alerts one failing command raises.
var alertedFailure = regexp.MustCompile(`Deferred-validation batch (\d+) at \S+: ("(?:[^"\\]|\\.)*") fails`)

// AlertedFailure returns the batch and quoted command an alert line reports as
// failing.
func AlertedFailure(line string) (batch int, command string, ok bool) {
	alert, ok := alerts.ParseLine(line)
	if !ok {
		return 0, "", false
	}
	match := alertedFailure.FindStringSubmatch(alert.Message)
	if match == nil {
		return 0, "", false
	}
	batch, err := strconv.Atoi(match[1])
	return batch, match[2], err == nil
}

func (r *reader) alerts() AlertsCheck {
	if !r.in.AlertsRead {
		return AlertsCheck{Failures: noCount("the alerts log was not read")}
	}
	type failure struct {
		batch   int
		command string
	}
	check := AlertsCheck{}
	failures := map[failure]bool{}
	recorded := map[int]bool{}
	for _, outcome := range r.ledger().Outcomes() {
		recorded[outcome.ID] = true
	}
	for _, line := range r.in.Alerts {
		batch, command, ok := AlertedFailure(line)
		if !ok {
			continue
		}
		check.Lines++
		failures[failure{batch, command}] = true
		if !recorded[batch] && !slices.Contains(check.UnrecordedBatches, batch) {
			check.UnrecordedBatches = append(check.UnrecordedBatches, batch)
		}
	}
	slices.Sort(check.UnrecordedBatches)
	check.Failures = count(len(failures), Evidence{Basis: BasisComputed, Source: sourceAlerts, Coverage: CoverageUnknown,
		Observed: len(failures), Eligible: len(failures), Note: "cross-check only: alerts are not a batch history"})
	return check
}
