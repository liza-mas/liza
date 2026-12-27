package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/agentlaunch"
	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/providers"
	"github.com/liza-mas/liza/internal/providersignal"
	"github.com/liza-mas/liza/internal/testhelpers"
)

func TestACPXAgentRunUsesPersistentCodexSession(t *testing.T) {
	binDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "acpx.log")
	writeFakeACPX(t, filepath.Join(binDir, "acpx"), logPath)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	var events []LLMAgentEvent
	sink := LLMAgentEventFunc(func(_ context.Context, event LLMAgentEvent) {
		events = append(events, event)
	})

	agent := NewACPXAgent("")
	req := LLMAgentRunRequest{
		BackendName: "codex-acp",
		AgentID:     "coder-1",
		TaskID:      "task-acp",
		Prompt:      "implement the requested change",
		ProjectRoot: t.TempDir(),
		EventSink:   sink,
		LaunchGate:  immediateLaunchGate,
	}

	first, err := agent.Run(context.Background(), req)
	if err != nil {
		t.Fatalf("first Run() error = %v", err)
	}
	if first.ExitCode != 0 {
		t.Fatalf("first ExitCode = %d, want 0", first.ExitCode)
	}
	if first.Output != "done from acpx" {
		t.Fatalf("first Output = %q, want fake acpx message", first.Output)
	}
	if first.SessionID != brand.BinaryName+"-coder-1-task-acp" {
		t.Fatalf("first SessionID = %q, want liza-coder-1-task-acp", first.SessionID)
	}
	if first.WarmUsage {
		t.Fatal("first WarmUsage = true, want false")
	}
	wantUsage := LLMAgentUsage{InputTokens: 123, OutputTokens: 7, CachedReadTokens: 42, Source: usageSourceACPX}
	if !reflect.DeepEqual(first.Usage, wantUsage) {
		t.Fatalf("first Usage = %+v, want %+v", first.Usage, wantUsage)
	}

	second, err := agent.Run(context.Background(), req)
	if err != nil {
		t.Fatalf("second Run() error = %v", err)
	}
	if !second.WarmUsage {
		t.Fatal("second WarmUsage = false, want true")
	}

	log := readTextForTest(t, logPath)
	for _, want := range []string{
		"ENV_LIZA_AGENT_ID:coder-1",
		"ARGS:--cwd " + req.ProjectRoot + " codex sessions ensure --name " + brand.BinaryName + "-coder-1-task-acp",
		"ARGS:--cwd " + req.ProjectRoot + " --format json --approve-all codex prompt -s " + brand.BinaryName + "-coder-1-task-acp --file -",
		"STDIN:implement the requested change",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("fake acpx log missing %q:\n%s", want, log)
		}
	}

	if !hasLLMAgentEvent(events, LLMAgentEventStarted) {
		t.Fatal("missing started event")
	}
	if !allLLMAgentEventsHaveTask(events, "task-acp") {
		t.Fatalf("events = %#v, want task-acp attribution", events)
	}
	if !hasLLMAgentEvent(events, LLMAgentEventMessage) {
		t.Fatal("missing message event")
	}
	if !hasLLMAgentEvent(events, LLMAgentEventUsage) {
		t.Fatal("missing usage event")
	}
	if !hasLLMAgentEvent(events, LLMAgentEventCompleted) {
		t.Fatal("missing completed event")
	}
}

func TestACPXAgentRunUsesOpenCodeTarget(t *testing.T) {
	binDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "acpx.log")
	writeFakeACPX(t, filepath.Join(binDir, "acpx"), logPath)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	req := LLMAgentRunRequest{
		BackendName: "opencode-acp",
		AgentID:     "coder-1",
		Prompt:      "implement the requested change",
		ProjectRoot: t.TempDir(),
		LaunchGate:  immediateLaunchGate,
	}

	result, err := NewACPXAgent("").Run(context.Background(), req)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0", result.ExitCode)
	}

	log := readTextForTest(t, logPath)
	for _, want := range []string{
		"ARGS:--cwd " + req.ProjectRoot + " opencode sessions ensure --name " + brand.BinaryName + "-coder-1",
		"ARGS:--cwd " + req.ProjectRoot + " --format json --approve-all opencode prompt -s " + brand.BinaryName + "-coder-1 --file -",
		"STDIN:implement the requested change",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("fake acpx log missing %q:\n%s", want, log)
		}
	}
}

func TestACPXSessionNameUsesBrandedBinaryName(t *testing.T) {
	withAgentBrandValues(t, func() {
		brand.BinaryName = "acme"
	})

	if got := agentlaunch.ACPXSessionName("coder-1"); got != "acme-coder-1" {
		t.Fatalf("agentlaunch.ACPXSessionName() = %q, want acme-coder-1", got)
	}
	if got := agentlaunch.ACPXSessionName(""); got != "acme-agent" {
		t.Fatalf("agentlaunch.ACPXSessionName(empty) = %q, want acme-agent", got)
	}
}

