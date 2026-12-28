package ops

import (
	stderrors "errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/errors"
	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
)

// Sources of a first observed change: the engine check that saw it.
const (
	observedAtClaim      = "claim-task"
	observedAtCheckpoint = "write-checkpoint"
	observedAtSubmission = "submit-for-review"
)

// writeEvidenceKey is the history detail holding what a closed write boundary
// recorded about its claim.
const writeEvidenceKey = "write_evidence"

const (
	// uncoveredPathsShown bounds the paths a refusal names in its text.
	uncoveredPathsShown = 10
	// boundaryResidueLimit bounds the uncommitted paths a boundary records: each
	// claim would add them to the state file.
	boundaryResidueLimit = 500
	// modes of the index entries the engine does not move aside.
	gitModeSymlink = "120000"
	gitModeGitlink = "160000"
)

// worktreeChanges is what survives in a task worktree since its boundary.
type worktreeChanges struct {
	*git.SurvivingChanges
	covered   []string
	uncovered []git.SurvivingChange
	// edited lists the uncovered paths that a checkpoint declared, but that
	// changed again after its claim ended.
	edited []string
}

// compareWithBoundary finds the changes made in a task worktree since its write
// boundary and those that no checkpoint of the boundary's claim covers: the
// path is undeclared, or it changed after that claim ended. It returns nil when
// the task has no boundary: it was claimed before boundaries were recorded.
func compareWithBoundary(g *git.Git, worktreeDir, integrationBranch string, task *models.Task) (*worktreeChanges, error) {
	if task.WriteBoundary == nil {
		return nil, nil
	}
	changes, err := changesSinceBoundary(g, worktreeDir, integrationBranch, task)
	if err != nil {
		return nil, err
	}
	if changes.edited, err = editedAfterRelease(g, worktreeDir, task, changes); err != nil {
		return nil, fmt.Errorf("compare task %s worktree with what its claim left: %w", task.ID, err)
	}
	if len(changes.edited) > 0 {
		changes.covered = slices.DeleteFunc(changes.covered, func(path string) bool { return slices.Contains(changes.edited, path) })
		changes.uncovered = slices.DeleteFunc(slices.Clone(changes.Changes), func(c git.SurvivingChange) bool { return slices.Contains(changes.covered, c.Path) })
	}
	return changes, nil
}

// changesSinceBoundary compares a task worktree with its write boundary and
// sorts the changes by whether a checkpoint of the boundary's claim declares
// them.
func changesSinceBoundary(g *git.Git, worktreeDir, integrationBranch string, task *models.Task) (*worktreeChanges, error) {
	boundary := task.WriteBoundary
	surviving, err := g.SurvivingChanges(worktreeDir, boundary.Commit, integrationBranch, boundary.Residue)
	if err != nil {
		return nil, fmt.Errorf("compare task %s worktree with its write boundary %s: %w", task.ID, shortSHA(boundary.Commit), err)
	}
	var checkpoints []models.TaskHistoryEntry
	if boundary.Agent != "" {
		checkpoints = CurrentCheckpoints(task.History, boundary.Agent)
	}
	changes := &worktreeChanges{SurvivingChanges: surviving}
	for _, change := range surviving.Changes {
		if CheckpointsCover(checkpoints, task.ID, change.Path) {
			changes.covered = append(changes.covered, change.Path)
		} else {
			changes.uncovered = append(changes.uncovered, change)
		}
	}
	return changes, nil
}

// captureWriteBoundary records the content of a task worktree as authorized. It
// refuses a worktree with too many uncommitted paths: without a baseline no
// later change could be told from what was already there.
func captureWriteBoundary(g *git.Git, taskID, worktreeDir string) (*models.WriteBoundary, error) {
	head, err := g.GetWorktreeHEAD(taskID)
	if err != nil {
		return nil, fmt.Errorf("read write boundary: %w", err)
	}
	residue, err := g.DirtyDigests(worktreeDir, boundaryResidueLimit)
	var tooMany *git.TooManyDirtyPathsError
	if stderrors.As(err, &tooMany) {
		return nil, &PreconditionError{Reason: fmt.Sprintf("the worktree of task %s holds %v; changes made before a checkpoint could not be told from them. Make git ignore what the worktree setup generates, in .gitignore or the repository's info/exclude file, then retry", taskID, tooMany)}
	}
	if err != nil {
		return nil, fmt.Errorf("read write boundary: %w", err)
	}
	return &models.WriteBoundary{Commit: head, Residue: residue}, nil
}

func hasTaskWorktree(projectRoot, taskID string) bool {
	_, err := os.Stat(git.New(projectRoot).GetWorktreePath(taskID))
	return err == nil
}

