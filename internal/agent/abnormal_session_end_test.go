package agent

import (
	"context"
	stderrors "errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// Issue 257: Claude Code exits 0 when a hook stops its session, and says so
// only in the terminal_reason of its final result.

// claudeHookStopped is the issue's final result, with the usage a real one has.
const claudeHookStopped = `{"type":"result","subtype":"success","is_error":false,"terminal_reason":"hook_stopped","stop_reason":"tool_use","result":"","num_turns":11,"usage":{"input_tokens":8,"output_tokens":1433}}`

func claudeResult(terminalReason string) string {
	return fmt.Sprintf(`{"type":"result","subtype":"success","is_error":false,"terminal_reason":%q,"result":"done"}`, terminalReason)
}

// stubExitingZero puts a CLI on PATH that prints output and exits 0. starts
// counts how often it ran.
func stubExitingZero(t *testing.T, cli, output string) (starts func() int) {
	t.Helper()
	bin, record := t.TempDir(), t.TempDir()
	outputFile, startsFile := filepath.Join(record, "output"), filepath.Join(record, "starts")
	if err := os.WriteFile(outputFile, []byte(output+"\n"), 0o600); err != nil {
		t.Fatalf("write stub output: %v", err)
	}
	testhelpers.WriteShellStub(t, filepath.Join(bin, cli), fmt.Sprintf(`#!/bin/sh
if [ "$1" = "--version" ]; then echo '2.1.358 (Claude Code)'; exit 0; fi
echo start >> %q
cat %q
exit 0
`, filepath.ToSlash(startsFile), filepath.ToSlash(outputFile)))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() int {
		content, err := os.ReadFile(startsFile)
		if err != nil && !os.IsNotExist(err) {
			t.Fatalf("read stub starts: %v", err)
		}
		return strings.Count(string(content), "start")
	}
}

func TestCLIAgentReportsAnAbnormalExitZeroAsAFailedRun(t *testing.T) {
	for _, tc := range []struct {
		name, cli, output string
		want              string // the reason reported; empty for a normal end
	}{
		{"hook stopped", "claude", claudeHookStopped, "hook_stopped"},
		{"no usage in the result", "claude", claudeResult("hook_stopped"), "hook_stopped"},
		{"a reason unknown to us", "claude", claudeResult("turn_setup_failed"), "turn_setup_failed"},
		{"a reason that is no plain token", "claude", claudeResult("Stopped: see log"), abnormalEndUnrecognized},
		{"the supervisor's own reason", "claude", claudeResult(abnormalEndActiveBudget), abnormalEndUnrecognized},
		{"the last of several results decides", "claude", claudeResult("completed") + "\n" + claudeHookStopped, "hook_stopped"},

		{"completed", "claude", claudeResult("completed"), ""},
		{"completed after an earlier stop", "claude", claudeHookStopped + "\n" + claudeResult("completed"), ""},
		{"no terminal reason", "claude", `{"type":"result","subtype":"success","is_error":false,"result":"done"}`, ""},
		{"no result", "claude", "plain text", ""},
		{"quoted in a tool result", "claude", fmt.Sprintf(`{"type":"user","message":{"content":[{"type":"tool_result","content":%q}]}}`, claudeHookStopped), ""},
		{"the field on another event after the result", "claude", claudeResult("completed") + "\n" + `{"type":"system","terminal_reason":"hook_stopped"}`, ""},
		{"another CLI printing the same line", "gemini", claudeHookStopped, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubExitingZero(t, tc.cli, tc.output)
			sink := &recordingLLMAgentEventSink{}
			result, err := NewCLIAgent("").Run(context.Background(), LLMAgentRunRequest{
				BackendName: tc.cli, AgentID: "coder-1", ProjectRoot: t.TempDir(), Prompt: "test prompt", EventSink: sink,
				LaunchGate: immediateLaunchGate,
			})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			events := sink.Events()
			if len(events) == 0 || events[len(events)-1].Kind != LLMAgentEventCompleted {
				t.Fatalf("last event is not the completion: %+v", events)
			}
			completed := events[len(events)-1]
			wantExit := 0
			if tc.want != "" {
				wantExit = 1
			}
			if result.ExitCode != wantExit || completed.Payload[llmAgentPayloadExitCode] != wantExit {
				t.Errorf("exit = %d, completed event = %v; want %d in both", result.ExitCode, completed.Payload[llmAgentPayloadExitCode], wantExit)
			}
			if tc.want == "" && completed.Message != "" {
				t.Errorf("a normal end reports %q", completed.Message)
			}
			if !strings.Contains(completed.Message, tc.want) {
				t.Errorf("completed event = %q, want it to name %q", completed.Message, tc.want)
			}
		})
	}
}

