package ops

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	lizaerrors "github.com/liza-mas/liza/internal/errors"
	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/pipeline"
	"github.com/liza-mas/liza/internal/statevalidate"
	"github.com/liza-mas/liza/internal/testhelpers"
)

func TestAppendUniqueAgentID(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		failedBy []string
		agentID  string
		want     []string
	}{
		{
			name:     "first append adds ID",
			failedBy: []string{},
			agentID:  "agent-1",
			want:     []string{"agent-1"},
		},
		{
			name:     "duplicate append is no-op",
			failedBy: []string{"agent-1"},
			agentID:  "agent-1",
			want:     []string{"agent-1"},
		},
		{
			name:     "different ID appends correctly",
			failedBy: []string{"agent-1"},
			agentID:  "agent-2",
			want:     []string{"agent-1", "agent-2"},
		},
		{
			name:     "empty slice behavior",
			failedBy: nil,
			agentID:  "agent-1",
			want:     []string{"agent-1"},
		},
		{
			name:     "multiple existing IDs, no duplicate",
			failedBy: []string{"agent-1", "agent-2", "agent-3"},
			agentID:  "agent-4",
			want:     []string{"agent-1", "agent-2", "agent-3", "agent-4"},
		},
		{
			name:     "multiple existing IDs, duplicate in middle",
			failedBy: []string{"agent-1", "agent-2", "agent-3"},
			agentID:  "agent-2",
			want:     []string{"agent-1", "agent-2", "agent-3"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := appendUniqueAgentID(tt.failedBy, tt.agentID)

			if len(got) != len(tt.want) {
				t.Errorf("appendUniqueAgentID() length = %v, want %v", len(got), len(tt.want))
				return
			}

			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("appendUniqueAgentID()[%d] = %v, want %v", i, got[i], tt.want[i])
				}
			}
		})
	}
}

func TestIntegrationFailedError(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		err          IntegrationFailedError
		wantContains []string
		wantMissing  []string
	}{
		{
			name: "merge conflict without rollback error",
			err: IntegrationFailedError{
				Reason: IntegrationReasonMergeConflict,
			},
			wantContains: []string{"integration failed", "merge conflict"},
			wantMissing:  []string{"rollback"},
		},
		{
			name: "HEAD mismatch without rollback error",
			err: IntegrationFailedError{
				Reason: IntegrationReasonHEADMismatch,
			},
			wantContains: []string{"integration failed", "worktree HEAD mismatch"},
			wantMissing:  []string{"rollback"},
		},
		{
			name: "test failure without rollback error",
			err: IntegrationFailedError{
				Reason:     IntegrationReasonTestsFailed,
				TestOutput: "FAIL: TestSomething",
			},
			wantContains: []string{"integration failed", "integration tests failed"},
			wantMissing:  []string{"rollback"},
		},
		{
			name: "test failure with rollback error",
			err: IntegrationFailedError{
				Reason:        IntegrationReasonTestsFailed,
				TestOutput:    "FAIL: TestSomething",
				RollbackError: fmt.Errorf("permission denied"),
			},
			wantContains: []string{"integration failed", "integration tests failed", "rollback also failed", "permission denied"},
		},
		{
			name: "rollback error includes wrapped error detail",
			err: IntegrationFailedError{
				Reason:        IntegrationReasonTestsFailed,
				RollbackError: fmt.Errorf("reset --hard failed: %w", fmt.Errorf("index.lock exists")),
			},
			wantContains: []string{"rollback also failed", "index.lock exists"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg := tt.err.Error()
			for _, want := range tt.wantContains {
				if !strings.Contains(msg, want) {
					t.Errorf("Error() = %q, want to contain %q", msg, want)
				}
			}
			for _, absent := range tt.wantMissing {
				if strings.Contains(msg, absent) {
					t.Errorf("Error() = %q, should NOT contain %q", msg, absent)
				}
			}
		})
	}
}

func TestIntegrationFailedError_ImplementsError(t *testing.T) {
	t.Parallel()
	// Verify IntegrationFailedError satisfies error interface and errors.As works
	var err error = &IntegrationFailedError{Reason: IntegrationReasonMergeConflict}

	var intErr *IntegrationFailedError
	if !errors.As(err, &intErr) {
		t.Fatal("errors.As should match *IntegrationFailedError")
	}
	if intErr.Reason != IntegrationReasonMergeConflict {
		t.Errorf("Reason = %q, want %q", intErr.Reason, IntegrationReasonMergeConflict)
	}
}

// setupMergeTestRepo creates a git repo with integration branch, worktree, and state
// suitable for testing MergeWorktree. Returns projectRoot and statePath.
func setupMergeTestRepo(t *testing.T, taskID, agentID string) (string, string) {
	t.Helper()
	tmpDir := t.TempDir()

	testhelpers.SetupTestGitRepo(t, tmpDir)
	stateFile, _ := testhelpers.SetupLizaDir(t, tmpDir)

	// Create integration branch
	cmd := exec.Command("git", "-C", tmpDir, "checkout", "-b", "integration")
	output, err := cmd.CombinedOutput()
	if err != nil && !strings.Contains(string(output), "already exists") {
		t.Fatalf("Failed to create integration branch: %v\nOutput: %s", err, output)
	}
	if strings.Contains(string(output), "already exists") {
		cmd2 := exec.Command("git", "-C", tmpDir, "checkout", "integration")
		if err := cmd2.Run(); err != nil {
			t.Fatalf("Failed to checkout integration branch: %v", err)
		}
	}

	// Create initial state
	now := time.Now().UTC()
	initialState := testhelpers.CreateValidState()
	initialState.Config.IntegrationBranch = "integration"
	initialState.Goal.SpecRef = "README.md"

	// Create worktree
	wtDir := filepath.Join(tmpDir, ".worktrees", taskID)
	if err := os.MkdirAll(filepath.Dir(wtDir), 0755); err != nil {
		t.Fatalf("Failed to create worktrees directory: %v", err)
	}

	cmd = exec.Command("git", "-C", tmpDir, "worktree", "add", wtDir, "integration", "-b", "task/"+taskID)
	if err := cmd.Run(); err != nil {
		t.Fatalf("Failed to create worktree: %v", err)
	}

	// Make a commit in the worktree
	testFile := filepath.Join(wtDir, "test-"+taskID+".txt")
	if err := os.WriteFile(testFile, []byte("test content for "+taskID), 0644); err != nil {
		t.Fatalf("Failed to write test file: %v", err)
	}

	cmd = exec.Command("git", "-C", wtDir, "add", ".")
	if err := cmd.Run(); err != nil {
		t.Fatalf("Failed to git add: %v", err)
	}

	cmd = exec.Command("git", "-C", wtDir, "commit", "-m", "Test commit for "+taskID)
	if err := cmd.Run(); err != nil {
		t.Fatalf("Failed to git commit: %v", err)
	}

	// Get worktree HEAD SHA
	cmd = exec.Command("git", "-C", wtDir, "rev-parse", "HEAD")
	shaOutput, err := cmd.Output()
	if err != nil {
		t.Fatalf("Failed to get commit SHA: %v", err)
	}
	wtCommit := strings.TrimSpace(string(shaOutput))

	// Create task in state
	worktreePath := path.Join(".worktrees", taskID)
	baseCommit := "base123"
	approvedBy := "code-reviewer-1"
	task := models.Task{
		ID:           taskID,
		Description:  "Test task",
		Status:       models.TaskStatusApproved,
		Priority:     1,
		Created:      now,
		SpecRef:      "README.md",
		DoneWhen:     "Done",
		Scope:        "Test",
		RolePair:     "coding-pair",
		Worktree:     &worktreePath,
		AssignedTo:   &agentID,
		BaseCommit:   &baseCommit,
		ReviewCommit: &wtCommit,
		ApprovedBy:   &approvedBy,
		History:      []models.TaskHistoryEntry{},
	}

	initialState.Tasks = append(initialState.Tasks, task)
	testhelpers.WriteInitialState(t, stateFile, initialState)

	return tmpDir, stateFile
}

type integrationMutationScenario struct {
	projectRoot string
	stateFile   string
	taskID      string
	agentID     string
	before      string
	after       string
}

func setupIntegrationMutationScenario(t *testing.T) integrationMutationScenario {
	t.Helper()
	const taskID = "integration-mutation"
	const agentID = "integration-analyst-1"
	projectRoot, stateFile := setupMergeTestRepo(t, taskID, agentID)
	state := readStateForTest(t, stateFile)
	task := state.FindTask(taskID)
	if task == nil || task.ReviewCommit == nil {
		t.Fatal("merge task or review commit missing")
	}

	before := testhelpers.MustGit(t, projectRoot, "rev-parse", "refs/heads/integration")
	after := *task.ReviewCommit
	task.RolePair = "integration-pair"
	task.Status = models.TaskStatus("INTEGRATION_ANALYSIS_APPROVED")
	task.IntegrationAnalysis = &models.IntegrationAnalysisMetadata{
		Key:          "global:1",
		Phase:        models.IntegrationAnalysisPhaseGlobal,
		Generation:   1,
		SourceCommit: before,
	}

	progressState := readyGlobalProgressState(before)
	for i := range progressState.Tasks {
		for j := range progressState.Tasks[i].Output {
			progressState.Tasks[i].Output[j].SpecRef = "README.md"
		}
	}
	state.Goal.Integration = progressState.Goal.Integration
	state.Tasks = append(progressState.Tasks, *task)
	state.Goal.Integration.GlobalGenerations = []models.IntegrationGlobalGeneration{{
		Generation:     1,
		AnalysisTaskID: taskID,
		AnalysisKey:    "global:1",
		Verdict:        models.IntegrationAnalysisVerdictClean,
		SourceCommit:   before,
		ReportCommit:   after,
	}}
	state.Goal.Integration.MutationReceipts = []models.IntegrationMutationReceipt{{
		TaskID:       "earlier-mutation",
		BeforeCommit: "earlier-before",
		AfterCommit:  "earlier-after",
	}}
	state.Goal.Integration.Closure = &models.IntegrationClosure{
		Status:       models.IntegrationClosureStatusClean,
		Generation:   1,
		AnalysisKey:  "global:1",
		SourceCommit: before,
	}
	testhelpers.WriteInitialState(t, stateFile, state)

	return integrationMutationScenario{
		projectRoot: projectRoot,
		stateFile:   stateFile,
		taskID:      taskID,
		agentID:     agentID,
		before:      before,
		after:       after,
	}
}

func prepareUnfinalizedIntegrationScenario(t *testing.T, scenario integrationMutationScenario) {
	t.Helper()
	bb := db.For(scenario.stateFile)
	if err := bb.Modify(func(state *models.State) error {
		state.Goal.Integration.GlobalGenerations = nil
		state.Goal.Integration.Closure = nil
		return nil
	}); err != nil {
		t.Fatalf("prepare unfinalized integration scenario: %v", err)
	}
}

func persistVerifiedCleanProjection(t *testing.T, scenario integrationMutationScenario, verification cleanIntegrationSourceVerification) {
	t.Helper()
	if !verification.Effective {
		return
	}
	bb := db.For(scenario.stateFile)
	if err := bb.Modify(func(state *models.State) error {
		state.Goal.Integration.GlobalGenerations = append(state.Goal.Integration.GlobalGenerations, models.IntegrationGlobalGeneration{
			Generation:     1,
			AnalysisTaskID: scenario.taskID,
			AnalysisKey:    "global:1",
			Verdict:        models.IntegrationAnalysisVerdictClean,
			SourceCommit:   verification.SourceCommit,
			ReportCommit:   scenario.after,
		})
		state.Goal.Integration.Closure = &models.IntegrationClosure{
			Status:       models.IntegrationClosureStatusClean,
			Generation:   1,
			AnalysisKey:  "global:1",
			SourceCommit: verification.SourceCommit,
		}
		return nil
	}); err != nil {
		t.Fatalf("persist verified clean projection: %v", err)
	}
}

func testIntegrationMutationReceiptPersistence(t *testing.T) {
	scenario := setupIntegrationMutationScenario(t)
	beforeState := readStateForTest(t, scenario.stateFile)

	if _, err := MergeWorktree(scenario.projectRoot, scenario.taskID, scenario.agentID); err != nil {
		t.Fatalf("MergeWorktree() error = %v", err)
	}
	afterState := readStateForTest(t, scenario.stateFile)
	beforeLifecycle := beforeState.Goal.Integration
	afterLifecycle := afterState.Goal.Integration
	if beforeLifecycle == nil || afterLifecycle == nil {
		t.Fatal("integration lifecycle missing")
	}
	if !reflect.DeepEqual(afterLifecycle.Coverage, beforeLifecycle.Coverage) {
		t.Fatal("coverage evidence changed while appending mutation receipt")
	}
	if !reflect.DeepEqual(afterLifecycle.GlobalGenerations, beforeLifecycle.GlobalGenerations) {
		t.Fatal("global generation evidence changed while appending mutation receipt")
	}
	if !reflect.DeepEqual(afterLifecycle.Closure, beforeLifecycle.Closure) {
		t.Fatal("clean closure changed while appending mutation receipt")
	}
	if len(afterLifecycle.MutationReceipts) != len(beforeLifecycle.MutationReceipts)+1 ||
		!reflect.DeepEqual(afterLifecycle.MutationReceipts[:len(beforeLifecycle.MutationReceipts)], beforeLifecycle.MutationReceipts) {
		t.Fatalf("mutation receipts = %#v, want prior receipts as unchanged prefix plus one", afterLifecycle.MutationReceipts)
	}
	assertMutationReceipt(t, afterLifecycle.MutationReceipts[len(afterLifecycle.MutationReceipts)-1], scenario.taskID, scenario.before, scenario.after)
}

func testIntegrationMutationValidatorRejection(t *testing.T) {
	scenario := setupIntegrationMutationScenario(t)
	state := readStateForTest(t, scenario.stateFile)
	closure := state.Goal.Integration.Closure
	if closure == nil {
		t.Fatal("clean integration closure missing")
	}
	stopToken, err := encodeGoalCompleteStopToken(goalCompleteStopToken{
		AnalysisKey:  closure.AnalysisKey,
		Generation:   closure.Generation,
		SourceCommit: closure.SourceCommit,
		OperationID:  "AAAAAAAAAAAAAAAAAAAAAA",
	})
	if err != nil {
		t.Fatalf("encode goal-complete stop token: %v", err)
	}
	stoppedAt := time.Unix(1_700_000_000, 0).UTC()
	if err := db.For(scenario.stateFile).Modify(func(state *models.State) error {
		state.Config.Mode = models.SystemModeStopped
		state.Config.ModeChangedAt = &stoppedAt
		state.Config.ModeChangedBy = &stopToken
		return nil
	}); err != nil {
		t.Fatalf("install goal-complete stop: %v", err)
	}
	before := readStateForTest(t, scenario.stateFile)
	previousValidator := validateIntegrationLifecycleTransition
	validatorCalled := false
	validateIntegrationLifecycleTransition = func(previous, candidate *models.State) error {
		validatorCalled = true
		return errors.New("forced lifecycle transition rejection")
	}
	t.Cleanup(func() { validateIntegrationLifecycleTransition = previousValidator })

	_, err = MergeWorktree(scenario.projectRoot, scenario.taskID, scenario.agentID)
	if err == nil || !strings.Contains(err.Error(), "forced lifecycle transition rejection") {
		t.Fatalf("MergeWorktree() error = %v, want validator rejection", err)
	}
	if !validatorCalled {
		t.Fatal("public MergeWorktree did not call the lifecycle transition validator")
	}
	assertIntegrationHead(t, scenario.projectRoot, scenario.before)
	state = readStateForTest(t, scenario.stateFile)
	if !reflect.DeepEqual(state.Goal.Integration, before.Goal.Integration) {
		t.Fatalf("integration lifecycle changed after validator rejection:\n got: %#v\nwant: %#v", state.Goal.Integration, before.Goal.Integration)
	}
	if got := len(state.Goal.Integration.MutationReceipts); got != 1 {
		t.Fatalf("mutation receipt count = %d, want prior receipt only", got)
	}
	if state.Config.Mode != models.SystemModeStopped || state.Config.ModeChangedAt == nil || !state.Config.ModeChangedAt.Equal(stoppedAt) ||
		state.Config.ModeChangedBy == nil || *state.Config.ModeChangedBy != stopToken {
		t.Fatalf("goal-complete stop changed after validator rejection: mode=%s changed_at=%v changed_by=%v", state.Config.Mode, state.Config.ModeChangedAt, state.Config.ModeChangedBy)
	}
	if task := state.FindTask(scenario.taskID); task == nil || task.Status != models.TaskStatus("INTEGRATION_ANALYSIS_APPROVED") {
		t.Fatalf("task persisted after validator rejection: %#v", task)
	}
}

func testIntegrationMutationReceiptAfterLockRelease(t *testing.T) {
	scenario := setupIntegrationMutationScenario(t)
	previousHook := integrationMutationReceiptPersistTestHook
	lockAcquired := false
	integrationMutationReceiptPersistTestHook = func(receipt models.IntegrationMutationReceipt) {
		err := withIntegrationMutationLockTimeout(scenario.projectRoot, "receipt-test", 250*time.Millisecond, func() error {
			lockAcquired = true
			return nil
		})
		if err != nil {
			t.Errorf("receipt persistence still held integration mutation lock: %v", err)
		}
	}
	t.Cleanup(func() { integrationMutationReceiptPersistTestHook = previousHook })

	if _, err := MergeWorktree(scenario.projectRoot, scenario.taskID, scenario.agentID); err != nil {
		t.Fatalf("MergeWorktree() error = %v", err)
	}
	if !lockAcquired {
		t.Fatal("receipt persistence hook did not acquire the released integration mutation lock")
	}
}

