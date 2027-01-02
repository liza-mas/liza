package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/filelock"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/providersignal"
	"github.com/liza-mas/liza/internal/testhelpers"
)

const policyRefusalEvents = policyRefusalError + "\n" + policyRefusalTurn

// The same lines are a refusal only where the provider prints its own events:
// anywhere else the session may have quoted them.
func TestCLIAgentReadsAPolicyRefusalOnlyFromItsEvents(t *testing.T) {
	for _, tc := range []struct {
		name, stdout, stderr, exit string
		logged                     bool
		want                       string
	}{
		{name: "events", stdout: policyRefusalActivity + policyRefusalEvents, exit: "1", logged: true, want: policyRefusalWording},
		{name: "same lines in plain output", stdout: policyRefusalEvents, exit: "1"},
		{name: "same lines on stderr", stdout: policyRefusalActivity, stderr: policyRefusalEvents + "\n", exit: "1", logged: true},
		{name: "exit 1 alone", stdout: policyRefusalActivity, exit: "1", logged: true},
		{name: "finished session", stdout: policyRefusalEvents, exit: "0", logged: true},
		// Exit 0 with a quota failure is reported as a failed run, so its
		// refusal must not be lost with it.
		{name: "quota on exit 0", stdout: policyRefusalEvents, stderr: "You've hit your usage limit.\n", exit: "0", logged: true, want: policyRefusalWording},
	} {
		t.Run(tc.name, func(t *testing.T) {
			newCodexStub(t, tc.stdout, tc.stderr, tc.exit)
			agent := NewCLIAgent("")
			if tc.logged {
				agent = loggedCLIAgent(t)
			}
			result, err := agent.Run(context.Background(), LLMAgentRunRequest{
				BackendName: "codex", AgentID: "coder-1", TaskID: "task-1", Prompt: "prompt", ProjectRoot: t.TempDir(), LaunchGate: immediateLaunchGate,
			})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if result.PolicyRefusal != tc.want {
				t.Fatalf("PolicyRefusal = %q, want %q (exit %d)", result.PolicyRefusal, tc.want, result.ExitCode)
			}
		})
	}
}

func TestPrintsEventsReadsTheStartedCommand(t *testing.T) {
	for _, tc := range []struct {
		backend string
		args    []string
		want    bool
	}{
		{"codex", []string{"codex", "exec", "--json", "-"}, true},
		{"codex", []string{"codex", "exec", "-"}, false},
		{"claude", []string{"claude", "-p", "--output-format", "stream-json"}, true},
		{"claude", []string{"claude", "-p"}, false},
		{"gemini", []string{"gemini", "--output-format", "stream-json"}, false},
	} {
		if got := printsEvents(tc.backend, tc.args); got != tc.want {
			t.Errorf("printsEvents(%s, %v) = %v, want %v", tc.backend, tc.args, got, tc.want)
		}
	}
}

// acpx prints its failures on stderr. What the session wrote arrives on stdout.
func TestACPXAgentReadsAPolicyRefusalOnlyFromItsStderrEvents(t *testing.T) {
	chunk := `{"params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"text":"` + strings.ReplaceAll(policyRefusalError, `"`, `\"`) + `"}}}}`
	for _, tc := range []struct{ name, stdout, stderr, want string }{
		{"error event", "", policyRefusalError, policyRefusalWording},
		{"assistant text", chunk, "acpx failed", ""},
		{"event line on stdout", policyRefusalError, "acpx failed", ""},
		{"plain stderr", "", policyRefusalText, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, binDir := t.TempDir(), t.TempDir()
			writeTestFile(t, filepath.Join(dir, "stdout"), tc.stdout+"\n")
			writeTestFile(t, filepath.Join(dir, "stderr"), tc.stderr+"\n")
			testhelpers.WriteShellStub(t, filepath.Join(binDir, "acpx"), `#!/bin/sh
case "$*" in
  *" prompt "*)
    cat > /dev/null
    cat "`+dir+`/stdout"
    cat "`+dir+`/stderr" >&2
    exit 7
    ;;
esac
exit 0
`)
			t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			result, err := NewACPXAgent("").Run(context.Background(), LLMAgentRunRequest{
				BackendName: "codex-acp", AgentID: "coder-1", TaskID: "task-1", Prompt: "prompt", ProjectRoot: t.TempDir(), LaunchGate: immediateLaunchGate,
			})
			if err == nil || result.ExitCode == 0 {
				t.Fatalf("Run = exit %d, %v; want a failure", result.ExitCode, err)
			}
			if result.PolicyRefusal != tc.want {
				t.Fatalf("PolicyRefusal = %q, want %q", result.PolicyRefusal, tc.want)
			}
			if strings.Contains(result.Output+err.Error(), "provider.invalid") {
				t.Fatal("the withheld output carries the provider's text")
			}
		})
	}
}

