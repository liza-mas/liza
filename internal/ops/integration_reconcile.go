package ops

import (
	"errors"
	"fmt"
	"log"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/db"
	gitpkg "github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/pipeline"
)

const (
	sliceIntegrationRolePair  = "slice-integration-pair"
	globalIntegrationRolePair = "integration-pair"
	codingRolePair            = baseCommitSnapshotRolePair
	codePlanningRolePair      = legacyPlanningRolePair

	maxIntegrationReconcileAttempts = 3

	// integrationAnalysisTaskPriority is the priority of a generated slice or
	// global analysis task.
	integrationAnalysisTaskPriority = 1

	// integrationReconcileLockLabel names the completion-linearization hold of
	// one reconciliation attempt.
	integrationReconcileLockLabel = "reconcile integration analyses"
	// integrationAnalysisTaskIDPrefix precedes the colon-free analysis key in
	// the ID of the task that carries an analysis.
	integrationAnalysisTaskIDPrefix = "integration-"
)

var errIntegrationReconcileChanged = errors.New("integration reconciliation input changed")

type reconcileIntegrationAnalysesTestHooks struct {
	capability        *pipeline.SlicedIntegrationCapability
	beforeGitEvidence func()
	beforeValidation  func(*models.State)
}

var testReconcileIntegrationAnalysesHooks *reconcileIntegrationAnalysesTestHooks

// ReconcileIntegrationAnalyses atomically projects the immutable cohort,
// coverage, analysis work, and non-clean closure requested by the authoritative
// integration progress decision.
func ReconcileIntegrationAnalyses(projectRoot string) (*models.ReconcileIntegrationAnalysesResult, error) {
	result, err := reconcileIntegrationAnalyses(projectRoot, false)
	if err == nil {
		// Reconsider a due or gate-required deferred-validation batch. It runs
		// here, with no integration lock held, and is non-fatal: the next merge
		// or reconciliation reconsiders (ADR-0204).
		if _, startErr := StartDeferredValidationIfDue(projectRoot); startErr != nil {
			log.Printf("WARNING: deferred validation not started: %v", startErr)
		}
	}
	return result, err
}

// reconcileIntegrationAnalysesWithCompletionLockHeld is used by progression,
// whose caller already holds the non-reentrant integration completion lock.
// A non-nil guard refuses the reconciliation, before it writes, on any
// attempt whose state snapshot it rejects. A non-nil stage receives the
// reconciliation instead of a write: the caller commits it in its own
// transaction (stagedIntegrationReconciliation.applyTo), on the same input.
func reconcileIntegrationAnalysesWithCompletionLockHeld(projectRoot string, guard func(*models.State) error, stage *stagedIntegrationReconciliation) (*models.ReconcileIntegrationAnalysesResult, error) {
	return reconcileGuardedIntegrationAnalyses(projectRoot, true, guard, stage)
}

func reconcileIntegrationAnalyses(projectRoot string, completionLockHeld bool) (*models.ReconcileIntegrationAnalysesResult, error) {
	return reconcileGuardedIntegrationAnalyses(projectRoot, completionLockHeld, nil, nil)
}

func reconcileGuardedIntegrationAnalyses(projectRoot string, completionLockHeld bool, guard func(*models.State) error, stage *stagedIntegrationReconciliation) (*models.ReconcileIntegrationAnalysesResult, error) {
	resolver, capability, err := loadIntegrationReconciliationCapability(projectRoot)
	if err != nil {
		return nil, err
	}

	gitWrapper := gitpkg.New(projectRoot)
	bb := db.For(paths.New(projectRoot).StatePath())
	for attempt := 1; attempt <= maxIntegrationReconcileAttempts; attempt++ {
		snapshot, readErr := readIntegrationReconciliationInput(bb, guard)
		if readErr != nil {
			return nil, readErr
		}
		pass, passErr := evaluateIntegrationReconcilePass(projectRoot, resolver, capability, snapshot, gitWrapper)
		if passErr != nil {
			return nil, passErr
		}

		result := &models.ReconcileIntegrationAnalysesResult{}
		apply := func() error {
			previous, baseline, candidate, projectErr := pass.project(projectRoot, result)
			if projectErr != nil {
				return projectErr
			}
			if hooks := testReconcileIntegrationAnalysesHooks; hooks != nil && hooks.beforeValidation != nil {
				hooks.beforeValidation(candidate)
			}
			if validationErr := validateIntegrationLifecycleCandidateWithWarnings(projectRoot, func() (*models.State, error) { return baseline, nil }, previous, candidate, stage.warningWriter()); validationErr != nil {
				return validationErr
			}
			if stage != nil {
				stage.snapshot, stage.candidate, stage.guard = snapshot, candidate, guard
				return nil
			}
			staged := stagedIntegrationReconciliation{snapshot: snapshot, candidate: candidate, guard: guard}
			return bb.Modify(staged.applyTo)
		}

		if completionLockHeld {
			err = apply()
		} else {
			err = withEffectiveIntegrationCompletionLinearization(projectRoot, integrationReconcileLockLabel, apply)
		}
		if errors.Is(err, errIntegrationReconcileChanged) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("reconcile integration analyses: %w", err)
		}
		return result, nil
	}
	return nil, reconcileExhausted(bb, guard)
}

