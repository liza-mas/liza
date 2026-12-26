//go:build !windows

package ops

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// nestedAdmitRootEnv names the project TestNestedAdmitProcess admits for.
const nestedAdmitRootEnv = "OPS_NESTED_ADMIT_ROOT"

// nestedAdmitRefusedExit is TestNestedAdmitProcess's exit code when admit
// refused, so no fixture command's own code reads as a refusal.
const nestedAdmitRefusedExit = 97

// TestNestedAdmitProcess is not a test: it is the admit process the tests of
// this file start from a command that already runs in an admission slot.
func TestNestedAdmitProcess(t *testing.T) {
	root := os.Getenv(nestedAdmitRootEnv)
	if root == "" {
		return
	}
	code, err := RunAdmitted(root, AdmitInput{Argv: flag.Args(), MaxWait: time.Second, Stdout: os.Stdout, Stderr: os.Stderr})
	if err != nil {
		fmt.Fprintln(os.Stderr, "nested admit refused:", err)
		code = nestedAdmitRefusedExit
	}
	os.Exit(code)
}

// fixtureEnv is the whole environment of a process these tests start: nothing
// else of the host's reaches it or its output (GUARDRAILS G1.4).
func fixtureEnv(home string) []string {
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}
}

// nestedAdmit is the shell command running `admit -- sh -c script word` in a
// process of its own, with a fixture environment and the claim its caller
// passed; word carries the class match. script holds no single quote. The text
// names PATH without its value, because failure messages show it.
func nestedAdmit(t *testing.T, root, script, word string) string {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	claim := brand.EnvName(admissionHeldEnvSuffix)
	return fmt.Sprintf(`env -i PATH="$PATH" HOME='%s' %s="${%s-}" %s='%s' '%s' '-test.run=^TestNestedAdmitProcess$' -- sh -c '%s' %s`,
		root, claim, claim, nestedAdmitRootEnv, root, binary, script, word)
}

