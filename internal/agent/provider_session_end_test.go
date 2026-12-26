//go:build linux

package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/subprocess"
	"github.com/liza-mas/liza/internal/testhelpers"
	"golang.org/x/sys/unix"
)

// A command a session started must not outlive the session's provider, even
// from a session of its own, as Claude Code starts its shell commands (issue
// #226). The provider here is a shell stub, and the command it leaves behind is
// a plain sleep that carries the session's environment and output pipes.
func TestProviderSessionEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("slow test: skipped in -short mode")
	}
	t.Parallel()
	for _, tc := range []struct{ backend, scenario string }{
		{"cli", "cancel"},
		{"acpx-prompt", "cancel"},
		{"acpx-setup", "cancel"},
		{"cli", "complete"},
		{"acpx-prompt", "complete"},
		{"acpx-setup", "fail"},
		{"cli", "complete-spared"},
		{"acpx-prompt", "complete-spared"},
	} {
		t.Run(tc.backend+"/"+tc.scenario, func(t *testing.T) {
			runProviderSessionEndHarness(t, tc.backend, tc.scenario)
		})
	}
}

// The harness is a separate process because it becomes the reaper of the
// commands the stub leaves behind, which must not happen to the whole suite.
func runProviderSessionEndHarness(t *testing.T, backend, scenario string) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, "-test.run=^TestProviderSessionEndHarnessProcess$", "-test.timeout=25s")
	cmd.Env = append(sessionEndBaseEnv(), "SESSION_END_BACKEND="+backend, "SESSION_END_SCENARIO="+scenario)
	cmd.WaitDelay = time.Second
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("session-end harness: %v\n%s", err, output)
	}
}

