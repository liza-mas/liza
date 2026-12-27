package agent

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/liza-mas/liza/internal/db"
	lizagit "github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/providersignal"
)

type executionProgressCallbackKey struct{}

func withExecutionProgressCallback(ctx context.Context, mark func()) context.Context {
	if mark == nil {
		return ctx
	}
	return context.WithValue(ctx, executionProgressCallbackKey{}, mark)
}

func executionProgressCallback(ctx context.Context) func() {
	if mark, ok := ctx.Value(executionProgressCallbackKey{}).(func()); ok {
		return mark
	}
	return nil
}

type progressWriter struct {
	mark func()
}

func (w progressWriter) Write(p []byte) (int, error) {
	if len(p) > 0 && w.mark != nil {
		w.mark()
	}
	return len(p), nil
}

// progressClock holds when a session last showed progress: provider output, or
// a task-state or worktree change the watchdog saw. The progress watchdog and
// the execution deadline read the same one (#258).
type progressClock struct {
	last atomic.Pointer[time.Time]
}

func (c *progressClock) mark() {
	now := time.Now()
	c.last.Store(&now)
}

// lastProgress is zero until the first progress.
func (c *progressClock) lastProgress() time.Time {
	if last := c.last.Load(); last != nil {
		return *last
	}
	return time.Time{}
}

// within reports whether the session showed progress in the last window.
func (c *progressClock) within(window time.Duration) bool {
	last := c.lastProgress()
	return !last.IsZero() && time.Since(last) < window
}

type executionProgressWatchdogResult struct {
	Blocked bool
	Reason  string
}

func startExecutionProgressWatchdog(ctx context.Context, config SupervisorConfig, taskID string, progress *progressClock, cancelExec context.CancelFunc) func() executionProgressWatchdogResult {
	if taskID == "" || config.ExecutionProgressTimeout <= 0 || config.ProjectRoot == "" || config.StatePath == "" {
		return func() executionProgressWatchdogResult { return executionProgressWatchdogResult{} }
	}

	pr, err := ops.LoadResolverForModels(config.ProjectRoot)
	if err != nil {
		GetLogger().Warn("Progress watchdog disabled: failed to load pipeline resolver", "error", err, "task_id", taskID)
		return func() executionProgressWatchdogResult { return executionProgressWatchdogResult{} }
	}

	bb := db.For(config.StatePath)
	watchCtx, cancelWatchdog := context.WithCancel(ctx)
	resultCh := make(chan executionProgressWatchdogResult, 1)
	go func() {
		resultCh <- runExecutionProgressWatchdog(watchCtx, bb, config.ProjectRoot, taskID, config.AgentID, config.ExecutionProgressTimeout, pr, progress, sessionInflightSubmit(config, taskID), cancelExec)
	}()

	return newExecutionProgressWatchdogStop(cancelWatchdog, resultCh)
}

func newExecutionProgressWatchdogStop(cancelWatchdog context.CancelFunc, resultCh <-chan executionProgressWatchdogResult) func() executionProgressWatchdogResult {
	return sync.OnceValue(func() executionProgressWatchdogResult {
		return stopExecutionProgressWatchdog(cancelWatchdog, resultCh)
	})
}

func stopExecutionProgressWatchdog(cancelWatchdog context.CancelFunc, resultCh <-chan executionProgressWatchdogResult) executionProgressWatchdogResult {
	cancelWatchdog()
	return <-resultCh
}

