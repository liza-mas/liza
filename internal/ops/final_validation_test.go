package ops

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/pipeline"
)

func finalSuiteConfig(commands ...models.DeferredValidationCommand) *models.DeferredValidationConfig {
	suites := make([]models.FinalValidationSuite, 0, len(commands))
	for _, command := range commands {
		suites = append(suites, models.FinalValidationSuite{Command: command.Command, TimeoutSeconds: command.TimeoutSeconds})
	}
	return &models.DeferredValidationConfig{FinalSuites: &suites}
}

func TestFinalSuiteRunsWithoutDeferralsAndCarriesOnlyUnchangedInputs(t *testing.T) {
	t.Parallel()
	f := newDVFixture(t, map[string]string{"value.txt": "ok\n"})
	check, executions := dvCounted(t, dvCheckValue)
	config := finalSuiteConfig(check)
	config.InertPaths = []string{"docs/**"}
	f.deferredConfig(config)
	first := onlyBatch(t, f.run(false))
	requireResult(t, first, 0, models.DeferredValidationResultPassed, "")
	if executions() != 1 || len(f.ledger().Deferrals) != 0 {
		t.Fatal("configured suite must run once with zero deferrals")
	}

	f.merge("docs", map[string]string{"docs/notes.md": "note\n"})
	carried := onlyBatch(t, f.run(false))
	requireResult(t, carried, 0, models.DeferredValidationResultCarriedForward, first.Commit)
	if executions() != 1 || carried.Results[0].ReuseReason == "" {
		t.Fatal("carried evidence must identify why the prior execution applies")
	}

	f.merge("production", map[string]string{"value.txt": "broken\n"})
	failed := onlyBatch(t, f.run(false))
	requireResult(t, failed, 0, models.DeferredValidationResultFailed, "")
	f.merge("docs-again", map[string]string{"docs/notes.md": "other note\n"})
	requireResult(t, onlyBatch(t, f.run(false)), 0, models.DeferredValidationResultFailed, "")
}

func TestFinalSuiteSharesADeferredCommandExecution(t *testing.T) {
	t.Parallel()
	f := newDVFixture(t, map[string]string{"value.txt": "ok\n"})
	check, executions := dvCounted(t, dvCheckValue)
	f.deferredConfig(finalSuiteConfig(check, check))
	f.merge("deferring-task", map[string]string{"feature.txt": "feature\n"}, check)
	batch := onlyBatch(t, f.run(false))
	if len(batch.Results) != 1 || executions() != 1 {
		t.Fatalf("want one execution for the shared command, got %d results and %d executions", len(batch.Results), executions())
	}
}

func TestDeferredAndFinalSuiteRetainsTimeoutAttribution(t *testing.T) {
	t.Parallel()
	f := newDVFixture(t, map[string]string{"value.txt": "ok\n"})
	check := dvCommand(`if test "$(cat value.txt)" != ok; then sleep 30; fi`, 1)
	f.deferredConfig(finalSuiteConfig(check))
	f.merge("deferred", map[string]string{"feature.txt": "feature\n"}, check)
	requireResult(t, onlyBatch(t, f.run(false)), 0, models.DeferredValidationResultPassed, "")
	f.merge("goal-change", map[string]string{"value.txt": "broken\n"})
	batch := onlyBatch(t, f.run(false))
	requireResult(t, batch, 0, models.DeferredValidationResultFailed, "")
	if batch.Results[0].CompletedFailure || len(batch.Culprits) != 1 || batch.Culprits[0].TaskID != "goal-change" {
		t.Fatalf("shared suite must preserve attribution and keep the timeout non-excusable: %#v", batch)
	}
}

func TestPeriodicDeferredBatchIncludesConfiguredFinalSuites(t *testing.T) {
	t.Parallel()
	f := newDVFixture(t, map[string]string{"value.txt": "ok\n"})
	final := dvCommand("test -r value.txt", 60)
	deferred := dvCommand(dvCheckValue, 60)
	config := finalSuiteConfig(final)
	config.BatchEveryMerges = 1
	f.deferredConfig(config)
	f.merge("deferred", map[string]string{"feature.txt": "feature\n"}, deferred)
	var batch models.DeferredValidationBatch
	started, err := startDeferredValidationIfDueWith(f.root, func(string) error {
		batch = onlyBatch(t, f.run(false))
		return nil
	})
	if err != nil || !started {
		t.Fatalf("periodic trigger = %t, %v", started, err)
	}
	if len(batch.Results) != 2 || batch.Results[1].CommandSHA256 != final.CommandSHA256 {
		t.Fatalf("periodic runner lost configured final-suite work: %#v", batch.Results)
	}
}

