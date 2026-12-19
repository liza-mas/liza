package git

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/testhelpers"
)

// syncRepo is a main checkout beside an integration branch that advances by
// update-ref, as a merge advances it.
type syncRepo struct {
	t   *testing.T
	git *Git
	dir string
}

type fileSet map[string]string

func newSyncRepo(t *testing.T) syncRepo {
	t.Helper()
	dir := setupTestRepo(t)
	return syncRepo{t: t, git: New(dir), dir: dir}
}

func (r syncRepo) run(args ...string) string {
	r.t.Helper()
	return testhelpers.MustGit(r.t, r.dir, args...)
}

func (r syncRepo) write(path, content string) {
	r.t.Helper()
	full := filepath.Join(r.dir, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0644); err != nil {
		r.t.Fatal(err)
	}
}

func (r syncRepo) remove(path string) {
	r.t.Helper()
	if err := os.RemoveAll(filepath.Join(r.dir, filepath.FromSlash(path))); err != nil {
		r.t.Fatal(err)
	}
}

// commit records the tree that changes make of parent, without keeping it
// checked out. A value of "" deletes the path.
func (r syncRepo) commit(parent string, changes fileSet) string {
	r.t.Helper()
	back := r.run("branch", "--show-current")
	r.run("checkout", "-q", "--detach", parent)
	for path, content := range changes {
		if content == "" {
			r.run("--literal-pathspecs", "rm", "-q", "--", path)
		}
	}
	for path, content := range changes {
		if content != "" {
			r.write(path, content)
			r.run("--literal-pathspecs", "add", "--", path)
		}
	}
	r.run("commit", "-q", "-m", "change")
	commit := r.run("rev-parse", "HEAD")
	r.run("checkout", "-q", back)
	return commit
}

// base puts files on both main and integration and checks out branch.
func (r syncRepo) base(branch string, files fileSet) string {
	r.t.Helper()
	r.run("checkout", "-q", "main")
	commit := r.run("rev-parse", "HEAD")
	if len(files) > 0 {
		commit = r.commit("main", files)
	}
	r.run("reset", "-q", "--hard", commit)
	r.run("update-ref", "refs/heads/integration", commit)
	r.run("checkout", "-q", branch)
	return commit
}

func (r syncRepo) publish(from, to string) CheckoutSync {
	r.t.Helper()
	r.run("update-ref", "refs/heads/integration", to)
	synced, err := r.git.SyncMergedFiles(from, to)
	if err != nil {
		r.t.Fatalf("SyncMergedFiles: %v", err)
	}
	return synced
}

func (r syncRepo) restore(synced CheckoutSync, merge string) CheckoutSync {
	r.t.Helper()
	restored, err := r.git.RestoreSyncedFiles(synced, merge, "refs/heads/integration", "HEAD")
	if err != nil {
		r.t.Fatalf("RestoreSyncedFiles: %v", err)
	}
	return restored
}

func (r syncRepo) rollBack(synced CheckoutSync, from, to string) CheckoutSync {
	r.t.Helper()
	r.run("update-ref", "refs/heads/integration", from)
	return r.restore(synced, to)
}

func (r syncRepo) wantFile(path, want string) {
	r.t.Helper()
	data, err := os.ReadFile(filepath.Join(r.dir, filepath.FromSlash(path)))
	if want == "" {
		if err == nil {
			r.t.Errorf("%s = %q, want no file", path, data)
		}
		return
	}
	if err != nil || string(data) != want {
		r.t.Errorf("%s = %q, %v; want %q", path, data, err, want)
	}
}

func (r syncRepo) wantStatus(want string) {
	r.t.Helper()
	if got := r.run("-c", "core.quotePath=false", "status", "--porcelain"); got != want {
		r.t.Errorf("git status = %q, want %q", got, want)
	}
}

