package main

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
)

func TestResumeExpectCheckpointFlag(t *testing.T) {
	stamp := time.Date(2026, 12, 17, 9, 30, 0, 123456789, time.UTC)
	atCheckpoint := func(state *models.State) {
		state.Config.Mode = models.SystemModeRunning
		state.Sprint.Status = models.SprintStatusCheckpoint
		state.Sprint.Timeline.CheckpointAt = &stamp
	}

	t.Run("named checkpoint resumes, given in another zone", func(t *testing.T) {
		projectRoot, statePath := setupMutationTestProject(t, atCheckpoint)
		stdout, err := executeRootCommandCapture(t, projectRoot, "resume", "--changed-by", "operator-1",
			"--expect-checkpoint", "2026-12-17T11:30:00.123456789+02:00")
		if err != nil {
			t.Fatalf("resume --expect-checkpoint failed: %v\n%s", err, stdout)
		}
		if !strings.Contains(stdout, "Resumed from: CHECKPOINT") {
			t.Errorf("resume output missing checkpoint resume:\n%s", stdout)
		}
		if got := readState(t, statePath).Sprint.Status; got != models.SprintStatusInProgress {
			t.Errorf("sprint status = %s, want IN_PROGRESS", got)
		}
	})

	t.Run("the applied checkpoint is readable as the checked_resume receipt", func(t *testing.T) {
		projectRoot, _ := setupMutationTestProject(t, atCheckpoint)
		query := []string{"get", "sprint.timeline.checked_resume.checkpoint_at", "--json"}
		if out, err := executeRootCommandCapture(t, projectRoot, query...); err != nil || strings.TrimSpace(out) != `{"ok":true,"result":null}` {
			t.Fatalf("receipt before any checked resume = %q (err %v), want null", out, err)
		}
		if _, err := executeRootCommandCapture(t, projectRoot, "resume", "--expect-checkpoint", "2026-12-17T09:30:00Z"); !errors.Is(err, ops.ErrCheckpointMismatch) {
			t.Fatalf("resume of another checkpoint error = %v, want checkpoint mismatch", err)
		}
		if out, err := executeRootCommandCapture(t, projectRoot, query...); err != nil || strings.TrimSpace(out) != `{"ok":true,"result":null}` {
			t.Fatalf("receipt after a refusal = %q (err %v), want null", out, err)
		}
		if _, err := executeRootCommandCapture(t, projectRoot, "resume", "--expect-checkpoint", "2026-12-17T11:30:00.123456789+02:00"); err != nil {
			t.Fatalf("resume --expect-checkpoint failed: %v", err)
		}
		out, err := executeRootCommandCapture(t, projectRoot, query...)
		if want := `{"ok":true,"result":"2026-12-17T09:30:00.123456789Z"}`; err != nil || strings.TrimSpace(out) != want {
			t.Errorf("receipt after the applied resume = %q (err %v), want %s", out, err, want)
		}
	})

	t.Run("other checkpoint refuses with checkpoint_mismatch", func(t *testing.T) {
		projectRoot, statePath := setupMutationTestProject(t, atCheckpoint)
		before, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		stdout, err := executeRootCommandCapture(t, projectRoot, "resume", "--expect-checkpoint", "2026-12-17T09:30:00Z")
		if !errors.Is(err, ops.ErrCheckpointMismatch) {
			t.Fatalf("resume error = %v, want checkpoint mismatch", err)
		}
		want := "checkpoint_mismatch: expected=2026-12-17T09:30:00Z actual=2026-12-17T09:30:00.123456789Z sprint_status=CHECKPOINT system_mode=RUNNING reason=different_checkpoint"
		if err.Error() != want {
			t.Errorf("error = %q, want %q", err.Error(), want)
		}
		if stdout != "" {
			t.Errorf("refusal printed to stdout:\n%s", stdout)
		}
		after, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		if string(before) != string(after) {
			t.Error("state.yaml changed on refusal")
		}
	})

	t.Run("none while a checkpoint is open refuses with checkpoint_open", func(t *testing.T) {
		projectRoot, statePath := setupMutationTestProject(t, atCheckpoint)
		before, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		stdout, err := executeRootCommandCapture(t, projectRoot, "resume", "--expect-checkpoint", "none")
		if !errors.Is(err, ops.ErrCheckpointMismatch) {
			t.Fatalf("resume error = %v, want checkpoint mismatch", err)
		}
		want := "checkpoint_mismatch: expected=none actual=2026-12-17T09:30:00.123456789Z sprint_status=CHECKPOINT system_mode=RUNNING reason=checkpoint_open"
		if err.Error() != want {
			t.Errorf("error = %q, want %q", err.Error(), want)
		}
		if stdout != "" {
			t.Errorf("refusal printed to stdout:\n%s", stdout)
		}
		after, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		if string(before) != string(after) {
			t.Error("state.yaml changed on refusal")
		}
	})

	t.Run("none with no open checkpoint resumes", func(t *testing.T) {
		projectRoot, statePath := setupMutationTestProject(t, func(state *models.State) {
			state.Config.Mode = models.SystemModePaused
			state.Sprint.Status = models.SprintStatusInProgress
			state.Sprint.Timeline.CheckpointAt = &stamp
		})
		stdout, err := executeRootCommandCapture(t, projectRoot, "resume", "--changed-by", "operator-1",
			"--expect-checkpoint", "none")
		if err != nil {
			t.Fatalf("resume --expect-checkpoint none failed: %v\n%s", err, stdout)
		}
		if got := readState(t, statePath).Config.Mode; got != models.SystemModeRunning {
			t.Errorf("mode = %s, want RUNNING", got)
		}
	})

	t.Run("a flag swallowed by an empty --changed-by is refused before any state change", func(t *testing.T) {
		// each as `resume --changed-by $actor ...` with $actor unset
		for _, args := range [][]string{
			{"--changed-by", "--expect-checkpoint", "none"},
			{"--changed-by", "--expect-checkpoint=none"},
			{"--changed-by", "--expect-checkpoint=none", "--changed-by", "human"},
		} {
			projectRoot, statePath := setupMutationTestProject(t, atCheckpoint)
			before, err := os.ReadFile(statePath)
			if err != nil {
				t.Fatal(err)
			}
			_, err = executeRootCommandCapture(t, projectRoot, append([]string{"resume"}, args...)...)
			if err == nil || !strings.Contains(err.Error(), "matches registered flag --expect-checkpoint") || !strings.Contains(err.Error(), "use a non-flag actor") {
				t.Errorf("resume %v error = %v, want a swallowed-flag refusal", args, err)
			}
			after, err := os.ReadFile(statePath)
			if err != nil {
				t.Fatal(err)
			}
			if string(before) != string(after) {
				t.Errorf("resume %v changed state.yaml", args)
			}
		}
	})

	t.Run("an expectation not parsed as the flag is refused before any state change", func(t *testing.T) {
		projectRoot, statePath := setupMutationTestProject(t, atCheckpoint)
		before, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{
			// as `resume -C $dir --expect-checkpoint=none -C .` with $dir unset
			{"--project-root", "--expect-checkpoint=none", "--project-root", projectRoot},
			{"-C", "--expect-checkpoint=none", "-C", projectRoot},
			{"--update-channel", "--expect-checkpoint=none"},
		} {
			_, err = executeRootCommandCapture(t, projectRoot, append([]string{"resume"}, args...)...)
			if err == nil || !strings.Contains(err.Error(), "--expect-checkpoint was taken as another flag's value or as an argument") {
				t.Errorf("resume %v error = %v, want the expectation refused as not parsed", args, err)
			}
		}
		// a leftover argument is refused by Cobra before the expectation check
		for _, args := range [][]string{
			{"--", "--expect-checkpoint=none"},
			{"--update-channel", "--expect-checkpoint", "none"},
		} {
			if _, err = executeRootCommandCapture(t, projectRoot, append([]string{"resume"}, args...)...); err == nil {
				t.Errorf("resume %v succeeded, want a refusal", args)
			}
		}
		after, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		if string(before) != string(after) {
			t.Error("state.yaml changed on refusal")
		}
	})

	t.Run("an end-of-flags marker swallowed by --changed-by is refused", func(t *testing.T) {
		pausedNoCheckpoint := func(state *models.State) {
			state.Config.Mode = models.SystemModePaused
			state.Sprint.Status = models.SprintStatusInProgress
		}
		projectRoot, statePath := setupMutationTestProject(t, pausedNoCheckpoint)
		otherRoot, otherStatePath := setupMutationTestProject(t, pausedNoCheckpoint)
		before, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		otherBefore, err := os.ReadFile(otherStatePath)
		if err != nil {
			t.Fatal(err)
		}
		// as `resume --changed-by $actor -- --update-channel ...` with $actor unset:
		// --changed-by takes --, --update-channel the selector or the expectation
		for _, args := range [][]string{
			{"--changed-by", "--", "--update-channel", "-C" + otherRoot, "--expect-checkpoint=none"},
			{"--changed-by", "--", "--update-channel", "--expect-checkpoint=none"},
		} {
			_, err = executeRootCommandCapture(t, projectRoot, append([]string{"resume"}, args...)...)
			if err == nil || !strings.Contains(err.Error(), `value "--"`) {
				t.Errorf("resume %v error = %v, want the swallowed -- refused", args, err)
			}
		}
		after, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		otherAfter, err := os.ReadFile(otherStatePath)
		if err != nil {
			t.Fatal(err)
		}
		if string(before) != string(after) || string(otherBefore) != string(otherAfter) {
			t.Error("a project's state.yaml changed on refusal")
		}
	})

	t.Run("a shorthand flag with an attached value swallowed by --changed-by is refused", func(t *testing.T) {
		projectRoot, statePath := setupMutationTestProject(t, atCheckpoint)
		otherRoot, otherStatePath := setupMutationTestProject(t, atCheckpoint)
		before, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		otherBefore, err := os.ReadFile(otherStatePath)
		if err != nil {
			t.Fatal(err)
		}
		// as `resume --changed-by $actor -C<other> --expect-checkpoint none` with $actor unset
		_, err = executeRootCommandCapture(t, projectRoot, "resume", "--changed-by", "-C"+otherRoot,
			"--expect-checkpoint", "2026-12-17T09:30:00.123456789Z")
		if err == nil || !strings.Contains(err.Error(), "matches registered flag -C") {
			t.Fatalf("resume error = %v, want a swallowed-flag refusal", err)
		}
		after, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		otherAfter, err := os.ReadFile(otherStatePath)
		if err != nil {
			t.Fatal(err)
		}
		if string(before) != string(after) || string(otherBefore) != string(otherAfter) {
			t.Error("a project's state.yaml changed on refusal")
		}
	})

	t.Run("a repeated expectation is refused before any state change", func(t *testing.T) {
		projectRoot, statePath := setupMutationTestProject(t, atCheckpoint)
		otherRoot, otherStatePath := setupMutationTestProject(t, atCheckpoint)
		before, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		otherBefore, err := os.ReadFile(otherStatePath)
		if err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{
			// as `resume --expect-checkpoint $stamp -C<other> --expect-checkpoint=none`
			// with $stamp unset: the first occurrence takes the project selector
			{"--expect-checkpoint", "-C" + otherRoot, "--expect-checkpoint=none"},
			{"--expect-checkpoint", "none", "--expect-checkpoint", "none"},
			{"--expect-checkpoint=2026-12-17T09:30:00.123456789Z", "--expect-checkpoint=2026-12-17T09:30:00.123456789Z"},
		} {
			_, err = executeRootCommandCapture(t, projectRoot, append([]string{"resume"}, args...)...)
			if err == nil || !strings.Contains(err.Error(), "--expect-checkpoint is given 2 times") {
				t.Errorf("resume %v error = %v, want a repeated-expectation refusal", args, err)
			}
		}
		after, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		otherAfter, err := os.ReadFile(otherStatePath)
		if err != nil {
			t.Fatal(err)
		}
		if string(before) != string(after) || string(otherBefore) != string(otherAfter) {
			t.Error("a project's state.yaml changed on refusal")
		}
	})

	t.Run("an ambiguous checked command line is refused before any state change", func(t *testing.T) {
		projectRoot, statePath := setupMutationTestProject(t, atCheckpoint)
		otherRoot, otherStatePath := setupMutationTestProject(t, atCheckpoint)
		before, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		otherBefore, err := os.ReadFile(otherStatePath)
		if err != nil {
			t.Fatal(err)
		}
		stamp := "--expect-checkpoint=2026-12-17T09:30:00.123456789Z"
		for _, tc := range []struct {
			args []string
			want string
		}{
			// as `resume -C $dir -- -C . --update-channel -C../other --expect-checkpoint=none`
			// with $dir unset: -C takes --, --update-channel the intended selector
			{[]string{"-C", "--", "-C", projectRoot, "--update-channel", "-C" + otherRoot, "--expect-checkpoint=none"}, "bare --"},
			{[]string{stamp, "--"}, "bare --"},
			{[]string{"-C", projectRoot, stamp, "--project-root=" + projectRoot}, "selected more than once"},
			{[]string{"-C" + projectRoot, "-C=" + projectRoot, stamp}, "selected more than once"},
			{[]string{"--update-channel", "-C" + otherRoot, stamp}, `flag --update-channel has the value "-C`},
			{[]string{"--update-channel=-x", stamp}, `flag --update-channel has the value "-x"`},
			{[]string{"--changed-by", "-x", stamp}, `flag --changed-by has the value "-x"`},
			// as `resume -C "$dir" --expect-checkpoint none` with $dir empty
			{[]string{"-C", "", "--expect-checkpoint=none"}, "flag --project-root has an empty value"},
			{[]string{"--project-root=", stamp}, "flag --project-root has an empty value"},
			{[]string{"--changed-by", "", stamp}, "flag --changed-by has an empty value"},
		} {
			_, err = executeRootCommandCapture(t, projectRoot, append([]string{"resume"}, tc.args...)...)
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "must be unambiguous") {
				t.Errorf("resume %v error = %v, want a refusal naming %q", tc.args, err, tc.want)
			}
		}
		// flags before the command name are read as Cobra reads them: it removes
		// "resume" first, so in `-vC resume ""` the -C takes "", not "resume"
		for _, args := range [][]string{
			{"-vC", "resume", "", "--expect-checkpoint=none"},
			{"-C", "", "resume", stamp},
		} {
			_, err = executeRootCommandCapture(t, projectRoot, args...)
			if err == nil || !strings.Contains(err.Error(), "flag --project-root has an empty value") {
				t.Errorf("%v error = %v, want the empty project selector refused", args, err)
			}
		}
		after, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		otherAfter, err := os.ReadFile(otherStatePath)
		if err != nil {
			t.Fatal(err)
		}
		if string(before) != string(after) || string(otherBefore) != string(otherAfter) {
			t.Error("a project's state.yaml changed on refusal")
		}
		// one selector, as its own flag, is unambiguous
		if _, err := executeRootCommandCapture(t, projectRoot, "resume", "-C", otherRoot, "--changed-by", "operator-1", stamp); err != nil {
			t.Fatalf("resume -C <other> %s error = %v, want it resumed", stamp, err)
		}
		if got := readState(t, otherStatePath).Sprint.Status; got != models.SprintStatusInProgress {
			t.Errorf("selected project sprint status = %s, want IN_PROGRESS", got)
		}
	})

	t.Run("a positional argument is refused", func(t *testing.T) {
		projectRoot, statePath := setupMutationTestProject(t, atCheckpoint)
		before, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		_, err = executeRootCommandCapture(t, projectRoot, "resume", "none")
		if err == nil || !strings.Contains(err.Error(), "unknown command") && !strings.Contains(err.Error(), "accepts 0 arg") {
			t.Fatalf("resume none error = %v, want a positional-argument refusal", err)
		}
		after, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		if string(before) != string(after) {
			t.Error("state.yaml changed on refusal")
		}
	})

	t.Run("unparsable stamp is a usage error before any state read", func(t *testing.T) {
		projectRoot, statePath := setupMutationTestProject(t, atCheckpoint)
		if err := os.Remove(statePath); err != nil {
			t.Fatal(err)
		}
		for _, raw := range []string{"", "yesterday", "2026-12-17 09:30:00", "None",
			// ten fractional digits, or a comma: time.Parse would truncate or accept
			"2026-12-17T09:30:00.1234567891Z", "2026-12-17T09:30:00,1234567891Z", "2026-12-17T09:30:00,123456789Z",
			// offsets and hours outside RFC 3339 that time.Parse would read as another instant
			"2026-12-17T10:30:00+00:60", "2026-12-17T09:30:00+24:00", "2026-12-17T9:30:00Z"} {
			_, err := executeRootCommandCapture(t, projectRoot, "resume", "--expect-checkpoint", raw)
			if err == nil || !strings.Contains(err.Error(), "invalid --expect-checkpoint") {
				t.Errorf("resume --expect-checkpoint %q error = %v, want a usage error", raw, err)
			}
		}
	})
}

func TestResumeHelpDocumentsExpectCheckpoint(t *testing.T) {
	if resumeCmd.Flags().Lookup("expect-checkpoint") == nil {
		t.Fatal("resume has no --expect-checkpoint flag")
	}
	for _, want := range []string{"--expect-checkpoint", "checkpoint_mismatch", "checkpoint_at", "active circuit-breaker CHECKPOINT", "--expect-checkpoint none", "Both forms refuse any active HALT"} {
		if !strings.Contains(resumeCmd.Long, want) {
			t.Errorf("resume help missing %q:\n%s", want, resumeCmd.Long)
		}
	}
}
