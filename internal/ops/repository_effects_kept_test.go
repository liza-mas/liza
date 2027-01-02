package ops

import (
	"bytes"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// Work saved while paused survives the resume, and the printed commands are
// what removes the artifacts.
func TestDrainRetainedRepositoryEffects_WarnsWithCommandsAndDeletesNothing(t *testing.T) {
	projectRoot, _ := repositoryEffectFixture(t)
	if _, err := Pause(projectRoot, "contain", "human"); err != nil {
		t.Fatal(err)
	}
	if _, err := CancelTask(projectRoot, "task-1", "No longer needed", "orchestrator-1"); err != nil {
		t.Fatal(err)
	}
	worktree := filepath.Join(projectRoot, paths.WorktreesDirName, "task-1")
	saved := filepath.Join(worktree, "saved.txt")
	if err := os.WriteFile(saved, []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if retainedRepositoryEffectCount(t, projectRoot) == 0 {
		t.Fatal("paused cancel retained nothing")
	}
	var logged bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(previous) })
	if _, err := Resume(projectRoot, "human"); err != nil {
		t.Fatal(err)
	}
	log.SetOutput(previous)

	if _, err := os.Stat(saved); err != nil {
		t.Fatalf("resume deleted work saved while paused: %v", err)
	}
	all := logged.String()
	for _, id := range []string{"task-1", "pred-1"} {
		if !taskBranchExists(t, projectRoot, id) || !strings.Contains(all, "branch -D '"+paths.TaskBranchPrefix+id+"'") {
			t.Fatalf("branch of %s not kept with its command: %s", id, all)
		}
	}
	if n := retainedRepositoryEffectCount(t, projectRoot); n != 0 {
		t.Fatalf("%d repository effects still retained", n)
	}

	// The printed commands, run as printed: saved work stops the worktree one.
	commands := printedCommands(t, all)
	worktreeCommand := ""
	for _, command := range commands {
		if strings.Contains(command, " worktree remove ") {
			worktreeCommand = command
		}
	}
	if worktreeCommand == "" || strings.Contains(all, "--force") {
		t.Fatalf("warnings = %s, want an unforced worktree command", all)
	}
	if err := exec.Command("sh", "-c", worktreeCommand).Run(); err == nil {
		t.Fatal("the printed command removed a checkout holding saved work")
	}
	if err := os.Remove(saved); err != nil {
		t.Fatal(err)
	}
	// Once the work is saved elsewhere they remove everything they name.
	for _, want := range []string{" worktree remove ", " branch -D "} {
		for _, command := range commands {
			if !strings.Contains(command, want) {
				continue
			}
			if out, err := exec.Command("sh", "-c", command).CombinedOutput(); err != nil {
				t.Fatalf("%s: %v: %s", command, err, out)
			}
		}
	}
	if worktreeDirExists(t, projectRoot, "task-1") || taskBranchExists(t, projectRoot, "task-1") || taskBranchExists(t, projectRoot, "pred-1") {
		t.Fatal("the printed commands left a worktree or branch")
	}
}

// printedCommands returns the Git commands of each warning line.
func printedCommands(t *testing.T, logged string) []string {
	t.Helper()
	var commands []string
	for _, line := range strings.Split(logged, "\n") {
		_, list, found := strings.Cut(line, "by running: ")
		if found {
			commands = append(commands, strings.Split(list, "; ")...)
		}
	}
	return commands
}

// A deleted folder still holds its branch through its registration.
func TestKeptRetainedEffect_ReleasesAMissingFolder(t *testing.T) {
	projectRoot, _ := repositoryEffectFixture(t)
	if err := os.RemoveAll(filepath.Join(projectRoot, paths.WorktreesDirName, "task-1")); err != nil {
		t.Fatal(err)
	}
	warning := keptRetainedEffect(projectRoot, &models.State{}, repositoryEffect{TaskID: "task-1", Kind: repositoryEffectWorktreeDir})
	for _, command := range printedCommands(t, warning) {
		if out, err := exec.Command("sh", "-c", command).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", command, err, out)
		}
	}
	testhelpers.MustGit(t, projectRoot, "branch", "-D", paths.TaskBranchPrefix+"task-1")
}

// A live task's next claim reuses the path and branch: no command may name them.
func TestKeptRetainedEffect_GivesNoCommandForALiveTask(t *testing.T) {
	projectRoot, _ := repositoryEffectFixture(t)
	warning := keptRetainedEffect(projectRoot, &models.State{}, repositoryEffect{TaskID: "task-1", Kind: repositoryEffectAttemptWorktree})
	if !strings.Contains(warning, "kept worktree") || strings.Contains(warning, "git -C") {
		t.Fatalf("warning = %q, want the kept artifacts and no command", warning)
	}
}