func wantPaths(t *testing.T, label string, got []string, want ...string) {
	t.Helper()
	got = slices.Sorted(slices.Values(got))
	if !slices.Equal(got, want) {
		t.Errorf("%s = %q, want %q", label, got, want)
	}
}

// An unrelated commit after an index-only move must carry neither the undoing
// of a merge that stands nor the content of one that was rolled back.
func TestIndexOnlyMoveKeepsLaterCommitsClean(t *testing.T) {
	t.Parallel()
	for _, rolledBack := range []bool{false, true} {
		r := newSyncRepo(t)
		from := r.base("integration", fileSet{"f": "base\n"})
		to := r.commit(from, fileSet{"f": "merged\n"})
		r.write("f", "operator\n")

		synced := r.publish(from, to)
		wantPaths(t, "IndexOnly", synced.IndexOnly, "f")
		wantPaths(t, "Kept", synced.Kept, "f")
		if rolledBack {
			wantPaths(t, "restored Kept", r.rollBack(synced, from, to).Kept)
		}

		r.write("other", "other\n")
		r.run("add", "other")
		r.run("commit", "-q", "-m", "unrelated")
		if changed := r.run("show", "--format=", "--name-only", "HEAD"); changed != "other" {
			t.Errorf("rolled back %v: unrelated commit changed %q, want only other", rolledBack, changed)
		}
		r.wantFile("f", "operator\n")
	}
}

func TestIndexOnlyPathHoldingTheMergedContent(t *testing.T) {
	t.Parallel()
	r := newSyncRepo(t)
	from := r.base("integration", fileSet{"f": "base\n"})
	to := r.commit(from, fileSet{"f": "merged\n", "new": "added\n"})
	r.write("f", "merged\n")
	r.write("new", "added\n")

	synced := r.publish(from, to)
	wantPaths(t, "IndexOnly", synced.IndexOnly, "f", "new")
	wantPaths(t, "Kept", synced.Kept)
	r.wantStatus("")

	r.rollBack(synced, from, to)
	r.wantFile("f", "merged\n")
	r.wantFile("new", "added\n")
	r.wantStatus("M f\n?? new") // MustGit trims the leading space of " M f"
}

// Two merges change one path while both test windows are open. Nobody edited
// anything, so neither may report a kept path, whichever restores first.
func TestOverlappingMergesReportNothing(t *testing.T) {
	t.Parallel()
	for _, firstRestoresFirst := range []bool{true, false} {
		r := newSyncRepo(t)
		base := r.base("main", fileSet{"f": "base\n"})
		commitA := r.commit(base, fileSet{"f": "A\n"})
		commitB := r.commit(commitA, fileSet{"f": "B\n"})
		syncA := r.publish(base, commitA)
		syncB := r.publish(commitA, commitB)
		r.wantFile("f", "B\n")
		wantPaths(t, "second sync Adopted", syncB.Adopted, "f")

		restoreA := func() { wantPaths(t, "A Kept", r.restore(syncA, commitA).Kept) }
		restoreB := func() { wantPaths(t, "B Kept", r.restore(syncB, commitB).Kept) }
		if firstRestoresFirst {
			restoreA()
			r.wantFile("f", "B\n") // B's tests are still running
			restoreB()
		} else {
			restoreB()
			restoreA()
		}
		wantPaths(t, "sync Kept", append(syncA.Kept, syncB.Kept...))
		r.wantFile("f", "base\n")
		r.wantStatus("")
	}
}

func TestStagedPreviousVersionIsAdopted(t *testing.T) {
	t.Parallel()
	r := newSyncRepo(t)
	base := r.base("main", fileSet{"f": "base\n"})
	from := r.commit(base, fileSet{"f": "previous\n"})
	to := r.commit(from, fileSet{"f": "merged\n"})
	r.write("f", "previous\n")
	r.run("add", "f")

	synced := r.publish(from, to)
	wantPaths(t, "Adopted", synced.Adopted, "f")
	r.restore(synced, to)
	r.wantFile("f", "base\n")
}