// sessionEndBaseEnv names all a fixture process takes from the host, so neither
// a caller's own session identity nor its other variables reach one.
func sessionEndBaseEnv() []string {
	env := []string{"GORACE=atexit_sleep_ms=0"}
	for _, name := range []string{"PATH", "HOME", "TMPDIR"} {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	return env
}

// sessionEndStub starts one command in its own session, with no live parent,
// then ends as the scenario says. SESSION_END_CWD is the command's directory.
var sessionEndStub = `#!/bin/sh
case " $* " in
*" sessions show "*) exit 0 ;;
*" sessions ensure "*) [ "$SESSION_END_BACKEND" = acpx-setup ] || exit 0 ;;
*) [ "$SESSION_END_BACKEND" != acpx-setup ] || exit 0 ;;
esac
(cd "$SESSION_END_CWD" && setsid sh -c 'echo $$ >"$1.tmp" && mv "$1.tmp" "$1" && exec sleep 60' sh "$SESSION_END_ROOT/escaped" &)
` + testhelpers.ShellPoll(`[ -s "$SESSION_END_ROOT/escaped" ]`) + `
case "$SESSION_END_SCENARIO" in
cancel) exec sleep 60 ;;
fail) exit 3 ;;
esac
echo '{"params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"text":"final-provider-output"}}}}'
`

func TestProviderSessionEndHarnessProcess(t *testing.T) {
	backend, scenario := os.Getenv("SESSION_END_BACKEND"), os.Getenv("SESSION_END_SCENARIO")
	if backend == "" {
		return
	}
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		t.Fatalf("enable isolated child reaping: %v", err)
	}
	testhelpers.WithShortSubprocessTimeout(t, 100*time.Millisecond)
	if scenario == "complete" {
		// Long enough that only ending the pipe holder explains a clean drain.
		subprocess.DefaultWaitDelay = 2 * time.Second
	}

	// GIVEN a project whose provider leaves a command behind, and an unrelated
	// process working in the same project
	root, outside := t.TempDir(), t.TempDir()
	bin := t.TempDir()
	testhelpers.WriteShellStub(t, filepath.Join(bin, "gemini"), sessionEndStub)
	testhelpers.WriteShellStub(t, filepath.Join(bin, "acpx"), sessionEndStub)
	testhelpers.WriteShellStub(t, filepath.Join(bin, "codex"), "#!/bin/sh\n"+fakeCodexHookDiscovery)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	escapedDir := root
	if scenario == "complete-spared" {
		escapedDir = outside
	}
	const generation = "session-end-generation"
	providerEnv := agentProcessEnv(append(sessionEndBaseEnv(),
		"SESSION_END_BACKEND="+backend, "SESSION_END_SCENARIO="+scenario,
		"SESSION_END_ROOT="+root, "SESSION_END_CWD="+escapedDir,
	), "provider-test", generation)
	unrelated := exec.Command("sleep", "60")
	unrelated.Dir = root
	unrelated.Env = sessionEndBaseEnv()
	unrelated.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := unrelated.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unrelated.Process.Kill(); _ = unrelated.Wait() })
	escapedPath := filepath.Join(root, "escaped")
	t.Cleanup(func() {
		if data, err := os.ReadFile(escapedPath); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && pid > 0 {
				_ = syscall.Kill(pid, syscall.SIGKILL)
				sessionEndReap(t, pid)
			}
		}
	})

	var adapter LLMAgent = NewCLIAgent("")
	backendName := "gemini"
	if backend != "cli" {
		adapter = NewACPXAgent("")
		backendName = "codex-acp"
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type outcome struct {
		result LLMAgentRunResult
		err    error
	}
	done := make(chan outcome, 1)

	// WHEN the session runs and ends
	go func() {
		result, err := adapter.Run(ctx, LLMAgentRunRequest{
			BackendName: backendName, AgentID: "provider-test", Generation: generation, TaskID: "task-1",
			Prompt: "fixture", ProjectRoot: root, LaunchGate: immediateLaunchGate,
			Environment: providerEnv,
		})
		done <- outcome{result, err}
	}()
	escaped, err := strconv.Atoi(strings.TrimSpace(string(providerCancellationWaitFile(t, escapedPath))))
	if err != nil {
		t.Fatalf("escaped command PID: %v", err)
	}
	bound := 5 * time.Second
	if scenario == "cancel" {
		cancel()
		bound = 1500 * time.Millisecond
	}

	// THEN the session returns within its bound with the outcome it earned
	select {
	case got := <-done:
		switch scenario {
		case "complete":
			if got.err != nil || got.result.ExitCode != 0 || !strings.Contains(got.result.Output, "final-provider-output") {
				t.Errorf("clean session lost its outcome: %+v, %v", got.result, got.err)
			}
		case "complete-spared":
			// The pipes never reached EOF, so the output may be partial.
			if !errors.Is(got.err, exec.ErrWaitDelay) {
				t.Errorf("Run error = %v, want one matching exec.ErrWaitDelay", got.err)
			}
		case "fail":
			if got.err == nil {
				t.Errorf("failed setup reported no error: %+v", got.result)
			}
		}
	case <-time.After(bound):
		t.Errorf("Run did not return within %s while the escaped command held its pipes", bound)
	}

	// AND the session's command is already gone at that point, except one
	// working outside the project
	if want := scenario == "complete-spared"; want != sessionEndAlive(escaped) {
		t.Errorf("escaped command %d alive = %t, want %t", escaped, !want, want)
	}
	// AND the unrelated process still runs
	if !sessionEndAlive(unrelated.Process.Pid) {
		t.Errorf("unrelated process %d was stopped", unrelated.Process.Pid)
	}
}

// sessionEndReap collects the killed command this harness adopted, so a failed
// test leaves no zombie to the host.
func sessionEndReap(t *testing.T, pid int) {
	t.Helper()
	reaped := make(chan error, 1)
	go func() {
		_, err := syscall.Wait4(pid, nil, 0, nil)
		for errors.Is(err, syscall.EINTR) {
			_, err = syscall.Wait4(pid, nil, 0, nil)
		}
		if errors.Is(err, syscall.ECHILD) {
			if _, statErr := os.Stat(fmt.Sprintf("/proc/%d", pid)); os.IsNotExist(statErr) {
				err = nil // Its parent collected it.
			}
		}
		reaped <- err
	}()
	select {
	case err := <-reaped:
		if err != nil {
			t.Errorf("reap escaped command %d: %v", pid, err)
		}
	case <-time.After(3 * time.Second):
		t.Errorf("escaped command %d was not reaped", pid)
	}
}

// sessionEndAlive treats a zombie as ended: only its reaper is left to act.
func sessionEndAlive(pid int) bool {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	fields := strings.Fields(string(stat)[strings.LastIndex(string(stat), ")")+1:])
	return len(fields) > 0 && fields[0] != "Z" && fields[0] != "X"
}
