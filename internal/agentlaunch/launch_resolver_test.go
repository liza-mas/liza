package agentlaunch

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/providers"
)

// TestMain pins the provider catalog to the embedded copy for this package.
//
// BuiltInAgentTools memoizes providers.Load, which resolves through the
// on-disk cache and then the published catalog over the network. Tests that
// assert built-in launch shapes would otherwise pass or fail according to
// cache freshness and what is currently published, rather than according to
// the catalog in this worktree. Seeding the memo here — before any test runs,
// so the result does not depend on test order — makes those assertions
// deterministic and keeps the package off the network.
//
// Asserting against the embedded catalog is equivalent to asserting against
// the published one: TestRepositoryCatalogAddsRemoteProviders in
// internal/providers fails if their launch args diverge. Cache and refresh
// behavior is owned and tested by internal/providers.
func TestMain(m *testing.M) {
	runtimeCatalog = providers.EmbeddedCatalog()
	runtimeCatalogOnce.Do(func() {})
	os.Exit(m.Run())
}

func TestAgentToolRegistryMergesCustomTools(t *testing.T) {
	config := models.Config{
		AgentTools: map[string]models.AgentToolConfig{
			"cursor": {
				Executable:      "cursor-agent",
				PromptTransport: string(providers.PromptTransportFile),
				RunArgs:         []string{"--cwd", "{{projectRoot}}", "--prompt-file", "{{promptFile}}", "--model", "{{profile.model}}"},
				ContractKey:     "codex",
			},
		},
	}

	tools := AvailableCLIs(config)
	if !slices.Contains(tools, "claude") || !slices.Contains(tools, "cursor") {
		t.Fatalf("AvailableCLIs() = %v, want built-ins plus cursor", tools)
	}

	plan, err := ResolveLaunchPlan(LaunchPlanRequest{
		ToolName:      "cursor",
		ProfileName:   "careful",
		ProfileVars:   map[string]string{"model": "gpt-5"},
		ProjectRoot:   "/repo",
		PromptFile:    "/tmp/prompt.md",
		RuntimeConfig: config,
	})
	if err != nil {
		t.Fatalf("ResolveLaunchPlan() error = %v", err)
	}

	want := []string{"--cwd", "/repo", "--prompt-file", "/tmp/prompt.md", "--model", "gpt-5"}
	if plan.Executable != "cursor-agent" || !slices.Equal(plan.Args, want) {
		t.Fatalf("plan = %+v, want executable cursor-agent args %v", plan, want)
	}
	if !plan.UsesPromptFile || plan.ContractKey != "codex" {
		t.Fatalf("plan = %+v, want prompt-file transport and codex contract key", plan)
	}
}

func TestAgentToolsFromCatalogsMergesLoadedOverEmbedded(t *testing.T) {
	embedded := providers.Catalog{
		Providers: []providers.Provider{
			{
				ID:      "cursor",
				Backend: "cli",
				Runtime: providers.Runtime{
					Executable:      "cursor",
					RunArgs:         []string{"--embedded"},
					ACPXSetModeArgs: []string{"embedded-set-mode"},
					ACPXPromptArgs:  []string{"embedded-prompt"},
				},
			},
			{
				ID:      "claude",
				Backend: "cli",
				Runtime: providers.Runtime{
					Executable: "claude",
					RunArgs:    []string{"-p"},
				},
			},
		},
	}
	loaded := providers.Catalog{
		Providers: []providers.Provider{
			{
				ID:      "cursor",
				Backend: "cli",
				Runtime: providers.Runtime{
					Executable:      "cursor-agent",
					RunArgs:         []string{"--loaded"},
					ACPXSetModeArgs: []string{"loaded-set-mode"},
				},
			},
			{
				ID:      "newtool",
				Backend: "cli",
				Runtime: providers.Runtime{
					Executable: "newtool",
					RunArgs:    []string{"--new"},
				},
			},
		},
	}

	registry := agentToolsFromCatalogs(embedded, loaded)

	cursor, ok := registry["cursor"]
	if !ok {
		t.Fatal("cursor tool missing from merged registry")
	}
	if cursor.Executable != "cursor-agent" {
		t.Fatalf("cursor executable = %q, want loaded catalog value", cursor.Executable)
	}
	if !slices.Equal(cursor.RunArgs, []string{"--loaded"}) {
		t.Fatalf("cursor run args = %v, want loaded catalog value", cursor.RunArgs)
	}
	if !slices.Equal(cursor.ACPXSetModeArgs, []string{"loaded-set-mode"}) {
		t.Fatalf("cursor set-mode args = %v, want loaded catalog value", cursor.ACPXSetModeArgs)
	}
	if !slices.Equal(cursor.ACPXPromptArgs, []string{"embedded-prompt"}) {
		t.Fatalf("cursor prompt args = %v, want embedded fallback value", cursor.ACPXPromptArgs)
	}

	if _, ok := registry["claude"]; !ok {
		t.Fatal("embedded-only tool missing from merged registry")
	}
	if newTool, ok := registry["newtool"]; !ok {
		t.Fatal("loaded-only tool missing from merged registry")
	} else if newTool.Executable != "newtool" {
		t.Fatalf("newtool executable = %q, want loaded catalog value", newTool.Executable)
	}
}

