package commands

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/alerts"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/pipeline"
	"github.com/liza-mas/liza/internal/providersignal"
	"github.com/liza-mas/liza/internal/rolemodels"
	"github.com/liza-mas/liza/internal/roles"
)

// A switch of the reviewers' provider leaves two questions, each with its own
// alert, and is closed once both are answered:
//
//   - do its reviewers claim? SWITCHED PROVIDER NOT CLAIMING, once work has
//     waited one reviewer poll interval without any claim since the switch;
//   - do its sessions start? SWITCHED PROVIDER FAILING, once a session failed
//     and none was answered since the switch.
//
// They are independent: a claim says nothing about the session that follows it,
// and one reviewer's failed session says nothing about another one's claim.

// StateCache keys of the switched-provider checks.
const (
	switchedProviderWaitKey    = "switched-provider-wait:"
	switchedProviderAlertKey   = "switched-provider-alert:"
	switchedProviderWarningKey = "switched-provider-warning:"
)

type switchedProviderCheck struct {
	state  *models.State
	pr     models.PipelineResolver
	config WatchConfig
	file   rolemodels.File
	now    time.Time
}

// checkSwitchedProviders records the providers the reviewer selections run and
// alerts on a switched one that is not proven. Without a pipeline or a readable
// models.yaml, which pool repair reports, it does nothing.
func checkSwitchedProviders(state *models.State, pr models.PipelineResolver, config WatchConfig) []Alert {
	if state == nil || pr == nil {
		return nil
	}
	c := &switchedProviderCheck{state: state, pr: pr, config: config, now: watchNow().UTC()}
	record, err := c.updateRecord()
	c.warnOnce(err)
	if err != nil {
		return nil
	}
	var raised []Alert
	waiting := map[string]bool{}
	for _, selection := range record.Selections {
		if !selection.Current.unproven() {
			continue
		}
		evidence, err := providersignal.ReviewerLaunchEvidence(config.ProjectRoot, selection.Role, selection.Current.entry())
		if err != nil {
			evidence = providersignal.LaunchEvidence{} // rewritten by the next session
		}
		if !evidence.FailedAt.After(selection.Current.Since) {
			evidence.FailedAt = time.Time{}
		}
		raised = append(raised, c.checkClaiming(selection, evidence, waiting)...)
		raised = append(raised, c.checkFailing(selection, evidence)...)
	}
	maps.DeleteFunc(config.StateCache, func(key string, _ time.Time) bool {
		return strings.HasPrefix(key, switchedProviderWaitKey) && !waiting[key]
	})
	return raised
}

// updateRecord brings the record up to date and writes it when something
// changed. The write decides again under the lock, from the files as they are
// then: what was read before it may be a switch-provider half done.
func (c *switchedProviderCheck) updateRecord() (providerSwitchRecord, error) {
	reviewers := reviewerRoles(c.pr)
	var next providerSwitchRecord
	observe := func() (changed bool, err error) {
		var record providerSwitchRecord
		record, next, c.file, err = currentSwitchRecord(c.config.ProjectRoot, reviewers, c.now)
		if err != nil {
			return false, err
		}
		c.addProof(next)
		return !record.unchanged(next), nil
	}
	if changed, err := observe(); err != nil || !changed {
		return next, err
	}
	err := withProviderSwitchLock(c.config.ProjectRoot, func() error {
		changed, err := observe()
		if err != nil || !changed {
			return err
		}
		return next.write(c.config.ProjectRoot)
	})
	return next, err
}

// addProof answers the open questions that claims and sessions since the switch
// already settle.
func (c *switchedProviderCheck) addProof(record providerSwitchRecord) {
	for i := range record.Selections {
		current := &record.Selections[i].Current
		if !current.unproven() {
			continue
		}
		if current.ClaimedAt.IsZero() {
			current.ClaimedAt = c.firstClaim(record.Selections[i])
		}
		if current.AnsweredAt.IsZero() {
			evidence, err := providersignal.ReviewerLaunchEvidence(c.config.ProjectRoot, record.Selections[i].Role, current.entry())
			if err == nil && evidence.AnsweredAt.After(current.Since) {
				current.AnsweredAt = evidence.AnsweredAt
			}
		}
	}
}

