package ops

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/gitenv"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// unblock returns a blocked task to the claimable state.
func (f *boundaryFixture) unblock(opts UnblockTaskOptions) {
	f.t.Helper()
	if _, err := UnblockTaskWithOptions(f.root, f.taskID, "answered", "orchestrator-1", opts); err != nil {
		f.t.Fatalf("unblock: %v", err)
	}
}

func (f *boundaryFixture) block() {
	f.t.Helper()
	if _, err := MarkBlocked(f.root, f.taskID, "question", []string{"which?"}, f.role.doer); err != nil {
		f.t.Fatal(err)
	}
}

func (f *boundaryFixture) moveIntegration(name, content string) {
	f.t.Helper()
	testhelpers.MustGit(f.t, f.root, "checkout", "integration")
	writeAndCommit(f.t, f.root, name, content, "test: integration moves")
}

func requireClaimRefused(t *testing.T, err error, want string, others ...string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("claim = %v, want a refusal naming %s", err, want)
	}
	for _, other := range others {
		if strings.Contains(err.Error(), other) {
			t.Fatalf("the refusal %q also names %s, which the ended claim covered", err, other)
		}
	}
}

// However a claim ends, its checkpoints cover what it left and nothing written
// afterwards, even to a file they declared.
func TestEndedClaimCoversOnlyWhatItLeft(t *testing.T) {
	t.Parallel()
	ends := map[string]func(f *boundaryFixture){
		"session exit": func(f *boundaryFixture) {
			if _, err := ReleaseAgentAfterExit(db.For(f.statePath), registered(f.role.doer), f.release()); err != nil {
				f.t.Fatal(err)
			}
		},
		"unregistration": (*boundaryFixture).interrupt,
		"halt": func(f *boundaryFixture) {
			if err := ReleaseClaimForHalt(db.For(f.statePath), registered(f.role.doer), f.release(), f.taskID); err != nil {
				f.t.Fatal(err)
			}
		},
		"failed validation preflight": func(f *boundaryFixture) {
			authority := registered(f.role.doer)
			if err := ReleaseValidationOwnership(f.root, f.taskID, f.role.doer, &authority); err != nil {
				f.t.Fatal(err)
			}
		},
		"block by the doer": func(f *boundaryFixture) {
			f.block()
			f.unblock(UnblockTaskOptions{})
		},
		"block by the supervisor": func(f *boundaryFixture) {
			outcome, err := BlockSupervisorTask(db.For(f.statePath), f.release().Transitions, registered(f.role.doer), f.taskID, "loop",
				SupervisorBlockExpectation{Owner: SupervisorBlockOwnerDoer, TransitionID: models.TaskTransitionID(f.task())})
			if err != nil || outcome != SupervisorBlockApplied {
				f.t.Fatalf("supervisor block = %v, %v", outcome, err)
			}
			f.unblock(UnblockTaskOptions{})
		},
		"restart loop": func(f *boundaryFixture) {
			if blocked, err := PersistExit42Restart(db.For(f.statePath), registered(f.role.doer), f.root, f.taskID, 4, 3); err != nil || !blocked {
				f.t.Fatalf("restart loop block = %v, %v", blocked, err)
			}
			f.unblock(UnblockTaskOptions{})
		},
		"recovery": func(f *boundaryFixture) {
			f.commitAll("recovery takes only a clean worktree")
			if _, err := RecoverTask(f.root, f.taskID, true, "operator"); err != nil {
				f.t.Fatal(err)
			}
		},
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newBoundaryFixture(t)
			f.claim()
			f.mustDeclare("untouched.txt", "dirty.txt", "committed.txt", sharedFile)
			f.write("committed.txt", "covered\n")
			f.write(sharedFile, "covered\n")
			f.commitAll("covered work")
			f.write("dirty.txt", "covered\n")
			end(f)

			// WHEN a declared file is first written while nobody holds the task
			f.write("untouched.txt", "nobody's\n")
			before := f.snapshot("untouched.txt", "dirty.txt")
			for attempt := 1; attempt <= 2; attempt++ {
				requireClaimRefused(t, f.tryClaim("coder-9"), "untouched.txt", "dirty.txt", "committed.txt", sharedFile)
				if after := f.snapshot("untouched.txt", "dirty.txt"); after != before {
					t.Fatalf("refused claim %d changed the worktree", attempt)
				}
				f.unblock(UnblockTaskOptions{})
			}
			// THEN the claim that finds only covered work adopts it
			if err := os.Remove(filepath.Join(f.wt, "untouched.txt")); err != nil {
				t.Fatal(err)
			}
			if err := f.tryClaim("coder-9"); err != nil {
				t.Fatalf("claim of covered work: %v", err)
			}
			if f.read("dirty.txt")+f.read("committed.txt")+f.read(sharedFile) != "covered\ncovered\ncovered\n" {
				t.Fatal("covered work was lost")
			}
		})
	}
}

