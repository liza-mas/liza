package models

import "time"

// IntegrationCoverageKind identifies the evidence variant stored for a
// contributing plan scope.
type IntegrationCoverageKind string

const (
	IntegrationCoverageApprovalAttestation IntegrationCoverageKind = "approval_attestation"
	IntegrationCoverageSliceReport         IntegrationCoverageKind = "slice_report"
)

// IsValid reports whether the coverage kind is part of the persisted schema.
func (kind IntegrationCoverageKind) IsValid() bool {
	return kind == IntegrationCoverageApprovalAttestation || kind == IntegrationCoverageSliceReport
}

// IntegrationAnalysisPhase identifies the integration boundary an analysis
// task reviews.
type IntegrationAnalysisPhase string

const (
	IntegrationAnalysisPhaseSlice  IntegrationAnalysisPhase = "slice"
	IntegrationAnalysisPhaseGlobal IntegrationAnalysisPhase = "global"
	IntegrationAnalysisPhaseDeep   IntegrationAnalysisPhase = "deep"
)

// IsValid reports whether the analysis phase is part of the persisted schema.
func (phase IntegrationAnalysisPhase) IsValid() bool {
	return phase == IntegrationAnalysisPhaseSlice || phase == IntegrationAnalysisPhaseGlobal || phase == IntegrationAnalysisPhaseDeep
}

// IntegrationAnalysisVerdict records the result of an immutable integration
// analysis.
type IntegrationAnalysisVerdict string

const (
	IntegrationAnalysisVerdictClean    IntegrationAnalysisVerdict = "clean"
	IntegrationAnalysisVerdictFindings IntegrationAnalysisVerdict = "findings"
)

// IsValid reports whether the analysis verdict is part of the persisted schema.
func (verdict IntegrationAnalysisVerdict) IsValid() bool {
	return verdict == IntegrationAnalysisVerdictClean || verdict == IntegrationAnalysisVerdictFindings
}

// IntegrationClosureStatus records the current terminal projection of the
// integration lifecycle.
type IntegrationClosureStatus string

const (
	IntegrationClosureStatusClean     IntegrationClosureStatus = "clean"
	IntegrationClosureStatusBlocked   IntegrationClosureStatus = "blocked"
	IntegrationClosureStatusExhausted IntegrationClosureStatus = "exhausted"
)

// IsValid reports whether the closure status is part of the persisted schema.
func (status IntegrationClosureStatus) IsValid() bool {
	return status == IntegrationClosureStatusClean ||
		status == IntegrationClosureStatusBlocked ||
		status == IntegrationClosureStatusExhausted
}

// IntegrationLifecycle is the goal-scoped ledger of immutable integration
// evidence and the current closure projection.
type IntegrationLifecycle struct {
	ContributingSet     *IntegrationContributingSet   `yaml:"contributing_set,omitempty" json:"contributing_set,omitempty"`
	Coverage            []IntegrationCoverageRecord   `yaml:"coverage,omitempty" json:"coverage,omitempty"`
	GlobalGenerations   []IntegrationGlobalGeneration `yaml:"global_generations,omitempty" json:"global_generations,omitempty"`
	DeepReviews         []IntegrationGlobalGeneration `yaml:"deep_reviews,omitempty" json:"deep_reviews,omitempty"`
	DeepAssessments     []DeepReviewAssessment        `yaml:"deep_review_assessments,omitempty" json:"deep_review_assessments,omitempty"`
	DeepReconciliations []DeepReviewReconciliation    `yaml:"deep_review_reconciliations,omitempty" json:"deep_review_reconciliations,omitempty"`
	DeepUsage           *DeepReviewUsage              `yaml:"deep_review_usage,omitempty" json:"deep_review_usage,omitempty"`
	MutationReceipts    []IntegrationMutationReceipt  `yaml:"mutation_receipts,omitempty" json:"mutation_receipts,omitempty"`
	RepairAssessments   []IntegrationRepairAssessment `yaml:"repair_assessments,omitempty" json:"repair_assessments,omitempty"`
	SkipDecisions       []IntegrationSkipDecision     `yaml:"skip_decisions,omitempty" json:"skip_decisions,omitempty"`
	Closure             *IntegrationClosure           `yaml:"closure,omitempty" json:"closure,omitempty"`
	PrematureRecovery   *IntegrationPrematureRecovery `yaml:"premature_recovery,omitempty" json:"premature_recovery,omitempty"`
	// DeferredValidation is the goal-scoped deferred-validation ledger
	// (ADR-0204).
	DeferredValidation *DeferredValidationLedger `yaml:"deferred_validation,omitempty" json:"deferred_validation,omitempty"`
}

