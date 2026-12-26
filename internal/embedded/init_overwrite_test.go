package embedded

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const userScript = "#!/bin/sh\n# the user's own guard\n"

var autoConfirm = ConfirmOptions{AutoConfirm: true}

func emptyInput() *bufio.Reader { return bufio.NewReader(strings.NewReader("")) }

func claudeSettingsFile(root string) string {
	return filepath.Join(root, ".claude", "settings.json")
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func symlinkTestFile(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink: %v", err)
	}
}

func assertLink(t *testing.T, link, target string) {
	t.Helper()
	if got, err := os.Readlink(link); err != nil || got != target {
		t.Fatalf("%s leads to %q, err = %v; want the link to %q kept", link, got, err, target)
	}
}

// assertMergedModel checks the settings hold both the user's model and our hooks.
func assertMergedModel(t *testing.T, path, model string) {
	t.Helper()
	var settings map[string]any
	if err := json.Unmarshal([]byte(readTestFile(t, path)), &settings); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	if settings["model"] != model || settings["hooks"] == nil {
		t.Fatalf("%s: model = %v, has hooks = %v; want model %q merged with the managed hooks", path, settings["model"], settings["hooks"] != nil, model)
	}
}

// stdoutOf returns what run prints on stdout.
func stdoutOf(t *testing.T, run func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = original }()
	out := make(chan string)
	go func() {
		data, _ := io.ReadAll(r)
		out <- string(data)
	}()
	run()
	_ = w.Close()
	return <-out
}

func TestWriteClaudeSettingsReplacesTheFileWhole(t *testing.T) {
	// GIVEN existing settings, with a second name for the same file
	root := t.TempDir()
	old := `{"model":"mine"}`
	writeTestFile(t, claudeSettingsFile(root), old, 0o644)
	witness := filepath.Join(root, "witness.json")
	if err := os.Link(claudeSettingsFile(root), witness); err != nil {
		t.Skipf("hard link: %v", err)
	}

	// WHEN merging into them
	if err := WriteClaudeSettingsWithOptions(root, nil, autoConfirm); err != nil {
		t.Fatal(err)
	}

	// THEN the old file was never written to, so a cut write cannot truncate it
	if got := readTestFile(t, witness); got != old {
		t.Fatalf("the old settings were rewritten in place (%d bytes, want %d)", len(got), len(old))
	}
	assertMergedModel(t, claudeSettingsFile(root), "mine")
}

func TestWriteClaudeSettingsKeepsTheMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no POSIX modes")
	}
	for _, perm := range []os.FileMode{0o600, 0o664} {
		t.Run(fmt.Sprintf("%04o", perm), func(t *testing.T) {
			root := t.TempDir()
			writeTestFile(t, claudeSettingsFile(root), `{"model":"mine"}`, perm)
			if err := os.Chmod(claudeSettingsFile(root), perm); err != nil {
				t.Fatal(err)
			}
			if err := WriteClaudeSettingsWithOptions(root, nil, autoConfirm); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(claudeSettingsFile(root))
			if err != nil || info.Mode().Perm() != perm {
				t.Fatalf("mode = %v, err = %v; want %v", info.Mode().Perm(), err, perm)
			}
		})
	}
}

func TestWriteClaudeSettingsWritesTheLinkedFileItRead(t *testing.T) {
	t.Run("chained links", func(t *testing.T) {
		root, shared := t.TempDir(), t.TempDir()
		final, middle := filepath.Join(shared, "prefs.json"), filepath.Join(shared, "middle.json")
		writeTestFile(t, final, `{"model":"shared"}`, 0o644)
		symlinkTestFile(t, "prefs.json", middle)
		symlinkTestFile(t, middle, claudeSettingsFile(root))

		if err := WriteClaudeSettingsWithOptions(root, nil, autoConfirm); err != nil {
			t.Fatal(err)
		}

		assertLink(t, claudeSettingsFile(root), middle)
		assertLink(t, middle, "prefs.json")
		assertMergedModel(t, final, "shared")
	})
	t.Run("parent of a linked directory", func(t *testing.T) {
		// GIVEN jump leading to another directory's child: jump/../prefs.json is
		// that directory's file, not the one beside jump
		root, shared := t.TempDir(), t.TempDir()
		writeTestFile(t, filepath.Join(shared, "prefs.json"), `{"model":"shared"}`, 0o644)
		if err := os.Mkdir(filepath.Join(shared, "child"), 0o755); err != nil {
			t.Fatal(err)
		}
		symlinkTestFile(t, filepath.Join(shared, "child"), filepath.Join(root, ".claude", "jump"))
		sentinel := filepath.Join(root, ".claude", "prefs.json")
		writeTestFile(t, sentinel, `{"model":"local"}`, 0o644)
		target := "jump" + string(filepath.Separator) + ".." + string(filepath.Separator) + "prefs.json"
		symlinkTestFile(t, target, claudeSettingsFile(root))

		if err := WriteClaudeSettingsWithOptions(root, nil, autoConfirm); err != nil {
			t.Fatal(err)
		}

		assertLink(t, claudeSettingsFile(root), target)
		assertMergedModel(t, filepath.Join(shared, "prefs.json"), "shared")
		if got := readTestFile(t, sentinel); got != `{"model":"local"}` {
			t.Fatalf("unrelated file changed: %s", got)
		}
	})
}