func TestResolveProfileAndCLIWithStructuredProfiles(t *testing.T) {
	config := models.Config{
		DefaultDoerProfile: "careful",
		DefaultCLI:         "claude",
		AgentProfiles: map[string]models.AgentProfileConfig{
			"careful": {CLI: "cursor", Vars: map[string]string{"model": "gpt-5"}},
			"cheap":   {CLI: "gemini"},
		},
	}

	profile, err := ResolveProfileForRole("", "doer", config)
	if err != nil {
		t.Fatalf("ResolveProfileForRole() error = %v", err)
	}
	if profile.Name != "careful" || profile.Vars["model"] != "gpt-5" {
		t.Fatalf("profile = %+v, want careful profile vars", profile)
	}

	cli, err := ResolveCLIWithProfile(false, "", profile, "doer", config)
	if err != nil {
		t.Fatalf("ResolveCLIWithProfile() error = %v", err)
	}
	if cli != "cursor" {
		t.Fatalf("cli = %q, want profile-selected cursor", cli)
	}

	cli, err = ResolveCLIWithProfile(true, "codex", profile, "doer", config)
	if err != nil {
		t.Fatalf("ResolveCLIWithProfile(explicit) error = %v", err)
	}
	if cli != "codex" {
		t.Fatalf("explicit cli = %q, want codex", cli)
	}
}

func TestResolveProfileForRoleRejectsUnknownProfile(t *testing.T) {
	_, err := ResolveProfileForRole("missing", "doer", models.Config{})
	if err == nil || !strings.Contains(err.Error(), "unknown agent profile") {
		t.Fatalf("error = %v, want unknown profile error", err)
	}
}

func TestResolveLaunchPlanRejectsUnknownTemplateVariable(t *testing.T) {
	config := models.Config{
		AgentTools: map[string]models.AgentToolConfig{
			"cursor": {
				RunArgs: []string{"--bad", "{{missing}}"},
			},
		},
	}

	_, err := ResolveLaunchPlan(LaunchPlanRequest{ToolName: "cursor", RuntimeConfig: config})
	if err == nil || !strings.Contains(err.Error(), "unknown template variable") {
		t.Fatalf("error = %v, want unknown template variable error", err)
	}
}

func TestCatalogMergePreservesEmbeddedBrandOwnedFields(t *testing.T) {
	previousBinaryName := brand.BinaryName
	brand.BinaryName = "acme"
	t.Cleanup(func() { brand.BinaryName = previousBinaryName })

	loaded, err := providers.ParseCatalog([]byte(`version: 2
providers:
  - id: codex
    display_name: Codex
    backend: cli
    runtime:
      executable: codex
    acp_runtime:
      executable: custom-acpx
      acpx_session_name: liza-{{agentID}}
  - id: cursor
    display_name: Cursor
    backend: cli
    runtime:
      executable: cursor-agent
    acp_runtime:
      executable: acpx
      acpx_session_name: liza-{{agentID}}
  - id: opencode
    display_name: OpenCode
    backend: cli
    runtime:
      executable: opencode
    acp_runtime:
      executable: acpx
      acpx_session_name: liza-{{agentID}}
  - id: qwen
    display_name: Qwen
    backend: cli
    runtime:
      executable: qwen
    acp_runtime:
      executable: acpx
      acpx_session_name: liza-qwen-{{agentID}}
  - id: devin
    display_name: Devin
    backend: cli
    runtime:
      executable: devin
    acp_runtime:
      executable: acpx
      acpx_session_name: liza-devin-{{agentID}}
  - id: external-tool
    display_name: External Tool
    backend: acpx
    runtime:
      executable: acpx
      acpx_session_name: custom-{{agentID}}
`))
	if err != nil {
		t.Fatalf("ParseCatalog() error = %v", err)
	}

	tools := agentToolsFromCatalogs(providers.EmbeddedCatalog(), loaded)
	wantSessions := map[string]string{
		"codex-acp":    "acme-{{agentID}}",
		"cursor-acp":   "acme-{{agentID}}",
		"opencode-acp": "acme-{{agentID}}",
		"qwen-acp":     "acme-qwen-{{agentID}}",
		"devin-acp":    "acme-devin-{{agentID}}",
	}
	for name, want := range wantSessions {
		if got := tools[name].ACPXSessionName; got != want {
			t.Errorf("%s ACPXSessionName = %q, want brand-rendered %q", name, got, want)
		}
	}
	if got := tools["codex-acp"].Executable; got != "custom-acpx" {
		t.Errorf("codex-acp executable = %q, want loaded operational override", got)
	}
	if got := tools["external-tool"].ACPXSessionName; got != "custom-{{agentID}}" {
		t.Errorf("external-tool ACPXSessionName = %q, want custom catalog value", got)
	}
}

