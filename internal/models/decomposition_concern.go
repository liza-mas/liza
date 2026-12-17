package models

import (
	"slices"
	"time"
)

// DecompositionConcern groups reports on one effective review of this task.
type DecompositionConcern struct {
	Revision   string             `yaml:"revision" json:"revision"`
	Correction *ConcernCorrection `yaml:"correction,omitempty" json:"correction,omitempty"`
	Reports    []ConcernReport    `yaml:"reports" json:"reports"`
}

type ConcernInput struct {
	ID          string   `yaml:"id" json:"id"`
	TaskID      string   `yaml:"task_id" json:"task_id"`
	ParentID    string   `yaml:"parent_id" json:"parent_id"`
	Revision    string   `yaml:"revision" json:"revision"`
	Work        []string `yaml:"work,omitempty" json:"work,omitempty"`
	Handoffs    []string `yaml:"handoffs,omitempty" json:"handoffs,omitempty"`
	Evidence    string   `yaml:"evidence" json:"evidence"`
	Consequence string   `yaml:"consequence" json:"consequence"`
	Ask         string   `yaml:"ask" json:"ask"`
}

type ConcernReport struct {
	Input        ConcernInput      `yaml:"input" json:"input"`
	Reporter     string            `yaml:"reporter" json:"reporter"`
	ReportedAt   time.Time         `yaml:"reported_at" json:"reported_at"`
	AffectedWork []string          `yaml:"affected_work,omitempty" json:"affected_work,omitempty"`
	SeenSignal   string            `yaml:"seen_signal,omitempty" json:"seen_signal,omitempty"`
	Decisions    []ConcernDecision `yaml:"decisions,omitempty" json:"decisions,omitempty"`
}

type ConcernCorrection struct {
	Route  string `yaml:"route" json:"route"`
	TaskID string `yaml:"task_id" json:"task_id"`
}

type ConcernDecision struct {
	Disposition   string             `yaml:"disposition" json:"disposition"`
	Rationale     string             `yaml:"rationale" json:"rationale"`
	Evidence      string             `yaml:"evidence" json:"evidence"`
	Correction    *ConcernCorrection `yaml:"correction,omitempty" json:"correction,omitempty"`
	Boundaries    map[string]string  `yaml:"boundaries,omitempty" json:"boundaries,omitempty"`
	Compatibility map[string]string  `yaml:"compatibility,omitempty" json:"compatibility,omitempty"`
	ReviewTask    string             `yaml:"review_task,omitempty" json:"review_task,omitempty"`
	ReviewSHA     string             `yaml:"review_sha,omitempty" json:"review_sha,omitempty"`
	Followups     map[string]string  `yaml:"followups,omitempty" json:"followups,omitempty"`
	Actor         string             `yaml:"actor,omitempty" json:"actor,omitempty"`
	At            time.Time          `yaml:"at,omitempty" json:"at,omitempty"`
}

const (
	ConcernAcknowledged  = "acknowledged"
	ConcernClarification = "clarification"
	ConcernCorrecting    = "correcting"
	ConcernReview        = "review"
	ConcernEscalated     = "escalated"
	ConcernDismissed     = "dismissed"
	ConcernReconciled    = "reconciled"

	ConcernAmendment   = "amendment"
	ConcernReplan      = "replan"
	ConcernReplacement = "replacement"
	ConcernFollowup    = "followup"
)

func (r ConcernReport) LatestDecision() ConcernDecision {
	if len(r.Decisions) == 0 {
		return ConcernDecision{}
	}
	return r.Decisions[len(r.Decisions)-1]
}

func (r ConcernReport) Open() bool {
	switch r.LatestDecision().Disposition {
	case ConcernDismissed, ConcernReconciled:
		return false
	default:
		return true
	}
}

type ConcernBoundary uint8

const (
	ConcernDoerClaim ConcernBoundary = iota
	ConcernReviewerClaim
	ConcernHandoff
	ConcernMerge
)

// ConcernHandoffSources follows replacement lineage while leaving successor
// authoring and review eligible.
func ConcernHandoffSources(tasks []Task, report ConcernReport) map[string]bool {
	sources := make(map[string]bool, len(report.Input.Handoffs))
	for _, id := range report.Input.Handoffs {
		sources[id] = true
	}
	for changed := len(sources) > 0; changed; {
		changed = false
		for i := range tasks {
			task := &tasks[i]
			if task.Supersedes != nil && sources[*task.Supersedes] && !sources[task.ID] {
				sources[task.ID] = true
				changed = true
			}
		}
	}
	return sources
}

