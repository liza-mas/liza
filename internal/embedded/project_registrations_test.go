package embedded

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

// installedProject is a git repository holding one provider's real init output.
func installedProject(t *testing.T, provider string) string {
	t.Helper()
	root := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	if err := hookInstalls[provider].install(root); err != nil {
		t.Fatal(err)
	}
	return root
}

func providerHookSet(t *testing.T, root, provider string) installedHookSet {
	t.Helper()
	sets, err := projectHookSets(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, set := range sets {
		if set.name == provider {
			return set
		}
	}
	t.Fatalf("no hook set %s", provider)
	return installedHookSet{}
}

func readConfig(t *testing.T, path string) map[string]any {
	t.Helper()
	config, err := decodeJSONObject([]byte(readFile(t, path)))
	if err != nil {
		t.Fatal(err)
	}
	return config
}

func editConfig(t *testing.T, path string, edit func(config map[string]any)) {
	t.Helper()
	config := readConfig(t, path)
	edit(config)
	output, err := encodeJSONObject(config, true)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, path, string(output), 0o644)
}

// releaseHooks lists the release hooks a config holds, one line each, sorted.
func releaseHooks(t *testing.T, set installedHookSet) []string {
	t.Helper()
	found, err := registrationsIn(readConfig(t, set.config), set)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, f := range found {
		hook, err := json.Marshal(f.Hook)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, f.label()+" "+string(hook))
	}
	slices.Sort(lines)
	return lines
}

// dropHook removes the registration of id under matcher.
func dropHook(t *testing.T, set installedHookSet, id, matcher string) {
	t.Helper()
	editConfig(t, set.config, func(config map[string]any) {
		found, err := registrationsIn(config, set)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range found {
			if f.ID == id && f.Matcher == matcher {
				removeHooks(config["hooks"].(map[string]any), []*foundHook{f})
				return
			}
		}
		t.Fatalf("%s holds no %s under matcher %q", set.config, id, matcher)
	})
}

func setHookField(t *testing.T, set installedHookSet, id string, field string, value any) {
	t.Helper()
	editConfig(t, set.config, func(config map[string]any) {
		found, err := registrationsIn(config, set)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range found {
			if f.ID == id {
				hook := f.Hook
				hook[field] = value
				replaceHook(config["hooks"].(map[string]any), f, hookRegistration{Matcher: f.Matcher, Hook: hook})
				return
			}
		}
		t.Fatalf("%s holds no %s", set.config, id)
	})
}

// forgetRecord makes a project one set up before installs were recorded.
func forgetRecord(t *testing.T, root string) {
	t.Helper()
	if err := os.Remove(hookRecordPath(root)); err != nil {
		t.Fatal(err)
	}
}

