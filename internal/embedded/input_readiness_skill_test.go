package embedded

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// inputReadinessEstimateFragments pin the estimate mode and the guards that
// keep it apart from the rigorous readiness verdict.
var inputReadinessEstimateFragments = []string{
	"Two modes. **Rigorous** (the default) judges one document and gives a verdict.",
	"Open with: \"Estimate, not the readiness gate.\"",
	"An estimate is never a verdict: it never passes a gate and is never recorded as readiness.",
	"independence binds the rigorous mode only",
	"Measure against this run's scope (its in items).",
}

// inputReadinessSystemicFragments pin the systemic pass as a condition of every
// rigorous verdict, its blocker rule, and its read-only handling of findings.
// The last one keeps the pass (step 5) out of the estimate mode.
var inputReadinessSystemicFragments = []string{
	"In rigorous mode, always invoke `systemic-thinking` on the document, whatever steps 2 to 4 found.",
	"Without it, issue no verdict.",
	"it leaves open a decision this run needs and the human owns at this entry point",
	"Assess every relevant issue, including previously documented ones.",
	"Skip the skill's issue-registry filtering, persistence steps and save prompt.",
	"| Systemic coherence | Pass / Note / Blocker |",
	"not the delta, systemic pass included",
	"Apply steps 2 to 4 to the material as a whole",
}

func TestInputReadinessHasAnEstimateMode(t *testing.T) {
	assertInputReadinessFragments(t, "estimate", inputReadinessEstimateFragments)
}

func TestInputReadinessRequiresASystemicPass(t *testing.T) {
	assertInputReadinessFragments(t, "systemic pass", inputReadinessSystemicFragments)
}

func assertInputReadinessFragments(t *testing.T, rule string, fragments []string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(findRepoRoot(t), "skills", "check-liza-input-readiness", "SKILL.md"))
	if err != nil {
		t.Fatalf("read check-liza-input-readiness: %v", err)
	}
	content := strings.Join(strings.Fields(string(raw)), " ")
	for _, fragment := range fragments {
		if !strings.Contains(content, fragment) {
			t.Errorf("check-liza-input-readiness: missing %s rule %q", rule, fragment)
		}
	}
}
