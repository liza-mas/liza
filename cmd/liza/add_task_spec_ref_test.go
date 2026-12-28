package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/referencecontract"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// specRefSection is a heading filepath.Clean would rewrite: its "//" must
// survive the resolution of the path in front of it.
const specRefSection = "Input//Output"

const specRefPinnedContent = "# Feature\n\n## " + specRefSection + "\npinned rule\n"

type specRefProject struct {
	root, statePath, worktree string
}

// setupSpecRefProject commits specs/feature.md to integration and checks out a
// task worktree beside the main checkout.
func setupSpecRefProject(t *testing.T) specRefProject {
	t.Helper()
	root, statePath := setupMutationTestProject(t, nil)
	testhelpers.CreateSpecFile(t, root, "vision.md", "# Vision\n")
	testhelpers.CreateSpecFile(t, root, "feature.md", specRefPinnedContent)
	testhelpers.MustGit(t, root, "add", "specs")
	testhelpers.MustGit(t, root, "commit", "-m", "test: record specs")
	testhelpers.MustGit(t, root, "branch", "-f", "integration", "HEAD")
	worktree := filepath.Join(root, paths.WorktreesDirName, "task-9")
	testhelpers.MustGit(t, root, "worktree", "add", "--detach", worktree, "integration")
	return specRefProject{root: root, statePath: statePath, worktree: worktree}
}

// addWithSpec runs add-task from cwd with specRef given by --spec or by the
// spec_ref of a --file payload.
func (p specRefProject) addWithSpec(t *testing.T, input, cwd, id, specRef string) error {
	t.Helper()
	args := []string{"add-task", "--id", id, "--desc", "plan it", "--done", "planned", "--scope", "specs",
		"--role-pair", "code-planning-pair", "--agent-id", "orchestrator-1",
		"--state", p.statePath, "--log", paths.New(p.root).LogPath()}
	switch input {
	case "--spec":
		args = append(args, "--spec", specRef)
	case "--file":
		file := filepath.Join(t.TempDir(), "task.yaml")
		if err := os.WriteFile(file, []byte("spec_ref: '"+specRef+"'\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		args = append(args, "--file", file)
	default:
		t.Fatalf("unknown input %q", input)
	}
	return executeRootCommand(t, cwd, args...)
}

func TestAddTaskSpecRefReadsPinnedContentFromEveryInput(t *testing.T) {
	const want = "specs/feature.md#" + specRefSection
	for _, tc := range []struct {
		name, input string
		inWorktree  bool
		absolute    bool
	}{
		{name: "flag from root", input: "--spec"},
		{name: "file from root", input: "--file"},
		{name: "flag from worktree", input: "--spec", inWorktree: true},
		{name: "file from worktree", input: "--file", inWorktree: true},
		{name: "absolute flag", input: "--spec", absolute: true},
		{name: "absolute file ref", input: "--file", absolute: true},
		{name: "absolute worktree file ref", input: "--file", inWorktree: true, absolute: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := setupSpecRefProject(t)
			cwd, ref := p.root, want
			if tc.inWorktree {
				cwd = p.worktree
			}
			if tc.absolute {
				ref = filepath.ToSlash(cwd) + "/" + want
			}
			if err := p.addWithSpec(t, tc.input, cwd, "pinned", ref); err != nil {
				t.Fatalf("add-task: %v", err)
			}
			testhelpers.CreateSpecFile(t, p.root, "feature.md", "# Rewritten after creation\n")

			stored := mustFindTask(t, readState(t, p.statePath), "pinned").SpecRef
			if stored != want {
				t.Errorf("stored spec_ref = %q, want %q", stored, want)
			}
			content, err := git.New(p.root).ReadBlob("integration", paths.SplitRefFile(stored))
			if err != nil {
				t.Fatalf("pinned lookup of stored ref: %v", err)
			}
			section, err := referencecontract.ExtractSection(content, paths.SplitRefFragment(stored))
			if err != nil || !strings.Contains(section, "pinned rule") {
				t.Fatalf("pinned section = %q, err = %v; want the committed rule", section, err)
			}
		})
	}
}

func TestAddTaskRefusesSpecRefOutsideRepository(t *testing.T) {
	p := setupSpecRefProject(t)
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Every target exists, so only its location can refuse it.
	foreign := filepath.Join(outside, paths.WorktreesDirName, "task-9")
	for _, dir := range []string{outside, foreign} {
		testhelpers.CreateSpecFile(t, dir, "feature.md", specRefPinnedContent)
	}
	// In the worktree "linked" is a real directory; in the project, where the
	// ref is read, the same path leads outside.
	worktreeLinked := filepath.Join(p.worktree, "linked")
	if err := os.Mkdir(worktreeLinked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktreeLinked, "feature.md"), []byte(specRefPinnedContent), 0o644); err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(p.root, outside)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(p.statePath)
	if err != nil {
		t.Fatal(err)
	}
	refs := map[string]string{
		"absolute":                 filepath.Join(outside, "specs", "feature.md"),
		"traversal":                filepath.Join(relative, "specs", "feature.md"),
		"other project's worktree": filepath.Join(foreign, "specs", "feature.md"),
	}
	if err := os.Symlink(filepath.Join(outside, "specs"), filepath.Join(p.root, "linked")); err != nil {
		t.Logf("linked cases not run, symlinks unavailable: %v", err)
	} else {
		refs["linked directory"] = "linked/feature.md"
		refs["linked once out of a worktree"] = paths.WorktreesDirName + "/task-9/linked/feature.md"
	}
	if runtime.GOOS != "windows" {
		// Another platform's absolute path, with a local file of that name.
		drive := filepath.Join(p.root, "C:")
		if err := os.Mkdir(drive, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(drive, "feature.md"), []byte(specRefPinnedContent), 0o644); err != nil {
			t.Fatal(err)
		}
		refs["drive path"] = "C:/feature.md"
	}
	for name, ref := range refs {
		for _, input := range []string{"--spec", "--file"} {
			t.Run(name+" "+input, func(t *testing.T) {
				err := p.addWithSpec(t, input, p.root, "escaping", filepath.ToSlash(ref))
				if err == nil || !strings.Contains(err.Error(), "outside repository") || !strings.Contains(err.Error(), "spec_ref") {
					t.Errorf("err = %v, want a spec_ref refusal naming the location", err)
				}
				after, readErr := os.ReadFile(p.statePath)
				if readErr != nil {
					t.Fatal(readErr)
				}
				if string(after) != string(before) {
					t.Error("refused add-task changed state")
					if err := os.WriteFile(p.statePath, before, 0o644); err != nil {
						t.Fatal(err)
					}
				}
			})
		}
	}
}

