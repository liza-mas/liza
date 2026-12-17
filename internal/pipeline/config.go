// Package pipeline provides types, parsing, validation, and state resolution
// for declarative pipeline configurations.
package pipeline

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/deepcopy"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/roles"
	"gopkg.in/yaml.v3"
)

// ErrConfigNotFound is returned when no pipeline config file exists.
// Callers can use errors.Is to distinguish absent config (legacy project)
// from parse/validation errors.
var ErrConfigNotFound = errors.New("pipeline config not found")

// PipelineConfig is the top-level structure of a pipeline YAML file.
type PipelineConfig struct {
	Pipeline Pipeline `yaml:"pipeline"`
}

// SlicedIntegrationCapability reports whether a frozen pipeline can run the
// sliced integration lifecycle.
type SlicedIntegrationCapability struct {
	Available                         bool
	DeepReviewAvailable               bool
	PreIntegrationDecompositionRoot   string
	PreIntegrationPlanningTransitions map[string][]TransitionDef
	PreIntegrationFollowUpTransitions map[string]bool
	Code                              string
	Guidance                          string
}

// SlicedIntegrationUpgradeRequired is returned when a frozen pipeline lacks
// the complete sliced integration topology.
const SlicedIntegrationUpgradeRequired = "pipeline_upgrade_required"

// Pipeline defines roles, role-pairs, sub-pipelines, and entry-points.
type Pipeline struct {
	Roles               map[string]RoleDef     `yaml:"roles,omitempty"`
	RolePairs           map[string]RolePairDef `yaml:"role-pairs"`
	SubPipelines        map[string]SubPipeline `yaml:"sub-pipelines"`
	PipelineTransitions []TransitionDef        `yaml:"pipeline-transitions"`
	EntryPoints         map[string]string      `yaml:"entry-points"`
}

// RoleDef defines a role's properties declaratively.
type RoleDef struct {
	Type              roles.RoleType `yaml:"type"`
	DisplayName       string         `yaml:"display-name"`
	Description       string         `yaml:"description,omitempty"`
	MaxInstances      int            `yaml:"max-instances,omitempty"`
	Timeouts          *TimeoutDef    `yaml:"timeouts,omitempty"`
	ContextSections   []string       `yaml:"context-sections,omitempty"`
	AllowedOperations []string       `yaml:"allowed-operations,omitempty"`
	Skills            []string       `yaml:"skills,omitempty"`
	MandatoryDocs     []string       `yaml:"mandatory-docs,omitempty"`
}

// EffectiveRoleCapabilities is a resolver-owned projection of a role's
// declarative authorization configuration. AllowedOperations is cloned when
// the projection is created so callers cannot mutate the resolver config.
type EffectiveRoleCapabilities struct {
	RoleType          roles.RoleType
	AllowedOperations []string
}

// Allows reports whether operation is present in the projected configuration.
func (c EffectiveRoleCapabilities) Allows(operation string) bool {
	return slices.Contains(c.AllowedOperations, operation)
}

// TimeoutDef holds duration strings for role-specific timeouts.
type TimeoutDef struct {
	Execution    string `yaml:"execution,omitempty"`
	PollInterval string `yaml:"poll-interval,omitempty"`
	MaxWait      string `yaml:"max-wait,omitempty"`
}

// validRoleTypes lists the allowed values for RoleDef.Type.
var validRoleTypes = map[roles.RoleType]bool{
	roles.RoleTypeDoer:         true,
	roles.RoleTypeReviewer:     true,
	roles.RoleTypeOrchestrator: true,
}

// ReviewPolicyOverrideDef defines quorum overrides for a specific impact level.
type ReviewPolicyOverrideDef struct {
	Quorum            int                   `yaml:"quorum"`
	ProviderDiversity ProviderDiversityMode `yaml:"provider-diversity,omitempty"`
}

