package git

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/liza-mas/liza/internal/gitenv"
)

// SurvivingChange is one path whose committed, staged or working content is not
// what it would be had the doer contributed nothing since a boundary commit.
// The three layers are reported apart because each can hold its own version.
type SurvivingChange struct {
	Path       string
	InHead     bool // HEAD differs from the expected content
	InIndex    bool // the index differs from the expected content
	InWorktree bool // the working file differs from the index, or is untracked
	Conflicted bool // unmerged, or the expected content itself has conflicts
	// IndexMode and IndexSHA are the staged entry, empty when nothing is staged
	// at the path.
	IndexMode, IndexSHA string
}

// SurvivingChanges is the comparison of a worktree with its expected content.
type SurvivingChanges struct {
	Head         string
	ExpectedTree string
	Changes      []SurvivingChange
}

// SurvivingChanges compares a worktree's HEAD, index and files with what they
// would hold if only integration had moved since boundary: the merge of
// boundary with the integration commit HEAD is based on. residue holds the
// digests DirtyDigests returned at the boundary; a path still in that state is
// not a change. Git-ignored files are not compared, and no working content is
// written to the object store.
func (g *Git) SurvivingChanges(wtPath, boundary, integrationRef string, residue map[string]string) (*SurvivingChanges, error) {
	head, err := g.execInDir(wtPath, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	base, err := g.execInDir(wtPath, "merge-base", head, integrationRef)
	if err != nil {
		return nil, err
	}
	tree, conflicts, err := expectedTree(wtPath, boundary, base)
	if err != nil {
		return nil, err
	}
	found := map[string]*SurvivingChange{}
	at := func(path string) *SurvivingChange {
		if found[path] == nil {
			found[path] = &SurvivingChange{Path: path}
		}
		return found[path]
	}
	for _, path := range conflicts {
		at(path).Conflicted = true
	}
	committed, err := rawDiffPaths(wtPath, "diff-tree", "-r", "--raw", "--no-renames", "-z", tree, head)
	if err != nil {
		return nil, err
	}
	for _, path := range committed {
		at(path).InHead = true
	}
	staged, err := rawDiffPaths(wtPath, "diff-index", "--cached", "--raw", "--no-renames", "-z", tree)
	if err != nil {
		return nil, err
	}
	for _, path := range staged {
		at(path).InIndex = true
	}
	entries, err := dirtyEntries(wtPath)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		change := at(entry.path)
		change.InWorktree = change.InWorktree || entry.worktree
		change.Conflicted = change.Conflicted || entry.unmerged
		change.IndexMode, change.IndexSHA = entry.indexMode, entry.indexSHA
		if want, ok := residue[entry.path]; ok && !change.InHead && !change.Conflicted {
			got, err := entry.digest(wtPath)
			if err != nil {
				return nil, err
			}
			if got == want {
				delete(found, entry.path)
			}
		}
	}
	result := &SurvivingChanges{Head: head, ExpectedTree: tree}
	for _, change := range found {
		result.Changes = append(result.Changes, *change)
	}
	// Setup left these uncommitted; restoring them to HEAD is a change too.
	for path := range residue {
		if found[path] == nil && !slices.ContainsFunc(entries, func(e dirtyEntry) bool { return e.path == path }) {
			result.Changes = append(result.Changes, SurvivingChange{Path: path, InWorktree: true})
		}
	}
	slices.SortFunc(result.Changes, func(a, b SurvivingChange) int { return strings.Compare(a.Path, b.Path) })
	return result, nil
}

// expectedTree merges boundary with base and returns the resulting tree and the
// paths that conflict. Both inputs are commits, so it stores no working content.
func expectedTree(wtPath, boundary, base string) (string, []string, error) {
	output, err := gitenv.Output(wtPath, "merge-tree", "--write-tree", "--no-messages", "--name-only", "-z", boundary, base)
	if err != nil && !exitedWithStatus(err, 1) {
		return "", nil, fmt.Errorf("compute expected content of %s on %s: %w", boundary, base, err)
	}
	fields := splitNUL(output)
	if len(fields) == 0 {
		return "", nil, fmt.Errorf("compute expected content of %s on %s: no tree returned", boundary, base)
	}
	return fields[0], fields[1:], nil
}

// rawDiffPaths returns the paths of a -z --raw diff: metadata and path alternate.
func rawDiffPaths(wtPath string, args ...string) ([]string, error) {
	output, err := gitenv.Output(wtPath, args...)
	if err != nil {
		return nil, fmt.Errorf("git %s failed: %w", args[0], err)
	}
	fields := splitNUL(output)
	paths := make([]string, 0, len(fields)/2)
	for i := 1; i < len(fields); i += 2 {
		paths = append(paths, fields[i])
	}
	return paths, nil
}

func splitNUL(output []byte) []string {
	var fields []string
	for field := range strings.SplitSeq(string(output), "\x00") {
		if field != "" {
			fields = append(fields, field)
		}
	}
	return fields
}

// dirtyEntry is one path git status reports.
type dirtyEntry struct {
	path                string
	worktree            bool // differs from the index, or untracked
	unmerged            bool
	indexMode, indexSHA string
	record              string // index and worktree identity, without HEAD's
}

