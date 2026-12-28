package pairingindex

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/scipsearch"
	"github.com/liza-mas/liza/internal/semble"
	"github.com/liza-mas/liza/internal/testhelpers"
)

func TestResolveEffectiveHooksDirDefault(t *testing.T) {
	repo := initGitRepo(t)

	got, err := ResolveEffectiveHooksDir(repo)
	if err != nil {
		t.Fatalf("ResolveEffectiveHooksDir() error = %v", err)
	}

	want := filepath.Join(repo, ".git", "hooks")
	if got != want {
		t.Fatalf("ResolveEffectiveHooksDir() = %q, want %q", got, want)
	}
}

func TestInstallLifecycleHooksDefaultHooks(t *testing.T) {
	repo := initGitRepo(t)

	result, err := InstallLifecycleHooks(InstallHooksOptions{RepoRoot: repo})
	if err != nil {
		t.Fatalf("InstallLifecycleHooks() error = %v", err)
	}

	wantHooksDir := filepath.Join(repo, ".git", "hooks")
	if result.HooksDir != wantHooksDir {
		t.Fatalf("HooksDir = %q, want %q", result.HooksDir, wantHooksDir)
	}
	assertHookActions(t, result, HookActionInstalled)

	for _, hook := range DefaultLifecycleHooks() {
		hookPath := filepath.Join(wantHooksDir, hook)
		if _, err := os.Stat(hookPath); err != nil {
			t.Fatalf("%s missing: %v", hookPath, err)
		}
		testhelpers.AssertExecutableScript(t, hookPath)
		content := assertManagedHookWiring(t, wantHooksDir, hook)
		if !strings.Contains(content, ManagedHookMarker) {
			t.Fatalf("%s missing managed marker in:\n%s", hook, content)
		}
		if !strings.Contains(content, brand.BinaryName+"-index.sh") {
			t.Fatalf("%s does not invoke liza-index.sh in:\n%s", hook, content)
		}
		if strings.Contains(content, brand.BinaryName+"-index.sh ai") {
			t.Fatalf("%s lifecycle wrapper must not request AI summary in:\n%s", hook, content)
		}
	}
}

func TestInstallLifecycleHooksRespectsRelativeCoreHooksPath(t *testing.T) {
	repo := initGitRepo(t)
	runGit(t, repo, "config", "core.hooksPath", ".githooks")

	result, err := InstallLifecycleHooks(InstallHooksOptions{RepoRoot: repo})
	if err != nil {
		t.Fatalf("InstallLifecycleHooks() error = %v", err)
	}

	want := filepath.Join(repo, ".githooks")
	if result.HooksDir != want {
		t.Fatalf("HooksDir = %q, want %q", result.HooksDir, want)
	}
	for _, hook := range DefaultLifecycleHooks() {
		if _, err := os.Stat(filepath.Join(want, hook)); err != nil {
			t.Fatalf("relative hooksPath hook %s missing: %v", hook, err)
		}
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "hooks", "post-commit")); err == nil {
		t.Fatal("post-commit was installed into inert default .git/hooks")
	} else if !os.IsNotExist(err) {
		t.Fatalf("inspect default hook path: %v", err)
	}
}

func TestInstallLifecycleHooksRespectsAbsoluteCoreHooksPath(t *testing.T) {
	repo := initGitRepo(t)
	hooksDir := filepath.Join(t.TempDir(), "hooks")
	runGit(t, repo, "config", "core.hooksPath", hooksDir)

	result, err := InstallLifecycleHooks(InstallHooksOptions{RepoRoot: repo})
	if err != nil {
		t.Fatalf("InstallLifecycleHooks() error = %v", err)
	}

	if result.HooksDir != hooksDir {
		t.Fatalf("HooksDir = %q, want %q", result.HooksDir, hooksDir)
	}
	for _, hook := range DefaultLifecycleHooks() {
		if _, err := os.Stat(filepath.Join(hooksDir, hook)); err != nil {
			t.Fatalf("absolute hooksPath hook %s missing: %v", hook, err)
		}
	}
}

func TestInstallLifecycleHooksIsIdempotentForManagedHooks(t *testing.T) {
	repo := initGitRepo(t)

	first, err := InstallLifecycleHooks(InstallHooksOptions{RepoRoot: repo})
	if err != nil {
		t.Fatalf("first InstallLifecycleHooks() error = %v", err)
	}
	second, err := InstallLifecycleHooks(InstallHooksOptions{RepoRoot: repo})
	if err != nil {
		t.Fatalf("second InstallLifecycleHooks() error = %v", err)
	}

	assertHookActions(t, first, HookActionInstalled)
	assertHookActions(t, second, HookActionVerified)
	for _, hook := range DefaultLifecycleHooks() {
		assertManagedHookWiring(t, first.HooksDir, hook)
	}
}

func TestInstallLifecycleHooksRefreshesStaleManagedHook(t *testing.T) {
	repo := initGitRepo(t)
	hooksDir := filepath.Join(repo, ".git", "hooks")
	hookPath := filepath.Join(hooksDir, "post-merge")
	staleContent := ManagedHookMarker + "\n# stale wrapper from an older release\n"
	if err := os.WriteFile(hookPath, []byte(staleContent), 0644); err != nil {
		t.Fatalf("write stale managed hook: %v", err)
	}

	result, err := InstallLifecycleHooks(InstallHooksOptions{RepoRoot: repo})
	if err != nil {
		t.Fatalf("InstallLifecycleHooks() error = %v", err)
	}

	index := slices.IndexFunc(result.Hooks, func(got HookInstallResult) bool {
		return got.Hook == "post-merge"
	})
	if index == -1 {
		t.Fatalf("missing post-merge result: %#v", result.Hooks)
	}
	if result.Hooks[index].Action != HookActionUpdated {
		t.Fatalf("post-merge action = %q, want %q", result.Hooks[index].Action, HookActionUpdated)
	}
	assertManagedHookWiring(t, hooksDir, "post-merge")
	if _, err := os.Stat(hookPath); err != nil {
		t.Fatalf("stat refreshed hook: %v", err)
	}
	testhelpers.AssertExecutableScript(t, hookPath)
}

func TestInstallLifecycleHooksRefreshPreservesUnrelatedStagingFile(t *testing.T) {
	repo := initGitRepo(t)
	hooksDir := filepath.Join(repo, ".git", "hooks")
	hookPath := filepath.Join(hooksDir, "post-merge")
	staleContent := ManagedHookMarker + "\n# stale wrapper from an older Liza release\n"
	if err := os.WriteFile(hookPath, []byte(staleContent), 0644); err != nil {
		t.Fatalf("write stale managed hook: %v", err)
	}

	unrelatedStaged := hookPath + ".tmp"
	unrelatedContent := "not managed by liza\n"
	if err := os.WriteFile(unrelatedStaged, []byte(unrelatedContent), 0644); err != nil {
		t.Fatalf("write unrelated %s: %v", unrelatedStaged, err)
	}

	result, err := InstallLifecycleHooks(InstallHooksOptions{RepoRoot: repo})
	if err != nil {
		t.Fatalf("InstallLifecycleHooks() error = %v", err)
	}

	index := slices.IndexFunc(result.Hooks, func(got HookInstallResult) bool {
		return got.Hook == "post-merge"
	})
	if index == -1 {
		t.Fatalf("missing post-merge result: %#v", result.Hooks)
	}
	if result.Hooks[index].Action != HookActionUpdated {
		t.Fatalf("post-merge action = %q, want %q", result.Hooks[index].Action, HookActionUpdated)
	}
	got := readFile(t, unrelatedStaged)
	if got != unrelatedContent {
		t.Fatalf("unrelated staging file %s was modified: got %q, want %q", unrelatedStaged, got, unrelatedContent)
	}
}

func TestManagedHookDispatcherInvokesLocalIndexScriptWithoutLifecycleArguments(t *testing.T) {
	repo := initGitRepo(t)
	coordinatorLog := filepath.Join(t.TempDir(), "coordinator.log")
	useFakeCoordinator(t)
	result, err := InstallLifecycleHooks(InstallHooksOptions{
		RepoRoot: repo,
		Hooks:    []string{"post-rewrite"},
	})
	if err != nil {
		t.Fatalf("InstallLifecycleHooks() error = %v", err)
	}
	logPath := filepath.Join(t.TempDir(), "args.log")
	scriptPath := filepath.Join(result.HooksDir, brand.BinaryName+"-index.sh")
	script := "#!/bin/sh\nprintf 'args:%s\\n' \"$*\" > \"$LIZA_TEST_HOOK_LOG\"\n"
	if err := os.WriteFile(scriptPath, []byte(script), 0755); err != nil {
		t.Fatalf("write liza-index.sh fixture: %v", err)
	}

	cmd := scriptCommand(t, filepath.Join(result.HooksDir, "post-rewrite"), "rebase", "amend")
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "LIZA_TEST_HOOK_LOG="+logPath, "LIZA_TEST_COORDINATOR_LOG="+coordinatorLog)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("post-rewrite hook failed: %v\n%s", err, output)
	}

	// The hook goes through the coordinator, naming itself as the trigger.
	if got := readFile(t, coordinatorLog); got != RefreshCommandName+" --trigger post-rewrite\n" {
		t.Fatalf("coordinator args = %q, want %s --trigger post-rewrite", got, RefreshCommandName)
	}
	args := readFile(t, logPath)
	if args != "args:\n" {
		t.Fatalf("liza-index.sh args = %q, want no lifecycle arguments", args)
	}
	if strings.Contains(args, "ai") {
		t.Fatalf("automatic lifecycle wrapper must not request AI summary: %q", args)
	}
}

