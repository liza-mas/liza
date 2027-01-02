package main

import (
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/commands"
	"github.com/liza-mas/liza/internal/embedded"
	"github.com/liza-mas/liza/internal/gitenv"
	"github.com/liza-mas/liza/internal/jsonout"
	"github.com/spf13/cobra"
)

// refreshAssetCheck reports a release-owned project file refresh-project
// wrote (ok) or left alone (failed), per specs/protocols/outcome-checks.md.
var refreshAssetCheck = jsonout.CheckDefinition{ID: "refresh.asset", Severity: jsonout.SeverityWarn}

// refreshHookCheck reports a release hook or settings entry refresh-project
// left as it is.
var refreshHookCheck = jsonout.CheckDefinition{ID: "refresh.hook", Severity: jsonout.SeverityWarn}

var refreshProjectCmd = &cobra.Command{
	Use:   "refresh-project",
	Short: fmt.Sprintf("Refresh release-owned %s files installed in this project", brand.NameTitle),
	Long: fmt.Sprintf(`Refresh the release-owned files init installed in the current repository,
the project counterpart of refresh-global. The repository is the one holding
the working directory; in a linked worktree, that worktree.

For each agent whose hook config registers the %[1]s gate hook the way init
writes it (.claude/settings.json, .codex/hooks.json, .github/hooks/%[2]s),
the hook scripts under .claude/hooks/, .codex/hooks/ or .copilot/hooks/ are
brought to this release: missing scripts are added and outdated or edited ones
replaced. Every file written is listed. A hook script that is a symlink, not
a regular file, or in a linked directory is never written, and is named in a
warning unless what it leads to is already this release's script.

When the project uses system-prompt mode, the files under
%[3]s/system-prompts/ and the marker are rebuilt as use-system-prompt builds
them.

A prepared repository without an INVARIANTS.md gets the skeleton init writes;
an existing INVARIANTS.md is never rewritten. A GUARDRAILS.md with no rule
pointing to INVARIANTS.md is reported with the rule to add, never edited.

In the hook configs and settings init wrote (those three files), only the
release's own entries are kept at this release: allow rules a release retired
are removed, hooks new in it are registered, and entries of an earlier release
that you have not edited are updated. Every change is named. No allow rule is
added, and your own rules, hooks and settings keep their values (a rewritten
file has its keys sorted). A release hook you removed is left out and one you
edited is kept, each warned about once. A hook installed here that is missing
after HEAD moved, in a file that went back (it is what Git has for it, or holds
a retired rule or an earlier release's entry again), is registered again, with a
warning. When Git does not answer, the config is left alone and reported. A
config that is a symlink, in a linked directory or not valid JSON is left alone
and reported. What was installed is recorded in the working tree's git
directory; in a project with no record yet, a missing hook that the release
which set it up had counts as removed, and any other is registered.

Contract links, the bash policy and every other file are never written, and no
run is started. In a directory init never prepared nothing is written. It is
safe to run non-interactively after a release update. Codex may ask you to
trust a changed hooks.json (/hooks) before it runs the new hooks.

With --json, stdout carries one outcome envelope: an ok refresh.asset check per
file written, its message naming each change, a failed one per file left alone,
a refresh.hook check per entry to read (manual the first time it is left out,
kept or registered again, then ok without a path; failed when a due change
could not be made) and a manual guardrails.invariant-pointer check per
GUARDRAILS.md lacking the pointer. Exit 4 when a check is not ok, 1 on a
failure.`, brand.NameTitle, embedded.CopilotHooksFileName(), brand.RuntimeValues().ProjectDirName),
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runWithOutcome(cmd, "refresh-project", func(report *jsonout.Report) error {
			return runRefreshProject(cmd, report)
		})
	},
}

