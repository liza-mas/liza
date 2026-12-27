package agentlaunch

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/embedded"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/providers"
)

// systemPromptProvider returns "claude" or "codex" when a launch of tool must
// carry the multi-agent contracts in its system prompt: the session has an
// agent ID, the tool is a direct CLI that accepts an injected system prompt,
// and the project did not opt out with `use-system-prompt --revert`. This is
// the default. Everything else keeps the forced-read path.
//
// A project that opted in (marker present) always injects, so a broken
// bundle fails the launch loudly. Without the marker the injection is a
// default, so it falls back to the forced reads wherever it cannot work.
func systemPromptProvider(req LaunchPlanRequest, toolName string, tool models.AgentToolConfig) string {
	provider, _ := systemPromptDecision(req, toolName, tool)
	return provider
}

// systemPromptDecision is systemPromptProvider with, when a default launch
// falls back to the forced reads, the reason it did, for the launch to log.
func systemPromptDecision(req LaunchPlanRequest, toolName string, tool models.AgentToolConfig) (provider, fallback string) {
	projectRoot := req.ProjectRoot
	if req.AgentID == "" || projectRoot == "" || embedded.SystemPromptOptedOut(projectRoot) {
		return "", ""
	}
	if backend := strings.TrimSpace(tool.Backend); backend != "" && backend != string(providers.BackendCLI) {
		return "", ""
	}
	key := strings.TrimSpace(tool.ProviderKey)
	if key == "" {
		key = toolName
	}
	// Windows caps a whole command line at 32,767 characters, below the
	// contracts Codex would carry in argv; it keeps the forced reads there.
	if key != "claude" && (key != "codex" || runtime.GOOS == "windows") {
		return "", ""
	}
	if embedded.SystemPromptModeEnabled(projectRoot) {
		return key, ""
	}
	if reason := defaultInjectionBlocker(req, key, toolName, tool); reason != "" {
		return "", reason
	}
	return key, ""
}

// defaultInjectionBlocker returns why a project that did not opt in cannot get
// the contracts injected for provider, or "" when it can. The bundles must build (a missing
// global contract would otherwise fail a launch that used to work), Codex's
// must fit in one argument and must not displace the user's own instructions,
// and the provider's installed gate scripts must honour the bypass. A script
// that predates it would still force the reads that the bootstrap prompt no
// longer asks for.
func defaultInjectionBlocker(req LaunchPlanRequest, provider, toolName string, tool models.AgentToolConfig) string {
	projectRoot := req.ProjectRoot
	if reason := staleGateReason(projectRoot, provider); reason != "" {
		return reason
	}
	content, _, err := embedded.BuildSystemPrompt(projectRoot, embedded.SystemPromptModeMultiAgent)
	if err != nil {
		return fmt.Sprintf("the multi-agent contracts do not build: %v", err)
	}
	if provider == "codex" {
		if reason := codexInstructionsConflict(req, toolName, tool); reason != "" {
			return reason
		}
		if size := len(codexDeveloperInstructions(content)); size >= maxCodexArgBytes {
			return fmt.Sprintf("the contracts (%d bytes) exceed Codex's %d-byte argument limit; shorten GUARDRAILS.md", size, maxCodexArgBytes)
		}
		return ""
	}
	if reason := claudePromptFileConflict(req, toolName, tool); reason != "" {
		return reason
	}
	if _, _, err := embedded.BuildSystemPrompt(projectRoot, embedded.SystemPromptModeSubagent); err != nil {
		return fmt.Sprintf("the subagent contracts do not build: %v", err)
	}
	return ""
}

// staleGateReason returns why provider's installed gate scripts would still force
// the reads on an injected session, or "" when they honour the bypass.
func staleGateReason(projectRoot, provider string) string {
	hookDir := filepath.Join("."+provider, "hooks")
	if embedded.GateHooksHonourBypass(projectRoot, hookDir) {
		return ""
	}
	return fmt.Sprintf("an installed gate script in %s predates the system-prompt bypass; run %s refresh-project, or replace the script if it is a link", hookDir, brand.RuntimeValues().BinaryName)
}

// codexDeveloperInstructions is the -c value that carries content to Codex.
func codexDeveloperInstructions(content []byte) string {
	return codexInstructionsKey + "=" + tomlBasicString(string(content))
}

