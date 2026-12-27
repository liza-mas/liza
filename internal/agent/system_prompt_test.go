package agent

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/agentlaunch"
	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/embedded"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/prompts"
	"github.com/liza-mas/liza/internal/providers"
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

// systemPromptChoices are the project states a lane launch distinguishes:
// opted in (marker), the default (no marker) and opted out
// (use-system-prompt --revert). Only an opt-out keeps the forced reads.
var systemPromptChoices = []struct {
	name   string
	inject bool
}{{"opted in", true}, {"default", true}, {"opted out", false}}

func systemPromptChoiceProject(t *testing.T, choice string) string {
	t.Helper()
	root := systemPromptModeProject(t, choice == "opted in")
	if choice == "opted out" {
		if _, err := embedded.DisableSystemPromptMode(root, false); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestSystemPromptContractsEnvFollowsInjection(t *testing.T) {
	name := brand.EnvName("SYSTEM_PROMPT_CONTRACTS")
	subagent := brand.EnvName("SUBAGENT_SYSTEM_PROMPT_CONTRACTS")
	base := []string{"PATH=/bin", name + "=1", subagent + "=1"} // inherited from an injected parent session
	if got := systemPromptContractsEnv(base, agentlaunch.LaunchPlan{}); !slices.Equal(got, []string{"PATH=/bin"}) {
		t.Fatalf("non-injected env = %v, want both inherited bypasses removed", got)
	}
	if got := systemPromptContractsEnv(base, agentlaunch.LaunchPlan{SystemPromptContracts: true}); !slices.Equal(got, []string{"PATH=/bin", name + "=1"}) {
		t.Fatalf("injected without subagent file: env = %v, want the subagent bypass removed", got)
	}
	if got := systemPromptContractsEnv(base[:1], agentlaunch.LaunchPlan{SystemPromptContracts: true, SubagentSystemPromptContracts: true}); !slices.Equal(got, []string{"PATH=/bin", name + "=1", subagent + "=1"}) {
		t.Fatalf("injected env = %v", got)
	}
}

func TestCLIAgentInteractiveSetsSystemPromptContractsEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake CLI shell script test requires /bin/sh")
	}
	for _, choice := range systemPromptChoices {
		t.Run(choice.name, func(t *testing.T) {
			enabled := choice.inject
			root := systemPromptChoiceProject(t, choice.name)
			binDir := t.TempDir()
			name := brand.EnvName("SYSTEM_PROMPT_CONTRACTS")
			subagent := brand.EnvName("SUBAGENT_SYSTEM_PROMPT_CONTRACTS")
			script := fmt.Sprintf("#!/bin/sh\nprintf '%%s%%s|%%s' \"$%s\" \"$%s\" \"$*\" > env.txt\n", name, subagent)
			if err := os.WriteFile(filepath.Join(binDir, "claude"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", binDir)
			t.Setenv(name, "1") // the parent is itself an injected session
			t.Setenv(subagent, "1")
			code, err := NewCLIAgent("").RunInteractive(context.Background(), LLMAgentInteractiveRequest{
				BackendName: "claude", AgentID: "coder-1", ProjectRoot: root, LaunchGate: immediateLaunchGate,
			})
			if err != nil || code != 0 {
				t.Fatalf("RunInteractive exit=%d err=%v", code, err)
			}
			got, err := os.ReadFile(filepath.Join(root, "env.txt"))
			injected := strings.Contains(string(got), "--append-system-prompt-file")
			// Claude documents the subagent file for -p runs only: an
			// interactive launch never passes it, and drops the inherited
			// subagent bypass ("1|" injected, "|" not).
			wantEnv := "|"
			if enabled {
				wantEnv = "1|"
			}
			if err != nil || injected != enabled || !strings.HasPrefix(string(got), wantEnv) || strings.Contains(string(got), "--append-subagent-system-prompt-file") {
				t.Fatalf("interactive launch env|args = %q err=%v; want bypass and injection both %v, no subagent file", got, err, enabled)
			}
		})
	}
}

// An injected parent (a pairing session started with the bypass, or a lane
// agent running the engine) must not open the gate for sessions it starts:
// ACPX, validation and non-injected CLI launches all take this environment.
func TestResolveLaunchEnvironmentDropsInheritedSystemPromptBypass(t *testing.T) {
	name := brand.EnvName("SYSTEM_PROMPT_CONTRACTS")
	t.Setenv(name, "1")
	for _, frozen := range [][]string{nil, {"PATH=/bin", name + "=1"}} {
		env, err := resolveLaunchEnvironment(agentlaunch.LaunchPlan{ToolName: "qwen-acp"}, t.TempDir(), "coder-1", "gen-1", frozen)
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(env, func(entry string) bool { return strings.HasPrefix(entry, name+"=") }) {
			t.Fatalf("frozen=%v: env keeps the inherited bypass", frozen != nil)
		}
	}
}

func TestCLIAgentRunSetsSystemPromptContractsEnv(t *testing.T) {
	for _, choice := range systemPromptChoices {
		t.Run(choice.name, func(t *testing.T) {
			enabled := choice.inject
			root := systemPromptChoiceProject(t, choice.name)
			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			name := brand.EnvName("SYSTEM_PROMPT_CONTRACTS")
			cmd, cleanup, err := NewCLIAgent("").buildRunCommand(context.Background(), LLMAgentRunRequest{
				BackendName: "custom-codex",
				AgentID:     "coder-1",
				ProjectRoot: root,
				Environment: []string{name + "=1"},
				RuntimeConfig: models.Config{AgentTools: map[string]models.AgentToolConfig{
					"custom-codex": {
						Backend:     string(providers.BackendCLI),
						ProviderKey: "codex",
						Executable:  executable,
						RunArgs:     []string{"--version"},
					},
				}},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer cleanup()
			injected := len(cmd.Args) > 2 && cmd.Args[1] == "-c" && strings.HasPrefix(cmd.Args[2], "developer_instructions=")
			bypass := slices.Contains(cmd.Env, name+"=1")
			want := enabled && runtime.GOOS != "windows"
			if injected != want || bypass != want {
				t.Fatalf("injected=%v bypass=%v; want both %v", injected, bypass, want)
			}
		})
	}
}

// The bootstrap prompt must reach the launch's decision whichever launch input
// carries the flag, headless or interactive: told its contracts are loaded, a
// forced-read lane would skip them.
func TestBootstrapPromptFollowsLaunchDecision(t *testing.T) {
	root := systemPromptModeProject(t, false)
	for _, tc := range []struct {
		name   string
		arg    string
		config SupervisorConfig
		want   bool
	}{
		{name: "no collision", arg: "--add-dir={{profile}}", config: SupervisorConfig{ProfileName: "system-prompt"}, want: true},
		{name: "profile variable", arg: "{{profile.flag}}", config: SupervisorConfig{ProfileVars: map[string]string{"flag": "--append-system-prompt-file"}}},
		{name: "profile name", arg: "--append-{{profile}}-file", config: SupervisorConfig{ProfileName: "system-prompt"}},
		{name: "task", arg: "--append-{{taskID}}-file"},
		{name: "session", arg: "--append-{{sessionID}}-file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const taskID = "system-prompt"
			state := &models.State{Config: models.Config{AgentTools: map[string]models.AgentToolConfig{
				"claude": {RunArgs: []string{"-p", tc.arg, "mine.md"}, InteractiveArgs: []string{tc.arg, "mine.md"}},
			}}}
			config := tc.config
			config.AgentID, config.CLIName, config.ProjectRoot = "coder-1", "claude", root

			prompt := baseConfigFrom(state, config, taskID, nil, nil, nil, prompts.SembleSearchMetadata{}, false).SystemPromptMode
			if prompt != tc.want {
				t.Errorf("prompt says injected = %v, want %v", prompt, tc.want)
			}
			for mode, req := range map[string]agentlaunch.LaunchPlanRequest{
				"headless": NewCLIAgent("/logs").runLaunchRequest(LLMAgentRunRequest{
					BackendName: config.CLIName, AgentID: config.AgentID, TaskID: taskID, SessionID: taskID, ProfileName: config.ProfileName,
					ProfileVars: config.ProfileVars, ProjectRoot: root, Prompt: "the prompt", RuntimeConfig: state.Config,
				}, "", false),
				"interactive": interactiveLaunchRequest(LLMAgentInteractiveRequest{
					BackendName: config.CLIName, AgentID: config.AgentID, TaskID: taskID, SessionID: taskID, ProfileName: config.ProfileName,
					ProfileVars: config.ProfileVars, ProjectRoot: root, RuntimeConfig: state.Config,
				}),
			} {
				plan, err := agentlaunch.ResolveLaunchPlan(req)
				if err != nil {
					t.Fatalf("%s: %v", mode, err)
				}
				if plan.SystemPromptContracts != tc.want {
					t.Errorf("%s launch injected = %v, want %v", mode, plan.SystemPromptContracts, tc.want)
				}
			}
		})
	}
}

// The gate credits an injected GUARDRAILS.md only when it is the session
// checkout's, so the launch must name the copy it injected (DEV-1294).
func TestLaunchNamesTheInjectedGuardrails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake CLI shell script test requires /bin/sh")
	}
	executable := filepath.Join(t.TempDir(), "fake-cli")
	if err := os.WriteFile(executable, []byte("#!/bin/sh\necho '2.1.267 (Claude Code)'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	name := brand.EnvName("SYSTEM_PROMPT_GUARDRAILS_SHA256")
	const guardrails = "# guardrails\n\nproject rule\n\n\n" // the bundle trims the end; the hash is the file's
	for _, choice := range systemPromptChoices {
		for _, present := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/present=%v", choice.name, present), func(t *testing.T) {
				root := systemPromptChoiceProject(t, choice.name)
				if present {
					writeGuidanceFile(t, filepath.Join(root, "GUARDRAILS.md"), guardrails)
				}
				for _, provider := range []string{"claude", "codex"} {
					var want []string
					if choice.inject && present {
						want = []string{fmt.Sprintf("%x", sha256.Sum256([]byte(guardrails)))}
					}
					cmd, cleanup, err := NewCLIAgent("").buildRunCommand(context.Background(), LLMAgentRunRequest{
						BackendName: "custom", AgentID: "coder-1", ProjectRoot: root,
						Environment: []string{"PATH=/bin", name + "=inherited"},
						RuntimeConfig: models.Config{AgentTools: map[string]models.AgentToolConfig{"custom": {
							Backend: string(providers.BackendCLI), ProviderKey: provider, Executable: executable, RunArgs: []string{"--version"},
						}}},
					})
					if err != nil {
						t.Fatal(err)
					}
					cleanup()
					var got []string
					for _, entry := range cmd.Env {
						if value, ok := strings.CutPrefix(entry, name+"="); ok {
							got = append(got, value)
						}
					}
					if !slices.Equal(got, want) { // counts only: values stay out of test output (G1.4)
						t.Errorf("%s headless launch: %s is set %d times, want %d, or its value is not the injected file's hash", provider, name, len(got), len(want))
					}
				}
			})
		}
	}
}

