package ops

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/sessionvalidation"
	"github.com/liza-mas/liza/internal/testhelpers"
)

type assignmentPreflightFixture struct {
	root      string
	bb        *db.Blackboard
	authority models.AgentAuthority
}

func newAssignmentPreflightFixture(t *testing.T, status models.TaskStatus) assignmentPreflightFixture {
	t.Helper()
	root := t.TempDir()
	testhelpers.SetupTestGitRepo(t, root)
	stateFile, _ := testhelpers.SetupLizaDir(t, root)
	state := testhelpers.CreateValidState()
	task := testhelpers.BuildTaskByStatus("task-1", status, time.Now().UTC())
	task.Validation = []string{"canonical check"}
	task.ValidationPrerequisites = []models.ValidationPrerequisite{{Command: "canonical check", Env: []string{"VALIDATION_TEST_REQUIRED"}}}
	if status != models.TaskStatusReady {
		wt, head := createClaimReviewWorktree(t, root, task.ID)
		base := testhelpers.MustGit(t, root, "rev-parse", "integration")
		task.Worktree = &wt
		task.BaseCommit = &base
		if task.ReviewCommit != nil {
			task.ReviewCommit = &head
		}
	}
	state.Tasks = []models.Task{task}
	state.Config.AgentTools = map[string]models.AgentToolConfig{"fixture": {ValidationExecution: "local"}}
	for _, id := range []string{"coder-1", "code-reviewer-1"} {
		role := models.RoleCoder
		if id == "code-reviewer-1" {
			role = models.RoleCodeReviewer
		}
		agent := testhelpers.RegisteredTestAgent(role)
		agent.Status = models.AgentStatusIdle
		agent.Generation = lifecycleGenerationA
		agent.Provider = "fixture"
		state.Agents[id] = agent
	}
	return assignmentPreflightFixture{root: root, bb: testhelpers.WriteInitialState(t, stateFile, state), authority: models.AgentAuthority{ID: "coder-1", Generation: lifecycleGenerationA}}
}

func (f assignmentPreflightFixture) session(present bool) *ValidationSession {
	env := []string{"PATH=/usr/bin:/bin"}
	if present {
		env = append(env, "VALIDATION_TEST_REQUIRED=fixture-value")
	}
	return &ValidationSession{Environment: env, Execution: "local"}
}

func (f assignmentPreflightFixture) state(t *testing.T) *models.State {
	t.Helper()
	state, err := f.bb.Read()
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func requireAssignmentPreflightError(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, sessionvalidation.ErrPreflight) {
		t.Fatalf("expected validation preflight failure, got %v", err)
	}
}

func TestClaimTaskValidationPreflightBeforeAssignment(t *testing.T) {
	t.Parallel()
	for _, status := range []models.TaskStatus{models.TaskStatusReady, models.TaskStatusRejected, models.TaskStatusIntegrationFailed} {
		t.Run(string(status), func(t *testing.T) {
			f := newAssignmentPreflightFixture(t, status)
			before := f.state(t).FindTask("task-1")
			_, err := ClaimTaskWithAuthority(f.root, "task-1", f.authority, f.session(false))
			requireAssignmentPreflightError(t, err)
			after := f.state(t)
			if task := after.FindTask("task-1"); task.Status != before.Status || task.Iteration != before.Iteration {
				t.Fatalf("failed preflight changed lifecycle: %#v", task)
			}
			if after.Agents[f.authority.ID].Status == models.AgentStatusWorking {
				t.Fatal("failed preflight assigned executable work")
			}
			if record := after.ValidationReadiness[f.authority.ID]["task-1"]; record.Result != "failed" || record.Code == "" {
				t.Fatalf("missing safe failure record: %#v", record)
			}
			if _, err := ClaimTaskWithAuthority(f.root, "task-1", f.authority, f.session(true)); err != nil {
				t.Fatalf("repaired environment failed: %v", err)
			}
			if task := f.state(t).FindTask("task-1"); task.Status != models.TaskStatusImplementing {
				t.Fatalf("repaired session did not claim: %s", task.Status)
			}
		})
	}
}