func TestACPXAgentRunUsesCursorTarget(t *testing.T) {
	binDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "acpx.log")
	writeFakeACPX(t, filepath.Join(binDir, "acpx"), logPath)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	req := LLMAgentRunRequest{
		BackendName: "cursor-acp",
		AgentID:     "coder-1",
		Prompt:      "implement the requested change",
		ProjectRoot: t.TempDir(),
		LaunchGate:  immediateLaunchGate,
	}

	result, err := NewACPXAgent("").Run(context.Background(), req)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0", result.ExitCode)
	}

	log := readTextForTest(t, logPath)
	for _, want := range []string{
		"ARGS:--cwd " + req.ProjectRoot + " cursor sessions ensure --name " + brand.BinaryName + "-coder-1",
		"ARGS:--cwd " + req.ProjectRoot + " cursor set-mode agent -s " + brand.BinaryName + "-coder-1",
		"ARGS:--cwd " + req.ProjectRoot + " --format json --approve-all cursor prompt -s " + brand.BinaryName + "-coder-1 --file -",
		"STDIN:implement the requested change",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("fake acpx log missing %q:\n%s", want, log)
		}
	}
	assertLogOrder(t, log,
		"cursor sessions ensure --name "+brand.BinaryName+"-coder-1",
		"cursor set-mode agent -s "+brand.BinaryName+"-coder-1",
		"cursor prompt -s "+brand.BinaryName+"-coder-1",
	)
}

func TestACPXAgentRunUsesConfiguredQwenTarget(t *testing.T) {
	binDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "acpx.log")
	writeFakeACPX(t, filepath.Join(binDir, "acpx"), logPath)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	req := LLMAgentRunRequest{
		BackendName: "qwen-acp",
		AgentID:     "coder-1",
		Prompt:      "implement the requested change",
		ProjectRoot: t.TempDir(),
		LaunchGate:  immediateLaunchGate,
		RuntimeConfig: models.Config{AgentTools: map[string]models.AgentToolConfig{
			"qwen-acp": {
				Backend:             string(providers.BackendACPX),
				Executable:          "acpx",
				PromptTransport:     string(providers.PromptTransportStdin),
				RequiredExecutables: []string{"acpx"},
				ContractKey:         "qwen",
				ACPXAgent:           "qwen",
				ACPXSessionName:     "liza-qwen-{{agentID}}",
				ACPXShowArgs:        []string{"--cwd", "{{projectRoot}}", "{{acpxAgent}}", "sessions", "show", "{{sessionName}}"},
				ACPXEnsureArgs:      []string{"--cwd", "{{projectRoot}}", "{{acpxAgent}}", "sessions", "ensure", "--name", "{{sessionName}}"},
				ACPXPromptArgs:      []string{"--cwd", "{{projectRoot}}", "--format", "json", "--approve-all", "{{acpxAgent}}", "prompt", "-s", "{{sessionName}}", "--file", "-"},
				ACPXEventMode:       "json",
			},
		}},
	}

	result, err := NewACPXAgent("").Run(context.Background(), req)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0", result.ExitCode)
	}
	if result.SessionID != "liza-qwen-coder-1" {
		t.Fatalf("SessionID = %q, want liza-qwen-coder-1", result.SessionID)
	}

	log := readTextForTest(t, logPath)
	for _, want := range []string{
		"ARGS:--cwd " + req.ProjectRoot + " qwen sessions ensure --name liza-qwen-coder-1",
		"ARGS:--cwd " + req.ProjectRoot + " --format json --approve-all qwen prompt -s liza-qwen-coder-1 --file -",
		"STDIN:implement the requested change",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("fake acpx log missing %q:\n%s", want, log)
		}
	}
}

func TestACPXAgentEnsureSessionFallbackUsesProjectRoot(t *testing.T) {
	binDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "acpx.log")
	writeFakeACPX(t, filepath.Join(binDir, "acpx"), logPath)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	req := LLMAgentRunRequest{
		BackendName: "custom-acp",
		AgentID:     "coder-1",
		Prompt:      "implement the requested change",
		ProjectRoot: t.TempDir(),
		LaunchGate:  immediateLaunchGate,
		RuntimeConfig: models.Config{AgentTools: map[string]models.AgentToolConfig{
			"custom-acp": {
				Backend:         string(providers.BackendACPX),
				Executable:      "acpx",
				PromptTransport: string(providers.PromptTransportStdin),
				ACPXAgent:       "custom",
				ACPXSessionName: "liza-custom-{{agentID}}",
				ACPXPromptArgs:  []string{"--cwd", "{{projectRoot}}", "--format", "json", "{{acpxAgent}}", "prompt", "-s", "{{sessionName}}", "--file", "-"},
				ACPXEventMode:   "json",
			},
		}},
	}

	result, err := NewACPXAgent("").Run(context.Background(), req)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0", result.ExitCode)
	}

	log := readTextForTest(t, logPath)
	want := "ARGS:--cwd " + req.ProjectRoot + " custom sessions ensure --name liza-custom-coder-1"
	if !strings.Contains(log, want) {
		t.Fatalf("fake acpx log missing fallback ensure args %q:\n%s", want, log)
	}
	if strings.Contains(log, "ARGS:--cwd  custom sessions ensure") {
		t.Fatalf("fake acpx log used empty cwd fallback:\n%s", log)
	}
}

