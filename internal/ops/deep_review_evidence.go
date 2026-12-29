package ops

import (
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/secretmask"
)

var deepFindingID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,79}$`)

func isDeepReviewTask(task *models.Task) bool {
	return task != nil && task.IntegrationAnalysis != nil && task.IntegrationAnalysis.Phase == models.IntegrationAnalysisPhaseDeep
}

func deepRepairLimitReached(state *models.State, taskID string) bool {
	policy := state.Config.DeepReview.WithDefaults()
	rounds := 0
	for _, report := range state.Goal.Integration.DeepReviews {
		if report.Verdict == models.IntegrationAnalysisVerdictFindings {
			rounds++
		}
		if report.AnalysisTaskID == taskID {
			return rounds > policy.RepairRoundLimit
		}
	}
	return false
}

func preserveDeepReviewReport(projectRoot string, task *models.Task) error {
	if task.ReviewCommit == nil || !models.IsFullReviewCommit(*task.ReviewCommit) ||
		task.BaseCommit == nil || *task.BaseCommit != task.IntegrationAnalysis.SourceCommit {
		return &PreconditionError{Reason: "Deep Review verdict requires a report on the pinned source"}
	}
	g := git.New(projectRoot)
	report := *task.ReviewCommit
	source := task.IntegrationAnalysis.SourceCommit
	if ancestor, err := g.IsAncestor(source, report); err != nil || !ancestor || source == report {
		return &PreconditionError{Reason: "Deep Review verdict requires the report to descend from the pinned source"}
	}
	path := "specs/deep-review/" + task.ID + ".md"
	files, err := g.DiffFiles(projectRoot, source, report)
	if err != nil || len(files) != 1 || files[0] != path {
		return &PreconditionError{Reason: fmt.Sprintf("Deep Review submission must change only its report %s", path)}
	}
	for _, output := range task.Output {
		if paths.SplitRefFile(output.SpecRef) != path || paths.SplitRefFragment(output.SpecRef) == "" {
			return &PreconditionError{Reason: "Deep Review repairs must cite a finding anchor in the submitted report"}
		}
	}
	ref := "refs/deep-review/" + report
	if existing, err := g.GetCommitSHA(ref); err == nil && existing == report {
		return nil
	}
	return g.UpdateRef(ref, report, createOnlyOldValue(report))
}

// RecordDeepReviewEvidence persists one independent assessment, or one
// reconciliation against the current submission, outside the review worktree.
func RecordDeepReviewEvidence(projectRoot, taskID, source, report, evidence string, findings []models.DeepReviewFinding, withdrawals map[string]string, authority models.AgentAuthority) error {
	if !models.IsFullReviewCommit(source) || strings.TrimSpace(evidence) == "" {
		return &PreconditionError{Reason: "Deep Review evidence requires the full source commit and an assessment summary"}
	}
	if report != "" && (!models.IsFullReviewCommit(report) || len(findings) > 0) || report == "" && len(withdrawals) > 0 {
		return &PreconditionError{Reason: "provide findings during independent assessment and withdrawals during report reconciliation"}
	}
	masker := secretmask.New()
	evidence = masker.MaskText(strings.TrimSpace(evidence))
	if len(findings) == 0 {
		findings = nil
	}
	ids := make(map[string]bool)
	for idx := range findings {
		finding := &findings[idx]
		if !deepFindingID.MatchString(finding.ID) || ids[finding.ID] || strings.TrimSpace(finding.Evidence) == "" ||
			(finding.Priority != "P0" && finding.Priority != "P1" && finding.Priority != "P2") {
			return &PreconditionError{Reason: "independent blockers need unique lowercase finding IDs, P0–P2 priority, and evidence"}
		}
		ids[finding.ID] = true
		finding.Evidence = masker.MaskText(strings.TrimSpace(finding.Evidence))
	}
	for id, reason := range withdrawals {
		if !deepFindingID.MatchString(id) || strings.TrimSpace(reason) == "" {
			return &PreconditionError{Reason: "each withdrawal needs a finding ID and supporting evidence"}
		}
		withdrawals[id] = masker.MaskText(strings.TrimSpace(reason))
	}
	resolver, _, err := loadResolver(projectRoot)
	if err != nil {
		return err
	}
	reviewing, err := resolver.ReviewingStatus(deepReviewRolePair)
	if err != nil {
		return err
	}
	bb := db.For(paths.New(projectRoot).StatePath())
	return ModifyWithAgentAuthority(bb, authority, func(state *models.State) error {
		task := state.FindTask(taskID)
		agent := state.Agents[authority.ID]
		if !isDeepReviewTask(task) || task.RolePair != deepReviewRolePair || task.Status != reviewing ||
			task.ReviewingBy == nil || *task.ReviewingBy != authority.ID || task.AssignedTo == nil ||
			*task.AssignedTo == authority.ID || agent.CurrentTask == nil || *agent.CurrentTask != taskID ||
			task.IntegrationAnalysis.SourceCommit != source || task.ReviewCommit == nil || state.Goal.Integration == nil {
			return &PreconditionError{Reason: "Deep Review evidence requires the current independent review assignment at the pinned source"}
		}
		lifecycle := state.Goal.Integration
		assessment := independentDeepAssessment(lifecycle, taskID, source, authority.ID)
		if report == "" {
			if assessment != nil {
				if assessment.Evidence == evidence && reflect.DeepEqual(assessment.Findings, findings) {
					return nil
				}
				return &PreconditionError{Reason: "the independent assessment is already recorded and cannot change"}
			}
			lifecycle.DeepAssessments = append(lifecycle.DeepAssessments, models.DeepReviewAssessment{
				TaskID: taskID, SourceCommit: source, Reviewer: authority.ID, At: time.Now().UTC(), Evidence: evidence, Findings: findings,
			})
			return nil
		}
		if assessment == nil || report != *task.ReviewCommit {
			return &PreconditionError{Reason: "record independent evidence first and reconcile the exact submitted report"}
		}
		lifecycle.DeepReconciliations = append(lifecycle.DeepReconciliations, models.DeepReviewReconciliation{
			TaskID: taskID, ReportCommit: report, Reviewer: authority.ID, Evidence: evidence, Withdrawals: withdrawals,
		})
		return nil
	})
}

func independentDeepAssessment(lifecycle *models.IntegrationLifecycle, taskID, source, reviewer string) *models.DeepReviewAssessment {
	for idx := range lifecycle.DeepAssessments {
		record := &lifecycle.DeepAssessments[idx]
		if record.TaskID == taskID && record.SourceCommit == source && record.Reviewer == reviewer {
			return record
		}
	}
	return nil
}

type DeepReviewObservation struct {
	ID             string                   `json:"id"`
	Description    string                   `json:"description"`
	Recommendation string                   `json:"recommendation"`
	Severity       models.DiscoverySeverity `json:"severity"`
}

// RecordDeepReviewObservations sends follow-up through the existing discovery
// channel. Critical observations use the immediate orchestrator wake path.
func RecordDeepReviewObservations(projectRoot, taskID, source string, observations []DeepReviewObservation, authority models.AgentAuthority) error {
	bb := db.For(paths.New(projectRoot).StatePath())
	masker := secretmask.New()
	return ModifyWithAgentAuthority(bb, authority, func(state *models.State) error {
		task := state.FindTask(taskID)
		agent := state.Agents[authority.ID]
		if !isDeepReviewTask(task) || task.IntegrationAnalysis.SourceCommit != source ||
			agent.CurrentTask == nil || *agent.CurrentTask != taskID {
			return &PreconditionError{Reason: "Deep Review observations require the current task and source"}
		}
		for _, observation := range observations {
			discovery := models.Discovery{
				ID: taskID + "-" + observation.ID, During: taskID, By: authority.ID, Created: time.Now().UTC(),
				Description:    masker.MaskText(strings.TrimSpace(observation.Description)),
				Recommendation: masker.MaskText(strings.TrimSpace(observation.Recommendation)),
				Severity:       observation.Severity, Urgency: models.DiscoveryUrgencyDeferred,
			}
			if !deepFindingID.MatchString(observation.ID) || discovery.Description == "" || discovery.Recommendation == "" || !discovery.IsValidSeverity() {
				return &PreconditionError{Reason: "each observation requires a stable ID, description, recommendation and severity"}
			}
			if discovery.Severity == models.DiscoverySeverityCritical {
				discovery.Urgency = models.DiscoveryUrgencyImmediate
			}
			index := slices.IndexFunc(state.Discovered, func(existing models.Discovery) bool { return existing.ID == discovery.ID })
			if index < 0 {
				state.Discovered = append(state.Discovered, discovery)
				continue
			}
			// An exact replay is idempotent; another record under a taken ID
			// would be dropped, a critical one with its immediate wake.
			if !sameDeepReviewObservation(state.Discovered[index], discovery) {
				return &PreconditionError{Reason: fmt.Sprintf("Deep Review observation %s is already recorded differently; record this one under its own ID", observation.ID)}
			}
		}
		return nil
	})
}

// sameDeepReviewObservation reports whether two discoveries record the same
// observation by the same agent, whenever recorded; urgency follows severity.
func sameDeepReviewObservation(existing, replay models.Discovery) bool {
	return existing.By == replay.By && existing.During == replay.During && existing.Description == replay.Description &&
		existing.Recommendation == replay.Recommendation && existing.Severity == replay.Severity
}

func validateDeepReviewVerdict(state *models.State, task *models.Task, reviewer string, approving bool) error {
	if !isDeepReviewTask(task) {
		return nil
	}
	lifecycle := state.Goal.Integration
	source := task.IntegrationAnalysis.SourceCommit
	if lifecycle == nil || independentDeepAssessment(lifecycle, task.ID, source, reviewer) == nil {
		return &PreconditionError{Reason: "record the reviewer's independent Deep Review assessment before submitting a verdict"}
	}
	if !approving {
		return nil
	}
	if task.ReviewCommit == nil || task.BaseCommit == nil || *task.BaseCommit != source {
		return &PreconditionError{Reason: "Deep Review report commit and source boundary are required"}
	}
	var reconciliation *models.DeepReviewReconciliation
	for idx := len(lifecycle.DeepReconciliations) - 1; idx >= 0; idx-- {
		record := &lifecycle.DeepReconciliations[idx]
		if record.TaskID == task.ID && record.ReportCommit == *task.ReviewCommit && record.Reviewer == reviewer {
			reconciliation = record
			break
		}
	}
	if reconciliation == nil {
		return &PreconditionError{Reason: "record reconciliation of the independent assessments against the submitted Deep Review report"}
	}
	repairs := make(map[string]bool)
	for _, output := range task.Output {
		repairs[paths.SplitRefFragment(output.SpecRef)] = true
	}
	for _, assessment := range lifecycle.DeepAssessments {
		if assessment.TaskID != task.ID || assessment.SourceCommit != source {
			continue
		}
		for _, finding := range assessment.Findings {
			if !repairs[finding.ID] && strings.TrimSpace(reconciliation.Withdrawals[finding.ID]) == "" {
				return &PreconditionError{Reason: fmt.Sprintf("unresolved independent Deep Review blocker %s needs an approved repair or evidenced withdrawal", finding.ID)}
			}
		}
	}
	return nil
}