// ReviewPolicyDef defines the review quorum policy for a role-pair.
type ReviewPolicyDef struct {
	Quorum             int                      `yaml:"quorum"`
	ProviderDiversity  ProviderDiversityMode    `yaml:"provider-diversity,omitempty"`
	SignificantChange  *ReviewPolicyOverrideDef `yaml:"significant-change,omitempty"`
	ArchitectureImpact *ReviewPolicyOverrideDef `yaml:"architecture-impact,omitempty"`
}

// validProviderDiversity lists the allowed values for provider-diversity.
var validProviderDiversity = map[ProviderDiversityMode]bool{
	ProviderDiversityNone:      true, // omitted / not configured
	ProviderDiversityPreferred: true,
}

var validDecompositionOutputRefs = map[string]bool{
	"spec_ref": true,
	"epic_ref": true,
	"plan_ref": true,
	"arch_ref": true,
}

// RolePairDef defines a doer-reviewer pair and its state names.
type RolePairDef struct {
	Doer                   string           `yaml:"doer"`
	Reviewer               string           `yaml:"reviewer"`
	TaskSlug               string           `yaml:"task-slug,omitempty"` // prefix used for initial task IDs (falls back to role-pair name)
	DecompositionRoot      bool             `yaml:"decomposition-root,omitempty"`
	DecompositionOutputRef string           `yaml:"decomposition-output-ref,omitempty"`
	ReviewPolicy           *ReviewPolicyDef `yaml:"review-policy,omitempty"`
	States                 RolePairStates   `yaml:"states"`
}

// TaskSlugOrName returns TaskSlug if set, otherwise the role-pair name without
// its conventional "-pair" suffix.
func (r RolePairDef) TaskSlugOrName(name string) string {
	if r.TaskSlug != "" {
		return r.TaskSlug
	}
	return strings.TrimSuffix(name, "-pair")
}

// RolePairStates holds the state names for a role-pair's lifecycle.
// The six base states are required. PartiallyApproved and Reviewing2 are
// optional — only needed when the effective quorum can exceed 1.
type RolePairStates struct {
	Initial           string `yaml:"initial"`
	Executing         string `yaml:"executing"`
	Submitted         string `yaml:"submitted"`
	Reviewing         string `yaml:"reviewing"`
	Approved          string `yaml:"approved"`
	Rejected          string `yaml:"rejected"`
	PartiallyApproved string `yaml:"partially-approved,omitempty"`
	Reviewing2        string `yaml:"reviewing-2,omitempty"`
	Clean             string `yaml:"clean,omitempty"`
}

// SubPipeline defines an ordered sequence of role-pair steps and transitions between them.
type SubPipeline struct {
	Steps       []string        `yaml:"steps"`
	Transitions []TransitionDef `yaml:"transitions"`
}

// TransitionDef describes a cross-pair transition within a sub-pipeline.
type TransitionDef struct {
	When        models.AllocationRoute       `yaml:"when,omitempty"` // empty (legacy), scope-decomposition, or coding-allocation
	Name        string                       `yaml:"name"`
	TaskSlug    string                       `yaml:"task-slug,omitempty"` // segment used in child task IDs (falls back to Name)
	From        string                       `yaml:"from"`                // e.g., "code-planning-pair.approved"
	To          string                       `yaml:"to"`                  // e.g., "coding-pair.initial"
	Trigger     models.TransitionTrigger     `yaml:"trigger"`             // "manual" or "auto"
	Cardinality models.TransitionCardinality `yaml:"cardinality"`         // "per-subtask", "one-to-one", or "many-to-one"
}

// TaskSlugOrName returns TaskSlug if set, otherwise Name.
func (t TransitionDef) TaskSlugOrName() string {
	if t.TaskSlug != "" {
		return t.TaskSlug
	}
	return t.Name
}

// frozenReference parses the embedded default once per process. LoadFrozen
// only reads it: MigrateOperations copies operation names (strings) into the
// frozen config and never aliases the reference's maps or slices. Re-parsing
// it on every LoadFrozen was about 11% of internal/ops test CPU. Callers that
// may modify the reference use LoadEmbeddedReference, which stays a fresh parse.
var frozenReference = sync.OnceValues(LoadEmbeddedReference)