// firstClaim is when the switched entry first got a review since the switch,
// whatever became of it. A claim is dated by its assignment.
func (c *switchedProviderCheck) firstClaim(selection switchedSelection) time.Time {
	var first time.Time
	for i := range c.state.Tasks {
		for _, event := range c.state.Tasks[i].History {
			claim := event.ReviewClaim
			if claim == nil || claim.Role != selection.Role || !selection.Current.entry().Matches(claim.Provider, claim.Model) ||
				claim.AssignedAt.Before(selection.Current.Since) || !c.reviewsAt(selection, claim.Slot-1) {
				continue
			}
			if first.IsZero() || claim.AssignedAt.Before(first) {
				first = claim.AssignedAt
			}
		}
	}
	return first
}

// reviewsAt reports whether the selection gives the review after approvals
// earlier ones: a single entry any review, a list item its own, the last item
// every later one.
func (c *switchedProviderCheck) reviewsAt(selection switchedSelection, approvals int) bool {
	if selection.Item == 0 {
		return true
	}
	entries, _ := reviewerEntries(c.file, selection.Role)
	return min(approvals+1, len(entries)) == selection.Item
}

// waitingTasks are the reviews only the switched entry's reviewers would take.
func (c *switchedProviderCheck) waitingTasks(selection switchedSelection) []string {
	var ids []string
	for i := range c.state.Tasks {
		task := &c.state.Tasks[i]
		if task.Status.IsTerminal() || task.RolePair == "" || !c.reviewsAt(selection, len(task.Approvals)) {
			continue
		}
		role, err := c.pr.ReviewerRole(task.RolePair)
		if err == nil && role == selection.Role && models.IsRoleTaskReady(c.state, task, role, c.pr, c.now) {
			ids = append(ids, task.ID)
		}
	}
	slices.Sort(ids)
	return ids
}

// checkClaiming alerts once work has waited one reviewer poll interval without
// a claim since the switch. The wait starts at the first check that sees such
// work and starts again when it is gone or the run is not running. It does not
// ask whether an agent could be started: a full role is one way to be stuck.
func (c *switchedProviderCheck) checkClaiming(selection switchedSelection, evidence providersignal.LaunchEvidence, waiting map[string]bool) []Alert {
	if !selection.Current.ClaimedAt.IsZero() || !c.state.Config.Mode.IsRunning() {
		return nil
	}
	tasks := c.waitingTasks(selection)
	if len(tasks) == 0 {
		return nil
	}
	key := switchedProviderWaitKey + selection.identity()
	waiting[key] = true
	since, seen := c.config.StateCache[key]
	if !seen {
		c.config.StateCache[key] = c.now
		return nil
	}
	waited := c.now.Sub(since)
	if waited < c.reviewerPollInterval(selection.Role) {
		return nil
	}
	kind, observed := c.observedAgents(selection)
	return c.raise(alerts.CategorySwitchedProviderNotClaiming, selection, kind, evidence,
		fmt.Sprintf("no claim since the switch while %d review(s) waited %s (%s); %s", len(tasks), waited.Truncate(time.Second), strings.Join(tasks, ", "), observed))
}

// checkFailing alerts once a session of the switched entry failed and none was
// answered since the switch.
func (c *switchedProviderCheck) checkFailing(selection switchedSelection, evidence providersignal.LaunchEvidence) []Alert {
	if !selection.Current.AnsweredAt.IsZero() || evidence.FailedAt.IsZero() {
		return nil
	}
	return c.raise(alerts.CategorySwitchedProviderFailing, selection, string(evidence.FailedCode), evidence,
		"its reviewer sessions fail and none was answered since the switch")
}

// observedAgents names what the pool shows about the switched entry, and the
// kind of that observation.
func (c *switchedProviderCheck) observedAgents(selection switchedSelection) (kind, observed string) {
	window := agentLivenessWindow(c.state.Config)
	var matching, holders []string
	occupied := 0
	for _, id := range slices.Sorted(maps.Keys(c.state.Agents)) {
		agent := c.state.Agents[id]
		if agent.Role != selection.Role {
			continue
		}
		if agentHasLiveRegistration(agent, c.now, window) && selection.Current.entry().Matches(agent.Provider, agent.Model) {
			matching = append(matching, id)
		}
		if ops.AgentProcessOwnership(id, agent, c.now, window).Occupied() {
			occupied++
			holders = append(holders, id+" on "+DescribeEntry(rolemodels.Entry{CLI: agent.Provider, Model: agent.Model}))
		}
	}
	if len(matching) > 0 {
		return "registered", "registered but not claiming: " + strings.Join(matching, ", ")
	}
	roleMax := 0
	if resolver, ok := c.pr.(maxInstancesResolver); ok {
		roleMax, _ = resolver.MaxInstances(selection.Role)
	}
	if occupied > 0 && occupied >= models.EffectiveMaxInstances(roleMax, c.state.Config.MaxInstances) {
		return "held", "the role's agent slots are held by " + strings.Join(holders, ", ")
	}
	return "absent", "no agent of this provider is registered"
}

