package ops

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/identity"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/roles"
	"github.com/liza-mas/liza/internal/shellwrite"
)

// firstAttemptLockTimeout bounds how long the pre-tool hook waits to record the
// claim's first allowed write. The record is evidence, not a decision: missing
// it must not hold the tool call.
const firstAttemptLockTimeout = time.Second

// WorktreeWriteAttempt is one tool call about to write files.
type WorktreeWriteAttempt struct {
	// Authority is the session's own registration: an agent ID alone may
	// belong to a session that replaced it.
	Authority models.AgentAuthority
	Tool      string
	Writes    []shellwrite.Write
}

// taskWrite is a write inside a task worktree; rel is "." for the worktree.
type taskWrite struct {
	shellwrite.Write
	taskID, rel string
}

// CheckWorktreeWrite decides a tool call before it runs. It returns the reason
// to refuse it, or "" to let it run. Only a doer's writes to tracked or
// trackable files of a task worktree are judged: each needs the session to be
// the agent's current one and a checkpoint of the agent's current claim that
// declares the file (ADR-0268). State is read only once such a write is
// recognized; when it cannot be read, the write is refused.
func CheckWorktreeWrite(projectRoot string, attempt WorktreeWriteAttempt) string {
	writes := taskWrites(projectRoot, attempt.Writes)
	if len(writes) == 0 {
		return ""
	}
	agentID := attempt.Authority.ID
	role, err := identity.ExtractRole(agentID)
	if err != nil {
		return ""
	}
	resolver, _, err := loadResolver(projectRoot)
	if err != nil {
		return fmt.Sprintf("cannot tell whether this write is allowed: the pipeline cannot be loaded: %v", err)
	}
	if roleType, _ := resolver.RoleType(role); roleType != roles.RoleTypeDoer {
		return ""
	}
	bb := db.For(paths.New(projectRoot).StatePath())
	state, err := bb.ReadSnapshot()
	if err != nil {
		return fmt.Sprintf("cannot tell whether this write is allowed: task state cannot be read: %v. Retry.", err)
	}
	if RequireAgentAuthority(state, attempt.Authority) != nil {
		return fmt.Sprintf("Write refused (%s): this session is no longer the current registration of %s. Stop; another session owns its work.", writes[0].describe(), agentID)
	}
	g := git.New(projectRoot)
	for _, write := range writes {
		task := state.FindTask(write.taskID)
		if task == nil || task.AssignedTo == nil || *task.AssignedTo != agentID || !models.IsExecutingStatus(task, resolver) {
			return fmt.Sprintf("Write refused (%s): you do not currently hold task %s. Write only in the worktree of the task you claimed; keep scratch files outside worktrees.", write.describe(), write.taskID)
		}
		if reason := checkTaskWrite(g, state.Config.IntegrationBranch, task, agentID, write); reason != "" {
			return reason
		}
	}
	recordFirstAttempt(bb, state, attempt, writes[0])
	return ""
}

func (w taskWrite) describe() string {
	if w.Tree || w.rel == "." {
		return "this command changes the worktree"
	}
	return w.rel
}

func checkTaskWrite(g *git.Git, integrationBranch string, task *models.Task, agentID string, write taskWrite) string {
	command := brand.Command(writeCheckpointOperation, task.ID)
	checkpoints := CurrentCheckpoints(task.History, agentID)
	if len(checkpoints) == 0 {
		return fmt.Sprintf("Write refused (%s): your current claim of task %s has no checkpoint yet. Write one first, in its own command, with %q, declaring in --files-to-modify every file you will change; a checkpoint of an earlier claim does not count. Reading, running checks and scratch files outside the worktree need none.",
			write.describe(), task.ID, command)
	}
	if write.Tree || CheckpointsCover(checkpoints, task.ID, write.rel) || (write.Dir && declaresBelow(checkpoints, task.ID, write.rel)) || restoresExpected(g, integrationBranch, task, write) {
		return ""
	}
	return fmt.Sprintf("Write refused (%s): no checkpoint of your current claim of task %s declares it. If the task's scope includes it, write a new checkpoint with %q that declares it, then retry; a checkpoint never widens that scope. If it is a draft, keep it outside the worktree.",
		write.describe(), task.ID, command)
}

// declaresBelow reports a directory above a declared file. Creating it, or
// removing it once empty, is nothing git sees by itself.
func declaresBelow(checkpoints []models.TaskHistoryEntry, taskID, rel string) bool {
	for _, checkpoint := range checkpoints {
		for _, declared := range checkpointFiles(checkpoint) {
			if strings.HasPrefix(relativeDeclaration(declared, taskID), rel+"/") {
				return true
			}
		}
	}
	return false
}

// restoresExpected reports a git command that puts back what the path would
// hold had the doer never changed it, the documented way out of an undeclared
// change: a restore from the claim's boundary, the expected tree or an index
// entry that still holds that content, or the removal of a file the expected
// tree does not have.
func restoresExpected(g *git.Git, integrationBranch string, task *models.Task, write taskWrite) bool {
	if task.WriteBoundary == nil || (!write.Restores && !write.Removes) {
		return false
	}
	// git matches a pattern against its entries; only a literal path is looked up.
	if write.rel == "." || strings.ContainsAny(write.rel, gitPatternCharacters) {
		return false
	}
	worktreeDir := g.GetWorktreePath(task.ID)
	changes, err := g.SurvivingChanges(worktreeDir, task.WriteBoundary.Commit, integrationBranch, task.WriteBoundary.Residue)
	if err != nil {
		return false
	}
	expected, present, err := g.TreeEntryAt(changes.ExpectedTree, write.rel)
	if err != nil {
		return false
	}
	if write.Removes {
		return !present
	}
	if write.RestoreSource == "" {
		staged, err := g.IndexVersions(worktreeDir, []string{write.rel})
		return err == nil && present && staged[write.rel] == expected.Mode+" "+expected.OID
	}
	source := write.RestoreSource
	if source == headRevision {
		source = changes.Head
	}
	// A source from the command line reaches git only as an object name.
	if !isObjectName(source) {
		return false
	}
	restored, found, err := g.TreeEntryAt(source, write.rel)
	if err == nil && !found && !present {
		return true // git removes the file, which the claim did not start with
	}
	return err == nil && found && present && restored.OID == expected.OID && restored.Mode == expected.Mode
}

