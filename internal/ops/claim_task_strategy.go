package ops

import (
	stderrors "errors"
	"fmt"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
)

// interruptedOperationRebase is the name git.InterruptedOperation reports for
// a rebase left in progress; internal/git declares no constant for it.
const interruptedOperationRebase = "rebase"

// preservedClaimRecovery names the repair a preserved initial claim blocked for.
// It selects the repair command and the question, and is recorded as the
// operation of the task's repair request, a string field.
type preservedClaimRecovery string

const (
	preservedClaimRetryRebase     preservedClaimRecovery = "retry_preserved_claim_rebase"
	preservedClaimResolveConflict preservedClaimRecovery = "resolve_preserved_claim_rebase_conflict"
	preservedClaimRepairBase      preservedClaimRecovery = "repair_preserved_claim_base"
	preservedClaimCleanWorktree   preservedClaimRecovery = "clean_preserved_claim_worktree"
	preservedClaimUncoveredDrafts preservedClaimRecovery = "recover_uncheckpointed_drafts"
)

const (
	// preservedClaimEvidenceLimit bounds the failure text kept as repair evidence.
	preservedClaimEvidenceLimit = 2000
	// unblockResolveConflict is the repair a conflicting unblock-task rebase asks for.
	unblockResolveConflict = "resolve_unblock_rebase_conflict"
	// rebaseSkippedNoteLimit bounds the failure text kept in a skipped-rebase note.
	rebaseSkippedNoteLimit = 500
)

type claimContext struct {
	projectRoot         string
	authority           *models.AgentAuthority
	request             *LifecycleRequest
	taskID              string
	agentID             string
	taskStatus          models.TaskStatus
	targetStatus        models.TaskStatus
	worktreeDir         string
	worktreeRel         string
	integrationBranch   string
	previousAssignee    string
	baseCommit          string
	preservedBaseCommit string
	worktreeHead        string
	adoptedWIP          string           // WIP commit adopting a preserved worktree's uncommitted work
	integrationCommit   string           // integration commit captured before the worktree phase
	rebaseOldHead       string           // rejected worktree HEAD before a claim-time rebase
	rebaseSkipped       string           // why a rejected claim kept its old base
	continuation        bool             // the claim resumes the current iteration instead of starting one
	changes             *worktreeChanges // what survived in a reused worktree since its write boundary
	compared            *models.Task     // the task changes was read for
	leaseExpires        time.Time
	pipelineTransitions map[models.TaskStatus][]models.TaskStatus
	resolver            models.PipelineResolver
}

// claimGitWrite runs a claim-phase Git write under the halt fence (ADR-0173
// decision 7). In a halt mode it refuses with a SystemHaltedError before the
// write starts; the claim then fails and retires its preparation. State reads
// stay outside it: no state lock is taken while holding the fence.
func claimGitWrite(projectRoot string, fn func() error) error {
	return withRepositoryWriteAdmission(projectRoot, claimTaskOperation, func(*models.State) error { return fn() })
}

func (ctx *claimContext) gitWrite(fn func() error) error {
	return claimGitWrite(ctx.projectRoot, fn)
}

type claimStrategy interface {
	validate(*models.Task, *models.State, string, string, *claimContext) error
	enforceIterationLimit() bool
	requiresDependencyRecheck() bool
	handleWorktree(*db.Blackboard, *git.Git, *claimContext) (claimWorktreePhaseResult, error)
	shouldRunPostWorktreeCmd(claimWorktreePhaseResult) bool
	mutateTask(*models.Task, *claimContext)
	historyEntry(time.Time, *claimContext) models.TaskHistoryEntry
}

type freshClaimStrategy struct{}

func (freshClaimStrategy) validate(task *models.Task, state *models.State, runtimeRole, doerRole string, ctx *claimContext) error {
	if runtimeRole != doerRole {
		return fmt.Errorf("task %s is %s (not claimable by %s)", task.ID, task.Status, runtimeRole)
	}
	if unmet := models.UnmetClaimDependencies(task, state, ctx.resolver); len(unmet) > 0 {
		return fmt.Errorf("task has unmet dependencies: %s", formatDependencyResults(unmet))
	}
	return nil
}