func testIntegrationMutationRollbackReceipt(t *testing.T) {
	scenario := setupIntegrationMutationScenario(t)
	scriptsDir := filepath.Join(scenario.projectRoot, "scripts")
	if err := os.MkdirAll(scriptsDir, 0755); err != nil {
		t.Fatalf("create scripts directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(scriptsDir, "integration-test.sh"), []byte("#!/bin/sh\nexit 1\n"), 0755); err != nil {
		t.Fatalf("write integration test: %v", err)
	}

	_, err := MergeWorktree(scenario.projectRoot, scenario.taskID, scenario.agentID)
	var integrationErr *IntegrationFailedError
	if !errors.As(err, &integrationErr) || integrationErr.RollbackError != nil {
		t.Fatalf("MergeWorktree() error = %T %v, want integration failure with successful rollback", err, err)
	}
	state := readStateForTest(t, scenario.stateFile)
	receipts := state.Goal.Integration.MutationReceipts
	if len(receipts) != 3 {
		t.Fatalf("mutation receipts = %#v, want prior, forward, rollback", receipts)
	}
	assertMutationReceipt(t, receipts[1], scenario.taskID, scenario.before, scenario.after)
	assertMutationReceipt(t, receipts[2], scenario.taskID, scenario.after, scenario.before)
	assertIntegrationHead(t, scenario.projectRoot, scenario.before)
}

func testIntegrationMutationNoOpReceipt(t *testing.T) {
	scenario := setupIntegrationMutationScenario(t)
	testhelpers.MustGit(t, scenario.projectRoot, "update-ref", "refs/heads/integration", scenario.after, scenario.before)

	if _, err := MergeWorktree(scenario.projectRoot, scenario.taskID, scenario.agentID); err != nil {
		t.Fatalf("MergeWorktree() error = %v", err)
	}
	state := readStateForTest(t, scenario.stateFile)
	if got := len(state.Goal.Integration.MutationReceipts); got != 1 {
		t.Fatalf("no-op mutation receipt count = %d, want prior receipt only", got)
	}
}

func testIntegrationMutationBeforeVerification(t *testing.T) {
	scenario := setupIntegrationMutationScenario(t)
	prepareUnfinalizedIntegrationScenario(t, scenario)
	linearized := make(chan struct{})
	releasePersistence := make(chan struct{})
	released := false
	release := func() {
		if !released {
			close(releasePersistence)
			released = true
		}
	}
	t.Cleanup(release)
	previousHook := integrationMutationReceiptPersistTestHook
	integrationMutationReceiptPersistTestHook = func(receipt models.IntegrationMutationReceipt) {
		close(linearized)
		<-releasePersistence
	}
	t.Cleanup(func() { integrationMutationReceiptPersistTestHook = previousHook })

	mergeDone := make(chan error, 1)
	go func() {
		_, err := MergeWorktree(scenario.projectRoot, scenario.taskID, scenario.agentID)
		mergeDone <- err
	}()
	select {
	case <-linearized:
	case <-time.After(testhelpers.LivenessTimeout):
		t.Fatal("timed out waiting for integration ref mutation")
	}

	verification, err := verifyCleanIntegrationSource(scenario.projectRoot, scenario.before)
	if err != nil {
		t.Fatalf("verifyCleanIntegrationSource() error = %v", err)
	}
	if verification.Effective || verification.SourceCommit != scenario.before || verification.IntegrationHEAD != scenario.after {
		t.Fatalf("verification after mutation = %#v, want stale source ineffective against new HEAD", verification)
	}
	persistVerifiedCleanProjection(t, scenario, verification)
	state := readStateForTest(t, scenario.stateFile)
	if len(state.Goal.Integration.GlobalGenerations) != 0 || state.Goal.Integration.Closure != nil {
		t.Fatalf("mutation-before-finalization persisted stale clean projection: %#v", state.Goal.Integration)
	}
	release()
	select {
	case err := <-mergeDone:
		if err != nil {
			t.Fatalf("MergeWorktree() error = %v", err)
		}
	case <-time.After(testhelpers.LivenessTimeout):
		t.Fatal("timed out waiting for merge after releasing receipt persistence")
	}
}

func testIntegrationMutationAfterVerification(t *testing.T) {
	t.Run("projection before mutation", func(t *testing.T) {
		scenario := setupIntegrationMutationScenario(t)
		prepareUnfinalizedIntegrationScenario(t, scenario)
		verification, err := verifyCleanIntegrationSource(scenario.projectRoot, scenario.before)
		if err != nil {
			t.Fatalf("verifyCleanIntegrationSource() error = %v", err)
		}
		if !verification.Effective || verification.SourceCommit != scenario.before || verification.IntegrationHEAD != scenario.before {
			t.Fatalf("verification before mutation = %#v, want prospective clean source effective", verification)
		}
		persistVerifiedCleanProjection(t, scenario, verification)

		if _, err := MergeWorktree(scenario.projectRoot, scenario.taskID, scenario.agentID); err != nil {
			t.Fatalf("MergeWorktree() error = %v", err)
		}
		assertStaleProjectionIneffective(t, scenario)
	})

	t.Run("mutation between verification and projection", func(t *testing.T) {
		scenario := setupIntegrationMutationScenario(t)
		prepareUnfinalizedIntegrationScenario(t, scenario)
		verification, err := verifyCleanIntegrationSource(scenario.projectRoot, scenario.before)
		if err != nil {
			t.Fatalf("verifyCleanIntegrationSource() error = %v", err)
		}
		if !verification.Effective || verification.SourceCommit != scenario.before || verification.IntegrationHEAD != scenario.before {
			t.Fatalf("verification before mutation = %#v, want prospective clean source effective", verification)
		}

		linearized := make(chan struct{})
		releasePersistence := make(chan struct{})
		released := false
		release := func() {
			if !released {
				close(releasePersistence)
				released = true
			}
		}
		t.Cleanup(release)
		previousHook := integrationMutationReceiptPersistTestHook
		integrationMutationReceiptPersistTestHook = func(receipt models.IntegrationMutationReceipt) {
			close(linearized)
			<-releasePersistence
		}
		t.Cleanup(func() { integrationMutationReceiptPersistTestHook = previousHook })
		mergeDone := make(chan error, 1)
		go func() {
			_, err := MergeWorktree(scenario.projectRoot, scenario.taskID, scenario.agentID)
			mergeDone <- err
		}()
		select {
		case <-linearized:
		case <-time.After(testhelpers.LivenessTimeout):
			release()
			t.Fatal("timed out waiting for integration ref mutation")
		}

		persistVerifiedCleanProjection(t, scenario, verification)
		release()
		select {
		case err := <-mergeDone:
			if err != nil {
				t.Fatalf("MergeWorktree() error = %v", err)
			}
		case <-time.After(testhelpers.LivenessTimeout):
			t.Fatal("timed out waiting for merge after clean projection")
		}
		assertStaleProjectionIneffective(t, scenario)
	})
}

func assertStaleProjectionIneffective(t *testing.T, scenario integrationMutationScenario) {
	t.Helper()
	state := readStateForTest(t, scenario.stateFile)
	generations := state.Goal.Integration.GlobalGenerations
	if len(generations) != 1 || generations[0].Verdict != models.IntegrationAnalysisVerdictClean || generations[0].SourceCommit != scenario.before {
		t.Fatalf("clean global projection = %#v, want one clean generation for source %s", generations, scenario.before)
	}
	if state.Goal.Integration.Closure == nil || state.Goal.Integration.Closure.SourceCommit != scenario.before {
		t.Fatalf("mutation rewrote clean closure: %#v", state.Goal.Integration.Closure)
	}
	decision := evaluateProgress(t, state, pipeline.SlicedIntegrationCapability{Available: true}, scenario.after)
	if decision.IntegrationComplete {
		t.Fatalf("stale clean evidence remained effective after mutation: %#v", decision)
	}
}

func assertMutationReceipt(t *testing.T, receipt models.IntegrationMutationReceipt, taskID, before, after string) {
	t.Helper()
	want := models.IntegrationMutationReceipt{TaskID: taskID, BeforeCommit: before, AfterCommit: after}
	if !reflect.DeepEqual(receipt, want) {
		t.Fatalf("mutation receipt = %#v, want %#v", receipt, want)
	}
}

func TestPerformCASMergePreUpdateHookSkipsAlreadyMerged(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	testhelpers.SetupTestGitRepo(t, tmpDir)
	expectedCommit := testhelpers.MustGit(t, tmpDir, "rev-parse", "integration")

	hookCalls := 0
	outcome, err := performCASMerge(git.New(tmpDir), "refs/heads/integration", expectedCommit, "hook-noop", func(candidateTreeish string) error {
		hookCalls++
		return nil
	})
	if err != nil {
		t.Fatalf("performCASMerge() unexpected error: %v", err)
	}
	if hookCalls != 0 {
		t.Fatalf("hook calls = %d, want 0", hookCalls)
	}
	if outcome.mergeCommit != expectedCommit {
		t.Fatalf("mergeCommit = %s, want %s", outcome.mergeCommit, expectedCommit)
	}
}

func TestPerformCASMergePreUpdateHookFastForwardCandidate(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	testhelpers.SetupTestGitRepo(t, tmpDir)
	testhelpers.MustGit(t, tmpDir, "checkout", "integration")
	preMergeHEAD := testhelpers.MustGit(t, tmpDir, "rev-parse", "HEAD")
	testhelpers.MustGit(t, tmpDir, "checkout", "-b", "task/hook-fast-forward")

	fastForwardFile := filepath.Join(tmpDir, "hook-fast-forward.txt")
	if err := os.WriteFile(fastForwardFile, []byte("fast-forward candidate\n"), 0644); err != nil {
		t.Fatalf("Failed to write fast-forward file: %v", err)
	}
	testhelpers.MustGit(t, tmpDir, "add", "hook-fast-forward.txt")
	testhelpers.MustGit(t, tmpDir, "commit", "-m", "Fast-forward candidate")
	expectedCommit := testhelpers.MustGit(t, tmpDir, "rev-parse", "HEAD")
	testhelpers.MustGit(t, tmpDir, "checkout", "integration")

	var hookTreeishes []string
	outcome, err := performCASMerge(git.New(tmpDir), "refs/heads/integration", expectedCommit, "hook-fast-forward", func(candidateTreeish string) error {
		hookTreeishes = append(hookTreeishes, candidateTreeish)
		currentHEAD := testhelpers.MustGit(t, tmpDir, "rev-parse", "integration")
		if currentHEAD != preMergeHEAD {
			t.Fatalf("integration ref advanced before hook: got %s, want %s", currentHEAD, preMergeHEAD)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("performCASMerge() unexpected error: %v", err)
	}
	if len(hookTreeishes) != 1 {
		t.Fatalf("hook calls = %d, want 1", len(hookTreeishes))
	}
	if hookTreeishes[0] != expectedCommit {
		t.Fatalf("hook treeish = %s, want expectedCommit %s", hookTreeishes[0], expectedCommit)
	}
	if outcome.mergeCommit != expectedCommit {
		t.Fatalf("mergeCommit = %s, want %s", outcome.mergeCommit, expectedCommit)
	}
	if !outcome.fastForward {
		t.Fatal("fastForward = false, want true")
	}
}

func TestPerformCASMergePreUpdateHookTrueMergeCandidate(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	testhelpers.SetupTestGitRepo(t, tmpDir)
	testhelpers.MustGit(t, tmpDir, "checkout", "integration")
	testhelpers.MustGit(t, tmpDir, "checkout", "-b", "task/hook-true-merge")

	taskFile := filepath.Join(tmpDir, "hook-task.txt")
	if err := os.WriteFile(taskFile, []byte("task candidate\n"), 0644); err != nil {
		t.Fatalf("Failed to write task file: %v", err)
	}
	testhelpers.MustGit(t, tmpDir, "add", "hook-task.txt")
	testhelpers.MustGit(t, tmpDir, "commit", "-m", "Task candidate")
	expectedCommit := testhelpers.MustGit(t, tmpDir, "rev-parse", "HEAD")

	testhelpers.MustGit(t, tmpDir, "checkout", "integration")
	integrationFile := filepath.Join(tmpDir, "hook-integration.txt")
	if err := os.WriteFile(integrationFile, []byte("integration candidate\n"), 0644); err != nil {
		t.Fatalf("Failed to write integration file: %v", err)
	}
	testhelpers.MustGit(t, tmpDir, "add", "hook-integration.txt")
	testhelpers.MustGit(t, tmpDir, "commit", "-m", "Integration candidate")
	preMergeHEAD := testhelpers.MustGit(t, tmpDir, "rev-parse", "HEAD")

	var hookTreeishes []string
	outcome, err := performCASMerge(git.New(tmpDir), "refs/heads/integration", expectedCommit, "hook-true-merge", func(candidateTreeish string) error {
		hookTreeishes = append(hookTreeishes, candidateTreeish)
		currentHEAD := testhelpers.MustGit(t, tmpDir, "rev-parse", "integration")
		if currentHEAD != preMergeHEAD {
			t.Fatalf("integration ref advanced before hook: got %s, want %s", currentHEAD, preMergeHEAD)
		}
		testhelpers.MustGit(t, tmpDir, "cat-file", "-e", candidateTreeish+":hook-task.txt")
		testhelpers.MustGit(t, tmpDir, "cat-file", "-e", candidateTreeish+":hook-integration.txt")
		return nil
	})
	if err != nil {
		t.Fatalf("performCASMerge() unexpected error: %v", err)
	}
	if len(hookTreeishes) != 1 {
		t.Fatalf("hook calls = %d, want 1", len(hookTreeishes))
	}
	if hookTreeishes[0] != outcome.mergeCommit {
		t.Fatalf("hook treeish = %s, want mergeCommit %s", hookTreeishes[0], outcome.mergeCommit)
	}
	if hookTreeishes[0] == expectedCommit {
		t.Fatalf("hook treeish = expectedCommit %s, want candidate merge commit", expectedCommit)
	}
	if outcome.fastForward {
		t.Fatal("fastForward = true, want false")
	}
}

func TestPerformCASMergePreUpdateHookFailureUnchangedHeadReturnsHookError(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	testhelpers.SetupTestGitRepo(t, tmpDir)
	testhelpers.MustGit(t, tmpDir, "checkout", "integration")
	testhelpers.MustGit(t, tmpDir, "checkout", "-b", "task/hook-unchanged-head")

	taskFile := filepath.Join(tmpDir, "hook-unchanged-head.txt")
	if err := os.WriteFile(taskFile, []byte("task candidate\n"), 0644); err != nil {
		t.Fatalf("Failed to write task file: %v", err)
	}
	testhelpers.MustGit(t, tmpDir, "add", "hook-unchanged-head.txt")
	testhelpers.MustGit(t, tmpDir, "commit", "-m", "Task candidate")
	expectedCommit := testhelpers.MustGit(t, tmpDir, "rev-parse", "HEAD")
	testhelpers.MustGit(t, tmpDir, "checkout", "integration")

	hookErr := errors.New("artifact guard rejected candidate")
	outcome, err := performCASMerge(git.New(tmpDir), "refs/heads/integration", expectedCommit, "hook-unchanged-head", func(candidateTreeish string) error {
		return hookErr
	})
	if err != hookErr {
		t.Fatalf("performCASMerge() error = %v, want original hook error %v", err, hookErr)
	}
	if outcome != nil {
		t.Fatalf("outcome = %#v, want nil", outcome)
	}
}

func TestPerformCASMergePreUpdateHookFailureChangedHeadRetries(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	testhelpers.SetupTestGitRepo(t, tmpDir)
	testhelpers.MustGit(t, tmpDir, "checkout", "integration")
	preMergeHEAD := testhelpers.MustGit(t, tmpDir, "rev-parse", "HEAD")

	testhelpers.MustGit(t, tmpDir, "checkout", "-b", "task/hook-stale-retry")
	taskFile := filepath.Join(tmpDir, "hook-stale-retry-task.txt")
	if err := os.WriteFile(taskFile, []byte("task candidate\n"), 0644); err != nil {
		t.Fatalf("Failed to write task file: %v", err)
	}
	testhelpers.MustGit(t, tmpDir, "add", "hook-stale-retry-task.txt")
	testhelpers.MustGit(t, tmpDir, "commit", "-m", "Task candidate")
	expectedCommit := testhelpers.MustGit(t, tmpDir, "rev-parse", "HEAD")

	testhelpers.MustGit(t, tmpDir, "checkout", "-b", "competing/hook-stale-retry", preMergeHEAD)
	competingFile := filepath.Join(tmpDir, "hook-stale-retry-competing.txt")
	if err := os.WriteFile(competingFile, []byte("competing candidate\n"), 0644); err != nil {
		t.Fatalf("Failed to write competing file: %v", err)
	}
	testhelpers.MustGit(t, tmpDir, "add", "hook-stale-retry-competing.txt")
	testhelpers.MustGit(t, tmpDir, "commit", "-m", "Competing candidate")
	competingCommit := testhelpers.MustGit(t, tmpDir, "rev-parse", "HEAD")
	testhelpers.MustGit(t, tmpDir, "checkout", "integration")

	hookErr := errors.New("stale artifact guard rejection")
	hookCalls := 0
	outcome, err := performCASMerge(git.New(tmpDir), "refs/heads/integration", expectedCommit, "hook-stale-retry", func(candidateTreeish string) error {
		hookCalls++
		if hookCalls == 1 {
			if err := git.New(tmpDir).UpdateRef("refs/heads/integration", competingCommit, preMergeHEAD); err != nil {
				t.Fatalf("Failed to advance integration ref from hook: %v", err)
			}
			return hookErr
		}
		return nil
	})
	if err != nil {
		t.Fatalf("performCASMerge() unexpected error: %v", err)
	}
	if hookCalls != 2 {
		t.Fatalf("hook calls = %d, want 2", hookCalls)
	}
	if outcome == nil {
		t.Fatal("outcome = nil, want merge outcome")
	}
	if outcome.preMergeHEAD != competingCommit {
		t.Fatalf("outcome preMergeHEAD = %s, want competing commit %s", outcome.preMergeHEAD, competingCommit)
	}
	testhelpers.MustGit(t, tmpDir, "merge-base", "--is-ancestor", expectedCommit, "integration")
	testhelpers.MustGit(t, tmpDir, "merge-base", "--is-ancestor", competingCommit, "integration")
}

func TestPerformCASMergePreUpdateHookCASConflictRerunsHook(t *testing.T) {
	tmpDir := t.TempDir()
	testhelpers.SetupTestGitRepo(t, tmpDir)
	testhelpers.MustGit(t, tmpDir, "checkout", "integration")
	preMergeHEAD := testhelpers.MustGit(t, tmpDir, "rev-parse", "HEAD")

	testhelpers.MustGit(t, tmpDir, "checkout", "-b", "task/hook-cas-conflict")
	taskFile := filepath.Join(tmpDir, "hook-cas-conflict-task.txt")
	if err := os.WriteFile(taskFile, []byte("task candidate\n"), 0644); err != nil {
		t.Fatalf("Failed to write task file: %v", err)
	}
	testhelpers.MustGit(t, tmpDir, "add", "hook-cas-conflict-task.txt")
	testhelpers.MustGit(t, tmpDir, "commit", "-m", "Task candidate")
	expectedCommit := testhelpers.MustGit(t, tmpDir, "rev-parse", "HEAD")

	testhelpers.MustGit(t, tmpDir, "checkout", "-b", "competing/hook-cas-conflict", preMergeHEAD)
	competingFile := filepath.Join(tmpDir, "hook-cas-conflict-competing.txt")
	if err := os.WriteFile(competingFile, []byte("competing candidate\n"), 0644); err != nil {
		t.Fatalf("Failed to write competing file: %v", err)
	}
	testhelpers.MustGit(t, tmpDir, "add", "hook-cas-conflict-competing.txt")
	testhelpers.MustGit(t, tmpDir, "commit", "-m", "Competing candidate")
	competingCommit := testhelpers.MustGit(t, tmpDir, "rev-parse", "HEAD")
	testhelpers.MustGit(t, tmpDir, "checkout", "integration")

	gw := git.New(tmpDir)
	previousHook := mergeCASRetryTestHook
	mergeCASRetryTestHook = func(attempt int, integrationRef, preMergeHEAD string) error {
		if attempt != 0 {
			return nil
		}
		if err := gw.UpdateRef(integrationRef, competingCommit, preMergeHEAD); err != nil {
			return fmt.Errorf("failed to force CAS conflict: %w", err)
		}
		return nil
	}
	defer func() { mergeCASRetryTestHook = previousHook }()

	var hookTreeishes []string
	outcome, err := performCASMerge(gw, "refs/heads/integration", expectedCommit, "hook-cas-conflict", func(candidateTreeish string) error {
		hookTreeishes = append(hookTreeishes, candidateTreeish)
		testhelpers.MustGit(t, tmpDir, "cat-file", "-e", candidateTreeish+":hook-cas-conflict-task.txt")
		return nil
	})
	if err != nil {
		t.Fatalf("performCASMerge() unexpected error: %v", err)
	}
	if len(hookTreeishes) < 2 {
		t.Fatalf("hook calls = %d, want at least 2", len(hookTreeishes))
	}
	if hookTreeishes[0] == hookTreeishes[1] {
		t.Fatalf("hook treeishes were not recomputed across CAS retry: %v", hookTreeishes)
	}
	if err := exec.Command("git", "-C", tmpDir, "cat-file", "-e", hookTreeishes[0]+":hook-cas-conflict-competing.txt").Run(); err == nil {
		t.Fatalf("first hook candidate unexpectedly contains competing file: %s", hookTreeishes[0])
	}
	testhelpers.MustGit(t, tmpDir, "cat-file", "-e", hookTreeishes[1]+":hook-cas-conflict-competing.txt")
	if outcome == nil {
		t.Fatal("outcome = nil, want merge outcome")
	}
	if outcome.preMergeHEAD != competingCommit {
		t.Fatalf("outcome preMergeHEAD = %s, want competing commit %s", outcome.preMergeHEAD, competingCommit)
	}

	integrationHEAD := testhelpers.MustGit(t, tmpDir, "rev-parse", "integration")
	testhelpers.MustGit(t, tmpDir, "merge-base", "--is-ancestor", expectedCommit, integrationHEAD)
	testhelpers.MustGit(t, tmpDir, "merge-base", "--is-ancestor", competingCommit, integrationHEAD)
}

func TestPerformCASMergePreUpdateHookFailureUnreadableHeadReturnsCompositeError(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	testhelpers.SetupTestGitRepo(t, tmpDir)
	testhelpers.MustGit(t, tmpDir, "checkout", "integration")
	testhelpers.MustGit(t, tmpDir, "checkout", "-b", "task/hook-unreadable-head")

	taskFile := filepath.Join(tmpDir, "hook-unreadable-head.txt")
	if err := os.WriteFile(taskFile, []byte("task candidate\n"), 0644); err != nil {
		t.Fatalf("Failed to write task file: %v", err)
	}
	testhelpers.MustGit(t, tmpDir, "add", "hook-unreadable-head.txt")
	testhelpers.MustGit(t, tmpDir, "commit", "-m", "Task candidate")
	expectedCommit := testhelpers.MustGit(t, tmpDir, "rev-parse", "HEAD")

	hookErr := errors.New("artifact guard rejected candidate")
	outcome, err := performCASMerge(git.New(tmpDir), "refs/heads/integration", expectedCommit, "hook-unreadable-head", func(candidateTreeish string) error {
		testhelpers.MustGit(t, tmpDir, "update-ref", "-d", "refs/heads/integration")
		return hookErr
	})
	if err == nil {
		t.Fatal("performCASMerge() error = nil, want composite error")
	}
	if !errors.Is(err, hookErr) {
		t.Fatalf("performCASMerge() error does not preserve hook error: %v", err)
	}
	if !strings.Contains(err.Error(), "staleness could not be verified") {
		t.Fatalf("performCASMerge() error = %q, want staleness verification failure", err.Error())
	}
	if !strings.Contains(err.Error(), "failed to re-read integration HEAD") {
		t.Fatalf("performCASMerge() error = %q, want integration HEAD read failure", err.Error())
	}
	if outcome != nil {
		t.Fatalf("outcome = %#v, want nil", outcome)
	}
}

func TestMergeWorktree_Validation(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		taskID      string
		agentID     string
		errContains string
	}{
		{
			name:        "empty task ID",
			taskID:      "",
			agentID:     "coder-1",
			errContains: "task ID is required",
		},
		{
			name:        "empty agent ID",
			taskID:      "task-1",
			agentID:     "",
			errContains: "agent ID is required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := MergeWorktree("/nonexistent", tt.taskID, tt.agentID)
			testhelpers.RequireErrorContains(t, err, tt.errContains)
		})
	}
}

func TestMergeWorktree_TaskNotFound(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	testhelpers.SetupTestGitRepo(t, tmpDir)
	stateFile, _ := testhelpers.SetupLizaDir(t, tmpDir)

	state := testhelpers.CreateValidState()
	testhelpers.WriteInitialState(t, stateFile, state)

	_, err := MergeWorktree(tmpDir, "nonexistent", "coder-1")
	if err == nil {
		t.Fatal("Expected error for nonexistent task")
	}
	if !lizaerrors.IsNotFound(err) {
		t.Errorf("expected NotFoundError, got %T: %v", err, err)
	}
}

func TestMergeWorktree_Success(t *testing.T) {
	t.Parallel()
	taskID := "merge-ok"
	agentID := "coder-1"
	tmpDir, stateFile := setupMergeTestRepo(t, taskID, agentID)

	result, err := MergeWorktree(tmpDir, taskID, agentID)
	if err != nil {
		t.Fatalf("MergeWorktree() unexpected error: %v", err)
	}

	// Verify result fields
	if result.TaskID != taskID {
		t.Errorf("TaskID = %q, want %q", result.TaskID, taskID)
	}
	if result.MergeCommit == "" {
		t.Error("MergeCommit should not be empty")
	}
	if result.TestsRan {
		t.Error("TestsRan should be false (no integration-test.sh)")
	}
	if !result.NoTestScriptFound {
		t.Error("NoTestScriptFound should be true (no integration-test.sh)")
	}

	// Verify main working tree was synced: the file committed in the worktree
	// must appear in the main working tree after merge (not just in git objects).
	mergedFile := filepath.Join(tmpDir, "test-"+taskID+".txt")
	content, readErr := os.ReadFile(mergedFile)
	if readErr != nil {
		t.Fatalf("Merged file should exist in main working tree after merge (working tree not synced): %v", readErr)
	}
	if string(content) != "test content for "+taskID {
		t.Errorf("Merged file content = %q, want %q", string(content), "test content for "+taskID)
	}

	// Verify state updated to MERGED
	state := readStateForTest(t, stateFile)
	task := state.FindTask(taskID)
	if task == nil {
		t.Fatal("Task not found in state")
	}
	if task.Status != models.TaskStatusMerged {
		t.Errorf("Task status = %v, want MERGED", task.Status)
	}
	if task.MergeCommit == nil {
		t.Error("MergeCommit should be set in state")
	}
	if task.Worktree != nil {
		t.Errorf("Worktree should be nil after merge, got %v", *task.Worktree)
	}

	// Verify history entry has tests_ran = false
	if len(task.History) == 0 {
		t.Fatal("Expected history entry for merge")
	}
	lastHistory := task.History[len(task.History)-1]
	if lastHistory.Event != models.TaskEventMerged {
		t.Errorf("Last history event = %q, want 'merged'", lastHistory.Event)
	}
	if lastHistory.Extra == nil {
		t.Fatal("Expected Extra map in history entry")
	}
	testsRanVal, ok := lastHistory.Extra["tests_ran"]
	if !ok {
		t.Fatal("Expected 'tests_ran' field in history Extra")
	}
	if testsRanVal != false {
		t.Errorf("tests_ran = %v, want false", testsRanVal)
	}
}

func TestApprovedMergeTakeoverInterruptionConvergence(t *testing.T) {
	for _, tc := range []struct {
		name              string
		interruptAfterGit bool
	}{
		{name: "git not advanced"},
		{name: "git advanced with no recorded proof", interruptAfterGit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			taskID := "takeover-" + strings.ReplaceAll(tc.name, " ", "-")
			const agentID = "code-reviewer-1"
			projectRoot, stateFile := setupMergeTestRepo(t, taskID, agentID)
			initial := readStateForTest(t, stateFile)
			task := initial.FindTask(taskID)
			if task == nil || task.ReviewCommit == nil {
				t.Fatal("approved task or review_commit missing")
			}
			reviewCommit := *task.ReviewCommit
			authority := models.AgentAuthority{ID: agentID, Generation: "merge-before-restart"}
			bb := db.For(stateFile)
			register := func() {
				t.Helper()
				if err := bb.Modify(func(state *models.State) error {
					agent := state.Agents[agentID]
					agent.Generation = authority.Generation
					state.Agents[agentID] = agent
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			register()

			previousHook := mergeFinalStateTestHook
			previousReceiptHook := integrationMutationReceiptPersistTestHook
			t.Cleanup(func() {
				mergeFinalStateTestHook = previousHook
				integrationMutationReceiptPersistTestHook = previousReceiptHook
			})
			if tc.interruptAfterGit {
				// Interrupt after the ref moved but BEFORE the mutation receipt
				// records that this task moved it. With no durable proof of the
				// effect, the preparation fence must still hold: a same-generation
				// retry requeries, and only a new generation reconciles.
				// TestInterruptedMergeResumesOnProvenEffect covers the other branch.
				const interrupted = "interrupt after git advancement"
				integrationMutationReceiptPersistTestHook = func(models.IntegrationMutationReceipt) { panic(interrupted) }
				func() {
					defer func() {
						if recovered := recover(); recovered != interrupted {
							t.Fatalf("interrupted merge panic = %v, want %q", recovered, interrupted)
						}
					}()
					_, _ = MergeWorktreeWithAuthority(projectRoot, taskID, authority)
				}()
				integrationMutationReceiptPersistTestHook = nil

				interruptedState := readStateForTest(t, stateFile)
				if got := interruptedState.FindTask(taskID).Status; got != models.TaskStatusApproved {
					t.Fatalf("status after interrupted state write = %s, want APPROVED", got)
				}
				if got := testhelpers.MustGit(t, projectRoot, "rev-parse", "refs/heads/integration"); got != reviewCommit {
					t.Fatalf("integration HEAD after interruption = %s, want %s", got, reviewCommit)
				}
				beforeRetry, err := os.ReadFile(stateFile)
				if err != nil {
					t.Fatal(err)
				}
				_, err = MergeWorktreeWithAuthority(projectRoot, taskID, authority)
				var pending *LifecycleError
				if !errors.As(err, &pending) || pending.Outcome.Outcome != models.LifecycleStateChanged || pending.Outcome.SafeAction != "requery" {
					t.Fatalf("interrupted same-generation merge = %v, want requery", err)
				}
				afterRetry, err := os.ReadFile(stateFile)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(beforeRetry, afterRetry) {
					t.Fatal("pending retry changed state")
				}
				// A registered replacement can reconcile the approved immutable
				// commit after the interrupted generation has been fenced.
				authority.Generation = "merge-after-restart"
				register()
			}

			arrived := make(chan struct{}, 2)
			release := make(chan struct{})
			var releaseOnce sync.Once
			releaseHandlers := func() { releaseOnce.Do(func() { close(release) }) }
			defer releaseHandlers()
			mergeFinalStateTestHook = func() {
				arrived <- struct{}{}
				<-release
			}

			type mergeOutcome struct {
				result *MergeResult
				err    error
			}
			outcomes := make(chan mergeOutcome, 2)
			for range 2 {
				go func() {
					result, err := MergeWorktreeWithAuthority(projectRoot, taskID, authority)
					outcomes <- mergeOutcome{result: result, err: err}
				}()
			}
			select {
			case <-arrived:
			case <-time.After(10 * time.Second):
				t.Fatal("timed out waiting for the first merge handler")
			}
			// The task review lock covers finalization. A second merge must
			// wait for the first to finish, then reject its terminal task.
			select {
			case <-arrived:
				t.Fatal("second merge entered finalization before the first released the task review lock")
			case outcome := <-outcomes:
				t.Fatalf("merge finished before finalization was released: %+v", outcome)
			case <-time.After(100 * time.Millisecond):
			}
			releaseHandlers()

			successes := 0
			for range 2 {
				var outcome mergeOutcome
				select {
				case outcome = <-outcomes:
				case <-time.After(10 * time.Second):
					t.Fatal("timed out waiting for serialized merge handlers to finish")
				}
				if outcome.err == nil {
					successes++
					if outcome.result == nil || outcome.result.MergeCommit != reviewCommit {
						t.Fatalf("successful merge result = %+v, want stable commit %s", outcome.result, reviewCommit)
					}
					continue
				}
				if outcome.result != nil {
					t.Fatalf("failed concurrent merge returned result %+v", outcome.result)
				}
			}
			if successes != 1 {
				t.Fatalf("successful integration results = %d, want 1", successes)
			}

			mergeFinalStateTestHook = nil
			if repeated, err := MergeWorktreeWithAuthority(projectRoot, taskID, authority); err == nil || repeated != nil {
				t.Fatalf("repeated merge = (%+v, %v), want stable no-result rejection", repeated, err)
			}

			finalState := readStateForTest(t, stateFile)
			merged := finalState.FindTask(taskID)
			if merged == nil || merged.Status != models.TaskStatusMerged {
				t.Fatalf("final task = %+v, want MERGED", merged)
			}
			if merged.MergeCommit == nil || *merged.MergeCommit != reviewCommit {
				t.Fatalf("merge_commit = %v, want stable %s", merged.MergeCommit, reviewCommit)
			}
			mergedEvents := 0
			for _, entry := range merged.History {
				if entry.Event == models.TaskEventMerged {
					mergedEvents++
				}
			}
			if mergedEvents != 1 {
				t.Fatalf("merged history transitions = %d, want 1", mergedEvents)
			}
			if got := testhelpers.MustGit(t, projectRoot, "rev-parse", "refs/heads/integration"); got != reviewCommit {
				t.Fatalf("integration HEAD = %s, want stable %s", got, reviewCommit)
			}
		})
	}
}

func TestMergeWorktree_AutoSetsPostWorktreeCmd(t *testing.T) {
	t.Parallel()
	taskID := "merge-node-bootstrap"
	agentID := "coder-1"
	tmpDir, stateFile := setupMergeTestRepo(t, taskID, agentID)

	advanceApprovedTaskWithFiles(t, tmpDir, stateFile, taskID, map[string]string{
		"web/package.json":      `{"name":"web"}`,
		"web/package-lock.json": "{}",
	})

	result, err := MergeWorktree(tmpDir, taskID, agentID)
	if err != nil {
		t.Fatalf("MergeWorktree() unexpected error: %v", err)
	}

	state := readStateForTest(t, stateFile)
	if state.Config.PostWorktreeCmd == nil {
		t.Fatal("PostWorktreeCmd should be auto-set after merging a single Node subdir")
	}
	if *state.Config.PostWorktreeCmd != "cd web && npm install" {
		t.Errorf("PostWorktreeCmd = %q, want %q", *state.Config.PostWorktreeCmd, "cd web && npm install")
	}
	for _, warning := range result.Warnings {
		if strings.Contains(warning, "post_worktree_cmd remains unset") {
			t.Fatalf("unexpected ambiguity warning: %q", warning)
		}
	}
}

func TestMergeWorktree_ConfigSetWinsBeforeFinalTransaction(t *testing.T) {
	taskID := "merge-config-race"
	root, stateFile := setupMergeTestRepo(t, taskID, "coder-1")
	advanceApprovedTaskWithFiles(t, root, stateFile, taskID, map[string]string{
		"package.json": `{"name":"bootstrap"}`,
	})
	previous := mergeFinalStateTestHook
	t.Cleanup(func() { mergeFinalStateTestHook = previous })
	mergeFinalStateTestHook = func() {
		// Detection has already read an unset value. The inside-the-lock
		// nil check must preserve this write when MERGED is persisted.
		if _, err := SetPostWorktreeCmd(root, SetPostWorktreeCmdInput{Command: "make setup"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := MergeWorktree(root, taskID, "coder-1"); err != nil {
		t.Fatal(err)
	}
	state := readStateForTest(t, stateFile)
	if state.FindTask(taskID).Status != models.TaskStatusMerged || state.Config.PostWorktreeCmd == nil || *state.Config.PostWorktreeCmd != "make setup" {
		t.Fatal("merge overwrote explicit configuration or did not complete")
	}
}

func TestMergeWorktree_DetectionWinsBeforeConfigSet(t *testing.T) {
	t.Parallel()
	taskID := "merge-before-config"
	root, stateFile := setupMergeTestRepo(t, taskID, "coder-1")
	advanceApprovedTaskWithFiles(t, root, stateFile, taskID, map[string]string{
		"package.json": `{"name":"bootstrap"}`,
	})
	if _, err := MergeWorktree(root, taskID, "coder-1"); err != nil {
		t.Fatal(err)
	}
	_, err := SetPostWorktreeCmd(root, SetPostWorktreeCmdInput{Command: "make setup"})
	var conflict *PreconditionError
	if !errors.As(err, &conflict) || conflict.Details["conflict"] != "existing_value" {
		t.Fatalf("expected structured conflict after detection committed, got %v", err)
	}
	state := readStateForTest(t, stateFile)
	if state.Config.PostWorktreeCmd == nil || *state.Config.PostWorktreeCmd != "npm install" {
		t.Fatal("explicit set without replace overwrote detected configuration")
	}
}

func TestMergeWorktree_LeavesPostWorktreeCmdUnsetWhenAmbiguous(t *testing.T) {
	t.Parallel()
	taskID := "merge-node-ambiguous"
	agentID := "coder-1"
	tmpDir, stateFile := setupMergeTestRepo(t, taskID, agentID)

	advanceApprovedTaskWithFiles(t, tmpDir, stateFile, taskID, map[string]string{
		"web/package.json": `{"name":"web"}`,
		"api/package.json": `{"name":"api"}`,
	})

	result, err := MergeWorktree(tmpDir, taskID, agentID)
	if err != nil {
		t.Fatalf("MergeWorktree() unexpected error: %v", err)
	}

	state := readStateForTest(t, stateFile)
	if state.Config.PostWorktreeCmd != nil {
		t.Fatalf("PostWorktreeCmd = %q, want nil when detection is ambiguous", *state.Config.PostWorktreeCmd)
	}
	found := false
	for _, warning := range result.Warnings {
		if strings.Contains(warning, "post_worktree_cmd remains unset") &&
			strings.Contains(warning, "api") &&
			strings.Contains(warning, "web") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected ambiguity warning in result warnings, got %v", result.Warnings)
	}
}

func TestMergeWorktree_PreservesExistingPostWorktreeCmd(t *testing.T) {
	t.Parallel()
	taskID := "merge-node-preserve"
	agentID := "coder-1"
	tmpDir, stateFile := setupMergeTestRepo(t, taskID, agentID)

	state := readStateForTest(t, stateFile)
	original := "make sync-embedded"
	state.Config.PostWorktreeCmd = &original
	testhelpers.WriteInitialState(t, stateFile, state)

	advanceApprovedTaskWithFiles(t, tmpDir, stateFile, taskID, map[string]string{
		"web/package.json":      `{"name":"web"}`,
		"web/package-lock.json": "{}",
	})

	result, err := MergeWorktree(tmpDir, taskID, agentID)
	if err != nil {
		t.Fatalf("MergeWorktree() unexpected error: %v", err)
	}

	state = readStateForTest(t, stateFile)
	if state.Config.PostWorktreeCmd == nil {
		t.Fatal("PostWorktreeCmd should remain set after merge")
	}
	if *state.Config.PostWorktreeCmd != original {
		t.Errorf("PostWorktreeCmd = %q, want %q", *state.Config.PostWorktreeCmd, original)
	}
	for _, warning := range result.Warnings {
		if strings.Contains(warning, "post_worktree_cmd remains unset") {
			t.Fatalf("unexpected ambiguity warning: %q", warning)
		}
	}
}

func TestMergeWorktree_SyncsRenamedFiles(t *testing.T) {
	t.Parallel()
	taskID := "merge-rename"
	agentID := "coder-1"
	tmpDir, stateFile := setupMergeTestRepo(t, taskID, agentID)

	// The setupMergeTestRepo already created "test-merge-rename.txt" in the worktree.
	// Now rename it in the worktree and commit.
	wtDir := filepath.Join(tmpDir, ".worktrees", taskID)
	testhelpers.MustGit(t, wtDir, "mv", "test-"+taskID+".txt", "renamed-"+taskID+".txt")
	testhelpers.MustGit(t, wtDir, "commit", "-m", "Rename test file")

	// Update review_commit in state to the new HEAD.
	newSHA := testhelpers.MustGit(t, wtDir, "rev-parse", "HEAD")
	bb := db.New(stateFile)
	if err := bb.Modify(func(s *models.State) error {
		task := s.FindTask(taskID)
		task.ReviewCommit = &newSHA
		return nil
	}); err != nil {
		t.Fatalf("Failed to update review_commit: %v", err)
	}

	result, err := MergeWorktree(tmpDir, taskID, agentID)
	if err != nil {
		t.Fatalf("MergeWorktree() unexpected error: %v", err)
	}
	if result.MergeCommit == "" {
		t.Error("MergeCommit should not be empty")
	}

	// Old path must be gone from working tree.
	oldPath := filepath.Join(tmpDir, "test-"+taskID+".txt")
	if _, statErr := os.Stat(oldPath); !os.IsNotExist(statErr) {
		t.Errorf("Old renamed file should not exist in working tree, but Stat returned: %v", statErr)
	}

	// New path must exist with correct content.
	newPath := filepath.Join(tmpDir, "renamed-"+taskID+".txt")
	content, err := os.ReadFile(newPath)
	if err != nil {
		t.Fatalf("Renamed file should exist in working tree: %v", err)
	}
	if string(content) != "test content for "+taskID {
		t.Errorf("Renamed file content = %q, want %q", string(content), "test content for "+taskID)
	}
}

func TestMergeWorktree_SyncsDeletedFiles(t *testing.T) {
	t.Parallel()
	taskID := "merge-delete"
	agentID := "coder-1"
	tmpDir, stateFile := setupMergeTestRepo(t, taskID, agentID)

	// Delete the file in the worktree and commit.
	wtDir := filepath.Join(tmpDir, ".worktrees", taskID)
	testhelpers.MustGit(t, wtDir, "rm", "test-"+taskID+".txt")
	testhelpers.MustGit(t, wtDir, "commit", "-m", "Delete test file")

	// Update review_commit in state.
	newSHA := testhelpers.MustGit(t, wtDir, "rev-parse", "HEAD")
	bb := db.New(stateFile)
	if err := bb.Modify(func(s *models.State) error {
		task := s.FindTask(taskID)
		task.ReviewCommit = &newSHA
		return nil
	}); err != nil {
		t.Fatalf("Failed to update review_commit: %v", err)
	}

	result, err := MergeWorktree(tmpDir, taskID, agentID)
	if err != nil {
		t.Fatalf("MergeWorktree() unexpected error: %v", err)
	}
	if result.MergeCommit == "" {
		t.Error("MergeCommit should not be empty")
	}

	// File must be gone from working tree.
	deletedPath := filepath.Join(tmpDir, "test-"+taskID+".txt")
	if _, statErr := os.Stat(deletedPath); !os.IsNotExist(statErr) {
		t.Errorf("Deleted file should not exist in working tree, but Stat returned: %v", statErr)
	}
}

func TestMergeWorktree_RejectsFastForwardDeletingReferencedArtifactBeforeRefUpdate(t *testing.T) {
	t.Parallel()
	scenario := setupArtifactGuardMergeScenario(t, artifactGuardMergeOptions{
		taskID:      "merge-delete-arch-ref",
		artifactRef: "specs/arch-plan/readme/architecture.md",
		configureState: func(state *models.State, taskID, artifactRef string) {
			state.Tasks = append(state.Tasks, protectedRefTask("downstream-code-plan", "arch_ref", artifactRef))
		},
	})

	_, err := MergeWorktree(scenario.projectRoot, scenario.taskID, scenario.reviewerID)
	if err == nil {
		t.Fatal("MergeWorktree() error = nil, want candidate artifact rejection")
	}
	var intErr *IntegrationFailedError
	if !errors.As(err, &intErr) {
		t.Fatalf("MergeWorktree() error = %T %v, want *IntegrationFailedError", err, err)
	}
	if intErr.Reason != IntegrationReasonStateInvalid {
		t.Fatalf("IntegrationFailedError.Reason = %q, want %q", intErr.Reason, IntegrationReasonStateInvalid)
	}
	assertCandidateArtifactError(t, err, scenario.artifactRef, "arch_ref", "downstream-code-plan")
	assertIntegrationHead(t, scenario.projectRoot, scenario.preMergeHEAD)

	afterState := readStateForTest(t, scenario.stateFile)
	task := afterState.FindTask(scenario.taskID)
	if task == nil {
		t.Fatal("Task not found after rejected merge")
	}
	if task.Status != models.TaskStatusIntegrationFailed {
		t.Fatalf("Task status = %v, want INTEGRATION_FAILED", task.Status)
	}
	detail, _ := latestIntegrationFailureDiagnostic(t, task)["detail"].(string)
	for _, want := range []string{scenario.artifactRef, "arch_ref", "downstream-code-plan"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("diagnostic detail = %q, want %q", detail, want)
		}
	}
}

func TestMergeWorktree_RejectsTrueMergeProtectedArtifactDeletionBeforeRefUpdate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		field      string
		ownerTask  string
		outputMode bool
	}{
		{name: "task arch_ref", field: "arch_ref", ownerTask: "downstream-arch"},
		{name: "task plan_ref", field: "plan_ref", ownerTask: "downstream-plan"},
		{name: "task spec_ref", field: "spec_ref", ownerTask: "downstream-spec"},
		{name: "task epic_ref", field: "epic_ref", ownerTask: "downstream-epic"},
		{name: "output arch_ref", field: "output[0].arch_ref", ownerTask: "producer-arch", outputMode: true},
		{name: "output plan_ref", field: "output[0].plan_ref", ownerTask: "producer-plan", outputMode: true},
		{name: "output spec_ref", field: "output[0].spec_ref", ownerTask: "producer-spec", outputMode: true},
		{name: "output epic_ref", field: "output[0].epic_ref", ownerTask: "producer-epic", outputMode: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			artifactRef := "specs/protected/" + strings.ReplaceAll(tt.name, " ", "-") + ".md"
			scenario := setupArtifactGuardMergeScenario(t, artifactGuardMergeOptions{
				taskID:      "true-merge-" + strings.ReplaceAll(tt.name, " ", "-"),
				artifactRef: artifactRef,
				trueMerge:   true,
				configureState: func(state *models.State, taskID, artifactRef string) {
					if tt.outputMode {
						outputOwner := protectedOutputRefTask(tt.ownerTask, tt.field, artifactRef)
						outputOwner.Status = models.TaskStatusMerged
						state.Tasks = append(state.Tasks, outputOwner)
						return
					}
					state.Tasks = append(state.Tasks, protectedRefTask(tt.ownerTask, tt.field, artifactRef))
				},
			})

			_, err := MergeWorktree(scenario.projectRoot, scenario.taskID, scenario.reviewerID)
			if err == nil {
				t.Fatal("MergeWorktree() error = nil, want candidate artifact rejection")
			}
			assertCandidateArtifactError(t, err, artifactRef, tt.field, tt.ownerTask)
			assertIntegrationHead(t, scenario.projectRoot, scenario.preMergeHEAD)
		})
	}
}

func TestMergeWorktree_RejectsGoalSpecRefDeletionAndRenameBeforeRefUpdate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		mutateTask func(t *testing.T, wtDir, artifactRef string)
	}{
		{
			name: "delete",
			mutateTask: func(t *testing.T, wtDir, artifactRef string) {
				t.Helper()
				testhelpers.MustGit(t, wtDir, "rm", artifactRef)
			},
		},
		{
			name: "rename",
			mutateTask: func(t *testing.T, wtDir, artifactRef string) {
				t.Helper()
				testhelpers.MustGit(t, wtDir, "mv", artifactRef, artifactRef+".moved")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scenario := setupArtifactGuardMergeScenario(t, artifactGuardMergeOptions{
				taskID:      "goal-spec-" + tt.name,
				artifactRef: "specs/goals/protected-" + tt.name + ".md",
				mutateTask:  tt.mutateTask,
				configureState: func(state *models.State, taskID, artifactRef string) {
					state.Goal.SpecRef = artifactRef
				},
			})

			_, err := MergeWorktree(scenario.projectRoot, scenario.taskID, scenario.reviewerID)
			if err == nil {
				t.Fatal("MergeWorktree() error = nil, want candidate artifact rejection")
			}
			assertCandidateArtifactError(t, err, scenario.artifactRef, "goal.spec_ref", "")
			assertIntegrationHead(t, scenario.projectRoot, scenario.preMergeHEAD)
		})
	}
}