func TestManagedHookDispatcherPostCommitChangeFilter(t *testing.T) {
	cases := []struct {
		name            string
		before          []string
		changed         []string
		remove          string
		renameFrom      string
		renameTo        string
		root            bool
		unborn          bool
		merge           bool
		laterParentCode bool
		wrapper         bool
		sembleGate      string
		wantRun         bool
	}{
		{name: "empty", before: []string{"main.py"}},
		{name: "root empty", root: true},
		{name: "documentation", before: []string{"main.py"}, changed: []string{"README.md", "docs/guide.rst", "docs/guide.adoc", "docs/UPPER.MD", "docs/spaces in name.md"}},
		{name: "Semble documentation", changed: []string{"README.md"}, sembleGate: "1", wantRun: true},
		{name: "Semble padded mixed-case gate", changed: []string{"guide.md"}, sembleGate: " TrUe ", wantRun: true},
		{name: "Semble disabled documentation", changed: []string{"guide.md"}, sembleGate: "false"},
		{name: "code planning artifacts", before: []string{"main.py"}, changed: []string{"specs/plans/goal/task.md", "specs/plans/goal/task-output.json"}},
		{name: "epic planning artifacts", before: []string{"main.py"}, changed: []string{"specs/epics/goal/task.md", "specs/epics/goal/task-output.json"}},
		{name: "architecture planning artifacts", before: []string{"main.py"}, changed: []string{"specs/arch-plan/goal/task.md", "specs/arch-plan/goal/task-output.json"}},
		{name: "planning outputs without goal directory", changed: []string{"specs/plans/task-output.json", "specs/epics/task-output.json", "specs/arch-plan/task-output.json"}},
		{name: "nested uppercase planning output", changed: []string{"specs/plans/goal/nested/TASK-OUTPUT.JSON"}},
		{name: "root planning outputs", changed: []string{"specs/plans/task-output.json", "specs/epics/task-output.json", "specs/arch-plan/task-output.json"}, root: true},
		{name: "mixed planning and code", changed: []string{"specs/plans/goal/task-output.json", "main.py"}, wantRun: true},
		{name: "mixed planning and dependencies", changed: []string{"specs/epics/goal/task-output.json", "package.json"}, wantRun: true},
		{name: "other planning JSON", changed: []string{"specs/plans/goal/schema.json"}, wantRun: true},
		{name: "output JSON outside planning directories", changed: []string{"docs/task-output.json"}, wantRun: true},
		{name: "JSON dependencies", changed: []string{"package.json"}, wantRun: true},
		{name: "JSON build configuration", changed: []string{"tsconfig.json"}, wantRun: true},
		{name: "documentation wrapper", changed: []string{"README.md"}, wrapper: true},
		{name: "root documentation", changed: []string{"README.md"}, root: true},
		{name: "root code", changed: []string{"main.py"}, root: true, wantRun: true},
		{name: "mixed", changed: []string{"README.md", "main.py"}, wantRun: true},
		{name: "unknown language", changed: []string{"src/main.rs"}, wantRun: true},
		{name: "unknown extension", changed: []string{"project.custom"}, wantRun: true},
		{name: "dependencies", changed: []string{"go.mod"}, wantRun: true},
		{name: "text dependencies", changed: []string{"requirements.txt"}, wantRun: true},
		{name: "build", changed: []string{"Makefile"}, wantRun: true},
		{name: "index configuration", changed: []string{".stacklitrc.json"}, wantRun: true},
		{name: "index insights", changed: []string{"stacklit-insights.json"}, wantRun: true},
		{name: "documentation deletion", before: []string{"notes.md"}, remove: "notes.md"},
		{name: "code deletion", before: []string{"main.py"}, remove: "main.py", wantRun: true},
		{name: "documentation rename", before: []string{"notes.md"}, renameFrom: "notes.md", renameTo: "guide.rst"},
		{name: "code to documentation rename", before: []string{"main.py"}, renameFrom: "main.py", renameTo: "notes.md", wantRun: true},
		{name: "documentation to code rename", before: []string{"notes.md"}, renameFrom: "notes.md", renameTo: "main.py", wantRun: true},
		{name: "code merge", changed: []string{"main.py"}, merge: true, wantRun: true},
		{name: "documentation merge", changed: []string{"guide.md"}, merge: true},
		{name: "later parent code difference", changed: []string{"guide.md"}, merge: true, laterParentCode: true, wantRun: true},
		{name: "Git inspection failure", unborn: true, wantRun: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(semble.EnvEnableSemble, tc.sembleGate)
			repo := initGitRepo(t)
			runGit(t, repo, "config", "user.email", "test@example.invalid")
			runGit(t, repo, "config", "user.name", "Index Hook Test")
			for _, path := range tc.before {
				writeFile(t, filepath.Join(repo, path), "initial\n", 0644)
			}
			if !tc.root && !tc.unborn {
				runGit(t, repo, "add", ".")
				runGit(t, repo, "commit", "--allow-empty", "-m", "test: initial tree")
			}
			if tc.merge {
				runGit(t, repo, "checkout", "-b", "feature")
			}
			for _, path := range tc.changed {
				fullPath := filepath.Join(repo, path)
				if err := os.MkdirAll(filepath.Dir(fullPath), 0755); err != nil {
					t.Fatalf("create parent directory: %v", err)
				}
				writeFile(t, fullPath, "changed\n", 0644)
			}
			if tc.remove != "" {
				runGit(t, repo, "rm", tc.remove)
			}
			if tc.renameFrom != "" {
				runGit(t, repo, "mv", tc.renameFrom, tc.renameTo)
			}
			if !tc.unborn {
				runGit(t, repo, "add", ".")
				runGit(t, repo, "commit", "--allow-empty", "-m", "test: changed tree")
			}
			if tc.merge {
				runGit(t, repo, "checkout", "-b", "integration", "HEAD^")
				writeFile(t, filepath.Join(repo, "README.md"), "integration docs\n", 0644)
				if tc.laterParentCode {
					writeFile(t, filepath.Join(repo, "main.py"), "print(1)\n", 0644)
					runGit(t, repo, "add", "main.py")
				}
				commitPath(t, repo, "README.md", "test: integration documentation")
				runGit(t, repo, "merge", "--no-ff", "feature", "-m", "test: merge feature")
				if tc.laterParentCode {
					if got := runGitOutput(t, repo, "diff", "--name-only", "HEAD^1", "HEAD", "--", "main.py"); got != "" {
						t.Fatalf("first parent code difference = %q, want none", got)
					}
					if got := runGitOutput(t, repo, "diff", "--name-only", "HEAD^2", "HEAD", "--", "main.py"); got != "main.py" {
						t.Fatalf("second parent code difference = %q, want main.py", got)
					}
				}
			}

			useFakeCoordinator(t)
			result, err := InstallLifecycleHooks(InstallHooksOptions{RepoRoot: repo, Hooks: []string{"post-commit"}})
			if err != nil {
				t.Fatalf("InstallLifecycleHooks() error = %v", err)
			}
			hookPath := filepath.Join(result.HooksDir, "post-commit")
			if tc.wrapper {
				// Use a separate wrapper rather than overwrite a dispatcher symlink.
				hookPath = filepath.Join(result.HooksDir, "wrapper")
				writeFile(t, hookPath, managedHookContent("post-commit"), 0755)
			}
			writeFile(t, filepath.Join(result.HooksDir, scriptName()), "#!/bin/sh\nexit 0\n", 0755)
			logPath := filepath.Join(t.TempDir(), "coordinator.log")
			cmd := scriptCommand(t, hookPath)
			cmd.Dir = repo
			cmd.Env = append(os.Environ(), "LIZA_TEST_COORDINATOR_LOG="+filepath.ToSlash(logPath))
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("post-commit hook failed: %v\n%s", err, output)
			}
			if tc.wantRun {
				if got := readFile(t, logPath); got != RefreshCommandName+" --trigger post-commit\n" {
					t.Fatalf("coordinator arguments = %q", got)
				}
			} else if _, err := os.Stat(logPath); !os.IsNotExist(err) {
				t.Fatalf("coordinator ran for documentation-only or empty commit; stat error = %v", err)
			}
		})
	}
}

func TestManagedHookDispatcherSkipsPostCheckoutFileCheckout(t *testing.T) {
	repo := initGitRepo(t)
	result, err := InstallLifecycleHooks(InstallHooksOptions{
		RepoRoot: repo,
		Hooks:    []string{"post-checkout"},
	})
	if err != nil {
		t.Fatalf("InstallLifecycleHooks() error = %v", err)
	}
	logPath := filepath.Join(t.TempDir(), "args.log")
	scriptPath := filepath.Join(result.HooksDir, brand.BinaryName+"-index.sh")
	script := "#!/bin/sh\nprintf 'ran\\n' > \"$LIZA_TEST_HOOK_LOG\"\n"
	if err := os.WriteFile(scriptPath, []byte(script), 0755); err != nil {
		t.Fatalf("write liza-index.sh fixture: %v", err)
	}

	cmd := scriptCommand(t, filepath.Join(result.HooksDir, "post-checkout"), "old", "new", "0")
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "LIZA_TEST_HOOK_LOG="+logPath)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("post-checkout hook failed: %v\n%s", err, output)
	}
	if _, err := os.Stat(logPath); !os.IsNotExist(err) {
		t.Fatalf("liza-index.sh ran for file checkout; stat err=%v", err)
	}
}

