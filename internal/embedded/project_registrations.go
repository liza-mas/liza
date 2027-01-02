package embedded

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/filelock"
)

// This file keeps the release-owned entries of the hook configs and settings
// init wrote at this release (DEV-1340, ADR-0273). Everything else in those
// files is the person's and is never changed.

// hookRegistration is one hook a config registers: the unit a refresh adds,
// updates or leaves alone. ID is the managed script's name or the engine
// subcommand it runs.
type hookRegistration struct {
	Event   string `json:"event"`
	Matcher string `json:"matcher,omitempty"`
	ID      string `json:"id"`
	// Hook is the hook object without its matcher. In the record it is the
	// object init or a refresh left installed, and nil for a registration the
	// engine knows about but did not write.
	Hook map[string]any `json:"hook,omitempty"`
	// Kept is what the person was last told about a registration left as it
	// is, so that they are told once.
	Kept string `json:"kept,omitempty"`
	// Head is the commit checked out when the hook was last seen installed.
	Head string `json:"head,omitempty"`
	// Removed is the commit checked out when a removal was last settled.
	Removed string `json:"removed,omitempty"`
}

func (r hookRegistration) sameSlot(o hookRegistration) bool {
	return r.Event == o.Event && r.ID == o.ID && r.Matcher == o.Matcher
}

func (r hookRegistration) label() string {
	if r.Matcher != "" {
		return fmt.Sprintf("%s[%s] %s", r.Event, r.Matcher, r.ID)
	}
	return r.Event + " " + r.ID
}

// foundHook is a registration in an installed config and where it sits.
type foundHook struct {
	hookRegistration
	entry int
	// index is the position in the entry's "hooks" list, -1 when the entry is
	// itself the hook (Copilot).
	index   int
	claimed bool
}

// engineHookSubcommands are the hooks that run the engine rather than a script.
var engineHookSubcommands = []string{"hook-write-gate", "hook-stop-guard"}

const codexCatchFiles = "^apply_patch$|^mcp__filesystem__|^mcp__morph-mcp__edit_file$"

// registeredBeforeRecords is what installations made before records may have
// registered: the hooks of v0.9.1, and for Copilot, which came after it, the
// hooks it started with. v0.10.0 added only hook-stop-guard, which is left out:
// without a record, a project that lacks it cannot be told from one of v0.9.1. In a project with no record,
// one of these that is missing counts as removed only if the file shows a hook
// of the same release or a later one (hookReleases): older installations never
// had it. Any other hook is new and is registered. The list is closed: a hook
// added later is new by not being in it.
var registeredBeforeRecords = map[string][]hookRegistration{
	"claude": {
		{Event: "SessionStart", ID: "session-context.sh"},
		{Event: "PreToolUse", ID: "enforce-init.sh"},
		{Event: "PreToolUse", Matcher: "Bash", ID: "git-guard.sh"},
		{Event: "PreToolUse", Matcher: "Bash", ID: "rtk-guard.sh"},
		{Event: "PreToolUse", Matcher: "Read", ID: "worktree-path-guard.sh"},
		{Event: "PreToolUse", Matcher: "Write", ID: "worktree-path-guard.sh"},
		{Event: "PreToolUse", Matcher: "Edit", ID: "worktree-path-guard.sh"},
		{Event: "PreToolUse", Matcher: "MultiEdit", ID: "worktree-path-guard.sh"},
	},
	"codex": {
		{Event: "SessionStart", Matcher: "^startup$", ID: "session-context.sh"},
		{Event: "PreToolUse", ID: "enforce-init.sh"},
		{Event: "PreToolUse", Matcher: "^Bash$", ID: "git-guard.sh"},
		{Event: "PreToolUse", Matcher: codexCatchFiles, ID: "worktree-path-guard.sh"},
	},
	"copilot": {
		{Event: "SessionStart", ID: "session-context.sh"},
		{Event: "PreToolUse", ID: "enforce-init.sh"},
		{Event: "PreToolUse", Matcher: "Bash", ID: "git-guard.sh"},
		{Event: "PreToolUse", Matcher: "Bash", ID: "rtk-guard.sh"},
		{Event: "PreToolUse", Matcher: "Read|Write|Edit|MultiEdit", ID: "worktree-path-guard.sh"},
	},
}