func TestMergeWorktree_RejectsNonRegularArtifactReplacementBeforeRefUpdate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		mutateTask func(t *testing.T, wtDir, artifactRef string)
		wantMode   string
	}{
		{
			name: "directory",
			mutateTask: func(t *testing.T, wtDir, artifactRef string) {
				t.Helper()
				testhelpers.MustGit(t, wtDir, "rm", artifactRef)
				nested := filepath.Join(wtDir, artifactRef, "nested.md")
				if err := os.MkdirAll(filepath.Dir(nested), 0755); err != nil {
					t.Fatalf("Failed to create replacement directory: %v", err)
				}
				if err := os.WriteFile(nested, []byte("nested\n"), 0644); err != nil {
					t.Fatalf("Failed to write nested replacement: %v", err)
				}
				testhelpers.MustGit(t, wtDir, "add", artifactRef)
			},
			wantMode: "040000",
		},
		{
			name: "symlink",
			mutateTask: func(t *testing.T, wtDir, artifactRef string) {
				t.Helper()
				testhelpers.MustGit(t, wtDir, "rm", artifactRef)
				if err := os.Symlink("README.md", filepath.Join(wtDir, artifactRef)); err != nil {
					t.Skipf("symlink creation unsupported: %v", err)
				}
				testhelpers.MustGit(t, wtDir, "add", artifactRef)
			},
			wantMode: "120000",
		},
		{
			name: "submodule",
			mutateTask: func(t *testing.T, wtDir, artifactRef string) {
				t.Helper()
				testhelpers.MustGit(t, wtDir, "rm", artifactRef)
				submoduleDir := t.TempDir()
				testhelpers.SetupTestGitRepo(t, submoduleDir)
				testhelpers.MustGit(t, wtDir, "-c", "protocol.file.allow=always", "submodule", "add", submoduleDir, artifactRef)
			},
			wantMode: "160000",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scenario := setupArtifactGuardMergeScenario(t, artifactGuardMergeOptions{
				taskID:      "replace-" + tt.name,
				artifactRef: "specs/replacements/" + tt.name + ".md",
				mutateTask:  tt.mutateTask,
				configureState: func(state *models.State, taskID, artifactRef string) {
					state.Tasks = append(state.Tasks, protectedRefTask("downstream-"+tt.name, "arch_ref", artifactRef))
				},
			})

			_, err := MergeWorktree(scenario.projectRoot, scenario.taskID, scenario.reviewerID)
			if err == nil {
				t.Fatal("MergeWorktree() error = nil, want candidate artifact rejection")
			}
			assertCandidateArtifactError(t, err, scenario.artifactRef, "arch_ref", "downstream-"+tt.name)
			if !strings.Contains(err.Error(), tt.wantMode) {
				t.Fatalf("MergeWorktree() error = %q, want mode %s", err.Error(), tt.wantMode)
			}
			assertIntegrationHead(t, scenario.projectRoot, scenario.preMergeHEAD)
		})
	}
}

