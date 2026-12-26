//go:build !windows

package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

func TestAdmitCLIRunsAMatchingCommandAndReturnsItsExitCode(t *testing.T) {
	root := setupAdmissionLimitCLI(t)
	if err := executeRootCommand(t, root, "admission-limit", "set", "heavy", "--max-concurrent", "1", "--match", "heavy"); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "ran")

	err := executeRootCommand(t, root, "admit", "--max-wait", "5", "--", "sh", "-c", `echo > "$1"; exit 4`, "heavy", marker)

	var exit *toolResultExit
	if !errors.As(err, &exit) || exit.code != 4 {
		t.Fatalf("err=%v, want the command's exit code 4", err)
	}
	if _, statErr := os.Stat(marker); statErr != nil {
		t.Fatalf("matching command did not run: %v", statErr)
	}
}

func TestAdmitCLIRefusesAWaitOverTheCap(t *testing.T) {
	root := setupAdmissionLimitCLI(t)
	err := executeRootCommand(t, root, "admit", "--max-wait", "14401", "--", "true")
	if err == nil || !strings.Contains(err.Error(), "between 0 and 14400 seconds") {
		t.Fatalf("err=%v, want the wait bound refusal", err)
	}
}

// admitCLIProcessEnv makes TestAdmitCLIProcess act as the binary.
const admitCLIProcessEnv = "ADMIT_CLI_PROCESS"

// TestAdmitCLIProcess is not a test: it is the binary a deferred command below
// calls, given its arguments after `--`.
func TestAdmitCLIProcess(t *testing.T) {
	if os.Getenv(admitCLIProcessEnv) == "" {
		return
	}
	args := flag.Args()
	rootCmd.SetArgs(args)
	invocationArgs = func() []string { return args }
	err := rootCmd.Execute()
	var exit *toolResultExit
	switch {
	case errors.As(err, &exit):
		os.Exit(exit.code)
	case err != nil:
		os.Exit(1) // cobra printed it.
	}
	os.Exit(0)
}

// A probe starts its command in a lane worktree, which is neither the project
// root nor a task worktree, and holds the class's only slot meanwhile.
func TestAdmitCLIRunsInADeferredProbesLaneAndSlot(t *testing.T) {
	root := setupAdmissionLimitCLI(t)
	testhelpers.MustGit(t, root, "checkout", "integration")
	before := testhelpers.MustGit(t, root, "rev-parse", "HEAD")
	testhelpers.MustGit(t, root, "commit", "--allow-empty", "-m", "Merge task-1")
	after := testhelpers.MustGit(t, root, "rev-parse", "HEAD")
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	runs := filepath.Join(t.TempDir(), "runs")
	claim := brand.EnvName("ADMISSION_HELD")
	command := fmt.Sprintf(`env -i PATH="$PATH" HOME='%s' %s="${%s-}" %s=1 '%s' '-test.run=^TestAdmitCLIProcess$' -- admit --max-wait 1 -- sh -c 'echo ran >> "$1"' %%heavy%% '%s'`,
		root, claim, claim, admitCLIProcessEnv, binary, runs)
	if err := db.For(paths.New(root).StatePath()).Modify(func(state *models.State) error {
		state.Config.AdmissionLimits = []models.AdmissionLimit{{Class: "heavy", MaxConcurrent: 1, Match: []string{"%heavy%"}}}
		state.Goal.Integration = &models.IntegrationLifecycle{
			MutationReceipts: []models.IntegrationMutationReceipt{{TaskID: "task-1", BeforeCommit: before, AfterCommit: after}},
			DeferredValidation: &models.DeferredValidationLedger{Deferrals: []models.DeferredValidationDeferral{{
				TaskID: "task-1", MergeCommit: after, BeforeCommit: before, RecordedAt: time.Now().UTC(),
				Commands: []models.DeferredValidationCommand{{
					Command: command, CommandSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(command))),
					TimeoutSeconds: 60, Authority: models.AcceptanceDeferralContract,
				}},
			}}},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	result, err := ops.RunDeferredValidation(context.Background(), root, ops.RunDeferredValidationOptions{})

	if err != nil {
		t.Fatal(err)
	}
	if len(result.Batches) != 1 || result.Batches[0].Status != models.DeferredValidationBatchPassed {
		t.Fatalf("batches = %+v, want one passed", result.Batches)
	}
	if data, err := os.ReadFile(runs); err != nil || string(data) != "ran\n" {
		t.Fatalf("runs = %q (err %v), want exactly one", data, err)
	}
}

func TestAdmitCLIAcceptsOnlyALaneBesidesTheUsualRoots(t *testing.T) {
	root := setupAdmissionLimitCLI(t)
	lanes := filepath.Join(paths.New(root).LizaDir(), "deferred-validation")
	addWorktree := func(path string) string {
		testhelpers.MustGit(t, root, "worktree", "add", "--detach", path)
		return path
	}
	lane, second := addWorktree(filepath.Join(lanes, "worktree")), addWorktree(filepath.Join(lanes, "worktree-1"))
	inLane := filepath.Join(lane, "sub")
	if err := os.Mkdir(inLane, 0o755); err != nil {
		t.Fatal(err)
	}
	admit := []string{"admit", "--", "true"}
	for _, tc := range []struct {
		name, dir string
		args      []string
		accepted  bool
	}{
		{"first lane", lane, admit, true},
		{"numbered lane", second, admit, true},
		{"subdirectory of a lane", inLane, admit, false},
		{"other name beside the lanes", addWorktree(filepath.Join(lanes, "worktree-x")), admit, false},
		{"other worktree of the project", addWorktree(filepath.Join(t.TempDir(), "worktree")), admit, false},
		{"lane, wrong explicit root", lane, append([]string{"--project-root", t.TempDir()}, admit...), false},
		{"lane, another command", lane, []string{"get", "config.admission_limits"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := executeRootCommand(t, tc.dir, tc.args...)
			if tc.accepted && err != nil {
				t.Fatalf("refused: %v", err)
			}
			if !tc.accepted && (err == nil || !strings.Contains(err.Error(), "project root") && !strings.Contains(err.Error(), "--project-root")) {
				t.Fatalf("err=%v, want a project root refusal", err)
			}
		})
	}
}
