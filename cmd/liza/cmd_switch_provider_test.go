package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/commands"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

const switchModelsFile = "# operator notes\ndefaults:\n  reviewer: {cli: claude} # keep me\n"

// setupSwitchProviderCLI writes a RUNNING project whose reviewers run claude
// and whose configured tool "stubcli" runs script, with one task awaiting review.
func setupSwitchProviderCLI(t *testing.T, script string) string {
	t.Helper()
	root := setupAdmissionLimitCLI(t)
	stub := testhelpers.WriteShellStub(t, filepath.Join(t.TempDir(), "stubcli"), script)
	state := testhelpers.CreateValidState()
	state.Config.Mode = models.SystemModeRunning
	state.Config.AgentTools = map[string]models.AgentToolConfig{"stubcli": {Executable: stub}}
	now := time.Now().UTC()
	state.Agents = map[string]models.Agent{"orchestrator-1": testhelpers.RegisteredTestAgent("orchestrator")}
	state.Tasks = []models.Task{testhelpers.BuildTaskByStatus("review-1", models.TaskStatusReadyForReview, now)}
	testhelpers.WriteInitialState(t, paths.New(root).StatePath(), state)
	writeSwitchModels(t, root, switchModelsFile)
	return root
}

func writeSwitchModels(t *testing.T, root, content string) {
	t.Helper()
	if err := os.WriteFile(paths.New(root).ModelsPath(), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readSwitchModels(t *testing.T, root string) string {
	t.Helper()
	data, err := os.ReadFile(paths.New(root).ModelsPath())
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A provider that cannot answer is refused with the failing check named, and
// the reviewers keep the provider they had.
func TestSwitchProviderRefusesProviderThatFailsPreflight(t *testing.T) {
	root := setupSwitchProviderCLI(t, "#!/bin/sh\nexit 7\n")

	stdout, err := executeRootCommandCapture(t, root, "switch-provider", "reviewer", "--cli", "stubcli", "--reason", "test")
	if err == nil {
		t.Fatalf("switch succeeded, want a refusal (%s)", stdout)
	}
	if !strings.Contains(err.Error(), "minimal call") || !strings.Contains(err.Error(), "stubcli") {
		t.Errorf("error = %v, want the provider and its failing check named", err)
	}
	if got := readSwitchModels(t, root); got != switchModelsFile {
		t.Errorf("models file changed on a refused switch:\n%s", got)
	}
}

// Staffing a role on a CLI its own selection does not name is a provider
// change too: the pool starts nothing on a provider that fails its preflight.
func TestRepairAgentPoolExplicitCLIRefusesProviderThatFailsPreflight(t *testing.T) {
	root := setupSwitchProviderCLI(t, "#!/bin/sh\nexit 7\n")
	started := 0
	t.Cleanup(commands.SetRepairAgentPoolSpawnForTest(func(_, _, _, _ string, _ bool, _ int) (int, error) {
		started++
		return 12345, nil
	}))

	_, err := executeRootCommandCapture(t, root, "repair-agent-pool", "--cli", "stubcli")
	if started != 0 {
		t.Errorf("started %d agent(s) on a provider that fails its preflight, want none", started)
	}
	if err == nil || !strings.Contains(err.Error(), "minimal call") {
		t.Errorf("error = %v, want the failing check named", err)
	}
}

const (
	switchOutputMarker = "SWITCH-OUTPUT-MARKER"
	// answeringStub joins the prompt's two numbers in the other order.
	answeringStub = `#!/bin/sh
input="$* $(cat)"
set -- $(printf '%s\n' "$input" | grep -oE '[0-9]{5} [0-9]{5}' | tail -n 1)
printf 'SWITCH-OUTPUT-MARKER %s%s\n' "$2" "$1"
printf 'SWITCH-OUTPUT-MARKER\n' >&2
`
)

func TestSwitchProviderSwitchesAProviderThatAnswers(t *testing.T) {
	root := setupSwitchProviderCLI(t, answeringStub)

	stdout, err := executeRootCommandCapture(t, root, "switch-provider", "reviewer", "--cli", "stubcli", "--reason", "test", "--json")
	if err != nil {
		t.Fatalf("switch failed: %v (%s)", err, stdout)
	}
	if want := strings.Replace(switchModelsFile, "cli: claude", "cli: stubcli", 1); readSwitchModels(t, root) != want {
		t.Errorf("models file =\n%s\nwant\n%s", readSwitchModels(t, root), want)
	}
	if strings.Contains(stdout, switchOutputMarker) {
		t.Errorf("the result holds provider output: %s", stdout)
	}
	result, _ := parseEnvelope(t, stdout)["result"].(map[string]any)
	if to, _ := result["to"].(map[string]any); result["changed"] != true || to["cli"] != "stubcli" {
		t.Errorf("result = %v, want the change to stubcli", result)
	}
}

func TestSwitchProviderIsOperatorOnly(t *testing.T) {
	root := setupSwitchProviderCLI(t, answeringStub)
	t.Setenv(brand.EnvName("AGENT_ID"), "coder-1")
	_, err := executeRootCommandCapture(t, root, "switch-provider", "reviewer", "--cli", "stubcli", "--reason", "test")
	if err == nil || !strings.Contains(err.Error(), "operator-only") {
		t.Errorf("error = %v, want an operator-only refusal", err)
	}
	if got := readSwitchModels(t, root); got != switchModelsFile {
		t.Errorf("models file changed:\n%s", got)
	}
}

// The pool's preflight runs only for a start on a CLI the selection does not
// name: not for a dry run, nor for the selected CLI.
func TestRepairAgentPoolPreflightsOnlyAnotherProvider(t *testing.T) {
	for name, tc := range map[string]struct {
		models string
		args   []string
		starts int
	}{
		"dry run":      {switchModelsFile, []string{"--dry-run"}, 0},
		"selected CLI": {"defaults:\n  reviewer: {cli: stubcli}\n", nil, 1},
	} {
		t.Run(name, func(t *testing.T) {
			root := setupSwitchProviderCLI(t, "#!/bin/sh\nexit 7\n")
			writeSwitchModels(t, root, tc.models)
			started := 0
			t.Cleanup(commands.SetRepairAgentPoolSpawnForTest(func(_, _, _, _ string, _ bool, _ int) (int, error) {
				started++
				return 12345, nil
			}))
			if _, err := executeRootCommandCapture(t, root, append([]string{"repair-agent-pool", "--cli", "stubcli"}, tc.args...)...); err != nil {
				t.Errorf("repair failed: %v", err)
			}
			if started != tc.starts {
				t.Errorf("started %d agent(s), want %d", started, tc.starts)
			}
		})
	}
}