func (freshClaimStrategy) enforceIterationLimit() bool {
	return false
}

func (freshClaimStrategy) requiresDependencyRecheck() bool {
	return true
}

func (freshClaimStrategy) handleWorktree(
	bb *db.Blackboard,
	gitWrapper *git.Git,
	ctx *claimContext,
) (claimWorktreePhaseResult, error) {
	result := claimWorktreePhaseResult{}
	cleanupAllowed, err := readyClaimHasStaleResources(gitWrapper, ctx.taskID, ctx.worktreeDir)
	if err != nil {
		return result, err
	}
	if err := handleReadyClaimWorktree(
		ctx.projectRoot,
		bb,
		gitWrapper,
		ctx.taskID,
		ctx.taskStatus,
		ctx.baseCommit,
		ctx.worktreeDir,
		ctx.worktreeRel,
		cleanupAllowed,
	); err != nil {
		return result, err
	}
	ctx.baseCommit, err = gitWrapper.GetWorktreeHEAD(ctx.taskID)
	if err != nil {
		return result, err
	}
	result.created = true
	return result, nil
}

func (freshClaimStrategy) shouldRunPostWorktreeCmd(phase claimWorktreePhaseResult) bool {
	return phase.created
}

func (freshClaimStrategy) mutateTask(task *models.Task, ctx *claimContext) {
	task.Worktree = &ctx.worktreeRel
	task.BaseCommit = &ctx.baseCommit
	if task.Attempt == 0 {
		task.Attempt = 1
	}
}

func (freshClaimStrategy) historyEntry(now time.Time, ctx *claimContext) models.TaskHistoryEntry {
	agentPtr := &ctx.agentID
	return models.TaskHistoryEntry{
		Time:  now,
		Event: models.TaskEventClaimed,
		Agent: agentPtr,
	}
}

type preservedInitialClaimStrategy struct{}

func (preservedInitialClaimStrategy) validate(task *models.Task, state *models.State, runtimeRole, doerRole string, ctx *claimContext) error {
	if runtimeRole != doerRole {
		return fmt.Errorf("task %s is %s (not claimable by %s)", task.ID, task.Status, runtimeRole)
	}
	if task.Worktree == nil || *task.Worktree == "" {
		return &PreconditionError{Reason: fmt.Sprintf("task %s preserved claim requires worktree metadata", task.ID)}
	}
	if *task.Worktree != ctx.worktreeRel {
		return &PreconditionError{Reason: fmt.Sprintf("task %s worktree = %q, want %q", task.ID, *task.Worktree, ctx.worktreeRel)}
	}
	if task.BaseCommit == nil || *task.BaseCommit == "" {
		return &PreconditionError{Reason: fmt.Sprintf("task %s preserved claim requires base_commit", task.ID)}
	}
	if unmet := models.UnmetClaimDependencies(task, state, ctx.resolver); len(unmet) > 0 {
		return fmt.Errorf("task has unmet dependencies: %s", formatDependencyResults(unmet))
	}
	return nil
}

func (preservedInitialClaimStrategy) enforceIterationLimit() bool {
	return false
}

func (preservedInitialClaimStrategy) requiresDependencyRecheck() bool {
	return true
}