// AffectedConcernWork retains the work present at report time and projects
// current descendants, consumers and successors. A handoff scope covers its
// children if generation won the race, but does not stop work on its source.
func AffectedConcernWork(tasks []Task, report ConcernReport, pr PipelineResolver) map[string]bool {
	affected := make(map[string]bool)
	work := append(slices.Clone(report.Input.Work), report.AffectedWork...)
	handoffs := ConcernHandoffSources(tasks, report)
	state := &State{Tasks: tasks}
	downstream := make(map[string][]string)
	for i := range tasks {
		task := &tasks[i]
		for _, parent := range task.EffectiveParentTasks() {
			downstream[parent] = append(downstream[parent], task.ID)
			if handoffs[parent] {
				work = append(work, task.ID)
			}
		}
		for _, dep := range task.DependsOn {
			downstream[dep] = append(downstream[dep], task.ID)
		}
		downstream[task.ID] = append(downstream[task.ID], task.SupersededBy...)
		if task.Supersedes != nil {
			downstream[*task.Supersedes] = append(downstream[*task.Supersedes], task.ID)
		}
		for _, dep := range task.ProviderDependencies {
			linkConcernProvider(downstream, state, task.ID, dep, pr)
		}
		for _, reservation := range task.ProviderReservations {
			downstream[reservation.ProviderTask] = append(downstream[reservation.ProviderTask], task.ID)
			if dep, ok := ReservationDependency(reservation, state); ok {
				linkConcernProvider(downstream, state, task.ID, dep, pr)
			}
		}
	}
	for len(work) > 0 {
		id := work[len(work)-1]
		work = work[:len(work)-1]
		if !affected[id] {
			affected[id] = true
			work = append(work, downstream[id]...)
		}
	}
	return affected
}

func linkConcernProvider(downstream map[string][]string, state *State, consumer string, dep ProviderDependency, pr PipelineResolver) {
	downstream[dep.ProviderTask] = append(downstream[dep.ProviderTask], consumer)
	_, children, err := EffectiveProviderChildren(dep, state, pr)
	if err == nil {
		for _, child := range children {
			downstream[child] = append(downstream[child], consumer)
		}
	}
}

// ConcernHold returns the first unresolved report that fences this operation.
// Only the group's exact correction is exempt, and a review-only disposition
// applies to one submitted commit and confers no merge or doer authority.
func ConcernHold(tasks []Task, task *Task, pr PipelineResolver, boundary ConcernBoundary) string {
	if task == nil {
		return ""
	}
	for i := range tasks {
		for _, group := range tasks[i].DecompositionConcerns {
			for _, report := range group.Reports {
				if !report.Open() || boundary == ConcernReviewerClaim && report.allowsReview(task) {
					continue
				}
				if group.Correction != nil && group.Correction.TaskID == task.ID &&
					(boundary != ConcernHandoff || group.Correction.Route == ConcernReplacement) &&
					(group.Correction.Route != ConcernFollowup || !slices.Contains(report.AffectedWork, task.ID)) {
					continue
				}
				if concernAffects(tasks, task, pr, boundary, report) {
					return report.Input.ID
				}
			}
		}
	}
	return ""
}

func concernAffects(tasks []Task, task *Task, pr PipelineResolver, boundary ConcernBoundary, report ConcernReport) bool {
	handoffs := ConcernHandoffSources(tasks, report)
	if boundary == ConcernHandoff && handoffs[task.ID] {
		return true
	}
	affected := AffectedConcernWork(tasks, report, pr)
	if affected[task.ID] {
		return true
	}
	// A plan may remain safe to write or review while an ungenerated output
	// names a held prerequisite. Only its atomic handoff waits.
	if boundary == ConcernHandoff {
		state := &State{Tasks: tasks}
		for _, output := range task.Output {
			for _, dep := range output.TaskDependsOn {
				if affected[dep] {
					return true
				}
			}
			for _, dep := range output.ProviderDependencies {
				if affected[dep.ProviderTask] || handoffs[dep.ProviderTask] {
					return true
				}
				_, children, err := EffectiveProviderChildren(dep, state, pr)
				if err == nil && slices.ContainsFunc(children, func(id string) bool { return affected[id] }) {
					return true
				}
			}
		}
	}
	return false
}

func (r ConcernReport) allowsReview(task *Task) bool {
	decision := r.LatestDecision()
	return decision.Disposition == ConcernReview && decision.ReviewTask == task.ID &&
		task.ReviewCommit != nil && decision.ReviewSHA == *task.ReviewCommit
}

// ConcernReleaseIdentity distinguishes a released hold from the unchanged
// lifecycle boundary a handoff or merge may previously have parked on.
func ConcernReleaseIdentity(tasks []Task, task *Task, pr PipelineResolver, boundary ConcernBoundary) string {
	identity := ""
	for i := range tasks {
		for _, group := range tasks[i].DecompositionConcerns {
			for _, report := range group.Reports {
				if !report.Open() && concernAffects(tasks, task, pr, boundary, report) {
					identity += "|" + report.Input.ID + "@" + report.LatestDecision().At.UTC().Format(time.RFC3339Nano)
				}
			}
		}
	}
	return identity
}