// loadIntegrationReconciliationCapability resolves the pipeline and the sliced
// integration capability a reconciliation pass evaluates under.
func loadIntegrationReconciliationCapability(projectRoot string) (*pipeline.Resolver, pipeline.SlicedIntegrationCapability, error) {
	resolver, _, err := loadResolver(projectRoot)
	if err != nil {
		return nil, pipeline.SlicedIntegrationCapability{}, fmt.Errorf("load integration reconciliation pipeline: %w", err)
	}
	capability, err := resolver.SlicedIntegrationCapability()
	if err != nil {
		return nil, capability, fmt.Errorf("resolve sliced integration capability: %w", err)
	}
	if hooks := testReconcileIntegrationAnalysesHooks; hooks != nil && hooks.capability != nil {
		capability = *hooks.capability
	}
	return resolver, capability, nil
}

// integrationReconcilePass is one reconciliation step evaluated on input at
// integrationHEAD, not yet projected.
type integrationReconcilePass struct {
	input           *models.State
	resolver        *pipeline.Resolver
	integrationHEAD string
	decision        models.IntegrationProgressDecision
	skip            *models.IntegrationSkipDecision
	prepared        map[string]preparedIntegrationAnalysisProjection
}

func evaluateIntegrationReconcilePass(projectRoot string, resolver *pipeline.Resolver, capability pipeline.SlicedIntegrationCapability, input *models.State, gitWrapper *gitpkg.Git) (*integrationReconcilePass, error) {
	integrationHEAD, err := ResolveIntegrationHEAD(projectRoot, input.Config.IntegrationBranch)
	if err != nil {
		return nil, fmt.Errorf("read integration HEAD: %w", err)
	}
	decision, skip, err := evaluateIntegrationReconciliation(input, capability, projectRoot, integrationHEAD)
	if err != nil {
		return nil, err
	}
	prepared, err := prepareIntegrationAnalysisProjections(input, decision, integrationHEAD, projectRoot, gitWrapper)
	if err != nil {
		return nil, err
	}
	return &integrationReconcilePass{input, resolver, integrationHEAD, decision, skip, prepared}, nil
}

// project refuses with errIntegrationReconcileChanged once integration HEAD
// moved, and otherwise projects the pass on a candidate copy of its input,
// recording into result whether anything changed.
func (pass *integrationReconcilePass) project(projectRoot string, result *models.ReconcileIntegrationAnalysesResult) (previous, baseline, candidate *models.State, err error) {
	currentHEAD, err := ResolveIntegrationHEAD(projectRoot, pass.input.Config.IntegrationBranch)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("re-read integration HEAD: %w", err)
	}
	if currentHEAD != pass.integrationHEAD {
		return nil, nil, nil, errIntegrationReconcileChanged
	}
	previous = snapshotIntegrationLifecycleState(pass.input)
	// The candidate shares maps such as Agents with the input, so the delta
	// baseline is an independent copy taken before projection.
	baseline = db.CloneState(pass.input)
	candidate = snapshotIntegrationLifecycleState(pass.input)
	candidate.Sprint.Scope.Planned = slices.Clone(pass.input.Sprint.Scope.Planned)
	changed, err := projectIntegrationProgressDecision(candidate, pass.decision, pass.resolver, pass.prepared, result)
	if err != nil {
		return nil, nil, nil, err
	}
	result.Changed = projectIntegrationSkip(candidate.Goal.Integration, pass.skip, result) || changed
	return previous, baseline, candidate, nil
}