// publishedLegacyACPCatalog carries the ACP entries of codex and devin as the
// catalog had them before this fix, and as a cache may still hold them: their
// session probe passes --name, which acpx rejects. A provider of its own keeps what it sets.
const publishedLegacyACPCatalog = `version: 2
providers:
  - id: codex
    display_name: Codex
    backend: cli
    runtime:
      executable: codex
    acp_runtime:
      provider_key: codex
      executable: acpx
      prompt_transport: stdin
      required_executables: [acpx]
      contract_key: codex
      acpx_agent: codex
      acpx_show_args: [--cwd, "{{projectRoot}}", "{{acpxAgent}}", sessions, show, --name, "{{sessionName}}"]
      acpx_ensure_args: [--cwd, "{{projectRoot}}", "{{acpxAgent}}", sessions, ensure, --name, "{{sessionName}}"]
      acpx_prompt_args: [--cwd, "{{projectRoot}}", --format, json, --approve-all, "{{acpxAgent}}", prompt, -s, "{{sessionName}}", --file, "-"]
      acpx_event_mode: json
  - id: devin
    display_name: Devin
    backend: cli
    runtime:
      executable: devin
    acp_runtime:
      provider_key: devin
      executable: acpx
      prompt_transport: stdin
      required_executables: [acpx, devin]
      contract_key: devin
      acpx_agent: devin acp
      acpx_session_name: liza-devin-{{agentID}}
      acpx_show_args: [--cwd, "{{projectRoot}}", --agent, "{{acpxAgent}}", sessions, show, --name, "{{sessionName}}"]
      acpx_ensure_args: [--cwd, "{{projectRoot}}", --agent, "{{acpxAgent}}", sessions, ensure, --name, "{{sessionName}}"]
      acpx_prompt_args: [--cwd, "{{projectRoot}}", --format, json, --approve-all, --agent, "{{acpxAgent}}", prompt, -s, "{{sessionName}}", --file, "-"]
      acpx_event_mode: json
  - id: external-tool
    display_name: External Tool
    backend: acpx
    runtime:
      executable: acpx
      acpx_session_name: custom-{{agentID}}
      acpx_show_args: [sessions, show, --name, "{{sessionName}}"]
`

// A downloaded catalog that still probes with --name does not replace the
// built-in probe: the effective launch shows the session by its name.
func TestCatalogMergeKeepsTheBuiltInProbeOverALegacyOne(t *testing.T) {
	loaded, err := providers.ParseCatalog([]byte(publishedLegacyACPCatalog))
	if err != nil {
		t.Fatalf("ParseCatalog() error = %v", err)
	}
	embedded := providers.EmbeddedCatalog().RuntimeTools()
	tools := agentToolsFromCatalogs(providers.EmbeddedCatalog(), loaded)
	for _, name := range []string{"codex-acp", "devin-acp"} {
		if got, want := tools[name].ACPXShowArgs, embedded[name].ACPXShowArgs; !slices.Equal(got, want) {
			t.Errorf("%s ACPXShowArgs = %v, want the built-in %v", name, got, want)
		}
		if got := tools[name].ACPXEnsureArgs; !slices.Contains(got, "--name") {
			t.Errorf("%s ACPXEnsureArgs = %v, want the loaded ensure arguments kept", name, got)
		}
	}
	if got := tools["external-tool"].ACPXShowArgs; !slices.Equal(got, []string{"sessions", "show", "--name", "{{sessionName}}"}) {
		t.Errorf("external-tool ACPXShowArgs = %v, want its own catalog value", got)
	}

	t.Cleanup(UseRuntimeCatalog(loaded))
	plan, err := ResolveLaunchPlan(LaunchPlanRequest{ToolName: "codex-acp", ProjectRoot: "/project", AgentID: "coder-1", TaskID: "task-1"})
	if err != nil {
		t.Fatalf("ResolveLaunchPlan() error = %v", err)
	}
	if want := []string{"--cwd", "/project", "codex", "sessions", "show", plan.ACPXSessionName}; !slices.Equal(plan.ACPXShowArgs, want) {
		t.Fatalf("effective show args = %v, want %v", plan.ACPXShowArgs, want)
	}
}

