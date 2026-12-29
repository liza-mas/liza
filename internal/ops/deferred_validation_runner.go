package ops

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/liza-mas/liza/internal/alerts"
	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/filelock"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/toolresult"
)

// Deferred validation runner lifecycle: the OS-lock claim, halt and operator
// abort watch, and ledger publication (ADR-0204).

// DeferredValidationScheduledFlag is the hidden flag of `deferred-validation
// run` that only a spawned runner passes (RunDeferredValidationOptions.Scheduled).
const DeferredValidationScheduledFlag = "scheduled"

// RunDeferredValidationOptions configures one runner invocation.
type RunDeferredValidationOptions struct {
	// Force retries a batch at a HEAD whose latest batch failed, was aborted
	// by the operator or whose attempts are exhausted, and executes every
	// command: nothing is carried forward or skipped as known red.
	Force bool
	// Scheduled marks a runner the engine spawned: its first run follows the
	// batch schedule, where an operator's is explicit.
	Scheduled bool
}

// RunDeferredValidationResult reports what one invocation did.
type RunDeferredValidationResult struct {
	Outcome string                           `json:"outcome"`
	Reason  string                           `json:"reason,omitempty"`
	Batches []models.DeferredValidationBatch `json:"batches,omitempty"`
}

// RunDeferredValidation runs batches while one is wanted at the current
// integration HEAD, at most deferredValidationMaxRunsPerCall per invocation.
func RunDeferredValidation(ctx context.Context, projectRoot string, opts RunDeferredValidationOptions) (*RunDeferredValidationResult, error) {
	return runDeferredValidation(ctx, projectRoot, opts, deferredValidationHooks{
		reap: reapProcessGroup, platformSupported: deferredValidationPlatformSupported(),
	})
}

func runDeferredValidation(ctx context.Context, projectRoot string, opts RunDeferredValidationOptions, hooks deferredValidationHooks) (*RunDeferredValidationResult, error) {
	// The runner may be started by an operator as well as by a supervisor, so
	// it withholds denied host variables itself before any lane runs (ADR-0213).
	if _, err := WithholdDeniedEnvironment(projectRoot); err != nil {
		return nil, err
	}
	if !hooks.platformSupported {
		return nil, &PreconditionError{Reason: fmt.Sprintf("deferred-validation batches are not supported on %s: the runner cannot establish that a command's descendants ended; run the batch from a supported host or retire the command", runtime.GOOS)}
	}
	dir := deferredValidationDir(projectRoot)
	if err := os.MkdirAll(dir, deferredValidationDirMode); err != nil {
		return nil, err
	}
	held, acquired, err := filelock.New(filepath.Join(dir, deferredValidationRunnerLockName)).TryHold(lockLabelDeferredValidationRun)
	if err != nil {
		return nil, err
	}
	if !acquired {
		return &RunDeferredValidationResult{Outcome: string(deferredValidationOutcomeSkipped), Reason: string(deferredValidationSkipRunnerActive)}, nil
	}

	r := &deferredValidationRunner{
		root:     projectRoot,
		dir:      dir,
		bb:       db.For(paths.New(projectRoot).StatePath()),
		lockFile: held.File(),
		outputs:  openDeferredValidationOutputs(projectRoot),
		mask:     acceptanceExecutionMask(os.Environ()),
		follows:  deferredValidationLockFollowsChildren(held),
		reap:     hooks.reap,
		log:      hooks.log,
	}
	if r.log == nil {
		r.log = os.Stderr
	}
	defer r.release(held)
	result := &RunDeferredValidationResult{Outcome: string(deferredValidationOutcomeSkipped)}
	if err := r.recoverPredecessor(); errors.Is(err, errDeferredValidationHalted) {
		result.Reason = string(deferredValidationSkipHalted)
		return result, nil
	} else if err != nil {
		return result, err
	}
	for run := 0; run < deferredValidationMaxRunsPerCall; run++ {
		state, err := r.bb.Read()
		if err != nil {
			return result, err
		}
		head, err := ResolveIntegrationHEAD(projectRoot, state.Config.IntegrationBranch)
		if err != nil {
			return result, err
		}
		if run > 0 && head == result.Batches[len(result.Batches)-1].Commit {
			// Catch-up follows a moved HEAD only. Retrying the same HEAD at once
			// would repeat the same environment; the next merge or
			// reconciliation reconsiders it within the attempt cap.
			return result, nil
		}
		force := opts.Force && run == 0
		wanted, reason, err := deferredValidationWanted(projectRoot, state, head, force, run == 0 && !opts.Scheduled)
		if err != nil {
			return result, err
		}
		if !wanted {
			result.Reason = reason
			return result, nil
		}
		token, err := r.claim(head, force)
		if err != nil {
			if errors.Is(err, errDeferredValidationHalted) {
				result.Reason = string(deferredValidationSkipHalted)
				return result, nil
			}
			return result, err
		}
		batch := r.execute(ctx, state, head, token, force)
		published, err := r.publish(token, batch)
		if err != nil {
			return result, err
		}
		result.Outcome = string(deferredValidationOutcomeRan)
		result.Batches = append(result.Batches, published)
		if r.isOrphaned() {
			result.Reason = published.Reason
			return result, &PreconditionError{Reason: fmt.Sprintf("a deferred-validation step left processes that could not be stopped; the runner record stays unsettled: confirm none still runs, then run %s", brand.Command(deferredValidationOperation, string(rulingActionSettle)))}
		}
		if published.Status == models.DeferredValidationBatchAborted {
			result.Reason = published.Reason
			return result, nil
		}
	}
	return result, nil
}

