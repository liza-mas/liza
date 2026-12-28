package agent

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

const doerTurnTask = "doer-task"

// doerExecutionFixture is coder-1 executing doer-task under a one second
// heartbeat, with coder-2 registered and idle.
func doerExecutionFixture(t *testing.T) (SupervisorConfig, *db.Blackboard, models.Config) {
	t.Helper()
	root := t.TempDir()
	testhelpers.SetupTestGitRepo(t, root)
	statePath, _ := testhelpers.SetupLizaDir(t, root)
	testhelpers.SetupPipelineConfig(t, root)
	now := time.Now().UTC()
	state := testhelpers.CreateValidState()
	state.Config.HeartbeatInterval = 1
	state.Tasks = []models.Task{testhelpers.BuildTaskByStatus(doerTurnTask, models.TaskStatusImplementing, now)}
	owner := testhelpers.RegisteredTestAgent(models.RoleCoder)
	owner.Status, owner.CurrentTask = models.AgentStatusWorking, testhelpers.StringPtr(doerTurnTask)
	state.Agents["coder-1"] = owner
	state.Agents["coder-2"] = testhelpers.RegisteredTestAgent(models.RoleCoder)
	bb := testhelpers.WriteInitialState(t, statePath, state)
	return SupervisorConfig{
		AgentID: "coder-1", Role: models.RoleCoder, Authority: testSupervisorAuthority(t, bb, "coder-1"),
		ProjectRoot: root, StatePath: statePath, CLIName: "codex",
		ExecutionTimeout: 20 * time.Second,
	}, bb, state.Config
}

func TestDoerTurnEndsWhenAnotherDoerOwnsTheTask(t *testing.T) {
	t.Parallel()
	config, bb, runtimeConfig := doerExecutionFixture(t)
	cancelled := false
	config.LLMAgent = &reviewExecutionProvider{run: func(ctx context.Context) error {
		if err := bb.Modify(func(s *models.State) error {
			s.FindTask(doerTurnTask).AssignedTo = testhelpers.StringPtr("coder-2")
			next := s.Agents["coder-2"]
			next.Status, next.CurrentTask = models.AgentStatusWorking, testhelpers.StringPtr(doerTurnTask)
			s.Agents["coder-2"] = next
			return nil
		}); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			cancelled = true
		case <-time.After(3200 * time.Millisecond):
		}
		return nil
	}}
	_, _, err := executeAgent(context.Background(), config, "implement", nil, doerTurnTask, runtimeConfig)
	if !cancelled {
		t.Fatal("the first doer's session kept running after another doer took its task")
	}
	if !errors.Is(err, errDoerClaimLost) {
		t.Errorf("executeAgent = %v, want errDoerClaimLost", err)
	}
}

// What a doer's own submission, verdict wait or handback leaves behind is no
// loss: only another owner, or its own submit conflict, ends the turn.
func TestDoerTurnLost(t *testing.T) {
	t.Parallel()
	const self, other = "coder-1", "coder-2"
	conflict := map[string]any{"operation": models.SubmitForReviewOperation}
	for _, tc := range []struct {
		name     string
		status   models.TaskStatus
		assignee string
		failure  map[string]any
		detached bool
		want     bool
	}{
		{name: "executing", status: models.TaskStatusImplementing, assignee: self},
		{name: "submitted", status: models.TaskStatusReadyForReview, assignee: self},
		{name: "rejected while awaiting the verdict", status: models.TaskStatusRejected, assignee: self},
		{name: "approved while awaiting the verdict", status: models.TaskStatusApproved, assignee: self},
		{name: "merge conflict while awaiting the verdict", status: models.TaskStatusIntegrationFailed, assignee: self, failure: map[string]any{"operation": "merge"}},
		{name: "review boundary broken while awaiting the verdict", status: models.TaskStatusIntegrationFailed, assignee: self},
		{name: "blocked and released", status: models.TaskStatusBlocked, detached: true},
		{name: "reserved for a planned owner", status: models.TaskStatusReady, assignee: "$coder", detached: true},
		{name: "own submission conflicted", status: models.TaskStatusIntegrationFailed, assignee: self, failure: conflict, want: true},
		{name: "conflict released by the exit", status: models.TaskStatusIntegrationFailed, failure: conflict, detached: true},
		{name: "taken by another doer", status: models.TaskStatusImplementing, assignee: other, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agent := models.Agent{Role: models.RoleCoder}
			if !tc.detached {
				agent.CurrentTask = testhelpers.StringPtr(doerTurnTask)
			}
			task := models.Task{ID: doerTurnTask, Status: tc.status, IntegrationFailure: tc.failure}
			if tc.assignee != "" {
				task.AssignedTo = testhelpers.StringPtr(tc.assignee)
			}
			state := &models.State{Tasks: []models.Task{task}, Agents: map[string]models.Agent{self: agent}}
			if got := doerTurnLost(state, doerTurnTask, self); got != tc.want {
				t.Errorf("doerTurnLost() = %v, want %v", got, tc.want)
			}
		})
	}
}

// A state that cannot be read is no evidence of a loss.
func TestDoerTurnSurvivesUnreadableState(t *testing.T) {
	t.Parallel()
	config, _, runtimeConfig := doerExecutionFixture(t)
	config.LLMAgent = &reviewExecutionProvider{run: func(ctx context.Context) error {
		original, err := os.ReadFile(config.StatePath)
		if err != nil {
			return err
		}
		if err := os.WriteFile(config.StatePath, []byte("tasks: [invalid YAML"), 0o644); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			t.Error("turn cancelled because the state could not be read")
		case <-time.After(2500 * time.Millisecond):
		}
		return os.WriteFile(config.StatePath, original, 0o644)
	}}
	if _, _, err := executeAgent(context.Background(), config, "implement", nil, doerTurnTask, runtimeConfig); err != nil {
		t.Fatalf("executeAgent: %v", err)
	}
}

