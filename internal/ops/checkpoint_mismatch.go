package ops

import (
	"errors"
	"fmt"
	"time"

	"github.com/liza-mas/liza/internal/models"
)

// ErrCheckpointMismatch matches every refusal of a checked resume: one whose
// named checkpoint (or none) is not the sprint's open checkpoint.
var ErrCheckpointMismatch = errors.New("checkpoint mismatch")

// CheckpointMismatchCode is the stable token that starts a checked resume's
// refusal message.
const CheckpointMismatchCode = "checkpoint_mismatch"

// Reasons a checked resume refuses.
const (
	CheckpointMismatchNotAtCheckpoint       = "not_at_checkpoint"
	CheckpointMismatchNoCheckpointAt        = "no_checkpoint_at"
	CheckpointMismatchDifferentCheckpoint   = "different_checkpoint"
	CheckpointMismatchActiveHalt            = "active_halt"
	CheckpointMismatchStoppedWithActiveHalt = "stopped_with_active_halt"
	// CheckpointMismatchCheckpointOpen refuses a resume that expected no open
	// checkpoint while the sprint or breaker has one open.
	CheckpointMismatchCheckpointOpen = "checkpoint_open"
)

// CheckpointExpectation is what a checked resume requires of the sprint's open
// checkpoint: the one opened at *At, or, with At nil, none open at all.
type CheckpointExpectation struct {
	At *time.Time
}

// ExpectCheckpointAt requires the open checkpoint opened at the instant at.
func ExpectCheckpointAt(at time.Time) CheckpointExpectation {
	return CheckpointExpectation{At: &at}
}

// ExpectNoCheckpoint requires that no checkpoint is open.
func ExpectNoCheckpoint() CheckpointExpectation { return CheckpointExpectation{} }

// CheckpointMismatchError refuses a resume that named Expected while the
// sprint's open checkpoint was something else. The refused resume changed no
// state. It unwraps to a PreconditionError, so callers that classify refusals
// keep treating it as a refusal with no effects.
type CheckpointMismatchError struct {
	Expected     *time.Time // the named checkpoint_at; nil when the resume expected none open
	Actual       *time.Time // the blocking checkpoint stamp, if known
	SprintStatus models.SprintStatus
	SystemMode   models.SystemMode
	Reason       string
}

// Error is one line of space-separated key=value fields after the code; stamps
// are UTC RFC 3339 with nanoseconds, or "none".
func (e *CheckpointMismatchError) Error() string {
	return fmt.Sprintf("%s: expected=%s actual=%s sprint_status=%s system_mode=%s reason=%s",
		CheckpointMismatchCode, formatOptionalCheckpointStamp(e.Expected), formatOptionalCheckpointStamp(e.Actual),
		e.SprintStatus, e.SystemMode, e.Reason)
}

func (e *CheckpointMismatchError) Unwrap() error {
	details := map[string]any{
		"code":          CheckpointMismatchCode,
		"expected":      formatOptionalCheckpointStamp(e.Expected),
		"sprint_status": string(e.SprintStatus),
		"system_mode":   string(e.SystemMode),
		"reason":        e.Reason,
	}
	if e.Actual != nil {
		details["actual"] = formatCheckpointStamp(*e.Actual)
	}
	return &PreconditionError{Reason: e.Error(), Details: details}
}

func (e *CheckpointMismatchError) Is(target error) bool { return target == ErrCheckpointMismatch }

func formatCheckpointStamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// sprintMovedSinceResume reports whether current is no longer the sprint the
// committed resume left (resumed): another sprint, a checkpoint opened since,
// or a checkpoint opened and already resumed since (its checkpoint_at differs).
func sprintMovedSinceResume(current, resumed models.Sprint) bool {
	if current.ID != resumed.ID || current.Number != resumed.Number {
		return true
	}
	if current.Status == models.SprintStatusCheckpoint && resumed.Status != models.SprintStatusCheckpoint {
		return true
	}
	a, b := current.Timeline.CheckpointAt, resumed.Timeline.CheckpointAt
	return !((a == nil && b == nil) || (a != nil && b != nil && a.Equal(*b)))
}

// checkpointRefusalOn applies requireExpectedCheckpoint to s as a resume from
// origin would find it.
func checkpointRefusalOn(s *models.State, origin resumeOrigin, expected *CheckpointExpectation) error {
	mode := s.Config.Mode
	if mode == "" {
		mode = models.SystemModeRunning
	}
	stoppedWithActiveHalt := origin == resumeOriginOperator && mode == models.SystemModeStopped && hasActiveHaltResponse(s)
	return requireExpectedCheckpoint(s, mode, stoppedWithActiveHalt, expected)
}

