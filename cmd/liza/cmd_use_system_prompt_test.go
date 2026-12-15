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

func TestPrintSystemPromptReportNamesOptOut(t *testing.T) {
	// GIVEN a revert in a project that never opted in, then an enable that clears the opt-out
	reverted := embedded.SystemPromptModeReport{MarkerPath: "/p/.liza/system-prompt-mode.json", OptOutPath: "/p/.liza/do-not-use-system-prompt"}
	enabled := reverted

	// WHEN printing them
	var revertOut, enableOut, errOut bytes.Buffer
	printSystemPromptReport(&revertOut, &errOut, false, "removed", reverted)
	printSystemPromptReport(&enableOut, &errOut, false, "written", enabled)

	// THEN the revert names the opt-out and no marker it did not remove; the enable names both
	if got := revertOut.String(); strings.Contains(got, "marker") || !strings.Contains(got, "opt-out written (lane agents keep the forced reads): /p/.liza/do-not-use-system-prompt") {
		t.Fatalf("revert output:\n%s", got)
	}
	if got := enableOut.String(); !strings.Contains(got, "marker written: /p/.liza/system-prompt-mode.json") || !strings.Contains(got, "opt-out removed (lane agents get the contracts in their system prompt)") {
		t.Fatalf("enable output:\n%s", got)
	}
}
