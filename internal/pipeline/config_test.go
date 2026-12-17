package pipeline

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/deepcopy"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/roles"
	"github.com/liza-mas/liza/internal/testhelpers"
	"gopkg.in/yaml.v3"
)

func TestLoad_ValidConfig(t *testing.T) {
	cfg, err := Load("testdata/valid-coding-subpipeline.yaml")
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg == nil {
		t.Fatal("expected non-nil config")
	}

	// Verify role-pairs parsed.
	if len(cfg.Pipeline.RolePairs) != 3 {
		t.Fatalf("expected 3 role-pairs, got %d", len(cfg.Pipeline.RolePairs))
	}
	if _, ok := cfg.Pipeline.RolePairs["coding-pair"]; !ok {
		t.Error("missing role-pair coding-pair")
	}
	if _, ok := cfg.Pipeline.RolePairs["code-planning-pair"]; !ok {
		t.Error("missing role-pair code-planning-pair")
	}
	if _, ok := cfg.Pipeline.RolePairs["architecture-pair"]; !ok {
		t.Error("missing role-pair architecture-pair")
	}

	// Verify roles parsed.
	if len(cfg.Pipeline.Roles) != 6 {
		t.Fatalf("expected 6 roles, got %d", len(cfg.Pipeline.Roles))
	}

	// Verify sub-pipelines parsed.
	sp, ok := cfg.Pipeline.SubPipelines["coding-subpipeline"]
	if !ok {
		t.Fatal("missing sub-pipeline coding-subpipeline")
	}
	if len(sp.Steps) != 2 {
		t.Fatalf("expected 2 coding steps, got %d", len(sp.Steps))
	}
	if len(sp.Transitions) != 2 {
		t.Fatalf("expected 2 coding transitions, got %d", len(sp.Transitions))
	}
	architectureSP, ok := cfg.Pipeline.SubPipelines["architecture-subpipeline"]
	if !ok {
		t.Fatal("missing sub-pipeline architecture-subpipeline")
	}
	if !slices.Equal(architectureSP.Steps, []string{"architecture-pair"}) {
		t.Fatalf("architecture steps = %v, want [architecture-pair]", architectureSP.Steps)
	}

	// Verify entry-points.
	if ep, ok := cfg.Pipeline.EntryPoints["functional-spec"]; !ok {
		t.Error("missing entry-point functional-spec")
	} else if ep != "architecture-subpipeline.architecture-pair" {
		t.Errorf("functional-spec entry-point value = %q, want %q", ep, "architecture-subpipeline.architecture-pair")
	}
	if ep, ok := cfg.Pipeline.EntryPoints["detailed-spec"]; !ok {
		t.Error("missing entry-point detailed-spec")
	} else if ep != "architecture-subpipeline.architecture-pair" {
		t.Errorf("detailed-spec entry-point value = %q, want %q", ep, "architecture-subpipeline.architecture-pair")
	}
	if ep, ok := cfg.Pipeline.EntryPoints["technical-spec"]; !ok {
		t.Error("missing entry-point technical-spec")
	} else if ep != "coding-subpipeline.code-planning-pair" {
		t.Errorf("technical-spec entry-point value = %q, want %q", ep, "coding-subpipeline.code-planning-pair")
	}
}

func TestLoad_MissingStateField(t *testing.T) {
	yaml := `
pipeline:
  roles:
    coder:
      type: doer
      display-name: "Coder"
    reviewer:
      type: reviewer
      display-name: "Reviewer"
  role-pairs:
    pair-a:
      doer: coder
      reviewer: reviewer
      states:
        initial: S1
        executing: ""
        submitted: S3
        reviewing: S4
        approved: S5
        rejected: S6
  sub-pipelines: {}
  entry-points: {}
`
	cfg := writeTemp(t, yaml)
	_, err := Load(cfg)
	if err == nil {
		t.Fatal("expected error for empty state field")
	}
	assertContains(t, err.Error(), "executing state is empty")
}

func TestLoad_DuplicateStateNames(t *testing.T) {
	yaml := `
pipeline:
  roles:
    a:
      type: doer
      display-name: "A"
    b:
      type: reviewer
      display-name: "B"
  role-pairs:
    pair-a:
      doer: a
      reviewer: b
      states:
        initial: DRAFT
        executing: WORKING
        submitted: SUBMITTED
        reviewing: REVIEWING
        approved: APPROVED
        rejected: REJECTED
    pair-b:
      doer: a
      reviewer: b
      states:
        initial: OTHER
        executing: WORKING
        submitted: SUB2
        reviewing: REV2
        approved: APP2
        rejected: REJ2
  sub-pipelines:
    sp1:
      steps: [pair-a]
      transitions: []
    sp2:
      steps: [pair-b]
      transitions: []
  entry-points: {}
`
	cfg := writeTemp(t, yaml)
	_, err := Load(cfg)
	if err == nil {
		t.Fatal("expected error for duplicate state name")
	}
	assertContains(t, err.Error(), "duplicate state name")
	assertContains(t, err.Error(), "WORKING")
}

func TestLoad_DuplicateTransitionNames(t *testing.T) {
	yamlContent := `
pipeline:
  roles:
    a:
      type: doer
      display-name: "A"
    b:
      type: reviewer
      display-name: "B"
  role-pairs:
    pair-a:
      doer: a
      reviewer: b
      states:
        initial: DRAFT_A
        executing: WORKING_A
        submitted: SUBMITTED_A
        reviewing: REVIEWING_A
        approved: APPROVED_A
        rejected: REJECTED_A
    pair-b:
      doer: a
      reviewer: b
      states:
        initial: DRAFT_B
        executing: WORKING_B
        submitted: SUBMITTED_B
        reviewing: REVIEWING_B
        approved: APPROVED_B
        rejected: REJECTED_B
  sub-pipelines:
    sp1:
      steps: [pair-a, pair-b]
      transitions:
        - name: advance
          from: pair-a.approved
          to: pair-b.initial
          trigger: manual
          cardinality: per-subtask
        - name: advance
          from: pair-b.approved
          to: pair-a.initial
          trigger: manual
          cardinality: per-subtask
  entry-points: {}
`
	cfg := writeTemp(t, yamlContent)
	_, err := Load(cfg)
	if err == nil {
		t.Fatal("expected error for duplicate transition name")
	}
	assertContains(t, err.Error(), "duplicate transition name")
	assertContains(t, err.Error(), "advance")
}

func TestLoad_DuplicateTransitionNames_AcrossSubPipelines(t *testing.T) {
	yamlContent := `
pipeline:
  roles:
    a:
      type: doer
      display-name: "A"
    b:
      type: reviewer
      display-name: "B"
  role-pairs:
    pair-a:
      doer: a
      reviewer: b
      states:
        initial: DRAFT_A
        executing: WORKING_A
        submitted: SUBMITTED_A
        reviewing: REVIEWING_A
        approved: APPROVED_A
        rejected: REJECTED_A
    pair-b:
      doer: a
      reviewer: b
      states:
        initial: DRAFT_B
        executing: WORKING_B
        submitted: SUBMITTED_B
        reviewing: REVIEWING_B
        approved: APPROVED_B
        rejected: REJECTED_B
    pair-c:
      doer: a
      reviewer: b
      states:
        initial: DRAFT_C
        executing: WORKING_C
        submitted: SUBMITTED_C
        reviewing: REVIEWING_C
        approved: APPROVED_C
        rejected: REJECTED_C
    pair-d:
      doer: a
      reviewer: b
      states:
        initial: DRAFT_D
        executing: WORKING_D
        submitted: SUBMITTED_D
        reviewing: REVIEWING_D
        approved: APPROVED_D
        rejected: REJECTED_D
  sub-pipelines:
    sp1:
      steps: [pair-a, pair-b]
      transitions:
        - name: advance
          from: pair-a.approved
          to: pair-b.initial
          trigger: manual
          cardinality: per-subtask
    sp2:
      steps: [pair-c, pair-d]
      transitions:
        - name: advance
          from: pair-c.approved
          to: pair-d.initial
          trigger: manual
          cardinality: per-subtask
  entry-points: {}
`
	cfg := writeTemp(t, yamlContent)
	_, err := Load(cfg)
	if err == nil {
		t.Fatal("expected error for duplicate transition name across sub-pipelines")
	}
	assertContains(t, err.Error(), "duplicate transition name")
	assertContains(t, err.Error(), "advance")
}

func TestLoad_InvalidTransitionReference(t *testing.T) {
	yaml := `
pipeline:
  roles:
    a:
      type: doer
      display-name: "A"
    b:
      type: reviewer
      display-name: "B"
  role-pairs:
    pair-a:
      doer: a
      reviewer: b
      states:
        initial: S1
        executing: S2
        submitted: S3
        reviewing: S4
        approved: S5
        rejected: S6
  sub-pipelines:
    sp:
      steps: [pair-a]
      transitions:
        - name: bad-transition
          from: nonexistent-pair.approved
          to: pair-a.initial
          trigger: manual
          cardinality: per-subtask
  entry-points: {}
`
	cfg := writeTemp(t, yaml)
	_, err := Load(cfg)
	if err == nil {
		t.Fatal("expected error for invalid transition reference")
	}
	assertContains(t, err.Error(), "nonexistent-pair")
}

func TestLoad_UnknownCardinality(t *testing.T) {
	yaml := `
pipeline:
  roles:
    a:
      type: doer
      display-name: "A"
    b:
      type: reviewer
      display-name: "B"
  role-pairs:
    pair-a:
      doer: a
      reviewer: b
      states:
        initial: S1
        executing: S2
        submitted: S3
        reviewing: S4
        approved: S5
        rejected: S6
    pair-b:
      doer: a
      reviewer: b
      states:
        initial: T1
        executing: T2
        submitted: T3
        reviewing: T4
        approved: T5
        rejected: T6
  sub-pipelines:
    sp:
      steps: [pair-a, pair-b]
      transitions:
        - name: t1
          from: pair-a.approved
          to: pair-b.initial
          trigger: manual
          cardinality: many-to-many
  entry-points: {}
`
	cfg := writeTemp(t, yaml)
	_, err := Load(cfg)
	if err == nil {
		t.Fatal("expected error for unknown cardinality")
	}
	assertContains(t, err.Error(), "cardinality")
	assertContains(t, err.Error(), "many-to-many")
}

func TestLoad_UnknownTrigger(t *testing.T) {
	yaml := `
pipeline:
  roles:
    a:
      type: doer
      display-name: "A"
    b:
      type: reviewer
      display-name: "B"
  role-pairs:
    pair-a:
      doer: a
      reviewer: b
      states:
        initial: S1
        executing: S2
        submitted: S3
        reviewing: S4
        approved: S5
        rejected: S6
    pair-b:
      doer: a
      reviewer: b
      states:
        initial: T1
        executing: T2
        submitted: T3
        reviewing: T4
        approved: T5
        rejected: T6
  sub-pipelines:
    sp:
      steps: [pair-a, pair-b]
      transitions:
        - name: t1
          from: pair-a.approved
          to: pair-b.initial
          trigger: cron
          cardinality: per-subtask
  entry-points: {}
`
	cfg := writeTemp(t, yaml)
	_, err := Load(cfg)
	if err == nil {
		t.Fatal("expected error for unknown trigger")
	}
	assertContains(t, err.Error(), "trigger")
	assertContains(t, err.Error(), "cron")
}

// Blocker fix 1: role-pair cannot appear in multiple sub-pipelines.
func TestLoad_RolePairInMultipleSubPipelines(t *testing.T) {
	yaml := `
pipeline:
  roles:
    a:
      type: doer
      display-name: "A"
    b:
      type: reviewer
      display-name: "B"
  role-pairs:
    shared-pair:
      doer: a
      reviewer: b
      states:
        initial: S1
        executing: S2
        submitted: S3
        reviewing: S4
        approved: S5
        rejected: S6
    other-pair:
      doer: a
      reviewer: b
      states:
        initial: T1
        executing: T2
        submitted: T3
        reviewing: T4
        approved: T5
        rejected: T6
  sub-pipelines:
    sp1:
      steps: [shared-pair]
      transitions: []
    sp2:
      steps: [shared-pair, other-pair]
      transitions: []
  entry-points: {}
`
	cfg := writeTemp(t, yaml)
	_, err := Load(cfg)
	if err != nil {
		t.Fatalf("expected no error for role-pair in multiple sub-pipelines, got: %v", err)
	}
}

// Blocker fix 2: entry-point role-pair must be a step of the referenced sub-pipeline.
func TestLoad_EntryPointRolePairNotInSubPipeline(t *testing.T) {
	yaml := `
pipeline:
  roles:
    a:
      type: doer
      display-name: "A"
    b:
      type: reviewer
      display-name: "B"
  role-pairs:
    pair-a:
      doer: a
      reviewer: b
      states:
        initial: S1
        executing: S2
        submitted: S3
        reviewing: S4
        approved: S5
        rejected: S6
    pair-b:
      doer: a
      reviewer: b
      states:
        initial: T1
        executing: T2
        submitted: T3
        reviewing: T4
        approved: T5
        rejected: T6
  sub-pipelines:
    sp1:
      steps: [pair-a]
      transitions: []
    sp2:
      steps: [pair-b]
      transitions: []
  entry-points:
    bad-entry: sp1.pair-b
`
	cfg := writeTemp(t, yaml)
	_, err := Load(cfg)
	if err == nil {
		t.Fatal("expected error for entry-point referencing role-pair not in sub-pipeline")
	}
	assertContains(t, err.Error(), "pair-b")
	assertContains(t, err.Error(), "not a step of sub-pipeline")
}

