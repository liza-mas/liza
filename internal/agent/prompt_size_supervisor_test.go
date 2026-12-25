package agent

import (
	"context"
	stderrors "errors"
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

func readAlerts(t *testing.T, projectRoot string) string {
	t.Helper()
	content, err := os.ReadFile(paths.New(projectRoot).AlertsLogPath())
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("read alerts: %v", err)
	}
	return string(content)
}

// The review that could not start: large parents and more than 100 declared
// references, over the limit although the design itself is a link.
func TestRunSupervisorStartsAReducedConsolidationReview(t *testing.T) {
	fixture := newDesignReviewFixture(t, largeDesignReview)
	unreduced := mustPromptWithin(t, fixture.state, fixture.config(), designReviewTask, 10*promptCharacterLimit)
	if got := promptCharacters(unreduced); got <= promptCharacterLimit || strings.Contains(unreduced, "DESIGN-BODY") {
		t.Fatalf("fixture prompt = %d characters with the design linked, want it over the limit", got)
	}

	statePath, _ := testhelpers.SetupLizaDir(t, fixture.repo)
	fixture.state.Config.ReviewerPollInterval, fixture.state.Config.ReviewerMaxWait = 1, 1
	testhelpers.WriteInitialState(t, statePath, fixture.state)
	recordSupervisorDelays(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), supervisorRunHangGuard)
	defer cancel()
	mock := &MockLLMAgent{OnExecute: func(context.Context, string, string, string, string, []string) error {
		cancel() // one session is enough
		return nil
	}}
	config := fixture.config()
	config.StatePath, config.LogPath = statePath, paths.New(fixture.repo).LogPath()
	config.LLMAgent, config.ExecutionTimeout = mock, 10*time.Second
	if err := RunSupervisor(ctx, config); err != nil && !stderrors.Is(err, context.Canceled) {
		t.Fatalf("RunSupervisor: %v", err)
	}

	calls := mock.GetCalls()
	if len(calls) != 1 {
		t.Fatalf("provider starts = %d, want 1", len(calls))
	}
	prompt := calls[0].Prompt
	if got := promptCharacters(prompt); got > promptCharacterLimit {
		t.Errorf("launched prompt = %d characters, over the limit", got)
	}
	if !strings.Contains(prompt, "=== CONTEXT REDUCED ===") || !strings.Contains(prompt, "linked, not pasted; REQUIRED") {
		t.Error("launched prompt does not say it was reduced")
	}
	for i := range fixture.stories {
		if story := testhelpers.MustGit(t, fixture.repo, "show", "main:specs/story-"+string(rune('0'+i))+".md"); !strings.Contains(prompt, story) {
			t.Errorf("parent document %d is not pasted whole", i)
		}
	}
	assertReferenceLinesAreTrue(t, fixture.repo, prompt)
}

// sizeRoleRun runs one supervisor of a role on the fixture's task until it has
// no work left.
type sizeRoleRun struct {
	*watchdogFixture
	reviewer bool
	cli      string
}

// newSizeRoleRun leaves the fixture's task ready for a doer, or submitted for
// a reviewer to claim.
func newSizeRoleRun(t *testing.T, reviewer bool, cli string, edit func(*models.Task)) *sizeRoleRun {
	t.Helper()
	run := &sizeRoleRun{watchdogFixture: newWatchdogFixture(t), reviewer: reviewer, cli: cli}
	status := models.TaskStatusReady
	if reviewer {
		status = models.TaskStatusReadyForReview
	}
	run.setUnderReview(t, status, func(state *models.State, task *models.Task) {
		state.Config.CoderPollInterval, state.Config.DoerMaxWait = 1, 1
		state.Config.ReviewerPollInterval, state.Config.ReviewerMaxWait = 1, 1
		state.Config.LeaseDuration = 300
		state.Config.CrashRestartThreshold, state.Config.SpinningRestartThreshold = 1, 10
		if !reviewer {
			task.ReviewCommit, task.AssignedTo, task.LeaseExpires = nil, nil, nil
			delete(state.Agents, run.agentID)
		}
		if edit != nil {
			edit(task)
		}
	})
	run.skipRestartDelays(t)
	return run
}

