package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func doctorChecks(env map[string]any) []map[string]any {
	result, _ := env["result"].(map[string]any)
	raw, _ := result["checks"].([]any)
	checks := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		if check, ok := item.(map[string]any); ok {
			checks = append(checks, check)
		}
	}
	return checks
}

func doctorCheckByID(env map[string]any, id string) map[string]any {
	for _, check := range doctorChecks(env) {
		if check["id"] == id {
			return check
		}
	}
	return nil
}

// TestDoctorPersonalGlobalContractIsDegraded covers doctor's done-when case:
// a personal file at the named provider's global contract location is a warn
// check naming the provider and the path, and the run exits degraded.
func TestDoctorPersonalGlobalContractIsDegraded(t *testing.T) {
	f := newDegradedFixture(t)
	f.setup(t)
	global := f.occupyGlobalClaudeContract(t)
	stdout, _, code := f.run(t, "doctor", "--json", "--provider", "claude")
	if code != exitDegraded {
		t.Fatalf("doctor exit = %d, want %d\nstdout:\n%s", code, exitDegraded, stdout)
	}
	assertDegradedCheck(t, decodeSingleEnvelope(t, stdout), "doctor.global-contract", "claude", global)
}

func TestDoctorCleanSetupAndInitExitsZero(t *testing.T) {
	f := newDegradedFixture(t)
	f.setup(t)
	if _, stderr, code := f.run(t, "init", "--claude", "--yes"); code != 0 {
		t.Fatalf("init precondition: exit %d\n%s", code, stderr)
	}
	stdout, _, code := f.run(t, "doctor", "--json", "--provider", "claude", "--repo")
	if code != 0 {
		t.Fatalf("doctor exit = %d, want 0\nstdout:\n%s", code, stdout)
	}
	env := decodeSingleEnvelope(t, stdout)
	checks := doctorChecks(env)
	if env["ok"] != true || len(checks) == 0 {
		t.Fatalf("envelope = %v, want ok with checks", env)
	}
	for _, check := range checks {
		if check["status"] != "ok" {
			t.Fatalf("clean setup + init has a non-ok check: %v", check)
		}
	}
	if doctorCheckByID(env, "doctor.repo-contract") == nil {
		t.Fatal("--repo did not add repository checks")
	}
}

