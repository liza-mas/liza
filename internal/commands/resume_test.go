package commands

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/providersignal"
	"github.com/liza-mas/liza/internal/testhelpers"
	"github.com/liza-mas/liza/internal/testhelpers/perm"
)

func TestResumeCommand(t *testing.T) {
	tests := []struct {
		name        string
		initialMode models.SystemMode
		changedBy   string
		wantErr     bool
		errContains string
		wantMode    models.SystemMode
	}{
		{
			name:        "resume from PAUSED mode",
			initialMode: models.SystemModePaused,
			changedBy:   "human",
			wantErr:     false,
			wantMode:    models.SystemModeRunning,
		},
		{
			name:        "resume from PAUSED with agent ID",
			initialMode: models.SystemModePaused,
			changedBy:   "admin-1",
			wantErr:     false,
			wantMode:    models.SystemModeRunning,
		},
		{
			name:        "cannot resume from RUNNING",
			initialMode: models.SystemModeRunning,
			changedBy:   "human",
			wantErr:     true,
			errContains: "not PAUSED",
			wantMode:    models.SystemModeRunning,
		},
		{
			name:        "cannot resume from STOPPED",
			initialMode: models.SystemModeStopped,
			changedBy:   "human",
			wantErr:     true,
			errContains: "cannot resume from STOPPED",
			wantMode:    models.SystemModeStopped,
		},
		{
			name:        "cannot resume from empty mode",
			initialMode: "",
			changedBy:   "human",
			wantErr:     true,
			errContains: "not PAUSED",
			wantMode:    "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Setup test environment
			tmpDir := t.TempDir()
			stateFile, _ := testhelpers.SetupLizaDir(t, tmpDir)
			testhelpers.SetupPipelineConfig(t, tmpDir)

			// Create initial state with specified mode
			state := testhelpers.CreateValidState()
			state.Config.Mode = tt.initialMode

			bb := testhelpers.WriteInitialState(t, stateFile, state)

			// Run resume command
			err := ResumeCommand(tmpDir, tt.changedBy)

			// Check error
			if tt.wantErr {
				if err == nil {
					t.Errorf("Expected error but got none")
					return
				}
				testhelpers.AssertErrorContains(t, err, tt.errContains)

				// Verify mode didn't change
				updatedState, readErr := bb.Read()
				if readErr != nil {
					t.Fatalf("Failed to read state: %v", readErr)
				}
				if updatedState.Config.Mode != tt.wantMode {
					t.Errorf("Mode should not have changed: got %v, want %v", updatedState.Config.Mode, tt.wantMode)
				}
				return
			}

			testhelpers.AssertNoError(t, err)

			// Verify mode was updated
			updatedState, err := bb.Read()
			if err != nil {
				t.Fatalf("Failed to read state: %v", err)
			}

			if updatedState.Config.Mode != tt.wantMode {
				t.Errorf("Mode = %v, want %v", updatedState.Config.Mode, tt.wantMode)
			}

			// Verify mode_changed_at was set
			if updatedState.Config.ModeChangedAt == nil {
				t.Error("ModeChangedAt should be set")
			}

			// Verify mode_changed_by was set
			if updatedState.Config.ModeChangedBy == nil {
				t.Error("ModeChangedBy should be set")
			} else if *updatedState.Config.ModeChangedBy != tt.changedBy {
				t.Errorf("ModeChangedBy = %v, want %v", *updatedState.Config.ModeChangedBy, tt.changedBy)
			}
		})
	}
}

func TestResumeCommand_AcknowledgesStoppedHaltWithoutRestarting(t *testing.T) {
	tmpDir := t.TempDir()
	stateFile, _ := testhelpers.SetupLizaDir(t, tmpDir)
	testhelpers.SetupPipelineConfig(t, tmpDir)

	triggeredAt := time.Now().UTC()
	pattern := "retry_cluster"
	severity := "ARCHITECTURE_FLAW"
	state := testhelpers.CreateValidState()
	state.Config.Mode = models.SystemModeStopped
	state.CircuitBreaker.Status = "TRIGGERED"
	state.CircuitBreaker.CurrentTrigger = &models.CircuitBreakerTrigger{
		Timestamp: triggeredAt,
		Pattern:   pattern,
		Severity:  severity,
	}
	state.CircuitBreaker.CurrentResponse = &models.CircuitBreakerResponse{
		Timestamp: triggeredAt,
		Pattern:   pattern,
		Severity:  severity,
		Response:  models.CircuitBreakerResponseHalt,
	}
	state.CircuitBreaker.History = append(state.CircuitBreaker.History, models.CircuitBreakerHistory{
		Timestamp: triggeredAt,
		Pattern:   &pattern,
		Severity:  &severity,
		Result:    "TRIGGERED",
		Response:  models.CircuitBreakerResponseHalt,
	})
	testhelpers.WriteInitialState(t, stateFile, state)

	stdout := captureStdout(t, func() {
		if err := ResumeCommand(tmpDir, "human"); err != nil {
			t.Fatalf("ResumeCommand() error = %v", err)
		}
	})

	for _, want := range []string{"HALT response acknowledged", "System remains STOPPED", "start"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, stdout)
		}
	}

	updated, err := db.New(stateFile).Read()
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	if updated.Config.Mode != models.SystemModeStopped {
		t.Errorf("mode = %s, want STOPPED", updated.Config.Mode)
	}
}

