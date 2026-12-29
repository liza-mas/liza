package ops

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// A forced final-suite rerun that dies after a pass at the same HEAD leaves
// its runner record and releases the lock. The gate waits on that record and
// the pass keeps a non-forced runner from claiming, so nothing would ever clear
// it: the next start retires it as a died attempt. That attempt is now the
// latest batch at HEAD and covers nothing, so the start retries, and only the
// retry's pass covers HEAD again.
func TestFinalSuiteDeadForcedRerunAfterPassIsRecovered(t *testing.T) {
	t.Parallel()
	f := newDVFixture(t, map[string]string{"value.txt": "ok\n"})
	f.deferredConfig(finalSuiteConfig(dvCommand(dvCheckValue, 60)))
	pass := onlyBatch(t, f.run(false))
	requireResult(t, pass, 0, models.DeferredValidationResultPassed, "")
	f.setRunner(&models.DeferredValidationRunner{Token: "dead-forced-rerun", PID: 1, Commit: pass.Commit, StartedAt: time.Now().UTC(), Forced: true})
	state, err := f.bb.Read()
	if err != nil {
		t.Fatal(err)
	}
	if waiting, _ := deferredValidationGate(state, pass.Commit); waiting == nil {
		t.Fatal("fixture: the gate must wait on the forced rerun's record")
	}

	var spawned bool
	var retry *RunDeferredValidationResult
	started, err := startDeferredValidationIfDueWith(f.root, func(string) error {
		spawned = true
		// The died attempt holds no verdict: until the retry runs, the gate
		// still holds completion.
		current, readErr := f.bb.Read()
		if readErr != nil {
			return readErr
		}
		if waiting, blocked := deferredValidationGate(current, pass.Commit); waiting == nil && blocked == nil {
			t.Error("the gate cleared on a died attempt before any retry ran")
		}
		retry = f.run(false)
		return nil
	})
	if err != nil || !started || !spawned {
		t.Fatalf("start with a dead runner record = %t (spawned %t), %v; want it retired and a retry started", started, spawned, err)
	}
	ledger := f.ledger()
	if ledger.Runner != nil {
		t.Fatalf("runner record = %#v, want it retired", ledger.Runner)
	}
	if len(ledger.Batches) != 3 || ledger.Batches[1].Status != models.DeferredValidationBatchAborted || ledger.Batches[1].Reason != string(deferredValidationReasonRunnerDied) {
		t.Fatalf("batches = %#v, want the pass, the died attempt and the retry", ledger.Batches)
	}
	// The died attempt keeps the operator's force for the run report; the
	// retry is not forced.
	if !ledger.Batches[1].Forced || ledger.Batches[2].Forced {
		t.Fatalf("forced = died attempt %t, retry %t; want only the died attempt forced", ledger.Batches[1].Forced, ledger.Batches[2].Forced)
	}
	requireResult(t, onlyBatch(t, retry), 0, models.DeferredValidationResultCarriedForward, pass.Commit)
	if latest := ledger.Batches[2]; latest.Commit != pass.Commit || latest.Status != models.DeferredValidationBatchPassed {
		t.Fatalf("latest batch = %#v, want the retry's pass at HEAD", latest)
	}
	if state, err = f.bb.Read(); err != nil {
		t.Fatal(err)
	}
	if waiting, blocked := deferredValidationGate(state, pass.Commit); waiting != nil || blocked != nil {
		t.Fatalf("gate after the retry: waiting=%v blocked=%v; want HEAD covered by its pass", waiting, blocked)
	}
}