// Every layer is compared: a later version hidden in the index or committed is
// no more covered than one in the file.
func TestEndedClaimComparesEveryLayer(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]func(f *boundaryFixture){
		"file": func(f *boundaryFixture) { f.write("a.txt", "nobody's\n") },
		"index": func(f *boundaryFixture) {
			f.write("a.txt", "nobody's\n")
			f.git("add", "a.txt")
			f.write("a.txt", "covered\n")
		},
		"commit": func(f *boundaryFixture) {
			f.write("a.txt", "nobody's\n")
			f.commitAll("unowned")
			f.write("a.txt", "covered\n")
		},
		"mode": func(f *boundaryFixture) {
			if err := os.Chmod(filepath.Join(f.wt, "a.txt"), 0o755); err != nil {
				f.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "mode" && runtime.GOOS == "windows" {
				t.Skip("Windows files have no executable bit")
			}
			t.Parallel()
			f := newBoundaryFixture(t)
			f.claim()
			f.mustDeclare("a.txt")
			f.write("a.txt", "covered\n")
			f.interrupt()
			edit(f)
			requireClaimRefused(t, f.tryClaim(f.role.doer), "a.txt")
		})
	}
}

// A claim that fails after adopting and rebasing the preserved work leaves it
// recognizable: the retry takes it, and still refuses an edit made in between.
func TestFailedReclaimKeepsCoveredWorkRecognizable(t *testing.T) {
	t.Parallel()
	for name, editBetween := range map[string]bool{"retry": false, "retry after an edit": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newBoundaryFixture(t)
			f.claim()
			f.mustDeclare("a.txt", sharedFile)
			f.write("a.txt", "covered\n")
			f.write(sharedFile, strings.Replace(sharedOriginal, "nine\n", "NINE\n", 1))
			f.interrupt()
			f.moveIntegration(sharedFile, strings.Replace(sharedOriginal, "one\n", "ONE\n", 1))
			f.setup("exit 7")
			if err := f.tryClaim(f.role.doer); err == nil {
				t.Fatal("the claim succeeded although its setup failed")
			}
			merged := strings.NewReplacer("one\n", "ONE\n", "nine\n", "NINE\n").Replace(sharedOriginal)
			if f.read(sharedFile) != merged {
				t.Fatalf("fixture: the failed claim did not rebase:\n%s", f.read(sharedFile))
			}
			f.setup("")
			if editBetween {
				f.write("a.txt", "nobody's\n")
				requireClaimRefused(t, f.tryClaim(f.role.doer), "a.txt", sharedFile)
				return
			}
			if err := f.tryClaim(f.role.doer); err != nil {
				t.Fatalf("retry: %v", err)
			}
		})
	}
}

// The engine's own rebase, and a repair it asked an operator to make, rewrite
// covered work without making it anybody else's.
func TestAuthorizedRewritesKeepCoveredWork(t *testing.T) {
	t.Parallel()
	prepare := func(t *testing.T) *boundaryFixture {
		f := newBoundaryFixture(t)
		f.claim()
		f.mustDeclare("a.txt", sharedFile)
		f.write(sharedFile, strings.Replace(sharedOriginal, "nine\n", "NINE\n", 1))
		f.commitAll("covered")
		f.block()
		return f
	}
	t.Run("unblock with a rebase", func(t *testing.T) {
		t.Parallel()
		f := prepare(t)
		f.moveIntegration(sharedFile, strings.Replace(sharedOriginal, "one\n", "ONE\n", 1))
		f.unblock(UnblockTaskOptions{RebaseOn: "integration"})
		if err := f.tryClaim("coder-9"); err != nil {
			t.Fatalf("claim: %v", err)
		}
	})
	t.Run("unblock with a rebase over a later edit", func(t *testing.T) {
		t.Parallel()
		f := prepare(t)
		f.moveIntegration(sharedFile, strings.Replace(sharedOriginal, "one\n", "ONE\n", 1))
		f.write("a.txt", "nobody's\n")
		f.unblock(UnblockTaskOptions{RebaseOn: "integration", AllowDirty: true})
		requireClaimRefused(t, f.tryClaim("coder-9"), "a.txt")
	})
	t.Run("conflict resolved by hand", func(t *testing.T) {
		t.Parallel()
		f := prepare(t)
		f.moveIntegration(sharedFile, strings.Replace(sharedOriginal, "nine\n", "neuf\n", 1))
		f.unblock(UnblockTaskOptions{})
		if err := f.tryClaim("coder-9"); err == nil {
			t.Fatal("the conflicting claim succeeded")
		}
		if request := f.task().RepairRequest; request == nil || request.Operation != string(preservedClaimResolveConflict) {
			t.Fatalf("repair request = %+v", request)
		}
		// WHEN the operator resolves it as asked
		if output, err := gitenv.CombinedOutput(f.wt, "rebase", "integration"); err == nil {
			t.Fatalf("fixture: no conflict: %s", output)
		}
		f.write(sharedFile, strings.Replace(sharedOriginal, "nine\n", "NEUF\n", 1))
		f.git("add", sharedFile)
		f.git("-c", "core.editor=true", "rebase", "--continue")
		f.unblock(UnblockTaskOptions{})
		// THEN the resolution is the covered work
		if err := f.tryClaim("coder-9"); err != nil {
			t.Fatalf("claim of the resolved work: %v", err)
		}
	})
}