func TestSyncSwapsDirectoryAndFile(t *testing.T) {
	t.Parallel()
	dir := fileSet{"p/a": "a\n", "p/b": "b\n"}
	toFile := fileSet{"p/a": "", "p/b": "", "p": "file\n"}
	toDir := fileSet{"p": "", "p/a": "a\n", "p/b": "b\n"}
	for _, branch := range []string{"main", "integration"} {
		for name, c := range map[string]struct{ base, change fileSet }{
			"directory to file": {dir, toFile},
			"file to directory": {fileSet{"p": "file\n"}, toDir},
		} {
			t.Run(branch+"/"+name, func(t *testing.T) {
				t.Parallel()
				r := newSyncRepo(t)
				from := r.base(branch, c.base)
				to := r.commit(from, c.change)

				synced := r.publish(from, to)
				wantPaths(t, "Kept", synced.Kept)
				for path, content := range c.change {
					r.wantFile(path, content)
				}
				restored := r.rollBack(synced, from, to)
				wantPaths(t, "restored Kept", restored.Kept)
				for path, content := range c.base {
					r.wantFile(path, content)
				}
				r.wantStatus("")
			})
		}
	}
}

// A file the merge deletes is not followed through a symlink the operator put
// in place of its directory.
func TestSyncDoesNotDeleteThroughSymlinkedParent(t *testing.T) {
	t.Parallel()
	testhelpers.RequireSymlinkCapability(t)
	for _, branch := range []string{"main", "integration"} {
		r := newSyncRepo(t)
		from := r.base(branch, fileSet{"d/x": "base\n"})
		to := r.commit(from, fileSet{"d/x": ""})
		outside := t.TempDir()
		outsideFile := filepath.Join(outside, "x")
		if err := os.WriteFile(outsideFile, []byte("base\n"), 0644); err != nil {
			t.Fatal(err)
		}
		r.remove("d")
		if err := os.Symlink(outside, filepath.Join(r.dir, "d")); err != nil {
			t.Fatal(err)
		}

		r.rollBack(r.publish(from, to), from, to)
		if data, err := os.ReadFile(outsideFile); err != nil || string(data) != "base\n" {
			t.Errorf("%s: file outside the checkout = %q, %v; want it untouched", branch, data, err)
		}
	}
}

func TestSyncKeepsEditedFileTheMergeDeletes(t *testing.T) {
	t.Parallel()
	for branch, wantAfterMerge := range map[string]string{"main": "M f", "integration": "?? f"} {
		r := newSyncRepo(t)
		from := r.base(branch, fileSet{"f": "base\n"})
		to := r.commit(from, fileSet{"f": ""})
		r.write("f", "operator\n")

		synced := r.publish(from, to)
		wantPaths(t, branch+" Kept", synced.Kept, "f")
		r.wantStatus(wantAfterMerge)
		r.rollBack(synced, from, to)
		r.wantFile("f", "operator\n")
		r.wantStatus("M f")
	}
}

// Git reports no change for these entries, so the sync must not trust its
// silence, nor raise an alert for files a sparse checkout leaves out.
func TestSyncRespectsFlaggedEntries(t *testing.T) {
	t.Parallel()
	for _, flag := range []string{"--assume-unchanged", "--skip-worktree"} {
		for _, branch := range []string{"main", "integration"} {
			r := newSyncRepo(t)
			from := r.base(branch, fileSet{"f": "base\n"})
			to := r.commit(from, fileSet{"f": "merged\n"})
			r.run("update-index", flag, "f")
			r.write("f", "operator\n")

			synced := r.publish(from, to)
			wantPaths(t, flag+" "+branch+" Kept", synced.Kept, "f")
			r.rollBack(synced, from, to)
			r.wantFile("f", "operator\n")
		}
	}

	t.Run("sparse path", func(t *testing.T) {
		r := newSyncRepo(t)
		from := r.base("integration", fileSet{"in/a": "base\n", "out/b": "base\n"})
		to := r.commit(from, fileSet{"out/b": "merged\n"})
		r.run("sparse-checkout", "set", "--no-cone", "/in/")

		synced := r.publish(from, to)
		wantPaths(t, "Kept", synced.Kept)
		r.wantFile("out/b", "")
		if got := r.run("ls-files", "-v", "out/b"); got != "S out/b" {
			t.Errorf("entry = %q, want it still skip-worktree", got)
		}
		r.wantStatus("")
		r.rollBack(synced, from, to)
		r.wantFile("out/b", "")
		r.wantStatus("")
	})
}