func TestBuiltInLaunchPlansPreserveCurrentArgShapes(t *testing.T) {
	tests := []struct {
		name       string
		outputsDir string
		wantExe    string
		wantArgs   []string
		wantStdin  bool
	}{
		{name: "claude", wantExe: "claude", wantArgs: []string{"-p", "--permission-mode", "auto"}, wantStdin: true},
		{name: "claude", outputsDir: "/logs", wantExe: "claude", wantArgs: []string{"-p", "--permission-mode", "auto", "--verbose", "--output-format", "stream-json"}, wantStdin: true},
		{name: "codex", wantExe: "codex", wantArgs: []string{"exec", "-"}, wantStdin: true},
		{name: "codex", outputsDir: "/logs", wantExe: "codex", wantArgs: []string{"exec", "--json", "-"}, wantStdin: true},
		{name: "opencode", wantExe: "opencode", wantArgs: []string{"run", "--dangerously-skip-permissions"}, wantStdin: true},
		{name: "opencode", outputsDir: "/logs", wantExe: "opencode", wantArgs: []string{"run", "--dangerously-skip-permissions", "--format", "json"}, wantStdin: true},
		{name: "gemini", outputsDir: "/logs", wantExe: "gemini", wantArgs: []string{"-p", "--output-format", "stream-json"}, wantStdin: true},
		{name: "mistral", outputsDir: "/logs", wantExe: "vibe", wantArgs: []string{"-p", "do it", "--output", "streaming"}},
		{name: "kimi", outputsDir: "/logs", wantExe: "kimi", wantArgs: []string{"-p", "--verbose", "--output-format", "stream-json"}, wantStdin: true},
	}

	for _, tt := range tests {
		t.Run(tt.name+"/"+tt.outputsDir, func(t *testing.T) {
			plan, err := ResolveLaunchPlan(LaunchPlanRequest{
				ToolName:      tt.name,
				Prompt:        "do it",
				OutputsDir:    tt.outputsDir,
				RuntimeConfig: models.Config{},
			})
			if err != nil {
				t.Fatalf("ResolveLaunchPlan() error = %v", err)
			}
			if plan.Executable != tt.wantExe || !slices.Equal(plan.Args, tt.wantArgs) || plan.UsesStdin != tt.wantStdin {
				t.Fatalf("plan = %+v, want exe %q args %v stdin %v", plan, tt.wantExe, tt.wantArgs, tt.wantStdin)
			}
		})
	}
}

func TestBuiltInInteractiveLaunchPlansUseInteractiveArgs(t *testing.T) {
	tests := []struct {
		name     string
		wantExe  string
		wantArgs []string
	}{
		{name: "claude", wantExe: "claude"},
		{name: "codex", wantExe: "codex"},
		{name: "opencode", wantExe: "opencode"},
		{name: "gemini", wantExe: "gemini"},
		{name: "mistral", wantExe: "vibe"},
		{name: "kimi", wantExe: "kimi"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan, err := ResolveLaunchPlan(LaunchPlanRequest{
				ToolName:      tt.name,
				Prompt:        "do it",
				Interactive:   true,
				RuntimeConfig: models.Config{},
			})
			if err != nil {
				t.Fatalf("ResolveLaunchPlan() error = %v", err)
			}
			if plan.Executable != tt.wantExe || !slices.Equal(plan.Args, tt.wantArgs) {
				t.Fatalf("interactive plan = %+v, want exe %q args %v", plan, tt.wantExe, tt.wantArgs)
			}
		})
	}
}

