package commands

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/procscan"
)

// withMode is demand under a system mode set at changedAt.
func withMode(state *models.State, mode models.SystemMode, changedAt time.Time) *models.State {
	state.Config.Mode = mode
	state.Config.ModeChangedAt = &changedAt
	return state
}

// exitAll makes every process the harness started look exited.
func (h *poolRepairHarness) exitAll() {
	for _, pid := range h.spawned {
		h.status[pid] = procscan.AgentProcessDead
	}
}

func assertNoSuppression(t *testing.T, outcome AutoRepairAgentPoolOutcome) {
	t.Helper()
	if len(outcome.SuppressedRoles) != 0 {
		t.Fatalf("suppressed roles = %v, want none", outcome.SuppressedRoles)
	}
	for _, alert := range outcome.Alerts {
		if strings.Contains(alert.Message, "auto repair suppressed") {
			t.Fatalf("alert %q, want no suppression", alert.Message)
		}
	}
}

func TestRunAutoRepairAgentPool_StartsNothingUnlessRunning(t *testing.T) {
	for _, mode := range []models.SystemMode{models.SystemModeStopped, models.SystemModePaused, models.SystemModeCircuitBreakerTripped} {
		t.Run(string(mode), func(t *testing.T) {
			// GIVEN claimable work, no coder, and a run that is not RUNNING
			h := newPoolRepairHarness(t)

			// WHEN the watcher ticks past the start budget, each start exiting
			var outcome AutoRepairAgentPoolOutcome
			for range AutoRepairAgentPoolMaxStarts + 1 {
				outcome = h.tick(withMode(coderDemand(1), mode, time.Now().UTC()))
				if len(outcome.AttemptedRoles) != 0 {
					t.Fatalf("attempted roles = %v, want none while %s", outcome.AttemptedRoles, mode)
				}
				h.exitAll()
			}

			// THEN nothing is started and nothing is suppressed
			if len(h.spawned) != 0 {
				t.Fatalf("spawned = %v, want no start while %s", h.spawned, mode)
			}
			assertNoSuppression(t, outcome)
		})
	}
}

func TestRunAutoRepairAgentPool_StopExitsDoNotSuppressAfterStart(t *testing.T) {
	tests := []struct {
		name          string
		tickWhileStop bool
	}{
		{"exits seen while stopped", true},
		{"stop and start between two ticks", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// GIVEN three coders started just before a stop
			h := newPoolRepairHarness(t)
			h.tick(coderDemand(3))
			if len(h.spawned) != 3 {
				t.Fatalf("spawned = %v, want three coders", h.spawned)
			}

			// WHEN the stop signal ends them and the run starts again
			h.exitAll()
			if tt.tickWhileStop {
				h.tickWithinBackoff(withMode(coderDemand(3), models.SystemModeStopped, time.Now().UTC()))
			}
			outcome := h.tickWithinBackoff(withMode(coderDemand(3), models.SystemModeRunning, time.Now().UTC()))

			// THEN the exits are not failed starts and the very next tick staffs
			// the role, inside the backoff of the starts before the stop
			assertNoSuppression(t, outcome)
			if got := autoRepairStartCount(h.cache, "coder"); got != 0 {
				t.Fatalf("failed starts = %d, want 0 for stop-signal exits", got)
			}
			if len(h.spawned) != 6 {
				t.Fatalf("spawned = %v, want three replacements after the start", h.spawned)
			}
		})
	}
}

func TestRunAutoRepairAgentPool_ExitWithoutModeChangeStillCounts(t *testing.T) {
	// GIVEN a coder started after the last mode change
	h := newPoolRepairHarness(t)
	started := time.Now().UTC().Add(-time.Minute)
	h.tick(withMode(coderDemand(1), models.SystemModeRunning, started))

	// WHEN it exits without registering
	h.exitAll()
	h.tick(withMode(coderDemand(1), models.SystemModeRunning, started))

	// THEN it is a failed start
	if got := autoRepairStartCount(h.cache, "coder"); got != 1 {
		t.Fatalf("failed starts = %d, want 1", got)
	}
}

func TestRunAutoRepairAgentPool_RestartEndsSuppression(t *testing.T) {
	// GIVEN a role suppressed after repeated failed starts
	h := newPoolRepairHarness(t)
	period := time.Now().UTC().Add(-time.Hour)
	h.tick(withMode(coderDemand(1), models.SystemModeRunning, period))
	for range AutoRepairAgentPoolMaxStarts {
		h.exitAll()
		h.tick(withMode(coderDemand(1), models.SystemModeRunning, period))
	}
	started := len(h.spawned)
	outcome := h.tick(withMode(coderDemand(1), models.SystemModeRunning, period))
	if len(outcome.SuppressedRoles) != 1 || len(h.spawned) != started {
		t.Fatalf("suppressed = %v, spawned = %v; want the coder role suppressed", outcome.SuppressedRoles, h.spawned)
	}

	// WHEN the operator stops and starts the run between two ticks
	outcome = h.tickWithinBackoff(withMode(coderDemand(1), models.SystemModeRunning, time.Now().UTC()))

	// THEN the new run period staffs the role at once
	assertNoSuppression(t, outcome)
	if len(h.spawned) != started+1 {
		t.Fatalf("spawned = %v, want one start on the next tick", h.spawned)
	}
}

