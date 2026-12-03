package ops

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/statevalidate"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// D-61: a MERGED plan that has generated nothing does not hold the provider
// its output names directly. The declaration goes stale, stays unchanged for
// audit, blocks the plan's hand-off and is cleared by replanning the plan.

const staleProviderBlocker = "output[0] declares retired provider provider"

// staleConsumerPlan is a MERGED, unexpanded architecture plan whose output[0]
// declares the provider directly and which has no ordinary depends_on edge.
func staleConsumerPlan(passed bool) models.Task {
	consumer := providerOpsTask("consumer", "architecture-pair", models.TaskStatusMerged)
	output := providerOpsOutput()
	output.ProviderDependencies = providerOpsDependency("provider", 0)
	consumer.Output = []models.OutputEntry{output}
	if passed {
		consumer.PlanCheck = &models.PlanCheck{Verdict: models.PlanCheckPassed, By: "orchestrator-1", At: time.Now().UTC()}
	}
	return consumer
}

func mergedProviderPlan() models.Task {
	provider := providerOpsTask("provider", "architecture-pair", models.TaskStatusMerged)
	provider.Output = []models.OutputEntry{providerOpsOutput()}
	return provider
}

type staleRetirement struct {
	name    string
	tasks   func() []models.Task
	retire  func(root string) error
	retired func(*models.Task) bool
}

func staleRetirements() []staleRetirement {
	draftProvider := func() models.Task {
		return providerOpsTask("provider", "architecture-pair", models.TaskStatus("DRAFT_ARCHITECTURE"))
	}
	return []staleRetirement{
		{
			name:  "replan provider",
			tasks: func() []models.Task { return []models.Task{mergedProviderPlan()} },
			retire: func(root string) error {
				_, err := Replan(root, &ReplanInput{TaskID: "provider", ChangedBy: "human"})
				return err
			},
			retired: func(p *models.Task) bool { return p.TransitionsExecuted["replanned"] },
		},
		{
			name:  "cancel provider",
			tasks: func() []models.Task { return []models.Task{draftProvider()} },
			retire: func(root string) error {
				_, err := CancelTask(root, "provider", "reviewed retirement", "orchestrator-1")
				return err
			},
			retired: func(p *models.Task) bool { return p.Status == models.TaskStatusAbandoned },
		},
		{
			name: "supersede provider",
			tasks: func() []models.Task {
				return []models.Task{draftProvider(), providerOpsTask("replacement", "architecture-pair", models.TaskStatus("DRAFT_ARCHITECTURE"))}
			},
			retire: func(root string) error {
				_, err := SupersedeTask(root, "provider", []string{"replacement"}, "reviewed replacement", "orchestrator-1")
				return err
			},
			retired: func(p *models.Task) bool { return p.Status == models.TaskStatusSuperseded },
		},
		{
			name: "plan-check replace provider",
			tasks: func() []models.Task {
				correction := providerOpsTask("correction", "architecture-pair", models.TaskStatusMerged)
				correction.Output = []models.OutputEntry{providerOpsOutput()}
				return []models.Task{mergedProviderPlan(), correction}
			},
			retire: func(root string) error {
				_, err := RecordPlanCheck(root, PlanCheckInput{TaskID: "provider", Action: PlanCheckActionReplace, ReplacedBy: "correction", ChangedBy: "human"})
				return err
			},
			retired: func(p *models.Task) bool { return p.PlanHandoffRetired() },
		},
	}
}

func classifyForTest(t *testing.T, root, statePath, taskID string) (models.PlanHandoffClass, string) {
	t.Helper()
	domain, err := LoadPlanHandoffDomain(root)
	if err != nil {
		t.Fatal(err)
	}
	state := readClaimStateForTest(t, statePath)
	return domain.Classify(state, state.FindTask(taskID))
}

func TestStaleProviderDeclarationOnUnexpandedPlanDoesNotBlockRetirement(t *testing.T) {
	for _, scenario := range staleRetirements() {
		for _, passed := range []bool{false, true} {
			name := scenario.name + "/unreviewed consumer"
			if passed {
				name = scenario.name + "/passed consumer"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				// GIVEN an unexpanded consumer plan declaring the provider directly
				consumer := staleConsumerPlan(passed)
				root, statePath, _ := setupProviderOpsTest(t, append(scenario.tasks(), consumer)...)

				// WHEN the provider is retired
				if err := scenario.retire(root); err != nil {
					t.Fatalf("unexpanded consumer plan blocked provider retirement: %v", err)
				}

				// THEN the retirement persisted and the declaration is kept for audit
				after := readClaimStateForTest(t, statePath)
				if !scenario.retired(after.FindTask("provider")) {
					t.Fatalf("provider retirement not persisted: %+v", after.FindTask("provider"))
				}
				if got := after.FindTask(consumer.ID).Output; !reflect.DeepEqual(got, consumer.Output) {
					t.Fatalf("retirement rewrote the stale consumer output: %+v", got)
				}

				// AND the consumer is a visible reconcile blocker
				wantClass := models.PlanHandoffNeedsReview
				if passed {
					wantClass = models.PlanHandoffNeedsReconciliation
				}
				class, blocker := classifyForTest(t, root, statePath, consumer.ID)
				if class != wantClass || !strings.Contains(blocker, staleProviderBlocker) {
					t.Fatalf("Classify = (%q, %q), want (%q, containing %q)", class, blocker, wantClass, staleProviderBlocker)
				}

				// AND an orchestrator pass is refused without effects
				if !passed {
					before := replacementBytes(t, statePath)
					_, err := RecordPlanCheck(root, PlanCheckInput{TaskID: consumer.ID, Action: PlanCheckActionPass, Authority: orchestratorAuthority()})
					requireProviderOpsAtomicRefusal(t, statePath, before, err, "retired provider", "replan or hold")
				}

				// AND automatic reviewed admission generates nothing from it
				if _, err := ExecuteTransitionsReportWith(root, "manual", AdmitReviewed); err != nil {
					t.Fatal(err)
				}
				if child := readClaimStateForTest(t, statePath).FindTask("consumer-cp-0"); child != nil {
					t.Fatalf("reviewed admission generated a child from a stale declaration: %+v", child)
				}
			})
		}
	}
}