// hookReleases orders the Claude and Codex hooks by the tagged release that
// first shipped them: enforce-init.sh and git-guard.sh from v0.5.0, then
// rtk-guard.sh in v0.6.0, then the rest in v0.8.0 or later. Copilot started
// with all of its own.
var hookReleases = map[string]int{
	"enforce-init.sh": 0, "git-guard.sh": 0,
	"rtk-guard.sh":       1,
	"session-context.sh": 2, "worktree-path-guard.sh": 2, "hook-write-gate": 2, "hook-stop-guard": 2,
}

// keptRemoved marks a removed registration the person has been told about.
const keptRemoved = "removed"

// HookNotice is something about a release entry the person should read once.
type HookNotice struct {
	Message string
	Fix     string
}

// HookConfigFile is what a refresh did with one hook config or settings file.
type HookConfigFile struct {
	Path string
	// Changes were written.
	Changes []string
	// Notices are new to the person: a hook newly left out, an edit newly
	// kept, or a hook registered again.
	Notices []HookNotice
	// Known are entries left as they are that the person was told about.
	Known []string
	// Blocked are changes that are due and could not be made.
	Blocked []string
}

func (f HookConfigFile) empty() bool {
	return len(f.Changes)+len(f.Notices)+len(f.Known)+len(f.Blocked) == 0
}

// HookConfigReport describes what RefreshHookRegistrations did.
type HookConfigReport struct {
	// Prepared reports whether init set up any provider's hooks here.
	Prepared bool
	Files    []HookConfigFile
}

// RefreshHookRegistrations brings the release-owned entries of the hook
// configs and settings init wrote in projectRoot to this release: retired
// allow rules are removed, new hooks registered and unedited outdated entries
// updated. It never creates a config, adds an allow rule or changes an entry
// of the person's. A config that is a link is reported, not written; one that
// cannot be parsed is left to RefreshInstalledHooks' report. Run it after
// RefreshInstalledHooks: a hook is registered only when its script is current.
func RefreshHookRegistrations(projectRoot string) (HookConfigReport, error) {
	recordPath := hookRecordPath(projectRoot)
	asked := map[string]gitAnswer{}
	report, dirty, err := refreshHookRegistrations(projectRoot, recordPath, false, asked)
	if err != nil || !dirty {
		return report, err
	}
	if recordPath == "" {
		report, _, err = refreshHookRegistrations(projectRoot, recordPath, true, asked)
		return report, err
	}
	// Two refreshes at once: the second must read the first's config and
	// record together, or it would take a hook just added for a removed one.
	// A run with nothing to write takes no lock and writes nothing.
	// The plan is not returned when the lock fails: it was not applied.
	var written HookConfigReport
	err = filelock.New(recordPath).WithLockOperation("refresh-hooks", func() error {
		var err error
		written, _, err = refreshHookRegistrations(projectRoot, recordPath, true, asked)
		return err
	})
	return written, err
}