type deferredValidationRunner struct {
	root string
	// dir holds the lane worktrees (laneWorktree).
	dir      string
	bb       *db.Blackboard
	lockFile *os.File
	// batch is the lock behind the record this invocation wrote; nil before.
	batch *filelock.Held
	// outputs keeps failed commands' full masked output; nil when the store
	// cannot open, which costs the reference, never the verdict.
	outputs *toolresult.Store
	mask    func(string) string
	follows bool
	reap    func(pid int, wait time.Duration) bool
	log     io.Writer

	// setupMu makes lanes prepare one at a time: setup commands of one
	// project share tool state (a package manager's cache or temp files)
	// and race when run together (D-223).
	setupMu sync.Mutex

	// mu serialises the fence below with every process start, so no lane
	// starts a process once another lane set it.
	mu sync.Mutex
	// orphaned is set once a step's descendants could not be shown to have
	// ended; no further process starts and the lock stays with them.
	orphaned bool
	// ended is set once a lane ended the current batch (halt, orphaned step,
	// admission slot abort): no lane starts admitted work any more, while a
	// step already running finishes and keeps its result.
	ended bool
	// abortReason names why the current batch ended when that was not a halt
	// or stop: a probe's admission slot, or an operator abort.
	abortReason string
	// waits bounds the lanes' admission slot waits; endWaits cancels it
	// when the batch ends. Running commands never see it.
	waits    context.Context
	endWaits context.CancelFunc
	// aborted is set once the runner observed an operator abort of the
	// current batch, which then ends aborted_by_operator whatever its lanes
	// observed (D-181). kill is cancelled with it; it kills the admitted
	// steps running then, never a finishing read (see run).
	aborted bool
	kill    context.Context
	endKill context.CancelFunc
}

// release gives up the runner lock held when the invocation ends. An orphaned
// step leaves the lock with its surviving descendants: this process's
// descriptor closes without unlocking the description they share, and the
// unsettled ledger record fences successors even if they closed it.
func (r *deferredValidationRunner) release(held *filelock.Held) {
	if r.batch != nil {
		_ = r.batch.Release()
	}
	if r.isOrphaned() {
		_ = held.File().Close()
		return
	}
	_ = held.Release()
}

