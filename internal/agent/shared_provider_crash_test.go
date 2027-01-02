package agent

import (
	"context"
	stderrors "errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/atomicfile"
	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/providersignal"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// Issue 185: a failure no classifier recognises, shared by every supervisor on
// one provider, is a provider problem and is handled at provider scope.

// unknownFailure is worded like no quota, unavailable or prompt-size pattern.
// The request ID differs per session, as providers print it.
const unknownFailure = `{"type":"error","message":"Service degraded for this workspace (request %d-abc)"}` + "\n" +
	`{"type":"turn.completed","usage":{"input_tokens":0}}`

// fleetProvider is one provider as a fleet of supervisors sees it: every
// session crosses the launch gate, then fails alike until recovered is set.
type fleetProvider struct {
	LLMAgent
	mu        sync.Mutex
	recovered bool
	crashes   int
	answers   int
	// together, when set, holds the first sessions until that many overlap, so
	// a slow scheduler cannot let one supervisor crash alone meanwhile.
	together sync.WaitGroup
	entered  map[string]bool
}

// expectTogether makes the first session of each agent wait for the others'.
func (p *fleetProvider) expectTogether(agents int) {
	p.entered = map[string]bool{}
	p.together.Add(agents)
}

func (p *fleetProvider) Run(ctx context.Context, req LLMAgentRunRequest) (LLMAgentRunResult, error) {
	return p.session(ctx, req.AgentID, req.LaunchGate)
}

// RunInteractive reports what the real backends do: an exit code, no output.
func (p *fleetProvider) RunInteractive(ctx context.Context, req LLMAgentInteractiveRequest) (int, error) {
	result, err := p.session(ctx, req.AgentID, req.LaunchGate)
	return result.ExitCode, err
}

func (p *fleetProvider) session(ctx context.Context, agentID string, gate LLMAgentLaunchGate) (LLMAgentRunResult, error) {
	if err := gate.launch(ctx, func() error { return nil }); err != nil {
		return LLMAgentRunResult{}, err
	}
	p.mu.Lock()
	if p.entered != nil && !p.entered[agentID] {
		p.entered[agentID] = true
		p.together.Done()
	}
	p.mu.Unlock()
	p.together.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.recovered {
		p.answers++
		return LLMAgentRunResult{Output: "done"}, nil
	}
	p.crashes++
	return LLMAgentRunResult{ExitCode: 1, Output: fmt.Sprintf(unknownFailure, p.crashes)}, nil
}

func (p *fleetProvider) counts() (crashes, answers int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.crashes, p.answers
}

func (p *fleetProvider) recover() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.recovered = true
}

// fleet is a project with READY tasks and the supervisors running over it.
type fleet struct {
	root, statePath string
	provider        *fleetProvider
	newBackend      func() LLMAgent // replaces provider when set; one per supervisor, as each has its own process
	interactive     bool
	stop            context.CancelFunc
	done            chan error
	running         int
	waits           atomic.Int64 // delays the supervisors have waited
}

// passes lets the supervisors of a blocked provider come round their loop many
// more times, so that whatever they would start has started. One still preparing
// a start holds a task: passes count only once none does, or a fast supervisor
// would use them all up meanwhile.
func (f *fleet) passes(t *testing.T) {
	t.Helper()
	enough := func() int64 { return f.waits.Load() + 20*int64(f.running) }
	until := enough()
	eventually(t, "the waiting supervisors hold no task and come round their loop", func() bool {
		for _, agent := range f.state(t).Agents {
			if agent.CurrentTask != nil {
				until = enough()
				return false
			}
		}
		return f.waits.Load() >= until
	})
}

const fleetCLI = "codex"

func newFleet(t *testing.T, taskIDs ...string) *fleet {
	t.Helper()
	root := t.TempDir()
	testhelpers.SetupTestGitRepo(t, root)
	statePath, _ := testhelpers.SetupLizaDir(t, root)
	testhelpers.SetupPipelineConfig(t, root)
	state := testhelpers.CreateValidState()
	state.Config.CoderPollInterval, state.Config.DoerMaxWait, state.Config.LeaseDuration = 1, 30, 300
	// Low, so that provider failures charged to a task would block it here.
	state.Config.CrashRestartThreshold, state.Config.SpinningRestartThreshold = 2, 3
	state.Tasks = nil
	for _, id := range taskIDs {
		state.Tasks = append(state.Tasks, testhelpers.BuildTaskByStatus(id, models.TaskStatusReady, time.Now().UTC()))
	}
	testhelpers.WriteInitialState(t, statePath, state)
	return &fleet{root: root, statePath: statePath, provider: &fleetProvider{}}
}

