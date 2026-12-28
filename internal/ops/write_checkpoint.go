package ops

import (
	"fmt"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
)

// ScopeExtensionEntry represents a file outside the declared task scope
// that must be modified, along with the justification for why.
type ScopeExtensionEntry struct {
	File          string
	Justification string
}

// WriteCheckpointInput contains the parameters for writing a pre-execution checkpoint.
type WriteCheckpointInput struct {
	TaskID          string
	AgentID         string
	Intent          string
	ValidationPlan  string
	FilesToModify   []string
	Assumptions     []string
	Risks           string
	TDDNotRequired  string
	ScopeExtensions []ScopeExtensionEntry
	Impact          string
	// SetAsideDrafts moves changes no earlier checkpoint declared out of the
	// worktree instead of refusing the checkpoint.
	SetAsideDrafts bool
}

// WriteCheckpointResult is what the checkpoint found and did in the worktree.
type WriteCheckpointResult struct {
	// SetAside lists every directory holding drafts of this claim.
	SetAside []string `json:"set_aside,omitempty"`
}

const (
	writeCheckpointOperation = "write-checkpoint"
	// checkpointOrderKey is the checkpoint detail saying whether the claim was
	// ever seen to hold a change no checkpoint covered.
	checkpointOrderKey       = "order"
	checkpointOrderClean     = "clean"
	checkpointOrderRecovered = "recovered"
	checkpointSetAsideKey    = "set_aside"
)

// WriteCheckpoint writes a pre-execution checkpoint to a task's history.
// It authorizes the current claim's writes to the files it declares, so it must
// be written before the first of them.
func WriteCheckpoint(projectRoot string, input *WriteCheckpointInput) error {
	_, err := writeCheckpointWithOptionalAuthority(projectRoot, input, nil)
	return err
}

// WriteCheckpointWithAuthority fences the history write with the caller's
// registration generation.
func WriteCheckpointWithAuthority(projectRoot string, input *WriteCheckpointInput, authority models.AgentAuthority) error {
	_, err := WriteCheckpointWithResult(projectRoot, input, authority)
	return err
}

// WriteCheckpointWithResult is WriteCheckpointWithAuthority for a caller that
// reports the drafts it set aside.
func WriteCheckpointWithResult(projectRoot string, input *WriteCheckpointInput, authority models.AgentAuthority) (*WriteCheckpointResult, error) {
	if err := requireAuthorityActor(authority, input.AgentID); err != nil {
		return nil, err
	}
	return writeCheckpointWithOptionalAuthority(projectRoot, input, &authority)
}

