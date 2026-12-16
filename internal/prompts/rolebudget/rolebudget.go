// Package rolebudget measures, per role variant, the bytes an agent receives
// before it acts: its rendered prompt and the mandatory skill/reference files
// its role or prompt tells it to read. The goal that introduced it caps instruction
// growth at 5% per role variant in each column; the committed baseline is the
// anchor that cap is measured against.
//
// The role context renders through the same fixture as promptbench so the two
// instruments share one shape, with the inlined reference context blanked:
// this instrument measures instruction text, promptbench measures payload.
// The decomposition-root variant is produced by the same function the
// compositor uses (agent.TaskContextSections), not a copy of its rule; the
// orchestrator is measured per wake trigger, where its instructions live.
package rolebudget

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/liza-mas/liza/internal/agent"
	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/brandrender"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/pipeline"
	"github.com/liza-mas/liza/internal/prompts"
	"github.com/liza-mas/liza/internal/prompts/promptbench"
	"github.com/liza-mas/liza/internal/roles"
)

// Report is the committed baseline artifact.
type Report struct {
	// Gate is false while the release is being assembled (the test reports
	// only) and true once the ceiling is asserted against this baseline.
	Gate     bool          `json:"gate"`
	Variants []RoleVariant `json:"variants"`
}

// RoleVariant is one row: a role, rendered in its specialized or
// decomposition-root form.
type RoleVariant struct {
	Variant string `json:"variant"`
	Role    string `json:"role"`
	// RenderedBytes is the base prompt plus the variant's instruction
	// sections; BasePromptBytes is the shared part of it, for transparency.
	RenderedBytes      int      `json:"rendered_bytes"`
	BasePromptBytes    int      `json:"base_prompt_bytes"`
	MandatoryReadBytes int      `json:"mandatory_read_bytes"`
	Reads              []string `json:"reads"`
}

// Ceiling is the allowed growth per column per variant, as a fraction.
const Ceiling = 0.05

// Measure renders every role in the embedded pipeline and sums its mandatory
// reads from the repository masters under repoRoot.
func Measure(repoRoot string) (Report, error) {
	config, err := pipeline.LoadEmbeddedReference()
	if err != nil {
		return Report{}, err
	}
	resolver := pipeline.NewResolver(config)
	shape := promptbench.CalibratedShape()

	roleNames := make([]string, 0, len(config.Pipeline.Roles))
	for name := range config.Pipeline.Roles {
		roleNames = append(roleNames, name)
	}
	sort.Strings(roleNames)

	var report Report
	for _, role := range roleNames {
		roleType, err := resolver.RoleType(role)
		if err != nil {
			return Report{}, err
		}
		base, err := prompts.BuildBasePrompt(prompts.BasePromptConfig{
			Role: role, AgentID: role + "-1", TaskID: "fixture-cp-1", SpecsDir: "specs",
			ProjectRoot: "/generated", StatePath: "/generated/state.yaml",
			GoalDesc: "generated goal", GoalSpecRef: "specs/generated/goal.md",
		})
		if err != nil {
			return Report{}, fmt.Errorf("base prompt for %s: %w", role, err)
		}
		appendVariant := func(name, rendered string, declared prompts.RequiredReads) error {
			reads, readBytes, err := mandatoryReads(repoRoot, resolver, role, declared)
			if err != nil {
				return fmt.Errorf("measure %s: %w", name, err)
			}
			report.Variants = append(report.Variants, RoleVariant{
				Variant:            name,
				Role:               role,
				RenderedBytes:      len(base) + len(rendered),
				BasePromptBytes:    len(base),
				MandatoryReadBytes: readBytes,
				Reads:              reads,
			})
			return nil
		}
		if roleType == roles.RoleTypeOrchestrator {
			// The orchestrator's instructions live in its wake templates,
			// selected by trigger; each is a variant. The dashboard is run
			// data and is not rendered here.
			for _, trigger := range prompts.WakeTriggers {
				rendered, err := prompts.RenderWakeInstructions(trigger, role+"-1", agent.SubmissionTestPatternsText())
				if err != nil {
					return Report{}, fmt.Errorf("render %s wake %s: %w", role, trigger, err)
				}
				if err := appendVariant(role+" (wake "+string(trigger)+")", rendered, prompts.RequiredReads{}); err != nil {
					return Report{}, err
				}
			}
			continue
		}
		pairs := variantPairs(config, role)
		if role == models.RoleCoder {
			strict := pairs[0]
			strict.strictAcceptance = true
			pairs = append(pairs, strict)
		}
		for _, pair := range pairs {
			rendered, declared, err := renderVariant(resolver, shape, role, string(roleType), pair)
			if err != nil {
				return Report{}, fmt.Errorf("render %s via %s: %w", pair.variant(role), pair.name, err)
			}
			if err := appendVariant(pair.variant(role), rendered, declared); err != nil {
				return Report{}, err
			}
		}
	}
	return report, nil
}

