package ops

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/identity"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/roles"
	"github.com/liza-mas/liza/internal/shellwrite"
)

// DirectCheckAttempt is one shell command a session is about to run.
type DirectCheckAttempt struct {
	Authority models.AgentAuthority
	// TaskID is the task the session was launched for, if any.
	TaskID string
	// LaunchID identifies the launch of the provider. Without one, nothing is
	// recorded.
	LaunchID string
	Command  string
	Dir      string
	Getenv   func(string) string
}

// directCheck is one check of an attempt, with the checkout it acts on.
type directCheck struct {
	call shellwrite.Call
	// place is where the check works, told only with dirKnown.
	place    checkoutPlace
	dirKnown bool
}

// wrong reports a check that would work in another checkout of the project than
// the task's worktree.
func (c directCheck) wrong(taskID string) bool {
	return c.dirKnown && c.place.inside && c.place.taskID != taskID
}

// GateDirectChecks decides a shell command before it runs. It returns the
// reason to refuse it, or "" to let it run. A check is a program and operation
// some task of the project declares in its validation. A doer or reviewer that
// holds a task may not aim one at the main checkout or at another task's
// worktree: its result would not describe the task (ADR-0271). Whatever cannot
// be told, unreadable state included, lets the command run. projectRoot
// resolves the project a directory belongs to.
func GateDirectChecks(attempt DirectCheckAttempt, projectRoot func(dir string) (string, error)) string {
	candidates := candidateChecks(attempt)
	if len(candidates) == 0 {
		return ""
	}
	root, ok := checkedProject(attempt.Dir, candidates, projectRoot)
	if !ok {
		return ""
	}
	task, state := heldTask(root, attempt)
	if task == nil {
		return ""
	}
	checks := declaredChecks(root, task.ID, state, candidates)
	attempt.record(root, task.ID, checks)
	for _, check := range checks {
		if check.wrong(task.ID) {
			return attempt.refuse(root, task.ID, check)
		}
	}
	return ""
}

// checkedProject finds the project from the shell's directory or, when that is
// outside any, from the directories the command moves to.
func checkedProject(dir string, candidates []checkCommand, projectRoot func(string) (string, error)) (string, bool) {
	dirs := []string{dir}
	for _, candidate := range candidates {
		if workDir, known := candidate.workDir(); known {
			dirs = append(dirs, workDir)
		}
	}
	for _, dir := range dirs {
		if root, err := projectRoot(dir); err == nil {
			return resolvedPath(root), true
		}
	}
	return "", false
}

// heldTask returns the task whose assigned worktree the session works in, or
// nil for a session that is not judged: another role, a replaced registration,
// no task, or a task without a worktree.
func heldTask(root string, attempt DirectCheckAttempt) (*models.Task, *models.State) {
	agentID := attempt.Authority.ID
	role, err := identity.ExtractRole(agentID)
	if err != nil {
		return nil, nil
	}
	resolver, _, err := loadResolver(root)
	if err != nil {
		return nil, nil
	}
	if roleType, _ := resolver.RoleType(role); roleType != roles.RoleTypeDoer && roleType != roles.RoleTypeReviewer {
		return nil, nil
	}
	state, err := db.For(paths.New(root).StatePath()).ReadSnapshot()
	if err != nil || RequireAgentAuthority(state, attempt.Authority) != nil {
		return nil, nil
	}
	for _, taskID := range []string{optionalValue(state.Agents[agentID].CurrentTask), attempt.TaskID} {
		task := state.FindTask(taskID)
		if task == nil || (optionalValue(task.AssignedTo) != agentID && optionalValue(task.ReviewingBy) != agentID) {
			continue
		}
		if place := placeOf(root, git.New(root).GetWorktreePath(taskID)); isDirectory(place.path) {
			return task, state
		}
	}
	return nil, nil
}

// declaredChecks keeps the candidates that some task's validation declares. One
// that may run a script the project does not hold is not certain to work in a
// wrong checkout for taskID, whatever its directory.
func declaredChecks(root, taskID string, state *models.State, candidates []checkCommand) []directCheck {
	for i := range candidates {
		candidates[i].open = candidates[i].open || candidates[i].namesPath(root)
	}
	var declared []checkCommand
	seen := map[string]bool{}
	for i := range state.Tasks {
		for _, command := range state.Tasks[i].Validation {
			if !seen[command] && slices.ContainsFunc(candidates, func(c checkCommand) bool { return strings.Contains(command, c.program) }) {
				seen[command] = true
				declared = append(declared, candidateChecks(DirectCheckAttempt{Command: command, Dir: root, Getenv: func(string) string { return "" }})...)
			}
		}
	}
	for i := range declared {
		declared[i].open = declared[i].open || declared[i].namesPath(root)
	}
	var checks []directCheck
	for _, candidate := range candidates {
		if candidate.outside(root) || !slices.ContainsFunc(declared, candidate.sameCheck) {
			continue
		}
		check := directCheck{call: candidate.call}
		if dir, known := candidate.workDir(); known && !candidate.pointsElsewhere(root, dir) {
			check.place, check.dirKnown = placeOf(root, dir), true
		}
		if check.wrong(taskID) && candidate.maybeOutside(root) {
			check.dirKnown = false
		}
		checks = append(checks, check)
	}
	return checks
}

// checkoutPlace says which checkout of the project a directory belongs to.
type checkoutPlace struct {
	// path is the directory with its links followed.
	path string
	// inside is false outside the project. taskID is empty in the main checkout.
	inside bool
	taskID string
	// rel is the directory within its checkout.
	rel string
}

func placeOf(root, dir string) checkoutPlace {
	root = resolvedPath(root)
	place := checkoutPlace{path: resolvedPath(dir)}
	rel, err := filepath.Rel(root, place.path)
	if err != nil || !filepath.IsLocal(rel) {
		return place
	}
	place.inside, place.rel = true, filepath.ToSlash(rel)
	below, inWorktrees := strings.CutPrefix(place.rel, paths.WorktreesDirName+"/")
	if inWorktrees {
		place.taskID, place.rel, _ = strings.Cut(below, "/")
		if place.rel == "" {
			place.rel = "."
		}
	}
	return place
}

func (p checkoutPlace) sameCheckout(other checkoutPlace) bool {
	return p.inside == other.inside && p.taskID == other.taskID
}

func (p checkoutPlace) describe() string {
	where := "the main checkout"
	if p.taskID != "" {
		where = "the worktree of task " + p.taskID
	}
	return fmt.Sprintf("%s (%s)", where, p.path)
}

func (attempt DirectCheckAttempt) refuse(root, taskID string, check directCheck) string {
	worktree := placeOf(root, git.New(root).GetWorktreePath(taskID)).path
	if same := filepath.Join(worktree, filepath.FromSlash(check.place.rel)); isDirectory(same) {
		worktree = same
	}
	// The command is for the shell, which takes a backslash for an escape.
	return fmt.Sprintf("Check refused (%s): it would run in %s, so its result would not describe task %s. Run it in %s: use the tool's own directory option or your execution tool's working directory, or run `cd %s` first. Reading, git and %s commands are not concerned. To check another revision, use a copy outside the project.",
		attempt.masked(check.call), check.place.describe(), taskID, worktree, filepath.ToSlash(worktree), brand.RuntimeValues().BinaryName)
}