// run relies on the crash threshold to end a run that never blocks.
func (r *sizeRoleRun) run(t *testing.T, backend LLMAgent) {
	t.Helper()
	config := SupervisorConfig{
		AgentID: r.agentID, Role: models.RoleCoder, ProjectRoot: r.projectRoot, StatePath: r.statePath, LogPath: paths.New(r.projectRoot).LogPath(),
		SpecsDir: filepath.Join(r.projectRoot, "specs"), CLIName: r.cli, LLMAgent: backend, ExecutionTimeout: 10 * time.Second,
	}
	if r.reviewer {
		config.AgentID, config.Role = blockReviewerID, models.RoleCodeReviewer
	}
	ctx, cancel := context.WithTimeout(context.Background(), supervisorRunHangGuard)
	defer cancel()
	if err := RunSupervisor(ctx, config); err != nil {
		t.Fatalf("RunSupervisor: %v", err)
	}
}

func (r *sizeRoleRun) blockedReason(t *testing.T) string {
	t.Helper()
	task := r.task(t)
	if task.Status != models.TaskStatusBlocked || task.BlockedReason == nil {
		t.Fatalf("task = %s, want BLOCKED", task.Status)
	}
	if task.AssignedTo != nil || task.ReviewingBy != nil {
		t.Fatalf("blocked task still owned: assigned %v reviewing %v", task.AssignedTo, task.ReviewingBy)
	}
	return *task.BlockedReason
}

func sizeRoleName(reviewer bool) string {
	if reviewer {
		return "reviewer"
	}
	return "doer"
}

// A prompt that stays over the limit blocks its task with no provider start.
func TestRunSupervisorBlocksAnIrreduciblePrompt(t *testing.T) {
	for _, reviewer := range []bool{false, true} {
		t.Run(sizeRoleName(reviewer), func(t *testing.T) {
			run := newSizeRoleRun(t, reviewer, "codex", func(task *models.Task) { task.Description = headerLikeText + strings.Repeat("é", 1_050_000) })
			mock := &MockLLMAgent{}
			run.run(t, mock)

			if calls := mock.GetCalls(); len(calls) != 0 {
				t.Fatalf("provider starts = %d, want none", len(calls))
			}
			reason := run.blockedReason(t)
			for _, want := range []string{"prompt too large, not launched: 1", "over the limit of 1000000", "Largest contributors: section ", "(10", "Next step: split the work, or shorten"} {
				if !strings.Contains(reason, want) {
					t.Errorf("reason lacks %q: %s", want, reason)
				}
			}
		})
	}
}

// headerLikeText is task text that looks like a section header of the prompt,
// long enough that a reason quoting it would not fit in the state.
var headerLikeText = "Details:\n=== " + strings.Repeat("é", 2100) + " ===\n"

const (
	codexSizeRefusal  = "Error: turn/start failed: Input exceeds the maximum length of 1048576 characters."
	claudeSizeRefusal = `{"type":"result","subtype":"success","is_error":true,"result":"Prompt is too long","usage":{"input_tokens":0,"output_tokens":0}}`
)

// One size refusal blocks the task while this agent still holds it: nobody can
// claim it and start the same prompt in between, and nothing starts it later.
func TestRunSupervisorBlocksOnTheFirstSizeRefusal(t *testing.T) {
	for _, tc := range []struct {
		reviewer        bool
		cli, output, in string
	}{
		{false, "codex", codexSizeRefusal, "Input exceeds the maximum length"},
		{true, "codex", codexSizeRefusal, "Input exceeds the maximum length"},
		{false, "claude", claudeSizeRefusal, "Prompt is too long"},
		{true, "claude", claudeSizeRefusal, "Prompt is too long"},
	} {
		t.Run(sizeRoleName(tc.reviewer)+" "+tc.cli, func(t *testing.T) {
			run := newSizeRoleRun(t, tc.reviewer, tc.cli, func(task *models.Task) { task.Description = headerLikeText + strings.Repeat("d", 50_000) })
			competed := 0
			setBlockInterleaving(t, func() {
				competed++
				if err := run.claimAsCompetitor(t); err == nil {
					t.Error("a competing agent claimed the task before it was blocked")
				}
			})
			mock := &MockLLMAgent{ExitCode: 1, ExitError: stderrors.New("provider exit status 1"), Output: tc.output}
			run.run(t, mock)

			if calls := mock.GetCalls(); len(calls) != 1 || competed != 1 {
				t.Fatalf("provider starts = %d, competing claims = %d; want one of each", len(calls), competed)
			}
			reason := run.blockedReason(t)
			for _, want := range []string{tc.cli + " refused the prompt for its size", tc.in, "the limit applied before launch is 1000000", "Largest contributors: section ", "Next step: split the work"} {
				if !strings.Contains(reason, want) {
					t.Errorf("reason lacks %q: %s", want, reason)
				}
			}
			for _, entry := range run.task(t).History {
				if entry.Event == models.TaskEventClaimReleased {
					t.Errorf("the claim was released before the block: %+v", entry)
				}
			}
			if alerts := strings.Count(readAlerts(t, run.projectRoot), alertCategoryPromptTooLarge); alerts != 1 {
				t.Errorf("prompt-size alerts = %d, want 1", alerts)
			}

			run.run(t, mock)
			if calls := mock.GetCalls(); len(calls) != 1 {
				t.Errorf("a second supervisor started the refused prompt again: %d starts", len(calls))
			}
		})
	}
}