func TestManagedHookWrapperPassesHookNameToDispatcherForPostCheckoutFileCheckout(t *testing.T) {
	repo := initGitRepo(t)
	hooksDir := filepath.Join(repo, ".git", "hooks")
	if err := os.MkdirAll(hooksDir, 0755); err != nil {
		t.Fatalf("create hooks dir: %v", err)
	}

	dispatcherPath := filepath.Join(hooksDir, hookDispatcherName())
	if err := os.WriteFile(dispatcherPath, []byte(managedHookDispatcherContent(filepath.ToSlash(laneDir(repo)), useFakeCoordinator(t))), 0755); err != nil {
		t.Fatalf("write dispatcher fixture: %v", err)
	}

	logPath := filepath.Join(t.TempDir(), "args.log")
	scriptPath := filepath.Join(hooksDir, scriptName())
	script := "#!/bin/sh\nprintf 'ran\\n' > \"$LIZA_TEST_HOOK_LOG\"\n"
	if err := os.WriteFile(scriptPath, []byte(script), 0755); err != nil {
		t.Fatalf("write liza-index.sh fixture: %v", err)
	}

	wrapper := managedHookContent("post-checkout")
	if !strings.Contains(wrapper, hookNameEnvVar+"="+shellQuote("post-checkout")) {
		t.Fatalf("wrapper does not pass %s to the dispatcher:\n%s", hookNameEnvVar, wrapper)
	}
	wrapperPath := filepath.Join(hooksDir, "post-checkout")
	if err := os.WriteFile(wrapperPath, []byte(wrapper), 0755); err != nil {
		t.Fatalf("write wrapper fixture: %v", err)
	}

	runWrapper := func(flag string) {
		t.Helper()
		cmd := scriptCommand(t, wrapperPath, "old", "new", flag)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "LIZA_TEST_HOOK_LOG="+filepath.ToSlash(logPath))
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("wrapper hook (flag=%s) failed: %v\n%s", flag, err, output)
		}
	}

	runWrapper("0")
	if _, err := os.Stat(logPath); !os.IsNotExist(err) {
		t.Fatalf("liza-index.sh ran through the wrapper for a file checkout; stat err=%v", err)
	}

	runWrapper("1")
	if _, err := os.Stat(logPath); err != nil {
		t.Fatalf("liza-index.sh did not run through the wrapper for a branch checkout: %v", err)
	}
}

func TestRenderIndexScriptUsesLegacyStacklitRefreshWithoutAutomaticAISummary(t *testing.T) {
	repo := initGitRepo(t)

	script, err := RenderIndexScript(repo)
	if err != nil {
		t.Fatalf("RenderIndexScript() error = %v", err)
	}

	if !strings.Contains(script, ManagedIndexScriptMarker) {
		t.Fatalf("script missing managed marker:\n%s", script)
	}
	if !strings.Contains(script, "stacklit diff -i stacklit.json") {
		t.Fatalf("script missing Stacklit diff short-circuit:\n%s", script)
	}
	if !strings.Contains(script, `stacklit generate-json -o "$staging_dir/stacklit.json" --parse-workers 3`) {
		t.Fatalf("script missing no-AI Stacklit generation command:\n%s", script)
	}
	if !strings.Contains(script, `stacklit init-insights -i stacklit.json -o "$staging_dir/stacklit-insights.json"`) {
		t.Fatalf("script missing Stacklit insights initialization command:\n%s", script)
	}
	if !strings.Contains(script, "stacklit ai-summary") {
		t.Fatalf("script missing manual AI-summary command:\n%s", script)
	}
	if strings.Contains(script, "--ai") {
		t.Fatalf("automatic Stacklit generation command includes AI flag:\n%s", script)
	}
}

func TestInstallActivationWritesScipCommandsWithoutStacklit(t *testing.T) {
	repo := initGitRepo(t)
	outputPath := filepath.Join(repo, "go.scip")

	result, err := InstallActivation(InstallActivationOptions{
		RepoRoot:  repo,
		Hooks:     []string{"post-commit"},
		ScipPlans: []scipsearch.LanguageAggregatePlan{goAggregatePlan(repo, outputPath)},
	})
	if err != nil {
		t.Fatalf("InstallActivation() error = %v", err)
	}

	script := readFile(t, result.Script.Path)
	if strings.Contains(script, "stacklit generate-json") {
		t.Fatalf("script contains Stacklit command despite Stacklit being disabled:\n%s", script)
	}
	for _, want := range []string{"scip-go index --module-root", repo, "--output", outputPath} {
		if !strings.Contains(script, want) {
			t.Fatalf("script missing %q:\n%s", want, script)
		}
	}
	hook := assertManagedHookWiring(t, result.HooksDir, "post-commit")
	if !strings.Contains(hook, ManagedHookMarker) || !strings.Contains(hook, brand.BinaryName+"-index.sh") {
		t.Fatalf("post-commit hook missing managed wrapper:\n%s", hook)
	}
	if got := runGitOutput(t, repo, "check-ignore", "go.scip"); got != "go.scip" {
		t.Fatalf("git check-ignore go.scip = %q, want private exclude", got)
	}
}

func TestInstallActivationOmitsFunctionalClustersWhenStacklitDisabled(t *testing.T) {
	repo := initGitRepo(t)
	outputPath := filepath.Join(repo, "go.scip")

	result, err := InstallActivation(InstallActivationOptions{
		RepoRoot:                 repo,
		Hooks:                    []string{"post-commit"},
		EnableFunctionalClusters: true,
		ScipPlans:                []scipsearch.LanguageAggregatePlan{goAggregatePlan(repo, outputPath)},
	})
	if err != nil {
		t.Fatalf("InstallActivation() error = %v", err)
	}

	script := readFile(t, result.Script.Path)
	if strings.Contains(script, "functional-clusters build") ||
		strings.Contains(script, "stacklit export-architecture") ||
		strings.Contains(script, "scip-search graph-export") {
		t.Fatalf("script contains Functional Clusters commands despite Stacklit being disabled:\n%s", script)
	}
}

func TestInstallIndexScriptWritesExecutableManagedScript(t *testing.T) {
	repo := initGitRepo(t)

	result, err := InstallIndexScript(InstallIndexScriptOptions{RepoRoot: repo})
	if err != nil {
		t.Fatalf("InstallIndexScript() error = %v", err)
	}

	wantPath := filepath.Join(repo, ".git", "hooks", brand.BinaryName+"-index.sh")
	if result.Path != wantPath {
		t.Fatalf("script path = %q, want %q", result.Path, wantPath)
	}
	if result.Action != HookActionInstalled {
		t.Fatalf("script action = %q, want %q", result.Action, HookActionInstalled)
	}
	if _, err := os.Stat(wantPath); err != nil {
		t.Fatalf("installed script missing: %v", err)
	}
	testhelpers.AssertExecutableScript(t, wantPath)
	if got := readFile(t, wantPath); !strings.Contains(got, ManagedIndexScriptMarker) {
		t.Fatalf("installed script missing managed marker:\n%s", got)
	}
}

func TestInstallIndexScriptUpdatesLegacyManagedScript(t *testing.T) {
	repo := initGitRepo(t)
	scriptPath := filepath.Join(repo, ".git", "hooks", "liza-index.sh")
	legacyScript := "#!/bin/sh\n" + legacyManagedIndexScriptMarker + "\necho stale\n"
	if err := os.WriteFile(scriptPath, []byte(legacyScript), 0644); err != nil {
		t.Fatalf("write legacy managed script: %v", err)
	}

	result, err := InstallIndexScript(InstallIndexScriptOptions{RepoRoot: repo})
	if err != nil {
		t.Fatalf("InstallIndexScript() error = %v", err)
	}
	if result.Action != HookActionUpdated {
		t.Fatalf("script action = %q, want %q", result.Action, HookActionUpdated)
	}
	updated := readFile(t, scriptPath)
	if !strings.Contains(updated, ManagedIndexScriptMarker) {
		t.Fatalf("updated script missing new managed marker:\n%s", updated)
	}
	if strings.Contains(updated, legacyManagedIndexScriptMarker) {
		t.Fatalf("updated script retained legacy marker:\n%s", updated)
	}
	if _, err := os.Stat(scriptPath); err != nil {
		t.Fatalf("updated script missing: %v", err)
	}
	testhelpers.AssertExecutableScript(t, scriptPath)
}

