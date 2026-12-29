package shellwrite

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// recognized renders the writes of command run in dir, relative to it.
func recognized(t *testing.T, dir, command string) []string {
	t.Helper()
	var got []string
	for _, write := range Recognize(command, dir, func(name string) string {
		if name == "HOME" {
			return "/home/agent"
		}
		return ""
	}) {
		path := write.Path
		if rel, err := filepath.Rel(dir, path); err == nil && filepath.IsLocal(rel) {
			path = rel
		}
		path = filepath.ToSlash(path)
		if write.Tree {
			path += " (tree)"
		}
		if write.RestoreSource != "" {
			path += " from " + write.RestoreSource
		}
		if write.Removes {
			path += " (removed)"
		}
		got = append(got, path)
	}
	slices.Sort(got)
	return got
}

func TestRecognize(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, sub := range []string{"existing", "wt/pkg"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"one.tmp", "two.tmp"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ command, want string }{
		// Redirections and here-documents.
		{"echo x > a.txt", "a.txt"},
		{"echo x >> a.txt 2>/dev/null", "/dev/null, a.txt"},
		{"cmd &> all.log", "all.log"},
		{"cmd > out 2>&1", "out"},
		{"cat > gen.py <<'EOF'\nopen('b.txt','w')\nEOF", "gen.py"},
		{"cat < in.txt", ""},
		{"{ echo a; echo b; } > block.txt", "block.txt"},
		// A directory given to env.
		{"env -C existing touch a.txt", "existing/a.txt"},
		// Utilities.
		{"echo x | tee -a a.txt b.txt", "a.txt, b.txt"},
		{"sed -i 's/a/b/' a.txt", "a.txt"},
		{"sed -i '' 's/a/b/' a.txt", "a.txt"},
		{"sed -i.bak -e 's/a/b/' a.txt b.txt", "a.txt, b.txt"},
		{"sed -Ei 's/a/b/' a.txt", "a.txt"},
		{"sed -n '1,20p' a.txt", ""},
		{"sed -ne '/i/p' a.txt", ""},
		{"perl -pi -e 's/a/b/' a.txt", "a.txt"},
		{"perl -i -pe 's/a/b/' a.txt", "a.txt"},
		{"perl -ne 'print if /i/' a.txt", ""},
		{"cp a.txt b.txt", "b.txt"},
		{"cp a.txt c.txt existing", "existing/a.txt, existing/c.txt"},
		{"cp -t existing a.txt", "existing/a.txt"},
		{"mv a.txt b.txt", "a.txt, b.txt"},
		{"rm -rf a.txt existing", "a.txt, existing"},
		{"rm *.tmp", "one.tmp, two.tmp"},
		{"mkdir -p a/{b,c}", "a/b, a/c"},
		{"touch a.txt", "a.txt"},
		{"dd if=a of=b", "b"},
		{"ls -la; cat a.txt; grep -rn x .", ""},
		// Working directory and variables.
		{"cd wt && echo x > a.txt", "wt/a.txt"},
		{"cd wt/pkg; cd ..; touch a", "wt/a"},
		{"(cd wt && touch a); touch b", "b, wt/a"},
		{"W=wt; echo x > $W/a.txt", "wt/a.txt"},
		{"W=wt; echo x > \"${W}/a.txt\"", "wt/a.txt"},
		{"W=$(pwd); echo x > $W/a.txt", ""},
		{"cd $(git rev-parse --show-toplevel) && touch a", ""},
		{"cd $UNKNOWN && touch a && touch /abs/b", "/abs/b"},
		{"echo x > $UNKNOWN/a.txt", ""},
		{"echo x > ~/a.txt", "/home/agent/a.txt"},
		{"for f in a b; do touch $f; done", "a, b"},
		{"for f in $(ls); do touch $f; done", ""},
		{"if true; then touch a; else touch b; fi", "a, b"},
		// Nested commands and wrappers.
		{"bash -c 'cd wt && touch a'", "wt/a"},
		{"bash -lc \"echo x > a.txt\"", "a.txt"},
		{"x=$(touch inner)", "inner"},
		{"rtk proxy timeout 30 env A=b rm a.txt", "a.txt"},
		{"rtk git -C wt checkout -- .", "wt"},
		// An operand only running the command would tell keeps its place.
		{"cp a.txt b.txt $UNKNOWN", ""},
		{"cp $UNKNOWN b.txt", "b.txt"},
		{"$UNKNOWN rm a.txt", ""},
		{"diff <(sort a) <(tee b < a) > out", "b, out"},
		// Git.
		{"git status && git diff > /abs/d", "/abs/d"},
		{"git add -A && git commit -m x", ""},
		{"git -C wt restore --source=abc123 --staged --worktree -- a.txt", "wt/a.txt from abc123"},
		{"git -C wt restore -s abc123 -SW -- a.txt", "wt/a.txt from abc123"},
		{"git restore --staged a.txt", ""},
		{"git restore --staged --worktree -- a.txt", "a.txt from HEAD"},
		{"git restore -SW a.txt", "a.txt from HEAD"},
		{"git restore a.txt", "a.txt"},
		{"git restore -SWsabc123 a.txt", "a.txt from abc123"},
		{"git restore -sabc123 a.txt", "a.txt from abc123"},
		{"git -C wt rm -- a.txt", "wt/a.txt (removed)"},
		{"git rm --cached a.txt", ""},
		{"git rebase integration", ". (tree)"},
		{"git rebase --abort", ""},
		{"git merge --abort; git cherry-pick --abort", ""},
		{"git reset --hard HEAD", ". (tree)"},
		{"git reset HEAD a.txt", ""},
		{"git apply --check p.diff", ""},
		{"git stash list", ""},
		{"git stash", ". (tree)"},
		{"git clean -nd", ""},
		{"git clean -fd", ". (tree)"},
		{"git clean -fd wt", "wt"},
		{"git stash -u", ". (tree)"},
		{"git stash push -m note -- one.tmp", "one.tmp"},
		{"git stash -- one.tmp", "one.tmp"},
		{"git checkout main", ". (tree)"},
		{"git checkout -b topic main", ". (tree)"},
		{"git checkout one.tmp two.tmp", "one.tmp, two.tmp"},
		{"git checkout -- one.tmp", "one.tmp"},
		{"git checkout main -- gone.txt", "gone.txt from main"},
		{"git restore :/", "."},
		{"patch -p1 < x.diff", ". (tree)"},
		{"patch -p1 -i x.diff", ". (tree)"},
		{"patch one.tmp x.diff", "one.tmp"},
		{"patch -o out.txt one.tmp x.diff", "out.txt"},
		{"patch --dry-run -p1 < x.diff", ""},
		// What it does not see, by design.
		{"python3 gen.py", ""},
		{"make generate", ""},
		{"echo 'unterminated", ""},
	} {
		if got := strings.Join(recognized(t, dir, tc.command), ", "); got != tc.want {
			t.Errorf("%q:\n got %s\nwant %s", tc.command, got, tc.want)
		}
	}
}

