package providersignal

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/atomicfile"
	"github.com/liza-mas/liza/internal/paths"
)

const (
	crashTestProvider = quotaProbeTestProvider
	crashLine         = "Service degraded for this workspace"
)

func crashOf(agent, task, diagnostic string) SessionCrash {
	return SessionCrash{AgentID: agent, TaskID: task, ExitCode: 1, Diagnostic: diagnostic, EndedAt: time.Now().UTC()}
}

func recordCrash(t *testing.T, root string, crash SessionCrash) bool {
	t.Helper()
	shared, err := RecordSessionCrash(root, crashTestProvider, crash)
	if err != nil {
		t.Fatalf("RecordSessionCrash: %v", err)
	}
	return shared
}

func recordAnswer(t *testing.T, root, agent string, endedAt time.Time) {
	t.Helper()
	if err := RecordSessionAnswer(root, crashTestProvider, agent, endedAt); err != nil {
		t.Fatalf("RecordSessionAnswer: %v", err)
	}
}

// newSharedCrashProject is a project whose provider was just blocked.
func newSharedCrashProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	makeQuotaProjectDir(t, root)
	recordCrash(t, root, crashOf("coder-1", "task-a", crashLine))
	recordCrash(t, root, crashOf("coder-2", "task-b", crashLine))
	if !recordCrash(t, root, crashOf("coder-1", "task-a", crashLine)) {
		t.Fatal("the third shared crash raised no block")
	}
	return root
}

func signalFields(t *testing.T, root string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(QuotaSignalPath(root, crashTestProvider))
	if err != nil {
		t.Fatalf("read block: %v", err)
	}
	return parseRecord(string(data))
}

func hold(t *testing.T, root string) time.Duration {
	t.Helper()
	fields := signalFields(t, root)
	detected, err1 := time.Parse(time.RFC3339, fields[recordKeyDetected])
	expires, err2 := time.Parse(time.RFC3339, fields[recordKeyExpires])
	if err1 != nil || err2 != nil {
		t.Fatalf("block times: %v, %v", err1, err2)
	}
	return expires.Sub(detected)
}

// endHold ages the block until its hold ended a second ago, as time would.
func endHold(t *testing.T, root string) {
	t.Helper()
	length := hold(t, root)
	expires := time.Now().UTC().Add(-time.Second)
	data, err := os.ReadFile(QuotaSignalPath(root, crashTestProvider))
	if err != nil {
		t.Fatal(err)
	}
	for key, at := range map[string]time.Time{recordKeyDetected: expires.Add(-length), recordKeyExpires: expires} {
		data = regexp.MustCompile(`(?m)^`+key+`: .*$`).ReplaceAll(data, []byte(key+": "+at.Format(time.RFC3339)))
	}
	if err := atomicfile.Write(QuotaSignalPath(root, crashTestProvider), data); err != nil {
		t.Fatal(err)
	}
}

func TestRecordSessionCrash_BlocksOnlyASharedFailure(t *testing.T) {
	old := func(c SessionCrash) SessionCrash {
		c.EndedAt = c.EndedAt.Add(-sharedCrashWindow - time.Second)
		return c
	}
	exit := func(c SessionCrash, code int) SessionCrash { c.ExitCode = code; return c }
	for _, tc := range []struct {
		name    string
		crashes []SessionCrash
		want    bool
	}{
		{"three crashes, two agents, two tasks", []SessionCrash{crashOf("coder-1", "task-a", crashLine), crashOf("coder-2", "task-b", crashLine), crashOf("coder-1", "task-a", crashLine)}, true},
		{"request IDs do not tell failures apart", []SessionCrash{crashOf("coder-1", "task-a", crashLine+" req_01a"), crashOf("coder-2", "task-b", crashLine+" req_02b"), crashOf("coder-1", "task-a", crashLine+" req_03c")}, true},
		{"sessions without a task are their agent's own work", []SessionCrash{crashOf("orchestrator-1", "", crashLine), crashOf("coder-1", "task-a", crashLine), crashOf("orchestrator-1", "", crashLine)}, true},
		{"failures that print nothing", []SessionCrash{crashOf("coder-1", "task-a", ""), crashOf("coder-2", "task-b", ""), crashOf("coder-1", "task-a", "")}, true},
		{"another failure in between", []SessionCrash{crashOf("coder-1", "task-a", crashLine), crashOf("coder-1", "task-a", "other"), crashOf("coder-2", "task-b", crashLine), crashOf("coder-1", "task-a", crashLine)}, true},

		{"two crashes", []SessionCrash{crashOf("coder-1", "task-a", crashLine), crashOf("coder-2", "task-b", crashLine)}, false},
		{"one agent over many tasks", []SessionCrash{crashOf("coder-1", "task-a", crashLine), crashOf("coder-1", "task-b", crashLine), crashOf("coder-1", "task-c", crashLine), crashOf("coder-1", "task-d", crashLine)}, false},
		{"one task handed between agents", []SessionCrash{crashOf("coder-1", "task-a", crashLine), crashOf("coder-2", "task-a", crashLine), crashOf("coder-3", "task-a", crashLine), crashOf("coder-1", "task-a", crashLine)}, false},
		{"different messages", []SessionCrash{crashOf("coder-1", "task-a", crashLine), crashOf("coder-2", "task-b", "cannot open display"), crashOf("coder-1", "task-a", crashLine)}, false},
		{"different exit codes", []SessionCrash{crashOf("coder-1", "task-a", crashLine), exit(crashOf("coder-2", "task-b", crashLine), 137), crashOf("coder-1", "task-a", crashLine)}, false},
		{"a crash outside the window", []SessionCrash{old(crashOf("coder-2", "task-b", crashLine)), crashOf("coder-1", "task-a", crashLine), crashOf("coder-1", "task-a", crashLine)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			makeQuotaProjectDir(t, root)
			shared := false
			for i, crash := range tc.crashes {
				if shared {
					t.Fatalf("blocked after %d crashes, before the last one", i)
				}
				shared = recordCrash(t, root, crash)
			}
			if _, blocked := QuotaBlockedUntil(root, crashTestProvider); shared != tc.want || blocked != tc.want {
				t.Fatalf("last crash shared = %v, provider blocked = %v; want %v", shared, blocked, tc.want)
			}
			if got := strings.Count(alertsText(t, root), " PROVIDER SHARED CRASHES "); got != map[bool]int{true: 1}[tc.want] {
				t.Errorf("alerts = %d:\n%s", got, alertsText(t, root))
			}
		})
	}
}

