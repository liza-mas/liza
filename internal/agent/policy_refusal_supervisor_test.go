package agent

import (
	"context"
	stderrors "errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/providersignal"
	"github.com/liza-mas/liza/internal/rolemodels"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// The refusal of DEV-1320, as `codex exec --json` printed it: plain text in both
// events, no code. The account link is replaced.
const (
	policyRefusalText  = "This content was flagged for possible cybersecurity risk. If this seems wrong, try rephrasing your request. If you’re doing authorized security work, apply for access via https://provider.invalid/access before retrying."
	policyRefusalError = `{"type":"error","message":"` + policyRefusalText + `"}`
	policyRefusalTurn  = `{"type":"turn.failed","error":{"message":"` + policyRefusalText + `"}}`
	// What the session did first: its CLI's own warning, then a tool.
	policyRefusalActivity = `{"type":"thread.started","thread_id":"01a2a610-0000-7000-8000-000000000000"}
{"type":"item.completed","item":{"id":"item_0","type":"error","message":"Enabled hooks may run without review for this invocation.","severity":"warning"}}
{"type":"item.started","item":{"id":"item_1","type":"tool_call","tool":"exec"}}
{"type":"item.completed","item":{"id":"item_1","type":"tool_call","tool":"exec"}}
`
	policyRefusalWording = "possible cybersecurity risk"
)

// codexStub is a codex on PATH that prints fixed streams and exits with a code.
type codexStub struct{ starts string }

func newCodexStub(t *testing.T, stdout, stderr string, exit string) *codexStub {
	t.Helper()
	dir := t.TempDir()
	stub := &codexStub{starts: filepath.Join(dir, "starts")}
	writeTestFile(t, filepath.Join(dir, "stdout"), stdout+"\n")
	writeTestFile(t, filepath.Join(dir, "stderr"), stderr)
	binDir := t.TempDir()
	testhelpers.WriteShellStub(t, filepath.Join(binDir, "codex"), "#!/bin/sh\n"+fakeCodexHookDiscovery+
		`cat > /dev/null
echo start >> "`+stub.starts+`"
cat "`+filepath.Join(dir, "stdout")+`"
cat "`+filepath.Join(dir, "stderr")+`" >&2
exit `+exit+"\n")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return stub
}

func (s *codexStub) count(t *testing.T) int {
	t.Helper()
	content, err := os.ReadFile(s.starts)
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("read starts: %v", err)
	}
	return strings.Count(string(content), "start")
}

// loggedCLIAgent runs the CLI as a run with agent logs does, which asks Codex
// for its JSON events.
func loggedCLIAgent(t *testing.T) *CLIAgent {
	t.Helper()
	return NewCLIAgent(t.TempDir())
}

// requireHeldForAHuman checks that the task waits for a person: BLOCKED, with an
// ask in our words.
func requireHeldForAHuman(t *testing.T, task *models.Task) {
	t.Helper()
	if task.Status != models.TaskStatusBlocked {
		t.Fatalf("%s = %s, want BLOCKED", task.ID, task.Status)
	}
	human, ok := models.CurrentAwaitingHuman(task)
	if !ok || !strings.Contains(human.Ask, policyRefusalWording) {
		reason := ""
		if task.BlockedReason != nil {
			reason = *task.BlockedReason
		}
		t.Fatalf("%s asks no person about the refusal (ask %q, reason %q)", task.ID, human.Ask, reason)
	}
}

// requireNoProviderText checks that the provider's own words and link stay in
// the agent logs.
func requireNoProviderText(t *testing.T, projectRoot, statePath string) {
	t.Helper()
	state, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	for _, private := range []string{"try rephrasing", "provider.invalid"} {
		if strings.Contains(string(state), private) || strings.Contains(readAlerts(t, projectRoot), private) {
			t.Errorf("the provider's text %q left the agent logs", private)
		}
	}
}

// One refusal holds the task while this agent still has it: no peer can claim it
// and send the same content again, and nothing starts it later.
func TestRunSupervisorHoldsWorkItsProviderRefused(t *testing.T) {
	for _, reviewer := range []bool{false, true} {
		for name, events := range map[string]string{
			"error event":       policyRefusalError,
			"turn.failed event": policyRefusalTurn,
			"both events":       policyRefusalError + "\n" + policyRefusalTurn,
		} {
			t.Run(sizeRoleName(reviewer)+" "+name, func(t *testing.T) {
				stub := newCodexStub(t, policyRefusalActivity+events, "", "1")
				run := newSizeRoleRun(t, reviewer, "codex", nil)
				competed := 0
				setBlockInterleaving(t, func() {
					competed++
					if err := run.claimAsCompetitor(t); err == nil {
						t.Error("a competing agent claimed the refused task before it was held")
					}
				})

				run.run(t, loggedCLIAgent(t))

				if got := stub.count(t); got != 1 || competed != 1 {
					t.Errorf("provider starts = %d, competing claims = %d; want one of each", got, competed)
				}
				task := run.task(t)
				requireHeldForAHuman(t, task)
				if task.AssignedTo != nil || task.ReviewingBy != nil {
					t.Errorf("held task still owned: assigned %v reviewing %v", task.AssignedTo, task.ReviewingBy)
				}
				for _, entry := range task.History {
					if entry.Event == models.TaskEventClaimReleased {
						t.Errorf("the claim was released before the hold: %+v", entry)
					}
				}
				requireNoProviderText(t, run.projectRoot, run.statePath)
				if reviewer {
					evidence, err := providersignal.ReviewerLaunchEvidence(run.projectRoot, models.RoleCodeReviewer, rolemodels.Entry{CLI: "codex"})
					if err != nil {
						t.Fatalf("launch evidence: %v", err)
					}
					if evidence != (providersignal.LaunchEvidence{}) {
						t.Errorf("the refusal counted as a failing launch of its provider: %+v", evidence)
					}
				}

				run.run(t, loggedCLIAgent(t))
				if got := stub.count(t); got != 1 {
					t.Errorf("a second supervisor sent the refused work again: %d starts", got)
				}
			})
		}
	}
}