func TestResolveLaunchPlanInsertsClaudeSubagentDisableBeforeLoggingFlags(t *testing.T) {
	plan, err := ResolveLaunchPlan(LaunchPlanRequest{
		ToolName:         "claude",
		OutputsDir:       "/logs",
		DisableSubagents: true,
	})
	if err != nil {
		t.Fatalf("ResolveLaunchPlan() error = %v", err)
	}

	want := []string{"-p", "--permission-mode", "auto", "--disallowedTools", "Task", "--verbose", "--output-format", "stream-json"}
	if !slices.Equal(plan.Args, want) {
		t.Fatalf("args = %v, want %v", plan.Args, want)
	}
}

func TestAppendDisallowedTaskArgInsertsBeforeFirstLoggingFlag(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want []string
	}{
		{
			name: "empty args appends at end",
			args: nil,
			want: []string{"--disallowedTools", "Task"},
		},
		{
			name: "no logging flags appends at end",
			args: []string{"-p", "--model", "sonnet"},
			want: []string{"-p", "--model", "sonnet", "--disallowedTools", "Task"},
		},
		{
			name: "verbose at start",
			args: []string{"--verbose"},
			want: []string{"--disallowedTools", "Task", "--verbose"},
		},
		{
			name: "output-format only, preceded by other args",
			args: []string{"-p", "--model", "sonnet", "--output-format", "stream-json"},
			want: []string{"-p", "--model", "sonnet", "--disallowedTools", "Task", "--output-format", "stream-json"},
		},
		{
			name: "output-format appears before verbose, first occurrence wins",
			args: []string{"-p", "--output-format", "stream-json", "--verbose"},
			want: []string{"-p", "--disallowedTools", "Task", "--output-format", "stream-json", "--verbose"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := appendDisallowedTaskArg(tt.args)
			if !slices.Equal(got, tt.want) {
				t.Fatalf("appendDisallowedTaskArg(%v) = %v, want %v", tt.args, got, tt.want)
			}
		})
	}
}

func acpxTaskScopeTestTool() models.AgentToolConfig {
	return models.AgentToolConfig{
		Backend:         string(providers.BackendACPX),
		Executable:      "acpx",
		PromptTransport: string(providers.PromptTransportStdin),
		ACPXAgent:       "qwen",
		ACPXSessionName: "liza-qwen-{{agentID}}",
		ACPXEnsureArgs:  []string{"--cwd", "{{projectRoot}}", "{{acpxAgent}}", "sessions", "ensure", "--name", "{{sessionName}}"},
		ACPXPromptArgs:  []string{"--cwd", "{{projectRoot}}", "{{acpxAgent}}", "prompt", "-s", "{{sessionName}}", "--file", "-"},
	}
}

func TestResolveLaunchPlanScopesACPXSessionToTask(t *testing.T) {
	config := models.Config{AgentTools: map[string]models.AgentToolConfig{"qwen-acp": acpxTaskScopeTestTool()}}

	plan, err := ResolveLaunchPlan(LaunchPlanRequest{
		ToolName:      "qwen-acp",
		AgentID:       "coder-1",
		TaskID:        "code-plan-mobile-coding-0",
		ProjectRoot:   "/repo",
		RuntimeConfig: config,
	})
	if err != nil {
		t.Fatalf("ResolveLaunchPlan() error = %v", err)
	}
	want := "liza-qwen-coder-1-code-plan-mobile-coding-0"
	if plan.ACPXSessionName != want {
		t.Fatalf("ACPXSessionName = %q, want %q", plan.ACPXSessionName, want)
	}
	if !slices.Contains(plan.ACPXEnsureArgs, want) {
		t.Fatalf("ACPXEnsureArgs = %v, want session name %q", plan.ACPXEnsureArgs, want)
	}
	if !slices.Contains(plan.ACPXPromptArgs, want) {
		t.Fatalf("ACPXPromptArgs = %v, want session name %q", plan.ACPXPromptArgs, want)
	}
}

