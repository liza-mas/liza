package agentlaunch

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"

	"github.com/liza-mas/liza/internal/embedded"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
)

func systemPromptModeProject(t *testing.T, enable bool) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", "") // the developer's Codex config must not decide the launch
	globalDir, err := paths.GlobalLizaDir()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := embedded.WriteGlobalFiles(globalDir, nil); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if enable {
		if _, err := embedded.EnableSystemPromptMode(root, false); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestResolveLaunchPlanInjectsSystemPromptContracts(t *testing.T) {
	root := systemPromptModeProject(t, true)
	promptFile := embedded.SystemPromptFilePath(root, embedded.SystemPromptModeMultiAgent)
	subagentFile := embedded.SystemPromptFilePath(root, embedded.SystemPromptModeSubagent)
	// A missing subagent file is rebuilt at launch, as the multi-agent one is.
	if err := os.Remove(subagentFile); err != nil {
		t.Fatal(err)
	}

	claude, err := ResolveLaunchPlan(LaunchPlanRequest{ToolName: "claude", ProjectRoot: root, AgentID: "coder-1", OutputsDir: "/logs"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-p", "--permission-mode", "auto", "--verbose", "--output-format", "stream-json", "--append-system-prompt-file", promptFile, "--exclude-dynamic-system-prompt-sections",
		"--append-subagent-system-prompt-file", subagentFile}
	if !slices.Equal(claude.Args, want) || !claude.SystemPromptContracts || !claude.SubagentSystemPromptContracts {
		t.Fatalf("claude args = %v, want %v", claude.Args, want)
	}
	if _, err := os.Stat(subagentFile); err != nil {
		t.Fatalf("subagent file not rebuilt at launch: %v", err)
	}

	codex, err := ResolveLaunchPlan(LaunchPlanRequest{ToolName: "codex", ProjectRoot: root, AgentID: "coder-2", Model: "gpt-x"})
	if err != nil {
		t.Fatal(err)
	}
	if codex.SubagentSystemPromptContracts {
		t.Fatal("codex has no subagent file to inject")
	}
	if runtime.GOOS == "windows" {
		if codex.SystemPromptContracts || strings.Contains(strings.Join(codex.Args, " "), "developer_instructions") {
			t.Fatalf("codex on Windows must keep the forced reads: %v", codex.Args)
		}
		return
	}
	if len(codex.Args) != 6 || codex.Args[0] != "-c" || !slices.Equal(codex.Args[2:], []string{"-m", "gpt-x", "exec", "-"}) {
		t.Fatalf("codex args = %v", codex.Args)
	}
	var parsed struct {
		DeveloperInstructions string `toml:"developer_instructions"`
	}
	if err := toml.Unmarshal([]byte(codex.Args[1]), &parsed); err != nil {
		t.Fatalf("codex -c value is not valid TOML: %v", err)
	}
	content, err := os.ReadFile(promptFile)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.DeveloperInstructions != string(content) {
		t.Fatal("codex developer_instructions does not round-trip the prompt file")
	}
}

func TestResolveLaunchPlanSkipsSystemPromptContracts(t *testing.T) {
	enabled := systemPromptModeProject(t, true)
	disabled := t.TempDir()
	if _, err := embedded.DisableSystemPromptMode(disabled, false); err != nil {
		t.Fatal(err)
	}
	acpx := models.Config{AgentTools: map[string]models.AgentToolConfig{"qwen-acp": acpxTaskScopeTestTool()}}
	for _, tc := range []struct {
		name string
		req  LaunchPlanRequest
	}{
		{"opted out", LaunchPlanRequest{ToolName: "claude", ProjectRoot: disabled, AgentID: "coder-1"}},
		{"pairing", LaunchPlanRequest{ToolName: "claude", ProjectRoot: enabled}},
		{"codex pairing", LaunchPlanRequest{ToolName: "codex", ProjectRoot: enabled}},
		{"other provider", LaunchPlanRequest{ToolName: "opencode", ProjectRoot: enabled, AgentID: "coder-1"}},
		{"acpx", LaunchPlanRequest{ToolName: "qwen-acp", ProjectRoot: enabled, AgentID: "coder-1", RuntimeConfig: acpx}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := ResolveLaunchPlan(tc.req)
			if err != nil {
				t.Fatal(err)
			}
			joined := strings.Join(plan.Args, " ")
			if plan.SystemPromptContracts || strings.Contains(joined, "system-prompt") || strings.Contains(joined, "developer_instructions") {
				t.Fatalf("unexpected injection: %v", plan.Args)
			}
		})
	}
	if SystemPromptContractsApply(LaunchPlanRequest{ToolName: "claude", ProjectRoot: disabled, AgentID: "coder-1"}) || !SystemPromptContractsApply(LaunchPlanRequest{ToolName: "claude", ProjectRoot: enabled, AgentID: "coder-1"}) ||
		SystemPromptContractsApply(LaunchPlanRequest{ToolName: "codex", ProjectRoot: enabled, AgentID: "coder-1"}) != (runtime.GOOS != "windows") {
		t.Fatal("SystemPromptContractsApply disagrees with the launch plan")
	}
}

// Without the marker, lane launches on claude and codex inject the
// contracts by default and build the files at launch.
func TestResolveLaunchPlanInjectsByDefault(t *testing.T) {
	root := systemPromptModeProject(t, false)
	promptFile := embedded.SystemPromptFilePath(root, embedded.SystemPromptModeMultiAgent)

	claude, err := ResolveLaunchPlan(LaunchPlanRequest{ToolName: "claude", ProjectRoot: root, AgentID: "coder-1"})
	if err != nil {
		t.Fatal(err)
	}
	if claude.SystemPromptFallback != "" {
		t.Fatalf("an injected launch names a fallback: %q", claude.SystemPromptFallback)
	}
	if !claude.SystemPromptContracts || !claude.SubagentSystemPromptContracts || !slices.Contains(claude.Args, promptFile) {
		t.Fatalf("claude args = %v, want the default injection", claude.Args)
	}
	if _, err := os.Stat(promptFile); err != nil {
		t.Fatalf("prompt file not built at launch: %v", err)
	}
	if embedded.SystemPromptModeEnabled(root) {
		t.Fatal("the default must not write the opt-in marker")
	}
	codex, err := ResolveLaunchPlan(LaunchPlanRequest{ToolName: "codex", ProjectRoot: root, AgentID: "coder-2"})
	if err != nil {
		t.Fatal(err)
	}
	if want := runtime.GOOS != "windows"; codex.SystemPromptContracts != want {
		t.Fatalf("codex injected=%v, want %v: %v", codex.SystemPromptContracts, want, codex.Args)
	}
	if !SystemPromptContractsApply(LaunchPlanRequest{ToolName: "claude", ProjectRoot: root, AgentID: "coder-1"}) {
		t.Fatal("SystemPromptContractsApply disagrees with the launch plan")
	}
}

// Without the marker the injection is only a default: where it cannot work
// the launch keeps the forced reads instead of failing or contradicting a gate.
func TestResolveLaunchPlanDefaultFallsBackToForcedReads(t *testing.T) {
	// The launch names why it fell back, for the log a project reads when the
	// injection silently stops.
	notInjected := func(t *testing.T, root, tool, reason string) {
		t.Helper()
		plan, err := ResolveLaunchPlan(LaunchPlanRequest{ToolName: tool, ProjectRoot: root, AgentID: "coder-1"})
		if err != nil {
			t.Fatalf("%s: the default must not fail the launch: %v", tool, err)
		}
		if plan.SystemPromptContracts || SystemPromptContractsApply(LaunchPlanRequest{ToolName: tool, ProjectRoot: root, AgentID: "coder-1"}) {
			t.Fatalf("%s: unexpected injection: %v", tool, plan.Args)
		}
		if !strings.Contains(plan.SystemPromptFallback, reason) {
			t.Fatalf("%s: fallback reason = %q, want it to mention %q", tool, plan.SystemPromptFallback, reason)
		}
	}
	t.Run("missing contract", func(t *testing.T) {
		root := systemPromptModeProject(t, false)
		globalDir, _ := paths.GlobalLizaDir()
		if err := os.Remove(filepath.Join(globalDir, "MULTI_AGENT_MODE.md")); err != nil {
			t.Fatal(err)
		}
		notInjected(t, root, "claude", "multi-agent contracts do not build")
	})
	t.Run("stale gate", func(t *testing.T) {
		root := systemPromptModeProject(t, false)
		hook := filepath.Join(root, ".claude", "hooks", "enforce-init.sh")
		if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(hook, []byte("#!/bin/sh\n# gate without the bypass\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		notInjected(t, root, "claude", "refresh-project")
		if runtime.GOOS != "windows" && !SystemPromptContractsApply(LaunchPlanRequest{ToolName: "codex", ProjectRoot: root, AgentID: "coder-1"}) {
			t.Fatal("a stale claude gate must not stop codex, which reads .codex/hooks")
		}
	})
	if runtime.GOOS == "windows" {
		return
	}
	t.Run("oversize codex", func(t *testing.T) {
		root := systemPromptModeProject(t, false)
		if err := os.WriteFile(filepath.Join(root, "GUARDRAILS.md"), []byte(strings.Repeat("lesson\n", maxCodexArgBytes/7)), 0o644); err != nil {
			t.Fatal(err)
		}
		notInjected(t, root, "codex", "argument limit")
	})
}

// An opted-in project always injects, so a gate that would still force the reads
// fails the launch. use-system-prompt leaves a linked script alone, so a stale one
// can remain after opting in.
func TestOptedInLaunchFailsOnStaleLinkedGate(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		t.Run(provider, func(t *testing.T) {
			if provider == "codex" && runtime.GOOS == "windows" {
				t.Skip("codex is never injected on Windows")
			}
			root := systemPromptModeProject(t, true)
			target := filepath.Join(t.TempDir(), "enforce-init.sh")
			if err := os.WriteFile(target, []byte("#!/bin/sh\n# gate without the bypass\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(root, "."+provider, "hooks", "enforce-init.sh")
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, link); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			req := LaunchPlanRequest{ToolName: provider, ProjectRoot: root, AgentID: "coder-1"}
			if _, err := ResolveLaunchPlan(req); err == nil || !strings.Contains(err.Error(), "predates the system-prompt bypass") {
				t.Fatalf("err = %v, want the stale gate to refuse the launch", err)
			}

			// A link to a script that honours the bypass does not.
			if err := os.WriteFile(target, []byte("#!/bin/sh\n# honours _SYSTEM_PROMPT_CONTRACTS\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			if plan, err := ResolveLaunchPlan(req); err != nil || !plan.SystemPromptContracts {
				t.Fatalf("injected = %v, err = %v, want the injection", plan.SystemPromptContracts, err)
			}
		})
	}
}

func TestResolveLaunchPlanFailsWhenContractsMissing(t *testing.T) {
	root := systemPromptModeProject(t, true)
	globalDir, _ := paths.GlobalLizaDir()
	if err := os.Remove(filepath.Join(globalDir, "MULTI_AGENT_MODE.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveLaunchPlan(LaunchPlanRequest{ToolName: "claude", ProjectRoot: root, AgentID: "coder-1"}); err == nil {
		t.Fatal("expected launch to fail instead of starting an agent with neither contracts nor gate")
	}
}

func TestResolveLaunchPlanRejectsOversizeCodexContracts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("codex is not injected on Windows")
	}
	root := systemPromptModeProject(t, true)
	if err := os.WriteFile(filepath.Join(root, "GUARDRAILS.md"), []byte(strings.Repeat("lesson\n", maxCodexArgBytes/7)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveLaunchPlan(LaunchPlanRequest{ToolName: "codex", ProjectRoot: root, AgentID: "coder-1"}); err == nil || !strings.Contains(err.Error(), "too large for a codex argument") {
		t.Fatalf("err = %v, want the argv size error", err)
	}
	if _, err := ResolveLaunchPlan(LaunchPlanRequest{ToolName: "claude", ProjectRoot: root, AgentID: "coder-1"}); err != nil {
		t.Fatalf("claude reads the file, so size must not block it: %v", err)
	}
}

func TestResolveLaunchPlanExplainWritesNothing(t *testing.T) {
	root := systemPromptModeProject(t, true)
	promptFile := embedded.SystemPromptFilePath(root, embedded.SystemPromptModeMultiAgent)
	if err := os.Remove(promptFile); err != nil {
		t.Fatal(err)
	}
	claude, err := ResolveLaunchPlan(LaunchPlanRequest{ToolName: "claude", ProjectRoot: root, AgentID: "coder-1", Explain: true})
	if err != nil || !claude.SystemPromptContracts || !slices.Contains(claude.Args, promptFile) {
		t.Fatalf("explain must show the injection: args=%v err=%v", claude.Args, err)
	}
	if _, err := os.Stat(promptFile); !os.IsNotExist(err) {
		t.Fatalf("explain wrote %s (stat err=%v)", promptFile, err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	if err := os.WriteFile(filepath.Join(root, "GUARDRAILS.md"), []byte(strings.Repeat("lesson\n", maxCodexArgBytes/7)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveLaunchPlan(LaunchPlanRequest{ToolName: "codex", ProjectRoot: root, AgentID: "coder-1", Explain: true}); err == nil || !strings.Contains(err.Error(), "too large for a codex argument") {
		t.Fatalf("explain must report the argv size error: %v", err)
	}
}

func TestTOMLBasicStringRoundTrip(t *testing.T) {
	in := "quote \" backslash \\ tab\t cr\r nl\n bell\a del\x7f ünïcode ''' \"\"\""
	var parsed struct{ V string }
	if err := toml.Unmarshal([]byte("V = "+tomlBasicString(in)), &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.V != in {
		t.Fatalf("round trip = %q, want %q", parsed.V, in)
	}
}