// INVARIANTS §3.1 admits a spec on disk or on integration: a file still to be
// committed is stored in the form its later pinned lookup needs, and a file in
// neither place is refused.
func TestAddTaskSpecRefAbsentAtPinnedRevision(t *testing.T) {
	for _, input := range []string{"--spec", "--file"} {
		t.Run(input, func(t *testing.T) {
			p := setupSpecRefProject(t)
			testhelpers.CreateSpecFile(t, p.root, "draft.md", "# Draft\n")

			if err := p.addWithSpec(t, input, p.root, "nowhere", "specs/nowhere.md"); err == nil || !strings.Contains(err.Error(), "spec_ref file not found: specs/nowhere.md") {
				t.Errorf("absent everywhere: err = %v, want a not-found refusal naming the repository-relative path", err)
			}
			if readState(t, p.statePath).FindTask("nowhere") != nil {
				t.Error("refused task was stored")
			}

			if err := p.addWithSpec(t, input, p.root, "draft", "specs/draft.md"); err != nil {
				t.Fatalf("spec on disk only: %v", err)
			}
			stored := mustFindTask(t, readState(t, p.statePath), "draft").SpecRef
			if stored != "specs/draft.md" {
				t.Errorf("stored spec_ref = %q, want specs/draft.md", stored)
			}
			if _, present, err := git.New(p.root).TreePathMode("integration", stored); err != nil || present {
				t.Errorf("pinned lookup: present = %v, err = %v; want a clean absence", present, err)
			}
		})
	}
}
