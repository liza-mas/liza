package ops

import (
	"fmt"
	"slices"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/pipeline"
)

// PlanHandoffDomain identifies the reviewed hand-off: manual per-subtask or
// one-to-one transitions out of a planning pair whose task has output[]. Only
// these transitions need an orchestrator disposition before they run
// automatically. The zero domain with only planning pairs (PlanningPairsOnly)
// gates nothing and classifies every source as before D73.
type PlanHandoffDomain struct {
	planningPairs    map[string]bool
	gatedTransitions map[string]bool
	gatedByPair      map[string][]string
	// resolver judges declared replacement originals and selected provider
	// children; nil skips those checks.
	resolver *pipeline.Resolver
}

// PlanningPairsOnly is a domain with no reviewed hand-off, for callers that
// know only the planning pairs.
func PlanningPairsOnly(planningPairs map[string]bool) PlanHandoffDomain {
	return PlanHandoffDomain{planningPairs: planningPairs}
}

// Resolver returns the domain's pipeline resolver, or nil when it has none.
func (d PlanHandoffDomain) Resolver() models.PipelineResolver {
	if d.resolver == nil {
		return nil
	}
	return d.resolver
}

// NewPlanHandoffDomain derives the reviewed hand-off domain from the pipeline.
func NewPlanHandoffDomain(resolver *pipeline.Resolver) PlanHandoffDomain {
	domain := PlanHandoffDomain{
		planningPairs:    resolver.TransitionSourcePairs(),
		gatedTransitions: make(map[string]bool),
		gatedByPair:      make(map[string][]string),
		resolver:         resolver,
	}
	for _, td := range resolver.AllTransitions() {
		if td.Trigger != models.TransitionTriggerManual || (td.Cardinality != models.CardinalityPerSubtask && td.Cardinality != models.CardinalityOneToOne) {
			continue
		}
		source, err := resolver.TransitionSourceRolePair(td.Name)
		if err != nil {
			continue
		}
		domain.gatedTransitions[td.Name] = true
		domain.gatedByPair[source] = append(domain.gatedByPair[source], td.Name)
	}
	return domain
}

// LoadPlanHandoffDomain loads the project's pipeline and derives its domain.
func LoadPlanHandoffDomain(projectRoot string) (PlanHandoffDomain, error) {
	resolver, _, err := loadResolver(projectRoot)
	if err != nil {
		return PlanHandoffDomain{}, err
	}
	return NewPlanHandoffDomain(resolver), nil
}

// InDomain reports whether task's hand-off requires an orchestrator
// disposition. A replanned task stays in domain so its consumers still see it
// as an inadmissible upstream.
func (d PlanHandoffDomain) InDomain(task *models.Task) bool {
	return task != nil && task.AmendsPlan == "" && len(task.Output) > 0 && len(d.selectedGatedTransitions(task)) > 0
}

func (d PlanHandoffDomain) selectedGatedTransitions(task *models.Task) []string {
	var selected []string
	for _, name := range d.gatedByPair[task.RolePair] {
		if d.resolver == nil || d.resolver.TransitionApplies(name, task.Output) {
			selected = append(selected, name)
		}
	}
	return selected
}

// Pending reports whether task still has a hand-off to run. In the domain,
// that is a gated transition not yet executed, so another outgoing transition
// (an auto one) firing first does not consume it; elsewhere it is unconsumed
// planning output. A replanned task has none.
func (d PlanHandoffDomain) Pending(task *models.Task) bool {
	if !d.InDomain(task) {
		return IsUnconsumedPlanningOutput(task, d.planningPairs)
	}
	if task.Status != models.TaskStatusMerged || task.TransitionsExecuted[models.ReplannedTransition] || task.PlanHandoffRetired() {
		return false
	}
	for _, name := range d.selectedGatedTransitions(task) {
		if !task.TransitionsExecuted[name] {
			return true
		}
	}
	return false
}

// PlanningCompleteEligible reports whether task wakes PLANNING_COMPLETE: a
// pending hand-off that is not held for a human and not cycle-blocked,
// directly or through an upstream. A passed task stays eligible until it
// transitions, so a crash between its pass and the checkpoint re-wakes it.
// A plan a turn left undecided waits for new input instead, the stale-provider
// route included (D-49).
func (d PlanHandoffDomain) PlanningCompleteEligible(state *models.State, task *models.Task) bool {
	if task != nil && task.PlanGenerationFenced() {
		if d.ReadyPlanCorrection(state, task) != nil {
			return d.UndecidedHandoff(state, task) == nil
		}
		return false
	}
	if !(d.HasUnfailedHandoff(state, task) || d.needsStaleProviderReplan(state, task)) ||
		task.PlanCheckVerdictOf() == models.PlanCheckHeld ||
		models.ConcernHold(state.Tasks, task, d.Resolver(), models.ConcernHandoff) != "" ||
		IsTransitionCycleBlocked(task) || HasCycleBlockedDependency(task, state) {
		return false
	}
	return d.UndecidedHandoff(state, task) == nil
}