// run starts one supervisor per agent, with every supervisor delay shortened.
func (f *fleet) run(t *testing.T, role string, agentIDs ...string) {
	t.Helper()
	previous := newSupervisorDelayTimer
	newSupervisorDelayTimer = func(time.Duration) *time.Timer {
		f.waits.Add(1)
		return time.NewTimer(5 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), supervisorRunHangGuard)
	f.stop, f.done, f.running = cancel, make(chan error, len(agentIDs)), len(agentIDs)
	for _, id := range agentIDs {
		var backend LLMAgent = f.provider
		if f.newBackend != nil {
			backend = f.newBackend()
		}
		config := SupervisorConfig{
			AgentID: id, Role: role, ProjectRoot: f.root, StatePath: f.statePath, LogPath: paths.New(f.root).LogPath(),
			SpecsDir: filepath.Join(f.root, "specs"), CLIName: fleetCLI, LLMAgent: backend, ExecutionTimeout: 10 * time.Second,
			Interactive: f.interactive,
		}
		go func() { f.done <- RunSupervisor(ctx, config) }()
	}
	t.Cleanup(func() {
		cancel()
		for range f.running {
			if err := <-f.done; err != nil && !stderrors.Is(err, context.Canceled) {
				t.Errorf("RunSupervisor: %v", err)
			}
		}
		newSupervisorDelayTimer = previous
	})
}

func (f *fleet) blocked() bool {
	until, blocked := providersignal.QuotaBlockedUntil(f.root, fleetCLI)
	return blocked && until.After(time.Now())
}

func (f *fleet) state(t *testing.T) *models.State {
	t.Helper()
	state, err := db.For(f.statePath).ReadSnapshot()
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	return state
}

func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	poll := time.NewTicker(5 * time.Millisecond)
	defer poll.Stop()
	for deadline := time.After(30 * time.Second); !condition(); {
		select {
		case <-poll.C:
		case <-deadline:
			t.Fatalf("never happened: %s", what)
		}
	}
}

// expireBlock moves the block into the past, as time passing would.
func (f *fleet) expireBlock(t *testing.T) {
	t.Helper()
	path := providersignal.QuotaSignalPath(f.root, fleetCLI)
	record, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read block: %v", err)
	}
	expired := regexp.MustCompile(`(?m)^expires: .*$`).ReplaceAll(record, []byte("expires: "+time.Now().UTC().Add(-time.Second).Format(time.RFC3339)))
	expired = regexp.MustCompile(`(?m)^detected: .*$`).ReplaceAll(expired, []byte("detected: "+time.Now().UTC().Add(-6*time.Minute).Format(time.RFC3339)))
	if err := atomicfile.Write(path, expired); err != nil { // supervisors read it meanwhile
		t.Fatalf("expire block: %v", err)
	}
}

func (f *fleet) requireNoBlockedTask(t *testing.T) {
	t.Helper()
	for _, task := range f.state(t).Tasks {
		if task.Status == models.TaskStatusBlocked {
			reason := ""
			if task.BlockedReason != nil {
				reason = *task.BlockedReason
			}
			t.Errorf("%s is BLOCKED by a failure of its provider: %s", task.ID, reason)
		}
	}
}

func TestSharedCrashesStopAFleetUntilItsProviderRecovers(t *testing.T) {
	t.Run("supervised", func(t *testing.T) { sharedCrashesStopAFleetUntilItsProviderRecovers(t, false) })
	t.Run("interactive", func(t *testing.T) { sharedCrashesStopAFleetUntilItsProviderRecovers(t, true) })
}