// refreshHookRegistrations plans, and with write applies, the refresh. dirty
// reports that a file differs from what it should hold.
func refreshHookRegistrations(projectRoot, recordPath string, write bool, asked map[string]gitAnswer) (report HookConfigReport, dirty bool, err error) {
	sets, err := projectHookSets(projectRoot)
	if err != nil {
		return report, false, err
	}
	record, recorded, recordErr := readHookRecord(recordPath)
	for _, set := range sets {
		data, err := readRegularFile(set.config)
		if err != nil {
			// Absent, or reported by RefreshInstalledHooks.
			continue
		}
		config, err := decodeJSONObject(data)
		if err != nil {
			continue
		}
		previous, hasRecord := record.Providers[set.name]
		anchored := false
		walkJSONStrings(config, func(command string) { anchored = anchored || set.isAnchor(command) })
		if !anchored && !hasRecord {
			continue
		}
		report.Prepared = true

		file := HookConfigFile{Path: set.config}
		if recordErr != nil {
			// Without the record a removed hook cannot be told from a new one.
			file.Blocked = append(file.Blocked, fmt.Sprintf("cannot read the record of installed hooks %s: %v; delete it to start a new one", recordPath, recordErr))
		}
		git := askGit(projectRoot, set.config, asked)
		if git.err != nil {
			// A guess could drop a hook for good: judge it on a later run.
			file.Blocked = append(file.Blocked, fmt.Sprintf("Git did not answer about it, so it was left as it is: %v", git.err))
			report.Files = append(report.Files, file)
			continue
		}
		restored := false
		if set.name == "claude" {
			restored = slices.ContainsFunc(existingRetiredAllowRules(config), func(rule string) bool { return slices.Contains(record.Retired, rule) })
			file.Changes = removeRetiredAllowRules(config)
		}
		// next stays nil unless the hooks were judged: an empty record would
		// make every missing hook look new.
		var next []hookRegistration
		if recordErr == nil {
			if next, err = refreshHooks(set, config, previous, hasRecord, restored, git, &file); err != nil {
				file.Blocked = append(file.Blocked, err.Error())
				next = nil
			}
		}

		if len(file.Changes) > 0 {
			state, info, err := inspectProjectPath(projectRoot, set.config)
			if err != nil {
				return report, dirty, fmt.Errorf("inspect %s: %w", set.config, err)
			}
			if state != projectPathRegular {
				file.Blocked = append(file.Blocked, "it is a link or sits in a linked directory, so these changes were not made: "+strings.Join(file.Changes, "; "))
				file.Changes = nil
				report.Files = append(report.Files, file)
				continue
			}
			dirty = true
			if write {
				output, err := encodeJSONObject(config, bytes.HasSuffix(data, []byte("\n")))
				if err != nil {
					return report, dirty, fmt.Errorf("encode %s: %w", set.config, err)
				}
				if err := publishFile(set.config, output, info.Mode().Perm(), true); err != nil {
					return report, dirty, fmt.Errorf("write %s: %w", set.config, err)
				}
			}
		}
		if !file.empty() {
			report.Files = append(report.Files, file)
		}
		if next != nil {
			record.Providers[set.name] = next
			if set.name == "claude" {
				record.Retired = slices.Sorted(slices.Values(retiredAllowRules))
			}
		}
	}

	if recordErr != nil || !report.Prepared {
		return report, dirty, nil
	}
	changed, err := writeHookRecord(recordPath, record, recorded, write)
	return report, dirty || changed, err
}

// removeRetiredAllowRules drops the retired rules from permissions.allow and
// names each one removed.
func removeRetiredAllowRules(settings map[string]any) []string {
	var changes []string
	for _, rule := range existingRetiredAllowRules(settings) {
		changes = append(changes, "removed the retired allow rule "+rule)
	}
	if len(changes) > 0 {
		perms := settings["permissions"].(map[string]any)
		perms["allow"] = slices.DeleteFunc(perms["allow"].([]any), isRetiredAllowRule)
	}
	return changes
}

// releaseRegistrations returns the hooks this release registers for set.
func releaseRegistrations(set installedHookSet) ([]*foundHook, error) {
	config, err := decodeJSONObject(renderEmbeddedAsset(set.release))
	if err != nil {
		return nil, fmt.Errorf("parse the embedded %s hook config: %w", set.name, err)
	}
	return registrationsIn(config, set)
}

// registrationsIn lists the registrations of set's hooks in config, the
// person's other hooks left out.
func registrationsIn(config map[string]any, set installedHookSet) ([]*foundHook, error) {
	raw, ok := config["hooks"]
	if !ok {
		return nil, nil
	}
	events, ok := raw.(map[string]any)
	if !ok {
		return nil, errors.New(`its "hooks" is not an object`)
	}
	var found []*foundHook
	add := func(event, matcher string, hook map[string]any, entry, index int) {
		if id := releaseHookID(hook, set); id != "" {
			found = append(found, &foundHook{hookRegistration: hookRegistration{Event: event, Matcher: matcher, ID: id, Hook: hook}, entry: entry, index: index})
		}
	}
	for _, event := range slices.Sorted(maps.Keys(events)) {
		entries, ok := events[event].([]any)
		if !ok {
			return nil, fmt.Errorf("its hooks.%s is not a list", event)
		}
		for i, entry := range entries {
			fields, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			matcher, _ := fields["matcher"].(string)
			list, nested := fields["hooks"].([]any)
			if !nested {
				hook := maps.Clone(fields)
				delete(hook, "matcher")
				add(event, matcher, hook, i, -1)
				continue
			}
			for j, item := range list {
				if hook, ok := item.(map[string]any); ok {
					add(event, matcher, hook, i, j)
				}
			}
		}
	}
	return found, nil
}