func TestResumeCommand_WarnsOnProviderSignalClearFailure(t *testing.T) {
	tmpDir := t.TempDir()
	stateFile, _ := testhelpers.SetupLizaDir(t, tmpDir)
	testhelpers.SetupPipelineConfig(t, tmpDir)

	state := testhelpers.CreateValidState()
	state.Config.Mode = models.SystemModePaused
	testhelpers.WriteInitialState(t, stateFile, state)

	signalPath := providersignal.ProviderUnavailableSignalPath(tmpDir, "codex")
	if err := os.MkdirAll(signalPath, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(signalPath, "blocker"), []byte{}, 0644); err != nil {
		t.Fatal(err)
	}

	stdout := captureStdout(t, func() {
		if err := ResumeCommand(tmpDir, "human"); err != nil {
			t.Fatalf("ResumeCommand() error = %v", err)
		}
	})

	if !strings.Contains(stdout, "Warning: failed to clear provider signals") {
		t.Fatalf("stdout missing provider signal warning:\n%s", stdout)
	}
	if !strings.Contains(stdout, "unavailable/codex") {
		t.Fatalf("stdout missing provider name:\n%s", stdout)
	}
	if _, err := os.Stat(signalPath); err != nil {
		t.Fatalf("provider unavailable signal should remain after failed clear: %v", err)
	}
}

// Resume must not erase a provider's announced reset (D58): the 2026-09-22
// resumes erased Codex's multi-day block, so auto-repair restarted Codex agents.
func TestResumeCommand_KeepsUnexpiredQuotaSignal(t *testing.T) {
	tmpDir := t.TempDir()
	stateFile, _ := testhelpers.SetupLizaDir(t, tmpDir)
	testhelpers.SetupPipelineConfig(t, tmpDir)
	state := testhelpers.CreateValidState()
	state.Config.Mode = models.SystemModePaused
	testhelpers.WriteInitialState(t, stateFile, state)

	resetsAt := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Second)
	if err := providersignal.RaiseQuotaExhaustion(tmpDir, &providersignal.QuotaExhaustion{Provider: "codex", Message: "You've hit your usage limit", ResetsAt: resetsAt}); err != nil {
		t.Fatal(err)
	}
	writeExpiredQuotaSignal(t, tmpDir, "claude")

	stdout := captureStdout(t, func() {
		if err := ResumeCommand(tmpDir, "human"); err != nil {
			t.Fatalf("ResumeCommand() error = %v", err)
		}
	})

	if !providersignal.CheckQuotaSignal(tmpDir, "codex") {
		t.Error("codex should still be blocked after resume")
	}
	// #114: an expired signal is not proof of recovery; it awaits its probe.
	if _, err := os.Stat(providersignal.QuotaSignalPath(tmpDir, "claude")); err != nil {
		t.Errorf("expired claude quota signal should survive resume pending its recovery probe: %v", err)
	}
	signalFile := filepath.Join(paths.ProjectDirName(), "provider-quota-exhausted-codex")
	until := resetsAt.Add(time.Minute).Format(time.RFC3339)
	for _, want := range []string{
		"Kept quota signal for provider: codex until " + until + "; delete " + signalFile + " to lift it earlier",
		"Quota signal for provider: claude expired at ",
		"recovery pending: the next provider start probes it (delete " + filepath.Join(paths.ProjectDirName(), "provider-quota-exhausted-claude") + " to lift it now)",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, stdout)
		}
	}
}