func TestLoad_EntryPointNonexistentSubPipeline(t *testing.T) {
	yaml := `
pipeline:
  roles:
    a:
      type: doer
      display-name: "A"
    b:
      type: reviewer
      display-name: "B"
  role-pairs:
    pair-a:
      doer: a
      reviewer: b
      states:
        initial: S1
        executing: S2
        submitted: S3
        reviewing: S4
        approved: S5
        rejected: S6
  sub-pipelines:
    sp1:
      steps: [pair-a]
      transitions: []
  entry-points:
    bad-entry: nonexistent.pair-a
`
	cfg := writeTemp(t, yaml)
	_, err := Load(cfg)
	if err == nil {
		t.Fatal("expected error for entry-point referencing nonexistent sub-pipeline")
	}
	assertContains(t, err.Error(), "nonexistent")
	assertContains(t, err.Error(), "not found")
}

func TestLoad_DoerNotInRoles(t *testing.T) {
	yaml := `
pipeline:
  roles:
    a:
      type: reviewer
      display-name: "A"
  role-pairs:
    pair-a:
      doer: unknown
      reviewer: a
      states:
        initial: S1
        executing: S2
        submitted: S3
        reviewing: S4
        approved: S5
        rejected: S6
  sub-pipelines: {}
  entry-points: {}
`
	cfg := writeTemp(t, yaml)
	_, err := Load(cfg)
	if err == nil {
		t.Fatal("expected error for doer not in roles")
	}
	assertContains(t, err.Error(), "doer")
	assertContains(t, err.Error(), "unknown")
}

func TestLoad_TransitionFromPairNotInSubPipelineSteps(t *testing.T) {
	yaml := `
pipeline:
  roles:
    a:
      type: doer
      display-name: "A"
    b:
      type: reviewer
      display-name: "B"
  role-pairs:
    pair-a:
      doer: a
      reviewer: b
      states:
        initial: S1
        executing: S2
        submitted: S3
        reviewing: S4
        approved: S5
        rejected: S6
    pair-b:
      doer: a
      reviewer: b
      states:
        initial: T1
        executing: T2
        submitted: T3
        reviewing: T4
        approved: T5
        rejected: T6
    pair-c:
      doer: a
      reviewer: b
      states:
        initial: U1
        executing: U2
        submitted: U3
        reviewing: U4
        approved: U5
        rejected: U6
  sub-pipelines:
    sp1:
      steps: [pair-a, pair-b]
      transitions:
        - name: bad
          from: pair-c.approved
          to: pair-b.initial
          trigger: manual
          cardinality: per-subtask
    sp2:
      steps: [pair-c]
      transitions: []
  entry-points: {}
`
	cfg := writeTemp(t, yaml)
	_, err := Load(cfg)
	if err == nil {
		t.Fatal("expected error for transition from role-pair not in sub-pipeline steps")
	}
	assertContains(t, err.Error(), "pair-c")
	assertContains(t, err.Error(), "not a step")
}

func TestLoadFrozen_NoFile(t *testing.T) {
	_, err := LoadFrozen(t.TempDir())
	if err == nil {
		t.Fatal("expected error for missing pipeline config")
	}
}