// releaseHookID names the release hook a hook object runs, "" for one of the
// person's own.
func releaseHookID(hook map[string]any, set installedHookSet) string {
	for _, field := range []string{"command", "bash", "powershell"} {
		command, ok := hook[field].(string)
		if !ok {
			continue
		}
		for name := range set.contents {
			if strings.Contains(command, "."+set.name+"/hooks/"+name) {
				return name
			}
		}
		for _, subcommand := range engineHookSubcommands {
			if strings.Contains(command, brand.Command(subcommand)) {
				return subcommand
			}
		}
	}
	return ""
}

// uneditedEarlier reports whether found is an entry the engine wrote and the
// person has not changed: what the record says was installed, or a shape an
// earlier release shipped.
func uneditedEarlier(set installedHookSet, found, release hookRegistration, record []hookRegistration) bool {
	for _, r := range record {
		if r.sameSlot(found) && r.Hook != nil && reflect.DeepEqual(r.Hook, found.Hook) {
			return true
		}
	}
	hook := maps.Clone(found.Hook)
	matcher := found.Matcher
	if command, _ := hook["command"].(string); set.name == "codex" && obsoleteGeneratedCodexHookID(command) == found.ID {
		hook["command"] = release.Hook["command"]
		status, _ := release.Hook["statusMessage"].(string)
		for _, title := range []string{"Liza", "Omni"} {
			if hook["statusMessage"] == strings.ReplaceAll(status, brand.RuntimeValues().NameTitle, title) {
				hook["statusMessage"] = status
			}
		}
		// The first SessionStart registration had no matcher.
		if matcher == "" && found.Event == "SessionStart" {
			matcher = release.Matcher
		}
	}
	// SessionStart's timeout was 5 seconds before it was raised.
	if found.ID == "session-context.sh" && found.Event == "SessionStart" && hook["timeout"] == json.Number("5") {
		hook["timeout"] = release.Hook["timeout"]
	}
	return matcher == release.Matcher && reflect.DeepEqual(hook, release.Hook)
}

type slotState int

const (
	slotMissing slotState = iota
	slotCurrent
	slotOutdated
	slotEdited
)

// hookRefresh holds one config's registrations beside the release's.
type hookRefresh struct {
	set       installedHookSet
	release   []*foundHook
	found     []*foundHook
	events    map[string]any
	record    []hookRegistration
	hasRecord bool
	// git is what Git says about the config.
	git gitAnswer
	// restored: the file holds something only an earlier state of it had.
	restored bool
	// shipped is the latest hookReleases step the file shows.
	shipped int
	// states and claimed say, per release registration, which installed hook
	// holds it and how.
	states  []slotState
	claimed []*foundHook
}

// refreshHooks applies the release's registrations to config, records in file
// what it did, and returns the set's new record.
func refreshHooks(set installedHookSet, config map[string]any, record []hookRegistration, hasRecord, restored bool, git gitAnswer, file *HookConfigFile) ([]hookRegistration, error) {
	release, err := releaseRegistrations(set)
	if err != nil {
		return nil, err
	}
	found, err := registrationsIn(config, set)
	if err != nil {
		return nil, err
	}
	events, _ := config["hooks"].(map[string]any)
	h := &hookRefresh{
		set: set, release: release, found: found, events: events,
		record: record, hasRecord: hasRecord,
		restored: restored, git: git,
		states: make([]slotState, len(release)), claimed: make([]*foundHook, len(release)),
	}
	for _, f := range found {
		if set.name != "copilot" {
			h.shipped = max(h.shipped, hookReleases[f.ID])
		}
		h.restored = h.restored || h.outdatedSinceRecorded(f)
	}
	h.match()

	var next, additions []hookRegistration
	for i := range release {
		slot, add := h.apply(i, file)
		if slot.ID != "" {
			next = append(next, slot)
		}
		if add {
			additions = append(additions, slot)
		}
	}
	h.removeObsolete(file)
	h.add(config, additions)

	// Slots an earlier release had stay recorded.
	for _, old := range record {
		if !slices.ContainsFunc(next, old.sameSlot) {
			next = append(next, old)
		}
	}
	return next, nil
}