// runRefreshProject refreshes the project holding the working directory and
// records a check per release-owned file it wrote or left alone.
func runRefreshProject(cmd *cobra.Command, report *jsonout.Report) error {
	out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
	// The working tree's own root: a linked worktree holds its own hooks.
	toplevel, err := gitenv.Output(".", "rev-parse", "--show-toplevel")
	if err != nil {
		// init cannot have installed anything without a repository root.
		fmt.Fprintf(out, "not in a git repository; no %s project assets refreshed\n", brand.NameTitle)
		return nil
	}
	projectRoot := strings.TrimSpace(string(toplevel))
	retry := fmt.Sprintf("re-run %s", brand.Command("refresh-project"))

	hooks, err := embedded.RefreshInstalledHooks(projectRoot)
	for _, path := range hooks.MalformedConfigs {
		message := fmt.Sprintf("cannot parse %s (not valid JSON, or not a regular file); its hook scripts were not refreshed", path)
		fmt.Fprintf(errOut, "Warning: %s\n", message)
		report.Add(refreshAssetCheck.Check(jsonout.CheckFailed, "", path, message, fmt.Sprintf("make %s a regular file holding valid JSON, then %s", path, retry)))
	}
	for _, path := range hooks.Skipped {
		message := fmt.Sprintf("left %s alone: it is a link, not a regular file, or in a linked directory, and what it leads to is not this release's script", path)
		fmt.Fprintf(errOut, "Warning: %s\n", message)
		report.Add(refreshAssetCheck.Check(jsonout.CheckFailed, "", path, message, fmt.Sprintf("replace %s, or the linked directory it sits in, with a regular copy, or update what it leads to, then %s", path, retry)))
	}
	// After the scripts: a hook is registered only when its script is current.
	var configs embedded.HookConfigReport
	if err == nil {
		configs, err = embedded.RefreshHookRegistrations(projectRoot)
	}
	bundlesEnabled := embedded.SystemPromptModeEnabled(projectRoot)
	var bundles []string
	if err == nil && bundlesEnabled {
		bundles, err = embedded.RebuildSystemPromptBundles(projectRoot)
	}
	if err == nil && !hooks.Installed && !configs.Prepared && !bundlesEnabled {
		fmt.Fprintf(out, "no %s project assets in %s; nothing refreshed\n", brand.NameTitle, projectRoot)
		return nil
	}

	// INVARIANTS.md is created when missing and never rewritten; GUARDRAILS.md
	// is never written, only checked for the pointer to it.
	var pointer embedded.GuardrailsPointer
	var created []string
	if err == nil {
		var made bool
		if made, err = embedded.CreateInvariants(projectRoot); made {
			created = append(created, filepath.Join(projectRoot, embedded.InvariantsFileName))
		}
	}
	if err == nil {
		pointer, err = embedded.CheckGuardrailsPointer(projectRoot)
	}

	// Listed on failure too: files written before it are not silently replaced.
	refreshed := slices.Concat(hooks.Refreshed, bundles, created)
	changes := map[string][]string{}
	for _, file := range configs.Files {
		if len(file.Changes) > 0 {
			refreshed = append(refreshed, file.Path)
			changes[file.Path] = file.Changes
		}
	}
	if err == nil || len(refreshed) > 0 {
		fmt.Fprintf(out, "refreshed %d release-owned project assets in %s\n", len(refreshed), projectRoot)
		for _, path := range refreshed {
			fmt.Fprintf(out, "  %s\n", path)
			message := "refreshed to this release"
			for _, change := range changes[path] {
				fmt.Fprintf(out, "    %s\n", change)
			}
			if len(changes[path]) > 0 {
				message += ": " + strings.Join(changes[path], "; ")
			}
			report.Add(refreshAssetCheck.Check(jsonout.CheckOK, "", path, message, ""))
		}
	}
	reportKeptEntries(report, out, errOut, configs, retry)
	if err != nil {
		return refreshProjectError{err}
	}
	commands.ReportGuardrailsPointer(report, errOut, pointer)
	return nil
}

// reportKeptEntries names the release entries of the hook configs that need
// the person's eye or were left as they are. An ok check carries no path: the
// launcher reads one as a file written.
func reportKeptEntries(report *jsonout.Report, out, errOut io.Writer, configs embedded.HookConfigReport, retry string) {
	for _, file := range configs.Files {
		for _, message := range file.Known {
			fmt.Fprintf(out, "%s: %s\n", file.Path, message)
			report.Add(refreshHookCheck.Check(jsonout.CheckOK, "", "", file.Path+": "+message, ""))
		}
		for _, notice := range file.Notices {
			fmt.Fprintf(errOut, "Warning: %s: %s; %s\n", file.Path, notice.Message, notice.Fix)
			report.Add(refreshHookCheck.Check(jsonout.CheckManual, "", file.Path, notice.Message, notice.Fix))
		}
		for _, message := range file.Blocked {
			fmt.Fprintf(errOut, "Warning: %s: %s\n", file.Path, message)
			report.Add(refreshHookCheck.Check(jsonout.CheckFailed, "", file.Path, message,
				fmt.Sprintf("resolve it, or run %s, then %s", brand.Command("init"), retry)))
		}
	}
}

// refreshProjectError carries a refresh failure into the --json envelope,
// whose error.message the launcher shows. Untyped errors there read only
// "internal error"; this message is the path and filesystem error text, the
// same content outcome checks carry (specs/protocols/outcome-checks.md).
type refreshProjectError struct{ err error }

func (e refreshProjectError) Error() string { return e.err.Error() }

func (e refreshProjectError) Unwrap() error { return e.err }

func (e refreshProjectError) SafeClassification() (string, string) {
	return "refresh_failed", e.err.Error()
}

func init() {
	addJSONFlag(refreshProjectCmd)
	rootCmd.AddCommand(refreshProjectCmd)
}
