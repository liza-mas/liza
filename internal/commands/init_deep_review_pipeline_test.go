package commands

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/jsonout"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/pipeline"
	"github.com/liza-mas/liza/internal/testhelpers"
	"gopkg.in/yaml.v3"
)

// preDeepReviewPipelineYAML is this release's pipeline without the Deep Review
// roles, pair, step and repair transition: the shape of a global pipeline.yaml
// installed before Deep Review existed (DEV-1238).
func preDeepReviewPipelineYAML(t *testing.T) string {
	t.Helper()
	return releasePipelineWithout(t, "deep-review-pair")
}

// releasePipelineWithout is this release's pipeline without the named
// integration role-pairs, their steps and the transitions from them.
func releasePipelineWithout(t *testing.T, rolePairs ...string) string {
	t.Helper()
	return releasePipeline(t, func(cfg *pipeline.PipelineConfig) { removeRolePairs(cfg, rolePairs...) })
}

// releasePipeline is this release's pipeline after edit, still a valid pipeline.
func releasePipeline(t *testing.T, edit func(*pipeline.PipelineConfig)) string {
	t.Helper()
	cfg, err := pipeline.LoadEmbeddedReference()
	if err != nil {
		t.Fatal(err)
	}
	edit(cfg)
	data, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pipeline.LoadFromBytes(data); err != nil {
		t.Fatalf("edited release pipeline must stay a valid pipeline: %v", err)
	}
	return string(data)
}

func removeRolePairs(cfg *pipeline.PipelineConfig, rolePairs ...string) {
	integration := cfg.Pipeline.SubPipelines["integration-subpipeline"]
	var removedRoles []string
	for _, rolePair := range rolePairs {
		removedRoles = append(removedRoles, cfg.Pipeline.RolePairs[rolePair].Doer, cfg.Pipeline.RolePairs[rolePair].Reviewer)
		delete(cfg.Pipeline.RolePairs, rolePair)
		integration.Steps = slices.DeleteFunc(integration.Steps, func(step string) bool { return step == rolePair })
		integration.Transitions = slices.DeleteFunc(integration.Transitions, func(transition pipeline.TransitionDef) bool {
			return strings.HasPrefix(transition.From, rolePair+".")
		})
	}
	for _, role := range removedRoles {
		if !slices.ContainsFunc(slices.Collect(maps.Values(cfg.Pipeline.RolePairs)), func(pair pipeline.RolePairDef) bool {
			return pair.Doer == role || pair.Reviewer == role
		}) {
			delete(cfg.Pipeline.Roles, role)
		}
	}
	cfg.Pipeline.SubPipelines["integration-subpipeline"] = integration
}

func initPreDeepReviewProject(t *testing.T) (projectDir, fakeHome string) {
	t.Helper()
	projectDir = setupGitRepo(t)
	t.Cleanup(func() { _ = os.RemoveAll(projectDir) })
	fakeHome = setupGlobalLiza(t)
	t.Chdir(projectDir)
	testhelpers.CreateCommittedSpecFile(t, projectDir, "vision.md", "# Vision\n")
	return projectDir, fakeHome
}

func TestInitRefusesPipelineWithoutDeepReviewWhenDeepReviewIsOn(t *testing.T) {
	projectDir, fakeHome := initPreDeepReviewProject(t)
	globalPipeline := filepath.Join(fakeHome, paths.GlobalDirName(), "pipeline.yaml")
	if err := os.WriteFile(globalPipeline, []byte(preDeepReviewPipelineYAML(t)), 0o644); err != nil {
		t.Fatal(err)
	}

	err := InitCommandWithConfig(InitParams{
		Description: "Implementation goal",
		SpecRef:     "specs/vision.md",
		ConfigPath:  globalPipeline,
	})
	if err == nil {
		t.Fatal("init froze a pipeline that cannot run Deep Review while Deep Review is on")
	}
	for _, want := range []string{globalPipeline, "deep-review-pair", "deep_review_pipeline_upgrade_required", brand.Command("setup", "--force") + " to install this release's pipeline there", "--deep-review=false"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("init error does not name %q:\n%s", want, err)
		}
	}
	if _, statErr := os.Stat(filepath.Join(projectDir, paths.ProjectDirName(), "pipeline.yaml")); !os.IsNotExist(statErr) {
		t.Errorf("refused init still froze a pipeline (stat error %v)", statErr)
	}
}

