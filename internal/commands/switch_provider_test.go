package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	lizalog "github.com/liza-mas/liza/internal/log"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/rolemodels"
)

func (w *switchWatch) readModels() string {
	w.t.Helper()
	data, err := os.ReadFile(paths.New(w.root).ModelsPath())
	if err != nil {
		w.t.Fatal(err)
	}
	return string(data)
}

// switchTo runs switch-provider with a preflight that passes.
func (w *switchWatch) switchTo(target, cli string) error {
	_, err := SwitchProvider(SwitchProviderOptions{
		ProjectRoot: w.root, Target: target, CLI: cli, Reason: "test",
		Preflight: func(string, rolemodels.Entry) error { return nil },
	})
	return err
}

func (w *switchWatch) mustSwitchTo(target, cli string) {
	w.t.Helper()
	if err := w.switchTo(target, cli); err != nil {
		w.t.Fatal(err)
	}
}

func (w *switchWatch) reviewerSelection() switchedSelection {
	w.t.Helper()
	record, err := readProviderSwitchRecord(w.root)
	if err != nil {
		w.t.Fatal(err)
	}
	selection, ok := record.covering(reviewerRole, 0)
	if !ok {
		w.t.Fatalf("no record for %s: %+v", reviewerRole, record)
	}
	return selection
}

