package ops

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

const operatorChangesTaskID = "merge-operator"

// operatorCheckout is the main checkout of a project whose approved task edits
// README.md and adds addedPath, the file "tools" and the file "notes/x.txt".
type operatorCheckout struct {
	t         *testing.T
	root      string
	stateFile string
	addedPath string
}

func setupOperatorCheckout(t *testing.T, branch string) operatorCheckout {
	t.Helper()
	root, stateFile := setupMergeTestRepo(t, operatorChangesTaskID, "coder-1")
	wtDir := filepath.Join(root, ".worktrees", operatorChangesTaskID)
	c := operatorCheckout{t: t, root: root, stateFile: stateFile, addedPath: "test-" + operatorChangesTaskID + ".txt"}
	if err := os.WriteFile(filepath.Join(wtDir, "README.md"), []byte("merged readme\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, "tools"), []byte("merged tools\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(wtDir, "notes"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, "notes", "x.txt"), []byte("merged note\n"), 0644); err != nil {
		t.Fatal(err)
	}
	testhelpers.MustGit(t, wtDir, "add", ".")
	testhelpers.MustGit(t, wtDir, "commit", "-m", "Edit README, add tools and notes/x.txt")
	reviewCommit := testhelpers.MustGit(t, wtDir, "rev-parse", "HEAD")
	if err := db.New(stateFile).Modify(func(s *models.State) error {
		s.FindTask(operatorChangesTaskID).ReviewCommit = &reviewCommit
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	testhelpers.MustGit(t, root, "checkout", branch)
	return c
}

func (c operatorCheckout) write(path, content string) {
	c.t.Helper()
	if err := os.WriteFile(filepath.Join(c.root, path), []byte(content), 0644); err != nil {
		c.t.Fatal(err)
	}
}

func (c operatorCheckout) git(args ...string) string {
	c.t.Helper()
	return testhelpers.MustGit(c.t, c.root, args...)
}

// content is the file's text, or "<absent>" when no file is there.
func (c operatorCheckout) content(path string) string {
	c.t.Helper()
	data, err := os.ReadFile(filepath.Join(c.root, path))
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.EISDIR) {
		return "<absent>"
	}
	if err != nil {
		c.t.Fatal(err)
	}
	return string(data)
}

func (c operatorCheckout) alerts() string {
	c.t.Helper()
	data, err := os.ReadFile(paths.New(c.root).AlertsLogPath())
	if err != nil && !os.IsNotExist(err) {
		c.t.Fatal(err)
	}
	return string(data)
}

// installIntegrationScript makes the merge's integration run execute body
// between the sync and the restore of the main checkout.
func (c operatorCheckout) installIntegrationScript(body string) {
	c.t.Helper()
	if err := os.MkdirAll(filepath.Join(c.root, "scripts"), 0755); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.root, integrationTestCommand), []byte("#!/bin/sh\n"+body+"\n"), 0755); err != nil {
		c.t.Fatal(err)
	}
}

// TestMergeWorktree_KeepsOperatorChanges: GIVEN uncommitted work in the main
// checkout at a path the merge changes, WHEN the merge lands or is rolled back,
// THEN the work is still there, and the merge names the path it could not sync
// unless the operator already held the merged content.
func TestMergeWorktree_KeepsOperatorChanges(t *testing.T) {
	t.Parallel()
	const readme = "README.md"
	const staged = true
	added := "test-" + operatorChangesTaskID + ".txt"
	changes := []struct {
		name    string
		path    string // where the operator's content is
		prepare func(c operatorCheckout)
		named   string // merged path the merge must name; "" when nothing differs
		staged  bool   // the operator's content is in the index too
	}{
		{"unstaged edit", readme, func(c operatorCheckout) { c.write(readme, "operator edit\n") }, readme, !staged},
		{"unstaged edit equal to the merged version", readme, func(c operatorCheckout) { c.write(readme, "merged readme\n") }, "", !staged},
		{"staged edit", readme, func(c operatorCheckout) {
			c.write(readme, "operator edit\n")
			c.git("add", readme)
		}, readme, staged},
		{"staged and unstaged edits", readme, func(c operatorCheckout) {
			c.write(readme, "operator staged\n")
			c.git("add", readme)
			c.write(readme, "operator edit\n")
		}, readme, staged},
		{"unstaged deletion", readme, func(c operatorCheckout) {
			if err := os.Remove(filepath.Join(c.root, readme)); err != nil {
				c.t.Fatal(err)
			}
		}, readme, !staged},
		{"untracked file at an added path", added, func(c operatorCheckout) { c.write(added, "operator draft\n") }, added, !staged},
		{"untracked copy of the added file", added, func(c operatorCheckout) {
			c.write(added, "test content for "+operatorChangesTaskID)
		}, "", !staged},
		{"staged copy of the added file", added, func(c operatorCheckout) {
			c.write(added, "test content for "+operatorChangesTaskID)
			c.git("add", added)
		}, "", staged},
		{"ignored file at an added path", added, func(c operatorCheckout) {
			c.write(filepath.Join(".git", "info", "exclude"), added+"\n")
			c.write(added, "operator draft\n")
		}, added, !staged},
		{"untracked file where the merge needs a directory", "notes", func(c operatorCheckout) {
			c.write("notes", "operator notes\n")
		}, "notes/x.txt", !staged},
		{"untracked directory where the merge adds a file", "tools/mine.txt", func(c operatorCheckout) {
			if err := os.Mkdir(filepath.Join(c.root, "tools"), 0755); err != nil {
				c.t.Fatal(err)
			}
			c.write("tools/mine.txt", "operator tool\n")
		}, "tools", !staged},
	}
	for _, branch := range []string{"main", "integration"} {
		for _, scriptExit := range []int{0, 1} {
			for _, change := range changes {
				t.Run(fmt.Sprintf("%s/exit %d/%s", branch, scriptExit, change.name), func(t *testing.T) {
					t.Parallel()
					c := setupOperatorCheckout(t, branch)
					change.prepare(c)
					c.installIntegrationScript(fmt.Sprintf("exit %d", scriptExit))
					wantContent := c.content(change.path)
					wantIndex := c.git("ls-files", "-s", "--", change.path)

					result, err := MergeWorktree(c.root, operatorChangesTaskID, "coder-1")
					if merged := err == nil; merged != (scriptExit == 0) {
						t.Fatalf("MergeWorktree() error = %v with integration script exit %d", err, scriptExit)
					}

					if got := c.content(change.path); got != wantContent {
						t.Errorf("%s = %q after the merge, want the operator's %q", change.path, got, wantContent)
					}
					// The index entry may follow the branch in one situation only:
					// the checked-out branch moved and the operator had staged
					// nothing at the path.
					mayFollow := branch == "integration" && scriptExit == 0 && !change.staged
					if got := c.git("ls-files", "-s", "--", change.path); !mayFollow && got != wantIndex {
						t.Errorf("index entry = %q after the merge, want %q", got, wantIndex)
					}
					if change.named == "" {
						return
					}
					if result != nil && !strings.Contains(strings.Join(result.Warnings, "\n"), change.named) {
						t.Errorf("warnings %q do not name %s", result.Warnings, change.named)
					}
					if alertLog := c.alerts(); !strings.Contains(alertLog, change.named) {
						t.Errorf("alerts log %q does not name %s", alertLog, change.named)
					}
				})
			}
		}
	}
}

