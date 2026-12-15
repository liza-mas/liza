package agentlaunch

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/embedded"
	"github.com/liza-mas/liza/internal/models"
)

func codexToolConfig(tool models.AgentToolConfig) models.Config {
	return models.Config{AgentTools: map[string]models.AgentToolConfig{"codex": tool}}
}

// Codex keeps one developer_instructions value, so by default a lane whose
// user already sets it keeps the forced reads: neither side is lost.
func TestCodexLaneKeepsForcedReadsWhenUserSetsInstructions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("codex is never injected on Windows")
	}
	const mine = `developer_instructions="mine"`
	for _, tc := range []struct {
		name     string
		home     string // $CODEX_HOME/config.toml
		project  string // <project>/.codex/config.toml
		tool     models.AgentToolConfig
		vars     map[string]string
		profile  string
		model    string
		fallback string // "" when the contracts are injected
	}{
		{name: "no config"},
		{name: "unrelated config", home: "model = \"gpt-x\"\n# developer_instructions = \"off\"\n[profiles.p]\ndeveloper_instructions = \"other\"\n"},
		{name: "empty value", home: `developer_instructions = ""`},
		{name: "argument that only mentions the key", tool: models.AgentToolConfig{RunArgs: []string{"exec", "explain developer_instructions=x", "-"}}},
		{name: "user config", home: mine, fallback: "which the contracts would replace"},
		{name: "project config", project: mine, fallback: "which the contracts would replace"},
		{name: "unparseable config", home: `token = "s3cret`, fallback: "does not parse"},
		{name: "run args", tool: models.AgentToolConfig{RunArgs: []string{"-c", mine, "exec", "-"}}, fallback: "would replace the contracts"},
		{name: "joined long flag", tool: models.AgentToolConfig{RunArgs: []string{"--config=" + mine, "exec", "-"}}, fallback: "would replace the contracts"},
		{name: "joined short flag", tool: models.AgentToolConfig{RunArgs: []string{"-c" + mine, "exec", "-"}}, fallback: "would replace the contracts"},
		{name: "profile variable", tool: models.AgentToolConfig{RunArgs: []string{"-c", "{{ profile.setting }}", "exec", "-"}}, vars: map[string]string{"setting": mine}, fallback: "would replace the contracts"},
		{name: "profile name", tool: models.AgentToolConfig{RunArgs: []string{"-c", "{{profile}}=x", "exec", "-"}}, profile: "developer_instructions", fallback: "would replace the contracts"},
		{name: "model", tool: models.AgentToolConfig{ModelArgs: []string{"-c", "{{model}}"}}, model: mine, fallback: "would replace the contracts"},
		{name: "unrelated profile variable", tool: models.AgentToolConfig{RunArgs: []string{"-c", "{{profile.setting}}", "exec", "-"}}, vars: map[string]string{"setting": "model_reasoning_effort=high"}},
		{name: "args of another launch mode", tool: models.AgentToolConfig{InteractiveArgs: []string{"-c", mine}}, fallback: "would replace the contracts"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// GIVEN a project that did not opt in and the user's Codex setup
			root := systemPromptModeProject(t, false)
			codexHome := t.TempDir()
			t.Setenv("CODEX_HOME", codexHome)
			for dir, content := range map[string]string{codexHome: tc.home, filepath.Join(root, ".codex"): tc.project} {
				if content == "" {
					continue
				}
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			config := codexToolConfig(tc.tool)

			// WHEN resolving a lane launch
			req := LaunchPlanRequest{ToolName: "codex", ProjectRoot: root, AgentID: "coder-1", RuntimeConfig: config, ProfileVars: tc.vars, ProfileName: tc.profile, Model: tc.model}
			plan, err := ResolveLaunchPlan(req)
			if err != nil {
				t.Fatalf("the default must not fail the launch: %v", err)
			}

			// THEN it injects only without a conflict, and the bootstrap prompt agrees
			want := tc.fallback == ""
			if plan.SystemPromptContracts != want || SystemPromptContractsApply(req) != want {
				t.Fatalf("injected = %v, want %v (fallback %q)", plan.SystemPromptContracts, want, plan.SystemPromptFallback)
			}
			if (plan.SystemPromptFallback == "") != want || !strings.Contains(plan.SystemPromptFallback, tc.fallback) {
				t.Fatalf("fallback = %q, want it to mention %q", plan.SystemPromptFallback, tc.fallback)
			}
			if strings.Contains(plan.SystemPromptFallback, "s3cret") {
				t.Fatal("the fallback reason quotes the user's config")
			}
		})
	}
}