// A forced rerun the operator aborted, whose runner then died before
// publishing, is retired as the operator's abort, not as a died attempt: no
// trigger or ordinary run retries it at that HEAD, the gate names the abort,
// the earlier pass stays recorded, and only a forced run executes again.
func TestFinalSuiteDeadAbortedForcedRerunStaysAborted(t *testing.T) {
	t.Parallel()
	f := newDVFixture(t, map[string]string{"value.txt": "ok\n"})
	f.deferredConfig(finalSuiteConfig(dvCommand(dvCheckValue, 60)))
	pass := onlyBatch(t, f.run(false))
	requireResult(t, pass, 0, models.DeferredValidationResultPassed, "")
	f.setRunner(&models.DeferredValidationRunner{
		Token: "dead-aborted-rerun", PID: 1, Commit: pass.Commit, StartedAt: time.Now().UTC(), Forced: true,
		Abort: &models.DeferredValidationAbort{Ruling: "stop the rerun", RequestedAt: time.Now().UTC()},
	})

	started, err := startDeferredValidationIfDueWith(f.root, func(string) error {
		t.Error("spawned a runner for a HEAD whose batch the operator aborted")
		return nil
	})
	if err != nil || started {
		t.Fatalf("start with a dead aborted record = %t, %v; want it retired and nothing started", started, err)
	}
	ledger := f.ledger()
	if ledger.Runner != nil {
		t.Fatalf("runner record = %#v, want it retired", ledger.Runner)
	}
	if len(ledger.Batches) != 2 || ledger.Batches[0].Status != models.DeferredValidationBatchPassed || !deferredAbortedByOperator(&ledger.Batches[1]) {
		t.Fatalf("batches = %#v, want the pass kept and the rerun recorded as the operator's abort", ledger.Batches)
	}
	if !ledger.Batches[1].Forced {
		t.Fatalf("retired batch = %#v, want the operator's force kept", ledger.Batches[1])
	}
	state, err := f.bb.Read()
	if err != nil {
		t.Fatal(err)
	}
	if _, blocked := deferredValidationGate(state, pass.Commit); blocked == nil || blocked.Code != string(integrationProgressBlockedDeferredAborted) {
		t.Fatalf("gate after the retirement = %#v, want it blocked on the operator's abort", blocked)
	}
	if result := f.run(false); result.Outcome != "skipped" || result.Reason != string(deferredValidationSkipAborted) {
		t.Fatalf("ordinary run after the abort = %#v, want skipped as aborted", result)
	}

	requireResult(t, onlyBatch(t, f.run(true)), 0, models.DeferredValidationResultPassed, "")
	if state, err = f.bb.Read(); err != nil {
		t.Fatal(err)
	}
	if waiting, blocked := deferredValidationGate(state, pass.Commit); waiting != nil || blocked != nil {
		t.Fatalf("gate after the forced run: waiting=%v blocked=%v; want HEAD covered by its pass", waiting, blocked)
	}
}