func TestInteractiveLaunchNamesTheInjectedGuardrails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake CLI shell script test requires /bin/sh")
	}
	root := systemPromptModeProject(t, false)
	writeGuidanceFile(t, filepath.Join(root, "GUARDRAILS.md"), "# guardrails\n")
	name := brand.EnvName("SYSTEM_PROMPT_GUARDRAILS_SHA256")
	binDir := t.TempDir()
	// The fake CLI compares by itself, so no environment value leaves it (G1.4).
	script := fmt.Sprintf("#!/bin/sh\n[ \"$%s\" = %x ] || exit 3\n", name, sha256.Sum256([]byte("# guardrails\n")))
	if err := os.WriteFile(filepath.Join(binDir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir) // the launcher looks the CLI up here
	code, err := NewCLIAgent("").RunInteractive(context.Background(), LLMAgentInteractiveRequest{
		BackendName: "claude", AgentID: "coder-1", ProjectRoot: root, LaunchGate: immediateLaunchGate,
		Environment: []string{"PATH=" + binDir, name + "=inherited"},
	})
	if err != nil || (code != 0 && code != 3) {
		t.Fatalf("RunInteractive exit=%d err=%v", code, err)
	}
	if code == 3 {
		t.Fatalf("interactive launch: %s is not the injected file's hash", name)
	}
}
