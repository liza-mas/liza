// Package runreport turns one run's durable records into a report on its
// performance and execution integrity (specs/protocols/run-report.md).
//
// Every figure says where it comes from and how much of what it should cover
// was observed. A value no surviving record gives is unavailable, never zero.
// The package reads nothing itself: the caller loads the inputs, and an absent
// input only removes the figures that rest on it.
package runreport

import (
	"math"
	"slices"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/usage"
)

// Basis says how a value was obtained.
type Basis string

const (
	// BasisComputed values are derived from the run's surviving records.
	BasisComputed Basis = "computed"
	// BasisAttested values were recorded by an observer in the observations file.
	BasisAttested Basis = "attested"
	// BasisCited values are copied from a written report.
	BasisCited Basis = "cited"
	// BasisUnavailable marks a value nothing supplies.
	BasisUnavailable Basis = "unavailable"
)

// Coverage says whether everything a value should cover was observed.
type Coverage string

const (
	CoverageComplete Coverage = "complete"
	CoveragePartial  Coverage = "partial"
	CoverageUnknown  Coverage = "unknown"
)

// Evidence is the origin of one value. Observed and Eligible count the units
// the value rests on and the units it should rest on.
type Evidence struct {
	Basis    Basis    `yaml:"basis" json:"basis"`
	Source   string   `yaml:"source,omitempty" json:"source,omitempty"`
	Coverage Coverage `yaml:"coverage" json:"coverage"`
	Observed int      `yaml:"observed" json:"observed"`
	Eligible int      `yaml:"eligible" json:"eligible"`
	Note     string   `yaml:"note,omitempty" json:"note,omitempty"`
}

func computed(source string, observed, eligible int) Evidence {
	coverage := CoverageComplete
	if observed < eligible {
		coverage = CoveragePartial
	}
	return Evidence{Basis: BasisComputed, Source: source, Coverage: coverage, Observed: observed, Eligible: eligible}
}

// partialIf lowers complete coverage when a loss the counts cannot express is
// known.
func (e Evidence) partialIf(lossy bool) Evidence {
	if lossy && e.Coverage == CoverageComplete {
		e.Coverage = CoveragePartial
	}
	return e
}

func unavailable(reason string) Evidence {
	return Evidence{Basis: BasisUnavailable, Coverage: CoverageUnknown, Note: reason}
}

// Sources named in Evidence.
const (
	sourceHistory  = "task history"
	sourceState    = "state"
	sourceLedger   = "deferred-validation ledger"
	sourceUsage    = "usage store"
	sourcePrompts  = "saved prompts"
	sourceAlerts   = "alerts log"
	sourceReceipts = "acceptance receipts"
	sourceObserver = "observations file"
)

// Count is one counted value. A nil Value is unavailable; Of is the
// denominator the value is read against.
type Count struct {
	Value    *int `yaml:"value" json:"value"`
	Of       *int `yaml:"of,omitempty" json:"of,omitempty"`
	Evidence `yaml:",inline"`
}

func countOf(value, of int, evidence Evidence) Count {
	return Count{Value: &value, Of: &of, Evidence: evidence}
}

func count(value int, evidence Evidence) Count {
	return Count{Value: &value, Evidence: evidence}
}

func noCount(reason string) Count { return Count{Evidence: unavailable(reason)} }

// Span is one measured length of time.
type Span struct {
	MS       *int64 `yaml:"ms" json:"ms"`
	Evidence `yaml:",inline"`
}

// Durations summarizes intervals. Median and P95 are nearest-rank, so both are
// observed values. WallClockMS is the union of the intervals: time covered by
// several at once counts once.
type Durations struct {
	MedianMS    *int64 `yaml:"median_ms" json:"median_ms"`
	P95MS       *int64 `yaml:"p95_ms" json:"p95_ms"`
	WallClockMS *int64 `yaml:"wall_clock_ms" json:"wall_clock_ms"`
	Evidence    `yaml:",inline"`
}

