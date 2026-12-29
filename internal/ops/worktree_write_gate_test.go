package ops

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/shellwrite"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// native is an edit tool's write to a worktree file.
func (f *boundaryFixture) native(agent, file string) string {
	f.t.Helper()
	return f.nativeAs(registered(agent), file)
}

func (f *boundaryFixture) shell(agent, command string) string {
	f.t.Helper()
	return f.shellAs(registered(agent), command)
}

// registered is the authority of a session testhelpers registered.
func registered(agent string) models.AgentAuthority {
	return models.AgentAuthority{ID: agent, Generation: testhelpers.TestAgentGeneration}
}

func (f *boundaryFixture) nativeAs(session models.AgentAuthority, file string) string {
	f.t.Helper()
	path := filepath.Join(f.wt, file)
	return CheckWorktreeWrite(f.root, WorktreeWriteAttempt{Authority: session, Tool: "Edit", Writes: []shellwrite.Write{{Path: path}, {Path: path, Follows: true}}})
}

func (f *boundaryFixture) shellAs(session models.AgentAuthority, command string) string {
	f.t.Helper()
	return CheckWorktreeWrite(f.root, WorktreeWriteAttempt{Authority: session, Tool: "Bash", Writes: shellwrite.Recognize(command, f.wt, func(string) string { return "" })})
}

func requireRefused(t *testing.T, what, reason, want string) {
	t.Helper()
	if !strings.Contains(reason, want) {
		t.Fatalf("%s: reason = %q, want a refusal containing %q", what, reason, want)
	}
}

func requireAllowed(t *testing.T, what, reason string) {
	t.Helper()
	if reason != "" {
		t.Fatalf("%s was refused: %s", what, reason)
	}
}

const noCheckpoint = "has no checkpoint yet"

// Every way a claim begins needs its own checkpoint before the first write, by
// an edit tool or by a recognized shell command.
func TestWriteGateAcrossClaims(t *testing.T) {
	t.Parallel()
	doer := gateVerdictRoles[0].doer
	cases := map[string]func(f *boundaryFixture) (agent string){
		"fresh claim": func(f *boundaryFixture) string { f.claim(); return doer },
		"rejection": func(f *boundaryFixture) string {
			f.iterate("REJECTED", "again")
			f.claim()
			return doer
		},
		"interruption, then the same agent": func(f *boundaryFixture) string {
			f.claim()
			f.mustDeclare("a.txt")
			f.interrupt()
			f.claim()
			return doer
		},
		"interruption, then another agent": func(f *boundaryFixture) string {
			f.claim()
			f.mustDeclare("a.txt")
			f.interrupt()
			if err := f.tryClaim("coder-9"); err != nil {
				f.t.Fatal(err)
			}
			return "coder-9"
		},
		"failed reclaim, then a retry": func(f *boundaryFixture) string {
			f.iterate("REJECTED", "again")
			failing := "exit 7"
			setup := func(command *string) {
				if err := db.For(f.statePath).Modify(func(state *models.State) error {
					state.Config.PostWorktreeCmd = command
					state.Agents[doer] = testhelpers.RegisteredTestAgent(f.role.doerRole)
					return nil
				}); err != nil {
					f.t.Fatal(err)
				}
			}
			setup(&failing)
			if err := f.tryClaim(doer); err == nil {
				f.t.Fatal("the claim succeeded although its setup failed")
			}
			setup(nil)
			f.claim()
			return doer
		},
		"direct assignment": func(f *boundaryFixture) string {
			f.claim()
			f.mustDeclare("a.txt")
			if _, err := MarkBlocked(f.root, f.taskID, "question", []string{"which?"}, doer); err != nil {
				f.t.Fatal(err)
			}
			if _, err := UnblockTask(f.root, f.taskID, doer, "answered", "orchestrator-1"); err != nil {
				f.t.Fatal(err)
			}
			return doer
		},
		"attempt rollover": func(f *boundaryFixture) string {
			f.iterate("REJECTED", "again")
			if _, err := TransitionToNewAttempt(f.root, f.taskID, "limits exhausted"); err != nil {
				f.t.Fatal(err)
			}
			f.claim()
			return doer
		},
	}
	for name, arrange := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newBoundaryFixture(t)
			agent := arrange(f)
			requireRefused(t, "edit", f.native(agent, "a.txt"), noCheckpoint)
			requireRefused(t, "shell write", f.shell(agent, "echo x > a.txt"), noCheckpoint)
			requireRefused(t, "rebase", f.shell(agent, "git rebase integration"), noCheckpoint)
			// Reading and preparing outside the worktree stay open.
			requireAllowed(t, "read", f.shell(agent, "cat shared.txt | grep one; git status; git diff"))
			requireAllowed(t, "scratch", f.shell(agent, "cat > /tmp/notes.md <<'E'\nplan\nE"))
			requireAllowed(t, "abort", f.shell(agent, "git rebase --abort"))

			if err := WriteCheckpoint(f.root, &WriteCheckpointInput{TaskID: f.taskID, AgentID: agent, Intent: "x", ValidationPlan: "y", FilesToModify: []string{"a.txt", "pkg/deep/b.txt"}}); err != nil {
				t.Fatal(err)
			}
			requireAllowed(t, "declared edit", f.native(agent, "a.txt"))
			requireAllowed(t, "declared shell write", f.shell(agent, "mkdir -p pkg/deep && echo x > pkg/deep/b.txt"))
			requireAllowed(t, "rebase", f.shell(agent, "git rebase integration"))
			requireRefused(t, "undeclared edit", f.native(agent, sharedFile), "declares it")
			requireRefused(t, "undeclared shell write", f.shell(agent, "sed -i s/one/two/ shared.txt"), "never widens")
			seen := f.task().WriteBoundary.FirstAllowedAttempt
			if seen == nil || seen.Path != "a.txt" || seen.Source != "Edit" || !seen.Covered || seen.Checkpoint == nil {
				t.Fatalf("first allowed attempt = %+v, want the first edit", seen)
			}
			if f.task().WriteBoundary.FirstObservedChange != nil {
				t.Fatal("an allowed attempt that wrote nothing was recorded as a change")
			}
		})
	}
}

