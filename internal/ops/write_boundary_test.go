package ops

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

const (
	sharedFile     = "shared.txt"
	sharedOriginal = "one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\nnine\n"
)

// boundaryFixture drives a coding task through real claims, checkpoints and
// submissions; edits are plain file writes, as an unhooked script makes them.
type boundaryFixture struct {
	*gateLoopFixture
	wt string
}

func newBoundaryFixture(t *testing.T) *boundaryFixture {
	t.Helper()
	f := &boundaryFixture{gateLoopFixture: newGateLoopFixture(t, gateVerdictRoles[0], nil)}
	f.wt = git.New(f.root).GetWorktreePath(f.taskID)
	testhelpers.MustGit(t, f.root, "checkout", "integration")
	writeAndCommit(t, f.root, sharedFile, sharedOriginal, "test: shared file")
	return f
}

func (f *boundaryFixture) write(name, content string) {
	f.t.Helper()
	path := filepath.Join(f.wt, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *boundaryFixture) read(name string) string {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.wt, name))
	if errors.Is(err, os.ErrNotExist) {
		return "<absent>"
	}
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}

func (f *boundaryFixture) git(args ...string) string {
	f.t.Helper()
	return testhelpers.MustGit(f.t, f.wt, args...)
}

func (f *boundaryFixture) commitAll(message string) string {
	f.t.Helper()
	f.git("add", "-A")
	f.git("commit", "-m", message)
	return f.git("rev-parse", "HEAD")
}

func (f *boundaryFixture) declare(files ...string) error {
	return f.writeCheckpoint(false, files...)
}

func (f *boundaryFixture) writeCheckpoint(setAside bool, files ...string) error {
	return WriteCheckpoint(f.root, &WriteCheckpointInput{TaskID: f.taskID, AgentID: f.role.doer, Intent: "change " + strings.Join(files, ","),
		ValidationPlan: "check", TDDNotRequired: "fixture", FilesToModify: files, SetAsideDrafts: setAside})
}

func (f *boundaryFixture) mustDeclare(files ...string) {
	f.t.Helper()
	if err := f.declare(files...); err != nil {
		f.t.Fatalf("checkpoint %v: %v", files, err)
	}
}

func (f *boundaryFixture) trySubmit() error {
	f.t.Helper()
	_, err := SubmitForReview(f.root, f.taskID, f.git("rev-parse", "HEAD"), f.role.doer)
	return err
}

func (f *boundaryFixture) tryClaim(agent string) error {
	f.t.Helper()
	f.register(agent)
	_, err := ClaimTask(f.root, f.taskID, agent)
	return err
}

