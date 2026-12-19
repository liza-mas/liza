package git

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/liza-mas/liza/internal/gitenv"
)

// CheckoutSync records what a sync or a restore did to the main checkout. The
// checkout belongs to the operator, so a merge replaces only what git proves to
// be a committed version, and a restore undoes only what the merge recorded.
type CheckoutSync struct {
	// Moved paths had both their index entry and their file replaced.
	Moved []string
	// IndexOnly paths had only their index entry moved: the checked-out branch
	// advanced under a file that holds the operator's content.
	IndexOnly []string
	// Kept paths still hold content the merge did not put there.
	Kept []string
	// Adopted are the Moved paths that held the integration branch's previous
	// version while another branch was checked out: what an overlapping or
	// interrupted merge leaves, and indistinguishable from the same version
	// staged by the operator.
	Adopted []string
	// BranchMoved reports that the checked-out commit is the synced one.
	BranchMoved bool
}

// ChangedPaths lists the paths that differ between two commits; a rename
// counts as a deletion and an addition.
func (g *Git) ChangedPaths(fromCommit, toCommit string) ([]string, error) {
	return g.diffPaths("--ignore-submodules=none", fromCommit+".."+toCommit)
}

// SyncMergedFiles brings the main checkout from fromCommit to toCommit at the
// paths that differ between them. Required after update-ref advances a branch,
// since update-ref moves neither the working tree nor the index.
//
// A path moves only when its index entry is HEAD's or fromCommit's and its file
// is that entry's. fromCommit's counts because HEAD has already advanced when
// the integration branch is checked out, and because an overlapping merge may
// have left its own version there. Every other path is left alone, except that
// the index entry follows a checked-out branch: otherwise the operator's next
// commit would silently undo the merge there.
//
// The check and the write are separate steps, as in git merge itself, so a file
// saved between the two is still lost. On error the result holds what was
// attempted, and a restore may use it.
func (g *Git) SyncMergedFiles(fromCommit, toCommit string) (CheckoutSync, error) {
	var sync CheckoutSync
	paths, err := g.ChangedPaths(fromCommit, toCommit)
	if err != nil {
		return sync, fmt.Errorf("failed to diff %s..%s: %w", shortSHA(fromCommit), shortSHA(toCommit), err)
	}
	if len(paths) == 0 {
		return sync, nil
	}
	if sync.BranchMoved, err = g.sameCommit("HEAD", toCommit); err != nil {
		return sync, err
	}
	view, err := g.readCheckout("HEAD", fromCommit, toCommit)
	if err != nil {
		return sync, err
	}

	var move, indexOnly, unchanged []string
	for _, path := range paths {
		atHead, atFrom := view.indexAt("HEAD", path), view.indexAt(fromCommit, path)
		switch {
		case view.indexAt(toCommit, path):
			unchanged = append(unchanged, path)
		case !atHead && !atFrom:
			sync.Kept = append(sync.Kept, path)
		case !view.edited[path] && !view.sparse[path]:
			move = append(move, path)
		case atFrom && sync.BranchMoved:
			indexOnly = append(indexOnly, path)
		case view.edited[path]:
			sync.Kept = append(sync.Kept, path)
		}
	}

	blocked, err := g.movePaths(view, toCommit, move)
	sync.Moved = without(move, blocked)
	if !sync.BranchMoved {
		for _, path := range sync.Moved {
			if !view.indexAt("HEAD", path) {
				sync.Adopted = append(sync.Adopted, path)
			}
		}
	}
	if err != nil {
		return sync, err
	}
	if sync.BranchMoved {
		indexOnly = append(indexOnly, blocked...)
		if sync.IndexOnly, err = g.moveIndex(toCommit, indexOnly); err != nil {
			return sync, err
		}
		sync.Kept = append(sync.Kept, without(indexOnly, sync.IndexOnly)...)
		// Some of these files may already be the merged version.
		unchanged = append(unchanged, sync.IndexOnly...)
	} else {
		sync.Kept = append(sync.Kept, blocked...)
	}
	differing, err := g.differingFromIndex(unchanged)
	sync.Kept = append(sync.Kept, differing...)
	return sync, err
}

