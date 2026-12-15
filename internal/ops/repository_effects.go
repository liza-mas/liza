package ops

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"

	"github.com/liza-mas/liza/internal/archiveobject"
	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/filelock"
	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
)

// Halt-fenced repository effects (ADR-0173 decision 7). A Git write the
// engine admits outside a merge holds the work-admission lock shared from a
// lock-free halt check through its last Git effect, so the barrier that
// `pause` awaits also waits for it: claim provisioning and rollback, the
// orphaned-base heal, deferred-validation lane steps and the retirement
// cleanups below. In a halt mode, or when the state cannot be read, a write is
// refused before it starts. A refused retirement cleanup is retained: it is
// recorded under the state directory after its state commit and replayed
// under the same fence once work is admitted again, while still owed. The
// merge's own retirement is not fenced: a merge prepared before the halt
// finishes.

// repositoryEffectOperation labels the fence's lock hold.
const repositoryEffectOperation = "repository-cleanup"

// repositoryEffectsDirName holds one file per retained effect.
const repositoryEffectsDirName = "repository-effects"

// taskBranchRefPrefix qualifies a task branch name as a ref.
const taskBranchRefPrefix = "refs/heads/"

// unreadableRepositoryEffectSuffix sets aside a record that cannot be
// replayed, so the records after it still drain.
const unreadableRepositoryEffectSuffix = ".bad"

type repositoryEffectKind string

const (
	// repositoryEffectWorktreeDir removes a worktree directory, keeping its branch.
	repositoryEffectWorktreeDir repositoryEffectKind = "worktree-dir"
	// repositoryEffectOwnBranch deletes the task's own branch.
	repositoryEffectOwnBranch repositoryEffectKind = "own-branch"
	// repositoryEffectPredecessorBranches deletes the branches of superseded
	// predecessors the task was the last live successor of.
	repositoryEffectPredecessorBranches repositoryEffectKind = "predecessor-branches"
	// repositoryEffectAttemptWorktree removes a rolled-over or failed attempt's
	// worktree and branch; the task ID is reused by the next attempt.
	repositoryEffectAttemptWorktree repositoryEffectKind = "attempt-worktree"
)

// repositoryEffect is one Git effect owed for a task whose state is final.
type repositoryEffect struct {
	TaskID string               `json:"task_id"`
	Kind   repositoryEffectKind `json:"kind"`
	// BranchTip is the task branch's commit when an own-branch deletion was
	// retained; the replay keeps a branch that moved since.
	BranchTip string `json:"branch_tip,omitempty"`
	// BranchTips binds every branch a retained effect may delete to the tip
	// observed when the obligation was recorded.
	BranchTips         map[string]string `json:"branch_tips,omitempty"`
	BranchTipsCaptured bool              `json:"branch_tips_captured,omitempty"`
}

// retainedRepositoryEffect is a retained effect and the record holding it.
type retainedRepositoryEffect struct {
	effect repositoryEffect
	path   string
	id     string
}

// testRepositoryEffectHook runs inside the fence before the effects; nil in
// production.
var testRepositoryEffectHook func()

// withRepositoryWriteAdmission runs fn, a Git write admitted for operation,
// with the state snapshot that admitted it, holding the work-admission lock
// shared from the halt check through fn's return, and returns fn's error. In
// a halt mode it returns a SystemHaltedError without running fn. Inside, only
// a lock-free snapshot is read: no state, integration or lifecycle lock is
// taken while holding the work-admission lock.
func withRepositoryWriteAdmission(projectRoot, operation string, fn func(*models.State) error) error {
	return withRepositoryWriteAdmissionContext(context.Background(), projectRoot, operation, fn)
}

func withRepositoryWriteAdmissionContext(ctx context.Context, projectRoot, operation string, fn func(*models.State) error) error {
	var fnErr error
	err := WithWorkAdmissionSharedLock(ctx, projectRoot, operation, func() error {
		state, err := db.For(paths.New(projectRoot).StatePath()).ReadSnapshot()
		if err != nil {
			return fmt.Errorf("read state for %s: %w", operation, err)
		}
		if err := RequireWorkAdmitted(state, operation); err != nil {
			return err
		}
		if testRepositoryEffectHook != nil {
			testRepositoryEffectHook()
		}
		fnErr = fn(state)
		return nil
	})
	if err != nil {
		return err
	}
	return fnErr
}

