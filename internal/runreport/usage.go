package runreport

import (
	"cmp"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/roles"
	"github.com/liza-mas/liza/internal/usage"
)

// Usage is what providers reported. Tokens come from authoritative records
// only. Cost is the provider's own price, not billed spend, and nothing is
// estimated for a turn without one.
type Usage struct {
	Provenance map[usage.Provenance]int `yaml:"provenance" json:"provenance"`
	Malformed  int                      `yaml:"malformed_lines" json:"malformed_lines"`
	Tokens     *Tokens                  `yaml:"authoritative_tokens" json:"authoritative_tokens"`
	Providers  []ProviderUsage          `yaml:"providers" json:"providers"`
	Cost       Cost                     `yaml:"cost" json:"cost"`
	Evidence   `yaml:",inline"`
}

// Tokens totals authoritative records.
type Tokens struct {
	FreshInput int `yaml:"fresh_input" json:"fresh_input"`
	CacheRead  int `yaml:"cache_read" json:"cache_read"`
	CacheWrite int `yaml:"cache_write" json:"cache_write"`
	Output     int `yaml:"output" json:"output"`
}

// ProviderUsage is one provider's share.
type ProviderUsage struct {
	Provider      string `yaml:"provider" json:"provider"`
	Records       int    `yaml:"records" json:"records"`
	Authoritative int    `yaml:"authoritative" json:"authoritative"`
	Priced        int    `yaml:"priced" json:"priced"`
}

// Cost sums the priced authoritative records. Its evidence covers known turns.
type Cost struct {
	USD      *float64 `yaml:"usd" json:"usd"`
	Evidence `yaml:",inline"`
}

const knownTurnsNote = "coverage is of known turns: usage records, or saved prompts when there are more"

func (r *reader) usage() Usage {
	in := r.in.Usage
	if in == nil {
		none := unavailable("the usage store was not read")
		return Usage{Evidence: none, Cost: Cost{Evidence: none}}
	}
	out := Usage{Provenance: map[usage.Provenance]int{}, Malformed: in.Stats.MalformedLines, Tokens: &Tokens{}}
	providers := map[string]*ProviderUsage{}
	authoritative, priced := 0, 0
	var usd float64
	for _, record := range in.Records {
		out.Provenance[record.Provenance]++
		provider := providers[record.Provider]
		if provider == nil {
			provider = &ProviderUsage{Provider: record.Provider}
			providers[record.Provider] = provider
		}
		provider.Records++
		if record.Provenance != usage.ProvenanceTerminalAuthoritative {
			continue
		}
		authoritative++
		provider.Authoritative++
		out.Tokens.FreshInput += record.FreshInputTokens
		out.Tokens.CacheRead += record.CacheReadTokens
		out.Tokens.CacheWrite += record.CacheWriteTokens
		out.Tokens.Output += record.OutputTokens
		if record.CostUSD != nil {
			priced++
			provider.Priced++
			usd += *record.CostUSD
		}
	}
	turns := len(in.Records) + in.Stats.MalformedLines
	if r.in.Prompts != nil {
		turns = max(turns, r.in.Prompts.Saved)
	}
	out.Providers = sortedValues(providers, func(a, b ProviderUsage) int { return cmp.Compare(a.Provider, b.Provider) })
	out.Evidence = computed(sourceUsage, authoritative, turns)
	out.Note = knownTurnsNote
	if authoritative == 0 {
		out.Tokens = nil
	}
	if priced == 0 {
		out.Cost = Cost{Evidence: unavailable("no turn carries a provider price")}
		out.Cost.Eligible = turns
		return out
	}
	out.Cost = Cost{USD: &usd, Evidence: computed(sourceUsage, priced, turns)}
	out.Cost.Note = "the providers' own price, not billed spend; " + knownTurnsNote
	return out
}

// PromptCheck counts saved prompts by whether their canonical validation block
// lists each of the task's commands on its own line.
type PromptCheck struct {
	Saved  int
	Roles  map[string]*PromptRole
	blocks map[string]bool // correct rendering of each task's commands
	joined []string        // two adjacent commands run together
}

// PromptRole is one role's saved prompts.
type PromptRole struct {
	Role string `yaml:"role" json:"role"`
	// Saved counts every prompt, Checked the ones with a validation block.
	Saved     int `yaml:"saved" json:"saved"`
	Checked   int `yaml:"checked" json:"checked"`
	Malformed int `yaml:"malformed" json:"malformed"`
	// Unrecognized blocks match no task's current commands, so nothing can be
	// said about them.
	Unrecognized int `yaml:"unrecognized" json:"unrecognized"`
}

const canonicalBlock = "\nCANONICAL VALIDATION:\n"