// The refused session's uncommitted edits are on the task branch.
func TestRunSupervisorKeepsTheWorkOfARefusedSession(t *testing.T) {
	stub := newCodexStub(t, policyRefusalActivity+policyRefusalError+"\n"+policyRefusalTurn, "", "1")
	run := newSizeRoleRun(t, false, "codex", nil)
	base := testhelpers.MustGit(t, run.worktreeDir, "rev-parse", "HEAD")
	declared := false
	run.run(t, declaringProvider{LLMAgent: loggedCLIAgent(t), declare: func() {
		if declared {
			return
		}
		declared = true
		declareDoerWork(t, run.projectRoot, run.taskID, "README.md", doerWorkStagedName, doerWorkUntrackedName)
		leaveDoerWork(t, run.worktreeDir)
	}})

	if got := stub.count(t); got != 1 {
		t.Errorf("provider starts = %d, want 1", got)
	}
	task := run.task(t)
	requireHeldForAHuman(t, task)
	assertWorktreeAndBranchKept(t, run.projectRoot, task)
	assertDoerWorkCommitted(t, run.worktreeDir, base)
}

// Refusals are about the content: any number of them, across agents and tasks,
// say nothing about the provider.
func TestPolicyRefusalsNeverCountAgainstTheProvider(t *testing.T) {
	stub := newCodexStub(t, policyRefusalActivity+policyRefusalError+"\n"+policyRefusalTurn, "", "1")
	f := newFleet(t, "task-a", "task-b", "task-c", "task-d")
	f.newBackend = func() LLMAgent { return loggedCLIAgent(t) }
	f.run(t, models.RoleCoder, "coder-1", "coder-2")

	eventually(t, "every task is held, or the provider is stopped", func() bool {
		held := 0
		for _, task := range f.state(t).Tasks {
			if task.Status == models.TaskStatusBlocked {
				held++
			}
		}
		return held == 4 || f.blocked()
	})
	if f.blocked() || fileExists(t, providersignal.CrashEvidencePath(f.root, fleetCLI)) {
		t.Fatal("policy refusals counted as crashes of their provider")
	}
	state := f.state(t)
	for i := range state.Tasks {
		requireHeldForAHuman(t, &state.Tasks[i])
	}
	if got := stub.count(t); got != 4 {
		t.Errorf("provider starts = %d, want one per task", got)
	}
}

// The orchestrator holds no task, so a refusal holds the run instead.
func TestRunSupervisorPausesWhenTheOrchestratorIsRefused(t *testing.T) {
	stub := newCodexStub(t, policyRefusalActivity+policyRefusalError+"\n"+policyRefusalTurn, "", "1")
	previousPoll := pausePollInterval
	pausePollInterval = 5 * time.Millisecond
	previousTimer := newSupervisorDelayTimer
	newSupervisorDelayTimer = func(time.Duration) *time.Timer { return time.NewTimer(time.Millisecond) }
	t.Cleanup(func() { pausePollInterval, newSupervisorDelayTimer = previousPoll, previousTimer })

	run := newOrchestratorSizeRun(t, func(state *models.State) {
		state.Config.SpinningRestartThreshold = 10
		state.HumanNotes = []models.HumanNote{{For: "all", Message: "Inspect the run", Timestamp: time.Now().UTC()}}
	})
	mode := func() models.SystemMode {
		state, err := run.bb.ReadSnapshot()
		if err != nil {
			t.Fatalf("read state: %v", err)
		}
		return state.Config.Mode
	}
	ctx, cancel := context.WithTimeout(context.Background(), supervisorRunHangGuard)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- RunSupervisor(ctx, SupervisorConfig{
			AgentID: "orchestrator-1", Role: models.RoleOrchestrator, ProjectRoot: run.root, StatePath: run.statePath, LogPath: paths.New(run.root).LogPath(),
			SpecsDir: filepath.Join(run.root, "specs"), CLIName: "codex", LLMAgent: loggedCLIAgent(t), ExecutionTimeout: 10 * time.Second,
		})
	}()
	eventually(t, "the run pauses, or the refused turn starts again", func() bool {
		return mode() == models.SystemModePaused || stub.count(t) > 1
	})
	select {
	case err := <-done:
		t.Fatalf("RunSupervisor = %v while the run was paused, want it to wait", err)
	case <-time.After(20 * pausePollInterval): // one that ignored the pause would start again
	}
	paused := mode()
	cancel()
	if err := <-done; err != nil && !stderrors.Is(err, context.Canceled) {
		t.Fatalf("RunSupervisor: %v", err)
	}

	if got := stub.count(t); got != 1 || paused != models.SystemModePaused {
		t.Fatalf("provider starts = %d, mode %s; want 1 and PAUSED", got, paused)
	}
	alerts := readAlerts(t, run.root)
	if got := strings.Count(alerts, "PROVIDER POLICY REFUSAL"); got != 1 || !strings.Contains(alerts, policyRefusalWording) {
		t.Errorf("policy refusal alerts = %d, want 1 that says why:\n%s", got, alerts)
	}
	requireNoProviderText(t, run.root, run.statePath)
}