// refuseUncoveredDrafts blocks the claim of a reused worktree whose changes no
// checkpoint of the claim that made them declared: assigning it would turn them
// into the new claim's baseline. Worktree, index, HEAD and boundary are left as
// they were, so a retry is refused the same way until an operator decides.
func refuseUncoveredDrafts(bb *db.Blackboard, g *git.Git, ctx *claimContext) error {
	_, task, err := readTaskState(bb, ctx.taskID)
	if err != nil {
		return claimNotTaskFault(err)
	}
	if ctx.changes, err = compareWithBoundary(g, ctx.worktreeDir, ctx.integrationBranch, task); err != nil {
		return err
	}
	ctx.compared = task
	if ctx.changes == nil || len(ctx.changes.uncovered) == 0 {
		return nil
	}
	reason := uncoveredDraftsReason(task, ctx.changes)
	evidence := fmt.Sprintf("boundary %s; expected content is tree %s; paths: %s", task.WriteBoundary.Commit, ctx.changes.ExpectedTree, strings.Join(ctx.changes.uncoveredPaths(), ", "))
	if released := task.WriteBoundary.Released; released != nil && len(ctx.changes.edited) > 0 {
		evidence += fmt.Sprintf("; edited after the claim ended at commit %q: %s", released.Commit, strings.Join(ctx.changes.edited, ", "))
	}
	if err := markPreservedInitialClaimRecovery(bb, ctx, preservedClaimUncoveredDrafts, reason, evidence); err != nil {
		return fmt.Errorf("%s failed to record recovery state: %w", reason, err)
	}
	return &PreconditionError{Reason: reason}
}

// uncoveredDraftsReason words the refusal of a worktree nobody currently owns.
func uncoveredDraftsReason(task *models.Task, changes *worktreeChanges) string {
	reason := fmt.Sprintf("the worktree of task %s holds %d change(s) made after %s without a checkpoint that covered them: %s.",
		task.ID, len(changes.uncovered), shortSHA(task.WriteBoundary.Commit), describePaths(changes.uncoveredPaths()))
	if len(changes.edited) > 0 {
		reason += fmt.Sprintf(" Changed after the claim that declared them ended, %s: %s.", releasedAt(task), describePaths(changes.edited))
	}
	return reason
}

// releasedAt says where the content an ended claim left can be found.
func releasedAt(task *models.Task) string {
	if released := task.WriteBoundary.Released; released != nil && released.Commit != "" {
		return "at " + shortSHA(released.Commit)
	}
	return "with no record of what it left"
}

// uncoveredPaths lists the uncovered paths.
func (c *worktreeChanges) uncoveredPaths() []string {
	paths := make([]string, len(c.uncovered))
	for i, change := range c.uncovered {
		paths[i] = change.Path
	}
	return paths
}

// observesFirst reports whether an observation of changes would be the first
// of its kind in the boundary's claim.
func observesFirst(boundary *models.WriteBoundary, changes *worktreeChanges) bool {
	return boundary != nil && changes != nil &&
		(boundary.FirstObservedChange == nil && len(changes.Changes) > 0 ||
			boundary.FirstUndeclaredChange == nil && len(changes.uncovered) > 0)
}

// observeChanges records the first surviving change of the boundary's claim and
// the first one no checkpoint covered, with the checkpoint then in force. A
// later observation replaces neither.
func observeChanges(task *models.Task, changes *worktreeChanges, source string, now time.Time) {
	boundary := task.WriteBoundary
	if !observesFirst(boundary, changes) {
		return
	}
	evidence := &models.WriteEvidence{Path: changes.Changes[0].Path, Time: now, Source: source, Covered: true}
	if len(changes.uncovered) > 0 {
		evidence.Path, evidence.Covered = changes.uncovered[0].Path, false
	}
	if checkpoints := CurrentCheckpoints(task.History, boundary.Agent); len(checkpoints) > 0 {
		at := checkpoints[len(checkpoints)-1].Time
		evidence.Checkpoint = &at
	}
	if boundary.FirstObservedChange == nil {
		boundary.FirstObservedChange = evidence
	}
	if boundary.FirstUndeclaredChange == nil && !evidence.Covered {
		boundary.FirstUndeclaredChange = evidence
	}
}

// recordObservedChanges stores an observation in its own transaction, so that a
// later refusal keeps it. It is also the locked recheck that the caller still
// holds the claim it compared.
func recordObservedChanges(bb *db.Blackboard, authority *models.AgentAuthority, compared *models.Task, changes *worktreeChanges, source string) error {
	return lifecycleMutation(bb, authority)(func(state *models.State) error {
		task, err := sameClaimedTask(state, compared)
		if err != nil {
			return err
		}
		observeChanges(task, changes, source, time.Now().UTC())
		return nil
	})
}

// sameClaimedTask returns the task in state if it is still under the claim and
// boundary the caller compared.
func sameClaimedTask(state *models.State, compared *models.Task) (*models.Task, error) {
	task := state.FindTask(compared.ID)
	if task == nil {
		return nil, &errors.NotFoundError{Entity: notFoundEntityTask, ID: compared.ID}
	}
	if task.Status != compared.Status || optionalValue(task.AssignedTo) != optionalValue(compared.AssignedTo) || !sameClaim(task.WriteBoundary, compared.WriteBoundary) {
		return nil, fmt.Errorf("task %s changed owner or claim while its worktree was compared; requery it", compared.ID)
	}
	return task, nil
}