// LoadFrozen loads the frozen pipeline config from the project runtime directory.
// After loading, it migrates missing allowed-operations from the embedded
// default config to ensure older workspaces gain new operations without
// requiring re-initialization.
// Returns ErrConfigNotFound (wrapped) when no pipeline config exists.
// Callers can use errors.Is(err, ErrConfigNotFound) to distinguish absent
// config from parse/validation errors.
func LoadFrozen(projectRoot string) (*PipelineConfig, error) {
	path := filepath.Join(paths.New(projectRoot).LizaDir(), "pipeline.yaml")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil, fmt.Errorf("%w at %s (run %q to create workspace)", ErrConfigNotFound, path, brand.Command("init"))
	}
	cfg, err := Load(path)
	if err != nil {
		return nil, err
	}

	// Migrate missing operations from the embedded default.
	refCfg, refErr := frozenReference()
	if refErr == nil {
		MigrateOperations(cfg, refCfg)
		// Task-slugs are NOT migrated: old workspaces keep their existing role-pair
		// prefixes and transition segments. New workspaces get task-slugs frozen at
		// init time from the embedded config.
	}

	return cfg, nil
}

// parsedConfigs memoizes validated configs by the SHA-256 of their bytes, so
// the frozen pipeline.yaml that nearly every operation loads is parsed once per
// process; a changed file has a new key, so a stale entry is never served.
// Entries are private: callers get a deep copy they may mutate. Ceiling: past
// maxParsedConfigs entries the cache is cleared and refills on demand. A
// process sees a handful of configs; a test binary sees hundreds of fixtures.
var parsedConfigs = struct {
	sync.Mutex
	byHash map[[sha256.Size]byte]*PipelineConfig
}{byHash: map[[sha256.Size]byte]*PipelineConfig{}}

const maxParsedConfigs = 64

// LoadFromBytes parses and validates a pipeline config from raw YAML bytes.
func LoadFromBytes(data []byte) (*PipelineConfig, error) {
	key := sha256.Sum256(data)
	parsedConfigs.Lock()
	cached := parsedConfigs.byHash[key]
	parsedConfigs.Unlock()
	if cached != nil {
		return deepcopy.Of(cached), nil
	}

	var cfg PipelineConfig
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("parsing pipeline config: %w", err)
	}
	applyCompatibilityDefaults(&cfg)
	if err := validate(&cfg); err != nil {
		return nil, fmt.Errorf("validating pipeline config: %w", err)
	}

	parsedConfigs.Lock()
	if len(parsedConfigs.byHash) >= maxParsedConfigs {
		clear(parsedConfigs.byHash)
	}
	parsedConfigs.byHash[key] = deepcopy.Of(&cfg)
	parsedConfigs.Unlock()
	return &cfg, nil
}

// Load parses and validates a pipeline config from the given path.
func Load(path string) (*PipelineConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading pipeline config: %w", err)
	}
	return LoadFromBytes(data)
}

// validate checks a PipelineConfig for structural correctness.
func validate(cfg *PipelineConfig) error {
	p := &cfg.Pipeline

	if len(p.RolePairs) == 0 {
		return fmt.Errorf("pipeline must define at least one role-pair")
	}

	if err := validateRoleDefs(p); err != nil {
		return err
	}
	if err := validateRolePairDefs(p); err != nil {
		return err
	}
	if err := validateRolePairStates(p); err != nil {
		return err
	}

	transitionOwner := make(map[string]string) // transition name → sub-pipeline name
	if err := validateSubPipelines(p, transitionOwner); err != nil {
		return err
	}
	if err := validatePipelineTransitions(p, transitionOwner); err != nil {
		return err
	}

	if err := validateDecompositionRoots(p); err != nil {
		return err
	}
	if err := validateAllocationRoutes(p); err != nil {
		return err
	}

	return validateEntryPoints(p)
}