func sharedCrashesStopAFleetUntilItsProviderRecovers(t *testing.T, interactive bool) {
	// GIVEN two supervisors on a provider that fails every session alike, in
	// words no classifier recognises
	f := newFleet(t, "task-a", "task-b", "task-c")
	f.interactive = interactive
	f.provider.expectTogether(2)
	f.run(t, models.RoleCoder, "coder-1", "coder-2")

	// WHEN they have crashed a few times
	eventually(t, "the provider is blocked, or crashes went well past the limit", func() bool {
		crashes, _ := f.provider.counts()
		return f.blocked() || crashes >= 6
	})

	// THEN the provider is blocked: three crashes, plus at most one session the
	// other supervisor had already started
	if !f.blocked() {
		crashes, _ := f.provider.counts()
		t.Fatalf("the provider is not blocked after %d identical crashes of its whole fleet", crashes)
	}
	f.passes(t) // a session already started may end
	settled, _ := f.provider.counts()
	if settled > 4 {
		t.Errorf("sessions before the block took hold = %d, want at most 4", settled)
	}

	// AND nothing starts while the block holds, with both supervisors still
	// registered as capacity and holding no task
	f.passes(t)
	if crashes, _ := f.provider.counts(); crashes != settled {
		t.Errorf("sessions went from %d to %d while the provider was blocked", settled, crashes)
	}
	state := f.state(t)
	for _, id := range []string{"coder-1", "coder-2"} {
		if agent, registered := state.Agents[id]; !registered || agent.CurrentTask != nil {
			t.Errorf("%s = %+v (registered %v), want a registered agent holding no task", id, agent, registered)
		}
	}

	// AND each expiry costs one probe session, however many supervisors wait,
	// and charges no task, past every per-task threshold
	for probe := range 5 {
		before, _ := f.provider.counts()
		f.expireBlock(t)
		eventually(t, "the failed probe renews the block", f.blocked)
		f.passes(t)
		if after, _ := f.provider.counts(); after != before+1 {
			t.Fatalf("probe %d ran %d sessions, want 1", probe+1, after-before)
		}
	}
	f.requireNoBlockedTask(t)

	// WHEN the provider recovers and the hold ends
	f.provider.recover()
	f.expireBlock(t)

	// THEN the run continues with no human action
	eventually(t, "a session is answered", func() bool { _, answers := f.provider.counts(); return answers > 0 })
	eventually(t, "the block is lifted", func() bool { return !fileExists(t, providersignal.QuotaSignalPath(f.root, fleetCLI)) })
	f.stop()
}

// One supervisor that crash-loops alone, over several tasks, says nothing
// about its provider.
func TestOneCrashLoopingSupervisorDoesNotBlockItsProvider(t *testing.T) {
	f := newFleet(t, "task-a", "task-b")
	f.run(t, models.RoleCoder, "coder-1")

	eventually(t, "the supervisor crashed past every shared-crash count", func() bool { crashes, _ := f.provider.counts(); return crashes >= 5 })
	f.stop()

	if fileExists(t, providersignal.QuotaSignalPath(f.root, fleetCLI)) {
		t.Fatal("one crash-looping supervisor blocked its provider")
	}
	if alerts, _ := os.ReadFile(paths.New(f.root).AlertsLogPath()); strings.Contains(string(alerts), "PROVIDER SHARED CRASHES") {
		t.Fatalf("one crash-looping supervisor raised a provider alert:\n%s", alerts)
	}
}