// refusedTurn is a supervisor whose session on the fixture's task was refused.
func refusedTurn(t *testing.T, f *watchdogFixture) (*supervisorLifetime, *supervisorTurn) {
	t.Helper()
	return &supervisorLifetime{config: f.config(t, "codex", nil), bb: f.bb},
		&supervisorTurn{taskID: f.taskID, effectiveTask: f.taskID, exitCode: 1, policyRefusal: policyRefusalWording}
}

func (f *watchdogFixture) mode(t *testing.T) models.SystemMode {
	t.Helper()
	state, err := f.bb.Read()
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	return state.Config.Mode
}

// lateCheckpoint is a write of the refused session itself: it moves the task's
// transition ID while the same agent still executes it.
func lateCheckpoint(_ *models.State, task *models.Task) {
	task.History = append(task.History, models.TaskHistoryEntry{Time: time.Now().UTC(), Event: models.TaskEventPreExecutionCheckpoint, Agent: task.AssignedTo})
}

// A task that changed under the hold is read again: only one that this agent no
// longer works is left alone, and one it cannot hold pauses the run.
func TestHoldPolicyRefusalFollowsTheTask(t *testing.T) {
	for _, tc := range []struct {
		name       string
		move       func(*models.State, *models.Task)
		moves      int
		wantStatus models.TaskStatus
		wantOwner  string
		wantPaused bool
		wantAlert  string
	}{
		{name: "late checkpoint", move: lateCheckpoint, moves: 1, wantStatus: models.TaskStatusBlocked},
		{name: "checkpoints without end", move: lateCheckpoint, moves: 100, wantStatus: models.TaskStatusImplementing, wantOwner: "coder-1", wantPaused: true, wantAlert: "task-1 could not be blocked"},
		{name: "submitted", move: submitForReview, moves: 1, wantStatus: models.TaskStatusReadyForReview, wantOwner: "coder-1", wantAlert: "after task-1 had moved on"},
		{name: "reassigned", move: reassignToSecondCoder, moves: 1, wantStatus: models.TaskStatusImplementing, wantOwner: "coder-2", wantAlert: "after task-1 had moved on"},
		{name: "registration replaced", move: replaceRegistration, moves: 1, wantStatus: models.TaskStatusImplementing, wantOwner: "coder-1", wantPaused: true, wantAlert: "task-1 could not be blocked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newWatchdogFixture(t)
			lt, turn := refusedTurn(t, f)
			attempts := 0
			setBlockInterleaving(t, func() {
				if attempts++; attempts <= tc.moves {
					f.moveTask(t, tc.move)
				}
			})

			refused, err := lt.holdPolicyRefusal(turn)

			if !refused || err != nil {
				t.Fatalf("holdPolicyRefusal = %v, %v; want a refused turn", refused, err)
			}
			if attempts > policyRefusalHoldAttempts {
				t.Errorf("block attempts = %d, want at most %d", attempts, policyRefusalHoldAttempts)
			}
			task := f.task(t)
			owner := ""
			if task.AssignedTo != nil {
				owner = *task.AssignedTo
			}
			if task.Status != tc.wantStatus || owner != tc.wantOwner {
				t.Errorf("task = %s owned by %q, want %s owned by %q", task.Status, owner, tc.wantStatus, tc.wantOwner)
			}
			if paused := f.mode(t) == models.SystemModePaused; paused != tc.wantPaused {
				t.Errorf("run paused = %v, want %v", paused, tc.wantPaused)
			}
			alerts := readAlerts(t, f.projectRoot)
			if tc.wantAlert == "" {
				// The ask on the task notifies; an alert here would be a second.
				requireHeldForAHuman(t, task)
				if alerts != "" {
					t.Errorf("a held task also raised an alert:\n%s", alerts)
				}
				return
			}
			if strings.Count(alerts, alertCategoryPolicyRefusal) != 1 || !strings.Contains(alerts, tc.wantAlert) || !strings.Contains(alerts, policyRefusalWording) {
				t.Errorf("alerts = %q, want one naming %q and the refusal", alerts, tc.wantAlert)
			}
		})
	}
}