func writeCheckpointWithOptionalAuthority(projectRoot string, input *WriteCheckpointInput, authority *models.AgentAuthority) (*WriteCheckpointResult, error) {
	if err := validateCheckpointInput(input); err != nil {
		return nil, err
	}
	// Collect pipeline executing statuses
	resolver, _, err := loadResolver(projectRoot)
	if err != nil {
		return nil, fmt.Errorf("failed to load pipeline config: %w", err)
	}
	w := &checkpointWrite{projectRoot: projectRoot, input: input, authority: authority, bb: db.For(paths.New(projectRoot).StatePath())}
	for _, rpName := range resolver.RolePairNames() {
		if es, err := resolver.ExecutingStatus(rpName); err == nil {
			w.executing = append(w.executing, es)
		}
	}
	result := &WriteCheckpointResult{}
	err = withOwnershipTaskLock(projectRoot, input.TaskID, writeCheckpointOperation, func() error {
		compared, changes, err := w.settleWorktree(result)
		if err != nil {
			return err
		}
		return lifecycleMutation(w.bb, authority)(func(state *models.State) error {
			task, err := w.requireOwned(state)
			if err != nil {
				return err
			}
			if !sameClaim(task.WriteBoundary, compared.WriteBoundary) {
				return fmt.Errorf("task %s changed claim while its worktree was compared; requery it", task.ID)
			}
			observeChanges(task, changes, observedAtCheckpoint, time.Now().UTC())
			w.append(task, result.SetAside)
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func validateCheckpointInput(input *WriteCheckpointInput) error {
	if input.TaskID == "" {
		return &PreconditionError{Reason: "task_id is required"}
	}
	if input.AgentID == "" {
		return &PreconditionError{Reason: "agent_id is required"}
	}
	if input.Intent == "" {
		return &PreconditionError{Reason: "intent is required"}
	}
	if input.ValidationPlan == "" {
		return &PreconditionError{Reason: "validation_plan is required"}
	}
	// files_to_modify may be empty for read-only analysis tasks (e.g. integration-analyst)
	if !IsValidImpact(input.Impact) {
		return &PreconditionError{Reason: fmt.Sprintf("invalid impact value %q: must be empty, standard, significant, or architecture", input.Impact)}
	}
	return nil
}

// checkpointWrite is one write-checkpoint call under the task worktree lock.
type checkpointWrite struct {
	projectRoot string
	input       *WriteCheckpointInput
	authority   *models.AgentAuthority
	bb          *db.Blackboard
	executing   []models.TaskStatus
}

// requireOwned returns the task if the caller may checkpoint it.
func (w *checkpointWrite) requireOwned(state *models.State) (*models.Task, error) {
	input := w.input
	task := state.FindTask(input.TaskID)
	if task == nil {
		return nil, fmt.Errorf("task %s not found", input.TaskID)
	}

	if !isExecutingStatus(task.Status, w.executing) {
		return nil, &PreconditionError{Reason: fmt.Sprintf("task %s is not in an executing state (current status: %s)", input.TaskID, task.Status)}
	}

	if task.AssignedTo == nil || *task.AssignedTo != input.AgentID {
		return nil, &PreconditionError{Reason: notAssignedReason(input.TaskID, input.AgentID, task)}
	}
	if original := models.PendingPlanAmendment(state, task); original != "" {
		return nil, &PreconditionError{Reason: "reviewed plan amendment pending for " + original}
	}
	return task, nil
}

// settleWorktree refuses the checkpoint while the worktree holds changes no
// earlier checkpoint of the claim declared: this one was not in force when they
// were made. With SetAsideDrafts it moves them out first. It returns the task
// it compared and the changes the new checkpoint finds.
func (w *checkpointWrite) settleWorktree(result *WriteCheckpointResult) (*models.Task, *worktreeChanges, error) {
	state, err := w.bb.Read()
	if err != nil {
		return nil, nil, err
	}
	task, err := w.requireCaller(state)
	if err != nil || task.WriteBoundary == nil {
		return task, nil, err
	}
	g := git.New(w.projectRoot)
	worktreeDir := g.GetWorktreePath(task.ID)
	changes, err := compareWithBoundary(g, worktreeDir, state.Config.IntegrationBranch, task)
	if err != nil {
		return nil, nil, err
	}
	if len(changes.uncovered) > 0 {
		if err := recordObservedChanges(w.bb, w.authority, task, changes, observedAtCheckpoint); err != nil {
			return nil, nil, err
		}
		recovery := draftRecovery(task, changes, worktreeDir)
		if !w.input.SetAsideDrafts || len(ambiguousDrafts(task, changes)) > 0 {
			return nil, nil, uncoveredRefusal(task, changes, recovery)
		}
		if err := w.setAside(g, worktreeDir, state.Config.IntegrationBranch, task, changes); err != nil {
			return nil, nil, err
		}
	}
	result.SetAside, err = setAsideDirs(w.projectRoot, task)
	return task, changes, err
}

// requireCaller is requireOwned for the caller's current registration.
func (w *checkpointWrite) requireCaller(state *models.State) (*models.Task, error) {
	if w.authority != nil {
		if err := RequireAgentAuthority(state, *w.authority); err != nil {
			return nil, err
		}
	}
	return w.requireOwned(state)
}

// setAside moves the uncovered drafts out under the halt fence and proves that
// none is left.
func (w *checkpointWrite) setAside(g *git.Git, worktreeDir, integrationBranch string, task *models.Task, changes *worktreeChanges) error {
	operation, err := g.InterruptedOperation(worktreeDir)
	if err != nil {
		return err
	}
	if operation != "" {
		return &PreconditionError{Reason: fmt.Sprintf("a %s is in progress in the worktree; abort or finish it, then retry. Nothing was moved.", operation)}
	}
	if testSetAsideHooks.beforeAdmission != nil {
		testSetAsideHooks.beforeAdmission()
	}
	var dir string
	err = withRepositoryWriteAdmission(w.projectRoot, writeCheckpointOperation, func(admitted *models.State) error {
		// The claim may have ended while this call waited for admission.
		live, err := w.requireCaller(admitted)
		if err != nil {
			return err
		}
		if !sameClaim(live.WriteBoundary, task.WriteBoundary) {
			return fmt.Errorf("task %s changed claim before its drafts were moved; requery it. Nothing was moved", task.ID)
		}
		var moveErr error
		dir, moveErr = setAsideDrafts(g, w.projectRoot, worktreeDir, task, changes)
		return moveErr
	})
	if err != nil {
		if dir == "" {
			return err
		}
		return &PreconditionError{Reason: fmt.Sprintf("setting drafts aside stopped: %v. What was moved is in %s; what was not is still in the worktree. No checkpoint was written; rerun the command to continue.", err, dir),
			Details: map[string]any{checkpointSetAsideKey: []string{dir}}}
	}
	left, err := compareWithBoundary(g, worktreeDir, integrationBranch, task)
	if err != nil {
		return err
	}
	if len(left.uncovered) > 0 {
		return &PreconditionError{Reason: fmt.Sprintf("the worktree changed while drafts were moved to %s: %s. No checkpoint was written; rerun the command.", dir, describePaths(left.uncoveredPaths())),
			Details: map[string]any{checkpointSetAsideKey: []string{dir}}}
	}
	if testSetAsideHooks.beforeCheckpoint != nil {
		return testSetAsideHooks.beforeCheckpoint()
	}
	return nil
}

// append adds the checkpoint to the task's history.
func (w *checkpointWrite) append(task *models.Task, setAside []string) {
	input := w.input
	extra := map[string]any{
		"intent":          input.Intent,
		"validation_plan": input.ValidationPlan,
		"files_to_modify": input.FilesToModify,
	}
	if len(input.Assumptions) > 0 {
		extra["assumptions"] = input.Assumptions
	}
	if input.Risks != "" {
		extra["risks"] = input.Risks
	}
	if input.TDDNotRequired != "" {
		extra["tdd_not_required"] = input.TDDNotRequired
	}
	if input.Impact != "" {
		extra["impact"] = input.Impact
	}
	if len(input.ScopeExtensions) > 0 {
		entries := make([]map[string]string, len(input.ScopeExtensions))
		for i, se := range input.ScopeExtensions {
			entries[i] = map[string]string{
				"file":          se.File,
				"justification": se.Justification,
			}
		}
		extra["scope_extensions"] = entries
	}
	if task.WriteBoundary != nil {
		task.WriteBoundary.SetAside = setAside
		if task.WriteBoundary.Uncheckpointed() {
			extra[checkpointOrderKey] = checkpointOrderRecovered
			if len(setAside) > 0 {
				extra[checkpointSetAsideKey] = setAside
			}
		} else if !HasCurrentCheckpoint(task.History, input.AgentID) {
			extra[checkpointOrderKey] = checkpointOrderClean
		}
	}
	task.History = append(task.History, models.TaskHistoryEntry{
		Time:  time.Now().UTC(),
		Event: models.TaskEventPreExecutionCheckpoint,
		Agent: &input.AgentID,
		Extra: extra,
	})
}

// GetTDDWaiver returns the tdd_not_required justification from the latest
// pre_execution_checkpoint by agentID, or "" if none was declared.
func GetTDDWaiver(history []models.TaskHistoryEntry, agentID string) string {
	for i := len(history) - 1; i >= 0; i-- {
		entry := history[i]
		if entry.Event == models.TaskEventPreExecutionCheckpoint && entry.Agent != nil && *entry.Agent == agentID {
			if v, ok := entry.Extra["tdd_not_required"].(string); ok {
				return v
			}
			return ""
		}
	}
	return ""
}

// GetCheckpointImpact returns the impact classification from the latest
// pre_execution_checkpoint by agentID, or "" if none was declared.
func GetCheckpointImpact(history []models.TaskHistoryEntry, agentID string) string {
	for i := len(history) - 1; i >= 0; i-- {
		entry := history[i]
		if entry.Event == models.TaskEventPreExecutionCheckpoint && entry.Agent != nil && *entry.Agent == agentID {
			if v, ok := entry.Extra["impact"].(string); ok {
				return v
			}
			return ""
		}
	}
	return ""
}

// GetValidationPlan returns the validation_plan from the latest
// pre_execution_checkpoint by agentID, or "" if none was declared.
func GetValidationPlan(history []models.TaskHistoryEntry, agentID string) string {
	for i := len(history) - 1; i >= 0; i-- {
		entry := history[i]
		if entry.Event == models.TaskEventPreExecutionCheckpoint && entry.Agent != nil && *entry.Agent == agentID {
			if v, ok := entry.Extra["validation_plan"].(string); ok {
				return v
			}
			return ""
		}
	}
	return ""
}

// GetLatestScopeExtensions returns scope_extensions from the latest
// pre_execution_checkpoint by agentID, or nil if none were declared.
func GetLatestScopeExtensions(history []models.TaskHistoryEntry, agentID string) []map[string]string {
	for i := len(history) - 1; i >= 0; i-- {
		entry := history[i]
		if entry.Event != models.TaskEventPreExecutionCheckpoint || entry.Agent == nil || *entry.Agent != agentID {
			continue
		}
		raw, ok := entry.Extra["scope_extensions"]
		if !ok {
			return nil
		}
		// Handle []map[string]string (direct Go usage)
		if typed, ok := raw.([]map[string]string); ok {
			return typed
		}
		// Handle []any (after YAML round-trip)
		arr, ok := raw.([]any)
		if !ok {
			return nil
		}
		result := make([]map[string]string, 0, len(arr))
		for _, item := range arr {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			file, _ := m["file"].(string)
			justification, _ := m["justification"].(string)
			if file != "" && justification != "" {
				result = append(result, map[string]string{
					"file":          file,
					"justification": justification,
				})
			}
		}
		if len(result) > 0 {
			return result
		}
		return nil
	}
	return nil
}