// paths.UserHomeDir honors a relative HOME: the global pipeline must still be
// recognised, so the refusal sends the person to setup --force.
func TestInitRefusalForGlobalPipelineUnderRelativeHomeGivesSetupForce(t *testing.T) {
	projectDir, fakeHome := initPreDeepReviewProject(t)
	globalPipeline := filepath.Join(fakeHome, paths.GlobalDirName(), "pipeline.yaml")
	if err := os.WriteFile(globalPipeline, []byte(preDeepReviewPipelineYAML(t)), 0o644); err != nil {
		t.Fatal(err)
	}
	relativeHome, err := filepath.Rel(projectDir, fakeHome)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", relativeHome)

	err = InitCommandWithConfig(InitParams{
		Description: "Implementation goal", SpecRef: "specs/vision.md",
		ConfigPath: filepath.Join(relativeHome, paths.GlobalDirName(), "pipeline.yaml"),
	})
	if err == nil || !strings.Contains(err.Error(), brand.Command("setup", "--force")+" to install this release's pipeline there") {
		t.Fatalf("init with the global pipeline under a relative HOME: error = %v, want the setup --force fix", err)
	}
}

func TestInitRefusalForCustomPipelineGivesTheManualFix(t *testing.T) {
	projectDir, _ := initPreDeepReviewProject(t)
	customPipeline := writePipelineConfig(t, projectDir, preDeepReviewPipelineYAML(t))

	err := InitCommandWithConfig(InitParams{
		Description: "Implementation goal",
		SpecRef:     "specs/vision.md",
		ConfigPath:  customPipeline,
	})
	if err == nil {
		t.Fatal("init froze a custom pipeline that cannot run Deep Review while Deep Review is on")
	}
	for _, want := range []string{customPipeline, "deep-review-to-fix", "--deep-review=false"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("init error does not name %q:\n%s", want, err)
		}
	}
	// setup --force replaces only the global pipeline, never a custom --config.
	if strings.Contains(err.Error(), brand.Command("setup", "--force")) {
		t.Errorf("init error tells setup --force to fix a custom pipeline it never touches:\n%s", err)
	}
}

func TestInitAcceptsPipelineWithoutDeepReviewWhenDeepReviewIsOff(t *testing.T) {
	projectDir, _ := initPreDeepReviewProject(t)
	configPath := writePipelineConfig(t, projectDir, preDeepReviewPipelineYAML(t))

	if err := InitCommandWithConfig(InitParams{
		Description:       "Implementation goal",
		SpecRef:           "specs/vision.md",
		ConfigPath:        configPath,
		DisableDeepReview: true,
	}); err != nil {
		t.Fatalf("init with --deep-review=false refused a pipeline without Deep Review: %v", err)
	}
}

// A pipeline from before sliced analysis still has the global integration-pair:
// a single-scope goal passes global analysis and then needs Deep Review.
func TestInitRefusesPipelineBeforeSlicedAnalysisWithoutDeepReview(t *testing.T) {
	projectDir, _ := initPreDeepReviewProject(t)
	configPath := writePipelineConfig(t, projectDir, releasePipelineWithout(t, "deep-review-pair", "slice-integration-pair"))

	err := InitCommandWithConfig(InitParams{
		Description: "Implementation goal",
		SpecRef:     "specs/vision.md",
		ConfigPath:  configPath,
	})
	if err == nil || !strings.Contains(err.Error(), "deep_review_pipeline_upgrade_required") {
		t.Fatalf("init froze a pipeline whose single-scope goals would stop at Deep Review: %v", err)
	}
}

