package ops

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/liza-mas/liza/internal/db"
	gitpkg "github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/gitenv"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/pipeline"
	"github.com/liza-mas/liza/internal/secretmask"
)

// IntegrationRepairReview describes the last direct repair's independent
// assessment target. Indirect or ambiguous repair attribution takes the
// normal global analysis path.
func IntegrationRepairReview(state *models.State, taskID, head string) *models.IntegrationRepairAssessment {
	e, err := newIntegrationProgressEvaluator(state)
	if err != nil {
		return nil
	}
	lifecycle := state.Goal.Integration
	if lifecycle == nil || len(lifecycle.GlobalGenerations) == 0 {
		return nil
	}
	latest := lifecycle.GlobalGenerations[len(lifecycle.GlobalGenerations)-1]
	if !models.IsFullReviewCommit(head) {
		return nil
	}
	return e.repairAssessmentTarget(latest, e.deepRepairBaseline(lifecycle, latest), taskID, head)
}

func (e *integrationProgressEvaluator) deepRepairBaseline(lifecycle *models.IntegrationLifecycle, global models.IntegrationGlobalGeneration) *models.IntegrationGlobalGeneration {
	deep := latestDeepReview(lifecycle)
	if deep == nil || deep.Verdict != models.IntegrationAnalysisVerdictFindings {
		return nil
	}
	if task := e.tasks[global.AnalysisTaskID]; task != nil && task.IntegrationAnalysis != nil &&
		task.IntegrationAnalysis.DeepReviewRecheck == deep.Generation && global.Verdict == models.IntegrationAnalysisVerdictFindings {
		return nil
	}
	return deep
}

func (e *integrationProgressEvaluator) repairAssessmentTarget(baseline models.IntegrationGlobalGeneration, deep *models.IntegrationGlobalGeneration, taskID, parent string) *models.IntegrationRepairAssessment {
	findings := baseline
	if deep != nil {
		findings = *deep
	}
	if findings.Verdict != models.IntegrationAnalysisVerdictFindings {
		return nil
	}
	analysis, task := e.tasks[findings.AnalysisTaskID], e.tasks[taskID]
	if analysis == nil || analysis.ReviewCommit == nil || *analysis.ReviewCommit != findings.ReportCommit ||
		task == nil || task.ReviewCommit == nil || !models.IsFullReviewCommit(*task.ReviewCommit) ||
		len(task.Validation) == 0 || len(analysis.Output) == 0 || !hasExecutedOutputTransition(analysis.TransitionsExecuted) ||
		!models.IsFullReviewCommit(findings.ReportCommit) || !models.IsFullReviewCommit(findings.SourceCommit) {
		return nil
	}
	target := &models.IntegrationRepairAssessment{
		TaskID: taskID, Baseline: baseline, DeepReview: deep, ParentCommit: parent, ReviewCommit: *task.ReviewCommit,
	}
	children := uniqueSortedStrings(e.children[analysis.ID])
	var directRepairs int
	found := false
	for _, id := range children {
		sibling := e.tasks[id]
		if sibling.IntegrationAnalysis != nil {
			continue
		}
		directRepairs++
		if sibling.RolePair != codingRolePair || len(sibling.SupersededBy) != 0 || len(e.children[id]) != 0 {
			return nil
		}
		if id == taskID {
			found = true
			continue
		}
		if sibling.Status != models.TaskStatusMerged || len(sibling.Validation) == 0 {
			return nil
		}
		approval, err := approvalAttestationFor(sibling)
		if err != nil {
			return nil
		}
		target.PriorRepairs = append(target.PriorRepairs, approval)
	}
	if !found || directRepairs != len(analysis.Output) {
		return nil
	}
	return target
}

