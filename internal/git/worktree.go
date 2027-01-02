package git

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/filelock"
	"github.com/liza-mas/liza/internal/gitenv"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/semble"
)

// clearSembleOrphans drops the Semble index of a removed worktree; a test seam.
var clearSembleOrphans = func() { _ = semble.StartClearOrphans(nil) }

const maxProgressSignatureFileBytes = 1 << 20
const worktreeMutationLockTimeout = 30 * time.Minute

// ErrWorktreeConflict identifies resources present before checkout. Git's
// combined output can include arbitrary hook and filter diagnostics.
var ErrWorktreeConflict = errors.New("worktree conflict")

func (g *Git) withWorktreeMutationLock(operation string, fn func() error) error {
	lockPath := filepath.Join(g.projectRoot, paths.GitDirName, "worktree-mutation")
	return filelock.New(lockPath).
		WithTimeout(worktreeMutationLockTimeout).
		WithLockOperation(operation, fn)
}

// CreateWorktree creates a worktree for the given task from the specified branch.
// Returns the base commit (full SHA) for drift tracking.
func (g *Git) CreateWorktree(taskID, fromBranch string) (string, error) {
	if err := paths.ValidateTaskID(taskID); err != nil {
		return "", fmt.Errorf("invalid task ID: %w", err)
	}
	worktreeRel := filepath.Join(paths.WorktreesDirName, taskID)
	worktreePath := filepath.Join(g.projectRoot, worktreeRel)
	branchName := paths.TaskBranchPrefix + taskID

	// Check if worktree already exists
	if _, err := os.Stat(worktreePath); err == nil {
		return "", fmt.Errorf("%w: worktree already exists: %s", ErrWorktreeConflict, worktreePath)
	}

	// Ensure .worktrees directory exists
	worktreesDir := filepath.Join(g.projectRoot, paths.WorktreesDirName)
	if err := os.MkdirAll(worktreesDir, 0755); err != nil {
		return "", fmt.Errorf("failed to create .worktrees directory: %w", err)
	}

	// Get base commit before creating worktree
	baseCommit, err := g.GetCommitSHA(fromBranch)
	if err != nil {
		return "", fmt.Errorf("failed to get base commit: %w", err)
	}

	// Use the captured immutable commit: the branch can move while waiting for
	// the worktree lock, but the returned base must describe the created tree.
	err = g.withWorktreeMutationLock("worktree-add", func() error {
		if exists, err := g.BranchExists(branchName); err != nil {
			return err
		} else if exists {
			return fmt.Errorf("%w: branch %s already exists", ErrWorktreeConflict, branchName)
		}
		if _, execErr := g.exec("worktree", "add", worktreePath, baseCommit, "-b", branchName); execErr != nil {
			return execErr
		}
		var headErr error
		baseCommit, headErr = g.GetWorktreeHEAD(taskID)
		return headErr
	})
	if err != nil {
		return "", fmt.Errorf("failed to create worktree: %w", err)
	}

	return baseCommit, nil
}

// AttachWorktree creates a worktree for an already-existing branch.
// Unlike CreateWorktree, this does not create a new branch with -b.
func (g *Git) AttachWorktree(taskID, existingBranch string) error {
	if err := paths.ValidateTaskID(taskID); err != nil {
		return fmt.Errorf("invalid task ID: %w", err)
	}
	worktreePath := filepath.Join(g.projectRoot, paths.WorktreesDirName, taskID)

	if _, err := os.Stat(worktreePath); err == nil {
		return fmt.Errorf("%w: worktree already exists: %s", ErrWorktreeConflict, worktreePath)
	}

	worktreesDir := filepath.Join(g.projectRoot, paths.WorktreesDirName)
	if err := os.MkdirAll(worktreesDir, 0755); err != nil {
		return fmt.Errorf("failed to create .worktrees directory: %w", err)
	}

	err := g.withWorktreeMutationLock("worktree-attach", func() error {
		worktrees, err := g.ListWorktrees()
		if err != nil {
			return err
		}
		for _, wt := range worktrees {
			if wt.Branch == existingBranch {
				return fmt.Errorf("%w: branch %s already checked out at %s", ErrWorktreeConflict, existingBranch, wt.Path)
			}
		}
		_, execErr := g.exec("worktree", "add", worktreePath, existingBranch)
		return execErr
	})
	if err != nil {
		return fmt.Errorf("failed to attach worktree: %w", err)
	}

	return nil
}

