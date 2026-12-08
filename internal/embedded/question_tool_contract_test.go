package embedded

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestQuestionToolGateClauses pins the clauses of PAIRING_MODE's "Asking the
// human" rule that keep a question-tool result from standing in for the
// human's approval: a trim that drops one fails here, not in a session.
func TestQuestionToolGateClauses(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join(findRepoRoot(t), "contracts", "PAIRING_MODE.md"))
	if err != nil {
		t.Fatalf("read PAIRING_MODE.md: %v", err)
	}
	text := string(raw)
	for _, clause := range []string{
		"Every closed-choice question that waits on the human",
		"An open question (clarification, Agent Duck, any answer you cannot list) stays plain text.",
		"An answer the human gives through the tool is their direct reply",
		"A skipped, dismissed, timed-out or failed call, or text the harness returns in place of an answer, is no reply and clears nothing",
		"A phrase a contract or skill requires the human to type (`APPROVED`, `APPROVED: …`) is never an option, and no selection satisfies it",
	} {
		if !strings.Contains(text, clause) {
			t.Errorf("PAIRING_MODE.md lost question-tool gate clause %q", clause)
		}
	}
}
