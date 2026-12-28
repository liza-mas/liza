package git

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/gitenv"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// The index of a linked worktree is replaced only while it holds the version
// that was read, and nobody can stage another one between the two.
func TestReplaceIndexEntryNeverLosesAnotherVersion(t *testing.T) {
	root := t.TempDir()
	run := func(dir string, args ...string) string { t.Helper(); return testhelpers.MustGit(t, dir, args...) }
	run(root, "init", "-q")
	run(root, "config", "user.email", "test@example.com")
	run(root, "config", "user.name", "Test")
	for _, name := range []string{"f", "other"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("A\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run(root, "add", "-A")
	run(root, "commit", "-q", "-m", "base")
	wt := filepath.Join(root, "wt")
	run(root, "worktree", "add", "-q", wt)
	g := New(root)
	stage := func(content string) (string, error) {
		oid, err := gitenv.OutputWithStdin(wt, content, "hash-object", "-w", "--stdin")
		if err != nil {
			t.Fatal(err)
		}
		_, err = gitenv.CombinedOutput(wt, "update-index", "--cacheinfo", "100644", strings.TrimSpace(string(oid)), "f")
		return "100644 " + strings.TrimSpace(string(oid)), err
	}
	expected, present, err := g.TreeEntryAt("HEAD", "f")
	if err != nil || !present {
		t.Fatalf("expected entry: %v, %v", present, err)
	}
	b, err := stage("B\n")
	if err != nil {
		t.Fatal(err)
	}

	// WHEN another version was staged since B was read THEN it stays
	c, err := stage("C\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := g.ReplaceIndexEntry(wt, "f", b, expected, true); !errors.Is(err, ErrIndexEntryChanged) {
		t.Fatalf("replacing a newer version = %v, want ErrIndexEntryChanged", err)
	}
	if got := run(wt, "show", ":f"); got != "C" {
		t.Fatalf("staged version = %q, want C", got)
	}

	// WHEN one is staged between the check and the replacement THEN git refuses it
	var between error
	testReplaceIndexHook = func() { _, between = stage("D\n") }
	t.Cleanup(func() { testReplaceIndexHook = nil })
	if err := g.ReplaceIndexEntry(wt, "f", c, expected, true); err != nil {
		t.Fatal(err)
	}
	testReplaceIndexHook = nil
	if between == nil {
		t.Fatal("a version staged under the lock was accepted, then overwritten")
	}
	if got := run(wt, "show", ":f"); got != "A" {
		t.Fatalf("staged version = %q, want the expected one", got)
	}

	// The index stays usable, other entries included, and nothing is left behind.
	if err := g.ReplaceIndexEntry(wt, "f", "100644 "+expected.OID, TreeEntry{}, false); err != nil {
		t.Fatal(err)
	}
	if got := run(wt, "ls-files"); got != "other" {
		t.Fatalf("index after a removal = %q, want other", got)
	}
	left, err := filepath.Glob(filepath.Join(root, ".git", "worktrees", "wt", "index?*"))
	if err != nil || len(left) != 0 {
		t.Fatalf("left behind: %v, %v", left, err)
	}
}
