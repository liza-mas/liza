package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/pipeline"
	"github.com/liza-mas/liza/internal/testhelpers"
	"gopkg.in/yaml.v3"
)

// The reported case (DEV-1238): no --config, so init reads the default
// global pipeline.yaml, installed before Deep Review; Deep Review is on by
// default. init must refuse it and send the person to setup --force.
func TestInitDispatch_RefusesStaleGlobalPipelineByDefault(t *testing.T) {
	projectRoot := setupStaleGlobalPipelineInit(t)

	err := executeRootCommand(t, projectRoot, "init", "--spec", "specs/vision.md",
		"--default-doer-cli", "claude", "--default-reviewer-cli", "codex", "Implementation goal")
	if err == nil || !strings.Contains(err.Error(), brand.Command("setup", "--force")+" to install this release's pipeline there") {
		t.Fatalf("init with the stale default pipeline: error = %v, want the setup --force fix", err)
	}
	if _, statErr := os.Stat(filepath.Join(projectRoot, paths.ProjectDirName(), "pipeline.yaml")); !os.IsNotExist(statErr) {
		t.Fatalf("refused init still froze a pipeline (stat error %v)", statErr)
	}
}

// A launcher runs init --json and shows the envelope's error.message: the
// refusal must reach it whole, not as "internal error".
func TestInitDispatch_JSONCarriesTheDeepReviewRefusal(t *testing.T) {
	projectRoot := setupStaleGlobalPipelineInit(t)

	stdout, err := executeRootCommandCapture(t, projectRoot, "init", "--json", "--spec", "specs/vision.md",
		"--default-doer-cli", "claude", "--default-reviewer-cli", "codex", "Implementation goal")
	if err == nil {
		t.Fatal("init --json froze the stale default pipeline")
	}
	envErr, _ := parseEnvelope(t, stdout)["error"].(map[string]any)
	if envErr["code"] != "pipeline_config" {
		t.Errorf("error.code = %v, want pipeline_config", envErr["code"])
	}
	message, _ := envErr["message"].(string)
	if !strings.Contains(message, brand.Command("setup", "--force")+" to install this release's pipeline there") ||
		!strings.Contains(message, "--deep-review=false") {
		t.Errorf("error.message does not carry the fix:\n%s", message)
	}
}

// setupStaleGlobalPipelineInit prepares a project and a global pipeline.yaml
// installed before Deep Review, set as the --config default.
func setupStaleGlobalPipelineInit(t *testing.T) string {
	t.Helper()
	projectRoot := t.TempDir()
	testhelpers.SetupTestGitRepo(t, projectRoot)
	home := testhelpers.SetupGlobalLiza(t)
	testhelpers.CreateCommittedSpecFile(t, projectRoot, "vision.md", "# Vision\n")
	testhelpers.CreateCommittedPreCommitConfig(t, projectRoot)
	testhelpers.MustGit(t, projectRoot, "branch", "-f", "integration", "HEAD")

	cfg, err := pipeline.LoadEmbeddedReference()
	if err != nil {
		t.Fatal(err)
	}
	delete(cfg.Pipeline.Roles, "deep-review-analyst")
	delete(cfg.Pipeline.Roles, "deep-review-reviewer")
	delete(cfg.Pipeline.RolePairs, "deep-review-pair")
	integration := cfg.Pipeline.SubPipelines["integration-subpipeline"]
	integration.Steps = slices.DeleteFunc(integration.Steps, func(step string) bool { return step == "deep-review-pair" })
	integration.Transitions = slices.DeleteFunc(integration.Transitions, func(transition pipeline.TransitionDef) bool {
		return transition.Name == "deep-review-to-fix"
	})
	cfg.Pipeline.SubPipelines["integration-subpipeline"] = integration
	stale, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	globalPipeline := filepath.Join(home, paths.GlobalDirName(), "pipeline.yaml")
	if err := os.WriteFile(globalPipeline, stale, 0o644); err != nil {
		t.Fatal(err)
	}

	// The --config default is read from ~ when the command registers, before
	// this test's HOME exists: give it the default the production lookup finds.
	defaultConfig := defaultPipelineConfigPath()
	if defaultConfig != globalPipeline {
		t.Fatalf("default pipeline lookup = %q, want the global pipeline %q", defaultConfig, globalPipeline)
	}
	resetRootCmdForTest(t)
	configFlag := initCmd.Flags().Lookup("config")
	configFlag.DefValue = defaultConfig
	_ = configFlag.Value.Set(defaultConfig)
	configFlag.Changed = false
	return projectRoot
}
