package providersignal

import (
	"regexp"

	"github.com/liza-mas/liza/internal/agentlaunch"
)

// promptTooLargePatterns are the texts each provider prints when it refuses an
// input for its size. Codex counts characters and refuses the turn before it
// starts (its input_too_large error); Claude Code's come from its error
// reference.
var promptTooLargePatterns = map[string]*regexp.Regexp{
	"codex":  regexp.MustCompile(`Input exceeds the maximum length of(?: \d{1,12} characters)?|input_too_large`),
	"claude": regexp.MustCompile(`Prompt is too long|Input is too long for requested model|Request too large`),
}

// DetectPromptTooLarge returns the provider's words saying the input was
// refused for its size, or "" when the output has none. It returns only the
// words it matched, so the result is short, carries nothing else from the
// line, and is recognized again when a backend passes it on as its output.
// Claude prints the same text when a long conversation outgrows its context
// window, so the caller decides whether the session had started working.
func DetectPromptTooLarge(output, cliName string) string {
	pattern := promptTooLargePatterns[agentlaunch.ACPXAgentName(cliName)]
	if pattern == nil {
		return ""
	}
	for _, line := range DiagnosticLines(output) {
		if refusal := pattern.FindString(line); refusal != "" {
			return refusal
		}
	}
	return ""
}