// NewPromptCheck prepares the check from the run's tasks. The commands are
// compared as text, so no executable name or shell syntax is guessed.
func NewPromptCheck(state *models.State) *PromptCheck {
	check := &PromptCheck{Roles: map[string]*PromptRole{}, blocks: map[string]bool{}}
	joined := map[string]bool{}
	for i := range state.Tasks {
		commands := state.Tasks[i].Validation
		if len(commands) == 0 {
			continue
		}
		check.blocks["- "+strings.Join(commands, "\n- ")] = true
		for j := 1; j < len(commands); j++ {
			joined[commands[j-1]+"- "+commands[j]] = true
		}
	}
	check.joined = slices.Sorted(maps.Keys(joined))
	return check
}

// Add checks one saved prompt of an agent.
func (c *PromptCheck) Add(agentID, text string) {
	role := c.Roles[roleOf(agentID)]
	if role == nil {
		role = &PromptRole{Role: roleOf(agentID)}
		c.Roles[role.Role] = role
	}
	c.Saved++
	role.Saved++
	malformed, unrecognized, found := false, false, false
	// A prompt can carry the block more than once. Its guidance can hold a
	// list of its own; the commands are the list after the next blank line.
	for _, section := range strings.Split(text, canonicalBlock)[1:] {
		found = true
		_, commands, listed := strings.Cut("\n"+section, "\n\n- ")
		commands, _, _ = strings.Cut("- "+commands, "\n\n")
		switch {
		case listed && c.isJoined(commands):
			malformed = true
		case !listed || !c.isListed(commands):
			unrecognized = true
		}
	}
	if !found {
		return
	}
	role.Checked++
	switch {
	case malformed:
		role.Malformed++
	case unrecognized:
		role.Unrecognized++
	}
}

func (c *PromptCheck) isJoined(commands string) bool {
	return slices.ContainsFunc(c.joined, func(pair string) bool { return strings.Contains(commands, pair) })
}

func (c *PromptCheck) isListed(commands string) bool {
	for block := range c.blocks {
		// A further item would be a command the task does not declare.
		if rest, ok := strings.CutPrefix(commands, block); ok && (rest == "" || rest[0] == '\n' && !strings.HasPrefix(rest, "\n- ")) {
			return true
		}
	}
	return false
}

// promptFile is the name of a saved prompt: the agent id, then the launch time.
var promptFile = regexp.MustCompile(`^(.+)-\d{8}-\d{6}\.txt$`)

// PromptAgent returns the agent a saved prompt file was written for.
func PromptAgent(name string) (string, bool) {
	match := promptFile.FindStringSubmatch(name)
	if match == nil {
		return "", false
	}
	return match[1], true
}

// Prompts is the canonical-validation check over saved prompts.
type Prompts struct {
	Malformed    Count        `yaml:"malformed" json:"malformed"`
	Unrecognized int          `yaml:"unrecognized" json:"unrecognized"`
	Saved        int          `yaml:"saved" json:"saved"`
	ByRole       []PromptRole `yaml:"by_role" json:"by_role"`
}

// promptedRoles are the roles whose prompts carry the block.
var promptedRoles = []string{roles.Coder, roles.CodeReviewer}

func (r *reader) prompts() Prompts {
	check := r.in.Prompts
	if check == nil {
		return Prompts{Malformed: noCount("no saved prompt was read")}
	}
	out := Prompts{Saved: check.Saved}
	malformed, checked := 0, 0
	for _, role := range check.Roles {
		if role.Checked > 0 {
			out.ByRole = append(out.ByRole, *role)
		}
		malformed += role.Malformed
		checked += role.Checked
		out.Unrecognized += role.Unrecognized
	}
	slices.SortFunc(out.ByRole, func(a, b PromptRole) int { return cmp.Compare(a.Role, b.Role) })
	out.Malformed = countOf(malformed, checked, r.promptCoverage())
	return out
}

// promptCoverage compares saved prompts with recorded turns, role by role, so
// a surplus in one role cannot hide a loss in the other.
func (r *reader) promptCoverage() Evidence {
	recorded := map[string]int{}
	if r.in.Usage != nil {
		for _, record := range r.in.Usage.Records {
			recorded[record.Role]++
		}
	}
	saved, expected := 0, 0
	for _, role := range promptedRoles {
		here := 0
		if prompts := r.in.Prompts.Roles[role]; prompts != nil {
			here = prompts.Saved
		}
		saved += here
		expected += max(here, recorded[role])
	}
	evidence := computed(sourcePrompts, saved, expected)
	if r.in.Usage == nil {
		evidence.Coverage = CoverageUnknown
		evidence.Note = "without usage records a lost prompt would not show"
	} else {
		evidence.Note = "coverage is of known coder and code-reviewer turns"
	}
	return evidence
}