func TestStaleProviderDeclarationRefusesEveryGenerationPathAndReplanReauthors(t *testing.T) {
	t.Parallel()
	// GIVEN a passed consumer left stale by the provider's replan
	consumer := staleConsumerPlan(true)
	root, statePath, bb := setupProviderOpsTest(t, mergedProviderPlan(), consumer)
	providerReplan, err := Replan(root, &ReplanInput{TaskID: "provider", ChangedBy: "human"})
	if err != nil {
		t.Fatalf("unexpanded consumer plan blocked provider replan: %v", err)
	}

	// WHEN an operator-admitted transition pass runs
	report, err := ExecuteTransitionsReportWith(root, "manual", AdmitOperator)
	if err != nil {
		t.Fatal(err)
	}

	// THEN nothing is generated and the refusal is recorded against the plan
	if readClaimStateForTest(t, statePath).FindTask("consumer-cp-0") != nil {
		t.Fatal("operator admission generated a child from a stale declaration")
	}
	refused := false
	for _, failure := range report.Failures {
		refused = refused || (failure.SourceTaskID == consumer.ID && strings.Contains(failure.Error, "retired provider provider"))
	}
	if !refused {
		t.Fatalf("operator pass did not report the stale declaration: %+v", report)
	}
	domain, err := LoadPlanHandoffDomain(root)
	if err != nil {
		t.Fatal(err)
	}
	state := readClaimStateForTest(t, statePath)
	if failures := domain.Failures(state, state.FindTask(consumer.ID)); len(failures) != 1 || failures[0].Class != string(handoffOutputRefusal) {
		t.Fatalf("stale declaration refusal not persisted as an output_validation failure: %+v", failures)
	}

	// AND a manual proceed is refused without effects
	if err := bb.Modify(func(s *models.State) error { s.Sprint.Status = models.SprintStatusCompleted; return nil }); err != nil {
		t.Fatal(err)
	}
	before := replacementBytes(t, statePath)
	_, err = Proceed(root, consumer.ID, providerOpsTransition)
	requireProviderOpsAtomicRefusal(t, statePath, before, err, "retired provider provider")

	// WHEN the stale consumer is replanned
	if err := bb.Modify(func(s *models.State) error { s.Sprint.Status = models.SprintStatusInProgress; return nil }); err != nil {
		t.Fatal(err)
	}
	consumerReplan, err := Replan(root, &ReplanInput{TaskID: consumer.ID, ChangedBy: "orchestrator-1", Reason: "re-author against the replanned provider"})
	if err != nil {
		t.Fatalf("stale consumer could not be replanned: %v", err)
	}

	// THEN its replacement can declare the provider's replacement
	if _, err := ClaimTask(root, consumerReplan.NewTaskID, "architect-1"); err != nil {
		t.Fatalf("consumer replacement could not be claimed: %v", err)
	}
	output := providerOpsOutput()
	output.ProviderDependencies = providerOpsDependency(providerReplan.NewTaskID, 0)
	if err := SetTaskOutput(root, &SetTaskOutputInput{TaskID: consumerReplan.NewTaskID, AgentID: "architect-1", Output: []models.OutputEntry{output}}); err != nil {
		t.Fatalf("re-authored declaration on the provider replacement refused: %v", err)
	}
	if got := mustReadTask(t, statePath, consumerReplan.NewTaskID).Output[0].ProviderDependencies; !reflect.DeepEqual(got, output.ProviderDependencies) {
		t.Fatalf("re-authored declaration not persisted: %+v", got)
	}
}

// A stale consumer stays childless, so plans depending on it would inherit no
// barrier from it: the staleness must block them transitively.
func TestStaleProviderConsumerBlocksDependentPlans(t *testing.T) {
	t.Parallel()
	// GIVEN passed plans downstream -> consumer and further -> downstream, and an
	// unreviewed sibling depending on the consumer
	dependent := func(id, upstream string, passed bool) models.Task {
		plan := providerOpsTask(id, "architecture-pair", models.TaskStatusMerged)
		plan.Output = []models.OutputEntry{providerOpsOutput()}
		plan.DependsOn = []string{upstream}
		if passed {
			plan.PlanCheck = &models.PlanCheck{Verdict: models.PlanCheckPassed, By: "orchestrator-1", At: time.Now().UTC()}
		}
		return plan
	}
	root, statePath, _ := setupProviderOpsTest(t, mergedProviderPlan(), staleConsumerPlan(true),
		dependent("downstream", "consumer", true), dependent("further", "downstream", true), dependent("sibling", "consumer", false))

	// WHEN the provider is replanned
	if _, err := Replan(root, &ReplanInput{TaskID: "provider", ChangedBy: "human"}); err != nil {
		t.Fatalf("unexpanded consumer plan blocked provider replan: %v", err)
	}

	// THEN every dependent reports the stale upstream through the chain
	for id, want := range map[string]struct {
		class   models.PlanHandoffClass
		blocker string
	}{
		"downstream": {models.PlanHandoffNeedsReconciliation, "upstream consumer: " + staleProviderBlocker},
		"further":    {models.PlanHandoffNeedsReconciliation, "upstream downstream: upstream consumer: " + staleProviderBlocker},
		"sibling":    {models.PlanHandoffNeedsReview, "upstream consumer: " + staleProviderBlocker},
	} {
		if class, blocker := classifyForTest(t, root, statePath, id); class != want.class || blocker != want.blocker {
			t.Errorf("Classify(%s) = (%q, %q), want (%q, %q)", id, class, blocker, want.class, want.blocker)
		}
	}

	// AND an unreviewed dependent cannot pass
	before := replacementBytes(t, statePath)
	_, err := RecordPlanCheck(root, PlanCheckInput{TaskID: "sibling", Action: PlanCheckActionPass, Authority: orchestratorAuthority()})
	requireProviderOpsAtomicRefusal(t, statePath, before, err, "retired provider", "replan or hold")

	// AND reviewed admission generates nothing anywhere in the chain
	if _, err := ExecuteTransitionsReportWith(root, "manual", AdmitReviewed); err != nil {
		t.Fatal(err)
	}
	after := readClaimStateForTest(t, statePath)
	for _, id := range []string{"consumer-cp-0", "downstream-cp-0", "further-cp-0", "sibling-cp-0"} {
		if child := after.FindTask(id); child != nil {
			t.Fatalf("reviewed admission generated %s behind a stale upstream: %+v", id, child)
		}
	}
}