// SystemPromptContractsApply reports whether the launch req describes puts the
// contracts in the agent's system prompt, so its bootstrap prompt must not ask it
// to read them. req needs no prompt, prompt file or outputs directory.
func SystemPromptContractsApply(req LaunchPlanRequest) bool {
	toolName := strings.TrimSpace(req.ToolName)
	tool, ok := AgentToolRegistry(req.RuntimeConfig)[toolName]
	return ok && systemPromptProvider(req, toolName, tool) != ""
}

// injectSystemPromptArgs adds the contract injection for provider.
//
// claude appends to its default system prompt (keeping its tool instructions)
// and moves cwd/env/git status out of it so the prefix is identical across agents.
// Its subagents do not inherit that prompt, so a -p run gives them subagent.md
// through their own flag (DEV-954); forks reuse the parent prompt instead.
// codex gets an additive developer message; a -c before the subcommand is a
// root-level override, the same place model flags go.
// write is false for an explanation: the file is built in memory, not refreshed.
// subagents adds claude's subagent file.
// It also returns the sha256 of the GUARDRAILS.md in the injected contracts,
// empty when they hold none.
func injectSystemPromptArgs(args []string, provider, projectRoot string, write, subagents bool) ([]string, string, error) {
	// Only an opted-in project gets here with a stale gate: the default fell back.
	if reason := staleGateReason(projectRoot, provider); reason != "" {
		return nil, "", errors.New(reason)
	}
	mode := embedded.SystemPromptModeMultiAgent
	path := embedded.SystemPromptFilePath(projectRoot, mode)
	var content []byte
	var sources map[string]string
	var err error
	if write {
		path, content, sources, err = embedded.EnsureSystemPromptFile(projectRoot, mode)
	} else {
		content, sources, err = embedded.BuildSystemPrompt(projectRoot, mode)
	}
	if err != nil {
		return nil, "", err
	}
	guardrailsSHA256 := sources["GUARDRAILS.md"]
	if provider == "claude" {
		args = append(args, "--append-system-prompt-file", path, "--exclude-dynamic-system-prompt-sections")
		if !subagents {
			return args, guardrailsSHA256, nil
		}
		subagentPath := embedded.SystemPromptFilePath(projectRoot, embedded.SystemPromptModeSubagent)
		if write {
			if subagentPath, _, _, err = embedded.EnsureSystemPromptFile(projectRoot, embedded.SystemPromptModeSubagent); err != nil {
				return nil, "", err
			}
		} else if _, _, err = embedded.BuildSystemPrompt(projectRoot, embedded.SystemPromptModeSubagent); err != nil {
			return nil, "", err
		}
		return append(args, "--append-subagent-system-prompt-file", subagentPath), guardrailsSHA256, nil
	}
	// Codex has no file key that adds instructions (model_instructions_file
	// replaces its own), so the contracts travel as one argv string.
	if setsCodexInstructions(args) {
		return nil, "", fmt.Errorf("the codex arguments set %s, which would replace the contracts; remove it from agent_tools or run `%s use-system-prompt --revert`", codexInstructionsKey, brand.RuntimeValues().BinaryName)
	}
	value := codexDeveloperInstructions(content)
	if len(value) >= maxCodexArgBytes {
		return nil, "", fmt.Errorf("%s is too large for a codex argument (%d bytes, limit %d on Linux); shorten GUARDRAILS.md or run `%s use-system-prompt --revert`", path, len(value), maxCodexArgBytes, brand.RuntimeValues().BinaryName)
	}
	return append([]string{"-c", value}, args...), guardrailsSHA256, nil
}

// maxCodexArgBytes is Linux MAX_ARG_STRLEN (32 pages): one execve argument,
// NUL included, must stay below it. Enforced on every OS so a project that
// launches on macOS also launches on a Linux host.
const maxCodexArgBytes = 32 * 4096

// tomlBasicString quotes s as a TOML basic string, so codex parses -c values
// exactly instead of falling back to a raw literal.
func tomlBasicString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + len(s)/16 + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				b.WriteString(`\u00`)
				b.WriteByte("0123456789abcdef"[r>>4])
				b.WriteByte("0123456789abcdef"[r&0xf])
				continue
			}
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
