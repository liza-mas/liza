package ops

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/referencecontract"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// A child that adopted its source before the approved proof moved recovers like
// one that adopts afterwards: the claim names the reference and the remedy, and
// the grant makes it claimable at the integration commit it was judged at.
func TestAdoptedProofDrift_ReaffirmationRestoresTheClaim(t *testing.T) {
	t.Parallel()
	root, taskID, agentID, bb := approvedProofScenario(t)
	resetAcceptanceTaskForClaim(t, bb, taskID, agentID, nil)
	if _, err := ClaimTask(root, taskID, agentID); err != nil {
		t.Fatalf("claim before the drift: %v", err)
	}
	want := *readAcceptanceState(t, bb).FindTask(taskID).AcceptanceSource
	driftApprovedProof(t, root)
	resetAcceptanceTaskForClaim(t, bb, taskID, agentID, nil)

	refusal := refuseAcceptanceClaim(t, root, taskID, agentID)
	requireReaffirmGuidance(t, refusal.Reason, taskID)

	recordTestReaffirmation(t, root, bb, taskID, "identity")
	if _, err := ClaimTask(root, taskID, agentID); err != nil {
		t.Fatalf("claim after the re-affirmation: %v", err)
	}
	want.Commit = testhelpers.MustGit(t, root, "rev-parse", "integration")
	if got := *readAcceptanceState(t, bb).FindTask(taskID).AcceptanceSource; got != want {
		t.Fatalf("adopted source = %+v, want only its commit refreshed: %+v", got, want)
	}
}

// The grant decides that the moved content still carries the proof, not that
// commands run against the old content prove it: a receipt from before the
// drift stays stale and the submitted task needs a fresh execution.
func TestAdoptedProofDrift_ReaffirmationDoesNotReviveAnEarlierReceipt(t *testing.T) {
	t.Parallel()
	root, taskID, agentID, bb := approvedProofScenario(t)
	if err := submitProofDriftCandidate(t, root, taskID, agentID); err != nil {
		t.Fatalf("submission before the drift: %v", err)
	}
	driftApprovedProof(t, root)
	recordTestReaffirmation(t, root, bb, taskID, "identity")

	state := readAcceptanceState(t, bb)
	err := validateAcceptanceForAssignment(root, state, state.FindTask(taskID))
	if err == nil || !strings.Contains(err.Error(), "stale receipt") {
		t.Fatalf("assignment on pre-drift evidence = %v, want a stale-receipt refusal", err)
	}

	if _, err := UpdateReviewCommit(root, taskID, "human"); err != nil {
		t.Fatalf("fresh execution after the re-affirmation: %v", err)
	}
	state = readAcceptanceState(t, bb)
	if err := validateAcceptanceForAssignment(root, state, state.FindTask(taskID)); err != nil {
		t.Fatalf("assignment on fresh evidence: %v", err)
	}
}

// The adopted commit is the baseline that tells moved proofs from unmoved ones.
// One that cannot be read says neither, so it refuses and offers no re-affirmation.
func TestAdoptedProofDrift_UnreadableBaselineRefuses(t *testing.T) {
	t.Parallel()
	root, taskID, _, bb := approvedProofScenario(t)
	state := readAcceptanceState(t, bb)
	task, integration := state.FindTask(taskID), testhelpers.MustGit(t, root, "rev-parse", "integration")
	input, err := loadAcceptanceInput(root, state, task, integration)
	if err != nil {
		t.Fatal(err)
	}
	task.AcceptanceSource = &input.source
	if _, err := loadAcceptanceInput(root, state, task, integration); err != nil {
		t.Fatalf("the adopted source must load before its baseline is broken: %v", err)
	}
	// An ancestor that predates the carrier.
	task.AcceptanceSource.Commit = *state.FindTask("acceptance-parent").BaseCommit
	_, err = loadAcceptanceInput(root, state, task, integration)
	var refusal *AcceptanceEvidenceError
	if !errors.As(err, &refusal) || refusal.Class != AcceptanceFaultAllocation || strings.Contains(refusal.Reason, reaffirmProofOperation) {
		t.Fatalf("unreadable adopted baseline = %v, want an allocation refusal without a re-affirmation remedy", err)
	}
}