func TestReplanWarnsAboutStaleProviderConsumers(t *testing.T) {
	t.Parallel()
	root, _, _ := setupProviderOpsTest(t, mergedProviderPlan(), staleConsumerPlan(false))
	result, err := Replan(root, &ReplanInput{TaskID: "provider", ChangedBy: "human"})
	if err != nil {
		t.Fatalf("unexpanded consumer plan blocked provider replan: %v", err)
	}
	want := "task consumer output[0] declares replanned provider provider; replan consumer to re-author it"
	for _, warning := range result.Warnings {
		if warning == want {
			return
		}
	}
	t.Fatalf("replan warnings %q do not name the stale consumer (%q)", result.Warnings, want)
}

func TestHeldStaleConsumerKeepsItsHold(t *testing.T) {
	t.Parallel()
	// GIVEN an unexpanded consumer held for a human action
	consumer := staleConsumerPlan(false)
	consumer.PlanCheck = &models.PlanCheck{Verdict: models.PlanCheckHeld, Ask: "confirm contract", By: "orchestrator-1", At: time.Now().UTC()}
	root, statePath, _ := setupProviderOpsTest(t, mergedProviderPlan(), consumer)

	// WHEN the provider is replanned
	if _, err := Replan(root, &ReplanInput{TaskID: "provider", ChangedBy: "human"}); err != nil {
		t.Fatalf("held unexpanded consumer blocked provider replan: %v", err)
	}

	// THEN the hold still wins and only an operator clear releases the consumer
	if class, blocker := classifyForTest(t, root, statePath, consumer.ID); class != models.PlanHandoffHeld || blocker != "confirm contract" {
		t.Fatalf("Classify = (%q, %q), want held hold", class, blocker)
	}
	before := replacementBytes(t, statePath)
	_, err := Replan(root, &ReplanInput{TaskID: consumer.ID, ChangedBy: "orchestrator-1"})
	requireProviderOpsAtomicRefusal(t, statePath, before, err, "held for human action")
	if _, err := RecordPlanCheck(root, PlanCheckInput{TaskID: consumer.ID, Action: PlanCheckActionClear, ChangedBy: "human"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Replan(root, &ReplanInput{TaskID: consumer.ID, ChangedBy: "orchestrator-1"}); err != nil {
		t.Fatalf("cleared stale consumer could not be replanned: %v", err)
	}
}

// Guards: the exception covers only output that provably generated nothing
// and cannot without a fresh verdict, and a selected child slot only when no
// replan lineage follows it.
func TestStaleProviderExceptionKeepsOtherDeclarationsLive(t *testing.T) {
	draftProvider := providerOpsTask("provider", "architecture-pair", models.TaskStatus("DRAFT_ARCHITECTURE"))
	cancelProvider := func(root string) error {
		_, err := CancelTask(root, "provider", "reviewed retirement", "orchestrator-1")
		return err
	}
	for _, tc := range []struct {
		name   string
		tasks  func() []models.Task
		retire func(root string) error
		holder string
	}{
		{
			name: "markerless plan with an existing child",
			tasks: func() []models.Task {
				child := providerOpsTask("consumer-cp-0", "code-planning-pair", models.TaskStatusMerged)
				child.ParentTasks = []string{"consumer"}
				return []models.Task{draftProvider, staleConsumerPlan(false), child}
			},
			retire: cancelProvider, holder: "consumer output[0]",
		},
		{
			name: "executed marker with a missing child",
			tasks: func() []models.Task {
				consumer := staleConsumerPlan(false)
				consumer.TransitionsExecuted = map[string]bool{providerOpsTransition: true}
				return []models.Task{draftProvider, consumer}
			},
			retire: cancelProvider, holder: "consumer output[0]",
		},
		{
			// D-69: draft output goes stale (TestStaleDeclarationInDraftOutput…);
			// approved output reaches MERGED without a new verdict and holds.
			name: "approved producer output",
			tasks: func() []models.Task {
				consumer := staleConsumerPlan(false)
				consumer.Status = models.TaskStatus("ARCHITECTURE_APPROVED")
				return []models.Task{draftProvider, consumer}
			},
			retire: cancelProvider, holder: "consumer output[0]",
		},
		{
			// D-65: only an unstarted consumer's task-level declaration goes stale.
			name: "task-level declaration of an assigned draft",
			tasks: func() []models.Task {
				consumer := unstartedDraftConsumer("provider")
				consumer.AssignedTo = testhelpers.StringPtr("code-planner-1")
				return []models.Task{draftProvider, consumer}
			},
			retire: cancelProvider, holder: "consumer",
		},
		{
			name: "task-level declaration of a draft released after a claim",
			tasks: func() []models.Task {
				return []models.Task{draftProvider, claimedOnce(unstartedDraftConsumer("provider"))}
			},
			retire: cancelProvider, holder: "consumer",
		},
		{
			// D-72: an unstarted draft releases a directly declared provider's
			// replan (TestStaleTaskLevelDeclarationOnUnstartedDraft…); a started
			// one still holds it.
			name: "task-level declaration of a started draft whose provider is replanned",
			tasks: func() []models.Task {
				return []models.Task{mergedProviderPlan(), claimedOnce(unstartedDraftConsumer("provider"))}
			},
			retire: func(root string) error {
				_, err := Replan(root, &ReplanInput{TaskID: "provider", ChangedBy: "human"})
				return err
			},
			holder: "consumer",
		},
		{
			name: "unstarted draft under a child replan",
			tasks: func() []models.Task {
				provider, child := transitionedLineagePlan("provider")
				child.Status = models.TaskStatusMerged
				child.Output = []models.OutputEntry{providerOpsOutput()}
				return []models.Task{provider, child, unstartedDraftConsumer("provider")}
			},
			retire: func(root string) error {
				_, err := Replan(root, &ReplanInput{TaskID: "provider-cp-0", ChangedBy: "human"})
				return err
			},
			holder: "consumer",
		},
		{
			// D-64: replan lineage would resolve the slot to the successor.
			name: "selected child slot retired by replan",
			tasks: func() []models.Task {
				provider, child := transitionedLineagePlan("provider")
				child.Status = models.TaskStatusMerged
				child.Output = []models.OutputEntry{providerOpsOutput()}
				return []models.Task{provider, child, staleConsumerPlan(false)}
			},
			retire: func(root string) error {
				_, err := Replan(root, &ReplanInput{TaskID: "provider-cp-0", ChangedBy: "human"})
				return err
			},
			holder: "consumer output[0]",
		},
		{
			name: "selected child slot under an expanded plan",
			tasks: func() []models.Task {
				provider, child := transitionedLineagePlan("provider")
				consumerChild := providerOpsTask("consumer-cp-0", "code-planning-pair", models.TaskStatusMerged)
				consumerChild.ParentTasks = []string{"consumer"}
				return []models.Task{provider, child, staleConsumerPlan(false), consumerChild}
			},
			retire: func(root string) error {
				_, err := CancelTask(root, "provider-cp-0", "reviewed retirement", "orchestrator-1")
				return err
			},
			holder: "consumer output[0]",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root, statePath, _ := setupProviderOpsTest(t, tc.tasks()...)
			before := replacementBytes(t, statePath)
			requireProviderOpsAtomicRefusal(t, statePath, before, tc.retire(root), "live provider_dependencies", tc.holder)
		})
	}
}

// D-64: retiring the selected child an unexpanded plan's output declares by
// anything but replan is permanent. No replan lineage can resolve the slot to
// a successor, so the declaration goes stale instead of holding the child and
// classification and generation keep seeing the retired child.

type staleSlotRetirement struct {
	name     string
	provider string // declared provider; its output 0 selects child
	child    string
	tasks    func(passed bool) []models.Task
	retire   func(root string) error
}

// fixPlan is a passed corrective plan whose output supersedes original: its
// reviewed hand-off retires original (plan-declared replacement, ADR-0161).
func fixPlan(original string) models.Task {
	fix := withPlanCheck(handoffPlan("fix", "architecture-pair"), models.PlanCheckPassed, "")
	fix.Output = []models.OutputEntry{replacingOutput(original)}
	return fix
}

// splitFixPlan supersedes original with two children. Without a unique
// successor the retirement stays permanent: a unique one carries the slot
// (D-167, plan_replacement_child_slot_test.go).
func splitFixPlan(original string) models.Task {
	fix := fixPlan(original)
	fix.Output = append(fix.Output, replacingOutput(original))
	return fix
}

// admitFixPlan runs reviewed admission and reports fixPlan's own failure.
func admitFixPlan(root string) error {
	report, err := ExecuteTransitionsReportWith(root, "manual", AdmitReviewed)
	if err != nil {
		return err
	}
	for _, failure := range report.Failures {
		if failure.SourceTaskID == "fix" {
			return errors.New(failure.Error)
		}
	}
	return nil
}

// staleSlotConsumer declares provider's output 0, i.e. its selected child
// slot. A passed consumer waits on an unreviewed upstream so that reviewed
// admission cannot expand it before the retirement under test.
func staleSlotConsumer(provider string, passed bool) []models.Task {
	consumer := staleConsumerPlan(passed)
	consumer.Output[0].ProviderDependencies = providerOpsDependency(provider, 0)
	if !passed {
		return []models.Task{consumer}
	}
	gate := providerOpsTask("gate", "architecture-pair", models.TaskStatusMerged)
	gate.Output = []models.OutputEntry{providerOpsOutput()}
	consumer.DependsOn = []string{gate.ID}
	return []models.Task{gate, consumer}
}

func staleSlotRetirements() []staleSlotRetirement {
	expanded := func(passed bool, extra ...models.Task) []models.Task {
		provider, child := transitionedLineagePlan("provider")
		return append(append([]models.Task{provider, child}, extra...), staleSlotConsumer("provider", passed)...)
	}
	return []staleSlotRetirement{
		{
			// I-409: a corrective plan's hand-off splits the child.
			name: "plan-declared split", provider: "provider", child: "provider-cp-0",
			tasks:  func(passed bool) []models.Task { return expanded(passed, splitFixPlan("provider-cp-0")) },
			retire: admitFixPlan,
		},
		{
			name: "cancel", provider: "provider", child: "provider-cp-0",
			tasks: func(passed bool) []models.Task { return expanded(passed) },
			retire: func(root string) error {
				_, err := CancelTask(root, "provider-cp-0", "reviewed retirement", "orchestrator-1")
				return err
			},
		},
		{
			name: "supersede-task", provider: "provider", child: "provider-cp-0",
			tasks: func(passed bool) []models.Task {
				replacement := providerOpsTask("replacement", "code-planning-pair", models.TaskStatusDraftCodingPlan)
				replacement.ParentTasks = []string{"provider"}
				return expanded(passed, replacement)
			},
			retire: func(root string) error {
				_, err := SupersedeTask(root, "provider-cp-0", []string{"replacement"}, "reviewed replacement", "orchestrator-1")
				return err
			},
		},
		{
			// The slot already resolves through lineage to its successor.
			name: "plan-declared split of the effective successor", provider: "arm", child: "arm-cp-0-replan-1",
			tasks: func(passed bool) []models.Task {
				tasks := append(replannedProviderChildTasks(models.TaskStatusDraftCodingPlan), splitFixPlan("arm-cp-0-replan-1"))
				return append(tasks, staleSlotConsumer("arm", passed)...)
			},
			retire: admitFixPlan,
		},
	}
}

func TestStaleSelectedChildOnUnexpandedPlanDoesNotBlockPermanentRetirement(t *testing.T) {
	for _, scenario := range staleSlotRetirements() {
		for _, passed := range []bool{false, true} {
			name := scenario.name + "/unreviewed consumer"
			if passed {
				name = scenario.name + "/passed consumer"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				// GIVEN an unexpanded consumer plan declaring the child's slot
				tasks := scenario.tasks(passed)
				root, statePath, _ := setupProviderOpsTest(t, tasks...)
				var declared []models.OutputEntry
				for _, task := range tasks {
					if task.ID == "consumer" {
						declared = task.Output
					}
				}

				// WHEN the selected child is retired permanently
				if err := scenario.retire(root); err != nil {
					t.Fatalf("unexpanded consumer plan blocked the selected child's retirement: %v", err)
				}

				// THEN the retirement persisted and the declaration is kept for audit
				after := readClaimStateForTest(t, statePath)
				if child := after.FindTask(scenario.child); child == nil || !models.ProviderRetired(child) {
					t.Fatalf("selected child retirement not persisted: %+v", child)
				}
				if got := after.FindTask("consumer").Output; !reflect.DeepEqual(got, declared) {
					t.Fatalf("retirement rewrote the stale consumer output: %+v", got)
				}

				// AND the consumer is a visible reconcile blocker naming the child
				wantBlocker := fmt.Sprintf("output[0] declares provider %s whose selected child %s was retired", scenario.provider, scenario.child)
				wantClass := models.PlanHandoffNeedsReview
				if passed {
					wantClass = models.PlanHandoffNeedsReconciliation
				}
				class, blocker := classifyForTest(t, root, statePath, "consumer")
				if class != wantClass || !strings.Contains(blocker, wantBlocker) {
					t.Fatalf("Classify = (%q, %q), want (%q, containing %q)", class, blocker, wantClass, wantBlocker)
				}

				// AND an orchestrator pass is refused without effects
				if !passed {
					before := replacementBytes(t, statePath)
					_, err := RecordPlanCheck(root, PlanCheckInput{TaskID: "consumer", Action: PlanCheckActionPass, Authority: orchestratorAuthority()})
					requireProviderOpsAtomicRefusal(t, statePath, before, err, "selected child "+scenario.child+" was retired", "replan or hold")
				}

				// AND automatic reviewed admission generates nothing from it
				if _, err := ExecuteTransitionsReportWith(root, "manual", AdmitReviewed); err != nil {
					t.Fatal(err)
				}
				if child := readClaimStateForTest(t, statePath).FindTask("consumer-cp-0"); child != nil {
					t.Fatalf("reviewed admission generated a child from a stale selected child: %+v", child)
				}
			})
		}
	}
}

