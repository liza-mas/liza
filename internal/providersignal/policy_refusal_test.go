package providersignal

import "testing"

func TestDetectPolicyRefusal(t *testing.T) {
	t.Parallel()

	const refusal = "This content was flagged for possible cybersecurity risk. If this seems wrong, try rephrasing your request."
	errorEvent := func(message string) string { return `{"type":"error","message":"` + message + `"}` }
	turnFailed := func(message string) string { return `{"type":"turn.failed","error":{"message":"` + message + `"}}` }
	claudeResult := func(message string) string {
		return `{"type":"result","subtype":"success","is_error":true,"result":"` + message + `"}`
	}

	for _, tc := range []struct{ name, cli, events, want string }{
		{"codex error", "codex", errorEvent(refusal), "possible cybersecurity risk"},
		{"codex turn.failed", "codex", turnFailed(refusal), "possible cybersecurity risk"},
		{"codex over ACP", "codex-acp", errorEvent(refusal), "possible cybersecurity risk"},
		{"codex fallback text", "codex", turnFailed("This request has been flagged for possible cybersecurity risk."), "possible cybersecurity risk"},
		{"codex biological", "codex", turnFailed("This content was flagged for possible biological risk."), "possible biological risk"},
		{"codex limited content, typographic quote", "codex", turnFailed("Invalid prompt: we’ve limited access to this content for safety reasons."), "content limited for safety reasons"},
		{"after tool activity", "codex", `{"type":"item.completed","item":{"type":"tool_call","tool":"exec"}}` + "\n" + turnFailed(refusal) + "\n", "possible cybersecurity risk"},
		{"claude", "claude", claudeResult(`API Error: Opus 4.6 can't help with this. Start a new session to continue.\n\nlearn more: https://www.anthropic.com/legal/aup`), "usage policy check"},
		{"claude, no model recorded", "claude", claudeResult("API Error: Claude can't help with this. Start a new session to continue."), "usage policy check"},

		{"plain line", "codex", refusal, ""},
		{"agent message", "codex", `{"type":"item.completed","item":{"type":"agent_message","text":"` + refusal + `"}}`, ""},
		{"command output", "codex", `{"type":"item.completed","item":{"type":"command_execution","aggregated_output":"{\"type\":\"error\",\"message\":\"` + refusal + `\"}"}}`, ""},
		{"codex's own warning item", "codex", `{"type":"item.completed","item":{"type":"error","message":"` + refusal + `"}}`, ""},
		{"error that quotes a refusal", "codex", errorEvent("stream disconnected after: " + refusal), ""},
		{"later line of an error", "codex", errorEvent(`stream disconnected\n` + refusal), ""},
		{"cut event", "codex", `{"type":"error","message":"` + refusal, ""},
		{"account notice", "codex", errorEvent("Your account was flagged for potentially high-risk cyber activity"), ""},
		{"quota", "codex", errorEvent("You've hit your usage limit."), ""},
		{"size", "codex", turnFailed("Input exceeds the maximum length of 1048576 characters."), ""},
		{"other failure", "codex", turnFailed("service degraded"), ""},
		{"no output", "codex", "", ""},
		{"another provider's text", "claude", errorEvent(refusal), ""},
		{"claude answer without is_error", "claude", `{"type":"result","is_error":false,"result":"API Error: Claude can't help with this."}`, ""},
		{"claude outage", "claude", claudeResult("API Error: Server is temporarily limiting requests (not your usage limit)"), ""},
		{"unclassified provider", "gemini", errorEvent(refusal), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := DetectPolicyRefusal(tc.events, tc.cli); got != tc.want {
				t.Fatalf("DetectPolicyRefusal = %q, want %q", got, tc.want)
			}
		})
	}
}