// handleWorktree validates the preserved artifact, adopts uncommitted work,
// moves the branch onto the captured integration commit, and records the head
// the final assignment must still find. Each step feeds the next the current
// head; every refusal after the artifact checks is a recorded recovery block.
func (preservedInitialClaimStrategy) handleWorktree(
	bb *db.Blackboard,
	gitWrapper *git.Git,
	ctx *claimContext,
) (claimWorktreePhaseResult, error) {
	result := claimWorktreePhaseResult{}
	head, err := verifyPreservedArtifact(bb, gitWrapper, ctx)
	if err != nil {
		return result, err
	}
	if err := refuseUncoveredDrafts(bb, gitWrapper, ctx); err != nil {
		return result, err
	}
	if head, err = adoptDirtyPreservedWorktree(bb, gitWrapper, ctx, head); err != nil {
		return result, err
	}
	if head, err = anchorPreservedBaseOnIntegration(bb, gitWrapper, ctx, head); err != nil {
		return result, err
	}
	if head, err = rebasePreservedOntoIntegration(bb, gitWrapper, ctx, head); err != nil {
		return result, err
	}
	ancestor, err := gitWrapper.IsAncestor(ctx.baseCommit, head)
	if err != nil {
		return result, err
	}
	if !ancestor {
		return result, &PreconditionError{Reason: fmt.Sprintf("preserved worktree HEAD %s does not descend from captured integration commit %s", head, ctx.baseCommit)}
	}
	if ctx.adoptedWIP != "" {
		ctx.adoptedWIP = head // The WIP commit is the tip, including after a rebase.
	}
	ctx.worktreeHead = head
	return result, nil
}

// verifyPreservedArtifact proves the worktree is the task's healthy branch and
// that its recorded base is still part of its history, returning its head.
func verifyPreservedArtifact(bb *db.Blackboard, gitWrapper *git.Git, ctx *claimContext) (string, error) {
	if err := gitWrapper.ValidateWorktreeHealth(ctx.taskID); err != nil {
		return "", &PreconditionError{Reason: fmt.Sprintf("preserved worktree not healthy: %v", err)}
	}
	branch, err := gitWrapper.GetWorktreeBranch(ctx.worktreeDir)
	if err != nil {
		return "", err
	}
	expectedBranch := paths.TaskBranchPrefix + ctx.taskID
	if branch != expectedBranch {
		return "", &PreconditionError{Reason: fmt.Sprintf("preserved worktree branch = %q, want %q", branch, expectedBranch)}
	}
	head, err := gitWrapper.GetWorktreeHEAD(ctx.taskID)
	if err != nil {
		return "", err
	}
	if _, err := gitWrapper.GetCommitSHA(ctx.preservedBaseCommit + "^{commit}"); err != nil {
		return "", blockPreservedClaimBase(bb, ctx, fmt.Sprintf("preserved base_commit %s does not resolve: %v", ctx.preservedBaseCommit, err))
	}
	ancestor, err := gitWrapper.IsAncestor(ctx.preservedBaseCommit, head)
	if err != nil {
		return "", err
	}
	if !ancestor {
		return "", blockPreservedClaimBase(bb, ctx, fmt.Sprintf("preserved base_commit %s is not an ancestor of worktree HEAD %s", ctx.preservedBaseCommit, head))
	}
	return head, nil
}

// adoptDirtyPreservedWorktree commits uncommitted preserved work, returning the
// head after adoption; a clean worktree keeps its head.
func adoptDirtyPreservedWorktree(bb *db.Blackboard, gitWrapper *git.Git, ctx *claimContext, head string) (string, error) {
	status, err := gitWrapper.WorktreeStatusShort(ctx.worktreeDir)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(status) == "" {
		return head, nil
	}
	if err := adoptPreservedWIP(bb, gitWrapper, ctx, status); err != nil {
		return "", err
	}
	return gitWrapper.GetWorktreeHEAD(ctx.taskID)
}

