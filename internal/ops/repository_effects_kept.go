package ops

import (
	"fmt"
	"os"
	"strings"

	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
)

// keptRetainedEffect names what a retained effect would have removed and is
// still there, with the commands that remove it, or "". It writes nothing: work
// saved there while the system was halted stays (ADR-0173 decision 7). The
// commands force no worktree removal. A live task gets no command: its next
// claim reuses the same path and branch, so a command run later would destroy
// that attempt.
func keptRetainedEffect(projectRoot string, state *models.State, effect repositoryEffect) string {
	gw := git.New(projectRoot)
	root := quoteShellArg(projectRoot)
	var names, commands []string
	worktree := func(taskID string) {
		path := gw.GetWorktreePath(taskID)
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			// A deleted folder can leave a registration that holds the branch.
			path = registeredWorktree(gw, paths.TaskBranchPrefix+taskID)
			if path == "" {
				return
			}
		}
		names = append(names, "worktree "+path)
		commands = append(commands, fmt.Sprintf("git -C %s worktree remove %s", root, quoteShellArg(path)))
	}
	branch := func(taskID string) {
		name := paths.TaskBranchPrefix + taskID
		if exists, err := gw.BranchExists(name); err == nil && !exists {
			return
		}
		names = append(names, "branch "+name)
		commands = append(commands, fmt.Sprintf("git -C %s branch -D %s", root, quoteShellArg(name)))
	}
	live := false
	switch effect.Kind {
	case repositoryEffectWorktreeDir:
		worktree(effect.TaskID)
	case repositoryEffectOwnBranch:
		branch(effect.TaskID)
	case repositoryEffectAttemptWorktree:
		// Only a live, unclaimed task still has an attempt effect here.
		live = true
		worktree(effect.TaskID)
		branch(effect.TaskID)
	case repositoryEffectPredecessorBranches:
		for _, name := range predecessorBranchesOwed(state, effect.TaskID) {
			branch(strings.TrimPrefix(name, paths.TaskBranchPrefix))
		}
	}
	if len(names) == 0 {
		return ""
	}
	kept := fmt.Sprintf("kept %s: a deferred cleanup of %s deletes nothing. ", strings.Join(names, ", "), effect.TaskID)
	if live {
		return kept + "The task is still live and its next claim reuses or replaces these, so copy out anything saved there first; no removal command is given"
	}
	return kept + "Save any work there, ignored files too, then remove it by running: " + strings.Join(commands, "; ")
}

// registeredWorktree returns the registered path holding branch whose folder
// is gone, or "".
func registeredWorktree(gw *git.Git, branch string) string {
	worktrees, err := gw.ListWorktrees()
	if err != nil {
		return ""
	}
	for _, worktree := range worktrees {
		if _, statErr := os.Lstat(worktree.Path); worktree.Branch == branch && os.IsNotExist(statErr) {
			return worktree.Path
		}
	}
	return ""
}

// quoteShellArg quotes value as one argument of a POSIX shell command line.
func quoteShellArg(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}
