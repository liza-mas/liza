package agent

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// DEV-1300: the pause gate polled a checkpoint through STOPPED, so a stopped
// run kept a live supervisor that asked for an automatic resume on every poll.

func noHeartbeatFailure() error { return nil }

// fastGatePolls shortens the gate's poll so a test can observe several.
func fastGatePolls(t *testing.T) {
	t.Helper()
	previous := pausePollInterval
	pausePollInterval = 10 * time.Millisecond
	t.Cleanup(func() { pausePollInterval = previous })
}

// countResumeRequests counts the gate's automatic resume requests and passes
// each one to resume.
func countResumeRequests(t *testing.T, resume func(projectRoot, changedBy string) (*ops.ResumeResult, error)) *atomic.Int32 {
	t.Helper()
	var calls atomic.Int32
	spy := func(projectRoot, changedBy string) (*ops.ResumeResult, error) {
		calls.Add(1)
		return resume(projectRoot, changedBy)
	}
	previousCheckpoint, previousCompleted := resumeCheckpoint, resumeCompletedSprint
	resumeCheckpoint, resumeCompletedSprint = spy, spy
	t.Cleanup(func() { resumeCheckpoint, resumeCompletedSprint = previousCheckpoint, previousCompleted })
	return &calls
}

// countCheckpointSummaries counts the summary CLI starts.
func countCheckpointSummaries(t *testing.T) *atomic.Int32 {
	t.Helper()
	var calls atomic.Int32
	withFakeCheckpointSummaryRunner(t, func(context.Context, string, string, string, models.Config) error {
		calls.Add(1)
		return nil
	})
	return &calls
}

// stopGateProject writes a project in the given mode and sprint state, with a
// checkpoint summary pending.
func stopGateProject(t *testing.T, mode models.SystemMode, status models.SprintStatus, trigger string, autoResume bool) (string, *db.Blackboard) {
	t.Helper()
	root := t.TempDir()
	testhelpers.SetupTestGitRepo(t, root)
	statePath, _ := testhelpers.SetupLizaDir(t, root)
	testhelpers.SetupPipelineConfig(t, root)

	at := time.Now().UTC()
	state := testhelpers.CreateValidState()
	state.Config.Mode = mode
	state.Config.AutoResume = autoResume
	state.Sprint.Status = status
	state.Sprint.CheckpointTrigger = trigger
	if status == models.SprintStatusCheckpoint {
		state.Sprint.Timeline.CheckpointAt = &at
	}
	state.PendingCheckpointSummary = &models.PendingCheckpointSummary{At: at, Trigger: trigger}
	return root, testhelpers.WriteInitialState(t, statePath, state)
}

func readGateState(t *testing.T, bb *db.Blackboard) *models.State {
	t.Helper()
	state, err := bb.Read()
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	return state
}

func mustStop(t *testing.T, root string) {
	t.Helper()
	if _, err := ops.Stop(root, "end of session", "human"); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
}

func TestAwaitRoleGate_StoppedEndsEveryWait(t *testing.T) {
	fastGatePolls(t)
	sprints := []struct {
		status  models.SprintStatus
		trigger string
	}{
		{models.SprintStatusCheckpoint, models.CheckpointTriggerPlanningComplete},
		{models.SprintStatusCheckpoint, models.CheckpointTriggerManyToOneReady},
		{models.SprintStatusCheckpoint, models.CheckpointTriggerSprintComplete},
		{models.SprintStatusCompleted, ""},
		{models.SprintStatusInProgress, models.CheckpointTriggerPlanningComplete},
	}
	for _, sprint := range sprints {
		for _, autoResume := range []bool{true, false} {
			for _, role := range []string{"orchestrator", "doer", "reviewer"} {
				t.Run(fmt.Sprintf("%s %s auto=%v %s", sprint.status, sprint.trigger, autoResume, role), func(t *testing.T) {
					root, bb := stopGateProject(t, models.SystemModeRunning, sprint.status, sprint.trigger, autoResume)
					mustStop(t, root)
					before := readGateState(t, bb)
					resumes := countResumeRequests(t, ops.AutoResume)
					summaries := countCheckpointSummaries(t)

					ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
					defer cancel()
					stop, err := awaitRoleGate(ctx, root, role, noHeartbeatFailure)
					waitForCheckpointSummary()

					if !stop || err != nil {
						t.Errorf("awaitRoleGate() = (%v, %v), want a clean stop (true, nil)", stop, err)
					}
					if got := resumes.Load(); got != 0 {
						t.Errorf("automatic resume requests = %d, want 0", got)
					}
					if got := summaries.Load(); got != 0 {
						t.Errorf("checkpoint summaries started = %d, want 0", got)
					}
					after := readGateState(t, bb)
					if !reflect.DeepEqual(after.Sprint, before.Sprint) {
						t.Errorf("sprint changed: got %+v, want %+v", after.Sprint, before.Sprint)
					}
					if after.PendingCheckpointSummary == nil {
						t.Error("the pending checkpoint summary was lost")
					}
				})
			}
		}
	}
}