// anchorPreservedBaseOnIntegration handles a recorded base that the captured
// integration no longer contains. Only a zero-work branch can be moved to the
// captured integration; task commits require manual repair.
func anchorPreservedBaseOnIntegration(bb *db.Blackboard, gitWrapper *git.Git, ctx *claimContext, head string) (string, error) {
	baseOnIntegration, err := gitWrapper.IsAncestor(ctx.preservedBaseCommit, ctx.baseCommit)
	if err != nil {
		return "", err
	}
	if baseOnIntegration {
		return head, nil
	}
	if head != ctx.preservedBaseCommit {
		return "", blockPreservedClaimBase(bb, ctx, fmt.Sprintf("preserved base_commit %s no longer belongs to captured integration %s; task commits require manual repair", ctx.preservedBaseCommit, ctx.baseCommit))
	}
	operation, err := gitWrapper.InterruptedOperation(ctx.worktreeDir)
	if err != nil {
		return "", err
	}
	if operation != "" {
		return "", blockPreservedClaimBase(bb, ctx, fmt.Sprintf("preserved worktree has an interrupted %s; cannot replace its removed integration base", operation))
	}
	// HEAD == recorded base and the clean worktree has no task commits.
	// Reset only this task branch; rebasing would replay removed integration.
	if err := ctx.gitWrite(func() error { return git.New(ctx.worktreeDir).ResetHard(ctx.baseCommit) }); err != nil {
		if stderrors.Is(err, ErrSystemHalted) {
			return "", err
		}
		return "", blockPreservedClaimBase(bb, ctx, fmt.Sprintf("could not move zero-work preserved branch to captured integration %s: %v", ctx.baseCommit, err))
	}
	return ctx.baseCommit, nil
}

// rebasePreservedOntoIntegration rebases a head that does not yet contain the
// captured integration commit. A failed rebase is aborted and recorded as a
// recovery block.
func rebasePreservedOntoIntegration(bb *db.Blackboard, gitWrapper *git.Git, ctx *claimContext, head string) (string, error) {
	targetAncestor, err := gitWrapper.IsAncestor(ctx.baseCommit, head)
	if err != nil {
		return "", err
	}
	if targetAncestor {
		return head, nil
	}
	// One hold covers the rebase and its abort; the recovery block is a state
	// write, recorded after the hold.
	var rebaseErr, abortErr error
	if err := ctx.gitWrite(func() error {
		if rebaseErr = gitWrapper.RebaseOnto(ctx.worktreeDir, ctx.baseCommit); rebaseErr != nil {
			abortErr = gitWrapper.AbortRebase(ctx.worktreeDir)
		}
		return nil
	}); err != nil {
		return "", err
	}
	if err := rebaseErr; err != nil {
		kind := preservedClaimRetryRebase
		reason := fmt.Sprintf("preserved worktree rebase failed onto %s: %v", ctx.baseCommit, err)
		var conflict *git.RebaseConflictError
		if stderrors.As(err, &conflict) {
			kind = preservedClaimResolveConflict
			reason = fmt.Sprintf("preserved worktree rebase conflict onto %s: %v", ctx.baseCommit, err)
		}
		if abortErr != nil {
			reason = fmt.Sprintf("%s; abort failed: %v", reason, abortErr)
		}
		if markErr := markPreservedInitialClaimRecovery(bb, ctx, kind, reason, err.Error()); markErr != nil {
			return "", fmt.Errorf("%s; failed to record recovery state: %w", reason, markErr)
		}
		return "", &PreconditionError{Reason: reason}
	}
	return gitWrapper.GetWorktreeHEAD(ctx.taskID)
}

// Invalid preserved ancestry needs an operator decision; repeatedly claiming
// the same boundary cannot repair it and must not discard task commits.
func blockPreservedClaimBase(bb *db.Blackboard, ctx *claimContext, reason string) error {
	if err := markPreservedInitialClaimRecovery(bb, ctx, preservedClaimRepairBase, reason, reason); err != nil {
		return fmt.Errorf("%s; failed to record recovery state: %w", reason, err)
	}
	return &PreconditionError{Reason: reason}
}

