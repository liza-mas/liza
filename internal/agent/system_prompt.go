package agent

import (
	"slices"
	"strings"

	"github.com/liza-mas/liza/internal/agentlaunch"
	"github.com/liza-mas/liza/internal/brand"
)

// systemPromptContractsEnv sets the variables that let a session (and,
// separately, its subagents) past enforce-init.sh and drop session-context.sh's
// read instruction, only when the launch injected those contracts, and name the
// GUARDRAILS.md among them; inherited values are removed otherwise. The zero
// plan injects nothing.
func systemPromptContractsEnv(base []string, plan agentlaunch.LaunchPlan) []string {
	name := brand.EnvName("SYSTEM_PROMPT_CONTRACTS")
	guardrailsName := brand.EnvName("SYSTEM_PROMPT_GUARDRAILS_SHA256")
	subagentName := brand.EnvName("SUBAGENT_SYSTEM_PROMPT_CONTRACTS")
	out := slices.DeleteFunc(slices.Clone(base), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return key == name || key == guardrailsName || key == subagentName
	})
	if plan.SystemPromptContracts {
		out = append(out, name+"=1")
	}
	if plan.SystemPromptGuardrailsSHA256 != "" {
		out = append(out, guardrailsName+"="+plan.SystemPromptGuardrailsSHA256)
	}
	if plan.SubagentSystemPromptContracts {
		out = append(out, subagentName+"=1")
	}
	return out
}

// logSystemPromptFallback records why a lane that would get the contracts in
// its system prompt by default keeps the forced reads, so a project that
// silently lost the injection (a gate script to refresh, contracts that no
// longer build or no longer fit Codex's argument) can see the cause.
func logSystemPromptFallback(plan agentlaunch.LaunchPlan, agentID string) {
	if plan.SystemPromptFallback == "" {
		return
	}
	GetLogger().Info("Lane keeps the forced contract reads", "agent_id", agentID, "reason", plan.SystemPromptFallback)
}