func TestLoadFrozen_ValidFile(t *testing.T) {
	dir := t.TempDir()
	lizaDir := filepath.Join(dir, paths.ProjectDirName())
	if err := os.MkdirAll(lizaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile("testdata/valid-coding-subpipeline.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lizaDir, "pipeline.yaml"), src, 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadFrozen(dir)
	if err != nil {
		t.Fatalf("LoadFrozen failed: %v", err)
	}
	if cfg == nil {
		t.Fatal("expected non-nil config")
	}
	if len(cfg.Pipeline.RolePairs) != 3 {
		t.Errorf("expected 3 role-pairs, got %d", len(cfg.Pipeline.RolePairs))
	}
}

func TestLoadFrozenEffectiveRoleCapabilities(t *testing.T) {
	legacy, err := LoadEmbeddedReference()
	if err != nil {
		t.Fatalf("LoadEmbeddedReference: %v", err)
	}

	coder := legacy.Pipeline.Roles["coder"]
	coder.AllowedOperations = slices.DeleteFunc(
		slices.Clone(coder.AllowedOperations),
		func(operation string) bool { return operation == "await-verdict" },
	)
	legacy.Pipeline.Roles["coder"] = coder
	legacy.Pipeline.Roles["custom-doer"] = RoleDef{
		Type:              "doer",
		DisplayName:       "Custom Doer",
		AllowedOperations: []string{"custom-operation"},
	}

	legacyCapabilities, err := NewResolver(legacy).EffectiveRoleCapabilities("coder")
	if err != nil {
		t.Fatalf("EffectiveRoleCapabilities(coder) before LoadFrozen: %v", err)
	}
	if legacyCapabilities.Allows("await-verdict") {
		t.Fatal("legacy coder unexpectedly allows await-verdict before LoadFrozen migration")
	}

	data, err := yaml.Marshal(legacy)
	if err != nil {
		t.Fatalf("marshal legacy pipeline: %v", err)
	}
	projectRoot := t.TempDir()
	testhelpers.SetupPipelineConfigBytes(t, projectRoot, data)

	frozen, err := LoadFrozen(projectRoot)
	if err != nil {
		t.Fatalf("LoadFrozen: %v", err)
	}
	resolver := NewResolver(frozen)

	standardCapabilities, err := resolver.EffectiveRoleCapabilities("coder")
	if err != nil {
		t.Fatalf("EffectiveRoleCapabilities(coder) after LoadFrozen: %v", err)
	}
	if !standardCapabilities.Allows("await-verdict") {
		t.Fatal("frozen coder does not expose await-verdict after additive migration")
	}

	customCapabilities, err := resolver.EffectiveRoleCapabilities("custom-doer")
	if err != nil {
		t.Fatalf("EffectiveRoleCapabilities(custom-doer): %v", err)
	}
	if !slices.Equal(customCapabilities.AllowedOperations, []string{"custom-operation"}) {
		t.Fatalf("custom allowed operations = %v, want [custom-operation]", customCapabilities.AllowedOperations)
	}
	if customCapabilities.Allows("mark-blocked") {
		t.Fatal("custom doer gained mark-blocked from its role type")
	}
}

// LoadFrozen shares one parsed reference across calls, so a frozen config must
// never alias it: modifying what LoadFrozen returns must leave the reference intact.
func TestLoadFrozenDoesNotAliasSharedReference(t *testing.T) {
	legacy, err := LoadEmbeddedReference()
	if err != nil {
		t.Fatalf("LoadEmbeddedReference: %v", err)
	}
	coder := legacy.Pipeline.Roles["coder"]
	coder.AllowedOperations = nil // every operation comes from the migration
	legacy.Pipeline.Roles["coder"] = coder
	data, err := yaml.Marshal(legacy)
	if err != nil {
		t.Fatalf("marshal legacy pipeline: %v", err)
	}
	projectRoot := t.TempDir()
	testhelpers.SetupPipelineConfigBytes(t, projectRoot, data)

	frozen, err := LoadFrozen(projectRoot)
	if err != nil {
		t.Fatalf("LoadFrozen: %v", err)
	}
	ops := frozen.Pipeline.Roles["coder"].AllowedOperations
	if len(ops) == 0 {
		t.Fatal("migration gave the legacy coder no operations")
	}
	for i := range ops {
		ops[i] = "mutated"
	}

	shared, err := frozenReference()
	if err != nil {
		t.Fatalf("frozenReference: %v", err)
	}
	fresh, err := LoadEmbeddedReference()
	if err != nil {
		t.Fatalf("LoadEmbeddedReference: %v", err)
	}
	if !reflect.DeepEqual(shared, fresh) {
		t.Fatal("modifying a LoadFrozen result changed the shared reference")
	}
}

// LoadFromBytes hands out deep copies of a cached parse, which is sound only
// while no type in the config graph would be copied shallowly.
func TestPipelineConfigShapeIsCloneable(t *testing.T) {
	for _, alias := range deepcopy.ShallowAliases(reflect.TypeFor[PipelineConfig](), "PipelineConfig") {
		t.Errorf("%s: a cached config would alias the copies handed out", alias)
	}
}

func TestLoadCachesByContentAndIsolatesCallers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pipeline.yaml")
	src, err := os.ReadFile("testdata/valid-coding-subpipeline.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, src, 0o644); err != nil {
		t.Fatal(err)
	}
	load := func() *PipelineConfig {
		t.Helper()
		cfg, err := Load(path)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		return cfg
	}
	miss := load()
	want := deepcopy.Of(miss)
	hit := load()
	// Both the parse that filled the cache and a copy served from it are the
	// caller's own: modifying either must not reach the next Load.
	for _, cfg := range []*PipelineConfig{miss, hit} {
		for name := range cfg.Pipeline.RolePairs {
			delete(cfg.Pipeline.RolePairs, name)
		}
	}
	if !reflect.DeepEqual(load(), want) {
		t.Fatal("modifying a loaded config changed what the next Load returns")
	}

	// A changed file is a new key: the edit is parsed, never served stale.
	invalid := strings.Replace(string(src), "pipeline:", "pipeline_typo:", 1)
	if err := os.WriteFile(path, []byte(invalid), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("an invalid edit was not parsed: Load served the cached config")
	}
}

func TestLoadFrozen_BackfillsLegacyMasterDecompositionOutputRefs(t *testing.T) {
	dir := t.TempDir()
	lizaDir := filepath.Join(dir, paths.ProjectDirName())
	if err := os.MkdirAll(lizaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("testdata/valid-phase2-full.yaml")
	if err != nil {
		t.Fatal(err)
	}
	content := strings.ReplaceAll(string(data), "      decomposition-output-ref: plan_ref\n", "")
	content = strings.ReplaceAll(content, "      decomposition-output-ref: arch_ref\n", "")
	if err := os.WriteFile(filepath.Join(lizaDir, "pipeline.yaml"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadFrozen(dir)
	if err != nil {
		t.Fatalf("LoadFrozen failed: %v", err)
	}

	tests := map[string]string{
		"epic-planning-main-pair": "plan_ref",
		"architecture-main-pair":  "arch_ref",
		"code-planning-main-pair": "plan_ref",
	}
	for rolePair, want := range tests {
		if got := cfg.Pipeline.RolePairs[rolePair].DecompositionOutputRef; got != want {
			t.Fatalf("%s DecompositionOutputRef = %q, want %q", rolePair, got, want)
		}
	}

	for name, rolePair := range cfg.Pipeline.RolePairs {
		if rolePair.TaskSlug != "" {
			t.Errorf("legacy role-pair %s TaskSlug = %q, want empty", name, rolePair.TaskSlug)
		}
	}
	assertMasterPlanningTopology(t, cfg, map[string]string{
		"epic-decompose":      "epic-planning",
		"arch-decompose":      "architecture",
		"code-plan-decompose": "code-planning",
	}, nil)
}

func TestSlicedIntegrationPipelineLegacyFrozenUpgrade(t *testing.T) {
	legacyData, err := os.ReadFile("testdata/valid-with-clean.yaml")
	if err != nil {
		t.Fatalf("read legacy pipeline fixture: %v", err)
	}
	legacyData = []byte(strings.Replace(string(legacyData), "        - await-verdict\n", "", 1))

	legacy, err := LoadFromBytes(legacyData)
	if err != nil {
		t.Fatalf("LoadFromBytes(legacy): %v", err)
	}
	dir := t.TempDir()
	testhelpers.SetupPipelineConfigBytes(t, dir, legacyData)

	frozen, err := LoadFrozen(dir)
	if err != nil {
		t.Fatalf("LoadFrozen: %v", err)
	}

	if !reflect.DeepEqual(frozen.Pipeline.RolePairs, legacy.Pipeline.RolePairs) {
		t.Errorf("LoadFrozen changed legacy role-pair topology")
	}
	if !reflect.DeepEqual(frozen.Pipeline.SubPipelines, legacy.Pipeline.SubPipelines) {
		t.Errorf("LoadFrozen changed legacy sub-pipeline topology")
	}
	if !reflect.DeepEqual(frozen.Pipeline.PipelineTransitions, legacy.Pipeline.PipelineTransitions) {
		t.Errorf("LoadFrozen changed legacy pipeline transitions")
	}
	if _, ok := frozen.Pipeline.RolePairs["integration-pair"]; !ok {
		t.Error("LoadFrozen removed the legacy global integration pair")
	}
	if _, ok := frozen.Pipeline.RolePairs["slice-integration-pair"]; ok {
		t.Error("LoadFrozen backfilled slice-integration-pair")
	}
	if _, err := NewResolver(frozen).Transition("slice-integration-to-fix"); err == nil {
		t.Error("LoadFrozen backfilled slice-integration-to-fix")
	}
	if slices.Contains(frozen.Pipeline.SubPipelines["integration-subpipeline"].Steps, "slice-integration-pair") {
		t.Error("LoadFrozen backfilled the slice integration step")
	}
	if !slices.Contains(frozen.Pipeline.Roles["coder"].AllowedOperations, "await-verdict") {
		t.Error("LoadFrozen did not retain allowed-operation migration")
	}

	capability, err := NewResolver(frozen).SlicedIntegrationCapability()
	if err != nil {
		t.Fatalf("SlicedIntegrationCapability(): %v", err)
	}
	if capability.Available {
		t.Error("SlicedIntegrationCapability.Available = true for legacy topology")
	}
	if capability.Code != "pipeline_upgrade_required" {
		t.Errorf("SlicedIntegrationCapability.Code = %q, want pipeline_upgrade_required", capability.Code)
	}
	if !strings.Contains(capability.Guidance, "fresh workspace") {
		t.Errorf("SlicedIntegrationCapability.Guidance = %q, want fresh-workspace guidance", capability.Guidance)
	}
	if !strings.Contains(capability.Guidance, "manual") {
		t.Errorf("SlicedIntegrationCapability.Guidance = %q, want manual-update guidance", capability.Guidance)
	}
}

// --- Resolver tests ---

func loadTestConfig(t *testing.T) *PipelineConfig {
	t.Helper()
	cfg, err := Load("testdata/valid-coding-subpipeline.yaml")
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	return cfg
}

func TestResolver_InitialStatus(t *testing.T) {
	r := NewResolver(loadTestConfig(t))
	got, err := r.InitialStatus("coding-pair")
	if err != nil {
		t.Fatal(err)
	}
	if got != "DRAFT_CODE" {
		t.Errorf("InitialStatus(coding-pair) = %q, want %q", got, "DRAFT_CODE")
	}
}

func TestResolver_ExecutingStatus(t *testing.T) {
	r := NewResolver(loadTestConfig(t))
	got, err := r.ExecutingStatus("code-planning-pair")
	if err != nil {
		t.Fatal(err)
	}
	if got != "CODE_PLANNING" {
		t.Errorf("ExecutingStatus(code-planning-pair) = %q, want %q", got, "CODE_PLANNING")
	}
}

func TestResolver_AllStatusMethods(t *testing.T) {
	r := NewResolver(loadTestConfig(t))
	tests := []struct {
		method   string
		rolePair string
		want     models.TaskStatus
	}{
		{"Initial", "coding-pair", "DRAFT_CODE"},
		{"Executing", "coding-pair", "IMPLEMENTING_CODE"},
		{"Submitted", "coding-pair", "CODE_TO_REVIEW"},
		{"Reviewing", "coding-pair", "REVIEWING_CODE"},
		{"Approved", "coding-pair", "CODE_APPROVED"},
		{"Rejected", "coding-pair", "CODE_REJECTED"},
		{"Initial", "code-planning-pair", "DRAFT_CODING_PLAN"},
		{"Executing", "code-planning-pair", "CODE_PLANNING"},
		{"Submitted", "code-planning-pair", "CODING_PLAN_TO_REVIEW"},
		{"Reviewing", "code-planning-pair", "REVIEWING_CODING_PLAN"},
		{"Approved", "code-planning-pair", "CODING_PLAN_APPROVED"},
		{"Rejected", "code-planning-pair", "CODING_PLAN_REJECTED"},
	}
	for _, tt := range tests {
		var got models.TaskStatus
		var err error
		switch tt.method {
		case "Initial":
			got, err = r.InitialStatus(tt.rolePair)
		case "Executing":
			got, err = r.ExecutingStatus(tt.rolePair)
		case "Submitted":
			got, err = r.SubmittedStatus(tt.rolePair)
		case "Reviewing":
			got, err = r.ReviewingStatus(tt.rolePair)
		case "Approved":
			got, err = r.ApprovedStatus(tt.rolePair)
		case "Rejected":
			got, err = r.RejectedStatus(tt.rolePair)
		}
		if err != nil {
			t.Errorf("%s(%q): unexpected error: %v", tt.method, tt.rolePair, err)
			continue
		}
		if got != tt.want {
			t.Errorf("%s(%q) = %q, want %q", tt.method, tt.rolePair, got, tt.want)
		}
	}
}

func TestResolver_StatusUnknownRolePair(t *testing.T) {
	r := NewResolver(loadTestConfig(t))
	_, err := r.InitialStatus("nonexistent")
	if err == nil {
		t.Fatal("expected error for unknown role-pair")
	}
}

func TestResolver_TransitionMap(t *testing.T) {
	r := NewResolver(loadTestConfig(t))
	tm := r.TransitionMap()

	// Check code-planning-pair transitions.
	assertTransitions(t, tm, "DRAFT_CODING_PLAN", []string{"CODE_PLANNING"})
	assertTransitions(t, tm, "CODE_PLANNING", []string{"CODING_PLAN_TO_REVIEW"})
	assertTransitions(t, tm, "CODING_PLAN_TO_REVIEW", []string{"REVIEWING_CODING_PLAN"})
	assertTransitions(t, tm, "REVIEWING_CODING_PLAN", []string{"CODING_PLAN_APPROVED", "CODING_PLAN_REJECTED"})
	assertTransitions(t, tm, "CODING_PLAN_REJECTED", []string{"DRAFT_CODING_PLAN"})
	assertTransitions(t, tm, "CODING_PLAN_APPROVED", []string{})

	// Check coding-pair transitions (base + quorum states).
	assertTransitions(t, tm, "DRAFT_CODE", []string{"IMPLEMENTING_CODE"})
	assertTransitions(t, tm, "IMPLEMENTING_CODE", []string{"CODE_TO_REVIEW"})
	assertTransitions(t, tm, "CODE_TO_REVIEW", []string{"REVIEWING_CODE"})
	assertTransitions(t, tm, "REVIEWING_CODE", []string{"CODE_APPROVED", "CODE_PARTIALLY_APPROVED", "CODE_REJECTED"})
	assertTransitions(t, tm, "CODE_REJECTED", []string{"DRAFT_CODE"})
	assertTransitions(t, tm, "CODE_APPROVED", []string{})

	// Quorum state transitions.
	assertTransitions(t, tm, "CODE_PARTIALLY_APPROVED", []string{"REVIEWING_CODE_2"})
	assertTransitions(t, tm, "REVIEWING_CODE_2", []string{"CODE_APPROVED", "CODE_REJECTED"})
}

func TestResolver_AllDeclaredStates(t *testing.T) {
	r := NewResolver(loadTestConfig(t))
	states := r.AllDeclaredStates()
	// 3 role-pairs: architecture-pair (6 states) + code-planning-pair (6 states) + coding-pair (6 + 2 quorum states) = 20.
	if len(states) != 20 {
		t.Errorf("expected 20 declared states, got %d", len(states))
	}
	expected := []models.TaskStatus{
		"DRAFT_ARCHITECTURE", "ARCHITECTING", "ARCHITECTURE_TO_REVIEW",
		"REVIEWING_ARCHITECTURE", "ARCHITECTURE_APPROVED", "ARCHITECTURE_REJECTED",
		"DRAFT_CODING_PLAN", "CODE_PLANNING", "CODING_PLAN_TO_REVIEW",
		"REVIEWING_CODING_PLAN", "CODING_PLAN_APPROVED", "CODING_PLAN_REJECTED",
		"DRAFT_CODE", "IMPLEMENTING_CODE", "CODE_TO_REVIEW",
		"REVIEWING_CODE", "CODE_APPROVED", "CODE_REJECTED",
		"CODE_PARTIALLY_APPROVED", "REVIEWING_CODE_2",
	}
	for _, e := range expected {
		if !slices.Contains(states, e) {
			t.Errorf("missing declared state %q", e)
		}
	}
}

func TestResolver_StateCategories(t *testing.T) {
	r := NewResolver(loadTestConfig(t))
	categories := r.StateCategories()
	tests := []struct {
		status string
		want   StateCategory
	}{
		{"DRAFT_CODE", StateCategoryInitial},
		{"IMPLEMENTING_CODE", StateCategoryExecuting},
		{"CODE_TO_REVIEW", StateCategorySubmitted},
		{"REVIEWING_CODE", StateCategoryReviewing},
		{"CODE_APPROVED", StateCategoryApproved},
		{"CODE_REJECTED", StateCategoryRejected},
		{"CODE_PARTIALLY_APPROVED", StateCategoryPartiallyApproved},
		{"REVIEWING_CODE_2", StateCategoryReviewing2},
	}

	for _, tt := range tests {
		t.Run(tt.status, func(t *testing.T) {
			got, ok := categories[models.TaskStatus(tt.status)]
			if !ok {
				t.Fatalf("StateCategories missing %s", tt.status)
			}
			if got != tt.want {
				t.Errorf("StateCategories[%s] = %q, want %q", tt.status, got, tt.want)
			}
		})
	}
}

func TestResolver_SprintTerminalStates(t *testing.T) {
	r := NewResolver(loadTestConfig(t))
	got := r.SprintTerminalStates()
	want := []models.TaskStatus{"ARCHITECTURE_APPROVED", "CODING_PLAN_APPROVED", "MERGED"}
	slices.Sort(want)

	if len(got) != len(want) {
		t.Fatalf("SprintTerminalStates = %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("SprintTerminalStates[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestResolver_RolePair(t *testing.T) {
	r := NewResolver(loadTestConfig(t))
	rp, err := r.RolePair("coding-pair")
	if err != nil {
		t.Fatal(err)
	}
	if rp.Doer != "coder" {
		t.Errorf("doer = %q, want %q", rp.Doer, "coder")
	}
	if rp.Reviewer != "code-reviewer" {
		t.Errorf("reviewer = %q, want %q", rp.Reviewer, "code-reviewer")
	}
}

func TestResolver_DoerReviewerRole(t *testing.T) {
	r := NewResolver(loadTestConfig(t))
	doer, err := r.DoerRole("code-planning-pair")
	if err != nil {
		t.Fatal(err)
	}
	if doer != "code-planner" {
		t.Errorf("DoerRole = %q, want %q", doer, "code-planner")
	}
	reviewer, err := r.ReviewerRole("code-planning-pair")
	if err != nil {
		t.Fatal(err)
	}
	if reviewer != "code-plan-reviewer" {
		t.Errorf("ReviewerRole = %q, want %q", reviewer, "code-plan-reviewer")
	}
}

func TestResolver_Transition(t *testing.T) {
	r := NewResolver(loadTestConfig(t))
	tr, err := r.Transition("code-plan-to-coding")
	if err != nil {
		t.Fatal(err)
	}
	if tr.From != "code-planning-pair.approved" {
		t.Errorf("from = %q, want %q", tr.From, "code-planning-pair.approved")
	}
	if tr.To != "coding-pair.initial" {
		t.Errorf("to = %q, want %q", tr.To, "coding-pair.initial")
	}
	if tr.Trigger != "manual" {
		t.Errorf("trigger = %q, want %q", tr.Trigger, "manual")
	}
	if tr.Cardinality != "per-subtask" {
		t.Errorf("cardinality = %q, want %q", tr.Cardinality, "per-subtask")
	}
}

func TestResolver_TransitionUnknown(t *testing.T) {
	r := NewResolver(loadTestConfig(t))
	_, err := r.Transition("nonexistent")
	if err == nil {
		t.Fatal("expected error for unknown transition")
	}
}

func TestResolver_AvailableManualTransitions(t *testing.T) {
	r := NewResolver(loadTestConfig(t))

	// CODING_PLAN_APPROVED with no executed transitions — auto transition excluded.
	got := r.AvailableManualTransitions("CODING_PLAN_APPROVED", nil)
	if len(got) != 1 || got[0] != "code-plan-to-coding" {
		t.Errorf("AvailableTransitions(CODING_PLAN_APPROVED, nil) = %v, want [code-plan-to-coding] (auto-code-plan-to-coding should be excluded)", got)
	}

	// Already executed.
	got = r.AvailableManualTransitions("CODING_PLAN_APPROVED", map[string]bool{"code-plan-to-coding": true})
	if len(got) != 0 {
		t.Errorf("AvailableTransitions with executed = %v, want []", got)
	}

	// State with no transitions.
	got = r.AvailableManualTransitions("DRAFT_CODE", nil)
	if len(got) != 0 {
		t.Errorf("AvailableTransitions(DRAFT_CODE, nil) = %v, want []", got)
	}
}

func TestResolver_TransitionTargetRolePair(t *testing.T) {
	r := NewResolver(loadTestConfig(t))
	rp, err := r.TransitionTargetRolePair("code-plan-to-coding")
	if err != nil {
		t.Fatal(err)
	}
	if rp != "coding-pair" {
		t.Errorf("TransitionTargetRolePair = %q, want %q", rp, "coding-pair")
	}
}

func TestResolver_IsDeclaredState(t *testing.T) {
	r := NewResolver(loadTestConfig(t))
	if !r.IsDeclaredState("DRAFT_CODE") {
		t.Error("DRAFT_CODE should be a declared state")
	}
	if r.IsDeclaredState("NONEXISTENT") {
		t.Error("NONEXISTENT should not be a declared state")
	}
}

// --- Phase 3: review-policy validation tests ---

func TestReviewPolicyValidation(t *testing.T) {
	// Minimal valid base for review-policy tests.
	// extraStates allows adding optional quorum states to the states block.
	base := func(reviewPolicy string, extraStates ...string) string {
		statesExtra := ""
		for _, s := range extraStates {
			statesExtra += "\n" + s
		}
		return `
pipeline:
  roles:
    coder:
      type: doer
      display-name: "Coder"
    reviewer:
      type: reviewer
      display-name: "Reviewer"
  role-pairs:
    coding-pair:
      doer: coder
      reviewer: reviewer
` + reviewPolicy + `
      states:
        initial: DRAFT
        executing: IMPL
        submitted: SUBMITTED
        reviewing: REVIEWING
        approved: APPROVED
        rejected: REJECTED` + statesExtra + `
  sub-pipelines:
    sp:
      steps: [coding-pair]
  entry-points:
    default: sp.coding-pair
`
	}

	quorumStates := []string{
		"        partially-approved: PARTIALLY_APPROVED",
		"        reviewing-2: REVIEWING_2",
	}

	t.Run("valid_quorum_1", func(t *testing.T) {
		yaml := base(`      review-policy:
        quorum: 1`)
		cfg := writeTemp(t, yaml)
		_, err := Load(cfg)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("valid_quorum_2_with_overrides", func(t *testing.T) {
		yaml := base(`      review-policy:
        quorum: 2
        significant-change:
          quorum: 2
          provider-diversity: preferred
        architecture-impact:
          quorum: 2
          provider-diversity: preferred`, quorumStates...)
		cfg := writeTemp(t, yaml)
		_, err := Load(cfg)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("rejects_quorum_zero", func(t *testing.T) {
		yaml := base(`      review-policy:
        quorum: 0`)
		cfg := writeTemp(t, yaml)
		_, err := Load(cfg)
		if err == nil {
			t.Fatal("expected error for quorum < 1")
		}
		assertContains(t, err.Error(), "quorum")
	})

	t.Run("rejects_negative_quorum", func(t *testing.T) {
		yaml := base(`      review-policy:
        quorum: -1`)
		cfg := writeTemp(t, yaml)
		_, err := Load(cfg)
		if err == nil {
			t.Fatal("expected error for negative quorum")
		}
		assertContains(t, err.Error(), "quorum")
	})

	t.Run("rejects_override_quorum_zero", func(t *testing.T) {
		yaml := base(`      review-policy:
        quorum: 1
        significant-change:
          quorum: 0`)
		cfg := writeTemp(t, yaml)
		_, err := Load(cfg)
		if err == nil {
			t.Fatal("expected error for override quorum < 1")
		}
		assertContains(t, err.Error(), "quorum")
		assertContains(t, err.Error(), "significant-change")
	})

	t.Run("rejects_invalid_provider_diversity", func(t *testing.T) {
		yaml := base(`      review-policy:
        quorum: 1
        significant-change:
          quorum: 2
          provider-diversity: required`)
		cfg := writeTemp(t, yaml)
		_, err := Load(cfg)
		if err == nil {
			t.Fatal("expected error for invalid provider-diversity")
		}
		assertContains(t, err.Error(), "provider-diversity")
		assertContains(t, err.Error(), "required")
	})

	t.Run("valid_provider_diversity_preferred", func(t *testing.T) {
		yaml := base(`      review-policy:
        quorum: 1
        architecture-impact:
          quorum: 2
          provider-diversity: preferred`, quorumStates...)
		cfg := writeTemp(t, yaml)
		_, err := Load(cfg)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("valid_base_level_provider_diversity", func(t *testing.T) {
		yaml := base(`      review-policy:
        quorum: 1
        provider-diversity: preferred`)
		cfg := writeTemp(t, yaml)
		_, err := Load(cfg)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("rejects_invalid_base_level_provider_diversity", func(t *testing.T) {
		yaml := base(`      review-policy:
        quorum: 1
        provider-diversity: required`)
		cfg := writeTemp(t, yaml)
		_, err := Load(cfg)
		if err == nil {
			t.Fatal("expected error for invalid base-level provider-diversity")
		}
		assertContains(t, err.Error(), "provider-diversity")
		assertContains(t, err.Error(), "required")
	})

	t.Run("valid_no_review_policy", func(t *testing.T) {
		// review-policy is optional — omitting it is valid.
		yaml := base("")
		cfg := writeTemp(t, yaml)
		_, err := Load(cfg)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

// --- Phase 2: pipeline-transitions tests ---

func TestLoad_Phase2ValidConfig(t *testing.T) {
	cfg, err := Load("testdata/valid-phase2-full.yaml")
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg == nil {
		t.Fatal("expected non-nil config")
	}

	// Verify 8 role-pairs parsed.
	if len(cfg.Pipeline.RolePairs) != 8 {
		t.Fatalf("expected 8 role-pairs, got %d", len(cfg.Pipeline.RolePairs))
	}
	for _, name := range []string{
		"epic-planning-main-pair",
		"epic-planning-pair",
		"us-writing-pair",
		"architecture-main-pair",
		"architecture-pair",
		"code-planning-main-pair",
		"code-planning-pair",
		"coding-pair",
	} {
		if _, ok := cfg.Pipeline.RolePairs[name]; !ok {
			t.Errorf("missing role-pair %s", name)
		}
	}
	assertMasterPlanningTopology(t, cfg, map[string]string{
		"epic-decompose":      "epic-planning",
		"arch-decompose":      "architecture",
		"code-plan-decompose": "code-planning",
	}, nil)

	// Verify 11 roles (10 agent roles + orchestrator).
	if len(cfg.Pipeline.Roles) != 11 {
		t.Fatalf("expected 11 roles, got %d", len(cfg.Pipeline.Roles))
	}

	// Verify 3 sub-pipelines.
	if len(cfg.Pipeline.SubPipelines) != 3 {
		t.Fatalf("expected 3 sub-pipelines, got %d", len(cfg.Pipeline.SubPipelines))
	}

	// Verify pipeline-transitions parsed.
	if len(cfg.Pipeline.PipelineTransitions) != 2 {
		t.Fatalf("expected 2 pipeline-transitions, got %d", len(cfg.Pipeline.PipelineTransitions))
	}
	pt := requirePipelineTransition(t, cfg, "us-to-coding")
	if pt.From != "epic-spec-subpipeline.us-writing-pair.approved" {
		t.Errorf("pipeline-transition from = %q, want 3-part ref", pt.From)
	}
	if pt.To != "architecture-subpipeline.architecture-main-pair.initial" {
		t.Errorf("pipeline-transition to = %q, want 3-part ref", pt.To)
	}
	if pt.Trigger != "manual" {
		t.Errorf("pipeline-transition trigger = %q, want %q", pt.Trigger, "manual")
	}
	if pt.Cardinality != "many-to-one" {
		t.Errorf("pipeline-transition cardinality = %q, want %q", pt.Cardinality, "many-to-one")
	}

	archToCode := requirePipelineTransition(t, cfg, "architecture-to-code-plan")
	if archToCode.From != "architecture-subpipeline.architecture-pair.approved" {
		t.Errorf("architecture-to-code-plan from = %q, want 3-part ref", archToCode.From)
	}
	if archToCode.To != "coding-subpipeline.code-planning-pair.initial" {
		t.Errorf("architecture-to-code-plan to = %q, want 3-part ref", archToCode.To)
	}

	// Verify 4 entry-points.
	if len(cfg.Pipeline.EntryPoints) != 4 {
		t.Fatalf("expected 4 entry-points, got %d", len(cfg.Pipeline.EntryPoints))
	}
	if ep := cfg.Pipeline.EntryPoints["general-objective"]; ep != "epic-spec-subpipeline.epic-planning-pair" {
		t.Errorf("entry-point general-objective = %q", ep)
	}
	if ep := cfg.Pipeline.EntryPoints["functional-spec"]; ep != "architecture-subpipeline.architecture-pair" {
		t.Errorf("entry-point functional-spec = %q", ep)
	}
	if ep := cfg.Pipeline.EntryPoints["detailed-spec"]; ep != "architecture-subpipeline.architecture-pair" {
		t.Errorf("entry-point detailed-spec = %q", ep)
	}
	if ep := cfg.Pipeline.EntryPoints["technical-spec"]; ep != "coding-subpipeline.code-planning-pair" {
		t.Errorf("entry-point technical-spec = %q", ep)
	}
}

func requirePipelineTransition(t *testing.T, cfg *PipelineConfig, name string) TransitionDef {
	t.Helper()
	for _, transition := range cfg.Pipeline.PipelineTransitions {
		if transition.Name == name {
			return transition
		}
	}
	t.Fatalf("missing pipeline-transition %q", name)
	return TransitionDef{}
}

func assertMasterPlanningTopology(t *testing.T, cfg *PipelineConfig, decompositionSlugs, decompositionModes map[string]string) {
	t.Helper()
	type masterPair struct {
		name       string
		doer       string
		reviewer   string
		outputRef  string
		states     RolePairStates
		sub        string
		steps      []string
		transition TransitionDef
	}
	masters := []masterPair{
		{
			name:      "epic-planning-main-pair",
			doer:      "epic-planner",
			reviewer:  "epic-plan-reviewer",
			outputRef: "plan_ref",
			states: RolePairStates{
				Initial: "DRAFT_EPIC_PLAN_MAIN", Executing: "EPIC_PLANNING_MAIN",
				Submitted: "EPIC_PLAN_MAIN_TO_REVIEW", Reviewing: "REVIEWING_EPIC_PLAN_MAIN",
				Approved: "EPIC_PLAN_MAIN_APPROVED", Rejected: "EPIC_PLAN_MAIN_REJECTED",
				PartiallyApproved: "EPIC_PLAN_MAIN_PARTIALLY_APPROVED", Reviewing2: "REVIEWING_EPIC_PLAN_MAIN_2",
			},
			sub:   "epic-spec-subpipeline",
			steps: []string{"epic-planning-main-pair", "epic-planning-pair", "us-writing-pair"},
			transition: TransitionDef{
				Name: "epic-decompose", TaskSlug: decompositionSlugs["epic-decompose"],
				From: "epic-planning-main-pair.approved", To: "epic-planning-pair.initial",
				Trigger: "auto", Cardinality: "per-subtask",
			},
		},
		{
			name:      "architecture-main-pair",
			doer:      "architect",
			reviewer:  "architecture-reviewer",
			outputRef: "arch_ref",
			states: RolePairStates{
				Initial: "DRAFT_ARCHITECTURE_MAIN", Executing: "ARCHITECTING_MAIN",
				Submitted: "ARCHITECTURE_MAIN_TO_REVIEW", Reviewing: "REVIEWING_ARCHITECTURE_MAIN",
				Approved: "ARCHITECTURE_MAIN_APPROVED", Rejected: "ARCHITECTURE_MAIN_REJECTED",
				PartiallyApproved: "ARCHITECTURE_MAIN_PARTIALLY_APPROVED", Reviewing2: "REVIEWING_ARCHITECTURE_MAIN_2",
			},
			sub:   "architecture-subpipeline",
			steps: []string{"architecture-main-pair", "architecture-pair"},
			transition: TransitionDef{
				Name: "arch-decompose", TaskSlug: decompositionSlugs["arch-decompose"],
				When: models.AllocationRoute(decompositionModes["arch-decompose"]),
				From: "architecture-main-pair.approved", To: "architecture-pair.initial",
				Trigger: "auto", Cardinality: "per-subtask",
			},
		},
		{
			name:      "code-planning-main-pair",
			doer:      "code-planner",
			reviewer:  "code-plan-reviewer",
			outputRef: "plan_ref",
			states: RolePairStates{
				Initial: "DRAFT_CODING_PLAN_MAIN", Executing: "CODE_PLANNING_MAIN",
				Submitted: "CODING_PLAN_MAIN_TO_REVIEW", Reviewing: "REVIEWING_CODING_PLAN_MAIN",
				Approved: "CODING_PLAN_MAIN_APPROVED", Rejected: "CODING_PLAN_MAIN_REJECTED",
				PartiallyApproved: "CODING_PLAN_MAIN_PARTIALLY_APPROVED", Reviewing2: "REVIEWING_CODING_PLAN_MAIN_2",
			},
			sub:   "coding-subpipeline",
			steps: []string{"code-planning-main-pair", "code-planning-pair", "coding-pair"},
			transition: TransitionDef{
				Name: "code-plan-decompose", TaskSlug: decompositionSlugs["code-plan-decompose"],
				From: "code-planning-main-pair.approved", To: "code-planning-pair.initial",
				Trigger: "auto", Cardinality: "per-subtask",
			},
		},
	}

	for _, want := range masters {
		rp, ok := cfg.Pipeline.RolePairs[want.name]
		if !ok {
			t.Errorf("missing role-pair %q", want.name)
			continue
		}
		if rp.Doer != want.doer {
			t.Errorf("%s doer = %q, want %q", want.name, rp.Doer, want.doer)
		}
		if rp.Reviewer != want.reviewer {
			t.Errorf("%s reviewer = %q, want %q", want.name, rp.Reviewer, want.reviewer)
		}
		if !rp.DecompositionRoot {
			t.Errorf("%s DecompositionRoot = false, want true", want.name)
		}
		if rp.DecompositionOutputRef != want.outputRef {
			t.Errorf("%s DecompositionOutputRef = %q, want %q", want.name, rp.DecompositionOutputRef, want.outputRef)
		}
		if rp.ReviewPolicy == nil {
			t.Errorf("%s ReviewPolicy = nil", want.name)
		} else {
			if rp.ReviewPolicy.Quorum != 2 {
				t.Errorf("%s quorum = %d, want 2", want.name, rp.ReviewPolicy.Quorum)
			}
			if rp.ReviewPolicy.ProviderDiversity != "preferred" {
				t.Errorf("%s provider-diversity = %q, want preferred", want.name, rp.ReviewPolicy.ProviderDiversity)
			}
		}
		if rp.States != want.states {
			t.Errorf("%s states = %+v, want %+v", want.name, rp.States, want.states)
		}

		sp, ok := cfg.Pipeline.SubPipelines[want.sub]
		if !ok {
			t.Errorf("missing sub-pipeline %q", want.sub)
			continue
		}
		if !slices.Equal(sp.Steps, want.steps) {
			t.Errorf("%s steps = %v, want %v", want.sub, sp.Steps, want.steps)
		}
		var got []TransitionDef
		for _, transition := range sp.Transitions {
			if transition.From == want.transition.From {
				got = append(got, transition)
			}
		}
		if len(got) != 1 {
			t.Errorf("%s transitions from %s: got %d, want 1", want.sub, want.transition.From, len(got))
			continue
		}
		if got[0] != want.transition {
			t.Errorf("%s decompose transition = %+v, want %+v", want.sub, got[0], want.transition)
		}
	}
}

func assertEmbeddedTaskSlugs(t *testing.T, cfg *PipelineConfig) {
	t.Helper()

	wantRolePairSlugs := map[string]string{
		"epic-planning-main-pair": "epm",
		"epic-planning-pair":      "ep",
		"us-writing-pair":         "uw",
		"architecture-main-pair":  "arm",
		"architecture-pair":       "ar",
		"code-planning-main-pair": "cpm",
		"code-planning-pair":      "cp",
		"coding-pair":             "code",
		"slice-integration-pair":  "sia",
		"integration-pair":        "ia",
		"deep-review-pair":        "dr",
	}
	for name, want := range wantRolePairSlugs {
		if got := cfg.Pipeline.RolePairs[name].TaskSlug; got != want {
			t.Errorf("role-pair %s task-slug = %q, want %q", name, got, want)
		}
	}

	wantTransitionSlugs := map[string]string{
		"epic-decompose":            "ep",
		"epic-to-us":                "uw",
		"arch-decompose":            "ar",
		"code-plan-decompose":       "cp",
		"code-plan-to-coding":       "code",
		"slice-integration-to-fix":  "fix",
		"integration-to-fix":        "fix",
		"us-to-coding":              "arm",
		"architecture-to-code-plan": "cp",
	}
	gotTransitionSlugs := make(map[string]string, len(wantTransitionSlugs))
	for _, subPipeline := range cfg.Pipeline.SubPipelines {
		for _, transition := range subPipeline.Transitions {
			gotTransitionSlugs[transition.Name] = transition.TaskSlug
		}
	}
	for _, transition := range cfg.Pipeline.PipelineTransitions {
		gotTransitionSlugs[transition.Name] = transition.TaskSlug
	}
	for name, want := range wantTransitionSlugs {
		if got := gotTransitionSlugs[name]; got != want {
			t.Errorf("transition %s task-slug = %q, want %q", name, got, want)
		}
	}
}

func TestParse3PartRef(t *testing.T) {
	tests := []struct {
		ref                       string
		wantSP, wantRP, wantPhase string
		wantErr                   bool
	}{
		{"epic-spec-subpipeline.us-writing-pair.approved", "epic-spec-subpipeline", "us-writing-pair", "approved", false},
		{"coding-subpipeline.code-planning-pair.initial", "coding-subpipeline", "code-planning-pair", "initial", false},
		// Invalid: only 2 parts.
		{"role-pair.approved", "", "", "", true},
		// Invalid: only 1 part.
		{"single", "", "", "", true},
		// Invalid: empty component.
		{".role-pair.approved", "", "", "", true},
		{"sp..approved", "", "", "", true},
		{"sp.rp.", "", "", "", true},
	}
	for _, tt := range tests {
		sp, rp, phase, err := parse3PartRef(tt.ref)
		if tt.wantErr {
			if err == nil {
				t.Errorf("parse3PartRef(%q): expected error, got (%q, %q, %q)", tt.ref, sp, rp, phase)
			}
			continue
		}
		if err != nil {
			t.Errorf("parse3PartRef(%q): unexpected error: %v", tt.ref, err)
			continue
		}
		if sp != tt.wantSP || rp != tt.wantRP || phase != tt.wantPhase {
			t.Errorf("parse3PartRef(%q) = (%q, %q, %q), want (%q, %q, %q)",
				tt.ref, sp, rp, phase, tt.wantSP, tt.wantRP, tt.wantPhase)
		}
	}
}

func TestLoad_PipelineTransition_Invalid3PartRef(t *testing.T) {
	yamlContent := `
pipeline:
  roles:
    a:
      type: doer
      display-name: "A"
    b:
      type: reviewer
      display-name: "B"
  role-pairs:
    pair-a:
      doer: a
      reviewer: b
      states:
        initial: S1
        executing: S2
        submitted: S3
        reviewing: S4
        approved: S5
        rejected: S6
    pair-b:
      doer: a
      reviewer: b
      states:
        initial: T1
        executing: T2
        submitted: T3
        reviewing: T4
        approved: T5
        rejected: T6
  sub-pipelines:
    sp1:
      steps: [pair-a]
      transitions: []
    sp2:
      steps: [pair-b]
      transitions: []
  pipeline-transitions:
    - name: bad-ref
      from: pair-a.approved
      to: sp2.pair-b.initial
      trigger: manual
      cardinality: one-to-one
  entry-points: {}
`
	cfg := writeTemp(t, yamlContent)
	_, err := Load(cfg)
	if err == nil {
		t.Fatal("expected error for 2-part ref in pipeline-transition from")
	}
	assertContains(t, err.Error(), "3-part")
}

func TestLoad_PipelineTransition_SameSubPipeline(t *testing.T) {
	yamlContent := `
pipeline:
  roles:
    a:
      type: doer
      display-name: "A"
    b:
      type: reviewer
      display-name: "B"
  role-pairs:
    pair-a:
      doer: a
      reviewer: b
      states:
        initial: S1
        executing: S2
        submitted: S3
        reviewing: S4
        approved: S5
        rejected: S6
    pair-b:
      doer: a
      reviewer: b
      states:
        initial: T1
        executing: T2
        submitted: T3
        reviewing: T4
        approved: T5
        rejected: T6
  sub-pipelines:
    sp1:
      steps: [pair-a, pair-b]
      transitions: []
  pipeline-transitions:
    - name: same-sp
      from: sp1.pair-a.approved
      to: sp1.pair-b.initial
      trigger: manual
      cardinality: one-to-one
  entry-points: {}
`
	cfg := writeTemp(t, yamlContent)
	_, err := Load(cfg)
	if err == nil {
		t.Fatal("expected error for pipeline-transition within same sub-pipeline")
	}
	assertContains(t, err.Error(), "different sub-pipelines")
}

func TestLoad_PipelineTransition_NonexistentSubPipeline(t *testing.T) {
	yamlContent := `
pipeline:
  roles:
    a:
      type: doer
      display-name: "A"
    b:
      type: reviewer
      display-name: "B"
  role-pairs:
    pair-a:
      doer: a
      reviewer: b
      states:
        initial: S1
        executing: S2
        submitted: S3
        reviewing: S4
        approved: S5
        rejected: S6
    pair-b:
      doer: a
      reviewer: b
      states:
        initial: T1
        executing: T2
        submitted: T3
        reviewing: T4
        approved: T5
        rejected: T6
  sub-pipelines:
    sp1:
      steps: [pair-a]
      transitions: []
    sp2:
      steps: [pair-b]
      transitions: []
  pipeline-transitions:
    - name: bad-sp
      from: nonexistent.pair-a.approved
      to: sp2.pair-b.initial
      trigger: manual
      cardinality: one-to-one
  entry-points: {}
`
	cfg := writeTemp(t, yamlContent)
	_, err := Load(cfg)
	if err == nil {
		t.Fatal("expected error for nonexistent sub-pipeline in pipeline-transition")
	}
	assertContains(t, err.Error(), "nonexistent")
	assertContains(t, err.Error(), "not found")
}

func TestLoad_PipelineTransition_RolePairNotInSubPipeline(t *testing.T) {
	yamlContent := `
pipeline:
  roles:
    a:
      type: doer
      display-name: "A"
    b:
      type: reviewer
      display-name: "B"
  role-pairs:
    pair-a:
      doer: a
      reviewer: b
      states:
        initial: S1
        executing: S2
        submitted: S3
        reviewing: S4
        approved: S5
        rejected: S6
    pair-b:
      doer: a
      reviewer: b
      states:
        initial: T1
        executing: T2
        submitted: T3
        reviewing: T4
        approved: T5
        rejected: T6
  sub-pipelines:
    sp1:
      steps: [pair-a]
      transitions: []
    sp2:
      steps: [pair-b]
      transitions: []
  pipeline-transitions:
    - name: wrong-membership
      from: sp1.pair-b.approved
      to: sp2.pair-a.initial
      trigger: manual
      cardinality: one-to-one
  entry-points: {}
`
	cfg := writeTemp(t, yamlContent)
	_, err := Load(cfg)
	if err == nil {
		t.Fatal("expected error for role-pair not in referenced sub-pipeline")
	}
	assertContains(t, err.Error(), "not a step")
}

func TestLoad_PipelineTransition_InvalidPhase(t *testing.T) {
	yamlContent := `
pipeline:
  roles:
    a:
      type: doer
      display-name: "A"
    b:
      type: reviewer
      display-name: "B"
  role-pairs:
    pair-a:
      doer: a
      reviewer: b
      states:
        initial: S1
        executing: S2
        submitted: S3
        reviewing: S4
        approved: S5
        rejected: S6
    pair-b:
      doer: a
      reviewer: b
      states:
        initial: T1
        executing: T2
        submitted: T3
        reviewing: T4
        approved: T5
        rejected: T6
  sub-pipelines:
    sp1:
      steps: [pair-a]
      transitions: []
    sp2:
      steps: [pair-b]
      transitions: []
  pipeline-transitions:
    - name: bad-phase
      from: sp1.pair-a.nonexistent
      to: sp2.pair-b.initial
      trigger: manual
      cardinality: one-to-one
  entry-points: {}
`
	cfg := writeTemp(t, yamlContent)
	_, err := Load(cfg)
	if err == nil {
		t.Fatal("expected error for invalid phase in pipeline-transition")
	}
	assertContains(t, err.Error(), "invalid phase")
}

func TestLoad_DuplicateTransitionNames_PipelineAndSubPipeline(t *testing.T) {
	yamlContent := `
pipeline:
  roles:
    a:
      type: doer
      display-name: "A"
    b:
      type: reviewer
      display-name: "B"
  role-pairs:
    pair-a:
      doer: a
      reviewer: b
      states:
        initial: S1
        executing: S2
        submitted: S3
        reviewing: S4
        approved: S5
        rejected: S6
    pair-b:
      doer: a
      reviewer: b
      states:
        initial: T1
        executing: T2
        submitted: T3
        reviewing: T4
        approved: T5
        rejected: T6
    pair-c:
      doer: a
      reviewer: b
      states:
        initial: U1
        executing: U2
        submitted: U3
        reviewing: U4
        approved: U5
        rejected: U6
  sub-pipelines:
    sp1:
      steps: [pair-a, pair-b]
      transitions:
        - name: advance
          from: pair-a.approved
          to: pair-b.initial
          trigger: manual
          cardinality: per-subtask
    sp2:
      steps: [pair-c]
      transitions: []
  pipeline-transitions:
    - name: advance
      from: sp1.pair-b.approved
      to: sp2.pair-c.initial
      trigger: manual
      cardinality: one-to-one
  entry-points: {}
`
	cfg := writeTemp(t, yamlContent)
	_, err := Load(cfg)
	if err == nil {
		t.Fatal("expected error for duplicate transition name across sub-pipeline and pipeline-transitions")
	}
	assertContains(t, err.Error(), "duplicate transition name")
	assertContains(t, err.Error(), "advance")
}

// --- Roles section tests ---

func TestLoad_RolesSection(t *testing.T) {
	yamlContent := `
pipeline:
  roles:
    coder:
      type: doer
      display-name: "Coder"
      description: "Implements code changes"
      timeouts:
        execution: 2h
        poll-interval: 30s
        max-wait: 30m
      context-sections:
        - assigned-task
        - worktree-rules
      allowed-operations:
        - write-checkpoint
        - submit-for-review
      skills:
        - debugging
        - testing
      mandatory-docs: []
    code-reviewer:
      type: reviewer
      display-name: "Code Reviewer"
      description: "Reviews code changes"
      allowed-operations:
        - submit-verdict
      skills:
        - code-review
  role-pairs:
    coding-pair:
      doer: coder
      reviewer: code-reviewer
      states:
        initial: DRAFT_CODE
        executing: IMPLEMENTING_CODE
        submitted: CODE_TO_REVIEW
        reviewing: REVIEWING_CODE
        approved: CODE_APPROVED
        rejected: CODE_REJECTED
  sub-pipelines: {}
  entry-points: {}
`
	cfg := writeTemp(t, yamlContent)
	pc, err := Load(cfg)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	if len(pc.Pipeline.Roles) != 2 {
		t.Fatalf("expected 2 roles, got %d", len(pc.Pipeline.Roles))
	}

	coder, ok := pc.Pipeline.Roles["coder"]
	if !ok {
		t.Fatal("missing role coder")
	}
	if coder.Type != "doer" {
		t.Errorf("coder.Type = %q, want %q", coder.Type, "doer")
	}
	if coder.DisplayName != "Coder" {
		t.Errorf("coder.DisplayName = %q, want %q", coder.DisplayName, "Coder")
	}
	if coder.Description != "Implements code changes" {
		t.Errorf("coder.Description = %q", coder.Description)
	}
	if coder.Timeouts == nil {
		t.Fatal("coder.Timeouts is nil")
	}
	if coder.Timeouts.Execution != "2h" {
		t.Errorf("coder.Timeouts.Execution = %q, want %q", coder.Timeouts.Execution, "2h")
	}
	if coder.Timeouts.PollInterval != "30s" {
		t.Errorf("coder.Timeouts.PollInterval = %q, want %q", coder.Timeouts.PollInterval, "30s")
	}
	if coder.Timeouts.MaxWait != "30m" {
		t.Errorf("coder.Timeouts.MaxWait = %q, want %q", coder.Timeouts.MaxWait, "30m")
	}
	if len(coder.ContextSections) != 2 {
		t.Errorf("coder.ContextSections length = %d, want 2", len(coder.ContextSections))
	}
	if len(coder.AllowedOperations) != 2 {
		t.Errorf("coder.AllowedOperations length = %d, want 2", len(coder.AllowedOperations))
	}
	if len(coder.Skills) != 2 {
		t.Errorf("coder.Skills length = %d, want 2", len(coder.Skills))
	}

	reviewer := pc.Pipeline.Roles["code-reviewer"]
	if reviewer.Type != "reviewer" {
		t.Errorf("code-reviewer.Type = %q, want %q", reviewer.Type, "reviewer")
	}
	if reviewer.Timeouts != nil {
		t.Errorf("code-reviewer.Timeouts should be nil, got %+v", reviewer.Timeouts)
	}
}

func TestValidate_RoleMissingType(t *testing.T) {
	yamlContent := `
pipeline:
  roles:
    coder:
      display-name: "Coder"
      description: "Implements code changes"
  role-pairs:
    coding-pair:
      doer: coder
      reviewer: coder
      states:
        initial: S1
        executing: S2
        submitted: S3
        reviewing: S4
        approved: S5
        rejected: S6
  sub-pipelines: {}
  entry-points: {}
`
	cfg := writeTemp(t, yamlContent)
	_, err := Load(cfg)
	if err == nil {
		t.Fatal("expected error for missing type field")
	}
	assertContains(t, err.Error(), "type")
	assertContains(t, err.Error(), "required")
}

func TestValidate_RoleInvalidType(t *testing.T) {
	yamlContent := `
pipeline:
  roles:
    coder:
      type: worker
      display-name: "Coder"
  role-pairs:
    coding-pair:
      doer: coder
      reviewer: coder
      states:
        initial: S1
        executing: S2
        submitted: S3
        reviewing: S4
        approved: S5
        rejected: S6
  sub-pipelines: {}
  entry-points: {}
`
	cfg := writeTemp(t, yamlContent)
	_, err := Load(cfg)
	if err == nil {
		t.Fatal("expected error for invalid type value")
	}
	assertContains(t, err.Error(), "worker")
	assertContains(t, err.Error(), "type")
}

func TestValidate_RolePairUndefinedRole(t *testing.T) {
	yamlContent := `
pipeline:
  roles:
    coder:
      type: doer
      display-name: "Coder"
  role-pairs:
    coding-pair:
      doer: coder
      reviewer: reviewer
      states:
        initial: S1
        executing: S2
        submitted: S3
        reviewing: S4
        approved: S5
        rejected: S6
  sub-pipelines: {}
  entry-points: {}
`
	cfg := writeTemp(t, yamlContent)
	_, err := Load(cfg)
	if err == nil {
		t.Fatal("expected error for role-pair referencing undefined role")
	}
	assertContains(t, err.Error(), "reviewer")
	assertContains(t, err.Error(), "not found in roles")
}

func TestValidate_RolePairRoleTypeMatchesPosition(t *testing.T) {
	tests := []struct {
		name     string
		doer     string
		reviewer string
		wantErr  string
	}{
		{
			name:     "reviewer role in doer position",
			doer:     "reviewer",
			reviewer: "reviewer",
			wantErr:  `role-pair "delivery-pair": doer role "reviewer" has type "reviewer", expected "doer"`,
		},
		{
			name:     "doer role in reviewer position",
			doer:     "doer",
			reviewer: "doer",
			wantErr:  `role-pair "delivery-pair": reviewer role "doer" has type "doer", expected "reviewer"`,
		},
		{
			name:     "orchestrator role in doer position",
			doer:     "orchestrator",
			reviewer: "reviewer",
			wantErr:  `role-pair "delivery-pair": doer role "orchestrator" has type "orchestrator", expected "doer"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := PipelineConfig{Pipeline: Pipeline{
				Roles: map[string]RoleDef{
					"doer":         {Type: "doer"},
					"reviewer":     {Type: "reviewer"},
					"orchestrator": {Type: "orchestrator"},
				},
				RolePairs: map[string]RolePairDef{
					"delivery-pair": {
						Doer:     tt.doer,
						Reviewer: tt.reviewer,
						States: RolePairStates{
							Initial:   "READY",
							Executing: "EXECUTING",
							Submitted: "SUBMITTED",
							Reviewing: "REVIEWING",
							Approved:  "APPROVED",
							Rejected:  "REJECTED",
						},
					},
				},
			}}

			err := validate(&cfg)
			if err == nil {
				t.Fatal("expected role-pair type mismatch error")
			}
			if err.Error() != tt.wantErr {
				t.Fatalf("validate() error = %q, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestLoad_EmbeddedPipelineRoles(t *testing.T) {
	data, err := os.ReadFile("../embedded/pipeline.yaml")
	if err != nil {
		t.Fatalf("failed to read embedded pipeline.yaml: %v", err)
	}
	cfg, err := LoadFromBytes(data)
	if err != nil {
		t.Fatalf("LoadFromBytes failed: %v", err)
	}

	if len(cfg.Pipeline.Roles) != 15 {
		t.Fatalf("expected 15 roles, got %d", len(cfg.Pipeline.Roles))
	}
	assertMasterPlanningTopology(t, cfg, map[string]string{
		"epic-decompose":      "ep",
		"arch-decompose":      "ar",
		"code-plan-decompose": "cp",
	}, map[string]string{"arch-decompose": "scope-decomposition"})
	assertEmbeddedTaskSlugs(t, cfg)

	expectedRoles := map[string]roles.RoleType{
		"coder":                 "doer",
		"code-reviewer":         "reviewer",
		"orchestrator":          "orchestrator",
		"epic-planner":          "doer",
		"epic-plan-reviewer":    "reviewer",
		"us-writer":             "doer",
		"us-reviewer":           "reviewer",
		"code-planner":          "doer",
		"code-plan-reviewer":    "reviewer",
		"integration-analyst":   "doer",
		"integration-reviewer":  "reviewer",
		"deep-review-analyst":   "doer",
		"deep-review-reviewer":  "reviewer",
		"architect":             "doer",
		"architecture-reviewer": "reviewer",
	}
	for name, wantType := range expectedRoles {
		role, ok := cfg.Pipeline.Roles[name]
		if !ok {
			t.Errorf("missing role %q", name)
			continue
		}
		if role.Type != wantType {
			t.Errorf("role %q: type = %q, want %q", name, role.Type, wantType)
		}
		if role.DisplayName == "" {
			t.Errorf("role %q: display-name is empty", name)
		}
	}

	// Verify orchestrator has max-instances: 1.
	orch := cfg.Pipeline.Roles["orchestrator"]
	if orch.MaxInstances != 1 {
		t.Errorf("orchestrator max-instances = %d, want 1", orch.MaxInstances)
	}
}

func TestSlicedIntegrationPipelineTopology(t *testing.T) {
	data, err := os.ReadFile("../embedded/pipeline.yaml")
	if err != nil {
		t.Fatalf("read embedded pipeline: %v", err)
	}
	cfg, err := LoadFromBytes(data)
	if err != nil {
		t.Fatalf("LoadFromBytes(embedded): %v", err)
	}
	resolver := NewResolver(cfg)

	slicePair, ok := cfg.Pipeline.RolePairs["slice-integration-pair"]
	if !ok {
		t.Fatal("embedded pipeline missing slice-integration-pair")
	}
	globalPair, ok := cfg.Pipeline.RolePairs["integration-pair"]
	if !ok {
		t.Fatal("embedded pipeline missing integration-pair")
	}
	if slicePair.Doer != "integration-analyst" || slicePair.Reviewer != "integration-reviewer" {
		t.Errorf("slice role reuse = (%q, %q), want (integration-analyst, integration-reviewer)", slicePair.Doer, slicePair.Reviewer)
	}
	if globalPair.Doer != "integration-analyst" || globalPair.Reviewer != "integration-reviewer" {
		t.Errorf("global role reuse = (%q, %q), want (integration-analyst, integration-reviewer)", globalPair.Doer, globalPair.Reviewer)
	}
	if slicePair.TaskSlug != "sia" {
		t.Errorf("slice task slug = %q, want sia", slicePair.TaskSlug)
	}
	wantSliceStates := RolePairStates{
		Initial: "DRAFT_SLICE_INTEGRATION_ANALYSIS", Executing: "ANALYZING_SLICE_INTEGRATION",
		Submitted: "SLICE_INTEGRATION_ANALYSIS_TO_REVIEW", Reviewing: "REVIEWING_SLICE_INTEGRATION_ANALYSIS",
		Approved: "SLICE_INTEGRATION_ANALYSIS_APPROVED", Rejected: "SLICE_INTEGRATION_ANALYSIS_REJECTED",
		Clean: "SLICE_INTEGRATION_ANALYSIS_CLEAN",
	}
	if slicePair.States != wantSliceStates {
		t.Errorf("slice states = %+v, want %+v", slicePair.States, wantSliceStates)
	}
	if steps := cfg.Pipeline.SubPipelines["integration-subpipeline"].Steps; !slices.Equal(steps, []string{"slice-integration-pair", "integration-pair", "deep-review-pair", "coding-pair"}) {
		t.Errorf("integration steps = %v, want slice, global, deep review, coding", steps)
	}
	if capability, err := resolver.SlicedIntegrationCapability(); err != nil || !capability.DeepReviewAvailable {
		t.Fatalf("embedded pipeline does not support Deep Review: %v, %v", capability, err)
	}

	sliceStates := []string{
		slicePair.States.Initial, slicePair.States.Executing, slicePair.States.Submitted,
		slicePair.States.Reviewing, slicePair.States.Approved, slicePair.States.Rejected,
		slicePair.States.Clean,
	}
	globalStates := []string{
		globalPair.States.Initial, globalPair.States.Executing, globalPair.States.Submitted,
		globalPair.States.Reviewing, globalPair.States.Approved, globalPair.States.Rejected,
		globalPair.States.Clean,
	}
	for _, state := range sliceStates {
		if state == "" {
			t.Error("slice lifecycle contains an empty state")
		}
		if slices.Contains(globalStates, state) {
			t.Errorf("slice lifecycle state %q is reused by the global lifecycle", state)
		}
	}

	for _, want := range []TransitionDef{
		{
			Name: "slice-integration-to-fix", TaskSlug: "fix",
			From: "slice-integration-pair.approved", To: "coding-pair.initial",
			Trigger: "auto", Cardinality: "per-subtask",
		},
		{
			Name: "integration-to-fix", TaskSlug: "fix",
			From: "integration-pair.approved", To: "coding-pair.initial",
			Trigger: "auto", Cardinality: "per-subtask",
		},
	} {
		got, err := resolver.Transition(want.Name)
		if err != nil {
			t.Errorf("Transition(%q): %v", want.Name, err)
			continue
		}
		if *got != want {
			t.Errorf("Transition(%q) = %+v, want %+v", want.Name, *got, want)
		}
	}
	if got := resolver.AvailableAutoTransitions(models.TaskStatus(slicePair.States.Approved), nil); !slices.Equal(got, []string{"slice-integration-to-fix"}) {
		t.Errorf("slice approved auto transitions = %v, want [slice-integration-to-fix]", got)
	}
	if got := resolver.AvailableAutoTransitions(models.TaskStatus(globalPair.States.Approved), nil); !slices.Equal(got, []string{"integration-to-fix"}) {
		t.Errorf("global approved auto transitions = %v, want [integration-to-fix]", got)
	}
	for _, clean := range []string{slicePair.States.Clean, globalPair.States.Clean} {
		if successors := resolver.TransitionMap()[models.TaskStatus(clean)]; len(successors) != 0 {
			t.Errorf("clean state %q successors = %v, want terminal", clean, successors)
		}
	}

	capability, err := resolver.SlicedIntegrationCapability()
	if err != nil {
		t.Fatalf("SlicedIntegrationCapability(): %v", err)
	}
	if !capability.Available || capability.Code != "" || capability.Guidance != "" {
		t.Errorf("SlicedIntegrationCapability() = %+v, want available capability", capability)
	}
	if capability.PreIntegrationDecompositionRoot != "code-planning-main-pair" {
		t.Errorf("pre-integration decomposition root = %q, want code-planning-main-pair", capability.PreIntegrationDecompositionRoot)
	}

	partial, err := LoadFromBytes(data)
	if err != nil {
		t.Fatalf("LoadFromBytes(partial): %v", err)
	}
	integration := partial.Pipeline.SubPipelines["integration-subpipeline"]
	integration.Transitions = slices.DeleteFunc(integration.Transitions, func(transition TransitionDef) bool {
		return transition.Name == "slice-integration-to-fix"
	})
	partial.Pipeline.SubPipelines["integration-subpipeline"] = integration
	partialCapability, err := NewResolver(partial).SlicedIntegrationCapability()
	if err != nil {
		t.Fatalf("partial SlicedIntegrationCapability(): %v", err)
	}
	if partialCapability.Available || partialCapability.Code != "pipeline_upgrade_required" {
		t.Errorf("partial SlicedIntegrationCapability() = %+v, want pipeline upgrade required", partialCapability)
	}
	if partialCapability.PreIntegrationDecompositionRoot != "code-planning-main-pair" {
		t.Errorf("partial pre-integration decomposition root = %q, want code-planning-main-pair", partialCapability.PreIntegrationDecompositionRoot)
	}

	noRoot, err := LoadFromBytes(data)
	if err != nil {
		t.Fatalf("LoadFromBytes(no root): %v", err)
	}
	rootPair := noRoot.Pipeline.RolePairs["code-planning-main-pair"]
	rootPair.DecompositionRoot = false
	rootPair.DecompositionOutputRef = ""
	noRoot.Pipeline.RolePairs["code-planning-main-pair"] = rootPair
	noRootCapability, err := NewResolver(noRoot).SlicedIntegrationCapability()
	if err != nil {
		t.Fatalf("no-root SlicedIntegrationCapability(): %v", err)
	}
	if !noRootCapability.Available || noRootCapability.PreIntegrationDecompositionRoot != "" {
		t.Errorf("no-root SlicedIntegrationCapability() = %+v, want available without root", noRootCapability)
	}

	ambiguous, err := LoadFromBytes(data)
	if err != nil {
		t.Fatalf("LoadFromBytes(ambiguous root): %v", err)
	}
	alternateRoot := ambiguous.Pipeline.RolePairs["code-planning-main-pair"]
	alternateRoot.States = RolePairStates{
		Initial: "DRAFT_ALTERNATE_PLANNING_ROOT", Executing: "ALTERNATE_PLANNING_ROOT",
		Submitted: "ALTERNATE_PLANNING_ROOT_TO_REVIEW", Reviewing: "REVIEWING_ALTERNATE_PLANNING_ROOT",
		Approved: "ALTERNATE_PLANNING_ROOT_APPROVED", Rejected: "ALTERNATE_PLANNING_ROOT_REJECTED",
		PartiallyApproved: "ALTERNATE_PLANNING_ROOT_PARTIALLY_APPROVED", Reviewing2: "REVIEWING_ALTERNATE_PLANNING_ROOT_2",
	}
	ambiguous.Pipeline.RolePairs["alternate-planning-root-pair"] = alternateRoot
	coding := ambiguous.Pipeline.SubPipelines["coding-subpipeline"]
	coding.Steps = append(coding.Steps, "alternate-planning-root-pair")
	coding.Transitions = append(coding.Transitions, TransitionDef{
		Name: "alternate-root-to-code-planning", From: "alternate-planning-root-pair.approved", To: "code-planning-pair.initial",
		Trigger: "auto", Cardinality: "per-subtask",
	})
	ambiguous.Pipeline.SubPipelines["coding-subpipeline"] = coding
	if err := validate(ambiguous); err != nil {
		t.Fatalf("ambiguous topology should pass config validation before capability resolution: %v", err)
	}
	if _, err := NewResolver(ambiguous).SlicedIntegrationCapability(); err == nil || !strings.Contains(err.Error(), "multiple decomposition roots") {
		t.Fatalf("ambiguous SlicedIntegrationCapability() error = %v, want multiple decomposition roots", err)
	}
}

func TestLoad_UnknownFieldRejected(t *testing.T) {
	yaml := `
pipeline:
  roles:
    coder:
      type: doer
      display-name: "Coder"
    reviewer:
      type: reviewer
      display-name: "Reviewer"
  role-pairs:
    pair-a:
      doer: coder
      reviewer: reviewer
      states:
        initial: S1
        executing: S2
        submitted: S3
        reviewing: S4
        approved: S5
        rejected: S6
  sub-pipelines: {}
  entry-points: {}
  agent_roles:
    typo: "This should fail"
`
	cfg := writeTemp(t, yaml)
	_, err := Load(cfg)
	if err == nil {
		t.Fatal("expected error for unknown field in pipeline config")
	}
	assertContains(t, err.Error(), "agent_roles")
}

// --- helpers ---

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "pipeline.yaml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func assertContains(t *testing.T, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Errorf("error %q does not contain %q", got, want)
	}
}

func decompositionRootYAML(from, trigger, cardinality, extraTransitions string) string {
	transitionBlock := "      transitions: []"
	if from != "" {
		transitionBlock = `
      transitions:
        - name: root-to-leaf
          from: ` + from + `
          to: leaf-pair.initial
          trigger: ` + trigger + `
          cardinality: ` + cardinality + extraTransitions
	}
	return `
pipeline:
  roles:
    doer:
      type: doer
      display-name: "Doer"
    reviewer:
      type: reviewer
      display-name: "Reviewer"
  role-pairs:
    root-pair:
      doer: doer
      reviewer: reviewer
      decomposition-root: true
      decomposition-output-ref: plan_ref
      states:
        initial: ROOT_INITIAL
        executing: ROOT_EXECUTING
        submitted: ROOT_SUBMITTED
        reviewing: ROOT_REVIEWING
        approved: ROOT_APPROVED
        rejected: ROOT_REJECTED
    leaf-pair:
      doer: doer
      reviewer: reviewer
      states:
        initial: LEAF_INITIAL
        executing: LEAF_EXECUTING
        submitted: LEAF_SUBMITTED
        reviewing: LEAF_REVIEWING
        approved: LEAF_APPROVED
        rejected: LEAF_REJECTED
    extra-pair:
      doer: doer
      reviewer: reviewer
      states:
        initial: EXTRA_INITIAL
        executing: EXTRA_EXECUTING
        submitted: EXTRA_SUBMITTED
        reviewing: EXTRA_REVIEWING
        approved: EXTRA_APPROVED
        rejected: EXTRA_REJECTED
  sub-pipelines:
    main:
      steps: [root-pair, leaf-pair, extra-pair]
` + transitionBlock + `
  entry-points: {}
`
}

func decompositionRootCrossSubPipelineYAML() string {
	return `
pipeline:
  roles:
    doer:
      type: doer
      display-name: "Doer"
    reviewer:
      type: reviewer
      display-name: "Reviewer"
  role-pairs:
    root-pair:
      doer: doer
      reviewer: reviewer
      decomposition-root: true
      decomposition-output-ref: plan_ref
      states:
        initial: ROOT_INITIAL
        executing: ROOT_EXECUTING
        submitted: ROOT_SUBMITTED
        reviewing: ROOT_REVIEWING
        approved: ROOT_APPROVED
        rejected: ROOT_REJECTED
    leaf-pair:
      doer: doer
      reviewer: reviewer
      states:
        initial: LEAF_INITIAL
        executing: LEAF_EXECUTING
        submitted: LEAF_SUBMITTED
        reviewing: LEAF_REVIEWING
        approved: LEAF_APPROVED
        rejected: LEAF_REJECTED
  sub-pipelines:
    root-sp:
      steps: [root-pair]
      transitions: []
    leaf-sp:
      steps: [leaf-pair]
      transitions: []
  pipeline-transitions:
    - name: root-to-leaf
      from: root-sp.root-pair.approved
      to: leaf-sp.leaf-pair.initial
      trigger: auto
      cardinality: per-subtask
  entry-points: {}
`
}

func TestResolver_PartiallyApprovedStatus(t *testing.T) {
	r := NewResolver(loadTestConfig(t))

	status, err := r.PartiallyApprovedStatus("coding-pair")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "CODE_PARTIALLY_APPROVED" {
		t.Errorf("PartiallyApprovedStatus = %q, want %q", status, "CODE_PARTIALLY_APPROVED")
	}

	// code-planning-pair has no quorum states.
	_, err = r.PartiallyApprovedStatus("code-planning-pair")
	if err == nil {
		t.Fatal("expected error for code-planning-pair (no partially-approved state)")
	}
}

func TestResolver_Reviewing2Status(t *testing.T) {
	r := NewResolver(loadTestConfig(t))

	status, err := r.Reviewing2Status("coding-pair")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "REVIEWING_CODE_2" {
		t.Errorf("Reviewing2Status = %q, want %q", status, "REVIEWING_CODE_2")
	}

	// code-planning-pair has no quorum states.
	_, err = r.Reviewing2Status("code-planning-pair")
	if err == nil {
		t.Fatal("expected error for code-planning-pair (no reviewing-2 state)")
	}
}

func TestQuorumStatesRequiredForOverrides(t *testing.T) {
	// Base quorum 1, override quorum 2, missing quorum states → rejected.
	yaml := `
pipeline:
  roles:
    coder:
      type: doer
      display-name: "Coder"
    reviewer:
      type: reviewer
      display-name: "Reviewer"
  role-pairs:
    coding-pair:
      doer: coder
      reviewer: reviewer
      review-policy:
        quorum: 1
        significant-change:
          quorum: 2
      states:
        initial: DRAFT
        executing: EXECUTING
        submitted: SUBMITTED
        reviewing: REVIEWING
        approved: APPROVED
        rejected: REJECTED
  sub-pipelines:
    main:
      steps:
        - coding-pair
  entry-points:
    default: main.coding-pair
`
	_, err := LoadFromBytes([]byte(yaml))
	if err == nil {
		t.Fatal("expected validation error for missing quorum states when override quorum > 1")
	}
	if !strings.Contains(err.Error(), "quorum states") {
		t.Errorf("error = %q, want substring 'quorum states'", err.Error())
	}
}

func TestQuorumStatesNotRequiredWhenQuorumIs1(t *testing.T) {
	// Base quorum 1, no overrides → quorum states optional.
	yaml := `
pipeline:
  roles:
    coder:
      type: doer
      display-name: "Coder"
    reviewer:
      type: reviewer
      display-name: "Reviewer"
  role-pairs:
    coding-pair:
      doer: coder
      reviewer: reviewer
      review-policy:
        quorum: 1
      states:
        initial: DRAFT
        executing: EXECUTING
        submitted: SUBMITTED
        reviewing: REVIEWING
        approved: APPROVED
        rejected: REJECTED
  sub-pipelines:
    main:
      steps:
        - coding-pair
  entry-points:
    default: main.coding-pair
`
	_, err := LoadFromBytes([]byte(yaml))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestLoad_CleanState_Parses(t *testing.T) {
	yaml := `
pipeline:
  roles:
    analyst:
      type: doer
      display-name: "Analyst"
    reviewer:
      type: reviewer
      display-name: "Reviewer"
  role-pairs:
    integration-pair:
      doer: analyst
      reviewer: reviewer
      states:
        initial: DRAFT_INTEGRATION_ANALYSIS
        executing: ANALYZING_INTEGRATION
        submitted: INTEGRATION_ANALYSIS_TO_REVIEW
        reviewing: REVIEWING_INTEGRATION_ANALYSIS
        approved: INTEGRATION_ANALYSIS_APPROVED
        rejected: INTEGRATION_ANALYSIS_REJECTED
        clean: INTEGRATION_ANALYSIS_CLEAN
  sub-pipelines:
    integration:
      steps: [integration-pair]
      transitions: []
  entry-points: {}
`
	cfg := writeTemp(t, yaml)
	config, err := Load(cfg)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	rp := config.Pipeline.RolePairs["integration-pair"]
	if rp.States.Clean != "INTEGRATION_ANALYSIS_CLEAN" {
		t.Errorf("Clean = %q, want %q", rp.States.Clean, "INTEGRATION_ANALYSIS_CLEAN")
	}
}

func TestLoad_CleanState_DuplicateAcrossRolePairs(t *testing.T) {
	yaml := `
pipeline:
  roles:
    a:
      type: doer
      display-name: "A"
    b:
      type: reviewer
      display-name: "B"
  role-pairs:
    pair-a:
      doer: a
      reviewer: b
      states:
        initial: DRAFT_A
        executing: EXEC_A
        submitted: SUB_A
        reviewing: REV_A
        approved: APP_A
        rejected: REJ_A
        clean: SHARED_CLEAN
    pair-b:
      doer: a
      reviewer: b
      states:
        initial: DRAFT_B
        executing: EXEC_B
        submitted: SUB_B
        reviewing: REV_B
        approved: APP_B
        rejected: REJ_B
        clean: SHARED_CLEAN
  sub-pipelines:
    sp1:
      steps: [pair-a]
      transitions: []
    sp2:
      steps: [pair-b]
      transitions: []
  entry-points: {}
`
	cfg := writeTemp(t, yaml)
	_, err := Load(cfg)
	if err == nil {
		t.Fatal("expected error for duplicate clean state name")
	}
	assertContains(t, err.Error(), "duplicate state name")
	assertContains(t, err.Error(), "SHARED_CLEAN")
}

func TestLoad_CleanState_BackwardCompat(t *testing.T) {
	// Pipeline YAML without clean field should still parse.
	cfg, err := Load("testdata/valid-coding-subpipeline.yaml")
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	// Existing role-pairs should have empty Clean.
	for name, rp := range cfg.Pipeline.RolePairs {
		if rp.States.Clean != "" {
			t.Errorf("role-pair %q: Clean = %q, want empty", name, rp.States.Clean)
		}
	}
}

func TestLoad_DecompositionRootAbsentBackwardCompat(t *testing.T) {
	cfg, err := Load("testdata/valid-coding-subpipeline.yaml")
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	for name, rp := range cfg.Pipeline.RolePairs {
		if rp.DecompositionRoot {
			t.Errorf("role-pair %q: DecompositionRoot = true, want false", name)
		}
	}
}

func TestLoad_DecompositionRootValidTopology(t *testing.T) {
	yaml := decompositionRootYAML("root-pair.approved", "auto", "per-subtask", "")
	cfg, err := LoadFromBytes([]byte(yaml))
	if err != nil {
		t.Fatalf("LoadFromBytes failed: %v", err)
	}
	if !cfg.Pipeline.RolePairs["root-pair"].DecompositionRoot {
		t.Fatal("root-pair DecompositionRoot = false, want true")
	}
	if cfg.Pipeline.RolePairs["root-pair"].DecompositionOutputRef != "plan_ref" {
		t.Fatalf("root-pair DecompositionOutputRef = %q, want plan_ref", cfg.Pipeline.RolePairs["root-pair"].DecompositionOutputRef)
	}
}

func TestLoad_DecompositionRootRejectsInvalidTopology(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want string
	}{
		{
			name: "zero outgoing decomposition transition",
			yaml: decompositionRootYAML("", "", "", ""),
			want: "exactly one outgoing decomposition transition",
		},
		{
			name: "missing output ref",
			yaml: strings.ReplaceAll(decompositionRootYAML("root-pair.approved", "auto", "per-subtask", ""), "      decomposition-output-ref: plan_ref\n", ""),
			want: "decomposition-output-ref must be one of",
		},
		{
			name: "invalid output ref",
			yaml: strings.ReplaceAll(decompositionRootYAML("root-pair.approved", "auto", "per-subtask", ""), "decomposition-output-ref: plan_ref", "decomposition-output-ref: bad_ref"),
			want: "decomposition-output-ref must be one of",
		},
		{
			name: "output ref without root marker",
			yaml: strings.ReplaceAll(decompositionRootYAML("root-pair.approved", "auto", "per-subtask", ""), "      decomposition-root: true\n", ""),
			want: "decomposition-output-ref requires decomposition-root",
		},
		{
			name: "multiple outgoing decomposition transitions",
			yaml: decompositionRootYAML("root-pair.approved", "auto", "per-subtask", `
        - name: root-to-extra
          from: root-pair.approved
          to: extra-pair.initial
          trigger: auto
          cardinality: per-subtask`),
			want: "exactly one outgoing decomposition transition",
		},
		{
			name: "non-auto trigger",
			yaml: decompositionRootYAML("root-pair.approved", "manual", "per-subtask", ""),
			want: "trigger must be auto",
		},
		{
			name: "non-per-subtask cardinality",
			yaml: decompositionRootYAML("root-pair.approved", "auto", "one-to-one", ""),
			want: "cardinality must be per-subtask",
		},
		{
			name: "cross-subpipeline target",
			yaml: decompositionRootCrossSubPipelineYAML(),
			want: "same sub-pipeline",
		},
		{
			name: "non-approved source phase",
			yaml: decompositionRootYAML("root-pair.submitted", "auto", "per-subtask", ""),
			want: "from phase must be approved",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := LoadFromBytes([]byte(tt.yaml))
			if err == nil {
				t.Fatal("expected validation error")
			}
			assertContains(t, err.Error(), "decomposition-root")
			assertContains(t, err.Error(), tt.want)
		})
	}
}

func TestValidPhases_IncludesClean(t *testing.T) {
	if !validPhases["clean"] {
		t.Error("validPhases[\"clean\"] is false, want true")
	}
}

func TestCleanStateRejectedWithQuorumGt1(t *testing.T) {
	yaml := `
pipeline:
  roles:
    analyst:
      type: doer
      display-name: "Analyst"
    reviewer:
      type: reviewer
      display-name: "Reviewer"
  role-pairs:
    test-pair:
      doer: analyst
      reviewer: reviewer
      review-policy:
        quorum: 2
      states:
        initial: DRAFT
        executing: EXECUTING
        submitted: SUBMITTED
        reviewing: REVIEWING
        approved: APPROVED
        rejected: REJECTED
        partially-approved: PARTIALLY_APPROVED
        reviewing-2: REVIEWING_2
        clean: CLEAN_STATE
  sub-pipelines:
    main:
      steps: [test-pair]
      transitions: []
  entry-points: {}
`
	cfg := writeTemp(t, yaml)
	_, err := Load(cfg)
	if err == nil {
		t.Fatal("expected error for clean + quorum > 1")
	}
	assertContains(t, err.Error(), "clean state is not supported with quorum > 1")
}

func TestQuorumStatesRequiredForBaseQuorum(t *testing.T) {
	// Base quorum 2, missing quorum states → rejected.
	yaml := `
pipeline:
  roles:
    coder:
      type: doer
      display-name: "Coder"
    reviewer:
      type: reviewer
      display-name: "Reviewer"
  role-pairs:
    coding-pair:
      doer: coder
      reviewer: reviewer
      review-policy:
        quorum: 2
      states:
        initial: DRAFT
        executing: EXECUTING
        submitted: SUBMITTED
        reviewing: REVIEWING
        approved: APPROVED
        rejected: REJECTED
  sub-pipelines:
    main:
      steps:
        - coding-pair
  entry-points:
    default: main.coding-pair
`
	_, err := LoadFromBytes([]byte(yaml))
	if err == nil {
		t.Fatal("expected validation error for missing quorum states when base quorum > 1")
	}
	if !strings.Contains(err.Error(), "quorum states") {
		t.Errorf("error = %q, want substring 'quorum states'", err.Error())
	}
}

func assertTransitions(t *testing.T, tm map[models.TaskStatus][]models.TaskStatus, from string, wantStrs []string) {
	t.Helper()
	got := tm[models.TaskStatus(from)]
	want := make([]models.TaskStatus, len(wantStrs))
	for i, s := range wantStrs {
		want[i] = models.TaskStatus(s)
	}
	slices.Sort(got)
	slices.Sort(want)
	if len(got) != len(want) {
		t.Errorf("transitions from %s: got %v, want %v", from, got, want)
		return
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("transitions from %s: got %v, want %v", from, got, want)
			return
		}
	}
}

func TestValidate_ManyToOneCardinality(t *testing.T) {
	// Minimal two-sub-pipeline config for a pipeline-transition with many-to-one.
	validYAML := `
pipeline:
  roles:
    a:
      type: doer
      display-name: "A"
    b:
      type: reviewer
      display-name: "B"
  role-pairs:
    pair-a:
      doer: a
      reviewer: b
      states:
        initial: S1
        executing: S2
        submitted: S3
        reviewing: S4
        approved: S5
        rejected: S6
    pair-b:
      doer: a
      reviewer: b
      states:
        initial: T1
        executing: T2
        submitted: T3
        reviewing: T4
        approved: T5
        rejected: T6
  sub-pipelines:
    sp1:
      steps: [pair-a]
      transitions: []
    sp2:
      steps: [pair-b]
      transitions: []
  pipeline-transitions:
    - name: fan-in
      from: sp1.pair-a.approved
      to: sp2.pair-b.initial
      trigger: manual
      cardinality: many-to-one
  entry-points: {}
`

	t.Run("many-to-one accepted", func(t *testing.T) {
		_, err := LoadFromBytes([]byte(validYAML))
		if err != nil {
			t.Fatalf("expected many-to-one to be accepted, got error: %v", err)
		}
	})

	t.Run("bogus cardinality rejected", func(t *testing.T) {
		bogusYAML := strings.Replace(validYAML, "cardinality: many-to-one", "cardinality: bogus", 1)
		_, err := LoadFromBytes([]byte(bogusYAML))
		if err == nil {
			t.Fatal("expected error for bogus cardinality")
		}
		assertContains(t, err.Error(), "cardinality")
		assertContains(t, err.Error(), "bogus")
	})
}

func TestTaskSlugOrName(t *testing.T) {
	t.Run("returns slug when set", func(t *testing.T) {
		td := TransitionDef{Name: "us-to-coding", TaskSlug: "architecture"}
		if got := td.TaskSlugOrName(); got != "architecture" {
			t.Errorf("TaskSlugOrName() = %q, want %q", got, "architecture")
		}
	})
	t.Run("falls back to name when slug empty", func(t *testing.T) {
		td := TransitionDef{Name: "us-to-coding"}
		if got := td.TaskSlugOrName(); got != "us-to-coding" {
			t.Errorf("TaskSlugOrName() = %q, want %q", got, "us-to-coding")
		}
	})
}

func TestRolePairTaskSlugOrName(t *testing.T) {
	t.Run("returns slug when set", func(t *testing.T) {
		rp := RolePairDef{TaskSlug: "cp"}
		if got := rp.TaskSlugOrName("code-planning-pair"); got != "cp" {
			t.Errorf("TaskSlugOrName() = %q, want %q", got, "cp")
		}
	})
	t.Run("falls back to role-pair name without suffix", func(t *testing.T) {
		rp := RolePairDef{}
		if got := rp.TaskSlugOrName("code-planning-pair"); got != "code-planning" {
			t.Errorf("TaskSlugOrName() = %q, want %q", got, "code-planning")
		}
	})
}

func TestValidate_InvalidRolePairTaskSlug(t *testing.T) {
	cfg := loadTestConfig(t)
	rp := cfg.Pipeline.RolePairs["coding-pair"]
	rp.TaskSlug = "BAD SLUG"
	cfg.Pipeline.RolePairs["coding-pair"] = rp

	err := validate(cfg)
	if err == nil {
		t.Fatal("expected error for invalid role-pair task-slug")
	}
	assertContains(t, err.Error(), `role-pair "coding-pair"`)
	assertContains(t, err.Error(), "task-slug")
	assertContains(t, err.Error(), "kebab-case")
}

func TestLoad_InvalidTaskSlug(t *testing.T) {
	yamlContent := `
pipeline:
  roles:
    a:
      type: doer
      display-name: "A"
    b:
      type: reviewer
      display-name: "B"
  role-pairs:
    pair-a:
      doer: a
      reviewer: b
      states:
        initial: DRAFT_A
        executing: WORKING_A
        submitted: SUBMITTED_A
        reviewing: REVIEWING_A
        approved: APPROVED_A
        rejected: REJECTED_A
    pair-b:
      doer: a
      reviewer: b
      states:
        initial: DRAFT_B
        executing: WORKING_B
        submitted: SUBMITTED_B
        reviewing: REVIEWING_B
        approved: APPROVED_B
        rejected: REJECTED_B
  sub-pipelines:
    sp:
      steps: [pair-a, pair-b]
      transitions:
        - name: a-to-b
          task-slug: "BAD SLUG"
          from: pair-a.approved
          to: pair-b.initial
          trigger: manual
          cardinality: per-subtask
  entry-points:
    default: sp.pair-a
`
	_, err := LoadFromBytes([]byte(yamlContent))
	if err == nil {
		t.Fatal("expected error for invalid task-slug")
	}
	assertContains(t, err.Error(), "task-slug")
	assertContains(t, err.Error(), "kebab-case")
}