// adoptPreservedWIP commits the uncommitted work a previous owner left in the
// preserved worktree, so the claim continues it instead of blocking on it. A
// Git operation in progress is refused: committing would record unresolved
// state as resolved. Every refusal blocks the task with the clean-worktree
// repair and deletes nothing. Before staging the worktree is untouched; a
// failed commit may leave the work staged; residue after the commit keeps the
// WIP commit on the task branch.
func adoptPreservedWIP(bb *db.Blackboard, gitWrapper *git.Git, ctx *claimContext, status string) error {
	block := func(reason string) error {
		if markErr := markPreservedInitialClaimRecovery(bb, ctx, preservedClaimCleanWorktree, reason, reason); markErr != nil {
			return fmt.Errorf("%s; failed to record recovery state: %w", reason, markErr)
		}
		return &PreconditionError{Reason: reason}
	}
	dirt := strings.Join(strings.Fields(status), " ")
	operation, err := gitWrapper.InterruptedOperation(ctx.worktreeDir)
	if err != nil {
		return block(fmt.Sprintf("preserved worktree is dirty and its Git state cannot be inspected: %s: %v", dirt, err))
	}
	if operation != "" {
		return block(fmt.Sprintf("preserved worktree is dirty with an interrupted %s: %s", operation, dirt))
	}
	message := fmt.Sprintf("WIP: adopt uncommitted work preserved in task worktree — auto-committed at claim, hooks skipped\n\nTask: %s\nClaimed by: %s\n", ctx.taskID, ctx.agentID)
	var sha string
	err = ctx.gitWrite(func() error {
		var commitErr error
		sha, _, commitErr = gitWrapper.CommitAllWIP(ctx.worktreeDir, message)
		return commitErr
	})
	if stderrors.Is(err, ErrSystemHalted) {
		return err
	}
	if err != nil {
		return block(fmt.Sprintf("preserved worktree is dirty and adopting it failed: %s: %v", dirt, err))
	}
	residual, err := gitWrapper.WorktreeStatusShort(ctx.worktreeDir)
	if err != nil {
		return err
	}
	if strings.TrimSpace(residual) != "" {
		return block(fmt.Sprintf("preserved worktree is still dirty after adopting %s: %s", shortSHA(sha), strings.Join(strings.Fields(residual), " ")))
	}
	ctx.adoptedWIP = sha
	return nil
}

func markPreservedInitialClaimRecovery(
	bb *db.Blackboard,
	ctx *claimContext,
	operation preservedClaimRecovery,
	reason,
	evidence string,
) error {
	now := time.Now().UTC()
	question := "Repair the preserved worktree, then use unblock-task to restore it for a new claim."
	statusCommand := fmt.Sprintf("git -C %s status --short", ctx.worktreeRel)
	repairCommand := statusCommand
	validation := []string{statusCommand}
	if operation == preservedClaimRepairBase {
		repairCommand = brand.Command(recoverTaskOperation, ctx.taskID) + " --fresh"
		question = "Inspect the preserved task branch and repair its base metadata, or deliberately discard the preserved work with " + repairCommand + "."
	} else if operation == preservedClaimUncoveredDrafts {
		question = fmt.Sprintf("Decide what to keep: copy the drafts out of %s, restore these paths to what the evidence names, then use unblock-task; or discard all preserved work with %q.",
			ctx.worktreeRel, brand.Command(recoverTaskOperation, ctx.taskID)+" --fresh")
	} else if operation != preservedClaimCleanWorktree {
		repairCommand = fmt.Sprintf("git -C %s rebase %s", ctx.worktreeRel, ctx.baseCommit)
		validation = append(validation, repairCommand)
	}
	return lifecycleMutation(bb, ctx.authority)(func(state *models.State) error {
		task := state.FindTask(ctx.taskID)
		if task == nil {
			return fmt.Errorf("task %s not found while recording preserved claim recovery", ctx.taskID)
		}
		if task.Status != ctx.taskStatus {
			return fmt.Errorf("race condition: task status changed from %s to %s", ctx.taskStatus, task.Status)
		}
		if ctx.request != nil {
			if err := ValidateLifecyclePreparation(task, *ctx.request); err != nil {
				return err
			}
		}
		if err := task.TransitionWith(models.TaskStatusBlocked, ctx.pipelineTransitions); err != nil {
			return err
		}
		task.AssignedTo = nil
		task.LeaseExpires = nil
		models.AdvanceLifecycle(task)
		task.BlockedReason = &reason
		task.BlockedQuestions = []string{question}
		observeChanges(task, ctx.changes, observedAtClaim, now)
		task.RepairRequest = &models.RepairRequest{
			Operation:  string(operation),
			Target:     ctx.taskID,
			Command:    repairCommand,
			Evidence:   []string{truncateForDiagnostics(evidence, preservedClaimEvidenceLimit)},
			Validation: validation,
		}
		task.History = append(task.History, models.TaskHistoryEntry{
			Time:   now,
			Event:  models.TaskEventBlocked,
			Agent:  &ctx.agentID,
			Reason: &reason,
			Extra: map[string]any{
				"preserved_worktree": true,
				"rebase_target_sha":  ctx.baseCommit,
			},
		})
		return nil
	})
}

