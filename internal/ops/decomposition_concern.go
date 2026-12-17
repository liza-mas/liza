package ops

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/pipeline"
)

// ReportDecompositionConcern publishes the wake and work restriction together.
// The completion lock orders that publication against fresh integration ref
// updates. Claims and generation are already ordered by the state transaction.
func ReportDecompositionConcern(root string, authority models.AgentAuthority, input models.ConcernInput) (models.ConcernReport, error) {
	var result models.ConcernReport
	if len(input.Work) == 0 {
		input.Work = nil
	}
	if len(input.Handoffs) == 0 {
		input.Handoffs = nil
	}
	if err := validateConcernInput(input); err != nil {
		return result, err
	}
	resolver, _, err := loadResolver(root)
	if err != nil {
		return result, err
	}
	bb := db.For(paths.New(root).StatePath())
	err = withEffectiveIntegrationCompletionLinearization(root, "report decomposition concern", func() error {
		return ModifyWithAgentAuthority(bb, authority, func(state *models.State) error {
			_, previous := findConcern(state, input.ID)
			if previous != nil {
				if previous.Reporter != authority.ID || !reflect.DeepEqual(previous.Input, input) {
					return &PreconditionError{Reason: "concern ID is already bound to another report"}
				}
				result = *previous
				return nil
			}
			now := time.Now().UTC()
			parent, err := admitConcernReport(state, resolver, authority.ID, input, now)
			if err != nil {
				return err
			}
			result = models.ConcernReport{Input: input, Reporter: authority.ID, ReportedAt: now}
			affected := models.AffectedConcernWork(state.Tasks, result, resolver)
			for i := range state.Tasks {
				if affected[state.Tasks[i].ID] {
					result.AffectedWork = append(result.AffectedWork, state.Tasks[i].ID)
				}
			}
			for i := range parent.DecompositionConcerns {
				group := &parent.DecompositionConcerns[i]
				if group.Revision == input.Revision {
					group.Reports = append(group.Reports, result)
					return nil
				}
			}
			parent.DecompositionConcerns = append(parent.DecompositionConcerns, models.DecompositionConcern{
				Revision: input.Revision, Reports: []models.ConcernReport{result},
			})
			return nil
		})
	})
	return result, err
}

func validateConcernInput(input models.ConcernInput) error {
	ids := append([]string{input.ID, input.TaskID, input.ParentID}, input.Work...)
	ids = append(ids, input.Handoffs...)
	for _, id := range ids {
		if err := paths.ValidateTaskID(id); err != nil {
			return &PreconditionError{Reason: fmt.Sprintf("invalid concern identifier %q: %v", id, err)}
		}
	}
	if strings.TrimSpace(input.Revision) == "" || strings.TrimSpace(input.Evidence) == "" ||
		strings.TrimSpace(input.Consequence) == "" || strings.TrimSpace(input.Ask) == "" {
		return &PreconditionError{Reason: "parent revision, evidence, consequence and question or recommendation are required"}
	}
	if len(input.Work)+len(input.Handoffs) == 0 {
		return &PreconditionError{Reason: "name at least one affected work root or handoff"}
	}
	return nil
}

func admitConcernReport(state *models.State, resolver *pipeline.Resolver, actor string, input models.ConcernInput, now time.Time) (*models.Task, error) {
	origin := state.FindTask(input.TaskID)
	parent := state.FindTask(input.ParentID)
	if !planningConcernTask(origin, resolver) || !canReportConcern(state, resolver, origin, actor, now) {
		return nil, &PreconditionError{Reason: "a current child planning doer or reviewer must own the reporting task"}
	}
	if !planningConcernTask(parent, resolver) || parent.Status != models.TaskStatusMerged ||
		origin.ID == parent.ID || !concernDescendsFrom(state, origin.ID, parent.ID) {
		return nil, &PreconditionError{Reason: "parent decision must be an inherited, merged planning task"}
	}
	current, err := EffectivePlanReview(state, parent)
	if err != nil {
		return nil, err
	}
	revision := optionalValue(current.ReviewCommit)
	if revision == "" || input.Revision != revision {
		return nil, &PreconditionError{
			Reason:  "concern does not cite the current reviewed parent decision",
			Details: map[string]any{"parent_id": parent.ID, "review_commit": revision},
		}
	}
	for _, id := range input.Work {
		if id == parent.ID || !concernDescendsFrom(state, id, parent.ID) {
			return nil, &PreconditionError{Reason: fmt.Sprintf("affected work %q is not a child scope of %s", id, parent.ID)}
		}
	}
	for _, id := range input.Handoffs {
		if !planningConcernTask(state.FindTask(id), resolver) || !concernDescendsFrom(state, id, parent.ID) {
			return nil, &PreconditionError{Reason: fmt.Sprintf("handoff %q is outside the planning scopes of %s", id, parent.ID)}
		}
	}
	return parent, nil
}

func planningConcernTask(task *models.Task, resolver *pipeline.Resolver) bool {
	if task == nil || !IsPlanningPair(task.RolePair, resolver.TransitionSourcePairs()) {
		return false
	}
	switch task.EffectiveType() {
	case models.TaskTypePlanning, models.TaskTypeArchitecture, models.TaskTypeEpicPlanning, models.TaskTypeUSWriting:
		return true
	default:
		return false
	}
}

