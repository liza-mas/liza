package ops

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
)

const (
	setAsideManifestName = "manifest.json"
	setAsideFilesDir     = "files"
	setAsideDirMode      = 0o700
	setAsideFileMode     = 0o600
	// setAsideClaimLayout names a claim's directories by its time.
	setAsideClaimLayout = "20060102T150405.000000000Z"
	// setAsideMaxPerClaim bounds the search for a free directory name.
	setAsideMaxPerClaim = 1000
)

// setAsideManifest describes the drafts of one directory. It is written before
// any draft moves, so an interrupted run is still explained.
type setAsideManifest struct {
	TaskID    string          `json:"task_id"`
	Agent     string          `json:"agent"`
	ClaimedAt time.Time       `json:"claimed_at"`
	Boundary  string          `json:"boundary_commit"`
	Restored  string          `json:"restored_from_tree"`
	Head      string          `json:"head"`
	Created   time.Time       `json:"created"`
	Drafts    []setAsideDraft `json:"drafts"`
}

type setAsideDraft struct {
	Path string `json:"path"`
	// Kind is file, symlink or deleted; a deleted draft has no file to keep.
	Kind   string `json:"kind"`
	Staged bool   `json:"staged"`
}

const (
	draftKindFile    = "file"
	draftKindSymlink = "symlink"
	draftKindDeleted = "deleted"
)

type setAsideTestHooks struct {
	beforeAdmission func()
	afterManifest   func() error
	beforeMove      func(path string) error
	afterMove       func(path string) error
	beforeRestore   func(path string) error
	// beforeCheckpoint fires once the drafts are out and the worktree is clean.
	beforeCheckpoint func() error
}

var testSetAsideHooks setAsideTestHooks

// setAsideClaimPrefix is the path prefix of every set-aside directory of the
// boundary's claim, so they are found without any recorded pointer.
func setAsideClaimPrefix(projectRoot string, task *models.Task) string {
	return filepath.Join(paths.New(projectRoot).SetAsideDir(), task.ID, task.WriteBoundary.ClaimedAt.UTC().Format(setAsideClaimLayout)+"-")
}

// setAsideDirs lists the set-aside directories of the boundary's claim,
// including those of a run that failed before its checkpoint was written.
func setAsideDirs(projectRoot string, task *models.Task) ([]string, error) {
	if task.WriteBoundary == nil || task.WriteBoundary.ClaimedAt == nil {
		return nil, nil
	}
	prefix := setAsideClaimPrefix(projectRoot, task)
	entries, err := os.ReadDir(filepath.Dir(prefix))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var dirs []string
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), filepath.Base(prefix)) {
			dirs = append(dirs, filepath.Join(filepath.Dir(prefix), entry.Name()))
		}
	}
	slices.Sort(dirs)
	return dirs, nil
}

// setAsideDrafts moves the uncovered paths out of the worktree and restores
// their expected content. The caller holds the task worktree lock, has checked
// that every path is unambiguous, and has just rechecked the claim. Files are
// renamed, never copied and deleted, so a concurrent edit moves with its file.
// On any failure the directory is returned with the error: whatever moved is
// there, and what did not is still in the worktree.
func setAsideDrafts(g *git.Git, projectRoot, worktreeDir string, task *models.Task, changes *worktreeChanges) (string, error) {
	drafts, err := describeDrafts(worktreeDir, changes.uncovered)
	if err != nil {
		return "", err
	}
	var removed, restored []expectedPath
	for _, change := range changes.uncovered {
		entry, present, err := g.TreeEntryAt(changes.ExpectedTree, change.Path)
		if err != nil {
			return "", err
		}
		if present && entry.Type != git.ObjectTypeBlob {
			return "", &PreconditionError{Reason: fmt.Sprintf("%s is not a file in the expected content; nothing was moved", change.Path)}
		}
		if present {
			restored = append(restored, expectedPath{change, entry, true})
		} else {
			removed = append(removed, expectedPath{SurvivingChange: change})
		}
	}
	dir, err := createSetAsideDir(setAsideClaimPrefix(projectRoot, task))
	if err != nil {
		return "", fmt.Errorf("create set-aside directory: %w", err)
	}
	manifest := setAsideManifest{TaskID: task.ID, Agent: task.WriteBoundary.Agent, ClaimedAt: *task.WriteBoundary.ClaimedAt,
		Boundary: task.WriteBoundary.Commit, Restored: changes.ExpectedTree, Head: changes.Head, Created: time.Now().UTC(), Drafts: drafts}
	if err := writeSetAsideManifest(filepath.Join(dir, setAsideManifestName), manifest); err != nil {
		return dir, fmt.Errorf("write set-aside manifest: %w", err)
	}
	if testSetAsideHooks.afterManifest != nil {
		if err := testSetAsideHooks.afterManifest(); err != nil {
			return dir, err
		}
	}
	for i, change := range changes.uncovered {
		if err := moveDraft(g, worktreeDir, dir, drafts[i], change); err != nil {
			return dir, err
		}
	}
	// Restored only after every draft moved, removals first: a directory may
	// have replaced a file or a file a directory.
	for _, expected := range append(removed, restored...) {
		if testSetAsideHooks.beforeRestore != nil {
			if err := testSetAsideHooks.beforeRestore(expected.Path); err != nil {
				return dir, err
			}
		}
		if err := restoreExpected(g, worktreeDir, changes.ExpectedTree, expected); err != nil {
			return dir, err
		}
	}
	return dir, nil
}