func TestMergeWorktree_RejectsInvalidArtifactRefBeforeRefUpdate(t *testing.T) {
	t.Parallel()
	invalidRef := "#empty"
	scenario := setupArtifactGuardMergeScenario(t, artifactGuardMergeOptions{
		taskID:      "invalid-artifact-ref",
		artifactRef: "specs/still-present.md",
		mutateTask: func(t *testing.T, wtDir, artifactRef string) {
			t.Helper()
			taskFile := filepath.Join(wtDir, "task-change.txt")
			if err := os.WriteFile(taskFile, []byte("task\n"), 0644); err != nil {
				t.Fatalf("Failed to write task file: %v", err)
			}
			testhelpers.MustGit(t, wtDir, "add", "task-change.txt")
		},
		configureState: func(state *models.State, taskID, artifactRef string) {
			state.Goal.SpecRef = invalidRef
		},
	})

	_, err := MergeWorktree(scenario.projectRoot, scenario.taskID, scenario.reviewerID)
	if err == nil {
		t.Fatal("MergeWorktree() error = nil, want invalid artifact ref rejection")
	}
	assertInvalidCandidateArtifactError(t, err, invalidRef, "goal.spec_ref", "")
	assertIntegrationHead(t, scenario.projectRoot, scenario.preMergeHEAD)
}