// Three identical refusals of a drift are not a mystery: the orchestrator is
// told what moved and which commands restore the task.
func TestAdoptedProofDrift_BlockedTaskNamesTheDriftAndItsRemedy(t *testing.T) {
	t.Parallel()
	root, taskID, agentID, bb := approvedProofScenario(t)
	resetAcceptanceTaskForClaim(t, bb, taskID, agentID, nil)
	if _, err := ClaimTask(root, taskID, agentID); err != nil {
		t.Fatalf("claim before the drift: %v", err)
	}
	driftApprovedProof(t, root)
	resetAcceptanceTaskForClaim(t, bb, taskID, agentID, nil)

	refusal := refuseAcceptanceClaim(t, root, taskID, agentID)
	if blocked, err := BlockAcceptanceRefusedTask(root, acceptanceCoderAuthority(agentID), refusal); err != nil || !blocked {
		t.Fatalf("BlockAcceptanceRefusedTask() = %v, %v; want blocked", blocked, err)
	}
	task := readAcceptanceState(t, bb).FindTask(taskID)
	if reason := *task.BlockedReason; !strings.Contains(reason, `approved-proof reference "identity"`) || strings.Contains(reason, "repository read failure") {
		t.Errorf("blocked_reason = %q, want the drift stated, not guessed at", reason)
	}
	questions := strings.Join(task.BlockedQuestions, "\n")
	requireReaffirmGuidance(t, questions, taskID)
	if want := brand.Command("unblock-task", taskID, "--reason"); !strings.Contains(questions, want) {
		t.Errorf("blocked_questions = %q, want %q: unblock-task requires a reason", questions, want)
	}
}

// requireReaffirmGuidance checks that following the text records a grant: it
// names the reference, passes the reason ReaffirmProof requires before it
// observes anything, and says to confirm the identity the first run reports.
func requireReaffirmGuidance(t *testing.T, text, taskID string) {
	t.Helper()
	for _, want := range []string{`approved-proof reference "identity"`, brand.Command(reaffirmProofOperation, taskID, "<reference-id>", "--reason"), "re-run it with --expected-section"} {
		if !strings.Contains(text, want) {
			t.Errorf("guidance = %q, want it to mention %q", text, want)
		}
	}
}

// A reference ID may be any single line, so it is never pasted into the command
// as if it were one shell argument.
func TestProofDriftReason_KeepsAReferenceWithSpacesOutOfTheCommand(t *testing.T) {
	t.Parallel()
	got := proofDriftReason("task-1", "identity check")
	if !strings.Contains(got, `reference "identity check"`) || strings.Contains(got, "task-1 identity") {
		t.Fatalf("reason = %q, want the reference quoted in the text and a placeholder in the command", got)
	}
}

// proofComparisonRepo commits a carrier whose references r0..r(n-1) all moved
// between the two returned commits; the headings in gone no longer exist at
// the second.
func proofComparisonRepo(t *testing.T, n int, gone map[int]bool) (root, reviewed, integration string) {
	t.Helper()
	root = t.TempDir()
	testhelpers.SetupTestGitRepo(t, root)
	commit := func(name, content string) string {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		testhelpers.MustGit(t, root, "add", name)
		testhelpers.MustGit(t, root, "commit", "-m", "test: write "+name)
		return testhelpers.MustGit(t, root, "rev-parse", "HEAD")
	}
	at := func(version string) string {
		goal, refs, coverage := "# Goal\n", "", ""
		for i := range n {
			if version == "reviewed" || !gone[i] {
				goal += fmt.Sprintf("\n## S%d\n%s rule %d\n", i, version, i)
			}
			refs += fmt.Sprintf("- \"r%d\": \"goal.md#S%d\"\n", i, i)
			coverage += fmt.Sprintf("- \"o%d\" -> \"r%d\"\n", i, i)
		}
		pin := commit("goal.md", goal)
		return commit("plan.md", fmt.Sprintf("# Plan\n\n## Source References\nSource revision: %q\n\n### Direct References\n%s\n### Obligation Coverage\n%s", pin, refs, coverage))
	}
	reviewed = at("reviewed")
	return root, reviewed, at("moved")
}