// needsStaleProviderReplan reports a pending reviewed hand-off whose output
// declares a stale provider. Retrying inputs cannot repair its recorded
// refusal; only the orchestrator's replan or hold disposes of it, so it stays
// routed despite the failure (ADR-0189).
func (d PlanHandoffDomain) needsStaleProviderReplan(state *models.State, task *models.Task) bool {
	if !d.InDomain(task) || !d.Pending(task) {
		return false
	}
	kind, _ := d.providerBlocker(state, task)
	return kind == upstreamReconcile
}

// HasUnfailedHandoff distinguishes work that can be retried from outstanding
// repair. Admission (review, hold and cycles) is evaluated separately. A source
// that expands automatically has no hand-off for the orchestrator to run, and a
// Deep Review report whose repairs are refused has none until that changes:
// every transition pass would skip it.
func (d PlanHandoffDomain) HasUnfailedHandoff(state *models.State, task *models.Task) bool {
	if !d.Pending(task) || deepRepairAdmission(state, task) != nil {
		return false
	}
	if !d.InDomain(task) {
		return !d.expandsAutomatically(state, task)
	}
	for _, name := range d.selectedGatedTransitions(task) {
		if !task.TransitionsExecuted[name] && d.TransitionFailure(state, task, name) == nil {
			return true
		}
	}
	return false
}

// expandsAutomatically reports whether auto transitions alone consume task's
// output: at least one is available and applies, and no manual one does. The
// automatic passes own such a source, so it needs no orchestrator checkpoint.
// Availability is the transition pass's own, no-follow-up policy included.
func (d PlanHandoffDomain) expandsAutomatically(state *models.State, task *models.Task) bool {
	if d.resolver == nil || task == nil || d.InDomain(task) {
		return false
	}
	approved, err := d.resolver.ApprovedStatus(task.RolePair)
	if err != nil {
		return false
	}
	applies := func(name string) bool {
		return d.resolver.TransitionApplies(name, task.Output) &&
			!(state.Config.NoFollowUp && d.resolver.IsPipelineTransition(name))
	}
	return slices.ContainsFunc(d.resolver.AvailableAutoTransitions(approved, task.TransitionsExecuted), applies) &&
		!slices.ContainsFunc(d.resolver.AvailableManualTransitions(approved, task.TransitionsExecuted), applies)
}

// HasPendingAutoHandoff reports a planned source that an automatic pass still
// has to expand. Like a held plan it keeps the sprint open: its children do not
// exist yet. Each auto transition counts on its own, so one that ran does not
// hide another still to run. A source no pass will expand (replanned,
// cycle-blocked, or a Deep Review report whose repairs are refused) does not
// count.
func (d PlanHandoffDomain) HasPendingAutoHandoff(state *models.State) bool {
	return slices.ContainsFunc(state.Sprint.Scope.Planned, func(id string) bool {
		task := state.FindTask(id)
		return isPlanningSource(task, d.planningPairs) && !task.TransitionsExecuted[models.ReplannedTransition] &&
			d.expandsAutomatically(state, task) &&
			!IsTransitionCycleBlocked(task) && !HasCycleBlockedDependency(task, state) &&
			deepRepairAdmission(state, task) == nil
	})
}

// HasHeldPlan reports whether a planned task is held for a human action. A
// held plan keeps the sprint open: its children do not exist yet.
func HasHeldPlan(state *models.State) bool {
	for _, id := range state.Sprint.Scope.Planned {
		task := state.FindTask(id)
		if task != nil && task.Status == models.TaskStatusMerged &&
			task.PlanCheckVerdictOf() == models.PlanCheckHeld && !task.TransitionsExecuted[models.ReplannedTransition] {
			return true
		}
	}
	return false
}

// GatesTransition reports whether running transitionName from task needs an
// orchestrator disposition.
func (d PlanHandoffDomain) GatesTransition(task *models.Task, transitionName string) bool {
	return d.InDomain(task) && d.gatedTransitions[transitionName] &&
		(d.resolver == nil || d.resolver.TransitionApplies(transitionName, task.Output))
}

