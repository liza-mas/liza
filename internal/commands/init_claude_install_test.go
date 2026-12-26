package commands

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/jsonout"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// claudeInitFixture is a repository with an initialized global directory, and
// both ways to run init in it.
type claudeInitFixture struct {
	root     string
	home     string
	settings string
	report   *jsonout.Report
}

func newClaudeInitFixture(t *testing.T) claudeInitFixture {
	t.Helper()
	root := setupGitRepo(t)
	t.Cleanup(func() { os.RemoveAll(root) })
	home := setupGlobalLiza(t)
	testhelpers.CreateCommittedSpecFile(t, root, "vision.md", "# Vision\n")
	t.Chdir(root)
	return claudeInitFixture{root, home, filepath.Join(root, ".claude", "settings.json"), jsonout.NewReport()}
}

var claudeInitModes = map[string]func(f claudeInitFixture, input string, yes bool) error{
	"pairing": func(f claudeInitFixture, input string, yes bool) error {
		return InitPairingCommand(InitPairingParams{Agents: []string{"claude"}, Stdin: strings.NewReader(input), AutoConfirm: yes, Report: f.report})
	},
	"workspace": func(f claudeInitFixture, input string, yes bool) error {
		return InitCommandWithConfig(InitParams{Description: "Goal", SpecRef: "specs/vision.md", Agents: []string{"claude"}, Stdin: strings.NewReader(input), AutoConfirm: yes, PostWorktreeCmd: "true", Report: f.report})
	},
}

// fileTree maps every path under the roots to its mode and content, or its
// link target. The provider catalog cache is left out.
func fileTree(t *testing.T, roots ...string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			// Reading the provider catalog refreshes its cache.
			if entry.IsDir() && path == filepath.Join(root, paths.GlobalDirName(), "cache") {
				return fs.SkipDir
			}
			value := entry.Type().String()
			switch {
			case entry.Type()&fs.ModeSymlink != 0:
				target, err := os.Readlink(path)
				if err != nil {
					return err
				}
				value += target
			case entry.Type().IsRegular():
				content, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				value += string(content)
			}
			tree[path] = value
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return tree
}

func assertSameTree(t *testing.T, before, after map[string]string) {
	t.Helper()
	for path, value := range after {
		if old, ok := before[path]; !ok || old != value {
			t.Errorf("%s was changed or created", path)
		}
	}
	for path := range before {
		if _, ok := after[path]; !ok {
			t.Errorf("%s was removed", path)
		}
	}
}