// RestoreSyncedFiles undoes synced, the record of a sync to mergeCommit, by
// bringing its paths to targetRef. A path goes back only while it still holds
// the merge's version; the index entry goes back whatever the file holds, and
// the file of an index-only path is never touched. A path holding
// integrationRef's version belongs to an overlapping merge, which restores it.
func (g *Git) RestoreSyncedFiles(synced CheckoutSync, mergeCommit, integrationRef, targetRef string) (CheckoutSync, error) {
	var restored CheckoutSync
	if len(synced.Moved) == 0 && len(synced.IndexOnly) == 0 {
		return restored, nil
	}
	view, err := g.readCheckout(mergeCommit, integrationRef, targetRef)
	if err != nil {
		return restored, err
	}

	var move, indexOnly, unchanged []string
	for _, path := range synced.Moved {
		switch {
		case view.indexAt(targetRef, path):
			unchanged = append(unchanged, path)
		case view.indexAt(mergeCommit, path):
			if view.edited[path] {
				indexOnly = append(indexOnly, path)
				restored.Kept = append(restored.Kept, path)
			} else {
				move = append(move, path)
			}
		case view.indexAt(integrationRef, path):
			unchanged = append(unchanged, path)
		default:
			restored.Kept = append(restored.Kept, path)
		}
	}
	for _, path := range synced.IndexOnly {
		if view.indexAt(mergeCommit, path) && !view.indexAt(targetRef, path) {
			indexOnly = append(indexOnly, path)
		}
	}

	blocked, err := g.movePaths(view, targetRef, move)
	restored.Moved = without(move, blocked)
	restored.Kept = append(restored.Kept, blocked...)
	if err != nil {
		return restored, err
	}
	if restored.IndexOnly, err = g.moveIndex(targetRef, append(indexOnly, blocked...)); err != nil {
		return restored, err
	}
	differing, err := g.differingFromIndex(unchanged)
	restored.Kept = append(restored.Kept, differing...)
	return restored, err
}

// submoduleMode is the mode of a tree or index entry that names a commit.
const submoduleMode = "160000"

// checkoutView is the state of the index and of the files it tracks.
type checkoutView struct {
	tracked map[string]bool
	// submodules are the tracked paths whose entry is a commit. Git does not
	// look at the files there: see movePaths.
	submodules map[string]bool
	// edited paths are tracked and their file differs from the index entry, or
	// git is told not to look (assume-unchanged, skip-worktree with a file).
	edited map[string]bool
	// sparse paths are skip-worktree entries without a file: nothing to lose,
	// nothing to write.
	sparse map[string]bool
	// differs holds, per commit, the paths whose index entry is not the
	// commit's; an absent entry is a state like any other.
	differs map[string]map[string]bool
}

func (v *checkoutView) indexAt(commit, path string) bool { return !v.differs[commit][path] }

func (g *Git) readCheckout(commits ...string) (*checkoutView, error) {
	view := &checkoutView{
		tracked:    map[string]bool{},
		submodules: map[string]bool{},
		edited:     map[string]bool{},
		sparse:     map[string]bool{},
		differs:    map[string]map[string]bool{},
	}
	entries, err := g.pathList("", "ls-files", "-v", "-s", "-z")
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		// "<tag> <mode> <object> <stage>\t<path>": H is a plain entry, S
		// skip-worktree, M unmerged; a lower-case tag is assume-unchanged.
		meta, path, ok := strings.Cut(entry, "\t")
		tag, mode, spaced := strings.Cut(meta, " ")
		if !ok || !spaced {
			return nil, fmt.Errorf("unexpected git ls-files entry %q", entry)
		}
		view.tracked[path] = true
		if strings.HasPrefix(mode, submoduleMode+" ") {
			view.submodules[path] = true
		}
		if tag == "H" {
			continue
		}
		if strings.EqualFold(tag, "S") {
			if _, err := os.Lstat(g.checkoutPath(path)); os.IsNotExist(err) {
				view.sparse[path] = true
				continue
			}
		}
		view.edited[path] = true
	}
	edited, err := g.diffPaths("--ignore-submodules=all")
	if err != nil {
		return nil, err
	}
	for _, path := range edited {
		view.edited[path] = true
	}
	for _, commit := range commits {
		differing, err := g.diffPaths("--ignore-submodules=none", "--cached", commit)
		if err != nil {
			return nil, err
		}
		view.differs[commit] = pathSet(differing)
	}
	return view, nil
}