// Outcomes of a turn that leaves no task to block.
func TestHoldPolicyRefusalWithoutATask(t *testing.T) {
	for _, mode := range []models.SystemMode{models.SystemModeRunning, models.SystemModeCircuitBreakerTripped, models.SystemModeStopped} {
		t.Run(string(mode), func(t *testing.T) {
			f := newWatchdogFixture(t)
			f.moveTask(t, func(state *models.State, _ *models.Task) { state.Config.Mode = mode })
			lt, turn := refusedTurn(t, f)
			turn.taskID, turn.effectiveTask = "", ""

			if refused, err := lt.holdPolicyRefusal(turn); !refused || err != nil {
				t.Fatalf("holdPolicyRefusal = %v, %v; want a refused turn", refused, err)
			}
			want := mode // a run that already offers nothing keeps its own mode
			if mode == models.SystemModeRunning {
				want = models.SystemModePaused
			}
			if got := f.mode(t); got != want {
				t.Errorf("mode = %s, want %s", got, want)
			}
		})
	}

	t.Run("state unreadable", func(t *testing.T) {
		f := newWatchdogFixture(t)
		lt, turn := refusedTurn(t, f)
		writeTestFile(t, f.statePath, "tasks: [")
		if refused, err := lt.holdPolicyRefusal(turn); !refused || err == nil {
			t.Fatalf("holdPolicyRefusal = %v, %v; want an error, so that the claim is not released", refused, err)
		}
	})
}

func TestHoldPolicyRefusalLeavesOtherTurnsAlone(t *testing.T) {
	for name, ended := range map[string]struct {
		refusal  string
		exitCode int
	}{
		"no refusal":     {"", 1},
		"finished":       {policyRefusalWording, 0},
		"graceful abort": {policyRefusalWording, exitCodeGracefulAbort},
	} {
		t.Run(name, func(t *testing.T) {
			f := newWatchdogFixture(t)
			lt, turn := refusedTurn(t, f)
			turn.policyRefusal = ""
			session := &agentSession{config: lt.config, taskID: f.taskID, launch: &sessionLaunch{}}
			session.observe(sessionRun{result: LLMAgentRunResult{ExitCode: ended.exitCode, PolicyRefusal: ended.refusal}, execCtx: context.Background()})
			lt.recordPolicyRefusal(turn, session.launch)
			if refused, err := lt.holdPolicyRefusal(turn); refused || err != nil {
				t.Fatalf("holdPolicyRefusal = %v, %v; want the turn left to its own policy", refused, err)
			}
			if task := f.task(t); task.Status != models.TaskStatusImplementing || f.mode(t) == models.SystemModePaused {
				t.Fatalf("task = %s, mode %s; want nothing held", task.Status, f.mode(t))
			}
		})
	}
}

// A quota or an outage beside the refusal changes nothing for the task, and
// still stops the provider's agents.
func TestRunSupervisorHoldsRefusedWorkBesideAProviderFailure(t *testing.T) {
	for _, tc := range []struct {
		name, stderr string
		signalled    func(root string) bool
	}{
		{"quota", "You've hit your usage limit.\n", func(root string) bool { return providersignal.CheckQuotaSignal(root, "codex") }},
		{"outage", "thread/start failed: error creating thread: Codex cannot access session files under .codex/sessions (permission denied)\n", func(root string) bool {
			return providersignal.CheckProviderUnavailableSignal(root, "codex", providerKeysOfConfig(models.Config{}))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := newCodexStub(t, policyRefusalActivity+policyRefusalEvents, tc.stderr, "1")
			run := newSizeRoleRun(t, false, "codex", nil)
			run.run(t, loggedCLIAgent(t))
			if got := stub.count(t); got != 1 {
				t.Errorf("provider starts = %d, want 1", got)
			}
			requireHeldForAHuman(t, run.task(t))
			if !tc.signalled(run.projectRoot) {
				t.Error("the provider failure was lost with the refusal")
			}
		})
	}
}