// withRepositoryEffectAdmission is withRepositoryWriteAdmission for the
// retirement cleanups, whose Git failures are warnings.
func withRepositoryEffectAdmission(projectRoot string, fn func(*models.State)) error {
	return withRepositoryWriteAdmission(projectRoot, repositoryEffectOperation, func(state *models.State) error {
		fn(state)
		return nil
	})
}

// runRepositoryEffects applies effects in order under the halt fence. It
// reports whether they ran, and their warnings. Refused effects are retained
// for the next drain; a refusal other than a halt is also a warning. A caller
// that passes an attempt-worktree effect holds that task's claim lock.
func runRepositoryEffects(bb *db.Blackboard, projectRoot string, effects []repositoryEffect) (bool, []string) {
	if len(effects) == 0 {
		return true, nil
	}
	var warnings []string
	err := withRepositoryEffectAdmission(projectRoot, func(*models.State) {
		gw := git.New(projectRoot)
		for _, effect := range effects {
			warnings = append(warnings, applyRepositoryEffect(bb, gw, effect)...)
		}
	})
	if err == nil {
		return true, warnings
	}
	if !stderrors.Is(err, ErrSystemHalted) {
		warnings = append(warnings, fmt.Sprintf("repository cleanup deferred: %v", err))
	}
	var records []retainedRepositoryEffect
	for _, effect := range effects {
		record, kept, retainErr := retainRepositoryEffect(projectRoot, effect)
		if retainErr != nil {
			warnings = append(warnings, fmt.Sprintf("failed to retain %s cleanup of %s: %v", effect.Kind, effect.TaskID, retainErr))
		} else if kept {
			records = append(records, record)
		}
	}
	// A resume that committed after the refusal may have drained before these
	// records existed; replay them now if work is admitted again.
	if len(records) == 0 || !repositoryWorkAdmitted(projectRoot) {
		return false, warnings
	}
	ran := true
	for _, record := range records {
		applied, replayWarnings, replayErr := replayRetainedRepositoryEffect(bb, projectRoot, record)
		warnings = append(warnings, replayWarnings...)
		if replayErr != nil {
			return false, warnings
		}
		ran = ran && applied
	}
	return ran, warnings
}

// repositoryWorkAdmitted reports, from a lock-free snapshot, whether work is
// admitted now.
func repositoryWorkAdmitted(projectRoot string) bool {
	state, err := db.For(paths.New(projectRoot).StatePath()).ReadSnapshot()
	return err == nil && RequireWorkAdmitted(state, repositoryEffectOperation) == nil
}

// applyRepositoryEffect runs one effect's Git work. Failures are warnings:
// the state that owes the effect is already committed.
func applyRepositoryEffect(bb *db.Blackboard, gw *git.Git, effect repositoryEffect) []string {
	switch effect.Kind {
	case repositoryEffectWorktreeDir:
		if err := gw.RemoveWorktreeDir(effect.TaskID); err != nil {
			return []string{fmt.Sprintf("failed to remove worktree directory of %s: %v", effect.TaskID, err)}
		}
	case repositoryEffectOwnBranch:
		if !effect.BranchTipsCaptured {
			return deleteOwnTaskBranch(gw, effect.TaskID)
		}
		return deleteRetainedBranch(gw, paths.TaskBranchPrefix+effect.TaskID, effect.BranchTip)
	case repositoryEffectPredecessorBranches:
		if effect.BranchTipsCaptured {
			return cleanupPredecessorBranches(bb, gw, effect.TaskID, effect.BranchTips)
		}
		return cleanupPredecessorBranches(bb, gw, effect.TaskID)
	case repositoryEffectAttemptWorktree:
		if !effect.BranchTipsCaptured {
			if err := gw.RemoveWorktree(effect.TaskID); err != nil {
				return []string{fmt.Sprintf("failed to remove worktree for task %s: %v", effect.TaskID, err)}
			}
			return nil
		}
		branch := paths.TaskBranchPrefix + effect.TaskID
		tip, ok := effect.BranchTips[branch]
		if !ok || tip == "" {
			return []string{fmt.Sprintf("kept worktree for %s: branch tip was not captured when cleanup was retained", effect.TaskID)}
		}
		if err := ensureRetainedBranchTip(gw, branch, tip); err != nil {
			return []string{err.Error()}
		}
		worktrees, err := gw.ListWorktrees()
		if err != nil {
			return []string{fmt.Sprintf("kept worktree for %s: cannot verify branch checkouts: %v", effect.TaskID, err)}
		}
		ownWorktree, err := filepath.EvalSymlinks(gw.GetWorktreePath(effect.TaskID))
		if err != nil {
			return []string{fmt.Sprintf("kept worktree for %s: cannot resolve its path: %v", effect.TaskID, err)}
		}
		for _, worktree := range worktrees {
			if worktree.Branch != branch {
				continue
			}
			otherWorktree, pathErr := filepath.EvalSymlinks(worktree.Path)
			if pathErr != nil || filepath.Clean(otherWorktree) != filepath.Clean(ownWorktree) {
				return []string{fmt.Sprintf("kept worktree for %s: branch %s is checked out in another or unreadable worktree", effect.TaskID, branch)}
			}
		}
		if err := gw.RemoveWorktreeDir(effect.TaskID); err != nil {
			return []string{fmt.Sprintf("failed to remove worktree for task %s: %v", effect.TaskID, err)}
		}
		if err := gw.DeleteBranchIfMatches(branch, tip); err != nil {
			return []string{fmt.Sprintf("kept branch %s after worktree cleanup: %v", branch, err)}
		}
	default:
		return []string{fmt.Sprintf("unknown repository cleanup %q for %s", effect.Kind, effect.TaskID)}
	}
	return nil
}