// register gives a doer without one a registration.
func (f *boundaryFixture) register(agent string) {
	f.t.Helper()
	if err := db.For(f.statePath).Modify(func(state *models.State) error {
		if _, ok := state.Agents[agent]; !ok {
			state.Agents[agent] = testhelpers.RegisteredTestAgent(f.role.doerRole)
		}
		return nil
	}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *boundaryFixture) release() ClaimReleasePipeline {
	f.t.Helper()
	resolver, _, err := loadResolver(f.root)
	if err != nil {
		f.t.Fatal(err)
	}
	return ClaimReleasePipeline{Transitions: BuildPipelineTransitions(resolver), Resolver: resolver}
}

// setup makes command the post-worktree command, or none.
func (f *boundaryFixture) setup(command string) {
	f.t.Helper()
	if err := db.For(f.statePath).Modify(func(state *models.State) error {
		state.Config.PostWorktreeCmd = nil
		if command != "" {
			state.Config.PostWorktreeCmd = &command
		}
		state.Agents[f.role.doer] = testhelpers.RegisteredTestAgent(f.role.doerRole)
		return nil
	}); err != nil {
		f.t.Fatal(err)
	}
}

// registered is the authority of a session testhelpers registered.
func registered(agent string) models.AgentAuthority {
	return models.AgentAuthority{ID: agent, Generation: testhelpers.TestAgentGeneration}
}

// interrupt releases the doer's claim as the supervisor does when its session
// ends, keeping the worktree.
func (f *boundaryFixture) interrupt() {
	f.t.Helper()
	if err := UnregisterAgent(db.For(f.statePath), registered(f.role.doer), f.release()); err != nil {
		f.t.Fatal(err)
	}
	f.register(f.role.doer)
}

// strand makes the doer a dead holder: its claim was never released.
func (f *boundaryFixture) strand() {
	f.t.Helper()
	expired := time.Now().UTC().Add(-time.Hour)
	if err := db.For(f.statePath).Modify(func(state *models.State) error {
		state.FindTask(f.taskID).LeaseExpires = &expired
		holder := state.Agents[f.role.doer]
		holder.Heartbeat, holder.LeaseExpires, holder.PID = expired, &expired, 0
		state.Agents[f.role.doer] = holder
		return nil
	}); err != nil {
		f.t.Fatal(err)
	}
}

// snapshot captures the three versions a worktree can hold of its content.
func (f *boundaryFixture) snapshot(files ...string) string {
	f.t.Helper()
	parts := []string{f.git("rev-parse", "HEAD"), f.git("ls-files", "-s"), f.git("status", "--porcelain=v2", "--untracked-files=all")}
	for _, file := range files {
		parts = append(parts, file+"="+f.read(file))
	}
	return strings.Join(parts, "\n")
}

// requireUncovered asserts a refusal naming exactly the uncovered paths.
func requireUncovered(t *testing.T, err error, paths ...string) {
	t.Helper()
	var refusal *PreconditionError
	if !errors.As(err, &refusal) || refusal.Details["code"] != "uncheckpointed_changes" {
		t.Fatalf("error = %v, want an uncheckpointed_changes refusal", err)
	}
	if got := strings.Join(refusal.Details["uncovered_paths"].([]string), ","); got != strings.Join(paths, ",") {
		t.Fatalf("uncovered paths = %s, want %v", got, paths)
	}
}

func (f *boundaryFixture) latest(event models.TaskEventName) models.TaskHistoryEntry {
	f.t.Helper()
	entries := historyEntries(f.task(), event)
	if len(entries) == 0 {
		f.t.Fatalf("no %s entry", event)
	}
	return entries[len(entries)-1]
}

func TestCheckpointFirstThenEditSubmits(t *testing.T) {
	t.Parallel()
	f := newBoundaryFixture(t)
	f.claim()
	f.mustDeclare("b.txt", "dir/")
	f.write("b.txt", "covered\n")
	f.write("dir/deep/c.txt", "covered by its directory\n")
	f.commitAll("covered work")
	if err := f.trySubmit(); err != nil {
		t.Fatalf("submit: %v", err)
	}
	if order := f.latest(models.TaskEventPreExecutionCheckpoint).Extra[checkpointOrderKey]; order != checkpointOrderClean {
		t.Fatalf("order = %v, want clean", order)
	}
	evidence, ok := f.latest(models.TaskEventSubmittedForReview).Extra[writeEvidenceKey].(map[string]any)
	if !ok || evidence["agent"] != f.role.doer || evidence["claimed_at"] == nil {
		t.Fatalf("submission evidence = %v, want the claim that made the change", evidence)
	}
	if boundary := f.task().WriteBoundary; boundary == nil || boundary.Agent != "" || boundary.Commit != *f.task().ReviewCommit {
		t.Fatalf("boundary after submission = %+v, want the submitted commit and no agent", boundary)
	}
}

func TestOpaqueEditBeforeCheckpointIsRefusedAndSetAside(t *testing.T) {
	t.Parallel()
	f := newBoundaryFixture(t)
	f.claim()
	f.write("draft.txt", "early draft\n")
	f.write(sharedFile, "changed\n")
	before := f.snapshot("draft.txt", sharedFile)

	// WHEN the doer declares the files after changing them
	requireUncovered(t, f.declare("draft.txt", sharedFile), "draft.txt", sharedFile)
	// THEN nothing moved, no object holds the draft and the observation is kept
	if after := f.snapshot("draft.txt", sharedFile); after != before {
		t.Fatalf("a refused checkpoint changed the worktree:\n%s\nwas\n%s", after, before)
	}
	if hash := f.git("hash-object", "draft.txt"); strings.Contains(f.git("cat-file", "--batch-all-objects", "--batch-check=%(objectname)"), hash) {
		t.Fatal("the draft entered the object store")
	}
	seen := f.task().WriteBoundary.FirstObservedChange
	if seen == nil || seen.Covered || seen.Path != "draft.txt" || seen.Source != observedAtCheckpoint {
		t.Fatalf("first observed change = %+v", seen)
	}

	// WHEN it sets them aside
	if err := f.writeCheckpoint(true, "draft.txt", sharedFile); err != nil {
		t.Fatalf("set aside: %v", err)
	}
	// THEN both versions are recoverable, the paths are restored and the order
	// is not called clean
	dirs := f.task().WriteBoundary.SetAside
	if len(dirs) != 1 {
		t.Fatalf("set-aside directories = %v, want one", dirs)
	}
	for name, want := range map[string]string{"draft.txt": "early draft\n", sharedFile: "changed\n"} {
		if data, err := os.ReadFile(filepath.Join(dirs[0], setAsideFilesDir, name)); err != nil || string(data) != want {
			t.Fatalf("set-aside %s = %q, %v", name, data, err)
		}
	}
	if f.read("draft.txt") != "<absent>" || f.read(sharedFile) != sharedOriginal || f.git("status", "--porcelain") != "" {
		t.Fatalf("worktree not restored: %s", f.git("status", "--porcelain"))
	}
	if extra := f.latest(models.TaskEventPreExecutionCheckpoint).Extra; extra[checkpointOrderKey] != checkpointOrderRecovered || extra[checkpointSetAsideKey] == nil {
		t.Fatalf("checkpoint extra = %v, want order recovered with its directory", extra)
	}
	// AND the reapplied draft submits
	f.write("draft.txt", "early draft\n")
	f.commitAll("reapplied")
	if err := f.trySubmit(); err != nil {
		t.Fatalf("submit: %v", err)
	}
}

// A checkpoint cannot authorize a change that is already there.
func TestLateDeclarationDoesNotCoverAnEarlierEdit(t *testing.T) {
	t.Parallel()
	f := newBoundaryFixture(t)
	f.claim()
	f.mustDeclare("a.txt")
	f.write("a.txt", "covered\n")
	f.write("b.txt", "undeclared\n")
	requireUncovered(t, f.declare("b.txt"), "b.txt")
	f.git("add", "a.txt")
	f.git("commit", "-m", "covered part")
	requireUncovered(t, f.trySubmit(), "b.txt")
	if err := f.writeCheckpoint(true, "b.txt"); err != nil {
		t.Fatal(err)
	}
	if f.read("a.txt") != "covered\n" {
		t.Fatal("covered work was set aside")
	}
	f.write("b.txt", "declared\n")
	f.commitAll("declared part")
	if err := f.trySubmit(); err != nil {
		t.Fatalf("submit: %v", err)
	}
}

func TestEarlierClaimsCheckpointAuthorizesNothing(t *testing.T) {
	t.Parallel()
	t.Run("rejection", func(t *testing.T) {
		t.Parallel()
		f := newBoundaryFixture(t)
		f.iterate("REJECTED", "again")
		f.claim()
		f.git("commit", "--allow-empty", "-m", "nothing changed")
		err := f.trySubmit()
		if err == nil || !strings.Contains(err.Error(), "checkpoint required for the current claim") {
			t.Fatalf("submit on the first claim's checkpoint = %v", err)
		}
		// The first claim declared change-*.txt; that does not cover this one.
		f.write("change-9.txt", "early\n")
		requireUncovered(t, f.declare("change-9.txt"), "change-9.txt")
	})
	t.Run("same agent after an interruption", func(t *testing.T) {
		t.Parallel()
		f := newBoundaryFixture(t)
		f.claim()
		f.mustDeclare("a.txt")
		f.write("a.txt", "covered\n")
		f.interrupt()
		if err := f.tryClaim(f.role.doer); err != nil {
			t.Fatalf("reclaim of covered work: %v", err)
		}
		if f.read("a.txt") != "covered\n" || f.git("status", "--porcelain") != "" {
			t.Fatal("covered work was not adopted")
		}
		if HasCurrentCheckpoint(f.task().History, f.role.doer) {
			t.Fatal("the released claim's checkpoint is still current")
		}
		f.write("a.txt", "again\n")
		requireUncovered(t, f.declare("a.txt"), "a.txt")
	})
	t.Run("replayed claim request", func(t *testing.T) {
		t.Parallel()
		f := newBoundaryFixture(t)
		opts := LifecycleRequestOptions{RequestID: "claim-once", ExpectedTransition: models.TaskTransitionID(f.task())}
		if _, err := ClaimTaskWithRequest(f.root, f.taskID, f.role.doer, nil, opts); err != nil {
			t.Fatal(err)
		}
		f.write("draft.txt", "early\n")
		boundary := *f.task().WriteBoundary
		if _, err := ClaimTaskWithRequest(f.root, f.taskID, f.role.doer, nil, opts); err != nil {
			t.Fatalf("replay: %v", err)
		}
		if after := f.task().WriteBoundary; !sameClaim(after, &boundary) {
			t.Fatal("a replayed claim moved the boundary")
		}
		requireUncovered(t, f.declare("draft.txt"), "draft.txt")
	})
}

// A claim never adopts a change nobody declared, and refusing changes nothing.
func TestClaimRefusesUncoveredDrafts(t *testing.T) {
	t.Parallel()
	cases := map[string]func(f *boundaryFixture) (claimant string){
		"interrupted before the checkpoint": func(f *boundaryFixture) string {
			f.claim()
			f.write("draft.txt", "early\n")
			f.interrupt()
			return "coder-9"
		},
		"edited after a submission was rejected": func(f *boundaryFixture) string {
			f.iterate("REJECTED", "again")
			f.write("draft.txt", "early\n")
			return f.role.doer
		},
		"committed before the checkpoint": func(f *boundaryFixture) string {
			f.claim()
			f.write("draft.txt", "early\n")
			f.commitAll("undeclared")
			f.interrupt()
			return "coder-9"
		},
		"stranded holder": func(f *boundaryFixture) string {
			f.claim()
			f.write("draft.txt", "early\n")
			f.strand()
			return "coder-9"
		},
	}
	for name, arrange := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newBoundaryFixture(t)
			claimant := arrange(f)
			before, boundary := f.snapshot("draft.txt"), *f.task().WriteBoundary
			for attempt := 1; attempt <= 2; attempt++ {
				err := f.tryClaim(claimant)
				if err == nil || !strings.Contains(err.Error(), "draft.txt") {
					t.Fatalf("claim %d = %v, want a refusal naming draft.txt", attempt, err)
				}
				task := f.task()
				if task.Status != models.TaskStatusBlocked || task.RepairRequest == nil || task.RepairRequest.Operation != string(preservedClaimUncoveredDrafts) {
					t.Fatalf("after claim %d: status=%s repair=%+v", attempt, task.Status, task.RepairRequest)
				}
				if after := f.snapshot("draft.txt"); after != before || !sameClaim(task.WriteBoundary, &boundary) {
					t.Fatalf("claim %d changed the worktree or its boundary", attempt)
				}
				if seen := task.WriteBoundary.FirstObservedChange; seen == nil || seen.Covered || seen.Source != observedAtClaim {
					t.Fatalf("first observed change = %+v", seen)
				}
				// An assignment would adopt the draft too.
				if _, err := UnblockTask(f.root, f.taskID, claimant, "assign", "orchestrator-1"); err == nil || !strings.Contains(err.Error(), "draft.txt") {
					t.Fatalf("direct assignment = %v, want a refusal naming draft.txt", err)
				}
				if _, err := UnblockTask(f.root, f.taskID, "", "try again", "orchestrator-1"); err != nil {
					t.Fatal(err)
				}
			}
			// WHEN the operator puts the expected content back
			f.git("reset", "--hard", boundary.Commit)
			f.git("clean", "-fd")
			// THEN the claim succeeds
			if err := f.tryClaim(claimant); err != nil {
				t.Fatalf("claim after the repair: %v", err)
			}
		})
	}
}

