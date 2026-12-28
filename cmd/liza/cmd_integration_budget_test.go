package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

func setupIntegrationBudgetCLI(t *testing.T) string {
	t.Helper()
	resetRootCmdForTest(t)
	t.Setenv(brand.EnvName("AGENT_ID"), "")
	t.Setenv(brand.LegacyEnvName("AGENT_ID"), "")
	root := t.TempDir()
	testhelpers.SetupTestGitRepo(t, root)
	statePath, _ := testhelpers.SetupLizaDir(t, root)
	state := testhelpers.CreateValidState()
	state.Config.DeepReview = &models.DeepReviewConfig{Enabled: true}
	testhelpers.WriteInitialState(t, statePath, state)
	return root
}

func TestIntegrationBudgetCLILifecycle(t *testing.T) {
	root := setupIntegrationBudgetCLI(t)

	// WHEN the change is requested without an approval
	stdout, err := executeRootCommandCapture(t, root, "integration-budget", "set", "repair-rounds", "3", "--json")
	if err == nil {
		t.Fatalf("change without approval accepted: %s", stdout)
	}
	refusal, _ := parseEnvelope(t, stdout)["error"].(map[string]any)
	details, _ := refusal["details"].(map[string]any)
	approval, _ := details["required_approval"].(string)
	if details["code"] != "approval_missing" || !strings.HasSuffix(approval, "repair-rounds change 1, from 2 to 3") {
		t.Fatalf("refusal = %s, want the phrase to type", stdout)
	}

	// THEN the phrase a person typed commits it
	resetRootCmdForTest(t)
	stdout, err = executeRootCommandCapture(t, root, "integration-budget", "set", "repair-rounds", "3",
		"--approval", approval, "--approved-by", "Ada Owner", "--reason", "third report", "--json")
	if err != nil {
		t.Fatalf("approved change: %s, %v", stdout, err)
	}
	result, _ := parseEnvelope(t, stdout)["result"].(map[string]any)
	change, _ := result["change"].(map[string]any)
	if result["outcome"] != "replaced" || change["approver"] != "Ada Owner" || change["from"] != 2.0 || change["to"] != 3.0 {
		t.Fatalf("result = %s", stdout)
	}
	state, err := db.New(paths.New(root).StatePath()).Read()
	if err != nil || state.Config.DeepReview.RepairRoundLimit != 3 {
		t.Fatalf("stored limit = %+v, %v; want 3", state.Config.DeepReview, err)
	}

	resetRootCmdForTest(t)
	stdout, err = executeRootCommandCapture(t, root, "integration-budget", "show")
	if err != nil {
		t.Fatal(err)
	}
	var row []string
	for line := range strings.Lines(stdout) {
		if fields := strings.Fields(line); len(fields) > 0 && fields[0] == "repair-rounds" {
			row = fields
		}
	}
	if got := strings.Join(row, " "); got != "repair-rounds 3 2 0 1 -" {
		t.Fatalf("show row = %q in\n%s", got, stdout)
	}
}

func TestIntegrationBudgetCLIRefusals(t *testing.T) {
	for _, tc := range []struct {
		name     string
		args     []string
		agent    bool
		fragment string
	}{
		{name: "agent identity", agent: true, args: []string{"integration-budget", "set", "repair-rounds", "3", "--json"}, fragment: "operator-only"},
		{name: "unknown budget", args: []string{"integration-budget", "set", "token-limit", "3", "--json"}, fragment: "integration-rechecks"},
		{name: "not a number", args: []string{"integration-budget", "set", "repair-rounds", "three", "--json"}, fragment: "integer"},
		{name: "config set", args: []string{"config", "set", "config.deep_review.repair_round_limit", "3", "--json"}, fragment: "integration-budget set repair-rounds"},
		{name: "config set global", args: []string{"config", "set", "config.max_global_integration_generations", "4", "--json"}, fragment: "integration-budget set global-generations"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := setupIntegrationBudgetCLI(t)
			if tc.agent {
				t.Setenv(brand.EnvName("AGENT_ID"), "orchestrator-1")
			}
			before, err := os.ReadFile(paths.New(root).StatePath())
			if err != nil {
				t.Fatal(err)
			}
			stdout, err := executeRootCommandCapture(t, root, tc.args...)
			if err == nil || !strings.Contains(stdout, tc.fragment) {
				t.Fatalf("got %s, %v; want a refusal naming %q", stdout, err, tc.fragment)
			}
			after, err := os.ReadFile(paths.New(root).StatePath())
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Fatal("refusal changed state")
			}
		})
	}
}