func TestWriteClaudeSettingsRefusesSettingsItCannotRead(t *testing.T) {
	cases := map[string]func(t *testing.T, root, shared string){
		"malformed": func(t *testing.T, root, _ string) {
			writeTestFile(t, claudeSettingsFile(root), `{"permissions": {`, 0o644)
		},
		"not an object": func(t *testing.T, root, _ string) {
			writeTestFile(t, claudeSettingsFile(root), `["x"]`, 0o644)
		},
		"null": func(t *testing.T, root, _ string) {
			writeTestFile(t, claudeSettingsFile(root), "null\n", 0o644)
		},
		"directory": func(t *testing.T, root, _ string) {
			writeTestFile(t, filepath.Join(claudeSettingsFile(root), "child"), "x", 0o644)
		},
		"dangling link": func(t *testing.T, root, shared string) {
			symlinkTestFile(t, filepath.Join(shared, "missing", "prefs.json"), claudeSettingsFile(root))
		},
		"dangling link in an existing directory": func(t *testing.T, root, shared string) {
			symlinkTestFile(t, filepath.Join(shared, "prefs.json"), claudeSettingsFile(root))
		},
		"dangling through a linked directory, beside a file of that name": func(t *testing.T, root, shared string) {
			if err := os.Mkdir(filepath.Join(shared, "child"), 0o755); err != nil {
				t.Fatal(err)
			}
			symlinkTestFile(t, filepath.Join(shared, "child"), filepath.Join(root, ".claude", "jump"))
			writeTestFile(t, filepath.Join(root, ".claude", "prefs.json"), `{"model":"local"}`, 0o644)
			symlinkTestFile(t, "jump/../prefs.json", claudeSettingsFile(root))
		},
		"write-only": func(t *testing.T, root, _ string) {
			if runtime.GOOS == "windows" || os.Geteuid() == 0 {
				t.Skip("needs a non-root POSIX user")
			}
			writeTestFile(t, claudeSettingsFile(root), `{"model":"mine"}`, 0o200)
		},
	}
	for name, arrange := range cases {
		t.Run(name, func(t *testing.T) {
			// GIVEN settings init cannot merge into
			root, shared := t.TempDir(), t.TempDir()
			arrange(t, root, shared)
			beforeRoot, beforeShared := treeSnapshot(t, root), treeSnapshot(t, shared)
			size := func() int64 {
				info, err := os.Lstat(claudeSettingsFile(root))
				if err != nil {
					t.Fatal(err)
				}
				return info.Size()
			}
			beforeSize := size()

			// WHEN writing the settings
			err := WriteClaudeSettingsWithOptions(root, nil, autoConfirm)

			// THEN it fails naming the file, and nothing changed
			if err == nil || !strings.Contains(err.Error(), claudeSettingsFile(root)) {
				t.Errorf("err = %v, want an error naming %s", err, claudeSettingsFile(root))
			}
			assertSnapshotUnchanged(t, root, beforeRoot)
			assertSnapshotUnchanged(t, shared, beforeShared)
			if got := size(); got != beforeSize {
				t.Errorf("settings size = %d, want %d", got, beforeSize)
			}
		})
	}
}

func TestWriteClaudeSettingsMergesIntoAnEmptyObject(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, claudeSettingsFile(root), "{}", 0o644)
	if err := WriteClaudeSettingsWithOptions(root, nil, autoConfirm); err != nil {
		t.Fatal(err)
	}
	report, err := PlanHookRefresh(root)
	if err != nil || !report.Installed || len(report.Refreshed)+len(report.Skipped) != 0 {
		t.Fatalf("report = %+v, err = %v; want a current installation", report, err)
	}
}

