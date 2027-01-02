package embedded

// How long a removal holds (ADR-0273): across branches, and for a hook that
// was never installed.

import (
	"regexp"
	"strings"
	"testing"
)

// removedAndCommitted is a repository whose branch "older" predates the write
// gate, "hooked" has it, and the branch checked out committed its removal.
func removedAndCommitted(t *testing.T) (string, installedHookSet) {
	t.Helper()
	root := installedProject(t, "claude")
	set := providerHookSet(t, root, "claude")
	installed := readFile(t, set.config)
	dropHook(t, set, "hook-write-gate", claudeWriteGate)
	gitIn(t, root, "add", "-f", set.config)
	gitIn(t, root, "commit", "-q", "-m", "older")
	gitIn(t, root, "branch", "older")
	writeTestFile(t, set.config, installed, 0o644)
	gitIn(t, root, "commit", "-q", "-a", "-m", "hooked")
	gitIn(t, root, "branch", "hooked")
	refreshRegistrations(t, root)
	dropHook(t, set, "hook-write-gate", claudeWriteGate)
	toldOnce(t, root, set, "hook-write-gate")
	gitIn(t, root, "commit", "-q", "-a", "-m", "removed")
	gitIn(t, root, "checkout", "-q", "-b", "removal")
	return root, set
}

func TestRefreshHookRegistrationsHoldsARemovalAcrossBranchRoundTrips(t *testing.T) {
	root, set := removedAndCommitted(t)
	want := readFile(t, set.config)
	for range 2 {
		// GIVEN a visit to a branch that has the hook
		gitIn(t, root, "checkout", "-q", "hooked")
		refreshRegistrations(t, root)
		gitIn(t, root, "checkout", "-q", "removal")

		// WHEN refreshing back where it was removed
		report := refreshRegistrations(t, root)

		// THEN it stays out, without a warning
		if got := readFile(t, set.config); got != want {
			t.Errorf("config changed:\n%s", got)
		}
		if got := reportLines(report, noticed); got != "" {
			t.Errorf("notices = %q", got)
		}
		if got := reportLines(report, known); !strings.Contains(got, "hook-write-gate") {
			t.Errorf("known = %q", got)
		}
	}
}

func TestRefreshHookRegistrationsHoldsAWarnedRemovalOnceCommitted(t *testing.T) {
	cases := map[string]func(t *testing.T, root string, set installedHookSet){
		"seen on an earlier commit": func(t *testing.T, root string, set installedHookSet) {
			gitIn(t, root, "add", "-f", set.config)
			gitIn(t, root, "commit", "-q", "-m", "hooked")
			refreshRegistrations(t, root)
			gitIn(t, root, "commit", "-q", "--allow-empty", "-m", "ordinary")
		},
		"seen before the first commit": func(t *testing.T, root string, set installedHookSet) {
			gitIn(t, root, "add", "-f", set.config)
			gitIn(t, root, "commit", "-q", "-m", "hooked")
		},
	}
	for name, arrange := range cases {
		t.Run(name, func(t *testing.T) {
			// GIVEN a hook last seen before HEAD moved forward, removed and
			// warned about
			root := installedProject(t, "claude")
			set := providerHookSet(t, root, "claude")
			arrange(t, root, set)
			dropHook(t, set, "hook-write-gate", claudeWriteGate)
			toldOnce(t, root, set, "hook-write-gate")
			want := readFile(t, set.config)

			// WHEN the removal is committed
			gitIn(t, root, "commit", "-q", "-a", "-m", "removed")
			report := refreshRegistrations(t, root)

			// THEN it stays out, without another warning
			if got := readFile(t, set.config); got != want {
				t.Errorf("config changed:\n%s", got)
			}
			if got := reportLines(report, noticed); got != "" {
				t.Errorf("notices = %q", got)
			}
		})
	}
}

func TestRefreshHookRegistrationsDropsAMarkThatDoesNotReach(t *testing.T) {
	cases := map[string]func(t *testing.T, root string){
		"a branch from before": func(t *testing.T, root string) {
			gitIn(t, root, "checkout", "-q", "older")
		},
		"a commit that is gone": func(t *testing.T, root string) {
			record := hookRecordPath(root)
			gone := regexp.MustCompile(`"removed": "[0-9a-f]{40}"`)
			writeTestFile(t, record, gone.ReplaceAllString(readFile(t, record), `"removed": "`+strings.Repeat("1", 40)+`"`), 0o644)
		},
	}
	for name, leave := range cases {
		t.Run(name, func(t *testing.T) {
			// GIVEN the hook seen again on another branch
			root, _ := removedAndCommitted(t)
			gitIn(t, root, "checkout", "-q", "hooked")
			refreshRegistrations(t, root)
			gitIn(t, root, "checkout", "-q", "removal")

			// WHEN the mark does not reach the commit lacking the hook
			leave(t, root)
			report := refreshRegistrations(t, root)

			// THEN it is registered again, and said to be
			if got := reportLines(report, noticed); !strings.Contains(got, "hook-write-gate again") {
				t.Errorf("notices = %q", got)
			}
		})
	}
}

func TestRefreshHookRegistrationsSettlesASlotNeverInstalled(t *testing.T) {
	cases := map[string]func(t *testing.T, root string, set installedHookSet){
		"init wrote none": func(t *testing.T, root string, set installedHookSet) {
			dropHook(t, set, "git-guard.sh", "Bash")
			recordInstalledHooks(root, "claude")
		},
		"edited from the start": func(t *testing.T, root string, set installedHookSet) {
			setHookField(t, set, "git-guard.sh", "timeout", 99)
			refreshRegistrations(t, root)
			dropHook(t, set, "git-guard.sh", "Bash")
		},
	}
	for name, arrange := range cases {
		t.Run(name, func(t *testing.T) {
			// GIVEN a record that never saw the hook installed
			root := installedProject(t, "claude")
			set := providerHookSet(t, root, "claude")
			forgetRecord(t, root)
			arrange(t, root, set)

			// THEN its absence is warned about once and settled
			toldOnce(t, root, set, "git-guard.sh")
		})
	}
}