// Classify returns task's hand-off class and, for classes that name one, the
// blocker (the hold's ask, or the upstream chain that prevents admission).
// A needs_review task also reports the upstream blocker that would refuse a
// pass.
func (d PlanHandoffDomain) Classify(state *models.State, task *models.Task) (models.PlanHandoffClass, string) {
	if task != nil && task.AmendsPlan == "" && task.PlanAmendment != nil && task.PlanAmendment.Pending != "" {
		if correction := d.ReadyPlanCorrection(state, task); correction != nil {
			return models.PlanHandoffAmendmentReady, "pending correction ready for adoption/replacement: " + correction.ID
		}
		if task.PlanCheckVerdictOf() == models.PlanCheckHeld {
			return models.PlanHandoffHeld, task.PlanCheck.Ask
		}
		return models.PlanHandoffWaitingUpstream, "reviewed correction pending: " + task.PlanAmendment.Pending
	}
	if !d.Pending(task) {
		return models.PlanHandoffNotSource, ""
	}
	if task.PlanCheckVerdictOf() != models.PlanCheckHeld {
		if id := models.ConcernHold(state.Tasks, task, d.Resolver(), models.ConcernHandoff); id != "" {
			return models.PlanHandoffConcernHeld, id
		}
	}
	if !d.InDomain(task) {
		return models.PlanHandoffOutOfDomain, ""
	}
	switch task.PlanCheckVerdictOf() {
	case models.PlanCheckHeld:
		return models.PlanHandoffHeld, task.PlanCheck.Ask
	case models.PlanCheckPassed:
		kind, blocker := d.upstreamBlocker(state, task, map[string]bool{task.ID: true})
		if replaced, replacedBlocker := d.replacementBlocker(state, task); replaced > kind {
			kind, blocker = replaced, replacedBlocker
		}
		if stale, staleBlocker := d.providerBlocker(state, task); stale > kind {
			kind, blocker = stale, staleBlocker
		}
		switch kind {
		case upstreamReconcile:
			return models.PlanHandoffNeedsReconciliation, blocker
		case upstreamWaiting:
			return models.PlanHandoffWaitingUpstream, blocker
		default:
			return models.PlanHandoffPassed, ""
		}
	default:
		_, blocker := d.upstreamBlocker(state, task, map[string]bool{task.ID: true})
		// Only a permanent replacement blocker refuses a pass: an original
		// still in flight may yet become supersedable.
		if replaced, replacedBlocker := d.replacementBlocker(state, task); blocker == "" && replaced == upstreamReconcile {
			blocker = replacedBlocker
		}
		if blocker == "" {
			_, blocker = d.providerBlocker(state, task)
		}
		return models.PlanHandoffNeedsReview, blocker
	}
}

// ReadyPlanCorrection routes terminal review work back to the orchestrator.
// It never authorizes generation or releases a hold; apply/recovery still
// revalidate their full admission boundaries under the state lock.
func (d PlanHandoffDomain) ReadyPlanCorrection(state *models.State, task *models.Task) *models.Task {
	if state == nil || task == nil || task.Status != models.TaskStatusMerged || task.AmendsPlan != "" || task.PlanAmendment == nil || task.PlanAmendment.Pending == "" || task.TransitionsExecuted[models.ReplannedTransition] || task.PlanHandoffRetired() {
		return nil
	}
	correction := state.FindTask(task.PlanAmendment.Pending)
	if correction != nil && correction.AmendsPlan == task.ID && correction.RolePair == task.RolePair && (correction.Status == models.TaskStatusMerged || correction.Status == models.TaskStatusAbandoned) {
		return correction
	}
	return nil
}

// providerBlocker judges the providers the plan's outputs declare and their
// selected children. Indexes do not transfer to a replacement (ADR-0181), so a
// missing or retired provider, or a selected child retired permanently, leaves
// the reviewed content stale: the plan must be replanned (ADR-0185, ADR-0186).
// The first such declaration is reported.
func (d PlanHandoffDomain) providerBlocker(state *models.State, task *models.Task) (upstreamKind, string) {
	for i, entry := range task.Output {
		for _, dep := range entry.ProviderDependencies {
			if state.FindTask(dep.ProviderTask) == nil {
				return upstreamReconcile, fmt.Sprintf("output[%d] declares provider %s, which does not exist", i, dep.ProviderTask)
			}
			switch id, child := staleProviderReference(state, d.resolver, dep); {
			case child:
				return upstreamReconcile, fmt.Sprintf("output[%d] declares provider %s whose selected child %s was retired", i, dep.ProviderTask, id)
			case id != "":
				return upstreamReconcile, fmt.Sprintf("output[%d] declares retired provider %s", i, dep.ProviderTask)
			}
		}
	}
	return upstreamAdmissible, ""
}

