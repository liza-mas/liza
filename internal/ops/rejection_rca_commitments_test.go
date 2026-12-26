package ops

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/testhelpers"
)

const correctionTaskID = "correction"

var (
	commitmentHolds       = models.RejectionRCACommitment{Kind: models.CommitmentRequirement, Statement: "a scalar compares by value", OwnerDocument: "specs/identity.md", Answer: models.CommitmentHolds, Reason: "callers rely on it"}
	commitmentUncorrected = models.RejectionRCACommitment{Kind: models.CommitmentDemandedProof, Statement: "the recorder lists every opened file", OwnerDocument: "specs/plans/recorder.md#validation", Answer: models.CommitmentShouldChange, Reason: "three rejections, none about shipped behavior"}
	commitmentReviewed    = withCorrection(commitmentUncorrected, models.CorrectionReviewed, correctionTaskID)
	commitmentReplaced    = withCorrection(commitmentUncorrected, models.CorrectionReplacement, "ruling-2026-12-26: a unit test is enough")
	commitmentAsked       = models.RejectionRCACommitment{Kind: models.CommitmentDesignChoice, Statement: "the recorder runs in process", OwnerDocument: "specs/arch-plan/recorder.md", Answer: models.CommitmentOwnerDecides, Reason: "changing it reopens the architecture"}
)

func withCorrection(commitment models.RejectionRCACommitment, kind models.CommitmentCorrectionKind, reference string) models.RejectionRCACommitment {
	commitment.Correction = &models.CommitmentCorrection{Kind: kind, Reference: reference}
	return commitment
}

// commitmentRequest is a two-rejection product-defect analysis answering with
// commitments. Each one explains a finding in both rejections, so any subset is
// a complete analysis.
func commitmentRequest(commitments ...models.RejectionRCACommitment) models.RejectionRCARequest {
	request := models.RejectionRCARequest{
		SchemaVersion: models.RejectionRCASchemaVersion,
		Summary:       "One real defect and an oversized proof.",
		Contributions: []models.RejectionRCAContribution{
			{RejectionIndex: 1, Categories: []models.RejectionCause{models.RejectionCauseProductDefect}},
			{RejectionIndex: 2, Categories: []models.RejectionCause{models.RejectionCauseProductDefect, models.RejectionCauseCapabilityFailure}},
		},
	}
	for _, commitment := range commitments {
		commitment.Findings = []models.RejectionRCAFinding{
			{RejectionIndex: 1, Finding: "first: " + commitment.Statement},
			{RejectionIndex: 2, Finding: "second: " + commitment.Statement},
		}
		request.Commitments = append(request.Commitments, commitment)
	}
	return request
}

// reviewedCorrectionTask is a merged planning task with complete independent
// review attribution, merged at mergeCommit.
func reviewedCorrectionTask(mergeCommit string) models.Task {
	now := time.Now().UTC()
	task := testhelpers.BuildTaskByStatus(correctionTaskID, models.TaskStatusMerged, now)
	author, approver := "code-planner-1", "code-plan-reviewer-1"
	base, review := strings.Repeat("a", 40), strings.Repeat("b", 40)
	task.RolePair = "code-planning-pair"
	task.BaseCommit, task.ReviewCommit, task.MergeCommit = &base, &review, &mergeCommit
	task.ApprovedBy = &approver
	task.Approvals = []models.Approval{{Agent: approver, Timestamp: now}}
	task.History = append(task.History, models.TaskHistoryEntry{Time: now, Event: models.TaskEventSubmittedForReview, Agent: &author, Commit: &review})
	return task
}

