package testhelpers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/gitenv"
)

// MustGit runs a git command and fails the test if it errors.
// Returns the trimmed output of the command.
// This is a shared helper used across multiple test files to reduce duplication.
//
// Example usage:
//
//	commitSHA := testhelpers.MustGit(t, repoDir, "rev-parse", "HEAD")
//	testhelpers.MustGit(t, repoDir, "add", "file.txt")
//	testhelpers.MustGit(t, repoDir, "commit", "-m", "message")
func MustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	output, err := gitenv.CombinedOutput(dir, args...)
	if err != nil {
		t.Fatalf("git %v failed: %v\nOutput: %s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

// IsolateGlobalGitConfig points GIT_CONFIG_GLOBAL at an empty file so the
// developer's ~/.gitconfig cannot leak into a test.
//
// os.DevNull looks like the obvious value, but Git for Windows cannot open
// "NUL" as a config file ("fatal: unable to access 'NUL': Invalid argument"),
// which fails every git call the test makes. An empty file works everywhere.
func IsolateGlobalGitConfig(t *testing.T) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatalf("create empty global git config: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", path)
}

// RunWithEmptyGlobalGitConfig runs a package's tests from TestMain with an
// empty global git config, as IsolateGlobalGitConfig does for one test. A test
// may still set GIT_CONFIG_GLOBAL itself.
func RunWithEmptyGlobalGitConfig(m *testing.M) int {
	dir, err := os.MkdirTemp("", "gitconfig-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "gitconfig")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		panic(err)
	}
	if err := os.Setenv("GIT_CONFIG_GLOBAL", path); err != nil {
		panic(err)
	}
	return m.Run()
}

// IsolateGitEnv keeps the caller's Git variables and configuration files from
// redirecting the test's repositories or hooks, for the test process and every
// child inheriting its environment. A test that installs hooks needs it: run
// from a Git hook, or with a global core.hooksPath, it would otherwise write
// into a real hooks directory. It uses t.Setenv, so not for parallel tests.
func IsolateGitEnv(t *testing.T) {
	t.Helper()
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(name, "GIT_") {
			continue
		}
		t.Setenv(name, "") // restores the caller's value after the test
		if err := os.Unsetenv(name); err != nil {
			t.Fatalf("unset %s: %v", name, err)
		}
	}
	IsolateGlobalGitConfig(t)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}