// The stop commits while the gate's own resume request is in flight: the
// request is refused, and nothing repeats it.
func TestAwaitRoleGate_StopDuringAutoResumeIsNotRetried(t *testing.T) {
	fastGatePolls(t)
	root, bb := stopGateProject(t, models.SystemModeRunning, models.SprintStatusCheckpoint, models.CheckpointTriggerPlanningComplete, true)
	countCheckpointSummaries(t)
	var refusal error
	resumes := countResumeRequests(t, func(projectRoot, changedBy string) (*ops.ResumeResult, error) {
		if readGateState(t, bb).Config.Mode != models.SystemModeStopped {
			mustStop(t, projectRoot)
		}
		result, err := ops.AutoResume(projectRoot, changedBy)
		refusal = err
		return result, err
	})

	// Stop and AutoResume perform real state and Git writes before the next gate
	// read. Bound a hung test while allowing that work to finish on busy runners.
	ctx, cancel := context.WithTimeout(context.Background(), supervisorRunHangGuard)
	defer cancel()
	stop, err := awaitRoleGate(ctx, root, "orchestrator", noHeartbeatFailure)

	var precondition *ops.PreconditionError
	if !errors.As(refusal, &precondition) {
		t.Fatalf("resume error = %v, want the stopped system to refuse it", refusal)
	}
	if !stop || err != nil {
		t.Errorf("awaitRoleGate() = (%v, %v), want a clean stop (true, nil)", stop, err)
	}
	if got := resumes.Load(); got != 1 {
		t.Errorf("automatic resume requests = %d, want only the one in flight when the stop landed", got)
	}
	if status := readGateState(t, bb).Sprint.Status; status != models.SprintStatusCheckpoint {
		t.Errorf("sprint status = %s, want the checkpoint kept", status)
	}
}

// A lost registration is a failure even when the system is stopped too.
func TestAwaitRoleGate_HeartbeatFailureOutranksStopped(t *testing.T) {
	fastGatePolls(t)
	root, _ := stopGateProject(t, models.SystemModeRunning, models.SprintStatusInProgress, "", false)
	mustStop(t, root)
	heartbeatErr := errors.New("heartbeat lost")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stop, err := awaitRoleGate(ctx, root, "doer", func() error { return heartbeatErr })

	if !stop || !errors.Is(err, heartbeatErr) {
		t.Fatalf("awaitRoleGate() = (%v, %v), want (true, %v)", stop, err, heartbeatErr)
	}
}

// Ordinary pause and resume are unchanged: the gate holds, then opens.
func TestAwaitRoleGate_HoldsUntilResume(t *testing.T) {
	fastGatePolls(t)
	for _, tt := range []struct {
		name    string
		mode    models.SystemMode
		status  models.SprintStatus
		trigger string
		role    string
	}{
		{"paused", models.SystemModePaused, models.SprintStatusInProgress, "", "doer"},
		{"transition checkpoint, auto-resume off", models.SystemModeRunning, models.SprintStatusCheckpoint, models.CheckpointTriggerPlanningComplete, "orchestrator"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root, _ := stopGateProject(t, tt.mode, tt.status, tt.trigger, false)
			countCheckpointSummaries(t)
			type outcome struct {
				stop bool
				err  error
			}
			done := make(chan outcome, 1)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			go func() {
				stop, err := awaitRoleGate(ctx, root, tt.role, noHeartbeatFailure)
				done <- outcome{stop, err}
			}()

			select {
			case got := <-done:
				t.Fatalf("awaitRoleGate() = %+v before the resume, want it to hold", got)
			case <-time.After(10 * pausePollInterval):
			}
			if _, err := ops.Resume(root, "human"); err != nil {
				t.Fatalf("Resume() error = %v", err)
			}
			if got := <-done; got.stop || got.err != nil {
				t.Fatalf("awaitRoleGate() = %+v after the resume, want the gate open", got)
			}
		})
	}
}