func refreshRegistrations(t *testing.T, root string) HookConfigReport {
	t.Helper()
	report, err := RefreshHookRegistrations(root)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func reportLines(report HookConfigReport, pick func(HookConfigFile) []string) string {
	var lines []string
	for _, file := range report.Files {
		lines = append(lines, pick(file)...)
	}
	return strings.Join(lines, "\n")
}

func changed(f HookConfigFile) []string { return f.Changes }
func known(f HookConfigFile) []string   { return f.Known }
func noticed(f HookConfigFile) []string {
	var lines []string
	for _, n := range f.Notices {
		lines = append(lines, n.Message+"; "+n.Fix)
	}
	return lines
}
func blocked(f HookConfigFile) []string { return f.Blocked }

func TestEveryReleaseHookIsOneRefreshKnows(t *testing.T) {
	// A hook refresh cannot name would never reach an installed project.
	sets, err := projectHookSets(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, set := range sets {
		config, err := decodeJSONObject(renderEmbeddedAsset(set.release))
		if err != nil {
			t.Fatal(err)
		}
		total := 0
		for _, entries := range config["hooks"].(map[string]any) {
			for _, entry := range entries.([]any) {
				if list, ok := entry.(map[string]any)["hooks"].([]any); ok {
					total += len(list)
				} else {
					total++
				}
			}
		}
		release, err := releaseRegistrations(set)
		if err != nil {
			t.Fatal(err)
		}
		if len(release) != total {
			t.Errorf("%s: %d of %d release hooks are recognised", set.name, len(release), total)
		}
	}
}

func TestRefreshHookRegistrationsBringsAnEarlierInstallationUpToDate(t *testing.T) {
	newHooks := map[string][][2]string{
		"claude": {
			{"hook-write-gate", "Bash|Write|Edit|MultiEdit|NotebookEdit|mcp__.*__(edit_file|write_file|create_directory|move_file|create_new_file|replace_text_in_file)"},
			{"rtk-guard.sh", "Read"},
			{"hook-stop-guard", ""},
		},
		"codex":   {{"hook-write-gate", "^Bash$|^apply_patch$|^mcp__filesystem__|^mcp__morph-mcp__edit_file$"}},
		"copilot": {{"hook-write-gate", "Bash|Write|Edit|MultiEdit"}},
	}
	for provider, missing := range newHooks {
		t.Run(provider, func(t *testing.T) {
			// GIVEN a project set up by an earlier release, with no record
			root := installedProject(t, provider)
			set := providerHookSet(t, root, provider)
			want := releaseHooks(t, set)
			forgetRecord(t, root)
			for _, hook := range missing {
				dropHook(t, set, hook[0], hook[1])
			}
			if provider != "copilot" {
				setHookField(t, set, "session-context.sh", "timeout", json.Number("5"))
			}

			// WHEN refreshing
			report := refreshRegistrations(t, root)

			// THEN it holds this release's hooks, each change named
			if got := releaseHooks(t, set); !slices.Equal(got, want) {
				t.Errorf("hooks =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			changes := reportLines(report, changed)
			for _, hook := range missing {
				if !strings.Contains(changes, hook[0]) {
					t.Errorf("changes do not name %s:\n%s", hook[0], changes)
				}
			}

			// AND a second run writes nothing, in the project or its git directory
			before := treeSnapshot(t, root)
			again := refreshRegistrations(t, root)
			assertSnapshotUnchanged(t, root, before)
			if got := reportLines(again, changed); got != "" {
				t.Errorf("second run changes = %q", got)
			}
		})
	}
}

func TestRefreshHookRegistrationsRemovesRetiredRulesAndKeepsTheRest(t *testing.T) {
	// GIVEN settings holding retired rules beside the person's own entries
	root := installedProject(t, "claude")
	set := providerHookSet(t, root, "claude")
	ownHook := map[string]any{"matcher": "Bash", "hooks": []any{map[string]any{"type": "command", "command": "my-guard >&2"}}}
	var allow []any
	editConfig(t, set.config, func(config map[string]any) {
		perms := config["permissions"].(map[string]any)
		allow = append(slices.Clone(perms["allow"].([]any)), "Bash(my-tool:*)")
		// An allow rule the person dropped is not added back.
		allow = slices.DeleteFunc(allow, func(rule any) bool { return rule == "Bash(curl:*)" })
		perms["allow"] = append(slices.Clone(allow), "Bash(rtk:*)", "Bash(rtk proxy:*)")
		perms["deny"] = []any{"Bash(git push:*)"}
		config["model"] = "mine"
		events := config["hooks"].(map[string]any)
		events["PreToolUse"] = append(events["PreToolUse"].([]any), ownHook)
	})

	// WHEN refreshing
	report := refreshRegistrations(t, root)

	// THEN only the retired rules are gone
	got := readConfig(t, set.config)
	perms := got["permissions"].(map[string]any)
	if !reflect.DeepEqual(perms["allow"], allow) {
		t.Errorf("allow = %v, want %v", perms["allow"], allow)
	}
	if !reflect.DeepEqual(perms["deny"], []any{"Bash(git push:*)"}) || got["model"] != "mine" {
		t.Errorf("own settings changed: deny = %v, model = %v", perms["deny"], got["model"])
	}
	entries := got["hooks"].(map[string]any)["PreToolUse"].([]any)
	if !slices.ContainsFunc(entries, func(entry any) bool { return reflect.DeepEqual(entry, ownHook) }) {
		t.Error("the person's hook was changed or removed")
	}
	if changes := reportLines(report, changed); !strings.Contains(changes, "Bash(rtk:*)") || !strings.Contains(changes, "Bash(rtk proxy:*)") {
		t.Errorf("changes do not name the removed rules:\n%s", changes)
	}
}

// providerGuard is a hook each provider registers, by script and matcher.
var providerGuard = map[string]struct{ id, matcher, timeout string }{
	"claude":  {"git-guard.sh", "Bash", "timeout"},
	"codex":   {"git-guard.sh", "^Bash$", "timeout"},
	"copilot": {"git-guard.sh", "Bash", "timeoutSec"},
}

// toldOnce asserts that two refreshes leave the config as it is, the first
// with a notice naming id and the second quietly.
func toldOnce(t *testing.T, root string, set installedHookSet, id string) {
	t.Helper()
	want := readFile(t, set.config)
	first := refreshRegistrations(t, root)
	second := refreshRegistrations(t, root)
	if got := readFile(t, set.config); got != want {
		t.Errorf("config changed:\n%s", got)
	}
	if got := reportLines(first, noticed); !strings.Contains(got, id) {
		t.Errorf("first run notices = %q, want %s", got, id)
	}
	if got := reportLines(second, noticed); got != "" {
		t.Errorf("second run notices = %q", got)
	}
	if got := reportLines(second, known); !strings.Contains(got, id) {
		t.Errorf("second run known = %q, want %s", got, id)
	}
}

func TestRefreshHookRegistrationsLeavesARemovedHookOut(t *testing.T) {
	for provider, guard := range providerGuard {
		for _, record := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s record=%v", provider, record), func(t *testing.T) {
				// GIVEN a project whose person removed a hook
				root := installedProject(t, provider)
				set := providerHookSet(t, root, provider)
				if !record {
					forgetRecord(t, root)
				}
				dropHook(t, set, guard.id, guard.matcher)

				// WHEN refreshing THEN it stays out and is told once
				toldOnce(t, root, set, guard.id)
			})
		}
	}
}

func TestRefreshHookRegistrationsKeepsAnEditedHook(t *testing.T) {
	for provider, guard := range providerGuard {
		for _, record := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s record=%v", provider, record), func(t *testing.T) {
				// GIVEN a project whose person changed a release hook's timeout
				root := installedProject(t, provider)
				set := providerHookSet(t, root, provider)
				if !record {
					forgetRecord(t, root)
				}
				setHookField(t, set, guard.id, guard.timeout, json.Number("99"))

				// WHEN refreshing THEN it is kept, not doubled, and told once
				toldOnce(t, root, set, guard.id)
			})
		}
	}
}

