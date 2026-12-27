package agent

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/paths"
)

// activeSession is a backend whose sessions print until they end. They finish
// after finishAfter and fall silent after silentAfter; zero means never.
type activeSession struct {
	LLMAgent
	finishAfter, silentAfter time.Duration
	lasted                   []time.Duration
}

func (a *activeSession) Run(ctx context.Context, _ LLMAgentRunRequest) (LLMAgentRunResult, error) {
	started := time.Now()
	defer func() { a.lasted = append(a.lasted, time.Since(started)) }()
	var finished, silent <-chan time.Time
	if a.finishAfter > 0 {
		finished = time.After(a.finishAfter)
	}
	if a.silentAfter > 0 {
		silent = time.After(a.silentAfter)
	}
	output := time.NewTicker(10 * time.Millisecond)
	defer output.Stop()
	for {
		select {
		case <-ctx.Done():
			return LLMAgentRunResult{ExitCode: -1}, ctx.Err()
		case <-finished:
			return LLMAgentRunResult{}, nil
		case <-silent:
			output.Stop()
		case <-output.C:
			executionProgressCallback(ctx)()
		}
	}
}

// Issue 258: an agent that is visibly working when its execution timeout
// elapses keeps its session.
func TestExecuteAgentActiveSessionOutlivesItsTimeout(t *testing.T) {
	// GIVEN a session that prints throughout and finishes half a budget late
	f := newWatchdogFixture(t)
	config := f.config(t, "claude", nil)
	config.ExecutionTimeout, config.ExecutionProgressTimeout = time.Second, 10*time.Second
	config.LLMAgent = &activeSession{finishAfter: 1500 * time.Millisecond}

	// WHEN the supervisor runs it
	exitCode, _, err := executeAgent(context.Background(), config, "prompt", nil, f.taskID, models.Config{})

	// THEN it ends by itself
	if err != nil || exitCode != 0 {
		t.Fatalf("executeAgent = (%d, %v), want the session's own exit 0", exitCode, err)
	}
}

// Issue 258: a session still working at the cap is ended as a spent budget,
// not as a hang or a crash, and its task is blocked once that has repeated.
func TestRunSupervisorBudgetExhaustedWhileActive(t *testing.T) {
	// GIVEN sessions that never stop printing, and a crash limit of one
	run := newAbnormalEndRun(t)
	run.moveTask(t, func(state *models.State, _ *models.Task) { state.Config.CrashRestartThreshold = 1 })
	const timeout = 300 * time.Millisecond
	backend := &activeSession{}
	delays := recordSupervisorDelays(t, nil)
	logs := captureAgentLogs(t)

	// WHEN the supervisor works the task until it blocks
	ctx, cancel := context.WithTimeout(context.Background(), supervisorRunHangGuard)
	defer cancel()
	err := RunSupervisor(ctx, SupervisorConfig{
		AgentID: run.agentID, Role: models.RoleCoder, ProjectRoot: run.projectRoot, StatePath: run.statePath, LogPath: paths.New(run.projectRoot).LogPath(),
		SpecsDir: filepath.Join(run.projectRoot, "specs"), CLIName: run.cli, LLMAgent: backend,
		ExecutionTimeout: timeout, ExecutionProgressTimeout: time.Minute,
	})
	if err != nil {
		t.Fatalf("RunSupervisor: %v", err)
	}

	// THEN each session got twice its timeout, was paced without a growing
	// crash backoff, and the third blocked the task with the actual cause
	// (TestExecutionDeadlineActiveSessionEndsAtTheCap checks the cap exactly).
	for i, lasted := range backend.lasted {
		if lasted < timeout+timeout/2 {
			t.Errorf("session %d ended after %s, want about the %s cap", i+1, lasted, 2*timeout)
		}
	}
	if want := []time.Duration{crashRestartBaseDelay, crashRestartBaseDelay, crashRestartBaseDelay}; !slices.Equal(delays(), want) {
		t.Errorf("supervisor delays = %v, want %v", delays(), want)
	}
	if reason := run.blockedReason(t); !strings.HasPrefix(reason, "execution_budget_exhausted: 3 sessions ") {
		t.Errorf("reason = %s", reason)
	}
	if got := countLogLines(logs.String(), "Agent execution budget exhausted while active", "task_id="+run.taskID); got != 3 {
		t.Errorf("budget-exhausted logs = %d, want 3", got)
	}
	for _, misreport := range []string{"Agent crashed", "may be hung"} {
		if strings.Contains(logs.String(), misreport) {
			t.Errorf("an active session was logged as %q", misreport)
		}
	}
}