// The same record under a live runner's lock is not taken for dead: nothing
// starts and the record stays.
func TestFinalSuiteLiveForcedRerunIsNotRecovered(t *testing.T) {
	t.Parallel()
	f := newDVFixture(t, map[string]string{"value.txt": "ok\n"})
	f.deferredConfig(finalSuiteConfig(dvCommand(dvCheckValue, 60)))
	pass := onlyBatch(t, f.run(false))
	f.setRunner(&models.DeferredValidationRunner{Token: "live-forced-rerun", PID: os.Getpid(), Commit: pass.Commit, StartedAt: time.Now().UTC()})
	holdRunnerLock(t, f.root)

	started, err := startDeferredValidationIfDueWith(f.root, func(string) error {
		t.Error("spawned a runner while the lock is held")
		return nil
	})
	if err != nil || started {
		t.Fatalf("start under a live runner = %t, %v; want nothing started", started, err)
	}
	if result := f.run(false); result.Outcome != "skipped" || result.Reason != "runner_active" {
		t.Fatalf("runner under a live lock = %#v, want runner_active", result)
	}
	if ledger := f.ledger(); ledger.Runner == nil || ledger.Runner.Token != "live-forced-rerun" || len(ledger.Batches) != 1 {
		t.Fatalf("ledger = %#v, want the live record and the pass untouched", ledger)
	}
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

// Settling a dead runner whose abort the operator recorded keeps the abort:
// the batch ends aborted_by_operator, not runner_settled_by_operator, so no
// ordinary run retries it at that HEAD and only a forced run executes again.
func TestSettleDeadAbortedRunnerStaysAborted(t *testing.T) {
	t.Parallel()
	f := newDVFixture(t, map[string]string{"value.txt": "ok\n"})
	f.deferredConfig(finalSuiteConfig(dvCommand(dvCheckValue, 60)))
	pass := onlyBatch(t, f.run(false))
	f.setRunner(&models.DeferredValidationRunner{
		Token: "dead-aborted-unsettled", PID: 1, Commit: pass.Commit, StartedAt: time.Now().UTC(), Unsettled: "processes may outlive the runner", Forced: true,
		Abort: &models.DeferredValidationAbort{Ruling: "stop the rerun", RequestedAt: time.Now().UTC()},
	})
	if _, err := SettleDeferredValidation(f.root, "operator confirmed the processes are gone"); err != nil {
		t.Fatalf("SettleDeferredValidation: %v", err)
	}
	ledger := f.ledger()
	if ledger.Runner != nil || len(ledger.Batches) != 2 || !deferredAbortedByOperator(&ledger.Batches[1]) || !ledger.Batches[1].Forced {
		t.Fatalf("ledger after the settle = runner %#v, batches %#v; want the abort recorded", ledger.Runner, ledger.Batches)
	}
	if result := f.run(false); result.Outcome != "skipped" || result.Reason != string(deferredValidationSkipAborted) {
		t.Fatalf("ordinary run after the settled abort = %#v, want skipped as aborted", result)
	}
}

// A run that finds a dead runner's record while work is halted leaves the
// record for a run after the halt: retiring it under the halt and claiming
// after a resume would bypass the schedule read with the record in place.
func TestDeferredValidationRunUnderHaltLeavesDeadRunnerRecord(t *testing.T) {
	t.Parallel()
	f := newDVFixture(t, map[string]string{"value.txt": "ok\n"})
	f.deferredConfig(finalSuiteConfig(dvCommand(dvCheckValue, 60)))
	pass := onlyBatch(t, f.run(false))
	f.setRunner(&models.DeferredValidationRunner{
		Token: "dead-aborted-rerun", PID: 1, Commit: pass.Commit, StartedAt: time.Now().UTC(),
		Abort: &models.DeferredValidationAbort{Ruling: "stop the rerun", RequestedAt: time.Now().UTC()},
	})
	if err := f.setMode(models.SystemModePaused); err != nil {
		t.Fatal(err)
	}
	if result := f.run(false); result.Outcome != "skipped" || result.Reason != string(deferredValidationSkipHalted) {
		t.Fatalf("run under a halt = %#v, want skipped as halted", result)
	}
	if ledger := f.ledger(); ledger.Runner == nil || ledger.Runner.Token != "dead-aborted-rerun" || len(ledger.Batches) != 1 {
		t.Fatalf("ledger under a halt = %#v, want the record and the pass untouched", ledger)
	}
	if err := f.setMode(models.SystemModeRunning); err != nil {
		t.Fatal(err)
	}
	if result := f.run(false); result.Outcome != "skipped" || result.Reason != string(deferredValidationSkipAborted) {
		t.Fatalf("run after the halt = %#v, want the record retired as the abort and nothing run", result)
	}
}

// A forced runner's record says it was forced, so whoever retires it records
// the operator's force; an ordinary runner's does not.
func TestDeferredValidationClaimRecordsForce(t *testing.T) {
	t.Parallel()
	f := newDVFixture(t, map[string]string{"value.txt": "ok\n"})
	f.deferredConfig(finalSuiteConfig(dvCommand(dvCheckValue, 60)))
	pass := onlyBatch(t, f.run(false))
	for _, force := range []bool{true, false} {
		r := &deferredValidationRunner{root: f.root, bb: f.bb, follows: true}
		if _, err := r.claim(pass.Commit, force); err != nil {
			t.Fatalf("claim(force=%t): %v", force, err)
		}
		if runner := f.ledger().Runner; runner == nil || runner.Forced != force {
			t.Fatalf("claim(force=%t) record = %#v", force, runner)
		}
		_ = r.batch.Release()
	}
}

// A forced runner whose step left processes publishes its forced batch and
// keeps its record as an unsettled fence: settling that fence records one
// more batch, which must not count the operator's force a second time.
func TestSettlePublishedForcedUnstoppableBatchCountsTheForceOnce(t *testing.T) {
	t.Parallel()
	f := newDVFixture(t, map[string]string{"value.txt": "ok\n"})
	f.deferredConfig(finalSuiteConfig(dvCommand(dvCheckValue, 60)))
	pass := onlyBatch(t, f.run(false))
	r := &deferredValidationRunner{root: f.root, bb: f.bb, follows: true}
	token, err := r.claim(pass.Commit, true)
	if err != nil {
		t.Fatal(err)
	}
	r.orphaned = true
	if _, err := r.publish(token, models.DeferredValidationBatch{
		Commit: pass.Commit, StartedAt: time.Now().UTC(), FinishedAt: time.Now().UTC(), Forced: true,
		Status: models.DeferredValidationBatchAborted, Reason: string(deferredValidationReasonUnstoppable),
	}); err != nil {
		t.Fatal(err)
	}
	_ = r.batch.Release()
	if _, err := SettleDeferredValidation(f.root, "operator confirmed the processes are gone"); err != nil {
		t.Fatalf("SettleDeferredValidation: %v", err)
	}
	forced := 0
	for _, batch := range f.ledger().Batches {
		if batch.Forced {
			forced++
		}
	}
	if ledger := f.ledger(); ledger.Runner != nil || len(ledger.Batches) != 3 || forced != 1 || !ledger.Batches[1].Forced {
		t.Fatalf("batches = %#v; want the published batch alone forced", ledger.Batches)
	}
}
