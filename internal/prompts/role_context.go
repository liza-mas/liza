package prompts

import (
	"fmt"

	"github.com/liza-mas/liza/internal/models"
)

// PlannerArtifactPointer binds navigation to the task that produced an artifact.
// Commit is empty when that producer has no merged, reviewed attribution.
type PlannerArtifactPointer struct {
	Kind       string
	Ref        string
	Refs       []string
	File       string
	ProducerID string
	Commit     string
	Unresolved string
	Units      []PlannerUnitPointer
}

// ShellSnapshot formats one immutable git object without interpolating shell code.
func (p PlannerArtifactPointer) ShellSnapshot() string {
	return shellQuote(p.Commit + ":" + p.File)
}

// PlannerUnitPointer preserves actual task identity and its assigned plan heading.
type PlannerUnitPointer struct {
	ID      string
	Status  string
	PlanRef string
}

// PlannerProviderSummary is advisory existing-state context, never a new edge.
type PlannerProviderSummary struct {
	ID          string
	Status      string
	Reasons     []string
	Artifacts   []PlannerArtifactPointer
	Unavailable string
}

// PlannerReworkPointer is a cited section of the retained rejected snapshot.
type PlannerReworkPointer struct {
	File       string
	Heading    string
	Commit     string
	StartLine  int
	EndLine    int
	CitedLines []int
}

func (p PlannerReworkPointer) ShellSnapshot() string {
	return shellQuote(p.Commit + ":" + p.File)
}

func (p PlannerReworkPointer) ShellRange() string {
	return shellQuote(fmt.Sprintf("%d,%dp", p.StartLine, p.EndLine))
}

// CompletedTaskSummary provides context about completed tasks for integration analysis.
type CompletedTaskSummary struct {
	ID          string
	Description string
	DoneWhen    string
	SpecRef     string
}

// IntegrationPlanSummary is the bounded originating-plan view for a slice.
type IntegrationPlanSummary struct {
	ID          string
	Description string
	DoneWhen    string
	SpecRef     string
	PlanRef     string
	ArchRef     string
}

// IntegrationDescendantSummary binds persisted change attribution to the
// acceptance and decomposition context of one metadata-named task.
type IntegrationDescendantSummary struct {
	ID            string
	Description   string
	DoneWhen      string
	SpecRef       string
	Commit        string
	DependsOn     []string
	Decomposition *models.DecompositionManifest
}

// IntegrationApprovalSummary is the compact prompt view of reused coding
// review evidence for one contributing scope.
type IntegrationApprovalSummary struct {
	ReviewedTaskID     string
	AcceptanceCriteria string
	ReviewedCommit     string
	Approver           string
	Validation         []string
	MergeCommit        string
}

// IntegrationSliceReportSummary is the compact prompt view of slice evidence.
type IntegrationSliceReportSummary struct {
	AnalysisTaskID string
	AnalysisKey    string
	Verdict        string
	SourceCommit   string
	ReportCommit   string
}

// IntegrationCoverageSummary is one tagged row in the global coverage map.
type IntegrationCoverageSummary struct {
	PlanTaskID           string
	Kind                 string
	ApprovalAttestations []IntegrationApprovalSummary
	SliceReport          *IntegrationSliceReportSummary
}

// IntegrationTaskChangeSummary is one goal task's reviewed change range.
type IntegrationTaskChangeSummary struct {
	ID           string
	Description  string
	BaseCommit   string
	ReviewCommit string
	PathCount    int
}

// IntegrationPlanSurfaceSummary is the goal-owned change of one contributing plan.
type IntegrationPlanSurfaceSummary struct {
	PlanTaskID         string
	Tasks              []IntegrationTaskChangeSummary
	PathCount          int
	InterfacesOwned    []string
	InterfacesConsumed []string
}

// IntegrationSeamSummary is a path or declared interface shared by plans.
type IntegrationSeamSummary struct {
	Name        string
	PlanTaskIDs []string
}