// TestDoctorOutdatedHookScriptIsDegraded covers the done-when case: a
// hook script that differs from this release's is a warn doctor.repo-asset
// check with a fix, and after refresh-project the run is clean again.
func TestDoctorOutdatedHookScriptIsDegraded(t *testing.T) {
	f := newDegradedFixture(t)
	f.setup(t)
	if _, stderr, code := f.run(t, "init", "--claude", "--yes"); code != 0 {
		t.Fatalf("init precondition: exit %d\n%s", code, stderr)
	}
	// doctor names paths below the repository root git reports, links resolved.
	repo, err := filepath.EvalSymlinks(f.repo)
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(repo, ".claude", "hooks", "git-guard.sh")
	if err := os.WriteFile(script, []byte("#!/bin/bash\n# git-guard from an older release\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	stdout, _, code := f.run(t, "doctor", "--json", "--provider", "claude", "--repo")

	if code != exitDegraded {
		t.Fatalf("doctor exit = %d, want %d\nstdout:\n%s", code, exitDegraded, stdout)
	}
	env := decodeSingleEnvelope(t, stdout)
	var check map[string]any
	for _, candidate := range doctorChecks(env) {
		if candidate["id"] == "doctor.repo-asset" && candidate["path"] == script {
			check = candidate
		}
	}
	if fix, _ := check["fix"].(string); env["ok"] != true || check["status"] != "failed" || check["severity"] != "warn" ||
		check["provider"] != "claude" || !strings.Contains(fix, "refresh-project") {
		t.Fatalf("doctor.repo-asset check at %s = %v, want failed warn with a refresh-project fix", script, check)
	}

	if _, stderr, code := f.run(t, "refresh-project"); code != 0 {
		t.Fatalf("refresh-project: exit %d\n%s", code, stderr)
	}
	if stdout, _, code := f.run(t, "doctor", "--json", "--provider", "claude", "--repo"); code != 0 {
		t.Fatalf("doctor after refresh-project exit = %d, want 0\nstdout:\n%s", code, stdout)
	}
}

// TestDoctorComparesTheWorkingTreeRefreshProjectRefreshes: in a linked
// worktree refresh-project refreshes the worktree, so doctor compares the
// worktree's hook scripts, not the main checkout's, and its fix clears it.
func TestDoctorComparesTheWorkingTreeRefreshProjectRefreshes(t *testing.T) {
	f := newDegradedFixture(t)
	f.setup(t)
	if _, stderr, code := f.run(t, "init", "--claude", "--yes"); code != 0 {
		t.Fatalf("init precondition: exit %d\n%s", code, stderr)
	}
	f.git(t, "add", "-A")
	f.git(t, "-c", "user.email=t@example.invalid", "-c", "user.name=t", "commit", "-q", "-m", "release assets")
	worktree := filepath.Join(filepath.Dir(f.repo), "wt")
	f.git(t, "worktree", "add", "-q", worktree)
	main, err := filepath.EvalSymlinks(f.repo)
	if err != nil {
		t.Fatal(err)
	}
	if worktree, err = filepath.EvalSymlinks(worktree); err != nil {
		t.Fatal(err)
	}
	f.repo = worktree
	older := []byte("#!/bin/bash\n# git-guard from an older release\nexit 0\n")

	// GIVEN an older script in the main checkout only: refresh-project run in
	// the worktree would not touch it, so doctor run there does not report it
	if err := os.WriteFile(filepath.Join(main, ".claude", "hooks", "git-guard.sh"), older, 0o755); err != nil {
		t.Fatal(err)
	}
	if stdout, _, code := f.run(t, "doctor", "--json", "--provider", "claude", "--repo"); code != 0 {
		t.Fatalf("doctor in the worktree, main checkout stale: exit %d, want 0\nstdout:\n%s", code, stdout)
	}

	// GIVEN an older script in the worktree: doctor run there reports it
	script := filepath.Join(worktree, ".claude", "hooks", "git-guard.sh")
	if err := os.WriteFile(script, older, 0o755); err != nil {
		t.Fatal(err)
	}
	stdout, _, code := f.run(t, "doctor", "--json", "--provider", "claude", "--repo")
	if code != exitDegraded {
		t.Fatalf("doctor in the worktree, worktree stale: exit %d, want %d\nstdout:\n%s", code, exitDegraded, stdout)
	}
	var check map[string]any
	for _, candidate := range doctorChecks(decodeSingleEnvelope(t, stdout)) {
		if candidate["status"] != "ok" {
			if check != nil {
				t.Fatalf("more than one non-ok check: %v and %v", check, candidate)
			}
			check = candidate
		}
	}
	if check["id"] != "doctor.repo-asset" || check["path"] != script || check["provider"] != "claude" {
		t.Fatalf("non-ok check = %v, want doctor.repo-asset for claude at %s", check, script)
	}

	// AND refresh-project run in the worktree clears it
	if _, stderr, code := f.run(t, "refresh-project"); code != 0 {
		t.Fatalf("refresh-project: exit %d\n%s", code, stderr)
	}
	if stdout, _, code := f.run(t, "doctor", "--json", "--provider", "claude", "--repo"); code != 0 {
		t.Fatalf("doctor after refresh-project exit = %d, want 0\nstdout:\n%s", code, stdout)
	}
}

func TestDoctorRepoOutsideGitRepositoryFails(t *testing.T) {
	f := newDegradedFixture(t)
	f.setup(t)
	f.repo = t.TempDir()
	stdout, _, code := f.run(t, "doctor", "--json", "--repo")
	if code != 1 {
		t.Fatalf("doctor --repo outside a repository exit = %d, want 1\nstdout:\n%s", code, stdout)
	}
	if env := decodeSingleEnvelope(t, stdout); env["ok"] != false {
		t.Fatalf("envelope ok = %v, want false", env["ok"])
	}
}

func TestDoctorHumanOutput(t *testing.T) {
	f := newDegradedFixture(t)
	f.setup(t)
	global := f.occupyGlobalClaudeContract(t)
	stdout, stderr, code := f.run(t, "doctor", "--provider", "claude")
	if code != exitDegraded {
		t.Fatalf("doctor exit = %d, want %d", code, exitDegraded)
	}
	if !strings.Contains(stdout, "1 not ok") {
		t.Fatalf("stdout lacks the summary:\n%s", stdout)
	}
	if !strings.Contains(stderr, "doctor.global-contract claude "+global) {
		t.Fatalf("stderr does not list the non-ok check:\n%s", stderr)
	}
}

// TestDoctorCommandWritesNothing runs the built command, root hooks included,
// on a degraded machine and compares HOME and the repository before and after.
func TestDoctorCommandWritesNothing(t *testing.T) {
	f := newDegradedFixture(t)
	f.setup(t)
	if _, stderr, code := f.run(t, "init", "--claude", "--yes"); code != 0 {
		t.Fatalf("init precondition: exit %d\n%s", code, stderr)
	}
	// Init linked the global contract: replace the link, never write through it.
	if err := os.Remove(filepath.Join(f.home, ".claude", "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	f.occupyGlobalClaudeContract(t)
	before := snapshotPaths(t, f.home, f.repo)
	if _, _, code := f.run(t, "doctor", "--json", "--provider", "claude", "--repo"); code != exitDegraded {
		t.Fatalf("doctor exit = %d, want %d", code, exitDegraded)
	}
	after := snapshotPaths(t, f.home, f.repo)
	for path, state := range before {
		if after[path] != state {
			t.Fatalf("doctor changed %s", path)
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			t.Fatalf("doctor created %s", path)
		}
	}
}

func snapshotPaths(t *testing.T, roots ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := os.Lstat(path)
			if err != nil {
				return err
			}
			state := fmt.Sprintf("%s %d", info.Mode(), info.ModTime().UnixNano())
			if info.Mode()&os.ModeSymlink != 0 {
				target, _ := os.Readlink(path)
				state += " -> " + target
			} else if info.Mode().IsRegular() {
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				sum := sha256.Sum256(data)
				state += " " + hex.EncodeToString(sum[:])
			}
			out[path] = state
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}
