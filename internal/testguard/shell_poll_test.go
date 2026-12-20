package testguard

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

var (
	// shellLoop accepts a newline, or a \n escape in a Go string, around each
	// keyword.
	shellLoop = regexp.MustCompile(`(?s)(?:\b|\\n)(?:while|until) [^\n]*?(?:;|\n|\\n)\s*do\b.*?(?:\b|\\n)done\b`)
	// shellCounter captures the variable a loop increments.
	shellCounter = regexp.MustCompile(`(\w+)=\$\(\(\s*\$?\w+\s*\+\s*1\s*\)\)`)
)

// hasCounterBound reports whether loop compares a variable it increments with a
// number. Comparing any other variable, such as a file count, bounds nothing.
func hasCounterBound(loop string) bool {
	for _, counter := range shellCounter.FindAllStringSubmatch(loop, -1) {
		if regexp.MustCompile(`\$` + counter[1] + `"? -(?:lt|le|gt|ge) \d`).MatchString(loop) {
			return true
		}
	}
	return false
}

// unboundedShellPolls returns the sleeping shell loops in source that have no
// counter bound.
func unboundedShellPolls(source string) []string {
	if !strings.Contains(source, "sleep ") {
		return nil // most files: skip the slow pattern
	}
	var found []string
	for _, loop := range shellLoop.FindAllString(source, -1) {
		if strings.Contains(loop, "sleep ") && !hasCounterBound(loop) {
			found = append(found, loop)
		}
	}
	return found
}

// A script that polls without a bound outlives a killed test run and keeps
// forking sleep (see testhelpers.ShellPoll).
func TestShellPollsInTestsAreBounded(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))
	for _, dir := range sourceDirs {
		err := filepath.WalkDir(filepath.Join(repoRoot, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, "_test.go") || d.Name() == filepath.Base(thisFile) {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, loop := range unboundedShellPolls(string(data)) {
				t.Errorf("%s: unbounded shell poll, use testhelpers.ShellPoll: %s", path, loop)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s failed: %v", dir, err)
		}
	}
}

func TestUnboundedShellPollsDetection(t *testing.T) {
	for name, tc := range map[string]struct {
		source string
		want   int
	}{
		"while":              {`while [ ! -f release ]; do sleep 0.02; done`, 1},
		"until":              {`until ls q/*.lock; do sleep 1; done`, 1},
		"multi-line body":    {"while [ ! -f release ]; do\n  sleep 0.02\ndone", 1},
		"after an escape":    {`"#!/bin/sh\nwhile [ ! -f release ]; do sleep 0.02; done\n"`, 1},
		"do on its own line": {"while [ ! -f release ]\ndo\n  sleep 0.02\ndone", 1},
		"escaped newlines":   {`"while [ ! -f release ]\ndo\nsleep 0.02\ndone\n"`, 1},
		"two loops":          {`until a; do sleep 1; done; while b; do sleep 1; done`, 2},
		"count in command":   {`until [ "$(ls q | wc -l)" -ge 2 ]; do sleep 1; done`, 1},
		"count in variable":  {`while :; do n=$(ls q | wc -l); [ $n -ge 2 ] && break; sleep 1; done`, 1},
		"quoted counter":     {`while a; do i=$((i+1)); [ "$i" -gt 300 ] && exit 1; sleep 0.05; done`, 0},
		"bound in body":      {`while a; do i=$((i+1)); [ $i -gt 300 ] && exit 1; sleep 0.05; done`, 0},
		"bound in condition": {`while a && [ $i -lt 50 ]; do sleep 0.1; i=$((i+1)); done`, 0},
		"no sleep":           {`while [ "$#" -gt 0 ]; do shift; done`, 0},
	} {
		if got := unboundedShellPolls(tc.source); len(got) != tc.want {
			t.Errorf("%s: found %q, want %d loops", name, got, tc.want)
		}
	}
}