// TestMergeWorktree_KeepsEditMadeDuringIntegrationTests: GIVEN a clean main
// checkout, WHEN the operator saves a merged file while the integration script
// runs, THEN the restore leaves that edit alone.
func TestMergeWorktree_KeepsEditMadeDuringIntegrationTests(t *testing.T) {
	t.Parallel()
	for _, branch := range []string{"main", "integration"} {
		for _, scriptExit := range []int{0, 1} {
			t.Run(fmt.Sprintf("%s/exit %d", branch, scriptExit), func(t *testing.T) {
				t.Parallel()
				c := setupOperatorCheckout(t, branch)
				c.installIntegrationScript(fmt.Sprintf("echo 'operator edit' > README.md\nexit %d", scriptExit))

				_, err := MergeWorktree(c.root, operatorChangesTaskID, "coder-1")
				if merged := err == nil; merged != (scriptExit == 0) {
					t.Fatalf("MergeWorktree() error = %v with integration script exit %d", err, scriptExit)
				}

				if got := c.content("README.md"); got != "operator edit\n" {
					t.Errorf("README.md = %q after the merge, want the operator's edit", got)
				}
				if staged := c.git("diff", "--cached", "--name-only"); staged != "" {
					t.Errorf("merge left staged changes: %q", staged)
				}
			})
		}
	}
}

// TestMergeWorktree_SyncsCleanPathsBesideOperatorChanges: the kept path must not
// stop the rest of the merge from reaching the integration script, nor from
// being restored afterwards, nor be reported as kept.
func TestMergeWorktree_SyncsCleanPathsBesideOperatorChanges(t *testing.T) {
	t.Parallel()
	c := setupOperatorCheckout(t, "main")
	c.write("README.md", "operator edit\n")
	c.installIntegrationScript("test -f " + c.addedPath)

	if _, err := MergeWorktree(c.root, operatorChangesTaskID, "coder-1"); err != nil {
		t.Fatalf("integration script did not see the merged file: %v", err)
	}
	if got := c.content(c.addedPath); got != "<absent>" {
		t.Errorf("%s = %q after the merge, want it gone from main's checkout", c.addedPath, got)
	}
	if alertLog := c.alerts(); !strings.Contains(alertLog, "README.md") || strings.Contains(alertLog, c.addedPath) {
		t.Errorf("alerts log %q, want README.md named and %s not", alertLog, c.addedPath)
	}
}

// TestMergeWorktree_FailureDetailNamesMixedTree: a test failure observed on the
// operator's version of a merged path must not read as the task's alone.
func TestMergeWorktree_FailureDetailNamesMixedTree(t *testing.T) {
	t.Parallel()
	for _, edited := range []bool{true, false} {
		c := setupOperatorCheckout(t, "main")
		if edited {
			c.write("README.md", "operator edit\n")
		}
		c.installIntegrationScript("exit 1")

		if _, err := MergeWorktree(c.root, operatorChangesTaskID, "coder-1"); err == nil {
			t.Fatal("MergeWorktree() succeeded with a failing integration script")
		}
		failure := readStateForTest(t, c.stateFile).FindTask(operatorChangesTaskID).IntegrationFailure
		if got := strings.Contains(fmt.Sprint(failure), "uncommitted changes in the main checkout, not the merged version, at: README.md"); got != edited {
			t.Errorf("edited %v: integration failure = %v", edited, failure)
		}
	}
}

func TestListPaths(t *testing.T) {
	t.Parallel()
	if got := listPaths([]string{"a b", "line\nbreak"}); got != `a b, "line\nbreak"` {
		t.Errorf("listPaths = %s", got)
	}
	many := make([]string, maxReportedPaths+3)
	for i := range many {
		many[i] = fmt.Sprintf("p%d", i)
	}
	got := listPaths(many)
	if !strings.HasSuffix(got, "p19 and 3 more") || strings.Contains(got, "p20") {
		t.Errorf("listPaths = %s", got)
	}
}