func proofContract(references ...int) *referencecontract.AcceptanceContract {
	contract := &referencecontract.AcceptanceContract{}
	for i, reference := range references {
		contract.ApprovedProofs = append(contract.ApprovedProofs, referencecontract.ApprovedProof{ObligationID: fmt.Sprintf("o%d", i), ReferenceID: fmt.Sprintf("r%d", reference), Rationale: "reviewed"})
	}
	return contract
}

// Repeated refusals are counted by their text, so of several drifted proofs the
// refusal names the first one the contract lists. A reference that does not
// resolve is not a drift decision, wherever it is listed.
func TestCompareReviewedReferences_FollowsContractOrder(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		references []int
		gone       map[int]bool
		want       string
	}{
		{"several drifted proofs", []int{5, 3, 7, 0, 6, 1, 4, 2}, nil, "r5"},
		{"two obligations citing one reference", []int{3, 3, 1}, nil, "r3"},
		{"unresolvable after a drifted one", []int{0, 1, 2, 3}, map[int]bool{3: true}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root, reviewed, integration := proofComparisonRepo(t, 8, tc.gone)
			for range 5 {
				alike, drifted := compareReviewedReferences(&models.State{}, "parent", root, reviewed, integration, "plan.md", "Task 1", proofContract(tc.references...))
				if alike || drifted != tc.want {
					t.Fatalf("comparison = %v, %q; want a refusal naming %q", alike, drifted, tc.want)
				}
			}
		})
	}
}

// Commands run outside the lock. A drift merged and re-affirmed meanwhile makes
// the current allocation valid, but not the one those commands were run for.
func TestAdoptedProofDrift_ReaffirmationDuringValidationRefusesTheCapturedInput(t *testing.T) {
	t.Parallel()
	root, taskID, agentID, bb := approvedProofScenario(t)
	resetAcceptanceTaskForClaim(t, bb, taskID, agentID, nil)
	if _, err := ClaimTask(root, taskID, agentID); err != nil {
		t.Fatalf("claim before the drift: %v", err)
	}
	state := readAcceptanceState(t, bb)
	captured, err := loadAcceptanceInput(root, state, state.FindTask(taskID), testhelpers.MustGit(t, root, "rev-parse", "integration"))
	if err != nil {
		t.Fatal(err)
	}
	driftApprovedProof(t, root)
	recordTestReaffirmation(t, root, bb, taskID, "identity")

	state = readAcceptanceState(t, bb)
	err = recheckAcceptanceReceipt(root, state, state.FindTask(taskID), captured, nil)
	if err == nil || !strings.Contains(err.Error(), "changed during validation") {
		t.Fatalf("recheck of the pre-drift input = %v, want a changed-during-validation refusal", err)
	}
}

// replace-task refuses the replacement at creation, so the remedy it names must
// target the task that exists; that grant then admits the replacement.
func TestReplaceTask_ProofDriftRemedyTargetsTheSource(t *testing.T) {
	t.Parallel()
	f := newDriftedCreationFixture(t)

	before := replacementBytes(t, f.statePath)
	_, err := f.run()
	requireCreationRefusal(t, f, before, err, "replace-task", "plan_ref")
	requireReaffirmGuidance(t, err.Error(), "source")
	if unreachable := brand.Command(reaffirmProofOperation, f.input.Replacement.ID); strings.Contains(err.Error(), unreachable) {
		t.Errorf("refusal = %q names a task that was never created", err)
	}

	recordTestReaffirmation(t, f.root, db.For(f.statePath), "source", "identity")
	if _, err := f.run(); err != nil {
		t.Fatalf("replacement after re-affirming the source: %v", err)
	}
}