func validateDecompositionRoots(p *Pipeline) error {
	for rpName, rp := range p.RolePairs {
		if !rp.DecompositionRoot {
			if rp.DecompositionOutputRef != "" {
				return fmt.Errorf("role-pair %q: decomposition-output-ref requires decomposition-root: true", rpName)
			}
			continue
		}
		if !validDecompositionOutputRefs[rp.DecompositionOutputRef] {
			return fmt.Errorf("role-pair %q decomposition-root: decomposition-output-ref must be one of spec_ref, epic_ref, plan_ref, or arch_ref, got %q", rpName, rp.DecompositionOutputRef)
		}

		targets, err := decompositionRootTransitionTargets(p, rpName)
		if err != nil {
			return err
		}

		if len(targets) == 0 {
			for _, t := range p.PipelineTransitions {
				_, fromPair, _, err := parse3PartRef(t.From)
				if err != nil {
					return fmt.Errorf("role-pair %q decomposition-root pipeline-transition %q: from: %w", rpName, t.Name, err)
				}
				if fromPair == rpName {
					return fmt.Errorf("role-pair %q decomposition-root: decomposition transition must target another role-pair in the same sub-pipeline; pipeline-transition %q crosses sub-pipelines", rpName, t.Name)
				}
			}
			return fmt.Errorf("role-pair %q decomposition-root: expected exactly one outgoing decomposition transition, got 0", rpName)
		}
		if len(targets) > 1 {
			return fmt.Errorf("role-pair %q decomposition-root: expected exactly one outgoing decomposition transition, got %d", rpName, len(targets))
		}
	}
	return nil
}

func decompositionRootTransitionTargets(p *Pipeline, rootRolePair string) ([]string, error) {
	var targets []string
	for spName, sp := range p.SubPipelines {
		if !slices.Contains(sp.Steps, rootRolePair) {
			continue
		}
		for _, t := range sp.Transitions {
			fromPair, fromPhase, err := parseRef(t.From)
			if err != nil {
				return nil, fmt.Errorf("role-pair %q decomposition-root transition %q: from: %w", rootRolePair, t.Name, err)
			}
			if fromPair != rootRolePair {
				continue
			}
			if StateCategory(fromPhase) != StateCategoryApproved {
				return nil, fmt.Errorf("role-pair %q decomposition-root transition %q: from phase must be approved, got %q", rootRolePair, t.Name, fromPhase)
			}
			if t.Trigger != models.TransitionTriggerAuto {
				return nil, fmt.Errorf("role-pair %q decomposition-root transition %q: trigger must be auto, got %q", rootRolePair, t.Name, t.Trigger)
			}
			if t.Cardinality != models.CardinalityPerSubtask {
				return nil, fmt.Errorf("role-pair %q decomposition-root transition %q: cardinality must be per-subtask, got %q", rootRolePair, t.Name, t.Cardinality)
			}

			toPair, _, err := parseRef(t.To)
			if err != nil {
				return nil, fmt.Errorf("role-pair %q decomposition-root transition %q: to: %w", rootRolePair, t.Name, err)
			}
			if toPair == rootRolePair {
				return nil, fmt.Errorf("role-pair %q decomposition-root transition %q: target role-pair must be another role-pair", rootRolePair, t.Name)
			}
			if !slices.Contains(sp.Steps, toPair) {
				return nil, fmt.Errorf("role-pair %q decomposition-root transition %q: target role-pair %q must be in the same sub-pipeline %q", rootRolePair, t.Name, toPair, spName)
			}

			targets = append(targets, toPair)
		}
	}
	return targets, nil
}