// --no-follow-up stops the goal at its entry sub-pipeline, but global
// integration analysis still runs and sends its findings to coding repairs,
// which then need Deep Review.
func TestInitRefusesArchitectureOnlyGoalWithoutDeepReview(t *testing.T) {
	projectDir, _ := initPreDeepReviewProject(t)
	configPath := writePipelineConfig(t, projectDir, preDeepReviewPipelineYAML(t))

	err := InitCommandWithConfig(InitParams{
		Description: "Architecture goal", SpecRef: "specs/vision.md", ConfigPath: configPath,
		EntryPoint: "functional-spec", NoFollowUp: true,
	})
	if err == nil || !strings.Contains(err.Error(), "deep_review_pipeline_upgrade_required") {
		t.Fatalf("init froze a pipeline whose integration repairs would stop at Deep Review: %v", err)
	}
}

// Without the global integration-pair a run never gets the clean global
// analysis Deep Review follows, so such a pipeline is not refused.
func TestInitAcceptsPipelineWithoutGlobalIntegration(t *testing.T) {
	projectDir, _ := initPreDeepReviewProject(t)
	configPath := writePipelineConfig(t, projectDir, validPipelineYAML)

	if err := InitCommandWithConfig(InitParams{
		Description: "Implementation goal", SpecRef: "specs/vision.md", ConfigPath: configPath,
	}); err != nil {
		t.Fatalf("init refused a pipeline without global integration: %v", err)
	}
}

// The runtime turns Deep Review on only for a task of coding-pair, so a
// pipeline that keeps global integration but codes under another pair name
// never stops at deep_review_pipeline_upgrade_required and is not refused.
func TestInitAcceptsPipelineWithoutCodingPair(t *testing.T) {
	projectDir, _ := initPreDeepReviewProject(t)
	configPath := writePipelineConfig(t, projectDir, releasePipeline(t, func(cfg *pipeline.PipelineConfig) {
		removeRolePairs(cfg, "deep-review-pair")
		renameRolePair(cfg, "coding-pair", "implementation-pair")
	}))

	if err := InitCommandWithConfig(InitParams{
		Description: "Implementation goal", SpecRef: "specs/vision.md", ConfigPath: configPath,
	}); err != nil {
		t.Fatalf("init refused a pipeline without coding-pair: %v", err)
	}
}

// renameRolePair renames a role-pair, its steps and the transition ends that
// name it.
func renameRolePair(cfg *pipeline.PipelineConfig, from, to string) {
	cfg.Pipeline.RolePairs[to] = cfg.Pipeline.RolePairs[from]
	delete(cfg.Pipeline.RolePairs, from)
	// Ends are pair.state in a sub-pipeline and sub-pipeline.pair.state
	// between sub-pipelines.
	renameEnd := func(end string) string {
		parts := strings.Split(end, ".")
		for i := range parts[:len(parts)-1] {
			if parts[i] == from {
				parts[i] = to
			}
		}
		return strings.Join(parts, ".")
	}
	rename := func(transitions []pipeline.TransitionDef) {
		for i := range transitions {
			transitions[i].From = renameEnd(transitions[i].From)
			transitions[i].To = renameEnd(transitions[i].To)
		}
	}
	for name, sub := range cfg.Pipeline.SubPipelines {
		for i, step := range sub.Steps {
			if step == from {
				sub.Steps[i] = to
			}
		}
		rename(sub.Transitions)
		cfg.Pipeline.SubPipelines[name] = sub
	}
	rename(cfg.Pipeline.PipelineTransitions)
}