func TestACPXAgentEnsureSessionFailsFastWithoutProjectRootOrEnsureArgs(t *testing.T) {
	binDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "acpx.log")
	writeFakeACPX(t, filepath.Join(binDir, "acpx"), logPath)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	req := LLMAgentRunRequest{
		BackendName: "custom-acp",
		AgentID:     "coder-1",
		Prompt:      "implement the requested change",
		ProjectRoot: "",
		LaunchGate:  immediateLaunchGate,
		RuntimeConfig: models.Config{AgentTools: map[string]models.AgentToolConfig{
			"custom-acp": {
				Backend:         string(providers.BackendACPX),
				Executable:      "acpx",
				PromptTransport: string(providers.PromptTransportStdin),
				ACPXAgent:       "custom",
				ACPXSessionName: "liza-custom-{{agentID}}",
				ACPXPromptArgs:  []string{"--cwd", "{{projectRoot}}", "--format", "json", "{{acpxAgent}}", "prompt", "-s", "{{sessionName}}", "--file", "-"},
				ACPXEventMode:   "json",
			},
		}},
	}

	result, err := NewACPXAgent("").Run(context.Background(), req)
	if err == nil {
		t.Fatal("Run() error = nil, want error for missing project root and ensure args")
	}
	if !strings.Contains(err.Error(), "acpx ensure args are required when project root is empty") {
		t.Fatalf("err = %v, want message about missing project root/ensure args", err)
	}
	if result.ExitCode != 1 {
		t.Fatalf("ExitCode = %d, want 1", result.ExitCode)
	}

	if _, statErr := os.Stat(logPath); statErr == nil {
		log := readTextForTest(t, logPath)
		if strings.Contains(log, "sessions ensure") {
			t.Fatalf("fake acpx log unexpectedly invoked sessions ensure with no project root:\n%s", log)
		}
	}
}

func TestACPXAgentRunUsesConfiguredDevinACPServerCommand(t *testing.T) {
	binDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "acpx.log")
	writeFakeACPX(t, filepath.Join(binDir, "acpx"), logPath)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	req := LLMAgentRunRequest{
		BackendName: "devin-acp",
		AgentID:     "coder-1",
		Prompt:      "implement the requested change",
		ProjectRoot: t.TempDir(),
		LaunchGate:  immediateLaunchGate,
		RuntimeConfig: models.Config{AgentTools: map[string]models.AgentToolConfig{
			"devin-acp": {
				Backend:             string(providers.BackendACPX),
				Executable:          "acpx",
				PromptTransport:     string(providers.PromptTransportStdin),
				RequiredExecutables: []string{"acpx", "devin"},
				ContractKey:         "devin",
				ACPXAgent:           "devin acp",
				ACPXSessionName:     "liza-devin-{{agentID}}",
				ACPXShowArgs:        []string{"--cwd", "{{projectRoot}}", "--agent", "{{acpxAgent}}", "sessions", "show", "{{sessionName}}"},
				ACPXEnsureArgs:      []string{"--cwd", "{{projectRoot}}", "--agent", "{{acpxAgent}}", "sessions", "ensure", "--name", "{{sessionName}}"},
				ACPXPromptArgs:      []string{"--cwd", "{{projectRoot}}", "--format", "json", "--approve-all", "--agent", "{{acpxAgent}}", "prompt", "-s", "{{sessionName}}", "--file", "-"},
				ACPXEventMode:       "json",
			},
		}},
	}

	agent := NewACPXAgent("")
	result, err := agent.Run(context.Background(), req)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0", result.ExitCode)
	}
	if result.SessionID != "liza-devin-coder-1-tool-results-v1" {
		t.Fatalf("SessionID = %q, want liza-devin-coder-1-tool-results-v1", result.SessionID)
	}

	log := readTextForTest(t, logPath)
	for _, want := range []string{
		"-- devin acp sessions ensure --name liza-devin-coder-1-tool-results-v1",
		"tool-result --root ",
		"DEVIN_PERMISSION_MODE=bypass",
		"acp-proxy --task-id ",
		"-- devin acp prompt -s liza-devin-coder-1-tool-results-v1 --file -",
		"--format json --approve-all --agent ",
		"STDIN:implement the requested change",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("fake acpx log missing %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, " devin sessions ") || strings.Contains(log, " devin prompt ") {
		t.Fatalf("fake acpx log used positional devin instead of raw devin acp command:\n%s", log)
	}
	// A second turn must reuse the same filtered session, not resurrect an old
	// unfiltered ACP child or continually recreate a fresh proxy session.
	t.Setenv("FAKE_ACPX_SESSION_EXISTS", "1")
	second, err := agent.Run(context.Background(), req)
	if err != nil || second.SessionID != result.SessionID {
		t.Fatalf("warm filtered session changed: %+v, %v", second, err)
	}
	warmLog := readTextForTest(t, logPath)
	if strings.Count(warmLog, "-- devin acp sessions ensure --name liza-devin-coder-1-tool-results-v1") != 2 {
		t.Fatalf("warm run changed idempotent session ensure: %s", warmLog)
	}
	if strings.Count(warmLog, "-- devin acp prompt -s liza-devin-coder-1-tool-results-v1 --file -") != 2 {
		t.Fatalf("warm run lost stable proxy: %s", warmLog)
	}

}