// The exact events in plain output, and a crash that says nothing, keep the
// crash policy.
func TestRunSupervisorKeepsTheCrashPolicyWithoutARefusalEvent(t *testing.T) {
	for _, tc := range []struct {
		name, stdout string
		logged       bool
	}{
		{"refusal quoted in plain output", policyRefusalEvents, false},
		{"exit 1 alone", policyRefusalActivity, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := newCodexStub(t, tc.stdout, "", "1")
			agent := NewCLIAgent("")
			if tc.logged {
				agent = loggedCLIAgent(t)
			}
			run := newSizeRoleRun(t, false, "codex", nil)
			run.run(t, agent)
			if got := stub.count(t); got != 2 {
				t.Errorf("provider starts = %d, want the crash threshold's 2", got)
			}
			if reason := run.blockedReason(t); !strings.Contains(reason, "crash restart loop detected") {
				t.Errorf("reason = %q, want the crash loop", reason)
			}
		})
	}
}

// A CLI that hangs after the refusal is stopped by the watchdog. The turn still
// ends as a refusal, with the claim held for the block that follows.
func TestExecuteLaunchKeepsTheRefusalOfAStalledSession(t *testing.T) {
	f := newWatchdogFixture(t)
	binDir := t.TempDir()
	events := filepath.Join(binDir, "events")
	writeTestFile(t, events, policyRefusalActivity+policyRefusalEvents+"\n")
	testhelpers.WriteShellStub(t, filepath.Join(binDir, "codex"), "#!/bin/sh\n"+fakeCodexHookDiscovery+`cat "`+events+`"
exec sleep 60
`)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	config := f.config(t, "codex", nil)
	config.LLMAgent, config.ExecutionTimeout = loggedCLIAgent(t), 30*time.Second
	config.LogPath = paths.New(f.projectRoot).LogPath()
	// This test launches a real process, including Codex hook discovery. Give it
	// time to print its refusal under the race detector before testing the stall.
	config.ExecutionProgressTimeout = 2 * time.Second

	launch := &sessionLaunch{}
	started := time.Now()
	exitCode, _, _, err := executeLaunch(context.Background(), config, "prompt", nil, f.taskID, models.Config{}, launch)
	elapsed := time.Since(started)

	if err != nil || exitCode == 0 || launch.policyRefusal != policyRefusalWording {
		t.Fatalf("executeLaunch = exit %d, %v, refusal %q; want a refused session", exitCode, err, launch.policyRefusal)
	}
	if !strings.Contains(readAlerts(t, f.projectRoot), alertCategoryProgressTimeout) {
		t.Fatal("expected the progress watchdog to stop the stalled session")
	}
	if elapsed >= config.ExecutionTimeout/2 {
		t.Fatalf("stalled session lasted %s, want watchdog cancellation before %s", elapsed, config.ExecutionTimeout/2)
	}
	if task := f.task(t); task.Status != models.TaskStatusImplementing || task.AssignedTo == nil {
		t.Fatalf("task = %s assigned %v, want the claim still held", task.Status, task.AssignedTo)
	}
}

