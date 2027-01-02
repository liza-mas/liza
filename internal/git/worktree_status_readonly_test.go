package git

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/testhelpers"
)

func TestWorktreeStatusShortDoesNotWriteIndex(t *testing.T) {
	repoDir := setupTestRepo(t)
	g := New(repoDir)
	taskID := "task-read-only-status"
	if _, err := g.CreateWorktree(taskID, "integration"); err != nil {
		t.Fatalf("CreateWorktree() error = %v", err)
	}
	worktreePath := g.GetWorktreePath(taskID)

	// Make a tracked file's cached stat data stale without changing its content.
	future := time.Now().Add(2 * time.Hour)
	if err := os.Chtimes(filepath.Join(worktreePath, "README.md"), future, future); err != nil {
		t.Fatalf("touch tracked file: %v", err)
	}
	indexPath := testhelpers.MustGit(t, worktreePath, "rev-parse", "--path-format=absolute", "--git-path", "index")
	beforeBytes, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("read index: %v", err)
	}
	beforeInfo, err := os.Stat(indexPath)
	if err != nil {
		t.Fatalf("stat index: %v", err)
	}

	status, err := g.WorktreeStatusShort(worktreePath)
	if err != nil {
		t.Fatalf("WorktreeStatusShort() error = %v", err)
	}
	if status != "" {
		t.Fatalf("WorktreeStatusShort() = %q, want clean worktree", status)
	}

	afterBytes, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("read index after status: %v", err)
	}
	afterInfo, err := os.Stat(indexPath)
	if err != nil {
		t.Fatalf("stat index after status: %v", err)
	}
	if !bytes.Equal(beforeBytes, afterBytes) || !beforeInfo.ModTime().Equal(afterInfo.ModTime()) {
		t.Fatal("WorktreeStatusShort rewrote the worktree index, want read-only Git status")
	}
}

func TestWorktreeStatusShortIncludesUntrackedDespiteRepositoryConfig(t *testing.T) {
	repoDir := setupTestRepo(t)
	g := New(repoDir)
	if _, err := g.CreateWorktree("task-status-untracked", "integration"); err != nil {
		t.Fatal(err)
	}
	worktree := g.GetWorktreePath("task-status-untracked")
	testhelpers.MustGit(t, worktree, "config", "status.showUntrackedFiles", "no")
	if err := os.Mkdir(filepath.Join(worktree, "untracked"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktree, "untracked", "test.ts"), []byte("new test"), 0o644); err != nil {
		t.Fatal(err)
	}
	status, err := g.WorktreeStatusShort(worktree)
	if err != nil || !strings.Contains(status, "?? untracked/test.ts") {
		t.Fatalf("untracked source hidden by repository config: %q, %v", status, err)
	}
}