// A pair without its repair transition cannot send Deep Review findings to
// coding: the runtime treats it as no Deep Review at all.
func TestInitRefusesDeepReviewPairWithoutRepairTransition(t *testing.T) {
	projectDir, _ := initPreDeepReviewProject(t)
	configPath := writePipelineConfig(t, projectDir, releasePipeline(t, func(cfg *pipeline.PipelineConfig) {
		integration := cfg.Pipeline.SubPipelines["integration-subpipeline"]
		integration.Transitions = slices.DeleteFunc(integration.Transitions, func(transition pipeline.TransitionDef) bool {
			return transition.Name == "deep-review-to-fix"
		})
		cfg.Pipeline.SubPipelines["integration-subpipeline"] = integration
	}))

	err := InitCommandWithConfig(InitParams{Description: "Implementation goal", SpecRef: "specs/vision.md", ConfigPath: configPath})
	if err == nil || !strings.Contains(err.Error(), "deep_review_pipeline_upgrade_required") {
		t.Fatalf("init froze a Deep Review pair that cannot repair its findings: %v", err)
	}
}

// A custom pipeline hard-linked to the global file keeps its stale content
// after setup --force replaces the global entry, so it gets the manual fix.
func TestInitRefusalForHardLinkedCustomPipelineGivesTheManualFix(t *testing.T) {
	projectDir, fakeHome := initPreDeepReviewProject(t)
	globalPipeline := filepath.Join(fakeHome, paths.GlobalDirName(), "pipeline.yaml")
	if err := os.WriteFile(globalPipeline, []byte(preDeepReviewPipelineYAML(t)), 0o644); err != nil {
		t.Fatal(err)
	}
	customPipeline := filepath.Join(projectDir, "custom-pipeline.yaml")
	if err := os.Link(globalPipeline, customPipeline); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}

	err := InitCommandWithConfig(InitParams{Description: "Implementation goal", SpecRef: "specs/vision.md", ConfigPath: customPipeline})
	if err == nil || strings.Contains(err.Error(), brand.Command("setup", "--force")) || !strings.Contains(err.Error(), "deep-review-to-fix") {
		t.Fatalf("init error for a hard-linked custom pipeline must give the manual fix, not setup --force: %v", err)
	}
}