// CreateWorktreeFresh creates a worktree, deleting any existing one first
// This is used for task reassignment scenarios
func (g *Git) CreateWorktreeFresh(taskID, fromBranch string) (string, error) {
	// Remove existing worktree if it exists (ignore errors)
	_ = g.RemoveWorktree(taskID)

	// Create new worktree
	return g.CreateWorktree(taskID, fromBranch)
}

// RemoveWorktreeDir removes a worktree directory and git metadata without
// deleting the associated branch. Use this when the branch must survive
// (e.g. superseded tasks whose branch successors still need).
func (g *Git) RemoveWorktreeDir(taskID string) error {
	if err := paths.ValidateTaskID(taskID); err != nil {
		return fmt.Errorf("invalid task ID: %w", err)
	}
	err := g.withWorktreeMutationLock("worktree-remove", func() error {
		worktreePath := filepath.Join(g.projectRoot, paths.WorktreesDirName, taskID)
		metadataDir := filepath.Join(g.projectRoot, paths.GitDirName, "worktrees", taskID)

		// If the directory is already gone, Git may still have a stale worktree
		// registration that keeps the task branch "checked out". Clear only this
		// task's metadata; global prune can interfere with concurrent worktree adds.
		if _, err := os.Stat(worktreePath); os.IsNotExist(err) {
			_ = os.RemoveAll(metadataDir)
			return nil
		}

		// Remove worktree (force to handle any uncommitted changes)
		if _, err := g.exec("worktree", "remove", "--force", worktreePath); err != nil {
			// If git worktree remove fails, try manual cleanup.
			if err := os.RemoveAll(worktreePath); err != nil {
				return fmt.Errorf("failed to remove worktree directory: %w", err)
			}
		}
		_ = os.RemoveAll(metadataDir)
		return nil
	})
	if err != nil {
		return err
	}
	clearSembleOrphans()
	return nil
}

// RemoveWorktree removes a worktree and its associated branch.
func (g *Git) RemoveWorktree(taskID string) error {
	if err := g.RemoveWorktreeDir(taskID); err != nil {
		return err
	}

	branchName := paths.TaskBranchPrefix + taskID
	exists, err := g.BranchExists(branchName)
	if err != nil {
		return err
	}
	if exists {
		return g.DeleteBranch(branchName)
	}
	return nil
}

// ListWorktrees returns a list of all worktrees
func (g *Git) ListWorktrees() ([]Worktree, error) {
	// git worktree list --porcelain gives us machine-readable output
	output, err := g.exec("worktree", "list", "--porcelain")
	if err != nil {
		return nil, fmt.Errorf("failed to list worktrees: %w", err)
	}

	var worktrees []Worktree
	var current Worktree

	lines := strings.Split(output, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			// Empty line separates worktree entries
			if current.Path != "" {
				worktrees = append(worktrees, current)
				current = Worktree{}
			}
			continue
		}

		if strings.HasPrefix(line, "worktree ") {
			current.Path = strings.TrimPrefix(line, "worktree ")
		} else if strings.HasPrefix(line, "HEAD ") {
			current.Commit = strings.TrimPrefix(line, "HEAD ")
		} else if strings.HasPrefix(line, "branch ") {
			branchRef := strings.TrimPrefix(line, "branch ")
			// Extract branch name from refs/heads/...
			current.Branch = strings.TrimPrefix(branchRef, "refs/heads/")
		}
	}

	// Add the last entry if present
	if current.Path != "" {
		worktrees = append(worktrees, current)
	}

	return worktrees, nil
}

// GetWorktreePath returns the absolute path for a task's worktree
// Callers must validate taskID before calling this — see paths.ValidateTaskID.
func (g *Git) GetWorktreePath(taskID string) string {
	return filepath.Join(g.projectRoot, paths.WorktreesDirName, taskID)
}

// GetWorktreeRelPath returns the relative path for a task's worktree
func (g *Git) GetWorktreeRelPath(taskID string) string {
	// Slash-separated on every platform. This value is stored in state.yaml and
	// compared against paths built elsewhere — recover_task builds it with a
	// literal "/", and paths.NormalizeSpecRef looks for the ".worktrees/" marker
	// — so a native separator would make Windows disagree with the rest of the
	// codebase and would make a state file written there unreadable to a Unix
	// peer. Consumers join it with filepath.Join, which accepts either form.
	return path.Join(paths.WorktreesDirName, taskID)
}

// WorktreeProgressSignature returns a compact signature for meaningful changes
// inside a task worktree: HEAD movement, porcelain status changes, and dirty
// content changes for tracked and untracked files.
func (g *Git) WorktreeProgressSignature(taskID string) (string, error) {
	return g.WorktreeProgressSignatureContext(context.Background(), taskID)
}