func ensureRetainedBranchTip(gw *git.Git, branch, expected string) error {
	actual, err := gw.GetCommitSHA(taskBranchRefPrefix + branch)
	if err != nil {
		return fmt.Errorf("kept branch %s: tip is unreadable: %w", branch, err)
	}
	if actual != expected {
		return fmt.Errorf("kept branch %s: it moved from %s to %s since cleanup was retained", branch, shortSHA(expected), shortSHA(actual))
	}
	return nil
}

func deleteRetainedBranch(gw *git.Git, branch, expected string) []string {
	if expected == "" {
		return []string{fmt.Sprintf("kept branch %s: tip was not captured when cleanup was retained", branch)}
	}
	if err := ensureRetainedBranchTip(gw, branch, expected); err != nil {
		return []string{err.Error()}
	}
	if err := gw.DeleteBranchIfMatches(branch, expected); err != nil {
		return []string{fmt.Sprintf("kept branch %s: %v", branch, err)}
	}
	return nil
}

// replayedRepositoryEffect returns the effect a retained record still owes
// under the current state. A task that is live again owns its artifacts: a
// worktree or branch effect for a non-terminal task is dropped, and an attempt
// removal only applies while the next attempt is unclaimed and unprovisioned.
// Once the task is terminal or gone, an attempt removal keeps the branch,
// which successors may need, and removes only the directory.
func replayedRepositoryEffect(state *models.State, effect repositoryEffect) (repositoryEffect, bool) {
	task := state.FindTask(effect.TaskID)
	retired := task == nil || task.Status.IsTerminal()
	switch effect.Kind {
	case repositoryEffectPredecessorBranches:
		return effect, true
	case repositoryEffectAttemptWorktree:
		if retired {
			return repositoryEffect{TaskID: effect.TaskID, Kind: repositoryEffectWorktreeDir}, true
		}
		return effect, task.Worktree == nil && task.AssignedTo == nil
	default:
		return effect, retired
	}
}

func repositoryEffectsDir(projectRoot string) string {
	return filepath.Join(paths.New(projectRoot).LizaDir(), repositoryEffectsDirName)
}

// repositoryEffectOrder ranks kinds so a drain, which runs records in name
// order, removes every worktree before deleting a branch it may check out.
var repositoryEffectOrder = map[repositoryEffectKind]int{
	repositoryEffectAttemptWorktree:     0,
	repositoryEffectWorktreeDir:         1,
	repositoryEffectOwnBranch:           2,
	repositoryEffectPredecessorBranches: 3,
}

func repositoryEffectFile(projectRoot string, effect repositoryEffect) string {
	prefix := fmt.Sprintf("%d-%s--", repositoryEffectOrder[effect.Kind], effect.Kind)
	name := prefix + effect.TaskID + ".json"
	// Keep short historical names and room for quarantine sidecars. Record
	// temporaries use fixed .pending-* names; the lock helper separately bounds
	// its owner metadata and temporary siblings without renaming records.
	if len(name)+len(".lock.owner.json") > 255 {
		sum := sha256.Sum256([]byte(effect.TaskID))
		name = prefix + "~" + hex.EncodeToString(sum[:]) + ".json"
	}
	return filepath.Join(repositoryEffectsDir(projectRoot), name)
}

