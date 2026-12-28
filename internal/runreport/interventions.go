package runreport

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/models"
)

// Class says what kind of decision one intervention was.
type Class struct {
	// Automation: automatable, assisted or manual.
	Automation string `yaml:"automation" json:"automation"`
	// Authority: engine_rule, operator or owner, the least that could decide it.
	Authority string `yaml:"authority" json:"authority"`
	// Reversibility: reversible, costly or irreversible.
	Reversibility string `yaml:"reversibility" json:"reversibility"`
	// Judgment: none, confirm or required.
	Judgment string `yaml:"judgment" json:"judgment"`
}

const (
	automatable = "automatable"
	assisted    = "assisted"
	manual      = "manual"

	engineRule = "engine_rule"
	operator   = "operator"
	owner      = "owner"

	reversible   = "reversible"
	costly       = "costly"
	irreversible = "irreversible"

	noJudgment       = "none"
	confirmJudgment  = "confirm"
	requiredJudgment = "required"
)

func (c Class) validate() error {
	for _, field := range []struct {
		name, value string
		allowed     []string
	}{
		{"automation", c.Automation, []string{automatable, assisted, manual}},
		{"authority", c.Authority, []string{engineRule, operator, owner}},
		{"reversibility", c.Reversibility, []string{reversible, costly, irreversible}},
		{"judgment", c.Judgment, []string{noJudgment, confirmJudgment, requiredJudgment}},
	} {
		if !slices.Contains(field.allowed, field.value) {
			return fmt.Errorf("%s must be one of %s", field.name, strings.Join(field.allowed, ", "))
		}
	}
	return nil
}

// Routine interventions are the ones better tooling could remove: reversible,
// within the operator's authority and needing no judgment beyond a check.
func (c Class) Routine() bool {
	return c.Reversibility == reversible && c.Authority != owner && c.Judgment != requiredJudgment
}

// Classification is an observer's class for one intervention, by Ref.
type Classification struct {
	Ref   string `yaml:"ref" json:"ref"`
	Class `yaml:",inline"`
}

// defaultClasses covers the kinds whose record has one possible meaning. Notes
// and unblocks are free text, and any other operator event is unknown here:
// they stay unclassified until an observer classifies them.
var defaultClasses = map[string]Class{
	string(models.TaskEventPlanCheck):               {assisted, operator, reversible, requiredJudgment},
	string(models.TaskEventPlanAmendment):           {assisted, operator, reversible, requiredJudgment},
	string(models.TaskEventDependenciesRewritten):   {assisted, operator, reversible, confirmJudgment},
	string(models.TaskEventDependencyDeferred):      {assisted, operator, reversible, confirmJudgment},
	string(models.TaskEventArchRefRepaired):         {assisted, operator, reversible, confirmJudgment},
	string(models.TaskEventBlockedRecoveryReleased): {assisted, operator, reversible, confirmJudgment},
	string(models.TaskEventClaimReleased):           {automatable, engineRule, reversible, noJudgment},
	string(models.TaskEventDoerClaimReleased):       {automatable, engineRule, reversible, noJudgment},
	string(models.TaskEventReviewClaimReleased):     {automatable, engineRule, reversible, noJudgment},
	string(models.TaskEventRecoveredFresh):          {assisted, operator, costly, confirmJudgment},
	kindIntegrationBudget:                           {assisted, owner, reversible, requiredJudgment},
	kindBatchForce:                                  {automatable, operator, reversible, confirmJudgment},
	kindBatchAbort:                                  {assisted, operator, reversible, confirmJudgment},
}

const (
	// refTime is the time in a Ref: UTC milliseconds.
	refTime = "2006-01-02T15:04:05.000Z"

	kindNote       = "note"
	kindBatchForce = "batch-force"
	kindBatchAbort = "batch-abort"

	kindIntegrationBudget = "integration-budget"

	// abortedByOperator is the end reason of a batch an operator aborted.
	abortedByOperator = "aborted_by_operator"
	// humanNoteOperation marks a note a person sent; other notes are audit
	// entries the engine wrote.
	humanNoteOperation = "add-human-note"
)