func describeDrafts(worktreeDir string, uncovered []git.SurvivingChange) ([]setAsideDraft, error) {
	drafts := make([]setAsideDraft, len(uncovered))
	for i, change := range uncovered {
		draft := setAsideDraft{Path: change.Path, Kind: draftKindFile, Staged: change.InIndex}
		info, err := os.Lstat(filepath.Join(worktreeDir, filepath.FromSlash(change.Path)))
		switch {
		case git.IsAbsent(err):
			draft.Kind = draftKindDeleted
		case err != nil:
			return nil, err
		case info.IsDir(): // A directory replaced the file; its files are their own drafts.
			draft.Kind = draftKindDeleted
		case info.Mode()&os.ModeSymlink != 0:
			draft.Kind = draftKindSymlink
		case !info.Mode().IsRegular():
			return nil, &PreconditionError{Reason: fmt.Sprintf("%s is not a file any more; nothing was moved", change.Path)}
		}
		drafts[i] = draft
	}
	return drafts, nil
}

func createSetAsideDir(prefix string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(prefix), setAsideDirMode); err != nil {
		return "", err
	}
	for n := 1; n <= setAsideMaxPerClaim; n++ {
		dir := fmt.Sprintf("%s%03d", prefix, n)
		err := os.Mkdir(dir, setAsideDirMode)
		if err == nil {
			return dir, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	return "", fmt.Errorf("no free directory name at %s", prefix)
}

func writeSetAsideManifest(path string, manifest setAsideManifest) error {
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, setAsideFileMode)
	if err != nil {
		return err
	}
	_, err = file.Write(append(data, '\n'))
	return errors.Join(err, file.Sync(), file.Close())
}

// moveDraft renames one draft into the set-aside directory. A staged draft was
// judged simple because its file held the staged bytes; the moved file proves
// it, before the index entry can be replaced.
func moveDraft(g *git.Git, worktreeDir, dir string, draft setAsideDraft, change git.SurvivingChange) error {
	source := filepath.Join(worktreeDir, filepath.FromSlash(draft.Path))
	if testSetAsideHooks.beforeMove != nil {
		if err := testSetAsideHooks.beforeMove(draft.Path); err != nil {
			return err
		}
	}
	if draft.Kind == draftKindDeleted {
		return nil
	}
	target := filepath.Join(dir, setAsideFilesDir, filepath.FromSlash(draft.Path))
	if err := os.MkdirAll(filepath.Dir(target), setAsideDirMode); err != nil {
		return err
	}
	if err := os.Rename(source, target); err != nil {
		return fmt.Errorf("move draft %s: %w", draft.Path, err)
	}
	// Remove the directories this emptied, as git does: one may stand where a
	// file has to be restored. Remove refuses a directory that is not empty.
	for parent := filepath.Dir(source); parent != worktreeDir && os.Remove(parent) == nil; {
		parent = filepath.Dir(parent)
	}
	if testSetAsideHooks.afterMove != nil {
		if err := testSetAsideHooks.afterMove(draft.Path); err != nil {
			return err
		}
	}
	if !draft.Staged {
		return nil
	}
	moved, err := g.HashFileAs(worktreeDir, draft.Path, target)
	if err != nil {
		return fmt.Errorf("verify moved draft %s: %w", draft.Path, err)
	}
	if moved != change.IndexSHA {
		return &PreconditionError{Reason: fmt.Sprintf("%s changed while it was moved: the staged version is still in the index and the file is in %s", draft.Path, target)}
	}
	return nil
}

// expectedPath is a moved path and what the expected tree holds there.
type expectedPath struct {
	git.SurvivingChange
	entry   git.TreeEntry
	present bool
}

// restoreExpected puts back the expected content of a moved path. The index
// entry is replaced only while it is the one whose content was moved, and the
// file is created exclusively: anything newer is somebody's work.
func restoreExpected(g *git.Git, worktreeDir, tree string, change expectedPath) error {
	if change.InIndex {
		staged := git.VersionAbsent
		if change.IndexSHA != "" {
			staged = change.IndexMode + " " + change.IndexSHA
		}
		err := g.ReplaceIndexEntry(worktreeDir, change.Path, staged, change.entry, change.present)
		if errors.Is(err, git.ErrIndexEntryChanged) {
			return &PreconditionError{Reason: fmt.Sprintf("another version of %s was staged while its draft was moved; it is still in the index", change.Path)}
		}
		if err != nil {
			return err
		}
	}
	file := filepath.Join(worktreeDir, filepath.FromSlash(change.Path))
	if change.present {
		if err := createExpectedFile(g, worktreeDir, tree, file, change.Path, change.entry.Mode); err != nil {
			return fmt.Errorf("restore %s: %w", change.Path, err)
		}
	} else if _, err := os.Lstat(file); err == nil {
		return &PreconditionError{Reason: fmt.Sprintf("%s was created again while its draft was moved", change.Path)}
	}
	return nil
}

func createExpectedFile(g *git.Git, worktreeDir, tree, file, path, mode string) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	content, err := g.CheckedOutContent(worktreeDir, tree, path)
	if err != nil {
		return err
	}
	if mode == gitModeSymlink {
		return os.Symlink(string(content), file)
	}
	perm := os.FileMode(0o644)
	if mode == gitModeExecutableFile {
		perm = 0o755
	}
	out, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	_, err = out.Write(content)
	return errors.Join(err, out.Close())
}