func TestResumeValidationPreflightPreservesWorkAndReleasesOwnership(t *testing.T) {
	t.Parallel()
	for _, handoff := range []bool{false, true} {
		t.Run(map[bool]string{false: "owned", true: "handoff"}[handoff], func(t *testing.T) {
			f := newAssignmentPreflightFixture(t, models.TaskStatusImplementing)
			if err := f.bb.Modify(func(s *models.State) error { s.FindTask("task-1").HandoffPending = handoff; return nil }); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(f.root, ".worktrees/task-1/unfinished.txt")
			if err := os.WriteFile(path, []byte("preserve unfinished work"), 0600); err != nil {
				t.Fatal(err)
			}
			var err error
			if handoff {
				_, err = ResumeHandoff(ResumeHandoffInput{ProjectRoot: f.root, AgentID: f.authority.ID, Authority: &f.authority, Session: f.session(false)})
			} else {
				_, err = ResumeOwnedTask(ResumeOwnedTaskInput{ProjectRoot: f.root, AgentID: f.authority.ID, Authority: &f.authority, Session: f.session(false)})
			}
			requireAssignmentPreflightError(t, err)
			task := f.state(t).FindTask("task-1")
			if task.Status != models.TaskStatusReady || task.AssignedTo != nil || task.Worktree == nil {
				t.Fatalf("ownership was not coherently released: %#v", task)
			}
			if content, err := os.ReadFile(path); err != nil || string(content) != "preserve unfinished work" {
				t.Fatalf("lost unfinished work: %v", err)
			}
			// Existing recovery requires a clean preserved worktree. The operator
			// commits the surviving WIP before allowing another executable claim.
			testhelpers.MustGit(t, filepath.Dir(path), "add", "unfinished.txt")
			testhelpers.MustGit(t, filepath.Dir(path), "commit", "-m", "Preserve interrupted work for recovery")
			if _, err := ClaimTaskWithAuthority(f.root, "task-1", f.authority, f.session(true)); err != nil {
				t.Fatalf("repaired reclaim failed: %v", err)
			}
			if content, err := os.ReadFile(path); err != nil || string(content) != "preserve unfinished work" {
				t.Fatalf("reclaim lost unfinished work: %v", err)
			}
		})
	}
}