func TestDirectAssignmentNeedsItsOwnCheckpoint(t *testing.T) {
	t.Parallel()
	f := newBoundaryFixture(t)
	f.claim()
	f.mustDeclare("a.txt")
	f.write("a.txt", "covered\n")
	if _, err := MarkBlocked(f.root, f.taskID, "question", []string{"which?"}, f.role.doer); err != nil {
		t.Fatal(err)
	}
	// Neither an undeclared draft nor an edit made since the block is handed on.
	f.write("draft.txt", "nobody's\n")
	if _, err := UnblockTask(f.root, f.taskID, f.role.doer, "answered", "orchestrator-1"); err == nil || !strings.Contains(err.Error(), "draft.txt") {
		t.Fatalf("assignment with an undeclared draft = %v", err)
	}
	if err := os.Remove(filepath.Join(f.wt, "draft.txt")); err != nil {
		t.Fatal(err)
	}
	f.write("a.txt", "nobody's\n")
	if _, err := UnblockTask(f.root, f.taskID, f.role.doer, "answered", "orchestrator-1"); err == nil || !strings.Contains(err.Error(), "a.txt") {
		t.Fatalf("assignment with a later edit = %v", err)
	}
	f.write("a.txt", "covered\n")
	if _, err := UnblockTask(f.root, f.taskID, f.role.doer, "answered", "orchestrator-1"); err != nil {
		t.Fatalf("assignment of covered work to the same doer: %v", err)
	}
	if f.read("a.txt") != "covered\n" {
		t.Fatal("covered work was lost")
	}
	if HasCurrentCheckpoint(f.task().History, f.role.doer) {
		t.Fatal("the checkpoint written before the block still counts")
	}
	if boundary := f.task().WriteBoundary; boundary == nil || boundary.Agent != f.role.doer {
		t.Fatalf("boundary = %+v, want the assignment's", boundary)
	}
	f.mustDeclare("b.txt")
	f.write("a.txt", "next edit\n")
	requireUncovered(t, f.declare("a.txt"), "a.txt")
}