func addTask(t *testing.T, statePath string, task models.Task) {
	t.Helper()
	if err := db.New(statePath).Modify(func(state *models.State) error {
		state.Tasks = append(state.Tasks, task)
		setTaskSpecRefs(state)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRecordRejectionRCACommitments(t *testing.T) {
	t.Parallel()

	t.Run("different answers are stored, and replaced answers stay in history", func(t *testing.T) {
		t.Parallel()
		fixture := newRejectionRCAFixture(t, nil)
		first := commitmentRequest(commitmentHolds, commitmentAsked)
		second := commitmentRequest(commitmentHolds, commitmentReplaced)
		for _, request := range []models.RejectionRCARequest{first, second} {
			if _, err := RecordRejectionRCA(fixture.projectRoot, "task-1", payloadObject(t, request), rejectionRCATestActor, RejectionRCAOptions{}); err != nil {
				t.Fatalf("RecordRejectionRCA() error: %v", err)
			}
		}

		task := fixture.readTask(t)
		if want := models.NormalizeRejectionRCARequest(second).Commitments; !reflect.DeepEqual(task.RejectionRCA.Commitments, want) {
			t.Fatalf("stored commitments = %+v, want %+v", task.RejectionRCA.Commitments, want)
		}
		entries := historyEntries(task, models.TaskEventRejectionRCARecorded)
		if len(entries) != 2 {
			t.Fatalf("recorded entries = %d, want 2", len(entries))
		}
		replaced := entries[0].Extra["commitments"].([]any)
		if len(replaced) != 2 {
			t.Fatalf("replaced answers in history = %#v, want both", replaced)
		}
		asked := replaced[1].(map[string]any)
		finding := asked["findings"].([]any)[1].(map[string]any)
		if asked["answer"] != "owner_decides" || asked["kind"] != "design_choice" || asked["statement"] != commitmentAsked.Statement ||
			asked["owner_document"] != commitmentAsked.OwnerDocument || asked["reason"] != commitmentAsked.Reason ||
			finding["rejection_index"] != 2 || finding["finding"] != "second: "+commitmentAsked.Statement {
			t.Fatalf("replaced answer in history = %#v", asked)
		}
	})

	t.Run("an analysis without product defects records no commitment", func(t *testing.T) {
		t.Parallel()
		fixture := newRejectionRCAFixture(t, nil)
		request := models.RejectionRCARequest{SchemaVersion: models.RejectionRCASchemaVersion, Summary: "The database was down.", Contributions: []models.RejectionRCAContribution{
			{RejectionIndex: 1, Categories: []models.RejectionCause{models.RejectionCauseCapabilityFailure}},
			{RejectionIndex: 2, Categories: []models.RejectionCause{models.RejectionCauseLifecycleRetry}},
		}}
		if _, err := RecordRejectionRCA(fixture.projectRoot, "task-1", payloadObject(t, request), rejectionRCATestActor, RejectionRCAOptions{}); err != nil {
			t.Fatalf("RecordRejectionRCA() error: %v", err)
		}
		if _, ok := historyEntries(fixture.readTask(t), models.TaskEventRejectionRCARecorded)[0].Extra["commitments"]; ok {
			t.Fatal("history claims commitments the analysis does not have")
		}
		if _, err := ResumeRejectionRCA(fixture.projectRoot, "task-1", dispositionPayload(models.RecoveryCapabilityReroute, ""), rejectionRCATestActor, RejectionRCAOptions{}); err != nil {
			t.Fatalf("ResumeRejectionRCA() error: %v", err)
		}
	})

	t.Run("an earlier gate is recorded in the version of its new analysis", func(t *testing.T) {
		t.Parallel()
		fixture := newRejectionRCAFixture(t, func(task *models.Task) {
			task.RejectionRCA.SchemaVersion = models.RejectionRCASchemaVersionWithoutCommitments
		})
		if _, err := RecordRejectionRCA(fixture.projectRoot, "task-1", payloadObject(t, commitmentRequest(commitmentHolds)), rejectionRCATestActor, RejectionRCAOptions{}); err != nil {
			t.Fatalf("RecordRejectionRCA() error: %v", err)
		}
		if got := fixture.readTask(t).RejectionRCA.SchemaVersion; got != models.RejectionRCASchemaVersion {
			t.Fatalf("schema_version = %d, want %d", got, models.RejectionRCASchemaVersion)
		}
	})
}

func TestRecordRejectionRCAReviewedCorrection(t *testing.T) {
	t.Parallel()
	merge := strings.Repeat("c", 40)
	cases := []struct {
		name       string
		correction func() *models.Task
		accepted   bool
	}{
		{name: "unknown task", correction: func() *models.Task { return nil }},
		{name: "not merged", correction: func() *models.Task {
			task := testhelpers.BuildTaskByStatus(correctionTaskID, models.TaskStatusReady, time.Now().UTC())
			return &task
		}},
		{name: "merged without approval", correction: func() *models.Task {
			task := reviewedCorrectionTask(merge)
			task.ApprovedBy, task.Approvals = nil, nil
			return &task
		}},
		{name: "approved by its author", correction: func() *models.Task {
			task := reviewedCorrectionTask(merge)
			author := "code-planner-1"
			task.ApprovedBy, task.Approvals = &author, []models.Approval{{Agent: author, Timestamp: time.Now().UTC()}}
			return &task
		}},
		{name: "reconciled after landing elsewhere, earlier approval kept", correction: func() *models.Task {
			task := reviewedCorrectionTask(merge)
			agent := rejectionRCATestActor
			task.History = append(task.History, models.TaskHistoryEntry{Time: time.Now().UTC(), Event: models.TaskEventMerged, Agent: &agent, Commit: &merge,
				Extra: map[string]any{"external_reconciliation": true}})
			return &task
		}},
		{name: "independently reviewed", accepted: true, correction: func() *models.Task {
			task := reviewedCorrectionTask(merge)
			return &task
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fixture := newRejectionRCAFixture(t, nil)
			if correction := tc.correction(); correction != nil {
				addTask(t, fixture.statePath, *correction)
			}
			before := fixture.stateBytes(t)

			_, err := RecordRejectionRCA(fixture.projectRoot, "task-1", payloadObject(t, commitmentRequest(commitmentReviewed)), rejectionRCATestActor, RejectionRCAOptions{})
			if tc.accepted {
				if err != nil {
					t.Fatalf("RecordRejectionRCA() error: %v", err)
				}
				return
			}
			requirePrecondition(t, err)
			if !strings.Contains(err.Error(), correctionTaskID) || !strings.Contains(err.Error(), "authorized_replacement") {
				t.Fatalf("refusal = %v, want the correction and the alternative named", err)
			}
			if fixture.stateBytes(t) != before {
				t.Fatal("a refused record changed state.yaml")
			}
		})
	}
}

// TestResumeRejectionRCACommitments is the recovery table of ADR-0261: which
// path each set of answers allows.
func TestResumeRejectionRCACommitments(t *testing.T) {
	t.Parallel()
	implementation, corrected := models.RecoveryImplementationCorrection, models.RecoveryCommitmentCorrection
	capability, lifecycle := models.RecoveryCapabilityReroute, models.RecoveryLifecycleRepair
	rescope, override := models.RecoveryRescope, models.RecoveryHumanOverride
	all := []models.RecoveryPath{implementation, corrected, capability, lifecycle, rescope, override}

	predating := commitmentRequest()
	predating.SchemaVersion = models.RejectionRCASchemaVersionWithoutCommitments
	rows := []struct {
		name    string
		request models.RejectionRCARequest
		allowed []models.RecoveryPath
	}{
		{"all hold", commitmentRequest(commitmentHolds), []models.RecoveryPath{implementation, capability, lifecycle, rescope, override}},
		{"one should change, uncorrected", commitmentRequest(commitmentHolds, commitmentUncorrected), []models.RecoveryPath{rescope, override}},
		{"one of two corrected", commitmentRequest(commitmentReplaced, commitmentUncorrected), []models.RecoveryPath{rescope, override}},
		{"every change corrected", commitmentRequest(commitmentHolds, commitmentReplaced), []models.RecoveryPath{corrected, rescope, override}},
		{"the owner decides", commitmentRequest(commitmentHolds, commitmentAsked), []models.RecoveryPath{override}},
		{"corrected while the owner decides", commitmentRequest(commitmentReplaced, commitmentAsked), []models.RecoveryPath{override}},
		{"recorded before commitments", predating, []models.RecoveryPath{rescope, override}},
	}
	for _, row := range rows {
		for _, path := range all {
			t.Run(row.name+"/"+string(path), func(t *testing.T) {
				t.Parallel()
				recorded := recordedRejectionRCA(row.request, rejectionRCATestActor, time.Now().UTC())
				fixture := newRejectionRCAFixture(t, func(task *models.Task) {
					recorded(task)
					task.RejectionRCA.SchemaVersion = row.request.SchemaVersion
				})
				before := fixture.stateBytes(t)

				_, err := ResumeRejectionRCA(fixture.projectRoot, "task-1", dispositionPayload(path, "decided"), rejectionRCATestActor, RejectionRCAOptions{})
				task := fixture.readTask(t)
				for _, allowed := range row.allowed {
					if path == allowed {
						if err != nil || task.RejectionRCAGateOpen() {
							t.Fatalf("resume = %v, gate open = %v, want the gate closed", err, task.RejectionRCAGateOpen())
						}
						return
					}
				}
				requirePrecondition(t, err)
				if fixture.stateBytes(t) != before || !task.RejectionRCAGateOpen() || task.Status != models.TaskStatusBlocked {
					t.Fatal("a refused resume changed the held task")
				}
			})
		}
	}
}

// TestUnblockTaskRequiresCorrectedBase resumes a commitment_correction from each
// base it can start on, with and without the reviewed correction in it.
func TestUnblockTaskRequiresCorrectedBase(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		// corrected advances integration to the correction's merge commit;
		// otherwise it was merged on a branch integration does not contain.
		corrected, worktree, startCorrected bool
		rebaseOn                            string
		accepted                            bool
	}{
		{name: "worktree without the correction", corrected: true, worktree: true},
		{name: "worktree already on the correction", corrected: true, worktree: true, startCorrected: true, accepted: true},
		{name: "rebase onto the correction", corrected: true, worktree: true, rebaseOn: "integration", accepted: true},
		{name: "rebase onto a target without it", worktree: true, rebaseOn: "integration"},
		{name: "fresh claim base with it", corrected: true, accepted: true},
		{name: "fresh claim base without it"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			testhelpers.SetupTestGitRepo(t, root)
			testhelpers.SetupPipelineConfig(t, root)
			statePath, _ := testhelpers.SetupLizaDir(t, root)
			base := testhelpers.MustGit(t, root, "rev-parse", "integration")

			// The correction is a commit on its own branch, then either
			// integration's head or not.
			testhelpers.MustGit(t, root, "checkout", "-b", "correction-branch", "integration")
			writeAndCommit(t, root, "corrected.md", "corrected proof\n", "Correct the proof")
			merge := testhelpers.MustGit(t, root, "rev-parse", "HEAD")
			if tc.startCorrected {
				testhelpers.MustGit(t, root, "branch", "-f", "integration", merge)
				base = merge
			}
			now := time.Now().UTC()
			task := gatedRejectionRCATask("task-1", now)
			worktree := filepath.Join(root, ".worktrees", "task-1")
			if tc.worktree {
				testhelpers.CreateTestWorktree(t, root, "task-1")
				writeAndCommit(t, worktree, "task.txt", "task work\n", "Task work")
				task.BaseCommit = &base
			} else {
				task.Worktree, task.BaseCommit = nil, nil
			}
			if tc.corrected {
				testhelpers.MustGit(t, root, "branch", "-f", "integration", merge)
			}
			recordedRejectionRCA(commitmentRequest(commitmentReviewed), rejectionRCATestActor, now)(&task)
			task.RejectionRCA.Disposition = &models.RejectionRCADisposition{RecoveryPath: models.RecoveryCommitmentCorrection,
				RestoreMode: models.RestoreModeClaimable, Actor: rejectionRCATestActor, LifecycleVersion: 7, DecidedAt: now}
			state := testhelpers.CreateValidState()
			state.Tasks = []models.Task{task, reviewedCorrectionTask(merge)}
			setTaskSpecRefs(state)
			testhelpers.WriteInitialState(t, statePath, state)
			before := string(readStateBytes(t, statePath))
			head := ""
			if tc.worktree {
				head = testhelpers.MustGit(t, worktree, "rev-parse", "HEAD")
			}

			_, err := UnblockTaskWithOptions(root, "task-1", "correction merged", rejectionRCATestActor, UnblockTaskOptions{NewIteration: true, RebaseOn: tc.rebaseOn})
			if tc.accepted {
				if err != nil {
					t.Fatalf("UnblockTaskWithOptions() error: %v", err)
				}
				if tc.worktree {
					testhelpers.MustGit(t, worktree, "merge-base", "--is-ancestor", merge, "HEAD")
				}
				return
			}
			requirePrecondition(t, err)
			if !strings.Contains(err.Error(), correctionTaskID) || !strings.Contains(err.Error(), "--rebase-on") {
				t.Fatalf("refusal = %v, want the missing correction and --rebase-on named", err)
			}
			if string(readStateBytes(t, statePath)) != before {
				t.Error("a refused unblock changed state.yaml")
			}
			if tc.worktree && testhelpers.MustGit(t, worktree, "rev-parse", "HEAD") != head {
				t.Error("a refused unblock moved the worktree")
			}
		})
	}
}

// TestUnblockTaskRefusesContradictoryDisposition covers stored pairs no resume
// writes: the recovery path of a closed gate must be one its analysis allows.
func TestUnblockTaskRefusesContradictoryDisposition(t *testing.T) {
	t.Parallel()
	predatesCommitments := func(record *models.RejectionRCARecord) {
		record.SchemaVersion = models.RejectionRCASchemaVersionWithoutCommitments
		record.Commitments = nil
	}
	cases := []struct {
		name       string
		commitment models.RejectionRCACommitment
		path       models.RecoveryPath
		mutate     func(*models.RejectionRCARecord)
		refusal    string
	}{
		{name: "commitment_correction without the correction", commitment: commitmentUncorrected, path: models.RecoveryCommitmentCorrection, refusal: "has no recorded correction"},
		{name: "implementation_correction while the owner decides", commitment: commitmentAsked, path: models.RecoveryImplementationCorrection, refusal: "waits for its owner's decision"},
		{name: "human_override while the owner decides", commitment: commitmentAsked, path: models.RecoveryHumanOverride},
		{name: "closed before commitments existed", commitment: commitmentHolds, path: models.RecoveryImplementationCorrection, mutate: predatesCommitments},
	}
	for _, tc := range cases {
		for _, rebaseOn := range []string{"", "integration"} {
			t.Run(tc.name+" rebase="+rebaseOn, func(t *testing.T) {
				t.Parallel()
				root := t.TempDir()
				testhelpers.SetupTestGitRepo(t, root)
				testhelpers.SetupPipelineConfig(t, root)
				statePath, _ := testhelpers.SetupLizaDir(t, root)
				base := testhelpers.MustGit(t, root, "rev-parse", "integration")
				testhelpers.CreateTestWorktree(t, root, "task-1")
				worktree := filepath.Join(root, ".worktrees", "task-1")
				writeAndCommit(t, worktree, "task.txt", "task work\n", "Task work")
				// Integration moved on, so a rebase would move the worktree.
				testhelpers.MustGit(t, root, "checkout", "integration")
				writeAndCommit(t, root, "later.md", "later\n", "Later work")

				now := time.Now().UTC()
				task := gatedRejectionRCATask("task-1", now)
				task.BaseCommit = &base
				recordedRejectionRCA(commitmentRequest(tc.commitment), rejectionRCATestActor, now)(&task)
				if tc.mutate != nil {
					tc.mutate(task.RejectionRCA)
				}
				task.RejectionRCA.Disposition = &models.RejectionRCADisposition{RecoveryPath: tc.path, Rationale: "stored",
					RestoreMode: models.RejectionRCARestoreMode(tc.path), Actor: rejectionRCATestActor, LifecycleVersion: 7, DecidedAt: now}
				state := testhelpers.CreateValidState()
				state.Tasks = []models.Task{task}
				setTaskSpecRefs(state)
				testhelpers.WriteInitialState(t, statePath, state)
				before, head := string(readStateBytes(t, statePath)), testhelpers.MustGit(t, worktree, "rev-parse", "HEAD")

				_, err := UnblockTaskWithOptions(root, "task-1", "resume", rejectionRCATestActor, UnblockTaskOptions{NewIteration: true, RebaseOn: rebaseOn})
				if tc.refusal == "" {
					if err != nil {
						t.Fatalf("UnblockTaskWithOptions() error: %v", err)
					}
					return
				}
				requirePrecondition(t, err)
				if !strings.Contains(err.Error(), "contradicts its recorded rejection RCA") || !strings.Contains(err.Error(), tc.refusal) {
					t.Fatalf("refusal = %v, want the contradiction and %q", err, tc.refusal)
				}
				if string(readStateBytes(t, statePath)) != before {
					t.Error("a refused unblock changed state.yaml")
				}
				if testhelpers.MustGit(t, worktree, "rev-parse", "HEAD") != head {
					t.Error("a refused unblock moved the worktree")
				}
			})
		}
	}
}

// TestOwnerDecisionHoldsSupersession covers every route that retires a task:
// none may drop a question its owner has not answered.
func TestOwnerDecisionHoldsSupersession(t *testing.T) {
	t.Parallel()
	const refusal = "waits for the owner of a commitment"
	gated := func(commitment models.RejectionRCACommitment) func(*models.Task) {
		return recordedRejectionRCA(commitmentRequest(commitment), rejectionRCATestActor, time.Now().UTC())
	}
	// Superseding with no successor reads the task's branch.
	newGitFixture := func(t *testing.T, mutate func(*models.Task)) rejectionRCAFixture {
		fixture := newRejectionRCAFixture(t, mutate)
		testhelpers.SetupTestGitRepo(t, fixture.projectRoot)
		return fixture
	}
	supersede := func(fixture rejectionRCAFixture, successors ...string) error {
		opts := SupersedeTaskOptions{Changed: "smaller proof"}
		if len(successors) == 0 {
			opts.RecoverabilityCommand = "git show task/task-1"
		}
		_, err := SupersedeTaskWithOptions(fixture.projectRoot, "task-1", successors, "replace it", rejectionRCATestActor, opts)
		return err
	}

	for name, successors := range map[string][]string{"with a successor": {"task-2"}, "with none": nil} {
		t.Run("supersede-task "+name, func(t *testing.T) {
			t.Parallel()
			fixture := newGitFixture(t, gated(commitmentAsked))
			addTask(t, fixture.statePath, testhelpers.BuildTaskByStatus("task-2", models.TaskStatusReady, time.Now().UTC()))
			before := fixture.stateBytes(t)
			if err := supersede(fixture, successors...); err == nil || !strings.Contains(err.Error(), refusal) {
				t.Fatalf("SupersedeTask() = %v, want the owner hold", err)
			}
			if fixture.stateBytes(t) != before {
				t.Fatal("a refused supersession changed state.yaml")
			}

			// The owner's answer releases the hold.
			if _, err := RecordRejectionRCA(fixture.projectRoot, "task-1", payloadObject(t, commitmentRequest(commitmentUncorrected)), rejectionRCATestActor, RejectionRCAOptions{}); err != nil {
				t.Fatal(err)
			}
			if err := supersede(fixture, successors...); err != nil {
				t.Fatalf("SupersedeTask() after the owner's answer: %v", err)
			}
		})
	}

	t.Run("human_override releases the hold", func(t *testing.T) {
		t.Parallel()
		fixture := newGitFixture(t, gated(commitmentAsked))
		if _, err := ResumeRejectionRCA(fixture.projectRoot, "task-1", dispositionPayload(models.RecoveryHumanOverride, "drop the work"), rejectionRCATestActor, RejectionRCAOptions{}); err != nil {
			t.Fatal(err)
		}
		if err := supersede(fixture); err != nil {
			t.Fatalf("SupersedeTask() after human_override: %v", err)
		}
	})

	t.Run("a stored rescope that ignored the owner does not", func(t *testing.T) {
		t.Parallel()
		fixture := newGitFixture(t, func(task *models.Task) {
			gated(commitmentAsked)(task)
			task.RejectionRCA.Disposition = &models.RejectionRCADisposition{RecoveryPath: models.RecoveryRescope,
				RestoreMode: models.RestoreModeNone, Actor: rejectionRCATestActor, LifecycleVersion: 7, DecidedAt: time.Now().UTC()}
		})
		if err := supersede(fixture); err == nil || !strings.Contains(err.Error(), refusal) {
			t.Fatalf("SupersedeTask() = %v, want the owner hold", err)
		}
	})

	t.Run("a gate nobody waits on is superseded as before", func(t *testing.T) {
		t.Parallel()
		if err := supersede(newGitFixture(t, nil)); err != nil {
			t.Fatalf("SupersedeTask() error: %v", err)
		}
	})

	t.Run("replace-task", func(t *testing.T) {
		t.Parallel()
		fixture := newReplacementFixture(t)
		if err := db.New(fixture.statePath).Modify(func(state *models.State) error {
			source := gatedRejectionRCATask("source", time.Now().UTC())
			source.RolePair, source.SpecRef, source.AssignedTo = "coding-pair", "README.md", nil
			gated(commitmentAsked)(&source)
			*state.FindTask("source") = source
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		fixture.opts.ExpectedTransition = models.TaskTransitionID(replacementState(t, fixture).FindTask("source"))
		fixture.input.Changed = "smaller proof"
		before := string(replacementBytes(t, fixture.statePath))
		if _, err := fixture.run(); err == nil || !strings.Contains(err.Error(), refusal) {
			t.Fatalf("ReplaceTask() = %v, want the owner hold", err)
		}
		if string(replacementBytes(t, fixture.statePath)) != before {
			t.Fatal("a refused replacement changed state.yaml")
		}
	})

	t.Run("plan-declared replacement", func(t *testing.T) {
		t.Parallel()
		original := gatedRejectionRCATask("original", time.Now().UTC())
		original.RolePair, original.AssignedTo = "coding-pair", nil
		gated(commitmentAsked)(&original)
		root, stateFile := setupPlanReplacementTest(t, replacementPlan(models.PlanCheckPassed, replacingOutput("original")), original)

		report, err := ExecuteAvailableTransitionsReport(root, "")
		if err != nil {
			t.Fatal(err)
		}
		requireFailureNaming(t, report, refusal)
		state := readReplacementState(t, stateFile)
		if state.FindTask("original").Status != models.TaskStatusBlocked || state.FindTask(replacementChildID(0)) != nil {
			t.Fatal("the plan retired the held task or left its successor behind")
		}
	})
}
