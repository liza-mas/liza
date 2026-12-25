package agent

import (
	stderrors "errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	lizagit "github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/referencecontract"
	"github.com/liza-mas/liza/internal/statehygiene"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// designReviewSize sizes a consolidation review, in characters.
type designReviewSize struct {
	stories, storyCharacters    int
	sections, sectionCharacters int
	designCharacters            int
}

// largeDesignReview is over the production limit with the design already a
// link, as the review that started DEV-1276 was, and fits once some of its
// references are links too.
var largeDesignReview = designReviewSize{stories: 7, storyCharacters: 70_000, sections: 115, sectionCharacters: 4_600, designCharacters: 120_000}

// designReviewFixture is a master architecture under review: it consolidates
// merged stories and declares every section of the source document. The
// reviewed range also changes an ordinary file.
type designReviewFixture struct {
	repo         string
	state        *models.State
	base, review string
	stories      int
}

const (
	designReviewTask = "design"
	designDocument   = "specs/design.md"
)

func newDesignReviewFixture(t *testing.T, size designReviewSize) designReviewFixture {
	t.Helper()
	repo := t.TempDir()
	testhelpers.SetupTestGitRepo(t, repo)

	source := "# Source\n"
	declared := make([]sizedReference, size.sections)
	for i := range declared {
		source += "\n" + sizedSection(fmt.Sprintf("Sec %03d", i), fmt.Sprintf("SECTION-%03d", i), size.sectionCharacters+i)
		declared[i] = sizedReference{id: fmt.Sprintf("s%03d", i), target: fmt.Sprintf("specs/source.md#Sec %03d", i), obligations: []string{fmt.Sprintf("D-%03d", i)}}
	}
	writeReferenceFixture(t, repo, "specs/source.md", source+"\n## Moving\nPINNED\n\n## End\n")
	sourceRevision := commitReferenceFixture(t, repo, "test: add source")
	parentIDs, parents := make([]string, size.stories), make([]models.Task, size.stories)
	previous := sourceRevision
	for i := range size.stories {
		writeReferenceFixture(t, repo, fmt.Sprintf("specs/story-%d.md", i), sizedCarrier(sourceRevision,
			"# Story\n\n"+sizedSection("Story", fmt.Sprintf("STORY-%d-START", i), size.storyCharacters)+fmt.Sprintf("STORY-%d-END\n", i),
			declared[i], sizedReference{id: "moving", target: "specs/source.md#Moving", obligations: []string{"M"}}))
		merged, from := commitReferenceFixture(t, repo, "test: add story"), previous
		parentIDs[i] = fmt.Sprintf("story-%d", i)
		parents[i] = testhelpers.BuildTaskByStatus(parentIDs[i], models.TaskStatusMerged, testhelpers.CreateValidState().Goal.Created)
		parents[i].BaseCommit, parents[i].ReviewCommit, parents[i].MergeCommit = &from, &merged, &merged
		previous = merged
	}

	// Only the stories, ancestors here, declare the section that moved.
	writeReferenceFixture(t, repo, "specs/source.md", source+"\n## Moving\nCURRENT\n\n## End\n")
	commitReferenceFixture(t, repo, "test: move a section")

	base, err := lizagit.New(repo).CreateWorktree(designReviewTask, "main")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	worktree := ".worktrees/" + designReviewTask
	writeReferenceFixture(t, repo, worktree+"/"+designDocument, sizedCarrier(sourceRevision,
		"# Design\n\n"+sizedSection("Design", "DESIGN-BODY", size.designCharacters), declared...))
	writeReferenceFixture(t, repo, worktree+"/src/scaffold.py", "SCAFFOLD = True\n")
	review := commitReferenceFixture(t, repo+"/"+worktree, "test: submit design")

	task := testhelpers.BuildTaskByStatus(designReviewTask, "ARCHITECTURE_MAIN_TO_REVIEW", parents[0].Created)
	task.Type, task.RolePair = models.TaskTypeArchitecture, "architecture-main-pair"
	task.ParentTasks, task.Worktree, task.BaseCommit, task.ReviewCommit = parentIDs, &worktree, &base, &review
	state := testhelpers.CreateValidState()
	state.Config.IntegrationBranch = "main"
	state.Tasks = append(parents, task)
	return designReviewFixture{repo: repo, state: state, base: base, review: review, stories: size.stories}
}

func (f designReviewFixture) config() SupervisorConfig {
	return SupervisorConfig{AgentID: "architecture-reviewer-1", Role: models.RoleArchitectureReviewer, ProjectRoot: f.repo, SpecsDir: "specs", CLIName: "codex"}
}

func (f designReviewFixture) promptWithin(t *testing.T, limit int) string {
	t.Helper()
	return mustPromptWithin(t, f.state, f.config(), designReviewTask, limit)
}

func mustPromptWithin(t *testing.T, state *models.State, config SupervisorConfig, taskID string, limit int) string {
	t.Helper()
	prompt, err := buildPromptWithinLimit(state, config, taskID, embeddedPipelineResolver(t), limit)
	if err != nil {
		t.Fatalf("buildPromptWithinLimit(%s, %s, %d): %v", config.Role, taskID, limit, err)
	}
	return prompt
}

// smallestPrompt is the prompt with as much linked as shortens it.
func smallestPrompt(t *testing.T, state *models.State, config SupervisorConfig, taskID string) string {
	t.Helper()
	// The prompt states its limit, so the probe has as many digits as the size
	// it finds.
	_, err := buildPromptWithinLimit(state, config, taskID, embeddedPipelineResolver(t), 10_000)
	var tooLarge *promptTooLargeError
	if !stderrors.As(err, &tooLarge) {
		t.Fatalf("probe error = %v, want a too-large prompt", err)
	}
	return mustPromptWithin(t, state, config, taskID, tooLarge.reduced)
}

var directReferenceLine = regexp.MustCompile(`(?m)^DIRECT REFERENCE "([^"#]+)#([^"]+)" @ ([0-9a-f]{40})(?: — (.*))?$`)

// sectionAt reads a section through git, as an agent following a link does.
func sectionAt(t *testing.T, repo, path, heading, revision string) string {
	t.Helper()
	content, err := lizagit.New(repo).ReadBlob(revision, path)
	if err != nil {
		t.Fatalf("read %s at %s: %v", path, revision, err)
	}
	section, err := referencecontract.ExtractSection(content, heading)
	if err != nil {
		t.Fatalf("section %q of %s at %s: %v", heading, path, revision, err)
	}
	return section
}

// assertReferenceLinesAreTrue checks every direct-reference line against the
// text it names: a line saying the text is here is right, and so is one saying
// it is linked.
func assertReferenceLinesAreTrue(t *testing.T, repo, prompt string) {
	t.Helper()
	lines := directReferenceLine.FindAllStringSubmatch(prompt, -1)
	if len(lines) == 0 {
		t.Fatal("prompt has no direct-reference line")
	}
	for _, line := range lines {
		present := strings.Contains(prompt, sectionAt(t, repo, line[1], line[2], line[3]))
		linked := strings.Contains(line[4], "linked") || strings.Contains(line[4], "not inlined")
		if present == linked || !present && strings.Contains(line[4], "text shown") {
			t.Errorf("text present = %t, but the line says: %.300s", present, line[0])
		}
	}
}

// The exact limit fits; one character over is reduced. The filler is
// multi-byte, so a count in bytes would reduce both.
func TestPromptLimitBoundaryCountsCharacters(t *testing.T) {
	fixture := newReferenceRolesFixture(t, 40)
	config, task := fixture.config(models.RoleCoder), fixture.state.FindTask("coding")
	task.Description = ""
	room := promptCharacterLimit - promptCharacters(fixture.prompt(t, models.RoleCoder, "coding"))

	task.Description = strings.Repeat("é", room)
	exact := fixture.prompt(t, models.RoleCoder, "coding")
	if got := promptCharacters(exact); got != 1_000_000 {
		t.Fatalf("fixture prompt = %d characters, want exactly 1,000,000", got)
	}
	if strings.Contains(exact, "=== CONTEXT REDUCED ===") || strings.Contains(exact, "linked, not pasted") {
		t.Error("a prompt of exactly the limit was reduced")
	}
	if err := checkPromptSize(exact); err != nil {
		t.Errorf("a prompt of exactly the limit is refused: %v", err)
	}
	if err := checkPromptSize(exact + "é"); err == nil {
		t.Error("a prompt one character over the limit passes the final check")
	}

	task.Description += "é"
	over, err := buildPromptWithContext(fixture.state, config, "coding", embeddedPipelineResolver(t))
	if err != nil {
		t.Fatalf("one character over: %v", err)
	}
	if !strings.Contains(over, "=== CONTEXT REDUCED ===") || promptCharacters(over) > promptCharacterLimit {
		t.Errorf("one character over: %d characters, reduced = %t", promptCharacters(over), strings.Contains(over, "=== CONTEXT REDUCED ==="))
	}
	if again, err := buildPromptWithContext(fixture.state, config, "coding", embeddedPipelineResolver(t)); err != nil || again != over {
		t.Errorf("the same inputs gave another prompt (error %v)", err)
	}
}

// Only as many references as needed become links, largest first.
func TestPromptReductionStopsOnceItFits(t *testing.T) {
	fixture := newDesignReviewFixture(t, designReviewSize{stories: 1, storyCharacters: 500, sections: 6, sectionCharacters: 3000, designCharacters: 500})
	full := fixture.promptWithin(t, promptCharacterLimit)

	reduced := fixture.promptWithin(t, promptCharacters(full)-1)
	if !strings.Contains(reduced, "These 1 references are links") {
		t.Fatal("one character over the limit should link one reference")
	}
	for i := range 6 {
		if pasted := strings.Contains(reduced, fmt.Sprintf("SECTION-%03d", i)); pasted != (i != 5) {
			t.Errorf("section %d pasted = %t; only the largest, 5, should be a link", i, pasted)
		}
	}
}

// Following a link reaches exactly the text it replaced: at the pin for an
// unchanged section, at HEAD for one that changed, at the pin for one that no
// longer resolves. The notices stay, and no new line carries a read command.
func TestPromptLinksLeadToThePastedText(t *testing.T) {
	fixture := newReferenceRolesFixture(t, 40)
	notices := map[string]string{"Stable": "", "Moving": "section changed since its pinned revision", "Renamed": "section no longer resolves at integration HEAD"}
	for _, tc := range []struct {
		role, taskID string
		linked       []string
	}{
		{models.RoleCoder, "coding", []string{"Stable", "Moving", "Renamed"}},
		{models.RoleArchitectureReviewer, "architecture", []string{"Stable", "Moving", "Renamed"}},
		{models.RoleCodePlanner, "planning", []string{"Stable"}}, // its assigned read set
	} {
		role, taskID := tc.role, tc.taskID
		t.Run(role, func(t *testing.T) {
			full := fixture.prompt(t, role, taskID)
			reduced := smallestPrompt(t, fixture.state, fixture.config(role), taskID)

			links := map[string]string{}
			for _, line := range directReferenceLine.FindAllStringSubmatch(reduced, -1) {
				if !strings.HasPrefix(line[4], "linked, not pasted") {
					continue
				}
				links[line[2]] = line[4]
				text := sectionAt(t, fixture.repo, line[1], line[2], line[3])
				if !strings.Contains(full, text) || strings.Contains(reduced, text) {
					t.Errorf("%s at %s is not the text the link replaced", line[2], line[3])
				}
				if strings.Contains(line[0], "git show") {
					t.Errorf("new link carries a read command: %s", line[0])
				}
			}
			for _, heading := range tc.linked {
				line, notice := links[heading], notices[heading]
				if line == "" || !strings.Contains(line, notice) || strings.Contains(line, ";") != (notice != "") {
					t.Errorf("link to %s = %q, want notice %q", heading, line, notice)
				}
				if strings.Contains(line, "git diff") != (heading == "Moving") {
					t.Errorf("link to %s: comparison command present = %t", heading, strings.Contains(line, "git diff"))
				}
			}
			if len(links) != len(tc.linked) {
				t.Errorf("links = %v, want %v", links, tc.linked)
			}
			if got := strings.Count(reduced, "text at the revision shown, not from the worktree copy"); got != 1 {
				t.Errorf("read instruction appears %d times, want once", got)
			}
			if before, after := strings.Count(full, "git show"), strings.Count(reduced, "git show"); after > before {
				t.Errorf("the reduction added %d git show commands", after-before)
			}
			assertReferenceLinesAreTrue(t, fixture.repo, full)
			assertReferenceLinesAreTrue(t, fixture.repo, reduced)
		})
	}
}

// contextReducedEntry is the line listing one linked reference.
func contextReducedEntry(t *testing.T, prompt, target string) string {
	t.Helper()
	for _, line := range strings.Split(prompt, "\n") {
		if strings.HasPrefix(line, `- "`+target+`" @ `) && strings.Contains(line, " characters") {
			return line
		}
	}
	t.Fatalf("no CONTEXT REDUCED entry for %s", target)
	return ""
}

// A doer opens every linked reference: each was selected as required context.
// The list carries the size and the obligations of every declaring document.
func TestPromptReductionIsVisibleToADoer(t *testing.T) {
	fixture := newReferenceRolesFixture(t, 40)
	reduced := smallestPrompt(t, fixture.state, fixture.config(models.RoleCoder), "coding")

	if !strings.Contains(reduced, "Open every one before relying on what it covers") || strings.Contains(reduced, "REQUIRED") && strings.Contains(reduced, "WORK UNDER REVIEW") {
		t.Error("doer prompt lacks its reading rule, or has the reviewer's")
	}
	entry := contextReducedEntry(t, reduced, "specs/source.md#Stable")
	size := promptCharacters(sectionAt(t, fixture.repo, "specs/source.md", "Stable", testhelpers.MustGit(t, fixture.repo, "rev-parse", "main")))
	if want := fmt.Sprintf(`— %d characters; obligations: "P-1", "P-2"`, size); !strings.HasSuffix(entry, want) {
		t.Errorf("entry = %q, want suffix %q", entry, want)
	}
}

// The work under review is a link at any size, with what a reviewer needs to
// read it whole.
func TestDocumentUnderReviewIsLinkedAtAnySize(t *testing.T) {
	fixture := newDesignReviewFixture(t, designReviewSize{stories: 2, storyCharacters: 3000, sections: 8, sectionCharacters: 2000, designCharacters: 2000})
	full := fixture.promptWithin(t, promptCharacterLimit)
	if strings.Contains(full, "=== CONTEXT REDUCED ===") {
		t.Fatal("small review was reduced")
	}
	for name, prompt := range map[string]string{"small": full, "reduced": smallestPrompt(t, fixture.state, fixture.config(), designReviewTask)} {
		t.Run(name, func(t *testing.T) {
			if strings.Contains(prompt, "DESIGN-BODY") {
				t.Error("document under review was pasted")
			}
			for _, want := range []string{
				"=== WORK UNDER REVIEW ===\nRange: " + fixture.base + ".." + fixture.review,
				"This is what you assess, not inherited authority.",
				`- "` + designDocument + `" @ ` + fixture.review,
				`- "src/scaffold.py"`,
				"Read every document under review completely at the review commit, in sections when it is long.",
				"excuse skipping any part",
				"Open every direct reference marked REQUIRED",
				"List in the verdict the documents and REQUIRED references you opened",
				"still look for obligations that none of them covers",
				" APPROVED --review-commit " + fixture.review + " --reason-file - ",
				"section changed since its pinned revision",
			} {
				if !strings.Contains(prompt, want) {
					t.Errorf("prompt lacks %q", want)
				}
			}
			if got := strings.Count(prompt, "\nOpened: <each document under review and each REQUIRED reference"); got != 2 {
				t.Errorf("verdict recipes carrying the opened list = %d, want both", got)
			}
			for i := range fixture.stories {
				if !strings.Contains(prompt, fmt.Sprintf("STORY-%d-START", i)) || !strings.Contains(prompt, fmt.Sprintf("STORY-%d-END", i)) {
					t.Errorf("parent document %d is not pasted whole", i)
				}
			}
			if got := strings.Count(prompt, "text at the revision shown, not from the worktree copy"); got != 1 {
				t.Errorf("read instruction appears %d times, want once", got)
			}
			assertReferenceLinesAreTrue(t, fixture.repo, prompt)
		})
	}
}

// Every linked reference the design declares is marked for the reviewer, in
// its place and in the list.
func TestReducedReviewRequiresTheDeclaredReferences(t *testing.T) {
	fixture := newDesignReviewFixture(t, designReviewSize{stories: 1, storyCharacters: 500, sections: 4, sectionCharacters: 3000, designCharacters: 500})
	reduced := smallestPrompt(t, fixture.state, fixture.config(), designReviewTask)
	if !strings.Contains(reduced, "Open the ones marked REQUIRED; the others are inherited: read them if needed.") {
		t.Error("reviewer reading rule missing")
	}
	for i := range 4 {
		target := fmt.Sprintf("specs/source.md#Sec %03d", i)
		if entry := contextReducedEntry(t, reduced, target); !strings.HasSuffix(entry, fmt.Sprintf(`— %d characters; obligations: "D-%03d"; REQUIRED`, 3001+i, i)) {
			t.Errorf("entry = %q", entry)
		}
		if !regexp.MustCompile(`DIRECT REFERENCE "` + target + `" @ [0-9a-f]{40} — linked, not pasted; REQUIRED`).MatchString(reduced) {
			t.Errorf("link to %s is not marked REQUIRED", target)
		}
	}

	// An inherited reference stays optional.
	inherited := newReferenceRolesFixture(t, 40)
	prompt := smallestPrompt(t, inherited.state, inherited.config(models.RoleArchitectureReviewer), "architecture")
	if entry := contextReducedEntry(t, prompt, "specs/source.md#Stable"); strings.Contains(entry, "REQUIRED") {
		t.Errorf("inherited reference marked REQUIRED: %s", entry)
	}
}

// With no document under review and nothing over the limit, no prompt gains a
// line about links or reduction.
func TestUnreducedPromptsMentionNoLinks(t *testing.T) {
	fixture := newReferenceRolesFixture(t, 1)
	for _, tc := range [][2]string{
		{models.RoleCoder, "coding"}, {models.RoleCodeReviewer, "coding"}, {models.RoleArchitect, "architecture"}, {models.RoleArchitect, "master"},
		{models.RoleArchitectureReviewer, "architecture"}, {models.RoleCodePlanner, "planning"}, {models.RoleCodePlanReviewer, "planning"},
	} {
		t.Run(tc[0]+" "+tc[1], func(t *testing.T) {
			prompt := fixture.prompt(t, tc[0], tc[1])
			if !strings.Contains(prompt, "=== RESOLVED REFERENCE CONTEXT ===") {
				t.Fatal("fixture gives this role no resolved context")
			}
			for _, added := range []string{"WORK UNDER REVIEW", "DOCUMENT UNDER REVIEW", "CONTEXT REDUCED", "linked, not pasted", "linked in this context", "Some of them are links there", "text at the revision shown", "Opened: <"} {
				if strings.Contains(prompt, added) {
					t.Errorf("prompt contains %q", added)
				}
			}
		})
	}
}

// The reason an operator reads names the size, the limit, what is large and
// what to do, and never a document that is already a link.
func TestPromptTooLargeReason(t *testing.T) {
	fixture := newDesignReviewFixture(t, designReviewSize{stories: 2, storyCharacters: 9000, sections: 3, sectionCharacters: 2000, designCharacters: 20_000})
	_, err := buildPromptWithinLimit(fixture.state, fixture.config(), designReviewTask, embeddedPipelineResolver(t), 1000)
	var tooLarge *promptTooLargeError
	if !stderrors.As(err, &tooLarge) {
		t.Fatalf("error = %v, want a too-large prompt", err)
	}
	reason := err.Error()
	for _, want := range []string{
		fmt.Sprintf("%d characters, over the limit of 1000", tooLarge.characters), fmt.Sprintf("still %d with references turned into links", tooLarge.reduced),
		`"specs/story-0.md" (9`, `"specs/story-1.md" (9`, "Next step: split the work, or shorten the documents named here",
	} {
		if !strings.Contains(reason, want) {
			t.Errorf("reason lacks %q: %s", want, reason)
		}
	}
	if strings.Contains(reason, designDocument) {
		t.Errorf("reason blames the linked document under review: %s", reason)
	}
}

// Paths and headings have no length limit and the reason is state text, refused
// over a byte limit: the names are cut, the elements stay.
func TestPromptTooLargeReasonFitsStateText(t *testing.T) {
	t.Parallel()

	long := make([]referencecontract.Contribution, promptContributorLimit)
	for i := range long {
		long[i] = referencecontract.Contribution{Name: strings.Repeat("\U0001F600", 5000), Characters: 200_000 + i}
	}
	reason := (&promptTooLargeError{characters: 9_999_999, reduced: 9_999_998, limit: promptCharacterLimit, contributors: long}).Error()
	if len(reason) > statehygiene.MaxStateTextBytes || !utf8.ValidString(reason) {
		t.Fatalf("reason = %d bytes, valid %t", len(reason), utf8.ValidString(reason))
	}
	for _, want := range []string{"9999999 characters", "limit of 1000000", "(200000)", "(200004)", "Next step: split the work"} {
		if !strings.Contains(reason, want) {
			t.Errorf("reason lost %q", want)
		}
	}
}

func TestPromptSectionsNamesTheLargestSections(t *testing.T) {
	t.Parallel()

	prompt := "intro\n=== SMALL ===\nx\n=== LARGE ===\n=== any task text ===\n" + strings.Repeat("é", 28) + "\n"
	want := []referencecontract.Contribution{{Name: "section LARGE", Characters: 65}, {Name: "section SMALL", Characters: 16}, {Name: "bootstrap instructions", Characters: 6}}
	if got := promptSections(prompt); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("promptSections = %v, want %v", got, want)
	}
}