// claimAsCompetitor claims the task as a second agent of the same role.
func (r *sizeRoleRun) claimAsCompetitor(t *testing.T) error {
	t.Helper()
	id, role := "coder-2", models.RoleCoder
	if r.reviewer {
		id, role = blockFirstApproverID, models.RoleCodeReviewer
	}
	if err := r.bb.Modify(func(state *models.State) error {
		state.Agents[id] = testhelpers.RegisteredTestAgent(role)
		return nil
	}); err != nil {
		t.Fatalf("register %s: %v", id, err)
	}
	if !r.reviewer {
		_, err := ops.ClaimTask(r.projectRoot, r.taskID, id)
		return err
	}
	_, err := ops.ClaimReviewerTask(ops.ClaimReviewerTaskInput{ProjectRoot: r.projectRoot, AgentID: id, Role: role, TaskID: r.taskID, LeaseDuration: 300})
	return err
}

// The same text after the session answered means the conversation outgrew the
// context window: a fresh session may succeed, so the crash policy applies.
func TestRunSupervisorKeepsTheCrashPolicyForASessionThatAnswered(t *testing.T) {
	run := newSizeRoleRun(t, false, "claude", nil)
	mock := &MockLLMAgent{ExitCode: 1, ExitError: stderrors.New("provider exit status 1"),
		Output: `{"type":"result","subtype":"success","is_error":true,"result":"Prompt is too long","usage":{"input_tokens":900,"output_tokens":4200}}`}
	run.run(t, mock)

	if calls := mock.GetCalls(); len(calls) != 2 {
		t.Fatalf("provider starts = %d, want the crash threshold's 2", len(calls))
	}
	if reason := run.blockedReason(t); !strings.Contains(reason, "crash restart loop detected") {
		t.Fatalf("reason = %q, want the crash loop", reason)
	}
}

// A backend that shortens the output keeps the refusal recognizable: one start,
// then BLOCKED, wherever the provider's words are in its message.
func TestRunSupervisorBlocksOnTheFirstSizeRefusalOverACP(t *testing.T) {
	for name, stderr := range map[string]string{
		"long prefix": strings.Repeat("context ", 40) + "input_too_large",
		"JSON error":  `{"type":"error","message":"[400] Input exceeds the maximum length of 1048576 characters."}`,
	} {
		t.Run(name, func(t *testing.T) {
			binDir, starts := t.TempDir(), filepath.Join(t.TempDir(), "starts")
			testhelpers.WriteShellStub(t, filepath.Join(binDir, "acpx"), `#!/bin/sh
case "$*" in
  *" prompt "*)
    cat > /dev/null
    echo start >> "`+starts+`"
    printf '%s\n' '`+stderr+`' >&2
    exit 7
    ;;
esac
exit 0
`)
			t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			run := newSizeRoleRun(t, false, "codex-acp", nil)
			run.run(t, NewACPXAgent(""))

			content, err := os.ReadFile(starts)
			if err != nil {
				t.Fatalf("read starts: %v", err)
			}
			if got := strings.Count(string(content), "start"); got != 1 {
				t.Fatalf("provider starts = %d, want 1", got)
			}
			if reason := run.blockedReason(t); !strings.Contains(reason, "codex-acp refused the prompt for its size") || strings.Contains(reason, "context context") {
				t.Errorf("reason = %q", reason)
			}
		})
	}
}