func TestInstalledIndexScriptRefreshesStacklitJSONWithoutAIByDefault(t *testing.T) {
	repo := initGitRepo(t)
	result, err := InstallIndexScript(InstallIndexScriptOptions{RepoRoot: repo})
	if err != nil {
		t.Fatalf("InstallIndexScript() error = %v", err)
	}
	logPath := filepath.Join(t.TempDir(), "stacklit.log")
	pathDir := writeFakeStacklit(t)

	cmd := scriptCommand(t, result.Path)
	cmd.Env = append(os.Environ(),
		"PATH="+pathDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"LIZA_TEST_STACKLIT_LOG="+logPath,
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("liza-index.sh failed: %v\n%s", err, output)
	}

	if got := testhelpers.NormalizeIndexStagingPaths(readFile(t, logPath)); got != noAIStacklitCalls {
		t.Fatalf("stacklit calls = %q, want no-AI generate-json only", got)
	}
	if got := readFile(t, filepath.Join(repo, "stacklit.json")); got != "generated index\n" {
		t.Fatalf("stacklit.json = %q, want generated index", got)
	}
	assertStagingCleanedUp(t, repo)
	if got := runGitOutput(t, repo, "status", "--porcelain"); got != "" {
		t.Fatalf("git status --porcelain = %q, want clean generated Stacklit artifact", got)
	}
	if got := runGitOutput(t, repo, "check-ignore", "stacklit.json"); got != "stacklit.json" {
		t.Fatalf("git check-ignore stacklit.json = %q, want private exclude", got)
	}
}

func TestInstallIndexScriptAllowsTrackedStacklitJSON(t *testing.T) {
	repo := initGitRepo(t)
	writeFile(t, filepath.Join(repo, "stacklit.json"), "tracked index\n", 0644)
	commitPath(t, repo, "stacklit.json", "Add tracked Stacklit index")

	result, err := InstallIndexScript(InstallIndexScriptOptions{RepoRoot: repo})
	if err != nil {
		t.Fatalf("InstallIndexScript() error = %v", err)
	}
	runInstalledIndexScript(t, result.Path)

	status := runGitOutput(t, repo, "status", "--porcelain")
	if strings.Contains(status, "?? stacklit.json") {
		t.Fatalf("git status --porcelain = %q, want tracked Stacklit index, not accidental untracked file", status)
	}
	if got := readFile(t, filepath.Join(repo, "stacklit.json")); got != "generated index\n" {
		t.Fatalf("stacklit.json = %q, want generated index", got)
	}
}

func TestInstallIndexScriptAllowsIgnoredStacklitJSON(t *testing.T) {
	repo := initGitRepo(t)
	writeFile(t, filepath.Join(repo, ".gitignore"), "stacklit.json\n", 0644)
	commitPath(t, repo, ".gitignore", "Ignore Stacklit index")

	result, err := InstallIndexScript(InstallIndexScriptOptions{RepoRoot: repo})
	if err != nil {
		t.Fatalf("InstallIndexScript() error = %v", err)
	}
	runInstalledIndexScript(t, result.Path)

	if got := runGitOutput(t, repo, "status", "--porcelain"); got != "" {
		t.Fatalf("git status --porcelain = %q, want ignored generated Stacklit artifact", got)
	}
}

func TestInstallIndexScriptAllowsPrivatelyExcludedStacklitJSON(t *testing.T) {
	repo := initGitRepo(t)
	writeFile(t, filepath.Join(repo, ".git", "info", "exclude"), "stacklit.json\n", 0644)

	result, err := InstallIndexScript(InstallIndexScriptOptions{RepoRoot: repo})
	if err != nil {
		t.Fatalf("InstallIndexScript() error = %v", err)
	}
	runInstalledIndexScript(t, result.Path)

	if got := runGitOutput(t, repo, "status", "--porcelain"); got != "" {
		t.Fatalf("git status --porcelain = %q, want privately excluded generated Stacklit artifact", got)
	}
}

func TestInstallIndexScriptRejectsUnsafeUntrackedStacklitJSON(t *testing.T) {
	repo := initGitRepo(t)
	writeFile(t, filepath.Join(repo, "stacklit.json"), "unsafe untracked index\n", 0644)

	_, err := InstallIndexScript(InstallIndexScriptOptions{RepoRoot: repo})
	if err == nil {
		t.Fatal("InstallIndexScript() error = nil, want unsafe stacklit.json diagnostic")
	}
	if !strings.Contains(err.Error(), "stacklit.json is untracked") {
		t.Fatalf("error = %v, want unsafe untracked stacklit.json diagnostic", err)
	}
	if _, statErr := os.Stat(filepath.Join(repo, ".git", "hooks", brand.BinaryName+"-index.sh")); statErr == nil {
		t.Fatal(brand.BinaryName + "-index.sh installed despite unsafe untracked stacklit.json")
	} else if !os.IsNotExist(statErr) {
		t.Fatalf("inspect liza-index.sh: %v", statErr)
	}
}

func TestInstalledIndexScriptManualAIArgumentRunsAISummary(t *testing.T) {
	repo := initGitRepo(t)
	result, err := InstallIndexScript(InstallIndexScriptOptions{RepoRoot: repo})
	if err != nil {
		t.Fatalf("InstallIndexScript() error = %v", err)
	}
	logPath := filepath.Join(t.TempDir(), "stacklit.log")
	pathDir := writeFakeStacklit(t)

	cmd := scriptCommand(t, result.Path, "ai")
	cmd.Env = append(os.Environ(),
		"PATH="+pathDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"LIZA_TEST_STACKLIT_LOG="+logPath,
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("liza-index.sh ai failed: %v\n%s", err, output)
	}

	want := "generate-json -o $STAGING/stacklit.json --parse-workers 3\ninit-insights -i stacklit.json -o $STAGING/stacklit-insights.json\nai-summary -o $STAGING/stacklit-insights.json\ngenerate-json -o $STAGING/stacklit.json --parse-workers 3\n"
	if got := testhelpers.NormalizeIndexStagingPaths(readFile(t, logPath)); got != want {
		t.Fatalf("stacklit calls = %q, want %q", got, want)
	}
	if got := readFile(t, filepath.Join(repo, "stacklit-insights.json")); got != "generated insights\nai summary\n" {
		t.Fatalf("stacklit-insights.json = %q, want init-insights then AI summary content", got)
	}
}

func TestInstalledIndexScriptPreservesCuratedInsights(t *testing.T) {
	repo := initGitRepo(t)
	writeFile(t, filepath.Join(repo, "stacklit-insights.json"), "curated entry\n", 0644)
	commitPath(t, repo, "stacklit-insights.json", "Add curated insights")
	result, err := InstallIndexScript(InstallIndexScriptOptions{RepoRoot: repo})
	if err != nil {
		t.Fatalf("InstallIndexScript() error = %v", err)
	}

	runInstalledIndexScript(t, result.Path)

	// init-insights updates the file named by -o in place, so the staged copy
	// must start from the published one or a successful run drops curation.
	if got := readFile(t, filepath.Join(repo, "stacklit-insights.json")); got != "curated entry\ngenerated insights\n" {
		t.Fatalf("stacklit-insights.json = %q, want curated entry preserved", got)
	}
}

func TestInstalledIndexScriptFailedStacklitGenerationKeepsPublishedIndex(t *testing.T) {
	repo := initGitRepo(t)
	writeFile(t, filepath.Join(repo, "stacklit.json"), "tracked index\n", 0644)
	commitPath(t, repo, "stacklit.json", "Add tracked Stacklit index")
	result, err := InstallIndexScript(InstallIndexScriptOptions{RepoRoot: repo})
	if err != nil {
		t.Fatalf("InstallIndexScript() error = %v", err)
	}
	logPath := filepath.Join(t.TempDir(), "stacklit.log")
	pathDir := writeFakeStacklit(t)

	cmd := scriptCommand(t, result.Path)
	cmd.Env = append(os.Environ(),
		"PATH="+pathDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"LIZA_TEST_STACKLIT_LOG="+logPath,
		"LIZA_TEST_STACKLIT_GENERATE_FAIL=1",
	)
	if output, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("liza-index.sh succeeded despite failing generator:\n%s", output)
	}

	if got := readFile(t, filepath.Join(repo, "stacklit.json")); got != "tracked index\n" {
		t.Fatalf("stacklit.json = %q, want previous index kept after failed generation", got)
	}
	assertStagingCleanedUp(t, repo)
}

func TestInstalledIndexScriptSkipsStacklitRefreshWhenDiffReportsNoChanges(t *testing.T) {
	repo := initGitRepo(t)
	writeFile(t, filepath.Join(repo, "stacklit.json"), "tracked index\n", 0644)
	commitPath(t, repo, "stacklit.json", "Add tracked Stacklit index")
	result, err := InstallIndexScript(InstallIndexScriptOptions{RepoRoot: repo})
	if err != nil {
		t.Fatalf("InstallIndexScript() error = %v", err)
	}
	logPath := filepath.Join(t.TempDir(), "stacklit.log")
	pathDir := writeFakeStacklit(t)

	cmd := scriptCommand(t, result.Path)
	cmd.Env = append(os.Environ(),
		"PATH="+pathDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"LIZA_TEST_STACKLIT_LOG="+logPath,
		"LIZA_TEST_STACKLIT_DIFF_EXIT=0",
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("liza-index.sh failed: %v\n%s", err, output)
	}

	if got := readFile(t, logPath); got != "diff -i stacklit.json\n" {
		t.Fatalf("stacklit calls = %q, want diff-only short-circuit", got)
	}
	if got := readFile(t, filepath.Join(repo, "stacklit.json")); got != "tracked index\n" {
		t.Fatalf("stacklit.json = %q, want unchanged index", got)
	}
}