func runExecutionProgressWatchdog(
	ctx context.Context,
	bb *db.Blackboard,
	projectRoot string,
	taskID string,
	agentID string,
	timeout time.Duration,
	pr models.PipelineResolver,
	progress *progressClock,
	inflight inflightSubmit,
	cancelExec context.CancelFunc,
) executionProgressWatchdogResult {
	lastSignature, eligible, err := readExecutionProgressSnapshot(ctx, projectRoot, bb, taskID, agentID, pr)
	if err != nil {
		if ctx.Err() != nil {
			return executionProgressWatchdogResult{}
		}
		GetLogger().Warn("Progress watchdog disabled: failed to read initial progress snapshot", "error", err, "task_id", taskID)
		return executionProgressWatchdogResult{}
	}
	if !eligible {
		return executionProgressWatchdogResult{}
	}

	// quietSince is when the silence being measured began, unless progress came
	// later: the start of the watch, or the last look at a running submit.
	quietSince := time.Now()
	ticker := time.NewTicker(progressPollInterval(timeout))
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return executionProgressWatchdogResult{}
		case <-ticker.C:
			signature, stillEligible, snapErr := readExecutionProgressSnapshot(ctx, projectRoot, bb, taskID, agentID, pr)
			if snapErr != nil {
				if ctx.Err() != nil {
					return executionProgressWatchdogResult{}
				}
				GetLogger().Warn("Progress watchdog snapshot failed", "error", snapErr, "task_id", taskID)
			} else if !stillEligible {
				return executionProgressWatchdogResult{}
			} else if signature != lastSignature {
				lastSignature = signature
				progress.mark()
				continue
			}

			// The session's own submit may run quiet canonical validation; its
			// marker's fixed deadline bounds this exemption (D-38). It is not
			// progress, so it does not mark the clock.
			if _, ok := inflight(time.Now()); ok {
				quietSince = time.Now()
				continue
			}

			if progress.within(timeout) || time.Since(quietSince) < timeout {
				continue
			}
			if ctx.Err() != nil {
				return executionProgressWatchdogResult{}
			}

			reason := fmt.Sprintf("agent execution progress timeout: task %s had no observable state, worktree, or provider-output progress for %s", taskID, timeout)
			GetLogger().Error("Execution progress timeout, blocking task", "task_id", taskID, "agent_id", agentID, "timeout", timeout)
			if alertErr := providersignal.LogAlert(projectRoot, alertLevelCritical, alertCategoryProgressTimeout, reason); alertErr != nil {
				GetLogger().Warn("Failed to write execution progress alert", "error", alertErr)
			}
			cancelExec()
			return executionProgressWatchdogResult{Blocked: true, Reason: reason}
		}
	}
}

func readExecutionProgressSnapshot(ctx context.Context, projectRoot string, bb *db.Blackboard, taskID string, agentID string, pr models.PipelineResolver) (string, bool, error) {
	state, err := readStateSnapshot(ctx, bb)
	if err != nil {
		return "", false, err
	}
	task, eligible := findExecutingTaskForAgent(state, taskID, agentID, pr)
	if !eligible {
		return "", false, nil
	}

	worktreeSignature := "none"
	if task.Worktree != nil && *task.Worktree != "" {
		sig, sigErr := lizagit.New(projectRoot).WorktreeProgressSignatureContext(ctx, taskID)
		if sigErr != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return "", false, ctxErr
			}
			worktreeSignature = "error:" + sigErr.Error()
		} else {
			worktreeSignature = sig
		}
	}

	return exit42TaskProgressSignature(task) + "\nworktree:" + worktreeSignature, true, nil
}

func readSuccessfulTurnProgressSnapshot(projectRoot string, bb *db.Blackboard, taskID string, agentID string, pr models.PipelineResolver) (string, bool, error) {
	state, err := bb.ReadSnapshot()
	if err != nil {
		return "", false, err
	}
	task, eligible := findExecutingTaskForAgent(state, taskID, agentID, pr)
	if !eligible {
		return "", false, nil
	}

	worktreeSignature := "none"
	if task.Worktree != nil && *task.Worktree != "" {
		sig, sigErr := lizagit.New(projectRoot).WorktreeProgressSignature(taskID)
		if sigErr != nil {
			worktreeSignature = "error:" + sigErr.Error()
		} else {
			worktreeSignature = sig
		}
	}

	return successfulTurnTaskProgressSignature(task) + "\nworktree:" + worktreeSignature, true, nil
}

func findExecutingTaskForAgent(state *models.State, taskID string, agentID string, pr models.PipelineResolver) (*models.Task, bool) {
	task := state.FindTask(taskID)
	if task == nil {
		return nil, false
	}
	if task.AssignedTo == nil || *task.AssignedTo != agentID || !models.IsExecutingStatus(task, pr) {
		return nil, false
	}
	return task, true
}

// The watchdog polls a quarter of the progress timeout, kept between a floor
// that bounds its read rate and a ceiling that bounds its reaction time.
const (
	progressPollDivisor     = 4
	minProgressPollInterval = 100 * time.Millisecond
	maxProgressPollInterval = 15 * time.Second
)

func progressPollInterval(timeout time.Duration) time.Duration {
	interval := timeout / progressPollDivisor
	if interval < minProgressPollInterval {
		return minProgressPollInterval
	}
	if interval > maxProgressPollInterval {
		return maxProgressPollInterval
	}
	return interval
}