// rolePair is the pair a role is rendered through; the empty pair renders a
// role that belongs to no pair (the orchestrator).
type rolePair struct {
	name             string
	root             bool
	strictAcceptance bool
}

func (p rolePair) variant(role string) string {
	if p.root {
		return role + " (decomposition root)"
	}
	if p.strictAcceptance {
		return role + " (strict acceptance)"
	}
	return role
}

// variantPairs returns one specialized pair and, when the role is a doer or
// reviewer of a decomposition-root pair, one root pair. Pairs of the same
// kind render identically, so one of each suffices.
func variantPairs(config *pipeline.PipelineConfig, role string) []rolePair {
	var specialized, root *rolePair
	names := make([]string, 0, len(config.Pipeline.RolePairs))
	for name := range config.Pipeline.RolePairs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		def := config.Pipeline.RolePairs[name]
		if def.Doer != role && def.Reviewer != role {
			continue
		}
		pair := rolePair{name: name, root: def.DecompositionRoot}
		switch {
		case def.DecompositionRoot && root == nil:
			root = &pair
		case !def.DecompositionRoot && specialized == nil:
			specialized = &pair
		}
	}
	if specialized == nil {
		specialized = &rolePair{}
	}
	pairs := []rolePair{*specialized}
	if root != nil {
		pairs = append(pairs, *root)
	}
	return pairs
}

func renderVariant(resolver *pipeline.Resolver, shape promptbench.Shape, role, roleType string, pair rolePair) (string, prompts.RequiredReads, error) {
	sections, err := resolver.ContextSections(role)
	if err != nil {
		return "", prompts.RequiredReads{}, err
	}
	data := promptbench.FixtureRoleContext(shape, role, role+"-1", roleType)
	// The budget measures instruction text. The inlined reference context is
	// run payload — promptbench's subject, not this one's — and at ~265 KB it
	// would make a 5% ceiling meaningless for instruction growth.
	data.ResolvedReferenceContext = ""
	if pair.strictAcceptance {
		data.AcceptanceSource = &models.AcceptanceSource{
			Ref:                "specs/generated/plan.md#Fixture Task",
			Commit:             strings.Repeat("a", 40),
			Blob:               strings.Repeat("b", 40),
			ParentTask:         "fixture-plan-1",
			ParentReviewCommit: strings.Repeat("a", 40),
		}
	}
	task := &models.Task{ID: data.TaskID, RolePair: pair.name}
	sections, err = agent.TaskContextSections(sections, task, data, resolver)
	if err != nil {
		return "", prompts.RequiredReads{}, err
	}
	return prompts.BuildRoleContextWithReads(role, sections, data)
}

// sharedReferenceLink matches a relative link from a skill into the shared
// references directory, with or without a heading anchor, which the skill
// tells its reader to open.
var sharedReferenceLink = regexp.MustCompile(`\]\((?:\.\./)+(?:skills/)?shared/references/([A-Za-z0-9._-]+\.md)(?:#[^)]*)?\)`)

var localFormatLink = regexp.MustCompile(`\]\((references/[A-Za-z0-9._-]+\.md)(?:#[^)]*)?\)`)
var markdownHeading = regexp.MustCompile(`(?m)^#{1,6}[ \t]+([^\r\n]+)\r?$`)