func TestStaleSelectedChildRefusesOperatorAndManualGeneration(t *testing.T) {
	t.Parallel()
	// GIVEN a passed consumer left stale by its selected child's cancellation
	provider, child := transitionedLineagePlan("provider")
	consumer := staleConsumerPlan(true)
	root, statePath, bb := setupProviderOpsTest(t, provider, child, consumer)
	if _, err := CancelTask(root, child.ID, "reviewed retirement", "orchestrator-1"); err != nil {
		t.Fatalf("unexpanded consumer plan blocked the selected child's cancellation: %v", err)
	}
	wantRefusal := "output[0] declares retired provider child provider-cp-0; replan consumer to re-author it"

	// WHEN an operator-admitted transition pass runs
	report, err := ExecuteTransitionsReportWith(root, "manual", AdmitOperator)
	if err != nil {
		t.Fatal(err)
	}

	// THEN nothing is generated and the refusal is recorded against the plan
	if readClaimStateForTest(t, statePath).FindTask("consumer-cp-0") != nil {
		t.Fatal("operator admission generated a child from a stale selected child")
	}
	refused := false
	for _, failure := range report.Failures {
		refused = refused || (failure.SourceTaskID == consumer.ID && strings.Contains(failure.Error, wantRefusal))
	}
	if !refused {
		t.Fatalf("operator pass did not report the stale selected child: %+v", report)
	}
	domain, err := LoadPlanHandoffDomain(root)
	if err != nil {
		t.Fatal(err)
	}
	state := readClaimStateForTest(t, statePath)
	if failures := domain.Failures(state, state.FindTask(consumer.ID)); len(failures) != 1 || failures[0].Class != string(handoffOutputRefusal) {
		t.Fatalf("stale selected child refusal not persisted as an output_validation failure: %+v", failures)
	}

	// AND a manual proceed is refused without effects
	if err := bb.Modify(func(s *models.State) error { s.Sprint.Status = models.SprintStatusCompleted; return nil }); err != nil {
		t.Fatal(err)
	}
	before := replacementBytes(t, statePath)
	_, err = Proceed(root, consumer.ID, providerOpsTransition)
	requireProviderOpsAtomicRefusal(t, statePath, before, err, wantRefusal)
}