// A provider that still answers someone is not down.
func TestRecordSessionAnswer_ForgetsTheCrashesBeforeIt(t *testing.T) {
	root := t.TempDir()
	makeQuotaProjectDir(t, root)
	recordCrash(t, root, crashOf("coder-1", "task-a", crashLine))
	recordCrash(t, root, crashOf("coder-2", "task-b", crashLine))
	recordAnswer(t, root, "coder-3", time.Now().UTC())
	if quotaFileExists(t, CrashEvidencePath(root, crashTestProvider)) {
		t.Error("the answer kept the crashes that ended before it")
	}
	if recordCrash(t, root, crashOf("coder-1", "task-a", crashLine)) {
		t.Fatal("a crash was correlated with crashes from before an answer")
	}
}

func TestSharedCrashBlock_StatesTheObservationWithoutProviderText(t *testing.T) {
	// GIVEN a failure whose text holds a secret, a user name and a path, none
	// of them with a digit
	const secret, user, home = "Bearer abcdefghijklmnop", "margaretdoe", "/home/margaretdoe/work"
	line := "denied for " + user + " in " + home + " with " + secret
	root := t.TempDir()
	makeQuotaProjectDir(t, root)
	surfaces := map[string]string{}
	read := func(name, path string) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		surfaces[name] = string(data)
	}

	// WHEN it blocks the provider
	recordCrash(t, root, crashOf("coder-1", "task-a", line))
	recordCrash(t, root, crashOf("coder-2", "task-b", line))
	read("evidence", CrashEvidencePath(root, crashTestProvider))
	recordCrash(t, root, crashOf("coder-1", "task-a", line))
	read("signal", QuotaSignalPath(root, crashTestProvider))
	if err := LogQuotaSpawnBlockedAlert(root, crashTestProvider, "coder"); err != nil {
		t.Fatal(err)
	}
	surfaces["alerts"] = alertsText(t, root)
	surfaces["held"] = ReportQuotaSignals(root).Held[0].Describe()
	endHold(t, root)
	surfaces["recovering"] = ReportQuotaSignals(root).Recovering[0].Describe()

	// THEN no surface shows any of it, and the operator ones say what was
	// observed, that the cause is unknown, and how to lift the block
	for name, text := range surfaces {
		for _, private := range []string{"abcdefghijklmnop", user, "denied for"} {
			if strings.Contains(strings.ToLower(text), private) {
				t.Errorf("%s shows %q:\n%s", name, private, text)
			}
		}
		if name == "evidence" {
			continue
		}
		for _, want := range []string{"3 sessions of coder-1, coder-2 on task-a, task-b", "exit 1", failureID(1, line), "its cause is not known", "agent-outputs"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s lacks %q:\n%s", name, want, text)
			}
		}
		if name != "signal" && !strings.Contains(text, QuotaSignalFile(crashTestProvider)) {
			t.Errorf("%s does not name the file to delete:\n%s", name, text)
		}
	}
	if strings.Contains(surfaces["alerts"], "QUOTA") {
		t.Errorf("alerts call shared crashes a quota:\n%s", surfaces["alerts"])
	}
}

