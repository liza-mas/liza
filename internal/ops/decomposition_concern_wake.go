package ops

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/liza-mas/liza/internal/alerts"
	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
)

type ConcernAttention struct {
	ReportID string
	ParentID string
	Signal   string
}

func DecompositionConcernAttention(state *models.State, pr models.PipelineResolver) []ConcernAttention {
	var pending []ConcernAttention
	now := time.Now().UTC()
	for i := range state.Tasks {
		for _, group := range state.Tasks[i].DecompositionConcerns {
			for _, report := range group.Reports {
				signal := concernSignal(state, group, report, pr, now)
				if signal != "" && signal != report.SeenSignal {
					pending = append(pending, ConcernAttention{report.Input.ID, report.Input.ParentID, signal})
				}
			}
		}
	}
	return pending
}

func CountOpenDecompositionConcerns(state *models.State) int {
	count := 0
	for i := range state.Tasks {
		for _, group := range state.Tasks[i].DecompositionConcerns {
			for _, report := range group.Reports {
				if report.Open() {
					count++
				}
			}
		}
	}
	return count
}

func concernSignal(state *models.State, group models.DecompositionConcern, report models.ConcernReport, pr models.PipelineResolver, now time.Time) string {
	disposition := report.LatestDecision().Disposition
	if !report.Open() || disposition == models.ConcernEscalated {
		return ""
	}
	if disposition == models.ConcernClarification {
		origin := state.FindTask(report.Input.TaskID)
		if origin != nil && pr != nil {
			for _, owner := range []*string{origin.AssignedTo, origin.ReviewingBy} {
				if owner != nil && canReportConcern(state, pr, origin, *owner, now) {
					return ""
				}
			}
		}
		return "clarification-without-owner"
	}
	boundaries := concernWorkBoundaries(state, report, group.Correction, pr)
	if group.Correction != nil {
		id := group.Correction.TaskID
		correction := state.FindTask(id)
		if correction != nil {
			boundaries[id] = string(correction.Status)
		}
	}
	parent := state.FindTask(report.Input.ParentID)
	if parent != nil && parent.PlanAmendment != nil {
		boundaries["#applied"] = fmt.Sprint(parent.PlanAmendment.Applied)
	}
	data, _ := json.Marshal(boundaries)
	return lifecycleDigest(data)
}

// ConsumeConcernAttention acknowledges only signals rendered by the
// successful turn. A new task boundary or report observed during the turn
// remains eligible after restart.
func ConsumeConcernAttention(root string, bb *db.Blackboard, authority models.AgentAuthority, observed []ConcernAttention, pr models.PipelineResolver) error {
	var unattended []models.ConcernReport
	err := ModifyWithAgentAuthority(bb, authority, func(state *models.State) error {
		for _, attention := range observed {
			group, report := findConcern(state, attention.ReportID)
			if report == nil || !report.Open() ||
				concernSignal(state, *group, *report, pr, time.Now().UTC()) != attention.Signal {
				continue
			}
			report.SeenSignal = attention.Signal
			if concernNeedsOperator(state, *report, pr) {
				unattended = append(unattended, *report)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, report := range unattended {
		if err := writeConcernAlert(root, report, "left unresolved after an orchestration turn", "unresolved"); err != nil {
			return err
		}
	}
	return nil
}

func concernNeedsOperator(state *models.State, report models.ConcernReport, pr models.PipelineResolver) bool {
	decision := report.LatestDecision()
	switch decision.Disposition {
	case "", models.ConcernAcknowledged, models.ConcernClarification:
		return true
	case models.ConcernCorrecting:
		if decision.Correction != nil {
			task := state.FindTask(decision.Correction.TaskID)
			return task == nil || task.Status.IsTerminal()
		}
	case models.ConcernReview:
		task := state.FindTask(decision.ReviewTask)
		if task == nil || optionalValue(task.ReviewCommit) != decision.ReviewSHA {
			return true
		}
		if pr == nil {
			return false
		}
		submitted, _ := pr.SubmittedStatus(task.RolePair)
		partial, _ := pr.PartiallyApprovedStatus(task.RolePair)
		reviewing, _ := pr.ReviewingStatus(task.RolePair)
		reviewing2, _ := pr.Reviewing2Status(task.RolePair)
		return task.Status != submitted && task.Status != partial && !isReviewingStatus(task.Status, reviewing, reviewing2)
	}
	return false
}

func writeConcernAlert(root string, report models.ConcernReport, reason, signal string) error {
	category := "DECOMPOSITION CONCERN"
	return alerts.Write(paths.New(root).AlertsLogPath(), alerts.Alert{
		Timestamp: time.Now().UTC(), Level: alerts.AlertLevelWarning, Category: category,
		OnceKey: category + "|" + report.Input.ID + "|" + signal,
		Message: fmt.Sprintf("Decomposition concern %s for %s is %s. Inspect with %s and give a ruling with %s.",
			report.Input.ID, report.Input.ParentID, reason,
			brand.Command("list-decomposition-concerns", "--task", report.Input.ParentID),
			brand.Command(addHumanNoteOperation, report.Input.TaskID, "--note-file", "<path>")),
	})
}