func TestWriteGateJudgesOnlyDoersOfTheirOwnTask(t *testing.T) {
	t.Parallel()
	f := newBoundaryFixture(t)
	f.claim()
	f.mustDeclare("a.txt")
	f.register("coder-9")
	requireRefused(t, "another doer", f.native("coder-9", "a.txt"), "do not currently hold")
	requireAllowed(t, "a reviewer", f.native(f.role.reviewer, "a.txt"))
	requireAllowed(t, "the orchestrator", f.native("orchestrator-1", "a.txt"))
	f.commitAllowEmpty()
	if err := f.trySubmit(); err != nil {
		t.Fatal(err)
	}
	requireRefused(t, "after the submission", f.native(f.role.doer, "a.txt"), "do not currently hold")
}

func (f *boundaryFixture) commitAllowEmpty() {
	f.t.Helper()
	f.git("commit", "--allow-empty", "-m", "nothing")
}

func TestWriteGateIgnoredFilesAndLinks(t *testing.T) {
	t.Parallel()
	f := newBoundaryFixture(t)
	writeAndCommit(t, f.root, ".gitignore", "build/\nout\n", "test: ignore build output")
	f.claim()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(f.wt, "out")); err != nil {
		t.Fatal(err)
	}
	requireAllowed(t, "ignored output", f.shell(f.role.doer, "mkdir -p build && echo x > build/log.txt"))
	requireAllowed(t, "a file behind a link out of the worktree", f.native(f.role.doer, "out/file.txt"))
	requireRefused(t, "tracked file", f.native(f.role.doer, sharedFile), noCheckpoint)
	// A path reached through a link into the worktree is still in it.
	alias := filepath.Join(outside, "alias")
	if err := os.Symlink(f.wt, alias); err != nil {
		t.Fatal(err)
	}
	requireRefused(t, "aliased path", f.shell(f.role.doer, "echo x > "+filepath.ToSlash(filepath.Join(alias, "a.txt"))), noCheckpoint)
}

func TestWriteGateRefusesWhenStateCannotBeRead(t *testing.T) {
	t.Parallel()
	f := newBoundaryFixture(t)
	f.claim()
	f.mustDeclare("a.txt")
	if err := os.WriteFile(f.statePath, []byte("tasks: ["), 0o644); err != nil {
		t.Fatal(err)
	}
	requireRefused(t, "write", f.native(f.role.doer, "a.txt"), "state cannot be read")
	requireAllowed(t, "read", f.shell(f.role.doer, "cat a.txt"))
}

// The refusal of an undeclared commit names commands; the gate lets exactly
// those through.
func TestWriteGateAllowsTheDocumentedRestore(t *testing.T) {
	t.Parallel()
	f := newBoundaryFixture(t)
	f.claim()
	f.mustDeclare("a.txt")
	f.write(sharedFile, "undeclared\n")
	f.write("new.txt", "undeclared\n")
	undeclared := f.commitAll("undeclared")
	doer, boundary := f.role.doer, f.task().WriteBoundary.Commit
	requireAllowed(t, "restore from the boundary", f.shell(doer, "git restore --source="+boundary+" --staged --worktree -- "+sharedFile))
	requireAllowed(t, "removal of an added file", f.shell(doer, "git rm -- new.txt"))
	requireRefused(t, "restore of the undeclared version", f.shell(doer, "git restore --source="+undeclared+" -- "+sharedFile), "declares it")
	requireRefused(t, "restore from a named ref", f.shell(doer, "git restore --source=HEAD~1 -- "+sharedFile), "declares it")
	requireRefused(t, "removal of an original file", f.shell(doer, "git rm -- "+sharedFile), "declares it")
}