func TestACPXAgentMasksReturnedOutputAndEvents(t *testing.T) {
	binDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "acpx.log")
	writeFakeACPX(t, filepath.Join(binDir, "acpx"), logPath)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ANTHROPIC_API_KEY", "sk-acpx-secret")

	var events []LLMAgentEvent
	sink := LLMAgentEventFunc(func(_ context.Context, event LLMAgentEvent) {
		events = append(events, event)
	})

	result, err := NewACPXAgent("").Run(context.Background(), LLMAgentRunRequest{
		BackendName: "codex-acp",
		AgentID:     "coder-1",
		TaskID:      "task-acp",
		Prompt:      "emit secret",
		ProjectRoot: t.TempDir(),
		EventSink:   sink,
		LaunchGate:  immediateLaunchGate,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if strings.Contains(result.Output, "sk-acpx-secret") {
		t.Fatalf("Output leaked secret: %q", result.Output)
	}
	if !strings.Contains(result.Output, "***") {
		t.Fatalf("Output = %q, want masked secret placeholder", result.Output)
	}
	for _, event := range events {
		if strings.Contains(event.Message, "sk-acpx-secret") {
			t.Fatalf("event leaked secret: %#v", event)
		}
	}
}

func TestACPXAgentMasksReturnedErrors(t *testing.T) {
	binDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "acpx.log")
	writeFakeACPX(t, filepath.Join(binDir, "acpx"), logPath)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ANTHROPIC_API_KEY", "sk-acpx-secret")

	result, err := NewACPXAgent("").Run(context.Background(), LLMAgentRunRequest{
		BackendName: "codex-acp",
		AgentID:     "coder-1",
		TaskID:      "task-acp",
		Prompt:      "fail secret",
		ProjectRoot: t.TempDir(),
		LaunchGate:  immediateLaunchGate,
	})
	if err == nil {
		t.Fatal("Run() error = nil, want ACPX failure")
	}
	if strings.Contains(err.Error(), "sk-acpx-secret") {
		t.Fatalf("error leaked secret: %v", err)
	}
	if strings.Contains(result.Output, "sk-acpx-secret") {
		t.Fatalf("Output leaked secret: %q", result.Output)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("errors.As(*exec.ExitError) = false for %T: %v", err, err)
	}
}

func TestACPXAgentReturnsOnlyClassifiableProviderUnavailableDiagnostic(t *testing.T) {
	binDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "acpx.log")
	writeFakeACPX(t, filepath.Join(binDir, "acpx"), logPath)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ANTHROPIC_API_KEY", "sk-acpx-secret")

	tests := []struct {
		name                string
		backend             string
		prompt              string
		wantError           bool
		wantProviderFailure bool
		wantOutput          string
	}{
		{
			name:                "known Codex stderr failure",
			backend:             "codex-acp",
			prompt:              "provider unavailable",
			wantError:           true,
			wantProviderFailure: true,
			wantOutput:          ".codex/sessions",
		},
		{
			name:      "same diagnostic from wrong provider",
			backend:   "cursor-acp",
			prompt:    "provider unavailable",
			wantError: true,
		},
		{
			name:      "unrelated stderr failure",
			backend:   "codex-acp",
			prompt:    "unrelated failure",
			wantError: true,
		},
		{
			name:       "successful structured output",
			backend:    "codex-acp",
			prompt:     "successful output",
			wantOutput: "done from acpx",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := NewACPXAgent("").Run(context.Background(), LLMAgentRunRequest{
				BackendName: tt.backend,
				AgentID:     "coder-1",
				TaskID:      "task-acp",
				Prompt:      tt.prompt,
				ProjectRoot: t.TempDir(),
				LaunchGate:  immediateLaunchGate,
			})
			if (err != nil) != tt.wantError {
				t.Fatalf("Run() error = %v, wantError %t", err, tt.wantError)
			}
			if got := providersignal.DetectProviderUnavailable(result.Output, tt.backend); (got != nil) != tt.wantProviderFailure {
				t.Fatalf("DetectProviderUnavailable(Output, %q) = %+v, want detected %t; output=%q", tt.backend, got, tt.wantProviderFailure, result.Output)
			}
			if tt.wantOutput != "" && !strings.Contains(result.Output, tt.wantOutput) {
				t.Fatalf("Output = %q, want %q", result.Output, tt.wantOutput)
			}
			for _, forbidden := range []string{"sk-acpx-secret", "private transport context", "--approve-all"} {
				if strings.Contains(result.Output, forbidden) {
					t.Fatalf("Output exposed %q: %q", forbidden, result.Output)
				}
			}
		})
	}
}

// The size refusal reaches the supervisor as a bounded diagnostic only when the
// session answered nothing: later, the same text means the conversation grew.
func TestACPXAgentForwardsASizeRefusalOnlyBeforeAnyAnswer(t *testing.T) {
	binDir := t.TempDir()
	writeFakeACPX(t, filepath.Join(binDir, "acpx"), filepath.Join(t.TempDir(), "acpx.log"))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	for prompt, want := range map[string]string{
		"refused for size":                 "Input exceeds the maximum length of 1048576 characters",
		"refused for size after answering": "",
		"refused for size after a tool":    "",
	} {
		t.Run(prompt, func(t *testing.T) {
			result, err := NewACPXAgent("").Run(context.Background(), LLMAgentRunRequest{
				BackendName: "codex-acp",
				AgentID:     "coder-1",
				TaskID:      "task-acp",
				Prompt:      prompt,
				ProjectRoot: t.TempDir(),
				LaunchGate:  immediateLaunchGate,
			})
			if err == nil {
				t.Fatal("Run() error = nil, want the refusal")
			}
			if result.Output != want {
				t.Fatalf("Output = %q, want %q", result.Output, want)
			}
			if got := detectPromptRefusal("codex-acp", result.Output); got != want {
				t.Fatalf("detectPromptRefusal = %q, want %q", got, want)
			}
			// Withheld or not, the refusal is told apart from an unknown failure,
			// which counts against the provider (ADR-0263).
			if got := (sessionRun{result: result, err: err}).lastDiagnostic(); providersignal.DetectPromptTooLarge(got, "codex-acp") == "" {
				t.Fatalf("lastDiagnostic = %q, want the refusal", got)
			}
			if strings.Contains(err.Error(), "sk-acpx-secret") {
				t.Fatalf("error = %q, want only the provider's refusal added", err)
			}
		})
	}
}