// Field counts of git status --porcelain=v2 records before their path.
const (
	statusOrdinaryFields = 8
	statusUnmergedFields = 10
	statusAbsentMode     = "000000"
)

func dirtyEntries(wtPath string) ([]dirtyEntry, error) {
	output, err := gitenv.Output(wtPath, "--no-optional-locks", "status", "--porcelain=v2", "--no-renames", "--untracked-files=all", "-z")
	if err != nil {
		return nil, fmt.Errorf("git status failed: %w", err)
	}
	var entries []dirtyEntry
	for _, record := range splitNUL(output) {
		switch record[0] {
		case '?':
			entries = append(entries, dirtyEntry{path: record[2:], worktree: true, record: "?"})
		case '1':
			fields := strings.SplitN(record, " ", statusOrdinaryFields+1)
			if len(fields) != statusOrdinaryFields+1 {
				return nil, fmt.Errorf("unexpected git status record %q", record)
			}
			entry := dirtyEntry{path: fields[statusOrdinaryFields], worktree: fields[1][1] != '.', record: strings.Join([]string{fields[4], fields[5], fields[7]}, " ")}
			if fields[4] != statusAbsentMode {
				entry.indexMode, entry.indexSHA = fields[4], fields[7]
			}
			entries = append(entries, entry)
		case 'u':
			fields := strings.SplitN(record, " ", statusUnmergedFields+1)
			if len(fields) != statusUnmergedFields+1 {
				return nil, fmt.Errorf("unexpected git status record %q", record)
			}
			entries = append(entries, dirtyEntry{path: fields[statusUnmergedFields], worktree: true, unmerged: true, record: strings.Join(fields[:statusUnmergedFields], " ")})
		}
	}
	return entries, nil
}

// digest identifies the staged and working state of an uncommitted path.
func (e dirtyEntry) digest(wtPath string) (string, error) {
	hash := sha256.New()
	fmt.Fprintf(hash, "%s\x00", e.record)
	path := filepath.Join(wtPath, filepath.FromSlash(e.path))
	info, err := os.Lstat(path)
	switch {
	case IsAbsent(err):
		fmt.Fprint(hash, "absent")
	case err != nil:
		return "", err
	case info.Mode()&os.ModeSymlink != 0:
		target, err := os.Readlink(path)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(hash, "link\x00%s", target)
	case info.Mode().IsRegular():
		fmt.Fprintf(hash, "file\x00%v\x00", info.Mode().Perm()&0o111 != 0)
		file, err := os.Open(path)
		if err != nil {
			return "", err
		}
		defer file.Close()
		if _, err := io.Copy(hash, file); err != nil {
			return "", err
		}
	default:
		fmt.Fprintf(hash, "other\x00%s", info.Mode().Type())
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// TooManyDirtyPathsError reports a worktree with more uncommitted paths than
// the caller can record.
type TooManyDirtyPathsError struct {
	Count, Limit int
	Example      string // one of the paths
}

func (e *TooManyDirtyPathsError) Error() string {
	return fmt.Sprintf("%d uncommitted paths (limit %d), such as %s", e.Count, e.Limit, e.Example)
}

// DirtyDigests returns a digest per uncommitted, non-ignored path of a
// worktree. Two equal digests mean the same staged and working state. More than
// limit paths are a TooManyDirtyPathsError, found before any is read.
func (g *Git) DirtyDigests(wtPath string, limit int) (map[string]string, error) {
	entries, err := dirtyEntries(wtPath)
	if err != nil || len(entries) == 0 {
		return nil, err
	}
	if len(entries) > limit {
		return nil, &TooManyDirtyPathsError{Count: len(entries), Limit: limit, Example: entries[len(entries)-1].path}
	}
	digests := make(map[string]string, len(entries))
	for _, entry := range entries {
		if digests[entry.path], err = entry.digest(wtPath); err != nil {
			return nil, fmt.Errorf("digest %s: %w", entry.path, err)
		}
	}
	return digests, nil
}

// IsIgnored reports whether path, relative to the worktree, is untracked and
// git-ignored. A path that does not exist yet may become a directory, which a
// rule such as build/ ignores. A failed query reports false.
func (g *Git) IsIgnored(wtPath, path string) bool {
	args := []string{"check-ignore", "--quiet", "--", path}
	if _, err := os.Lstat(filepath.Join(wtPath, filepath.FromSlash(path))); errors.Is(err, os.ErrNotExist) {
		args = []string{"check-ignore", "--", path, path + "/"}
	}
	_, err := gitenv.Output(wtPath, args...)
	return err == nil
}

// HashFileAs returns the object ID the file at file would have if it were added
// at path, applying that path's filters. Nothing is written.
func (g *Git) HashFileAs(wtPath, path, file string) (string, error) {
	return g.execInDir(wtPath, "hash-object", "--path="+path, "--", file)
}

// CheckedOutContent returns the content a checkout would write for path from
// treeish, with that path's filters applied.
func (g *Git) CheckedOutContent(wtPath, treeish, path string) ([]byte, error) {
	output, err := gitenv.Output(wtPath, "cat-file", "--filters", treeish+":"+path)
	if err != nil {
		return nil, fmt.Errorf("read expected content of %s: %w", path, err)
	}
	return output, nil
}
