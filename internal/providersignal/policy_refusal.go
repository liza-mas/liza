package providersignal

import (
	"regexp"

	"github.com/liza-mas/liza/internal/agentlaunch"
)

type policyRefusalPattern struct {
	pattern *regexp.Regexp
	// wording is what we say about the refusal. The provider's own text names
	// accounts and links, and stays in the agent logs.
	wording string
}

// policyRefusalPatterns are the messages with which each provider refuses the
// content of a request under its usage policy, anchored at the start: a message
// that quotes a refusal is not one. Codex reports the text alone, without its
// error code. Its texts are those of codex-cli 0.180.0 and of the refusals of
// DEV-1320; Claude Code's comes from its error reference.
var policyRefusalPatterns = map[string][]policyRefusalPattern{
	"codex": {
		{regexp.MustCompile(`^This (?:content|request) (?:was|has been) flagged for possible cybersecurity risk\b`), "possible cybersecurity risk"},
		{regexp.MustCompile(`^This (?:content|request) (?:was|has been) flagged for possible biological risk\b`), "possible biological risk"},
		{regexp.MustCompile(`^Invalid prompt: we've limited access to this content for safety reasons\b`), "content limited for safety reasons"},
	},
	"claude": {
		{regexp.MustCompile(`^API Error: [^.\n]{1,60}(?:\.\d+)? can't help with this\.`), "usage policy check"},
	},
}

// DetectPolicyRefusal returns our wording for the policy refusal among a
// provider's events, or "" when there is none. events must be a stream on which
// the provider prints its own events, never one that can also hold what the
// session quoted: the same line in plain output proves nothing.
func DetectPolicyRefusal(events, cliName string) string {
	patterns := policyRefusalPatterns[agentlaunch.ACPXAgentName(cliName)]
	if patterns == nil {
		return ""
	}
	for _, message := range errorEventMessages(events) {
		for _, p := range patterns {
			if p.pattern.MatchString(message) {
				return p.wording
			}
		}
	}
	return ""
}