func TestRefreshHookRegistrationsAdvisesRemovingAHookInitCannotReplace(t *testing.T) {
	// GIVEN a release hook moved to another matcher
	root := installedProject(t, "claude")
	set := providerHookSet(t, root, "claude")
	editConfig(t, set.config, func(config map[string]any) {
		for _, entry := range config["hooks"].(map[string]any)["PreToolUse"].([]any) {
			fields := entry.(map[string]any)
			if fields["matcher"] == "Bash" {
				fields["matcher"] = "Bash|Read"
				return
			}
		}
		t.Fatal("no Bash entry")
	})

	// WHEN refreshing
	report := refreshRegistrations(t, root)

	// THEN the advice does not claim init replaces it
	if got := reportLines(report, noticed); !strings.Contains(got, "remove yours") {
		t.Errorf("notices = %q", got)
	}
}

func gitIn(t *testing.T, root string, args ...string) {
	t.Helper()
	args = append([]string{"-C", root, "-c", "user.email=t@example.invalid", "-c", "user.name=t", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=" + os.DevNull}, args...)
	if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

const claudeWriteGate = "Bash|Write|Edit|MultiEdit|NotebookEdit|mcp__.*__(edit_file|write_file|create_directory|move_file|create_new_file|replace_text_in_file)"

// committedOlderProject is a Claude installation whose committed settings
// predate the write gate, with no record.
func committedOlderProject(t *testing.T) (string, installedHookSet) {
	t.Helper()
	root := installedProject(t, "claude")
	set := providerHookSet(t, root, "claude")
	forgetRecord(t, root)
	dropHook(t, set, "hook-write-gate", claudeWriteGate)
	gitIn(t, root, "add", "-f", set.config)
	gitIn(t, root, "commit", "-q", "-m", "older")
	gitIn(t, root, "branch", "older")
	return root, set
}

// refreshBoth runs both halves of refresh-project on hooks, as the command does.
func refreshBoth(t *testing.T, root string) HookConfigReport {
	t.Helper()
	if _, err := RefreshInstalledHooks(root); err != nil {
		t.Fatal(err)
	}
	return refreshRegistrations(t, root)
}

func TestRefreshHookRegistrationsHoldsACommittedRemovalInANewCheckout(t *testing.T) {
	cases := map[string]string{"fresh clone": "clone", "linked worktree": "worktree"}
	for name, kind := range cases {
		t.Run(name, func(t *testing.T) {
			// GIVEN a new checkout of a config without the hook, refreshed once
			origin, _ := committedOlderProject(t)
			root := filepath.Join(t.TempDir(), "checkout")
			if kind == "clone" {
				gitIn(t, origin, "clone", "-q", origin, root)
			} else {
				gitIn(t, origin, "worktree", "add", "-q", "--detach", root)
			}
			set := providerHookSet(t, root, "claude")
			if got := reportLines(refreshBoth(t, root), changed); !strings.Contains(got, "hook-write-gate") {
				t.Fatalf("first run changes = %q", got)
			}

			// WHEN the person removes it again, back to what is committed
			dropHook(t, set, "hook-write-gate", claudeWriteGate)

			// THEN it stays out, after a later commit too
			toldOnce(t, root, set, "hook-write-gate")
			gitIn(t, root, "commit", "-q", "--allow-empty", "-m", "later")
			want := readFile(t, set.config)
			refreshRegistrations(t, root)
			if got := readFile(t, set.config); got != want {
				t.Errorf("config changed after a commit:\n%s", got)
			}
		})
	}
}

func TestRefreshHookRegistrationsTakesARestoreRightAfterForARefusal(t *testing.T) {
	// GIVEN a refresh that changed a committed config
	root, set := committedOlderProject(t)
	refreshRegistrations(t, root)

	// WHEN the person restores it, HEAD unmoved
	gitIn(t, root, "restore", "--", set.config)

	// THEN it stays out
	toldOnce(t, root, set, "hook-write-gate")
}

func TestRefreshHookRegistrationsRegistersAgainOnAnOlderBranch(t *testing.T) {
	for _, localEdit := range []bool{false, true} {
		// GIVEN the refreshed config committed and seen
		root, set := committedOlderProject(t)
		want := releaseHooks(t, set)
		refreshRegistrations(t, root)
		gitIn(t, root, "add", "-f", set.config)
		gitIn(t, root, "commit", "-q", "-m", "refreshed")
		refreshRegistrations(t, root)
		current := releaseHooks(t, set)
		gitIn(t, root, "checkout", "-q", "older")

		if localEdit {
			// WHEN an unrelated local edit hides that the file went back
			editConfig(t, set.config, func(config map[string]any) { config["model"] = "mine" })
			toldOnce(t, root, set, "hook-write-gate")
			// AND the edit is then dropped
			gitIn(t, root, "checkout", "-q", "--", set.config)
		}
		report := refreshRegistrations(t, root)

		// THEN the hook is registered again, and said to be
		if got := releaseHooks(t, set); !slices.Equal(got, current) || slices.Equal(got, want) {
			t.Errorf("localEdit=%v: hooks = %v, want %v", localEdit, got, current)
		}
		if got := reportLines(report, noticed); !strings.Contains(got, "hook-write-gate again") {
			t.Errorf("localEdit=%v: notices = %q", localEdit, got)
		}
	}
}

func TestRefreshHookRegistrationsRegistersAgainWhenARetiredRuleReturns(t *testing.T) {
	// GIVEN an untracked config replaced by an older copy after HEAD moved
	root := installedProject(t, "claude")
	set := providerHookSet(t, root, "claude")
	want := releaseHooks(t, set)
	gitIn(t, root, "commit", "-q", "--allow-empty", "-m", "later")
	dropHook(t, set, "git-guard.sh", "Bash")
	editConfig(t, set.config, func(config map[string]any) {
		perms := config["permissions"].(map[string]any)
		perms["allow"] = append(perms["allow"].([]any), "Bash(rtk:*)")
	})

	// WHEN refreshing
	refreshRegistrations(t, root)

	// THEN the hook is back
	if got := releaseHooks(t, set); !slices.Equal(got, want) {
		t.Errorf("hooks = %v, want %v", got, want)
	}
}

func TestRefreshHookRegistrationsChangesNothingWhenGitFails(t *testing.T) {
	// GIVEN a removed hook in a repository whose index Git cannot read
	root := installedProject(t, "claude")
	set := providerHookSet(t, root, "claude")
	dropHook(t, set, "git-guard.sh", "Bash")
	index := filepath.Join(root, ".git", "index")
	writeTestFile(t, index, "not an index", 0o644)
	config, record := readFile(t, set.config), readFile(t, hookRecordPath(root))

	// WHEN refreshing
	report := refreshRegistrations(t, root)

	// THEN nothing is written or recorded, and it is said once
	if readFile(t, set.config) != config || readFile(t, hookRecordPath(root)) != record {
		t.Error("the config or the record changed")
	}
	if got := reportLines(report, blocked); strings.Count(got, "Git did not answer") != 1 {
		t.Errorf("blocked = %q", got)
	}

	// AND once Git answers, it is judged
	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	toldOnce(t, root, set, "git-guard.sh")
}

func TestRefreshHookRegistrationsGivesAnOldInstallationLaterHooks(t *testing.T) {
	// GIVEN the hooks v0.7.0 registered: no session context, no worktree guard
	root := installedProject(t, "claude")
	set := providerHookSet(t, root, "claude")
	want := releaseHooks(t, set)
	forgetRecord(t, root)
	editConfig(t, set.config, func(config map[string]any) {
		found, err := registrationsIn(config, set)
		if err != nil {
			t.Fatal(err)
		}
		var later []*foundHook
		for _, f := range found {
			old := f.ID == "enforce-init.sh" || (f.Matcher == "Bash" && (f.ID == "git-guard.sh" || f.ID == "rtk-guard.sh"))
			if !old {
				later = append(later, f)
			}
		}
		removeHooks(config["hooks"].(map[string]any), later)
	})

	// WHEN refreshing
	refreshRegistrations(t, root)

	// THEN every later hook arrives
	if got := releaseHooks(t, set); !slices.Equal(got, want) {
		t.Errorf("hooks =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestRefreshHookRegistrationsTwoAtOnce(t *testing.T) {
	// GIVEN an installation missing a new hook
	root := installedProject(t, "codex")
	set := providerHookSet(t, root, "codex")
	want := releaseHooks(t, set)
	forgetRecord(t, root)
	dropHook(t, set, "hook-write-gate", "^Bash$|^apply_patch$|^mcp__filesystem__|^mcp__morph-mcp__edit_file$")

	// WHEN two refreshes run together
	var wg sync.WaitGroup
	reports := make([]HookConfigReport, 2)
	errs := make([]error, 2)
	for i := range reports {
		wg.Add(1)
		go func() {
			defer wg.Done()
			reports[i], errs[i] = RefreshHookRegistrations(root)
		}()
	}
	wg.Wait()

	// THEN the hook is registered once and neither takes it for removed
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	if got := releaseHooks(t, set); !slices.Equal(got, want) {
		t.Errorf("hooks = %v, want %v", got, want)
	}
	for _, report := range reports {
		if got := reportLines(report, noticed) + reportLines(report, known); got != "" {
			t.Errorf("report = %q", got)
		}
	}
}

func TestRefreshHookRegistrationsDoesNotMoveAnotherSlotIntoARemovedOne(t *testing.T) {
	// GIVEN the four worktree guards as recorded, now outdated, and the Read
	// one removed
	root := installedProject(t, "claude")
	set := providerHookSet(t, root, "claude")
	want := readConfig(t, set.config)
	dropHook(t, set, "worktree-path-guard.sh", "Read")
	recordPath := hookRecordPath(root)
	record, _, err := readHookRecord(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range record.Providers["claude"] {
		if r.ID == "worktree-path-guard.sh" {
			r.Hook["timeout"] = json.Number("3")
		}
	}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, recordPath, string(data), 0o644)
	editConfig(t, set.config, func(config map[string]any) {
		found, err := registrationsIn(config, set)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range found {
			if f.ID == "worktree-path-guard.sh" {
				f.Hook["timeout"] = json.Number("3")
				replaceHook(config["hooks"].(map[string]any), f, f.hookRegistration)
			}
		}
	})

	// WHEN refreshing
	refreshRegistrations(t, root)

	// THEN the other three are updated under their own matchers
	got := releaseHooks(t, set)
	writeConfig, err := encodeJSONObject(want, true)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, set.config, string(writeConfig), 0o644)
	dropHook(t, set, "worktree-path-guard.sh", "Read")
	if expected := releaseHooks(t, set); !slices.Equal(got, expected) {
		t.Errorf("hooks =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(expected, "\n"))
	}
}

func TestRefreshHookRegistrationsUpdatesAnEntryMatchingTheRecord(t *testing.T) {
	// GIVEN a hook as an earlier refresh or init installed it, unchanged since
	root := installedProject(t, "claude")
	set := providerHookSet(t, root, "claude")
	want := releaseHooks(t, set)
	setHookField(t, set, "git-guard.sh", "timeout", json.Number("3"))
	recordPath := hookRecordPath(root)
	record, _, err := readHookRecord(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range record.Providers["claude"] {
		if r.ID == "git-guard.sh" {
			r.Hook["timeout"] = json.Number("3")
		}
	}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, recordPath, string(data), 0o644)

	// WHEN refreshing
	report := refreshRegistrations(t, root)

	// THEN it is brought to this release
	if got := releaseHooks(t, set); !slices.Equal(got, want) {
		t.Errorf("hooks = %v, want %v", got, want)
	}
	if got := reportLines(report, changed); !strings.Contains(got, "timeout 3 → 5") {
		t.Errorf("changes = %q", got)
	}
}

func TestRefreshHookRegistrationsWritesNothingInAnUnpreparedProject(t *testing.T) {
	// GIVEN a repository init never prepared, with its own retired-looking rule
	root := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	writeTestFile(t, filepath.Join(root, ".claude", "settings.json"), `{"permissions":{"allow":["Bash(rtk:*)"]}}`, 0o644)
	before := treeSnapshot(t, root)

	// WHEN refreshing
	report := refreshRegistrations(t, root)

	// THEN nothing is written
	assertSnapshotUnchanged(t, root, before)
	if report.Prepared || len(report.Files) != 0 {
		t.Errorf("report = %+v", report)
	}
}

func TestRefreshHookRegistrationsLeavesALinkedSettingsFileAlone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	// GIVEN settings linked to a shared file holding a retired rule
	root := installedProject(t, "claude")
	set := providerHookSet(t, root, "claude")
	editConfig(t, set.config, func(config map[string]any) {
		perms := config["permissions"].(map[string]any)
		perms["allow"] = append(perms["allow"].([]any), "Bash(rtk:*)")
	})
	shared := filepath.Join(t.TempDir(), "settings.json")
	writeTestFile(t, shared, readFile(t, set.config), 0o644)
	if err := os.Remove(set.config); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(shared, set.config); err != nil {
		t.Fatal(err)
	}
	want := readFile(t, shared)

	// WHEN refreshing
	report := refreshRegistrations(t, root)

	// THEN neither is written and the due change is reported
	if target, err := os.Readlink(set.config); err != nil || target != shared {
		t.Errorf("link = %q (%v)", target, err)
	}
	if readFile(t, shared) != want {
		t.Error("the link's target was written")
	}
	if got := reportLines(report, blocked); !strings.Contains(got, "Bash(rtk:*)") {
		t.Errorf("blocked = %q", got)
	}
}

func TestRefreshHookRegistrationsLeavesMalformedSettingsAlone(t *testing.T) {
	// GIVEN an installed project whose settings no longer parse
	root := installedProject(t, "claude")
	set := providerHookSet(t, root, "claude")
	writeTestFile(t, set.config, "{", 0o644)
	before := treeSnapshot(t, root)

	// WHEN refreshing; RefreshInstalledHooks is what reports it
	refreshRegistrations(t, root)
	hooks, err := RefreshInstalledHooks(root)
	if err != nil {
		t.Fatal(err)
	}

	// THEN nothing is written
	assertSnapshotUnchanged(t, root, before)
	if !slices.Equal(hooks.MalformedConfigs, []string{set.config}) {
		t.Errorf("malformed = %v", hooks.MalformedConfigs)
	}
}