// A replacement that corrects its source's allocation cannot be authorized
// through that source, so the refusal states the drift and prescribes nothing.
func TestReplaceTask_ProofDriftWithoutACarryingSourceOffersNoRemedy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		correct func(s *models.State, source *models.Task, replacement *AddTaskInput)
	}{
		{"source names another section", func(_ *models.State, source *models.Task, _ *AddTaskInput) {
			source.PlanRef, source.AcceptanceSource = creationGoalRef+"#Identity", nil
		}},
		// Both parents allocate the same section and see the same drift, but a
		// grant recorded through the source is keyed to the wrong one.
		{"another parent allocates the replacement", func(s *models.State, source *models.Task, replacement *AddTaskInput) {
			replacement.SpecRef = creationGoalRef + "#Identity"
			second := *s.FindTask("acceptance-parent")
			second.ID, second.Output = "second-parent", slices.Clone(second.Output)
			second.Output[0].SpecRef = replacement.SpecRef
			source.ParentTask, source.ParentTasks = nil, []string{"acceptance-parent", second.ID}
			s.Tasks = append(s.Tasks, second)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newDriftedCreationFixture(t)
			if err := db.For(f.statePath).Modify(func(s *models.State) error {
				tc.correct(s, s.FindTask("source"), &f.input.Replacement)
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			before := replacementBytes(t, f.statePath)
			_, err := f.run()
			requireCreationRefusal(t, f, before, err, "replace-task", "plan_ref")
			if !strings.Contains(err.Error(), `approved-proof reference "identity"`) || strings.Contains(err.Error(), brand.Command(reaffirmProofOperation)) {
				t.Errorf("refusal = %q, want the drift named without an unusable re-affirmation", err)
			}
		})
	}
}

// newDriftedCreationFixture is a replacement source that adopted its allocation
// before the proof that allocation asserts moved.
func newDriftedCreationFixture(t *testing.T) replacementFixture {
	t.Helper()
	f := newAcceptanceCreationFixture(t)
	bb := db.For(f.statePath)
	planPath := filepath.Join(f.root, "specs/acceptance-plan.md")
	plan, err := os.ReadFile(planPath)
	if err != nil {
		t.Fatal(err)
	}
	withProof := strings.Replace(string(plan), `"approved_proofs":[]`, `"approved_proofs":[{"obligation_id":"AC-identity","reference_id":"identity","rationale":"asserted against the reviewed identity section"}]`, 1)
	if withProof == string(plan) {
		t.Fatal("fixture no longer carries the approved_proofs field")
	}
	if err := os.WriteFile(planPath, []byte(withProof), 0644); err != nil {
		t.Fatal(err)
	}
	testhelpers.MustGit(t, f.root, "commit", "-am", "test: assert a proof against the identity reference")
	reviewed := testhelpers.MustGit(t, f.root, "rev-parse", "HEAD")
	if err := bb.Modify(func(s *models.State) error {
		parent, source := s.FindTask("acceptance-parent"), s.FindTask("source")
		parent.ReviewCommit, parent.MergeCommit = &reviewed, &reviewed
		span, ok := acceptanceCarrierSpan(f.root, reviewed, "specs/acceptance-plan.md", "Task 1")
		if !ok {
			t.Fatal("fixture carrier has no Task 1 section")
		}
		source.AcceptanceSource = &models.AcceptanceSource{Ref: creationPlanRef, Commit: reviewed, Blob: spanObjectID(span), ParentTask: parent.ID, ParentReviewCommit: reviewed}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	driftApprovedProof(t, f.root)
	testhelpers.MustGit(t, f.root, "branch", "-f", "integration", "HEAD")
	return f
}