func TestArtifactGuardHookConfirmsFreshStateBeforeRejecting(t *testing.T) {
	t.Parallel()
	firstState := testhelpers.CreateValidState()
	firstState.Goal.SpecRef = "README.md"
	firstState.Tasks = []models.Task{protectedRefTask("stale-owner", "arch_ref", "specs/stale.md")}
	confirmedState := testhelpers.CreateValidState()
	confirmedState.Goal.SpecRef = "README.md"

	reader := &sequenceStateReader{states: []*models.State{firstState, confirmedState}}
	lookup := &recordingCandidateLookup{
		entries: map[string]candidateLookupEntry{
			"README.md": {mode: "100644", present: true},
		},
	}

	err := validateCandidateArtifactRefsWithFreshState(reader.read, t.TempDir(), lookup, "candidate", "merge-task")
	if err != nil {
		t.Fatalf("validateCandidateArtifactRefsWithFreshState() error = %v, want nil", err)
	}
	if reader.calls != 2 {
		t.Fatalf("state reads = %d, want 2", reader.calls)
	}
	wantLookups := []string{
		"candidate:README.md",
		"candidate:README.md",
		"candidate:specs/stale.md",
		"candidate:README.md",
	}
	if len(lookup.lookups) != len(wantLookups) {
		t.Fatalf("lookups = %v, want %v", lookup.lookups, wantLookups)
	}
	counts := make(map[string]int)
	for _, got := range lookup.lookups {
		counts[got]++
	}
	for _, want := range wantLookups {
		counts[want]--
	}
	for key, count := range counts {
		if count != 0 {
			t.Fatalf("lookups = %v, want one stale check and one fresh confirmation against same candidate; %s count delta = %d", lookup.lookups, key, count)
		}
	}
}

func TestArtifactGuardHookFailsClosedWhenConfirmationStateReadFails(t *testing.T) {
	t.Parallel()
	firstState := testhelpers.CreateValidState()
	firstState.Goal.SpecRef = "README.md"
	firstState.Tasks = []models.Task{protectedRefTask("owner", "arch_ref", "specs/missing.md")}
	readErr := errors.New("state read failed")
	reader := &sequenceStateReader{
		states: []*models.State{firstState},
		errs:   []error{nil, readErr},
	}

	lookup := &recordingCandidateLookup{
		entries: map[string]candidateLookupEntry{
			"README.md": {mode: "100644", present: true},
		},
	}

	err := validateCandidateArtifactRefsWithFreshState(reader.read, t.TempDir(), lookup, "candidate", "merge-task")
	if err == nil {
		t.Fatal("validateCandidateArtifactRefsWithFreshState() error = nil, want fail-closed composite error")
	}
	var candidateErr *statevalidate.CandidateArtifactRefError
	if !errors.As(err, &candidateErr) {
		t.Fatalf("error does not preserve candidate artifact failure: %v", err)
	}
	for _, want := range []string{"specs/missing.md", "state freshness could not be verified", readErr.Error()} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want %q", err.Error(), want)
		}
	}
	if reader.calls != 2 {
		t.Fatalf("state reads = %d, want 2", reader.calls)
	}
}

func TestArtifactGuardHookReturnsFreshestValidationDiagnostics(t *testing.T) {
	t.Parallel()
	firstState := testhelpers.CreateValidState()
	firstState.Goal.SpecRef = "README.md"
	firstState.Tasks = []models.Task{protectedRefTask("stale-owner", "arch_ref", "specs/stale.md")}
	confirmedState := testhelpers.CreateValidState()
	confirmedState.Goal.SpecRef = "README.md"
	confirmedState.Tasks = []models.Task{protectedRefTask("fresh-owner", "plan_ref", "specs/fresh.md")}
	reader := &sequenceStateReader{states: []*models.State{firstState, confirmedState}}

	lookup := &recordingCandidateLookup{
		entries: map[string]candidateLookupEntry{
			"README.md": {mode: "100644", present: true},
		},
	}

	err := validateCandidateArtifactRefsWithFreshState(reader.read, t.TempDir(), lookup, "candidate", "merge-task")
	if err == nil {
		t.Fatal("validateCandidateArtifactRefsWithFreshState() error = nil, want confirmed validation error")
	}
	for _, want := range []string{"specs/fresh.md", "plan_ref", "fresh-owner"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want freshest diagnostic %q", err.Error(), want)
		}
	}
	if strings.Contains(err.Error(), "specs/stale.md") || strings.Contains(err.Error(), "stale-owner") {
		t.Fatalf("error = %q, should not return stale first-snapshot diagnostic", err.Error())
	}
}

func TestMergeWorktree_NormalPostCASFailureRetainsPreparation(t *testing.T) {
	const taskID, agentID = "merge-returned-failure", "coder-1"
	projectRoot, statePath := setupMergeTestRepo(t, taskID, agentID)
	bb := db.For(statePath)
	task, err := bb.GetTask(taskID)
	if err != nil {
		t.Fatal(err)
	}
	opts := LifecycleRequestOptions{RequestID: "failed-merge", ExpectedTransition: models.TaskTransitionID(task)}
	beforeHEAD := testhelpers.MustGit(t, projectRoot, "rev-parse", "integration")
	failure := errors.New("post-update observation failed")
	calls := 0
	previous := artifactGuardPostUpdateTestHook
	t.Cleanup(func() { artifactGuardPostUpdateTestHook = previous })
	artifactGuardPostUpdateTestHook = func() error {
		calls++
		return failure
	}

	_, err = mergeWorktreeLifecycle(projectRoot, taskID, agentID, nil, opts)
	if !errors.Is(err, failure) {
		t.Fatalf("merge lost the returned post-CAS error: %v", err)
	}
	requireLifecycleError(t, err, models.LifecycleStateChanged, "requery", "unknown")
	afterHEAD := testhelpers.MustGit(t, projectRoot, "rev-parse", "integration")
	if afterHEAD == beforeHEAD {
		t.Fatal("failure did not occur after integration ref movement")
	}
	task, err = bb.GetTask(taskID)
	if err != nil {
		t.Fatal(err)
	}
	if task.Status != models.TaskStatusApproved || task.Lifecycle == nil ||
		task.Lifecycle.Preparation == nil || task.Lifecycle.Preparation.RequestID != opts.RequestID ||
		len(task.Lifecycle.Receipts) != 0 {
		t.Fatalf("uncertain merge lost its preparation or claimed completion: %+v", task)
	}
	beforeRetry := ownershipStateBytes(t, statePath)
	for _, requestID := range []string{opts.RequestID, "fresh-inspection"} {
		retry := LifecycleRequestOptions{RequestID: requestID, ExpectedTransition: models.TaskTransitionID(task)}
		_, err := mergeWorktreeLifecycle(projectRoot, taskID, agentID, nil, retry)
		requireLifecycleError(t, err, models.LifecycleStateChanged, "requery", "unknown")
	}
	if calls != 1 || testhelpers.MustGit(t, projectRoot, "rev-parse", "integration") != afterHEAD ||
		!bytes.Equal(beforeRetry, ownershipStateBytes(t, statePath)) {
		t.Fatal("uncertain merge retry repeated effects or changed persistent state")
	}
}

func TestMergeWorktree_RetainsPostMergeArtifactValidationBackstop(t *testing.T) {
	scenario := setupArtifactGuardMergeScenario(t, artifactGuardMergeOptions{
		taskID:      "post-merge-backstop",
		artifactRef: "specs/preserved.md",
		mutateTask: func(t *testing.T, wtDir, artifactRef string) {
			t.Helper()
			taskFile := filepath.Join(wtDir, "task-change.txt")
			if err := os.WriteFile(taskFile, []byte("task\n"), 0644); err != nil {
				t.Fatalf("Failed to write task file: %v", err)
			}
			testhelpers.MustGit(t, wtDir, "add", "task-change.txt")
		},
		configureState: func(state *models.State, taskID, artifactRef string) {
			state.Tasks = append(state.Tasks, protectedRefTask("initial-owner", "arch_ref", artifactRef))
		},
	})

	artifactGuardPostUpdateTestHook = func() error {
		currentHEAD := testhelpers.MustGit(t, scenario.projectRoot, "rev-parse", "integration")
		if currentHEAD == scenario.preMergeHEAD {
			t.Fatalf("post-update hook ran before integration ref update: HEAD = %s", currentHEAD)
		}
		state := readStateForTest(t, scenario.stateFile)
		state.Tasks = append(state.Tasks, protectedRefTask("late-owner", "arch_ref", "specs/late-missing.md"))
		testhelpers.WriteInitialState(t, scenario.stateFile, state)
		return nil
	}
	defer func() { artifactGuardPostUpdateTestHook = nil }()

	_, err := MergeWorktree(scenario.projectRoot, scenario.taskID, scenario.reviewerID)
	if err == nil {
		t.Fatal("MergeWorktree() error = nil, want post-merge artifact validation failure")
	}
	var intErr *IntegrationFailedError
	if !errors.As(err, &intErr) {
		t.Fatalf("MergeWorktree() error = %T %v, want *IntegrationFailedError", err, err)
	}
	if intErr.Reason != IntegrationReasonStateInvalid {
		t.Fatalf("Reason = %q, want %q", intErr.Reason, IntegrationReasonStateInvalid)
	}
	assertIntegrationHead(t, scenario.projectRoot, scenario.preMergeHEAD)
	afterState := readStateForTest(t, scenario.stateFile)
	task := afterState.FindTask(scenario.taskID)
	if task == nil {
		t.Fatal("Task not found after failed merge")
	}
	if task.Status != models.TaskStatusIntegrationFailed {
		t.Fatalf("Task status = %v, want INTEGRATION_FAILED", task.Status)
	}
	detail, _ := latestIntegrationFailureDiagnostic(t, task)["detail"].(string)
	if !strings.Contains(detail, "specs/late-missing.md") || !strings.Contains(detail, "late-owner") {
		t.Fatalf("diagnostic detail = %q, want late missing artifact detail", detail)
	}
}

type artifactGuardMergeOptions struct {
	taskID         string
	artifactRef    string
	trueMerge      bool
	mutateTask     func(t *testing.T, wtDir, artifactRef string)
	configureState func(state *models.State, taskID, artifactRef string)
}

type artifactGuardMergeScenario struct {
	projectRoot  string
	stateFile    string
	taskID       string
	reviewerID   string
	artifactRef  string
	preMergeHEAD string
}

func setupArtifactGuardMergeScenario(t *testing.T, opts artifactGuardMergeOptions) artifactGuardMergeScenario {
	t.Helper()
	if opts.mutateTask == nil {
		opts.mutateTask = func(t *testing.T, wtDir, artifactRef string) {
			t.Helper()
			testhelpers.MustGit(t, wtDir, "rm", artifactRef)
		}
	}
	reviewerID := "code-reviewer-1"
	coderID := "coder-1"
	tmpDir := t.TempDir()

	testhelpers.SetupTestGitRepo(t, tmpDir)
	stateFile, _ := testhelpers.SetupLizaDir(t, tmpDir)
	testhelpers.MustGit(t, tmpDir, "checkout", "integration")
	artifactPath := filepath.Join(tmpDir, opts.artifactRef)
	if err := os.MkdirAll(filepath.Dir(artifactPath), 0755); err != nil {
		t.Fatalf("Failed to create artifact directory: %v", err)
	}
	if err := os.WriteFile(artifactPath, []byte("# Protected\n"), 0644); err != nil {
		t.Fatalf("Failed to write artifact: %v", err)
	}
	testhelpers.MustGit(t, tmpDir, "add", opts.artifactRef)
	testhelpers.MustGit(t, tmpDir, "commit", "-m", "Add protected artifact")
	baseCommit := testhelpers.MustGit(t, tmpDir, "rev-parse", "integration")

	wtDir := filepath.Join(tmpDir, ".worktrees", opts.taskID)
	testhelpers.MustGit(t, tmpDir, "worktree", "add", wtDir, "integration", "-b", "task/"+opts.taskID)
	opts.mutateTask(t, wtDir, opts.artifactRef)
	testhelpers.MustGit(t, wtDir, "commit", "-m", "Change task candidate")
	reviewCommit := testhelpers.MustGit(t, wtDir, "rev-parse", "HEAD")

	preMergeHEAD := baseCommit
	if opts.trueMerge {
		testhelpers.MustGit(t, tmpDir, "checkout", "integration")
		competingFile := "competing-" + opts.taskID + ".txt"
		if err := os.WriteFile(filepath.Join(tmpDir, competingFile), []byte("competing\n"), 0644); err != nil {
			t.Fatalf("Failed to write competing file: %v", err)
		}
		testhelpers.MustGit(t, tmpDir, "add", competingFile)
		testhelpers.MustGit(t, tmpDir, "commit", "-m", "Advance integration")
		preMergeHEAD = testhelpers.MustGit(t, tmpDir, "rev-parse", "integration")
	}
	testhelpers.MustGit(t, tmpDir, "checkout", "main")

	now := time.Now().UTC()
	worktreePath := path.Join(".worktrees", opts.taskID)
	approvedBy := reviewerID
	state := testhelpers.CreateValidState()
	state.Config.IntegrationBranch = "integration"
	state.Goal.SpecRef = "README.md"
	state.Tasks = []models.Task{
		{
			ID:           opts.taskID,
			Description:  "Artifact guard candidate",
			Status:       models.TaskStatusApproved,
			Priority:     1,
			Created:      now,
			SpecRef:      "README.md",
			DoneWhen:     "Candidate checked",
			Scope:        "artifact guard",
			RolePair:     "coding-pair",
			Worktree:     &worktreePath,
			AssignedTo:   &coderID,
			BaseCommit:   &baseCommit,
			ReviewCommit: &reviewCommit,
			ApprovedBy:   &approvedBy,
			History:      []models.TaskHistoryEntry{},
		},
	}
	if opts.configureState != nil {
		opts.configureState(state, opts.taskID, opts.artifactRef)
	}
	testhelpers.WriteInitialState(t, stateFile, state)

	return artifactGuardMergeScenario{
		projectRoot:  tmpDir,
		stateFile:    stateFile,
		taskID:       opts.taskID,
		reviewerID:   reviewerID,
		artifactRef:  opts.artifactRef,
		preMergeHEAD: preMergeHEAD,
	}
}

func protectedRefTask(taskID, field, artifactRef string) models.Task {
	task := models.Task{
		ID:          taskID,
		Description: "Protect artifact",
		Status:      models.TaskStatusDraftCodingPlan,
		Priority:    1,
		Created:     time.Now().UTC(),
		SpecRef:     "README.md",
		DoneWhen:    "Protect",
		Scope:       "artifact",
		RolePair:    "code-planning-pair",
	}
	setProtectedRef(&task, field, artifactRef)
	return task
}

func protectedOutputRefTask(taskID, field, artifactRef string) models.Task {
	task := protectedRefTask(taskID, "", "")
	entry := models.OutputEntry{
		Desc:     "Child",
		DoneWhen: "Done",
		Scope:    "Scope",
		SpecRef:  "README.md",
	}
	switch field {
	case "output[0].spec_ref":
		entry.SpecRef = artifactRef
	case "output[0].epic_ref":
		entry.EpicRef = artifactRef
	case "output[0].plan_ref":
		entry.PlanRef = artifactRef
	case "output[0].arch_ref":
		entry.ArchRef = artifactRef
	}
	task.Output = []models.OutputEntry{entry}
	return task
}

func setProtectedRef(task *models.Task, field, artifactRef string) {
	switch field {
	case "spec_ref":
		task.SpecRef = artifactRef
	case "epic_ref":
		task.EpicRef = artifactRef
	case "plan_ref":
		task.PlanRef = artifactRef
	case "arch_ref":
		task.ArchRef = artifactRef
	}
}

func assertCandidateArtifactError(t *testing.T, err error, path, field, taskID string) {
	t.Helper()
	var candidateErr *statevalidate.CandidateArtifactRefError
	if !errors.As(err, &candidateErr) {
		t.Fatalf("error does not preserve *CandidateArtifactRefError: %T %v", err, err)
	}
	for _, want := range []string{path, field} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want %q", err.Error(), want)
		}
	}
	if taskID != "" && !strings.Contains(err.Error(), taskID) {
		t.Fatalf("error = %q, want task owner %q", err.Error(), taskID)
	}
}

func assertInvalidCandidateArtifactError(t *testing.T, err error, value, field, taskID string) {
	t.Helper()
	var candidateErr *statevalidate.CandidateArtifactRefError
	if !errors.As(err, &candidateErr) {
		t.Fatalf("error does not preserve *CandidateArtifactRefError: %T %v", err, err)
	}
	if candidateErr.Value != value {
		t.Fatalf("CandidateArtifactRefError.Value = %q, want %q", candidateErr.Value, value)
	}
	for _, want := range []string{value, "empty_ref_path", field} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want %q", err.Error(), want)
		}
	}
	if taskID != "" && !strings.Contains(err.Error(), taskID) {
		t.Fatalf("error = %q, want task owner %q", err.Error(), taskID)
	}
}

func assertIntegrationHead(t *testing.T, projectRoot, want string) {
	t.Helper()
	got := testhelpers.MustGit(t, projectRoot, "rev-parse", "integration")
	if got != want {
		t.Fatalf("integration HEAD = %s, want %s", got, want)
	}
}

type sequenceStateReader struct {
	states []*models.State
	errs   []error
	calls  int
}

func (r *sequenceStateReader) read() (*models.State, error) {
	index := r.calls
	r.calls++
	if index < len(r.errs) && r.errs[index] != nil {
		return nil, r.errs[index]
	}
	if index >= len(r.states) {
		return nil, fmt.Errorf("unexpected state read %d", index+1)
	}
	return r.states[index], nil
}

type recordingCandidateLookup struct {
	entries map[string]candidateLookupEntry
	lookups []string
}

type candidateLookupEntry struct {
	mode    string
	present bool
	err     error
}

func (l *recordingCandidateLookup) TreePathMode(treeish, path string) (string, bool, error) {
	l.lookups = append(l.lookups, treeish+":"+path)
	if l.entries == nil {
		return "", false, nil
	}
	entry := l.entries[path]
	return entry.mode, entry.present, entry.err
}