// A reviewer's slot is its work only while it reviews. Waiting for a
// resubmission, it stays recorded on a task its doer executes.
func TestCompleteTurnHoldsARefusedReviewOnlyWhileItReviews(t *testing.T) {
	reviewerTurn := func(t *testing.T, f *watchdogFixture) (*supervisorLifetime, *supervisorTurn) {
		lt, turn := refusedTurn(t, f)
		lt.config.AgentID, lt.config.Role = blockReviewerID, models.RoleCodeReviewer
		lt.config.Authority = testSupervisorAuthority(t, f.bb, blockReviewerID)
		lt.trackers = newLoopTrackers()
		turn.stateBefore = &models.State{}
		return lt, turn
	}
	for _, status := range []models.TaskStatus{models.TaskStatusReviewing, models.TaskStatusReviewingCode2} {
		t.Run(string(status), func(t *testing.T) {
			f := newWatchdogFixture(t)
			f.setUnderReview(t, status, f.holdReview)
			lt, turn := reviewerTurn(t, f)
			if flow, err := lt.completeTurn(turn); flow != flowContinue || err != nil {
				t.Fatalf("completeTurn = %v, %v", flow, err)
			}
			requireHeldForAHuman(t, f.task(t))
			assertBlockedOutOfReview(t, f, policyRefusalWording)
		})
	}

	t.Run("waiting for the doer's resubmission", func(t *testing.T) {
		f := newWatchdogFixture(t)
		f.moveTask(t, func(state *models.State, task *models.Task) {
			f.holdReview(state, task)
			reviewer := state.Agents[blockReviewerID]
			reviewer.Status = models.AgentStatusWaiting
			state.Agents[blockReviewerID] = reviewer
		})
		writeTestFile(t, filepath.Join(f.worktreeDir, "unsaved.txt"), "doer's edit\n")
		lt, turn := reviewerTurn(t, f)

		if flow, err := lt.completeTurn(turn); flow != flowContinue || err != nil {
			t.Fatalf("completeTurn = %v, %v", flow, err)
		}

		task := f.task(t)
		if task.Status != models.TaskStatusImplementing || task.AssignedTo == nil || *task.AssignedTo != f.agentID {
			t.Fatalf("task = %s assigned %v, want the doer still executing it", task.Status, task.AssignedTo)
		}
		if task.ReviewingBy != nil {
			t.Errorf("reviewing_by = %s, want the reservation given up", *task.ReviewingBy)
		}
		state, err := f.bb.Read()
		if err != nil {
			t.Fatalf("read state: %v", err)
		}
		if doer := state.Agents[f.agentID]; doer.Status != models.AgentStatusWorking || doer.CurrentTask == nil || *doer.CurrentTask != f.taskID {
			t.Errorf("doer = %s on %v, want it still working", doer.Status, doer.CurrentTask)
		}
		if head := testhelpers.MustGit(t, f.worktreeDir, "rev-parse", "HEAD"); strings.TrimSpace(head) != f.baseCommit || !fileExists(t, filepath.Join(f.worktreeDir, "unsaved.txt")) {
			t.Error("the reviewer's refusal touched the doer's worktree")
		}
		if alerts := readAlerts(t, f.projectRoot); strings.Count(alerts, alertCategoryPolicyRefusal) != 1 {
			t.Errorf("alerts = %q, want one", alerts)
		}
	})
}

// requireHeldAtExit checks a refusal settled by the supervisor's exit: held
// before any release, and told to a person once.
func requireHeldAtExit(t *testing.T, f *watchdogFixture) {
	t.Helper()
	task := f.task(t)
	requireHeldForAHuman(t, task)
	for _, entry := range task.History {
		if entry.Event == models.TaskEventClaimReleased {
			t.Errorf("the claim was released before the hold: %+v", entry)
		}
	}
	if alerts := readAlerts(t, f.projectRoot); strings.Contains(alerts, alertCategoryPolicyRefusal) {
		t.Errorf("the held task also raised an alert:\n%s", alerts)
	}
	state, err := f.bb.Read()
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	if _, registered := state.Agents[f.agentID]; registered {
		t.Error("the supervisor left its registration behind")
	}
}

// The state lock is out of reach when the turn ends and free again at the exit,
// which would release the claim.
func TestSupervisorExitHoldsARefusalTheTurnCouldNot(t *testing.T) {
	f := newWatchdogFixture(t)
	lt, turn := refusedTurn(t, f)
	lt.bb, lt.trackers, lt.authority = db.For(f.statePath).WithLockTimeout(20*time.Millisecond), newLoopTrackers(), lt.config.Authority
	turn.policyRefusal, turn.stateBefore = "", &models.State{}
	lt.recordPolicyRefusal(turn, &sessionLaunch{policyRefusal: policyRefusalWording})
	held, acquired, err := filelock.New(f.statePath).TryHold("test")
	if err != nil || !acquired {
		t.Fatalf("hold the state lock: %v, %v", acquired, err)
	}

	flow, turnErr := lt.completeTurn(turn)
	if err := held.Release(); err != nil {
		t.Fatalf("release the state lock: %v", err)
	}
	if flow != flowExit || turnErr == nil {
		t.Fatalf("completeTurn = %v, %v; want an exit with the error", flow, turnErr)
	}
	lt.unregister()

	requireHeldAtExit(t, f)
}

// While the state stays out of reach nothing is released, and one alert says so.
func TestSupervisorExitKeepsTheClaimOfARefusalItCannotHold(t *testing.T) {
	f := newWatchdogFixture(t)
	lt, turn := refusedTurn(t, f)
	lt.authority, lt.refusedTurn = lt.config.Authority, turn
	readable, err := os.ReadFile(f.statePath)
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	writeTestFile(t, f.statePath, "tasks: [")

	lt.unregister()

	writeTestFile(t, f.statePath, string(readable))
	if task := f.task(t); task.Status != models.TaskStatusImplementing || task.AssignedTo == nil {
		t.Errorf("task = %s assigned %v, want its claim kept", task.Status, task.AssignedTo)
	}
	alerts := readAlerts(t, f.projectRoot)
	if strings.Count(alerts, alertCategoryPolicyRefusal) != 1 || !strings.Contains(alerts, "was not released") {
		t.Errorf("alerts = %q, want one that says the claim was kept", alerts)
	}
}