func (r *deferredValidationRunner) isOrphaned() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.orphaned
}

// beginBatch clears the per-batch fence; orphaned survives, so no batch
// starts after one.
func (r *deferredValidationRunner) beginBatch(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ended, r.abortReason, r.aborted = false, "", false
	r.waits, r.endWaits = context.WithCancel(ctx)
	r.kill, r.endKill = context.WithCancel(context.Background())
}

// killContext is the current batch's kill context, or nil outside a batch.
func (r *deferredValidationRunner) killContext() context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.kill
}

// abortBatch ends the batch as an operator abort: the fence refuses new
// admitted starts, slot waits end, and the admitted steps running now are
// killed. Steps already finished keep their results.
func (r *deferredValidationRunner) abortBatch() {
	r.endBatch(false, string(deferredValidationReasonOperatorAbort))
	r.mu.Lock()
	r.aborted = true
	endKill := r.endKill
	r.mu.Unlock()
	if endKill != nil {
		endKill()
	}
}

// watchAbort aborts the batch once the runner record holding token carries an
// operator's abort request. The returned func stops watching and returns
// once the watcher has.
func (r *deferredValidationRunner) watchAbort(token string) (stop func()) {
	done, exited := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(exited)
		ticker := time.NewTicker(deferredValidationHaltPollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				state, err := r.bb.ReadSnapshot()
				if err != nil {
					continue
				}
				if ledger := deferredValidationLedger(state); ledger != nil && ledger.Runner != nil && ledger.Runner.Token == token && ledger.Runner.Abort != nil {
					fmt.Fprintf(r.log, "deferred-validation: batch at %s aborted by the operator\n", ledger.Runner.Commit)
					r.abortBatch()
					return
				}
			}
		}
	}()
	return func() {
		close(done)
		<-exited
	}
}

// endBatch stops every lane from starting admitted work and cancels slot
// waits. The first non-empty reason is kept.
func (r *deferredValidationRunner) endBatch(orphaned bool, reason string) {
	r.mu.Lock()
	r.ended = true
	r.orphaned = r.orphaned || orphaned
	if r.abortReason == "" {
		r.abortReason = reason
	}
	endWaits := r.endWaits
	r.mu.Unlock()
	if endWaits != nil {
		endWaits()
	}
}

// startUnlessFenced starts cmd unless the fence refuses it: an orphaned step
// refuses every start, an ended batch every admitted one.
func (r *deferredValidationRunner) startUnlessFenced(cmd *exec.Cmd, admit bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.orphaned {
		return errDeferredValidationUnstoppable
	}
	if admit && r.ended {
		return errDeferredValidationBatchEnded
	}
	return cmd.Start()
}