// Paths holding several versions, or committed ones, are never moved.
func TestAmbiguousDraftsAreRefusedUnchanged(t *testing.T) {
	t.Parallel()
	cases := map[string]func(f *boundaryFixture){
		"staged, then file restored": func(f *boundaryFixture) {
			f.write(sharedFile, "B\n")
			f.git("add", sharedFile)
			f.write(sharedFile, sharedOriginal)
		},
		"staged, then file changed again": func(f *boundaryFixture) {
			f.write(sharedFile, "B\n")
			f.git("add", sharedFile)
			f.write(sharedFile, "C\n")
		},
		"committed": func(f *boundaryFixture) {
			f.write(sharedFile, "B\n")
			f.commitAll("undeclared")
		},
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newBoundaryFixture(t)
			f.claim()
			edit(f)
			before := f.snapshot(sharedFile)
			err := f.writeCheckpoint(true, sharedFile)
			requireUncovered(t, err, sharedFile)
			if !strings.Contains(err.Error(), "mark-blocked") {
				t.Fatalf("refusal %q does not say how to escalate", err)
			}
			if f.snapshot(sharedFile) != before || len(historyEntries(f.task(), models.TaskEventPreExecutionCheckpoint)) != 0 {
				t.Fatal("a refused set-aside changed something")
			}
		})
	}
}

// With a checkpoint in the claim, the doer can undo a committed change itself.
func TestCommittedUndeclaredChangeRecovers(t *testing.T) {
	t.Parallel()
	f := newBoundaryFixture(t)
	f.claim()
	f.mustDeclare("a.txt")
	f.write(sharedFile, "undeclared\n")
	f.write("new.txt", "undeclared\n")
	early := f.commitAll("undeclared")
	err := f.trySubmit()
	requireUncovered(t, err, "new.txt", sharedFile)
	_, tree, found := strings.Cut(err.Error(), "--source=")
	if !found {
		t.Fatalf("refusal names no restore source: %v", err)
	}
	f.git("restore", "--source="+strings.Fields(tree)[0], "--staged", "--worktree", "--", sharedFile)
	f.git("rm", "--quiet", "--", "new.txt")
	f.git("commit", "-m", "undo undeclared work")
	f.mustDeclare(sharedFile)
	f.write(sharedFile, "declared\n")
	f.commitAll("declared work")
	if err := f.trySubmit(); err != nil {
		t.Fatalf("submit: %v", err)
	}
	f.git("merge-base", "--is-ancestor", early, "HEAD")
}