// A verdict replay that fails after the session ends the supervisor with its
// error, and the refusal of that session is still held.
func TestRunSupervisorHoldsARefusalWhenTheVerdictReplayFails(t *testing.T) {
	stub := newCodexStub(t, policyRefusalActivity+policyRefusalEvents, "", "1")
	run := newSizeRoleRun(t, false, "codex", nil)
	outbox := filepath.Join(filepath.Dir(run.statePath), "pending-verdicts")
	ctx, cancel := context.WithTimeout(context.Background(), supervisorRunHangGuard)
	defer cancel()

	err := RunSupervisor(ctx, SupervisorConfig{
		AgentID: run.agentID, Role: models.RoleCoder, ProjectRoot: run.projectRoot, StatePath: run.statePath, LogPath: paths.New(run.projectRoot).LogPath(),
		SpecsDir: filepath.Join(run.projectRoot, "specs"), CLIName: "codex", ExecutionTimeout: 10 * time.Second,
		LLMAgent: declaringProvider{LLMAgent: loggedCLIAgent(t), declare: func() { writeTestFile(t, outbox, "not a directory") }},
	})

	if err == nil || !strings.Contains(err.Error(), "replay reached verdicts") {
		t.Fatalf("RunSupervisor = %v, want the replay error", err)
	}
	if got := stub.count(t); got != 1 {
		t.Errorf("provider starts = %d, want 1", got)
	}
	requireHeldAtExit(t, run.watchdogFixture)
	requireNoProviderText(t, run.projectRoot, run.statePath)
}

// A turn given up for another reason, such as a claim reported lost, settles
// its refusal before the release too.
func TestReleaseUncompletedHoldsARefusalFirst(t *testing.T) {
	f := newWatchdogFixture(t)
	lt, turn := refusedTurn(t, f)
	lt.trackers, lt.supervisorCtx = newLoopTrackers(), context.Background()
	turn.policyRefusal = ""
	lt.recordPolicyRefusal(turn, &sessionLaunch{policyRefusal: policyRefusalWording})

	if _, err := lt.releaseUncompleted(turn, func() error {
		requireHeldForAHuman(t, f.task(t))
		return nil
	}); err != nil {
		t.Fatalf("releaseUncompleted: %v", err)
	}
	if lt.refusedTurn != nil {
		t.Error("the settled refusal is still recorded")
	}
}

// A deep review that hangs after its refusal reaches its deadline with the
// claim still held, so that the hold and not the deadline settles it.
func TestDeepReviewDeadlineLeavesARefusalToTheHold(t *testing.T) {
	for _, tc := range []struct {
		refusal    string
		wantExit   int
		wantStatus models.TaskStatus
	}{
		{policyRefusalWording, 1, models.TaskStatusImplementing},
		{"", 0, models.TaskStatusBlocked},
	} {
		f := newWatchdogFixture(t)
		config := f.config(t, "codex", nil)
		config.Role = "deep-review-analyst"
		session := &agentSession{config: config, taskID: f.taskID, launch: &sessionLaunch{}}
		run := sessionRun{result: LLMAgentRunResult{ExitCode: 1, PolicyRefusal: tc.refusal}, err: context.DeadlineExceeded, execCtx: context.Background()}
		session.observe(run)
		exitCode, _, err := session.classify(run)
		if err != nil || exitCode != tc.wantExit || f.task(t).Status != tc.wantStatus {
			t.Errorf("refusal %q: classify = %d, %v with the task %s; want exit %d and %s", tc.refusal, exitCode, err, f.task(t).Status, tc.wantExit, tc.wantStatus)
		}
	}
}