// RecordIntegrationRepairAssessment is optional evidence from the current,
// independently assigned coding reviewer. It does not submit a task verdict.
func RecordIntegrationRepairAssessment(projectRoot, taskID, parent, reviewCommit, evidence string, authority models.AgentAuthority) error {
	if !models.IsFullReviewCommit(parent) || !models.IsFullReviewCommit(reviewCommit) || strings.TrimSpace(evidence) == "" {
		return &PreconditionError{Reason: "assessment requires full parent and review commits and evidence for the entire candidate"}
	}
	resolver, _, err := loadResolver(projectRoot)
	if err != nil {
		return err
	}
	ancestor, err := gitpkg.New(projectRoot).IsAncestor(parent, reviewCommit)
	if err != nil || !ancestor {
		return &PreconditionError{Reason: "the reviewed repair must include the assessed integration parent"}
	}
	bb := db.For(paths.New(projectRoot).StatePath())
	return withEffectiveIntegrationCompletionLinearization(projectRoot, "record integration repair assessment", func() error {
		return ModifyWithAgentAuthority(bb, authority, func(state *models.State) error {
			task := state.FindTask(taskID)
			agent := state.Agents[authority.ID]
			if task == nil || task.ReviewingBy == nil || *task.ReviewingBy != authority.ID ||
				task.AssignedTo == nil || *task.AssignedTo == authority.ID || agent.CurrentTask == nil || *agent.CurrentTask != taskID {
				return &PreconditionError{Reason: "assessment requires the repair's independent current reviewer"}
			}
			role, roleErr := resolver.ReviewerRole(task.RolePair)
			status, statusErr := resolver.ReviewingStatus(task.RolePair)
			if roleErr != nil || statusErr != nil || role != agent.Role || status != task.Status {
				return &PreconditionError{Reason: "assessment requires the assigned reviewer role and an active review"}
			}
			head, err := ResolveIntegrationHEAD(projectRoot, state.Config.IntegrationBranch)
			if err != nil {
				return err
			}
			target := IntegrationRepairReview(state, taskID, head)
			if target == nil || head != parent || target.ReviewCommit != reviewCommit {
				return &PreconditionError{Reason: "the reviewed integration repair candidate is absent or has changed"}
			}
			target.Reviewer = authority.ID
			target.Evidence = secretmask.New().MaskText(strings.TrimSpace(evidence))
			lifecycle := state.Goal.Integration
			if slices.ContainsFunc(lifecycle.RepairAssessments, func(existing models.IntegrationRepairAssessment) bool {
				return reflect.DeepEqual(existing, *target)
			}) {
				return nil
			}
			previous := snapshotIntegrationLifecycleState(state)
			lifecycle.RepairAssessments = append(lifecycle.RepairAssessments, *target)
			return validateIntegrationLifecycleTransition(previous, state)
		})
	})
}

// skipState finds an assessment or already recorded decision for this exact
// HEAD and mutation history, after the normal repair barriers have settled.
func (e *integrationProgressEvaluator) skipState(lifecycle *models.IntegrationLifecycle, baseline models.IntegrationGlobalGeneration, head string) (int, int) {
	deep := e.deepRepairBaseline(lifecycle, baseline)
	// A persisted skip remains effective when its Deep Review handoff is
	// superseded by a clean Deep Review of the exact same candidate. Use its
	// original finding source and still recheck the repair below.
	if closure := lifecycle.Closure; closure != nil && closure.SourceCommit == head &&
		closure.Generation == baseline.Generation && closure.AnalysisKey == baseline.AnalysisKey &&
		closure.SkipDecision > 0 && closure.SkipDecision <= len(lifecycle.SkipDecisions) {
		skip := lifecycle.SkipDecisions[closure.SkipDecision-1]
		if skip.Rejection == "" && skip.SourceCommit == head && skip.MutationCount == len(lifecycle.MutationReceipts) &&
			skip.Assessment > 0 && skip.Assessment <= len(lifecycle.RepairAssessments) {
			deep = lifecycle.RepairAssessments[skip.Assessment-1].DeepReview
		}
	}
	if (baseline.Verdict != models.IntegrationAnalysisVerdictFindings && deep == nil) ||
		e.analysisKeys[globalAnalysisKey(baseline.Generation+1)] != nil {
		return 0, 0
	}
	for i := len(lifecycle.RepairAssessments) - 1; i >= 0; i-- {
		a := lifecycle.RepairAssessments[i]
		task := e.tasks[a.TaskID]
		if a.Baseline != baseline || !reflect.DeepEqual(a.DeepReview, deep) || a.Evidence == "" || task == nil || task.Status != models.TaskStatusMerged ||
			task.MergeCommit == nil || *task.MergeCommit != head || task.ApprovedBy == nil || *task.ApprovedBy != a.Reviewer {
			continue
		}
		target := e.repairAssessmentTarget(baseline, deep, a.TaskID, a.ParentCommit)
		if target == nil || target.ReviewCommit != a.ReviewCommit || !reflect.DeepEqual(target.PriorRepairs, a.PriorRepairs) {
			continue
		}
		for j := len(lifecycle.SkipDecisions) - 1; j >= 0; j-- {
			skip := lifecycle.SkipDecisions[j]
			if skip.Assessment == i+1 && skip.SourceCommit == head && skip.MutationCount == len(lifecycle.MutationReceipts) {
				return 0, j + 1
			}
		}
		return i + 1, 0
	}
	return 0, 0
}