func withRepositoryEffectRecordLock(recordPath string, fn func() error) error {
	lockDir := filepath.Join(filepath.Dir(recordPath), ".locks")
	if err := os.MkdirAll(lockDir, 0o755); err != nil {
		return err
	}
	lockName := filepath.Base(recordPath)
	// Owner metadata is written via .lock.owner.json.tmp-* before rename.
	// Hash only the lock key so current record names and identities stay stable.
	if len(lockName)+len(".lock.owner.json")+32 > 255 {
		sum := sha256.Sum256([]byte(lockName))
		lockName = "~" + hex.EncodeToString(sum[:])
	}
	return filelock.New(filepath.Join(lockDir, lockName)).WithLockOperation(repositoryEffectOperation, fn)
}

func retireRetainedAttemptWorktree(projectRoot, taskID string) error {
	effect := repositoryEffect{TaskID: taskID, Kind: repositoryEffectAttemptWorktree}
	path := repositoryEffectFile(projectRoot, effect)
	return withRepositoryEffectRecordLock(path, func() error {
		current, err := readRetainedRepositoryEffect(path)
		if stderrors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read superseded attempt cleanup: %w", err)
		}
		if current.TaskID != taskID || current.Kind != repositoryEffectAttemptWorktree {
			return fmt.Errorf("retained cleanup at %s does not match the replaced attempt", path)
		}
		if err := os.Remove(path); err != nil && !stderrors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove superseded attempt cleanup: %w", err)
		}
		return archiveobject.SyncDir(filepath.Dir(path))
	})
}

func captureRepositoryEffectBranchTips(projectRoot string, effect repositoryEffect) (map[string]string, error) {
	tips := make(map[string]string)
	gw := git.New(projectRoot)
	var branches []string
	switch effect.Kind {
	case repositoryEffectOwnBranch, repositoryEffectAttemptWorktree:
		branches = []string{paths.TaskBranchPrefix + effect.TaskID}
	case repositoryEffectPredecessorBranches:
		state, err := db.For(paths.New(projectRoot).StatePath()).ReadSnapshot()
		if err != nil {
			return nil, fmt.Errorf("read state to retain predecessor cleanup: %w", err)
		}
		for i := range state.Tasks {
			predecessor := &state.Tasks[i]
			if predecessor.Status != models.TaskStatusSuperseded || !slices.Contains(predecessor.SupersededBy, effect.TaskID) {
				continue
			}
			allTerminal := true
			for _, successorID := range predecessor.SupersededBy {
				successor := state.FindTask(successorID)
				if successor == nil || !successor.Status.IsTerminal() {
					allTerminal = false
					break
				}
			}
			if allTerminal {
				branches = append(branches, paths.TaskBranchPrefix+predecessor.ID)
			}
		}
	}
	for _, branch := range branches {
		exists, err := gw.BranchExists(branch)
		if err != nil {
			return nil, fmt.Errorf("check branch %s before retaining cleanup: %w", branch, err)
		}
		if !exists {
			continue
		}
		tip, err := gw.GetCommitSHA(taskBranchRefPrefix + branch)
		if err != nil {
			return nil, fmt.Errorf("read branch %s tip before retaining cleanup: %w", branch, err)
		}
		tips[branch] = tip
	}
	return tips, nil
}