// TaskGraphDigest provides bounded task graph context so agents can load exact
// related tasks instead of pulling the full task list.
type TaskGraphDigest struct {
	Entries []TaskGraphEntry
	Omitted TaskGraphOmittedSummary
}

// TaskGraphEntry is a compact, prompt-safe summary of a task related to the
// assigned task.
type TaskGraphEntry struct {
	ID                string
	Description       string
	Status            string
	Relations         []string
	SharedRefs        []string
	Children          []TaskGraphChildSummary
	RemainingChildren int
	BlockedReason     string
	RepairOperation   string
}

// TaskGraphChildSummary is a bounded summary of a direct generated child task.
type TaskGraphChildSummary struct {
	ID                 string
	Status             string
	RolePair           string
	DependsOn          []string
	RemainingDependsOn int
}

// TaskGraphOmittedSummary summarizes low-salience related tasks omitted from
// the rendered digest to keep prompt size bounded.
type TaskGraphOmittedSummary struct {
	Count              int
	StatusCounts       []TaskGraphCount
	RelationCounts     []TaskGraphCount
	SampleIDs          []string
	RemainingSampleIDs int
}

// TaskGraphCount is a stable key/count pair for prompt rendering.
type TaskGraphCount struct {
	Name  string
	Count int
}

// ParentTaskContext provides context about a parent task for architecture consolidation.
type ParentTaskContext struct {
	ID          string
	Description string
	DoneWhen    string
	SpecRef     string
	EpicRef     string
	PlanRef     string
}

// ScipIndexRef carries prompt-safe metadata for one available SCIP index.
type ScipIndexRef struct {
	Language string
	Path     string
}

// StacklitIndexRef carries prompt-safe metadata for one available Stacklit index.
type StacklitIndexRef struct {
	Path string
}

// FunctionalClusterIndexRef carries prompt-safe metadata for one available
// Functional Clusters artifact.
type FunctionalClusterIndexRef struct {
	Path string
}

// LegacyArtifactReference preserves the existing read route for one task
// scalar ref that was not classified as a strict carrier at integration HEAD.
type LegacyArtifactReference struct {
	Field string
	Ref   string
	File  string
}

// WorkUnderReview is a reviewed range that changes strict documents. They are
// links at any prompt size: the reviewer assesses them, and reads them whole.
type WorkUnderReview struct {
	Documents  []DocumentUnderReview
	OtherFiles []string
}

// DocumentUnderReview is one strict document of the reviewed range.
type DocumentUnderReview struct {
	Path       string
	Revision   string
	Characters int
}

// ReducedReference is a reference turned from pasted text into a link because
// the prompt was over its character limit.
type ReducedReference struct {
	Target      string // quoted path#heading
	Revision    string
	Characters  int
	Obligations []string
	Required    bool // declared by the work under review
}

// TaskCorrectiveContext carries bounded evidence plus recorded scope exceptions,
// which add file scope only; never lifecycle or review authority.
type TaskCorrectiveContext struct {
	Unblock         *TaskUnblockResolution
	Notes           []TaskHumanNote
	OmittedNotes    int
	ScopeExceptions []TaskScopeException
}

// TaskScopeException is one recorded unblock-time grant (ADR-0206): the only
// carrier in this context that changes anything, and it adds file scope only.
type TaskScopeException struct {
	Timestamp string
	Agent     string
	Files     []string
	Change    string
	Unchanged string
}

type TaskUnblockResolution struct {
	Timestamp string
	Agent     string
	Reason    string
	Truncated bool
}

type TaskHumanNote struct {
	Timestamp     string
	Target        string
	Message       string
	Source        string
	Operation     string
	OperatorInput bool // recorded CLI provenance, not authenticated authority
	Truncated     bool
}

