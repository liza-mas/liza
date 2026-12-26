//go:build unix

package embedded

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestWriteClaudeSettingsRefusesAFIFO(t *testing.T) {
	// GIVEN settings that are a FIFO, whose read never returns
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(claudeSettingsFile(root), 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}

	// WHEN writing the settings
	var err error
	withinDeadline(t, func() { err = WriteClaudeSettingsWithOptions(root, nil, autoConfirm) })

	// THEN it fails and writes nothing
	if err == nil || !strings.Contains(err.Error(), claudeSettingsFile(root)) {
		t.Errorf("err = %v, want an error naming the settings", err)
	}
	if _, statErr := os.Lstat(claudeHooksDir(root)); !os.IsNotExist(statErr) {
		t.Errorf("hooks were installed: %v", statErr)
	}
}

const umaskHelperRoot = "INIT_UMASK_HELPER_ROOT"

// TestInitCreatesFilesWithinTheUmask re-executes itself, since the umask
// belongs to the whole process.
func TestInitCreatesFilesWithinTheUmask(t *testing.T) {
	if root := os.Getenv(umaskHelperRoot); root != "" {
		syscall.Umask(0o077)
		for _, target := range hookInstalls {
			if err := target.install(root); err != nil {
				t.Fatal(err)
			}
		}
		if err := WriteClaudeIgnoreWithOptions(root, emptyInput(), autoConfirm); err != nil {
			t.Fatal(err)
		}
		if err := WriteBashPolicyConfigWithOptions(root, emptyInput(), autoConfirm); err != nil {
			t.Fatal(err)
		}
		return
	}

	// GIVEN a project with a private user script
	root := t.TempDir()
	private := filepath.Join(claudeHooksDir(root), "git-guard.sh")
	writeTestFile(t, private, userScript, 0o600)

	// WHEN init runs under umask 077
	command := exec.Command(os.Args[0], "-test.run=^TestInitCreatesFilesWithinTheUmask$")
	command.Env = []string{umaskHelperRoot + "=" + root, "HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH")}
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("helper: %v\n%s", err, output)
	}

	// THEN no file is readable by anyone else, backups included
	files := 0
	for path, value := range treeSnapshot(t, root) {
		if value == "dir" {
			continue
		}
		files++
		if mode, _, _ := strings.Cut(value, ":"); !strings.HasSuffix(mode, "------") {
			t.Errorf("%s has mode %s, wider than the umask allows", path, mode)
		}
	}
	if files < 10 {
		t.Fatalf("only %d files written, the helper installed nothing", files)
	}
}