// retainRepositoryEffect records a refused effect durably and returns the
// record; kept is false when nothing is owed (an own branch already gone).
// Recording the same effect twice keeps one record. An own-branch record
// carries the branch tip it would delete.
func retainRepositoryEffect(projectRoot string, effect repositoryEffect) (retainedRepositoryEffect, bool, error) {
	if err := paths.ValidateTaskID(effect.TaskID); err != nil {
		return retainedRepositoryEffect{}, false, err
	}
	if effect.BranchTips == nil {
		effect.BranchTips = map[string]string{}
	}
	if len(effect.BranchTips) == 0 {
		tips, err := captureRepositoryEffectBranchTips(projectRoot, effect)
		if err != nil {
			return retainedRepositoryEffect{}, false, err
		}
		effect.BranchTips = tips
	}
	effect.BranchTipsCaptured = true
	if effect.Kind == repositoryEffectOwnBranch {
		branch := paths.TaskBranchPrefix + effect.TaskID
		if tip := effect.BranchTips[branch]; tip == "" {
			return retainedRepositoryEffect{}, false, nil
		} else {
			effect.BranchTip = tip
		}
	}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return retainedRepositoryEffect{}, false, err
	}
	record := retainedRepositoryEffect{effect: effect, path: repositoryEffectFile(projectRoot, effect), id: hex.EncodeToString(token[:])}
	data, err := json.Marshal(struct {
		ID     string           `json:"record_id"`
		Effect repositoryEffect `json:"effect"`
	}{ID: record.id, Effect: effect})
	if err != nil {
		return retainedRepositoryEffect{}, false, err
	}
	dir := repositoryEffectsDir(projectRoot)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return retainedRepositoryEffect{}, false, err
	}
	tmp, err := os.CreateTemp(dir, ".pending-*")
	if err != nil {
		return retainedRepositoryEffect{}, false, err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return retainedRepositoryEffect{}, false, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return retainedRepositoryEffect{}, false, err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return retainedRepositoryEffect{}, false, err
	}
	// The unique ID distinguishes replacements with identical payloads.
	if err := withRepositoryEffectRecordLock(record.path, func() error {
		return os.Rename(tmp.Name(), record.path)
	}); err != nil {
		_ = os.Remove(tmp.Name())
		return retainedRepositoryEffect{}, false, err
	}
	if err := archiveobject.SyncDir(dir); err != nil {
		return retainedRepositoryEffect{}, false, err
	}
	return record, true, nil
}

// listRetainedRepositoryEffects returns the retained effects in drain order,
// with warnings. A record that cannot be read or decoded is set aside with the
// unreadable suffix, so it is reported once and the others still drain.
func listRetainedRepositoryEffects(projectRoot string) ([]retainedRepositoryEffect, []string) {
	return listRetainedRepositoryEffectsWithHook(projectRoot, nil)
}