// runOrchestratorStoppedInGate runs a real orchestrator supervisor and stops
// the system as it enters the pause gate, after the loop-top stop check passed.
func runOrchestratorStoppedInGate(t *testing.T, root string) (*MockLLMAgent, error) {
	t.Helper()
	fastGatePolls(t)
	entered := 0
	previous := waitWhilePausedForSupervisor
	waitWhilePausedForSupervisor = func(ctx context.Context, projectRoot, roleType string) error {
		if entered++; entered == 1 {
			mustStop(t, projectRoot)
		}
		return waitWhilePaused(ctx, projectRoot, roleType)
	}
	t.Cleanup(func() { waitWhilePausedForSupervisor = previous })

	agent := &MockLLMAgent{}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := RunSupervisor(ctx, SupervisorConfig{
		AgentID:     "orchestrator-1",
		Role:        "orchestrator",
		ProjectRoot: root,
		StatePath:   paths.New(root).StatePath(),
		CLIName:     "codex",
		LLMAgent:    agent,
	})
	if entered == 0 {
		t.Fatal("the supervisor never reached the pause gate")
	}
	return agent, err
}

func TestRunSupervisor_StopAtTransitionCheckpointExits(t *testing.T) {
	for _, autoResume := range []bool{true, false} {
		t.Run(fmt.Sprintf("auto-resume %v", autoResume), func(t *testing.T) {
			root, bb := stopGateProject(t, models.SystemModeRunning, models.SprintStatusCheckpoint, models.CheckpointTriggerPlanningComplete, autoResume)
			resumes := countResumeRequests(t, ops.AutoResume)
			summaries := countCheckpointSummaries(t)

			agent, err := runOrchestratorStoppedInGate(t, root)

			if err != nil {
				t.Errorf("RunSupervisor() error = %v, want a clean exit", err)
			}
			if len(agent.Calls) != 0 || resumes.Load() != 0 || summaries.Load() != 0 {
				t.Errorf("after STOPPED: provider turns=%d resume requests=%d summaries=%d, want none",
					len(agent.Calls), resumes.Load(), summaries.Load())
			}
			after := readGateState(t, bb)
			if after.Sprint.Status != models.SprintStatusCheckpoint || after.Sprint.CheckpointTrigger != models.CheckpointTriggerPlanningComplete ||
				after.PendingCheckpointSummary == nil {
				t.Errorf("checkpoint evidence lost: status=%s trigger=%q pending=%v",
					after.Sprint.Status, after.Sprint.CheckpointTrigger, after.PendingCheckpointSummary)
			}
		})
	}
}

// A paused orchestrator holding a resumed transition trigger would run the
// transition pass in PreWork, and clear the trigger, if the stop opened the gate.
func TestRunSupervisor_StopWhilePausedSkipsPreWork(t *testing.T) {
	root, bb := stopGateProject(t, models.SystemModePaused, models.SprintStatusInProgress, models.CheckpointTriggerPlanningComplete, false)
	countCheckpointSummaries(t)

	if _, err := runOrchestratorStoppedInGate(t, root); err != nil {
		t.Errorf("RunSupervisor() error = %v, want a clean exit", err)
	}
	if got := readGateState(t, bb).Sprint.CheckpointTrigger; got != models.CheckpointTriggerPlanningComplete {
		t.Errorf("checkpoint trigger = %q, want it kept: PreWork ran after STOPPED", got)
	}
}