// validateReviewPolicy validates a role-pair's review-policy if present.
func validateReviewPolicy(rpName string, rp *ReviewPolicyDef) error {
	if rp == nil {
		return nil
	}
	if rp.Quorum < 1 {
		return fmt.Errorf("role-pair %q: review-policy quorum must be >= 1, got %d", rpName, rp.Quorum)
	}
	if !validProviderDiversity[rp.ProviderDiversity] {
		return fmt.Errorf("role-pair %q: review-policy provider-diversity %q is invalid (must be \"preferred\" or omitted)", rpName, rp.ProviderDiversity)
	}
	if err := validateReviewPolicyOverride(rpName, "significant-change", rp.SignificantChange); err != nil {
		return err
	}
	if err := validateReviewPolicyOverride(rpName, "architecture-impact", rp.ArchitectureImpact); err != nil {
		return err
	}
	return nil
}

// validateReviewPolicyOverride validates a single review-policy override.
func validateReviewPolicyOverride(rpName, overrideName string, override *ReviewPolicyOverrideDef) error {
	if override == nil {
		return nil
	}
	if override.Quorum < 1 {
		return fmt.Errorf("role-pair %q: review-policy %s quorum must be >= 1, got %d", rpName, overrideName, override.Quorum)
	}
	if !validProviderDiversity[override.ProviderDiversity] {
		return fmt.Errorf("role-pair %q: review-policy %s provider-diversity %q is invalid (must be \"preferred\" or omitted)", rpName, overrideName, override.ProviderDiversity)
	}
	return nil
}

// validateQuorumStates checks that a role-pair declares quorum states
// (partially-approved and reviewing-2) when the effective quorum can exceed 1.
// This includes both the base quorum and any override quorums.
func validateQuorumStates(rpName string, rp RolePairDef) error {
	if rp.ReviewPolicy == nil {
		return nil
	}
	maxQuorum := rp.ReviewPolicy.Quorum
	if rp.ReviewPolicy.SignificantChange != nil && rp.ReviewPolicy.SignificantChange.Quorum > maxQuorum {
		maxQuorum = rp.ReviewPolicy.SignificantChange.Quorum
	}
	if rp.ReviewPolicy.ArchitectureImpact != nil && rp.ReviewPolicy.ArchitectureImpact.Quorum > maxQuorum {
		maxQuorum = rp.ReviewPolicy.ArchitectureImpact.Quorum
	}
	if maxQuorum > 1 {
		if rp.States.PartiallyApproved == "" {
			return fmt.Errorf("role-pair %q: quorum states (partially-approved, reviewing-2) required when effective quorum can exceed 1", rpName)
		}
		if rp.States.Reviewing2 == "" {
			return fmt.Errorf("role-pair %q: quorum states (partially-approved, reviewing-2) required when effective quorum can exceed 1", rpName)
		}
		if rp.States.Clean != "" {
			return fmt.Errorf("role-pair %q: clean state is not supported with quorum > 1 (reviewing-2 → clean transition not implemented)", rpName)
		}
	}
	return nil
}

// Dotted state reference arities, and the exclusive routes of an architecture
// role-pair's allocation (scope decomposition and coding allocation).
const (
	twoPartRefLen        = 2
	threePartRefLen      = 3
	allocationRouteCount = 2
)

// parseRef splits a dotted reference like "role-pair.phase" into its components.
func parseRef(ref string) (string, string, error) {
	parts := strings.SplitN(ref, ".", twoPartRefLen)
	if len(parts) != twoPartRefLen || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("invalid reference %q: expected format <name>.<phase>", ref)
	}
	return parts[0], parts[1], nil
}

// parse3PartRef splits a dotted reference like "sub-pipeline.role-pair.phase" into its components.
// Used for pipeline-transitions that reference states across sub-pipeline boundaries.
func parse3PartRef(ref string) (subPipeline, rolePair, phase string, err error) {
	parts := strings.SplitN(ref, ".", threePartRefLen)
	if len(parts) != threePartRefLen || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", "", "", fmt.Errorf("invalid 3-part reference %q: expected format <sub-pipeline>.<role-pair>.<phase>", ref)
	}
	return parts[0], parts[1], parts[2], nil
}