func listRetainedRepositoryEffectsWithHook(projectRoot string, beforeQuarantine func(string)) ([]retainedRepositoryEffect, []string) {
	dir := repositoryEffectsDir(projectRoot)
	entries, err := os.ReadDir(dir)
	if stderrors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, []string{fmt.Sprintf("retained repository cleanup unreadable: %v", err)}
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() && filepath.Ext(entry.Name()) == ".json" {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	var warnings []string
	records := make([]retainedRepositoryEffect, 0, len(names))
	for _, name := range names {
		path := filepath.Join(dir, name)
		effect, readErr := readRetainedRepositoryEffect(path)
		if readErr == nil {
			id, idErr := retainedRepositoryEffectID(path)
			if idErr != nil {
				warnings = append(warnings, fmt.Sprintf("retained repository cleanup %s identity unreadable: %v", name, idErr))
				continue
			}
			records = append(records, retainedRepositoryEffect{effect: effect, path: path, id: id})
			continue
		}
		if beforeQuarantine != nil {
			beforeQuarantine(path)
		}
		current, warning := recheckUnreadableRepositoryEffect(path, name)
		if current != nil {
			records = append(records, *current)
		}
		if warning != "" {
			warnings = append(warnings, warning)
		}
	}
	return records, warnings
}

func recheckUnreadableRepositoryEffect(path, name string) (*retainedRepositoryEffect, string) {
	var record *retainedRepositoryEffect
	var warning string
	lockErr := withRepositoryEffectRecordLock(path, func() error {
		effect, err := readRetainedRepositoryEffect(path)
		if stderrors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err == nil {
			id, idErr := retainedRepositoryEffectID(path)
			if idErr != nil {
				warning = fmt.Sprintf("retained repository cleanup %s identity unreadable: %v", name, idErr)
				return nil
			}
			record = &retainedRepositoryEffect{effect: effect, path: path, id: id}
			return nil
		}
		if renameErr := os.Rename(path, path+unreadableRepositoryEffectSuffix); renameErr != nil {
			warning = fmt.Sprintf("retained repository cleanup %s is unreadable: %v; setting it aside failed: %v", name, err, renameErr)
			return nil
		}
		warning = fmt.Sprintf("retained repository cleanup %s is unreadable and was set aside as %s: %v", name, name+unreadableRepositoryEffectSuffix, err)
		return nil
	})
	if lockErr != nil {
		return nil, fmt.Sprintf("retained repository cleanup %s could not be revalidated: %v", name, lockErr)
	}
	return record, warning
}

func readRetainedRepositoryEffect(path string) (repositoryEffect, error) {
	var effect repositoryEffect
	data, err := os.ReadFile(path)
	if err != nil {
		return effect, err
	}
	var envelope struct {
		Effect *repositoryEffect `json:"effect"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return effect, err
	}
	if envelope.Effect != nil {
		effect = *envelope.Effect
	} else if err := json.Unmarshal(data, &effect); err != nil {
		return effect, err
	}
	// Every decoded disk record is retained, whether it uses the current
	// envelope or a legacy flat shape. Missing tip evidence must fail closed.
	effect.BranchTipsCaptured = true
	if effect.BranchTip != "" && len(effect.BranchTips) == 0 {
		effect.BranchTips = map[string]string{paths.TaskBranchPrefix + effect.TaskID: effect.BranchTip}
	}
	if err := paths.ValidateTaskID(effect.TaskID); err != nil {
		return effect, err
	}
	if _, known := repositoryEffectOrder[effect.Kind]; !known {
		return effect, fmt.Errorf("unknown repository cleanup %q", effect.Kind)
	}
	return effect, nil
}

func retainedRepositoryEffectID(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var envelope struct {
		ID string `json:"record_id"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return "", err
	}
	return envelope.ID, nil
}

// replayRetainedRepositoryEffect applies a retained record under the fence
// if the state still owes it, then clears the record under the same hold. It
// reports whether the effect was applied; err is the fence's refusal, which
// keeps the record. A replayed effect is attempted once: its failure warns
// like the unpaused path.
func replayRetainedRepositoryEffect(bb *db.Blackboard, projectRoot string, record retainedRepositoryEffect) (bool, []string, error) {
	var applied bool
	var warnings []string
	err := withRepositoryEffectRecordLock(record.path, func() error {
		currentID, err := retainedRepositoryEffectID(record.path)
		if stderrors.Is(err, os.ErrNotExist) || (err == nil && currentID != record.id) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("re-read retained repository cleanup: %w", err)
		}
		return withRepositoryEffectAdmission(projectRoot, func(state *models.State) {
			currentEffect, readErr := readRetainedRepositoryEffect(record.path)
			currentID, idErr := retainedRepositoryEffectID(record.path)
			if readErr != nil || idErr != nil || currentID != record.id {
				return
			}
			if effect, owed := replayedRepositoryEffect(state, currentEffect); owed {
				applied = true
				warnings = append(warnings, applyRepositoryEffect(bb, git.New(projectRoot), effect)...)
			}
			if removeErr := os.Remove(record.path); removeErr != nil && !stderrors.Is(removeErr, os.ErrNotExist) {
				warnings = append(warnings, fmt.Sprintf("failed to clear retained %s cleanup of %s: %v", currentEffect.Kind, currentEffect.TaskID, removeErr))
			}
		})
	})
	return applied, warnings, err
}

// DrainRetainedRepositoryEffects replays the repository effects a halt
// refused, each under the same fence, and returns warnings. It stops at the
// first record still refused; that one and the rest stay retained.
func DrainRetainedRepositoryEffects(projectRoot string) []string {
	records, warnings := listRetainedRepositoryEffects(projectRoot)
	statePath := paths.New(projectRoot).StatePath()
	bb := db.For(statePath)
	for _, record := range records {
		var replayWarnings []string
		replay := func() error {
			var err error
			_, replayWarnings, err = replayRetainedRepositoryEffect(bb, projectRoot, record)
			return err
		}
		var err error
		if record.effect.Kind == repositoryEffectAttemptWorktree {
			// The attempt's claim lock, taken before the work-admission lock
			// as by its rollover: a claim provisions the next attempt under it.
			err = filelock.New(claimTaskWorktreeLockPath(statePath, record.effect.TaskID)).WithLockOperation(repositoryEffectOperation, replay)
		} else {
			err = replay()
		}
		warnings = append(warnings, replayWarnings...)
		if stderrors.Is(err, ErrSystemHalted) {
			return warnings
		}
		if err != nil {
			return append(warnings, fmt.Sprintf("retained repository cleanup deferred: %v", err))
		}
	}
	return warnings
}