// D-65: a task-level declaration of a consumer nobody has started does not
// hold a provider, or selected child, that is retired permanently. The
// consumer must be re-authored either way; it is blocked so the orchestrator
// is woken to do it, and it can neither be claimed nor unblocked meanwhile.

// unstartedDraftConsumer is an unclaimed code-plan draft whose task-level
// declaration selects provider's output 0.
func unstartedDraftConsumer(provider string) models.Task {
	consumer := providerOpsTask("consumer", "code-planning-pair", models.TaskStatusDraftCodingPlan)
	consumer.ProviderDependencies = providerOpsDependency(provider, 0)
	return consumer
}

// claimedOnce records a past claim: the task was started, then released.
func claimedOnce(task models.Task) models.Task {
	task.History = append(task.History, models.TaskHistoryEntry{Time: time.Now().UTC(), Event: models.TaskEventClaimed, Agent: testhelpers.StringPtr("code-planner-1")})
	return task
}

// generatedDraftConsumer is the I-421 shape: the draft is the generated child
// of an expanded architecture plan whose output carries the same declaration.
func generatedDraftConsumer(provider string) []models.Task {
	parent := providerOpsTask("reader", "architecture-pair", models.TaskStatusMerged)
	output := providerOpsOutput()
	output.ProviderDependencies = providerOpsDependency(provider, 0)
	parent.Output = []models.OutputEntry{output}
	parent.TransitionsExecuted = map[string]bool{providerOpsTransition: true}
	consumer := unstartedDraftConsumer(provider)
	consumer.ID = "reader-cp-0"
	consumer.ParentTasks = []string{parent.ID}
	return []models.Task{parent, consumer}
}

type staleDraftRetirement struct {
	name    string
	retired string // the task whose retirement the draft must not hold
	tasks   func() []models.Task
	retire  func(root string) error
}