// reconcileExhausted is the error once every attempt saw its input change: a
// guard's refusal of the state that kept changing comes first.
func reconcileExhausted(bb *db.Blackboard, guard func(*models.State) error) error {
	if guard != nil {
		if _, err := readIntegrationReconciliationInput(bb, guard); err != nil {
			return err
		}
	}
	return fmt.Errorf("reconcile integration analyses: inputs changed during %d attempts", maxIntegrationReconcileAttempts)
}

// readIntegrationReconciliationInput reads one reconciliation attempt's state
// snapshot; a non-nil guard refuses it before the attempt writes anything.
func readIntegrationReconciliationInput(bb *db.Blackboard, guard func(*models.State) error) (*models.State, error) {
	snapshot, err := bb.Read()
	if err != nil {
		return nil, fmt.Errorf("read integration reconciliation state: %w", err)
	}
	if guard != nil {
		if err := guard(snapshot); err != nil {
			return nil, err
		}
	}
	return snapshot, nil
}

func sameIntegrationReconciliationInput(snapshot, current *models.State) bool {
	return reflect.DeepEqual(snapshot.Goal, current.Goal) &&
		reflect.DeepEqual(snapshot.Tasks, current.Tasks) &&
		reflect.DeepEqual(snapshot.Sprint, current.Sprint) &&
		reflect.DeepEqual(snapshot.Config, current.Config) &&
		reflect.DeepEqual(deferredValidationDiscoveries(snapshot), deferredValidationDiscoveries(current))
}

// deferredValidationDiscoveries are the discoveries the batches record, whose
// dispositions decide whether the final suites are required
// (finalSuitesRequired): a disposition set meanwhile changes the input.
func deferredValidationDiscoveries(state *models.State) []models.Discovery {
	var found []models.Discovery
	for _, discovery := range state.Discovered {
		if discovery.By == models.DeferredValidationDiscoveryBy {
			found = append(found, discovery)
		}
	}
	return found
}

func projectIntegrationProgressDecision(
	state *models.State,
	decision models.IntegrationProgressDecision,
	resolver *pipeline.Resolver,
	prepared map[string]preparedIntegrationAnalysisProjection,
	result *models.ReconcileIntegrationAnalysesResult,
) (bool, error) {
	changed := false
	if decision.GlobalRequest != nil && state.Goal.BaseCommit == nil &&
		decision.ContributingSet != nil && len(decision.ContributingSet.Scopes) == 0 {
		baseCommit := decision.GlobalRequest.SourceCommit
		state.Goal.BaseCommit = &baseCommit
		changed = true
	}
	needsLifecycle := decision.FreezeContributingSet || len(decision.Coverage) > 0 ||
		len(decision.SliceRequests) > 0 || decision.GlobalRequest != nil || decision.Blocked != nil
	if state.Goal.Integration == nil && needsLifecycle {
		state.Goal.Integration = &models.IntegrationLifecycle{}
		changed = true
	}
	lifecycle := state.Goal.Integration

	if decision.FreezeContributingSet {
		if lifecycle.ContributingSet != nil {
			return false, fmt.Errorf("integration contributing set already exists while freeze was requested")
		}
		lifecycle.ContributingSet = cloneIntegrationContributingSet(decision.ContributingSet)
		changed = true
	}

	if lifecycle != nil {
		coverageChanged, err := appendApprovalCoverage(lifecycle, decision.Coverage)
		if err != nil {
			return false, err
		}
		changed = changed || coverageChanged
	}

	requests := requestedIntegrationAnalyses(decision)
	now := time.Now().UTC()
	for _, request := range requests {
		createdID, created, err := materializeIntegrationAnalysis(
			state,
			request,
			resolver,
			prepared,
			now,
		)
		if err != nil {
			return false, err
		}
		if created {
			result.CreatedTaskIDs = append(result.CreatedTaskIDs, createdID)
			changed = true
		}
	}

	if decision.CleanClosure != nil {
		lifecycle.Closure = decision.CleanClosure
		changed = true
	} else if decision.GlobalClosureReady && decision.Blocked != nil {
		result.Reason = decision.Blocked
	} else if lifecycle != nil {
		closureChanged := projectNonCleanIntegrationClosure(lifecycle, decision, result)
		changed = changed || closureChanged
	}
	return changed, nil
}

