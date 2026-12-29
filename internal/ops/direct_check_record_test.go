package ops

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// recordFixture drives a coding task through real submissions and verdicts,
// with sessions that start their own checks through the gate.
type recordFixture struct {
	*boundaryFixture
	launch string
}

func newRecordFixture(t *testing.T) *recordFixture {
	t.Helper()
	f := &recordFixture{boundaryFixture: newBoundaryFixture(t)}
	if err := db.For(f.statePath).Modify(func(state *models.State) error {
		declaring := testhelpers.BuildTaskByStatus("declaring-task", models.TaskStatusReady, time.Now().UTC())
		declaring.Validation = []string{"go test ./...", "make verify"}
		state.Tasks = append(state.Tasks, declaring)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.session("launch-1")
	return f
}

// session makes this process the given launch of a provider, as the supervisor
// does through the environment.
func (f *recordFixture) session(launch string) {
	f.t.Helper()
	f.launch = launch
	f.t.Setenv(brand.EnvName(SessionLaunchIDEnvSuffix), launch)
}

// check starts a command in dir, relative to the project, as agent.
func (f *recordFixture) check(agent, dir, command string) string {
	f.t.Helper()
	return GateDirectChecks(DirectCheckAttempt{
		Authority: registered(agent), TaskID: f.taskID, LaunchID: f.launch,
		Command: command, Dir: filepath.Join(f.root, dir), Getenv: func(string) string { return "" },
	}, func(string) (string, error) { return f.root, nil })
}

func (f *recordFixture) mustCheck(agent, command string) {
	f.t.Helper()
	requireAllowed(f.t, command, f.check(agent, f.worktree(), command))
}

func (f *recordFixture) worktree() string { return filepath.Join(".worktrees", f.taskID) }

// start claims the task and declares the files the test changes.
func (f *recordFixture) start() {
	f.t.Helper()
	f.claim()
	f.mustDeclare("a.go", "a_test.go", "helper.go", sharedFile)
}

func (f *recordFixture) submitted() *SubmitForReviewResult {
	f.t.Helper()
	result, err := SubmitForReview(f.root, f.taskID, f.git("rev-parse", "HEAD"), f.role.doer)
	if err != nil {
		f.t.Fatal(err)
	}
	return result
}

// labels renders a report as "<label> <command> x<attempts>", latest first.
func labels(report *DirectCheckReport) string {
	if report == nil {
		return "none"
	}
	lines := []string{fmt.Sprintf("matches=%d", report.Counts[DirectCheckMatches])}
	for _, check := range report.Excluded {
		line := fmt.Sprintf("%s %s x%d", check.Label, check.Command, check.Attempts)
		if check.AlsoOnCommit {
			line += " (again on the commit)"
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "; ")
}

func requireLabels(t *testing.T, what string, report *DirectCheckReport, want string) {
	t.Helper()
	if got := labels(report); got != want {
		t.Fatalf("%s:\n got %s\nwant %s", what, got, want)
	}
}

func TestSubmissionExcludesChecksOfOtherContent(t *testing.T) {
	f := newRecordFixture(t)
	doer := f.role.doer
	f.start()
	f.write("a.go", "package a\n")
	f.write("a_test.go", "package a\n")
	f.mustCheck(doer, "go test ./...")
	f.write("a.go", "package a // fixed\n")
	requireRefused(t, "a check from the main checkout", f.check(doer, ".", "go test ./..."), "Check refused")
	f.mustCheck(doer, "go test ./...")
	f.mustCheck(doer, "go test ./... | tail -3; make verify")
	f.write("helper.go", "package a // left out\n")
	f.mustCheck(doer, "go test ./helper")
	f.git("add", "a.go", "a_test.go")
	f.git("commit", "-m", "feat: a")
	if err := os.Remove(filepath.Join(f.wt, "helper.go")); err != nil {
		t.Fatal(err)
	}
	report := f.submitted().DirectChecks
	requireLabels(t, "submission", report, "matches=2; unverified go test ./helper x1; unverified make verify x1; "+
		"wrong_checkout go test ./... x1 (again on the commit); stale go test ./... x1 (again on the commit)")
	text := strings.Join(report.Lines(), "\n")
	for _, want := range []string{"4 of the 6 checks", report.Commit, "untracked files the commit does not hold: helper.go", "other content than the commit's in a.go",
		"in main checkout: .", "not the first action", "the engine did not see whether it ran"} {
		if !strings.Contains(text, want) {
			t.Errorf("report does not hold %q:\n%s", want, text)
		}
	}
}

// A rebase that brings other changes makes an earlier check stale; one that
// brings none does not.
func TestSubmissionComparesChecksWithTheRebasedCommit(t *testing.T) {
	for _, moved := range []bool{false, true} {
		t.Run(fmt.Sprintf("integration moved=%v", moved), func(t *testing.T) {
			f := newRecordFixture(t)
			f.start()
			f.write("a.go", "package a\n")
			f.write("a_test.go", "package a\n")
			f.commitAll("feat: a")
			f.mustCheck(f.role.doer, "go test ./...")
			want := "matches=1"
			if moved {
				writeAndCommit(t, f.root, "upstream.txt", "theirs\n", "feat: upstream")
				want = "matches=0; stale go test ./... x1"
			}
			before := f.git("rev-parse", "HEAD")
			result := f.submitted()
			if (result.ReviewCommit != before) != moved {
				t.Fatalf("published %s from %s with integration moved = %v", result.ReviewCommit, before, moved)
			}
			requireLabels(t, "submission", result.DirectChecks, want)
		})
	}
}

func TestReviewExcludesChecksOfAnEarlierSubmission(t *testing.T) {
	f := newRecordFixture(t)
	reviewer := f.role.reviewer
	f.start()
	f.write("a.go", "package a\n")
	f.write("a_test.go", "package a\n")
	f.commitAll("feat: a")
	f.submitted()

	f.session("reviewer-launch")
	f.review()
	f.mustCheck(reviewer, "go test ./...")
	rejected := f.verdict("REJECTED", "a.go is wrong")
	requireLabels(t, "rejection", rejected.DirectChecks, "matches=1")
	if kept := f.latest(models.TaskEventRejected).Extra[directChecksExtraKey]; fmt.Sprint(kept) != "map[counts:map[matches:1]]" {
		t.Errorf("history keeps %v", kept)
	}

	f.session("launch-2")
	f.start()
	f.write("a.go", "package a // fixed\n")
	f.commitAll("feat: a, corrected")
	requireLabels(t, "a launch that started no check", f.submitted().DirectChecks, "none")

	// The reviewer's own launch goes on, so its earlier check is excluded, and
	// stays so once the same command is started again: that one may have been
	// cancelled before it ran.
	f.session("reviewer-launch")
	resumed, err := AwaitResubmission(context.Background(), f.root, f.taskID, reviewer, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Verdict != string(ResubmissionResubmitted) {
		t.Fatalf("verdict = %+v", resumed)
	}
	requireLabels(t, "resubmission", resumed.DirectChecks, "matches=0; stale go test ./... x1")
	f.mustCheck(reviewer, "go test ./...")
	f.mustCheck(reviewer, "go test ./narrow")
	approved := f.verdict("APPROVED", "")
	requireLabels(t, "approval", approved.DirectChecks, "matches=2; stale go test ./... x1 (again on the commit)")
	if approved.DirectChecks.Commit != resumed.ReviewCommit {
		t.Errorf("compared with %s, want %s", approved.DirectChecks.Commit, resumed.ReviewCommit)
	}
	kept, _ := f.latest(models.TaskEventApproved).Extra[directChecksExtraKey].(map[string]any)
	if lines := fmt.Sprint(kept["excluded"]); fmt.Sprint(kept["counts"]) != "map[matches:2 stale:1]" || !strings.Contains(lines, "stale: `go test ./...`") {
		t.Errorf("history keeps %v", kept)
	}
	if status := f.task().Status; status != f.status("approved", f.resolver.ApprovedStatus) {
		t.Errorf("status = %s", status)
	}
}

func TestDirectChecksBelongToOneLaunchOfOneAgent(t *testing.T) {
	f := newRecordFixture(t)
	doer := f.role.doer
	f.start()
	f.mustCheck(doer, "go test ./...")
	head := f.git("rev-parse", "HEAD")
	requireLabels(t, "the launch", sessionDirectChecks(f.root, f.taskID, doer, head), "matches=1")
	requireLabels(t, "another agent", sessionDirectChecks(f.root, f.taskID, f.role.reviewer, head), "none")
	requireLabels(t, "another task", sessionDirectChecks(f.root, "declaring-task", doer, head), "none")
	f.session("relaunch")
	requireLabels(t, "a relaunch under the same registration", sessionDirectChecks(f.root, f.taskID, doer, head), "none")

	f.session("")
	path := directChecksPath(f.root, f.taskID)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	f.mustCheck(doer, "go test ./...")
	requireRefused(t, "without a launch ID", f.check(doer, ".", "go test ./..."), "Check refused")
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Error("a session without a launch ID was recorded")
	}
	if strings.Contains(string(after), testhelpers.TestAgentGeneration) {
		t.Error("the record holds the registration generation")
	}
}

func TestEquivalentExclusionsShareOneLine(t *testing.T) {
	f := newRecordFixture(t)
	doer := f.role.doer
	f.start()
	head := f.git("rev-parse", "HEAD")
	report := func() *DirectCheckReport { return sessionDirectChecks(f.root, f.taskID, doer, head) }
	f.write("a.go", "one\n")
	f.git("add", "a.go")
	f.mustCheck(doer, "go test ./...")
	f.mustCheck(doer, "go test ./...")
	requireLabels(t, "same files", report(), "matches=0; stale go test ./... x2")
	f.write("a.go", "two\n")
	f.mustCheck(doer, "go test ./...")
	requireLabels(t, "other files", report(), "matches=0; stale go test ./... x1; stale go test ./... x2")
	if err := os.MkdirAll(filepath.Join(f.wt, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.mustCheck(doer, "go -C sub test ./...")
	requireAllowed(t, "a subdirectory", f.check(doer, f.worktree()+"/sub", "go test ./..."))
	var directories []string
	for _, check := range report().Excluded {
		directories = append(directories, check.Directory)
	}
	if want := []string{"sub", "sub", ".", "."}; !slices.Equal(directories, want) {
		t.Errorf("directories = %v, want %v", directories, want)
	}

	// Commands that differ only in what is masked, or in a variable's value.
	f.session("launch-secrets")
	f.mustCheck(doer, "API_TOKEN=first-value go test ./...")
	f.mustCheck(doer, "API_TOKEN=other-value go test ./...")
	f.mustCheck(doer, "P=./x; go test $P")
	f.mustCheck(doer, "P=./y; go test $P")
	masked := report()
	requireLabels(t, "masked and expanded", masked, "matches=0; stale go test $P x1; stale go test $P x1; stale API_TOKEN=*** go test ./... x1; stale API_TOKEN=*** go test ./... x1")
	digests := map[string]bool{}
	for _, check := range masked.Excluded {
		digests[check.CommandDigest] = true
	}
	if len(digests) != 4 || digests[""] {
		t.Errorf("digests = %v, want one per command", digests)
	}
	data, err := os.ReadFile(directChecksPath(f.root, f.taskID))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "first-value") || strings.Contains(string(data), "other-value") {
		t.Error("the record holds a value it should mask")
	}
}

// What a command carries as a credential, and the environment does not know,
// is shown nowhere; the commands stay told apart.
func TestDirectCheckNeverShowsACommandsCredentials(t *testing.T) {
	f := newRecordFixture(t)
	doer := f.role.doer
	f.start()
	f.session("launch-credentials")
	const value = "fixturevalue"
	commands := []string{
		"go test ./... --token " + value,
		"go test ./... --token " + value + "2",
		"go test ./... --token '" + value + " spaced'",
		"go test ./... --token ab\"c \"" + value,
		"go test ./... --token $(echo " + value + ")",
		"go test ./... '--api-key' " + value,
		"go test ./... --password=" + value,
		"go test ./... -authkey " + value,
		"go test ./... -H \"Authorization: Bearer " + value + "\"",
		"go test ./... -H 'authorization:Basic " + value + "'",
		"go test ./... -H 'Cookie: a=1; b=" + value + "'",
		"go test ./... -H 'X-Api-Key: " + value + "'",
		"go test ./... --user me:" + value,
		"go test ./... --user=me:" + value,
		"go test ./... -args 'run --secret " + value + "'",
		"go test ./... -url postgres://me:p@" + value + "@db/x",
		"SERVICE_TOKEN='a " + value + "' go test ./...",
	}
	for _, command := range commands {
		reason := f.check(doer, ".", command)
		if refused := !strings.Contains(command, "$("); strings.Contains(reason, "Check refused") != refused || strings.Contains(reason, value) {
			t.Errorf("command %q: refused = %v is wrong, or the refusal shows its credential", strings.ReplaceAll(command, value, "VALUE"), reason != "")
		}
		f.mustCheck(doer, "true; "+command)
	}
	report := sessionDirectChecks(f.root, f.taskID, doer, f.git("rev-parse", "HEAD"))
	shown := map[string]bool{}
	for _, check := range report.Excluded {
		shown[check.Command+check.CommandDigest] = true
	}
	if len(shown) != len(commands) {
		t.Errorf("%d commands are told apart, want %d", len(shown), len(commands))
	}
	record, err := os.ReadFile(directChecksPath(f.root, f.taskID))
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(map[string]any{"report": report, "lines": report.Lines(), "history": report.history()})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(record), value) || strings.Contains(string(encoded), value) {
		t.Error("a credential reaches the record, the report or the history")
	}
}

// A redirection takes effect before the check reads its files.
func TestDirectCheckWhoseCommandWritesItsCheckoutIsUnverified(t *testing.T) {
	f := newRecordFixture(t)
	doer := f.role.doer
	f.start()
	head, outside := f.git("rev-parse", "HEAD"), filepath.ToSlash(filepath.Join(t.TempDir(), "log"))
	for command, doubt := range map[string]string{
		"go test ./... > a.go":           doubtWrites,
		"> a.go; go test ./...":          doubtPlacement,
		"go test ./... | tee a.go":       doubtWrites,
		"go test ./... > \"$LOG\"":       doubtWrites,
		"go test ./...":                  "",
		"go test ./... 2>&1 | tail -3":   "",
		"go test ./... > /dev/null 2>&1": "",
		"go test ./... &> " + outside:    "",
	} {
		f.session("launch for " + command)
		f.mustCheck(doer, command)
		report := sessionDirectChecks(f.root, f.taskID, doer, head)
		if doubt == "" && report.Counts[DirectCheckMatches] != 1 || doubt != "" && (len(report.Excluded) != 1 || report.Excluded[0].Reason != doubt) {
			t.Errorf("%q: %s, want the doubt %q", command, labels(report), doubt)
		}
	}
}

func TestDirectCheckThatCannotBeTiedToFilesIsUnverified(t *testing.T) {
	f := newRecordFixture(t)
	doer := f.role.doer
	f.start()
	head := f.git("rev-parse", "HEAD")
	for _, tc := range []struct{ command, reason string }{
		{"false && go test ./...", doubtPlacement},
		{"./generate.sh; go test ./...", doubtPlacement},
		{"if true; then go test ./...; fi", doubtPlacement},
		{"for i in 1 2; do go test ./...; done", doubtPlacement},
		{"go test -o " + filepath.ToSlash(f.root) + "/out ./...", doubtDirectory},
		{"cd \"$ELSEWHERE\"; go test ./...", doubtDirectory},
	} {
		f.session("launch for " + tc.command)
		f.mustCheck(doer, tc.command)
		report := sessionDirectChecks(f.root, f.taskID, doer, head)
		if report == nil || report.Counts[DirectCheckMatches] != 0 || len(report.Excluded) != 1 || report.Excluded[0].Label != DirectCheckUnverified || report.Excluded[0].Reason != tc.reason {
			t.Errorf("%q: %s, want one unverified entry: %s", tc.command, labels(report), tc.reason)
		}
	}

	f.session("launch with many files")
	for i := range directCheckPathLimit + 1 {
		f.write(fmt.Sprintf("many/%d", i), "")
	}
	f.mustCheck(doer, "go test ./...")
	if report := sessionDirectChecks(f.root, f.taskID, doer, head); len(report.Excluded) != 1 || report.Excluded[0].Reason != doubtContent {
		t.Errorf("too many files: %s", labels(report))
	}
}

func TestVerdictHistoryBoundsItsExclusions(t *testing.T) {
	f := newRecordFixture(t)
	f.start()
	f.write("a.go", "package a\n")
	f.write("a_test.go", "package a\n")
	f.commitAll("feat: a")
	f.submitted()
	f.session("reviewer-launch")
	f.review()
	const attempts = directCheckHistoryLines + 3
	for i := range attempts {
		f.mustCheck(f.role.reviewer, fmt.Sprintf("true; go test ./p%d", i))
	}
	if err := appendDirectChecks(directChecksPath(f.root, f.taskID), []byte("{cut short\n")); err != nil {
		t.Fatal(err)
	}
	result := f.verdict("REJECTED", "wrong")
	if len(result.DirectChecks.Excluded) != attempts || !strings.Contains(strings.Join(result.DirectChecks.Lines(), "\n"), "1 entries of the record") {
		t.Errorf("the result does not list everything: %v", result.DirectChecks.Lines())
	}
	kept := f.latest(models.TaskEventRejected).Extra[directChecksExtraKey].(map[string]any)
	lines := kept["excluded"].([]any)
	if len(lines) != directCheckHistoryLines || fmt.Sprint(kept["excluded_omitted"]) != "3" || !strings.Contains(fmt.Sprint(lines[0]), fmt.Sprintf("./p%d`", attempts-1)) {
		t.Errorf("history keeps %v", kept)
	}
}