// known: init or a refresh has dealt with this registration before, or an
// installation without a record had it.
func (h *hookRefresh) known(r hookRegistration) bool {
	if !h.hasRecord {
		return slices.ContainsFunc(registeredBeforeRecords[h.set.name], r.sameSlot) &&
			(h.set.name == "copilot" || hookReleases[r.ID] <= h.shipped)
	}
	return slices.ContainsFunc(h.record, r.sameSlot)
}

// recorded is the record's entry for r's slot, the zero value if it has none.
func (h *hookRefresh) recorded(r hookRegistration) hookRegistration {
	if i := slices.IndexFunc(h.record, r.sameSlot); i >= 0 {
		return h.record[i]
	}
	return hookRegistration{}
}

// outdatedSinceRecorded: f has a shape an earlier release shipped although a
// later one was recorded here, so the file has gone back.
func (h *hookRefresh) outdatedSinceRecorded(f *foundHook) bool {
	was := h.recorded(f.hookRegistration).Hook
	if was == nil || reflect.DeepEqual(was, f.Hook) {
		return false
	}
	return slices.ContainsFunc(h.release, func(r *foundHook) bool {
		return r.Event == f.Event && r.ID == f.ID && !reflect.DeepEqual(r.Hook, f.Hook) &&
			uneditedEarlier(h.set, f.hookRegistration, r.hookRegistration, nil)
	})
}

// tell reports a registration left as it is: as a notice the first time, and
// quietly while nothing about it changes.
func (h *hookRefresh) tell(file *HookConfigFile, slot hookRegistration, notice HookNotice) {
	if h.recorded(slot).Kept == slot.Kept {
		file.Known = append(file.Known, notice.Message)
		return
	}
	file.Notices = append(file.Notices, notice)
}

// claim gives each release registration still without one the first
// unclaimed installed hook of its event and name that matches.
func (h *hookRefresh) claim(state slotState, match func(f *foundHook, r hookRegistration) bool) {
	for i, r := range h.release {
		if h.states[i] != slotMissing {
			continue
		}
		for _, f := range h.found {
			if !f.claimed && f.Event == r.Event && f.ID == r.ID && match(f, r.hookRegistration) {
				f.claimed, h.claimed[i], h.states[i] = true, f, state
				break
			}
		}
	}
}

func (h *hookRefresh) match() {
	h.claim(slotCurrent, func(f *foundHook, r hookRegistration) bool {
		return f.Matcher == r.Matcher && reflect.DeepEqual(f.Hook, r.Hook)
	})
	h.claim(slotOutdated, func(f *foundHook, r hookRegistration) bool {
		// A matcher is moved only from one the release no longer has for this
		// hook, or a removed entry's slot would take another's; and it covers
		// every hook of its entry, so only for an entry of ours alone.
		movable := h.soleHook(f) && !slices.ContainsFunc(h.release, func(s *foundHook) bool { return s.sameSlot(f.hookRegistration) })
		return (f.Matcher == r.Matcher || movable) && uneditedEarlier(h.set, f.hookRegistration, r, h.record)
	})
	h.claim(slotEdited, func(f *foundHook, r hookRegistration) bool { return f.Matcher == r.Matcher })
	// A known hook under another matcher is the person's edit of it; a new one
	// is not held back by their own registration of the same script.
	h.claim(slotEdited, func(_ *foundHook, r hookRegistration) bool { return h.known(r) })
}

func (h *hookRefresh) soleHook(f *foundHook) bool {
	if f.index < 0 {
		return true
	}
	entry := h.events[f.Event].([]any)[f.entry].(map[string]any)
	return len(entry["hooks"].([]any)) == 1
}