func TestWriteClaudeSettingsInstallsHooksBeforeRegisteringThem(t *testing.T) {
	// GIVEN a hooks path no script can be written under
	root := t.TempDir()
	old := `{"model":"mine"}`
	writeTestFile(t, claudeSettingsFile(root), old, 0o644)
	writeTestFile(t, claudeHooksDir(root), "a file, not a directory", 0o644)

	// WHEN installing
	err := WriteClaudeSettingsWithOptions(root, nil, autoConfirm)

	// THEN it fails without registering scripts that are not there
	if err == nil {
		t.Error("want an error")
	}
	if got := readTestFile(t, claudeSettingsFile(root)); got != old {
		t.Fatal("settings register hooks that could not be written")
	}
}

func TestInitBacksUpADifferingHookScript(t *testing.T) {
	for provider, target := range hookInstalls {
		t.Run(provider, func(t *testing.T) {
			// GIVEN the user's own script under one of our names, and an earlier backup
			root := t.TempDir()
			script := filepath.Join(target.hooksDir(root), "git-guard.sh")
			writeTestFile(t, script, userScript, 0o644)
			writeTestFile(t, script+".bak", "earlier backup", 0o644)

			// WHEN init installs the hooks
			output := stdoutOf(t, func() {
				if err := target.install(root); err != nil {
					t.Error(err)
				}
			})

			// THEN ours is installed, and theirs is kept under a free name init prints
			if got := readTestFile(t, script); got != string(renderEmbeddedAsset(gitGuardHookContent)) {
				t.Error("this release's script is not installed")
			}
			assertExecutableScript(t, script)
			if got := readTestFile(t, script+".bak"); got != "earlier backup" {
				t.Error("the earlier backup was overwritten")
			}
			backup := script + ".bak.1"
			info, err := os.Lstat(backup)
			if err != nil {
				t.Fatalf("no backup of the user's script: %v", err)
			}
			if got := readTestFile(t, backup); got != userScript {
				t.Errorf("backup = %q, want the user's script", got)
			}
			if runtime.GOOS != "windows" && info.Mode().Perm()&^0o644 != 0 {
				t.Errorf("backup mode = %v, wider than its source", info.Mode().Perm())
			}
			if !strings.Contains(output, backup) {
				t.Errorf("output does not say where the backup is: %q", output)
			}
		})
		t.Run(provider+" already registered", func(t *testing.T) {
			// GIVEN an installed set, one script edited since
			root := t.TempDir()
			if err := target.install(root); err != nil {
				t.Fatal(err)
			}
			script := filepath.Join(target.hooksDir(root), "git-guard.sh")
			writeTestFile(t, script, userScript, 0o755)

			// WHEN init runs again, twice
			for range 2 {
				if err := target.install(root); err != nil {
					t.Fatal(err)
				}
			}

			// THEN the edit is kept once, and identical scripts have no backup
			backups, err := filepath.Glob(filepath.Join(target.hooksDir(root), "*.bak*"))
			if err != nil || len(backups) != 1 || backups[0] != script+".bak" {
				t.Fatalf("backups = %v, err = %v; want only %s", backups, err, script+".bak")
			}
			if got := readTestFile(t, backups[0]); got != userScript {
				t.Errorf("backup = %q, want the edited script", got)
			}
		})
	}
}

func TestInitRefusesAStaleLinkedHookScript(t *testing.T) {
	links := map[string]func(t *testing.T, hooksDir, shared string){
		"script": func(t *testing.T, hooksDir, shared string) {
			writeTestFile(t, filepath.Join(shared, "guard.sh"), userScript, 0o755)
			symlinkTestFile(t, filepath.Join(shared, "guard.sh"), filepath.Join(hooksDir, "git-guard.sh"))
		},
		"directory": func(t *testing.T, hooksDir, shared string) {
			writeTestFile(t, filepath.Join(shared, "git-guard.sh"), userScript, 0o755)
			symlinkTestFile(t, shared, hooksDir)
		},
		"dangling": func(t *testing.T, hooksDir, shared string) {
			symlinkTestFile(t, filepath.Join(shared, "missing.sh"), filepath.Join(hooksDir, "git-guard.sh"))
		},
	}
	for provider, target := range hookInstalls {
		for link, arrange := range links {
			for _, configured := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s %s configured=%v", provider, link, configured), func(t *testing.T) {
					// GIVEN a hook script of ours linked to something else
					root, shared := t.TempDir(), t.TempDir()
					arrange(t, target.hooksDir(root), shared)
					if configured {
						for _, config := range target.configs(root) {
							content := `{"mine":true}`
							if strings.HasSuffix(config, ".toml") {
								content = "mine = true\n"
							}
							writeTestFile(t, config, content, 0o644)
						}
					}
					beforeRoot, beforeShared := treeSnapshot(t, root), treeSnapshot(t, shared)

					// WHEN init installs the hooks
					err := target.install(root)

					// THEN it refuses, naming the script, before writing or registering anything
					script := filepath.Join(target.hooksDir(root), "git-guard.sh")
					if err == nil || !strings.Contains(err.Error(), script) {
						t.Errorf("err = %v, want an error naming %s", err, script)
					}
					assertSnapshotUnchanged(t, root, beforeRoot)
					assertSnapshotUnchanged(t, shared, beforeShared)
				})
			}
		}
	}
}