func TestMergeWorktree_RollbackSyncsRenamedFiles(t *testing.T) {
	// Serial: MergeWorktree fires the post-merge index refresh through the
	// package-level startIndexRefresh hook, which recordIndexRefreshes
	// overrides. Run concurrently with any other MergeWorktree test, a
	// foreign launch lands in the recorder and breaks the "want none"
	// assertion below.
	taskID := "merge-rename-rollback"
	agentID := "coder-1"
	tmpDir, stateFile := setupMergeTestRepo(t, taskID, agentID)

	// Rename the file in the worktree and commit.
	wtDir := filepath.Join(tmpDir, ".worktrees", taskID)
	testhelpers.MustGit(t, wtDir, "mv", "test-"+taskID+".txt", "renamed-"+taskID+".txt")
	testhelpers.MustGit(t, wtDir, "commit", "-m", "Rename test file")

	// Update review_commit in state.
	newSHA := testhelpers.MustGit(t, wtDir, "rev-parse", "HEAD")
	bb := db.New(stateFile)
	if err := bb.Modify(func(s *models.State) error {
		task := s.FindTask(taskID)
		task.ReviewCommit = &newSHA
		return nil
	}); err != nil {
		t.Fatalf("Failed to update review_commit: %v", err)
	}

	// Create a failing integration test script to trigger rollback.
	scriptsDir := filepath.Join(tmpDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0755); err != nil {
		t.Fatalf("Failed to create scripts dir: %v", err)
	}
	if err := os.WriteFile(
		filepath.Join(scriptsDir, "integration-test.sh"),
		[]byte("#!/bin/sh\nexit 1\n"),
		0755,
	); err != nil {
		t.Fatalf("Failed to write test script: %v", err)
	}

	launches := recordIndexRefreshes(t, nil)
	_, err := MergeWorktree(tmpDir, taskID, agentID)
	var intErr *IntegrationFailedError
	if !errors.As(err, &intErr) {
		t.Fatalf("Expected *IntegrationFailedError, got %T: %v", err, err)
	}
	if len(*launches) != 0 {
		t.Errorf("index refresh launches after rollback = %+v, want none", *launches)
	}

	// After rollback: old path must be restored (absent in toCommit=preMerge means
	// the file existed before the rename), new path must be gone.
	// But wait — the original file (test-<taskID>.txt) was created in the worktree,
	// not on integration. Before merge, it didn't exist in the main working tree.
	// So after rollback, NEITHER file should exist.
	oldPath := filepath.Join(tmpDir, "test-"+taskID+".txt")
	if _, statErr := os.Stat(oldPath); !os.IsNotExist(statErr) {
		t.Errorf("Original file should not exist in working tree after rollback (it was worktree-only), Stat: %v", statErr)
	}
	newPath := filepath.Join(tmpDir, "renamed-"+taskID+".txt")
	if _, statErr := os.Stat(newPath); !os.IsNotExist(statErr) {
		t.Errorf("Renamed file should not exist in working tree after rollback, Stat: %v", statErr)
	}

	// State should be INTEGRATION_FAILED.
	state := readStateForTest(t, stateFile)
	task := state.FindTask(taskID)
	if task.Status != models.TaskStatusIntegrationFailed {
		t.Errorf("Task status = %v, want INTEGRATION_FAILED", task.Status)
	}
}

func TestMergeWorktree_CodingPlanApproved(t *testing.T) {
	t.Parallel()
	taskID := "merge-plan-ok"
	agentID := "code-plan-reviewer-1"
	tmpDir := t.TempDir()

	testhelpers.SetupTestGitRepo(t, tmpDir)
	stateFile, _ := testhelpers.SetupLizaDir(t, tmpDir)

	// Create integration branch
	cmd := exec.Command("git", "-C", tmpDir, "checkout", "-b", "integration")
	output, err := cmd.CombinedOutput()
	if err != nil && !strings.Contains(string(output), "already exists") {
		t.Fatalf("Failed to create integration branch: %v\nOutput: %s", err, output)
	}

	now := time.Now().UTC()
	initialState := testhelpers.CreateValidState()
	initialState.Config.IntegrationBranch = "integration"
	initialState.Goal.SpecRef = "README.md"

	// Create worktree
	wtDir := filepath.Join(tmpDir, ".worktrees", taskID)
	if err := os.MkdirAll(filepath.Dir(wtDir), 0755); err != nil {
		t.Fatalf("Failed to create worktrees directory: %v", err)
	}
	cmd = exec.Command("git", "-C", tmpDir, "worktree", "add", wtDir, "integration", "-b", "task/"+taskID)
	if err := cmd.Run(); err != nil {
		t.Fatalf("Failed to create worktree: %v", err)
	}

	// Make a commit in the worktree
	testFile := filepath.Join(wtDir, "plan-"+taskID+".md")
	if err := os.WriteFile(testFile, []byte("# Plan\n"), 0644); err != nil {
		t.Fatalf("Failed to write plan file: %v", err)
	}
	cmd = exec.Command("git", "-C", wtDir, "add", ".")
	if err := cmd.Run(); err != nil {
		t.Fatalf("Failed to git add: %v", err)
	}
	cmd = exec.Command("git", "-C", wtDir, "commit", "-m", "Plan for "+taskID)
	if err := cmd.Run(); err != nil {
		t.Fatalf("Failed to git commit: %v", err)
	}

	// Get worktree HEAD SHA
	cmd = exec.Command("git", "-C", wtDir, "rev-parse", "HEAD")
	shaOutput, err := cmd.Output()
	if err != nil {
		t.Fatalf("Failed to get commit SHA: %v", err)
	}
	wtCommit := strings.TrimSpace(string(shaOutput))

	worktreePath := path.Join(".worktrees", taskID)
	baseCommit := "base123"
	approvedBy := agentID
	task := models.Task{
		ID:           taskID,
		Description:  "Plan task",
		Status:       models.TaskStatusCodingPlanApproved,
		Priority:     1,
		Created:      now,
		SpecRef:      "README.md",
		DoneWhen:     "Plan approved",
		Scope:        "auth",
		RolePair:     "code-planning-pair",
		Worktree:     &worktreePath,
		AssignedTo:   testhelpers.StringPtr("code-planner-1"),
		BaseCommit:   &baseCommit,
		ReviewCommit: &wtCommit,
		ApprovedBy:   &approvedBy,
		History:      []models.TaskHistoryEntry{},
	}

	initialState.Tasks = append(initialState.Tasks, task)
	testhelpers.WriteInitialState(t, stateFile, initialState)

	result, err := MergeWorktree(tmpDir, taskID, agentID)
	if err != nil {
		t.Fatalf("MergeWorktree() unexpected error: %v", err)
	}

	if result.TaskID != taskID {
		t.Errorf("TaskID = %q, want %q", result.TaskID, taskID)
	}
	if result.MergeCommit == "" {
		t.Error("MergeCommit should not be empty")
	}

	// Verify state updated to MERGED
	state := readStateForTest(t, stateFile)
	mergedTask := state.FindTask(taskID)
	if mergedTask == nil {
		t.Fatal("Task not found in state")
	}
	if mergedTask.Status != models.TaskStatusMerged {
		t.Errorf("Task status = %v, want MERGED", mergedTask.Status)
	}
	if mergedTask.Worktree != nil {
		t.Errorf("Worktree should be nil after merge, got %v", *mergedTask.Worktree)
	}
}

func TestMergeWorktree_PipelineCodingPairApproved(t *testing.T) {
	t.Parallel()
	taskID := "merge-pipeline-ok"
	agentID := "code-reviewer-1"

	// Use setupPipelineTest to get a project with frozen pipeline config
	tmpDir, stateFile := setupPipelineTest(t)

	// Create integration branch
	cmd := exec.Command("git", "-C", tmpDir, "checkout", "-b", "integration")
	output, err := cmd.CombinedOutput()
	if err != nil && !strings.Contains(string(output), "already exists") {
		t.Fatalf("Failed to create integration branch: %v\nOutput: %s", err, output)
	}

	now := time.Now().UTC()
	initialState := testhelpers.CreateValidState()
	initialState.Config.IntegrationBranch = "integration"
	initialState.Goal.SpecRef = "README.md"

	// Create worktree
	wtDir := filepath.Join(tmpDir, ".worktrees", taskID)
	if err := os.MkdirAll(filepath.Dir(wtDir), 0755); err != nil {
		t.Fatalf("Failed to create worktrees directory: %v", err)
	}
	cmd = exec.Command("git", "-C", tmpDir, "worktree", "add", wtDir, "integration", "-b", "task/"+taskID)
	if err := cmd.Run(); err != nil {
		t.Fatalf("Failed to create worktree: %v", err)
	}

	// Make a commit in the worktree
	testFile := filepath.Join(wtDir, "code-"+taskID+".go")
	if err := os.WriteFile(testFile, []byte("package main\n"), 0644); err != nil {
		t.Fatalf("Failed to write code file: %v", err)
	}
	cmd = exec.Command("git", "-C", wtDir, "add", ".")
	if err := cmd.Run(); err != nil {
		t.Fatalf("Failed to git add: %v", err)
	}
	cmd = exec.Command("git", "-C", wtDir, "commit", "-m", "Code for "+taskID)
	if err := cmd.Run(); err != nil {
		t.Fatalf("Failed to git commit: %v", err)
	}

	// Get worktree HEAD SHA
	cmd = exec.Command("git", "-C", wtDir, "rev-parse", "HEAD")
	shaOutput, err := cmd.Output()
	if err != nil {
		t.Fatalf("Failed to get commit SHA: %v", err)
	}
	wtCommit := strings.TrimSpace(string(shaOutput))

	worktreePath := path.Join(".worktrees", taskID)
	baseCommit := "base123"
	approvedBy := agentID
	task := models.Task{
		ID:           taskID,
		Description:  "Pipeline coding task",
		Status:       "CODE_APPROVED", // Pipeline-resolved approved status
		Priority:     1,
		Created:      now,
		SpecRef:      "README.md",
		DoneWhen:     "Code approved",
		Scope:        "auth",
		RolePair:     "coding-pair",
		Worktree:     &worktreePath,
		AssignedTo:   testhelpers.StringPtr("coder-1"),
		BaseCommit:   &baseCommit,
		ReviewCommit: &wtCommit,
		ApprovedBy:   &approvedBy,
		History:      []models.TaskHistoryEntry{},
	}

	initialState.Tasks = append(initialState.Tasks, task)
	testhelpers.WriteInitialState(t, stateFile, initialState)

	result, err := MergeWorktree(tmpDir, taskID, agentID)
	if err != nil {
		t.Fatalf("MergeWorktree() unexpected error: %v", err)
	}

	if result.TaskID != taskID {
		t.Errorf("TaskID = %q, want %q", result.TaskID, taskID)
	}
	if result.MergeCommit == "" {
		t.Error("MergeCommit should not be empty")
	}

	// Verify state updated to MERGED
	state := readStateForTest(t, stateFile)
	mergedTask := state.FindTask(taskID)
	if mergedTask == nil {
		t.Fatal("Task not found in state")
	}
	if mergedTask.Status != models.TaskStatusMerged {
		t.Errorf("Task status = %v, want MERGED", mergedTask.Status)
	}
	if mergedTask.Worktree != nil {
		t.Errorf("Worktree should be nil after merge, got %v", *mergedTask.Worktree)
	}
}

func TestMergeWorktree_MergeConflict(t *testing.T) {
	// Serial: same shared startIndexRefresh/recordIndexRefreshes hazard as
	// TestMergeWorktree_RollbackSyncsRenamedFiles.
	taskID := "merge-conflict"
	agentID := "coder-1"
	tmpDir, stateFile := setupMergeTestRepo(t, taskID, agentID)

	// Create a conflicting commit on integration branch
	cmd := exec.Command("git", "-C", tmpDir, "checkout", "integration")
	if err := cmd.Run(); err != nil {
		t.Fatalf("Failed to checkout integration: %v", err)
	}

	conflictFile := filepath.Join(tmpDir, "test-"+taskID+".txt")
	if err := os.WriteFile(conflictFile, []byte("conflicting content"), 0644); err != nil {
		t.Fatalf("Failed to write conflict file: %v", err)
	}

	cmd = exec.Command("git", "-C", tmpDir, "add", ".")
	if err := cmd.Run(); err != nil {
		t.Fatalf("Failed to git add: %v", err)
	}

	cmd = exec.Command("git", "-C", tmpDir, "commit", "-m", "Conflicting commit")
	if err := cmd.Run(); err != nil {
		t.Fatalf("Failed to commit: %v", err)
	}

	// Attempt merge — should fail with IntegrationFailedError
	launches := recordIndexRefreshes(t, nil)
	_, err := MergeWorktree(tmpDir, taskID, agentID)
	if err == nil {
		t.Fatal("Expected error for merge conflict, got nil")
	}

	var intErr *IntegrationFailedError
	if !errors.As(err, &intErr) {
		t.Fatalf("Expected *IntegrationFailedError, got %T: %v", err, err)
	}

	if intErr.Reason != IntegrationReasonMergeConflict {
		t.Errorf("Reason = %q, want %q", intErr.Reason, IntegrationReasonMergeConflict)
	}
	if intErr.RollbackError != nil {
		t.Errorf("RollbackError should be nil for merge conflicts, got %v", intErr.RollbackError)
	}
	if len(*launches) != 0 {
		t.Errorf("index refresh launches after a conflict = %+v, want none", *launches)
	}

	// Verify state updated to INTEGRATION_FAILED
	state := readStateForTest(t, stateFile)
	task := state.FindTask(taskID)
	if task == nil {
		t.Fatal("Task not found in state")
	}
	if task.Status != models.TaskStatusIntegrationFailed {
		t.Errorf("Task status = %v, want INTEGRATION_FAILED", task.Status)
	}
	if len(task.FailedBy) != 0 {
		t.Errorf("FailedBy = %v after a merge conflict, want empty", task.FailedBy)
	}
	if !hasHandoffTriggerForTest(task.HandoffEvents, models.HandoffTriggerSubmission) {
		t.Fatalf("INTEGRATION_FAILED task missing submission handoff event; handoff_events = %+v", task.HandoffEvents)
	}
	diagnostic := latestIntegrationFailureDiagnostic(t, task)
	if diagnostic["reason"] != string(IntegrationReasonMergeConflict) {
		t.Errorf("diagnostic reason = %v, want %q", diagnostic["reason"], IntegrationReasonMergeConflict)
	}
	if diagnostic["operation"] != "wt-merge" {
		t.Errorf("diagnostic operation = %v, want wt-merge", diagnostic["operation"])
	}
	if diagnostic["recovery_hint"] == "" {
		t.Error("diagnostic recovery_hint is empty")
	}
}

// Issue 234: only a failure of the integrated change counts against its agents.
// A conflict adds no name and never blocks, even on a task that already has two
// (unblocked, or from an older state); a counted second failure still blocks.
func TestMarkIntegrationFailed_CountsOnlyFailuresOfTheChange(t *testing.T) {
	t.Parallel()
	const taskID, coderID, reviewerID = "task-count", "coder-1", "code-reviewer-1"
	for _, tt := range []struct {
		name        string
		reason      IntegrationReason
		prior       []string
		wantStatus  models.TaskStatus
		wantFailed  []string
		wantBlocked bool
	}{
		{"conflict, one prior", IntegrationReasonMergeConflict, []string{"coder-2"}, models.TaskStatusIntegrationFailed, []string{"coder-2"}, false},
		{"conflict, two prior", IntegrationReasonMergeConflict, []string{"coder-2", "coder-3"}, models.TaskStatusIntegrationFailed, []string{"coder-2", "coder-3"}, false},
		{"tests failed, none prior", IntegrationReasonTestsFailed, nil, models.TaskStatusIntegrationFailed, []string{reviewerID}, false},
		{"tests failed, one prior", IntegrationReasonTestsFailed, []string{"coder-2"}, models.TaskStatusBlocked, []string{"coder-2", reviewerID}, true},
		{"HEAD mismatch, one prior", IntegrationReasonHEADMismatch, []string{"coder-2"}, models.TaskStatusBlocked, []string{"coder-2", reviewerID}, true},
		{"state invalid, one prior", IntegrationReasonStateInvalid, []string{"coder-2"}, models.TaskStatusBlocked, []string{"coder-2", reviewerID}, true},
		{"tests failed, same agent", IntegrationReasonTestsFailed, []string{reviewerID}, models.TaskStatusIntegrationFailed, []string{reviewerID}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tmpDir, stateFile := setupPipelineTest(t)
			now := time.Now().UTC()
			expired := now.Add(-10 * time.Minute)
			task := testhelpers.BuildTaskByStatus(taskID, models.TaskStatusApproved, now)
			task.AssignedTo, task.LeaseExpires = testhelpers.StringPtr(coderID), &expired
			task.FailedBy = slices.Clone(tt.prior)
			state := testhelpers.CreateValidState()
			state.Tasks = []models.Task{task}
			testhelpers.WriteInitialState(t, stateFile, state)
			pb, err := loadPipelineBundle(tmpDir)
			testhelpers.AssertNoError(t, err)

			testhelpers.AssertNoError(t, markIntegrationFailed(db.New(stateFile), taskID, reviewerID, tt.reason, "", pb))

			got := readStateForTest(t, stateFile).FindTask(taskID)
			if got.Status != tt.wantStatus || !slices.Equal(got.FailedBy, tt.wantFailed) {
				t.Errorf("status %s, failed_by %v; want %s, %v", got.Status, got.FailedBy, tt.wantStatus, tt.wantFailed)
			}
			if (got.BlockedReason != nil) != tt.wantBlocked {
				t.Errorf("BlockedReason = %q, want blocked %v", optionalValue(got.BlockedReason), tt.wantBlocked)
			}
			// An unblocked failure leaves the doer its task, under a fresh lease.
			kept := got.AssignedTo != nil && *got.AssignedTo == coderID && got.LeaseExpires != nil && got.LeaseExpires.After(now)
			if kept == tt.wantBlocked {
				t.Errorf("doer kept its task = %v, want %v", kept, !tt.wantBlocked)
			}
		})
	}
}