// Input is one run's loaded records. A nil pointer is an input that could not
// be read; Missing says why.
type Input struct {
	State *models.State
	// Terminals are the statuses the run's pipeline treats as terminal.
	Terminals []models.TaskStatus
	// PartlyApproved are the statuses of a task that still needs a reviewer.
	PartlyApproved []models.TaskStatus
	// UnverifiableReceipts names tasks whose archived receipt could not be read.
	UnverifiableReceipts map[string]string
	Usage                *UsageInput
	Prompts              *PromptCheck
	Alerts               []string
	AlertsRead           bool
	Observations         *Observations
	Missing              []Missing
	Now                  time.Time
}

// UsageInput is the loaded usage store.
type UsageInput struct {
	Records []usage.Record
	Stats   usage.LoadStats
}

// Missing is one thing the run cannot supply.
type Missing struct {
	Input   string `yaml:"input" json:"input"`
	Reason  string `yaml:"reason" json:"reason"`
	Affects string `yaml:"affects" json:"affects"`
}

// Report is the complete reading of one run.
type Report struct {
	RunID string `yaml:"run_id" json:"run_id"`
	// Fixture marks a committed test projection, whose batches never count
	// toward a target.
	Fixture bool `yaml:"fixture" json:"fixture"`
	// Start and End are nil when no record gives them.
	Start         *time.Time    `yaml:"start" json:"start"`
	End           *time.Time    `yaml:"end" json:"end"`
	Outcome       Outcome       `yaml:"outcome" json:"outcome"`
	Time          Time          `yaml:"time" json:"time"`
	Queues        []Queue       `yaml:"queues" json:"queues"`
	Reviews       Reviews       `yaml:"reviews" json:"reviews"`
	Validation    Validation    `yaml:"validation" json:"validation"`
	Checkpoints   Checkpoints   `yaml:"checkpoints" json:"checkpoints"`
	Interventions Interventions `yaml:"interventions" json:"interventions"`
	Usage         Usage         `yaml:"usage" json:"usage"`
	Prompts       Prompts       `yaml:"prompts" json:"prompts"`
	Safeguards    Safeguards    `yaml:"safeguards" json:"safeguards"`
	Cited         []CitedCheck  `yaml:"cited,omitempty" json:"cited,omitempty"`
	Comparison    *Comparison   `yaml:"comparison,omitempty" json:"comparison,omitempty"`
	Targets       []Target      `yaml:"targets" json:"targets"`
	Missing       []Missing     `yaml:"missing" json:"missing"`
}

// Outcome is what the run reached. An incomplete goal stays incomplete
// whatever its tasks reached.
type Outcome struct {
	GoalStatus string         `yaml:"goal_status" json:"goal_status"`
	Complete   bool           `yaml:"complete" json:"complete"`
	Mode       string         `yaml:"mode,omitempty" json:"mode,omitempty"`
	Sprint     string         `yaml:"sprint_status" json:"sprint_status"`
	Tasks      Count          `yaml:"tasks" json:"tasks"`
	ByStatus   map[string]int `yaml:"by_status" json:"by_status"`
	Rejections Count          `yaml:"rejections" json:"rejections"`
	Blocks     Count          `yaml:"blocks" json:"blocks"`
	Closure    string         `yaml:"integration_closure,omitempty" json:"integration_closure,omitempty"`
	DeepReview string         `yaml:"last_deep_review,omitempty" json:"last_deep_review,omitempty"`
	Milestones Milestones     `yaml:"milestones" json:"milestones"`
}

// Milestones are kept apart because none implies the next. An absent one did
// not happen, or left no record.
type Milestones struct {
	ImplementationSettled *time.Time `yaml:"implementation_settled" json:"implementation_settled"`
	LastTaskTerminal      *time.Time `yaml:"last_task_terminal" json:"last_task_terminal"`
	LastPassingBatch      *time.Time `yaml:"last_passing_batch" json:"last_passing_batch"`
	LastFinalReview       *time.Time `yaml:"last_final_review" json:"last_final_review"`
	GoalCompleted         *time.Time `yaml:"goal_completed" json:"goal_completed"`
}

// fixtureRunPrefix starts the run id of every committed fixture.
const fixtureRunPrefix = "fixture-"

// RunID returns the run's identity: run.id when a state carries one, else the
// id of its goal, which initialization writes and an archive keeps.
func RunID(state *models.State) string {
	run, _ := state.Extra["run"].(map[string]any)
	if id, _ := run["id"].(string); id != "" {
		return id
	}
	return state.Goal.ID
}