func TestInstalledIndexScriptSkipsFreshScipIndexAndRefreshesWhenSourceIsNewer(t *testing.T) {
	repo := initGitRepo(t)
	sourcePath := filepath.Join(repo, "main.go")
	writeFile(t, sourcePath, "package main\n", 0644)
	outputPath := filepath.Join(repo, "go.scip")
	result, err := InstallIndexScript(InstallIndexScriptOptions{
		RepoRoot:        repo,
		DisableStacklit: true,
		ScipPlans:       []scipsearch.LanguageAggregatePlan{goAggregatePlan(repo, outputPath)},
	})
	if err != nil {
		t.Fatalf("InstallIndexScript() error = %v", err)
	}
	logPath := filepath.Join(t.TempDir(), "scip.log")
	pathDir := writeFakeScipGo(t)

	runIndexScriptWithPath(t, result.Path, pathDir, "LIZA_TEST_SCIP_LOG="+logPath)
	if got := testhelpers.NormalizeIndexStagingPaths(readFile(t, logPath)); !containsAll(got,
		"scip-go index --module-root "+repo+" --output ",
		"scip-search aggregate-index --project-root "+repo+" --root . --index ",
		" --out $STAGING/go.scip",
	) {
		t.Fatalf("first SCIP calls = %q", got)
	}
	if got := readFile(t, outputPath); got != "aggregated scip index\n" {
		t.Fatalf("go.scip = %q, want published aggregate", got)
	}

	writeFile(t, logPath, "", 0644)
	runIndexScriptWithPath(t, result.Path, pathDir, "LIZA_TEST_SCIP_LOG="+logPath)
	if got := readFile(t, logPath); got != "" {
		t.Fatalf("fresh SCIP calls = %q, want skipped", got)
	}

	newer := time.Now().Add(10 * time.Second)
	if err := os.Chtimes(sourcePath, newer, newer); err != nil {
		t.Fatalf("Chtimes(source) error = %v", err)
	}
	runIndexScriptWithPath(t, result.Path, pathDir, "LIZA_TEST_SCIP_LOG="+logPath)
	if got := testhelpers.NormalizeIndexStagingPaths(readFile(t, logPath)); !containsAll(got,
		"scip-go index --module-root "+repo+" --output ",
		"scip-search aggregate-index --project-root "+repo+" --root . --index ",
		" --out $STAGING/go.scip",
	) {
		t.Fatalf("stale SCIP calls = %q, want refresh", got)
	}
	assertStagingCleanedUp(t, repo)
}

func TestInstalledIndexScriptFailedScipAggregateKeepsPublishedIndex(t *testing.T) {
	repo := initGitRepo(t)
	writeFile(t, filepath.Join(repo, "main.go"), "package main\n", 0644)
	outputPath := filepath.Join(repo, "go.scip")
	result, err := InstallIndexScript(InstallIndexScriptOptions{
		RepoRoot:        repo,
		DisableStacklit: true,
		ScipPlans:       []scipsearch.LanguageAggregatePlan{goAggregatePlan(repo, outputPath)},
	})
	if err != nil {
		t.Fatalf("InstallIndexScript() error = %v", err)
	}
	writeFile(t, outputPath, "previous scip index\n", 0644)
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(outputPath, past, past); err != nil {
		t.Fatalf("Chtimes(go.scip) error = %v", err)
	}
	pathDir := writeFakeScipGo(t)

	cmd := scriptCommand(t, result.Path)
	cmd.Env = append(os.Environ(),
		"PATH="+pathDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"LIZA_TEST_SCIP_LOG="+filepath.Join(t.TempDir(), "scip.log"),
		"LIZA_TEST_SCIP_AGGREGATE_FAIL=1",
	)
	if output, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("liza-index.sh succeeded despite failing aggregate:\n%s", output)
	}

	if got := readFile(t, outputPath); got != "previous scip index\n" {
		t.Fatalf("go.scip = %q, want previous index kept after failed aggregate", got)
	}
	assertStagingCleanedUp(t, repo)
}

func TestInstalledIndexScriptUsesScipCommandRootForFreshness(t *testing.T) {
	repo := initGitRepo(t)
	webSrc := filepath.Join(repo, "apps", "web", "src")
	infraSrc := filepath.Join(repo, "infra", "cdk")
	if err := os.MkdirAll(webSrc, 0755); err != nil {
		t.Fatalf("MkdirAll(webSrc) error = %v", err)
	}
	if err := os.MkdirAll(infraSrc, 0755); err != nil {
		t.Fatalf("MkdirAll(infraSrc) error = %v", err)
	}
	webSource := filepath.Join(webSrc, "App.tsx")
	infraSource := filepath.Join(infraSrc, "app.ts")
	writeFile(t, webSource, "export const app = 1\n", 0644)
	writeFile(t, infraSource, "export const cdk = 1\n", 0644)
	outputPath := filepath.Join(repo, "typescript.scip")
	result, err := InstallIndexScript(InstallIndexScriptOptions{
		RepoRoot:        repo,
		DisableStacklit: true,
		ScipPlans:       []scipsearch.LanguageAggregatePlan{typescriptAggregatePlan(repo, outputPath, webSrc, filepath.Join(repo, "apps", "web"))},
	})
	if err != nil {
		t.Fatalf("InstallIndexScript() error = %v", err)
	}
	logPath := filepath.Join(t.TempDir(), "scip.log")
	pathDir := writeFakeScipTypeScript(t)

	runIndexScriptWithPath(t, result.Path, pathDir, "LIZA_TEST_SCIP_LOG="+logPath)
	writeFile(t, logPath, "", 0644)
	newer := time.Now().Add(10 * time.Second)
	if err := os.Chtimes(infraSource, newer, newer); err != nil {
		t.Fatalf("Chtimes(infraSource) error = %v", err)
	}
	runIndexScriptWithPath(t, result.Path, pathDir, "LIZA_TEST_SCIP_LOG="+logPath)
	if got := readFile(t, logPath); got != "" {
		t.Fatalf("unrelated TypeScript source triggered refresh: %q", got)
	}

	if err := os.Chtimes(webSource, newer.Add(10*time.Second), newer.Add(10*time.Second)); err != nil {
		t.Fatalf("Chtimes(webSource) error = %v", err)
	}
	runIndexScriptWithPath(t, result.Path, pathDir, "LIZA_TEST_SCIP_LOG="+logPath)
	if got := testhelpers.NormalizeIndexStagingPaths(readFile(t, logPath)); !containsAll(got,
		"scip-typescript index --cwd "+webSrc+" --output ",
		" "+filepath.Join(repo, "apps", "web"),
		"scip-search aggregate-index --project-root "+repo+" --root apps/web/src --index ",
		" --out $STAGING/typescript.scip",
	) {
		t.Fatalf("stale TypeScript source calls = %q, want refresh", got)
	}
}

func TestInstalledIndexScriptAggregatesSuccessfulTypeScriptRootsWhenAnotherFails(t *testing.T) {
	// The failing root fails with its own tsconfig and with the fallback one.
	repo := initGitRepo(t)
	workingSrc := filepath.Join(repo, "apps", "web", "src")
	failingSrc := filepath.Join(repo, "apps", "mobile", "src")
	if err := os.MkdirAll(workingSrc, 0755); err != nil {
		t.Fatalf("MkdirAll(%q) error = %v", workingSrc, err)
	}
	if err := os.MkdirAll(failingSrc, 0755); err != nil {
		t.Fatalf("MkdirAll(%q) error = %v", failingSrc, err)
	}
	writeFile(t, filepath.Join(workingSrc, "App.tsx"), "export const app = 1\n", 0644)
	writeFile(t, filepath.Join(failingSrc, "App.tsx"), "export const app = 2\n", 0644)
	outputPath := filepath.Join(repo, "typescript.scip")
	plan := typescriptAggregatePlan(repo, outputPath, workingSrc, filepath.Join(repo, "apps", "web"))
	plan.IndexPlans = append(plan.IndexPlans, scipsearch.RuntimeCommandPlan{
		Language:   "typescript",
		Name:       "scip-typescript",
		Args:       []string{"index", "--cwd", failingSrc, "--output", "__LIZA_SCIP_OUTPUT__", filepath.Join(repo, "apps", "mobile")},
		Dir:        repo,
		OutputPath: "__LIZA_SCIP_OUTPUT__",
		Root:       "apps/mobile/src",
	})
	result, err := InstallIndexScript(InstallIndexScriptOptions{
		RepoRoot:        repo,
		DisableStacklit: true,
		ScipPlans:       []scipsearch.LanguageAggregatePlan{plan},
	})
	if err != nil {
		t.Fatalf("InstallIndexScript() error = %v", err)
	}
	logPath := filepath.Join(t.TempDir(), "scip.log")
	pathDir := writeFakeScipTypeScript(t)

	runIndexScriptWithPath(t, result.Path, pathDir,
		"LIZA_TEST_SCIP_LOG="+logPath,
		"LIZA_TEST_SCIP_TYPESCRIPT_FAIL_ROOT="+filepath.Join(repo, "apps", "mobile"),
		"LIZA_TEST_SCIP_TYPESCRIPT_FAIL_FALLBACK=1",
	)

	if got := readFile(t, logPath); !containsAll(got,
		"scip-typescript index --cwd "+workingSrc,
		"scip-typescript index --cwd "+failingSrc,
		"/typescript-1-fallback",
		"scip-search aggregate-index --project-root "+repo+" --root apps/web/src --index ",
	) {
		t.Fatalf("SCIP calls = %q, want the successful TypeScript root aggregated", got)
	} else if strings.Contains(got, "--root apps/mobile/src --index") {
		t.Fatalf("SCIP calls = %q, want the failed TypeScript root excluded from aggregation", got)
	}
	if got := readFile(t, outputPath); got != "aggregated scip index\n" {
		t.Fatalf("typescript.scip = %q, want aggregate from successful root", got)
	}
}