func TestInitRefusesBeforeAnyChangeWhenClaudeCannotBeInstalled(t *testing.T) {
	cases := map[string]struct {
		arrange func(t *testing.T, f claudeInitFixture)
		named   string
	}{
		"malformed settings": {func(t *testing.T, f claudeInitFixture) {
			blockWithFile(t, f.settings)
		}, "settings.json"},
		"null settings": {func(t *testing.T, f claudeInitFixture) {
			blockWithFile(t, f.settings)
			if err := os.WriteFile(f.settings, []byte("null\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "settings.json"},
		"stale linked hook": {func(t *testing.T, f claudeInitFixture) {
			testhelpers.RequireSymlinkCapability(t)
			shared := filepath.Join(f.home, "guard.sh")
			blockWithFile(t, shared)
			link := filepath.Join(f.root, ".claude", "hooks", "git-guard.sh")
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(link); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(shared, link); err != nil {
				t.Fatal(err)
			}
		}, "git-guard.sh"},
	}
	for mode, run := range claudeInitModes {
		for name, tc := range cases {
			t.Run(mode+" "+name, func(t *testing.T) {
				// GIVEN a repository, holding an earlier workspace for a workspace init
				f := newClaudeInitFixture(t)
				if mode == "workspace" {
					if err := run(f, "", true); err != nil {
						t.Fatalf("first init: %v", err)
					}
				}
				tc.arrange(t, f)
				before := fileTree(t, f.root, f.home)

				// WHEN init runs unattended
				err := run(f, "", true)

				// THEN it fails naming the file, and changed nothing, the workspace
				// and the contract links included
				if err == nil || !strings.Contains(err.Error(), tc.named) {
					t.Errorf("err = %v, want an error naming %s", err, tc.named)
				}
				assertSameTree(t, before, fileTree(t, f.root, f.home))
			})
		}
	}
}

func TestInitFailsWhenClaudeSettingsCannotBeWritten(t *testing.T) {
	for mode, run := range claudeInitModes {
		t.Run(mode, func(t *testing.T) {
			// GIVEN a path the settings directory cannot be created at
			f := newClaudeInitFixture(t)
			blockWithFile(t, filepath.Join(f.root, ".claude"))

			// WHEN init runs unattended
			err := run(f, "", true)

			// THEN it fails, and no workspace looks initialized
			if err == nil || !strings.Contains(err.Error(), ".claude") {
				t.Errorf("err = %v, want an error naming .claude", err)
			}
			if _, statErr := os.Lstat(filepath.Join(f.root, paths.ProjectDirName())); !os.IsNotExist(statErr) {
				t.Errorf("a runtime directory was left: %v", statErr)
			}
		})
	}
}

func TestInitFailsWhenAClaudeWriteFailsAfterTheEarlyCheck(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a non-root POSIX user to make a directory unwritable")
	}
	for mode, run := range claudeInitModes {
		t.Run(mode, func(t *testing.T) {
			// GIVEN readable settings linked into a directory nothing can be written
			// in, so the early check passes and the write fails
			f := newClaudeInitFixture(t)
			shared := t.TempDir()
			target, old := filepath.Join(shared, "prefs.json"), `{"model":"mine"}`
			if err := os.WriteFile(target, []byte(old), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(f.settings), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, f.settings); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(shared, 0o555); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(shared, 0o755) })

			// WHEN init runs unattended
			err := run(f, "", true)

			// THEN it fails with a message --json callers can read, the settings are
			// intact, and no workspace looks initialized
			if err == nil {
				t.Fatal("want an error")
			}
			if code, message := jsonout.ClassifyError(err); code != "claude_settings" || !strings.Contains(message, f.settings) {
				t.Errorf("classified as %s %q, want claude_settings naming the file", code, message)
			}
			if content, err := os.ReadFile(target); err != nil || string(content) != old {
				t.Errorf("settings = %q, err = %v; want them unchanged", content, err)
			}
			if _, err := os.Lstat(filepath.Join(f.root, ".claude", "hooks", "enforce-init.sh")); err != nil {
				t.Errorf("the write did not get past the early check: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(f.root, paths.ProjectDirName())); !os.IsNotExist(err) {
				t.Errorf("a runtime directory was left: %v", err)
			}
		})
	}
}

func TestInitClaudeMergeAnswer(t *testing.T) {
	answers := map[string]struct {
		input    string
		degraded bool
	}{
		"declined is a choice":   {"n\nn\nn\nn\n", false},
		"unreadable is degraded": {"", true},
	}
	for name, tc := range answers {
		t.Run(name, func(t *testing.T) {
			// GIVEN valid settings init may merge into
			f := newClaudeInitFixture(t)
			old := `{"model":"mine"}`
			blockWithFile(t, f.settings)
			if err := os.WriteFile(f.settings, []byte(old), 0o644); err != nil {
				t.Fatal(err)
			}

			// WHEN the merge question gets no yes
			err := claudeInitModes["pairing"](f, tc.input, false)

			// THEN init completes with the settings untouched and no hook installed
			if err != nil {
				t.Fatalf("init: %v", err)
			}
			if content, err := os.ReadFile(f.settings); err != nil || string(content) != old {
				t.Errorf("settings = %q, err = %v; want them unchanged", content, err)
			}
			if _, err := os.Lstat(filepath.Join(f.root, ".claude", "hooks")); !os.IsNotExist(err) {
				t.Errorf("hooks were installed: %v", err)
			}
			if tc.degraded {
				assertReportedCheck(t, f.report, "init.asset", jsonout.CheckFailed, "claude-settings.json")
			} else {
				for _, check := range f.report.Checks {
					if strings.Contains(check.Message, "claude-settings.json") {
						t.Errorf("declining was reported: %+v", check)
					}
				}
			}
		})
	}
}
