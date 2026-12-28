package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/models"
)

func resetRunReportCLI(t *testing.T) {
	t.Helper()
	reset := func() {
		for _, name := range []string{"format", "json", "run-root", "observations", "baseline-run", "baseline-observations"} {
			resetFlagIfPresent(runReportCmd, name)
		}
	}
	reset()
	t.Cleanup(reset)
}

func TestRunReportCommandWiring(t *testing.T) {
	resetRunReportCLI(t)
	projectRoot, _ := setupMutationTestProject(t, func(state *models.State) {
		state.Extra = map[string]any{"run": map[string]any{"id": "run-1"}}
	})
	stdout, err := executeRootCommandCapture(t, projectRoot, "run-report", "--json")
	if err != nil {
		t.Fatalf("run-report --json: %v\n%s", err, stdout)
	}
	if envelope := parseEnvelope(t, stdout); envelope["ok"] != true || !strings.Contains(stdout, `"run_id":"run-1"`) {
		t.Errorf("envelope = %s", stdout)
	}

	// Another run is named by its directory, from a project of its own.
	resetRunReportCLI(t)
	elsewhere, _ := setupMutationTestProject(t, nil)
	var text bytes.Buffer
	runReportCmd.SetOut(&text)
	t.Cleanup(func() { runReportCmd.SetOut(nil) })
	if err := executeRootCommand(t, elsewhere, "run-report", "--run-root", projectRoot); err != nil || !strings.Contains(text.String(), "Run run-1:") {
		t.Errorf("run-report --run-root = %v\n%s", err, text.String())
	}

	resetRunReportCLI(t)
	stdout, err = executeRootCommandCapture(t, projectRoot, "run-report", "--json", "--observations", "/nonexistent.yaml")
	if err == nil || parseEnvelope(t, stdout)["ok"] != false {
		t.Errorf("a missing observations file = %v\n%s", err, stdout)
	}
}

func TestRunReportHelpUsesTheActiveBrand(t *testing.T) {
	name, binary, project := brand.NameLower, brand.BinaryName, brand.ProjectDirName
	brand.NameLower, brand.BinaryName, brand.ProjectDirName = "acme", "acme", ".acme"
	t.Cleanup(func() { brand.NameLower, brand.BinaryName, brand.ProjectDirName = name, binary, project })
	if help := runReportLong(); strings.Contains(strings.ToLower(help), "liza") || !strings.Contains(help, "acme run-report --json") || !strings.Contains(help, ".acme directory") {
		t.Errorf("help is not in the active brand:\n%s", help)
	}
}
