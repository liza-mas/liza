package ops

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

func TestRetainedRepositoryEffect_LongTaskIDRetainsListsAndDrains(t *testing.T) {
	projectRoot := t.TempDir()
	testhelpers.SetupTestGitRepo(t, projectRoot)
	testhelpers.MustGit(t, projectRoot, "config", "--local", "core.longpaths", "true")
	statePath, _ := testhelpers.SetupLizaDir(t, projectRoot)
	taskID := "a" + strings.Repeat("x", 225)
	if err := paths.ValidateTaskID(taskID); err != nil {
		t.Fatalf("226-byte TaskID is invalid: %v", err)
	}
	state := testhelpers.CreateValidState()
	state.Tasks = []models.Task{testhelpers.BuildTaskByStatus(taskID, models.TaskStatusReady, time.Now().UTC())}
	testhelpers.WriteInitialState(t, statePath, state)
	branch := paths.TaskBranchPrefix + taskID
	// Git for Windows limits GIT_DIR in the checkout subprocess even
	// with core.longpaths. Cleanup needs only the registered worktree.
	worktree := filepath.Join(projectRoot, paths.WorktreesDirName, taskID)
	testhelpers.MustGit(t, projectRoot, "worktree", "add", "--no-checkout", "-b", branch, worktree, "integration")
	effect := repositoryEffect{TaskID: taskID, Kind: repositoryEffectAttemptWorktree}

	short := filepath.Base(repositoryEffectFile(projectRoot, repositoryEffect{TaskID: "task-1", Kind: effect.Kind}))
	if want := "0-attempt-worktree--task-1.json"; short != want {
		t.Fatalf("short record name = %q, want stable name %q", short, want)
	}
	longPath := repositoryEffectFile(projectRoot, effect)
	longName := filepath.Base(longPath)
	if _, kept, err := retainRepositoryEffect(projectRoot, effect); err != nil || !kept {
		t.Fatalf("retain long TaskID cleanup: kept=%v err=%v", kept, err)
	}
	if len(longName)+len(".lock.owner.json") > 255 || len(longName)+len(unreadableRepositoryEffectSuffix) > 255 {
		t.Fatalf("long record name %d bytes cannot fit lock owner and quarantine suffixes", len(longName))
	}
	if !strings.Contains(longName, "--~") {
		t.Fatalf("long record name %q lacks the non-TaskID hash discriminator", longName)
	}
	if longName == short {
		t.Fatal("long TaskID record collides with the short record")
	}

	records, warnings := listRetainedRepositoryEffects(projectRoot)
	if len(warnings) != 0 || len(records) != 1 || records[0].effect.TaskID != taskID {
		t.Fatalf("records=%d warnings=%v, want the long TaskID record", len(records), warnings)
	}
	if warnings := DrainRetainedRepositoryEffects(projectRoot); len(warnings) != 1 || !strings.Contains(warnings[0], branch) {
		t.Fatalf("drain long TaskID cleanup: %v, want one warning naming the branch", warnings)
	}
	if !worktreeDirExists(t, projectRoot, taskID) {
		t.Fatal("drain deleted the long TaskID worktree")
	}
	if exists, err := gitBranchExistsForEffectTest(projectRoot, branch); err != nil || !exists {
		t.Fatalf("long TaskID branch after drain: exists=%v err=%v, want kept", exists, err)
	}
	if records, warnings := listRetainedRepositoryEffects(projectRoot); len(warnings) != 0 || len(records) != 0 {
		t.Fatalf("records after drain=%d warnings=%v, want empty", len(records), warnings)
	}
}

func gitBranchExistsForEffectTest(projectRoot, branch string) (bool, error) {
	return git.New(projectRoot).BranchExists(branch)
}

func TestRepositoryEffectFile_LongHashDiscriminatorIsOutsideTaskIDCharset(t *testing.T) {
	shortID := "a" + strings.Repeat("x", 210)
	longID := "a" + strings.Repeat("x", 225)
	shortPath := repositoryEffectFile(t.TempDir(), repositoryEffect{TaskID: shortID, Kind: repositoryEffectAttemptWorktree})
	longPath := repositoryEffectFile(t.TempDir(), repositoryEffect{TaskID: longID, Kind: repositoryEffectAttemptWorktree})
	if filepath.Base(shortPath) == filepath.Base(longPath) {
		t.Fatal("hashed long TaskID collides with a legal short TaskID record")
	}
	if err := paths.ValidateTaskID("~" + strings.Repeat("0", 64)); err == nil {
		t.Fatal("hash discriminator unexpectedly belongs to the legal TaskID charset")
	}
}

func TestRepositoryEffectRecordLockWritesOwnerMetadataForLongNames(t *testing.T) {
	for _, tc := range []struct {
		name string
		base string
	}{
		{"short", "0-attempt-worktree--task-1.json"},
		{"owner-temp-boundary", "0-attempt-worktree--" + strings.Repeat("a", 214) + ".json"},
		{"raw-long-record", strings.Repeat("r", 240) + ".json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recordPath := filepath.Join(t.TempDir(), tc.base)
			err := withRepositoryEffectRecordLock(recordPath, func() error {
				lockDir := filepath.Join(filepath.Dir(recordPath), ".locks")
				entries, err := os.ReadDir(lockDir)
				if err != nil {
					t.Fatalf("read lock directory: %v", err)
				}
				for _, entry := range entries {
					if !strings.HasSuffix(entry.Name(), ".lock.owner.json") {
						continue
					}
					data, err := os.ReadFile(filepath.Join(lockDir, entry.Name()))
					if err != nil {
						t.Fatalf("read lock owner metadata: %v", err)
					}
					var owner struct {
						PID       int    `json:"pid"`
						Operation string `json:"operation"`
					}
					if err := json.Unmarshal(data, &owner); err != nil {
						t.Fatalf("decode lock owner metadata: %v", err)
					}
					if owner.PID != os.Getpid() || owner.Operation != "repository-cleanup" {
						t.Fatalf("unexpected lock owner PID/operation: %d/%q", owner.PID, owner.Operation)
					}
					return nil
				}
				t.Fatal("lock owner metadata missing while repository cleanup lock is held")
				return nil
			})
			if err != nil {
				t.Fatalf("acquire repository cleanup lock: %v", err)
			}
		})
	}
}