func TestInitAcceptsALinkToACurrentHookScript(t *testing.T) {
	for provider, target := range hookInstalls {
		t.Run(provider, func(t *testing.T) {
			// GIVEN a script linked to a copy that already holds this release's
			root, shared := t.TempDir(), t.TempDir()
			copyPath := filepath.Join(shared, "guard.sh")
			writeTestFile(t, copyPath, string(renderEmbeddedAsset(gitGuardHookContent)), 0o755)
			script := filepath.Join(target.hooksDir(root), "git-guard.sh")
			symlinkTestFile(t, copyPath, script)

			// WHEN init installs the hooks
			if err := target.install(root); err != nil {
				t.Fatal(err)
			}

			// THEN the link stays and the hooks are registered
			assertLink(t, script, copyPath)
			report, err := PlanHookRefresh(root)
			if err != nil || !report.Installed || len(report.Refreshed)+len(report.Skipped) != 0 {
				t.Fatalf("report = %+v, err = %v; want a current installation", report, err)
			}
		})
	}
}

func TestInitBacksUpADifferingTemplate(t *testing.T) {
	templates := map[string]struct {
		write func(root string) error
		want  []byte
	}{
		".claudeignore": {
			func(root string) error {
				return WriteClaudeIgnoreWithOptions(root, emptyInput(), autoConfirm)
			},
			renderEmbeddedAsset(claudeIgnoreContent),
		},
		".bash-policy.yaml": {
			func(root string) error {
				return WriteBashPolicyConfigWithOptions(root, emptyInput(), autoConfirm)
			},
			bashPolicyContent,
		},
	}
	for name, template := range templates {
		t.Run(name+" differs", func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, name)
			writeTestFile(t, path, "# mine\n", 0o644)
			writeTestFile(t, path+".bak", "earlier backup", 0o644)

			output := stdoutOf(t, func() {
				if err := template.write(root); err != nil {
					t.Error(err)
				}
			})

			if got := readTestFile(t, path); got != string(template.want) {
				t.Error("the template is not installed")
			}
			if got := readTestFile(t, path+".bak"); got != "earlier backup" {
				t.Error("the earlier backup was overwritten")
			}
			if content, err := os.ReadFile(path + ".bak.1"); err != nil || string(content) != "# mine\n" {
				t.Errorf("backup = %q, err = %v; want the user's file", content, err)
			}
			if !strings.Contains(output, path+".bak.1") {
				t.Errorf("output does not say where the backup is: %q", output)
			}
		})
		t.Run(name+" identical", func(t *testing.T) {
			root := t.TempDir()
			for range 2 {
				if err := template.write(root); err != nil {
					t.Fatal(err)
				}
			}
			if entries, err := os.ReadDir(root); err != nil || len(entries) != 1 {
				t.Fatalf("entries = %v, err = %v; want only %s", entries, err, name)
			}
		})
		t.Run(name+" linked", func(t *testing.T) {
			root, shared := t.TempDir(), t.TempDir()
			target := filepath.Join(shared, "ignore")
			writeTestFile(t, target, "# shared\n", 0o644)
			path := filepath.Join(root, name)
			symlinkTestFile(t, target, path)

			if err := template.write(root); err != nil {
				t.Fatal(err)
			}

			if got := readTestFile(t, target); got != "# shared\n" {
				t.Error("the file behind the link was overwritten")
			}
			assertLink(t, path+".bak", target)
			if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
				t.Fatalf("%s is not a regular file of its own: %v", path, err)
			}
			if got := readTestFile(t, path); got != string(template.want) {
				t.Error("the template is not installed")
			}
		})
	}
}