// Moving an index entry must not displace one the operator staged where the
// merge needs a file instead of a directory.
func TestIndexMoveKeepsStagedEntryBelowPath(t *testing.T) {
	t.Parallel()
	r := newSyncRepo(t)
	from := r.base("integration", fileSet{"p/a": "base\n"})
	to := r.commit(from, fileSet{"p/a": "", "p": "file\n"})
	r.write("p/a", "operator staged\n")
	r.run("add", "p/a")
	staged := r.run("ls-files", "-s")
	r.remove("p")

	synced := r.publish(from, to)
	wantPaths(t, "Kept", synced.Kept, "p", "p/a")
	if got := r.run("ls-files", "-s"); got != staged {
		t.Errorf("index = %q, want the staged entry kept: %q", got, staged)
	}
}

func TestSyncHandlesNamesGitQuotesOrExpands(t *testing.T) {
	t.Parallel()
	const accented = "caf\u00e9 [1].txt"
	r := newSyncRepo(t)
	from := r.base("main", fileSet{"caf\u00e9 1.txt": "bystander\n"})
	to := r.commit(from, fileSet{accented: "merged\n"})
	r.write("caf\u00e9 1.txt", "operator\n")

	synced := r.publish(from, to)
	wantPaths(t, "Moved", synced.Moved, accented)
	r.wantFile(accented, "merged\n")
	r.restore(synced, to)
	r.wantFile(accented, "")
	r.wantFile("caf\u00e9 1.txt", "operator\n")
}

// A merge that died before its restore leaves its version staged; the range of
// the merge is then the record.
func TestRestoreFromRangeCleansInterruptedMerge(t *testing.T) {
	t.Parallel()
	r := newSyncRepo(t)
	from := r.base("main", fileSet{"f": "base\n", "gone": "base\n"})
	to := r.commit(from, fileSet{"f": "merged\n", "gone": "", "new": "added\n"})
	r.publish(from, to)

	changed, err := r.git.ChangedPaths(from, to)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(changed, " "); got != "f gone new" {
		t.Fatalf("ChangedPaths = %q", got)
	}
	restored := r.restore(CheckoutSync{Moved: changed}, to)
	wantPaths(t, "Moved", restored.Moved, "f", "gone", "new")
	r.wantStatus("")
}

// commitSubmoduleChange turns the submodule entry sub into changes, and leaves
// sub in the checkout as a repository with an uncommitted file.
func (r syncRepo) commitSubmoduleChange(from string, changes fileSet) string {
	r.t.Helper()
	back := r.run("branch", "--show-current")
	r.run("checkout", "-q", "--detach", from)
	r.run("rm", "-q", "--cached", "sub")
	r.remove("sub")
	for path, content := range changes {
		r.write(path, content)
		r.run("add", path)
	}
	r.run("commit", "-q", "--allow-empty", "-m", "replace submodule")
	to := r.run("rev-parse", "HEAD")
	r.run("checkout", "-q", "-f", back)
	r.write("sub/operator.txt", "operator\n")
	testhelpers.MustGit(r.t, filepath.Join(r.dir, "sub"), "init", "-q")
	return to
}

