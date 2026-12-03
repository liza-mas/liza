package prompts

import (
	"strings"
	"testing"
)

// The blocked wake names its idle-run re-checks and says only a
// recorded assessment ends them; without any the line is not rendered.
func TestBlockedWakeNamesIdleRechecks(t *testing.T) {
	output, err := buildInstructionsForWakeTrigger("BLOCKED_TASKS", "orchestrator-1",
		wakeTemplateData{BlockedScope: &blockedScopeData{TaskIDs: []string{"task-1", "task-2"}, IdleRechecks: []string{"task-2"}}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Idle-run re-checks (work merged since their last assessment; nothing else can run): task-2.", "only that ends the wake"} {
		if !strings.Contains(output, want) {
			t.Errorf("blocked wake missing %q", want)
		}
	}
	output, err = buildInstructionsForWakeTrigger("BLOCKED_TASKS", "orchestrator-1",
		wakeTemplateData{BlockedScope: &blockedScopeData{TaskIDs: []string{"task-1"}}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output, "Idle-run re-checks") {
		t.Error("idle re-check line rendered without re-checks")
	}
}