func canReportConcern(state *models.State, resolver models.PipelineResolver, task *models.Task, actor string, now time.Time) bool {
	agent := state.Agents[actor]
	if optionalValue(agent.CurrentTask) != task.ID || !models.AgentRegistrationLive(agent, now, models.AgentLivenessWindow(state.Config)) {
		return false
	}
	doer, _ := resolver.DoerRole(task.RolePair)
	executing, _ := resolver.ExecutingStatus(task.RolePair)
	if agent.Role == doer && task.Status == executing && optionalValue(task.AssignedTo) == actor {
		return task.LeaseExpires != nil && task.LeaseExpires.After(now)
	}
	reviewer, _ := resolver.ReviewerRole(task.RolePair)
	reviewing, _ := resolver.ReviewingStatus(task.RolePair)
	reviewing2, _ := resolver.Reviewing2Status(task.RolePair)
	return agent.Role == reviewer && (task.Status == reviewing || task.Status == reviewing2) &&
		optionalValue(task.ReviewingBy) == actor && task.ReviewLeaseExpires != nil && task.ReviewLeaseExpires.After(now)
}

func concernDescendsFrom(state *models.State, child, parent string) bool {
	seen := map[string]bool{}
	remaining := []string{child}
	for len(remaining) > 0 {
		id := remaining[len(remaining)-1]
		remaining = remaining[:len(remaining)-1]
		task := state.FindTask(id)
		if task == nil || seen[id] {
			continue
		}
		if task.ID == parent {
			return true
		}
		seen[id] = true
		remaining = append(remaining, task.EffectiveParentTasks()...)
		if task.Supersedes != nil {
			remaining = append(remaining, *task.Supersedes)
		}
	}
	return false
}

func findConcern(state *models.State, id string) (*models.DecompositionConcern, *models.ConcernReport) {
	for i := range state.Tasks {
		for j := range state.Tasks[i].DecompositionConcerns {
			group := &state.Tasks[i].DecompositionConcerns[j]
			for k := range group.Reports {
				if group.Reports[k].Input.ID == id {
					return group, &group.Reports[k]
				}
			}
		}
	}
	return nil, nil
}

type ConcernView struct {
	Report            models.ConcernReport      `json:"report"`
	Correction        *models.ConcernCorrection `json:"correction,omitempty"`
	Boundaries        map[string]string         `json:"boundaries,omitempty"`
	ReplacementPlanID string                    `json:"replacement_plan_id"`
}

func concernReplacementPlanID(input models.ConcernInput) string {
	return "concern-" + lifecycleDigest([]byte(input.ParentID + "@" + input.Revision + "@" + input.ID))[:16]
}

func ListDecompositionConcerns(root, taskID string) ([]ConcernView, error) {
	resolver, _, err := loadResolver(root)
	if err != nil {
		return nil, err
	}
	state, err := db.For(paths.New(root).StatePath()).Read()
	if err != nil {
		return nil, err
	}
	result := []ConcernView{}
	for i := range state.Tasks {
		for _, group := range state.Tasks[i].DecompositionConcerns {
			for _, report := range group.Reports {
				correction := group.Correction
				if !report.Open() {
					correction = report.LatestDecision().Correction
				}
				boundaries := concernWorkBoundaries(state, report, correction, resolver)
				if _, affected := boundaries[taskID]; taskID != "" && taskID != report.Input.TaskID && taskID != report.Input.ParentID && !affected {
					continue
				}
				result = append(result, ConcernView{
					Report: report, Correction: correction, Boundaries: boundaries,
					ReplacementPlanID: concernReplacementPlanID(report.Input),
				})
			}
		}
	}
	return result, nil
}

func concernWorkBoundaries(state *models.State, report models.ConcernReport, correction *models.ConcernCorrection, pr models.PipelineResolver) map[string]string {
	affected := models.AffectedConcernWork(state.Tasks, report, pr)
	for id := range models.ConcernHandoffSources(state.Tasks, report) {
		affected[id] = true
	}
	if correction != nil {
		if correction.Route != models.ConcernFollowup || !slices.Contains(report.AffectedWork, correction.TaskID) {
			delete(affected, correction.TaskID)
		}
		// Generated replacements are proven by the reviewed manifest and
		// reciprocal supersession, not by inspecting their unstarted work.
		if correction.Route == models.ConcernReplacement {
			for i := range state.Tasks {
				task := &state.Tasks[i]
				if task.Supersedes != nil && affected[*task.Supersedes] && slices.Contains(task.EffectiveParentTasks(), correction.TaskID) {
					delete(affected, task.ID)
				}
			}
		}
	}
	boundaries := make(map[string]string, len(affected))
	for id := range affected {
		boundaries[id] = models.TaskTransitionID(state.FindTask(id))
	}
	return boundaries
}

func requireConcernClear(state *models.State, task *models.Task, pr models.PipelineResolver, boundary models.ConcernBoundary) error {
	if id := models.ConcernHold(state.Tasks, task, pr, boundary); id != "" {
		return &concernHoldError{taskID: task.ID, reportID: id}
	}
	return nil
}

func concernWorkNotice(state *models.State, task *models.Task, pr models.PipelineResolver) string {
	if id := models.ConcernHold(state.Tasks, task, pr, models.ConcernMerge); id != "" {
		return fmt.Sprintf("Decomposition concern %s is restricting %s. Inspect with %s.",
			id, task.ID, brand.Command("list-decomposition-concerns", "--task", task.ID))
	}
	return ""
}

type concernHoldError struct{ taskID, reportID string }

func (e *concernHoldError) Error() string { return e.Unwrap().Error() }

func (e *concernHoldError) Unwrap() error {
	return &PreconditionError{
		Reason:  fmt.Sprintf("task %s is held by decomposition concern %s", e.taskID, e.reportID),
		Details: map[string]any{"task_id": e.taskID, "decomposition_concern": e.reportID},
	}
}