// Whether a session worked is remembered across its turns: a refused session
// that is retried is still refused for its size, and one that worked is not.
func TestACPXAgentRemembersWhetherASessionWorked(t *testing.T) {
	binDir := t.TempDir()
	writeFakeACPX(t, filepath.Join(binDir, "acpx"), filepath.Join(t.TempDir(), "acpx.log"))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	agent := NewACPXAgent("")
	projectRoot := t.TempDir()
	for i, turn := range []struct {
		prompt        string
		warm, refusal bool
	}{
		{"refused for size", false, true},
		{"refused for size", true, true},
		{"successful without output", true, false},
		{"refused for size", true, true},
		{"successful output", true, false},
		{"refused for size", true, false},
	} {
		result, err := agent.Run(context.Background(), LLMAgentRunRequest{
			BackendName: "codex-acp",
			AgentID:     "coder-1",
			TaskID:      "task-acp",
			Prompt:      turn.prompt,
			ProjectRoot: projectRoot,
			LaunchGate:  immediateLaunchGate,
		})
		if failed := turn.prompt == "refused for size"; (err != nil) != failed {
			t.Fatalf("turn %d: err = %v, want failure %v", i, err, failed)
		}
		if result.WarmUsage != turn.warm {
			t.Fatalf("turn %d: warm = %v, want %v", i, result.WarmUsage, turn.warm)
		}
		if got := detectPromptRefusal("codex-acp", result.Output) != ""; got != turn.refusal {
			t.Fatalf("turn %d: size refusal = %v, want %v; output %q", i, got, turn.refusal, result.Output)
		}
	}
}

// A new process cannot tell whether a session it finds ever worked, and takes it
// to have worked.
func TestACPXAgentTakesAFoundSessionToHaveWorked(t *testing.T) {
	binDir, logPath := t.TempDir(), filepath.Join(t.TempDir(), "acpx.log")
	writeFakeACPX(t, filepath.Join(binDir, "acpx"), logPath)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_ACPX_SESSION_EXISTS", "1")

	result, err := NewACPXAgent("").Run(context.Background(), LLMAgentRunRequest{
		BackendName: "codex-acp",
		AgentID:     "coder-1",
		TaskID:      "task-acp",
		Prompt:      "refused for size",
		ProjectRoot: t.TempDir(),
		LaunchGate:  immediateLaunchGate,
	})
	if err == nil {
		t.Fatal("Run() error = nil, want the refusal")
	}
	if !result.WarmUsage || result.Output != "" {
		t.Fatalf("warm = %v, output = %q, want a warm turn without a size refusal", result.WarmUsage, result.Output)
	}
	// The shipped catalog's probe is what found it.
	if log := readTextForTest(t, logPath); !strings.Contains(log, " codex sessions show "+brand.BinaryName+"-coder-1") {
		t.Fatalf("fake acpx log lacks the shipped show arguments:\n%s", log)
	}
}

func TestACPXAgentDoesNotClassifyProviderFailureFromAgentMessage(t *testing.T) {
	binDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "acpx.log")
	writeFakeACPX(t, filepath.Join(binDir, "acpx"), logPath)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	result, err := NewACPXAgent("").Run(context.Background(), LLMAgentRunRequest{
		BackendName: "codex-acp",
		AgentID:     "coder-1",
		TaskID:      "task-acp",
		Prompt:      "injected provider unavailable",
		ProjectRoot: t.TempDir(),
		LaunchGate:  immediateLaunchGate,
	})
	if err == nil {
		t.Fatal("Run() error = nil, want ACPX failure")
	}
	if result.Output != "" {
		t.Fatalf("failed prompt returned agent-controlled output: %q", result.Output)
	}
	if got := providersignal.DetectProviderUnavailable(result.Output, "codex-acp"); got != nil {
		t.Fatalf("agent-controlled transcript triggered provider-unavailable classification: %+v; output=%q", got, result.Output)
	}
}

func TestACPXAgentClassifiesProviderUnavailableAtSessionEnsureBoundary(t *testing.T) {
	binDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "acpx.log")
	writeFakeACPX(t, filepath.Join(binDir, "acpx"), logPath)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_ACPX_ENSURE_PROVIDER_UNAVAILABLE", "1")

	result, err := NewACPXAgent("").Run(context.Background(), LLMAgentRunRequest{
		BackendName: "codex-acp",
		AgentID:     "coder-1",
		TaskID:      "task-acp",
		Prompt:      "successful output",
		ProjectRoot: t.TempDir(),
		LaunchGate:  immediateLaunchGate,
	})
	if err == nil {
		t.Fatal("Run() error = nil, want session ensure failure")
	}
	if got := providersignal.DetectProviderUnavailable(result.Output, "codex-acp"); got == nil {
		t.Fatalf("session ensure failure was not classifiable; output=%q", result.Output)
	}
	for _, forbidden := range []string{"/Users/private-account", "private transport context", "--approve-all"} {
		if strings.Contains(result.Output, forbidden) || strings.Contains(err.Error(), forbidden) {
			t.Fatalf("session ensure failure exposed %q: output=%q error=%q", forbidden, result.Output, err)
		}
	}
}