// apply handles release registration i: it returns what to record for it, and
// whether to append it to the config.
func (h *hookRefresh) apply(i int, file *HookConfigFile) (slot hookRegistration, add bool) {
	r := h.release[i]
	slot = r.hookRegistration
	switch h.states[i] {
	case slotCurrent:
		return h.seen(slot), false
	case slotOutdated:
		f := h.claimed[i]
		file.Changes = append(file.Changes, fmt.Sprintf("updated %s (%s)", f.label(), describeRegistrationChange(f.hookRegistration, slot)))
		replaceHook(h.events, f, slot)
		return h.seen(slot), false
	case slotEdited:
		f := h.claimed[i]
		kept := h.notInstalled(slot)
		kept.Kept = editedShape(f.hookRegistration, slot)
		kept.Head = h.git.head
		h.tell(file, kept, HookNotice{
			Message: fmt.Sprintf("kept your edited %s; this release registers %s", f.label(), r.label()),
			Fix:     h.takeReleaseAdvice(f, slot),
		})
		return kept, false
	}
	// An entry with no matcher already runs the hook for every tool.
	if slices.ContainsFunc(h.found, func(f *foundHook) bool {
		return f.Event == r.Event && f.Matcher == "" && reflect.DeepEqual(f.Hook, r.Hook)
	}) {
		return h.seen(slot), false
	}
	// The table of ADR-0273. Installed here and missing: with HEAD where it
	// was, the person removed it. After HEAD moved, a file that went back is
	// given it again. Any other is left out: for good when HEAD only moved
	// forward, so that committing the removal does not undo it, and else looked
	// at again on the next run.
	was := h.recorded(slot)
	if h.git.holds(was.Removed) {
		// Also after a branch that has the hook was seen: said quietly.
		removed := slot
		removed.Hook, removed.Kept, removed.Removed = nil, keptRemoved, was.Removed
		file.Known = append(file.Known, fmt.Sprintf("%s was removed here and was left out", r.label()))
		return removed, false
	}
	moved := was.Hook != nil && was.Head != h.git.head
	forward := was.Head == unbornHead || h.git.holds(was.Head)
	again := moved && (h.restored || h.git.unmodified)
	if h.known(slot) && !again {
		removed := slot
		removed.Hook, removed.Kept, removed.Removed = nil, keptRemoved, was.Removed
		switch {
		case moved && !forward:
			removed.Hook, removed.Head = was.Hook, was.Head
		case was.Hook != nil || was.Kept != keptRemoved:
			removed.Removed = h.git.head
		}
		h.tell(file, removed, HookNotice{
			Message: fmt.Sprintf("%s is not registered (removed, or never installed here) and was left out", r.label()),
			Fix:     fmt.Sprintf("run %s to add it, or keep it out", brand.Command("init")),
		})
		return removed, false
	}
	if content, script := h.set.contents[r.ID]; script {
		path := filepath.Join(h.set.dir, r.ID)
		if !linkedScriptCurrent(path, renderEmbeddedAsset(content)) {
			file.Blocked = append(file.Blocked, fmt.Sprintf("%s was not registered: %s is not this release's script", r.label(), path))
			// Not recorded, so a later run registers it.
			return hookRegistration{}, false
		}
	}
	file.Changes = append(file.Changes, "registered "+r.label())
	if again {
		file.Notices = append(file.Notices, HookNotice{
			Message: fmt.Sprintf("registered %s again: it was installed here and the file has gone back to an earlier state", r.label()),
			Fix:     "if you removed it yourself, remove it again and it stays out",
		})
	}
	return h.seen(slot), true
}

// takeReleaseAdvice says how init gets the release's entry in place of the
// edited one. init pairs entries by matcher and command: with another of
// either it would add the release's beside the person's, or not at all.
func (h *hookRefresh) takeReleaseAdvice(edited *foundHook, release hookRegistration) string {
	init := brand.Command("init")
	if h.set.name == "copilot" {
		return fmt.Sprintf("run %s and accept overwriting the file to take the release's, or keep yours", init)
	}
	if h.soleHook(edited) && edited.Matcher == release.Matcher && edited.Hook["command"] == release.Hook["command"] {
		return fmt.Sprintf("run %s and accept the replacement to take the release's entry, or keep yours", init)
	}
	return fmt.Sprintf("to take the release's entry, remove yours and then run %s; or keep yours", init)
}

// seen is the record of a hook installed in the file now.
func (h *hookRefresh) seen(slot hookRegistration) hookRegistration {
	slot.Head, slot.Removed = h.git.head, h.recorded(slot).Removed
	return slot
}