func TestInstalledIndexScriptIndexesTypeScriptRootWithFallbackTSConfig(t *testing.T) {
	repo := initGitRepo(t)
	src := filepath.Join(repo, "mods", "it's a mod")
	if err := os.MkdirAll(src, 0755); err != nil {
		t.Fatalf("MkdirAll(%q) error = %v", src, err)
	}
	writeFile(t, filepath.Join(src, "mod.ts"), "export const mod = 1\n", 0644)
	outputPath := filepath.Join(repo, "typescript.scip")
	plan := typescriptAggregatePlan(repo, outputPath, src, src)
	nested := filepath.Join(src, "nested")
	peer := src + "-peer"
	for _, root := range []string{nested, peer} {
		if err := os.MkdirAll(root, 0755); err != nil {
			t.Fatal(err)
		}
		plan.IndexPlans = append(plan.IndexPlans, typescriptAggregatePlan(repo, outputPath, root, root).IndexPlans...)
	}
	result, err := InstallIndexScript(InstallIndexScriptOptions{
		RepoRoot:        repo,
		DisableStacklit: true,
		ScipPlans:       []scipsearch.LanguageAggregatePlan{plan},
	})
	if err != nil {
		t.Fatalf("InstallIndexScript() error = %v", err)
	}
	logPath := filepath.Join(t.TempDir(), "scip.log")
	configCopy := filepath.Join(t.TempDir(), "tsconfig.json")
	pathDir := writeFakeScipTypeScript(t)

	output := runIndexScriptWithPath(t, result.Path, pathDir,
		"LIZA_TEST_SCIP_LOG="+logPath,
		"LIZA_TEST_SCIP_TYPESCRIPT_FAIL_ROOT="+src,
		"LIZA_TEST_SCIP_TYPESCRIPT_TSCONFIG_COPY="+configCopy,
	)

	if want := "indexed typescript SCIP root mods/it's a mod with a fallback tsconfig: its own could not be used"; !strings.Contains(output, want) {
		t.Fatalf("index script output = %q, want %q", output, want)
	}
	got := readFile(t, logPath)
	if !containsAll(got, "/typescript-0-fallback", "--root mods/it's a mod --index ") {
		t.Fatalf("SCIP calls = %q, want the root indexed with the fallback tsconfig and aggregated", got)
	}
	// Git Bash logs physical POSIX paths, even when Go uses a Windows short path.
	pwd := exec.Command(testhelpers.ResolveBashForScripts(t), "-c", "pwd -P")
	pwd.Dir = filepath.Join(repo, ".git", stagingDirName())
	root, err := pwd.Output()
	if err != nil {
		t.Fatal(err)
	}
	fallback := regexp.MustCompile(" " + regexp.QuoteMeta(strings.TrimSpace(string(root))) + `/run\.[^/\n]+/typescript-scip/typescript-0-fallback\n`)
	if !fallback.MatchString(got) {
		t.Fatalf("SCIP calls = %q, want the fallback tsconfig in the run's staging directory under .git", got)
	}
	var config struct {
		Extends         string         `json:"extends"`
		CompilerOptions map[string]any `json:"compilerOptions"`
		Include         []string       `json:"include"`
		Exclude         []string       `json:"exclude"`
	}
	if err := json.Unmarshal([]byte(readFile(t, configCopy)), &config); err != nil {
		t.Fatalf("fallback tsconfig is not JSON: %v", err)
	}
	if config.Extends != "" || len(config.Include) != 1 || config.Include[0] != filepath.ToSlash(src)+"/**/*" ||
		!slices.Equal(config.Exclude, []string{filepath.ToSlash(src) + "/**/node_modules", filepath.ToSlash(nested) + "/**/*"}) ||
		config.CompilerOptions["allowJs"] != true {
		t.Fatalf("fallback tsconfig = %+v, want no extends, root sources included, node_modules and independent descendants excluded without excluding peers", config)
	}
	if got := readFile(t, outputPath); got != "aggregated scip index\n" {
		t.Fatalf("typescript.scip = %q, want aggregate from the fallback-indexed root", got)
	}
	if out, err := exec.Command("git", "-C", repo, "status", "--porcelain", "--untracked-files=all").Output(); err != nil || strings.Contains(string(out), "tsconfig.json") {
		t.Fatalf("git status = %q (err %v), want no fallback tsconfig in the checkout", out, err)
	}
}

func TestInstalledIndexScriptRefreshesFunctionalClustersJSON(t *testing.T) {
	repo := initGitRepo(t)
	sourcePath := filepath.Join(repo, "main.go")
	writeFile(t, sourcePath, "package main\n", 0644)
	commitPath(t, repo, "main.go", "Add Go source")
	outputPath := filepath.Join(repo, "go.scip")
	result, err := InstallIndexScript(InstallIndexScriptOptions{
		RepoRoot:                 repo,
		EnableFunctionalClusters: true,
		ScipPlans:                []scipsearch.LanguageAggregatePlan{goAggregatePlan(repo, outputPath)},
	})
	if err != nil {
		t.Fatalf("InstallIndexScript() error = %v", err)
	}
	stacklitLogPath := filepath.Join(t.TempDir(), "stacklit.log")
	scipLogPath := filepath.Join(t.TempDir(), "scip.log")
	functionalClustersLogPath := filepath.Join(t.TempDir(), "functional-clusters.log")
	stacklitDir := writeFakeStacklit(t)
	scipDir := writeFakeScipGo(t)
	functionalClustersDir := writeFakeFunctionalClusters(t)

	cmd := scriptCommand(t, result.Path)
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(),
		"PATH="+stacklitDir+string(os.PathListSeparator)+scipDir+string(os.PathListSeparator)+functionalClustersDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"LIZA_TEST_STACKLIT_LOG="+stacklitLogPath,
		"LIZA_TEST_SCIP_LOG="+scipLogPath,
		"LIZA_TEST_FUNCTIONAL_CLUSTERS_LOG="+functionalClustersLogPath,
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("liza-index.sh failed: %v\n%s", err, output)
	}

	if got := testhelpers.NormalizeIndexStagingPaths(readFile(t, stacklitLogPath)); !containsAll(got,
		"generate-json -o $STAGING/stacklit.json --parse-workers 3",
		"export-architecture -i stacklit.json -o ",
		"stacklit-architecture.json",
	) {
		t.Fatalf("stacklit calls = %q, want generate plus architecture export", got)
	}
	if got := readFile(t, scipLogPath); !containsAll(got,
		"scip-go index --module-root "+repo+" --output ",
		"scip-search aggregate-index --project-root "+repo+" --root . --index ",
		"scip-search graph-export --index "+outputPath+" -o ",
		"go-scip-graph.json",
	) {
		t.Fatalf("scip calls = %q, want index plus graph export", got)
	}
	if got := testhelpers.NormalizeIndexStagingPaths(readFile(t, functionalClustersLogPath)); !containsAll(got,
		"functional-clusters build --scip-graph ",
		"go-scip-graph.json",
		" --stacklit-architecture ",
		"stacklit-architecture.json",
		" -o $STAGING/functional-clusters.json",
	) {
		t.Fatalf("functional-clusters calls = %q, want build from exports", got)
	}
	if got := readFile(t, filepath.Join(repo, "functional-clusters.json")); got != "generated functional clusters\n" {
		t.Fatalf("functional-clusters.json = %q, want generated artifact", got)
	}
	if got := runGitOutput(t, repo, "status", "--porcelain"); got != "" {
		t.Fatalf("git status --porcelain = %q, want clean generated artifacts", got)
	}
	if got := runGitOutput(t, repo, "check-ignore", "functional-clusters.json"); got != "functional-clusters.json" {
		t.Fatalf("git check-ignore functional-clusters.json = %q, want private exclude", got)
	}
}

func TestInstalledIndexScriptFailedFunctionalClustersBuildKeepsPublishedArtifact(t *testing.T) {
	repo := initGitRepo(t)
	writeFile(t, filepath.Join(repo, "main.go"), "package main\n", 0644)
	commitPath(t, repo, "main.go", "Add Go source")
	writeFile(t, filepath.Join(repo, "functional-clusters.json"), "previous functional clusters\n", 0644)
	commitPath(t, repo, "functional-clusters.json", "Add tracked functional clusters")
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(repo, "functional-clusters.json"), past, past); err != nil {
		t.Fatalf("Chtimes(functional-clusters.json) error = %v", err)
	}
	outputPath := filepath.Join(repo, "go.scip")
	result, err := InstallIndexScript(InstallIndexScriptOptions{
		RepoRoot:                 repo,
		EnableFunctionalClusters: true,
		ScipPlans:                []scipsearch.LanguageAggregatePlan{goAggregatePlan(repo, outputPath)},
	})
	if err != nil {
		t.Fatalf("InstallIndexScript() error = %v", err)
	}
	stacklitDir := writeFakeStacklit(t)
	scipDir := writeFakeScipGo(t)
	functionalClustersDir := writeFakeFunctionalClusters(t)

	cmd := scriptCommand(t, result.Path)
	cmd.Env = append(os.Environ(),
		"PATH="+stacklitDir+string(os.PathListSeparator)+scipDir+string(os.PathListSeparator)+functionalClustersDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"LIZA_TEST_STACKLIT_LOG="+filepath.Join(t.TempDir(), "stacklit.log"),
		"LIZA_TEST_SCIP_LOG="+filepath.Join(t.TempDir(), "scip.log"),
		"LIZA_TEST_FUNCTIONAL_CLUSTERS_LOG="+filepath.Join(t.TempDir(), "functional-clusters.log"),
		"LIZA_TEST_FUNCTIONAL_CLUSTERS_FAIL=1",
	)
	if output, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("liza-index.sh succeeded despite failing functional-clusters build:\n%s", output)
	}

	if got := readFile(t, filepath.Join(repo, "functional-clusters.json")); got != "previous functional clusters\n" {
		t.Fatalf("functional-clusters.json = %q, want previous artifact kept after failed build", got)
	}
	assertStagingCleanedUp(t, repo)
}

