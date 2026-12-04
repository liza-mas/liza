package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/embedded"
)

func TestPrintSystemPromptReportNamesSkippedHooks(t *testing.T) {
	// GIVEN a report with a refreshed gate and a symlinked one left alone
	report := embedded.SystemPromptModeReport{
		MarkerPath:     "/p/.liza/system-prompt-mode.json",
		RefreshedHooks: []string{"/p/.codex/hooks/enforce-init.sh"},
		SkippedHooks:   []string{"/p/.claude/hooks/enforce-init.sh"},
	}
	for _, dryRun := range []bool{false, true} {
		// WHEN printing it
		var out, errOut bytes.Buffer
		printSystemPromptReport(&out, &errOut, dryRun, "written", report)

		// THEN the skipped path is named as not refreshed, apart from the refreshed one
		got, warn := out.String(), errOut.String()
		if !strings.HasPrefix(warn, "Warning: ") || !strings.Contains(warn, "gate hook not refreshed: it predates the bypass but is a link, not a regular file, or in a linked directory, so it and what it leads to are left alone and it still gates injected sessions; replace it, or the linked directory it sits in, with a regular copy, or update what it leads to, then re-run: /p/.claude/hooks/enforce-init.sh") ||
			strings.Contains(got, "not refreshed") ||
			!strings.Contains(got, "gate hook refreshed to this binary's version: /p/.codex/hooks/enforce-init.sh") {
			t.Fatalf("dryRun=%v stdout:\n%s\nstderr:\n%s", dryRun, got, warn)
		}
		if dryRun != strings.Contains(warn, "[dry-run, nothing written] gate hook not refreshed") {
			t.Fatalf("dryRun=%v prefix wrong:\n%s", dryRun, warn)
		}
	}
}
