package providersignal

import (
	"encoding/json"
	"strings"
)

// typographicQuotes maps the quotes providers print (Codex writes "You’ve") to
// the ASCII ones diagnostic patterns are written with.
var typographicQuotes = strings.NewReplacer("\u2018", "'", "\u2019", "'", "\u02BC", "'", "\u201C", `"`, "\u201D", `"`)

// DiagnosticLines separates provider failures from quoted tool output and
// assistant text. Never recursively search a structured transcript for errors.
// Returned lines have typographic quotes normalised to ASCII.
func DiagnosticLines(output string) []string {
	var diagnostics []string
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, jsonObjectLinePrefix) && !strings.HasPrefix(line, jsonArrayLinePrefix) {
			diagnostics = append(diagnostics, typographicQuotes.Replace(line))
			continue
		}
		message, ok := errorEventMessage(line)
		if !ok {
			// An incomplete transcript event is not a plain provider diagnostic.
			continue
		}
		diagnostics = append(diagnostics, strings.Split(message, "\n")...)
	}
	return diagnostics
}

// errorEventMessage returns the failure a provider's JSON event reports, with
// quotes normalised, or "" for an event that reports none. ok is false when the
// line is not a complete event.
func errorEventMessage(line string) (message string, ok bool) {
	var event struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		IsError bool   `json:"is_error"`
		Result  string `json:"result"`
		Error   struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(line), &event) != nil {
		return "", false
	}
	switch event.Type {
	case eventTypeError:
		message = event.Message
		if message == "" {
			message = event.Error.Message
		}
	case eventTypeTurnFailed:
		message = event.Error.Message
	case eventTypeResult:
		if event.IsError {
			message = event.Result
		}
	}
	// Normalise after parsing: mapping “ to " in the raw line would break the JSON.
	return typographicQuotes.Replace(message), true
}

// errorEventMessages returns the whole message of each failure event in a
// provider's event stream. Unlike DiagnosticLines it ignores plain text.
func errorEventMessages(events string) []string {
	var messages []string
	for _, line := range strings.Split(events, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, jsonObjectLinePrefix) {
			continue
		}
		if message, ok := errorEventMessage(line); ok && message != "" {
			messages = append(messages, message)
		}
	}
	return messages
}
