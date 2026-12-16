package rolebudget

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/pipeline"
	"github.com/liza-mas/liza/internal/prompts"
)

// A skill may link a shared reference with a heading anchor; the read set
// must count the file either way, and must not count links elsewhere.
func TestSharedReferenceLinkAcceptsAnchors(t *testing.T) {
	cases := map[string]string{
		"see [x](../shared/references/reference-first-authoring.md)":                      "reference-first-authoring.md",
		"see [x](../shared/references/reference-first-authoring.md#priority-commitments)": "reference-first-authoring.md",
		"see [x](../../skills/shared/references/acceptance-evidence.md#proofs)":           "acceptance-evidence.md",
		"see [x](../other/references/reference-first-authoring.md)":                       "",
		"see [x](../shared/references/notes.txt)":                                         "",
	}
	for input, want := range cases {
		m := sharedReferenceLink.FindStringSubmatch(input)
		got := ""
		if m != nil {
			got = m[1]
		}
		if got != want {
			t.Errorf("%q: matched %q, want %q", input, got, want)
		}
	}
}

func TestMandatoryReadsUnifiesRoutesAndLimitsAuthoringFormats(t *testing.T) {
	root := t.TempDir()
	const (
		skill = "skills/spec-review/SKILL.md"
		sys   = "skills/systemic-thinking/SKILL.md"
		ref   = "skills/shared/references/guide.md"
		local = "skills/spec-review/references/format.md"
	)
	inputs := map[string]string{
		skill: "[Guide](../shared/references/guide.md)\n\n# Output Format\n[Format](references/format.md)\n\n# Navigation\n[Optional](references/missing.md)\n",
		sys:   "systemic instructions",
		ref:   "shared instructions",
		local: "output instructions",
	}
	for path, content := range inputs {
		fullPath := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	config, err := pipeline.LoadEmbeddedReference()
	if err != nil {
		t.Fatal(err)
	}
	resolver := pipeline.NewResolver(config)
	declared := prompts.RequiredReads{Skills: []string{"spec-review", "spec-review"}, SharedReferences: []string{"guide.md", "guide.md"}}

	for _, tc := range []struct {
		role string
		want []string
	}{
		{"code-plan-reviewer", []string{ref, skill, local, sys}},
		{"code-planner", []string{ref, skill}},
	} {
		t.Run(tc.role, func(t *testing.T) {
			got, bytes, err := mandatoryReads(root, resolver, tc.role, declared)
			if err != nil {
				t.Fatal(err)
			}
			total := 0
			for _, path := range tc.want {
				total += len(inputs[path])
			}
			if !slices.Equal(got, tc.want) || bytes != total {
				t.Errorf("mandatory reads = %v (%d bytes), want %v (%d bytes)", got, bytes, tc.want, total)
			}
		})
	}
}

func TestMandatoryReadsRejectsMissingPromptFile(t *testing.T) {
	config, err := pipeline.LoadEmbeddedReference()
	if err != nil {
		t.Fatal(err)
	}
	declared := prompts.RequiredReads{SharedReferences: []string{"missing.md"}}
	_, _, err = mandatoryReads(t.TempDir(), pipeline.NewResolver(config), "code-planner", declared)
	if err == nil || !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "skills/shared/references/missing.md") {
		t.Fatalf("expected a missing required file diagnostic, got %v", err)
	}
}