// A session refused while it is handed back after its own submit reaches the
// submit deadline. A person is asked once about both: the refusal, and the
// submission whose outcome is unknown.
func TestSubmitDeadlineLeavesARefusalToTheHold(t *testing.T) {
	for name, cause := range map[string]error{
		"hand-back ended":                   errSubmitHandbackEnded,
		"submit interrupted":                errInflightSubmitInterrupted,
		"submit of the hand-back cut short": errHandbackSubmitInterrupted,
	} {
		end := func(t *testing.T, f *watchdogFixture, refusal string) (lt *supervisorLifetime, turn *supervisorTurn, exitCode int) {
			t.Helper()
			lt, turn = refusedTurn(t, f)
			lt.trackers, turn.stateBefore, turn.policyRefusal = newLoopTrackers(), &models.State{}, ""
			execCtx, cancel := context.WithCancelCause(context.Background())
			cancel(cause)
			session := &agentSession{config: lt.config, taskID: f.taskID, launch: &sessionLaunch{}}
			run := sessionRun{result: LLMAgentRunResult{ExitCode: -1, PolicyRefusal: refusal}, execCtx: execCtx}
			session.observe(run)
			exitCode, _, err := session.classify(run)
			if err != nil {
				t.Fatalf("classify: %v", err)
			}
			turn.exitCode = exitCode
			lt.recordPolicyRefusal(turn, session.launch)
			return lt, turn, exitCode
		}
		unknownOutcome := submitDeadlineBlockReason(cause)

		t.Run(name+", refused", func(t *testing.T) {
			f := newWatchdogFixture(t)
			lt, turn, _ := end(t, f, policyRefusalWording)
			if flow, err := lt.completeTurn(turn); flow != flowContinue || err != nil {
				t.Fatalf("completeTurn = %v, %v", flow, err)
			}
			task := f.task(t)
			requireHeldForAHuman(t, task)
			if !strings.Contains(*task.BlockedReason, policyRefusalWording) || !strings.Contains(*task.BlockedReason, unknownOutcome) {
				t.Errorf("reason = %q, want the refusal and the submission's unknown outcome", *task.BlockedReason)
			}
			if human, _ := models.CurrentAwaitingHuman(task); !strings.Contains(human.Ask, "Check its last submission first") {
				t.Errorf("ask = %q, want it to name the submission", human.Ask)
			}
			blocks := 0
			for _, entry := range task.History {
				if entry.Event == models.TaskEventBlocked {
					blocks++
				}
				if entry.Event == models.TaskEventClaimReleased {
					t.Errorf("the claim was released before the hold: %+v", entry)
				}
			}
			if alerts := readAlerts(t, f.projectRoot); blocks != 1 || alerts != "" {
				t.Errorf("blocks = %d, alerts %q; want the one ask", blocks, alerts)
			}
		})

		t.Run(name+", refused after admission", func(t *testing.T) {
			f := newWatchdogFixture(t)
			f.moveTask(t, submitForReview)
			lt, turn, _ := end(t, f, policyRefusalWording)
			if _, err := lt.completeTurn(turn); err != nil {
				t.Fatalf("completeTurn: %v", err)
			}
			if task := f.task(t); task.Status != models.TaskStatusReadyForReview {
				t.Errorf("task = %s, want the admitted submission left in review", task.Status)
			}
			if alerts := readAlerts(t, f.projectRoot); strings.Count(alerts, alertCategoryPolicyRefusal) != 1 {
				t.Errorf("alerts = %q, want one", alerts)
			}
		})

		t.Run(name+", not refused", func(t *testing.T) {
			f := newWatchdogFixture(t)
			_, turn, exitCode := end(t, f, "")
			task := f.task(t)
			if exitCode != 0 || turn.policyRefusal != "" || task.Status != models.TaskStatusBlocked || *task.BlockedReason != unknownOutcome {
				t.Fatalf("exit %d, refusal %q, task %s for %v; want the deadline's own block", exitCode, turn.policyRefusal, task.Status, task.BlockedReason)
			}
			if _, asks := models.CurrentAwaitingHuman(task); asks {
				t.Error("a deadline without a refusal asks a person")
			}
		})
	}
}

// Whatever code the classification returns, a recorded refusal is held before
// the success path can release or retry the work.
func TestCompleteTurnHoldsARefusalClassifiedAsSuccess(t *testing.T) {
	f := newWatchdogFixture(t)
	lt, turn := refusedTurn(t, f)
	lt.trackers, turn.stateBefore, turn.exitCode = newLoopTrackers(), &models.State{}, 0
	if flow, err := lt.completeTurn(turn); flow != flowContinue || err != nil {
		t.Fatalf("completeTurn = %v, %v", flow, err)
	}
	requireHeldForAHuman(t, f.task(t))
}