// Git is not asked about the files inside a submodule, so a merge that replaces
// or drops one must look for itself.
func TestSyncKeepsFilesInReplacedSubmodule(t *testing.T) {
	t.Parallel()
	for _, branch := range []string{"main", "integration"} {
		for name, c := range map[string]struct {
			changes fileSet
			kept    []string
		}{
			"file":      {fileSet{"sub": "file\n"}, []string{"sub"}},
			"directory": {fileSet{"sub/operator.txt": "vendored\n", "sub/new": "vendored\n"}, []string{"sub/operator.txt"}},
			"nothing":   {nil, []string{"sub"}},
		} {
			t.Run(branch+"/"+name, func(t *testing.T) {
				t.Parallel()
				r := newSyncRepo(t)
				r.base("main", nil)
				r.run("update-index", "--add", "--cacheinfo", submoduleMode+","+r.run("rev-parse", "HEAD")+",sub")
				r.run("commit", "-q", "-m", "add submodule")
				from := r.run("rev-parse", "HEAD")
				r.run("update-ref", "refs/heads/integration", from)
				r.run("checkout", "-q", branch)
				entry := r.run("ls-files", "-s", "sub")
				to := r.commitSubmoduleChange(from, c.changes)

				synced := r.publish(from, to)
				for _, path := range c.kept {
					if !slices.Contains(synced.Kept, path) {
						t.Errorf("Kept = %q, want it to name %s", synced.Kept, path)
					}
				}
				r.wantFile("sub/operator.txt", "operator\n")
				r.rollBack(synced, from, to)
				r.wantFile("sub/operator.txt", "operator\n")
				if got := r.run("ls-files", "-s", "sub"); got != entry {
					t.Errorf("index after rollback = %q, want %q", got, entry)
				}
			})
		}
	}
}

// Content that cannot be inspected may be the operator's, and must not stop the
// other paths from being synced.
func TestSyncKeepsWhatItCannotInspect(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs file permissions that apply to this process")
	}
	r := newSyncRepo(t)
	from := r.base("main", nil)
	to := r.commit(from, fileSet{"p": "merged\n", "other": "merged\n"})
	r.write("p/mine", "operator\n")
	locked := filepath.Join(r.dir, "p")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0755) })

	synced := r.publish(from, to)
	wantPaths(t, "Kept", synced.Kept, "p")
	wantPaths(t, "Moved", synced.Moved, "other")
	if err := os.Chmod(locked, 0755); err != nil {
		t.Fatal(err)
	}
	r.wantFile("p/mine", "operator\n")
}

func TestSyncMovesTouchedFileWhateverTheDiffConfiguration(t *testing.T) {
	t.Parallel()
	r := newSyncRepo(t)
	from := r.base("main", fileSet{"f": "base\n"})
	to := r.commit(from, fileSet{"f": "merged\n"})
	r.run("config", "diff.autoRefreshIndex", "false")
	touched := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(r.dir, "f"), touched, touched); err != nil {
		t.Fatal(err)
	}

	synced := r.publish(from, to)
	wantPaths(t, "Moved", synced.Moved, "f")
	wantPaths(t, "Kept", synced.Kept)
}

// The checked-out branch already has the directory the merge creates in place
// of a file: nothing there is uncommitted.
func TestSyncDoesNotReportTrackedDirectory(t *testing.T) {
	t.Parallel()
	r := newSyncRepo(t)
	base := r.base("main", fileSet{"a": "file\n"})
	ahead := r.commit(base, fileSet{"a": "", "a/x": "main\n"})
	r.run("reset", "-q", "--hard", ahead)
	to := r.commit(base, fileSet{"a": "", "a/x": "merged\n"})

	synced := r.publish(base, to)
	wantPaths(t, "Kept", synced.Kept)
	wantPaths(t, "Moved", synced.Moved, "a/x")
	r.restore(synced, to)
	r.wantStatus("")
}