func TestManagedLifecycleHookInvokesInstalledIndexScriptWithoutAI(t *testing.T) {
	repo := initGitRepo(t)
	useFakeCoordinator(t)
	hookResult, err := InstallLifecycleHooks(InstallHooksOptions{
		RepoRoot: repo,
		Hooks:    []string{"post-commit"},
	})
	if err != nil {
		t.Fatalf("InstallLifecycleHooks() error = %v", err)
	}
	if _, err := InstallIndexScript(InstallIndexScriptOptions{RepoRoot: repo}); err != nil {
		t.Fatalf("InstallIndexScript() error = %v", err)
	}
	logPath := filepath.Join(t.TempDir(), "stacklit.log")
	pathDir := writeFakeStacklit(t)

	cmd := scriptCommand(t, filepath.Join(hookResult.HooksDir, "post-commit"))
	cmd.Dir = repo
	cmd.Env = append(os.Environ(),
		"PATH="+pathDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"LIZA_TEST_STACKLIT_LOG="+logPath,
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("post-commit hook failed: %v\n%s", err, output)
	}

	if got := testhelpers.NormalizeIndexStagingPaths(readFile(t, logPath)); got != noAIStacklitCalls {
		t.Fatalf("lifecycle stacklit calls = %q, want no-AI generate-json only", got)
	}
}

func TestInstallLifecycleHooksCreatesMissingHooksDirectory(t *testing.T) {
	repo := initGitRepo(t)
	hooksDir := filepath.Join(repo, ".githooks", "nested")
	runGit(t, repo, "config", "core.hooksPath", ".githooks/nested")

	result, err := InstallLifecycleHooks(InstallHooksOptions{RepoRoot: repo})
	if err != nil {
		t.Fatalf("InstallLifecycleHooks() error = %v", err)
	}

	if result.HooksDir != hooksDir {
		t.Fatalf("HooksDir = %q, want %q", result.HooksDir, hooksDir)
	}
	for _, hook := range DefaultLifecycleHooks() {
		if _, err := os.Stat(filepath.Join(hooksDir, hook)); err != nil {
			t.Fatalf("hook %s missing from created hooks directory: %v", hook, err)
		}
	}
}

func TestInstallLifecycleHooksRejectsUnsafeHooksPathFile(t *testing.T) {
	repo := initGitRepo(t)
	hooksFile := filepath.Join(repo, ".git", "hooks-file")
	if err := os.WriteFile(hooksFile, []byte("not a directory\n"), 0644); err != nil {
		t.Fatalf("write hooks file: %v", err)
	}
	runGit(t, repo, "config", "core.hooksPath", hooksFile)

	_, err := InstallLifecycleHooks(InstallHooksOptions{RepoRoot: repo})
	if err == nil {
		t.Fatal("InstallLifecycleHooks() error = nil, want unsafe hooks path error")
	}
	if !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("error = %v, want not-a-directory diagnostic", err)
	}
}

func TestInstallLifecycleHooksReportsExistingHookCollision(t *testing.T) {
	repo := initGitRepo(t)
	hooksDir := filepath.Join(repo, ".git", "hooks")
	collidingHook := filepath.Join(hooksDir, "post-commit")
	if err := os.WriteFile(collidingHook, []byte("#!/bin/sh\necho user hook\n"), 0755); err != nil {
		t.Fatalf("write colliding hook: %v", err)
	}

	_, err := InstallLifecycleHooks(InstallHooksOptions{RepoRoot: repo})
	if err == nil {
		t.Fatal("InstallLifecycleHooks() error = nil, want collision")
	}
	var collision *HookCollisionError
	if !errors.As(err, &collision) {
		t.Fatalf("error type = %T, want *HookCollisionError: %v", err, err)
	}
	if len(collision.Collisions) != 1 {
		t.Fatalf("collision count = %d, want 1", len(collision.Collisions))
	}
	if collision.Collisions[0].Hook != "post-commit" || collision.Collisions[0].Path != collidingHook {
		t.Fatalf("collision = %#v, want post-commit at %s", collision.Collisions[0], collidingHook)
	}
	if !strings.Contains(err.Error(), "post-commit") || !strings.Contains(err.Error(), "not "+brand.NameTitle+"-managed") {
		t.Fatalf("error = %v, want explicit hook collision diagnostic", err)
	}
	if _, err := os.Stat(filepath.Join(hooksDir, "post-checkout")); err == nil {
		t.Fatal("preflight should not install other hooks after detecting a collision")
	} else if !os.IsNotExist(err) {
		t.Fatalf("inspect post-checkout: %v", err)
	}
}

func assertHookActions(t *testing.T, result InstallHooksResult, action HookAction) {
	t.Helper()
	lifecycleHooks := DefaultLifecycleHooks()
	if len(result.Hooks) != len(lifecycleHooks) {
		t.Fatalf("hook results = %d, want %d", len(result.Hooks), len(lifecycleHooks))
	}
	for _, hook := range lifecycleHooks {
		index := slices.IndexFunc(result.Hooks, func(got HookInstallResult) bool {
			return got.Hook == hook
		})
		if index == -1 {
			t.Fatalf("missing result for hook %s: %#v", hook, result.Hooks)
		}
		if result.Hooks[index].Action != action {
			t.Fatalf("%s action = %q, want %q", hook, result.Hooks[index].Action, action)
		}
	}
}

func initGitRepo(t *testing.T) string {
	t.Helper()

	repo := t.TempDir()
	runGit(t, repo, "init")
	return repo
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()

	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s in %s failed: %v\n%s", strings.Join(args, " "), dir, err, output)
	}
}

func runGitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()

	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s in %s failed: %v\n%s", strings.Join(args, " "), dir, err, output)
	}
	return strings.TrimSpace(string(output))
}

func commitPath(t *testing.T, repo, path, message string) {
	t.Helper()

	runGit(t, repo, "config", "user.email", "test@example.invalid")
	runGit(t, repo, "config", "user.name", "Liza Test")
	runGit(t, repo, "add", path)
	runGit(t, repo, "commit", "-m", message)
}

// assertManagedHookWiring checks that hook is wired to the managed dispatcher
// and returns the dispatcher's own content.
//
// installManagedHook symlinks the hook to the dispatcher and falls back to a
// wrapper script that execs it when os.Symlink fails — which is what happens on
// Windows outside Developer Mode or an elevated shell. Both are correct
// installations, so assert the property they share ("this hook runs the managed
// dispatcher") rather than the symlink, which is only one of the two shapes.
//
// Reading the dispatcher explicitly also keeps the content assertions honest:
// through a symlink they used to read the dispatcher by accident, and through a
// wrapper they would have read the wrapper instead.
func assertManagedHookWiring(t *testing.T, hooksDir, hook string) string {
	t.Helper()

	hookPath := filepath.Join(hooksDir, hook)
	dispatcherName := hookDispatcherName()
	info, err := os.Lstat(hookPath)
	if err != nil {
		t.Fatalf("%s missing: %v", hookPath, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(hookPath)
		if err != nil {
			t.Fatalf("read %s symlink: %v", hookPath, err)
		}
		if filepath.Base(target) != dispatcherName {
			t.Fatalf("%s symlink target = %q, want %q", hookPath, target, dispatcherName)
		}
	} else {
		content := readFile(t, hookPath)
		if !strings.Contains(content, ManagedHookMarker) {
			t.Fatalf("%s is neither a dispatcher symlink nor a managed wrapper:\n%s", hookPath, content)
		}
		if !strings.Contains(content, dispatcherName) {
			t.Fatalf("%s wrapper does not invoke %s:\n%s", hookPath, dispatcherName, content)
		}
	}
	return readFile(t, filepath.Join(hooksDir, dispatcherName))
}

func readFile(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%q) error = %v", path, err)
	}
	return string(data)
}

func containsAll(content string, needles ...string) bool {
	for _, needle := range needles {
		if !strings.Contains(content, needle) {
			return false
		}
	}
	return true
}

// scriptCommand builds a command that runs a managed shell script.
//
// Windows cannot exec an extensionless script, and Git for Windows runs hooks
// through its bundled sh rather than by exec'ing them, so mirror that here. On
// other platforms the script is exec'd directly as before, honouring its
// shebang.
func scriptCommand(t *testing.T, scriptPath string, args ...string) *exec.Cmd {
	t.Helper()

	if runtime.GOOS == "windows" {
		// Git Bash reads backslashes as escapes, so pass the script
		// forward-slashed.
		bashArgs := append([]string{filepath.ToSlash(scriptPath)}, args...)
		return exec.Command(testhelpers.ResolveBashForScripts(t), bashArgs...)
	}
	return exec.Command(scriptPath, args...)
}

