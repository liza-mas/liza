package commands

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/providersignal"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// Issue 185: a provider whose sessions all crash alike is blocked for pool
// repair as an exhausted one is, but nothing calls it a quota.

func blockBySharedCrashes(t *testing.T, root, provider string) {
	t.Helper()
	for i := range 3 {
		agent := fmt.Sprintf("coder-%d", i%2+1)
		if _, err := providersignal.RecordSessionCrash(root, provider, providersignal.SessionCrash{
			AgentID: agent, TaskID: "task-of-" + agent, ExitCode: 1, Diagnostic: "denied for margaretdoe", EndedAt: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, blocked := providersignal.QuotaBlockedUntil(root, provider); !blocked {
		t.Fatal("fixture: three shared crashes raised no block")
	}
}

// requireObservation checks that text names what was observed and the way out.
func requireObservation(t *testing.T, surface, text string) {
	t.Helper()
	for _, want := range []string{"codex", "after shared crashes", "3 sessions of coder-1, coder-2", "its cause is not known", quotaSignalFile("codex")} {
		if !strings.Contains(text, want) {
			t.Errorf("%s lacks %q:\n%s", surface, want, text)
		}
	}
	for _, wrong := range []string{"quota-exhausted until", "quota event", "Kept quota", "margaretdoe"} {
		if strings.Contains(text, wrong) {
			t.Errorf("%s says %q:\n%s", surface, wrong, text)
		}
	}
}

func TestAutoRepair_SharedCrashBlockStartsNothingAndSaysWhy(t *testing.T) {
	h := newPoolRepairHarness(t)
	state := coderBlockedDemand()
	blockBySharedCrashes(t, h.root, "codex")

	for range 3 {
		logOutcome(t, h.root, h.tick(state))
	}

	if len(h.spawned) != 0 {
		t.Fatalf("spawned %d agent(s) on the blocked provider, want none", len(h.spawned))
	}
	lines := alertLogLines(t, h.root, noUsableProviderCategory)
	if len(lines) != 1 {
		t.Fatalf("NO USABLE PROVIDER lines = %d, want 1:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	requireObservation(t, "NO USABLE PROVIDER", lines[0])
	record, err := os.ReadFile(providerConditionPath(h.root, "codex"))
	if err != nil || strings.Contains(string(record), "margaretdoe") {
		t.Errorf("condition record = %s, %v", record, err)
	}

	// A provider that answers again is staffed again, and the end is announced.
	if err := providersignal.RecordSessionAnswer(h.root, "codex", "coder-1", time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	logOutcome(t, h.root, h.tick(state))
	if len(h.spawned) == 0 {
		t.Error("nothing was started after the block lifted")
	}
	lifted := alertLogLines(t, h.root, providerBlockLiftedCategory)
	if len(lifted) != 1 || !strings.Contains(lifted[0], "1 block event(s) observed") {
		t.Errorf("lift = %v, want one line counting one block event", lifted)
	}
}

func TestRepairAgentPool_ReportsASharedCrashBlock(t *testing.T) {
	h := newPoolRepairHarness(t)
	blockBySharedCrashes(t, h.root, "codex")
	rewriteOrchestratorRepairState(t, h.root, coderBlockedDemand())

	result, err := RepairAgentPool(RepairAgentPoolOptions{ProjectRoot: h.root, DryRun: true, Roles: []string{models.RoleCoder}})
	if err != nil {
		t.Fatal(err)
	}

	if len(result.Missing) != 0 || len(result.ProviderBlocked) != 1 {
		t.Fatalf("missing = %+v, blocked = %+v; want the coder work blocked", result.Missing, result.ProviderBlocked)
	}
	requireObservation(t, "repair output", captureStdout(t, func() { printRepairAgentPoolResult(result) }))
}

func TestResumeCommand_ReportsASharedCrashBlock(t *testing.T) {
	root := t.TempDir()
	statePath, _ := testhelpers.SetupLizaDir(t, root)
	testhelpers.SetupPipelineConfig(t, root)
	state := testhelpers.CreateValidState()
	state.Config.Mode = models.SystemModePaused
	testhelpers.WriteInitialState(t, statePath, state)
	blockBySharedCrashes(t, root, "codex")

	out := captureStdout(t, func() {
		if err := ResumeCommand(root, "human"); err != nil {
			t.Fatal(err)
		}
	})

	requireObservation(t, "resume", out)
	if _, err := os.Stat(paths.New(root).LizaDir() + "/provider-quota-exhausted-codex"); err != nil {
		t.Errorf("resume removed the block: %v", err)
	}
}
