package ops

import (
	"fmt"
	"log"
	"path/filepath"
	"slices"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
)

// releasedPathsLimit bounds the uncommitted declared paths a release records.
// Beyond it only committed work is known to predate the release.
const releasedPathsLimit = 500

// openClaim reports whether the task is still held under the claim its write
// boundary names, whose end has not been recorded.
func openClaim(task *models.Task) bool {
	b := task.WriteBoundary
	return b != nil && b.Agent != "" && b.Released == nil && optionalValue(task.AssignedTo) == b.Agent
}

func heldBy(agentID string) func(*models.Task) bool {
	return func(task *models.Task) bool { return optionalValue(task.AssignedTo) == agentID }
}

func isTask(taskID string) func(*models.Task) bool {
	return func(task *models.Task) bool { return task.ID == taskID }
}

// keepReleasedWork wraps a transaction that may end doer claims. Each selected
// task whose claim it ends keeps, in its write boundary, the content the
// claim's checkpoints covered, so that the next claim can tell it from an edit
// nobody owned. The content is read before the transaction, outside the state
// lock. A failed read never prevents a release: it is recorded as unknown, and
// the next claim then refuses surviving work instead of guessing.
func keepReleasedWork(bb *db.Blackboard, selected func(*models.Task) bool, mutate func(*models.State) error) func(*models.State) error {
	type captured struct {
		boundary *models.WriteBoundary
		work     *models.ReleasedWork
	}
	works := map[string]captured{}
	projectRoot := filepath.Dir(filepath.Dir(bb.GetStatePath()))
	if snapshot, err := bb.ReadSnapshot(); err == nil {
		g := git.New(projectRoot)
		for i := range snapshot.Tasks {
			task := &snapshot.Tasks[i]
			if !selected(task) || !openClaim(task) {
				continue
			}
			work, err := readReleasedWork(g, g.GetWorktreePath(task.ID), snapshot.Config.IntegrationBranch, task)
			if err != nil {
				log.Printf("WARNING: task %s: declared work not recorded at the end of its claim: %v", task.ID, err)
				continue
			}
			works[task.ID] = captured{boundary: task.WriteBoundary, work: work}
		}
	}
	return func(state *models.State) error {
		open := map[string]models.Task{}
		for i := range state.Tasks {
			if task := &state.Tasks[i]; selected(task) && openClaim(task) {
				open[task.ID] = *task
			}
		}
		if err := mutate(state); err != nil {
			return err
		}
		for id, before := range open {
			task := state.FindTask(id)
			if task == nil || !sameClaim(task.WriteBoundary, before.WriteBoundary) || (task.Status == before.Status && openClaim(task)) {
				continue
			}
			work := &models.ReleasedWork{}
			if known, ok := works[id]; ok && sameClaim(known.boundary, task.WriteBoundary) {
				work = known.work
			}
			task.WriteBoundary.Released = work
		}
		return nil
	}
}

// readReleasedWork reads the declared changes a task worktree holds now.
func readReleasedWork(g *git.Git, worktreeDir, integrationBranch string, task *models.Task) (*models.ReleasedWork, error) {
	changes, err := changesSinceBoundary(g, worktreeDir, integrationBranch, task)
	if err != nil {
		return nil, err
	}
	work := &models.ReleasedWork{Commit: changes.Head}
	if len(changes.covered) == 0 {
		return work, nil
	}
	layers, err := g.LayerVersions(worktreeDir, changes.covered)
	if err != nil {
		return nil, err
	}
	dirty := map[string][]string{}
	for path, versions := range layers {
		if len(versions) > 1 {
			dirty[path] = versions
		}
	}
	if len(dirty) > releasedPathsLimit {
		return nil, fmt.Errorf("%d uncommitted declared paths (limit %d)", len(dirty), releasedPathsLimit)
	}
	work.Dirty = dirty
	return work, nil
}

// editedAfterRelease returns the covered paths that hold a version the ended
// claim did not leave: its checkpoints do not cover that one. A path put back
// to its expected content is no such edit. While the claim is open it returns
// nothing.
func editedAfterRelease(g *git.Git, worktreeDir string, task *models.Task, changes *worktreeChanges) ([]string, error) {
	if len(changes.covered) == 0 || openClaim(task) {
		return nil, nil
	}
	released := task.WriteBoundary.Released
	if released == nil || released.Commit == "" {
		return changes.covered, nil
	}
	layers, err := g.LayerVersions(worktreeDir, changes.covered)
	if err != nil {
		return nil, err
	}
	committed, err := g.TreeVersions(worktreeDir, released.Commit, changes.covered)
	if err != nil {
		return nil, err
	}
	expected, err := g.TreeVersions(worktreeDir, changes.ExpectedTree, changes.covered)
	if err != nil {
		return nil, err
	}
	var edited []string
	for _, path := range changes.covered {
		if slices.ContainsFunc(layers[path], func(version string) bool {
			return version != committed[path] && version != expected[path] && !slices.Contains(released.Dirty[path], version)
		}) {
			edited = append(edited, path)
		}
	}
	return edited, nil
}

// refreshReleasedWork records a preserved worktree's declared changes again
// after an operation that rewrote them on the engine's or an operator's
// authority: adopting uncommitted work, a rebase, or a repair the engine asked
// for. Without it the next claim would take the rewrite for an unowned edit.
func refreshReleasedWork(bb *db.Blackboard, authority *models.AgentAuthority, g *git.Git, integrationBranch string, compared *models.Task) error {
	if compared.WriteBoundary == nil || compared.WriteBoundary.Released == nil {
		return nil
	}
	work, err := readReleasedWork(g, g.GetWorktreePath(compared.ID), integrationBranch, compared)
	if err != nil {
		return fmt.Errorf("record the rewritten work of task %s: %w", compared.ID, err)
	}
	return lifecycleMutation(bb, authority)(func(state *models.State) error {
		task, err := sameClaimedTask(state, compared)
		if err != nil {
			return err
		}
		task.WriteBoundary.Released = work
		return nil
	})
}
