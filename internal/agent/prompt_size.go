package agent

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/liza-mas/liza/internal/prompts"
	"github.com/liza-mas/liza/internal/referencecontract"
)

// promptCharacterLimit is the largest prompt handed to any provider, in Unicode
// code points. Codex refuses more than 1,048,576; one limit under it needs no
// per-provider table, and a provider that accepts less refuses once
// (blockRefusedPrompt).
const promptCharacterLimit = 1_000_000

// A too-large prompt names at most promptContributorLimit contributors, each in
// at most contributionNameLimit characters. The reason becomes state text,
// which is refused over 4096 bytes, and paths and headings have no limit.
const (
	promptContributorLimit = 5
	contributionNameLimit  = 100
)

func promptCharacters(prompt string) int { return utf8.RuneCountInString(prompt) }

// promptTooLargeError is a prompt no reduction can bring under the limit. Its
// text is the reason an operator reads.
type promptTooLargeError struct {
	characters   int // as first assembled
	reduced      int // the smallest assembled, equal to characters when nothing could be linked
	limit        int
	contributors []referencecontract.Contribution
}

func (e *promptTooLargeError) Error() string {
	var reason strings.Builder
	fmt.Fprintf(&reason, "prompt too large, not launched: %d characters, over the limit of %d", e.characters, e.limit)
	if e.reduced < e.characters {
		fmt.Fprintf(&reason, "; still %d with references turned into links", e.reduced)
	}
	fmt.Fprintf(&reason, ". Largest contributors: %s. Next step: split the work, or shorten the documents named here", contributionList(e.contributors))
	return reason.String()
}

func contributionList(contributions []referencecontract.Contribution) string {
	named := make([]string, len(contributions))
	for i, contribution := range contributions {
		named[i] = fmt.Sprintf("%s (%d)", prompts.TruncateText(contribution.Name, contributionNameLimit), contribution.Characters)
	}
	return strings.Join(named, ", ")
}

// fitTaskPrompt assembles the prompt with nothing reduced and, while it is over
// limit, assembles it again with one more reference as a link, in the fixed
// order of the composition. assemble gets the number of references to link.
func fitTaskPrompt(taskID string, limit int, references *taskReferences, assemble func(linked int) (string, error)) (string, error) {
	prompt, err := assemble(0)
	if err != nil {
		return "", err
	}
	original := promptCharacters(prompt)
	smallest, smallestLinked, smallestPrompt := original, 0, prompt
	candidates := references.composition.References()
	for linked := 1; smallest > limit && linked <= len(candidates); linked++ {
		if prompt, err = assemble(linked); err != nil {
			return "", err
		}
		if size := promptCharacters(prompt); size < smallest {
			smallest, smallestLinked, smallestPrompt = size, linked, prompt
		}
	}
	if smallest > limit {
		return "", &promptTooLargeError{characters: original, reduced: smallest, limit: limit,
			contributors: taskPromptContributors(smallestPrompt, references.composition.Contributions(smallestLinked))}
	}
	if smallestLinked > 0 {
		targets := make([]string, smallestLinked)
		for i, ref := range candidates[:smallestLinked] {
			targets[i] = ref.Target()
		}
		GetLogger().Info("Prompt reduced", "task_id", taskID, "characters", smallest, "original_characters", original,
			"character_limit", limit, "linked_references", smallestLinked, "linked", strings.Join(targets, " "))
	}
	return smallestPrompt, nil
}

// taskPromptContributors names the largest pasted texts of a prompt and the
// size of everything else in it. Without pasted texts it names the prompt's
// own sections.
func taskPromptContributors(prompt string, pasted []referencecontract.Contribution) []referencecontract.Contribution {
	if len(pasted) == 0 {
		return promptSections(prompt)
	}
	rest := promptCharacters(prompt)
	for _, contribution := range pasted {
		rest -= contribution.Characters
	}
	return largestContributions(append(pasted[:len(pasted):len(pasted)], referencecontract.Contribution{Name: "task text, links and instructions", Characters: rest}))
}

// promptSectionHeader matches the headers the templates write. Task text can
// hold any other line between the same marks, and must not name a contributor.
var promptSectionHeader = regexp.MustCompile(`(?m)^=== ([A-Z][A-Z -]{1,60}(?: \([a-z0-9 ]{1,20}\))?) ===$`)

// promptSections sizes each `=== NAME ===` section of a prompt, largest first.
func promptSections(prompt string) []referencecontract.Contribution {
	headers := promptSectionHeader.FindAllStringSubmatchIndex(prompt, -1)
	first := len(prompt)
	if len(headers) > 0 {
		first = headers[0][0]
	}
	sections := []referencecontract.Contribution{{Name: "bootstrap instructions", Characters: promptCharacters(prompt[:first])}}
	for i, header := range headers {
		end := len(prompt)
		if i+1 < len(headers) {
			end = headers[i+1][0]
		}
		sections = append(sections, referencecontract.Contribution{Name: "section " + prompt[header[2]:header[3]], Characters: promptCharacters(prompt[header[0]:end])})
	}
	return largestContributions(sections)
}

func largestContributions(contributions []referencecontract.Contribution) []referencecontract.Contribution {
	sort.SliceStable(contributions, func(i, j int) bool { return contributions[i].Characters > contributions[j].Characters })
	return contributions[:min(len(contributions), promptContributorLimit)]
}

// checkPromptSize is the last check before a launch, on the exact text the
// provider would get. It covers every role, whatever built the prompt.
func checkPromptSize(prompt string) error {
	characters := promptCharacters(prompt)
	if characters <= promptCharacterLimit {
		return nil
	}
	return &promptTooLargeError{characters: characters, reduced: characters, limit: promptCharacterLimit, contributors: promptSections(prompt)}
}