func (preservedInitialClaimStrategy) shouldRunPostWorktreeCmd(claimWorktreePhaseResult) bool {
	return true
}

func (preservedInitialClaimStrategy) mutateTask(task *models.Task, ctx *claimContext) {
	task.Worktree = &ctx.worktreeRel
	task.BaseCommit = &ctx.baseCommit
	if task.Attempt == 0 {
		task.Attempt = 1
	}
}

func (preservedInitialClaimStrategy) historyEntry(now time.Time, ctx *claimContext) models.TaskHistoryEntry {
	agentPtr := &ctx.agentID
	extra := map[string]any{
		"preserved_worktree": true,
	}
	if ctx.adoptedWIP != "" {
		extra["adopted_wip_commit"] = ctx.adoptedWIP
	}
	if ctx.continuation {
		extra["continuation"] = true
	}
	return models.TaskHistoryEntry{
		Time:  now,
		Event: models.TaskEventClaimed,
		Agent: agentPtr,
		Extra: extra,
	}
}

type rejectedClaimStrategy struct{}

func (rejectedClaimStrategy) validate(task *models.Task, _ *models.State, runtimeRole, doerRole string, ctx *claimContext) error {
	if runtimeRole != doerRole {
		return fmt.Errorf("task %s is %s (not claimable by %s)", task.ID, task.Status, runtimeRole)
	}
	if task.Worktree != nil && *task.Worktree != ctx.worktreeRel {
		return &PreconditionError{Reason: fmt.Sprintf("task %s worktree = %q, want %q", task.ID, *task.Worktree, ctx.worktreeRel)}
	}
	if task.AssignedTo != nil {
		ctx.previousAssignee = *task.AssignedTo
	}
	return nil
}

func (rejectedClaimStrategy) enforceIterationLimit() bool {
	return true
}

func (rejectedClaimStrategy) requiresDependencyRecheck() bool {
	return false
}

func (rejectedClaimStrategy) handleWorktree(
	bb *db.Blackboard,
	gitWrapper *git.Git,
	ctx *claimContext,
) (claimWorktreePhaseResult, error) {
	return ensureRejectedWorktreeExists(bb, gitWrapper, ctx)
}

func (rejectedClaimStrategy) shouldRunPostWorktreeCmd(claimWorktreePhaseResult) bool {
	return true
}

func (rejectedClaimStrategy) mutateTask(task *models.Task, ctx *claimContext) {
	task.Worktree = &ctx.worktreeRel
	task.BaseCommit = &ctx.baseCommit
}