// claim records this invocation's token. A record left by another token is a
// predecessor that did not finish: where the lock follows children, holding
// it proves none of its processes still runs, so the record is cleared as an
// aborted batch; elsewhere recovery refuses until an operator settles it.
func (r *deferredValidationRunner) claim(head string, force bool) (string, error) {
	buf := make([]byte, deferredValidationTokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	token := hex.EncodeToString(buf)
	err := r.bb.Modify(func(state *models.State) error {
		previous := db.CloneState(state)
		if state.Goal.Integration == nil {
			state.Goal.Integration = &models.IntegrationLifecycle{}
		}
		if state.Goal.Integration.DeferredValidation == nil {
			state.Goal.Integration.DeferredValidation = &models.DeferredValidationLedger{}
		}
		ledger := state.Goal.Integration.DeferredValidation
		if err := r.retirePredecessor(ledger); err != nil {
			return err
		}
		if err := deferredValidationAdmitted(state); err != nil {
			return err
		}
		if err := r.holdBatch(); err != nil {
			return err
		}
		ledger.Runner = &models.DeferredValidationRunner{Token: token, PID: os.Getpid(), Commit: head, StartedAt: time.Now().UTC(), Forced: force}
		return validateIntegrationLifecycleTransition(previous, state)
	})
	return token, err
}

// holdBatch takes the batch lock, once per invocation. It runs under the state
// lock, after the predecessor's record is retired and before this runner's is
// written, so an abort, which checks the lock there too, never takes a dead
// runner's record for a live one's.
func (r *deferredValidationRunner) holdBatch() error {
	if r.batch != nil {
		return nil
	}
	held, acquired, err := filelock.New(filepath.Join(deferredValidationDir(r.root), deferredValidationBatchLockName)).TryHold(lockLabelDeferredValidationBatch)
	if err != nil {
		return err
	}
	if !acquired {
		return &PreconditionError{Reason: "another deferred-validation runner still holds the batch lock"}
	}
	r.batch = held
	return nil
}

// retirePredecessor clears a runner record another invocation left as an
// aborted batch, or refuses where holding the lock proves nothing. A record
// carrying an operator's abort ends aborted_by_operator, as a live runner would
// have published it: no trigger retries it at that HEAD until a merge or a
// forced run (D-181).
func (r *deferredValidationRunner) retirePredecessor(ledger *models.DeferredValidationLedger) error {
	predecessor := ledger.Runner
	if predecessor == nil {
		return nil
	}
	if !r.follows || predecessor.Unsettled != "" {
		// An unsettled record is a runner that knew its processes
		// might outlive it; holding the lock proves nothing then.
		return &PreconditionError{Reason: fmt.Sprintf("predecessor deferred-validation runner (pid %d, token %s) did not finish: confirm none of its processes still run, then run %s", predecessor.PID, predecessor.Token, brand.Command(deferredValidationOperation, string(rulingActionSettle)))}
	}
	reason := deferredValidationReasonRunnerDied
	if predecessor.Abort != nil {
		reason = deferredValidationReasonOperatorAbort
	}
	ledger.AppendBatch(models.DeferredValidationBatch{
		Commit: predecessor.Commit, StartedAt: predecessor.StartedAt, FinishedAt: time.Now().UTC(),
		Status: models.DeferredValidationBatchAborted, Reason: string(reason), Forced: predecessor.Forced,
	})
	ledger.Runner = nil
	return nil
}

// recoverPredecessor retires, before anything is decided at HEAD, a
// predecessor's record that holding the lock proves dead. A forced rerun that
// died after a pass at HEAD otherwise keeps the gate waiting on it, while the
// pass leaves no batch wanted and so no claim to retire it. It counts as an
// attempt at its commit. An unsettled or unfenced record is left to claim,
// which refuses it. A halt refuses with errDeferredValidationHalted while a
// record is present: claim would otherwise retire it after the schedule was
// read with it in place, once a resume lifted the halt, and run a batch that
// only a forced run may start (an operator's abort).
func (r *deferredValidationRunner) recoverPredecessor() error {
	state, err := r.bb.Read()
	if err != nil {
		return err
	}
	if ledger := deferredValidationLedger(state); ledger == nil || ledger.Runner == nil {
		return nil
	}
	return r.bb.Modify(func(state *models.State) error {
		ledger := deferredValidationLedger(state)
		if ledger == nil || ledger.Runner == nil {
			return nil
		}
		if err := deferredValidationAdmitted(state); err != nil {
			return err
		}
		if !r.follows || ledger.Runner.Unsettled != "" {
			return nil
		}
		previous := db.CloneState(state)
		if err := r.retirePredecessor(ledger); err != nil {
			return err
		}
		return validateIntegrationLifecycleTransition(previous, state)
	})
}

// retireDeadDeferredValidationRunner is recoverPredecessor for a start that
// found a runner record: it retires the record under the runner lock if the
// lock proves it dead, so the start then decides by the schedule like any
// other. It returns the state read under the
// lock, or nil while a live runner holds it or once a halt is recorded.
func retireDeadDeferredValidationRunner(projectRoot string) (*models.State, error) {
	dir := deferredValidationDir(projectRoot)
	if err := os.MkdirAll(dir, deferredValidationDirMode); err != nil {
		return nil, err
	}
	held, acquired, err := filelock.New(filepath.Join(dir, deferredValidationRunnerLockName)).TryHold(lockLabelDeferredValidationProbe)
	if err != nil || !acquired {
		return nil, err
	}
	r := &deferredValidationRunner{root: projectRoot, bb: db.For(paths.New(projectRoot).StatePath()), follows: deferredValidationLockFollowsChildren(held)}
	var state *models.State
	if err = r.recoverPredecessor(); err == nil {
		state, err = r.bb.ReadSnapshot()
	} else if errors.Is(err, errDeferredValidationHalted) {
		err = nil // halted since the caller read the state: start nothing
	}
	if releaseErr := held.Release(); err == nil {
		err = releaseErr
	}
	if err != nil {
		return nil, err
	}
	return state, nil
}

// publish appends the batch and clears this invocation's runner record. A
// record holding another token means this runner no longer owns publication.
func (r *deferredValidationRunner) publish(token string, batch models.DeferredValidationBatch) (models.DeferredValidationBatch, error) {
	var newCulprits []models.DeferredValidationCulprit
	err := r.bb.Modify(func(state *models.State) error {
		previous := db.CloneState(state)
		ledger := deferredValidationLedger(state)
		if ledger == nil || ledger.Runner == nil || ledger.Runner.Token != token {
			return &PreconditionError{Reason: "deferred-validation runner no longer owns publication"}
		}
		batch = ledger.AppendBatch(batch)
		if r.isOrphaned() {
			// Keep the record as the fence: a successor refuses until an
			// operator confirms nothing survives and settles it.
			ledger.Runner.Unsettled = string(deferredValidationReasonUnstoppable)
			// The batch just published carries the force: the batch settle
			// records for the fence must not count it again.
			ledger.Runner.Forced = false
		} else {
			ledger.Runner = nil
		}
		newCulprits = recordDeferredValidationDiscoveries(state, batch)
		return validateIntegrationLifecycleTransition(previous, state)
	})
	if err != nil {
		return batch, err
	}
	for _, culprit := range newCulprits {
		_ = alerts.Write(paths.New(r.root).AlertsLogPath(), alerts.Alert{
			Timestamp: time.Now().UTC(),
			Level:     alerts.AlertLevelCritical,
			Category:  deferredValidationAlertCategory,
			Message:   deferredCulpritSummary(batch, culprit),
			OnceKey:   fmt.Sprintf(deferredAlertOnceKeyFormat, batch.ID, culprit.CommandSHA256),
		})
	}
	return batch, nil
}

// recordDeferredValidationDiscoveries appends one immediate discovery per
// culprit not already reported, which wakes the orchestrator through the
// existing IMMEDIATE_DISCOVERY route.
func recordDeferredValidationDiscoveries(state *models.State, batch models.DeferredValidationBatch) []models.DeferredValidationCulprit {
	var recorded []models.DeferredValidationCulprit
	for i, culprit := range batch.Culprits {
		owner := culprit.TaskID
		if owner == "" {
			owner = deferredValidationUnattributedOwner
		}
		head, output := "", ""
		if culprit.Unattributed && slices.Contains(batch.FinalSuites, culprit.CommandSHA256) {
			head = batch.Commit
			for _, result := range batch.Results {
				if result.CommandSHA256 == culprit.CommandSHA256 {
					output = result.OutputSHA256
					break
				}
			}
		}
		if deferredDiscoveryExists(state, owner, culprit.CommandSHA256, head, output) {
			continue
		}
		state.Discovered = append(state.Discovered, models.Discovery{
			ID:             fmt.Sprintf(deferredDiscoveryIDFormat, batch.ID, i+1),
			By:             models.DeferredValidationDiscoveryBy,
			During:         owner,
			Description:    deferredCulpritSummary(batch, culprit),
			Severity:       models.DiscoverySeverityHigh,
			Urgency:        models.DiscoveryUrgencyImmediate,
			Recommendation: deferredCulpritRecommendation(culprit),
			Created:        time.Now().UTC(),
			Extra: map[string]any{
				deferredDiscoveryKeyBatch:         batch.ID,
				deferredDiscoveryKeyBatchCommit:   batch.Commit,
				deferredDiscoveryKeyCommandSHA256: culprit.CommandSHA256,
				deferredDiscoveryKeyCulpritTask:   owner,
				deferredDiscoveryKeyMergeCommit:   culprit.MergeCommit,
				deferredDiscoveryKeyOutputSHA256:  output,
			},
		})
		recorded = append(recorded, culprit)
	}
	return recorded
}

func deferredDiscoveryExists(state *models.State, owner, commandSHA, head, output string) bool {
	for _, discovery := range state.Discovered {
		if discovery.By == models.DeferredValidationDiscoveryBy && discovery.Extra[deferredDiscoveryKeyCulpritTask] == owner && discovery.Extra[deferredDiscoveryKeyCommandSHA256] == commandSHA {
			if head == "" || discovery.Extra[deferredDiscoveryKeyBatchCommit] == head &&
				(output == "" || discovery.Extra[deferredDiscoveryKeyOutputSHA256] == output) {
				return true
			}
		}
	}
	return false
}

func deferredCulpritSummary(batch models.DeferredValidationBatch, culprit models.DeferredValidationCulprit) string {
	command := culprit.CommandSHA256
	for _, result := range batch.Results {
		if result.CommandSHA256 == culprit.CommandSHA256 {
			command = result.Command
		}
	}
	if culprit.TaskID != "" {
		return fmt.Sprintf("Deferred-validation batch %d at %s: %q fails; bisect reproduced a pass→fail transition at task %s (merge %s). Bisect assumes the failure persists once introduced.", batch.ID, batch.Commit, command, culprit.TaskID, culprit.MergeCommit)
	}
	return fmt.Sprintf("Deferred-validation batch %d at %s: %q fails; unattributed (%s).", batch.ID, batch.Commit, command, culprit.Reason)
}

func deferredCulpritRecommendation(culprit models.DeferredValidationCulprit) string {
	status := brand.Command(deferredValidationOperation, deferredValidationSubcommandStatus)
	if culprit.Reason == string(deferredValidationUnattributedIncompleteSuite) {
		return fmt.Sprintf("Inspect the incomplete final suite with %s. Restore its environment or correct any goal-related interruption before re-running the suite.", status)
	}
	if culprit.TaskID != "" {
		return fmt.Sprintf("Create a correction for %s that makes the command pass. If the command is obsolete (renamed or removed), ask the operator to retire it. Details: %s", culprit.TaskID, status)
	}
	return fmt.Sprintf("Inspect the batch with %s; if the command is obsolete, ask the operator to retire it, otherwise create a correction for the failing behaviour.", status)
}

// watchHalt ends the batch once a lane waiting for its admission slots sees a
// halt or stop, which no slot release would end. endBatch sets the fence
// before it cancels the waits, so a slot won after the cancel starts nothing
// even if the system resumed meanwhile. The returned func stops watching and
// returns once the watcher has.
func (r *deferredValidationRunner) watchHalt() (stop func()) {
	done, exited := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(exited)
		ticker := time.NewTicker(deferredValidationHaltPollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if state, err := r.bb.ReadSnapshot(); err == nil && deferredValidationAdmitted(state) != nil {
					r.endBatch(false, "")
					deferredValidationHaltObserved()
					return
				}
			}
		}
	}()
	return func() {
		close(done)
		<-exited
	}
}
