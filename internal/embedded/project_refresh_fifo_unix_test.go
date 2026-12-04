//go:build unix

package embedded

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"
)

// withinDeadline fails the test when run does not return in time: a read of a
// FIFO blocks until a writer opens it.
func withinDeadline(t *testing.T, run func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		run()
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("blocked on a FIFO")
	}
}

func TestPlanHookRefreshDoesNotBlockOnAFIFOConfig(t *testing.T) {
	// GIVEN a Claude install whose settings.json is a FIFO
	root := t.TempDir()
	if err := WriteClaudeSettingsWithOptions(root, nil, ConfirmOptions{AutoConfirm: true}); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(root, ".claude", "settings.json")
	if err := os.Remove(settings); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(settings, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}

	// WHEN planning
	var report HookRefreshReport
	var err error
	withinDeadline(t, func() { report, err = PlanHookRefresh(root) })

	// THEN it reports the config instead of reading it
	if err != nil {
		t.Fatal(err)
	}
	if report.Installed || !slices.Equal(report.MalformedConfigs, []string{settings}) {
		t.Fatalf("report = %+v, want not installed with %s reported", report, settings)
	}
}

func TestRefreshInstalledHooksRefreshesTheOtherSetsBesideADeviceConfig(t *testing.T) {
	// GIVEN a Claude install whose settings.json links to a device, and a
	// Codex install with an out-of-date gate
	root := t.TempDir()
	if err := WriteClaudeSettingsWithOptions(root, nil, ConfirmOptions{AutoConfirm: true}); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(root, ".claude", "settings.json")
	if err := os.Remove(settings); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(os.DevNull, settings); err != nil {
		t.Skipf("symlink: %v", err)
	}
	writeTestFile(t, filepath.Join(codexDir(root), "hooks.json"),
		`{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"bash \"$(git rev-parse --show-toplevel)/.codex/hooks/enforce-init.sh\""}]}]}}`, 0o644)
	gate := filepath.Join(codexHooksDir(root), "enforce-init.sh")
	writeTestFile(t, gate, "#!/bin/bash\nexit 2\n", 0o755)

	// WHEN refreshing
	var report HookRefreshReport
	var err error
	withinDeadline(t, func() { report, err = RefreshInstalledHooks(root) })

	// THEN the config is reported and the Codex set is still refreshed
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(report.MalformedConfigs, []string{settings}) || !slices.Contains(report.Refreshed, gate) {
		t.Fatalf("report = %+v, want %s reported and %s refreshed", report, settings, gate)
	}
}

func TestCheckSystemPromptBundlesDoesNotBlockOnAFIFO(t *testing.T) {
	for _, name := range []string{"GUARDRAILS.md", "mode file"} {
		t.Run(name, func(t *testing.T) {
			// GIVEN system-prompt mode enabled, then the file replaced by a FIFO
			root := setupSystemPromptProject(t)
			if _, err := EnableSystemPromptMode(root, false); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, "GUARDRAILS.md")
			if name == "mode file" {
				path = SystemPromptFilePath(root, SystemPromptModes[0])
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := syscall.Mkfifo(path, 0o600); err != nil {
				t.Skipf("mkfifo: %v", err)
			}

			// WHEN checking
			var files []SystemPromptBundleFile
			var err error
			withinDeadline(t, func() { files, err = CheckSystemPromptBundles(root) })

			// THEN a FIFO source is an error, a FIFO mode file is out of date
			if name == "GUARDRAILS.md" {
				if err == nil {
					t.Fatalf("FIFO source not reported: %+v", files)
				}
				return
			}
			if err != nil || len(files) == 0 || files[0].Path != path || files[0].Current {
				t.Fatalf("files = %+v err=%v, want %s out of date", files, err, path)
			}
		})
	}
}