// validPhases lists the allowed phase names for role-pair state references.
var validPhases = map[string]bool{
	string(StateCategoryInitial):           true,
	string(StateCategoryExecuting):         true,
	string(StateCategorySubmitted):         true,
	string(StateCategoryReviewing):         true,
	string(StateCategoryApproved):          true,
	string(StateCategoryRejected):          true,
	string(StateCategoryPartiallyApproved): true,
	string(StateCategoryReviewing2):        true,
	string(StateCategoryClean):             true,
}

var kebabCaseRe = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// validateTransitionHeader checks the common fields shared by all transition types:
// non-empty name, valid trigger, and valid cardinality.
func validateTransitionHeader(t TransitionDef) error {
	if t.When != models.AllocationRouteNone && t.When != models.AllocationRouteScopeDecomposition && t.When != models.AllocationRouteCodingAllocation {
		return fmt.Errorf("when must be scope-decomposition or coding-allocation, got %q", t.When)
	}
	if t.When != models.AllocationRouteNone && t.Cardinality != models.CardinalityPerSubtask {
		return fmt.Errorf("conditional allocation routes require per-subtask cardinality")
	}
	if t.Name == "" {
		return fmt.Errorf("transition name is empty")
	}
	if t.TaskSlug != "" && !kebabCaseRe.MatchString(t.TaskSlug) {
		return fmt.Errorf("task-slug %q must be lowercase kebab-case (e.g. %q)", t.TaskSlug, "code-planning")
	}
	if t.Trigger != models.TransitionTriggerManual && t.Trigger != models.TransitionTriggerAuto {
		return fmt.Errorf("trigger must be %q or %q, got %q", models.TransitionTriggerManual, models.TransitionTriggerAuto, t.Trigger)
	}
	if t.Cardinality != models.CardinalityPerSubtask && t.Cardinality != models.CardinalityOneToOne && t.Cardinality != models.CardinalityManyToOne {
		return fmt.Errorf("cardinality must be %q, %q, or %q, got %q", models.CardinalityPerSubtask, models.CardinalityOneToOne, models.CardinalityManyToOne, t.Cardinality)
	}
	return nil
}

// validateAllocationRoutes permits only explicit exclusive architecture routes;
// it never adds or alters topology in an existing frozen pipeline.
func validateAllocationRoutes(p *Pipeline) error {
	groups := make(map[string][]TransitionDef)
	for _, sp := range p.SubPipelines {
		for _, t := range sp.Transitions {
			pair, _ := transitionFromRolePair(t)
			groups[pair] = append(groups[pair], t)
		}
	}
	for _, t := range p.PipelineTransitions {
		pair, _ := transitionFromRolePair(t)
		groups[pair] = append(groups[pair], t)
	}
	for source, transitions := range groups {
		conditional := slices.ContainsFunc(transitions, func(t TransitionDef) bool { return t.When != models.AllocationRouteNone })
		if !conditional {
			continue
		}
		if len(transitions) != allocationRouteCount || models.TaskTypeForRole(p.RolePairs[source].Doer) != models.TaskTypeArchitecture {
			return fmt.Errorf("role-pair %q requires exactly two exclusive architecture allocation routes", source)
		}
		seen := make(map[models.AllocationRoute]bool)
		for _, t := range transitions {
			if t.When == models.AllocationRouteNone || seen[t.When] {
				return fmt.Errorf("role-pair %q requires one scope-decomposition and one coding-allocation route", source)
			}
			seen[t.When] = true
			target, _ := transitionToRolePair(t)
			if t.When == models.AllocationRouteCodingAllocation && (t.Trigger != models.TransitionTriggerManual || models.TaskTypeForRole(p.RolePairs[target].Doer) != models.TaskTypeCoding) {
				return fmt.Errorf("transition %q coding-allocation must be a manual route to coding", t.Name)
			}
			if targetType := models.TaskTypeForRole(p.RolePairs[target].Doer); t.When == models.AllocationRouteScopeDecomposition && targetType != models.TaskTypeArchitecture && targetType != models.TaskTypePlanning {
				return fmt.Errorf("transition %q scope-decomposition must retain architecture or code planning", t.Name)
			}
			fromParts, toParts := strings.Split(t.From, "."), strings.Split(t.To, ".")
			if StateCategory(fromParts[len(fromParts)-1]) != StateCategoryApproved || StateCategory(toParts[len(toParts)-1]) != StateCategoryInitial {
				return fmt.Errorf("transition %q allocation routes require approved to initial", t.Name)
			}
		}
	}
	return nil
}