// replacementBlocker judges the tasks the plan's outputs supersede (ADR-0161).
// A missing or terminal original can never be retired — a delivered one means
// the plan is stale — so the plan must be replanned. A live original that is
// not yet supersedable (claimed, in review, approved) is a wait. The first
// output of the worst kind is reported.
func (d PlanHandoffDomain) replacementBlocker(state *models.State, task *models.Task) (upstreamKind, string) {
	if d.resolver == nil {
		return upstreamAdmissible, ""
	}
	worst, blocker := upstreamAdmissible, ""
	for i, entry := range task.Output {
		if entry.Supersedes == "" {
			continue
		}
		kind, text := upstreamAdmissible, ""
		switch original := state.FindTask(entry.Supersedes); {
		case original == nil:
			kind, text = upstreamReconcile, fmt.Sprintf("output[%d] supersedes %s, which does not exist", i, entry.Supersedes)
		case original.Status.IsTerminal():
			kind, text = upstreamReconcile, fmt.Sprintf("output[%d] supersedes %s, which is already %s", i, entry.Supersedes, original.Status)
		case !replacementEligible(original, d.resolver):
			kind, text = upstreamWaiting, fmt.Sprintf("output[%d] supersedes %s, which is still %s", i, entry.Supersedes, original.Status)
		}
		if kind > worst {
			worst, blocker = kind, text
		}
	}
	return worst, blocker
}

// awaitsUpstream reports whether a planning dependency of task has not run its
// own hand-off, whatever the reason: not merged yet, still pending (undecided,
// held, refused), replanned or retired. Task's children would inherit no
// dependency on that upstream's. Unlike upstreamBlocker it trusts no admission.
// Task's dependencies must be canonical.
func (d PlanHandoffDomain) awaitsUpstream(state *models.State, task *models.Task) bool {
	return slices.ContainsFunc(task.DependsOn, func(id string) bool {
		dep := state.FindTask(id)
		switch {
		case dep == nil:
			return false
		case dep.Status == models.TaskStatusMerged:
			// The named correction may depend on the original it replaces (ADR-0159).
			if dep.PlanCheckVerdictOf() == models.PlanCheckReplaced && dep.PlanCheck.ReplacedBy == task.ID {
				return false
			}
			return d.InDomain(dep) && (d.Pending(dep) || dep.TransitionsExecuted[models.ReplannedTransition] || dep.PlanHandoffRetired())
		default:
			return !dep.Status.IsTerminal() && len(d.gatedByPair[dep.RolePair]) > 0
		}
	})
}

type upstreamKind int

const (
	upstreamAdmissible upstreamKind = iota
	upstreamWaiting
	upstreamReconcile
)

// upstreamBlocker walks task's in-domain planning dependencies. A replanned
// or held upstream, or a passed one blocked by either or by a stale provider
// declaration, needs reconciliation;
// an upstream awaiting review makes the task wait. Dependencies outside the
// domain, non-merged ones and already-transitioned ones are admissible, as
// before D73; so is one whose gated hand-off already ran. The worst finding
// wins; the first of that kind is reported.
func (d PlanHandoffDomain) upstreamBlocker(state *models.State, task *models.Task, visiting map[string]bool) (upstreamKind, string) {
	worst, blocker := upstreamAdmissible, ""
	note := func(kind upstreamKind, text string) {
		if kind > worst {
			worst, blocker = kind, text
		}
	}
	for _, depID := range task.DependsOn {
		dep := state.FindTask(depID)
		if visiting[depID] || !d.InDomain(dep) || dep.Status != models.TaskStatusMerged {
			continue
		}
		if dep.TransitionsExecuted[models.ReplannedTransition] {
			note(upstreamReconcile, fmt.Sprintf("upstream %s was replanned", depID))
			continue
		}
		if !d.Pending(dep) {
			continue
		}
		switch dep.PlanCheckVerdictOf() {
		case models.PlanCheckHeld:
			note(upstreamReconcile, fmt.Sprintf("upstream %s is held: %s", depID, dep.PlanCheck.Ask))
		case models.PlanCheckPassed:
			visiting[depID] = true
			kind, inner := d.upstreamBlocker(state, dep, visiting)
			delete(visiting, depID)
			// A stale provider declaration keeps the upstream childless, so
			// this plan would inherit no barrier from it (ADR-0185).
			if stale, staleText := d.providerBlocker(state, dep); stale > kind {
				kind, inner = stale, staleText
			}
			if kind != upstreamAdmissible {
				note(kind, fmt.Sprintf("upstream %s: %s", depID, inner))
			}
		default:
			note(upstreamWaiting, fmt.Sprintf("upstream %s awaits plan review", depID))
		}
	}
	return worst, blocker
}