func TestFinalSuiteUnavailableAttemptSupersedesAnOlderPass(t *testing.T) {
	t.Parallel()
	f := newDVFixture(t, map[string]string{"value.txt": "ok\n"})
	flag := filepath.Join(t.TempDir(), "force-timeout")
	check := dvCommand(fmt.Sprintf("if test -f %q; then sleep 30; fi", flag), 1)
	config := finalSuiteConfig(check)
	config.InertPaths = []string{"docs/**"}
	f.deferredConfig(config)
	requireResult(t, onlyBatch(t, f.run(false)), 0, models.DeferredValidationResultPassed, "")
	if err := os.WriteFile(flag, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	requireResult(t, onlyBatch(t, f.run(true)), 0, models.DeferredValidationResultUnavailable, "")
	f.merge("docs", map[string]string{"docs/notes.md": "note\n"})
	requireResult(t, onlyBatch(t, f.run(false)), 0, models.DeferredValidationResultUnavailable, "")
}

func TestFinalSuiteGatesRepairedGlobalCompletion(t *testing.T) {
	t.Parallel()
	const head = "repaired-head"
	capability := pipeline.SlicedIntegrationCapability{Available: true}
	state := readyGlobalProgressState(head)
	addGlobalClean(state, 1, "original")
	lifecycle := state.Goal.Integration
	lifecycle.GlobalGenerations[0].Verdict = models.IntegrationAnalysisVerdictFindings
	repair := progressCoding("repair", "global-1")
	state.Tasks = append(state.Tasks, repair)
	decision := evaluateProgress(t, state, capability, head)
	if decision.GlobalRequest == nil || decision.GlobalRequest.Generation != 2 {
		t.Fatalf("missing config must preserve the generation request: %#v", decision)
	}
	addGlobalClean(state, 2, head)
	lifecycle.Closure = &models.IntegrationClosure{Status: models.IntegrationClosureStatusClean, Generation: 2, AnalysisKey: "global:2", SourceCommit: head}
	for _, config := range []*models.DeferredValidationConfig{nil, finalSuiteConfig()} {
		state.Config.DeferredValidation = config
		decision := evaluateProgress(t, state, capability, head)
		if decision.IntegrationComplete || decision.Blocked == nil || decision.Blocked.Code != string(integrationProgressBlockedFinalSuiteConfig) {
			t.Fatalf("missing or empty config certified repaired HEAD: %#v", decision)
		}
	}
	check := dvCommand("test -r source.go", 60)
	state.Config.DeferredValidation = finalSuiteConfig(check)
	decision = evaluateProgress(t, state, capability, head)
	if decision.IntegrationComplete || (deferredValidationPlatformSupported() && decision.DeferredValidationRequest != head) {
		t.Fatalf("configured suite with no result must hold completion and request a batch where supported: %#v", decision)
	}

	if waiting, blocked := deferredValidationGateOnPlatform(state, head, false); waiting != nil || blocked == nil || blocked.Code != string(integrationProgressBlockedDeferredPlatform) {
		t.Fatalf("unsupported host should give an actionable block, waiting=%v blocked=%v", waiting, blocked)
	}
	lifecycle.DeferredValidation = &models.DeferredValidationLedger{Batches: []models.DeferredValidationBatch{{
		ID: 1, Commit: head, Status: models.DeferredValidationBatchPassed,
		Results: []models.DeferredValidationResult{{CommandSHA256: check.CommandSHA256, Status: models.DeferredValidationResultPassed}},
	}}}
	if waiting, blocked := deferredValidationGateOnPlatform(state, head, false); waiting != nil || blocked != nil {
		t.Fatalf("supported-host pass must cover HEAD on unsupported host, waiting=%v blocked=%v", waiting, blocked)
	}
	if decision := evaluateProgress(t, state, capability, head); !decision.IntegrationComplete {
		t.Fatalf("covered final suites must release clean closure: %#v", decision)
	}
}

func TestFinalSuiteExcuseIsBoundToOneCompleteFailure(t *testing.T) {
	t.Parallel()
	f := newDVFixture(t, map[string]string{"value.txt": "existing failure\n"})
	check := dvCommand(`cat value.txt; exit 1`, 30)
	f.deferredConfig(finalSuiteConfig(check))
	f.modify(func(state *models.State) { state.Goal.BaseCommit = &f.base })
	first := onlyBatch(t, f.run(false))
	requireResult(t, first, 0, models.DeferredValidationResultFailed, "")
	excuse := models.FinalValidationExcuse{
		BatchID: first.ID, Commit: first.Commit, CommandSHA256: check.CommandSHA256,
		OutputSHA256: first.Results[0].OutputSHA256, Reviewer: "independent-reviewer", Evidence: "same named failure on the baseline",
	}
	bad := excuse
	bad.OutputSHA256 = strings.Repeat("e", 64)
	if err := ExcuseFinalValidationFailure(f.root, bad); err == nil {
		t.Fatal("an exception for a different output was accepted")
	}
	if err := ExcuseFinalValidationFailure(f.root, excuse); err != nil {
		t.Fatal(err)
	}
	state, err := f.bb.Read()
	if err != nil {
		t.Fatal(err)
	}
	if waiting, blocked := deferredValidationGate(state, first.Commit); waiting != nil || blocked != nil {
		t.Fatalf("accepted unrelated failure did not cover suite, waiting=%v blocked=%v", waiting, blocked)
	}
	f.merge("repair", map[string]string{"value.txt": "existing failure\nnew failure\n"})
	second := onlyBatch(t, f.run(false))
	state, err = f.bb.Read()
	if err != nil {
		t.Fatal(err)
	}
	if _, blocked := deferredValidationGate(state, second.Commit); blocked == nil || blocked.Code != string(integrationProgressBlockedDeferredFailed) {
		t.Fatalf("new failure behind the unrelated failure did not block: %v", blocked)
	}
	if len(state.Discovered) != 2 {
		t.Fatalf("want both unattributed failures routed, got %d discoveries", len(state.Discovered))
	}
	if err := ExcuseFinalValidationFailure(f.root, excuse); err == nil {
		t.Fatal("an exception for a stale batch was accepted")
	}
}

func TestFinalSuiteIncompleteResultsAreNotExcusable(t *testing.T) {
	t.Parallel()
	for name, command := range map[string]string{
		"timeout":         `echo unrelated-failure; sleep 30`,
		"no dependency":   `echo unrelated-failure; missing_suite_command_for_fixture`,
		"output overflow": `yes unrelated-failure`,
		"signal exit":     `echo unrelated-failure; exit 137`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newDVFixture(t, map[string]string{"value.txt": "baseline\n"})
			check := dvCommand(command, 1)
			f.deferredConfig(finalSuiteConfig(check))
			batch := onlyBatch(t, f.run(false))
			requireResult(t, batch, 0, models.DeferredValidationResultUnavailable, "")
			if batch.Status != models.DeferredValidationBatchInfraFailed || batch.Results[0].CompletedFailure {
				t.Fatal("the suite did not complete and cannot supply failure evidence")
			}
			state, err := f.bb.Read()
			if err != nil {
				t.Fatal(err)
			}
			if len(state.Discovered) != 1 || len(batch.Culprits) != 1 ||
				batch.Culprits[0].Reason != string(deferredValidationUnattributedIncompleteSuite) {
				t.Fatal("an incomplete final suite must route an unattributed discovery")
			}
			excuse := models.FinalValidationExcuse{
				BatchID: batch.ID, Commit: batch.Commit, CommandSHA256: check.CommandSHA256,
				OutputSHA256: batch.Results[0].OutputSHA256, Reviewer: "reviewer", Evidence: "unrelated-failure",
			}
			if err := ExcuseFinalValidationFailure(f.root, excuse); err == nil {
				t.Fatal("an incomplete suite was excused")
			}
		})
	}
}