// Issue 244, through the real supervisor, claim and submission: the submitter
// ignores its result and works on, as the agents in the report did.
func TestRunSupervisorEndsDoerSessionAfterSubmitConflict(t *testing.T) {
	if testing.Short() {
		t.Skip("slow test: skipped in -short mode")
	}
	root := t.TempDir()
	testhelpers.SetupTestGitRepo(t, root)
	statePath, _ := testhelpers.SetupLizaDir(t, root)
	testhelpers.SetupPipelineConfig(t, root)
	testhelpers.MustGit(t, root, "checkout", "integration")
	state := testhelpers.CreateValidState()
	state.Config.IntegrationBranch = "integration"
	state.Config.HeartbeatInterval = 1
	state.Config.CoderPollInterval = 1
	state.Tasks = []models.Task{testhelpers.BuildTaskByStatus(doerTurnTask, models.TaskStatusReady, time.Now().UTC())}
	bb := testhelpers.WriteInitialState(t, statePath, state)

	const agentID = "coder-1"
	cancelled := false
	provider := &reviewExecutionProvider{result: LLMAgentRunResult{ExitCode: -1}}
	provider.run = func(ctx context.Context) error {
		current, err := bb.Read()
		if err != nil {
			return err
		}
		authority := models.AgentAuthority{ID: agentID, Generation: current.Agents[agentID].Generation}
		if err := ops.WriteCheckpointWithAuthority(root, &ops.WriteCheckpointInput{
			TaskID: doerTurnTask, AgentID: agentID, Intent: "change the readme", ValidationPlan: "go test",
			FilesToModify: []string{"README.md", "task_test.go"},
		}, authority); err != nil {
			t.Errorf("checkpoint: %v", err)
			return err
		}
		worktree := filepath.Join(root, ".worktrees", doerTurnTask)
		commitConflictingFile(t, worktree, "# Task version\n")
		commitConflictingFile(t, root, "# Integration version\n")
		_, err = ops.SubmitForReviewWithAuthority(root, doerTurnTask, testhelpers.MustGit(t, worktree, "rev-parse", "HEAD"), authority)
		var conflict *ops.IntegrationFailedError
		if !errors.As(err, &conflict) {
			t.Errorf("submit = %v, want a merge conflict", err)
			return err
		}
		select {
		case <-ctx.Done():
			cancelled = true
		case <-time.After(3200 * time.Millisecond):
		}
		return nil
	}

	resumed := errors.New("observed next supervisor iteration")
	previousGate := waitWhilePausedForSupervisor
	gateCalls := 0
	waitWhilePausedForSupervisor = func(context.Context, string, string) error {
		if gateCalls++; gateCalls < 3 { // Two admission checks precede the first turn.
			return nil
		}
		after, err := bb.Read()
		if err != nil {
			return err
		}
		if agent := after.Agents[agentID]; agent.Status != models.AgentStatusIdle || agent.CurrentTask != nil {
			t.Errorf("submitter after its turn = %s on %v, want IDLE with no task", agent.Status, agent.CurrentTask)
		}
		if task := after.FindTask(doerTurnTask); task.Status != models.TaskStatusIntegrationFailed || task.AssignedTo != nil {
			t.Errorf("task after the turn = %s assigned %v, want INTEGRATION_FAILED unassigned", task.Status, task.AssignedTo)
		}
		return resumed
	}
	t.Cleanup(func() { waitWhilePausedForSupervisor = previousGate })
	previousTimer := newSupervisorDelayTimer
	newSupervisorDelayTimer = func(time.Duration) *time.Timer { return time.NewTimer(0) }
	t.Cleanup(func() { newSupervisorDelayTimer = previousTimer })
	var logs bytes.Buffer
	defer UseLoggerOutput(&logs)()

	ctx, cancel := context.WithTimeout(context.Background(), testhelpers.LivenessTimeout)
	defer cancel()
	err := RunSupervisor(ctx, SupervisorConfig{
		AgentID: agentID, Role: models.RoleCoder, ProjectRoot: root, StatePath: statePath,
		LogPath: paths.New(root).LogPath(), SpecsDir: filepath.Join(root, "specs"),
		CLIName: "codex", LLMAgent: provider, InitialTask: doerTurnTask, ExecutionTimeout: 20 * time.Second,
	})
	if !errors.Is(err, resumed) {
		t.Fatalf("supervisor did not continue: %v\n%s", err, logs.String())
	}
	if !cancelled {
		t.Error("the submitter's session kept running after its submission met a conflict")
	}
	if strings.Contains(logs.String(), "Agent crashed") {
		t.Errorf("the ended turn was charged as a crash:\n%s", logs.String())
	}
}

func commitConflictingFile(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	// A coding submission needs a test file in its diff.
	if err := os.WriteFile(filepath.Join(dir, "task_test.go"), []byte("package main\n// "+content), 0o644); err != nil {
		t.Fatal(err)
	}
	testhelpers.MustGit(t, dir, "add", "README.md", "task_test.go")
	testhelpers.MustGit(t, dir, "commit", "-m", "conflicting change")
}