// #114: resume reports an expired quota signal and keeps it, so the agents
// it lets restart still elect one recovery probe instead of starting clear.
func TestResumeCommand_ExpiredQuotaSignalStillElectsOneProbe(t *testing.T) {
	tmpDir := t.TempDir()
	stateFile, _ := testhelpers.SetupLizaDir(t, tmpDir)
	testhelpers.SetupPipelineConfig(t, tmpDir)
	state := testhelpers.CreateValidState()
	state.Config.Mode = models.SystemModePaused
	testhelpers.WriteInitialState(t, stateFile, state)
	writeExpiredQuotaSignal(t, tmpDir, "claude")

	captureStdout(t, func() {
		if err := ResumeCommand(tmpDir, "human"); err != nil {
			t.Fatalf("ResumeCommand() error = %v", err)
		}
	})

	results := make(chan providersignal.QuotaAdmission, 2)
	for _, agentID := range []string{"coder-1", "coder-2"} {
		go func() {
			result, err := providersignal.AdmitQuotaStart(tmpDir, "claude", agentID)
			if err != nil {
				t.Errorf("AdmitQuotaStart(%s): %v", agentID, err)
			}
			results <- result.Admission
		}()
	}
	probes, refusals := 0, 0
	for range 2 {
		switch <-results {
		case providersignal.QuotaProbe:
			probes++
		case providersignal.QuotaRefused:
			refusals++
		}
	}
	if probes != 1 || refusals != 1 {
		t.Fatalf("after resume: %d probe(s) and %d refusal(s), want one of each", probes, refusals)
	}
}

