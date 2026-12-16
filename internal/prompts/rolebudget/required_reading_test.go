package rolebudget_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/prompts/rolebudget"
)

func TestRequiredReadingRegression(t *testing.T) {
	report, err := rolebudget.Measure(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	variants := make(map[string]rolebudget.RoleVariant)
	for _, variant := range report.Variants {
		variants[variant.Variant] = variant
	}

	t.Run("prompt-only reads", func(t *testing.T) {
		const reference = "skills/shared/references/reference-first-authoring.md"
		const guide = "skills/shared/references/acceptance-evidence.md"
		const systemic = "skills/systemic-thinking/SKILL.md"
		for name, want := range map[string][]string{
			"code-planner":                      {guide, reference},
			"code-planner (decomposition root)": {reference, systemic},
		} {
			variant, ok := variants[name]
			if !ok {
				t.Fatalf("missing measured variant %s", name)
			}
			if !slices.Equal(variant.Reads, want) {
				t.Errorf("%s reads = %v, want %v", name, variant.Reads, want)
			}
			total := 0
			for _, path := range want {
				info, err := os.Stat(filepath.Join(repoRoot(t), filepath.FromSlash(path)))
				if err != nil {
					t.Fatal(err)
				}
				total += int(info.Size())
			}
			if variant.MandatoryReadBytes != total {
				t.Errorf("%s measured %d bytes, want %d", name, variant.MandatoryReadBytes, total)
			}
		}
	})

	t.Run("authoring format", func(t *testing.T) {
		const format = "skills/architecture-planning/references/arch-plan-format.md"
		variant, ok := variants["architect"]
		if !ok {
			t.Fatal("missing measured architect variant")
		}
		if !slices.Contains(variant.Reads, format) {
			t.Errorf("architect did not count required authoring format %s; reads: %v", format, variant.Reads)
		}
	})

	t.Run("strict acceptance", func(t *testing.T) {
		const guide = "skills/shared/references/acceptance-evidence.md"
		strict, ok := variants["coder (strict acceptance)"]
		if !ok || !slices.Contains(strict.Reads, guide) || slices.Contains(variants["coder"].Reads, guide) {
			t.Errorf("acceptance guide scope: strict=%v, ordinary=%v", strict.Reads, variants["coder"].Reads)
		}
	})

	t.Run("zero to positive", func(t *testing.T) {
		baseline := rolebudget.Report{Variants: []rolebudget.RoleVariant{{Variant: "planner"}}}
		current := rolebudget.Report{Variants: []rolebudget.RoleVariant{{Variant: "planner", MandatoryReadBytes: 1}}}
		delta := rolebudget.Compare(baseline, current)[0]
		if !delta.ExceedsCeiling {
			t.Errorf("one mandatory byte exceeds a zero-byte allowance, got growth %v", delta.MandatoryGrowth)
		}
	})

	t.Run("removed read", func(t *testing.T) {
		const retired = "skills/software-architecture-review/SKILL.md"
		const replacement = "skills/systemic-thinking/SKILL.md"
		baseline := rolebudget.Report{Variants: []rolebudget.RoleVariant{{Variant: "reviewer", MandatoryReadBytes: 123, Reads: []string{retired}}}}
		current := rolebudget.Report{Variants: []rolebudget.RoleVariant{{Variant: "reviewer", MandatoryReadBytes: 123, Reads: []string{replacement}}}}
		table := rolebudget.Table(rolebudget.Compare(baseline, current))
		if !strings.Contains(table, retired) {
			t.Errorf("removed read %s disappeared from a report with equal byte totals:\n%s", retired, table)
		}
	})
}

func TestCorrectedAnchorExposesGrowthHiddenByRetiredSkill(t *testing.T) {
	const plannerReviewer = "code-plan-reviewer (decomposition root)"
	raw, err := os.ReadFile(baselinePath)
	if err != nil {
		t.Fatal(err)
	}
	var baseline rolebudget.Report
	if err := json.Unmarshal(raw, &baseline); err != nil {
		t.Fatal(err)
	}
	for _, variant := range baseline.Variants {
		if variant.Variant != plannerReviewer {
			continue
		}
		current := variant
		current.MandatoryReadBytes = 40000
		grown := rolebudget.Report{Variants: []rolebudget.RoleVariant{current}}
		stale := variant
		stale.MandatoryReadBytes = 63172
		old := rolebudget.Report{Variants: []rolebudget.RoleVariant{stale}}
		if rolebudget.Compare(old, grown)[0].ExceedsCeiling || !rolebudget.Compare(baseline, grown)[0].ExceedsCeiling {
			t.Fatalf("40,000 bytes should pass against stale 63,172 but fail against the committed %d-byte anchor", variant.MandatoryReadBytes)
		}
		return
	}
	t.Fatalf("missing baseline variant %s", plannerReviewer)
}