func requestedIntegrationAnalyses(decision models.IntegrationProgressDecision) []models.IntegrationAnalysisRequest {
	if decision.Blocked != nil {
		return nil
	}
	requests := slices.Clone(decision.SliceRequests)
	if decision.GlobalRequest != nil {
		requests = append(requests, *decision.GlobalRequest)
	}
	if decision.DeepReviewRequest != nil {
		requests = append(requests, *decision.DeepReviewRequest)
	}
	sort.Slice(requests, func(i, j int) bool { return requests[i].Key < requests[j].Key })
	return requests
}

func appendApprovalCoverage(
	lifecycle *models.IntegrationLifecycle,
	coverage []models.IntegrationScopeCoverage,
) (bool, error) {
	existing := make(map[string]models.IntegrationCoverageRecord, len(lifecycle.Coverage))
	for _, record := range lifecycle.Coverage {
		existing[record.PlanTaskID] = record
	}
	pending := make([]models.IntegrationCoverageRecord, 0)
	for _, scope := range coverage {
		if scope.Kind != models.IntegrationCoverageApprovalAttestation {
			continue
		}
		record := models.IntegrationCoverageRecord{
			PlanTaskID:           scope.PlanTaskID,
			Kind:                 models.IntegrationCoverageApprovalAttestation,
			ApprovalAttestations: cloneApprovalAttestations(scope.ApprovalAttestations),
		}
		if persisted, ok := existing[scope.PlanTaskID]; ok {
			if !reflect.DeepEqual(persisted, record) {
				return false, fmt.Errorf("integration coverage collision for plan %q", scope.PlanTaskID)
			}
			continue
		}
		pending = append(pending, record)
	}
	if len(pending) == 0 {
		return false, nil
	}
	sort.Slice(pending, func(i, j int) bool { return pending[i].PlanTaskID < pending[j].PlanTaskID })
	lifecycle.Coverage = append(lifecycle.Coverage, pending...)
	return true, nil
}

func materializeIntegrationAnalysis(
	state *models.State,
	request models.IntegrationAnalysisRequest,
	resolver *pipeline.Resolver,
	prepared map[string]preparedIntegrationAnalysisProjection,
	now time.Time,
) (string, bool, error) {
	taskID := integrationAnalysisTaskID(request.Key)
	rolePair, err := analysisRolePair(request.Phase)
	if err != nil {
		return "", false, err
	}
	initialStatus, err := resolver.InitialStatus(rolePair)
	if err != nil {
		return "", false, fmt.Errorf("resolve initial status for %s: %w", rolePair, err)
	}

	projection, ok := prepared[request.Key]
	if !ok {
		return "", false, fmt.Errorf("missing prepared integration analysis projection %q", request.Key)
	}
	metadata, refs, parents := projection.metadata, projection.refs, projection.parents
	if existing := state.FindTask(taskID); existing != nil {
		if existing.Type != models.TaskTypeIntegration || existing.RolePair != rolePair ||
			existing.Status != initialStatus || !reflect.DeepEqual(existing.IntegrationAnalysis, metadata) ||
			!reflect.DeepEqual(uniqueSortedStrings(existing.ParentTasks), parents) || len(existing.DependsOn) != 0 {
			return "", false, fmt.Errorf("integration analysis task collision for key %q and id %q", request.Key, taskID)
		}
		if !slices.Contains(state.Sprint.Scope.Planned, taskID) {
			return "", false, fmt.Errorf("integration analysis task %q is missing sprint planned registration", taskID)
		}
		return taskID, false, nil
	}

	task := models.Task{
		ID:                  taskID,
		Type:                models.TaskTypeIntegration,
		RolePair:            rolePair,
		Description:         analysisDescription(request),
		Status:              initialStatus,
		Priority:            integrationAnalysisTaskPriority,
		SpecRef:             refs.spec,
		PlanRef:             refs.plan,
		ArchRef:             refs.arch,
		DoneWhen:            analysisDoneWhen(request),
		Scope:               analysisScope(request),
		ParentTasks:         parents,
		DependsOn:           nil,
		Created:             now,
		History:             []models.TaskHistoryEntry{},
		IntegrationAnalysis: metadata,
	}
	state.Tasks = append(state.Tasks, task)
	if !slices.Contains(state.Sprint.Scope.Planned, taskID) {
		state.Sprint.Scope.Planned = append(state.Sprint.Scope.Planned, taskID)
	}
	return taskID, true, nil
}

type analysisRefs struct {
	spec string
	plan string
	arch string
}