func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()

	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", path, err)
	}
}

// useFakeCoordinator installs, as the coordinator the dispatcher bakes in, a
// script that runs the index script directly and records its arguments in
// $LIZA_TEST_COORDINATOR_LOG. Hook-wiring tests use it; RunRefresh itself is
// tested in refresh_test.go.
func useFakeCoordinator(t *testing.T) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "fake-coordinator")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "${LIZA_TEST_COORDINATOR_LOG:-/dev/null}"
exec "$(git rev-parse --git-path hooks/` + scriptName() + `)"
`
	path = testhelpers.WriteShellStub(t, path, script)
	t.Cleanup(SetIndexBinaryForTest(path))
	return path
}

const noAIStacklitCalls = "generate-json -o $STAGING/stacklit.json --parse-workers 3\ninit-insights -i stacklit.json -o $STAGING/stacklit-insights.json\ngenerate-json -o $STAGING/stacklit.json --parse-workers 3\n"

// assertStagingCleanedUp checks that the run removed its staging directory,
// whether it published or failed.
func assertStagingCleanedUp(t *testing.T, repo string) {
	t.Helper()

	entries, err := os.ReadDir(filepath.Join(repo, ".git", stagingDirName()))
	if err != nil {
		t.Fatalf("read staging root: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("staging root holds %d leftover entries, want none", len(entries))
	}
}

func runIndexScriptWithPath(t *testing.T, scriptPath, pathDir string, extraEnv ...string) string {
	t.Helper()

	cmd := scriptCommand(t, scriptPath)
	cmd.Env = append(os.Environ(), "PATH="+pathDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	cmd.Env = append(cmd.Env, extraEnv...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s failed: %v\n%s", scriptPath, err, output)
	}
	return string(output)
}

func runInstalledIndexScript(t *testing.T, scriptPath string) {
	t.Helper()

	logPath := filepath.Join(t.TempDir(), "stacklit.log")
	pathDir := writeFakeStacklit(t)
	cmd := scriptCommand(t, scriptPath)
	cmd.Env = append(os.Environ(),
		"PATH="+pathDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"LIZA_TEST_STACKLIT_LOG="+logPath,
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("liza-index.sh failed: %v\n%s", err, output)
	}
}

func writeFakeStacklit(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, "stacklit")
	// Like the real tool, generate-json, init-insights and ai-summary honour -o,
	// and the insights commands update the -o file rather than replace it.
	script := `#!/bin/sh
	printf '%s\n' "$*" >> "$LIZA_TEST_STACKLIT_LOG"
	command="$1"
	output=""
	while [ "$#" -gt 0 ]; do
		if [ "$1" = "-o" ]; then
			shift
			output="$1"
		fi
		shift
	done
	if [ "$command" = "diff" ]; then
		exit "${LIZA_TEST_STACKLIT_DIFF_EXIT:-1}"
	fi
	if [ "$command" = "generate-json" ]; then
		if [ -n "${LIZA_TEST_STACKLIT_GENERATE_FAIL:-}" ]; then
			printf '%s\n' "partial index" > "${output:-stacklit.json}"
			exit 3
		fi
		printf '%s\n' "generated index" > "${output:-stacklit.json}"
	fi
	if [ "$command" = "init-insights" ]; then
		output="${output:-stacklit-insights.json}"
		if ! grep -qx "generated insights" "$output" 2>/dev/null; then
			printf '%s\n' "generated insights" >> "$output"
		fi
	fi
	if [ "$command" = "export-architecture" ] && [ -n "$output" ]; then
		printf '%s\n' "generated architecture" > "$output"
	fi
	if [ "$command" = "ai-summary" ]; then
		if [ ! -f "$PWD/stacklit.json" ]; then
			echo "stacklit generate-json must run before ai-summary" >&2
			exit 7
		fi
		printf '%s\n' "ai summary" >> "${output:-stacklit-insights.json}"
	fi
	`
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatalf("write fake stacklit: %v", err)
	}
	return dir
}

func writeFakeScipGo(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	writeFakeScipSearch(t, dir)
	path := filepath.Join(dir, "scip-go")
	script := `#!/bin/sh
printf '%s\n' "scip-go $*" >> "$LIZA_TEST_SCIP_LOG"
output=""
while [ "$#" -gt 0 ]; do
	if [ "$1" = "--output" ]; then
		shift
		output="$1"
	fi
	shift
done
if [ -n "$output" ]; then
	printf '%s\n' "generated scip index" > "$output"
fi
	`
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatalf("write fake scip-go: %v", err)
	}
	return dir
}

func writeFakeScipTypeScript(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	writeFakeScipSearch(t, dir)
	path := filepath.Join(dir, "scip-typescript")
	script := `#!/bin/sh
printf '%s\n' "scip-typescript $*" >> "$LIZA_TEST_SCIP_LOG"
output=""
target=""
while [ "$#" -gt 0 ]; do
	if [ "$1" = "--output" ]; then
		shift
		output="$1"
	fi
	target="$1"
	shift
done
if [ -n "${LIZA_TEST_SCIP_TYPESCRIPT_FAIL_ROOT:-}" ] && [ "$target" = "$LIZA_TEST_SCIP_TYPESCRIPT_FAIL_ROOT" ]; then
	exit 1
fi
case "$target" in
*-fallback)
	if [ -n "${LIZA_TEST_SCIP_TYPESCRIPT_TSCONFIG_COPY:-}" ]; then
		cp "$target/tsconfig.json" "$LIZA_TEST_SCIP_TYPESCRIPT_TSCONFIG_COPY"
	fi
	if [ -n "${LIZA_TEST_SCIP_TYPESCRIPT_FAIL_FALLBACK:-}" ]; then
		exit 1
	fi
	;;
esac
if [ -n "$output" ]; then
	printf '%s\n' "generated scip index" > "$output"
fi
`
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatalf("write fake scip-typescript: %v", err)
	}
	return dir
}

func writeFakeScipSearch(t *testing.T, dir string) {
	t.Helper()

	path := filepath.Join(dir, "scip-search")
	script := `#!/bin/sh
printf '%s\n' "scip-search $*" >> "$LIZA_TEST_SCIP_LOG"
command="${1:-}"
output=""
while [ "$#" -gt 0 ]; do
	if [ "$1" = "--out" ]; then
		shift
		output="$1"
	fi
	if [ "$1" = "-o" ]; then
		shift
		output="$1"
	fi
	shift
done
if [ -n "$output" ]; then
	if [ "$command" = "graph-export" ]; then
		printf '%s\n' "generated scip graph" > "$output"
	elif [ -n "${LIZA_TEST_SCIP_AGGREGATE_FAIL:-}" ]; then
		printf '%s\n' "partial scip index" > "$output"
		exit 4
	else
		printf '%s\n' "aggregated scip index" > "$output"
	fi
fi
`
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatalf("write fake scip-search: %v", err)
	}
}

func writeFakeFunctionalClusters(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, "functional-clusters")
	script := `#!/bin/sh
printf '%s\n' "functional-clusters $*" >> "$LIZA_TEST_FUNCTIONAL_CLUSTERS_LOG"
command="${1:-}"
output=""
while [ "$#" -gt 0 ]; do
	if [ "$1" = "-o" ]; then
		shift
		output="$1"
	fi
	shift
done
if [ "$command" = "build" ] && [ -n "$output" ]; then
	if [ -n "${LIZA_TEST_FUNCTIONAL_CLUSTERS_FAIL:-}" ]; then
		printf '%s\n' "partial functional clusters" > "$output"
		exit 5
	fi
	printf '%s\n' "generated functional clusters" > "$output"
fi
`
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatalf("write fake functional-clusters: %v", err)
	}
	return dir
}

func goAggregatePlan(repo, outputPath string) scipsearch.LanguageAggregatePlan {
	const outputPlaceholder = "__LIZA_SCIP_OUTPUT__"
	return scipsearch.LanguageAggregatePlan{
		Language:    "go",
		ProjectRoot: repo,
		OutputPath:  outputPath,
		IndexPlans: []scipsearch.RuntimeCommandPlan{{
			Language:   "go",
			Name:       "scip-go",
			Args:       []string{"index", "--module-root", repo, "--output", outputPlaceholder},
			Dir:        repo,
			OutputPath: outputPlaceholder,
			Root:       ".",
		}},
	}
}

func typescriptAggregatePlan(repo, outputPath, cwd, projectRoot string) scipsearch.LanguageAggregatePlan {
	const outputPlaceholder = "__LIZA_SCIP_OUTPUT__"
	root, err := filepath.Rel(repo, cwd)
	if err != nil {
		root = cwd
	}
	return scipsearch.LanguageAggregatePlan{
		Language:    "typescript",
		ProjectRoot: repo,
		OutputPath:  outputPath,
		IndexPlans: []scipsearch.RuntimeCommandPlan{{
			Language:   "typescript",
			Name:       "scip-typescript",
			Args:       []string{"index", "--cwd", cwd, "--output", outputPlaceholder, projectRoot},
			Dir:        repo,
			OutputPath: outputPlaceholder,
			Root:       filepath.ToSlash(root),
		}},
	}
}
