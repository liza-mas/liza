package testhelpers

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestWriteShellStubPreservesMultiLineArgument is the promise the relay exists
// for: the previous .cmd wrapper delivered only the first line of a multi-line
// argument, which is how a pane script or an agent prompt reaches a stub.
func TestWriteShellStubPreservesMultiLineArgument(t *testing.T) {
	dir := t.TempDir()
	outPath := filepath.Join(dir, "captured")

	stub := WriteShellStub(t, filepath.Join(dir, "capture"), `#!/bin/sh
printf '%s' "$2" > "$CAPTURE_OUT"
`)

	payload := "set -e\nsecond line\nthird 'quoted' line\n"
	cmd := exec.Command(stub, "-lc", payload)
	cmd.Env = append(os.Environ(), "CAPTURE_OUT="+filepath.ToSlash(outPath))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("run stub: %v\n%s", err, out)
	}

	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read captured argument: %v", err)
	}
	if strings.TrimRight(string(got), "\r\n") != strings.TrimRight(payload, "\n") {
		t.Fatalf("stub received %q, want %q", string(got), payload)
	}
}

// TestWriteShellStubReportsExitCode keeps the stub usable for failure paths.
func TestWriteShellStubReportsExitCode(t *testing.T) {
	dir := t.TempDir()
	stub := WriteShellStub(t, filepath.Join(dir, "failing"), "#!/bin/sh\nexit 3\n")

	err := exec.Command(stub).Run()

	var exitErr *exec.ExitError
	if !asExitError(err, &exitErr) {
		t.Fatalf("run stub: got %v, want an exit error", err)
	}
	if exitErr.ExitCode() != 3 {
		t.Fatalf("exit code = %d, want 3", exitErr.ExitCode())
	}
}

func asExitError(err error, target **exec.ExitError) bool {
	exitErr, ok := err.(*exec.ExitError)
	if ok {
		*target = exitErr
	}
	return ok
}

func TestShellPollWaitsForItsConditionAndGivesUp(t *testing.T) {
	shell := ResolveBashForScripts(t)
	run := func(script string) (string, error) {
		cmd := exec.Command(shell, "-c", script)
		cmd.Dir = t.TempDir()
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	// GIVEN a condition that comes true while the script polls, chained with &&
	out, err := run("{ sleep 0.1; touch ready; } & true && " + ShellPoll("[ -f ready ]") + " && [ -f ready ] && echo released")
	if err != nil || strings.TrimSpace(out) != "released" {
		t.Errorf("output %q, error %v; want released once the file exists", out, err)
	}

	// GIVEN a condition that never comes true
	out, err = run(shellPoll("false", 3) + "; echo released")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || out != "" {
		t.Errorf("output %q, error %v; want exit status 1 before the next command", out, err)
	}
}
