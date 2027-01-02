//go:build !windows

package ops

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// The runtime-input fixture redirects the key path and these tests set the
// heal's publish hook, so none of them runs in parallel.

func TestOrdinaryCommandExitUsesProcessOutcome(t *testing.T) {
	for _, tc := range []struct {
		name, command string
		inconclusive  bool
	}{
		// A child shell keeps 126 and 127 where sh maps them to 1 under set -e.
		{"missing tool", "sh -c ./missing-acceptance-tool", true},
		{"nonexecutable tool", "sh -c ./non-executable-tool", true},
		{"signal-style status", "exit 143", true},
		{"signal", "kill -TERM $$", true},
		{"failing test", "exit 7", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "non-executable-tool"), []byte("exit 0\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := executeAcceptanceCommands("task", root, []string{tc.command}, 0)
			var failure *acceptanceCommandFailure
			if !errors.As(err, &failure) || failure.inconclusive != tc.inconclusive {
				t.Fatalf("failure = %+v (%v), want inconclusive %v", failure, err, tc.inconclusive)
			}
		})
	}
}

// replaceSpentAcceptanceRun makes the run on the original w03 input execute
// command before its assertions. A run on a fresh input goes straight to them.
func replaceSpentAcceptanceRun(t *testing.T, f *runtimeInputFixture, command string) {
	t.Helper()
	wt := git.New(f.root).GetWorktreePath(f.taskID)
	if err := os.WriteFile(filepath.Join(wt, "non-executable-tool"), []byte("exit 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(wt, "boundary_test.sh")
	content, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	setup, assertions, ok := strings.Cut(string(content), "printf 'PASS identity assertion")
	if !ok {
		t.Fatal("fixture is missing its acceptance assertions")
	}
	body := setup + fmt.Sprintf("if [ \"$W03_FIXTURE\" != fixture-fresh ]; then %s; fi\n", command) +
		"printf 'PASS identity assertion" + assertions
	if err := os.WriteFile(script, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	testhelpers.MustGit(t, wt, "add", ".")
	testhelpers.MustGit(t, wt, "commit", "-m", "test: change the run on the spent input")
}

func failHealPublication(t *testing.T, before func(*db.Blackboard)) {
	t.Helper()
	t.Cleanup(func() { orphanHealPublishTestHook = nil })
	orphanHealPublishTestHook = func(bb *db.Blackboard, _ func() error) error {
		orphanHealPublishTestHook = nil
		if before != nil {
			before(bb)
		}
		return errors.New("state write failed")
	}
}

// requireHealWaitsForFreshInputs repeats the heal on the spent input, which
// must launch nothing and blame nobody, then heals on a fresh one.
func requireHealWaitsForFreshInputs(t *testing.T, f *runtimeInputFixture, head string) {
	t.Helper()
	g := git.New(f.root)
	waiting := f.state(t)
	runs := len(f.runs(t))
	for range 2 {
		outcome, err := healStrictTask(f)
		var fenced *OrphanedBaseHealFencedError
		if outcome != OrphanedBaseHealNotApplicable || !errors.As(err, &fenced) || !strings.Contains(fenced.RecoveryHint, "fresh inputs") {
			t.Fatalf("heal on the spent input = %s, %v; want a fence asking for fresh inputs", outcome, err)
		}
		state := f.state(t)
		before, task := waiting.FindTask(f.taskID), state.FindTask(f.taskID)
		if sameOrphanHealBoundary(before, task) != nil || len(task.IntegrationFailure) != 0 ||
			!reflect.DeepEqual(pendingOrphanedBaseHeal(before), pendingOrphanedBaseHeal(task)) ||
			!reflect.DeepEqual(waiting.RuntimeInputs, state.RuntimeInputs) {
			t.Fatalf("the wait changed the pending heal or the input ledger: %+v", task)
		}
		if got, err := g.GetWorktreeHEAD(f.taskID); err != nil || got != head || len(f.runs(t)) != runs {
			t.Fatalf("the wait moved the worktree or ran the command: HEAD %s, %v", got, err)
		}
	}
	f.record(t, "w03", "W03_FIXTURE=fixture-fresh\n", f.taskID)
	outcome, err := healStrictTask(f)
	task := f.state(t).FindTask(f.taskID)
	if err != nil || outcome != OrphanedBaseHealed || task.AcceptanceReceipt == nil || pendingOrphanedBaseHeal(task) != nil || len(f.runs(t)) != runs+1 {
		t.Fatalf("heal on a fresh input = %s, %v; want healed by one more run", outcome, err)
	}
}

// A run that proved nothing must not blame the candidate, nor launch again on
// the input it spent.
func TestHealOrphanedReviewBaseKeepsARepairThatSpentItsInputWithoutAVerdict(t *testing.T) {
	for _, tc := range []struct{ name, command string }{
		{"missing tool", "sh -c ./missing-acceptance-tool"},
		{"nonexecutable tool", "sh -c ./non-executable-tool"},
		{"timeout", "sleep 60"},
		{"failed publication", ":"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setupRuntimeInputScenario(t, 0)
			replaceSpentAcceptanceRun(t, f, tc.command)
			if tc.name == "failed publication" {
				failHealPublication(t, nil)
			}
			_, oldHead := orphanStrictTask(t, f)

			outcome, err := healStrictTask(f)
			task := f.state(t).FindTask(f.taskID)
			var fenced *OrphanedBaseHealFencedError
			if outcome != OrphanedBaseHealNotApplicable || !errors.As(err, &fenced) || fenced.Err == nil ||
				strings.Contains(err.Error(), runtimeInputSecret) || strings.Contains(err.Error(), updateReviewCommitOperation) {
				t.Fatalf("heal = %s, %v; want a masked fence", outcome, err)
			}
			if task.Status != models.TaskStatusReadyForReview || len(task.IntegrationFailure) != 0 || pendingOrphanedBaseHeal(task) == nil ||
				f.instance(t, "w03").State != models.RuntimeInputConsumed || len(f.runs(t)) != 1 {
				t.Fatalf("the inconclusive run settled the repair: task %s, %v", task.Status, task.IntegrationFailure)
			}
			if head, err := git.New(f.root).GetWorktreeHEAD(f.taskID); err != nil || head != oldHead {
				t.Fatalf("worktree HEAD %s, %v; want the submitted %s restored", head, err, oldHead)
			}
			requireHealWaitsForFreshInputs(t, f, oldHead)
		})
	}
}

// A failing test, or a batch the candidate spoiled itself, is a verdict.
func TestHealOrphanedReviewBaseRoutesAVerdictThatSpentItsInput(t *testing.T) {
	for _, tc := range []struct{ name, command, want string }{
		{"failing test", "exit 7", "command failed (exit 7)"},
		{"changed worktree", "printf changed >> non-executable-tool", "worktree"},
		{"output over the limit", "head -c 2000000 /dev/zero | tr '\\0' x", "exceeds 1 MiB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setupRuntimeInputScenario(t, 0)
			replaceSpentAcceptanceRun(t, f, tc.command)
			_, oldHead := orphanStrictTask(t, f)
			outcome, err := healStrictTask(f)
			task := f.state(t).FindTask(f.taskID)
			detail, _ := task.IntegrationFailure["detail"].(string)
			if err != nil || outcome != OrphanedBaseHealIntegrationFailed || !strings.Contains(detail, tc.want) || f.instance(t, "w03").State != models.RuntimeInputConsumed {
				t.Fatalf("heal = %s, %v, detail %q; want integration_failed naming %q", outcome, err, detail, tc.want)
			}
			if head, err := git.New(f.root).GetWorktreeHEAD(f.taskID); err != nil || head != oldHead {
				t.Fatalf("worktree HEAD %s, %v; want the submitted %s restored", head, err, oldHead)
			}
		})
	}
}

// A halt can forbid the restore, which leaves the replay in place. The spent
// input is remembered whether the replay is then finished or, once integration
// dropped its target, undone.
func TestHealOrphanedReviewBaseRemembersASpentInputAcrossAHalt(t *testing.T) {
	for _, rolledBack := range []bool{false, true} {
		t.Run(map[bool]string{false: "target kept", true: "target rolled back"}[rolledBack], func(t *testing.T) {
			f := setupRuntimeInputScenario(t, 0)
			g := git.New(f.root)
			_, oldHead := orphanStrictTask(t, f)
			setMode := func(bb *db.Blackboard, mode models.SystemMode) {
				if err := bb.Modify(func(s *models.State) error { s.Config.Mode = mode; return nil }); err != nil {
					t.Fatal(err)
				}
			}
			failHealPublication(t, func(bb *db.Blackboard) { setMode(bb, models.SystemModePaused) })
			if _, err := healStrictTask(f); !errors.Is(err, ErrSystemHalted) {
				t.Fatalf("heal = %v, want the halt to refuse the restore", err)
			}
			head, err := g.GetWorktreeHEAD(f.taskID)
			if err != nil || head == oldHead {
				t.Fatalf("worktree HEAD %s, %v; want the replay left in place", head, err)
			}
			setMode(f.bb, models.SystemModeRunning)
			if rolledBack {
				testhelpers.MustGit(t, f.root, "reset", "--hard", "HEAD~1")
				outcome, err := healStrictTask(f)
				if outcome != OrphanedBaseHealNotApplicable || err == nil || !strings.Contains(err.Error(), "no longer contains heal target") {
					t.Fatalf("heal after the rollback = %s, %v; want the replay undone", outcome, err)
				}
				if head, err = g.GetWorktreeHEAD(f.taskID); err != nil || head != oldHead {
					t.Fatalf("worktree HEAD %s, %v; want the submitted %s restored", head, err, oldHead)
				}
			}
			requireHealWaitsForFreshInputs(t, f, head)
		})
	}
}