// Population is a set of interventions whose record can be complete on its own.
type Population string

const (
	// PopulationDecisions are notes and task-level decisions.
	PopulationDecisions Population = "decisions"
	// PopulationBatchControl are forced and aborted validation batches.
	PopulationBatchControl Population = "batch_control"
)

// Intervention is one recorded act of a person on the run.
type Intervention struct {
	// Ref identifies the act: note:<time>, <event>:<task>:<time>,
	// integration-budget:<budget>:<number>, batch-force:<id> or batch-abort:<id>.
	Ref        string     `yaml:"ref" json:"ref"`
	Kind       string     `yaml:"kind" json:"kind"`
	Population Population `yaml:"population" json:"population"`
	Class      *Class     `yaml:"class,omitempty" json:"class,omitempty"`
}

// Interventions is what people did to the run.
type Interventions struct {
	Total       int               `yaml:"total" json:"total"`
	Kinds       []InterventionRow `yaml:"kinds" json:"kinds"`
	Populations []PopulationRow   `yaml:"populations" json:"populations"`
	ByClass     map[string]int    `yaml:"by_class" json:"by_class"`
	Items       []Intervention    `yaml:"items" json:"items"`
	// JournalCostEntries is context from the operator's journal, not a count
	// of interventions.
	JournalCostEntries *int `yaml:"journal_cost_entries,omitempty" json:"journal_cost_entries,omitempty"`
	Evidence           `yaml:",inline"`
}

// InterventionRow totals one kind.
type InterventionRow struct {
	Kind         string `yaml:"kind" json:"kind"`
	Count        int    `yaml:"count" json:"count"`
	Routine      int    `yaml:"routine" json:"routine"`
	Unclassified int    `yaml:"unclassified" json:"unclassified"`
}

// PopulationRow is one population's routine count. It is a baseline only when
// Established: every event known and classified. Otherwise Gap says what is
// missing and the count is provisional.
type PopulationRow struct {
	Population  Population `yaml:"population" json:"population"`
	Count       int        `yaml:"count" json:"count"`
	Routine     int        `yaml:"routine" json:"routine"`
	Established bool       `yaml:"established" json:"established"`
	Gap         string     `yaml:"gap,omitempty" json:"gap,omitempty"`
}

// deletedTaskNote is the audit entry left when a task, history included, is
// deleted.
var deletedTaskNote = regexp.MustCompile(`^Task \S+ deleted \(was `)

func (r *reader) collectInterventions() (items []Intervention, deletedTasks int) {
	stamp := func(t time.Time) string { return instant(t).Format(refTime) }
	for _, note := range r.state.HumanNotes {
		if deletedTaskNote.MatchString(note.Message) {
			deletedTasks++
		}
		if note.Extra["operation"] == humanNoteOperation {
			items = append(items, Intervention{Ref: "note:" + stamp(note.Timestamp), Kind: kindNote, Population: PopulationDecisions})
		}
	}
	for _, task := range r.ordered {
		for _, entry := range task.history {
			byPerson := entry.Agent != nil && (*entry.Agent == "operator" || *entry.Agent == "human")
			// Only an operator command starts a fresh recovery, and its record
			// names no actor.
			if !byPerson && entry.Event != models.TaskEventRecoveredFresh {
				continue
			}
			items = append(items, Intervention{
				Ref: fmt.Sprintf("%s:%s:%s", entry.Event, task.ID, stamp(entry.Time)), Kind: string(entry.Event), Population: PopulationDecisions,
			})
		}
	}
	for _, change := range r.state.IntegrationBudgetChanges {
		items = append(items, Intervention{
			Ref: fmt.Sprintf("%s:%s:%d", kindIntegrationBudget, change.Budget, change.Number), Kind: kindIntegrationBudget, Population: PopulationDecisions,
		})
	}
	for _, batch := range r.ledger().Outcomes() {
		if batch.Forced {
			items = append(items, Intervention{Ref: fmt.Sprintf("%s:%d", kindBatchForce, batch.ID), Kind: kindBatchForce, Population: PopulationBatchControl})
		}
		if batch.EndReason == abortedByOperator {
			items = append(items, Intervention{Ref: fmt.Sprintf("%s:%d", kindBatchAbort, batch.ID), Kind: kindBatchAbort, Population: PopulationBatchControl})
		}
	}
	return items, deletedTasks
}