// WorktreeProgressSignatureContext returns the progress signature and aborts
// Git commands and dirty-file hashing when ctx is canceled. Its Git commands
// skip optional index refreshes: canceling kills them, and a killed index
// writer leaves index.lock behind, failing every later commit in the worktree.
func (g *Git) WorktreeProgressSignatureContext(ctx context.Context, taskID string) (string, error) {
	if err := paths.ValidateTaskID(taskID); err != nil {
		return "", fmt.Errorf("invalid task ID: %w", err)
	}
	worktreePath := g.GetWorktreePath(taskID)
	head, err := g.execInDirContext(ctx, worktreePath, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	status, err := g.execInDirContext(ctx, worktreePath, "--no-optional-locks", "status", "--porcelain")
	if err != nil {
		return "", err
	}
	contentSig, err := g.worktreeDirtyContentSignature(ctx, worktreePath)
	if err != nil {
		return "", err
	}
	return head + "\n" + status + "\ncontent:" + contentSig, nil
}

func (g *Git) worktreeDirtyContentSignature(ctx context.Context, worktreePath string) (string, error) {
	h := sha256.New()

	// Not `git diff HEAD`: it rewrites the index to record refreshed stat data,
	// even with --no-optional-locks.
	tracked, err := gitenv.OutputContext(ctx, worktreePath, "--no-optional-locks", "status", "--porcelain=v1", "-z", "--untracked-files=no")
	if err != nil {
		return "", fmt.Errorf("git status failed: %w\nOutput: %s", err, tracked)
	}
	h.Write([]byte("tracked\x00"))
	h.Write(tracked)
	for _, relPath := range statusRecordPaths(tracked) {
		if err := writeWorktreeFileSignature(ctx, h, worktreePath, relPath); err != nil {
			return "", err
		}
	}

	untracked, err := gitenv.OutputContext(ctx, worktreePath, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return "", fmt.Errorf("git ls-files failed: %w\nOutput: %s", err, untracked)
	}
	h.Write([]byte("\x00untracked\x00"))
	h.Write(untracked)
	for _, relPath := range nulRecords(untracked) {
		if err := writeWorktreeFileSignature(ctx, h, worktreePath, relPath); err != nil {
			return "", err
		}
	}

	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func nulRecords(output []byte) []string {
	if len(output) == 0 {
		return nil
	}
	records := strings.Split(strings.TrimSuffix(string(output), "\x00"), "\x00")
	nonEmpty := records[:0]
	for _, record := range records {
		if record != "" {
			nonEmpty = append(nonEmpty, record)
		}
	}
	return nonEmpty
}

// statusRecordPaths returns the current path of each `status --porcelain=v1 -z`
// record. A rename or copy record is followed by its source path, skipped here.
func statusRecordPaths(output []byte) []string {
	records := nulRecords(output)
	var paths []string
	for i := 0; i < len(records); i++ {
		record := records[i]
		if len(record) < 4 {
			continue
		}
		paths = append(paths, record[3:])
		if record[0] == 'R' || record[0] == 'C' {
			i++
		}
	}
	return paths
}

func writeWorktreeFileSignature(ctx context.Context, w io.Writer, worktreePath, relPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	fullPath := filepath.Join(worktreePath, filepath.FromSlash(relPath))
	info, statErr := os.Lstat(fullPath)
	fmt.Fprintf(w, "%s\x00", relPath)
	if statErr != nil {
		if os.IsNotExist(statErr) {
			fmt.Fprint(w, "missing\x00")
			return nil
		}
		return fmt.Errorf("stat worktree file %s: %w", relPath, statErr)
	}

	fmt.Fprintf(w, "mode=%s\x00size=%d\x00", info.Mode().String(), info.Size())
	if info.Mode()&os.ModeSymlink != 0 {
		target, readlinkErr := os.Readlink(fullPath)
		if readlinkErr != nil {
			return fmt.Errorf("readlink worktree file %s: %w", relPath, readlinkErr)
		}
		fmt.Fprintf(w, "symlink\x00%s\x00", target)
		return nil
	}
	if !info.Mode().IsRegular() {
		fmt.Fprint(w, "nonregular\x00")
		return nil
	}

	file, openErr := os.Open(fullPath)
	if openErr != nil {
		return fmt.Errorf("open worktree file %s: %w", relPath, openErr)
	}
	defer file.Close()

	written, copyErr := io.Copy(w, io.LimitReader(contextReader{ctx: ctx, reader: file}, maxProgressSignatureFileBytes))
	if copyErr != nil {
		return fmt.Errorf("hash worktree file %s: %w", relPath, copyErr)
	}
	fmt.Fprintf(w, "\x00sampled=%d\x00", written)
	if info.Size() > maxProgressSignatureFileBytes {
		fmt.Fprint(w, "truncated\x00")
	}
	return nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

// WorktreeStatusShort returns git status --short output for a worktree path.
func (g *Git) WorktreeStatusShort(worktreePath string) (string, error) {
	// Read-only callers must not refresh cached stat data in the worktree index,
	// and a repository's status.showUntrackedFiles must not hide untracked work.
	return g.execInDir(worktreePath, "--no-optional-locks", "status", "--short", "--untracked-files=all")
}

// WorktreeUntrackedFiles returns untracked, non-ignored paths relative to a worktree.
func (g *Git) WorktreeUntrackedFiles(worktreePath string) ([]string, error) {
	output, err := g.execInDir(worktreePath, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	if output == "" {
		return nil, nil
	}

	records := strings.Split(strings.TrimSuffix(output, "\x00"), "\x00")
	files := make([]string, 0, len(records))
	for _, record := range records {
		if record != "" {
			files = append(files, record)
		}
	}
	return files, nil
}

// UntrackedFilesOverwrittenBy reports untracked files that are present in targetTreeish.
func (g *Git) UntrackedFilesOverwrittenBy(worktreePath, targetTreeish string) ([]string, error) {
	untracked, err := g.WorktreeUntrackedFiles(worktreePath)
	if err != nil {
		return nil, err
	}

	var overwritten []string
	for _, path := range untracked {
		_, present, err := g.TreePathMode(targetTreeish, path)
		if err != nil {
			return nil, err
		}
		if present {
			overwritten = append(overwritten, path)
		}
	}
	return overwritten, nil
}

// EnableWorktreeConfigExtension ensures the main repo has
// extensions.worktreeConfig enabled so each worktree can override config
// values (notably core.hooksPath) without polluting the shared repo config.
// Idempotent: safe to call repeatedly. It writes only when the extension is
// not already on: git replaces the shared config file on every write, even of
// an unchanged value, and on Windows a concurrent reader can fail to open it
// meanwhile.
func (g *Git) EnableWorktreeConfigExtension() error {
	if value, err := g.exec("config", "--bool", "--get", "extensions.worktreeConfig"); err == nil && value == "true" {
		return nil
	}
	_, err := g.exec("config", "extensions.worktreeConfig", "true")
	return err
}

// SetWorktreeHooksPath sets core.hooksPath in the per-worktree config for the
// worktree at worktreeDir, pointing git at hooksAbsPath. Requires
// extensions.worktreeConfig=true in the main repo.
func (g *Git) SetWorktreeHooksPath(worktreeDir, hooksAbsPath string) error {
	_, err := g.execInDir(worktreeDir, "config", "--worktree", "core.hooksPath", hooksAbsPath)
	return err
}

// GetWorktreeHooksPath returns the effective core.hooksPath git will use for
// the worktree at worktreeDir (i.e. the value honoring extensions.worktreeConfig
// merging). Used to verify that a prior SetWorktreeHooksPath actually took.
func (g *Git) GetWorktreeHooksPath(worktreeDir string) (string, error) {
	return g.execInDir(worktreeDir, "config", "--get", "core.hooksPath")
}

// ValidateWorktreeHealth checks that a worktree directory and its .git link
// file both exist and are accessible. A worktree without its .git file is an
// orphan that git cannot operate on — this can happen when concurrent
// RemoveWorktree operations interfere with in-flight worktree creation.
// Callers must validate taskID before calling this — see paths.ValidateTaskID.
func (g *Git) ValidateWorktreeHealth(taskID string) error {
	worktreePath := g.GetWorktreePath(taskID)

	if _, err := os.Stat(worktreePath); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("worktree directory missing: %s", worktreePath)
		}
		return fmt.Errorf("worktree directory inaccessible: %w", err)
	}

	gitFile := filepath.Join(worktreePath, ".git")
	if _, err := os.Stat(gitFile); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("worktree .git link file missing: %s (orphaned worktree)", gitFile)
		}
		return fmt.Errorf("worktree .git link file inaccessible: %w", err)
	}

	if _, err := g.execInDir(worktreePath, "rev-parse", "--verify", "HEAD^{commit}"); err != nil {
		return fmt.Errorf("worktree HEAD cannot resolve to a commit: %w", err)
	}

	return nil
}
