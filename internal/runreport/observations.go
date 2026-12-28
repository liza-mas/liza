package runreport

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// observationsVersion is the only schema version this package reads.
const observationsVersion = 1

// Measure names something only an observer can see.
type Measure string

const (
	MeasureCheckpointOrder Measure = "checkpoint_order"
	MeasureVersionDrift    Measure = "version_drift"
	MeasureFalseCompletion Measure = "false_completion"
)

var measures = []Measure{MeasureCheckpointOrder, MeasureVersionDrift, MeasureFalseCompletion}

// Observations is what a person watching a run recorded about it, kept apart
// from what the engine recorded.
type Observations struct {
	Version int    `yaml:"version"`
	RunID   string `yaml:"run_id"`
	// Watched lists the measures someone observed for the whole run. Without
	// it, no incident means nobody looked.
	Watched       []Watched        `yaml:"coverage"`
	Incidents     []Incident       `yaml:"incidents"`
	Interventions []Classification `yaml:"interventions"`
	Cited         []Cited          `yaml:"cited"`
	// JournalCostEntries is the operator journal's count of Cost entries. It is
	// context and never enters an intervention count.
	JournalCostEntries *int `yaml:"journal_cost_entries"`
}

// Watched attests that one measure was observed for the whole run.
type Watched struct {
	Measure Measure `yaml:"measure"`
	Source  string  `yaml:"source"`
}

// Incident is one observed occurrence.
type Incident struct {
	Measure Measure   `yaml:"measure"`
	At      time.Time `yaml:"at"`
	Source  string    `yaml:"source"`
	// ExecutionAffecting separates version drift that changed how the run
	// executed from drift that did not. It is required for that measure.
	ExecutionAffecting *bool `yaml:"execution_affecting"`
}

// Cited is a historical value copied from a written report.
type Cited struct {
	Measure CitedMeasure `yaml:"measure" json:"measure"`
	Batch   int          `yaml:"batch,omitempty" json:"batch,omitempty"`
	Value   *int         `yaml:"value" json:"value"`
	Of      *int         `yaml:"of,omitempty" json:"of,omitempty"`
	Source  string       `yaml:"source" json:"source"`
}

// CitedMeasure names a value a report can be checked against.
type CitedMeasure string

const (
	CitedTasks               CitedMeasure = "tasks"
	CitedRejections          CitedMeasure = "rejections"
	CitedBlocks              CitedMeasure = "blocks"
	CitedBatchesPassed       CitedMeasure = "batches_passed"
	CitedBatchesFailed       CitedMeasure = "batches_failed"
	CitedBatchesInfraFailed  CitedMeasure = "batches_infra_failed"
	CitedBatchesAborted      CitedMeasure = "batches_aborted"
	CitedPreparationTimeouts CitedMeasure = "preparation_timeouts"
	CitedMalformedPrompts    CitedMeasure = "malformed_prompts"
	// These two are read in one batch, which the entry names.
	CitedResultsReused  CitedMeasure = "results_reused"
	CitedCommandsPassed CitedMeasure = "commands_passed"
)

var citedMeasures = []CitedMeasure{
	CitedTasks, CitedRejections, CitedBlocks, CitedBatchesPassed, CitedBatchesFailed, CitedBatchesInfraFailed,
	CitedBatchesAborted, CitedPreparationTimeouts, CitedMalformedPrompts, CitedResultsReused, CitedCommandsPassed,
}

func (m CitedMeasure) perBatch() bool { return m == CitedResultsReused || m == CitedCommandsPassed }

// ParseObservations reads an observations file for the run with the given id.
// Anything it does not recognize is an error: a misspelled field would
// otherwise read as nothing observed.
func ParseObservations(data []byte, runID string) (*Observations, error) {
	var observations Observations
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&observations); err != nil {
		return nil, fmt.Errorf("observations: %w", err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, errors.New("observations: the file must hold one document")
	}
	if observations.Version != observationsVersion {
		return nil, fmt.Errorf("observations: version %d is not supported, want %d", observations.Version, observationsVersion)
	}
	if runID == "" || observations.RunID != runID {
		return nil, fmt.Errorf("observations: run_id %q is not this run's id %q", observations.RunID, runID)
	}
	return &observations, observations.validate()
}