// RoleContextData is the unified template data type for all role template blocks.
// Each field group is populated as appropriate for the role being rendered.
// Fields not relevant to a particular role remain at their zero value.
type RoleContextData struct {
	requiredReads *RequiredReads

	// Identity
	Role                 string // canonical role name (e.g., "coder", "code-reviewer")
	AgentID              string // agent instance ID (e.g., "coder-1")
	RoleType             string // "doer", "reviewer", or "orchestrator"
	CLIName              string // exact tool identity, independent of shared backend/contract
	AwaitIntervalSeconds int

	// Task (populated for doer and reviewer roles)
	TaskID             string
	Description        string
	DoneWhen           string
	Scope              string
	SpecRef            string
	EpicRef            string // epic document path only (no fragment)
	EpicSection        string // epic anchor fragment (capability section), empty if none
	EpicSlug           string // filesystem-safe slug derived from EpicRef filename
	PlanRef            string // coding plan path only (no fragment)
	PlanSection        string // coding plan anchor fragment, empty if none
	ArchRef            string // path to architecture document, empty if none
	ArchSection        string // exact architecture anchor fragment, empty if none
	RCARequired        bool   // objective is a defect fix: plan must carry a reviewed RCA
	ValidationCommands []string
	ValidationNotes    []models.ValidationNote
	CorrectiveContext  *TaskCorrectiveContext
	// DeclareValidationPrerequisites: every role consuming this task's output[]
	// launches on a CLI asserting validation_execution: local, so planners
	// declare validation_prerequisites and reviewers check them.
	DeclareValidationPrerequisites bool
	// DeclareRuntimeInputs: the project configures a runtime-input registry,
	// so planners declare live validation inputs and reviewers check them.
	DeclareRuntimeInputs bool
	// TestFilePatterns is the submission test-file matcher display text the
	// runtime resolves for the templates that name it.
	TestFilePatterns string
	// DirectCodingAllocationAvailable is supplied by the frozen pipeline route,
	// so legacy architecture prompts cannot opt into an unavailable handoff.
	DirectCodingAllocationAvailable bool
	// RuntimeInputs are this task's declared live inputs (ADR-0169).
	RuntimeInputs            []models.RuntimeInput
	ProviderDependencies     []models.ProviderDependency
	DescendantDependencies   []models.DescendantDependency
	AcceptanceSource         *models.AcceptanceSource
	AcceptanceReceipt        *models.AcceptanceReceipt
	DestructiveDB            bool
	AdmissionMatches         []string // admission-limit substrings; a local match runs through admit (ADR-0209)
	TaskDecomposition        *models.DecompositionManifest
	ValidationPlan           string
	Worktree                 string // resolved absolute path
	SetAsideDrafts           string // directory of drafts moved out of the worktree, empty when none
	IterationNum             int
	AttemptNum               int
	PriorRejection           string // empty if no prior rejection
	PriorAttemptOutcome      string // reason from prior attempt (empty unless AttemptNum == 2)
	PriorAttemptRejection    string // reviewer feedback from prior attempt (empty unless AttemptNum == 2 and Note present)
	ResolvedReferenceContext string // pre-rendered strict carrier and direct-reference spans, empty for legacy-only context
	LegacyArtifactReferences []LegacyArtifactReference
	WorkUnderReview          *WorkUnderReview   // nil when the reviewed range changes no strict document
	ReducedReferences        []ReducedReference // empty when the prompt fits with every reference pasted
	PromptCharacterLimit     int

	// CorrectedCommitments changed since PriorRejection; empty unless the task
	// resumed with commitment_correction.
	CorrectedCommitments []models.RejectionRCACommitment

	// Review (populated for reviewer roles)
	BaseCommit      string // git diff base for reviewer
	ReviewCommit    string // git diff target for reviewer
	AssignedTo      string // code author being reviewed
	ReviewCycles    int
	ScopeExtensions []map[string]string

	// Plan scoping (populated for task-aware roles)
	GoalSpecRef             string
	TotalPlanTasks          int
	TaskOrdinal             int // 1-based position in visible sprint plan
	TaskRolePair            string
	DecompositionRoot       bool
	MasterOutputRefField    string
	PhaseDependencyTasks    []SiblingTaskSummary
	TaskGraph               TaskGraphDigest
	PlannerProviders        []PlannerProviderSummary
	PlannerProviderIssues   []string
	PlannerFormatPrecedent  *PlannerArtifactPointer
	PlannerReworkSections   []PlannerReworkPointer
	PlannerReworkUnresolved []string

	// Architecture-specific (populated for architect role)
	ParentTaskContexts         []ParentTaskContext
	PreCommitConfigExists      bool
	PreCommitBootstrapInFlight bool
	PreCommitKind              string // canonical marker string, mirrors precommit.Kind

	// Integration-specific (populated for integration-analyst and integration-reviewer)
	GoalBaseCommit             string
	CompletedTasks             []CompletedTaskSummary
	IntegrationPhase           models.IntegrationAnalysisPhase
	IntegrationGeneration      int
	IntegrationSourceCommit    string
	DeepReviewBaseCommit       string // goal base; set for Deep Review generation 1 only
	IntegrationOriginatingPlan *IntegrationPlanSummary
	IntegrationRootTaskIDs     []string
	IntegrationDescendants     []IntegrationDescendantSummary
	IntegrationAffectedPaths   []string
	IntegrationSnapshotPaths   []string
	IntegrationCoverage        []IntegrationCoverageSummary
	IntegrationPlanSurfaces    []IntegrationPlanSurfaceSummary
	IntegrationPriorRepairs    []IntegrationTaskChangeSummary
	IntegrationSeamPaths       []IntegrationSeamSummary
	IntegrationSeamInterfaces  []IntegrationSeamSummary
	// Fix-round scope: set only when an accepted global generation precedes
	// this one (D-231).
	IntegrationPreviousGeneration   int
	IntegrationPreviousVerdict      string
	IntegrationPreviousSourceCommit string
	IntegrationPreviousReportCommit string
	IntegrationFixRepairs           []IntegrationApprovalSummary
	IntegrationRepairAssessment     *models.IntegrationRepairAssessment
	IntegrationDeepRecheckSource    string
	IntegrationDeepRecheckReport    string
	IntegrationDeepRecheckRepairs   []IntegrationApprovalSummary
	DeepPriorReviews                []models.IntegrationGlobalGeneration

	// Task artifact / integration context
	IntegrationBranch string

	// Coder-specific
	IntegrationFix bool // whether task is in integration fix mode
	HandoffNote    *models.HandoffEvent

	// Orchestrator-specific (pre-rendered content strings)
	DashboardOutput    string
	WakeInstruction    string
	AgentStates        string
	SprintMetrics      string
	ActivePolicies     string
	BlockedTasks       string
	CheckpointSummary  string
	PipelineConfig     string
	ScipIndexes        []ScipIndexRef
	StacklitIndexes    []StacklitIndexRef
	FunctionalClusters []FunctionalClusterIndexRef

	// Config/state
	ProjectRoot string
	StatePath   string
	SpecsDir    string
	GoalDesc    string
	GoalSlug    string
	// Declarative (from pipeline YAML)
	MandatoryDocs []string
	Skills        []string
}

// HasReferenceLinks reports whether some strict context is a link the agent has
// to follow rather than text in the prompt.
func (d *RoleContextData) HasReferenceLinks() bool {
	return d.WorkUnderReview != nil || len(d.ReducedReferences) > 0
}

// ShellIntegrationWorktree returns the worktree as one POSIX shell operand.
func (d *RoleContextData) ShellIntegrationWorktree() string {
	return shellQuote(d.Worktree)
}

// ShellIntegrationSnapshot returns one immutable git object operand.
func (d *RoleContextData) ShellIntegrationSnapshot(path string) string {
	return shellQuote(d.IntegrationSourceCommit + ":" + path)
}