func (rejectedClaimStrategy) historyEntry(now time.Time, ctx *claimContext) models.TaskHistoryEntry {
	agentPtr := &ctx.agentID
	entry := models.TaskHistoryEntry{
		Time:  now,
		Agent: agentPtr,
	}
	if ctx.rebaseOldHead != "" {
		entry.Extra = map[string]any{"rebase_old_head": ctx.rebaseOldHead, "rebase_target_sha": ctx.baseCommit}
	} else if ctx.rebaseSkipped != "" {
		entry.Extra = map[string]any{"rebase_skipped": ctx.rebaseSkipped}
	}
	if ctx.previousAssignee == ctx.agentID {
		entry.Event = models.TaskEventReclaimedAfterRejection
		return entry
	}

	entry.Event = models.TaskEventReassignedAfterRejection
	if ctx.previousAssignee != "" {
		entry.PreviousAssignee = &ctx.previousAssignee
	}
	return entry
}

// rebaseRejectedWorktree moves reused rejected work onto the integration commit
// captured for this claim, so rework starts from current integration instead of
// meeting integration's movement only at submission. It is best effort: a
// refused or conflicting rebase keeps the branch and base_commit, records why,
// and leaves the conflict to the doer, who meets it again at submission. The
// claim fails closed only when it cannot prove the worktree is as it found it.
func rebaseRejectedWorktree(gitWrapper *git.Git, ctx *claimContext) error {
	target := ctx.integrationCommit
	if target == "" || target == ctx.baseCommit {
		return nil
	}
	// Rebasing only onto a descendant of the old base keeps that base an
	// ancestor of HEAD, which the next claim validates if this one fails later.
	advanced, err := gitWrapper.IsAncestor(ctx.baseCommit, target)
	if err != nil {
		return err
	}
	if !advanced {
		ctx.rebaseSkipped = fmt.Sprintf("integration %s does not descend from base_commit %s", shortSHA(target), shortSHA(ctx.baseCommit))
		return nil
	}
	head, err := gitWrapper.GetWorktreeHEAD(ctx.taskID)
	if err != nil {
		return err
	}
	current, err := gitWrapper.IsAncestor(target, head)
	if err != nil {
		return err
	}
	if current {
		ctx.baseCommit = target
		return nil
	}
	operation, err := gitWrapper.InterruptedOperation(ctx.worktreeDir)
	if err != nil {
		return failClosedRejectedRebase(ctx, fmt.Sprintf("cannot inspect Git state: %v", err))
	}
	if operation != "" {
		return failClosedRejectedRebase(ctx, "interrupted "+operation)
	}
	status, err := gitWrapper.WorktreeStatusShort(ctx.worktreeDir)
	if err != nil {
		return err
	}
	if tracked := trackedStatusLines(status); len(tracked) > 0 {
		ctx.rebaseSkipped = "worktree has tracked changes: " + strings.Join(tracked, "; ")
		return nil
	}

	// One hold covers the rebase and the restore of a failed one.
	var rebaseErr, restoreErr error
	if err := ctx.gitWrite(func() error {
		if rebaseErr = gitWrapper.RebaseOnto(ctx.worktreeDir, target); rebaseErr != nil {
			restoreErr = restoreRejectedWorktreeAfterRebase(gitWrapper, ctx, head)
		}
		return nil
	}); err != nil {
		return err
	}
	if rebaseErr == nil {
		ctx.rebaseOldHead = head
		ctx.baseCommit = target
		return nil
	}
	if restoreErr != nil {
		return restoreErr
	}
	var conflict *git.RebaseConflictError
	if stderrors.As(rebaseErr, &conflict) {
		ctx.rebaseSkipped = fmt.Sprintf("rebase conflict onto %s", shortSHA(target))
	} else {
		ctx.rebaseSkipped = fmt.Sprintf("rebase onto %s failed: %s", shortSHA(target), truncateForDiagnostics(rebaseErr.Error(), rebaseSkippedNoteLimit))
	}
	return nil
}