type preparedIntegrationAnalysisProjection struct {
	metadata *models.IntegrationAnalysisMetadata
	refs     analysisRefs
	parents  []string
}

func prepareIntegrationAnalysisProjections(
	state *models.State,
	decision models.IntegrationProgressDecision,
	integrationHEAD string,
	projectRoot string,
	gitWrapper *gitpkg.Git,
) (map[string]preparedIntegrationAnalysisProjection, error) {
	requests := requestedIntegrationAnalyses(decision)
	for _, request := range requests {
		if request.Phase == models.IntegrationAnalysisPhaseSlice {
			if hooks := testReconcileIntegrationAnalysesHooks; hooks != nil && hooks.beforeGitEvidence != nil {
				hooks.beforeGitEvidence()
			}
			break
		}
	}

	prepared := make(map[string]preparedIntegrationAnalysisProjection, len(requests))
	for _, request := range requests {
		metadata, refs, parents, err := buildIntegrationAnalysisProjection(
			state,
			decision,
			request,
			integrationHEAD,
			projectRoot,
			gitWrapper,
		)
		if err != nil {
			return nil, err
		}
		if _, exists := prepared[request.Key]; exists {
			return nil, fmt.Errorf("duplicate integration analysis request key %q", request.Key)
		}
		prepared[request.Key] = preparedIntegrationAnalysisProjection{
			metadata: metadata,
			refs:     refs,
			parents:  parents,
		}
	}
	return prepared, nil
}

func buildIntegrationAnalysisProjection(
	state *models.State,
	decision models.IntegrationProgressDecision,
	request models.IntegrationAnalysisRequest,
	integrationHEAD string,
	projectRoot string,
	gitWrapper *gitpkg.Git,
) (*models.IntegrationAnalysisMetadata, analysisRefs, []string, error) {
	switch request.Phase {
	case models.IntegrationAnalysisPhaseSlice:
		plan := state.FindTask(request.OriginatingPlanTaskID)
		if plan == nil {
			return nil, analysisRefs{}, nil, fmt.Errorf("slice analysis %q references missing plan %q", request.Key, request.OriginatingPlanTaskID)
		}
		changes, affected, snapshot, err := sliceAnalysisSurface(state, request.RootTaskIDs, integrationHEAD, projectRoot, gitWrapper)
		if err != nil {
			return nil, analysisRefs{}, nil, fmt.Errorf("build slice analysis %q: %w", request.Key, err)
		}
		metadata := &models.IntegrationAnalysisMetadata{
			Key:                   request.Key,
			Phase:                 request.Phase,
			OriginatingPlanTaskID: request.OriginatingPlanTaskID,
			RootTaskIDs:           uniqueSortedStrings(request.RootTaskIDs),
			DescendantChanges:     changes,
			SourceCommit:          integrationHEAD,
			AffectedPaths:         affected,
			SourceSnapshotPaths:   snapshot,
		}
		refs := analysisRefs{
			spec: paths.NormalizeSpecRef(plan.SpecRef),
			plan: paths.NormalizeSpecRef(plan.PlanRef),
			arch: paths.NormalizeSpecRef(plan.ArchRef),
		}
		return metadata, refs, uniqueSortedStrings(request.RootTaskIDs), nil
	case models.IntegrationAnalysisPhaseGlobal:
		metadata := &models.IntegrationAnalysisMetadata{
			Key: request.Key, Phase: request.Phase, Generation: request.Generation, SourceCommit: request.SourceCommit,
			DeepReviewRecheck: request.DeepReviewRecheck,
		}
		parents, err := globalAnalysisParents(state, decision, request.Generation)
		if err != nil {
			return nil, analysisRefs{}, nil, err
		}
		return metadata, analysisRefs{spec: paths.NormalizeSpecRef(state.Goal.SpecRef)}, parents, nil
	case models.IntegrationAnalysisPhaseDeep:
		lifecycle := state.Goal.Integration
		latestGlobal := lifecycle.GlobalGenerations[len(lifecycle.GlobalGenerations)-1]
		parents := []string{latestGlobal.AnalysisTaskID}
		if previous := latestDeepReview(lifecycle); previous != nil {
			parents = append(parents, previous.AnalysisTaskID)
		}
		metadata := &models.IntegrationAnalysisMetadata{
			Key: request.Key, Phase: request.Phase, Generation: request.Generation, SourceCommit: request.SourceCommit,
		}
		return metadata, analysisRefs{spec: paths.NormalizeSpecRef(state.Goal.SpecRef)}, uniqueSortedStrings(parents), nil
	default:
		return nil, analysisRefs{}, nil, fmt.Errorf("unsupported integration analysis phase %q", request.Phase)
	}
}

