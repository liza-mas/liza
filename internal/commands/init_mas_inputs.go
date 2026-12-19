package commands

import (
	"bufio"
	"cmp"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/liza-mas/liza/internal/agentlaunch"
	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/embedded"
	"github.com/liza-mas/liza/internal/envgate"
	"github.com/liza-mas/liza/internal/initcheck"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/pipeline"
	"github.com/liza-mas/liza/internal/providers"
	"github.com/liza-mas/liza/internal/scipsearch"
)

// defaultInitBranch is the integration branch used when --branch is not given.
const defaultInitBranch = "integration"

// masInit carries the resolved inputs of one MAS init run from one phase to the
// next. InitCommandWithConfig runs the phases in a fixed order; every phase
// reads what the earlier ones resolved and none is reused by another command.
type masInit struct {
	params            InitParams
	branch            string
	agentEnvDeny      []string
	rawStdin          io.Reader
	stdin             *bufio.Reader
	confirmOptions    embedded.ConfirmOptions
	catalog           providers.Catalog
	selectedProviders []providers.Provider
	pipelineCfg       *pipeline.PipelineConfig
	pipelineData      []byte
	lizaPaths         paths.LizaPaths
	projectErr        error
	specRepoRel       string
	globalCoreFile    string
	scipSearchConfig  scipsearch.InitResult
	postWorktreeCmd   string
	validationTools   map[string]models.AgentToolConfig
	// systemPromptOptedOut: the previous runtime directory held the opt-out of
	// `use-system-prompt --revert`.
	systemPromptOptedOut bool
}

// newMASInit validates the flag values that need no project and resolves the
// input stream and the selected providers.
func newMASInit(params InitParams) (*masInit, error) {
	branch := params.Branch
	if branch == "" {
		branch = defaultInitBranch
	}
	if len(params.ScipSearchPlans) > 0 {
		return nil, fmt.Errorf("--scip-search-plan is only supported for pairing init without a description")
	}

	// Discover the project once, before the first Git call; a failure is reported
	// by resolveProject, at its position. Git runs in the project root, or in the
	// process directory when there is none.
	lizaPaths, projectErr := paths.LizaPathsFromGit()
	gitDir := ""
	if projectErr == nil {
		gitDir = lizaPaths.ProjectRoot()
	}

	// Validate branch name using git's own ref format rules
	if err := validateBranchName(gitDir, branch); err != nil {
		if isGitTimeout(err) {
			return nil, fmt.Errorf("failed to validate branch name %q: %w", branch, err)
		}
		return nil, fmt.Errorf("invalid branch name %q: %w", branch, err)
	}
	agentEnvDeny := initAgentEnvDeny(params.AgentEnvDeny)
	if err := models.ValidateAgentEnvDeny(agentEnvDeny); err != nil {
		return nil, fmt.Errorf("invalid agent_env_deny: %w", err)
	}
	rawStdin := params.Stdin
	if rawStdin == nil {
		rawStdin = os.Stdin
	}
	catalog := loadProviderCatalog("")
	selectedProviders, err := resolveCatalogProviders(catalog, canonicalInitProviderIDs(params.Agents))
	if err != nil {
		return nil, err
	}
	return &masInit{
		params:       params,
		branch:       branch,
		lizaPaths:    lizaPaths,
		projectErr:   projectErr,
		agentEnvDeny: agentEnvDeny,
		rawStdin:     rawStdin,
		// Single shared buffered reader — avoids multiple bufio.NewReader instances
		// consuming from the same underlying reader (which causes EOF for later readers).
		stdin:             bufio.NewReader(rawStdin),
		confirmOptions:    embedded.ConfirmOptions{AutoConfirm: params.AutoConfirm},
		catalog:           catalog,
		selectedProviders: selectedProviders,
	}, nil
}

// loadPipeline validates and loads the pipeline config early (before creating
// the project runtime directory), then checks the entry point and the
// validation-execution assertion against it.
func (m *masInit) loadPipeline() error {
	if m.params.ConfigPath != "" {
		absConfigPath, err := filepath.Abs(m.params.ConfigPath)
		if err != nil {
			return fmt.Errorf("failed to resolve config path: %w", err)
		}
		// One read: the bytes validated are the bytes frozen.
		m.pipelineData, err = os.ReadFile(absConfigPath)
		if err != nil {
			return fmt.Errorf("failed to read config file: %w", err)
		}
		m.pipelineCfg, err = pipeline.LoadFromBytes(m.pipelineData)
		if err != nil {
			return fmt.Errorf("invalid pipeline config: %w", err)
		}
	} else {
		// Auto-freeze embedded pipeline config when --config is not provided
		m.pipelineData = embedded.PipelineConfigContent()
		var err error
		m.pipelineCfg, err = pipeline.LoadFromBytes(m.pipelineData)
		if err != nil {
			return fmt.Errorf("invalid embedded pipeline config: %w", err)
		}
	}

	// Validate entry-point if provided
	if entryPoint := m.params.EntryPoint; entryPoint != "" {
		if _, ok := m.pipelineCfg.Pipeline.EntryPoints[entryPoint]; !ok {
			return fmt.Errorf("entry-point %q not found in pipeline config (available: %s)",
				entryPoint, entryPointNames(m.pipelineCfg))
		}
	}

	if !m.params.DisableDeepReview {
		if err := requireDeepReviewTopology(m.pipelineCfg, m.params); err != nil {
			return err
		}
	}

	if v := m.params.ValidationExecution; v != "" && v != agentlaunch.ValidationExecutionLocal {
		return fmt.Errorf("--validation-execution must be %q, got %q", agentlaunch.ValidationExecutionLocal, v)
	}
	return nil
}