// The provider is blocked, and the crash charged to no task, even when the
// alert cannot be written.
func TestRecordSessionCrash_BlocksWithoutItsAlert(t *testing.T) {
	root := t.TempDir()
	makeQuotaProjectDir(t, root)
	if err := os.MkdirAll(paths.New(root).AlertsLogPath(), 0o755); err != nil { // unwritable as a file
		t.Fatal(err)
	}
	recordCrash(t, root, crashOf("coder-1", "task-a", crashLine))
	recordCrash(t, root, crashOf("coder-2", "task-b", crashLine))

	shared, err := RecordSessionCrash(root, crashTestProvider, crashOf("coder-1", "task-a", crashLine))

	if _, blocked := QuotaBlockedUntil(root, crashTestProvider); !shared || !blocked || err == nil {
		t.Fatalf("shared = %v, blocked = %v, err = %v; want a block and the alert's error", shared, blocked, err)
	}
}

func TestLastDiagnostic_TellsFailuresApartBeforeATrailingEvent(t *testing.T) {
	event := func(message string) string {
		return fmt.Sprintf(`{"type":"error","message":%q}`, message) + "\n" + `{"type":"turn.completed"}` + "\n\n"
	}
	first, second := LastDiagnostic(event("model overloaded")), LastDiagnostic(event("workspace disabled"))
	if first != "model overloaded" || second != "workspace disabled" {
		t.Fatalf("diagnostics = %q, %q", first, second)
	}
	if failureID(1, first) == failureID(1, second) {
		t.Error("two failures share an id")
	}
	if got := LastDiagnostic(`{"type":"turn.completed"}`); got != "" {
		t.Errorf("diagnostic of a session that printed none = %q", got)
	}
}

func TestSharedCrashBlock_ProbeRenewsWithALongerHold(t *testing.T) {
	root := newSharedCrashProject(t)
	for i, want := range []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 30 * time.Minute, 30 * time.Minute} {
		if got := hold(t, root); got != want {
			t.Fatalf("hold after %d renewals = %v, want %v", i, got, want)
		}
		if got := signalFields(t, root)[recordKeyRenewals]; got != fmt.Sprint(i) {
			t.Fatalf("renewals = %s, want %d", got, i)
		}
		if got := admit(t, root, "coder-3"); got.Admission != QuotaRefused {
			t.Fatalf("a start during the hold was answered %+v", got)
		}
		endHold(t, root)
		if got := admit(t, root, "coder-3"); got.Admission != QuotaProbe {
			t.Fatalf("the first start after the hold was answered %+v, want the probe", got)
		}
		if got := admit(t, root, "coder-1"); got.Admission != QuotaRefused {
			t.Fatalf("a second start was answered %+v while the probe runs", got)
		}
		if !recordCrash(t, root, crashOf("coder-3", "task-c", crashLine)) {
			t.Fatal("a probe that failed alike was charged to its task")
		}
		if quotaFileExists(t, QuotaProbePath(root, crashTestProvider)) {
			t.Fatal("the renewal kept the failed probe's lease")
		}
	}
	if got := strings.Count(alertsText(t, root), " PROVIDER SHARED CRASHES "); got != 1 {
		t.Errorf("the block was announced %d times:\n%s", got, alertsText(t, root))
	}
}

func TestSharedCrashBlock_OtherCrashesRenewNothing(t *testing.T) {
	root := newSharedCrashProject(t)
	endHold(t, root)
	before := signalFields(t, root)
	admit(t, root, "coder-3")

	// A session already in flight failed alike: shared, but it is no probe.
	if !recordCrash(t, root, crashOf("coder-2", "task-b", crashLine)) {
		t.Error("an in-flight session that failed alike was charged to its task")
	}
	// The probe failed another way: its own failure, and no proof either way.
	if recordCrash(t, root, crashOf("coder-3", "task-c", "worktree is locked")) {
		t.Error("a probe that failed another way was called shared")
	}
	resolve(t, root, "coder-3", QuotaProbeInconclusive)

	if got := signalFields(t, root); fmt.Sprint(got) != fmt.Sprint(before) {
		t.Errorf("block changed from %v to %v", before, got)
	}
	if !strings.Contains(alertsText(t, root), "PROVIDER SHARED CRASHES PROBE INCONCLUSIVE") {
		t.Errorf("alerts:\n%s", alertsText(t, root))
	}
	if got := admit(t, root, "coder-1"); got.Admission != QuotaProbe {
		t.Errorf("the next start was answered %+v, want a new probe", got)
	}
}