func outputFormatSection(content string) string {
	headings := markdownHeading.FindAllStringSubmatchIndex(content, -1)
	for i, heading := range headings {
		if strings.TrimSpace(content[heading[2]:heading[3]]) != "Output Format" {
			continue
		}
		if i+1 < len(headings) {
			return content[heading[1]:headings[i+1][0]]
		}
		return content[heading[1]:]
	}
	return ""
}

// sourceSkillDir returns the source directory under skills/ of the skill a
// pipeline role names. The pipeline names skills as installed, so a branded
// skill (skills/liza-review installed as <brand>-review) is found by rendering
// each source directory name.
func sourceSkillDir(repoRoot, skill string) (string, error) {
	entries, err := os.ReadDir(filepath.Join(repoRoot, "skills"))
	if err != nil {
		return "", err
	}
	values := brand.RuntimeValues()
	for _, entry := range entries {
		if entry.IsDir() && brandrender.RenderPath(entry.Name(), values) == skill {
			return entry.Name(), nil
		}
	}
	return "", fmt.Errorf("mandatory skill %q has no repository SKILL.md for the installed name", skill)
}

// mandatoryReads lists the repository files a role must read before acting:
// configured and prompt-declared reads, linked shared references, and the
// output formats of configured authoring skills. Each file counts once.
func mandatoryReads(repoRoot string, resolver *pipeline.Resolver, role string, declared prompts.RequiredReads) ([]string, int, error) {
	skills, err := resolver.Skills(role)
	if err != nil {
		return nil, 0, err
	}
	docs, err := resolver.MandatoryDocs(role)
	if err != nil {
		return nil, 0, err
	}
	seen := map[string]bool{}
	skillsSeen := map[string]bool{}
	authoringSkills := map[string]bool{}
	var files []string
	add := func(rel string) {
		if !seen[rel] {
			seen[rel] = true
			files = append(files, rel)
		}
	}
	addSkill := func(skill string, configured bool) error {
		if skillsSeen[skill] {
			return nil
		}
		dir, err := sourceSkillDir(repoRoot, skill)
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(filepath.Join("skills", dir, "SKILL.md"))
		add(rel)
		skillsSeen[skill] = true
		authoringSkills[rel] = configured
		return nil
	}
	for _, skill := range skills {
		if err := addSkill(skill, true); err != nil {
			return nil, 0, err
		}
	}
	for _, skill := range declared.Skills {
		if err := addSkill(skill, false); err != nil {
			return nil, 0, err
		}
	}
	for _, doc := range docs {
		add(filepath.ToSlash(filepath.Clean(doc)))
	}
	for _, name := range declared.SharedReferences {
		if strings.ContainsAny(name, "/\\") || !strings.HasSuffix(name, ".md") {
			return nil, 0, fmt.Errorf("invalid mandatory shared reference filename %q", name)
		}
		add("skills/shared/references/" + name)
	}
	// Shared reference instructions also reach skills invoked for review;
	// configured authoring formats apply only to the skill's output author.
	total := 0
	for i := 0; i < len(files); i++ {
		rel := files[i]
		content, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		if err != nil {
			return nil, 0, fmt.Errorf("mandatory read %s: %w", rel, err)
		}
		total += len(content)
		for _, m := range sharedReferenceLink.FindAllStringSubmatch(string(content), -1) {
			add("skills/shared/references/" + m[1])
		}
		if authoringSkills[rel] {
			dir := filepath.Dir(filepath.FromSlash(rel))
			for _, m := range localFormatLink.FindAllStringSubmatch(outputFormatSection(string(content)), -1) {
				add(filepath.ToSlash(filepath.Join(dir, filepath.FromSlash(m[1]))))
			}
		}
	}
	sort.Strings(files)
	return files, total, nil
}

// Delta is one variant's movement against the baseline.
type Delta struct {
	Variant           string
	RenderedBefore    int
	RenderedAfter     int
	MandatoryBefore   int
	MandatoryAfter    int
	RenderedGrowth    float64
	MandatoryGrowth   float64
	ExceedsCeiling    bool
	AddedReads        []string
	RemovedReads      []string
	MissingInBaseline bool
	MissingInCurrent  bool
}