// The takeover of a dead holder's claim is what ends it: its declared work is
// adopted, and an edit made after a takeover that failed is not.
func TestTakeoverAdoptsTheDeadHoldersCoveredWork(t *testing.T) {
	t.Parallel()
	for name, editAfterFailure := range map[string]bool{"takeover": false, "edit after a failed takeover": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newBoundaryFixture(t)
			f.claim()
			f.mustDeclare("a.txt", "b.txt")
			f.write("a.txt", "covered\n")
			if editAfterFailure {
				f.setup("exit 7")
				f.strand()
				if err := f.tryClaim("coder-9"); err == nil {
					t.Fatal("the takeover succeeded although its setup failed")
				}
				f.write("b.txt", "nobody's\n")
				requireClaimRefused(t, f.tryClaim("coder-9"), "b.txt", "a.txt")
				return
			}
			f.strand()
			if err := f.tryClaim("coder-9"); err != nil {
				t.Fatalf("takeover of covered work: %v", err)
			}
			if f.read("a.txt") != "covered\n" {
				t.Fatal("covered work was lost")
			}
		})
	}
}

// A submission that conflicts ends the claim before its session stops.
func TestConflictingSubmissionEndsTheClaim(t *testing.T) {
	t.Parallel()
	for name, editAfter := range map[string]bool{"covered work": false, "edited after the conflict": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newBoundaryFixture(t)
			f.claim()
			f.mustDeclare("a.txt", sharedFile)
			f.write(sharedFile, strings.Replace(sharedOriginal, "nine\n", "NINE\n", 1))
			f.commitAll("covered")
			f.moveIntegration(sharedFile, strings.Replace(sharedOriginal, "nine\n", "neuf\n", 1))
			if err := f.trySubmit(); err == nil || f.task().Status != models.TaskStatusIntegrationFailed {
				t.Fatalf("submit = %v, status %s", err, f.task().Status)
			}
			if editAfter {
				f.write("a.txt", "after the claim\n")
			}
			f.interrupt()
			err := f.tryClaim("coder-9")
			if !editAfter && err != nil {
				t.Fatalf("integration-fix claim: %v", err)
			}
			if editAfter {
				requireClaimRefused(t, err, "a.txt", sharedFile)
			}
		})
	}
}

// What a claim left cannot be guessed: with no record, its work is refused.
func TestUnrecordedReleaseCoversNothing(t *testing.T) {
	t.Parallel()
	f := newBoundaryFixture(t)
	f.claim()
	f.mustDeclare("a.txt")
	f.write("a.txt", "covered\n")
	bb, release := db.For(f.statePath), f.release()
	// Capturing fails while the worktree cannot be read.
	hidden := f.wt + ".hidden"
	if err := os.Rename(f.wt, hidden); err != nil {
		t.Fatal(err)
	}
	if err := UnregisterAgent(bb, registered(f.role.doer), release); err != nil {
		t.Fatalf("a failed capture prevented the release: %v", err)
	}
	if err := os.Rename(hidden, f.wt); err != nil {
		t.Fatal(err)
	}
	if released := f.task().WriteBoundary.Released; released == nil || released.Commit != "" {
		t.Fatalf("released = %+v, want a record of unknown content", released)
	}
	requireClaimRefused(t, f.tryClaim("coder-9"), "a.txt")
}
