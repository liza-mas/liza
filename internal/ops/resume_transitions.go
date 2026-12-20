package ops

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
)

// The locked checked pass aborts before any work and leaves the trigger alone.
var errCheckedTransitionBlocked = errors.New("checked transition pass blocked by active checkpoint or HALT")

func checkedTransitionBlocked(s *models.State) bool {
	return s.Sprint.Status == models.SprintStatusCheckpoint || activeBreakerCheckpoint(s) != nil || hasActiveHaltResponse(s)
}

// Acknowledgement edits the HALT record in place. Its position still tells us
// whether a HALT intervened, even when the sprint and checkpoint stamp did not move.
func latestHaltBoundary(s *models.State) int {
	for i := len(s.CircuitBreaker.History) - 1; i >= 0; i-- {
		h := s.CircuitBreaker.History[i]
		if h.Response == models.CircuitBreakerResponseHalt || (h.Response == "" && h.Result == circuitBreakerStatusTriggered) {
			return i
		}
	}
	return -1
}

// operatorReview is what a checked resume approved: the state its transaction
// committed. It bounds operator admission in the post-commit transition pass.
type operatorReview struct {
	sprint       models.Sprint
	haltBoundary int
	plans        map[string]string // reviewedPlanDigest of each pending hand-off
}

// operatorReviewOf records the review of the state s a checked resume commits.
// Without a readable pipeline it covers no plan; the pass reports that error.
func operatorReviewOf(s *models.State, projectRoot string) *operatorReview {
	review := &operatorReview{sprint: s.Sprint, haltBoundary: latestHaltBoundary(s), plans: make(map[string]string)}
	domain, err := LoadPlanHandoffDomain(projectRoot)
	if err != nil {
		return review
	}
	for i := range s.Tasks {
		if domain.Pending(&s.Tasks[i]) {
			review.plans[s.Tasks[i].ID] = reviewedPlanDigest(domain, s, &s.Tasks[i])
		}
	}
	return review
}

// reviewedPlanDigest identifies what approving task's hand-off approved: its
// output, amendments and dependencies, and the dispositions and released concerns
// up to then, so a hold or concern stays visible after its release. (An open one
// refuses the hand-off itself.)
func reviewedPlanDigest(domain PlanHandoffDomain, s *models.State, task *models.Task) string {
	dispositions := 0
	for i := range task.History {
		if task.History[i].Event == models.TaskEventPlanCheck {
			dispositions++
		}
	}
	encoded, err := json.Marshal(map[string]any{
		"output": task.Output, "plan_amendment": task.PlanAmendment, "depends_on": task.DependsOn, "dispositions": dispositions,
		"concern_release": models.ConcernReleaseIdentity(s.Tasks, task, domain.Resolver(), models.ConcernHandoff),
	})
	if err != nil {
		return ""
	}
	return lifecycleDigest(encoded)
}

// covered returns the pending plans of s the review still covers: none once a
// checkpoint or HALT intervened or the sprint changed, else those unchanged
// since the resume committed.
func (r *operatorReview) covered(domain PlanHandoffDomain, s *models.State) map[string]bool {
	covered := make(map[string]bool)
	if sprintMovedSinceResume(s.Sprint, r.sprint) || latestHaltBoundary(s) != r.haltBoundary {
		return covered
	}
	for i := range s.Tasks {
		task := &s.Tasks[i]
		digest := r.plans[task.ID]
		covered[task.ID] = digest != "" && domain.Pending(task) && digest == reviewedPlanDigest(domain, s, task)
	}
	return covered
}

// resumeTransitionReport is the post-commit outcome of a resume's transition pass.
type resumeTransitionReport struct {
	executed int    // transitions fired
	failure  string // non-empty if the pass or its checkpoint cleanup failed
}

// reportResumeTransitions executes available transitions after the resume
// transaction committed, so child tasks are created in the new sprint. This
// handles merged planning tasks with unconsumed output[] (e.g., epic → US
// writing, code plan → coding). Mid-sprint transition checkpoints use the same
// path so ready planning or many-to-one output can hand off without waiting for
// a separate orchestrator PreWork cycle. The human already reviewed by resuming
// from the checkpoint/COMPLETED state; transitions are idempotent via
// TransitionsExecuted. Failures are reported, never returned: the committed
// resume stands. A non-nil review bounds the operator's admission (see
// executeTransitionsReportScoped).
func reportResumeTransitions(projectRoot string, origin resumeOrigin, resumedCheckpoint models.Sprint, review *operatorReview) resumeTransitionReport {
	// An automatic resume carries no human review, so the reviewed plan
	// hand-off needs the orchestrator's pass; an operator resume is that review.
	admission := AdmitOperator
	if origin == resumeOriginAutomatic {
		admission = AdmitReviewed
	}
	report, err := executeTransitionsReportScoped(projectRoot, "", admission, review)
	if errors.Is(err, errCheckedTransitionBlocked) {
		return resumeTransitionReport{}
	}
	if err != nil {
		return resumeTransitionReport{failure: err.Error()}
	}
	failures := make([]string, 0, len(report.Failures)+1)
	for _, failure := range report.Failures {
		failures = append(failures, failure.String())
	}
	if err := clearTransitionCheckpointTriggerScoped(projectRoot, resumedCheckpoint, review != nil); err != nil {
		failures = append(failures, err.Error())
	}
	return resumeTransitionReport{executed: len(report.Results), failure: strings.Join(failures, "; ")}
}

// SameResumedTransitionCheckpoint protects a newer checkpoint or sprint from
// cleanup by an earlier resume/PreWork pass. Compare inside the write callback.
func SameResumedTransitionCheckpoint(current, expected models.Sprint) bool {
	if current.Status != models.SprintStatusInProgress || current.ID != expected.ID || current.Number != expected.Number ||
		!models.IsTransitionCheckpointTrigger(expected.CheckpointTrigger) || current.CheckpointTrigger != expected.CheckpointTrigger {
		return false
	}
	a, b := current.Timeline.CheckpointAt, expected.Timeline.CheckpointAt
	return (a == nil && b == nil) || (a != nil && b != nil && a.Equal(*b))
}

func clearTransitionCheckpointTrigger(projectRoot string, expected models.Sprint) error {
	return clearTransitionCheckpointTriggerScoped(projectRoot, expected, false)
}

func clearTransitionCheckpointTriggerScoped(projectRoot string, expected models.Sprint, checked bool) error {
	statePath := paths.New(projectRoot).StatePath()
	blackboard := db.For(statePath)
	return blackboard.Modify(func(s *models.State) error {
		if checked && checkedTransitionBlocked(s) {
			return nil
		}
		if SameResumedTransitionCheckpoint(s.Sprint, expected) {
			s.Sprint.CheckpointTrigger = ""
		}
		return nil
	})
}