func TestSwitchProviderChangesOnlyItsTarget(t *testing.T) {
	const before = "# notes\ndefaults:\n  doer: {cli: claude}\n  reviewer: {cli: claude} # keep me\nroles:\n  code-plan-reviewer: {cli: gemini}\n"
	w := newSwitchWatch(t, switchReviewState(), before)
	var checked []string
	result, err := SwitchProvider(SwitchProviderOptions{
		ProjectRoot: w.root, Target: "reviewer", CLI: "codex", Model: "m", Reason: "quota used up",
		Preflight: func(role string, entry rolemodels.Entry) error {
			checked = append(checked, role+" "+entry.CLI+" "+entry.Model)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Replace(before, "{cli: claude} # keep me", "{cli: codex, model: m} # keep me", 1); w.readModels() != want {
		t.Errorf("models file =\n%s\nwant\n%s", w.readModels(), want)
	}
	if len(checked) != 1 || !strings.HasSuffix(checked[0], " codex m") {
		t.Errorf("preflights = %q, want one of the new entry", checked)
	}
	if !result.Changed || len(result.OwnEntry) != 1 || result.OwnEntry[0] != "code-plan-reviewer" {
		t.Errorf("result = %+v, want a change that names the role keeping its own entry", result)
	}
	entries, err := lizalog.New(paths.New(w.root).LogPath()).Read()
	if err != nil || len(entries) != 1 || entries[0].Action != switchProviderLogAction || !strings.Contains(entries[0].Detail, "quota used up") {
		t.Errorf("activity log = %+v, %v; want one entry with the reason", entries, err)
	}
	if current := w.reviewerSelection(); current.Pending != nil || current.Current.CLI != "codex" || current.Current.PreflightedAt.IsZero() || current.Current.Baseline {
		t.Errorf("record = %+v, want the finished, preflighted switch", current)
	}
}

func TestSwitchProviderRefusalsChangeNothing(t *testing.T) {
	const list = "defaults:\n  reviewer:\n    - {cli: claude}\n    - {cli: gemini}\n"
	pass := func(string, rolemodels.Entry) error { return nil }
	for name, tc := range map[string]struct {
		models string
		opts   SwitchProviderOptions
		want   string
	}{
		"failed preflight": {switchToClaude, SwitchProviderOptions{Target: "reviewer", CLI: "codex", Preflight: func(string, rolemodels.Entry) error {
			return errors.New("sign-in check failed")
		}}, "sign-in check failed"},
		"unknown role":            {switchToClaude, SwitchProviderOptions{Target: "nobody", CLI: "codex", Preflight: pass}, "unknown role"},
		"unknown CLI":             {switchToClaude, SwitchProviderOptions{Target: "reviewer", CLI: "nothing", Preflight: pass}, "unknown CLI"},
		"list without an item":    {list, SwitchProviderOptions{Target: "reviewer", CLI: "codex", Preflight: pass}, "list of 2 entries"},
		"item of a single entry":  {switchToClaude, SwitchProviderOptions{Target: "reviewer", Item: 1, CLI: "codex", Preflight: pass}, "not an entry list"},
		"role inheriting a list":  {list, SwitchProviderOptions{Target: reviewerRole, CLI: "codex", Preflight: pass}, "takes its entry list from defaults.reviewer"},
		"item, inherited list":    {list, SwitchProviderOptions{Target: reviewerRole, Item: 2, CLI: "codex", Preflight: pass}, "takes its entry list from defaults.reviewer"},
		"model on a CLI without":  {switchToClaude, SwitchProviderOptions{Target: "reviewer", CLI: "gemini", Model: "m", Preflight: pass}, "does not support model selection"},
		"blank reason (explicit)": {switchToClaude, SwitchProviderOptions{Target: "reviewer", CLI: "codex", Reason: " ", Preflight: pass}, "reason is required"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newSwitchWatch(t, switchReviewState(), tc.models)
			tc.opts.ProjectRoot = w.root
			if tc.opts.Reason == "" {
				tc.opts.Reason = "test"
			}
			_, err := SwitchProvider(tc.opts)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want %q", err, tc.want)
			}
			if w.readModels() != tc.models {
				t.Errorf("models file changed:\n%s", w.readModels())
			}
			if _, err := os.Stat(providerSwitchRecordPath(w.root)); !os.IsNotExist(err) {
				t.Errorf("a refused switch wrote its record: %v", err)
			}
		})
	}
}

func TestSwitchProviderToTheSameEntryChecksNothing(t *testing.T) {
	w := newSwitchWatch(t, switchReviewState(), switchToClaude)
	result, err := SwitchProvider(SwitchProviderOptions{ProjectRoot: w.root, Target: "reviewer", CLI: "claude", Reason: "test",
		Preflight: func(string, rolemodels.Entry) error { return errors.New("called") }})
	if err != nil || result.Changed {
		t.Errorf("result = %+v, %v; want an unchanged success", result, err)
	}
}

func TestSwitchProviderRefusesAFileEditedDuringThePreflight(t *testing.T) {
	const edited = "defaults:\n  reviewer: {cli: gemini}\n"
	w := newSwitchWatch(t, switchReviewState(), switchToClaude)
	_, err := SwitchProvider(SwitchProviderOptions{ProjectRoot: w.root, Target: "reviewer", CLI: "codex", Reason: "test",
		Preflight: func(string, rolemodels.Entry) error {
			w.writeModels(edited)
			return nil
		}})
	if err == nil || !strings.Contains(err.Error(), "changed from claude to gemini") {
		t.Errorf("error = %v, want the concurrent edit named", err)
	}
	if w.readModels() != edited {
		t.Errorf("the concurrent edit was overwritten:\n%s", w.readModels())
	}
}

// A role that gets its own entry during the preflight of the default keeps it,
// and the report says so.
func TestSwitchProviderReportsAnEntryAddedDuringThePreflight(t *testing.T) {
	w := newSwitchWatch(t, switchReviewState(), switchToClaude)
	result, err := SwitchProvider(SwitchProviderOptions{ProjectRoot: w.root, Target: "reviewer", CLI: "codex", Reason: "test",
		Preflight: func(string, rolemodels.Entry) error {
			w.writeModels(switchToClaude + "roles:\n  " + reviewerRole + ": {cli: gemini}\n")
			return nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Changed || slices.Contains(result.Roles, reviewerRole) || !slices.Equal(result.OwnEntry, []string{reviewerRole}) {
		t.Errorf("result = %+v, want %s reported as keeping its own entry", result, reviewerRole)
	}
	if models := w.readModels(); !strings.Contains(models, "gemini") || !strings.Contains(models, "codex") {
		t.Errorf("models file = %q, want both entries", models)
	}
}

// The incident through the command: the provider passed its preflight, no
// watcher had run yet, and still nobody claims.
func TestSwitchProviderThenNoClaimAlerts(t *testing.T) {
	state := switchReviewState()
	w := newSwitchWatch(t, state, switchToClaude)
	w.mustSwitchTo("reviewer", "codex")
	wantAlerts(t, w.check(state, time.Second))
	wantAlerts(t, w.check(state, 31*time.Second), []string{"NOT CLAIMING", "codex", "review-1", "preflight passed at"})
}

func TestSwitchProviderThenAnEditBackIsANewSwitch(t *testing.T) {
	state := switchReviewState()
	w := newSwitchWatch(t, state, switchToClaude)
	w.mustSwitchTo("reviewer", "codex")
	w.writeModels(switchToClaude)
	w.check(state, 10*time.Second)
	wantAlerts(t, w.check(state, 31*time.Second), []string{"claude", "not preflighted", "--cli codex"})
}

// A process can die at any step of the publication; whoever comes next decides
// from what models.yaml holds.
func TestInterruptedSwitchIsSettledFromTheModelsFile(t *testing.T) {
	interrupted := func(t *testing.T, modelsFile string) (*switchWatch, *models.State, time.Time) {
		t.Helper()
		state := switchReviewState()
		w := newSwitchWatch(t, state, switchToClaude)
		w.check(state, 0)
		record, err := readProviderSwitchRecord(w.root)
		if err != nil {
			t.Fatal(err)
		}
		published, err := rolemodels.Parse([]byte(switchToCodex))
		if err != nil {
			t.Fatal(err)
		}
		since := w.now.Add(time.Second)
		record.announce(published, rolemodels.Entry{CLI: "codex"}, since, since)
		if err := record.write(w.root); err != nil {
			t.Fatal(err)
		}
		w.writeModels(modelsFile)
		return w, state, since
	}
	t.Run("before publication", func(t *testing.T) {
		w, state, _ := interrupted(t, switchToClaude)
		w.check(state, 10*time.Second)
		if got := w.reviewerSelection(); got.Pending != nil || got.Current.CLI != "claude" || !got.Current.Baseline {
			t.Errorf("record = %+v, want the untouched baseline", got)
		}
	})
	t.Run("after publication", func(t *testing.T) {
		w, state, since := interrupted(t, switchToCodex)
		// A reviewer started on the published file claims before the recovery.
		state.Tasks[0].History = append(state.Tasks[0].History, claimEvent("codex", "", 1, since.Add(time.Second)))
		w.check(state, 10*time.Second)
		got := w.reviewerSelection()
		if got.Pending != nil || got.Current.CLI != "codex" || !got.Current.Since.Equal(since) || !got.Current.PreflightedAt.Equal(since) {
			t.Errorf("record = %+v, want the switch as it was announced", got)
		}
		if got.Current.ClaimedAt.IsZero() {
			t.Error("the claim made before the recovery was lost")
		}
	})
	t.Run("another edit meanwhile", func(t *testing.T) {
		w, state, _ := interrupted(t, "defaults:\n  reviewer: {cli: gemini}\n")
		w.check(state, 10*time.Second)
		if got := w.reviewerSelection(); got.Pending != nil || got.Current.CLI != "gemini" || !got.Current.PreflightedAt.IsZero() {
			t.Errorf("record = %+v, want an edit nobody preflighted", got)
		}
	})
}

func TestSwitchProviderFailedPublicationLeavesNoSwitch(t *testing.T) {
	w := newSwitchWatch(t, switchReviewState(), switchToClaude)
	pass := func(string, rolemodels.Entry) error { return nil }
	s, err := newProviderSwitch(SwitchProviderOptions{ProjectRoot: w.root, Target: "reviewer", CLI: "codex", Reason: "test", Preflight: pass})
	if err != nil {
		t.Fatal(err)
	}
	published := s.publishFile
	s.publishFile = func(string, []byte) error { return errors.New("disk full") }
	result := &SwitchProviderResult{}
	err = s.publish(rolemodels.Entry{CLI: "claude"}, w.now, result)
	if err == nil || !strings.Contains(err.Error(), "nothing was switched") {
		t.Errorf("error = %v, want the failed write", err)
	}
	if got := w.reviewerSelection(); got.Pending != nil || got.Current.CLI != "claude" {
		t.Errorf("record = %+v, want no pending switch", got)
	}
	s.publishFile = published
	if err := s.publish(rolemodels.Entry{CLI: "claude"}, w.now, result); err != nil {
		t.Errorf("retry = %v, want it to succeed", err)
	}
}

func TestSwitchRecordDoesNotGrow(t *testing.T) {
	w := newSwitchWatch(t, switchReviewState(), switchToClaude)
	size := func() int {
		record, err := readProviderSwitchRecord(w.root)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		return len(data)
	}
	var first int
	for i := range 10 {
		w.now = w.now.Add(time.Second)
		w.mustSwitchTo("reviewer", []string{"codex", "claude"}[i%2])
		if i == 1 {
			first = size()
		}
	}
	// Timestamps drop trailing zeros, so allow each a few characters.
	if last := size(); last > first+40*len(reviewerRoles(mustResolver(t, w.root))) {
		t.Errorf("record grew from %d to %d bytes", first, last)
	}
}

// A watcher that read models.yaml before a command switched it must not record
// what it read.
func TestStaleWatcherDoesNotUndoACommandSwitch(t *testing.T) {
	state := switchReviewState()
	w := newSwitchWatch(t, state, switchToClaude)
	pr := mustResolver(t, w.root)
	done := make(chan error, 1)
	err := withProviderSwitchLock(w.root, func() error {
		stale := &switchedProviderCheck{state: state, pr: pr, config: WatchConfig{ProjectRoot: w.root, StateCache: map[string]time.Time{}}, now: w.now}
		go func() {
			_, err := stale.updateRecord() // reads the baseline, then waits for the lock
			done <- err
		}()
		select {
		case err := <-done:
			return fmt.Errorf("the watcher finished (%v) while the command held the lock", err)
		case <-time.After(100 * time.Millisecond):
		}
		s, err := newProviderSwitch(SwitchProviderOptions{ProjectRoot: w.root, Target: "reviewer", CLI: "codex", Reason: "test"})
		if err != nil {
			return err
		}
		return s.publish(rolemodels.Entry{CLI: "claude"}, w.now, &SwitchProviderResult{})
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Errorf("the watcher failed: %v", err)
	}
	if got := w.reviewerSelection(); got.Current.CLI != "codex" || got.Current.PreflightedAt.IsZero() {
		t.Errorf("record = %+v, want the command's switch", got)
	}
}
