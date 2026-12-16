package commands

import (
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/referencecontract"
)

// The worked carrier is followed literally, so it goes through the validators a
// real plan meets: each output reaches its own Acceptance Contract through its
// own plan_ref fragment, as planning submission resolves it.
func TestCodePlanningExampleCarrierIsExecutable(t *testing.T) {
	content, err := os.ReadFile("../../skills/shared/references/code-planning-examples.md")
	if err != nil {
		t.Fatal(err)
	}
	// The carrier holds JSON fences of its own, hence the longer outer fence.
	carriers := regexp.MustCompile("(?s)\n````markdown\n(.*?)\n````\n").FindAllStringSubmatch(string(content), -1)
	if len(carriers) != 1 {
		t.Fatalf("found %d plan carriers, want 1", len(carriers))
	}
	carrier := carriers[0][1]
	outputs := regexp.MustCompile("(?s)\n```json\n(\\[.*?\\])\n```\n").FindAllStringSubmatch(string(content), -1)
	if len(outputs) != 1 {
		t.Fatalf("found %d output[] examples, want 1", len(outputs))
	}

	var payload any
	if err := json.Unmarshal([]byte(outputs[0][1]), &payload); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidatePayload("set-task-output", map[string]any{"output": payload}); err != nil {
		t.Fatalf("output[] example refused: %v", err)
	}

	var entries []struct {
		PlanRef    string   `json:"plan_ref"`
		Validation []string `json:"validation"`
	}
	if err := json.Unmarshal([]byte(outputs[0][1]), &entries); err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("got %d outputs, want the two-child allocation", len(entries))
	}
	seen := map[string]bool{}
	for i, entry := range entries {
		path, heading, _ := strings.Cut(entry.PlanRef, "#")
		if heading == "" || seen[entry.PlanRef] {
			t.Errorf("output[%d]: plan_ref %q does not select its own task", i, entry.PlanRef)
			continue
		}
		seen[entry.PlanRef] = true
		if err := referencecontract.ValidateAcceptancePath(path); err != nil {
			t.Errorf("output[%d]: plan path: %v", i, err)
		}
		contract, err := referencecontract.ParseAcceptance(carrier, heading)
		if err != nil || contract == nil {
			t.Errorf("output[%d]: no Acceptance Contract behind %q: %v", i, entry.PlanRef, err)
			continue
		}
		if !slices.Equal(contract.Validation, entry.Validation) {
			t.Errorf("output[%d]: contract validation %q differs from output %q", i, contract.Validation, entry.Validation)
		}
	}

	// Without the fragment the two declarations are ambiguous.
	if _, err := referencecontract.ParseAcceptance(carrier, ""); err == nil || !strings.Contains(err.Error(), "exactly one Acceptance Contract marker, got 2") {
		t.Errorf("bare plan path: error = %v, want the two-marker refusal", err)
	}
}