func assessMergedIntegrationSkip(state *models.State, projectRoot, head string, assessment int) models.IntegrationSkipDecision {
	lifecycle := state.Goal.Integration
	a := lifecycle.RepairAssessments[assessment-1]
	decision := models.IntegrationSkipDecision{
		Assessment: assessment, SourceCommit: head, MutationCount: len(lifecycle.MutationReceipts),
	}
	repair := state.FindTask(a.TaskID)
	approval, err := approvalAttestationFor(repair)
	if err != nil {
		decision.Rejection = "the final repair has incomplete approval evidence"
		return decision
	}
	decision.Repair = approval
	merges, ok := reviewedIntegrationMergeChain(projectRoot, lifecycle.MutationReceipts, a, approval, head)
	if !ok {
		decision.Rejection = "the reviewed repairs do not account for the entire integration range"
		return decision
	}
	decision.Merges = merges
	surface, err := BuildGlobalIntegrationSurface(state, projectRoot, a.Baseline.Generation+1)
	if err != nil {
		decision.Rejection = "the full cross-plan change surface could not be established"
		return decision
	}
	var paths []string
	for _, merge := range merges {
		output, err := gitenv.Output(projectRoot, "diff", "--no-renames", "--name-only", merge.BeforeCommit, merge.AfterCommit, "--")
		if err != nil {
			decision.Rejection = "the paths in a reviewed repair merge could not be established"
			return decision
		}
		if names := strings.TrimSpace(string(output)); names != "" {
			// Use the same Git-quoted path representation as the seam surface.
			paths = append(paths, strings.Split(names, "\n")...)
		}
	}
	decision.Paths = uniqueSortedStrings(paths)
	for _, seam := range surface.SeamPaths {
		if slices.Contains(decision.Paths, seam.Name) {
			decision.Rejection = "the repair range touches a declared cross-plan seam"
			break
		}
	}
	if len(decision.Paths) == 0 {
		decision.Rejection = "the repair range has no attributable changes"
	}
	return decision
}

