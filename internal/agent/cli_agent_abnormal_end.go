package agent

import (
	"encoding/json"
	"regexp"
)

const (
	// claudeReasonCompleted is the terminal_reason of a session that finished.
	claudeReasonCompleted = "completed"
	// abnormalEndUnrecognized stands for a reason that is not a plain token or
	// that masking would alter.
	abnormalEndUnrecognized = "unrecognized"
)

// terminalReasonToken bounds what a CLI's output can put into state and alerts.
var terminalReasonToken = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// cliAbnormalEnd returns why a CLI that exited 0 says its session did not
// finish, or "" when it finished or does not say. Claude Code exits non-zero
// only for errors: a session its hook stopped exits 0 with is_error false, and
// only the terminal_reason of its result tells it from a finished one (issue
// 257). A run that wakes for background work prints one result per process
// turn, so the last is the outcome.
func cliAbnormalEnd(backend, stdout string) string {
	if backend != claudeBackend {
		return ""
	}
	results := eventLines(stdout, claudeResultEvent)
	if len(results) == 0 {
		return ""
	}
	var last struct {
		TerminalReason string `json:"terminal_reason"`
	}
	if json.Unmarshal([]byte(results[len(results)-1]), &last) != nil {
		return ""
	}
	switch reason := last.TerminalReason; {
	case reason == "" || reason == claudeReasonCompleted:
		return ""
	case !terminalReasonToken.MatchString(reason):
		return abnormalEndUnrecognized
	default:
		return reason
	}
}