// movePaths sets index entry and file of each path to target's version. The
// caller has established that tracked paths are unedited. A path is returned as
// blocked, untouched, when moving it would replace content git did not compare:
// whatever stands where a path without an index entry must go, or the files in
// a submodule that target replaces or drops. Removals run first: they may clear
// the way for an addition.
func (g *Git) movePaths(view *checkoutView, target string, paths []string) (blocked []string, err error) {
	if len(paths) == 0 {
		return nil, nil
	}
	inTarget, err := g.treeEntries(target)
	if err != nil {
		return nil, err
	}
	var present, absent []string
	for _, path := range paths {
		mode, isPresent := inTarget[path]
		switch {
		case view.submodules[path] && mode != submoduleMode && g.occupied(path):
			blocked = append(blocked, path)
		case isPresent:
			present = append(present, path)
		default:
			absent = append(absent, path)
		}
	}
	if err := g.removeFromIndex(absent); err != nil {
		return blocked, err
	}
	for _, path := range absent {
		if !view.tracked[path] {
			continue
		}
		if err := os.Remove(g.checkoutPath(path)); err != nil && !os.IsNotExist(err) {
			return blocked, fmt.Errorf("failed to remove file %s: %w", path, err)
		}
	}

	index, err := g.readIndexTree()
	if err != nil {
		return blocked, err
	}
	var write []string
	for _, path := range present {
		if !view.tracked[path] && (g.occupied(path) || index.conflicts(path)) {
			blocked = append(blocked, path)
			continue
		}
		write = append(write, path)
	}
	if len(write) == 0 {
		return blocked, nil
	}
	if _, err := g.pathList(nulJoin(write), "--literal-pathspecs", "checkout", "-q", target,
		"--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
		return blocked, fmt.Errorf("failed to checkout files from %s: %w", shortSHA(target), err)
	}
	return blocked, nil
}

// moveIndex sets the index entry of each path to target's version, leaves the
// files alone, and returns the paths it moved. An entry that would displace
// another one (a file where the index has a directory, or the reverse) stays.
func (g *Git) moveIndex(target string, paths []string) (moved []string, err error) {
	if len(paths) == 0 {
		return nil, nil
	}
	inTarget, err := g.treeEntries(target)
	if err != nil {
		return nil, err
	}
	var present, absent []string
	for _, path := range paths {
		if _, ok := inTarget[path]; ok {
			present = append(present, path)
		} else {
			absent = append(absent, path)
		}
	}
	if err := g.removeFromIndex(absent); err != nil {
		return nil, err
	}
	moved = absent
	index, err := g.readIndexTree()
	if err != nil {
		return moved, err
	}
	var write []string
	for _, path := range present {
		if !index.conflicts(path) {
			write = append(write, path)
		}
	}
	if len(write) == 0 {
		return moved, nil
	}
	// reset, unlike update-index, keeps an entry's skip-worktree bit.
	if _, err := g.pathList(nulJoin(write), "--literal-pathspecs", "reset", "-q", target,
		"--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
		return moved, fmt.Errorf("failed to update index from %s: %w", shortSHA(target), err)
	}
	return append(moved, write...), nil
}

func (g *Git) removeFromIndex(paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	if _, err := g.pathList(nulJoin(paths), "update-index", "--force-remove", "-z", "--stdin"); err != nil {
		return fmt.Errorf("failed to update index for removed files: %w", err)
	}
	return nil
}

// differingFromIndex returns the paths whose file is not their index entry's,
// including a file where the index has no entry; a directory there counts unless
// it is the index's own. Git compares the content, so line-ending and other
// filters do not make equal files differ.
func (g *Git) differingFromIndex(paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	view, err := g.readCheckout()
	if err != nil {
		return nil, err
	}
	index := newIndexTree(view.tracked)
	var differing []string
	for _, path := range paths {
		differs := view.edited[path]
		if !view.tracked[path] && g.occupied(path) {
			info, err := os.Lstat(g.checkoutPath(path))
			differs = err != nil || !info.IsDir() || !index.dirs[path]
		}
		if differs {
			differing = append(differing, path)
		}
	}
	return differing, nil
}