func staleDraftRetirements() []staleDraftRetirement {
	slot := func(extra ...models.Task) []models.Task {
		provider, child := transitionedLineagePlan("provider")
		return append(append([]models.Task{provider, child}, extra...), generatedDraftConsumer("provider")...)
	}
	return []staleDraftRetirement{
		{
			// I-421: a corrective plan's hand-off splits the selected child.
			name: "plan-declared split of the selected child", retired: "provider-cp-0",
			tasks:  func() []models.Task { return slot(splitFixPlan("provider-cp-0")) },
			retire: admitFixPlan,
		},
		{
			name: "cancel the selected child", retired: "provider-cp-0",
			tasks: func() []models.Task { return slot() },
			retire: func(root string) error {
				_, err := CancelTask(root, "provider-cp-0", "reviewed retirement", "orchestrator-1")
				return err
			},
		},
		{
			name: "supersede the selected child", retired: "provider-cp-0",
			tasks: func() []models.Task {
				replacement := providerOpsTask("replacement", "code-planning-pair", models.TaskStatusDraftCodingPlan)
				replacement.ParentTasks = []string{"provider"}
				return slot(replacement)
			},
			retire: func(root string) error {
				_, err := SupersedeTask(root, "provider-cp-0", []string{"replacement"}, "reviewed replacement", "orchestrator-1")
				return err
			},
		},
		{
			name: "cancel the declared provider", retired: "provider",
			tasks: func() []models.Task {
				provider := providerOpsTask("provider", "architecture-pair", models.TaskStatus("DRAFT_ARCHITECTURE"))
				return append([]models.Task{provider}, generatedDraftConsumer("provider")...)
			},
			retire: func(root string) error {
				_, err := CancelTask(root, "provider", "reviewed retirement", "orchestrator-1")
				return err
			},
		},
		{
			name: "plan-check replace the declared provider", retired: "provider",
			tasks: func() []models.Task {
				correction := providerOpsTask("correction", "architecture-pair", models.TaskStatusMerged)
				correction.Output = []models.OutputEntry{providerOpsOutput()}
				return append([]models.Task{mergedProviderPlan(), correction}, generatedDraftConsumer("provider")...)
			},
			retire: func(root string) error {
				_, err := RecordPlanCheck(root, PlanCheckInput{TaskID: "provider", Action: PlanCheckActionReplace, ReplacedBy: "correction", ChangedBy: "human"})
				return err
			},
		},
		{
			// D-72: a direct declaration never follows replan lineage, so it is
			// as stale after a replan as after a permanent retirement.
			name: "replan the declared provider", retired: "provider",
			tasks: func() []models.Task {
				return append([]models.Task{mergedProviderPlan()}, generatedDraftConsumer("provider")...)
			},
			retire: func(root string) error {
				_, err := Replan(root, &ReplanInput{TaskID: "provider", ChangedBy: "human"})
				return err
			},
		},
	}
}

func TestStaleTaskLevelDeclarationOnUnstartedDraftDoesNotBlockRetirement(t *testing.T) {
	for _, scenario := range staleDraftRetirements() {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()
			// GIVEN an unstarted draft whose task-level declaration names the retired task
			root, statePath, _ := setupProviderOpsTest(t, scenario.tasks()...)
			declared := mustReadTask(t, statePath, "reader-cp-0").ProviderDependencies

			// WHEN the provider or its selected child is retired permanently, or
			// the provider it names directly is replanned
			if err := scenario.retire(root); err != nil {
				t.Fatalf("unstarted draft blocked the retirement: %v", err)
			}

			// THEN the retirement persisted and the declaration is kept for audit
			state := readClaimStateForTest(t, statePath)
			if retired := state.FindTask(scenario.retired); retired == nil || !models.ProviderRetired(retired) {
				t.Fatalf("retirement of %s not persisted: %+v", scenario.retired, retired)
			}
			consumer := state.FindTask("reader-cp-0")
			if !reflect.DeepEqual(consumer.ProviderDependencies, declared) {
				t.Fatalf("retirement rewrote the stale declaration: %+v", consumer.ProviderDependencies)
			}

			// AND the draft is blocked for re-authoring, naming the retired task
			if consumer.Status != models.TaskStatusBlocked || consumer.BlockedReason == nil || !strings.Contains(*consumer.BlockedReason, scenario.retired) {
				t.Fatalf("stale draft not blocked for re-authoring: status %s, reason %v", consumer.Status, consumer.BlockedReason)
			}
			last := consumer.History[len(consumer.History)-1]
			if last.Event != models.TaskEventBlocked || last.Extra["provider_retirement"] != scenario.retired {
				t.Fatalf("block not recorded with its provider retirement: %+v", last)
			}

			// AND the orchestrator is woken for it
			if CountActionableBlockedTasks(state, nil) < 1 || !isTaskActionableSinceAssessment(consumer, state) {
				t.Fatal("stale draft block does not wake the orchestrator")
			}

			// AND the state stays valid while the draft cannot be restored to claimable
			resolver, _, err := loadResolver(root)
			if err != nil {
				t.Fatal(err)
			}
			if err := statevalidate.ValidateProviderDependencies(state, resolver); err != nil {
				t.Fatalf("stale unstarted draft left the state invalid: %v", err)
			}
			before := replacementBytes(t, statePath)
			_, err = UnblockTask(root, "reader-cp-0", "", "provider replaced", "orchestrator-1")
			requireProviderOpsAtomicRefusal(t, statePath, before, err, "invalid dependency", scenario.retired)
			_, err = ClaimTask(root, "reader-cp-0", "code-planner-1")
			requireProviderOpsAtomicRefusal(t, statePath, before, err)
		})
	}
}

func TestProviderRetirementRefusalNamesEveryHolder(t *testing.T) {
	draftProvider := providerOpsTask("provider", "architecture-pair", models.TaskStatus("DRAFT_ARCHITECTURE"))
	released := claimedOnce(unstartedDraftConsumer("provider"))
	released.ID = "released"
	expanded := staleConsumerPlan(false)
	expanded.ID = "expanded"
	expandedChild := providerOpsTask("expanded-cp-0", "code-planning-pair", models.TaskStatusMerged)
	expandedChild.ParentTasks = []string{"expanded"}
	unstarted := unstartedDraftConsumer("provider")
	unstarted.ID = "unstarted"
	for _, tc := range []struct {
		name     string
		tasks    []models.Task
		want     []string
		released string // an unstarted holder the refused transaction must not touch
	}{
		{
			name:  "every live holder is named",
			tasks: []models.Task{draftProvider, released, expanded, expandedChild},
			want:  []string{"released", "expanded output[0]", "have live provider_dependencies declarations"},
		},
		{
			name:     "an unstarted draft is neither named nor blocked",
			tasks:    []models.Task{draftProvider, unstarted, released},
			want:     []string{"released has a live provider_dependencies declaration"},
			released: "unstarted",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root, statePath, _ := setupProviderOpsTest(t, tc.tasks...)
			before := replacementBytes(t, statePath)
			_, err := CancelTask(root, "provider", "reviewed retirement", "orchestrator-1")
			requireProviderOpsAtomicRefusal(t, statePath, before, err, tc.want...)
			if tc.released != "" && strings.Contains(err.Error(), tc.released) {
				t.Fatalf("refusal names unstarted draft %s: %v", tc.released, err)
			}
		})
	}
}