func TestExecutionDeadlineActiveSessionEndsAtTheCap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := withExecutionDeadline(context.Background(), time.Hour, "task-1", noInflightSubmit, noSubmitRunning, activeThroughout)
		defer cancel()

		if lasted := waitDone(t, ctx, 3*time.Hour); lasted != 2*time.Hour {
			t.Errorf("session lasted %s, want the 2h cap", lasted)
		}
		requireCause(t, ctx, errActiveBudgetExhausted)
	})
}

// Silence during the extension is the progress watchdog's to judge; the
// deadline looks again only at the cap, where it is a hang.
func TestExecutionDeadlineSessionStaleAtTheCapIsAPlainTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		progress := &progressClock{}
		active := func() bool { return progress.within(30 * time.Minute) }
		ctx, cancel := withExecutionDeadline(context.Background(), time.Hour, "task-1", noInflightSubmit, noSubmitRunning, active)
		defer cancel()

		requireLive(t, ctx, 59*time.Minute, "before its timeout")
		progress.mark()

		if rest := waitDone(t, ctx, 3*time.Hour); rest != 61*time.Minute {
			t.Errorf("session ended %s after its last output, want the cap 61m later", rest)
		}
		requireCause(t, ctx, context.DeadlineExceeded)
	})
}

func TestExecutionDeadlineSubmitInFlightAtTheCapIsWaitedFor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// GIVEN an active session whose submit runs from 1h30 to 2h20
		started := time.Now()
		running := func() bool {
			at := time.Since(started)
			return at >= 90*time.Minute && at < 140*time.Minute
		}
		inflight := func(now time.Time) (time.Time, bool) { return now.Add(time.Hour), running() }
		ctx, cancel := withExecutionDeadline(context.Background(), time.Hour, "task-1", inflight, running, activeThroughout)
		defer cancel()

		// THEN it ends one hand-back after the submit, not at the 2h cap
		lasted := waitDone(t, ctx, 5*time.Hour)
		if want := 140*time.Minute + submitHandbackWindow; lasted < want || lasted > want+executionDeadlineRecheckInterval {
			t.Errorf("session lasted %s, want about %s", lasted, want)
		}
		requireCause(t, ctx, errSubmitHandbackEnded)
	})
}

func TestExecutionDeadlineCancelDuringExtensionIsImmediate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := withExecutionDeadline(context.Background(), time.Hour, "task-1", noInflightSubmit, noSubmitRunning, activeThroughout)
		requireLive(t, ctx, 90*time.Minute, "during the extension")

		cancel()

		if waited := waitDone(t, ctx, time.Second); waited != 0 {
			t.Errorf("cancel took %s", waited)
		}
		if executionTimedOut(ctx) {
			t.Error("cancel was classified as an execution timeout")
		}
	})
}

func TestSessionRecentlyActive(t *testing.T) {
	for _, tc := range []struct {
		name   string
		role   string
		window time.Duration
		mark   bool
		quiet  time.Duration
		want   bool
	}{
		{"progress within the window", models.RoleCoder, 30 * time.Minute, true, 29 * time.Minute, true},
		{"progress older than the window", models.RoleCoder, 30 * time.Minute, true, 30 * time.Minute, false},
		{"no progress yet", models.RoleCoder, 30 * time.Minute, false, time.Minute, false},
		{"no progress window", models.RoleCoder, 0, true, 0, false},
		{"deep review analyst", "deep-review-analyst", 30 * time.Minute, true, 0, false},
		{"deep review reviewer", "deep-review-reviewer", 30 * time.Minute, true, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				progress := &progressClock{}
				if tc.mark {
					progress.mark()
				}
				<-time.After(tc.quiet)
				if got := sessionRecentlyActive(SupervisorConfig{Role: tc.role, ExecutionProgressTimeout: tc.window}, progress)(); got != tc.want {
					t.Errorf("active = %v, want %v", got, tc.want)
				}
			})
		})
	}
}