// TestNestedAdmitRunsInItsHoldersSlot pins issue #239: an admit started by a
// command that already holds the class waited for a slot its own caller kept.
func TestNestedAdmitRunsInItsHoldersSlot(t *testing.T) {
	const class = "nested"
	holders := []struct {
		name string
		// run starts the nested admit from a command holding class, whose
		// max_concurrent is limit, and returns the project it ran in.
		run func(t *testing.T, limit int, marker string) string
	}{
		{"canonical submit", func(t *testing.T, limit int, marker string) string {
			scenario := admissionSubmitScenario(t, "sh ../../nested.sh\n", 60, models.AdmissionLimit{Class: class, MaxConcurrent: limit, Match: []string{"boundary_test"}})
			script := nestedAdmit(t, scenario.Root, "echo ran > "+marker, "boundary_test")
			if err := os.WriteFile(filepath.Join(scenario.Root, "nested.sh"), []byte(script+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := SubmitForReviewWithAuthority(scenario.Root, scenario.TaskID, scenario.Commit, scenario.Authority); err != nil {
				t.Errorf("submit: %v", err)
			}
			return scenario.Root
		}},
		{"deferred probe", func(t *testing.T, limit int, marker string) string {
			shortAdmissionSlotPoll(t)
			f := newDVFixture(t, map[string]string{"value.txt": "ok\n"})
			f.merge("task-1", map[string]string{"a.txt": "a\n"}, dvCommand(nestedAdmit(t, f.root, "echo ran > "+marker, "value.txt"), 60))
			f.modify(func(state *models.State) {
				state.Config.AdmissionLimits = []models.AdmissionLimit{{Class: class, MaxConcurrent: limit, Match: []string{"value.txt"}}}
			})
			if batch := onlyBatch(t, f.run(false)); batch.Status != models.DeferredValidationBatchPassed {
				t.Errorf("batch %s: %+v", batch.Status, batch.Results)
			}
			return f.root
		}},
		{"outer admit", func(t *testing.T, limit int, marker string) string {
			root := setupAdmitProject(t, testAdmissionLimit(class, limit))
			var stderr strings.Builder
			code, err := RunAdmitted(root, AdmitInput{Argv: admitShell(nestedAdmit(t, root, "echo ran > "+marker, "heavy")), MaxWait: time.Second, Stderr: &stderr})
			if err != nil || code != 0 {
				t.Errorf("outer admit: code=%d err=%v stderr=%s", code, err, stderr.String())
			}
			return root
		}},
	}
	for _, holder := range holders {
		for _, limit := range []int{1, 2, 3} {
			t.Run(fmt.Sprintf("%s, max %d", holder.name, limit), func(t *testing.T) {
				marker := filepath.Join(t.TempDir(), "ran")

				root := holder.run(t, limit, marker)

				if _, err := os.Stat(marker); err != nil {
					t.Errorf("the nested command did not run: %v", err)
				}
				// A slot's lock file appears when it is first tried, so a
				// second one means the nested run asked for its own.
				tried, err := filepath.Glob(filepath.Join(paths.New(root).AdmissionSlotsDir(), class, "slot-*.lock"))
				if err != nil {
					t.Fatal(err)
				}
				if len(tried) != 1 {
					t.Errorf("slots tried = %d, want only the holder's", len(tried))
				}
			})
		}
	}
}

// classA and classB are two one-slot classes no path of these tests matches.
var (
	classA = models.AdmissionLimit{Class: "a", MaxConcurrent: 1, Match: []string{"%class-a%"}}
	classB = models.AdmissionLimit{Class: "b", MaxConcurrent: 1, Match: []string{"%class-b%"}}
)

// setAdmissionClaim makes this process one that a command holding slots
// started, as far as an admit can tell.
func setAdmissionClaim(t *testing.T, slots *admissionSlots) {
	t.Helper()
	name := brand.EnvName(admissionHeldEnvSuffix)
	env := slots.environment(nil)
	if len(env) != 1 {
		t.Fatalf("held slots give %d variables, want the claim alone", len(env))
	}
	t.Setenv(name, strings.TrimPrefix(env[0], name+"="))
}

// writeScript stores script in a file, so an outer command's text does not
// carry the class matches of the ones it nests, and returns `sh <file>`.
func writeScript(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "nested.sh")
	if err := os.WriteFile(path, []byte(script+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return "sh " + path
}

func waitForPID(t *testing.T, path string) int {
	t.Helper()
	pid, err := strconv.Atoi(waitForLine(t, path))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	return pid
}

// Every claim but the first names no live hold of the class the command needs,
// so the command must queue behind the class's current holder.
func TestNestedAdmitHonorsOnlyALiveClaimOnItsClass(t *testing.T) {
	for _, tc := range []struct {
		name string
		// claim fills class A of root and sets the claim under test.
		claim func(t *testing.T, root string)
		runs  bool
	}{
		{"live hold", func(t *testing.T, root string) {
			setAdmissionClaim(t, holdAdmissionSlots(t, root, classA))
		}, true},
		{"another class", func(t *testing.T, root string) {
			holdAdmissionSlots(t, root, classA)
			setAdmissionClaim(t, holdAdmissionSlots(t, root, classB))
		}, false},
		{"another project", func(t *testing.T, root string) {
			holdAdmissionSlots(t, root, classA)
			held := holdAdmissionSlots(t, setupAdmitProject(t, classA), classA)
			// Only the project may tell the two holds apart.
			own := admissionSlotPath(filepath.Join(paths.New(root).AdmissionSlotsDir(), classA.Class), 0) + admissionGenerationFileSuffix
			if err := os.WriteFile(own, []byte(held.held[0].claim.Generation), 0o600); err != nil {
				t.Fatal(err)
			}
			setAdmissionClaim(t, held)
		}, false},
		{"slot retaken by a new holder", func(t *testing.T, root string) {
			first := holdAdmissionSlots(t, root, classA)
			setAdmissionClaim(t, first)
			first.release()
			holdAdmissionSlots(t, root, classA)
		}, false},
		{"unreadable claim", func(t *testing.T, root string) {
			holdAdmissionSlots(t, root, classA)
			t.Setenv(brand.EnvName(admissionHeldEnvSuffix), "{")
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := setupAdmitProject(t, classA, classB)
			tc.claim(t, root)

			code, err := RunAdmitted(root, AdmitInput{Argv: admitShell("exit 3", "%class-a%"), MaxWait: 0})

			if tc.runs {
				if err != nil || code != 3 {
					t.Fatalf("code=%d err=%v, want the command run in its holder's slot", code, err)
				}
				return
			}
			var wait *AdmissionSlotWaitError
			if !errors.As(err, &wait) || wait.Class != classA.Class {
				t.Fatalf("code=%d err=%v, want a full-class refusal for %s", code, err, classA.Class)
			}
		})
	}
}

// A freed slot is taken the ordinary way: the old claim vouches for nothing.
func TestNestedAdmitTakesASlotItsHolderReleased(t *testing.T) {
	root := setupAdmitProject(t, classA)
	held := holdAdmissionSlots(t, root, classA)
	stale := held.held[0].claim
	setAdmissionClaim(t, held)
	held.release()

	copied := filepath.Join(t.TempDir(), "generation")
	slot := admissionSlotPath(filepath.Join(stale.SlotsDir, stale.Class), 0)
	code, err := RunAdmitted(root, AdmitInput{Argv: admitShell(`cat "$1" > "$2"`, "%class-a%", slot+admissionGenerationFileSuffix, copied), MaxWait: 0})

	if err != nil || code != 0 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	generation, err := os.ReadFile(copied)
	if err != nil {
		t.Fatal(err)
	}
	if len(generation) == 0 || string(generation) == stale.Generation {
		t.Fatal("the command ran under the released hold instead of one of its own")
	}
}

func TestAdmissionSlotIsNotTakenWithoutAGeneration(t *testing.T) {
	root := setupAdmitProject(t, classA)
	holdAdmissionSlots(t, root, classA).release() // Creates the class directory.
	path := admissionSlotPath(filepath.Join(paths.New(root).AdmissionSlotsDir(), classA.Class), 0) + admissionGenerationFileSuffix
	// GIVEN a generation file that cannot be replaced
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "occupied"), 0o755); err != nil {
		t.Fatal(err)
	}

	err := (&admissionSlots{deadline: time.Now()}).acquire(context.Background(), root, []models.AdmissionLimit{classA})

	if err == nil || !strings.Contains(err.Error(), "admission slot generation not written") {
		t.Fatalf("err=%v, want the acquisition refused", err)
	}
	if !slotFree(t, root, classA.Class, 0) {
		t.Fatal("the refused acquisition kept its slot")
	}
}

func TestAdmissionGenerationReplacesALinkInsteadOfFollowingIt(t *testing.T) {
	root := setupAdmitProject(t, classA)
	holdAdmissionSlots(t, root, classA).release()
	path := admissionSlotPath(filepath.Join(paths.New(root).AdmissionSlotsDir(), classA.Class), 0) + admissionGenerationFileSuffix
	target := filepath.Join(t.TempDir(), "target")
	if err := errors.Join(os.WriteFile(target, []byte("kept"), 0o600), os.Remove(path), os.Symlink(target, path)); err != nil {
		t.Fatal(err)
	}

	holdAdmissionSlots(t, root, classA)

	if content, err := os.ReadFile(target); err != nil || string(content) != "kept" {
		t.Fatalf("the link's target was written through (err %v)", err)
	}
}

// The holder keeps its slot after a nested admit fails to get another class.
func TestNestedAdmitWaitsOnlyForTheClassItsHolderLacks(t *testing.T) {
	root := setupAdmitProject(t, classA, classB)
	setAdmissionClaim(t, holdAdmissionSlots(t, root, classA))
	holdAdmissionSlots(t, root, classB)

	code, err := RunAdmitted(root, AdmitInput{Argv: admitShell("exit 0", "%class-a%", "%class-b%"), MaxWait: 0})

	var wait *AdmissionSlotWaitError
	if !errors.As(err, &wait) || wait.Class != classB.Class {
		t.Fatalf("code=%d err=%v, want a full-class refusal for %s", code, err, classB.Class)
	}
	if slotFree(t, root, classA.Class, 0) {
		t.Fatal("the nested refusal released its holder's slot")
	}
}

// Stopping a canonical batch kills its process group and then frees its slots,
// so no command below a nested admit may be outside that group.
func TestStoppedBatchLeavesNoNestedCommandRunning(t *testing.T) {
	both := "%class-a% %class-b%"
	for _, tc := range []struct {
		name string
		// chain wraps the innermost admit, given as a command.
		chain func(t *testing.T, root, innermost string) string
	}{
		{"mixed classes", func(_ *testing.T, _, innermost string) string { return innermost }},
		{"through an admit matching no class", func(t *testing.T, root, innermost string) string {
			return nestedAdmit(t, root, writeScript(t, innermost), "")
		}},
		{"through an admit matching only the other class", func(t *testing.T, root, innermost string) string {
			return nestedAdmit(t, root, writeScript(t, innermost), "%class-b%")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := setupAdmitProject(t, classA, classB)
			held := holdAdmissionSlots(t, root, classA)
			pidFile := filepath.Join(t.TempDir(), "pid")
			command := tc.chain(t, root, nestedAdmit(t, root, "echo $$ > "+pidFile+"; exec sleep 3600", both)) // Outlasts every wait below.
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := executeAcceptanceCommandsWith(ctx, "task-1", t.TempDir(), []string{command}, nil, 120, nil, held)
				done <- err
			}()

			// GIVEN the innermost command running with both classes held
			pollUntil(t, "the innermost command starts", func() bool {
				select {
				case err := <-done:
					t.Fatalf("the batch ended before its command started: %v", err)
				default:
				}
				_, err := os.Stat(pidFile)
				return err == nil
			})
			pid := waitForPID(t, pidFile)
			if slotFree(t, root, classB.Class, 0) {
				t.Fatal("the class the holder lacks is not held")
			}

			// WHEN the batch is stopped
			cancel()
			if err := <-done; err == nil {
				t.Fatal("the stopped batch passed")
			}

			// THEN the command is gone and the class it added is free
			pollUntil(t, "the innermost command is killed", func() bool { return !processAlive(pid) })
			pollUntil(t, "the added class frees", func() bool { return slotFree(t, root, classB.Class, 0) })
		})
	}
}