// The hook's record must not wait for the state lock.
func TestWriteGateDoesNotWaitToRecord(t *testing.T) {
	t.Parallel()
	f := newBoundaryFixture(t)
	f.claim()
	f.mustDeclare("a.txt")
	held, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- db.New(f.statePath).Modify(func(*models.State) error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	started := time.Now()
	requireAllowed(t, "declared edit", f.native(f.role.doer, "a.txt"))
	if waited := time.Since(started); waited > 5*firstAttemptLockTimeout {
		t.Errorf("the gate waited %s for the state lock", waited)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// An agent ID outlives its sessions: only the current registration may write,
// whoever holds the claim and whatever it declared.
func TestWriteGateRefusesAReplacedSession(t *testing.T) {
	t.Parallel()
	f := newBoundaryFixture(t)
	f.claim()
	f.mustDeclare("a.txt")
	for name, session := range map[string]models.AgentAuthority{
		"replaced": {ID: f.role.doer, Generation: "replaced-generation"},
		"unnamed":  {ID: f.role.doer},
	} {
		for tool, reason := range map[string]string{
			"edit": f.nativeAs(session, "a.txt"), "shell": f.shellAs(session, "echo x > a.txt"),
		} {
			requireRefused(t, name+" "+tool, reason, "no longer the current registration")
			if strings.Contains(reason, "generation") {
				t.Errorf("%s %s: the refusal names a generation", name, tool)
			}
		}
	}
	if seen := f.task().WriteBoundary.FirstAllowedAttempt; seen != nil {
		t.Fatalf("a refused session recorded %+v", seen)
	}
	requireAllowed(t, "the current session's edit", f.native(f.role.doer, "a.txt"))
	requireAllowed(t, "the current session's shell write", f.shell(f.role.doer, "echo x > a.txt"))
}

// The recorded attempt belongs to the session that passed the check.
func TestFirstAttemptNeedsTheCurrentSession(t *testing.T) {
	t.Parallel()
	f := newBoundaryFixture(t)
	f.claim()
	f.mustDeclare("a.txt")
	bb := db.For(f.statePath)
	snapshot, err := bb.ReadSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	write := taskWrite{taskID: f.taskID, rel: "a.txt"}
	recordFirstAttempt(bb, snapshot, WorktreeWriteAttempt{Authority: models.AgentAuthority{ID: f.role.doer, Generation: "replaced-generation"}, Tool: "Edit"}, write)
	if seen := f.task().WriteBoundary.FirstAllowedAttempt; seen != nil {
		t.Fatalf("a replaced session recorded %+v", seen)
	}
	recordFirstAttempt(bb, snapshot, WorktreeWriteAttempt{Authority: registered(f.role.doer), Tool: "Edit"}, write)
	if f.task().WriteBoundary.FirstAllowedAttempt == nil {
		t.Fatal("the current session's attempt was not recorded")
	}
}

// A target the command names is judged by itself: declaring one file opens
// neither its directory nor what a link or a git command reaches.
func TestWriteGateKeepsNamedTargetsInScope(t *testing.T) {
	t.Parallel()
	f := newBoundaryFixture(t)
	writeAndCommit(t, f.root, "pkg/a.txt", "a\n", "test: declared file")
	writeAndCommit(t, f.root, "pkg/b.txt", "b\n", "test: its sibling")
	f.claim()
	f.mustDeclare("pkg/a.txt", "new/deep/c.txt")
	scratch := filepath.ToSlash(t.TempDir())
	for link, target := range map[string]string{"tracked": "pkg/b.txt", "declared": "pkg/a.txt", "dangling": "pkg/new.txt"} {
		if err := os.Symlink(filepath.Join(f.wt, target), filepath.Join(scratch, link)); err != nil {
			t.Fatal(err)
		}
	}
	doer := f.role.doer
	for _, command := range []string{
		"rm -rf pkg", "mv pkg /tmp/pkg", "mv pkg/b.txt /tmp/b.txt", "cp /tmp/x pkg/b.txt",
		"git checkout -- pkg", "git checkout HEAD~1 -- pkg/b.txt", "git checkout HEAD -- .",
		"git clean -fd pkg", "git stash push -- pkg/b.txt", "git restore :/", "patch pkg/b.txt < /tmp/x.diff",
		"echo x > " + scratch + "/tracked", "echo x | tee " + scratch + "/dangling", "cp /tmp/x " + scratch + "/tracked",
	} {
		requireRefused(t, command, f.shell(doer, command), "declares it")
	}
	for _, command := range []string{
		"mkdir -p new/deep", "mkdir pkg", "rm pkg/a.txt", "git checkout -- pkg/a.txt", "patch pkg/a.txt < /tmp/x.diff",
		"echo x > " + scratch + "/declared", "rm " + scratch + "/tracked", "git checkout -b task/other", "patch -p1 < /tmp/x.diff",
	} {
		requireAllowed(t, command, f.shell(doer, command))
	}
	// An undeclared file may be put back from an index that still holds it.
	requireAllowed(t, "restore of the staged original", f.shell(doer, "git checkout pkg/a.txt pkg/b.txt"))
	f.write("pkg/b.txt", "staged\n")
	f.git("add", "pkg/b.txt")
	requireRefused(t, "restore of another staged version", f.shell(doer, "git checkout pkg/a.txt pkg/b.txt"), "declares it")
	// With --staged, git restores from HEAD, whatever the index holds.
	requireAllowed(t, "restore of both layers from a clean HEAD", f.shell(doer, "git restore --staged --worktree -- pkg/b.txt"))
	// A missing tracked file is still the file it names, not a branch.
	if err := os.Remove(filepath.Join(f.wt, "pkg", "b.txt")); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"git checkout pkg/b.txt", "git checkout pkg/b.txt pkg/a.txt", "git checkout -f pkg/b.txt", "git checkout 'pkg/*.txt'"} {
		requireRefused(t, command+" of another staged version", f.shell(doer, command), "declares it")
	}
	requireAllowed(t, "a missing file from HEAD", f.shell(doer, "git checkout HEAD pkg/b.txt"))
	f.git("reset", "-q", "--", "pkg/b.txt")
	requireAllowed(t, "a missing file from its original", f.shell(doer, "git checkout pkg/b.txt"))
	f.git("checkout", "--", "pkg/b.txt")
	f.git("branch", "elsewhere")
	requireAllowed(t, "a branch switch", f.shell(doer, "git checkout elsewhere"))
	requireRefused(t, "an undeclared file of a branch", f.shell(doer, "git checkout elsewhere pkg/b.txt"), "declares it")
	requireAllowed(t, "a declared file of a branch", f.shell(doer, "git checkout elsewhere pkg/a.txt"))
	// An undeclared commit makes HEAD the wrong source and the index the right one.
	original := f.git("rev-parse", "HEAD:pkg/b.txt")
	f.write("pkg/b.txt", "undeclared\n")
	f.git("commit", "-q", "-am", "undeclared")
	f.git("update-index", "--cacheinfo", "100644", original, "pkg/b.txt")
	for _, command := range []string{"git restore --staged --worktree -- pkg/b.txt", "git restore -SW pkg/b.txt", "git checkout HEAD -- pkg/b.txt", "git restore -SWs elsewhere pkg/b.txt"} {
		requireRefused(t, command+" of the undeclared commit", f.shell(doer, command), "declares it")
	}
	requireAllowed(t, "restore from the staged original", f.shell(doer, "git restore -- pkg/b.txt"))
	// A quoted pattern is git's to expand: that no file has its name proves nothing.
	patterns := []string{"'pkg/*.txt'", "'pkg/?.txt'", "'pkg/[ab].txt'"}
	if runtime.GOOS != "windows" { // where a backslash separates directories, so this names pkg/b.txt
		patterns = append(patterns, `'pkg/\b.txt'`)
	}
	for _, pattern := range patterns {
		for _, command := range []string{"git restore -SW -- ", "git restore -- ", "git rm -- ", "git checkout HEAD -- "} {
			requireRefused(t, command+pattern, f.shell(doer, command+pattern), "declares it")
		}
	}
	f.write("pkg/added.txt", "undeclared\n")
	f.git("add", "pkg/added.txt")
	for _, command := range []string{"git restore -SW -- pkg/added.txt", "git rm -f -- pkg/added.txt"} {
		requireAllowed(t, command+" of a file the claim did not start with", f.shell(doer, command))
	}
	f.git("rm", "-q", "-f", "pkg/added.txt")
	// An edit tool may write through a link in the worktree or replace it.
	if err := os.Symlink("b.txt", filepath.Join(f.wt, "pkg", "link.txt")); err != nil {
		t.Fatal(err)
	}
	f.git("rm", "-f", "--cached", "pkg/b.txt")
	requireRefused(t, "edit through a link", f.native(doer, "pkg/link.txt"), "declares it")
}
