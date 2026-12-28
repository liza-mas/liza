package commands

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/providersignal"
	"github.com/liza-mas/liza/internal/rolemodels"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// switchWatch drives the watch checks of one project over a scripted clock.
type switchWatch struct {
	t     *testing.T
	root  string
	now   time.Time
	cache map[string]time.Time
}

func newSwitchWatch(t *testing.T, state *models.State, modelsFile string) *switchWatch {
	t.Helper()
	originalNow := watchNow
	t.Cleanup(func() { watchNow = originalNow })
	w := &switchWatch{t: t, root: writeRepairAgentPoolState(t, state), now: time.Now().UTC(), cache: map[string]time.Time{}}
	watchNow = func() time.Time { return w.now }
	w.writeModels(modelsFile)
	return w
}

func (w *switchWatch) writeModels(content string) {
	w.t.Helper()
	if err := os.WriteFile(paths.New(w.root).ModelsPath(), []byte(content), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

// check runs one watch check after advancing the clock and returns the
// messages of the switched-provider alerts it raised.
func (w *switchWatch) check(state *models.State, after time.Duration) []string {
	w.t.Helper()
	w.now = w.now.Add(after)
	var out []string
	for _, alert := range RunChecksWithState(state, WatchConfig{ProjectRoot: w.root, StateCache: w.cache}) {
		if strings.HasPrefix(alert.Category, "SWITCHED PROVIDER") {
			out = append(out, alert.Category+": "+alert.Message)
		}
	}
	return out
}

func switchReviewState() *models.State {
	state := testhelpers.CreateValidState()
	state.Config.Mode = models.SystemModeRunning
	state.Tasks = []models.Task{testhelpers.BuildTaskByStatus("review-1", models.TaskStatusReadyForReview, time.Now().UTC())}
	return state
}

const (
	switchToClaude = "defaults:\n  reviewer: {cli: claude}\n"
	switchToCodex  = "defaults:\n  reviewer: {cli: codex}\n"
)

// The incident: reviewers were switched to a provider that never took the
// waiting review, and nothing named it.
func TestSwitchedProviderThatNeverClaimsAlerts(t *testing.T) {
	state := switchReviewState()
	w := newSwitchWatch(t, state, switchToClaude)
	if got := w.check(state, 0); len(got) != 0 {
		t.Fatalf("baseline raised %q, want nothing", got)
	}

	w.writeModels(switchToCodex)
	if got := w.check(state, 10*time.Second); len(got) != 0 {
		t.Fatalf("raised %q before one reviewer poll interval, want nothing", got)
	}
	got := w.check(state, 31*time.Second)
	if len(got) != 1 || !strings.Contains(got[0], "NOT CLAIMING") || !strings.Contains(got[0], "codex") || !strings.Contains(got[0], "review-1") {
		t.Fatalf("alerts = %q, want one naming the switched provider and the waiting task", got)
	}
}

const reviewerRole = "code-reviewer"

func claimEvent(provider, model string, slot int, at time.Time) models.TaskHistoryEntry {
	agent := reviewerRole + "-1"
	return models.TaskHistoryEntry{Time: at, Event: models.TaskEventClaimed, Agent: &agent, ReviewClaim: &models.ReviewClaim{
		Role: reviewerRole, Provider: provider, Model: model, Slot: slot, AssignedAt: at,
	}}
}

func reviewTask(id string, history ...models.TaskHistoryEntry) models.Task {
	task := testhelpers.BuildTaskByStatus(id, models.TaskStatusReadyForReview, time.Now().UTC())
	task.History = append(task.History, history...)
	return task
}

// switched starts a watch at the claude baseline and edits the file to codex.
func switched(t *testing.T, state *models.State) *switchWatch {
	t.Helper()
	w := newSwitchWatch(t, state, switchToClaude)
	w.check(state, 0)
	w.writeModels(switchToCodex)
	if got := w.check(state, 10*time.Second); len(got) != 0 {
		t.Fatalf("raised %q at the switch, want nothing", got)
	}
	return w
}

func wantAlerts(t *testing.T, got []string, wants ...[]string) {
	t.Helper()
	if len(got) != len(wants) {
		t.Fatalf("alerts = %q, want %d", got, len(wants))
	}
	for i, want := range wants {
		for _, part := range want {
			if !strings.Contains(got[i], part) {
				t.Errorf("alert %q lacks %q", got[i], part)
			}
		}
	}
}

func TestSwitchedProviderBaselineNeverAlerts(t *testing.T) {
	state := switchReviewState()
	w := newSwitchWatch(t, state, switchToCodex)
	w.check(state, 0)
	wantAlerts(t, w.check(state, time.Hour))
}

func TestSwitchedProviderWaitNeedsARunningRunAndItsOwnWork(t *testing.T) {
	state := switchReviewState()
	w := switched(t, state)

	state.Config.Mode = models.SystemModePaused
	wantAlerts(t, w.check(state, time.Hour))
	state.Config.Mode = models.SystemModeRunning
	wantAlerts(t, w.check(state, 10*time.Second)) // the pause restarted the wait

	// A reviewer still on the previous provider takes the work.
	waiting := state.Tasks
	state.Tasks = []models.Task{reviewTask("review-1", claimEvent("claude", "", 1, w.now))}
	state.Tasks[0].Status = models.TaskStatusReviewing
	wantAlerts(t, w.check(state, 25*time.Second))
	state.Tasks = waiting
	wantAlerts(t, w.check(state, 10*time.Second))
	wantAlerts(t, w.check(state, 31*time.Second), []string{"NOT CLAIMING"})
}

func TestSwitchedProviderClaimClosesTheClaimQuestion(t *testing.T) {
	for name, tc := range map[string]struct {
		claim func(w *switchWatch) models.TaskHistoryEntry
		want  int
	}{
		// A review rejected between two checks still proves the provider claims.
		"claimed since":           {func(w *switchWatch) models.TaskHistoryEntry { return claimEvent("codex", "", 1, w.now) }, 0},
		"claimed before":          {func(w *switchWatch) models.TaskHistoryEntry { return claimEvent("codex", "", 1, w.now.Add(-time.Hour)) }, 1},
		"claimed by the previous": {func(w *switchWatch) models.TaskHistoryEntry { return claimEvent("claude", "", 1, w.now) }, 1},
		"claimed on another model": {func(w *switchWatch) models.TaskHistoryEntry {
			return claimEvent("codex", "other", 1, w.now)
		}, 1},
		// Validation can straddle the switch: the assignment dates the claim.
		"assigned since, requested before": {func(w *switchWatch) models.TaskHistoryEntry {
			event := claimEvent("codex", "", 1, w.now)
			event.Time = w.now.Add(-time.Hour)
			return event
		}, 0},
		"requested since, assigned before": {func(w *switchWatch) models.TaskHistoryEntry {
			event := claimEvent("codex", "", 1, w.now.Add(-time.Hour))
			event.Time = w.now
			return event
		}, 1},
		"without provenance": {func(w *switchWatch) models.TaskHistoryEntry {
			event := claimEvent("codex", "", 1, w.now)
			event.ReviewClaim = nil
			return event
		}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			state := switchReviewState()
			w := switched(t, state)
			rejected := reviewTask("review-0", tc.claim(w))
			rejected.Status = models.TaskStatusRejected
			state.Tasks = append(state.Tasks, rejected)
			if got := w.check(state, 31*time.Second); len(got) != tc.want {
				t.Fatalf("alerts = %q, want %d", got, tc.want)
			}
		})
	}
}

// The claim proof outlives the task that held it.
func TestSwitchedProviderProofIsKept(t *testing.T) {
	state := switchReviewState()
	w := switched(t, state)
	state.Tasks[0].History = append(state.Tasks[0].History, claimEvent("codex", "", 1, w.now))
	wantAlerts(t, w.check(state, time.Second))
	state.Tasks = []models.Task{reviewTask("review-2")}
	w.cache = map[string]time.Time{}
	w.check(state, time.Second)
	wantAlerts(t, w.check(state, time.Hour))
}

func TestSwitchedProviderListItems(t *testing.T) {
	const baseline = "defaults:\n  reviewer:\n    - {cli: claude}\n    - {cli: claude, model: m}\n"
	const second = "defaults:\n  reviewer:\n    - {cli: claude}\n    - {cli: codex}\n"
	approvals := func(n int) []models.Approval {
		out := make([]models.Approval, n)
		for i := range out {
			out[i] = models.Approval{Agent: "someone", Provider: "claude"}
		}
		return out
	}
	for name, tc := range map[string]struct {
		approved, slot int
		want           int
	}{
		"work for the other item":           {approved: 0, want: 0},
		"work for the switched item":        {approved: 1, want: 1},
		"later reviews use the last item":   {approved: 2, want: 1},
		"a third review proves the last":    {approved: 1, slot: 3, want: 0},
		"a first review proves item 1 only": {approved: 1, slot: 1, want: 1},
	} {
		t.Run(name, func(t *testing.T) {
			state := switchReviewState()
			state.Tasks = []models.Task{testhelpers.BuildTaskByStatus("review-1", models.TaskStatusReadyForReview, time.Now().UTC())}
			state.Tasks[0].Approvals = approvals(tc.approved)
			w := newSwitchWatch(t, state, baseline)
			w.check(state, 0)
			w.writeModels(second)
			w.check(state, 10*time.Second)
			if tc.slot > 0 {
				state.Tasks[0].History = append(state.Tasks[0].History, claimEvent("codex", "", tc.slot, w.now))
			}
			got := w.check(state, 31*time.Second)
			if len(got) != tc.want {
				t.Fatalf("alerts = %q, want %d", got, tc.want)
			}
			if tc.want > 0 && (!strings.Contains(got[0], "item 2") || !strings.Contains(got[0], "--item 2 --cli claude --model m")) {
				t.Errorf("alert %q does not name item 2 and the way back", got[0])
			}
		})
	}
}

func TestSwitchedProviderNamesWhatThePoolShows(t *testing.T) {
	reviewer := func(provider string) models.Agent {
		agent := testhelpers.RegisteredTestAgent(reviewerRole)
		agent.Provider = provider
		return agent
	}
	state := switchReviewState()
	state.Config.MaxInstances = 1
	w := switched(t, state)
	wantAlerts(t, w.check(state, 31*time.Second), []string{"no agent of this provider is registered", "not preflighted", "last failed launch: none recorded", "switch-provider reviewer --cli claude --reason"})

	// An idle reviewer of the previous provider fills the role's only slot.
	state.Agents[reviewerRole+"-1"] = reviewer("claude")
	wantAlerts(t, w.check(state, 10*time.Second), []string{"held by " + reviewerRole + "-1 on claude"})
	wantAlerts(t, w.check(state, 10*time.Second)) // said once

	state.Agents[reviewerRole+"-1"] = reviewer("codex")
	wantAlerts(t, w.check(state, 10*time.Second), []string{"registered but not claiming: " + reviewerRole + "-1"})
}

func TestSwitchedProviderFailingSessions(t *testing.T) {
	codex := rolemodels.Entry{CLI: "codex"}
	fail := func(w *switchWatch, role string, entry rolemodels.Entry) {
		if err := providersignal.RecordReviewerLaunchFailure(w.root, role, entry, providersignal.LaunchExecutableMissing, w.now); err != nil {
			t.Fatal(err)
		}
	}
	state := switchReviewState()
	w := switched(t, state)
	// A valid claim settles the other question, not this one.
	state.Tasks[0].History = append(state.Tasks[0].History, claimEvent("codex", "", 1, w.now))
	wantAlerts(t, w.check(state, time.Minute))

	fail(w, "code-plan-reviewer", codex)
	fail(w, reviewerRole, rolemodels.Entry{CLI: "codex", Model: "other"})
	wantAlerts(t, slices.DeleteFunc(w.check(state, time.Second), func(alert string) bool { return !strings.Contains(alert, ": "+reviewerRole+" on ") }))

	fail(w, reviewerRole, codex)
	wantAlerts(t, slices.DeleteFunc(w.check(state, time.Second), func(alert string) bool { return !strings.Contains(alert, ": "+reviewerRole+" on ") }),
		[]string{"SWITCHED PROVIDER FAILING", "codex", "executable_missing"})

	// Once a session was answered, later failures are not about the switch.
	if err := providersignal.RecordReviewerLaunchAnswer(w.root, reviewerRole, codex, w.now); err != nil {
		t.Fatal(err)
	}
	w.cache = map[string]time.Time{}
	w.check(state, time.Second)
	fail(w, reviewerRole, codex)
	wantAlerts(t, slices.DeleteFunc(w.check(state, time.Second), func(alert string) bool { return !strings.Contains(alert, ": "+reviewerRole+" on ") }))
}

// Every watcher and every restart sees the same switch, and the log says it once.
func TestSwitchedProviderIsLoggedOnceAcrossWatchers(t *testing.T) {
	state := switchReviewState()
	w := switched(t, state)
	log := paths.New(w.root).AlertsLogPath()
	start := w.now
	for range 3 {
		w.now = start
		cache := map[string]time.Time{}
		for _, after := range []time.Duration{0, 31 * time.Second} {
			w.now = w.now.Add(after)
			for _, alert := range RunChecksWithState(state, WatchConfig{ProjectRoot: w.root, StateCache: cache}) {
				if err := WriteAlert(log, alert); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(data), "SWITCHED PROVIDER NOT CLAIMING"); got != 1 {
		t.Errorf("logged %d times, want once:\n%s", got, data)
	}
}

func TestSwitchedProviderUnreadableRecordWarnsOnceAndChangesNothing(t *testing.T) {
	state := switchReviewState()
	w := switched(t, state)
	record := providerSwitchRecordPath(w.root)
	if err := os.WriteFile(record, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	var warnings strings.Builder
	for range 3 {
		w.now = w.now.Add(time.Minute)
		if alerts := checkSwitchedProviders(state, mustResolver(t, w.root), WatchConfig{ProjectRoot: w.root, StateCache: w.cache, WarnWriter: &warnings}); len(alerts) != 0 {
			t.Errorf("alerts = %+v, want none", alerts)
		}
	}
	if got := strings.Count(warnings.String(), "WARNING"); got != 1 {
		t.Errorf("warned %d times, want once:\n%s", got, warnings.String())
	}
	if data, _ := os.ReadFile(record); string(data) != "{" {
		t.Errorf("the record was rewritten: %s", data)
	}
}

func mustResolver(t *testing.T, root string) models.PipelineResolver {
	t.Helper()
	pr, err := ops.LoadResolverForModels(root)
	if err != nil {
		t.Fatal(err)
	}
	return pr
}