// requireDeepReviewTopology refuses, while Deep Review is on, a pipeline that
// has both coding-pair and the global integration-pair but no Deep Review pair
// and repair transition: once a coding task exists and global integration
// analysis is clean, the run ends on deep_review_pipeline_upgrade_required. A
// frozen pipeline is never upgraded, so init is the last point where this is
// cheap to fix. The usual cause is a global pipeline.yaml installed by a
// release before Deep Review, which only setup --force replaces (DEV-1238). The
// presence of coding-pair is the test, not a transition path to it: the
// orchestrator can commission a coding-pair task directly with add-task
// whatever the entry point or --no-follow-up, and the runtime counts every
// coding task. A pipeline without the global integration-pair never gets the
// clean global analysis Deep Review follows.
func requireDeepReviewTopology(cfg *pipeline.PipelineConfig, params InitParams) error {
	_, global := cfg.Pipeline.RolePairs["integration-pair"]
	_, coding := cfg.Pipeline.RolePairs["coding-pair"]
	if !global || !coding {
		return nil
	}
	source := "the embedded pipeline config"
	if params.ConfigPath != "" {
		source = params.ConfigPath
		if abs, absErr := filepath.Abs(params.ConfigPath); absErr == nil {
			source = abs
		}
	}
	capability, err := pipeline.NewResolver(cfg).SlicedIntegrationCapability()
	if err != nil {
		return initPipelineError(fmt.Sprintf("invalid pipeline config %s: %v", source, err))
	}
	if capability.DeepReviewAvailable {
		return nil
	}
	var fix string
	if isRefreshableGlobalPipeline(source) {
		fix = fmt.Sprintf("run %s to install this release's pipeline there (the replaced copy is kept as pipeline.yaml.bak)",
			brand.Command("setup", "--force"))
	} else {
		fix = "add or complete the deep-review-analyst and deep-review-reviewer roles, deep-review-pair with its clean " +
			"state, its integration-subpipeline step and the deep-review-to-fix transition as this release's pipeline defines them"
	}
	return initPipelineError(fmt.Sprintf("pipeline config %s cannot run Deep Review: its deep-review-pair is missing or incomplete (the pair "+
		"of deep-review-analyst and deep-review-reviewer, a clean state, its integration-subpipeline step and the "+
		"deep-review-to-fix transition), so the run would stop at deep_review_pipeline_upgrade_required "+
		"after its integration analysis.\nTo fix it, %s, or init with --deep-review=false to run without Deep Review",
		source, fix))
}

// initPipelineError carries the Deep Review guard's refusals into the --json
// envelope, whose error.message a launcher shows; an untyped error there reads
// only "internal error", and lizaerrors.PipelineConfigError hides its cause. The
// message is the pipeline path, the resolver's topology error or the fix:
// pipeline names, nothing secret.
type initPipelineError string

func (e initPipelineError) Error() string { return string(e) }

func (e initPipelineError) SafeClassification() (string, string) {
	return "pipeline_config", string(e)
}

// isRefreshableGlobalPipeline reports whether path resolves to the global
// pipeline.yaml as a regular file, which setup --force replaces. A symlink
// there is not: setup would write through it, over a file the person keeps
// elsewhere. A path spelled through a symlinked directory (macOS /var and
// /private/var) still matches; a hard link elsewhere does not.
func isRefreshableGlobalPipeline(path string) bool {
	globalDir, err := paths.GlobalLizaDir()
	if err != nil {
		return false
	}
	// HOME may be relative; path is absolute, so compare absolute paths.
	globalPipeline, err := filepath.Abs(filepath.Join(globalDir, "pipeline.yaml"))
	if err != nil {
		return false
	}
	if info, err := os.Lstat(globalPipeline); err != nil || !info.Mode().IsRegular() {
		return false
	}
	resolvedPath, pathErr := filepath.EvalSymlinks(path)
	resolvedGlobal, globalErr := filepath.EvalSymlinks(globalPipeline)
	return pathErr == nil && globalErr == nil && resolvedPath == resolvedGlobal
}

