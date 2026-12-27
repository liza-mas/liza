package git

import (
	"fmt"
	"strings"
)

// RefConflictError indicates a compare-and-swap failure on git update-ref.
// The ref's current value did not match the expected old SHA.
type RefConflictError struct {
	Ref      string
	Expected string
	Actual   string // may be empty if undetermined
}

func (e *RefConflictError) Error() string {
	return fmt.Sprintf("ref conflict on %s: expected %s, got %s", e.Ref, e.Expected, e.Actual)
}

// MergeTree computes a merge between two commits without touching the working tree.
// Returns the tree SHA of the merge result, a boolean indicating if it's clean (no conflicts),
// and any error. If not clean, the tree SHA contains the best-effort merge with conflict markers.
func (g *Git) MergeTree(baseCommit, branchCommit string) (treeSHA string, clean bool, err error) {
	// Use git merge-tree --write-tree which returns the tree SHA directly
	// Exit code 0 = clean merge, 1 = has conflicts
	output, err := g.exec("merge-tree", "--write-tree", "--no-messages", baseCommit, branchCommit)
	if err != nil {
		// Exit status 1 is a conflict; anything else is a failure.
		if exitedWithStatus(err, 1) {
			// Conflicts exist - the output still contains the tree SHA
			// with best-effort merge (with conflict markers)
			return output, false, nil
		}
		return "", false, fmt.Errorf("merge-tree failed: %w", err)
	}
	return output, true, nil
}

// CreateCommitFromTree creates a commit from a tree SHA with given parents and message.
// Returns the new commit SHA. This does not touch the working tree.
func (g *Git) CreateCommitFromTree(treeSHA string, parents []string, message string) (string, error) {
	args := []string{"commit-tree", treeSHA, "-m", message}
	for _, parent := range parents {
		args = append(args, "-p", parent)
	}
	output, err := g.exec(args...)
	if err != nil {
		return "", fmt.Errorf("commit-tree failed: %w", err)
	}
	return output, nil
}

// UpdateRef updates a ref to point to a new commit.
// When expectedOldSHA is non-empty, this is a compare-and-swap (CAS) operation:
// git update-ref <ref> <new> <old>. If the ref's current value doesn't match
// expectedOldSHA, git exits with status 128 and a RefConflictError is returned.
func (g *Git) UpdateRef(ref, commitSHA, expectedOldSHA string) error {
	args := []string{"update-ref", ref, commitSHA}
	if expectedOldSHA != "" {
		args = append(args, expectedOldSHA)
	}
	_, err := g.exec(args...)
	if err != nil {
		if expectedOldSHA != "" {
			errMsg := err.Error()
			// git update-ref CAS mismatch: exit status 128,
			// output contains "is at <actual> but expected <old>"
			if strings.Contains(errMsg, "but expected") {
				actual := extractActualSHA(errMsg)
				return &RefConflictError{Ref: ref, Expected: expectedOldSHA, Actual: actual}
			}
		}
		return fmt.Errorf("update-ref %s failed: %w", ref, err)
	}
	return nil
}

// extractActualSHA parses the actual SHA from a git update-ref CAS error message.
// Format: "...is at <sha> but expected <sha>"
func extractActualSHA(errMsg string) string {
	const marker = "is at "
	idx := strings.Index(errMsg, marker)
	if idx == -1 {
		return ""
	}
	rest := errMsg[idx+len(marker):]
	if spaceIdx := strings.IndexByte(rest, ' '); spaceIdx > 0 {
		return rest[:spaceIdx]
	}
	return ""
}

// MergeBranch attempts to merge a branch into the current branch
// Returns true if fast-forward was possible, false if merge commit was created
// Returns error if merge fails (e.g., conflicts)
func (g *Git) MergeBranch(branch string) (fastForward bool, mergeCommit string, err error) {
	// Try fast-forward first
	_, err = g.exec("merge", "--ff-only", branch)
	if err == nil {
		// Fast-forward succeeded
		commit, err := g.GetCommitSHA("HEAD")
		return true, commit, err
	}

	// Fast-forward failed, try regular merge
	var output string
	output, err = g.exec("merge", "--no-ff", "-m", "Merge "+branch, branch)
	if err != nil {
		// Check if it's a merge conflict
		if strings.Contains(output, "CONFLICT") || strings.Contains(err.Error(), "conflict") {
			return false, "", fmt.Errorf("merge conflict: %w", err)
		}
		return false, "", err
	}

	// Get the merge commit
	commit, err := g.GetCommitSHA("HEAD")
	return false, commit, err
}

// AbortMerge aborts an in-progress merge
func (g *Git) AbortMerge() error {
	_, err := g.exec("merge", "--abort")
	return err
}

// DiffFiles returns the list of files changed between two commits in a directory,
// deleted files included. A moved file is listed under both its paths: with
// rename detection, which the user's diff.renames also controls, git would name
// only the new one.
// Typically used as DiffFiles(wtPath, baseCommit, "HEAD") to get files changed in a worktree.
func (g *Git) DiffFiles(dir, commitA, commitB string) ([]string, error) {
	return g.diffNames(dir, commitA, commitB)
}

// DiffPresentFiles returns the files DiffFiles lists, except those absent at
// commitB: deleted files and the old paths of moved ones.
func (g *Git) DiffPresentFiles(dir, commitA, commitB string) ([]string, error) {
	return g.diffNames(dir, commitA, commitB, "--diff-filter=d")
}

// diffNames lists the paths changed between two commits, one per side of a move.
//
// Revision arguments here and in the other range commands end with "--":
// without it git also stats each one as a possible file name, and dies when
// that path is too long, which on Windows a deep worktree plus an 82-char
// range exceeds (MAX_PATH).
func (g *Git) diffNames(dir, commitA, commitB string, options ...string) ([]string, error) {
	args := append([]string{"diff", "--name-only", "--no-renames"}, options...)
	output, err := g.execInDir(dir, append(args, commitA+".."+commitB, "--")...)
	if err != nil {
		return nil, err
	}
	if output == "" {
		return nil, nil
	}
	return strings.Split(output, "\n"), nil
}

// shortSHALength is the abbreviated SHA length used in messages.
const shortSHALength = 7

// shortSHA returns the first 7 characters of a SHA, or the full string if shorter.
func shortSHA(sha string) string {
	if len(sha) > shortSHALength {
		return sha[:shortSHALength]
	}
	return sha
}