func TestSetAsideHandlesEveryFileKind(t *testing.T) {
	t.Parallel()
	f := newBoundaryFixture(t)
	writeAndCommit(t, f.root, "tool.sh", "#!/bin/sh\n", "test: tool")
	testhelpers.MustGit(t, f.root, "update-index", "--chmod=+x", "tool.sh")
	testhelpers.MustGit(t, f.root, "commit", "-m", "test: executable tool")
	writeAndCommit(t, f.root, "gone.txt", "original\n", "test: file to delete")
	writeAndCommit(t, f.root, "swap", "a file\n", "test: file to replace")
	f.claim()
	f.write("tool.sh", "#!/bin/sh\necho changed\n")
	for _, name := range []string{"gone.txt", "swap"} {
		if err := os.Remove(filepath.Join(f.wt, name)); err != nil {
			t.Fatal(err)
		}
	}
	f.write("swap/inner/file.txt", "a directory now\n")
	if err := os.Symlink("shared.txt", filepath.Join(f.wt, "link")); err != nil {
		t.Fatal(err)
	}
	f.write("staged.txt", "staged\n")
	f.git("add", "staged.txt")
	if err := f.writeCheckpoint(true, "a.txt"); err != nil {
		t.Fatal(err)
	}
	if status := f.git("status", "--porcelain"); status != "" {
		t.Fatalf("worktree not restored: %s", status)
	}
	if info, err := os.Stat(filepath.Join(f.wt, "tool.sh")); err != nil || info.Mode()&0o111 == 0 {
		t.Fatalf("tool.sh = %v, %v, want an executable", info, err)
	}
	files := filepath.Join(f.task().WriteBoundary.SetAside[0], setAsideFilesDir)
	if target, err := os.Readlink(filepath.Join(files, "link")); err != nil || target != "shared.txt" {
		t.Fatalf("set-aside link = %q, %v", target, err)
	}
	if data, err := os.ReadFile(filepath.Join(files, "swap/inner/file.txt")); err != nil || string(data) != "a directory now\n" {
		t.Fatalf("set-aside nested file = %q, %v", data, err)
	}
}

// Each failure keeps every version and is finished by running the command again.
func TestSetAsideFailuresAreRecoverable(t *testing.T) {
	stop := errors.New("stopped by the test")
	cases := map[string]func(f *boundaryFixture) setAsideTestHooks{
		"after the manifest": func(*boundaryFixture) setAsideTestHooks {
			return setAsideTestHooks{afterManifest: func() error { return stop }}
		},
		"after a move": func(*boundaryFixture) setAsideTestHooks {
			return setAsideTestHooks{afterMove: func(string) error { return stop }}
		},
		"before the checkpoint": func(*boundaryFixture) setAsideTestHooks {
			return setAsideTestHooks{beforeCheckpoint: func() error { return stop }}
		},
		"recreated while it moved": func(f *boundaryFixture) setAsideTestHooks {
			return setAsideTestHooks{afterMove: func(path string) error {
				f.write(path, "recreated\n")
				return nil
			}}
		},
	}
	for name, hooks := range cases {
		t.Run(name, func(t *testing.T) {
			f := newBoundaryFixture(t)
			f.claim()
			f.write("draft.txt", "early\n")
			f.write(sharedFile, "changed\n")
			testSetAsideHooks = hooks(f)
			t.Cleanup(func() { testSetAsideHooks = setAsideTestHooks{} })
			if err := f.writeCheckpoint(true, "draft.txt"); err == nil {
				t.Fatal("the interrupted set-aside succeeded")
			}
			if len(historyEntries(f.task(), models.TaskEventPreExecutionCheckpoint)) != 0 {
				t.Fatal("a checkpoint was written after a failed set-aside")
			}
			testSetAsideHooks = setAsideTestHooks{}
			if err := f.writeCheckpoint(true, "draft.txt"); err != nil {
				t.Fatalf("retry: %v", err)
			}
			if status := f.git("status", "--porcelain"); status != "" {
				t.Fatalf("worktree after the retry: %s", status)
			}
			kept := setAsideContents(t, f.task().WriteBoundary.SetAside)
			for _, want := range []string{"draft.txt=early\n", sharedFile + "=changed\n"} {
				if !kept[want] {
					t.Fatalf("lost %q; kept %v", want, kept)
				}
			}
			if name == "recreated while it moved" && !kept["draft.txt=recreated\n"] {
				t.Fatalf("lost the recreated file; kept %v", kept)
			}
			if order := f.latest(models.TaskEventPreExecutionCheckpoint).Extra[checkpointOrderKey]; order != checkpointOrderRecovered {
				t.Fatalf("order = %v, want recovered", order)
			}
		})
	}
}

// The moved file is what counts: an edit made after the comparison leaves a
// staged version the engine must not replace.
func TestSetAsideKeepsAStagedVersionWhenTheFileChangedMeanwhile(t *testing.T) {
	f := newBoundaryFixture(t)
	f.claim()
	f.write(sharedFile, "B\n")
	f.git("add", sharedFile)
	testSetAsideHooks = setAsideTestHooks{beforeMove: func(path string) error {
		f.write(path, "C\n")
		return nil
	}}
	t.Cleanup(func() { testSetAsideHooks = setAsideTestHooks{} })
	err := f.writeCheckpoint(true, sharedFile)
	if err == nil {
		t.Fatal("set-aside accepted a file that no longer matched its staged version")
	}
	if staged := f.git("show", ":"+sharedFile); staged != "B" {
		t.Fatalf("staged version = %q, want B", staged)
	}
	dirs, dirErr := setAsideDirs(f.root, f.task())
	if dirErr != nil || !setAsideContents(t, dirs)[sharedFile+"=C\n"] {
		t.Fatalf("the edited file is not in %v (%v)", dirs, dirErr)
	}
	if len(dirs) != 1 || !strings.Contains(err.Error(), dirs[0]) {
		t.Fatalf("error %q does not report %v", err, dirs)
	}
}