// IntegrationPrematureRecovery preserves an unreviewed, empty-cohort global
// analysis retired by the operator before upstream planning was finished.
type IntegrationPrematureRecovery struct {
	At                      time.Time                  `yaml:"at" json:"at"`
	Reason                  string                     `yaml:"reason" json:"reason"`
	AnalysisTaskID          string                     `yaml:"analysis_task_id" json:"analysis_task_id"`
	PreviousContributingSet IntegrationContributingSet `yaml:"previous_contributing_set" json:"previous_contributing_set"`
	SourceCommit            string                     `yaml:"source_commit" json:"source_commit"`
	ReportCommit            string                     `yaml:"report_commit" json:"report_commit"`
	PreservationRef         string                     `yaml:"preservation_ref" json:"preservation_ref"`
}

// prematureRecoveryFirstGeneration is the first global generation left to an
// integration lifecycle after a premature recovery consumed generation 1.
const prematureRecoveryFirstGeneration = 2

// FirstGlobalGeneration reserves the retired analysis identity without consuming
// the budget of accepted global generations.
func (lifecycle *IntegrationLifecycle) FirstGlobalGeneration() int {
	if lifecycle != nil && lifecycle.PrematureRecovery != nil {
		return prematureRecoveryFirstGeneration
	}
	return 1
}

// IntegrationContributingSet freezes the plan scopes that contribute merged
// coding work to an integration lifecycle.
type IntegrationContributingSet struct {
	Scopes []IntegrationScopeSnapshot `yaml:"scopes" json:"scopes"`
}

// IntegrationScopeSnapshot binds a contributing plan to its distinct root
// coding-task lineages.
type IntegrationScopeSnapshot struct {
	PlanTaskID  string   `yaml:"plan_task_id" json:"plan_task_id"`
	RootTaskIDs []string `yaml:"root_task_ids" json:"root_task_ids"`
}

// IntegrationCoverageRecord is the tagged local-coverage union for one
// contributing plan.
type IntegrationCoverageRecord struct {
	PlanTaskID           string                           `yaml:"plan_task_id" json:"plan_task_id"`
	Kind                 IntegrationCoverageKind          `yaml:"kind" json:"kind"`
	ApprovalAttestations []IntegrationApprovalAttestation `yaml:"approval_attestations,omitempty" json:"approval_attestations,omitempty"`
	SliceReport          *IntegrationSliceReport          `yaml:"slice_report,omitempty" json:"slice_report,omitempty"`
}

// IntegrationApprovalAttestation reuses the immutable approval evidence for a
// contributing scope with one coding lineage.
type IntegrationApprovalAttestation struct {
	ReviewedTaskID     string   `yaml:"reviewed_task_id" json:"reviewed_task_id"`
	AcceptanceCriteria string   `yaml:"acceptance_criteria" json:"acceptance_criteria"`
	ReviewedCommit     string   `yaml:"reviewed_commit" json:"reviewed_commit"`
	Approver           string   `yaml:"approver" json:"approver"`
	Validation         []string `yaml:"validation" json:"validation"`
	MergeCommit        string   `yaml:"merge_commit" json:"merge_commit"`
}

// IntegrationSliceReport records the immutable result of one slice analysis.
// SourceCommit is the analyzed integration source; ReportCommit is the
// reviewed analyst artifact.
type IntegrationSliceReport struct {
	AnalysisTaskID string                     `yaml:"analysis_task_id" json:"analysis_task_id"`
	AnalysisKey    string                     `yaml:"analysis_key" json:"analysis_key"`
	Verdict        IntegrationAnalysisVerdict `yaml:"verdict" json:"verdict"`
	SourceCommit   string                     `yaml:"source_commit" json:"source_commit"`
	ReportCommit   string                     `yaml:"report_commit" json:"report_commit"`
}

// IntegrationGlobalGeneration records one ordered aggregate analysis.
type IntegrationGlobalGeneration struct {
	Generation     int                        `yaml:"generation" json:"generation"`
	AnalysisTaskID string                     `yaml:"analysis_task_id" json:"analysis_task_id"`
	AnalysisKey    string                     `yaml:"analysis_key" json:"analysis_key"`
	Verdict        IntegrationAnalysisVerdict `yaml:"verdict" json:"verdict"`
	SourceCommit   string                     `yaml:"source_commit" json:"source_commit"`
	ReportCommit   string                     `yaml:"report_commit" json:"report_commit"`
}

