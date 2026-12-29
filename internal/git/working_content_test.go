package git

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/testhelpers"
)

// A checkout's content is compared with a commit file by file, whatever commit
// it was based on and however the files were staged.
func TestWorkingContentComparedWithACommit(t *testing.T) {
	t.Parallel()
	type repo struct {
		git   func(args ...string) string
		write func(name, content string)
	}
	for name, tc := range map[string]struct {
		// check brings the files to what they were when the content was read;
		// commit makes the commit it is compared with.
		check, commit func(r repo)
		other, extra  string
	}{
		"committed unchanged": {func(r repo) { r.write("a", "new\n") }, func(r repo) { r.git("commit", "-qam", "x") }, "", ""},
		"partly staged, then committed": {func(r repo) { r.write("a", "one\n"); r.git("add", "a"); r.write("a", "two\n") },
			func(r repo) { r.git("commit", "-qam", "x") }, "", ""},
		"edited afterwards": {func(r repo) { r.write("a", "new\n") }, func(r repo) { r.write("a", "newer\n"); r.git("commit", "-qam", "x") }, "a", ""},
		"reverted by the commit": {func(r repo) { r.write("a", "new\n") }, func(r repo) { r.git("checkout", "a"); r.write("b", "x\n"); r.git("commit", "-qam", "x") },
			"a b", ""},
		"new file committed unchanged": {func(r repo) { r.write("n", "x\n") }, func(r repo) { r.git("add", "-A"); r.git("commit", "-qm", "x") }, "", ""},
		"new file left out": {func(r repo) { r.write("n", "x\n"); r.write("a", "new\n") },
			func(r repo) { r.git("commit", "-qam", "x") }, "", "n"},
		"staged file left out": {func(r repo) { r.write("n", "x\n"); r.git("add", "n") },
			func(r repo) { r.git("reset", "-q"); r.write("a", "new\n"); r.git("commit", "-qam", "x") }, "a n", ""},
		"deleted, then committed": {func(r repo) { r.git("rm", "-q", "b") }, func(r repo) { r.git("commit", "-qm", "x") }, "", ""},
		"deleted, then restored":  {func(r repo) { r.git("rm", "-q", "b") }, func(r repo) { r.git("reset", "-q", "--hard") }, "b", ""},
		"mode changed afterwards": {func(repo) {}, func(r repo) { r.git("update-index", "--chmod=+x", "a"); r.git("commit", "-qm", "x") }, "a", ""},
		"rebased onto the same files": {func(r repo) { r.write("a", "new\n"); r.git("commit", "-qam", "mine") },
			func(r repo) { r.git("commit", "-q", "--amend", "-m", "mine, again") }, "", ""},
		"rebased onto other changes": {func(r repo) { r.write("a", "new\n"); r.git("commit", "-qam", "mine") },
			func(r repo) {
				r.git("checkout", "-q", "-b", "upstream", "HEAD~1")
				r.write("c", "theirs\n")
				r.git("add", "c")
				r.git("commit", "-qm", "theirs")
				r.git("cherry-pick", "@{-1}")
			}, "c", ""},
		"ignored files are not compared": {func(r repo) { r.write("out.log", "x\n") }, func(repo) {}, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			r := repo{
				git: func(args ...string) string { t.Helper(); return testhelpers.MustGit(t, dir, args...) },
				write: func(name, content string) {
					t.Helper()
					if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
						t.Fatal(err)
					}
				},
			}
			r.git("init", "-q")
			r.git("config", "user.email", "test@example.com")
			r.git("config", "user.name", "Test")
			r.write(".gitignore", "*.log\n")
			r.write("a", "a\n")
			r.write("b", "b\n")
			r.git("add", "-A")
			r.git("commit", "-qm", "base")

			g := New(dir)
			tc.check(r)
			content, err := g.WorkingContent(dir, 10)
			if err != nil {
				t.Fatal(err)
			}
			tc.commit(r)
			difference, err := g.CompareContentWith(r.git("rev-parse", "HEAD")).Difference(content)
			if err != nil {
				t.Fatal(err)
			}
			if other, extra := strings.Join(difference.Other, " "), strings.Join(difference.Extra, " "); other != tc.other || extra != tc.extra {
				t.Errorf("other = %q, extra = %q; want %q and %q", other, extra, tc.other, tc.extra)
			}
			again, err := g.WorkingContent(dir, 10)
			if err != nil {
				t.Fatal(err)
			}
			if same := again.Identity() == content.Identity(); same != (name == "ignored files are not compared") {
				t.Errorf("identity unchanged = %v after the commit", same)
			}
		})
	}
}

// Read from any directory of the checkout, the content is the whole checkout's.
func TestWorkingContentIsTheWholeCheckouts(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	testhelpers.SetupTestGitRepo(t, dir)
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	content, err := New(dir).WorkingContent(sub, 5)
	if err != nil {
		t.Fatal(err)
	}
	if got := content.Changes["new"]; got == "" || got == VersionAbsent || len(content.Untracked) != 1 {
		t.Fatalf("content = %+v, want the new file's version", content)
	}
}

func TestWorkingContentRefusesTooManyPaths(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	testhelpers.SetupTestGitRepo(t, dir)
	for _, name := range []string{"x1", "x2", "x3"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var tooMany *TooManyDirtyPathsError
	if content, err := New(dir).WorkingContent(dir, 2); !errors.As(err, &tooMany) || content.Head == "" || content.Changes != nil {
		t.Fatalf("content = %+v, err = %v", content, err)
	}
	if _, err := New(dir).WorkingContent(dir, 3); err != nil {
		t.Fatal(err)
	}
}