func setAsideContents(t *testing.T, dirs []string) map[string]bool {
	t.Helper()
	kept := map[string]bool{}
	for _, dir := range dirs {
		root := filepath.Join(dir, setAsideFilesDir)
		if err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil || info.IsDir() {
				return err
			}
			data, err := os.ReadFile(path)
			rel, _ := filepath.Rel(root, path)
			kept[rel+"="+string(data)] = true
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	return kept
}

// Integration moving under the task is not the doer's change; an extra edit to
// a file it also moved is.
func TestIntegrationMovementIsNotTheDoersChange(t *testing.T) {
	t.Parallel()
	moved := strings.Replace(sharedOriginal, "one\n", "ONE\n", 1)
	extra := strings.Replace(moved, "nine\n", "NINE\n", 1)
	arrange := func(t *testing.T) *boundaryFixture {
		f := newBoundaryFixture(t)
		f.claim()
		f.mustDeclare("a.txt")
		f.write("a.txt", "covered\n")
		f.commitAll("covered work")
		writeAndCommit(t, f.root, sharedFile, moved, "test: integration moves the shared file")
		f.git("rebase", "integration")
		if f.read(sharedFile) != moved {
			t.Fatal("fixture did not move integration under the task")
		}
		return f
	}
	t.Run("pure movement submits", func(t *testing.T) {
		t.Parallel()
		if err := arrange(t).trySubmit(); err != nil {
			t.Fatalf("submit: %v", err)
		}
	})
	for name, stage := range map[string]func(f *boundaryFixture){
		"extra edit in the worktree": func(*boundaryFixture) {},
		"extra edit in the index":    func(f *boundaryFixture) { f.git("add", sharedFile) },
		"extra edit in a commit":     func(f *boundaryFixture) { f.commitAll("extra") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := arrange(t)
			f.write(sharedFile, extra)
			stage(f)
			requireUncovered(t, f.trySubmit(), sharedFile)
			f.interrupt()
			for range 2 {
				if err := f.tryClaim("coder-9"); err == nil || !strings.Contains(err.Error(), sharedFile) {
					t.Fatalf("claim = %v, want a refusal naming %s", err, sharedFile)
				}
				if _, err := UnblockTask(f.root, f.taskID, "", "retry", "orchestrator-1"); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// Where integration conflicts with work handed over at the claim, nobody can say
// what the file should hold, so its resolution must be declared like any edit.
func TestConflictingIntegrationNeedsADeclaredResolution(t *testing.T) {
	t.Parallel()
	for name, declared := range map[string]bool{"declared": true, "undeclared": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newBoundaryFixture(t)
			f.claim()
			f.mustDeclare(sharedFile)
			f.write(sharedFile, strings.Replace(sharedOriginal, "one\n", "task\n", 1))
			f.commitAll("covered work")
			f.interrupt()
			if err := f.tryClaim(f.role.doer); err != nil {
				t.Fatal(err)
			}
			writeAndCommit(t, f.root, sharedFile, strings.Replace(sharedOriginal, "one\n", "upstream\n", 1), "test: conflicting merge")
			f.mustDeclare("a.txt")
			if declared {
				f.mustDeclare(sharedFile)
			}
			f.git("reset", "--soft", "integration")
			f.write(sharedFile, strings.Replace(sharedOriginal, "one\n", "resolved\n", 1))
			f.commitAll("resolved")

			err := f.trySubmit()

			if declared {
				if err != nil {
					t.Fatalf("submit: %v", err)
				}
				return
			}
			requireUncovered(t, err, sharedFile)
		})
	}
}

// A session whose registration was replaced can move nothing.
func TestSetAsideRefusesAReplacedSession(t *testing.T) {
	t.Parallel()
	f := newBoundaryFixture(t)
	f.claim()
	f.write("draft.txt", "draft\n")
	before := f.snapshot("draft.txt")
	stale := models.AgentAuthority{ID: f.role.doer, Generation: "replaced-generation"}

	err := WriteCheckpointWithAuthority(f.root, &WriteCheckpointInput{TaskID: f.taskID, AgentID: f.role.doer, Intent: "x",
		ValidationPlan: "check", TDDNotRequired: "fixture", FilesToModify: []string{"draft.txt"}, SetAsideDrafts: true}, stale)

	if err == nil {
		t.Fatal("a replaced session wrote a checkpoint")
	}
	if after := f.snapshot("draft.txt"); after != before {
		t.Fatalf("worktree changed:\n%s\nwas:\n%s", after, before)
	}
	if _, statErr := os.Stat(paths.New(f.root).SetAsideDir()); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("set-aside directory: %v", statErr)
	}
}

// A claim that ended while the call waited to be admitted leaves its drafts to
// whoever comes next.
func TestSetAsideRefusesAClaimLostBeforeAdmission(t *testing.T) {
	f := newBoundaryFixture(t)
	f.claim()
	f.write("draft.txt", "draft\n")
	before := f.snapshot("draft.txt")
	testSetAsideHooks = setAsideTestHooks{beforeAdmission: f.interrupt}
	t.Cleanup(func() { testSetAsideHooks = setAsideTestHooks{} })
	if err := f.writeCheckpoint(true, "draft.txt"); err == nil {
		t.Fatal("a doer without the claim set drafts aside")
	}
	if after := f.snapshot("draft.txt"); after != before {
		t.Fatalf("worktree changed:\n%s\nwas:\n%s", after, before)
	}
	if _, err := os.Stat(paths.New(f.root).SetAsideDir()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("set-aside directory: %v", err)
	}
}

// A staged directory in place of a file is removed from the index before the
// file can be put back.
func TestSetAsideRestoresAFileAStagedDirectoryReplaced(t *testing.T) {
	t.Parallel()
	f := newBoundaryFixture(t)
	f.claim()
	f.git("rm", "-q", sharedFile)
	f.write(sharedFile+"/nested.txt", "nested\n")
	f.git("add", "-A")
	if err := f.writeCheckpoint(true, "a.txt"); err != nil {
		t.Fatal(err)
	}
	if status := f.git("status", "--porcelain"); status != "" || f.read(sharedFile) != sharedOriginal {
		t.Fatalf("not restored: %s", status)
	}
	kept := setAsideContents(t, f.task().WriteBoundary.SetAside)
	if !kept[sharedFile+"/nested.txt=nested\n"] {
		t.Fatalf("drafts lost; kept %v", kept)
	}
}

// A version staged after its predecessor was moved is not the engine's to
// replace.
func TestSetAsideKeepsAVersionStagedMeanwhile(t *testing.T) {
	f := newBoundaryFixture(t)
	f.claim()
	f.write(sharedFile, "B\n")
	f.git("add", sharedFile)
	testSetAsideHooks = setAsideTestHooks{beforeRestore: func(path string) error {
		f.write(path, "C\n")
		f.git("add", path)
		return os.Remove(filepath.Join(f.wt, path))
	}}
	t.Cleanup(func() { testSetAsideHooks = setAsideTestHooks{} })
	err := f.writeCheckpoint(true, sharedFile)
	dirs, dirErr := setAsideDirs(f.root, f.task())
	if err == nil || dirErr != nil || len(dirs) != 1 || !strings.Contains(err.Error(), dirs[0]) || !strings.Contains(err.Error(), "still in the index") {
		t.Fatalf("error = %v, want one naming %v and the index (%v)", err, dirs, dirErr)
	}
	if staged := f.git("show", ":"+sharedFile); staged != "C" {
		t.Fatalf("staged version = %q, want C", staged)
	}
	if !setAsideContents(t, dirs)[sharedFile+"=B\n"] {
		t.Fatalf("the moved version is not in %v", dirs)
	}
}

// Files the setup command leaves are the claim's baseline until they change.
func TestSetupResidueIsTheBaseline(t *testing.T) {
	t.Parallel()
	f := newBoundaryFixture(t)
	f.setup("echo generated > generated.txt")
	f.claim()
	f.mustDeclare("a.txt")
	f.write("generated.txt", "edited\n")
	err := f.writeCheckpoint(true, "generated.txt")
	requireUncovered(t, err, "generated.txt")
	if f.read("generated.txt") != "edited\n" {
		t.Fatal("a file with no stored original was moved")
	}
}

// Without a baseline nothing could be checked, so the claim is refused until
// the generated files are ignored.
func TestClaimRefusesSetupOutputItCannotRecord(t *testing.T) {
	t.Parallel()
	f := newBoundaryFixture(t)
	f.setup(fmt.Sprintf("mkdir -p generated && cd generated && seq 1 %d | xargs touch", boundaryResidueLimit+1))
	err := f.tryClaim(f.role.doer)
	if err == nil || !strings.Contains(err.Error(), "info/exclude") || !strings.Contains(err.Error(), "generated/") {
		t.Fatalf("claim = %v, want a refusal naming the ignore file and an example", err)
	}
	if task := f.task(); task.AssignedTo != nil {
		t.Fatalf("the refused claim assigned the task to %s", *task.AssignedTo)
	}
	exclude := filepath.Join(f.root, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(exclude), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exclude, []byte("generated/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.tryClaim(f.role.doer); err != nil {
		t.Fatalf("claim with the output ignored: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.wt, "generated", "1")); err != nil {
		t.Fatalf("ignored output was not kept: %v", err)
	}
	f.write("early.txt", "early\n")
	requireUncovered(t, f.declare("early.txt"), "early.txt")
}

func TestIgnoredAndOutsideFilesNeedNoCheckpoint(t *testing.T) {
	t.Parallel()
	f := newBoundaryFixture(t)
	writeAndCommit(t, f.root, ".gitignore", "build/\n", "test: ignore build output")
	f.claim()
	if f.read(".gitignore") != "build/\n" {
		t.Fatal("fixture has no ignore rule")
	}
	f.write("build/out.bin", "generated\n")
	if err := os.WriteFile(filepath.Join(t.TempDir(), "scratch.txt"), []byte("notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.mustDeclare("a.txt")
	if order := f.latest(models.TaskEventPreExecutionCheckpoint).Extra[checkpointOrderKey]; order != checkpointOrderClean {
		t.Fatalf("order = %v, want clean", order)
	}
}

func TestClaimEvidenceStaysWithItsClaim(t *testing.T) {
	t.Parallel()
	f := newBoundaryFixture(t)
	f.claim()
	f.write("draft.txt", "early\n")
	if err := f.writeCheckpoint(true, "draft.txt"); err != nil {
		t.Fatal(err)
	}
	first := f.task().WriteBoundary
	f.interrupt()
	if err := f.tryClaim("coder-9"); err != nil {
		t.Fatal(err)
	}
	evidence, _ := f.latest(models.TaskEventClaimed).Extra[writeEvidenceKey].(map[string]any)
	if evidence["agent"] != f.role.doer || evidence["set_aside"] == nil || evidence["first_observed_change"] == nil {
		t.Fatalf("evidence on the next claim = %v, want the first claim's", evidence)
	}
	if next := f.task().WriteBoundary; next.Agent != "coder-9" || next.FirstObservedChange != nil || len(next.SetAside) != 0 || sameClaim(next, first) {
		t.Fatalf("next boundary = %+v, want a fresh one", next)
	}
}

// The first change the engine saw stays on record with the checkpoint then in
// force, whatever becomes of it.
func TestFirstObservedChangeSurvivesItsReversal(t *testing.T) {
	t.Parallel()
	submitted := func(f *boundaryFixture) map[string]any {
		f.t.Helper()
		if err := f.trySubmit(); err != nil {
			f.t.Fatalf("submit: %v", err)
		}
		evidence, _ := f.latest(models.TaskEventSubmittedForReview).Extra[writeEvidenceKey].(map[string]any)
		return evidence
	}
	requireFirst := func(t *testing.T, evidence map[string]any, path, source string, checkpoint models.TaskHistoryEntry) {
		t.Helper()
		seen, _ := evidence["first_observed_change"].(map[string]any)
		at, _ := seen["checkpoint"].(time.Time)
		if seen["path"] != path || seen["source"] != source || seen["covered"] != true || !at.Equal(checkpoint.Time) {
			t.Fatalf("first observed change = %v, want covered %s seen by %s under the checkpoint of %s", seen, path, source, checkpoint.Time)
		}
		if evidence["first_undeclared_change"] != nil {
			t.Fatalf("covered work recorded as undeclared: %v", evidence)
		}
	}
	t.Run("seen by the next checkpoint", func(t *testing.T) {
		t.Parallel()
		f := newBoundaryFixture(t)
		f.claim()
		f.mustDeclare("a.txt")
		first := f.latest(models.TaskEventPreExecutionCheckpoint)
		f.write("a.txt", "covered\n")
		f.mustDeclare("b.txt")
		if err := os.Remove(filepath.Join(f.wt, "a.txt")); err != nil {
			t.Fatal(err)
		}
		f.write("b.txt", "covered\n")
		f.commitAll("b only")
		requireFirst(t, submitted(f), "a.txt", observedAtCheckpoint, first)
	})
	t.Run("seen by a submission that failed later", func(t *testing.T) {
		t.Parallel()
		f := newBoundaryFixture(t)
		f.claim()
		f.mustDeclare("a.txt", "b.txt")
		checkpoint := f.latest(models.TaskEventPreExecutionCheckpoint)
		f.write("a.txt", "covered\n")
		f.commitAll("a")
		f.write("a.txt", "uncommitted\n")
		if _, err := CheckSubmission(f.root, CheckSubmissionInput{TaskID: f.taskID, AgentID: f.role.doer}); err != nil {
			t.Logf("check-submission: %v", err)
		}
		if f.task().WriteBoundary.FirstObservedChange != nil {
			t.Fatal("check-submission recorded an observation")
		}
		if err := f.trySubmit(); err == nil {
			t.Fatal("a dirty worktree was submitted")
		}
		f.git("reset", "--hard", "HEAD~1")
		f.write("b.txt", "covered\n")
		f.commitAll("b only")
		requireFirst(t, submitted(f), "a.txt", observedAtSubmission, checkpoint)
	})
	t.Run("an undeclared change later is still told apart", func(t *testing.T) {
		t.Parallel()
		f := newBoundaryFixture(t)
		f.claim()
		f.mustDeclare("a.txt")
		f.write("a.txt", "covered\n")
		f.mustDeclare("a.txt")
		f.write("b.txt", "undeclared\n")
		if err := f.writeCheckpoint(true, "b.txt"); err != nil {
			t.Fatal(err)
		}
		boundary := f.task().WriteBoundary
		if boundary.FirstObservedChange.Path != "a.txt" || boundary.FirstUndeclaredChange == nil || boundary.FirstUndeclaredChange.Path != "b.txt" {
			t.Fatalf("evidence = %+v, %+v", boundary.FirstObservedChange, boundary.FirstUndeclaredChange)
		}
		if order := f.latest(models.TaskEventPreExecutionCheckpoint).Extra[checkpointOrderKey]; order != checkpointOrderRecovered {
			t.Fatalf("order = %v, want recovered", order)
		}
	})
}

func TestDeclarationCovers(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		declared, file string
		want           bool
	}{
		{"a/b.go", "a/b.go", true},
		{"./a/b.go", "a/b.go", true},
		{"a", "a/b.go", true},
		{"a/", "a/b/c.go", true},
		{"a/**", "a/b/c.go", true},
		{"a/*.go", "a/b.go", true},
		{"a/*.go", "a/b/c.go", false},
		{"a/b.go", "a/b.go.bak", false},
		{"ab", "a/b.go", false},
		{"/repo/.worktrees/task-1/a/b.go", "a/b.go", true},
		{".worktrees/task-1/a/b.go", "a/b.go", true},
		{".worktrees/task-2/a/b.go", "a/b.go", false},
		{".", "a/b.go", false},
		{"**", "a/b.go", false},
		{"..", "a/b.go", false},
		{"", "a/b.go", false},
		{"/a/b.go", "a/b.go", false},
	} {
		if got := declarationCovers(tc.declared, "task-1", tc.file); got != tc.want {
			t.Errorf("declarationCovers(%q, %q) = %v, want %v", tc.declared, tc.file, got, tc.want)
		}
	}
}