// A session that stops printing during its extension is the watchdog's: its
// work is saved and its task blocked, not retried as a hang.
func TestExecuteAgentSilentDuringExtensionIsBlockedByTheWatchdog(t *testing.T) {
	// GIVEN a doer with uncommitted work whose last output comes just after its
	// timeout, long before its cap
	f := newWatchdogFixture(t)
	leaveDoerWork(t, f.worktreeDir)
	config := f.config(t, "claude", nil)
	config.ExecutionTimeout, config.ExecutionProgressTimeout = 2*time.Second, 500*time.Millisecond
	backend := &activeSession{silentAfter: config.ExecutionTimeout + 100*time.Millisecond}
	config.LLMAgent = backend

	exitCode, _, err := executeAgent(context.Background(), config, "prompt", nil, f.taskID, models.Config{})

	if err != nil || exitCode != 0 {
		t.Fatalf("executeAgent = (%d, %v), want the watchdog's settled 0", exitCode, err)
	}
	if len(backend.lasted) != 1 || backend.lasted[0] <= backend.silentAfter {
		t.Fatalf("sessions lasted %v, want one that outlived its last output at %s", backend.lasted, backend.silentAfter)
	}
	task := f.task(t)
	if task.Status != models.TaskStatusBlocked || task.BlockedReason == nil || !strings.Contains(*task.BlockedReason, "execution progress timeout") {
		t.Fatalf("task = %s blocked %v, want the watchdog's block", task.Status, task.BlockedReason)
	}
	assertDoerWorkCommitted(t, f.worktreeDir, f.baseCommit)
}

// A session without recent progress ends at its timeout and is reported as a
// possible hang, uncharged as an active one.
func TestExecuteSessionIdleAtItsTimeoutIsReportedAsAHang(t *testing.T) {
	f := newWatchdogFixture(t)
	config := f.config(t, "claude", nil)
	config.ExecutionTimeout, config.ExecutionProgressTimeout = 50*time.Millisecond, time.Minute
	config.LLMAgent = &waitingSession{}
	logs := captureAgentLogs(t)

	exitCode, _, abnormalEnd, err := executeSession(context.Background(), config, "prompt", nil, f.taskID, models.Config{})

	if err != nil || exitCode != 1 || abnormalEnd != "" {
		t.Fatalf("executeSession = exit %d, abnormal end %q, %v; want a plain timeout", exitCode, abnormalEnd, err)
	}
	if !strings.Contains(logs.String(), "CLI may be hung") || strings.Contains(logs.String(), "while active") {
		t.Errorf("logs do not report a possible hang:\n%s", logs)
	}
}

// The session's own quiet submit keeps the watchdog from firing, but it is no
// sign of activity: it cannot earn the session an extension.
func TestProgressWatchdogSubmitExemptionIsNotProgress(t *testing.T) {
	// GIVEN a silent doer whose submit runs past several progress timeouts
	f := newWatchdogFixture(t)
	resolver, err := ops.LoadResolverForModels(f.projectRoot)
	if err != nil {
		t.Fatal(err)
	}
	const window = 200 * time.Millisecond
	submitEnds := time.Now().Add(5 * window)
	inflight := func(now time.Time) (time.Time, bool) { return submitEnds, now.Before(submitEnds) }
	progress := &progressClock{}
	ctx, cancel := context.WithTimeout(context.Background(), supervisorRunHangGuard)
	defer cancel()

	// WHEN the watchdog watches it
	result := runExecutionProgressWatchdog(ctx, f.bb, f.projectRoot, f.taskID, f.agentID, window, resolver, progress, inflight, cancel)

	// THEN it fires only after the submit, which left no mark on the clock
	if !result.Blocked || time.Now().Before(submitEnds) {
		t.Fatalf("watchdog = %+v, want a stop after the submit ended", result)
	}
	if last := progress.lastProgress(); !last.IsZero() {
		t.Errorf("submit exemption marked progress at %s", last)
	}
}