func writeExpiredQuotaSignal(t *testing.T, projectRoot, provider string) {
	t.Helper()
	past := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	content := "provider: " + provider + "\ndetected: " + past + "\nmessage: limit\nresets_at: unknown\nexpires: " + past + "\n"
	if err := os.WriteFile(providersignal.QuotaSignalPath(projectRoot, provider), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestResumeCommand_PrintsMidSprintTransitions(t *testing.T) {
	tmpDir := t.TempDir()
	stateFile, _ := testhelpers.SetupLizaDir(t, tmpDir)
	testhelpers.SetupPipelineConfig(t, tmpDir)

	now := time.Now().UTC()
	state := testhelpers.CreateValidState()
	state.Config.Mode = models.SystemModeRunning
	state.PipelineVersion = 2
	state.Sprint.Status = models.SprintStatusCheckpoint
	state.Sprint.CheckpointTrigger = models.CheckpointTriggerPlanningComplete

	readyPlan := testhelpers.BuildTaskByStatus("plan-ready", models.TaskStatusMerged, now)
	readyPlan.Type = models.TaskTypePlanning
	readyPlan.RolePair = "code-planning-pair"
	readyPlan.Output = []models.OutputEntry{{
		Desc:     "Implement X",
		DoneWhen: "tests pass",
		Scope:    "pkg/x",
		SpecRef:  "specs/x.md",
	}}
	activePlan := testhelpers.BuildTaskByStatus("plan-active", models.TaskStatusCodePlanning, now)
	activePlan.Type = models.TaskTypePlanning
	activePlan.RolePair = "code-planning-pair"
	state.Tasks = []models.Task{readyPlan, activePlan}
	state.Sprint.Scope.Planned = []string{"plan-ready", "plan-active"}
	testhelpers.WriteInitialState(t, stateFile, state)

	stdout := captureStdout(t, func() {
		if err := ResumeCommand(tmpDir, "human"); err != nil {
			t.Fatalf("ResumeCommand() error = %v", err)
		}
	})

	if !strings.Contains(stdout, "Transitions executed: 1 (child tasks created)") {
		t.Fatalf("stdout missing transition count:\n%s", stdout)
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()

	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("failed to create stdout pipe: %v", err)
	}
	os.Stdout = w
	defer func() {
		os.Stdout = oldStdout
	}()

	fn()

	w.Close()
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("failed to read stdout: %v", err)
	}
	return string(data)
}

// TestResumeCommand_ArchiveWriteFailure verifies that when the archive file
// cannot be written, resume fails and state remains unchanged (no data loss).
// Uses COMPLETED sprint status because the two-step flow is:
//
//	CHECKPOINT + all terminal → COMPLETED (no archive), then
//	COMPLETED → archive + new sprint (archive write happens here).
func TestResumeCommand_ArchiveWriteFailure(t *testing.T) {
	tmpDir := t.TempDir()
	stateFile, _ := testhelpers.SetupLizaDir(t, tmpDir)
	testhelpers.SetupPipelineConfig(t, tmpDir)

	// Make archive directory unwritable so writeSprintArchive fails.
	archiveDir := filepath.Join(tmpDir, paths.ProjectDirName(), "archive")
	if err := os.MkdirAll(archiveDir, 0755); err != nil {
		t.Fatalf("Failed to create archive dir: %v", err)
	}
	restore, err := perm.DenyWrites(archiveDir)
	if err != nil {
		t.Fatalf("deny writes on archive dir: %v", err)
	}
	t.Cleanup(func() {
		if err := restore(); err != nil {
			t.Errorf("restore write access: %v", err)
		}
	})

	now := time.Now().UTC()
	state := testhelpers.CreateValidState()
	state.Config.Mode = models.SystemModeRunning
	state.Sprint.Status = models.SprintStatusCompleted
	state.Sprint.Number = 1

	mergedTask := testhelpers.BuildTaskByStatus("task-1", models.TaskStatusMerged, now)
	state.Tasks = []models.Task{mergedTask}
	state.Sprint.Scope.Planned = []string{"task-1"}

	testhelpers.WriteInitialState(t, stateFile, state)

	// Resume should fail because archive write fails before state mutation.
	err = ResumeCommand(tmpDir, "human")
	if err == nil {
		t.Fatal("ResumeCommand() should fail when archive write fails")
	}

	// Verify state is unchanged — sprint was NOT advanced.
	bb := db.New(stateFile)
	readState, readErr := bb.Read()
	if readErr != nil {
		t.Fatalf("Failed to read state: %v", readErr)
	}
	if readState.Sprint.ID != "sprint-1" {
		t.Errorf("Sprint.ID = %q, want %q (should be unchanged)", readState.Sprint.ID, "sprint-1")
	}
	if readState.Sprint.Number != 1 {
		t.Errorf("Sprint.Number = %d, want 1 (should be unchanged)", readState.Sprint.Number)
	}
	if readState.Sprint.Status != models.SprintStatusCompleted {
		t.Errorf("Sprint.Status = %v, want COMPLETED (should be unchanged)", readState.Sprint.Status)
	}
	if len(readState.SprintHistory) != 0 {
		t.Errorf("SprintHistory length = %d, want 0 (should be unchanged)", len(readState.SprintHistory))
	}
}

func TestResumeAtCheckpointCommand(t *testing.T) {
	stamp := time.Date(2026, 12, 17, 9, 30, 0, 123456789, time.UTC)
	setup := func(t *testing.T, configure ...func(*models.State)) (root, stateFile, signalFile string) {
		t.Helper()
		root = t.TempDir()
		stateFile, _ = testhelpers.SetupLizaDir(t, root)
		testhelpers.SetupPipelineConfig(t, root)
		state := testhelpers.CreateValidState()
		state.Config.Mode = models.SystemModeRunning
		state.Sprint.Status = models.SprintStatusCheckpoint
		state.Sprint.Timeline.CheckpointAt = &stamp
		for _, apply := range configure {
			apply(state)
		}
		testhelpers.WriteInitialState(t, stateFile, state)
		signalPath := providersignal.ProviderUnavailableSignalPath(root, "codex")
		if err := os.MkdirAll(filepath.Dir(signalPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(signalPath, []byte("unavailable"), 0644); err != nil {
			t.Fatal(err)
		}
		return root, stateFile, signalPath
	}

	t.Run("named checkpoint resumes", func(t *testing.T) {
		root, stateFile, signalFile := setup(t)
		expected := ops.ExpectCheckpointAt(stamp)
		stdout := captureStdout(t, func() {
			if err := ResumeAtCheckpointCommand(root, "human", &expected); err != nil {
				t.Fatalf("ResumeAtCheckpointCommand() error = %v", err)
			}
		})
		if !strings.Contains(stdout, "Resumed from: CHECKPOINT") {
			t.Errorf("stdout missing resume evidence:\n%s", stdout)
		}
		state, err := db.New(stateFile).Read()
		if err != nil {
			t.Fatal(err)
		}
		if state.Sprint.Status != models.SprintStatusInProgress {
			t.Errorf("sprint status = %s, want IN_PROGRESS", state.Sprint.Status)
		}
		if _, err := os.Stat(signalFile); !os.IsNotExist(err) {
			t.Errorf("provider-unavailable signal should be cleared after resume, stat err = %v", err)
		}
	})

	t.Run("other checkpoint refuses and changes nothing", func(t *testing.T) {
		root, stateFile, signalFile := setup(t)
		before, err := os.ReadFile(stateFile)
		if err != nil {
			t.Fatal(err)
		}
		other := ops.ExpectCheckpointAt(stamp.Add(-time.Second))
		var cmdErr error
		stdout := captureStdout(t, func() { cmdErr = ResumeAtCheckpointCommand(root, "human", &other) })
		if cmdErr == nil {
			t.Fatal("ResumeAtCheckpointCommand() error = nil, want checkpoint mismatch")
		}
		want := "checkpoint_mismatch: expected=2026-12-17T09:29:59.123456789Z actual=2026-12-17T09:30:00.123456789Z sprint_status=CHECKPOINT system_mode=RUNNING reason=different_checkpoint"
		if cmdErr.Error() != want {
			t.Errorf("error = %q, want %q", cmdErr.Error(), want)
		}
		if stdout != "" {
			t.Errorf("refusal printed to stdout:\n%s", stdout)
		}
		after, err := os.ReadFile(stateFile)
		if err != nil {
			t.Fatal(err)
		}
		if string(before) != string(after) {
			t.Errorf("state.yaml changed on refusal")
		}
		if _, err := os.Stat(signalFile); err != nil {
			t.Errorf("provider-unavailable signal should survive a refused resume: %v", err)
		}
	})

	t.Run("none while a checkpoint is open refuses and changes nothing", func(t *testing.T) {
		root, stateFile, signalFile := setup(t)
		before, err := os.ReadFile(stateFile)
		if err != nil {
			t.Fatal(err)
		}
		none := ops.ExpectNoCheckpoint()
		var cmdErr error
		stdout := captureStdout(t, func() { cmdErr = ResumeAtCheckpointCommand(root, "human", &none) })
		want := "checkpoint_mismatch: expected=none actual=2026-12-17T09:30:00.123456789Z sprint_status=CHECKPOINT system_mode=RUNNING reason=checkpoint_open"
		if cmdErr == nil || cmdErr.Error() != want {
			t.Errorf("error = %v, want %q", cmdErr, want)
		}
		if stdout != "" {
			t.Errorf("refusal printed to stdout:\n%s", stdout)
		}
		after, err := os.ReadFile(stateFile)
		if err != nil {
			t.Fatal(err)
		}
		if string(before) != string(after) {
			t.Errorf("state.yaml changed on refusal")
		}
		if _, err := os.Stat(signalFile); err != nil {
			t.Errorf("provider-unavailable signal should survive a refused resume: %v", err)
		}
	})

	t.Run("active HALT refuses a matching checkpoint without side effects", func(t *testing.T) {
		root, stateFile, signalFile := setup(t, func(state *models.State) {
			state.Config.Mode = models.SystemModeCircuitBreakerTripped
			state.CircuitBreaker.Status = "TRIGGERED"
			state.CircuitBreaker.CurrentResponse = &models.CircuitBreakerResponse{
				Timestamp: stamp, Pattern: "retry_cluster", Severity: "ARCHITECTURE_FLAW",
				Response: models.CircuitBreakerResponseHalt,
			}
			state.CircuitBreaker.CurrentTrigger = &models.CircuitBreakerTrigger{
				Timestamp: stamp, Pattern: "retry_cluster", Severity: "ARCHITECTURE_FLAW",
			}
			response := state.CircuitBreaker.CurrentResponse
			state.CircuitBreaker.History = append(state.CircuitBreaker.History, models.CircuitBreakerHistory{
				Timestamp: stamp, Pattern: &response.Pattern, Severity: &response.Severity,
				Result: "TRIGGERED", Response: models.CircuitBreakerResponseHalt,
			})
		})
		before, err := os.ReadFile(stateFile)
		if err != nil {
			t.Fatal(err)
		}
		expected := ops.ExpectCheckpointAt(stamp)
		var cmdErr error
		stdout := captureStdout(t, func() { cmdErr = ResumeAtCheckpointCommand(root, "human", &expected) })
		var mismatch *ops.CheckpointMismatchError
		if !errors.As(cmdErr, &mismatch) || mismatch.Reason != ops.CheckpointMismatchActiveHalt {
			t.Errorf("resume error = %v, want checkpoint_mismatch with reason active_halt", cmdErr)
		}
		if stdout != "" {
			t.Errorf("refusal printed to stdout:\n%s", stdout)
		}
		after, err := os.ReadFile(stateFile)
		if err != nil {
			t.Fatal(err)
		}
		if string(before) != string(after) {
			t.Error("state.yaml changed on refusal")
		}
		if signal, err := os.ReadFile(signalFile); err != nil || string(signal) != "unavailable" {
			t.Errorf("provider-unavailable signal changed on refusal: %q, %v", signal, err)
		}
	})
}
