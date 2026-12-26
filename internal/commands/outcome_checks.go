package commands

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/embedded"
	"github.com/liza-mas/liza/internal/jsonout"
)

// Check definitions init and setup report (specs/protocols/outcome-checks.md).
// Each covers something the command was asked to apply and could not; the
// command goes on, so every one is a warning.
var (
	initAssetCheck         = jsonout.CheckDefinition{ID: "init.asset", Severity: jsonout.SeverityWarn}
	setupAssetCheck        = jsonout.CheckDefinition{ID: "setup.asset", Severity: jsonout.SeverityWarn}
	setupProviderLinkCheck = jsonout.CheckDefinition{ID: "setup.provider-link", Severity: jsonout.SeverityWarn}
	setupGlobalFileCheck   = jsonout.CheckDefinition{ID: "setup.global-file", Severity: jsonout.SeverityWarn}

	// GuardrailsPointerCheck covers a user-owned GUARDRAILS.md that has no rule
	// pointing to INVARIANTS.md; init and refresh-project report it, never fix it.
	GuardrailsPointerCheck = jsonout.CheckDefinition{ID: "guardrails.invariant-pointer", Severity: jsonout.SeverityWarn}
)

// ReportGuardrailsPointer records the manual check for a GUARDRAILS.md that
// lacks the invariant pointer, with the rule to add as its fix, and prints the
// same message and text as a warning on warn. It does nothing otherwise.
func ReportGuardrailsPointer(report *jsonout.Report, warn io.Writer, pointer embedded.GuardrailsPointer) {
	if !pointer.Lacking {
		return
	}
	message := fmt.Sprintf("%s has no rule pointing to %s", filepath.Base(pointer.Path), embedded.InvariantsFileName)
	fix := fmt.Sprintf("add this rule to the Tier 1 section of %s:\n\n%s", filepath.Base(pointer.Path), pointer.Rule)
	fmt.Fprintf(warn, "Warning: %s\n%s\n", message, fix)
	report.Add(GuardrailsPointerCheck.Check(jsonout.CheckManual, "", pointer.Path, message, fix))
}

// reportProviderLinkSkip records a provider link setup could not create;
// reason is empty when the link was created or the user declined.
func reportProviderLinkSkip(report *jsonout.Report, providerID, linkPath, reason string) {
	if reason == "" {
		return
	}
	report.Add(setupProviderLinkCheck.Check(jsonout.CheckFailed, providerID, linkPath,
		fmt.Sprintf("%s is not linked: %s", linkPath, reason),
		fmt.Sprintf("move %s aside, then re-run %s", linkPath, brand.Command("setup"))))
}

// reportGlobalFileKept records a customizable global file setup kept because
// the overwrite answer could not be read.
func reportGlobalFileKept(report *jsonout.Report, path string) {
	report.Add(setupGlobalFileCheck.Check(jsonout.CheckFailed, "", path,
		fmt.Sprintf("kept the existing %s: the overwrite answer could not be read", filepath.Base(path)),
		fmt.Sprintf("re-run %s and answer the prompt, or pass --yes", brand.Command("setup"))))
}

// claudeInstallError is the hard failure of init's Claude settings and hooks:
// without them agents would run with no gate hooks and no permissions. It
// carries the paths and filesystem or JSON error into the --json envelope,
// where an untyped error reads only "internal error".
type claudeInstallError struct{ err error }

func (e claudeInstallError) Error() string {
	return "cannot install the Claude settings and hooks: " + e.err.Error()
}

func (e claudeInstallError) Unwrap() error { return e.err }

func (e claudeInstallError) SafeClassification() (string, string) {
	return "claude_settings", e.Error()
}

// requireClaudeInstallable refuses, before init changes anything, a project
// whose Claude settings or linked hooks init could not install over.
func requireClaudeInstallable(projectRoot string) error {
	if err := embedded.CheckClaudeInstall(projectRoot); err != nil {
		return claudeInstallError{err}
	}
	return nil
}

// installClaudeSettings writes the Claude settings and hooks. Any failure stops
// init, except an unanswered merge question: nothing was written and nobody
// chose, so that is a check.
func installClaudeSettings(projectRoot string, stdin *bufio.Reader, opts embedded.ConfirmOptions, report *jsonout.Report) error {
	err := embedded.WriteClaudeSettingsWithOptions(projectRoot, stdin, opts)
	if errors.Is(err, embedded.ErrPromptUnanswered) {
		warnAssetFailure(report, initAssetCheck, "init", "claude-settings.json", err)
		return nil
	}
	if err != nil {
		return claudeInstallError{err}
	}
	return nil
}

// warnAssetFailure reports an asset the command could not write: the
// human warning on stderr, unchanged, and a failed check of def. command is
// the subcommand to re-run ("init" or "setup").
func warnAssetFailure(report *jsonout.Report, def jsonout.CheckDefinition, command, asset string, err error) {
	message := fmt.Sprintf("failed to write %s: %v", asset, err)
	fmt.Fprintf(os.Stderr, "Warning: %s\n", message)
	report.Add(def.Check(jsonout.CheckFailed, "", "", message,
		fmt.Sprintf("resolve the error, then re-run %s", brand.Command(command))))
}