// Unstarted tasks may keep stale task-level declarations, but replan must not
// mint new work carrying one (it would be unclaimable with no wake).
func TestReplanRefusesCopyingStaleTaskLevelDeclaration(t *testing.T) {
	t.Parallel()
	// GIVEN a stale consumer plan whose own task-level declaration names the provider
	provider := providerOpsTask("provider", "architecture-pair", models.TaskStatus("DRAFT_ARCHITECTURE"))
	consumer := staleConsumerPlan(false)
	consumer.ProviderDependencies = providerOpsDependency("provider", 0)
	root, statePath, _ := setupProviderOpsTest(t, provider, consumer)
	if _, err := CancelTask(root, "provider", "reviewed retirement", "orchestrator-1"); err != nil {
		t.Fatalf("stale consumer plan blocked the provider's cancellation: %v", err)
	}

	// WHEN the consumer is replanned THEN the stale declaration is not copied
	before := replacementBytes(t, statePath)
	_, err := Replan(root, &ReplanInput{TaskID: "consumer", ChangedBy: "human"})
	requireProviderOpsAtomicRefusal(t, statePath, before, err, "provider_dependencies[0] names retired provider", "replan would copy that stale declaration")
}

// replaceCodePlanForTest replaces source with a same-pair code plan as the
// orchestrator does; deps become the replacement's depends_on.
func replaceCodePlanForTest(root, statePath, source, replacement, changed string, deps ...string) error {
	input := codePlanReplacementInput(replacement)
	input.DependsOn = deps
	return replaceTaskForTest(root, statePath, source, input, changed)
}

func codePlanReplacementInput(id string) AddTaskInput {
	return AddTaskInput{ID: id, RolePair: "code-planning-pair", Description: "re-authored code plan", SpecRef: "README.md", DoneWhen: "plan reviewed", Scope: "contract", Priority: 1}
}

// replaceTaskForTest replaces source with replacement as the orchestrator does.
func replaceTaskForTest(root, statePath, source string, replacement AddTaskInput, changed string) error {
	state, err := db.New(statePath).Read()
	if err != nil {
		return err
	}
	input := ReplaceTaskInput{SourceTaskID: source, Reason: "reviewed re-authoring", Changed: changed, Replacement: replacement}
	_, err = ReplaceTaskWithAuthorityAndOptions(root, input,
		models.AgentAuthority{ID: "orchestrator-1", Generation: testhelpers.TestAgentGeneration},
		LifecycleRequestOptions{RequestID: "replace-" + source, ExpectedTransition: models.TaskTransitionID(state.FindTask(source))})
	return err
}

// D-67 (I-445 shape): replace-task is how D-65 re-authors a stale draft
// consumer, and how a generated code plan is replaced. Each same-pair
// replacement must keep the architecture scope the payload cannot restate.
func TestReplaceTask_ReplacedCodePlanKeepsArchRef_I445(t *testing.T) {
	t.Parallel()
	// GIVEN a generated code plan and an unstarted draft consumer declaring
	// its provider's output 0, each carrying its architecture scope
	provider, child := transitionedLineagePlan("provider")
	child.ArchRef = "README.md#Scope 0"
	reader := generatedDraftConsumer("provider") // reader, reader-cp-0
	reader[1].ArchRef = "README.md#Scope 1"
	root, statePath, _ := setupProviderOpsTest(t, append([]models.Task{provider, child}, reader...)...)

	// WHEN the code plan is replaced
	if err := replaceCodePlanForTest(root, statePath, "provider-cp-0", "provider-cp-0-r1", ""); err != nil {
		t.Fatalf("replace-task of the code plan: %v", err)
	}

	// THEN the successor keeps the architecture scope
	if got := mustReadTask(t, statePath, "provider-cp-0-r1").ArchRef; got != "README.md#Scope 0" {
		t.Fatalf("replaced code plan arch_ref = %q, want README.md#Scope 0", got)
	}
	// AND the draft consumer's slot follows the successor instead of blocking
	// it for re-authoring (D-70; D-65 blocked it)
	if consumer := mustReadTask(t, statePath, "reader-cp-0"); consumer.Status != models.TaskStatusDraftCodingPlan {
		t.Fatalf("draft consumer status = %s, want DRAFT_CODING_PLAN", consumer.Status)
	}

	// WHEN the consumer is re-authored by replace-task, ordered after the
	// successor by a plain edge
	if err := replaceCodePlanForTest(root, statePath, "reader-cp-0", "reader-cp-0-r1", "provider-cp-0 was replaced by provider-cp-0-r1", "provider-cp-0-r1"); err != nil {
		t.Fatalf("replace-task of the consumer: %v", err)
	}

	// THEN the consumer's successor keeps its own architecture scope and edge
	successor := mustReadTask(t, statePath, "reader-cp-0-r1")
	if successor.ArchRef != "README.md#Scope 1" {
		t.Fatalf("re-authored consumer arch_ref = %q, want README.md#Scope 1", successor.ArchRef)
	}
	if !slices.Equal(successor.DependsOn, []string{"provider-cp-0-r1"}) {
		t.Fatalf("re-authored consumer depends_on = %v, want [provider-cp-0-r1]", successor.DependsOn)
	}
	if source := mustReadTask(t, statePath, "reader-cp-0"); source.Status != models.TaskStatusSuperseded {
		t.Fatalf("stale consumer status = %s, want SUPERSEDED", source.Status)
	}
}

// D-71: a persisted stale-provider refusal must not hide the plan from the
// orchestrator. Only its replan (or a hold) disposes of it, so it stays
// PLANNING_COMPLETE-eligible while the failure's other effects are unchanged.

type staleRefusalScenario struct {
	name    string
	blocker string
	setup   func(t *testing.T, passed bool) (root, statePath string)
}