// The global pipeline gets the setup --force fix even when a custom pipeline is
// hard-linked to it: setup replaces the global entry and leaves the custom file.
func TestInitRefusalForHardLinkedGlobalPipelineGivesASafeSetupForce(t *testing.T) {
	_, fakeHome := initPreDeepReviewProject(t)
	globalDir := filepath.Join(fakeHome, paths.GlobalDirName())
	globalPipeline := filepath.Join(globalDir, "pipeline.yaml")
	stale := preDeepReviewPipelineYAML(t)
	if err := os.WriteFile(globalPipeline, []byte(stale), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(globalPipeline, 0o600); err != nil { // the file may exist with another mode
		t.Fatal(err)
	}
	before, err := os.Stat(globalPipeline)
	if err != nil {
		t.Fatal(err)
	}
	customPipeline := filepath.Join(fakeHome, "custom-pipeline.yaml")
	if err := os.Link(globalPipeline, customPipeline); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	params := InitParams{Description: "Implementation goal", SpecRef: "specs/vision.md", ConfigPath: globalPipeline}

	err = InitCommandWithConfig(params)
	if err == nil || !strings.Contains(err.Error(), brand.Command("setup", "--force")+" to install this release's pipeline there") {
		t.Fatalf("init error for the global pipeline = %v, want the setup --force fix", err)
	}
	if err := SetupCommand(SetupParams{TargetDir: globalDir, HomeDir: fakeHome, Force: true, AutoConfirm: true}); err != nil {
		t.Fatal(err)
	}
	if kept, err := os.ReadFile(customPipeline); err != nil || string(kept) != stale {
		t.Errorf("setup --force changed the custom pipeline hard-linked to the global one (read error %v)", err)
	}
	if info, err := os.Stat(globalPipeline); err != nil || info.Mode() != before.Mode() {
		t.Errorf("setup --force changed the global pipeline's mode: %v, %v, want %v", info, err, before.Mode())
	}
	if err := InitCommandWithConfig(params); err != nil {
		t.Errorf("init after the advised setup --force: %v", err)
	}
}

// setup --force writes through a symlinked global pipeline, over a file the
// person keeps elsewhere, so init must not send the person there.
func TestInitRefusalForSymlinkedGlobalPipelineGivesTheManualFix(t *testing.T) {
	testhelpers.RequireSymlinkCapability(t)
	projectDir, fakeHome := initPreDeepReviewProject(t)
	target := writePipelineConfig(t, projectDir, preDeepReviewPipelineYAML(t))
	globalPipeline := filepath.Join(fakeHome, paths.GlobalDirName(), "pipeline.yaml")
	if err := os.Remove(globalPipeline); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Symlink(target, globalPipeline); err != nil {
		t.Fatal(err)
	}

	err := InitCommandWithConfig(InitParams{Description: "Implementation goal", SpecRef: "specs/vision.md", ConfigPath: globalPipeline})
	if err == nil || strings.Contains(err.Error(), brand.Command("setup", "--force")) || !strings.Contains(err.Error(), "deep-review-to-fix") {
		t.Fatalf("init error for a symlinked global pipeline must give the manual fix, not setup --force: %v", err)
	}
}

// The orchestrator can commission a coding-pair task directly with add-task,
// whatever the entry point, --no-follow-up or transition paths, and the runtime
// counts every coding task toward Deep Review. A pipeline with coding-pair and
// the global integration-pair but no transition leading to coding from the
// goal's start is still refused.
func TestInitRefusesDirectlyCommissionedCodingWithoutDeepReview(t *testing.T) {
	projectDir, _ := initPreDeepReviewProject(t)
	configPath := writePipelineConfig(t, projectDir, releasePipeline(t, func(cfg *pipeline.PipelineConfig) {
		removeRolePairs(cfg, "deep-review-pair")
		integration := cfg.Pipeline.SubPipelines["integration-subpipeline"]
		integration.Transitions = slices.DeleteFunc(integration.Transitions, func(transition pipeline.TransitionDef) bool {
			return transition.Name == "integration-to-fix"
		})
		cfg.Pipeline.SubPipelines["integration-subpipeline"] = integration
	}))

	err := InitCommandWithConfig(InitParams{
		Description: "Architecture goal", SpecRef: "specs/vision.md", ConfigPath: configPath,
		EntryPoint: "functional-spec", NoFollowUp: true,
	})
	if err == nil || !strings.Contains(err.Error(), "deep_review_pipeline_upgrade_required") {
		t.Fatalf("init froze a pipeline whose directly added coding tasks would stop at Deep Review: %v", err)
	}
}

// The exemption for a pipeline without global integration holds before any
// sliced-integration resolution: a topology the resolver cannot settle (two
// decomposition roots for code-planning-pair) is not refused by this guard.
func TestInitAcceptsPipelineWithoutGlobalIntegrationBeforeResolvingSlicedAnalysis(t *testing.T) {
	projectDir, _ := initPreDeepReviewProject(t)
	configPath := writePipelineConfig(t, projectDir, releasePipeline(t, func(cfg *pipeline.PipelineConfig) {
		removeRolePairs(cfg, "deep-review-pair", "integration-pair", "slice-integration-pair")
		addAlternatePlanningRoot(cfg)
	}))
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg, err := pipeline.LoadFromBytes(data); err != nil {
		t.Fatal(err)
	} else if _, err := pipeline.NewResolver(cfg).SlicedIntegrationCapability(); err == nil {
		t.Fatal("fixture must be a topology the sliced-integration resolver refuses")
	}

	if err := InitCommandWithConfig(InitParams{
		Description: "Implementation goal", SpecRef: "specs/vision.md", ConfigPath: configPath,
	}); err != nil {
		t.Fatalf("Deep Review guard refused a pipeline without global integration on an unrelated resolver error: %v", err)
	}
}

// A launcher runs init --json: when the guard's resolver refuses a pipeline
// that keeps both pairs, the envelope must carry the resolver's error, not
// "internal error".
func TestInitJSONCarriesTheResolverRefusal(t *testing.T) {
	projectDir, _ := initPreDeepReviewProject(t)
	configPath := writePipelineConfig(t, projectDir, releasePipeline(t, addAlternatePlanningRoot))
	cfg, err := pipeline.LoadFromBytes([]byte(releasePipeline(t, addAlternatePlanningRoot)))
	if err != nil {
		t.Fatal(err)
	}
	_, resolverErr := pipeline.NewResolver(cfg).SlicedIntegrationCapability()
	if resolverErr == nil {
		t.Fatal("fixture must be a topology the sliced-integration resolver refuses")
	}

	err = InitCommandWithConfig(InitParams{
		Description: "Implementation goal", SpecRef: "specs/vision.md", ConfigPath: configPath,
	})
	if err == nil {
		t.Fatal("init froze a pipeline the sliced-integration resolver refuses")
	}
	code, message := jsonout.ClassifyError(err)
	if code != "pipeline_config" {
		t.Errorf("--json error.code = %q, want pipeline_config", code)
	}
	if !strings.Contains(message, resolverErr.Error()) || !strings.Contains(message, filepath.Base(configPath)) {
		t.Errorf("--json error.message = %q, want the pipeline path and %q", message, resolverErr.Error())
	}
}

// addAlternatePlanningRoot adds a second decomposition root to coding: valid
// YAML that the sliced-integration resolver refuses.
func addAlternatePlanningRoot(cfg *pipeline.PipelineConfig) {
	alternateRoot := cfg.Pipeline.RolePairs["code-planning-main-pair"]
	alternateRoot.States = pipeline.RolePairStates{
		Initial: "DRAFT_ALTERNATE_PLANNING_ROOT", Executing: "ALTERNATE_PLANNING_ROOT",
		Submitted: "ALTERNATE_PLANNING_ROOT_TO_REVIEW", Reviewing: "REVIEWING_ALTERNATE_PLANNING_ROOT",
		Approved: "ALTERNATE_PLANNING_ROOT_APPROVED", Rejected: "ALTERNATE_PLANNING_ROOT_REJECTED",
		PartiallyApproved: "ALTERNATE_PLANNING_ROOT_PARTIALLY_APPROVED", Reviewing2: "REVIEWING_ALTERNATE_PLANNING_ROOT_2",
	}
	cfg.Pipeline.RolePairs["alternate-planning-root-pair"] = alternateRoot
	coding := cfg.Pipeline.SubPipelines["coding-subpipeline"]
	coding.Steps = append(coding.Steps, "alternate-planning-root-pair")
	coding.Transitions = append(coding.Transitions, pipeline.TransitionDef{
		Name: "alternate-root-to-code-planning", From: "alternate-planning-root-pair.approved", To: "code-planning-pair.initial",
		Trigger: "auto", Cardinality: "per-subtask",
	})
	cfg.Pipeline.SubPipelines["coding-subpipeline"] = coding
}

// The runtime also needs the pair's roles and clean state: a pair and
// transition with no clean state is refused, and the error says what to add.
func TestInitRefusesDeepReviewPairWithoutCleanState(t *testing.T) {
	projectDir, _ := initPreDeepReviewProject(t)
	configPath := writePipelineConfig(t, projectDir, releasePipeline(t, func(cfg *pipeline.PipelineConfig) {
		deep := cfg.Pipeline.RolePairs["deep-review-pair"]
		deep.States.Clean = ""
		cfg.Pipeline.RolePairs["deep-review-pair"] = deep
	}))

	err := InitCommandWithConfig(InitParams{Description: "Implementation goal", SpecRef: "specs/vision.md", ConfigPath: configPath})
	if err == nil {
		t.Fatal("init froze a Deep Review pair without a clean state")
	}
	for _, want := range []string{"missing or incomplete", "clean state", "deep_review_pipeline_upgrade_required"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("init error does not name %q:\n%s", want, err)
		}
	}
}