// restoreRejectedWorktreeAfterRebase aborts only a rebase this claim started
// (a refusal before start leaves none) and proves the pre-rebase boundary.
func restoreRejectedWorktreeAfterRebase(gitWrapper *git.Git, ctx *claimContext, preHead string) error {
	operation, err := gitWrapper.InterruptedOperation(ctx.worktreeDir)
	if err != nil {
		return failClosedRejectedRebase(ctx, fmt.Sprintf("cannot inspect Git state: %v", err))
	}
	switch operation {
	case "":
	case interruptedOperationRebase:
		if err := gitWrapper.AbortRebase(ctx.worktreeDir); err != nil {
			return failClosedRejectedRebase(ctx, fmt.Sprintf("rebase abort failed: %v", err))
		}
		if operation, err = gitWrapper.InterruptedOperation(ctx.worktreeDir); err != nil || operation != "" {
			return failClosedRejectedRebase(ctx, fmt.Sprintf("Git state after rebase abort: %q, %v", operation, err))
		}
	default:
		return failClosedRejectedRebase(ctx, "interrupted "+operation)
	}
	branch, err := gitWrapper.GetWorktreeBranch(ctx.worktreeDir)
	if err != nil || branch != paths.TaskBranchPrefix+ctx.taskID {
		return failClosedRejectedRebase(ctx, fmt.Sprintf("branch after rebase = %q, %v", branch, err))
	}
	head, err := gitWrapper.GetWorktreeHEAD(ctx.taskID)
	if err != nil || head != preHead {
		return failClosedRejectedRebase(ctx, fmt.Sprintf("HEAD after rebase = %s, %v; want %s", head, err, preHead))
	}
	status, err := gitWrapper.WorktreeStatusShort(ctx.worktreeDir)
	if err != nil {
		return failClosedRejectedRebase(ctx, fmt.Sprintf("cannot read status: %v", err))
	}
	if tracked := trackedStatusLines(status); len(tracked) > 0 {
		return failClosedRejectedRebase(ctx, "tracked changes after rebase: "+strings.Join(tracked, "; "))
	}
	return nil
}

func failClosedRejectedRebase(ctx *claimContext, detail string) error {
	return &PreconditionError{Reason: fmt.Sprintf(
		"rejected worktree %s is not in a known state for claim-time rebase onto %s: %s; inspect with git -C %s status",
		ctx.worktreeRel, shortSHA(ctx.integrationCommit), detail, ctx.worktreeRel,
	)}
}

type integrationFixClaimStrategy struct{}

func (integrationFixClaimStrategy) validate(task *models.Task, _ *models.State, runtimeRole, doerRole string, ctx *claimContext) error {
	if runtimeRole != doerRole {
		return fmt.Errorf("task %s is %s (not claimable by %s)", task.ID, task.Status, runtimeRole)
	}
	if task.AssignedTo != nil {
		ctx.previousAssignee = *task.AssignedTo
	}
	return nil
}

func (integrationFixClaimStrategy) enforceIterationLimit() bool {
	return false
}

func (integrationFixClaimStrategy) requiresDependencyRecheck() bool {
	return false
}

func (integrationFixClaimStrategy) handleWorktree(
	bb *db.Blackboard,
	gitWrapper *git.Git,
	ctx *claimContext,
) (claimWorktreePhaseResult, error) {
	result := claimWorktreePhaseResult{}
	if err := ensureIntegrationFailedWorktreeExists(ctx.worktreeDir, ctx.worktreeRel); err != nil {
		return result, err
	}
	return result, refuseUncoveredDrafts(bb, gitWrapper, ctx)
}

func (integrationFixClaimStrategy) shouldRunPostWorktreeCmd(claimWorktreePhaseResult) bool {
	return true
}

func (integrationFixClaimStrategy) mutateTask(task *models.Task, _ *claimContext) {
	clearAttemptState(task, attemptStateIntegrationFixClaim)
	// FailedBy is audit/escalation history, not stale attempt state.
	task.IntegrationFix = true
}

func (integrationFixClaimStrategy) historyEntry(now time.Time, ctx *claimContext) models.TaskHistoryEntry {
	agentPtr := &ctx.agentID
	return models.TaskHistoryEntry{
		Time:  now,
		Event: models.TaskEventClaimedForIntegrationFix,
		Agent: agentPtr,
	}
}