// Only a session that failed by itself, in words no classifier knows, is
// evidence against its provider.
func TestSessionEndsThatAreNoSharedCrash(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithTimeout(context.Background(), 0)
	defer stop()
	<-expired.Done()
	crash := LLMAgentRunResult{ExitCode: 1, Output: "service degraded"}
	for _, tc := range []struct {
		name string
		run  sessionRun
		want bool
	}{
		{"crash", sessionRun{result: crash, execCtx: context.Background()}, true},
		{"crash with a backend error", sessionRun{result: crash, err: stderrors.New("exit status 1"), execCtx: context.Background()}, true},
		{"finished", sessionRun{execCtx: context.Background()}, false},
		{"graceful abort", sessionRun{result: LLMAgentRunResult{ExitCode: exitCodeGracefulAbort}, execCtx: context.Background()}, false},
		{"exit 0 without finishing", sessionRun{result: LLMAgentRunResult{ExitCode: 1, AbnormalEnd: "hook_stopped"}, execCtx: context.Background()}, false},
		{"watchdog", sessionRun{result: crash, execCtx: context.Background(), progress: executionProgressWatchdogResult{Blocked: true}}, false},
		{"deadline", sessionRun{result: crash, execCtx: expired}, false},
		{"cancelled", sessionRun{result: crash, execCtx: cancelled}, false},
		{"review lost", sessionRun{result: crash, execCtx: context.Background(), reviewLost: true}, false},
	} {
		if got := tc.run.crashed(); got != tc.want {
			t.Errorf("%s: crashed() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestSettleSharedCrash_LeavesRecognisedFailuresToTheirOwnPath(t *testing.T) {
	const alike = "alike"
	for name, failure := range map[string]struct{ output, diagnostic string }{
		"quota":       {`{"type":"error","message":"You've hit your usage limit. Upgrade to Pro."}`, alike},
		"unavailable": {"thread/start failed: error creating thread: Codex cannot access session files under .codex/sessions (permission denied)", alike},
		"prompt size": {`{"type":"error","message":"Input exceeds the maximum length of 1048576 characters."}`, alike},
		// A conversation that outgrew its context window is its task's problem too.
		"size after work": {`{"type":"item.completed","item":{"id":"item_0","type":"agent_message","text":"Reading."}}` + "\n" + codexRefusalEvent, alike},
		// ACPX withholds that output; its masked error carries the provider's words.
		"size after work over ACP": {"", "Input exceeds the maximum length of 1048576 characters"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFleet(t)
			for i := range 4 {
				config := SupervisorConfig{ProjectRoot: f.root, CLIName: fleetCLI, AgentID: fmt.Sprintf("coder-%d", i%2+1)}
				launch := &sessionLaunch{crash: &providersignal.SessionCrash{AgentID: config.AgentID, TaskID: config.AgentID, ExitCode: 1, Diagnostic: failure.diagnostic, EndedAt: time.Now()}}
				settleSharedCrash(config, launch, failure.output)
				if launch.sharedCrash {
					t.Fatal("a recognised failure was called shared")
				}
			}
			if fileExists(t, providersignal.CrashEvidencePath(f.root, fleetCLI)) || f.blocked() {
				t.Fatal("a recognised failure counted against the provider")
			}
		})
	}
}

// ACPX withholds unclassified output; its masked error still tells failures apart.
func TestSessionRunLastDiagnostic(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  sessionRun
		want string
	}{
		{"output first", sessionRun{result: LLMAgentRunResult{Output: "first\nlast\n\n"}, err: stderrors.New("exit status 1")}, "last"},
		{"the backend's error when it printed nothing", sessionRun{err: stderrors.New("acpx prompt: service degraded")}, "acpx prompt: service degraded"},
		{"neither", sessionRun{}, ""},
	} {
		if got := tc.run.lastDiagnostic(); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A launch that did not happen gives back its own charge only.
func TestSpinningTrackerRefundKeepsEarlierExecutions(t *testing.T) {
	spin := newSpinningTracker()
	for want := 1; want <= 2; want++ {
		if got := spin.Track(spinKey(""), "same"); got != want {
			t.Fatalf("count = %d, want %d", got, want)
		}
	}
	for range 5 {
		spin.Track(spinKey(""), "same")
		spin.refund(spinKey(""))
	}
	if got := spin.Track(orchestratorSpinKey, "same"); got != 3 {
		t.Errorf("count after refunded launches = %d, want 3", got)
	}
	spin.refund(spinKey("never-tracked"))
	if got := spin.Track("never-tracked", "same"); got != 1 {
		t.Errorf("a refund without a charge left count %d, want 1", got)
	}
}

// turnFixture is a supervisor lifetime over a fleet project, for one role and
// a wait that does nothing.
func turnFixture(t *testing.T, f *fleet, role string) *supervisorLifetime {
	t.Helper()
	previous := newSupervisorDelayTimer
	newSupervisorDelayTimer = func(time.Duration) *time.Timer { return time.NewTimer(0) }
	t.Cleanup(func() { newSupervisorDelayTimer = previous })
	ctx := t.Context()
	lt, err := newSupervisorLifetime(ctx, ctx, func() {}, SupervisorConfig{
		AgentID: role + "-1", Role: role, ProjectRoot: f.root, StatePath: f.statePath, LogPath: paths.New(f.root).LogPath(),
		SpecsDir: filepath.Join(f.root, "specs"), CLIName: fleetCLI, LLMAgent: f.provider, ExecutionTimeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []func() error{lt.selectStrategy, lt.register, lt.start} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { lt.shutdown(); lt.unregister() })
	return lt
}

// An unchanged orchestrator that keeps failing, or losing the probe, with its
// provider's fleet never spends the budget that stops the system, and keeps
// the executions without progress it really had (one short of the limit here).
func TestSharedFailuresNeverStopTheSystemThroughTheOrchestrator(t *testing.T) {
	f := newFleet(t)
	lt := turnFixture(t, f, "orchestrator")
	state := f.state(t)
	threshold := effectiveSpinningRestartThreshold(state.Config)
	for range threshold - 1 {
		if stopSpinningOrchestrator(lt.config, state, lt.trackers.spin) {
			t.Fatal("stopped below its threshold")
		}
	}
	for round := range 3 * threshold {
		if stopSpinningOrchestrator(lt.config, state, lt.trackers.spin) {
			t.Fatalf("round %d: a failure of the provider stopped the system", round)
		}
		turn := &supervisorTurn{stateBefore: state, exitCode: 1, sharedCrash: true}
		var err error
		if round%2 == 0 {
			_, err = lt.recoverFromCrash(turn, false)
		} else {
			_, err = lt.releaseUnstarted(turn, false, true) // another agent holds the probe
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if mode := f.state(t).Config.Mode; mode == models.SystemModeStopped {
		t.Fatal("the system is stopped")
	}

	// Its own executions without progress still count: one more reaches the
	// limit, the next one passes it.
	if stopSpinningOrchestrator(lt.config, state, lt.trackers.spin) {
		t.Fatal("stopped at its threshold, not past it")
	}
	if !stopSpinningOrchestrator(lt.config, state, lt.trackers.spin) {
		t.Fatal("refunded launches erased the orchestrator's real spinning")
	}
}

// Who pays is decided when the session is settled: a lift between that and the
// crash policy changes nothing, and neither does a block raised in between.
func TestRecoverFromCrashChargesByTheSettledDisposition(t *testing.T) {
	for _, shared := range []bool{true, false} {
		t.Run(fmt.Sprintf("shared=%v", shared), func(t *testing.T) {
			f := newFleet(t, "task-a")
			lt := turnFixture(t, f, models.RoleCoder)
			state := f.state(t)
			if !shared { // a block that now stands does not excuse this crash
				for i := range 3 {
					agent := fmt.Sprintf("coder-%d", i%2+2)
					if _, err := providersignal.RecordSessionCrash(f.root, fleetCLI, providersignal.SessionCrash{AgentID: agent, TaskID: agent, ExitCode: 1, EndedAt: time.Now()}); err != nil {
						t.Fatal(err)
					}
				}
				if !f.blocked() {
					t.Fatal("fixture: no block")
				}
			}

			lt.trackers.spin.Track("task-a", "same")
			if _, err := lt.recoverFromCrash(&supervisorTurn{taskID: "task-a", effectiveTask: "task-a", stateBefore: state, exitCode: 1, output: "service degraded", sharedCrash: shared}, false); err != nil {
				t.Fatal(err)
			}

			want := 1
			if shared {
				want = 0
			}
			if got := lt.trackers.crash.byTask["task-a"].Count; got != want {
				t.Errorf("crashes charged = %d, want %d", got, want)
			}
			if got := lt.trackers.spin.byTask["task-a"].Count; got != want {
				t.Errorf("executions charged = %d, want %d", got, want)
			}
		})
	}
}

// A supervisor whose wait began before the block claims nothing under it, and
// only shared crashes make it wait: an exhausted quota still ends it.
func TestBlockedSupervisorClaimsNothing(t *testing.T) {
	f := newFleet(t, "task-a")
	lt := turnFixture(t, f, models.RoleCoder)
	for i := range 3 {
		agent := fmt.Sprintf("coder-%d", i%2+2)
		if _, err := providersignal.RecordSessionCrash(f.root, fleetCLI, providersignal.SessionCrash{AgentID: agent, TaskID: agent, ExitCode: 1, EndedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if flow, err := lt.awaitWork(); flow != flowContinue || err != nil {
		t.Errorf("awaitWork with work waiting = %v, %v; want the loop top, before a claim", flow, err)
	}
	if flow, err := lt.admitIteration(); flow != flowContinue || err != nil {
		t.Errorf("loop top under shared crashes = %v, %v; want to wait", flow, err)
	}
	if err := providersignal.RaiseQuotaExhaustion(f.root, &providersignal.QuotaExhaustion{Provider: fleetCLI, Message: "limit"}); err != nil {
		t.Fatal(err)
	}
	if flow, err := lt.admitIteration(); flow != flowExit || err != nil {
		t.Errorf("loop top under an exhausted quota = %v, %v; want to end", flow, err)
	}
}

// interactiveSession is a backend whose interactive session does what end says.
type interactiveSession struct {
	LLMAgent
	end func(ctx context.Context, gate LLMAgentLaunchGate) (int, error)
}

func (s interactiveSession) RunInteractive(ctx context.Context, req LLMAgentInteractiveRequest) (int, error) {
	return s.end(ctx, req.LaunchGate)
}

// An interactive session that failed by itself counts; one a human or the
// supervisor ended, or that never started, does not.
func TestInteractiveSessionEndsAsCrashEvidence(t *testing.T) {
	started := func(ctx context.Context, gate LLMAgentLaunchGate, exitCode int) (int, error) {
		if err := gate.launch(ctx, func() error { return nil }); err != nil {
			return 0, err
		}
		return exitCode, nil
	}
	for _, tc := range []struct {
		name string
		end  func(ctx context.Context, cancel func(), gate LLMAgentLaunchGate) (int, error)
		want bool
	}{
		{"crash", func(ctx context.Context, _ func(), gate LLMAgentLaunchGate) (int, error) {
			return started(ctx, gate, 1)
		}, true},
		{"finished", func(ctx context.Context, _ func(), gate LLMAgentLaunchGate) (int, error) {
			return started(ctx, gate, 0)
		}, false},
		{"graceful abort", func(ctx context.Context, _ func(), gate LLMAgentLaunchGate) (int, error) {
			return started(ctx, gate, exitCodeGracefulAbort)
		}, false},
		{"cancelled", func(ctx context.Context, cancel func(), gate LLMAgentLaunchGate) (int, error) {
			exitCode, err := started(ctx, gate, 1)
			cancel()
			return exitCode, err
		}, false},
		{"never started", func(context.Context, func(), LLMAgentLaunchGate) (int, error) {
			return 1, stderrors.New("not supported")
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFleet(t)
			config := turnFixture(t, f, models.RoleCoder).config
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			config.Interactive = true
			config.LLMAgent = interactiveSession{end: func(ctx context.Context, gate LLMAgentLaunchGate) (int, error) { return tc.end(ctx, cancel, gate) }}

			_, _, _ = executeAgent(ctx, config, "prompt", nil, "", f.state(t).Config)

			if got := fileExists(t, providersignal.CrashEvidencePath(f.root, fleetCLI)); got != tc.want {
				t.Errorf("crash evidence recorded = %v, want %v", got, tc.want)
			}
		})
	}
}

// blockThenExpire leaves f's provider with a shared-crash block whose hold ended.
func (f *fleet) blockThenExpire(t *testing.T) {
	t.Helper()
	for i := range 3 {
		agent := fmt.Sprintf("other-%d", i%2)
		if _, err := providersignal.RecordSessionCrash(f.root, fleetCLI, providersignal.SessionCrash{AgentID: agent, TaskID: agent, ExitCode: 1, EndedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	f.expireBlock(t)
}

func (f *fleet) admit(t *testing.T, agentID string, want providersignal.QuotaAdmission) {
	t.Helper()
	got, err := providersignal.AdmitQuotaStart(f.root, fleetCLI, agentID)
	if err != nil || got.Admission != want {
		t.Fatalf("admission of %s = %+v, %v; want %v", agentID, got, err, want)
	}
}

// A supervisor at its loop top runs no backend, so a probe it still holds is one
// whose cleanup failed: it must not wait for itself. A peer's probe is running.
func TestLoopTopWaitsForAPeersProbeOnly(t *testing.T) {
	for _, tc := range []struct {
		holder string
		want   loopFlow
	}{{"coder-1", flowProceed}, {"coder-2", flowContinue}} {
		t.Run(tc.holder, func(t *testing.T) {
			f := newFleet(t, "task-a")
			lt := turnFixture(t, f, models.RoleCoder) // coder-1
			f.blockThenExpire(t)
			f.admit(t, tc.holder, providersignal.QuotaProbe)

			if flow, err := lt.admitIteration(); flow != tc.want || err != nil {
				t.Fatalf("loop top = %v, %v; want %v", flow, err, tc.want)
			}

			if held := fileExists(t, providersignal.QuotaProbePath(f.root, fleetCLI)); held != (tc.want == flowContinue) {
				t.Errorf("probe of %s still held = %v", tc.holder, held)
			}
		})
	}
}