// How a command reaches its operand decides what declaring the operand allows.
func TestRecognizeTellsHowAPathIsWritten(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, tc := range []struct {
		command            string
		directory, follows bool
	}{
		{"mkdir -p a", true, false},
		{"install -d a", true, false},
		{"rmdir a", true, false},
		{"rm -r a", false, false},
		{"echo x > a", false, true},
		{"echo x | tee a", false, true},
		{"cp x a", false, true},
		{"cp --remove-destination x a", false, false},
		{"touch a", false, true},
		{"truncate -s 0 a", false, true},
		{"dd if=x of=a", false, true},
		{"install x a", false, false},
		{"ln -sf x a", false, false},
		{"sed -i s/a/b/ a", false, false},
		{"sed -i --follow-symlinks s/a/b/ a", false, true},
	} {
		got := Recognize(tc.command, dir, func(string) string { return "" })
		if len(got) != 1 || got[0].Path != filepath.Join(dir, "a") || got[0].Dir != tc.directory || got[0].Follows != tc.follows {
			t.Errorf("%q: %+v, want one write of a with Dir=%v Follows=%v", tc.command, got, tc.directory, tc.follows)
		}
	}
}

// Without --, only git can tell a revision from a file that is not there.
func TestRecognizeLeavesAnAmbiguousCheckoutOpen(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	got := Recognize("git checkout gone.txt b.txt", dir, func(string) string { return "" })
	if len(got) != 1 || !got[0].Tree || got[0].Checkout == nil {
		t.Fatalf("writes = %+v, want one open checkout", got)
	}
	checkout := got[0].Checkout
	if checkout.Operand != "gone.txt" || len(checkout.AsRevision) != 1 || checkout.AsRevision[0].RestoreSource != "gone.txt" || checkout.AsRevision[0].Path != filepath.Join(dir, "b.txt") {
		t.Errorf("as a revision: %+v", checkout)
	}
	if len(checkout.AsFiles) != 2 || checkout.AsFiles[0].Path != filepath.Join(dir, "gone.txt") || checkout.AsFiles[0].RestoreSource != "" {
		t.Errorf("as files: %+v", checkout.AsFiles)
	}
}

func TestRecognizeNeedsAKnownDirectory(t *testing.T) {
	t.Parallel()
	if got := Recognize("touch a; touch /abs/b", "", func(string) string { return "" }); len(got) != 1 || filepath.ToSlash(got[0].Path) != "/abs/b" {
		t.Fatalf("writes = %+v, want only the absolute one", got)
	}
}