// roleTimeoutsResolver is the part of the pipeline that gives a role's wait.
type roleTimeoutsResolver interface {
	RoleTimeouts(role string) (*pipeline.ResolvedTimeouts, error)
}

// reviewerPollInterval is how often a waiting reviewer of role looks for work,
// resolved as the reviewer itself does.
func (c *switchedProviderCheck) reviewerPollInterval(role string) time.Duration {
	if seconds := c.state.Config.ReviewerPollInterval; seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if resolver, ok := c.pr.(roleTimeoutsResolver); ok {
		if timeouts, err := resolver.RoleTimeouts(role); err == nil && timeouts.PollInterval > 0 {
			return timeouts.PollInterval
		}
	}
	return models.DefaultReviewerPollInterval * time.Second
}

// identity names one switch: a switch back and forth gives three of them.
func (s switchedSelection) identity() string {
	return fmt.Sprintf("%s#%d|%s|%s|%s", s.Role, s.Item, s.Current.CLI, s.Current.Model, s.Current.Since.UTC().Format(time.RFC3339Nano))
}

// raise returns the alert unless this watcher already raised it; its OnceKey
// keeps it to one log line across watchers and restarts.
func (c *switchedProviderCheck) raise(category alerts.Category, selection switchedSelection, kind string, evidence providersignal.LaunchEvidence, observed string) []Alert {
	once := category.String() + alertIdentitySeparator + selection.identity() + alertIdentitySeparator + kind
	if _, seen := c.config.StateCache[switchedProviderAlertKey+once]; seen {
		return nil
	}
	c.config.StateCache[switchedProviderAlertKey+once] = c.now
	return []Alert{{
		Timestamp: c.now,
		Level:     AlertLevelWarning,
		Category:  category.String(),
		Message:   c.describe(selection, evidence, observed),
		OnceKey:   once,
	}}
}

// describe states what was observed, then the switch, its preflight and the last
// failed launch as separate facts, then the way back.
func (c *switchedProviderCheck) describe(selection switchedSelection, evidence providersignal.LaunchEvidence, observed string) string {
	current := selection.Current
	name := selection.Role
	if selection.Item > 0 {
		name = fmt.Sprintf("%s item %d", name, selection.Item)
	}
	preflight := "not preflighted (" + paths.ModelsFileName + " was edited)"
	if !current.PreflightedAt.IsZero() {
		preflight = "preflight passed at " + current.PreflightedAt.UTC().Format(time.RFC3339)
	}
	failed := "none recorded"
	if !evidence.FailedAt.IsZero() {
		failed = fmt.Sprintf("%s at %s", evidence.FailedCode, evidence.FailedAt.UTC().Format(time.RFC3339))
	}
	previous := rolemodels.Entry{CLI: current.PreviousCLI, Model: current.PreviousModel}
	if previous.CLI == "" {
		previous = otherCLI
	}
	target := string(roles.RoleTypeReviewer)
	if _, own := c.file.Roles[selection.Role]; own {
		target = selection.Role
	}
	return fmt.Sprintf("%s on %s: %s; switched at %s, %s; last failed launch: %s; switch back with `%s`",
		name, DescribeEntry(current.entry()), observed, current.Since.UTC().Format(time.RFC3339), preflight, failed,
		switchProviderCommand(target, selection.Item, previous))
}

// warnOnce prints a record failure once until the next clean check.
func (c *switchedProviderCheck) warnOnce(err error) {
	key := ""
	if err != nil {
		key = switchedProviderWarningKey + err.Error()
	}
	_, seen := c.config.StateCache[key]
	maps.DeleteFunc(c.config.StateCache, func(cached string, _ time.Time) bool {
		return strings.HasPrefix(cached, switchedProviderWarningKey) && cached != key
	})
	if err == nil || seen {
		return
	}
	c.config.StateCache[key] = c.now
	if c.config.WarnWriter != nil {
		fmt.Fprintf(c.config.WarnWriter, "WARNING: provider switch check left for the next tick: %v\n", err)
	}
}