// replaceBoundary installs the next write boundary and attaches what the closed
// one recorded to the history event that replaces it.
func replaceBoundary(task *models.Task, next *models.WriteBoundary, event *models.TaskHistoryEntry) {
	if evidence := task.WriteBoundary.Evidence(); evidence != nil {
		if event.Extra == nil {
			event.Extra = map[string]any{}
		}
		event.Extra[writeEvidenceKey] = evidence
	}
	task.WriteBoundary = next
}

func sameClaim(a, b *models.WriteBoundary) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Commit == b.Commit && a.Agent == b.Agent &&
		(a.ClaimedAt == nil) == (b.ClaimedAt == nil) && (a.ClaimedAt == nil || a.ClaimedAt.Equal(*b.ClaimedAt))
}

func describePaths(paths []string) string {
	if len(paths) <= uncoveredPathsShown {
		return strings.Join(paths, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(paths[:uncoveredPathsShown], ", "), len(paths)-uncoveredPathsShown)
}

// uncoveredRefusal refuses a checkpoint or a submission because the worktree
// holds changes that no earlier checkpoint of this claim declared. recovery
// says what the doer can do about them.
func uncoveredRefusal(task *models.Task, changes *worktreeChanges, recovery string) *PreconditionError {
	paths := changes.uncoveredPaths()
	return &PreconditionError{
		Reason: fmt.Sprintf("task %s: %d changed path(s) not declared by a checkpoint written before the change in this claim: %s. %s",
			task.ID, len(paths), describePaths(paths), recovery),
		Details: map[string]any{
			"code":            "uncheckpointed_changes",
			"uncovered_paths": paths,
			"boundary_commit": task.WriteBoundary.Commit,
		},
	}
}

// draftRecovery names the way out for the uncovered paths: the engine moves
// them aside when each has a single version to keep, and otherwise the doer or
// an operator decides which version matters.
func draftRecovery(task *models.Task, changes *worktreeChanges, worktreeDir string) string {
	hard := ambiguousDrafts(task, changes)
	if len(hard) == 0 {
		return fmt.Sprintf("Rerun %q with --set-aside-drafts, declaring every file you will change: it moves these drafts to a directory it reports, restores the paths and writes the checkpoint. Then reapply what you still need. A checkpoint never widens the task's scope.",
			brand.Command("write-checkpoint", task.ID))
	}
	if HasCurrentCheckpoint(task.History, task.WriteBoundary.Agent) && !slices.ContainsFunc(hard, func(d ambiguousDraft) bool { return !d.committedOnly }) {
		return fmt.Sprintf("Already committed: %[4]s; that commit keeps them. For each, copy the file outside the worktree if you need it, put back its expected content with `git -C %[1]s restore --source=%[2]s --staged --worktree -- <path>` (`git -C %[1]s rm -- <path>` for a file that tree does not have) and commit only those paths with `git -C %[1]s commit --only -- <path>`. Then declare the paths with %[3]q, adding --set-aside-drafts if other drafts remain, reapply and commit. A checkpoint never widens the task's scope.",
			worktreeDir, changes.ExpectedTree, brand.Command("write-checkpoint", task.ID), describeAmbiguous(hard))
	}
	return fmt.Sprintf("Nothing was changed, because these paths hold more than one version or no version the engine can restore: %s. Run %q naming them; an operator decides what to keep.",
		describeAmbiguous(hard), brand.Command("mark-blocked", task.ID))
}

// ambiguousDraft is an uncovered path the engine will not move aside.
type ambiguousDraft struct {
	path, reason  string
	committedOnly bool
}

func describeAmbiguous(drafts []ambiguousDraft) string {
	texts := make([]string, len(drafts))
	for i, draft := range drafts {
		texts[i] = draft.path + " (" + draft.reason + ")"
	}
	return describePaths(texts)
}

// ambiguousDrafts returns the uncovered paths that do not have exactly one
// version to keep, held in the working file.
func ambiguousDrafts(task *models.Task, changes *worktreeChanges) []ambiguousDraft {
	var hard []ambiguousDraft
	for _, change := range changes.uncovered {
		_, residue := task.WriteBoundary.Residue[change.Path]
		switch {
		case residue:
			hard = append(hard, ambiguousDraft{path: change.Path, reason: "already uncommitted at the boundary, original not stored"})
		case change.Conflicted:
			hard = append(hard, ambiguousDraft{path: change.Path, reason: "conflicted"})
		case change.InHead:
			hard = append(hard, ambiguousDraft{path: change.Path, reason: "committed", committedOnly: !change.InWorktree})
		case change.InIndex && change.InWorktree:
			hard = append(hard, ambiguousDraft{path: change.Path, reason: "staged content differs from the file"})
		case change.InIndex && change.IndexMode == gitModeSymlink, change.IndexMode == gitModeGitlink, strings.HasSuffix(change.Path, "/"):
			hard = append(hard, ambiguousDraft{path: change.Path, reason: "not a regular file"})
		}
	}
	return hard
}
