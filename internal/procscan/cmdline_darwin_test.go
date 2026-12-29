//go:build darwin

package procscan

import (
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/brand"
)

// startShell runs a shell under the given argv. It waits on stdin, so it lives
// until the test ends. The folder holds a script called "agent", which lets an
// agent's own argv start it.
func startShell(t *testing.T, argv ...string) int {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "agent"), []byte("read line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh")
	cmd.Dir = dir
	cmd.Args = argv
	cmd.Env = []string{"PROCSCAN_MARKER=must-not-be-read"}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return cmd.Process.Pid
}

// DEV-1338: macOS has no procfs, so every live agent read as unknown and
// `get agents` marked it dead.
func TestAgentProcessStatusForPIDIdentifiesALiveAgentOnMacOS(t *testing.T) {
	agent := startShell(t, filepath.Join("/opt/tools", brand.RuntimeValues().BinaryName), "agent", "coder", "--agent-id", "coder-1")

	if got := AgentProcessStatusForPID(agent, "coder", "coder-1", ""); !got.IsLiveMatching() {
		t.Fatalf("live agent = %+v, want live_matching", got)
	}
	if got := AgentProcessStatusForPID(agent, "coder", "coder-2", ""); got.State != AgentProcessMismatched {
		t.Fatalf("another agent's PID = %+v, want mismatched", got)
	}
	other := startShell(t, "sh")
	if got := AgentProcessStatusForPID(other, "coder", "coder-1", ""); got.State != AgentProcessMismatched {
		t.Fatalf("unrelated process = %+v, want mismatched", got)
	}
}

func TestPlatformCommandLineKeepsEmptyArgumentsAndDropsTheEnvironment(t *testing.T) {
	want := []string{"sh", "-s", "", "last"}
	argv, err := platformCommandLine(startShell(t, want...))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(argv, want) {
		// Report the count only: a wrong parse could hold environment values.
		t.Fatalf("got %d arguments, want exactly the %d given", len(argv), len(want))
	}
}

func TestPlatformCommandLineRefusesAnEmptyFirstArgument(t *testing.T) {
	if argv, err := platformCommandLine(startShell(t, "", "-s")); err == nil {
		t.Fatalf("got %d arguments, want an error: the environment follows the arguments", len(argv))
	}
}

func TestParseProcArgsRefusesTruncatedData(t *testing.T) {
	block := func(argc uint32, rest string) []byte {
		return append(binary.NativeEndian.AppendUint32(nil, argc), rest...)
	}
	for name, data := range map[string][]byte{
		"empty":                   nil,
		"count only":              block(1, ""),
		"path without end":        block(1, "/bin/sh"),
		"fewer than announced":    block(3, "/bin/sh\x00sh\x00-c\x00"),
		"last argument cut short": block(2, "/bin/sh\x00sh\x00-"),
		"implausible count":       block(1<<31, "/bin/sh\x00sh\x00"),
		"no arguments":            block(0, "/bin/sh\x00HOME=/x\x00"),
		"empty first argument":    block(2, "/bin/sh\x00\x00-c\x00SECRET=1\x00"),
	} {
		if argv, err := parseProcArgs(data); err == nil {
			t.Errorf("%s: got %d arguments, want an error", name, len(argv))
		}
	}
	argv, err := parseProcArgs(block(2, "/bin/bash\x00\x00\x00\x00\x00\x00\x00sh\x00-c\x00SECRET=1\x00"))
	if err != nil || strings.Join(argv, "|") != "sh|-c" {
		t.Fatalf("argv has %d entries, err = %v, want sh and -c only", len(argv), err)
	}
}