func TestACPXAgentTreatsQuotaMessageAsFailure(t *testing.T) {
	binDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "acpx.log")
	writeFakeACPX(t, filepath.Join(binDir, "acpx"), logPath)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	result, err := NewACPXAgent("").Run(context.Background(), LLMAgentRunRequest{
		BackendName: "cursor-acp",
		AgentID:     "coder-1",
		TaskID:      "task-acp",
		Prompt:      "cursor quota",
		ProjectRoot: t.TempDir(),
		LaunchGate:  immediateLaunchGate,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.ExitCode == 0 {
		t.Fatalf("ExitCode = 0, want non-zero for quota message; output=%q", result.Output)
	}
	if !strings.Contains(result.Output, "Upgrade your plan to continue") {
		t.Fatalf("Output = %q, want Cursor quota message", result.Output)
	}
}

func TestACPXAgentDetectsQuotaWithUnderlyingAgentName(t *testing.T) {
	binDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "acpx.log")
	writeFakeACPX(t, filepath.Join(binDir, "acpx"), logPath)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	result, err := NewACPXAgent("").Run(context.Background(), LLMAgentRunRequest{
		BackendName: "codex-acp",
		AgentID:     "coder-1",
		TaskID:      "task-acp",
		Prompt:      "codex quota",
		ProjectRoot: t.TempDir(),
		LaunchGate:  immediateLaunchGate,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.ExitCode == 0 {
		t.Fatalf("ExitCode = 0, want non-zero for quota message; output=%q", result.Output)
	}
	if !strings.Contains(result.Output, "You've hit your usage limit") {
		t.Fatalf("Output = %q, want Codex quota message", result.Output)
	}
}

func TestACPXAgentRunInteractiveDelegatesToUnderlyingCLI(t *testing.T) {
	binDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "cursor-agent.log")
	writeFakeExecutable(t, filepath.Join(binDir, "cursor-agent"), logPath)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	exitCode, err := NewACPXAgent("").RunInteractive(context.Background(), LLMAgentInteractiveRequest{
		BackendName: "cursor-acp",
		AgentID:     "coder-1",
		ProjectRoot: t.TempDir(),
		LaunchGate:  immediateLaunchGate,
	})
	if err != nil {
		t.Fatalf("RunInteractive() error = %v", err)
	}
	if exitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0", exitCode)
	}

	log := readTextForTest(t, logPath)
	for _, want := range []string{
		"ARGS:",
		"ENV_LIZA_AGENT_ID:coder-1",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("fake cursor-agent log missing %q:\n%s", want, log)
		}
	}
}

func TestInteractiveExecutableForACPXEmptyAgentIsUnsupported(t *testing.T) {
	if got := interactiveExecutableForACPX(agentlaunch.LaunchPlan{}); got != "" {
		t.Fatalf("interactiveExecutableForACPX(empty) = %q, want empty", got)
	}
	if got := interactiveExecutableForACPX(agentlaunch.LaunchPlan{ACPXAgent: "   "}); got != "" {
		t.Fatalf("interactiveExecutableForACPX(whitespace) = %q, want empty", got)
	}
}

func TestACPXAgentDetectsPersistedWarmSession(t *testing.T) {
	binDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "acpx.log")
	writeFakeACPX(t, filepath.Join(binDir, "acpx"), logPath)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_ACPX_SESSION_EXISTS", "1")

	result, err := NewACPXAgent("").Run(context.Background(), LLMAgentRunRequest{
		BackendName: "codex-acp",
		AgentID:     "coder-1",
		TaskID:      "task-acp",
		Prompt:      "implement the requested change",
		ProjectRoot: t.TempDir(),
		LaunchGate:  immediateLaunchGate,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !result.WarmUsage {
		t.Fatal("WarmUsage = false, want true for existing ACPX session")
	}
}

func TestACPXAgentRunStreamsOutputToLogsEventsAndProgress(t *testing.T) {
	binDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "acpx.log")
	writeFakeACPX(t, filepath.Join(binDir, "acpx"), logPath)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	outputsDir := t.TempDir()
	progressCh := make(chan struct{}, 4)
	ctx, cancelRun := context.WithCancel(withExecutionProgressCallback(context.Background(), func() {
		select {
		case progressCh <- struct{}{}:
		default:
		}
	}))

	var mu sync.Mutex
	var events []LLMAgentEvent
	sink := LLMAgentEventFunc(func(_ context.Context, event LLMAgentEvent) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, event)
	})

	type runResult struct {
		result LLMAgentRunResult
		err    error
	}
	done := make(chan runResult, 1)
	var runDone sync.WaitGroup
	runDone.Add(1)
	go func() {
		defer runDone.Done()
		result, err := NewACPXAgent(outputsDir).Run(ctx, LLMAgentRunRequest{
			BackendName: "codex-acp",
			AgentID:     "coder-1",
			TaskID:      "task-acp",
			Prompt:      "stream output",
			ProjectRoot: t.TempDir(),
			EventSink:   sink,
			LaunchGate:  immediateLaunchGate,
		})
		done <- runResult{result: result, err: err}
	}()

	// Every assertion below ends the test on the spot when it fails. Without
	// this the agent goroutine outlives the test, and it reads process-wide
	// brand values that a later test in this package mutates and restores —
	// a data race reported against that unrelated test, far from its cause.
	t.Cleanup(func() {
		cancelRun()
		runDone.Wait()
	})

	select {
	case <-progressCh:
	case result := <-done:
		t.Fatalf("Run() completed before streaming progress; result=%+v err=%v", result.result, result.err)
	case <-time.After(30 * time.Second):
		// Generous because this waits on a real process to start and stream:
		// the previous two seconds were enough when the machine was idle and
		// not when the rest of the suite was running beside it.
		t.Fatal("timed out waiting for streamed ACPX progress")
	}

	run := <-done
	if run.err != nil {
		t.Fatalf("Run() error = %v", run.err)
	}
	if run.result.Output != "first streamed chunksecond streamed chunk" {
		t.Fatalf("Output = %q, want streamed chunks", run.result.Output)
	}
	wantUsage := LLMAgentUsage{InputTokens: 321, OutputTokens: 11, CachedReadTokens: 99, Source: usageSourceACPX}
	if !reflect.DeepEqual(run.result.Usage, wantUsage) {
		t.Fatalf("Usage = %+v, want %+v", run.result.Usage, wantUsage)
	}

	stdoutLog := readSingleGlobForTest(t, filepath.Join(outputsDir, "coder-1-*.txt"))
	for _, want := range []string{"first streamed chunk", "second streamed chunk", `"inputTokens":321`} {
		if !strings.Contains(stdoutLog, want) {
			t.Fatalf("stdout log missing %q:\n%s", want, stdoutLog)
		}
	}
	stderrLog := readSingleGlobForTest(t, filepath.Join(outputsDir, "coder-1-*.err"))
	if !strings.Contains(stderrLog, "streamed stderr diagnostic") {
		t.Fatalf("stderr log missing diagnostic:\n%s", stderrLog)
	}

	mu.Lock()
	defer mu.Unlock()
	if countLLMAgentEvents(events, LLMAgentEventMessage) != 2 {
		t.Fatalf("message event count = %d, want 2; events=%#v", countLLMAgentEvents(events, LLMAgentEventMessage), events)
	}
	if !hasLLMAgentEvent(events, LLMAgentEventUsage) {
		t.Fatal("missing usage event")
	}
	if !hasLLMAgentEvent(events, LLMAgentEventCompleted) {
		t.Fatal("missing completed event")
	}
}