// A reason the masker would alter is never published. The decision itself is
// taken on the raw reason: a secret spelled "completed" fails no session.
func TestCLIAgentHidesAMaskedTerminalReason(t *testing.T) {
	for reason, want := range map[string]string{"synthetic_secret": abnormalEndUnrecognized, "hook_stopped": "hook_stopped", "completed": ""} {
		t.Run(reason, func(t *testing.T) {
			stubExitingZero(t, "claude", claudeResult(reason))
			sink := &recordingLLMAgentEventSink{}
			backend := &CLIAgent{masker: newSecretMaskerFromEnv([]string{"FIRST_API_KEY=synthetic_secret", "SECOND_API_KEY=completed"})}
			result, err := backend.Run(context.Background(), LLMAgentRunRequest{
				BackendName: "claude", AgentID: "coder-1", ProjectRoot: t.TempDir(), Prompt: "test prompt", EventSink: sink,
				LaunchGate: immediateLaunchGate,
			})
			if err != nil || result.AbnormalEnd != want {
				t.Fatalf("Run = abnormal end %q, %v; want %q", result.AbnormalEnd, err, want)
			}
			events := sink.Events()
			if completed := fmt.Sprintf("%+v", events[len(events)-1]); strings.Contains(completed, "synthetic_secret") || !strings.Contains(completed, want) {
				t.Errorf("completed event = %s, want it to name %q only", completed, want)
			}
		})
	}
}

// oneSession ends its supervisor after one provider session: at the wait that
// follows it, or at the second start when nothing waits.
type oneSession struct {
	LLMAgent
	cancel   context.CancelFunc
	sessions int
}

func (o *oneSession) Run(ctx context.Context, req LLMAgentRunRequest) (LLMAgentRunResult, error) {
	if o.sessions > 0 {
		o.cancel()
		return LLMAgentRunResult{}, context.Canceled
	}
	o.sessions++
	return o.LLMAgent.Run(ctx, req)
}

// runOneSession runs agentID's supervisor, a new process as far as its
// in-memory counts go, for one provider session at most.
func (r *sizeRoleRun) runOneSession(t *testing.T, agentID, role string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), supervisorRunHangGuard)
	defer cancel()
	backend := &oneSession{LLMAgent: NewCLIAgent(""), cancel: cancel}
	previous := newSupervisorDelayTimer
	newSupervisorDelayTimer = func(time.Duration) *time.Timer {
		if backend.sessions > 0 {
			cancel()
		}
		return time.NewTimer(0)
	}
	defer func() { newSupervisorDelayTimer = previous }()
	err := RunSupervisor(ctx, SupervisorConfig{
		AgentID: agentID, Role: role, ProjectRoot: r.projectRoot, StatePath: r.statePath, LogPath: paths.New(r.projectRoot).LogPath(),
		SpecsDir: filepath.Join(r.projectRoot, "specs"), CLIName: r.cli, LLMAgent: backend, ExecutionTimeout: 10 * time.Second,
	})
	if err != nil && !stderrors.Is(err, context.Canceled) {
		t.Fatalf("RunSupervisor %s: %v", agentID, err)
	}
	// Move past the cooldown a reviewer waits before it claims again a task it
	// just released.
	r.moveTask(t, func(_ *models.State, task *models.Task) {
		for i := range task.History {
			task.History[i].Time = task.History[i].Time.Add(-time.Hour)
		}
	})
}

// The same abnormal end blocks its task on the third session, whichever agents
// ran them, and nobody starts it again.
func TestRunSupervisorBlocksATaskAfterRepeatedAbnormalEnds(t *testing.T) {
	for _, reviewer := range []bool{false, true} {
		t.Run(sizeRoleName(reviewer), func(t *testing.T) {
			run := newSizeRoleRun(t, reviewer, "claude", nil)
			// No single supervisor gets near its own limits.
			run.moveTask(t, func(state *models.State, _ *models.Task) {
				state.Config.CrashRestartThreshold, state.Config.SpinningRestartThreshold = 5, 10
			})
			starts := stubExitingZero(t, "claude", claudeHookStopped)
			agents, role := []string{"coder-1", "coder-2"}, models.RoleCoder
			if reviewer {
				agents, role = []string{blockReviewerID, blockFirstApproverID}, models.RoleCodeReviewer
			}

			for session := range 3 {
				if task := run.task(t); task.Status == models.TaskStatusBlocked {
					t.Fatalf("blocked after %d sessions, want 3", session)
				}
				run.runOneSession(t, agents[session%len(agents)], role)
				if got := starts(); got != session+1 {
					t.Fatalf("provider starts = %d after session %d", got, session+1)
				}
			}
			if reason := run.blockedReason(t); !strings.Contains(reason, "hook_stopped") {
				t.Errorf("blocked_reason does not name the terminal reason: %s", reason)
			}

			run.runOneSession(t, agents[1], role)
			if got := starts(); got != 3 {
				t.Errorf("provider starts = %d, want none after the block", got)
			}
		})
	}
}