// IntegrationMutationReceipt records a task-attributed integration-ref change.
type IntegrationMutationReceipt struct {
	TaskID       string `yaml:"task_id" json:"task_id"`
	BeforeCommit string `yaml:"before_commit" json:"before_commit"`
	AfterCommit  string `yaml:"after_commit" json:"after_commit"`
}

// IntegrationRepairAssessment is the last repair reviewer's assessment of the
// prospective aggregate tree, bound to the review and the integration parent.
type IntegrationRepairAssessment struct {
	TaskID       string                           `yaml:"task_id" json:"task_id"`
	Baseline     IntegrationGlobalGeneration      `yaml:"baseline" json:"baseline"`
	DeepReview   *IntegrationGlobalGeneration     `yaml:"deep_review,omitempty" json:"deep_review,omitempty"`
	ParentCommit string                           `yaml:"parent_commit" json:"parent_commit"`
	ReviewCommit string                           `yaml:"review_commit" json:"review_commit"`
	Reviewer     string                           `yaml:"reviewer" json:"reviewer"`
	PriorRepairs []IntegrationApprovalAttestation `yaml:"prior_repairs,omitempty" json:"prior_repairs,omitempty"`
	Evidence     string                           `yaml:"evidence" json:"evidence"`
}

// IntegrationSkipDecision records reconciliation of a prospective review
// against the actual merged history. A rejected candidate can fall back to
// analysis without repeatedly attempting the same Git reconciliation.
type IntegrationSkipDecision struct {
	Assessment    int                            `yaml:"assessment" json:"assessment"`
	SourceCommit  string                         `yaml:"source_commit" json:"source_commit"`
	MutationCount int                            `yaml:"mutation_count" json:"mutation_count"`
	Repair        IntegrationApprovalAttestation `yaml:"repair" json:"repair"`
	Merges        []IntegrationMutationReceipt   `yaml:"merges,omitempty" json:"merges,omitempty"`
	Paths         []string                       `yaml:"paths,omitempty" json:"paths,omitempty"`
	Rejection     string                         `yaml:"rejection,omitempty" json:"rejection,omitempty"`
}

// IntegrationClosure projects the lifecycle's current terminal state. Clean
// closure fields identify the exact clean global generation and source.
type IntegrationClosure struct {
	Status       IntegrationClosureStatus `yaml:"status" json:"status"`
	Generation   int                      `yaml:"generation,omitempty" json:"generation,omitempty"`
	AnalysisKey  string                   `yaml:"analysis_key,omitempty" json:"analysis_key,omitempty"`
	SourceCommit string                   `yaml:"source_commit,omitempty" json:"source_commit,omitempty"`
	Reason       string                   `yaml:"reason,omitempty" json:"reason,omitempty"`
	SkipDecision int                      `yaml:"skip_decision,omitempty" json:"skip_decision,omitempty"`
}

// IntegrationDescendantChange attributes one descendant task's merged commit
// to an analysis review surface.
type IntegrationDescendantChange struct {
	TaskID string `yaml:"task_id" json:"task_id"`
	Commit string `yaml:"commit" json:"commit"`
}

// IntegrationAnalysisMetadata gives an analysis task a deterministic identity
// and immutable source surface.
type IntegrationAnalysisMetadata struct {
	Key                   string                        `yaml:"key" json:"key"`
	Phase                 IntegrationAnalysisPhase      `yaml:"phase" json:"phase"`
	Generation            int                           `yaml:"generation,omitempty" json:"generation,omitempty"`
	DeepReviewRecheck     int                           `yaml:"deep_review_recheck,omitempty" json:"deep_review_recheck,omitempty"`
	OriginatingPlanTaskID string                        `yaml:"originating_plan_task_id,omitempty" json:"originating_plan_task_id,omitempty"`
	RootTaskIDs           []string                      `yaml:"root_task_ids,omitempty" json:"root_task_ids,omitempty"`
	DescendantChanges     []IntegrationDescendantChange `yaml:"descendant_changes,omitempty" json:"descendant_changes,omitempty"`
	SourceCommit          string                        `yaml:"source_commit" json:"source_commit"`
	AffectedPaths         []string                      `yaml:"affected_paths,omitempty" json:"affected_paths,omitempty"`
	SourceSnapshotPaths   []string                      `yaml:"source_snapshot_paths,omitempty" json:"source_snapshot_paths,omitempty"`
}