// A prompt that cannot be launched is not an execution: growing past the limit
// at the spinning threshold holds the turn. A prompt that fits still counts.
func TestRunSupervisorOversizedPromptIsNotASpin(t *testing.T) {
	for _, grows := range []bool{true, false} {
		t.Run(map[bool]string{true: "outgrows the limit", false: "still fits"}[grows], func(t *testing.T) {
			run := newOrchestratorSizeRun(t, func(*models.State) {})
			mock := &MockLLMAgent{OnExecute: func(context.Context, string, string, string, string, []string) error {
				return run.bb.Modify(func(state *models.State) error {
					state.HumanNotes = append(state.HumanNotes, models.HumanNote{For: "all", Message: "Inspect the run", Timestamp: time.Now().UTC()})
					if grows {
						state.Goal.Description = strings.Repeat("é", promptCharacterLimit+100)
					}
					return nil
				})
			}}
			run.run(t, mock)

			if calls := mock.GetCalls(); len(calls) != 1 {
				t.Fatalf("provider starts = %d, want 1", len(calls))
			}
			alerts, state := readAlerts(t, run.root), mustReadState(t, run.bb)
			stopped := state.Config.Mode == models.SystemModeStopped
			if spun := strings.Contains(alerts, alertCategoryOrchestratorSpinning); spun == grows || stopped == grows {
				t.Errorf("spinning alert = %t, stopped = %t; want both %t\n%.600s", spun, stopped, !grows, alerts)
			}
			if held := strings.Count(alerts, alertCategoryPromptTooLarge); held != map[bool]int{true: 1, false: 0}[grows] {
				t.Errorf("prompt-size alerts = %d", held)
			}
		})
	}
}

// orchestratorSizeRun runs an orchestrator, at a spinning threshold of 1, for
// a few waits.
type orchestratorSizeRun struct {
	root, statePath string
	bb              *db.Blackboard
	waits           int
}

func newOrchestratorSizeRun(t *testing.T, edit func(*models.State)) *orchestratorSizeRun {
	t.Helper()
	root := t.TempDir()
	testhelpers.SetupTestGitRepo(t, root)
	statePath, _ := testhelpers.SetupLizaDir(t, root)
	state := testhelpers.CreateValidState()
	state.Config.OrchestratorPollInterval, state.Config.OrchestratorMaxWait = 1, 1
	state.Config.SpinningRestartThreshold = 1
	edit(state)
	return &orchestratorSizeRun{root: root, statePath: statePath, bb: testhelpers.WriteInitialState(t, statePath, state)}
}

func (r *orchestratorSizeRun) run(t *testing.T, mock *MockLLMAgent) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), supervisorRunHangGuard)
	defer cancel()
	previous := newSupervisorDelayTimer
	newSupervisorDelayTimer = func(time.Duration) *time.Timer {
		if r.waits++; r.waits == 4 {
			cancel()
		}
		return time.NewTimer(0)
	}
	t.Cleanup(func() { newSupervisorDelayTimer = previous })
	err := RunSupervisor(ctx, SupervisorConfig{
		AgentID: "orchestrator-1", Role: models.RoleOrchestrator, ProjectRoot: r.root, StatePath: r.statePath, LogPath: paths.New(r.root).LogPath(),
		SpecsDir: filepath.Join(r.root, "specs"), CLIName: "codex", LLMAgent: mock,
	})
	if err != nil && !stderrors.Is(err, context.Canceled) {
		t.Fatalf("RunSupervisor: %v", err)
	}
}

// The orchestrator has no task to block. Its too-large prompt is never
// launched; it alerts once and waits, without stopping the system.
func TestRunSupervisorHoldsAnOversizedOrchestratorPrompt(t *testing.T) {
	run := newOrchestratorSizeRun(t, func(state *models.State) {
		state.Goal.Description = strings.Repeat("é", promptCharacterLimit)
		state.HumanNotes = []models.HumanNote{{For: "all", Message: "Inspect the run", Timestamp: time.Now().UTC()}}
	})
	mock := &MockLLMAgent{}
	run.run(t, mock)

	if calls := mock.GetCalls(); len(calls) != 0 || run.waits < 4 {
		t.Fatalf("provider starts = %d after %d held turns, want none after 4", len(calls), run.waits)
	}
	alerts := readAlerts(t, run.root)
	if got := strings.Count(alerts, alertCategoryPromptTooLarge); got != 1 || !strings.Contains(alerts, "orchestrator-1: prompt too large, not launched") {
		t.Errorf("prompt-size alerts = %d, want 1:\n%.500s", got, alerts)
	}
	after := mustReadState(t, run.bb)
	if after.Config.Mode == models.SystemModeStopped || strings.Contains(alerts, alertCategoryOrchestratorSpinning) {
		t.Errorf("holding the prompt stopped the system (mode %q)", after.Config.Mode)
	}
	if ops.CountUnseenHumanNotes(after) != 1 {
		t.Error("the note was marked seen although no session read it")
	}
}
