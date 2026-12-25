package providersignal

import (
	"strings"
	"testing"
)

func TestDetectPromptTooLarge(t *testing.T) {
	t.Parallel()

	const codex = "Error: turn/start failed: Input exceeds the maximum length of 1048576 characters."
	const canonical = "Input exceeds the maximum length of 1048576 characters"
	for _, tc := range []struct{ name, cli, output, want string }{
		{"codex stderr", "codex", "starting\n" + codex + "\n", canonical},
		{"codex error code", "codex", `turn/start failed: {"code":"input_too_large"}`, "input_too_large"},
		{"codex over ACP", "codex-acp", codex, canonical},
		{"codex error event", "codex", `{"type":"error","message":"Input exceeds the maximum length of 1048576 characters."}`, canonical},
		{"claude result", "claude", `{"type":"result","is_error":true,"result":"Prompt is too long"}`, "Prompt is too long"},
		{"claude model limit", "claude", "Input is too long for requested model", "Input is too long for requested model"},
		{"claude request", "claude", "API Error: Request too large (max 32MB)", "Request too large"},
		{"message that looks like JSON", "codex", `{"type":"error","message":"[400] Input exceeds the maximum length of 1048576 characters."}`, canonical},
		{"long line", "codex", strings.Repeat("é", 400) + " input_too_large", "input_too_large"},
		{"another provider's text", "claude", codex, ""},
		{"provider without a known text", "gemini", codex, ""},
		{"quoted by the assistant", "claude", `{"type":"assistant","message":{"content":[{"type":"text","text":"Prompt is too long"}]}}`, ""},
		{"successful result", "claude", `{"type":"result","is_error":false,"result":"Prompt is too long"}`, ""},
		{"other failure", "codex", "stream disconnected", ""},
		{"no output", "codex", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := DetectPromptTooLarge(tc.output, tc.cli); got != tc.want {
				t.Fatalf("DetectPromptTooLarge = %q, want %q", got, tc.want)
			}
			// A backend can pass the result on as its whole output.
			if again := DetectPromptTooLarge(tc.want, tc.cli); again != tc.want {
				t.Fatalf("second detection = %q, want %q", again, tc.want)
			}
		})
	}
}