// Slots follow the command (ADR-0209 §6) through a nested admit too: its own
// slot must not take the place of the descriptors it inherited.
func TestNestedCommandKeepsEverySlotWhenItsHoldersAreKilled(t *testing.T) {
	root := setupAdmitProject(t, classA, classB)
	dir := t.TempDir()
	admitPID, commandPID, proceed := filepath.Join(dir, "admit"), filepath.Join(dir, "command"), filepath.Join(dir, "proceed")
	leaf := writeScript(t, "echo $$ > "+commandPID+"; "+testhelpers.ShellPoll("[ -e "+proceed+" ]"))
	// exec leaves no shell between the two admits to keep a descriptor open.
	middle := writeScript(t, "echo $$ > "+admitPID+"; exec "+nestedAdmit(t, root, leaf, "%class-a% %class-b%"))
	holder := exec.Command("sh", "-c", "exec "+nestedAdmit(t, root, middle, "%class-a%"))
	holder.Env = fixtureEnv(root)
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = holder.Process.Kill() })
	command, nested := waitForPID(t, commandPID), waitForPID(t, admitPID)

	// WHEN both admits are killed, the holder first so that it reaps nothing
	_ = holder.Process.Kill()
	_ = holder.Wait()
	if err := syscall.Kill(nested, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	pollUntil(t, "the nested admit is gone", func() bool { return !processAlive(nested) })

	// THEN the command still holds both classes, until it exits
	if !processAlive(command) {
		t.Fatal("the command died with its admits")
	}
	for _, class := range []string{classA.Class, classB.Class} {
		if slotFree(t, root, class, 0) {
			t.Errorf("class %s freed while the command still ran", class)
		}
	}
	if err := os.WriteFile(proceed, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, class := range []string{classA.Class, classB.Class} {
		pollUntil(t, "class "+class+" frees after the command exits", func() bool { return slotFree(t, root, class, 0) })
	}
}

// A nested admit cannot reap the group it shares, so a descendant its command
// leaves behind keeps the slot the admit took.
func TestNestedAdmitLeavesItsOwnSlotWithALingeringDescendant(t *testing.T) {
	root := setupAdmitProject(t, classA, classB)
	held := holdAdmissionSlots(t, root, classA)
	dir := t.TempDir()
	pidFile, proceed := filepath.Join(dir, "pid"), filepath.Join(dir, "proceed")
	script := writeScript(t, testhelpers.ShellPoll("[ -e "+proceed+" ]")+" & echo $! > "+pidFile)
	admit := exec.Command("sh", "-c", nestedAdmit(t, root, script, "%class-b%"))
	admit.Env, admit.ExtraFiles = held.environment(fixtureEnv(root)), held.files()

	if err := admit.Run(); err != nil {
		t.Fatalf("nested admit: %v", err)
	}

	if pid := waitForPID(t, pidFile); !processAlive(pid) {
		t.Fatal("the descendant did not outlive its command")
	}
	if slotFree(t, root, classB.Class, 0) {
		t.Fatal("the slot freed while a descendant still ran in it")
	}
	if err := os.WriteFile(proceed, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	pollUntil(t, "the slot frees after the descendant exits", func() bool { return slotFree(t, root, classB.Class, 0) })
}

func TestNestedAdmitForwardsASignalToItsCommand(t *testing.T) {
	root := setupAdmitProject(t, classA)
	setAdmissionClaim(t, holdAdmissionSlots(t, root, classA))
	started := filepath.Join(t.TempDir(), "started")
	signals := make(chan os.Signal, 1)
	done := runAdmittedAsync(root, AdmitInput{
		Argv:    admitShell(`trap "exit 5" TERM; echo > "$1"; `+testhelpers.ShellPoll("false"), "%class-a%", started),
		Signals: signals,
	})
	waitForLine(t, started)

	signals <- syscall.SIGTERM

	if outcome := <-done; outcome.err != nil || outcome.code != 5 {
		t.Fatalf("code=%d err=%v, want the command's own exit on the signal", outcome.code, outcome.err)
	}
}

// Passing the claim must not cost a command the PWD of its own directory. awk
// compares the value it was started with, which a shell would first correct.
func TestAdmittedCommandGetsItsDirectoryAsPWD(t *testing.T) {
	root := setupAdmitProject(t, classA)
	dir := t.TempDir()
	t.Setenv("PWD", root)

	code, err := RunAdmitted(root, AdmitInput{Argv: []string{"awk", `BEGIN { exit ENVIRON["PWD"] != ARGV[1] }`, dir}, Dir: dir})

	if err != nil || code != 0 {
		t.Fatalf("code=%d err=%v, want PWD to name the command's directory", code, err)
	}
}

// The engine vouches only for slots it holds, not for a claim it was started
// with.
func TestCanonicalCommandWithoutASlotSeesNoClaim(t *testing.T) {
	name := brand.EnvName(admissionHeldEnvSuffix)
	t.Setenv(name, "[]")
	command := fmt.Sprintf(`test -z "${%s+set}"`, name)

	if _, err := executeAcceptanceCommandsWith(context.Background(), "task-1", t.TempDir(), []string{command}, nil, 60, nil, nil); err != nil {
		t.Fatal("the command inherited the engine's own claim variable")
	}
}