func writeFakeACPX(t *testing.T, path, logPath string) {
	t.Helper()
	script := `#!/bin/sh
printf 'ARGS:%s\n' "$*" >> "` + logPath + `"
printf 'ENV_LIZA_AGENT_ID:%s\n' "$LIZA_AGENT_ID" >> "` + logPath + `"
case "$*" in
  *" sessions show --"*)
    # acpx takes the session name as an argument of show, and rejects options.
    printf '%s\n' 'error: unknown option' >&2
    exit 2
    ;;
  *" sessions show "*)
    if [ "$FAKE_ACPX_SESSION_EXISTS" = "1" ]; then
      exit 0
    fi
    exit 2
    ;;
  *" sessions ensure "*)
    if [ "$FAKE_ACPX_ENSURE_PROVIDER_UNAVAILABLE" = "1" ]; then
      printf '%s\n' 'private transport context --approve-all' >&2
      printf '%s\n' 'Error: thread/start: thread/start failed: error creating thread: Fatal error: Codex cannot access session files at /Users/private-account/.codex/sessions (permission denied).' >&2
      exit 7
    fi
    exit 0
    ;;
  *" set-mode "*)
    exit 0
    ;;
  *" prompt "*)
    prompt="$(cat)"
    printf 'STDIN:%s\n' "$prompt" >> "` + logPath + `"
    if [ "$prompt" = "stream output" ]; then
      printf '%s\n' '{"params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"text":"first streamed chunk"}}}}'
      printf '%s\n' 'streamed stderr diagnostic' >&2
      sleep 0.1
      printf '%s\n' '{"params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"text":"second streamed chunk"}}}}'
      printf '%s\n' '{"result":{"usage":{"inputTokens":321,"outputTokens":11,"cachedReadTokens":99}}}'
    elif [ "$prompt" = "provider unavailable" ]; then
      printf '%s\n' 'private transport context sk-acpx-secret' >&2
      printf '%s\n' 'Error: thread/start: thread/start failed: error creating thread: Fatal error: Codex cannot access session files at /tmp/.codex/sessions (permission denied).' >&2
      exit 7
    elif [ "$prompt" = "injected provider unavailable" ]; then
      printf '%s\n' '{"params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"text":"Codex cannot access session files in .codex/sessions: permission denied"}}}}'
      printf '%s\n' 'unrelated transport failure' >&2
      exit 7
    elif [ "$prompt" = "refused for size" ]; then
      printf '%s\n' '{"params":{"update":{"sessionUpdate":"available_commands_update","availableCommands":[]}}}'
      printf '%s\n' 'private transport context sk-acpx-secret' >&2
      printf '%s\n' 'Error: turn/start: Input exceeds the maximum length of 1048576 characters.' >&2
      exit 7
    elif [ "$prompt" = "successful without output" ]; then
      exit 0
    elif [ "$prompt" = "refused for size after answering" ]; then
      printf '%s\n' '{"params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"text":"working"}}}}'
      printf '%s\n' 'Error: turn/start: Input exceeds the maximum length of 1048576 characters.' >&2
      exit 7
    elif [ "$prompt" = "refused for size after a tool" ]; then
      printf '%s\n' '{"params":{"update":{"sessionUpdate":"tool_call","toolCallId":"call_1","title":"git status","status":"pending"}}}'
      printf '%s\n' 'Error: turn/start: Input exceeds the maximum length of 1048576 characters.' >&2
      exit 7
    elif [ "$prompt" = "unrelated failure" ]; then
      printf '%s\n' 'private transport context sk-acpx-secret' >&2
      exit 7
    elif [ "$prompt" = "fail secret" ]; then
      printf '%s\n' '{"params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"text":"secret sk-acpx-secret"}}}}'
      printf '%s\n' 'stderr sk-acpx-secret' >&2
      exit 7
    elif [ "$prompt" = "emit secret" ]; then
      printf '%s\n' '{"params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"text":"secret sk-acpx-secret"}}}}'
    elif [ "$prompt" = "cursor quota" ]; then
      printf '%s\n' '{"params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"text":"\n\nUpgrade your plan to continue"}}}}'
    elif [ "$prompt" = "codex quota" ]; then
      printf '%s\n' '{"params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"text":"You'\''ve hit your usage limit. Upgrade to Pro."}}}}'
    else
      printf '%s\n' '{"params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"text":"done from acpx"}}}}'
    fi
    if [ "$prompt" != "stream output" ]; then
      printf '%s\n' '{"result":{"usage":{"inputTokens":123,"outputTokens":7,"cachedReadTokens":42}}}'
    fi
    exit 0
    ;;
  *)
    exit 2
    ;;
esac
`
	testhelpers.WriteShellStub(t, path, script)
}