// Each abnormal end backs off like a crash, the blocking one included: a stop
// shared by every task must not run through them at full speed. The task's own
// count decides the block, with its reason, even where the crash limit is lower.
func TestRunSupervisorBacksOffAfterAbnormalEnds(t *testing.T) {
	run := newSizeRoleRun(t, false, "claude", nil)
	run.moveTask(t, func(state *models.State, _ *models.Task) {
		state.Config.CrashRestartThreshold, state.Config.SpinningRestartThreshold = 1, 10
	})
	starts := stubExitingZero(t, "claude", claudeHookStopped)
	delays := recordSupervisorDelays(t, nil)

	run.run(t, NewCLIAgent(""))

	want := []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second}
	if got := delays(); !slices.Equal(got, want) || starts() != len(want) {
		t.Fatalf("supervisor delays = %v over %d sessions, want %v", got, starts(), want)
	}
	if reason := run.blockedReason(t); !strings.Contains(reason, "hook_stopped") {
		t.Errorf("reason = %s", reason)
	}
}

// scriptedSessions is a backend whose n-th session, from 1, ends as given.
type scriptedSessions struct {
	LLMAgent
	starts int
	end    func(n int) LLMAgentRunResult
}

func (s *scriptedSessions) Run(context.Context, LLMAgentRunRequest) (LLMAgentRunResult, error) {
	s.starts++
	return s.end(s.starts), nil
}

func hookStoppedRun() LLMAgentRunResult {
	return LLMAgentRunResult{ExitCode: 1, Output: claudeHookStopped, AbnormalEnd: "hook_stopped"}
}

// newAbnormalEndRun is a task whose own supervisor limits stay out of reach.
func newAbnormalEndRun(t *testing.T) *sizeRoleRun {
	t.Helper()
	run := newSizeRoleRun(t, false, "claude", nil)
	run.moveTask(t, func(state *models.State, _ *models.Task) {
		state.Config.CrashRestartThreshold, state.Config.SpinningRestartThreshold = 20, 20
	})
	return run
}

// What a session does before its end decides whether the streak goes on. Each
// script is one supervisor's sessions until the task blocks.
func TestRunSupervisorAbnormalEndStreak(t *testing.T) {
	for _, tc := range []struct {
		name       string
		third      func(*testing.T, *sizeRoleRun) LLMAgentRunResult
		wantStarts int
	}{
		{"a finished session ends it", func(*testing.T, *sizeRoleRun) LLMAgentRunResult {
			return LLMAgentRunResult{Output: claudeResult("completed")}
		}, 6},
		{"a graceful abort ends it", func(*testing.T, *sizeRoleRun) LLMAgentRunResult {
			return LLMAgentRunResult{ExitCode: exitCodeGracefulAbort}
		}, 6},
		{"a handoff ends it, although its session was stopped", func(t *testing.T, run *sizeRoleRun) LLMAgentRunResult {
			run.handOff(t)
			return hookStoppedRun()
		}, 6},
		{"another reason starts a new one", func(*testing.T, *sizeRoleRun) LLMAgentRunResult {
			result := hookStoppedRun()
			result.AbnormalEnd = "max_turns"
			return result
		}, 6},
		{"an ordinary crash neither counts nor ends it", func(*testing.T, *sizeRoleRun) LLMAgentRunResult {
			return LLMAgentRunResult{ExitCode: 1, Output: "boom"}
		}, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := newAbnormalEndRun(t)
			backend := &scriptedSessions{end: func(n int) LLMAgentRunResult {
				if n == 3 {
					return tc.third(t, run)
				}
				return hookStoppedRun()
			}}
			run.run(t, backend)

			if backend.starts != tc.wantStarts {
				t.Errorf("provider starts = %d, want %d", backend.starts, tc.wantStarts)
			}
			if reason := run.blockedReason(t); !strings.HasPrefix(reason, "abnormal_end_repeated: 3 sessions on this task ended with terminal_reason=hook_stopped (exit code 0) since ") {
				t.Errorf("reason = %s", reason)
			}
			if alerts := strings.Count(readAlerts(t, run.projectRoot), alertCategoryAbnormalEndLoop); alerts != 1 {
				t.Errorf("loop alerts = %d, want 1", alerts)
			}
		})
	}
}