func TestSharedCrashes_NeverReplaceAHoldingBlock(t *testing.T) {
	root := t.TempDir()
	makeQuotaProjectDir(t, root)
	recordCrash(t, root, crashOf("coder-1", "task-a", crashLine))
	recordCrash(t, root, crashOf("coder-2", "task-b", crashLine))
	if err := RaiseQuotaExhaustion(root, &QuotaExhaustion{Provider: crashTestProvider, Message: "limit"}); err != nil {
		t.Fatal(err)
	}
	quota, _ := os.ReadFile(QuotaSignalPath(root, crashTestProvider))

	if recordCrash(t, root, crashOf("coder-1", "task-a", crashLine)) {
		t.Error("a crash under a quota block was called shared")
	}
	recordAnswer(t, root, "coder-3", time.Now().Add(time.Hour))

	if got, _ := os.ReadFile(QuotaSignalPath(root, crashTestProvider)); string(got) != string(quota) {
		t.Errorf("quota record changed from\n%s\nto\n%s", quota, got)
	}
	if blocked, shared := CheckProviderBlock(root, crashTestProvider); !blocked || shared {
		t.Errorf("block = %v, shared crashes = %v; want a quota block", blocked, shared)
	}
}

// An answer decides by when it ended, not by when it got the lock.
func TestSharedCrashBlock_AnswerRacingARenewal(t *testing.T) {
	for _, tc := range []struct {
		name  string
		after time.Duration // the answer's end, from the renewal's recorded second
		lifts bool
	}{
		{"ended before the renewal", -time.Second, false},
		{"ended in the renewal's second", 900 * time.Millisecond, false},
		{"ended after the renewal", time.Second, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := newSharedCrashProject(t)
			endHold(t, root)
			admit(t, root, "coder-3")
			recordCrash(t, root, crashOf("coder-3", "task-c", crashLine))
			detected, err := time.Parse(time.RFC3339, signalFields(t, root)[recordKeyDetected])
			if err != nil {
				t.Fatal(err)
			}

			recordAnswer(t, root, "coder-2", detected.Add(tc.after))

			if lifted := !quotaFileExists(t, QuotaSignalPath(root, crashTestProvider)); lifted != tc.lifts {
				t.Errorf("lifted = %v, want %v", lifted, tc.lifts)
			}
			if got := strings.Contains(alertsText(t, root), "PROVIDER SHARED CRASHES LIFTED"); got != tc.lifts {
				t.Errorf("lift announced = %v, want %v", got, tc.lifts)
			}
		})
	}
}

func TestSharedCrashBlock_AnswerLiftsItForEveryone(t *testing.T) {
	root := newSharedCrashProject(t)
	endHold(t, root)
	admit(t, root, "coder-3")

	// coder-2's session was in flight all along; coder-3's probe still runs.
	recordAnswer(t, root, "coder-2", time.Now().UTC())

	if quotaFileExists(t, QuotaSignalPath(root, crashTestProvider)) || quotaFileExists(t, QuotaProbePath(root, crashTestProvider)) {
		t.Fatal("the answer left the block or its probe behind")
	}
	if got := admit(t, root, "coder-1"); got.Admission != QuotaClear {
		t.Errorf("the next start was answered %+v, want clear", got)
	}
	resolve(t, root, "coder-3", QuotaProbeRecovered)
	if got := strings.Count(alertsText(t, root), "LIFTED"); got != 1 {
		t.Errorf("the lift was announced %d times:\n%s", got, alertsText(t, root))
	}
}

// ADR-0053: a stale probe never clears a newer quota block.
func TestSharedCrashBlock_ProbeAnswerLeavesANewerQuotaBlock(t *testing.T) {
	root := newSharedCrashProject(t)
	endHold(t, root)
	admit(t, root, "coder-3")
	if err := RaiseQuotaExhaustionBy(root, &QuotaExhaustion{Provider: crashTestProvider, Message: "limit"}, "coder-2"); err != nil {
		t.Fatal(err)
	}
	quota, _ := os.ReadFile(QuotaSignalPath(root, crashTestProvider))

	recordAnswer(t, root, "coder-3", time.Now().Add(time.Minute))
	resolve(t, root, "coder-3", QuotaProbeRecovered)

	if got, _ := os.ReadFile(QuotaSignalPath(root, crashTestProvider)); string(got) != string(quota) {
		t.Errorf("quota record changed from\n%s\nto\n%s", quota, got)
	}
	if quotaFileExists(t, QuotaProbePath(root, crashTestProvider)) {
		t.Error("the superseded probe kept its lease")
	}
	if !strings.Contains(alertsText(t, root), "PROVIDER QUOTA PROBE SUPERSEDED") {
		t.Errorf("alerts:\n%s", alertsText(t, root))
	}
}