func (o *Observations) validate() error {
	for i, watched := range o.Watched {
		if !slices.Contains(measures, watched.Measure) || strings.TrimSpace(watched.Source) == "" {
			return fmt.Errorf("observations: coverage[%d] needs a source and a measure among %v", i, measures)
		}
	}
	for i, incident := range o.Incidents {
		if !slices.Contains(measures, incident.Measure) || incident.At.IsZero() || strings.TrimSpace(incident.Source) == "" {
			return fmt.Errorf("observations: incidents[%d] needs a time, a source and a measure among %v", i, measures)
		}
		if (incident.Measure == MeasureVersionDrift) != (incident.ExecutionAffecting != nil) {
			return fmt.Errorf("observations: incidents[%d]: execution_affecting is required for %s and only for it", i, MeasureVersionDrift)
		}
	}
	seen := map[string]bool{}
	for i, classification := range o.Interventions {
		if classification.Ref == "" || seen[classification.Ref] {
			return fmt.Errorf("observations: interventions[%d] needs a ref used once", i)
		}
		seen[classification.Ref] = true
		if err := classification.Class.validate(); err != nil {
			return fmt.Errorf("observations: interventions[%d]: %w", i, err)
		}
	}
	for i, cited := range o.Cited {
		if !slices.Contains(citedMeasures, cited.Measure) || strings.TrimSpace(cited.Source) == "" {
			return fmt.Errorf("observations: cited[%d] needs a source and a measure among %v", i, citedMeasures)
		}
		if cited.Value == nil || *cited.Value < 0 {
			return fmt.Errorf("observations: cited[%d] needs a value of 0 or more", i)
		}
		if cited.Measure.perBatch() != (cited.Batch > 0) {
			return fmt.Errorf("observations: cited[%d]: batch is required for %s and %s and only for them", i, CitedResultsReused, CitedCommandsPassed)
		}
	}
	if o.JournalCostEntries != nil && *o.JournalCostEntries < 0 {
		return errors.New("observations: journal_cost_entries must not be negative")
	}
	return nil
}

// attested counts the incidents of one measure. An incident is evidence on its
// own; their absence is evidence only when someone watched the whole run.
func (r *reader) attested(measure Measure, executionAffecting bool) Count {
	o := r.in.Observations
	if o == nil {
		return noCount("no observations file")
	}
	n := 0
	for _, incident := range o.Incidents {
		if incident.Measure == measure && (!executionAffecting || *incident.ExecutionAffecting) {
			n++
		}
	}
	for _, watched := range o.Watched {
		if watched.Measure == measure {
			return count(n, Evidence{Basis: BasisAttested, Source: watched.Source, Coverage: CoverageComplete, Observed: 1, Eligible: 1})
		}
	}
	if n == 0 {
		return noCount("nobody attested to watching this for the whole run")
	}
	return count(n, Evidence{Basis: BasisAttested, Source: sourceObserver, Coverage: CoveragePartial,
		Note: "at least this many: the run was not watched throughout"})
}

// CitedCheck puts a cited value beside the computed one. The cited value never
// replaces it, enters a total or decides a target.
type CitedCheck struct {
	Cited    `yaml:",inline"`
	Basis    Basis `yaml:"basis" json:"basis"`
	Computed Count `yaml:"computed" json:"computed"`
	// Result is agrees, differs or not_computable.
	Result string `yaml:"result" json:"result"`
}

const (
	citedAgrees        = "agrees"
	citedDiffers       = "differs"
	citedNotComputable = "not_computable"
)

func (r *reader) cited(report Report) []CitedCheck {
	if r.in.Observations == nil {
		return nil
	}
	var out []CitedCheck
	for _, cited := range r.in.Observations.Cited {
		check := CitedCheck{Cited: cited, Basis: BasisCited, Computed: r.computedFor(cited, report), Result: citedAgrees}
		switch {
		case check.Computed.Value == nil:
			check.Result = citedNotComputable
		case *check.Computed.Value != *cited.Value,
			cited.Of != nil && check.Computed.Of != nil && *cited.Of != *check.Computed.Of:
			check.Result = citedDiffers
		}
		out = append(out, check)
	}
	return out
}

func (r *reader) computedFor(cited Cited, report Report) Count {
	batches := report.Validation.Batches
	byStatus := func(status string) Count {
		if batches.Basis == BasisUnavailable {
			return noCount(batches.Note)
		}
		return countOf(batches.ByStatus[status], batches.Observed, batches.Evidence)
	}
	switch cited.Measure {
	case CitedTasks:
		return report.Outcome.Tasks
	case CitedRejections:
		return report.Outcome.Rejections
	case CitedBlocks:
		return report.Outcome.Blocks
	case CitedMalformedPrompts:
		return report.Prompts.Malformed
	case CitedPreparationTimeouts:
		return batches.PreparationTimeouts
	case CitedResultsReused, CitedCommandsPassed:
		return r.batchResults(cited)
	default:
		return byStatus(strings.TrimPrefix(string(cited.Measure), "batches_"))
	}
}

func (r *reader) batchResults(cited Cited) Count {
	ledger := r.ledger()
	if ledger == nil {
		return noCount(noLedger)
	}
	for _, batch := range ledger.Batches {
		if batch.ID != cited.Batch {
			continue
		}
		if len(batch.Results) == 0 {
			return noCount(fmt.Sprintf("batch %d holds no result", cited.Batch))
		}
		n := 0
		for _, result := range batch.Results {
			if cited.Measure == CitedResultsReused && result.Status.ReusesExecution() ||
				cited.Measure == CitedCommandsPassed && result.Status == "passed" {
				n++
			}
		}
		return countOf(n, len(batch.Results), computed(sourceLedger, 1, 1))
	}
	return noCount(fmt.Sprintf("the results of batch %d are not retained", cited.Batch))
}