func sliceAnalysisSurface(
	state *models.State,
	rootTaskIDs []string,
	sourceCommit string,
	projectRoot string,
	gitWrapper *gitpkg.Git,
) ([]models.IntegrationDescendantChange, []string, []string, error) {
	evaluator, err := newIntegrationProgressEvaluator(state)
	if err != nil {
		return nil, nil, nil, err
	}
	descendantIDs := make([]string, 0)
	for _, rootID := range uniqueSortedStrings(rootTaskIDs) {
		leaves, leafErr := evaluator.mergedLineageLeaves(rootID)
		if leafErr != nil {
			return nil, nil, nil, leafErr
		}
		descendantIDs = append(descendantIDs, leaves...)
	}
	descendantIDs = uniqueSortedStrings(descendantIDs)
	changes := make([]models.IntegrationDescendantChange, 0, len(descendantIDs))
	affectedPaths := make([]string, 0)
	for _, taskID := range descendantIDs {
		task := state.FindTask(taskID)
		if task == nil {
			return nil, nil, nil, fmt.Errorf("merged descendant %q lacks reviewed change attribution", taskID)
		}
		baseCommit, reviewCommit, present, rangeErr := MergedReviewedRange(task)
		if rangeErr != nil || !present {
			return nil, nil, nil, fmt.Errorf("merged descendant %q lacks reviewed change attribution", taskID)
		}
		changes = append(changes, models.IntegrationDescendantChange{TaskID: taskID, Commit: *task.MergeCommit})
		paths, diffErr := gitWrapper.DiffFiles(projectRoot, baseCommit, reviewCommit)
		if diffErr != nil {
			return nil, nil, nil, fmt.Errorf("diff descendant %q review range: %w", taskID, diffErr)
		}
		affectedPaths = append(affectedPaths, paths...)
	}
	affectedPaths = uniqueSortedStrings(affectedPaths)
	snapshotPaths := make([]string, 0, len(affectedPaths))
	for _, path := range affectedPaths {
		mode, present, modeErr := gitWrapper.TreePathMode(sourceCommit, path)
		if modeErr != nil {
			return nil, nil, nil, modeErr
		}
		if present && (mode == gitModeRegularFile || mode == gitModeExecutableFile) {
			snapshotPaths = append(snapshotPaths, path)
		}
	}
	return changes, affectedPaths, snapshotPaths, nil
}

func globalAnalysisParents(
	state *models.State,
	decision models.IntegrationProgressDecision,
	generation int,
) ([]string, error) {
	cohort := decision.ContributingSet
	if cohort == nil {
		return nil, fmt.Errorf("global integration request has no contributing set")
	}
	parents := make([]string, 0, len(cohort.Scopes)+1)
	if len(cohort.Scopes) < slicedCohortMinScopes {
		for _, scope := range cohort.Scopes {
			parents = append(parents, scope.RootTaskIDs...)
		}
	} else {
		coverageByPlan := make(map[string]models.IntegrationScopeCoverage, len(decision.Coverage))
		for _, coverage := range decision.Coverage {
			coverageByPlan[coverage.PlanTaskID] = coverage
		}
		for _, scope := range cohort.Scopes {
			coverage, ok := coverageByPlan[scope.PlanTaskID]
			if !ok || !coverage.Resolved {
				return nil, fmt.Errorf("global integration request lacks resolved coverage for plan %q", scope.PlanTaskID)
			}
			switch coverage.Kind {
			case models.IntegrationCoverageApprovalAttestation:
				attestations := cloneApprovalAttestations(coverage.ApprovalAttestations)
				sort.Slice(attestations, func(i, j int) bool { return attestations[i].ReviewedTaskID < attestations[j].ReviewedTaskID })
				if len(attestations) == 0 {
					return nil, fmt.Errorf("global integration request lacks approval witness for plan %q", scope.PlanTaskID)
				}
				parents = append(parents, attestations[0].ReviewedTaskID)
			case models.IntegrationCoverageSliceReport:
				record := integrationCoverageByPlan(state.Goal.Integration, scope.PlanTaskID)
				if record == nil || record.SliceReport == nil || record.SliceReport.AnalysisTaskID == "" {
					return nil, fmt.Errorf("global integration request lacks slice witness for plan %q", scope.PlanTaskID)
				}
				parents = append(parents, record.SliceReport.AnalysisTaskID)
			default:
				return nil, fmt.Errorf("global integration request has invalid coverage for plan %q", scope.PlanTaskID)
			}
		}
	}
	firstGeneration := state.Goal.Integration.FirstGlobalGeneration()
	if generation > firstGeneration {
		generations := state.Goal.Integration.GlobalGenerations
		previousIndex := generation - firstGeneration - 1
		if len(generations) <= previousIndex || generations[previousIndex].Generation != generation-1 {
			return nil, fmt.Errorf("global generation %d lacks generation %d provenance", generation, generation-1)
		}
		parents = append(parents, generations[previousIndex].AnalysisTaskID)
	}
	return uniqueSortedStrings(parents), nil
}

