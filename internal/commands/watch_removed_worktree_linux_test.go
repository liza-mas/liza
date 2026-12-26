package commands

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// A process left in a removed task worktree is reported, never stopped: its
// directory does not prove who started it (issue #226).
func TestRunChecksReportsProcessInRemovedWorktree(t *testing.T) {
	// GIVEN one process in a removed task worktree, others in a live
	// worktree, in a directory deleted inside it, and in removed directories that
	// are no task worktree
	root := t.TempDir()
	stateFile, _ := testhelpers.SetupLizaDir(t, root)
	testhelpers.SetupPipelineConfig(t, root)
	state := testhelpers.CreateValidState()
	testhelpers.WriteInitialState(t, stateFile, state)
	start := func(dir string, prepare ...func(*exec.Cmd)) *exec.Cmd {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sleep", "60")
		cmd.Dir = dir
		cmd.Env = []string{"PATH=/usr/bin:/bin"}
		for _, change := range prepare {
			change(cmd)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		return cmd
	}
	removed := filepath.Join(root, paths.WorktreesDirName, "task-removed")
	// The leftover takes 20 MB more when told to, and says when it has.
	var tell io.WriteCloser
	var told io.ReadCloser
	leftover := start(filepath.Join(removed, "sub"), func(cmd *exec.Cmd) {
		cmd.Path, cmd.Args = "/bin/sh", []string{"sh", "-c", `read go; held=$(head -c 20000000 /dev/zero | tr '\0' a); echo grown; read end`}
		var inErr, outErr error
		tell, inErr = cmd.StdinPipe()
		told, outErr = cmd.StdoutPipe()
		if err := errors.Join(inErr, outErr); err != nil {
			t.Fatal(err)
		}
	})
	resident := func() string {
		statm, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(leftover.Process.Pid), "statm"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Fields(string(statm))[1]
	}
	start(filepath.Join(root, paths.WorktreesDirName, "task-live"))
	nested := filepath.Join(root, paths.WorktreesDirName, "task-live", "build", "tmp")
	start(nested)
	noTask := filepath.Join(root, paths.WorktreesDirName, "not a task\x1b[2J")
	start(noTask)
	elsewhere := filepath.Join(root, "scratch")
	start(elsewhere)
	for _, dir := range []string{removed, nested, noTask, elsewhere} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}

	// WHEN the watcher checks the project
	config := WatchConfig{
		ProjectRoot: root,
		AlertsLog:   paths.New(root).AlertsLogPath(),
		StateCache:  make(map[string]time.Time),
	}
	snapshot := RunChecksWithStateSnapshot(state, config)
	raised := snapshot.Alerts

	// THEN only the leftover is reported, by PID, program and task, and it lives
	const category = "PROCESS IN REMOVED WORKTREE"
	if got := countAlertsByCategory(raised, category); got != 1 {
		t.Fatalf("%s alerts = %d, want 1; alerts: %v", category, got, raised)
	}
	alert := firstAlertByCategory(t, raised, category)
	message := alert.Message
	for _, want := range []string{strconv.Itoa(leftover.Process.Pid), "(sh)", "task-removed"} {
		if !strings.Contains(message, want) {
			t.Errorf("alert %q does not name %q", message, want)
		}
	}
	// A killed process keeps no working directory, even before it is reaped.
	if _, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(leftover.Process.Pid), "cwd")); err != nil {
		t.Errorf("the watcher stopped the process it reported: %v", err)
	}

	// AND it stays active, without a second line, while its memory grows
	before := resident()
	if _, err := io.WriteString(tell, "go\n"); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(told).ReadString('\n'); err != nil || line != "grown\n" || resident() == before {
		t.Fatalf("leftover did not grow: %q, %v", line, err)
	}
	later := RunChecksWithStateSnapshot(state, config)
	if countAlertsByCategory(later.Alerts, category) != 0 || !later.ActiveKeys[AlertKey(alert)] {
		t.Errorf("second check: %d new alerts, active = %t; want 0 and true", countAlertsByCategory(later.Alerts, category), later.ActiveKeys[AlertKey(alert)])
	}

	// AND it resolves once the process is gone
	if err := leftover.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = leftover.Wait()
	if gone := RunChecksWithStateSnapshot(state, config); gone.ActiveKeys[AlertKey(alert)] {
		t.Error("alert still active after its process ended")
	}
}