// A task submitted before the stop has progressed: it stays in review.
func TestRunSupervisorDoesNotBlockATaskSubmittedBeforeTheStop(t *testing.T) {
	run := newAbnormalEndRun(t)
	backend := &scriptedSessions{end: func(n int) LLMAgentRunResult {
		if n == 3 {
			run.moveTask(t, func(state *models.State, task *models.Task) {
				submitForReview(state, task)
				task.ReviewCommit = &run.baseCommit
			})
		}
		return hookStoppedRun()
	}}
	run.run(t, backend)

	if task := run.task(t); backend.starts != 3 || task.Status != models.TaskStatusReadyForReview || task.BlockedReason != nil {
		t.Fatalf("task = %s blocked %v after %d sessions, want it left in review after 3", task.Status, task.BlockedReason, backend.starts)
	}
}

// A provider outage keeps its own path whatever the last result says.
func TestRunSupervisorProviderOutageOutranksAnAbnormalEnd(t *testing.T) {
	run := newAbnormalEndRun(t)
	starts := stubExitingZero(t, "claude", claudeUnavailableResultEvent+"\n"+claudeHookStopped)
	run.run(t, NewCLIAgent(""))

	if task := run.task(t); starts() != 1 || task.Status == models.TaskStatusBlocked || task.AbnormalEnd != nil {
		t.Fatalf("task = %s streak %+v after %d sessions, want an uncharged task and a stopped supervisor", task.Status, task.AbnormalEnd, starts())
	}
}

// The deadline ended this session, not what the CLI printed while dying.
func TestExecuteSessionDropsTheAbnormalEndOfATimedOutSession(t *testing.T) {
	f := newWatchdogFixture(t)
	config := f.config(t, "claude", nil)
	config.ExecutionProgressTimeout, config.ExecutionTimeout = time.Minute, 50*time.Millisecond
	config.LLMAgent = &waitingSession{result: hookStoppedRun()}

	exitCode, _, abnormalEnd, err := executeSession(context.Background(), config, "prompt", nil, f.taskID, models.Config{})
	if err != nil || exitCode != 1 || abnormalEnd != "" {
		t.Fatalf("executeSession = exit %d, abnormal end %q, %v; want a plain timeout", exitCode, abnormalEnd, err)
	}
}

type waitingSession struct {
	LLMAgent
	result LLMAgentRunResult
}

func (w *waitingSession) Run(ctx context.Context, _ LLMAgentRunRequest) (LLMAgentRunResult, error) {
	<-ctx.Done()
	return w.result, nil
}

// handOff records a real handoff by the task's doer.
func (f *watchdogFixture) handOff(t *testing.T) {
	t.Helper()
	if _, err := ops.Handoff(&ops.HandoffInput{ProjectRoot: f.projectRoot, TaskID: f.taskID, AgentID: f.agentID, Summary: "half done", NextAction: "finish it"}); err != nil {
		t.Fatalf("Handoff: %v", err)
	}
}

func (f *watchdogFixture) recordStop(t *testing.T, authority models.AgentAuthority, want int) ops.CountedAbnormalEnd {
	t.Helper()
	counted, err := ops.RecordAbnormalEnd(f.bb, authority, f.projectRoot, f.taskID, "hook_stopped")
	if err != nil || counted.Count != want {
		t.Fatalf("RecordAbnormalEnd = %+v, %v; want count %d", counted, err, want)
	}
	return counted
}

// A handoff can commit after the stop was counted. No earlier count survives
// it, and a block already decided does not apply to it.
func TestALateHandoffOutrunsTheAbnormalEndCount(t *testing.T) {
	for _, counted := range []int{1, ops.AbnormalEndThreshold} {
		t.Run(fmt.Sprintf("after count %d", counted), func(t *testing.T) {
			f := newWatchdogFixture(t)
			authority := testSupervisorAuthority(t, f.bb, f.agentID)
			var last ops.CountedAbnormalEnd
			for n := 1; n <= counted; n++ {
				last = f.recordStop(t, authority, n)
			}
			f.handOff(t)

			applied, err := blockObservedTaskFromSupervisor(f.bb, f.projectRoot, f.taskID, authority, "stale decision", last.Observed)
			if err != nil || applied {
				t.Fatalf("block = %v, %v; want the handoff left alone", applied, err)
			}
			if task := f.task(t); !task.HandoffPending || task.AssignedTo == nil || *task.AssignedTo != f.agentID || task.AbnormalEnd != nil {
				t.Fatalf("task = %s assigned %v handoff %v streak %+v, want the handoff intact and no streak", task.Status, task.AssignedTo, task.HandoffPending, task.AbnormalEnd)
			}

			resumed, err := ops.ResumeHandoff(ops.ResumeHandoffInput{ProjectRoot: f.projectRoot, AgentID: f.agentID, Authority: &authority})
			if err != nil || !resumed.Found {
				t.Fatalf("ResumeHandoff = %+v, %v", resumed, err)
			}
			f.recordStop(t, authority, 1)
		})
	}
}