// notInstalled is the record of a slot the engine did not write: known from
// now on, keeping what was installed, to tell an outdated entry from an edited
// one later.
func (h *hookRefresh) notInstalled(slot hookRegistration) hookRegistration {
	slot.Hook = nil
	if j := slices.IndexFunc(h.record, slot.sameSlot); j >= 0 {
		slot.Hook, slot.Head, slot.Removed = h.record[j].Hook, h.record[j].Head, h.record[j].Removed
	}
	return slot
}

// removeObsolete drops an obsolete generated Codex registration left beside
// the current one, which would run the hook twice.
func (h *hookRefresh) removeObsolete(file *HookConfigFile) {
	if h.set.name != "codex" {
		return
	}
	var obsolete []*foundHook
	for _, f := range h.found {
		command, _ := f.Hook["command"].(string)
		if f.claimed || obsoleteGeneratedCodexHookID(command) != f.ID {
			continue
		}
		if slices.ContainsFunc(h.release, func(r *foundHook) bool {
			return r.Event == f.Event && r.ID == f.ID && uneditedEarlier(h.set, f.hookRegistration, r.hookRegistration, h.record)
		}) {
			obsolete = append(obsolete, f)
			file.Changes = append(file.Changes, "removed the obsolete registration "+f.label())
		}
	}
	removeHooks(h.events, obsolete)
}

// add appends a new entry per registration.
func (h *hookRefresh) add(config map[string]any, additions []hookRegistration) {
	if len(additions) == 0 {
		return
	}
	if h.events == nil {
		h.events = map[string]any{}
		config["hooks"] = h.events
	}
	for _, r := range additions {
		entries, _ := h.events[r.Event].([]any)
		h.events[r.Event] = append(entries, hookEntry(h.set, r))
	}
}

// hookEntry is the config entry registering r, shaped as the provider's.
func hookEntry(set installedHookSet, r hookRegistration) map[string]any {
	var entry map[string]any
	if set.name == "copilot" {
		entry = maps.Clone(r.Hook)
	} else {
		entry = map[string]any{"hooks": []any{maps.Clone(r.Hook)}}
	}
	if r.Matcher != "" {
		entry["matcher"] = r.Matcher
	}
	return entry
}

func replaceHook(events map[string]any, f *foundHook, r hookRegistration) {
	entries := events[f.Event].([]any)
	entry := entries[f.entry].(map[string]any)
	if f.index < 0 {
		entry = maps.Clone(r.Hook)
		entries[f.entry] = entry
	} else {
		entry["hooks"].([]any)[f.index] = maps.Clone(r.Hook)
	}
	if r.Matcher != "" {
		entry["matcher"] = r.Matcher
	} else {
		delete(entry, "matcher")
	}
}

// removeHooks removes the hooks, and an entry left without any. obsolete is in
// registrationsIn's order, so removing from the end keeps positions valid.
func removeHooks(events map[string]any, obsolete []*foundHook) {
	for _, f := range slices.Backward(obsolete) {
		entries := events[f.Event].([]any)
		if f.index >= 0 {
			entry := entries[f.entry].(map[string]any)
			list := slices.Delete(entry["hooks"].([]any), f.index, f.index+1)
			entry["hooks"] = list
			if len(list) > 0 {
				continue
			}
		}
		events[f.Event] = slices.Delete(entries, f.entry, f.entry+1)
	}
}

// describeRegistrationChange names what an update changes; a command is named,
// not quoted.
func describeRegistrationChange(old, release hookRegistration) string {
	keys := map[string]bool{}
	for key := range old.Hook {
		keys[key] = true
	}
	for key := range release.Hook {
		keys[key] = true
	}
	var diffs []string
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		switch {
		case reflect.DeepEqual(old.Hook[key], release.Hook[key]):
		case key == "command" || key == "bash" || key == "powershell":
			diffs = append(diffs, key)
		default:
			diffs = append(diffs, fmt.Sprintf("%s %s → %s", key, hookFieldValue(old.Hook, key), hookFieldValue(release.Hook, key)))
		}
	}
	if old.Matcher != release.Matcher {
		diffs = append(diffs, fmt.Sprintf("matcher %q → %q", old.Matcher, release.Matcher))
	}
	return strings.Join(diffs, ", ")
}