func TestRunAutoRepairAgentPool_LostModeTimestampResetsOnce(t *testing.T) {
	// GIVEN a watcher that saw a mode timestamp, then a restored state without
	// one and a coder started since
	h := newPoolRepairHarness(t)
	h.tick(withMode(coderDemand(1), models.SystemModeRunning, time.Now().UTC()))
	h.exitAll()
	h.tick(coderDemand(1))
	if len(h.spawned) != 2 {
		t.Fatalf("spawned = %v, want a replacement after the restore", h.spawned)
	}

	// WHEN that coder exits and the state still has no timestamp
	h.exitAll()
	h.tickWithinBackoff(coderDemand(1))

	// THEN it is an ordinary failed start, held back by the backoff
	if got := autoRepairStartCount(h.cache, "coder"); got != 1 {
		t.Fatalf("failed starts = %d, want 1", got)
	}
	if len(h.spawned) != 2 {
		t.Fatalf("spawned = %v, want no start within the backoff", h.spawned)
	}
}

func TestRunAutoRepairAgentPool_StopAfterSnapshotStartsNothing(t *testing.T) {
	// GIVEN a watcher snapshot taken while RUNNING, and a stop written since
	h := newPoolRepairHarness(t)
	rewriteOrchestratorRepairState(t, h.root, withMode(coderDemand(1), models.SystemModeStopped, time.Now().UTC()))

	// WHEN repair acts on the older snapshot
	RunAutoRepairAgentPool(context.Background(), coderDemand(1), WatchConfig{
		ProjectRoot: h.root, StateCache: h.cache, WarnWriter: io.Discard,
	})

	// THEN the newer state decides
	if len(h.spawned) != 0 {
		t.Fatalf("spawned = %v, want none once the stop is written", h.spawned)
	}
}

func TestRunAutoRepairAgentPool_StopDuringStartBatchIsNotAFailedStart(t *testing.T) {
	// GIVEN a stop and start that both land while a coder is being launched,
	// stamped earlier since the writer reads the clock before it gets the lock
	h := newPoolRepairHarness(t)
	launch := repairAgentPoolSpawn
	var restartedAt time.Time
	repairAgentPoolSpawn = func(projectRoot, role, cli, agentID string, explicitCLI bool, item int) (int, error) {
		pid, err := launch(projectRoot, role, cli, agentID, explicitCLI, item)
		restartedAt = time.Now().UTC().Add(-time.Minute)
		return pid, err
	}
	h.tick(coderDemand(1))
	repairAgentPoolSpawn = launch

	// WHEN the coder has exited on that stop
	h.exitAll()
	h.tick(withMode(coderDemand(1), models.SystemModeRunning, restartedAt))

	// THEN its exit is not a failed start
	if got := autoRepairStartCount(h.cache, "coder"); got != 0 {
		t.Fatalf("failed starts = %d, want 0", got)
	}
}

func TestRunAutoRepairAgentPool_PendingStartsKeepCapacityAcrossAStop(t *testing.T) {
	// GIVEN two starts still in flight at a stop: one live, one unobservable
	h := newPoolRepairHarness(t)
	h.tick(coderDemand(2))
	if len(h.spawned) != 2 {
		t.Fatalf("spawned = %v, want two coders", h.spawned)
	}
	h.status[h.spawned[1]] = procscan.AgentProcessUnknown

	// WHEN the run is stopped and started again
	h.tick(withMode(coderDemand(2), models.SystemModeStopped, time.Now().UTC()))
	h.tick(withMode(coderDemand(2), models.SystemModeRunning, time.Now().UTC()))

	// THEN they still cover the demand
	if len(h.spawned) != 2 || h.pendingKeys() != 2 {
		t.Fatalf("spawned = %v, pending = %d; want the two starts kept, none replaced", h.spawned, h.pendingKeys())
	}
}

func TestRunChecks_MissingRoleOnlyWhileRunning(t *testing.T) {
	// GIVEN claimable work and no coder
	h := newPoolRepairHarness(t)
	config := WatchConfig{ProjectRoot: h.root, StateCache: h.cache, WarnWriter: io.Discard}
	missingRoles := func(state *models.State) int {
		return countAlertsByCategory(RunChecksWithStateSnapshot(state, config).Alerts, "MISSING ROLE")
	}

	// WHEN / THEN a run whose agents were stopped on purpose raises nothing,
	// and each return to RUNNING announces a role still missing
	steps := []struct {
		mode models.SystemMode
		want int
	}{
		{models.SystemModeStopped, 0},
		{models.SystemModeRunning, 1},
		{models.SystemModeRunning, 0},
		{models.SystemModePaused, 0},
		{models.SystemModeCircuitBreakerTripped, 0},
		{models.SystemModeRunning, 1},
	}
	for i, step := range steps {
		if got := missingRoles(withMode(coderDemand(1), step.mode, time.Now().UTC())); got != step.want {
			t.Fatalf("step %d (%s): MISSING ROLE alerts = %d, want %d", i, step.mode, got, step.want)
		}
	}
}

func TestRunAutoRepairAgentPool_ProviderBlockReportedWhilePaused(t *testing.T) {
	// GIVEN a paused run whose coder work waits on a quota-blocked provider
	h := newPoolRepairHarness(t)
	blockProviderQuota(t, h.root, "codex")

	// WHEN the watcher ticks
	outcome := h.tick(withMode(coderBlockedDemand(), models.SystemModePaused, time.Now().UTC()))

	// THEN the operator still learns of the block, and nothing starts
	if got := noUsableProviderAlerts(outcome.Alerts); len(got) != 1 {
		t.Fatalf("NO USABLE PROVIDER alerts = %+v, want one while paused", got)
	}
	if len(h.spawned) != 0 {
		t.Fatalf("spawned = %v, want none", h.spawned)
	}
}