// The block acts on the state the decision was taken on. Reading the task
// again would find the same owner and block it.
func TestObservedSupervisorBlockUsesTheDecisionsOwnFence(t *testing.T) {
	f := newWatchdogFixture(t)
	authority := testSupervisorAuthority(t, f.bb, f.agentID)
	observed := f.recordStop(t, authority, 1).Observed
	f.moveTask(t, func(_ *models.State, task *models.Task) { models.AdvanceLifecycle(task) })

	applied, err := blockObservedTaskFromSupervisor(f.bb, f.projectRoot, f.taskID, authority, "stale decision", observed)
	if task := f.task(t); err != nil || applied || task.Status != models.TaskStatusImplementing || task.AssignedTo == nil || *task.AssignedTo != f.agentID {
		t.Fatalf("applied = %v, %v, task = %s assigned %v; want the moved task untouched", applied, err, task.Status, task.AssignedTo)
	}

	fresh := f.recordStop(t, authority, 2).Observed
	if applied, err := blockObservedTaskFromSupervisor(f.bb, f.projectRoot, f.taskID, authority, "current decision", fresh); err != nil || !applied {
		t.Fatalf("applied = %v, %v; want the current decision to block", applied, err)
	}
}

// A block that did not happen raises no loop alert.
func TestAbnormalEndLoopAlertNeedsAnAppliedBlock(t *testing.T) {
	for name, move := range map[string]func(*models.State, *models.Task){
		"taken by another agent": reassignToSecondCoder,
		"task gone":              func(state *models.State, _ *models.Task) { state.Tasks = nil },
	} {
		t.Run(name, func(t *testing.T) {
			run := newAbnormalEndRun(t)
			recordSupervisorDelays(t, nil) // The fixture's own delays edit the task, which may be gone.
			moved := 0
			setBlockInterleaving(t, func() {
				moved++
				run.moveTask(t, move)
			})
			backend := &scriptedSessions{end: func(int) LLMAgentRunResult { return hookStoppedRun() }}
			run.run(t, backend)

			if backend.starts != ops.AbnormalEndThreshold || moved != 1 {
				t.Fatalf("provider starts = %d, block attempts = %d", backend.starts, moved)
			}
			if alerts := readAlerts(t, run.projectRoot); strings.Contains(alerts, alertCategoryAbnormalEndLoop) {
				t.Errorf("alerted for a block that did not apply: %s", alerts)
			}
			state, err := run.bb.Read()
			if err != nil {
				t.Fatalf("read state: %v", err)
			}
			if task := state.FindTask(run.taskID); task != nil && (task.Status == models.TaskStatusBlocked || task.AssignedTo == nil || *task.AssignedTo != "coder-2") {
				t.Errorf("task = %s assigned %v, want it with its new owner", task.Status, task.AssignedTo)
			}
		})
	}
}

// Repairing a blocked task starts a new count.
func TestRepairsEndTheAbnormalEndStreak(t *testing.T) {
	for name, repair := range map[string]func(*watchdogFixture) error{
		"unblock-task": func(f *watchdogFixture) error {
			_, err := ops.UnblockTask(f.projectRoot, f.taskID, "", "hook repaired", "orchestrator-1")
			return err
		},
		"recover-task --fresh": func(f *watchdogFixture) error {
			_, err := ops.RecoverTaskWithOptions(f.projectRoot, f.taskID, "hook repaired", ops.RecoverTaskOptions{Fresh: true})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newWatchdogFixture(t)
			authority := testSupervisorAuthority(t, f.bb, f.agentID)
			observed := f.recordStop(t, authority, 1).Observed
			if applied, err := blockObservedTaskFromSupervisor(f.bb, f.projectRoot, f.taskID, authority, "loop", observed); err != nil || !applied {
				t.Fatalf("block = %v, %v", applied, err)
			}
			if f.task(t).AbnormalEnd == nil {
				t.Fatal("the blocked task lost its evidence")
			}
			if err := repair(f); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if end := f.task(t).AbnormalEnd; end != nil {
				t.Fatalf("streak = %+v after the repair, want none", end)
			}
		})
	}
}