func TestMergeWorktree_IntegrationTestFailure(t *testing.T) {
	t.Parallel()
	taskID := "merge-testfail"
	agentID := "coder-1"
	tmpDir, stateFile := setupMergeTestRepo(t, taskID, agentID)
	advanceApprovedTaskWithFiles(t, tmpDir, stateFile, taskID, map[string]string{
		"package.json": `{"name":"failed-scaffold"}`,
	})

	// Create a failing integration test script
	scriptsDir := filepath.Join(tmpDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0755); err != nil {
		t.Fatalf("Failed to create scripts dir: %v", err)
	}
	script := filepath.Join(scriptsDir, "integration-test.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho 'FAIL: TestSomething'\nexit 1\n"), 0755); err != nil {
		t.Fatalf("Failed to write test script: %v", err)
	}

	// Attempt merge — should fail with IntegrationFailedError after test failure
	_, err := MergeWorktree(tmpDir, taskID, agentID)
	if err == nil {
		t.Fatal("Expected error for test failure, got nil")
	}

	var intErr *IntegrationFailedError
	if !errors.As(err, &intErr) {
		t.Fatalf("Expected *IntegrationFailedError, got %T: %v", err, err)
	}

	// Verify reason constant
	if intErr.Reason != IntegrationReasonTestsFailed {
		t.Errorf("Reason = %q, want %q", intErr.Reason, IntegrationReasonTestsFailed)
	}

	// Verify test output captured
	if intErr.TestOutput == "" {
		t.Error("TestOutput should be non-empty when tests fail")
	}
	if !strings.Contains(intErr.TestOutput, "FAIL: TestSomething") {
		t.Errorf("TestOutput = %q, want to contain 'FAIL: TestSomething'", intErr.TestOutput)
	}

	// Verify rollback succeeded (RollbackError should be nil)
	if intErr.RollbackError != nil {
		t.Errorf("RollbackError should be nil when rollback succeeds, got %v", intErr.RollbackError)
	}

	// Verify state updated to INTEGRATION_FAILED
	state := readStateForTest(t, stateFile)
	task := state.FindTask(taskID)
	if task == nil {
		t.Fatal("Task not found in state")
	}
	if task.Status != models.TaskStatusIntegrationFailed {
		t.Errorf("Task status = %v, want INTEGRATION_FAILED", task.Status)
	}
	if state.Config.PostWorktreeCmd != nil {
		t.Fatal("failed merge activated detected setup command")
	}

	// Verify integration branch was rolled back (should not contain the merge)
	cmd := exec.Command("git", "-C", tmpDir, "checkout", "integration")
	if err := cmd.Run(); err != nil {
		t.Fatalf("Failed to checkout integration: %v", err)
	}
	cmd = exec.Command("git", "-C", tmpDir, "log", "--oneline")
	logOutput, err := cmd.Output()
	if err != nil {
		t.Fatalf("Failed to get git log: %v", err)
	}
	if strings.Contains(string(logOutput), "Test commit for "+taskID) {
		t.Error("Integration branch should have been rolled back, but still contains the merged commit")
	}
}

func TestMergeWorktree_IntegrationFailurePersistsDiagnostic(t *testing.T) {
	taskID := "merge-diagnostic"
	agentID := "coder-1"
	tmpDir, stateFile := setupMergeTestRepo(t, taskID, agentID)

	const (
		secretValue       = "abcd1234efgh5678"
		overlappingSecret = "1234efgh"
		partiallyRedacted = "abcd***5678"
	)
	t.Setenv("LIZA_TEST_API_KEY", secretValue)
	t.Setenv("LIZA_TEST_TOKEN", overlappingSecret)

	scriptsDir := filepath.Join(tmpDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0755); err != nil {
		t.Fatalf("Failed to create scripts dir: %v", err)
	}
	script := filepath.Join(scriptsDir, "integration-test.sh")
	scriptBody := "#!/bin/sh\n" +
		"echo \"FAIL: DiagnosticEvidence $LIZA_TEST_API_KEY $LIZA_TEST_TOKEN\"\n" +
		"head -c 5000 /dev/zero | tr '\\000' 'x'\n" +
		"echo \"FAIL: TailEvidence\"\n" +
		"exit 1\n"
	if err := os.WriteFile(script, []byte(scriptBody), 0755); err != nil {
		t.Fatalf("Failed to write test script: %v", err)
	}

	_, err := MergeWorktree(tmpDir, taskID, agentID)
	if err == nil {
		t.Fatal("Expected error for test failure, got nil")
	}

	var intErr *IntegrationFailedError
	if !errors.As(err, &intErr) {
		t.Fatalf("Expected *IntegrationFailedError, got %T: %v", err, err)
	}

	state := readStateForTest(t, stateFile)
	task := state.FindTask(taskID)
	if task == nil {
		t.Fatal("Task not found in state")
	}
	if task.Status != models.TaskStatusIntegrationFailed {
		t.Fatalf("Task status = %v, want INTEGRATION_FAILED", task.Status)
	}

	diagnostic := latestIntegrationFailureDiagnostic(t, task)
	if diagnostic["reason"] != string(IntegrationReasonTestsFailed) {
		t.Errorf("diagnostic reason = %v, want %q", diagnostic["reason"], IntegrationReasonTestsFailed)
	}
	if _, ok := diagnostic["test_output"]; ok {
		t.Errorf("diagnostic should not persist raw test_output; got %v", diagnostic["test_output"])
	}
	testOutputExcerpt, _ := diagnostic["test_output_excerpt"].(string)
	if !strings.Contains(testOutputExcerpt, "FAIL: DiagnosticEvidence") {
		t.Errorf("diagnostic test_output_excerpt = %q, want failing test evidence", testOutputExcerpt)
	}
	if !strings.Contains(testOutputExcerpt, "FAIL: TailEvidence") {
		t.Errorf("diagnostic test_output_excerpt = %q, want the failure printed last", testOutputExcerpt)
	}
	if strings.Contains(testOutputExcerpt, secretValue) {
		t.Error("diagnostic test_output_excerpt should redact environment-derived secrets")
	}
	if strings.Contains(testOutputExcerpt, overlappingSecret) {
		t.Error("diagnostic test_output_excerpt should redact overlapping environment-derived secrets")
	}
	if strings.Contains(testOutputExcerpt, partiallyRedacted) {
		t.Error("diagnostic test_output_excerpt should not leak partially redacted overlapping secrets")
	}
	if len([]byte(testOutputExcerpt)) > maxIntegrationDiagnosticOutputExcerptBytes {
		t.Errorf("diagnostic test_output_excerpt bytes = %d, want <= %d", len([]byte(testOutputExcerpt)), maxIntegrationDiagnosticOutputExcerptBytes)
	}
	if diagnostic["output_truncated"] != true {
		t.Errorf("diagnostic output_truncated = %v, want true", diagnostic["output_truncated"])
	}
	outputBytes, _ := diagnostic["output_bytes"].(int)
	if outputBytes <= maxIntegrationDiagnosticOutputExcerptBytes {
		t.Errorf("diagnostic output_bytes = %d, want > %d", outputBytes, maxIntegrationDiagnosticOutputExcerptBytes)
	}
	if diagnostic["failing_command"] != integrationTestCommand {
		t.Errorf("diagnostic failing_command = %v, want %q", diagnostic["failing_command"], integrationTestCommand)
	}
	recoveryHint, _ := diagnostic["recovery_hint"].(string)
	if recoveryHint == "" {
		t.Error("diagnostic recovery_hint is empty")
	}
}

func latestIntegrationFailureDiagnostic(t *testing.T, task *models.Task) map[string]any {
	t.Helper()
	for i := len(task.History) - 1; i >= 0; i-- {
		entry := task.History[i]
		if entry.Event != models.TaskEventIntegrationFailed {
			continue
		}
		diagnostic, ok := entry.Extra["diagnostic"].(map[string]any)
		if !ok {
			t.Fatalf("integration_failed history entry missing structured diagnostic; Extra = %#v", entry.Extra)
		}
		return diagnostic
	}
	t.Fatal("missing integration_failed history entry")
	return nil
}

func TestMergeWorktree_IntegrationTestTimeout(t *testing.T) {
	taskID := "merge-timeout"
	agentID := "coder-1"
	tmpDir, stateFile := setupMergeTestRepo(t, taskID, agentID)

	// Create a script that hangs forever
	scriptsDir := filepath.Join(tmpDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0755); err != nil {
		t.Fatalf("Failed to create scripts dir: %v", err)
	}
	script := filepath.Join(scriptsDir, "integration-test.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho 'starting'\nsleep 3600\n"), 0755); err != nil {
		t.Fatalf("Failed to write test script: %v", err)
	}

	// Override timeout to something short for test
	origTimeout := DefaultIntegrationTestTimeout
	DefaultIntegrationTestTimeout = 500 * time.Millisecond
	t.Cleanup(func() { DefaultIntegrationTestTimeout = origTimeout })

	_, err := MergeWorktree(tmpDir, taskID, agentID)
	if err == nil {
		t.Fatal("Expected error for timed-out test, got nil")
	}

	var intErr *IntegrationFailedError
	if !errors.As(err, &intErr) {
		t.Fatalf("Expected *IntegrationFailedError, got %T: %v", err, err)
	}

	if intErr.Reason != IntegrationReasonTestsFailed {
		t.Errorf("Reason = %q, want %q", intErr.Reason, IntegrationReasonTestsFailed)
	}

	if !strings.Contains(intErr.TestOutput, "killed after") {
		t.Errorf("TestOutput should mention timeout, got %q", intErr.TestOutput)
	}

	// Verify state updated to INTEGRATION_FAILED
	state := readStateForTest(t, stateFile)
	task := state.FindTask(taskID)
	if task == nil {
		t.Fatal("Task not found in state")
	}
	if task.Status != models.TaskStatusIntegrationFailed {
		t.Errorf("Task status = %v, want INTEGRATION_FAILED", task.Status)
	}
}

func TestMergeWorktree_CASRetryDeterministic(t *testing.T) {
	taskID := "merge-cas-retry"
	agentID := "coder-1"
	tmpDir, stateFile := setupMergeTestRepo(t, taskID, agentID)

	// Capture the task commit SHA (the approved worktree commit).
	stateBefore := readStateForTest(t, stateFile)
	taskBefore := stateBefore.FindTask(taskID)
	if taskBefore == nil || taskBefore.ReviewCommit == nil {
		t.Fatal("task/review_commit missing in test setup")
	}
	taskCommit := *taskBefore.ReviewCommit

	// Create a competing integration commit (simulates another reviewer merge)
	// but do not advance integration yet.
	testhelpers.MustGit(t, tmpDir, "checkout", "integration")
	testhelpers.MustGit(t, tmpDir, "checkout", "-b", "competing-cas")
	competingFile := filepath.Join(tmpDir, "competing-cas.txt")
	if err := os.WriteFile(competingFile, []byte("competing change\n"), 0644); err != nil {
		t.Fatalf("Failed to write competing file: %v", err)
	}
	testhelpers.MustGit(t, tmpDir, "add", "competing-cas.txt")
	testhelpers.MustGit(t, tmpDir, "commit", "-m", "Competing integration commit")
	competingSHA := testhelpers.MustGit(t, tmpDir, "rev-parse", "HEAD")
	testhelpers.MustGit(t, tmpDir, "checkout", "integration")
	testhelpers.MustGit(t, tmpDir, "branch", "-D", "competing-cas")

	hookCalls := 0
	previousHook := mergeCASRetryTestHook
	mergeCASRetryTestHook = func(attempt int, integrationRef, preMergeHEAD string) error {
		hookCalls++
		if attempt != 0 {
			return nil
		}
		// Force first attempt to use stale preMergeHEAD by advancing integration
		// immediately after preMergeHEAD is read.
		cmd := exec.Command("git", "-C", tmpDir, "update-ref", integrationRef, competingSHA, preMergeHEAD)
		output, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("failed to force CAS conflict: %w (output: %s)", err, output)
		}
		return nil
	}
	defer func() { mergeCASRetryTestHook = previousHook }()

	result, err := MergeWorktree(tmpDir, taskID, agentID)
	if err != nil {
		t.Fatalf("MergeWorktree() unexpected error: %v", err)
	}
	if hookCalls < 2 {
		t.Fatalf("expected at least 2 CAS attempts (initial + retry), got %d", hookCalls)
	}
	if result.MergeCommit == "" {
		t.Fatal("MergeCommit should not be empty")
	}

	// Verify state transitioned to MERGED.
	stateAfter := readStateForTest(t, stateFile)
	taskAfter := stateAfter.FindTask(taskID)
	if taskAfter == nil {
		t.Fatal("Task not found in state")
	}
	if taskAfter.Status != models.TaskStatusMerged {
		t.Errorf("Task status = %v, want MERGED", taskAfter.Status)
	}

	integrationHEAD := testhelpers.MustGit(t, tmpDir, "rev-parse", "integration")
	assertAncestor := func(ancestor, descendant, label string) {
		t.Helper()
		cmd := exec.Command("git", "-C", tmpDir, "merge-base", "--is-ancestor", ancestor, descendant)
		err := cmd.Run()
		if err == nil {
			return
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			t.Fatalf("%s (%s) is not an ancestor of %s", label, ancestor, descendant)
		}
		t.Fatalf("merge-base failed for %s: %v", label, err)
	}
	assertAncestor(taskCommit, integrationHEAD, "task commit")
	assertAncestor(competingSHA, integrationHEAD, "competing commit")
}

func TestMergeWorktree_SuccessWithPassingTests(t *testing.T) {
	t.Parallel()
	taskID := "merge-testpass"
	agentID := "coder-1"
	tmpDir, _ := setupMergeTestRepo(t, taskID, agentID)

	// Create a passing integration test script
	scriptsDir := filepath.Join(tmpDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0755); err != nil {
		t.Fatalf("Failed to create scripts dir: %v", err)
	}
	script := filepath.Join(scriptsDir, "integration-test.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho 'ok: all tests passed'\nexit 0\n"), 0755); err != nil {
		t.Fatalf("Failed to write test script: %v", err)
	}

	result, err := MergeWorktree(tmpDir, taskID, agentID)
	if err != nil {
		t.Fatalf("MergeWorktree() unexpected error: %v", err)
	}

	if !result.TestsRan {
		t.Error("TestsRan should be true when integration-test.sh exists")
	}
	if result.NoTestScriptFound {
		t.Error("NoTestScriptFound should be false when integration-test.sh exists")
	}
	if !strings.Contains(result.TestOutput, "all tests passed") {
		t.Errorf("TestOutput = %q, want to contain 'all tests passed'", result.TestOutput)
	}
}

func TestMergeWorktree_HEADMismatch(t *testing.T) {
	t.Parallel()
	taskID := "merge-mismatch"
	agentID := "coder-1"
	tmpDir, stateFile := setupMergeTestRepo(t, taskID, agentID)

	// Tamper with review_commit to create mismatch — use integration HEAD (valid but different)
	cmd := exec.Command("git", "-C", tmpDir, "rev-parse", "integration")
	integrationSHA, err := cmd.Output()
	if err != nil {
		t.Fatalf("Failed to get integration SHA: %v", err)
	}
	mismatchCommit := strings.TrimSpace(string(integrationSHA))

	bb := db.New(stateFile)
	if err := bb.Modify(func(s *models.State) error {
		task := s.FindTask(taskID)
		if task != nil {
			task.ReviewCommit = &mismatchCommit
		}
		return nil
	}); err != nil {
		t.Fatalf("Failed to update state: %v", err)
	}

	_, err = MergeWorktree(tmpDir, taskID, agentID)
	if err == nil {
		t.Fatal("Expected error for HEAD mismatch, got nil")
	}

	var intErr *IntegrationFailedError
	if !errors.As(err, &intErr) {
		t.Fatalf("Expected *IntegrationFailedError, got %T: %v", err, err)
	}
	if intErr.Reason != IntegrationReasonHEADMismatch {
		t.Errorf("Reason = %q, want %q", intErr.Reason, IntegrationReasonHEADMismatch)
	}

	state := readStateForTest(t, stateFile)
	task := state.FindTask(taskID)
	if task == nil {
		t.Fatal("Task not found in state")
	}
	diagnostic := latestIntegrationFailureDiagnostic(t, task)
	if diagnostic["reason"] != string(IntegrationReasonHEADMismatch) {
		t.Errorf("diagnostic reason = %v, want %q", diagnostic["reason"], IntegrationReasonHEADMismatch)
	}
	detail, _ := diagnostic["detail"].(string)
	if !strings.Contains(detail, "does not match approved commit") {
		t.Errorf("diagnostic detail = %q, want HEAD mismatch detail", detail)
	}
	recoveryHint, _ := diagnostic["recovery_hint"].(string)
	if !strings.Contains(recoveryHint, "worktree HEAD matches review_commit") {
		t.Errorf("diagnostic recovery_hint = %q, want HEAD mismatch guidance", recoveryHint)
	}
}

func TestMergeWorktree_NoTestScriptWarning(t *testing.T) {
	taskID := "merge-notestscript"
	agentID := "coder-1"
	tmpDir, stateFile := setupMergeTestRepo(t, taskID, agentID)

	var result *MergeResult
	var err error
	logOutput := captureLogOutput(t, func() {
		result, err = MergeWorktree(tmpDir, taskID, agentID)
	})
	if err != nil {
		t.Fatalf("MergeWorktree() unexpected error: %v", err)
	}

	// Verify result distinguishes "no test script found" from "tests ran"
	if result.TestsRan {
		t.Error("TestsRan should be false when integration-test.sh is missing")
	}
	if !result.NoTestScriptFound {
		t.Error("NoTestScriptFound should be true when integration-test.sh is missing")
	}
	if !strings.Contains(logOutput, "WARNING") {
		t.Fatalf("expected warning log when integration-test.sh is missing, got logs: %q", logOutput)
	}
	if !strings.Contains(logOutput, "integration test script not found") {
		t.Errorf("expected missing-script warning log, got logs: %q", logOutput)
	}

	// Verify state updated to MERGED
	state := readStateForTest(t, stateFile)
	task := state.FindTask(taskID)
	if task == nil {
		t.Fatal("Task not found in state")
	}
	if task.Status != models.TaskStatusMerged {
		t.Errorf("Task status = %v, want MERGED", task.Status)
	}

	// Verify history entry has tests_ran = false
	if len(task.History) == 0 {
		t.Fatal("Expected history entry for merge")
	}
	lastHistory := task.History[len(task.History)-1]
	if lastHistory.Event != models.TaskEventMerged {
		t.Errorf("Last history event = %q, want 'merged'", lastHistory.Event)
	}
	if lastHistory.Extra == nil {
		t.Fatal("Expected Extra map in history entry")
	}
	testsRanVal, ok := lastHistory.Extra["tests_ran"]
	if !ok {
		t.Fatal("Expected 'tests_ran' field in history Extra")
	}
	if testsRanVal != false {
		t.Errorf("tests_ran = %v, want false", testsRanVal)
	}
}