func reviewedIntegrationMergeChain(root string, receipts []models.IntegrationMutationReceipt, assessment models.IntegrationRepairAssessment, last models.IntegrationApprovalAttestation, head string) ([]models.IntegrationMutationReceipt, bool) {
	want := make(map[string]models.IntegrationApprovalAttestation, len(assessment.PriorRepairs)+1)
	for _, repair := range append(slices.Clone(assessment.PriorRepairs), last) {
		want[repair.MergeCommit] = repair
	}
	byParent := map[string]models.IntegrationMutationReceipt{}
	for _, receipt := range receipts {
		if repair, ok := want[receipt.AfterCommit]; ok {
			if _, duplicate := byParent[receipt.BeforeCommit]; duplicate || receipt.TaskID != repair.ReviewedTaskID {
				return nil, false
			}
			byParent[receipt.BeforeCommit] = receipt
		}
	}
	source := assessment.Baseline.SourceCommit
	if assessment.DeepReview != nil {
		source = assessment.DeepReview.SourceCommit
		// The approved report travels through the ordinary merge path. It
		// changes only its report artifact and may precede the repair chain.
		for _, receipt := range receipts {
			if receipt.TaskID == assessment.DeepReview.AnalysisTaskID && receipt.BeforeCommit == source &&
				matchesReviewedMerge(root, receipt, assessment.DeepReview.ReportCommit) {
				source = receipt.AfterCommit
				break
			}
		}
	}
	commit := source
	if len(byParent) != len(want) || len(want) != len(assessment.PriorRepairs)+1 {
		return nil, false
	}
	g := gitpkg.New(root)
	chain := make([]models.IntegrationMutationReceipt, 0, len(want))
	for range len(want) {
		merge, ok := byParent[commit]
		if !ok || !models.IsFullReviewCommit(commit) || !models.IsFullReviewCommit(merge.AfterCommit) {
			return nil, false
		}
		review := want[merge.AfterCommit].ReviewedCommit
		if !models.IsFullReviewCommit(review) {
			return nil, false
		}
		containsParent, err := g.IsAncestor(commit, review)
		if err != nil || !containsParent || !matchesReviewedMerge(root, merge, review) {
			return nil, false
		}
		delete(byParent, commit)
		commit = merge.AfterCommit
		chain = append(chain, merge)
	}
	start := slices.IndexFunc(receipts, func(receipt models.IntegrationMutationReceipt) bool {
		return receipt.BeforeCommit == source
	})
	return chain, start >= 0 && slices.Equal(receipts[start:], chain) &&
		commit == head && chain[len(chain)-1].TaskID == assessment.TaskID &&
		chain[len(chain)-1].BeforeCommit == assessment.ParentCommit
}

func matchesReviewedMerge(root string, merge models.IntegrationMutationReceipt, review string) bool {
	if merge.AfterCommit == review {
		return true
	}
	raw, err := gitenv.Output(root, "rev-list", "--parents", "-n", "1", merge.AfterCommit, "--")
	if err != nil || !slices.Equal(strings.Fields(string(raw)), []string{merge.AfterCommit, merge.BeforeCommit, review}) {
		return false
	}
	// A merge may have changed the reviewed tree during conflict resolution.
	_, err = gitenv.Output(root, "diff", "--quiet", review, merge.AfterCommit, "--")
	return err == nil
}

// evaluateIntegrationReconciliation resolves the Git-dependent alternative
// before any task projection. On refusal the ordinary decision stays intact.
func evaluateIntegrationReconciliation(state *models.State, capability pipeline.SlicedIntegrationCapability, root, head string) (models.IntegrationProgressDecision, *models.IntegrationSkipDecision, error) {
	decision, err := EvaluateIntegrationProgress(state, capability, head)
	if err != nil || decision.SkipAssessment == 0 {
		return decision, nil, err
	}
	skip := assessMergedIntegrationSkip(state, root, head, decision.SkipAssessment)
	if skip.Rejection == "" {
		decision.GlobalRequest = nil
		decision.Blocked, decision.Exhausted = nil, false
	}
	return decision, &skip, nil
}

func projectIntegrationSkip(lifecycle *models.IntegrationLifecycle, skip *models.IntegrationSkipDecision, result *models.ReconcileIntegrationAnalysesResult) bool {
	if skip == nil {
		return false
	}
	lifecycle.SkipDecisions = append(lifecycle.SkipDecisions, *skip)
	if skip.Rejection != "" {
		return true
	}
	baseline := lifecycle.RepairAssessments[skip.Assessment-1].Baseline
	lifecycle.Closure = &models.IntegrationClosure{
		Status: models.IntegrationClosureStatusClean, Generation: baseline.Generation, AnalysisKey: baseline.AnalysisKey,
		SourceCommit: skip.SourceCommit, SkipDecision: len(lifecycle.SkipDecisions),
		Reason: fmt.Sprintf("independent no-impact assessment %d for reviewed repair %s", skip.Assessment, skip.Repair.ReviewedTaskID),
	}
	result.SkippedCommit = skip.SourceCommit
	return true
}
