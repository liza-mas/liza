package agent

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// sizedReference is one direct reference of a fixture carrier. Without a
// revision it uses the carrier's source revision.
type sizedReference struct {
	id, target, revision string
	obligations          []string
}

// sizedCarrier renders a strict carrier declaring refs, in order.
func sizedCarrier(sourceRevision, body string, refs ...sizedReference) string {
	var direct, coverage strings.Builder
	for _, ref := range refs {
		fmt.Fprintf(&direct, "- %s: %s", strconv.Quote(ref.id), strconv.Quote(ref.target))
		if ref.revision != "" {
			fmt.Fprintf(&direct, " @ %s", strconv.Quote(ref.revision))
		}
		direct.WriteByte('\n')
		for _, obligation := range ref.obligations {
			fmt.Fprintf(&coverage, "- %s -> %s\n", strconv.Quote(obligation), strconv.Quote(ref.id))
		}
	}
	return body + fmt.Sprintf("\n## Source References\nSource revision: %s\n\n### Direct References\n%s\n### Obligation Coverage\n%s",
		strconv.Quote(sourceRevision), direct.String(), coverage.String())
}

// sizedSection is a section of the given number of characters, multi-byte
// text included so a byte count and a character count never agree.
func sizedSection(heading, marker string, characters int) string {
	section := "## " + heading + "\n" + marker + "\n"
	return section + strings.Repeat("é", max(characters-len([]rune(section))-1, 0)) + "\n"
}

// referenceRolesFixture is a repository whose tasks receive every kind of
// inherited context at once: an ancestor epic, a merged parent plan, an
// unchanged section, a drifted one and one that no longer resolves. No task
// under review touches a strict document.
type referenceRolesFixture struct {
	repo  string
	state *models.State
}

// The sections of the source document are scale times a few hundred characters.
func newReferenceRolesFixture(t *testing.T, scale int) referenceRolesFixture {
	t.Helper()
	repo := t.TempDir()
	testhelpers.SetupTestGitRepo(t, repo)
	writeReferenceFixture(t, repo, "specs/source.md", "# Source\n\n"+
		sizedSection("Stable", "STABLE-TEXT", scale*400)+"\n"+sizedSection("Moving", "PINNED-TEXT", scale*300)+"\n"+sizedSection("Renamed", "RENAMED-TEXT", scale*200))
	source := commitReferenceFixture(t, repo, "test: add sources")
	writeReferenceFixture(t, repo, "specs/epic.md", sizedCarrier(source, "# Epic\n\nEPIC-BODY\n",
		sizedReference{id: "stable", target: "specs/source.md#Stable", obligations: []string{"E-1"}},
		sizedReference{id: "moving", target: "specs/source.md#Moving", obligations: []string{"E-2"}}))
	epic := commitReferenceFixture(t, repo, "test: add epic")
	writeReferenceFixture(t, repo, "specs/plan.md", sizedCarrier(source, "# Plan\n\nPLAN-BODY\n\n## Task 1\nTASK-ONE\n\n## Task 2\nTASK-TWO\n",
		sizedReference{id: "stable", target: "specs/source.md#Stable", obligations: []string{"P-1", "P-2"}},
		sizedReference{id: "moving", target: "specs/source.md#Moving", obligations: []string{"P-3"}},
		sizedReference{id: "renamed", target: "specs/source.md#Renamed", obligations: []string{"P-4"}},
		sizedReference{id: "epic", target: "specs/epic.md#Epic", revision: epic, obligations: []string{"P-5"}}))
	plan := commitReferenceFixture(t, repo, "test: add plan")
	writeReferenceFixture(t, repo, "specs/arch.md", sizedCarrier(source, "# Architecture\n\nARCH-BODY\n\n## Scope 1\n**Direct references:** [\"stable\"]\nSCOPE-ONE\n",
		sizedReference{id: "stable", target: "specs/source.md#Stable", obligations: []string{"A-1"}},
		sizedReference{id: "renamed", target: "specs/source.md#Renamed", obligations: []string{"A-2"}}))
	commitReferenceFixture(t, repo, "test: add architecture")
	writeReferenceFixture(t, repo, "specs/source.md", "# Source\n\n"+
		sizedSection("Stable", "STABLE-TEXT", scale*400)+"\n"+sizedSection("Moving", "CURRENT-TEXT", scale*350)+"\n"+sizedSection("New name", "RENAMED-TEXT", scale*200))
	base := commitReferenceFixture(t, repo, "test: move the sources")
	testhelpers.MustGit(t, repo, "checkout", "-b", "candidate")
	writeReferenceFixture(t, repo, "src/main.py", "print('candidate')\n")
	writeReferenceFixture(t, repo, "README.md", "# Marker-free documentation\n")
	review := commitReferenceFixture(t, repo, "test: add code candidate")
	testhelpers.MustGit(t, repo, "checkout", "main")

	parentID, worktree, author := "planner", ".worktrees/work", "coder-1"
	parent := models.Task{ID: parentID, Status: models.TaskStatusMerged, RolePair: "code-planning-pair", BaseCommit: &epic, ReviewCommit: &plan, MergeCommit: &plan}
	work := func(id, pair string, taskType models.TaskType) models.Task {
		return models.Task{ID: id, Type: taskType, RolePair: pair, Description: "Work on " + id, DoneWhen: "It is done", Scope: "src/",
			Status: models.TaskStatusImplementing, ParentTask: &parentID, SpecRef: "specs/plan.md", EpicRef: "specs/epic.md", Worktree: &worktree,
			Iteration: 1, AssignedTo: &author, BaseCommit: &base, ReviewCommit: &review}
	}
	coding := work("coding", "coding-pair", models.TaskTypeCoding)
	coding.PlanRef = "specs/plan.md#Task 1"
	architecture := work("architecture", "architecture-pair", models.TaskTypeArchitecture)
	master := work("master", "architecture-main-pair", models.TaskTypeArchitecture)
	planning := work("planning", "code-planning-pair", models.TaskTypePlanning)
	planning.ArchRef = "specs/arch.md#Scope 1"
	return referenceRolesFixture{repo: repo, state: referenceTestState(parent, coding, architecture, master, planning)}
}

func (f referenceRolesFixture) prompt(t *testing.T, role, taskID string) string {
	t.Helper()
	prompt, err := buildPromptWithContext(f.state, f.config(role), taskID, embeddedPipelineResolver(t))
	if err != nil {
		t.Fatalf("buildPromptWithContext(%s, %s): %v", role, taskID, err)
	}
	return prompt
}

func (f referenceRolesFixture) config(role string) SupervisorConfig {
	return SupervisorConfig{AgentID: role + "-1", Role: role, ProjectRoot: f.repo, SpecsDir: "specs", CLIName: "codex"}
}
