package ops

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/pipeline"
	"github.com/liza-mas/liza/internal/testhelpers"
)

const planningAcceptanceRef = "specs/plans/child.md#Task One"

func setupPlanningAcceptanceSubmission(t *testing.T, suffix string, legacy bool) (string, string, string, string, *db.Blackboard) {
	t.Helper()
	root, taskID, _, previousAgent, bb := setupSuccessfulSubmitScenario(t)
	g := git.New(root)
	wt := g.GetWorktreePath(taskID)
	base := testhelpers.MustGit(t, root, "rev-parse", "integration")
	document := fmt.Sprintf("# Plan\n\n## Source References\n\nSource revision: %q\n\n### Direct References\n\n- \"source\": \"README.md#Test\"\n\n### Obligation Coverage\n\n- \"AC-retention\" -> \"source\"\n\n## Task One\n\n### Acceptance Contract\n\n```json\n{\"version\":1,\"manifest\":\"acceptance/future.json\",\"obligations\":[\"AC-retention\"],\"validation\":[\"node --version\",\"node --test tests/future.test.mjs\"]}\n```\n", base) + suffix
	if legacy {
		document = "# Plan\n\n## Task One\n\nLegacy allocation without an acceptance declaration.\n"
	}
	path := filepath.Join(wt, "specs/plans/child.md")
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(document), 0644); err != nil {
		t.Fatal(err)
	}
	testhelpers.MustGit(t, wt, "add", "specs/plans/child.md")
	testhelpers.MustGit(t, wt, "commit", "-m", "Declare future coding acceptance")
	commit := testhelpers.MustGit(t, wt, "rev-parse", "HEAD")
	agentID := "code-planner-1"
	if err := bb.Modify(func(state *models.State) error {
		task := state.FindTask(taskID)
		task.Type = models.TaskTypePlanning
		task.RolePair = "code-planning-pair"
		task.Status = models.TaskStatusCodePlanning
		task.AssignedTo = &agentID
		task.History[0].Agent = &agentID
		task.Output = []models.OutputEntry{{
			Desc: "Retain work", DoneWhen: "Retention proof passes", Scope: "Owned future source, tests and manifest",
			SpecRef: "README.md", PlanRef: planningAcceptanceRef,
			Validation: []string{"node --version", "node --test tests/future.test.mjs"},
		}}
		agent := state.Agents[previousAgent]
		delete(state.Agents, previousAgent)
		state.Agents[agentID] = agent
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return root, taskID, commit, agentID, bb
}

// A plan whose output was never registered would merge without creating its
// children, so submission refuses it and names the command that registers it.
func TestSubmitForReview_PlanningTaskWithoutOutput(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// empty leaves the task without output entries.
		empty func(t *testing.T, root, taskID, agentID string, bb *db.Blackboard)
	}{
		{name: "never registered", empty: func(t *testing.T, _, taskID, _ string, bb *db.Blackboard) {
			if err := bb.Modify(func(state *models.State) error {
				state.FindTask(taskID).Output = nil
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "registered empty", empty: func(t *testing.T, root, taskID, agentID string, _ *db.Blackboard) {
			if err := SetTaskOutput(root, &SetTaskOutputInput{TaskID: taskID, AgentID: agentID, Output: []models.OutputEntry{}}); err != nil {
				t.Fatalf("SetTaskOutput(empty) error = %v", err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// GIVEN a committed plan whose task holds no output entry
			root, taskID, commit, agentID, bb := setupPlanningAcceptanceSubmission(t, "", true)
			state, err := bb.Read()
			if err != nil {
				t.Fatal(err)
			}
			entries := state.FindTask(taskID).Output
			tc.empty(t, root, taskID, agentID, bb)
			statePath := paths.New(root).StatePath()
			before, err := os.ReadFile(statePath)
			if err != nil {
				t.Fatal(err)
			}

			// WHEN the planner submits it
			_, err = SubmitForReview(root, taskID, commit, agentID)

			// THEN the refusal is correctable, names the command and changes nothing
			requireEmptyOutputRefusal(t, err, taskID)
			after, err := os.ReadFile(statePath)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Fatal("the refused submission changed the state")
			}

			// AND registering the output makes the same commit submittable
			if err := SetTaskOutput(root, &SetTaskOutputInput{TaskID: taskID, AgentID: agentID, Output: entries}); err != nil {
				t.Fatalf("SetTaskOutput() error = %v", err)
			}
			if _, err := SubmitForReview(root, taskID, commit, agentID); err != nil {
				t.Fatalf("SubmitForReview() after registration error = %v", err)
			}
		})
	}
}

func requireEmptyOutputRefusal(t *testing.T, err error, taskID string) {
	t.Helper()
	var refusal *LifecycleError
	if !errors.As(err, &refusal) {
		t.Fatalf("SubmitForReview() error = %v, want a lifecycle refusal", err)
	}
	if refusal.Outcome.Outcome != models.LifecycleInvalidInput || refusal.Outcome.SafeAction != string(LifecycleSafeActionCorrectInput) || refusal.Outcome.Effects != string(LifecycleEffectsNone) {
		t.Fatalf("refusal = %+v, want INVALID_INPUT, correct_input and no effects", refusal.Outcome)
	}
	if !strings.Contains(err.Error(), "output[]") || !strings.Contains(err.Error(), "set-task-output "+taskID) {
		t.Fatalf("refusal %q does not name the empty output[] and the set-task-output command", err)
	}
}

// Empty output is refused by what the role pair feeds, not by its task type or
// by whether the follow-up may currently run.
func TestSubmitForReview_EmptyOutputByRolePair(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, rolePair, status, agentID string
		taskType                        models.TaskType
		noFollowUp, refused             bool
	}{
		{name: "many-to-one source", rolePair: "us-writing-pair", status: "WRITING_US", agentID: "us-writer-1", taskType: models.TaskTypePlanning},
		{name: "pair with a clean state", rolePair: "integration-pair", status: "ANALYZING_INTEGRATION", agentID: "integration-analyst-1", taskType: models.TaskTypePlanning},
		{name: "architecture whose follow-up is suppressed", rolePair: "architecture-pair", status: "ARCHITECTING", agentID: "architect-1", taskType: models.TaskTypeArchitecture, noFollowUp: true, refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, taskID, commit, plannerID, bb := setupPlanningAcceptanceSubmission(t, "", true)
			if err := bb.Modify(func(state *models.State) error {
				state.Config.NoFollowUp = tc.noFollowUp
				task := state.FindTask(taskID)
				task.Type, task.RolePair, task.Status, task.Output = tc.taskType, tc.rolePair, models.TaskStatus(tc.status), nil
				task.AssignedTo, task.History[0].Agent = &tc.agentID, &tc.agentID
				state.Agents[tc.agentID] = state.Agents[plannerID]
				delete(state.Agents, plannerID)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			_, err := SubmitForReview(root, taskID, commit, tc.agentID)
			if tc.refused {
				requireEmptyOutputRefusal(t, err, taskID)
			} else if err != nil {
				t.Fatalf("SubmitForReview() error = %v, want empty output admitted", err)
			}
		})
	}
}

func TestRequireRegisteredOutput_ShippedRolePairs(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	testhelpers.SetupPipelineConfig(t, root)
	resolver, config, err := loadResolver(root)
	if err != nil {
		t.Fatal(err)
	}
	refuses := map[string]bool{
		"epic-planning-main-pair": true, "epic-planning-pair": true,
		"code-planning-main-pair": true, "code-planning-pair": true,
		"architecture-main-pair": true, "architecture-pair": true,
		"us-writing-pair": false, "coding-pair": false,
		"slice-integration-pair": false, "integration-pair": false, "deep-review-pair": false,
	}
	if len(refuses) != len(config.Pipeline.RolePairs) {
		t.Fatalf("the table names %d role pairs, the shipped pipeline has %d", len(refuses), len(config.Pipeline.RolePairs))
	}
	for rolePair, want := range refuses {
		err := requireRegisteredOutput(resolver, &models.Task{ID: "task-1", RolePair: rolePair})
		var refusal *PreconditionError
		if got := errors.As(err, &refusal); got != want || (err != nil) != want {
			t.Errorf("%s with empty output: error = %v, want refused = %t", rolePair, err, want)
		}
		if err := requireRegisteredOutput(resolver, &models.Task{ID: "task-1", RolePair: rolePair, Output: []models.OutputEntry{{}}}); err != nil {
			t.Errorf("%s with one entry: error = %v, want admitted", rolePair, err)
		}
	}
}

func TestRequireRegisteredOutput_PairWithoutTransitions(t *testing.T) {
	t.Parallel()
	// GIVEN a custom pipeline that ends at architecture
	root := t.TempDir()
	testhelpers.SetupPipelineConfig(t, root)
	_, config, err := loadResolver(root)
	if err != nil {
		t.Fatal(err)
	}
	config.Pipeline.PipelineTransitions = nil
	// WHEN an architecture task holds no output THEN nothing consumes it
	if err := requireRegisteredOutput(pipeline.NewResolver(config), &models.Task{ID: "task-1", RolePair: "architecture-pair"}); err != nil {
		t.Fatalf("error = %v, want admitted", err)
	}
}

func TestSubmitForReview_PlanningOutputAcceptance(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		suffix      string
		legacy      bool
		reverse     bool
		fixWorktree bool
		wantError   string
	}{
		{name: "trailing prose", suffix: "\nRun from the child worktree root.\n", wantError: "unexpected content after JSON fence"},
		{name: "uncommitted repair", suffix: "\nRun from the child worktree root.\n", fixWorktree: true, wantError: "unexpected content after JSON fence"},
		{name: "sibling heading", suffix: "\n### Execution notes\n\nRun from the child worktree root.\n"},
		{name: "legacy", legacy: true},
		{name: "ordered command mismatch", reverse: true, wantError: "ordered validation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, taskID, commit, agentID, bb := setupPlanningAcceptanceSubmission(t, tc.suffix, tc.legacy)
			if tc.fixWorktree {
				path := filepath.Join(git.New(root).GetWorktreePath(taskID), "specs/plans/child.md")
				content, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				fixed := strings.Replace(string(content), tc.suffix, "\n### Execution notes\n"+tc.suffix, 1)
				if err := os.WriteFile(path, []byte(fixed), 0644); err != nil {
					t.Fatal(err)
				}
			}
			if tc.reverse {
				if err := bb.Modify(func(state *models.State) error {
					state.FindTask(taskID).Output[0].Validation = []string{"node --test tests/future.test.mjs", "node --version"}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			// Integration advancement makes an unintended preflight rebase observable.
			if err := os.WriteFile(filepath.Join(root, "integration-new.txt"), []byte("new\n"), 0644); err != nil {
				t.Fatal(err)
			}
			testhelpers.MustGit(t, root, "add", "integration-new.txt")
			testhelpers.MustGit(t, root, "commit", "-m", "Advance integration")
			before, err := bb.Read()
			if err != nil {
				t.Fatal(err)
			}
			result, err := SubmitForReview(root, taskID, commit, agentID)
			after, readErr := bb.Read()
			if readErr != nil {
				t.Fatal(readErr)
			}
			if tc.wantError != "" {
				testhelpers.RequireErrorContains(t, err, tc.wantError)
				if result != nil || !reflect.DeepEqual(before, after) {
					t.Fatal("invalid child declaration changed submission state")
				}
				head := testhelpers.MustGit(t, git.New(root).GetWorktreePath(taskID), "rev-parse", "HEAD")
				if head != commit {
					t.Fatal("invalid child declaration rebased the worktree")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if result == nil || after.FindTask(taskID).Status != models.TaskStatusCodingPlanToReview {
				t.Fatal("valid planning output was not submitted")
			}
			for _, path := range []string{"acceptance/future.json", "tests/future.test.mjs"} {
				if _, err := os.Stat(filepath.Join(git.New(root).GetWorktreePath(taskID), path)); !os.IsNotExist(err) {
					t.Fatalf("planning submission materialized future file %s: %v", path, err)
				}
			}
		})
	}
}

func TestSubmitForReview_PlanningOutputAcceptanceAfterRebase(t *testing.T) {
	t.Parallel()
	root, taskID, commit, agentID, bb := setupPlanningAcceptanceSubmission(t, "", false)
	// Integration incorporates the valid declaration, then changes it while the
	// planner's committed candidate still contains the valid original section.
	testhelpers.MustGit(t, root, "cherry-pick", commit)
	path := filepath.Join(root, "specs/plans/child.md")
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(content, []byte("\nUnexpected prose after the fence.\n")...), 0644); err != nil {
		t.Fatal(err)
	}
	testhelpers.MustGit(t, root, "add", "specs/plans/child.md")
	testhelpers.MustGit(t, root, "commit", "-m", "Change declaration on integration")

	result, err := SubmitForReview(root, taskID, commit, agentID)
	testhelpers.RequireErrorContains(t, err, "unexpected content after JSON fence")
	state, err := bb.Read()
	if err != nil {
		t.Fatal(err)
	}
	if result != nil || state.FindTask(taskID).Status != models.TaskStatusCodePlanning || state.FindTask(taskID).ReviewCommit != nil {
		t.Fatal("malformed post-rebase declaration was submitted")
	}
	if lifecycle := state.FindTask(taskID).Lifecycle; lifecycle != nil && lifecycle.Preparation != nil {
		t.Fatal("post-rebase refusal stranded its submission preparation")
	}
	head := testhelpers.MustGit(t, git.New(root).GetWorktreePath(taskID), "rev-parse", "HEAD")
	if head == commit {
		t.Fatal("test did not exercise a changed post-rebase candidate")
	}
}

func TestSubmitForReview_PlanningOutputChangedBeforeCommit(t *testing.T) {
	root, taskID, commit, agentID, bb := setupPlanningAcceptanceSubmission(t, "", false)
	previousHook := submitReviewBeforeModifyTestHook
	t.Cleanup(func() { submitReviewBeforeModifyTestHook = previousHook })
	submitReviewBeforeModifyTestHook = func() {
		if err := bb.Modify(func(state *models.State) error {
			state.FindTask(taskID).Output[0].Scope = "Changed allocation after candidate checks"
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	result, err := SubmitForReview(root, taskID, commit, agentID)
	testhelpers.RequireErrorContains(t, err, "planning output changed during submission")
	state, err := bb.Read()
	if err != nil {
		t.Fatal(err)
	}
	task := state.FindTask(taskID)
	if result != nil || task.Status != models.TaskStatusCodePlanning || task.ReviewCommit != nil || task.AssignedTo == nil || *task.AssignedTo != agentID {
		t.Fatal("concurrent output change published a review boundary or released the planner")
	}
	if task.Output[0].Scope != "Changed allocation after candidate checks" {
		t.Fatal("submission overwrote the concurrent output change")
	}
	if task.Lifecycle != nil && task.Lifecycle.Preparation != nil {
		t.Fatal("output-change refusal stranded its submission preparation")
	}
}

const outputRefFragmentSection = "\n## Capability Two\n\nSecond capability.\n"

func TestSubmitForReview_OutputRefFragments(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		legacy    bool
		epicRef   string
		wantError string
	}{
		{name: "slug into strict carrier", epicRef: "specs/plans/child.md#capability-two", wantError: `eligible ATX heading "capability-two" is missing; the fragment must be the exact heading text, not a slug`},
		{name: "exact heading into strict carrier", epicRef: "specs/plans/child.md#Capability Two"},
		{name: "whole strict carrier", epicRef: "specs/plans/child.md"},
		{name: "slug into legacy file", legacy: true, epicRef: "specs/plans/child.md#task-one"},
		{name: "file absent from candidate", epicRef: "specs/epics/missing.md#capability-two"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// GIVEN a planner output whose epic_ref points into the committed candidate
			root, taskID, commit, agentID, bb := setupPlanningAcceptanceSubmission(t, outputRefFragmentSection, tc.legacy)
			if err := bb.Modify(func(state *models.State) error {
				state.FindTask(taskID).Output[0].EpicRef = tc.epicRef
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			before, err := bb.Read()
			if err != nil {
				t.Fatal(err)
			}

			// WHEN the planner submits
			result, err := SubmitForReview(root, taskID, commit, agentID)

			// THEN only an unresolvable strict fragment is refused, before any state change or rebase
			after, readErr := bb.Read()
			if readErr != nil {
				t.Fatal(readErr)
			}
			if tc.wantError == "" {
				if err != nil {
					t.Fatal(err)
				}
				if result == nil || after.FindTask(taskID).Status != models.TaskStatusCodingPlanToReview {
					t.Fatal("output with resolvable refs was not submitted")
				}
				return
			}
			testhelpers.RequireErrorContains(t, err, tc.wantError)
			testhelpers.RequireErrorContains(t, err, "output[0].epic_ref")
			if result != nil || !reflect.DeepEqual(before, after) {
				t.Fatal("unresolvable fragment changed submission state")
			}
			if head := testhelpers.MustGit(t, git.New(root).GetWorktreePath(taskID), "rev-parse", "HEAD"); head != commit {
				t.Fatal("unresolvable fragment rebased the worktree")
			}
		})
	}
}

func TestSubmitForReview_OutputRefFragmentAfterRebase(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		change    string
		wantError string
	}{
		{name: "heading removed", change: "## Capability 2", wantError: `eligible ATX heading "Capability Two" is missing`},
		{name: "heading duplicated", change: "## Capability Two\n\nDuplicate.\n\n## Capability Two", wantError: `eligible ATX heading "Capability Two" is ambiguous: 2 matches`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// GIVEN integration adopts the candidate, then changes the referenced heading
			root, taskID, commit, agentID, bb := setupPlanningAcceptanceSubmission(t, outputRefFragmentSection, false)
			if err := bb.Modify(func(state *models.State) error {
				state.FindTask(taskID).Output[0].EpicRef = "specs/plans/child.md#Capability Two"
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			testhelpers.MustGit(t, root, "cherry-pick", commit)
			path := filepath.Join(root, "specs/plans/child.md")
			content, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			changed := strings.Replace(string(content), "## Capability Two", tc.change, 1)
			if err := os.WriteFile(path, []byte(changed), 0644); err != nil {
				t.Fatal(err)
			}
			testhelpers.MustGit(t, root, "add", "specs/plans/child.md")
			testhelpers.MustGit(t, root, "commit", "-m", "Change heading on integration")

			// WHEN the planner submits its candidate, whose fragment resolved before rebase
			result, err := SubmitForReview(root, taskID, commit, agentID)

			// THEN the rebased boundary is checked too and nothing is published
			testhelpers.RequireErrorContains(t, err, tc.wantError)
			state, err := bb.Read()
			if err != nil {
				t.Fatal(err)
			}
			if result != nil || state.FindTask(taskID).Status != models.TaskStatusCodePlanning || state.FindTask(taskID).ReviewCommit != nil {
				t.Fatal("post-rebase unresolvable fragment was submitted")
			}
			if head := testhelpers.MustGit(t, git.New(root).GetWorktreePath(taskID), "rev-parse", "HEAD"); head == commit {
				t.Fatal("test did not exercise a changed post-rebase candidate")
			}
		})
	}
}

// reviewCarrier is a strict carrier declaring one direct reference to target
// pinned at revision.
func reviewCarrier(revision, target string) string {
	return fmt.Sprintf("# Extra\n\n## Source References\n\nSource revision: %q\n\n### Direct References\n\n- \"src\": %q\n\n### Obligation Coverage\n\n- \"OB-1\" -> \"src\"\n", revision, target)
}

func commitWorktreeFiles(t *testing.T, wt string, files map[string]string) string {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(wt, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		testhelpers.MustGit(t, wt, "add", name)
	}
	testhelpers.MustGit(t, wt, "commit", "-m", "Add review carrier")
	return testhelpers.MustGit(t, wt, "rev-parse", "HEAD")
}

// The reviewer's supervisor builds its prompt from every strict carrier the
// candidate changed; a carrier it cannot build must be refused at submission,
// while the author still holds the task and its worktree.
func TestSubmitForReview_ReviewCarriers(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		pin       func(t *testing.T, worktree string) string // optional revision the carrier pins instead of base
		files     func(base, blob string) map[string]string
		wantError string
	}{
		{
			name: "malformed direct reference",
			files: func(base, _ string) map[string]string {
				return map[string]string{"specs/extra.md": reviewCarrier(base, "README.md")}
			},
			wantError: "reference target must contain a non-empty path and exact heading separated by '#'",
		},
		{
			name: "missing heading at pin",
			files: func(base, _ string) map[string]string {
				return map[string]string{"specs/extra.md": reviewCarrier(base, "README.md#Nope")}
			},
			wantError: `eligible ATX heading "Nope" is missing`,
		},
		{
			name: "pin predates referenced sibling",
			files: func(base, _ string) map[string]string {
				return map[string]string{
					"specs/extra.md":   reviewCarrier(base, "specs/sibling.md#Sibling"),
					"specs/sibling.md": "# Sibling\n\nAdded in the same submission.\n",
				}
			},
			wantError: "not present at its pinned revision",
		},
		{
			// D-235: a well-formed OID that names no object in the repository.
			name: "pin names no object",
			files: func(_, _ string) map[string]string {
				return map[string]string{"specs/extra.md": reviewCarrier(strings.Repeat("d", 40), "README.md#Test")}
			},
			wantError: `direct reference "src": pinned revision ` + strings.Repeat("d", 40) + " does not exist in this repository",
		},
		{
			// D-235: a pin that names an object, but a blob.
			name: "pin names a blob",
			files: func(_, blob string) map[string]string {
				return map[string]string{"specs/extra.md": reviewCarrier(blob, "README.md#Test")}
			},
			wantError: "is a blob, not a commit",
		},
		{
			name: "pin to unintegrated path",
			pin: func(t *testing.T, worktree string) string {
				// A commit no branch keeps, like an unmerged candidate's evidence.
				evidence := commitWorktreeFiles(t, worktree, map[string]string{"specs/evidence.md": "# Evidence\n\nUnmerged report.\n"})
				testhelpers.MustGit(t, worktree, "reset", "--hard", "HEAD~1")
				return evidence
			},
			files: func(pin, _ string) map[string]string {
				return map[string]string{"specs/extra.md": reviewCarrier(pin, "specs/evidence.md#Evidence")}
			},
			wantError: `"specs/evidence.md" is absent at integration HEAD, the range base and the review commit`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// GIVEN a candidate that commits a strict carrier the reviewer could not build
			root, taskID, _, agentID, bb := setupPlanningAcceptanceSubmission(t, "", false)
			base := testhelpers.MustGit(t, root, "rev-parse", "integration")
			blob := testhelpers.MustGit(t, root, "rev-parse", base+":README.md")
			worktree := git.New(root).GetWorktreePath(taskID)
			if tc.pin != nil {
				base = tc.pin(t, worktree)
			}
			commit := commitWorktreeFiles(t, worktree, tc.files(base, blob))
			before, err := bb.Read()
			if err != nil {
				t.Fatal(err)
			}

			// WHEN the author submits
			result, err := SubmitForReview(root, taskID, commit, agentID)

			// THEN the submission is refused as correctable input, before any state change or rebase
			testhelpers.RequireErrorContains(t, err, tc.wantError)
			testhelpers.RequireErrorContains(t, err, "specs/extra.md")
			var lifecycle *LifecycleError
			if !errors.As(err, &lifecycle) || lifecycle.Outcome.SafeAction != "correct_input" {
				t.Fatalf("refusal = %v, want correct_input", err)
			}
			after, readErr := bb.Read()
			if readErr != nil {
				t.Fatal(readErr)
			}
			if result != nil || !reflect.DeepEqual(before, after) {
				t.Fatal("unbuildable review carrier changed submission state")
			}
			if head := testhelpers.MustGit(t, git.New(root).GetWorktreePath(taskID), "rev-parse", "HEAD"); head != commit {
				t.Fatal("unbuildable review carrier rebased the worktree")
			}
		})
	}
}

// Rebase can merge an integration edit into a carrier the candidate changed;
// the reviewer reads the rebased range, so submission checks it too.
func TestSubmitForReview_ReviewCarriersAfterRebase(t *testing.T) {
	// GIVEN integration adopts the candidate's carrier and breaks its reference,
	// while the candidate edits an unrelated section of the same carrier
	root, taskID, commit, agentID, bb := setupPlanningAcceptanceSubmission(t, outputRefFragmentSection, false)
	testhelpers.MustGit(t, root, "cherry-pick", commit)
	path := filepath.Join(root, "specs/plans/child.md")
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(content), `"README.md#Test"`, `"README.md#Gone"`, 1)), 0644); err != nil {
		t.Fatal(err)
	}
	testhelpers.MustGit(t, root, "add", "specs/plans/child.md")
	testhelpers.MustGit(t, root, "commit", "-m", "Break carrier reference on integration")
	wt := git.New(root).GetWorktreePath(taskID)
	wtContent, err := os.ReadFile(filepath.Join(wt, "specs/plans/child.md"))
	if err != nil {
		t.Fatal(err)
	}
	candidate := commitWorktreeFiles(t, wt, map[string]string{
		"specs/plans/child.md": strings.Replace(string(wtContent), "Second capability.", "Second capability, revised.", 1),
	})

	// WHEN the author submits a candidate whose own carrier content was valid
	result, err := SubmitForReview(root, taskID, candidate, agentID)

	// THEN the rebased range is refused and nothing is published
	testhelpers.RequireErrorContains(t, err, `eligible ATX heading "Gone" is missing`)
	state, readErr := bb.Read()
	if readErr != nil {
		t.Fatal(readErr)
	}
	task := state.FindTask(taskID)
	if result != nil || task.Status != models.TaskStatusCodePlanning || task.ReviewCommit != nil || task.AssignedTo == nil || *task.AssignedTo != agentID {
		t.Fatal("post-rebase unbuildable carrier was submitted or lost its author")
	}
	if head := testhelpers.MustGit(t, wt, "rev-parse", "HEAD"); head == candidate {
		t.Fatal("test did not exercise a rebased candidate")
	}
}

// carrierRepository serves one carrier at "review" whose pin resolves through
// resolveErr; diffErr fails the range enumeration itself. objectType, absent
// and probeErr answer the object probe that follows a failed pin resolution.
type carrierRepository struct {
	carrier    string
	diffErr    error
	resolveErr error
	objectType string
	absent     bool
	probeErr   error
}

func (r carrierRepository) DiffFiles(string, string, string) ([]string, error) {
	return []string{"specs/extra.md"}, r.diffErr
}

func (r carrierRepository) TreePathMode(string, string) (string, bool, error) {
	return "100644", true, nil
}

func (r carrierRepository) ReadBlob(string, string) (string, error) { return r.carrier, nil }

func (r carrierRepository) BlobOID(string, string) (string, error) { return "oid", nil }

func (r carrierRepository) ResolveCommit(ref string) (string, error) { return ref, r.resolveErr }

func (r carrierRepository) ObjectType(string) (string, bool, error) {
	return r.objectType, !r.absent, r.probeErr
}

// Only content the author can correct is refused as input; a Git failure must
// not tell the author to edit a valid carrier, and must reach the agent with
// its cause rather than as an anonymous retry (D-235).
func TestValidateReviewCarriersClassifiesFailures(t *testing.T) {
	t.Setenv("D235_FIXTURE_TOKEN", "d235-fixture-secret")
	valid := reviewCarrier(strings.Repeat("a", 40), "README.md#Test")
	gitFailure := errors.New("git: cannot open repository")
	longFailure := errors.New("git: cannot open repository d235-fixture-secret " + strings.Repeat("x", 2*submitReviewCauseLimit))
	for _, tc := range []struct {
		name        string
		repo        carrierRepository
		cause       error
		correctable bool
	}{
		{name: "valid carrier", repo: carrierRepository{carrier: reviewCarrier(strings.Repeat("a", 40), "specs/extra.md#Extra")}},
		{name: "malformed carrier", repo: carrierRepository{carrier: reviewCarrier(strings.Repeat("a", 40), "README.md")}, correctable: true},
		{name: "absent pin", repo: carrierRepository{carrier: valid, resolveErr: gitFailure, absent: true}, correctable: true},
		{name: "non-commit pin", repo: carrierRepository{carrier: valid, resolveErr: gitFailure, objectType: "blob"}, correctable: true},
		{name: "range enumeration failure", repo: carrierRepository{carrier: valid, diffErr: gitFailure}, cause: gitFailure},
		{name: "pin lookup failure", repo: carrierRepository{carrier: valid, resolveErr: gitFailure, objectType: "commit"}, cause: gitFailure},
		{name: "pin probe failure", repo: carrierRepository{carrier: valid, resolveErr: gitFailure, probeErr: errors.New("git: probe failed")}, cause: gitFailure},
		{name: "long masked cause", repo: carrierRepository{carrier: valid, diffErr: longFailure}, cause: longFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateReviewCarriers(tc.repo, "root", "task-1", "base", "review", "head")

			var precondition *PreconditionError
			var operational *OperationalError
			if tc.correctable {
				if !errors.As(err, &precondition) {
					t.Fatalf("error = %v, want *PreconditionError", err)
				}
				return
			}
			if tc.cause == nil {
				if err != nil {
					t.Fatalf("error = %v, want nil", err)
				}
				return
			}
			if errors.As(err, &precondition) || !errors.As(err, &operational) || !errors.Is(err, tc.cause) {
				t.Fatalf("error = %#v, want *OperationalError wrapping the Git failure", err)
			}

			// The agent receives the envelope submit-for-review builds around it.
			envelope := WrapLifecycleError(integrationOperationSubmitForReview, nil, err, models.LifecycleStateChanged, "requery", "none")
			var lifecycle *LifecycleError
			if !errors.As(envelope, &lifecycle) {
				t.Fatalf("envelope = %T, want *LifecycleError", envelope)
			}
			details := lifecycle.SafeDetails()
			cause, _ := details["cause"].(string)
			wantPrefix := "git: cannot open repository"
			if !strings.Contains(cause, wantPrefix) || details["phase"] != "review-carriers" || details["safe_action"] != "requery" {
				t.Fatalf("envelope details: cause names failure=%t phase=%v safe_action=%v", strings.Contains(cause, wantPrefix), details["phase"], details["safe_action"])
			}
			if strings.Contains(cause, "d235-fixture-secret") || len(cause) > submitReviewCauseLimit+len("... [truncated]") {
				t.Fatalf("cause is not masked and bounded: masked=%t length=%d", !strings.Contains(cause, "d235-fixture-secret"), len(cause))
			}
			if strings.Contains(lifecycle.Error(), wantPrefix) {
				t.Fatal("envelope message carries the raw error chain")
			}
		})
	}
}