// An operator stop starts no summary on exit; the obligation waits for the
// next orchestrator.
func TestRunSupervisor_OperatorStopLeavesPendingCheckpointSummary(t *testing.T) {
	root, bb := stopGateProject(t, models.SystemModeRunning, models.SprintStatusInProgress, "", false)
	mustStop(t, root)
	summaries := countCheckpointSummaries(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := RunSupervisor(ctx, SupervisorConfig{
		AgentID: "orchestrator-1", Role: "orchestrator", ProjectRoot: root,
		StatePath: paths.New(root).StatePath(), CLIName: "codex", LLMAgent: &MockLLMAgent{},
	}); err != nil {
		t.Fatalf("RunSupervisor() error = %v", err)
	}

	if got := summaries.Load(); got != 0 {
		t.Errorf("checkpoint summaries started = %d after an operator stop, want 0", got)
	}
	if readGateState(t, bb).PendingCheckpointSummary == nil {
		t.Error("the pending checkpoint summary was lost")
	}
}

// A summary claimed before the stop is in flight, not new work: the exit drain
// waits for it and does not cancel it.
func TestDrainPendingCheckpointSummary_WaitsForOneClaimedBeforeTheStop(t *testing.T) {
	root, bb := stopGateProject(t, models.SystemModeRunning, models.SprintStatusCheckpoint, models.CheckpointTriggerPlanningComplete, false)
	release := make(chan struct{})
	// The test's end also frees the runner, so a failure cannot hang its cleanup.
	testEnd, endTest := context.WithCancel(context.Background())
	defer endTest()
	var finished atomic.Bool
	withFakeCheckpointSummaryRunner(t, func(ctx context.Context, _, _, _ string, _ models.Config) error {
		select {
		case <-release:
			finished.Store(ctx.Err() == nil)
		case <-testEnd.Done():
		}
		return nil
	})
	maybeEmitCheckpointSummary(context.Background(), bb, root, "orchestrator", readGateState(t, bb))
	mustStop(t, root)

	drained := make(chan bool, 1)
	go func() {
		drainPendingCheckpointSummary(context.Background(), bb, root)
		drained <- finished.Load()
	}()
	select {
	case <-drained:
		t.Error("the drain returned while the summary was still running")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if !t.Failed() && !<-drained {
		t.Error("the running summary was cancelled by the stop")
	}
}

// The stop commits after the gate read a running state and before its summary
// claim takes the state lock. The claim is what observes STOPPED, and no resume
// request may follow from the older snapshot.
func TestAwaitRoleGate_StopSeenByTheSummaryClaimSendsNoResume(t *testing.T) {
	completed := newAgentCleanCompletionProject(t, false)
	if _, err := ops.StopForGoalCompletion(completed, "goal complete"); err != nil {
		t.Fatalf("StopForGoalCompletion() error = %v", err)
	}
	goalComplete := *readGateState(t, db.For(paths.New(completed).StatePath())).Config.ModeChangedBy

	for _, tt := range []struct {
		name          string
		stoppedBy     string
		autoResume    bool
		wantSummaries int32
	}{
		{"operator stop, auto-resume on", "human", true, 0},
		{"operator stop, auto-resume off", "human", false, 0},
		{"goal-complete stop", goalComplete, true, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// One poll only: a later poll must not be what ends the gate.
			root, bb := stopGateProject(t, models.SystemModeRunning, models.SprintStatusCheckpoint, models.CheckpointTriggerPlanningComplete, tt.autoResume)
			resumes := countResumeRequests(t, ops.AutoResume)
			summaries := countCheckpointSummaries(t)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()

			type outcome struct {
				stop bool
				err  error
			}
			done := make(chan outcome, 1)
			if err := bb.Modify(func(s *models.State) error {
				// The state lock is held here, and RUNNING is still published.
				go func() {
					stop, err := awaitRoleGate(ctx, root, "orchestrator", noHeartbeatFailure)
					done <- outcome{stop, err}
				}()
				eventually(t, "the gate reaches the summary claim", func() bool {
					return checkpointSummarySlotTaken() || ctx.Err() != nil
				})
				if ctx.Err() != nil {
					return errors.New("the gate never reached the summary claim")
				}
				s.Config.Mode = models.SystemModeStopped
				s.Config.ModeChangedBy = &tt.stoppedBy
				return nil
			}); err != nil {
				t.Fatalf("stop during the claim: %v", err)
			}
			got := <-done
			waitForCheckpointSummary()

			if !got.stop || got.err != nil {
				t.Errorf("awaitRoleGate() = %+v, want a clean stop", got)
			}
			if n := resumes.Load(); n != 0 {
				t.Errorf("automatic resume requests = %d after the claim observed STOPPED, want 0", n)
			}
			if n := summaries.Load(); n != tt.wantSummaries {
				t.Errorf("checkpoint summaries started = %d, want %d", n, tt.wantSummaries)
			}
			after := readGateState(t, bb)
			if after.Sprint.Status != models.SprintStatusCheckpoint {
				t.Errorf("sprint status = %s, want the checkpoint kept", after.Sprint.Status)
			}
			if pending := after.PendingCheckpointSummary != nil; pending != (tt.wantSummaries == 0) {
				t.Errorf("summary pending = %v, want %v", pending, tt.wantSummaries == 0)
			}
		})
	}
}

// checkpointSummarySlotTaken reports that a caller is claiming or running a
// summary. The gate takes the slot after its state read and before the claim.
func checkpointSummarySlotTaken() bool {
	checkpointSummaryInFlight.Lock()
	defer checkpointSummaryInFlight.Unlock()
	return checkpointSummaryInFlight.done != nil
}