// occupied reports whether writing a file at path could replace anything: a
// file there, a file or symlink where a parent directory must go, or a
// directory there that holds any file. What cannot be inspected counts as
// something.
func (g *Git) occupied(path string) bool {
	at := g.projectRoot
	for _, part := range strings.Split(path, "/") {
		at = filepath.Join(at, part)
		info, err := os.Lstat(at)
		if os.IsNotExist(err) {
			return false
		}
		if err != nil || !info.IsDir() {
			return true
		}
	}
	found := false
	err := filepath.WalkDir(at, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found || err != nil
}

// indexTree is the index's paths and the directories they imply.
type indexTree struct {
	entries map[string]bool
	dirs    map[string]bool
}

func (g *Git) readIndexTree() (indexTree, error) {
	paths, err := g.pathList("", "ls-files", "-z")
	if err != nil {
		return indexTree{}, err
	}
	return newIndexTree(pathSet(paths)), nil
}

func newIndexTree(entries map[string]bool) indexTree {
	tree := indexTree{entries: entries, dirs: map[string]bool{}}
	for path := range entries {
		for i := strings.LastIndexByte(path, '/'); i > 0; i = strings.LastIndexByte(path[:i], '/') {
			tree.dirs[path[:i]] = true
		}
	}
	return tree
}

// conflicts reports whether an entry at path would displace entries below or
// above it.
func (t indexTree) conflicts(path string) bool {
	if t.dirs[path] {
		return true
	}
	for i := strings.LastIndexByte(path, '/'); i > 0; i = strings.LastIndexByte(path[:i], '/') {
		if t.entries[path[:i]] {
			return true
		}
	}
	return false
}

// treeEntries maps every path of commit's tree to its mode.
func (g *Git) treeEntries(commit string) (map[string]string, error) {
	listed, err := g.pathList("", "ls-tree", "-r", "-z", "--full-tree", commit)
	if err != nil {
		return nil, err
	}
	modes := make(map[string]string, len(listed))
	for _, entry := range listed {
		// "<mode> <type> <object>\t<path>"
		meta, path, ok := strings.Cut(entry, "\t")
		if !ok {
			return nil, fmt.Errorf("unexpected git ls-tree entry %q", entry)
		}
		modes[path], _, _ = strings.Cut(meta, " ")
	}
	return modes, nil
}

func (g *Git) sameCommit(refA, refB string) (bool, error) {
	a, err := g.GetCommitSHA(refA)
	if err != nil {
		return false, err
	}
	b, err := g.GetCommitSHA(refB)
	return a == b, err
}

// diffPaths lists the paths a git diff names, whatever the user's diff
// configuration says.
func (g *Git) diffPaths(args ...string) ([]string, error) {
	// Without autoRefreshIndex, git diff also lists files that were only touched.
	command := []string{"--no-optional-locks", "-c", "diff.autoRefreshIndex=true", "diff", "--name-only", "-z", "--no-renames", "--no-ext-diff", "--no-relative"}
	return g.pathList("", append(append(command, args...), "--")...)
}

// pathList runs git with stdin and splits its NUL-terminated output.
func (g *Git) pathList(stdin string, args ...string) ([]string, error) {
	output, err := gitenv.OutputWithStdin(g.projectRoot, stdin, args...)
	if err != nil {
		var stderr []byte
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			stderr = exitErr.Stderr
		}
		return nil, fmt.Errorf("git %v failed: %w\nOutput: %s", args, err, stderr)
	}
	return strings.FieldsFunc(string(output), func(r rune) bool { return r == 0 }), nil
}

func (g *Git) checkoutPath(path string) string {
	return filepath.Join(g.projectRoot, filepath.FromSlash(path))
}

func nulJoin(paths []string) string { return strings.Join(paths, "\x00") + "\x00" }

func pathSet(paths []string) map[string]bool {
	set := make(map[string]bool, len(paths))
	for _, path := range paths {
		set[path] = true
	}
	return set
}

func without(paths, excluded []string) []string {
	skip := pathSet(excluded)
	var rest []string
	for _, path := range paths {
		if !skip[path] {
			rest = append(rest, path)
		}
	}
	return rest
}