func TestResumePreflightHaltPreservesUnrenewedOwnership(t *testing.T) {
	for _, handoff := range []bool{false, true} {
		t.Run(map[bool]string{false: "owned", true: "handoff"}[handoff], func(t *testing.T) {
			f := newAssignmentPreflightFixture(t, models.TaskStatusImplementing)
			if err := f.bb.Modify(func(state *models.State) error {
				task := state.FindTask("task-1")
				task.AssignedTo = &f.authority.ID
				task.HandoffPending = handoff
				state.Config.Mode = models.SystemModePaused
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			var err error
			if handoff {
				_, err = ResumeHandoff(ResumeHandoffInput{ProjectRoot: f.root, AgentID: f.authority.ID, Authority: &f.authority, Session: f.session(true)})
			} else {
				_, err = ResumeOwnedTask(ResumeOwnedTaskInput{ProjectRoot: f.root, AgentID: f.authority.ID, Authority: &f.authority, Session: f.session(true)})
			}
			if !errors.Is(err, ErrSystemHalted) {
				t.Fatalf("resume error = %v, want system halt", err)
			}
			task := f.state(t).FindTask("task-1")
			if task.AssignedTo == nil || *task.AssignedTo != f.authority.ID || task.HandoffPending != handoff || task.Status != models.TaskStatusImplementing {
				t.Fatalf("halt before resume renewal changed prior claim: %#v", task)
			}
		})
	}
}

func TestReviewerValidationPreflightBeforeAssignmentAndReclaim(t *testing.T) {
	for _, path := range []string{"claim", "await-resubmission", "early-resubmission"} {
		t.Run(path, func(t *testing.T) {
			f := newAssignmentPreflightFixture(t, models.TaskStatusReadyForReview)
			authority := models.AgentAuthority{ID: "code-reviewer-1", Generation: lifecycleGenerationA}
			if path == "early-resubmission" {
				if err := f.bb.Modify(func(s *models.State) error {
					task := s.FindTask("task-1")
					task.History = append(task.History, models.TaskHistoryEntry{Time: time.Now().UTC(), Event: models.TaskEventRejected, Agent: &authority.ID})
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			before := f.state(t).FindTask("task-1")
			call := func(present bool) error {
				if path == "claim" {
					_, err := ClaimReviewerTask(ClaimReviewerTaskInput{ProjectRoot: f.root, AgentID: authority.ID, Authority: &authority, Session: f.session(present)})
					return err
				}
				t.Setenv(brand.EnvName("AGENT_ID"), authority.ID)
				t.Setenv(brand.EnvName("AGENT_GENERATION"), authority.Generation)
				t.Setenv("VALIDATION_TEST_REQUIRED", "")
				if present {
					t.Setenv("VALIDATION_TEST_REQUIRED", "fixture-value")
				}
				if path == "early-resubmission" {
					_, err := AwaitResubmissionWithAuthority(context.Background(), f.root, "task-1", authority, time.Minute)
					return err
				}
				ownership, err := acquireReviewOwnershipSnapshot(f.bb, authority.ID, "task-1", &authority, time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				resolver, _, err := loadResolver(f.root)
				if err != nil {
					t.Fatal(err)
				}
				_, err = reclaimForReview(f.root, f.bb, "task-1", authority.ID, &authority, resolver, "coding-pair", ownership.reservation)
				return err
			}
			requireAssignmentPreflightError(t, call(false))
			task := f.state(t).FindTask("task-1")
			if task.Status != models.TaskStatusReadyForReview || task.ReviewingBy != nil || *task.ReviewCommit != *before.ReviewCommit {
				t.Fatalf("failed review preflight changed reviewed work: %#v", task)
			}
			if path == "await-resubmission" {
				release := installConcernHoldForTest(t, f.bb, models.ConcernInput{Work: []string{before.ID}})
				testhelpers.RequireErrorContains(t, call(true), "test-decomposition-concern")
				release()
			}
			if err := call(true); err != nil {
				t.Fatalf("repaired reviewer rejected: %v", err)
			}
			if task := f.state(t).FindTask("task-1"); task.Status != models.TaskStatusReviewing || task.ReviewingBy == nil || *task.ReviewingBy != authority.ID {
				t.Fatalf("reviewer not assigned: %#v", task)
			}
		})
	}
}

func TestValidationPreflightRejectsStaleStateAndNeverReusesSuccess(t *testing.T) {
	t.Parallel()
	f := newAssignmentPreflightFixture(t, models.TaskStatusImplementing)
	p, err := PrepareValidationPreflight(f.root, "task-1", f.authority.ID, "", f.session(true))
	if err != nil {
		t.Fatal(err)
	}
	if p.SessionScope() == "" {
		t.Fatal("missing retained-session identity")
	}
	if err := f.bb.Modify(func(s *models.State) error { s.FindTask("task-1").Validation[0] = "edited"; return nil }); err != nil {
		t.Fatal(err)
	}
	requireAssignmentPreflightError(t, p.CheckCurrent(f.state(t)))
	_, err = PrepareValidationPreflight(f.root, "task-1", f.authority.ID, "", f.session(true))
	requireAssignmentPreflightError(t, err)
}

func TestValidationPreflightLaunchRejectsPendingHandoff(t *testing.T) {
	t.Parallel()
	f := newAssignmentPreflightFixture(t, models.TaskStatusImplementing)
	p, err := PrepareValidationPreflight(f.root, "task-1", f.authority.ID, "", f.session(true))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.CheckLaunchCurrent(f.state(t)); err != nil {
		t.Fatal(err)
	}
	if err := f.bb.Modify(func(s *models.State) error { s.FindTask("task-1").HandoffPending = true; return nil }); err != nil {
		t.Fatal(err)
	}
	requireAssignmentPreflightError(t, p.CheckLaunchCurrent(f.state(t)))
	p, err = PrepareValidationPreflight(f.root, "task-1", f.authority.ID, "", f.session(true))
	if err != nil {
		t.Fatal(err)
	}
	requireAssignmentPreflightError(t, p.CheckLaunchCurrent(f.state(t)))
}

func TestValidationPreflightOperatorAssignmentRejectedWithoutMutation(t *testing.T) {
	t.Parallel()
	f := newAssignmentPreflightFixture(t, models.TaskStatusBlocked)
	before := f.state(t).FindTask("task-1")
	_, err := UnblockTask(f.root, "task-1", "coder-1", "repaired", "orchestrator-1")
	if err == nil || !strings.Contains(err.Error(), "without --assign-to") {
		t.Fatalf("operator assignment accepted: %v", err)
	}
	if task := f.state(t).FindTask("task-1"); task.Status != before.Status || optionalValue(task.AssignedTo) != optionalValue(before.AssignedTo) {
		t.Fatalf("operator rejection changed ownership: %#v", task)
	}
}

func TestValidationPreflightCooldownTracksActualContext(t *testing.T) {
	t.Parallel()
	f := newAssignmentPreflightFixture(t, models.TaskStatusImplementing)
	_, err := PrepareValidationPreflight(f.root, "task-1", f.authority.ID, "", f.session(false))
	requireAssignmentPreflightError(t, err)
	state := f.state(t)
	task := state.FindTask("task-1")
	if !ValidationRetryPending(f.root, state, task, f.authority.ID, f.session(false)) {
		t.Fatal("unchanged failure did not enter cooldown")
	}
	if ValidationRetryPending(f.root, state, task, f.authority.ID, f.session(true)) {
		t.Fatal("changed environment retained cooldown")
	}
	forced := f.session(false)
	forced.ForceCheck = true
	if ValidationRetryPending(f.root, state, task, f.authority.ID, forced) {
		t.Fatal("explicit recheck retained cooldown")
	}
	state.Config.AgentTools["other"] = models.AgentToolConfig{ValidationExecution: "local"}
	if ValidationRetryPending(f.root, state, task, f.authority.ID, f.session(false)) {
		t.Fatal("changed config retained cooldown")
	}
	state = f.state(t)
	task = state.FindTask("task-1")
	testhelpers.MustGit(t, filepath.Join(f.root, *task.Worktree), "commit", "--allow-empty", "-m", "new worktree identity")
	if ValidationRetryPending(f.root, state, task, f.authority.ID, f.session(false)) {
		t.Fatal("changed commit retained cooldown")
	}
}

func TestReviewerValidationPreflightCooldownDoesNotStarveOtherWork(t *testing.T) {
	t.Parallel()
	f := newAssignmentPreflightFixture(t, models.TaskStatusReadyForReview)
	authority := models.AgentAuthority{ID: "code-reviewer-1", Generation: lifecycleGenerationA}
	input := ClaimReviewerTaskInput{ProjectRoot: f.root, AgentID: authority.ID, Authority: &authority, Session: f.session(false)}
	_, err := ClaimReviewerTask(input)
	requireAssignmentPreflightError(t, err)
	if err := f.bb.Modify(func(s *models.State) error {
		other := testhelpers.BuildTaskByStatus("other", models.TaskStatusReadyForReview, time.Now().UTC())
		other.Priority = 2
		other.Worktree = nil
		s.Tasks = append(s.Tasks, other)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	result, err := ClaimReviewerTask(input)
	if err != nil || result == nil || result.TaskID != "other" {
		t.Fatalf("cooling failed task starved unrelated work: %#v, %v", result, err)
	}
}

func TestReviewerValidationPreflightPreservesEarlierBoundaryFailure(t *testing.T) {
	t.Parallel()
	for _, ready := range []bool{false, true} {
		t.Run(map[bool]string{false: "preflight fails", true: "preflight succeeds"}[ready], func(t *testing.T) {
			f := newAssignmentPreflightFixture(t, models.TaskStatusReadyForReview)
			authority := models.AgentAuthority{ID: "code-reviewer-1", Generation: lifecycleGenerationA}
			const brokenID = "boundary-broken"
			if err := f.bb.Modify(func(s *models.State) error {
				protected := s.FindTask("task-1")
				protected.Priority = 2
				broken := testhelpers.BuildTaskByStatus(brokenID, models.TaskStatusReadyForReview, time.Now().UTC())
				// Its commit metadata is valid, but its recorded worktree is gone.
				// That non-repairable boundary failure must survive B's preflight.
				broken.BaseCommit = protected.BaseCommit
				broken.ReviewCommit = protected.ReviewCommit
				lease := time.Now().Add(time.Minute)
				broken.LeaseExpires = &lease
				s.Tasks = append(s.Tasks, broken)
				coder := s.Agents["coder-1"]
				coder.Status = models.AgentStatusWorking
				id := brokenID
				coder.CurrentTask = &id
				s.Agents["coder-1"] = coder
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			assertBoundaryFailure := func() {
				t.Helper()
				state := f.state(t)
				broken := state.FindTask(brokenID)
				if broken.Status != models.TaskStatusIntegrationFailed || broken.AssignedTo != nil || broken.LeaseExpires != nil {
					t.Fatalf("earlier boundary failure was not persisted: %#v", broken)
				}
				marks := 0
				for _, entry := range broken.History {
					if entry.Event == models.TaskEventIntegrationFailed {
						marks++
					}
				}
				if marks != 1 || len(broken.FailedBy) != 1 || broken.FailedBy[0] != authority.ID {
					t.Fatalf("boundary failure must be recorded exactly once: marks=%d failed_by=%v", marks, broken.FailedBy)
				}
				if coder := state.Agents["coder-1"]; coder.CurrentTask != nil || coder.Status == models.AgentStatusWorking {
					t.Fatalf("boundary-failed task kept its executable owner: %#v", coder)
				}
			}
			input := ClaimReviewerTaskInput{ProjectRoot: f.root, AgentID: authority.ID, Authority: &authority, Session: f.session(ready)}
			result, err := ClaimReviewerTask(input)
			if !ready {
				requireAssignmentPreflightError(t, err)
				assertBoundaryFailure()
				if task := f.state(t).FindTask("task-1"); task.Status != models.TaskStatusReadyForReview || task.ReviewingBy != nil {
					t.Fatalf("failed preflight assigned protected candidate: %#v", task)
				}
				input.Session = f.session(true)
				result, err = ClaimReviewerTask(input)
			}
			if err != nil || result == nil || result.TaskID != "task-1" {
				t.Fatalf("protected candidate claim failed: %#v, %v", result, err)
			}
			assertBoundaryFailure()
		})
	}
}

func TestValidationPreflightDiscardsGenerationChangedDuringProbe(t *testing.T) {
	t.Parallel()
	f := newAssignmentPreflightFixture(t, models.TaskStatusImplementing)
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := listener.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.bb.Modify(func(s *models.State) error {
		s.FindTask("task-1").ValidationPrerequisites[0].Probes = [][]string{{binary, "-test.run=^TestValidationPreflightProbeHandshake$"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	session := f.session(true)
	session.Environment = append(session.Environment, "OPS_PREFLIGHT_HANDSHAKE="+listener.Addr().String())
	done := make(chan struct{})
	var probeErr error
	go func() {
		_, probeErr = PrepareValidationPreflight(f.root, "task-1", f.authority.ID, "", session)
		close(done)
	}()
	// Closing the connection releases a waiting child on every failure path;
	// wait for Prepare to reap it before temporary fixture state is removed.
	var connection net.Conn
	defer func() {
		if connection != nil {
			connection.Close()
		}
		listener.Close()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			t.Error("preflight child did not terminate during cleanup")
		}
	}()
	accepted, err := listener.AcceptTCP()
	if err != nil {
		t.Fatalf("probe readiness handshake failed: %v", err)
	}
	connection = accepted
	if err := connection.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	// This mutation completes while the subprocess waits, proving the probe
	// does not hold the blackboard lock. Its later result must not be published.
	if err := f.bb.Modify(func(s *models.State) error {
		agent := s.Agents[f.authority.ID]
		agent.Generation = lifecycleGenerationB
		s.Agents[f.authority.ID] = agent
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := connection.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
		if !IsAgentAuthorityError(probeErr) {
			t.Fatalf("stale-generation probe accepted: %v", probeErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("probe did not finish")
	}
	if _, exists := f.state(t).ValidationReadiness[f.authority.ID]["task-1"]; exists {
		t.Fatal("stale-generation success was persisted")
	}
}

func TestValidationPreflightProbeHandshake(t *testing.T) {
	t.Parallel()
	address := os.Getenv("OPS_PREFLIGHT_HANDSHAKE")
	if address == "" {
		return
	}
	connection, err := net.DialTimeout("tcp", address, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if err := connection.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(connection, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
}

func TestResumeValidationPreflightSetupFailureStillDegrades(t *testing.T) {
	t.Parallel()
	f := newAssignmentPreflightFixture(t, models.TaskStatusImplementing)
	if err := f.bb.Modify(func(s *models.State) error { cmd := "exit 7"; s.Config.PostWorktreeCmd = &cmd; return nil }); err != nil {
		t.Fatal(err)
	}
	_, err := ResumeOwnedTask(ResumeOwnedTaskInput{ProjectRoot: f.root, AgentID: f.authority.ID, Authority: &f.authority, Session: f.session(true)})
	if !errors.Is(err, ErrAgentDegraded) {
		t.Fatalf("setup failure lost degradation: %v", err)
	}
	state := f.state(t)
	if state.AgentHealth[f.authority.ID].State != models.AgentHealthDegraded {
		t.Fatal("setup failure did not persist global degraded health")
	}
	if task := state.FindTask("task-1"); task.AssignedTo != nil || task.Status != models.TaskStatusReady || task.Worktree == nil {
		t.Fatalf("setup failure left executable ownership: %#v", task)
	}
}

func TestValidationPreflightForcedRepairClearsCooldown(t *testing.T) {
	t.Parallel()
	shell := testhelpers.ResolveBashForScripts(t)
	f := newAssignmentPreflightFixture(t, models.TaskStatusImplementing)
	marker := filepath.Join(t.TempDir(), "repaired")
	if err := f.bb.Modify(func(s *models.State) error {
		s.FindTask("task-1").ValidationPrerequisites[0].Probes = [][]string{{shell, "-c", `test -f "$1"`, "probe", marker}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, err := PrepareValidationPreflight(f.root, "task-1", f.authority.ID, "", f.session(true))
	requireAssignmentPreflightError(t, err)
	if err := os.WriteFile(marker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	session := f.session(true)
	session.ForceCheck = true
	if _, err := PrepareValidationPreflight(f.root, "task-1", f.authority.ID, "", session); err != nil {
		t.Fatalf("forced repair failed: %v", err)
	}
	if _, err := PrepareValidationPreflight(f.root, "task-1", f.authority.ID, "", f.session(true)); err != nil {
		t.Fatalf("successful repair retained failure cooldown: %v", err)
	}
}

func TestValidationPreflightArtifactPolicyExplainsUnsupportedVersion(t *testing.T) {
	t.Parallel()
	f := newAssignmentPreflightFixture(t, models.TaskStatusImplementing)
	if err := f.bb.Modify(func(s *models.State) error {
		tool := s.Config.AgentTools["fixture"]
		tool.ValidationExecution = "artifact-only"
		s.Config.AgentTools["fixture"] = tool
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	session := f.session(true)
	session.Execution = "artifact-only"
	_, err := PrepareValidationPreflight(f.root, "task-1", f.authority.ID, "", session)
	requireAssignmentPreflightError(t, err)
	if !strings.Contains(err.Error(), "validation artifacts are not implemented in this version") {
		t.Fatalf("missing explicit unsupported-artifact guidance: %v", err)
	}
}

// runSlowProbePreflight runs a supervisor-session preflight whose probes each
// succeed after sleep, so only a deadline can fail them. Non-nil limits are
// written as the state.yaml `config.validation_preflight` section.
func runSlowProbePreflight(t *testing.T, sleep time.Duration, probes int, limits *models.ValidationPreflightConfig) (time.Duration, error) {
	t.Helper()
	f := newSlowProbeFixture(t, probes, limits)
	session := f.session(true)
	session.Environment = append(session.Environment, slowProbeSleepEnv+"="+strconv.FormatInt(sleep.Milliseconds(), 10), slowProbeRaceEnv)
	start := time.Now()
	_, err := PrepareValidationPreflight(f.root, "task-1", f.authority.ID, "", session)
	return time.Since(start), err
}

const slowProbeSleepEnv = "OPS_PREFLIGHT_SLEEP_MS"

// slowProbeRaceEnv drops the race runtime's default 1 s exit delay from the
// probe child, so a -race build keeps the probe's runtime equal to its sleep.
const slowProbeRaceEnv = "GORACE=atexit_sleep_ms=0"

func newSlowProbeFixture(t *testing.T, probes int, limits *models.ValidationPreflightConfig) assignmentPreflightFixture {
	t.Helper()
	f := newAssignmentPreflightFixture(t, models.TaskStatusImplementing)
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.bb.Modify(func(s *models.State) error {
		argv := make([][]string, probes)
		for i := range argv {
			argv[i] = []string{binary, "-test.run=^TestValidationPreflightSlowProbe$"}
		}
		s.FindTask("task-1").ValidationPrerequisites[0].Probes = argv
		s.Config.ValidationPreflight = limits
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return f
}

func requireProbeTimeoutAt(t *testing.T, err error, check int) {
	t.Helper()
	var failure *sessionvalidation.Error
	if !errors.As(err, &failure) || failure.Code != "probe_timeout" || failure.CheckIndex != check {
		t.Fatalf("want probe_timeout at check %d, got %v", check, err)
	}
}

// D-163: healthy probes slower than the former fixed 10 s per-probe and 30 s
// whole-check deadlines pass under the default configuration.
func TestValidationPreflightDefaultAllowsSlowHealthyProbes(t *testing.T) {
	if testing.Short() {
		t.Skip("runs three 11 s probes")
	}
	t.Parallel()
	if elapsed, err := runSlowProbePreflight(t, 11*time.Second, 3, nil); err != nil {
		t.Fatalf("slow healthy probes failed after %s: %v", elapsed, err)
	}
}

func TestValidationPreflightConfiguredProbeTimeout(t *testing.T) {
	t.Parallel()
	elapsed, err := runSlowProbePreflight(t, 3*time.Second, 1, &models.ValidationPreflightConfig{ProbeTimeoutSeconds: 1})
	requireProbeTimeoutAt(t, err, 0)
	if elapsed >= 3*time.Second {
		t.Fatalf("configured probe deadline ignored: waited %s", elapsed)
	}
}

func TestValidationPreflightConfiguredTotalTimeout(t *testing.T) {
	t.Parallel()
	elapsed, err := runSlowProbePreflight(t, 2*time.Second, 2, &models.ValidationPreflightConfig{ProbeTimeoutSeconds: 5, TimeoutSeconds: 3})
	requireProbeTimeoutAt(t, err, 1)
	if elapsed >= 4*time.Second {
		t.Fatalf("configured total deadline ignored: waited %s", elapsed)
	}
}

// An in-session check runs inside a provider tool call, so a configured total
// above the in-session ceiling cannot extend it past 30 s.
func TestValidationPreflightInSessionCeiling(t *testing.T) {
	// models.TestEffectiveValidationPreflightLimits pins the ceiling's value; this
	// pins that a check without a supervisor session is capped by it. Limits are
	// scaled 1/20: the 1.5 s ceiling stops a 2.25 s probe that the configured
	// 3 s probe limit would let finish, so an uncapped check passes and fails here.
	realLimits := validationPreflightLimits
	t.Cleanup(func() { validationPreflightLimits = realLimits })
	validationPreflightLimits = func(c models.Config, inSession bool) (time.Duration, time.Duration) {
		probe, total := realLimits(c, inSession)
		return probe / 20, total / 20
	}
	f := newSlowProbeFixture(t, 1, &models.ValidationPreflightConfig{ProbeTimeoutSeconds: 60, TimeoutSeconds: 120})
	t.Setenv(brand.EnvName("AGENT_ID"), f.authority.ID)
	t.Setenv(brand.EnvName("AGENT_GENERATION"), f.authority.Generation)
	t.Setenv("VALIDATION_TEST_REQUIRED", "fixture-value")
	t.Setenv(slowProbeSleepEnv, "2250")
	// Without a session the probe inherits this environment; without this, the
	// race runtime's exit delay would time out an uncapped 3 s probe too.
	raceName, raceValue, _ := strings.Cut(slowProbeRaceEnv, "=")
	t.Setenv(raceName, raceValue)
	_, err := PrepareValidationPreflight(f.root, "task-1", f.authority.ID, "", nil)
	requireProbeTimeoutAt(t, err, 0)
}

func TestPauseWaitsForProviderLaunchValidationProbe(t *testing.T) {
	f := newAssignmentPreflightFixture(t, models.TaskStatusReadyForReview)
	shell := testhelpers.ResolveBashForScripts(t)
	worktree := filepath.Join(f.root, paths.WorktreesDirName, "task-1")
	marker := filepath.Join(t.TempDir(), "probe-started")
	releaseFile := filepath.Join(t.TempDir(), "probe-release")
	probe := []string{shell, "-c", `touch "$1"; while [ ! -f "$2" ]; do sleep 0.02; done`, "probe", marker, releaseFile}
	if err := f.bb.Modify(func(state *models.State) error {
		state.FindTask("task-1").ValidationPrerequisites[0].Probes = [][]string{probe}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	session := f.session(true)
	preflightDone := make(chan error, 1)
	go func() {
		_, err := PrepareValidationPreflightContext(context.Background(), f.root, "task-1", "code-reviewer-1", worktree, session)
		preflightDone <- err
	}()
	waitForFile(t, marker, 10*time.Second)

	pauseDone := make(chan error, 1)
	go func() {
		_, err := Pause(f.root, "contain", "human")
		pauseDone <- err
	}()
	waitForPausedMode(t, f.bb)
	select {
	case err := <-pauseDone:
		t.Fatalf("pause returned while the provider-launch validation probe could still mutate its worktree: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := os.WriteFile(releaseFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-pauseDone; err != nil {
		t.Fatalf("Pause: %v", err)
	}
	if err := <-preflightDone; err != nil {
		t.Fatalf("PrepareValidationPreflightContext: %v", err)
	}
}

// TestValidationPreflightSlowProbe is the slow-success probe: it sleeps for
// OPS_PREFLIGHT_SLEEP_MS and exits 0.
func TestValidationPreflightSlowProbe(t *testing.T) {
	value := os.Getenv(slowProbeSleepEnv)
	if value == "" {
		return
	}
	ms, err := strconv.Atoi(value)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Duration(ms) * time.Millisecond)
}