// Build reads one run.
func Build(in Input) Report {
	r := &reader{in: in, state: in.State, tasks: map[string]*taskReading{}}
	r.start, r.end = runBounds(in.State, in.Now)
	r.readTasks()

	report := Report{RunID: RunID(in.State), Missing: slices.Clone(in.Missing)}
	if dated(&r.start) {
		report.Start = &r.start
	}
	if dated(&r.end) {
		report.End = &r.end
	}
	report.Fixture = strings.HasPrefix(report.RunID, fixtureRunPrefix)
	report.Outcome = r.outcome()
	report.Time = r.time(report.Outcome.Milestones.ImplementationSettled)
	report.Queues = r.queues()
	report.Reviews = r.reviews()
	report.Validation = r.validation()
	report.Checkpoints = r.checkpoints()
	report.Interventions = r.interventions()
	report.Usage = r.usage()
	report.Prompts = r.prompts()
	report.Safeguards = r.safeguards()
	report.Cited = r.cited(report)
	report.Targets = r.targets(report)
	report.Missing = append(report.Missing, unrecorded...)
	return report
}

// unrecorded lists what no engine record holds, whatever inputs were read.
var unrecorded = []Missing{
	{Input: "stage timings", Reason: "the engine does not record them", Affects: "admission and setup waits; the split of a command's start delay between preparation and lane wait"},
	{Input: "operator controls", Reason: "pauses, limit changes and agent restarts leave no durable trail", Affects: "interventions of those kinds"},
}

func dated(t *time.Time) bool { return t != nil && !t.IsZero() }

// runBounds returns the run's window. A bound no record gives is zero: for a
// run that ended without saying when, now would be an invented end.
func runBounds(state *models.State, now time.Time) (start, end time.Time) {
	start = state.Goal.Created
	if start.IsZero() {
		start = state.Sprint.Timeline.Started
		for _, sprint := range state.SprintHistory {
			if start.IsZero() || (!sprint.Started.IsZero() && sprint.Started.Before(start)) {
				start = sprint.Started
			}
		}
	}
	completed := state.Goal.Status == models.GoalStatusCompleted
	stopped := state.Config.Mode == models.SystemModeStopped
	sprintEnd, stop := state.Sprint.Timeline.Ended, state.Config.ModeChangedAt
	switch {
	case completed && dated(sprintEnd):
		end = *sprintEnd
	case stopped && dated(stop):
		end = *stop
	case dated(sprintEnd):
		end = *sprintEnd
	case !completed && !stopped:
		end = now
	}
	return instant(start), instant(end)
}

// instant drops what the report's millisecond unit cannot express, so that
// adjacent intervals add up to the interval they partition exactly.
func instant(t time.Time) time.Time { return t.UTC().Truncate(time.Millisecond) }

type interval struct{ from, to time.Time }

func (i interval) ms() int64 { return i.to.Sub(i.from).Milliseconds() }

// union is the time covered by at least one interval.
func union(intervals []interval) int64 {
	sorted := slices.Clone(intervals)
	slices.SortFunc(sorted, func(a, b interval) int { return a.from.Compare(b.from) })
	var total int64
	var reached time.Time
	for _, i := range sorted {
		if i.from.Before(reached) {
			i.from = reached
		}
		if i.to.After(i.from) {
			total += i.ms()
			reached = i.to
		}
	}
	return total
}

func durations(intervals []interval, evidence Evidence) Durations {
	d := Durations{Evidence: evidence}
	if len(intervals) == 0 {
		if evidence.Coverage != CoverageComplete {
			d.Evidence = unavailable("no interval was recorded")
			d.Eligible = evidence.Eligible
		}
		return d
	}
	values := make([]int64, 0, len(intervals))
	for _, i := range intervals {
		values = append(values, i.ms())
	}
	slices.Sort(values)
	rank := func(p float64) *int64 {
		v := values[max(int(math.Ceil(p*float64(len(values)))), 1)-1]
		return &v
	}
	wall := union(intervals)
	d.MedianMS, d.P95MS, d.WallClockMS = rank(0.5), rank(0.95), &wall
	return d
}