// gitPatternCharacters make a git pathspec a pattern.
const gitPatternCharacters = `*?[\`

// headRevision is the one symbolic source the gate resolves.
const headRevision = "HEAD"

// minObjectNameLength is git's shortest accepted abbreviation.
const minObjectNameLength = 4

func isObjectName(name string) bool {
	return len(name) >= minObjectNameLength && strings.Trim(name, "0123456789abcdef") == ""
}

// taskWrites keeps the writes inside a task worktree, each at the file it
// changes, leaving out git-ignored files and the worktree's git link.
func taskWrites(projectRoot string, writes []shellwrite.Write) []taskWrite {
	root := resolvedPath(filepath.Join(projectRoot, paths.WorktreesDirName))
	var kept []taskWrite
	for _, write := range settleCheckouts(root, writes) {
		target := write.Path
		if write.Follows {
			target = finalTarget(target)
		}
		relative, err := filepath.Rel(root, resolvedParent(target))
		if err != nil || relative == "." || !filepath.IsLocal(relative) {
			continue
		}
		taskID, rel, _ := strings.Cut(filepath.ToSlash(relative), "/")
		if rel == "" {
			rel = "."
		}
		if rel == paths.GitDirName || !write.Tree && rel != "." && git.New(projectRoot).IsIgnored(filepath.Join(root, taskID), rel) {
			continue
		}
		if write.Tree {
			rel = "."
		}
		kept = append(kept, taskWrite{Write: write, taskID: taskID, rel: path.Clean(rel)})
	}
	return kept
}

// settleCheckouts replaces each git checkout in a task worktree whose first
// operand may be a revision or a missing file by what git will do.
func settleCheckouts(root string, writes []shellwrite.Write) []shellwrite.Write {
	var settled []shellwrite.Write
	for _, write := range writes {
		checkout := write.Checkout
		relative, err := filepath.Rel(root, resolvedPath(write.Path))
		inside := err == nil && filepath.IsLocal(relative)
		switch {
		case checkout == nil || !inside:
			settled = append(settled, write)
		case !git.New(write.Path).NamesRevision(write.Path, checkout.Operand):
			settled = append(settled, checkout.AsFiles...)
		case len(checkout.AsRevision) > 0:
			settled = append(settled, checkout.AsRevision...)
		default:
			settled = append(settled, write)
		}
	}
	return settled
}

// resolvedPath follows the symlinks of the longest existing part of p.
func resolvedPath(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return resolved
	}
	parent := filepath.Dir(p)
	if parent == p {
		return p
	}
	return filepath.Join(resolvedPath(parent), filepath.Base(p))
}

// resolvedParent follows symlinks above p but not p itself: replacing or
// removing a link changes the link.
func resolvedParent(p string) string {
	return filepath.Join(resolvedPath(filepath.Dir(p)), filepath.Base(p))
}

// maxLinkHops bounds a chain of links, as the system's own lookup does.
const maxLinkHops = 40

// finalTarget follows p while it is a symlink, a dangling one included: a write
// through it creates the file it names.
func finalTarget(p string) string {
	for range maxLinkHops {
		target, err := os.Readlink(p)
		if err != nil {
			return p
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(resolvedPath(filepath.Dir(p)), target)
		}
		p = target
	}
	return p
}

// recordFirstAttempt stores the first write the hook let through in the claim.
// The tool may still fail or change nothing, so it is not called a change.
func recordFirstAttempt(bb *db.Blackboard, snapshot *models.State, attempt WorktreeWriteAttempt, write taskWrite) {
	task := snapshot.FindTask(write.taskID)
	if task.WriteBoundary == nil || task.WriteBoundary.FirstAllowedAttempt != nil {
		return
	}
	compared := task.WriteBoundary
	_ = bb.WithLockTimeout(firstAttemptLockTimeout).Modify(func(state *models.State) error {
		live := state.FindTask(write.taskID)
		if RequireAgentAuthority(state, attempt.Authority) != nil || live == nil || !sameClaim(live.WriteBoundary, compared) || live.WriteBoundary.FirstAllowedAttempt != nil {
			return errNothingToRecord
		}
		checkpoints := CurrentCheckpoints(live.History, attempt.Authority.ID)
		if len(checkpoints) == 0 {
			return errNothingToRecord
		}
		at := checkpoints[len(checkpoints)-1].Time
		live.WriteBoundary.FirstAllowedAttempt = &models.WriteEvidence{Path: write.rel, Time: time.Now().UTC(), Source: attempt.Tool, Checkpoint: &at,
			Covered: write.Tree || CheckpointsCover(checkpoints, live.ID, write.rel)}
		return nil
	})
}

// errNothingToRecord aborts the evidence transaction without a state write.
var errNothingToRecord = fmt.Errorf("nothing to record")