// Compare pairs the current report with the baseline by variant name.
func Compare(baseline, current Report) []Delta {
	before := map[string]RoleVariant{}
	for _, v := range baseline.Variants {
		before[v.Variant] = v
	}
	deltas := make([]Delta, 0, len(current.Variants))
	for _, v := range current.Variants {
		d := Delta{Variant: v.Variant, RenderedAfter: v.RenderedBytes, MandatoryAfter: v.MandatoryReadBytes}
		b, ok := before[v.Variant]
		if !ok {
			d.MissingInBaseline = true
			deltas = append(deltas, d)
			continue
		}
		d.RenderedBefore, d.MandatoryBefore = b.RenderedBytes, b.MandatoryReadBytes
		d.RenderedGrowth = growth(b.RenderedBytes, v.RenderedBytes)
		d.MandatoryGrowth = growth(b.MandatoryReadBytes, v.MandatoryReadBytes)
		d.ExceedsCeiling = d.RenderedGrowth > Ceiling || d.MandatoryGrowth > Ceiling
		d.AddedReads = readDifference(v.Reads, b.Reads)
		d.RemovedReads = readDifference(b.Reads, v.Reads)
		deltas = append(deltas, d)
	}
	// A variant that was in the baseline but is not measured any more — a
	// dropped wake trigger or role — must not vanish from the table silently.
	measured := map[string]bool{}
	for _, v := range current.Variants {
		measured[v.Variant] = true
	}
	for _, v := range baseline.Variants {
		if !measured[v.Variant] {
			deltas = append(deltas, Delta{Variant: v.Variant, RenderedBefore: v.RenderedBytes, MandatoryBefore: v.MandatoryReadBytes, MissingInCurrent: true})
		}
	}
	return deltas
}

func readDifference(reads, other []string) []string {
	var diff []string
	for _, path := range reads {
		if !slices.Contains(other, path) {
			diff = append(diff, path)
		}
	}
	return diff
}

// percent scales a growth ratio to the percentage the table prints.
const percent = 100

func growth(before, after int) float64 {
	if before == 0 {
		if after > 0 {
			return math.Inf(1)
		}
		return 0
	}
	return float64(after-before) / float64(before)
}

// Table renders the deltas as the report the goal asks for: bytes and deltas
// per variant, never averaged.
func Table(deltas []Delta) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%-44s %10s %10s %8s   %10s %10s %8s\n", "variant", "prompt", "->", "delta", "reads", "->", "delta")
	for _, d := range deltas {
		if d.MissingInBaseline {
			fmt.Fprintf(&b, "%-44s %10d %10s %8s   %10d %10s %8s  (not in baseline)\n", d.Variant, d.RenderedAfter, "", "", d.MandatoryAfter, "", "")
			continue
		}
		if d.MissingInCurrent {
			fmt.Fprintf(&b, "%-44s %10d %10s %8s   %10d %10s %8s  (no longer measured)\n", d.Variant, d.RenderedBefore, "", "", d.MandatoryBefore, "", "")
			continue
		}
		flag := ""
		if d.ExceedsCeiling {
			flag = "  OVER"
		}
		fmt.Fprintf(&b, "%-44s %10d %10d %+7.1f%%   %10d %10d %+7.1f%%%s\n",
			d.Variant, d.RenderedBefore, d.RenderedAfter, percent*d.RenderedGrowth,
			d.MandatoryBefore, d.MandatoryAfter, percent*d.MandatoryGrowth, flag)
		for _, path := range d.AddedReads {
			fmt.Fprintf(&b, "    added mandatory read: %s\n", path)
		}
		for _, path := range d.RemovedReads {
			fmt.Fprintf(&b, "    removed mandatory read: %s\n", path)
		}
	}
	return b.String()
}

// JSON renders the report for the committed baseline.
func (r Report) JSON() ([]byte, error) { return json.MarshalIndent(r, "", "  ") }