// resolveProject reports a failed project discovery (newMASInit located the
// project) and checks the committed spec and pre-commit config that init
// requires of it.
func (m *masInit) resolveProject() error {
	if m.projectErr != nil {
		return fmt.Errorf("failed to setup paths: %w", m.projectErr)
	}
	lizaPaths := m.lizaPaths

	warnLegacyProjectRoot(lizaPaths.ProjectRoot(), lizaPaths.LizaDir())

	// Resolve spec file relative to cwd (where user ran the command), not project root
	specRef := m.params.SpecRef
	specPath, err := filepath.Abs(specRef)
	if err != nil {
		return fmt.Errorf("failed to resolve spec path: %w", err)
	}
	if _, err := os.Stat(specPath); os.IsNotExist(err) {
		return fmt.Errorf("spec file does not exist: %s\nCreate spec document first. See templates/vision-template.md", specRef)
	}
	m.specRepoRel, err = initcheck.EnsureSpecCommittedClean(lizaPaths.ProjectRoot(), specPath)
	if err != nil {
		return err
	}
	if _, err := initcheck.EnsurePreCommitConfigCommittedClean(lizaPaths.ProjectRoot(), m.branch); err != nil {
		return err
	}
	// The committed config is useless to agents without the tool that runs it:
	// they would discover the gap only when a hook-driven validation fails.
	if _, err := initPreCommitLookPath("pre-commit"); err != nil {
		return fmt.Errorf("pre-commit is not on PATH; agents need it to run the committed .pre-commit-config.yaml. Install it (%s) or add it to PATH, then re-run %s", brand.Command("toolchain", "install", "--include", "pre-commit"), brand.Command("init"))
	}
	return nil
}

// requireDefaultCLIsInstalled refuses a --default-*-cli whose executables an
// agent start would not find: every agent of that role would otherwise fail its
// launch with executable_missing and the run would stall. It reads this
// shell's PATH; an agent env file that changes PATH is not seen here.
// A pinned codex package version (<ENV_PREFIX>_CODEX_VERSION) runs codex
// through npm, so npm is required instead of a global codex.
// Not checked here: a role CLI reached without these flags, through the
// <ENV_PREFIX>_DEFAULT_*_CLI env vars or the claude fallback; it still fails
// only at agent start.
func (m *masInit) requireDefaultCLIsInstalled() error {
	root := m.lizaPaths.ProjectRoot()
	registry := agentlaunch.AgentToolRegistry(models.Config{})
	for _, flag := range []struct{ name, cli string }{
		{"default-cli", m.params.DefaultCLI},
		{"default-doer-cli", m.params.DefaultDoerCLI},
		{"default-reviewer-cli", m.params.DefaultReviewerCLI},
	} {
		if flag.cli == "" {
			continue
		}
		tool := registry[flag.cli]
		// The launch executable defaults to the CLI name (agentlaunch.resolveLaunchBase).
		launch := cmp.Or(strings.TrimSpace(tool.Executable), flag.cli)
		if launch == "codex" && strings.TrimSpace(envgate.Value("CODEX_VERSION")) != "" {
			launch = "npm"
		}
		for _, executable := range append([]string{launch}, tool.RequiredExecutables...) {
			if _, err := initCLILookPath(executable, root, os.Environ()); err != nil {
				hint := ""
				if executable == "acpx" {
					hint = " (npm install -g acpx)"
				}
				return fmt.Errorf("--%s %s: %s is not installed on this computer (not on PATH), so every agent using %s would fail to start (executable_missing). Install it%s or choose another AI tool, then re-run %s", flag.name, flag.cli, executable, flag.cli, hint, brand.Command("init"))
			}
		}
	}
	return nil
}

// requireGlobalConfig checks that setup installed the global contracts.
func (m *masInit) requireGlobalConfig() error {
	globalDir, err := paths.GlobalLizaDir()
	if err != nil {
		return fmt.Errorf("failed to determine global config path: %w", err)
	}
	m.globalCoreFile = filepath.Join(globalDir, "CORE.md")
	if _, err := os.Stat(m.globalCoreFile); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("global config not found at %s\nRun '%s setup' first to install contracts, skills, and support docs", globalDir, brand.BinaryName)
		}
		return fmt.Errorf("cannot access global config at %s: %w\nCheck permissions on %s", m.globalCoreFile, err, globalDir)
	}
	return nil
}

// resolveScipSearch resolves the SCIP languages and reports its diagnostics and
// warnings.
func (m *masInit) resolveScipSearch() error {
	scipSearchConfig, err := scipsearch.ResolveInitConfig(scipsearch.InitOptions{
		ProjectRoot:       m.lizaPaths.ProjectRoot(),
		ExplicitLanguages: m.params.ScipSearch,
		EnvValue:          envgate.Value(scipsearch.EnvEnableScipSearch),
	})
	if err != nil {
		return err
	}
	m.scipSearchConfig = scipSearchConfig
	for _, diagnostic := range scipSearchConfig.Diagnostics {
		fmt.Fprintf(os.Stderr, "scip-search: %s\n", diagnostic)
	}
	for _, warning := range scipSearchConfig.Warnings {
		fmt.Fprintf(os.Stderr, "Warning: %s\n", warning)
	}
	return nil
}

// confirmPostWorktreeCmd asks, before anything is installed, whether to proceed
// without a post-worktree command.
func (m *masInit) confirmPostWorktreeCmd() error {
	return confirmMissingPostWorktreeCmd(m.params, m.lizaPaths.ProjectRoot(), m.stdin, m.rawStdin)
}