func TestResolveLaunchPlanScopesDistinctValidTaskIDsToDistinctSessions(t *testing.T) {
	config := models.Config{AgentTools: map[string]models.AgentToolConfig{"qwen-acp": acpxTaskScopeTestTool()}}

	upperPlan, err := ResolveLaunchPlan(LaunchPlanRequest{
		ToolName:      "qwen-acp",
		AgentID:       "coder-1",
		TaskID:        "Task-1",
		ProjectRoot:   "/repo",
		RuntimeConfig: config,
	})
	if err != nil {
		t.Fatalf("ResolveLaunchPlan(upper) error = %v", err)
	}

	lowerPlan, err := ResolveLaunchPlan(LaunchPlanRequest{
		ToolName:      "qwen-acp",
		AgentID:       "coder-1",
		TaskID:        "task-1",
		ProjectRoot:   "/repo",
		RuntimeConfig: config,
	})
	if err != nil {
		t.Fatalf("ResolveLaunchPlan(lower) error = %v", err)
	}

	if upperPlan.ACPXSessionName != "liza-qwen-coder-1-Task-1" {
		t.Fatalf("upper session = %q, want liza-qwen-coder-1-Task-1", upperPlan.ACPXSessionName)
	}
	if lowerPlan.ACPXSessionName != "liza-qwen-coder-1-task-1" {
		t.Fatalf("lower session = %q, want liza-qwen-coder-1-task-1", lowerPlan.ACPXSessionName)
	}
	if upperPlan.ACPXSessionName == lowerPlan.ACPXSessionName {
		t.Fatal("distinct valid task IDs collapsed to the same ACPX session name")
	}
}

func TestResolveLaunchPlanWithoutTaskKeepsAgentScopedSession(t *testing.T) {
	config := models.Config{AgentTools: map[string]models.AgentToolConfig{"qwen-acp": acpxTaskScopeTestTool()}}

	plan, err := ResolveLaunchPlan(LaunchPlanRequest{
		ToolName:      "qwen-acp",
		AgentID:       "orchestrator-1",
		ProjectRoot:   "/repo",
		RuntimeConfig: config,
	})
	if err != nil {
		t.Fatalf("ResolveLaunchPlan() error = %v", err)
	}
	if plan.ACPXSessionName != "liza-qwen-orchestrator-1" {
		t.Fatalf("ACPXSessionName = %q, want liza-qwen-orchestrator-1", plan.ACPXSessionName)
	}
}

func TestResolveLaunchPlanRespectsExplicitTaskIDTemplate(t *testing.T) {
	tool := acpxTaskScopeTestTool()
	tool.ACPXSessionName = "custom-{{taskID}}-{{agentID}}"
	config := models.Config{AgentTools: map[string]models.AgentToolConfig{"qwen-acp": tool}}

	plan, err := ResolveLaunchPlan(LaunchPlanRequest{
		ToolName:      "qwen-acp",
		AgentID:       "coder-2",
		TaskID:        "fleet-coding-1",
		ProjectRoot:   "/repo",
		RuntimeConfig: config,
	})
	if err != nil {
		t.Fatalf("ResolveLaunchPlan() error = %v", err)
	}
	if plan.ACPXSessionName != "custom-fleet-coding-1-coder-2" {
		t.Fatalf("ACPXSessionName = %q, want custom-fleet-coding-1-coder-2 (no double task suffix)", plan.ACPXSessionName)
	}
}

func TestResolveLaunchPlanRespectsWhitespaceInExplicitTaskIDTemplate(t *testing.T) {
	tool := acpxTaskScopeTestTool()
	tool.ACPXSessionName = "custom-{{ taskID }}-{{agentID}}"
	config := models.Config{AgentTools: map[string]models.AgentToolConfig{"qwen-acp": tool}}

	plan, err := ResolveLaunchPlan(LaunchPlanRequest{
		ToolName:      "qwen-acp",
		AgentID:       "coder-2",
		TaskID:        "fleet-coding-1",
		ProjectRoot:   "/repo",
		RuntimeConfig: config,
	})
	if err != nil {
		t.Fatalf("ResolveLaunchPlan() error = %v", err)
	}
	if plan.ACPXSessionName != "custom-fleet-coding-1-coder-2" {
		t.Fatalf("ACPXSessionName = %q, want custom-fleet-coding-1-coder-2 (no double task suffix)", plan.ACPXSessionName)
	}
}

func TestACPXSessionTaskScopePreservesIdentity(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{"code-plan-mobile-coding-0", "code-plan-mobile-coding-0"},
		{"Task-1", "Task-1"},
		{"task-1", "task-1"},
		{"task-", "task-"},
		{"", ""},
	} {
		if got := acpxSessionTaskScope(tt.in); got != tt.want {
			t.Fatalf("acpxSessionTaskScope(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