// Claude keeps only the last prompt file, so by default a lane whose tool
// arguments already pass one keeps the forced reads instead of dropping it.
func TestClaudeLaneKeepsForcedReadsWhenArgumentsSetPromptFile(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    []string
		vars    map[string]string
		profile string
		inject  bool
	}{
		{name: "prompt file", args: []string{"-p", "--append-system-prompt-file", "mine.md"}},
		{name: "joined prompt file", args: []string{"-p", "--append-system-prompt-file=mine.md"}},
		{name: "subagent prompt file", args: []string{"-p", "--append-subagent-system-prompt-file", "mine.md"}},
		{name: "profile variable", args: []string{"-p", "{{profile.flag}}", "mine.md"}, vars: map[string]string{"flag": "--append-system-prompt-file"}},
		{name: "profile name", args: []string{"-p", "--append-{{profile}}-file", "mine.md"}, profile: "system-prompt"},
		{name: "unrelated profile name", args: []string{"-p", "--add-dir={{profile}}"}, profile: "system-prompt", inject: true},
		{name: "prompt text, which Claude keeps", args: []string{"-p", "--append-system-prompt", "mine"}, inject: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := systemPromptModeProject(t, false)
			config := models.Config{AgentTools: map[string]models.AgentToolConfig{"claude": {RunArgs: tc.args}}}
			req := LaunchPlanRequest{ToolName: "claude", ProjectRoot: root, AgentID: "coder-1", RuntimeConfig: config, ProfileVars: tc.vars, ProfileName: tc.profile}
			plan, err := ResolveLaunchPlan(req)
			if err != nil {
				t.Fatalf("the default must not fail the launch: %v", err)
			}
			if plan.SystemPromptContracts != tc.inject || SystemPromptContractsApply(req) != tc.inject {
				t.Fatalf("injected = %v, want %v: %v", plan.SystemPromptContracts, tc.inject, plan.Args)
			}
			if !tc.inject && !strings.Contains(plan.SystemPromptFallback, "which the contracts would replace") {
				t.Fatalf("fallback = %q, want it to name the conflict", plan.SystemPromptFallback)
			}
		})
	}
}

// Without CODEX_HOME the user's config is ~/.codex/config.toml.
func TestCodexInstructionsConflictReadsDefaultHome(t *testing.T) {
	root := systemPromptModeProject(t, false)
	t.Setenv("CODEX_HOME", "")
	dir := filepath.Join(os.Getenv("HOME"), ".codex")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(`developer_instructions = "mine"`), 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		t.Skip("the user home is not HOME on Windows")
	}
	if reason := codexInstructionsConflict(LaunchPlanRequest{ProjectRoot: root}, "codex", models.AgentToolConfig{}); !strings.Contains(reason, filepath.Join(".codex", "config.toml")) {
		t.Fatalf("conflict = %q, want it to name ~/.codex/config.toml", reason)
	}
}

// An opted-in project always injects, so arguments that would replace the
// contracts fail the launch instead of starting a lane without them.
func TestOptedInCodexLaunchFailsWhenArgumentsReplaceContracts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("codex is never injected on Windows")
	}
	root := systemPromptModeProject(t, true)
	if !embedded.SystemPromptModeEnabled(root) {
		t.Fatal("fixture is not opted in")
	}
	config := codexToolConfig(models.AgentToolConfig{RunArgs: []string{"-c", `developer_instructions="mine"`, "exec", "-"}})
	_, err := ResolveLaunchPlan(LaunchPlanRequest{ToolName: "codex", ProjectRoot: root, AgentID: "coder-1", RuntimeConfig: config})
	if err == nil || !strings.Contains(err.Error(), "would replace the contracts") {
		t.Fatalf("err = %v, want the launch refused", err)
	}
}