func writeFakeExecutable(t *testing.T, path, logPath string) {
	t.Helper()
	script := `#!/bin/sh
printf 'ARGS:%s\n' "$*" >> "` + logPath + `"
printf 'ENV_LIZA_AGENT_ID:%s\n' "$LIZA_AGENT_ID" >> "` + logPath + `"
exit 0
`
	testhelpers.WriteShellStub(t, path, script)
}

func readTextForTest(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func readSingleGlobForTest(t *testing.T, pattern string) string {
	t.Helper()
	matches, err := filepath.Glob(pattern)
	if err != nil {
		t.Fatalf("glob %s: %v", pattern, err)
	}
	if len(matches) != 1 {
		t.Fatalf("glob %s matched %d files: %v", pattern, len(matches), matches)
	}
	return readTextForTest(t, matches[0])
}

func assertLogOrder(t *testing.T, log string, ordered ...string) {
	t.Helper()
	offset := 0
	for _, want := range ordered {
		idx := strings.Index(log[offset:], want)
		if idx < 0 {
			t.Fatalf("log missing %q after offset %d:\n%s", want, offset, log)
		}
		offset += idx + len(want)
	}
}

func hasLLMAgentEvent(events []LLMAgentEvent, kind LLMAgentEventKind) bool {
	for _, event := range events {
		if event.Kind == kind {
			return true
		}
	}
	return false
}

func countLLMAgentEvents(events []LLMAgentEvent, kind LLMAgentEventKind) int {
	count := 0
	for _, event := range events {
		if event.Kind == kind {
			count++
		}
	}
	return count
}

func allLLMAgentEventsHaveTask(events []LLMAgentEvent, taskID string) bool {
	for _, event := range events {
		if event.TaskID != taskID {
			return false
		}
	}
	return true
}

// TestACPXAgentUsageEventSingle pins the one-usage-event-per-run contract the
// supervisor usage sink depends on: exactly one record must be written per
// provider turn, on the successful and on the failing prompt path alike.
func TestACPXAgentUsageEventSingle(t *testing.T) {
	cases := []struct {
		name      string
		prompt    string
		wantErr   bool
		wantUsage LLMAgentUsage
	}{
		{name: "success", prompt: "implement the requested change", wantUsage: LLMAgentUsage{InputTokens: 123, OutputTokens: 7, CachedReadTokens: 42, Source: usageSourceACPX}},
		{name: "prompt_failure", prompt: "unrelated failure", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			binDir := t.TempDir()
			writeFakeACPX(t, filepath.Join(binDir, "acpx"), filepath.Join(t.TempDir(), "acpx.log"))
			t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

			// The provider's output reader emits message chunks from its own
			// goroutine, so the recorder must be synchronized.
			var mu sync.Mutex
			var events []LLMAgentEvent
			sink := LLMAgentEventFunc(func(_ context.Context, event LLMAgentEvent) {
				mu.Lock()
				defer mu.Unlock()
				events = append(events, event)
			})
			result, err := NewACPXAgent("").Run(context.Background(), LLMAgentRunRequest{
				BackendName: "codex-acp",
				AgentID:     "coder-1",
				TaskID:      "task-acp",
				Prompt:      tc.prompt,
				ProjectRoot: t.TempDir(),
				EventSink:   sink,
				LaunchGate:  immediateLaunchGate,
			})
			if (err != nil) != tc.wantErr {
				t.Fatalf("Run() error = %v, wantErr = %v", err, tc.wantErr)
			}
			if !reflect.DeepEqual(result.Usage, tc.wantUsage) {
				t.Fatalf("Usage = %+v, want %+v", result.Usage, tc.wantUsage)
			}
			mu.Lock()
			defer mu.Unlock()
			if got := countLLMAgentEvents(events, LLMAgentEventUsage); got != 1 {
				t.Fatalf("usage event count = %d, want exactly one per run: %#v", got, events)
			}
			if got := countLLMAgentEvents(events, LLMAgentEventCompleted); got != 1 {
				t.Fatalf("completed event count = %d, want exactly one per run: %#v", got, events)
			}
		})
	}
}