func TestMergeWorktree_TestsRanInHistory(t *testing.T) {
	t.Parallel()
	taskID := "merge-testshistory"
	agentID := "coder-1"
	tmpDir, stateFile := setupMergeTestRepo(t, taskID, agentID)

	// Create a passing integration test script
	scriptsDir := filepath.Join(tmpDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0755); err != nil {
		t.Fatalf("Failed to create scripts dir: %v", err)
	}
	script := filepath.Join(scriptsDir, "integration-test.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho 'ok: all tests passed'\nexit 0\n"), 0755); err != nil {
		t.Fatalf("Failed to write test script: %v", err)
	}

	result, err := MergeWorktree(tmpDir, taskID, agentID)
	if err != nil {
		t.Fatalf("MergeWorktree() unexpected error: %v", err)
	}

	// Verify result
	if !result.TestsRan {
		t.Error("TestsRan should be true when integration-test.sh exists and passes")
	}
	if result.NoTestScriptFound {
		t.Error("NoTestScriptFound should be false when integration-test.sh exists")
	}

	// Verify state
	state := readStateForTest(t, stateFile)
	task := state.FindTask(taskID)
	if task == nil {
		t.Fatal("Task not found in state")
	}

	// Verify history entry has tests_ran = true
	if len(task.History) == 0 {
		t.Fatal("Expected history entry for merge")
	}
	lastHistory := task.History[len(task.History)-1]
	if lastHistory.Event != models.TaskEventMerged {
		t.Errorf("Last history event = %q, want 'merged'", lastHistory.Event)
	}
	if lastHistory.Extra == nil {
		t.Fatal("Expected Extra map in history entry")
	}
	testsRanVal, ok := lastHistory.Extra["tests_ran"]
	if !ok {
		t.Fatal("Expected 'tests_ran' field in history Extra")
	}
	if testsRanVal != true {
		t.Errorf("tests_ran = %v, want true", testsRanVal)
	}
}

func TestMergeWorktree_NonNotExistStatErrorNotMisclassified(t *testing.T) {
	taskID := "merge-script-stat-error"
	agentID := "coder-1"
	tmpDir, stateFile := setupMergeTestRepo(t, taskID, agentID)

	// The stat has to fail for a reason other than absence. A regular file at
	// <projectRoot>/scripts gives ENOTDIR on POSIX, but Windows reports that
	// same layout as "path not found" — os.IsNotExist is true — and an
	// unprivileged process cannot deny itself access to a path it owns. So the
	// error is injected.
	originalStat := statIntegrationScript
	statIntegrationScript = func(string) (os.FileInfo, error) { return nil, os.ErrPermission }
	t.Cleanup(func() { statIntegrationScript = originalStat })

	var result *MergeResult
	var err error
	logOutput := captureLogOutput(t, func() {
		result, err = MergeWorktree(tmpDir, taskID, agentID)
	})
	if err != nil {
		t.Fatalf("MergeWorktree() unexpected error: %v", err)
	}

	if result.TestsRan {
		t.Error("TestsRan should be false when integration-test.sh cannot be stat'ed")
	}
	if result.NoTestScriptFound {
		t.Error("NoTestScriptFound should be false for non-not-exist stat errors")
	}
	if !strings.Contains(logOutput, "unable to stat integration test script") {
		t.Fatalf("expected stat-error warning log, got logs: %q", logOutput)
	}

	state := readStateForTest(t, stateFile)
	task := state.FindTask(taskID)
	if task == nil {
		t.Fatal("Task not found in state")
	}
	if task.Status != models.TaskStatusMerged {
		t.Errorf("Task status = %v, want MERGED", task.Status)
	}
}

// captureLogOutput redirects the process-wide standard logger; callers must
// stay serial so no parallel test logs into (or races on) the capture buffer.
func captureLogOutput(t *testing.T, fn func()) string {
	t.Helper()

	var buf bytes.Buffer
	origWriter := log.Writer()
	origFlags := log.Flags()
	origPrefix := log.Prefix()

	log.SetOutput(&buf)
	log.SetFlags(0)
	log.SetPrefix("")

	defer func() {
		log.SetOutput(origWriter)
		log.SetFlags(origFlags)
		log.SetPrefix(origPrefix)
	}()

	fn()
	return buf.String()
}

// TestMergeWorktree_MissingWorktreeWithReviewCommit tests that MergeWorktree succeeds
// when the worktree was deleted (e.g. by task recovery after Ctrl-C) but review_commit
// is still valid in git. This simulates the real scenario where:
// 1. Writer claims task → worktree created
// 2. Writer submits for review → review_commit set
// 3. Task recovery releases coder claim → Worktree=nil
// 4. Reviewer approves → task is APPROVED with Worktree=nil but valid review_commit
// 5. MergeWorktree should succeed by skipping HEAD verification
func TestMergeWorktree_MissingWorktreeWithReviewCommit(t *testing.T) {
	t.Parallel()
	taskID := "missing-wt"
	agentID := "reviewer-1"

	// Set up a repo with a worktree commit, then remove the worktree from state
	tmpDir, stateFile := setupMergeTestRepo(t, taskID, agentID)

	// Read state and clear Worktree to simulate recovery
	bb := db.New(stateFile)
	err := bb.Modify(func(s *models.State) error {
		task := s.FindTask(taskID)
		if task == nil {
			return fmt.Errorf("task not found")
		}
		task.Worktree = nil
		return nil
	})
	if err != nil {
		t.Fatalf("Failed to clear worktree: %v", err)
	}

	// MergeWorktree should succeed despite missing worktree
	result, err := MergeWorktree(tmpDir, taskID, agentID)
	if err != nil {
		t.Fatalf("MergeWorktree() with missing worktree: unexpected error: %v", err)
	}

	if result.TaskID != taskID {
		t.Errorf("TaskID = %q, want %q", result.TaskID, taskID)
	}
	if result.MergeCommit == "" {
		t.Error("MergeCommit should be non-empty (commit was merged)")
	}

	// Verify state was updated to MERGED
	afterState := readStateForTest(t, stateFile)
	task := afterState.FindTask(taskID)
	if task == nil {
		t.Fatal("Task not found after merge")
	}
	if task.Status != models.TaskStatusMerged {
		t.Errorf("Task status = %s, want %s", task.Status, models.TaskStatusMerged)
	}
}

func TestMergeWorktree_MissingWorktreeNoReviewCommit(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	testhelpers.SetupTestGitRepo(t, tmpDir)
	stateFile, _ := testhelpers.SetupLizaDir(t, tmpDir)

	approvedBy := "reviewer-1"
	state := testhelpers.CreateValidState()
	state.Tasks = []models.Task{
		{
			ID:           "task-1",
			Status:       models.TaskStatusApproved,
			RolePair:     "coding-pair",
			Worktree:     nil,
			ReviewCommit: nil,
			ApprovedBy:   &approvedBy,
		},
	}
	testhelpers.WriteInitialState(t, stateFile, state)

	_, err := MergeWorktree(tmpDir, "task-1", "reviewer-1")
	testhelpers.RequireErrorContains(t, err, "no review_commit")
}

func TestMergeWorktree_CleansWorkingTreeWhenNotOnIntegration(t *testing.T) {
	t.Parallel()
	taskID := "merge-clean-wt"
	agentID := "coder-1"
	tmpDir, stateFile := setupMergeTestRepo(t, taskID, agentID)

	// Switch main working tree to "main" — NOT integration.
	testhelpers.MustGit(t, tmpDir, "checkout", "main")

	result, err := MergeWorktree(tmpDir, taskID, agentID)
	if err != nil {
		t.Fatalf("MergeWorktree() unexpected error: %v", err)
	}
	if result.MergeCommit == "" {
		t.Fatal("MergeCommit should not be empty")
	}

	// Verify state updated to MERGED.
	state := readStateForTest(t, stateFile)
	task := state.FindTask(taskID)
	if task == nil {
		t.Fatal("Task not found in state")
	}
	if task.Status != models.TaskStatusMerged {
		t.Errorf("Task status = %v, want MERGED", task.Status)
	}

	// After merge, working tree should be clean (relative to checked-out branch HEAD).
	// Runtime and worktree infrastructure directories are excluded from this assertion.
	status := testhelpers.MustGit(t, tmpDir, "status", "--short")
	for _, line := range strings.Split(status, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// Parse git status --short format: "XY <path>" or "XY <old> -> <new>"
		// Fields splits on whitespace; field 0 is status, field 1+ is path.
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		path := fields[1]
		// Renames: "XY old -> new" — use the destination path.
		if len(fields) >= 4 && fields[2] == "->" {
			path = fields[3]
		}
		if strings.HasPrefix(path, paths.ProjectDirName()+"/") || strings.HasPrefix(path, ".worktrees/") {
			continue
		}
		t.Errorf("working tree not clean after merge: %s", line)
	}
}

// TestMergeWorktree_DoesNotReleaseCoder_WhenCoderMovedOn verifies that merging
// task-1 does NOT reset a coder to IDLE if the coder has already claimed task-2.
// This is the race: submit task-1 → claim task-2 → merge task-1. The stale
// AssignedTo on task-1 still points to the coder, but CurrentTask has moved on.
func TestMergeWorktree_DoesNotReleaseCoder_WhenCoderMovedOn(t *testing.T) {
	t.Parallel()
	taskID := "merge-guard"
	coderID := "coder-1"
	reviewerID := "code-reviewer-1"
	tmpDir, stateFile := setupMergeTestRepo(t, taskID, coderID)

	// Simulate: coder submitted task-1 and has since claimed task-2.
	// Agent's CurrentTask is now task-2, status WORKING.
	task2ID := "task-2"
	bb := db.New(stateFile)
	err := bb.Modify(func(state *models.State) error {
		state.Agents[coderID] = models.Agent{
			Role:        "coder",
			Status:      models.AgentStatusWorking,
			CurrentTask: &task2ID,
		}
		state.Agents[reviewerID] = models.Agent{
			Role:   "code-reviewer",
			Status: models.AgentStatusWorking,
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Failed to set up agent state: %v", err)
	}

	result, err := MergeWorktree(tmpDir, taskID, reviewerID)
	if err != nil {
		t.Fatalf("MergeWorktree() unexpected error: %v", err)
	}
	if result.MergeCommit == "" {
		t.Fatal("MergeCommit should not be empty")
	}

	// Verify: coder is still WORKING on task-2, NOT reset to IDLE.
	state := readStateForTest(t, stateFile)
	coder, ok := state.Agents[coderID]
	if !ok {
		t.Fatal("Coder agent not found in state")
	}
	if coder.Status != models.AgentStatusWorking {
		t.Errorf("Coder status = %v, want WORKING (should not have been released)", coder.Status)
	}
	if coder.CurrentTask == nil || *coder.CurrentTask != task2ID {
		t.Errorf("Coder CurrentTask = %v, want %q", coder.CurrentTask, task2ID)
	}
}

func TestMergeWorktree_WritesHandoffEvent(t *testing.T) {
	t.Parallel()
	taskID := "merge-handoff"
	agentID := "code-reviewer-1"
	tmpDir, stateFile := setupMergeTestRepo(t, taskID, agentID)

	beforeMerge := time.Now().UTC()
	result, err := MergeWorktree(tmpDir, taskID, agentID)
	if err != nil {
		t.Fatalf("MergeWorktree() unexpected error: %v", err)
	}
	if result.TaskID != taskID {
		t.Errorf("TaskID = %q, want %q", result.TaskID, taskID)
	}

	// Verify state updated to MERGED with HandoffEvent
	state := readStateForTest(t, stateFile)
	task := state.FindTask(taskID)
	if task == nil {
		t.Fatal("Task not found in state")
	}
	if task.Status != models.TaskStatusMerged {
		t.Fatalf("Task status = %v, want MERGED", task.Status)
	}

	// Must have exactly one handoff event (completion)
	if len(task.HandoffEvents) != 1 {
		t.Fatalf("HandoffEvents count = %d, want 1", len(task.HandoffEvents))
	}
	evt := task.HandoffEvents[0]
	if evt.Trigger != models.HandoffTriggerCompletion {
		t.Errorf("HandoffEvent.Trigger = %q, want %q", evt.Trigger, models.HandoffTriggerCompletion)
	}
	if evt.Agent != agentID {
		t.Errorf("HandoffEvent.Agent = %q, want %q", evt.Agent, agentID)
	}
	if evt.Timestamp.Before(beforeMerge) {
		t.Errorf("HandoffEvent.Timestamp = %v, want >= %v", evt.Timestamp, beforeMerge)
	}
}

// readStateForTest reads state from a state file for test verification.
func readStateForTest(t *testing.T, stateFile string) *models.State {
	t.Helper()
	bb := db.New(stateFile)
	state, err := bb.Read()
	if err != nil {
		t.Fatalf("Failed to read state: %v", err)
	}
	return state
}

func advanceApprovedTaskWithFiles(t *testing.T, projectRoot, stateFile, taskID string, files map[string]string) {
	t.Helper()
	wtDir := filepath.Join(projectRoot, ".worktrees", taskID)
	for relPath, content := range files {
		absPath := filepath.Join(wtDir, relPath)
		if err := os.MkdirAll(filepath.Dir(absPath), 0755); err != nil {
			t.Fatalf("failed to create parent directory for %s: %v", relPath, err)
		}
		if err := os.WriteFile(absPath, []byte(content), 0644); err != nil {
			t.Fatalf("failed to write %s: %v", relPath, err)
		}
	}

	testhelpers.MustGit(t, wtDir, "add", ".")
	testhelpers.MustGit(t, wtDir, "commit", "-m", "Add node bootstrap files")
	reviewCommit := testhelpers.MustGit(t, wtDir, "rev-parse", "HEAD")

	state := readStateForTest(t, stateFile)
	task := state.FindTask(taskID)
	if task == nil {
		t.Fatalf("task %s not found in state", taskID)
	}
	task.ReviewCommit = &reviewCommit
	testhelpers.WriteInitialState(t, stateFile, state)
}

func TestMarkIntegrationFailed_RefreshesLease(t *testing.T) {
	t.Parallel()
	tmpDir, stateFile := setupPipelineTest(t)

	coderID := "coder-1"
	reviewerID := "code-reviewer-1"
	taskID := "task-lease"
	now := time.Now().UTC()
	leaseDuration := 120 // seconds

	initialState := testhelpers.CreateValidState()
	initialState.Config.IntegrationBranch = "integration"
	initialState.Config.LeaseDuration = leaseDuration

	expiredLease := now.Add(-10 * time.Minute)
	worktree := ".worktrees/" + taskID
	initialState.Tasks = []models.Task{
		{
			ID:           taskID,
			Description:  "Test lease refresh",
			Status:       models.TaskStatusApproved,
			Priority:     1,
			Created:      now,
			SpecRef:      "README.md",
			DoneWhen:     "Done",
			Scope:        "Test",
			RolePair:     "coding-pair",
			Worktree:     &worktree,
			AssignedTo:   &coderID,
			LeaseExpires: &expiredLease,
			History:      []models.TaskHistoryEntry{},
		},
	}
	initialState.Agents[coderID] = models.Agent{
		Role:         "coder",
		Status:       models.AgentStatusWaiting,
		CurrentTask:  &taskID,
		LeaseExpires: &expiredLease,
	}
	initialState.Agents[reviewerID] = models.Agent{
		Role:   "code-reviewer",
		Status: models.AgentStatusWorking,
	}
	testhelpers.WriteInitialState(t, stateFile, initialState)

	bb := db.New(stateFile)
	pb, err := loadPipelineBundle(tmpDir)
	if err != nil {
		t.Fatalf("loadPipelineBundle() error: %v", err)
	}

	callStart := time.Now().UTC()
	// reviewerID is the agent calling MergeWorktree; coderID is AssignedTo
	err = markIntegrationFailed(bb, taskID, reviewerID, "merge conflict", "", pb)
	if err != nil {
		t.Fatalf("markIntegrationFailed() error: %v", err)
	}

	state := readStateForTest(t, stateFile)
	task := state.FindTask(taskID)
	if task == nil {
		t.Fatal("Task not found")
	}

	// Task lease should be refreshed
	expectedMin := callStart.Add(time.Duration(leaseDuration) * time.Second)
	if task.LeaseExpires == nil {
		t.Fatal("Task LeaseExpires is nil, want refreshed lease")
	}
	if task.LeaseExpires.Before(expectedMin) {
		t.Errorf("Task LeaseExpires = %v, want >= %v", task.LeaseExpires, expectedMin)
	}

	// Coder agent lease (AssignedTo) should match task lease
	coderAgent, ok := state.Agents[coderID]
	if !ok {
		t.Fatalf("Coder agent %q not found", coderID)
	}
	if coderAgent.LeaseExpires == nil {
		t.Fatal("Coder agent LeaseExpires is nil, want synced with task")
	}
	if !coderAgent.LeaseExpires.Equal(*task.LeaseExpires) {
		t.Errorf("Coder agent LeaseExpires = %v, want equal to task LeaseExpires %v", coderAgent.LeaseExpires, task.LeaseExpires)
	}

	// Reviewer agent lease should NOT have been refreshed
	reviewerAgent := state.Agents[reviewerID]
	if reviewerAgent.LeaseExpires != nil {
		t.Errorf("Reviewer agent LeaseExpires = %v, want nil (reviewer was not the target)", reviewerAgent.LeaseExpires)
	}
}