// UnknownInterventionRefs returns the classified refs the run has no
// intervention for.
func UnknownInterventionRefs(in Input) []string {
	if in.Observations == nil {
		return nil
	}
	r := &reader{in: in, state: in.State, tasks: map[string]*taskReading{}}
	r.start, r.end = runBounds(in.State, in.Now)
	r.readTasks()
	items, _ := r.collectInterventions()
	var unknown []string
	for _, classification := range in.Observations.Interventions {
		if !slices.ContainsFunc(items, func(item Intervention) bool { return item.Ref == classification.Ref }) {
			unknown = append(unknown, classification.Ref)
		}
	}
	return unknown
}

func (r *reader) interventions() Interventions {
	items, deletedTasks := r.collectInterventions()
	observed := map[string]Class{}
	out := Interventions{Total: len(items), ByClass: map[string]int{}}
	if o := r.in.Observations; o != nil {
		out.JournalCostEntries = o.JournalCostEntries
		for _, classification := range o.Interventions {
			observed[classification.Ref] = classification.Class
		}
	}

	kinds := map[string]*InterventionRow{}
	decisions := PopulationRow{Population: PopulationDecisions}
	control := PopulationRow{Population: PopulationBatchControl}
	unclassified, classified := 0, 0
	for i := range items {
		item := &items[i]
		class, known := observed[item.Ref]
		if !known {
			class, known = defaultClasses[item.Kind]
		}
		row := kinds[item.Kind]
		if row == nil {
			row = &InterventionRow{Kind: item.Kind}
			kinds[item.Kind] = row
		}
		population := &decisions
		if item.Population == PopulationBatchControl {
			population = &control
		}
		row.Count++
		population.Count++
		if !known {
			row.Unclassified++
			if item.Population == PopulationDecisions {
				unclassified++
			}
			continue
		}
		classified++
		item.Class = &class
		if class.Routine() {
			row.Routine++
			population.Routine++
		}
		out.ByClass["automation:"+class.Automation]++
		out.ByClass["authority:"+class.Authority]++
		out.ByClass["reversibility:"+class.Reversibility]++
		out.ByClass["judgment:"+class.Judgment]++
	}

	switch {
	case unclassified > 0:
		decisions.Gap = fmt.Sprintf("%d are not classified", unclassified)
	case deletedTasks > 0:
		decisions.Gap = fmt.Sprintf("%d tasks were deleted with their history", deletedTasks)
	}
	if lost := r.lostBatches(); lost > 0 {
		control.Gap = fmt.Sprintf("the record of %d batches is lost", lost)
	}
	decisions.Established, control.Established = decisions.Gap == "", control.Gap == ""
	out.Items = items
	out.Kinds = sortedValues(kinds, func(a, b InterventionRow) int {
		return cmp.Or(b.Count-a.Count, cmp.Compare(a.Kind, b.Kind))
	})
	out.Populations = []PopulationRow{decisions, control}
	out.Evidence = computed("task history, human notes, integration budget changes and batch ledger", classified, len(items))
	return out
}

func (r *reader) lostBatches() int {
	ledger := r.ledger()
	return ledger.HighestBatchID() - len(ledger.Outcomes())
}