func integrationCoverageByPlan(lifecycle *models.IntegrationLifecycle, planID string) *models.IntegrationCoverageRecord {
	if lifecycle == nil {
		return nil
	}
	for i := range lifecycle.Coverage {
		if lifecycle.Coverage[i].PlanTaskID == planID {
			return &lifecycle.Coverage[i]
		}
	}
	return nil
}

func projectNonCleanIntegrationClosure(
	lifecycle *models.IntegrationLifecycle,
	decision models.IntegrationProgressDecision,
	result *models.ReconcileIntegrationAnalysesResult,
) bool {
	if decision.Blocked == nil {
		if lifecycle.Closure != nil && lifecycle.Closure.Status != models.IntegrationClosureStatusClean {
			lifecycle.Closure = nil
			return true
		}
		return false
	}
	status := models.IntegrationClosureStatusBlocked
	if decision.Exhausted {
		status = models.IntegrationClosureStatusExhausted
	}
	want := &models.IntegrationClosure{Status: status, Reason: decision.Blocked.Code}
	reasonCopy := *decision.Blocked
	reasonCopy.TaskIDs = slices.Clone(decision.Blocked.TaskIDs)
	result.Reason = &reasonCopy
	if reflect.DeepEqual(lifecycle.Closure, want) {
		return false
	}
	lifecycle.Closure = want
	return true
}

func integrationAnalysisTaskID(key string) string {
	return integrationAnalysisTaskIDPrefix + strings.ReplaceAll(key, ":", "-")
}

func analysisRolePair(phase models.IntegrationAnalysisPhase) (string, error) {
	switch phase {
	case models.IntegrationAnalysisPhaseSlice:
		return sliceIntegrationRolePair, nil
	case models.IntegrationAnalysisPhaseGlobal:
		return globalIntegrationRolePair, nil
	case models.IntegrationAnalysisPhaseDeep:
		return deepReviewRolePair, nil
	default:
		return "", fmt.Errorf("unsupported integration analysis phase %q", phase)
	}
}

func analysisDescription(request models.IntegrationAnalysisRequest) string {
	if request.Phase == models.IntegrationAnalysisPhaseDeep {
		return fmt.Sprintf("Deep Review of the assembled goal, generation %d.", request.Generation)
	}
	if request.Phase == models.IntegrationAnalysisPhaseSlice {
		return fmt.Sprintf("Analyze integration composition for plan %s.", request.OriginatingPlanTaskID)
	}
	return fmt.Sprintf("Analyze global integration generation %d.", request.Generation)
}

func analysisDoneWhen(request models.IntegrationAnalysisRequest) string {
	if request.Phase == models.IntegrationAnalysisPhaseDeep {
		return "The independent assessment and reconciled report verdict are recorded at the pinned source."
	}
	if request.Phase == models.IntegrationAnalysisPhaseSlice {
		return "The slice analysis is reviewed and its immutable verdict is recorded."
	}
	return "The global integration analysis is reviewed and its immutable verdict is recorded."
}

func analysisScope(request models.IntegrationAnalysisRequest) string {
	if request.Phase == models.IntegrationAnalysisPhaseDeep {
		return "The assembled goal, its reviewed changes, and their effects through unchanged consumers."
	}
	if request.Phase == models.IntegrationAnalysisPhaseSlice {
		return fmt.Sprintf("Frozen integration slice for plan %s.", request.OriginatingPlanTaskID)
	}
	return fmt.Sprintf("Goal-wide integration generation %d.", request.Generation)
}