func formatOptionalCheckpointStamp(t *time.Time) string {
	if t == nil {
		return "none"
	}
	return formatCheckpointStamp(*t)
}

// activeBreakerCheckpoint returns the typed checkpoint, even if the sprint
// has since moved away from it.
func activeBreakerCheckpoint(s *models.State) *models.CircuitBreakerResponse {
	if response := s.CircuitBreaker.CurrentResponse; response != nil && response.Response == models.CircuitBreakerResponseCheckpoint {
		return response
	}
	return nil
}

// halted reports the halt a checked resume never lifts: a tripped mode, whatever
// markers remain, or an active HALT response or legacy markers in any mode.
func halted(s *models.State) bool {
	return s.Config.Mode == models.SystemModeCircuitBreakerTripped || hasActiveHaltResponse(s)
}

// requireExpectedCheckpoint gates checked resumes before and during mutation.
// A nil expectation leaves plain recovery unchanged.
func requireExpectedCheckpoint(s *models.State, mode models.SystemMode, stoppedWithActiveHalt bool, expected *CheckpointExpectation) error {
	if expected == nil {
		return nil
	}
	actual := s.Sprint.Timeline.CheckpointAt
	open := s.Sprint.Status == models.SprintStatusCheckpoint
	breaker := activeBreakerCheckpoint(s)
	var reason string
	switch {
	case stoppedWithActiveHalt:
		reason = CheckpointMismatchStoppedWithActiveHalt
	case halted(s):
		reason = CheckpointMismatchActiveHalt
	case expected.At == nil && breaker != nil:
		actual = &breaker.Timestamp
		reason = CheckpointMismatchCheckpointOpen
	case expected.At == nil && open:
		reason = CheckpointMismatchCheckpointOpen
	case expected.At == nil:
		return nil
	case !open:
		reason = CheckpointMismatchNotAtCheckpoint
	case actual == nil:
		reason = CheckpointMismatchNoCheckpointAt
	case !actual.Equal(*expected.At):
		reason = CheckpointMismatchDifferentCheckpoint
	case breaker != nil && !breaker.Timestamp.Equal(*expected.At):
		actual = &breaker.Timestamp
		reason = CheckpointMismatchDifferentCheckpoint
	default:
		return nil
	}
	refusal := &CheckpointMismatchError{SprintStatus: s.Sprint.Status, SystemMode: mode, Reason: reason}
	if expected.At != nil {
		stamp := *expected.At
		refusal.Expected = &stamp
	}
	if actual != nil {
		stamp := *actual
		refusal.Actual = &stamp
	}
	return refusal
}

// withResumeCompletionAuthorization runs a resume's mutation under the
// effective integration completion authorization. A checked resume
// (expected non-nil) writes nothing before its own transaction: the guard
// refuses a replaced checkpoint, and the reconciliation is staged for
// applyStagedReconciliation to commit with the resume, so a
// checkpoint_mismatch always means nothing was written. A staged
// reconciliation whose input moved before that transaction is computed again,
// as a written one would be.
func withResumeCompletionAuthorization(projectRoot string, origin resumeOrigin, expected *CheckpointExpectation, mutation func(*effectiveIntegrationCompletionAuthorization) error) error {
	var guard *completionGuard
	if expected != nil {
		guard = &completionGuard{
			refuse: func(s *models.State) error { return checkpointRefusalOn(s, origin, expected) },
			required: func(s *models.State) (bool, error) {
				return resumeRequiresEffectiveIntegrationCompletion(s, projectRoot)
			},
		}
	}
	for attempt := 1; ; attempt++ {
		err := withGuardedEffectiveIntegrationCompletionAuthorization(projectRoot, resumeOperation, false, guard, mutation)
		if !errors.Is(err, errIntegrationReconcileChanged) || attempt == maxIntegrationReconcileAttempts {
			return err
		}
	}
}

// applyStagedReconciliation commits, inside the resume transaction s, the
// reconciliation a checked resume's authorization staged; the stage checks
// first that the checkpoint is still the expected one. Without a staged
// reconciliation it does nothing.
func applyStagedReconciliation(s *models.State, authorization *effectiveIntegrationCompletionAuthorization) error {
	if authorization == nil || authorization.staged == nil {
		return nil
	}
	return authorization.staged.applyTo(s)
}