// validateTransition checks a single transition definition.
func validateTransition(t TransitionDef, p *Pipeline, steps []string) error {
	if err := validateTransitionHeader(t); err != nil {
		return err
	}

	fromPair, fromPhase, err := parseRef(t.From)
	if err != nil {
		return fmt.Errorf("from: %w", err)
	}
	if _, ok := p.RolePairs[fromPair]; !ok {
		return fmt.Errorf("from: role-pair %q not found", fromPair)
	}
	if !validPhases[fromPhase] {
		return fmt.Errorf("from: invalid phase %q", fromPhase)
	}

	toPair, toPhase, err := parseRef(t.To)
	if err != nil {
		return fmt.Errorf("to: %w", err)
	}
	if _, ok := p.RolePairs[toPair]; !ok {
		return fmt.Errorf("to: role-pair %q not found", toPair)
	}
	if !validPhases[toPhase] {
		return fmt.Errorf("to: invalid phase %q", toPhase)
	}

	if !slices.Contains(steps, fromPair) {
		return fmt.Errorf("from role-pair %q is not a step of this sub-pipeline", fromPair)
	}
	if !slices.Contains(steps, toPair) {
		return fmt.Errorf("to role-pair %q is not a step of this sub-pipeline", toPair)
	}

	return nil
}

// validatePipelineTransition checks a single pipeline-transition definition.
// Pipeline-transitions use 3-part refs and must reference different sub-pipelines.
func validatePipelineTransition(t TransitionDef, p *Pipeline) error {
	if err := validateTransitionHeader(t); err != nil {
		return err
	}

	fromSP, fromPair, fromPhase, err := parse3PartRef(t.From)
	if err != nil {
		return fmt.Errorf("from: %w", err)
	}
	sp, ok := p.SubPipelines[fromSP]
	if !ok {
		return fmt.Errorf("from: sub-pipeline %q not found", fromSP)
	}
	if !slices.Contains(sp.Steps, fromPair) {
		return fmt.Errorf("from: role-pair %q is not a step of sub-pipeline %q", fromPair, fromSP)
	}
	if !validPhases[fromPhase] {
		return fmt.Errorf("from: invalid phase %q", fromPhase)
	}

	toSP, toPair, toPhase, err := parse3PartRef(t.To)
	if err != nil {
		return fmt.Errorf("to: %w", err)
	}
	sp, ok = p.SubPipelines[toSP]
	if !ok {
		return fmt.Errorf("to: sub-pipeline %q not found", toSP)
	}
	if !slices.Contains(sp.Steps, toPair) {
		return fmt.Errorf("to: role-pair %q is not a step of sub-pipeline %q", toPair, toSP)
	}
	if !validPhases[toPhase] {
		return fmt.Errorf("to: invalid phase %q", toPhase)
	}

	if fromSP == toSP {
		return fmt.Errorf("from and to must reference different sub-pipelines (both reference %q)", fromSP)
	}

	return nil
}

// validateEntryPoint validates a single entry-point definition.
func validateEntryPoint(epName, epValue string, p *Pipeline) error {
	spName, rpName, err := parseRef(epValue)
	if err != nil {
		return fmt.Errorf("entry-point %q: %w", epName, err)
	}

	sp, ok := p.SubPipelines[spName]
	if !ok {
		return fmt.Errorf("entry-point %q: sub-pipeline %q not found", epName, spName)
	}

	if !slices.Contains(sp.Steps, rpName) {
		return fmt.Errorf("entry-point %q: role-pair %q is not a step of sub-pipeline %q", epName, rpName, spName)
	}

	return nil
}