func staleRefusalScenarios() []staleRefusalScenario {
	return []staleRefusalScenario{
		{
			name:    "replanned provider",
			blocker: staleProviderBlocker,
			setup: func(t *testing.T, passed bool) (string, string) {
				root, statePath, _ := setupProviderOpsTest(t, mergedProviderPlan(), staleConsumerPlan(passed))
				if _, err := Replan(root, &ReplanInput{TaskID: "provider", ChangedBy: "human"}); err != nil {
					t.Fatal(err)
				}
				return root, statePath
			},
		},
		{
			name:    "cancelled selected child",
			blocker: "output[0] declares provider provider whose selected child provider-cp-0 was retired",
			setup: func(t *testing.T, passed bool) (string, string) {
				provider, child := transitionedLineagePlan("provider")
				root, statePath, _ := setupProviderOpsTest(t, provider, child, staleConsumerPlan(passed))
				if _, err := CancelTask(root, child.ID, "reviewed retirement", "orchestrator-1"); err != nil {
					t.Fatal(err)
				}
				return root, statePath
			},
		},
	}
}

func transitionFailedEvents(task *models.Task) int {
	count := 0
	for _, entry := range task.History {
		if entry.Event == models.TaskEventTransitionFailed {
			count++
		}
	}
	return count
}

func TestStaleProviderRefusalStaysRoutedToOrchestrator(t *testing.T) {
	for _, scenario := range staleRefusalScenarios() {
		for _, passed := range []bool{false, true} {
			name, wantClass := scenario.name+"/unreviewed consumer", models.PlanHandoffNeedsReview
			if passed {
				name, wantClass = scenario.name+"/passed consumer", models.PlanHandoffNeedsReconciliation
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				// GIVEN a stale consumer whose hand-off an operator pass refused
				root, statePath := scenario.setup(t, passed)
				if _, err := ExecuteTransitionsReportWith(root, "manual", AdmitOperator); err != nil {
					t.Fatal(err)
				}
				domain, err := LoadPlanHandoffDomain(root)
				if err != nil {
					t.Fatal(err)
				}
				state := readClaimStateForTest(t, statePath)
				if failures := domain.Failures(state, state.FindTask("consumer")); len(failures) != 1 || failures[0].Class != string(handoffOutputRefusal) {
					t.Fatalf("precondition: stale refusal not persisted as output_validation: %+v", failures)
				}

				// THEN the plan still routes to the orchestrator for its replan
				if !domain.PlanningCompleteEligible(state, state.FindTask("consumer")) {
					t.Fatal("persisted stale-provider refusal hid the plan from PLANNING_COMPLETE")
				}
				if class, blocker := domain.Classify(state, state.FindTask("consumer")); class != wantClass || !strings.Contains(blocker, scenario.blocker) {
					t.Fatalf("Classify = (%q, %q), want (%q, containing %q)", class, blocker, wantClass, scenario.blocker)
				}

				// AND automatic reviewed admission neither retries nor generates
				if _, err := ExecuteTransitionsReportWith(root, "manual", AdmitReviewed); err != nil {
					t.Fatal(err)
				}
				state = readClaimStateForTest(t, statePath)
				if n := transitionFailedEvents(state.FindTask("consumer")); n != 1 {
					t.Fatalf("reviewed pass retried the refused hand-off: %d transition_failed events, want 1", n)
				}
				if state.FindTask("consumer-cp-0") != nil {
					t.Fatal("reviewed pass generated a child from a stale declaration")
				}

				// WHEN the orchestrator holds it, THEN routing ends until the hold is cleared
				if _, err := RecordPlanCheck(root, PlanCheckInput{TaskID: "consumer", Action: PlanCheckActionHold, Ask: "confirm the provider successor", Authority: orchestratorAuthority()}); err != nil {
					t.Fatal(err)
				}
				state = readClaimStateForTest(t, statePath)
				if domain.PlanningCompleteEligible(state, state.FindTask("consumer")) {
					t.Fatal("held stale consumer still wakes PLANNING_COMPLETE")
				}
				if _, err := RecordPlanCheck(root, PlanCheckInput{TaskID: "consumer", Action: PlanCheckActionClear, ChangedBy: "human"}); err != nil {
					t.Fatal(err)
				}

				// WHEN the orchestrator replans it, THEN routing ends for good
				if _, err := Replan(root, &ReplanInput{TaskID: "consumer", ChangedBy: "orchestrator-1", Reason: "re-author against the provider successor"}); err != nil {
					t.Fatalf("stale consumer could not be replanned: %v", err)
				}
				state = readClaimStateForTest(t, statePath)
				if domain.PlanningCompleteEligible(state, state.FindTask("consumer")) {
					t.Fatal("replanned stale consumer still wakes PLANNING_COMPLETE")
				}
			})
		}
	}
}

// Guard: a refusal with no stale provider still suppresses the wake, as
// before D-71; only input repair re-admits it.
func TestOrdinaryHandoffRefusalStillSuppressesPlanningComplete(t *testing.T) {
	t.Parallel()
	// GIVEN a passed plan whose selected inputs name a missing upstream
	plan := providerOpsTask("plan", "code-planning-pair", models.TaskStatusMerged)
	plan.PlanCheck = &models.PlanCheck{Verdict: models.PlanCheckPassed, By: "orchestrator-1", At: time.Now().UTC()}
	output := providerOpsOutput()
	output.InheritInputs = &models.InheritInputs{Mode: models.InheritModeSelected, Selections: []models.InputSelection{{UpstreamTask: "absent", Outputs: []int{0}}}}
	plan.Output = []models.OutputEntry{output}
	root, statePath, _ := setupProviderOpsTest(t, plan)

	// WHEN a reviewed pass refuses it
	if _, err := ExecuteTransitionsReportWith(root, "manual", AdmitReviewed); err != nil {
		t.Fatal(err)
	}

	// THEN the refusal is outstanding and the plan does not wake PLANNING_COMPLETE
	domain, err := LoadPlanHandoffDomain(root)
	if err != nil {
		t.Fatal(err)
	}
	state := readClaimStateForTest(t, statePath)
	if failures := domain.Failures(state, state.FindTask("plan")); len(failures) != 1 || failures[0].Class != string(handoffInputRefusal) {
		t.Fatalf("precondition: selective-inheritance refusal not persisted: %+v", failures)
	}
	if domain.PlanningCompleteEligible(state, state.FindTask("plan")) {
		t.Fatal("an ordinary refusal with unchanged inputs re-woke PLANNING_COMPLETE")
	}
}
