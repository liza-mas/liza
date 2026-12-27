package embedded

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/paths"
)

func TestSessionContextHook_NamesGlobalCore(t *testing.T) {
	previous := brand.GlobalDirName
	brand.GlobalDirName = ".acme-contracts"
	t.Cleanup(func() { brand.GlobalDirName = previous })
	hook := writeSessionContextHook(t)
	projectRoot := t.TempDir()
	output := runSessionContextHook(t, hook, sessionStartPayload(t, projectRoot), nil, 0)
	context := sessionStartAdditionalContext(t, output)
	if !strings.Contains(context, "~/.acme-contracts/CORE.md is already in your system prompt") {
		t.Fatalf("startup context does not name branded global CORE path: %s", context)
	}
}

func TestSessionContextHook_EmitsSessionStartContextForIndexedRepo(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	hookPath := writeSessionContextHook(t)
	projectRoot := t.TempDir()
	writePairingProjectDocs(t, projectRoot)
	writeIndexedRepoMarkers(t, projectRoot)

	output := runSessionContextHook(t, hookPath, sessionStartPayload(t, projectRoot), nil, 0)
	var got struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(output), &got); err != nil {
		t.Fatalf("session context output is not JSON: %v\n%s", err, output)
	}
	if got.HookSpecificOutput.HookEventName != "SessionStart" {
		t.Fatalf("hookEventName = %q, want SessionStart", got.HookSpecificOutput.HookEventName)
	}

	context := got.HookSpecificOutput.AdditionalContext
	for _, want := range []string{
		"~/" + paths.GlobalDirName() + "/CORE.md is already in your system prompt; do not re-read it at session start. MANDATORY: Read the documents listed as required. DO NOT fake reads. DO read them FULLY, one tool call at a time in the required order. DO NOT batch or parallelize reads. Complete the initialization sequence before doing ANYTHING else. User prompt is not a replacement and should be considered only after the init sequence is complete.",
		"complete. ~/" + paths.GlobalDirName() + "/PAIRING_MODE.md",
		"~/" + paths.GlobalDirName() + "/AGENT_TOOLS.md",
		"REPOSITORY.md",
		"docs/USAGE.md",
		"~/" + paths.GlobalDirName() + "/COLLABORATION_CONTINUITY.md",
		brand.NameTitle + " repository indexes detected",
		"stacklit derive --ai-summary -i '" + emitted(filepath.Join(projectRoot, "stacklit.json")) + "'",
		"Go index: " + emitted(filepath.Join(projectRoot, "go.scip")),
		"Python index: " + emitted(filepath.Join(projectRoot, "python.scip")),
		"scip-search symbols --index <index-path> --name Foo --name Bar",
		"scip-search packages --index <index-path> --prefix com.example",
		"scip-search references --index <index-path> --name Handler --one-line",
		"scip-search references --index <index-path> --symbol '<exact-foo>' --symbol '<exact-bar>' --location-only",
		"scip-search implementations --index <index-path> --name Interface --one-line (implementation rows may be absent for Python)",
		"scip-search impact --index <index-path> --symbol '<exact-symbol>' --one-line",
		"scip-search graph --index <index-path> --symbol '<exact-symbol>' --markdown",
		"do not reflect uncommitted changes",
	} {
		if !strings.Contains(context, want) {
			t.Fatalf("session context missing %q, got:\n%s", want, context)
		}
	}
	wantCounts := map[string]int{
		"scip-search symbols --index":         1,
		"scip-search packages --index":        1,
		"scip-search references --index":      2,
		"scip-search implementations --index": 1,
		"scip-search graph --index":           1,
		"scip-search impact --index":          1,
	}
	for needle, want := range wantCounts {
		if got := strings.Count(context, needle); got != want {
			t.Fatalf("session context should include %d compact %q example(s), got %d in:\n%s", want, needle, got, context)
		}
	}
	for _, unwanted := range []string{
		"scip-search symbols --index '" + emitted(filepath.Join(projectRoot, "go.scip")) + "'",
		"scip-search symbols --index '" + emitted(filepath.Join(projectRoot, "python.scip")) + "'",
	} {
		if strings.Contains(context, unwanted) {
			t.Fatalf("session context should not repeat path-specific SCIP commands, found %q in:\n%s", unwanted, context)
		}
	}
}

func TestSessionContextHook_AvoidsBash4CaseConversion(t *testing.T) {
	for _, pattern := range []string{",,}", "^^}"} {
		if strings.Contains(string(sessionContextHookContent), pattern) {
			t.Fatalf("session-context.sh uses Bash 4-only case conversion %q", pattern)
		}
	}
}

func TestSessionContextHook_InstructsAgentsToRunStacklitSummaryWhenAvailable(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	hookPath := writeSessionContextHook(t)
	projectRoot := t.TempDir()
	writePairingProjectDocs(t, projectRoot)
	writeIndexedRepoMarkers(t, projectRoot)

	output := runSessionContextHook(t, hookPath, sessionStartPayload(t, projectRoot), nil, 0)
	context := sessionStartAdditionalContext(t, output)
	want := "Run `stacklit derive --ai-summary -i '" + emitted(filepath.Join(projectRoot, "stacklit.json")) + "'` at the end of the session initialization."
	if !strings.Contains(context, want) {
		t.Fatalf("startup context should instruct agent to run stacklit summary, missing %q in:\n%s", want, context)
	}
	if strings.Contains(context, "Stacklit summary:") {
		t.Fatalf("startup context should not inline stacklit summary, got:\n%s", context)
	}
}

func TestSessionContextHook_StillEmitsContextWhenStacklitFails(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	hookPath := writeSessionContextHook(t)
	projectRoot := t.TempDir()
	writePairingProjectDocs(t, projectRoot)
	writeIndexedRepoMarkers(t, projectRoot)
	binDir := t.TempDir()
	stacklitPath := filepath.Join(binDir, "stacklit")
	if err := os.WriteFile(stacklitPath, []byte("#!/bin/sh\necho boom >&2\nexit 42\n"), 0755); err != nil {
		t.Fatalf("write failing stacklit: %v", err)
	}

	output := runSessionContextHook(t, hookPath, sessionStartPayload(t, projectRoot), []string{
		"PATH=" + binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
	}, 0)
	context := sessionStartAdditionalContext(t, output)
	if !strings.Contains(context, "MANDATORY: Read the documents listed as required") ||
		!strings.Contains(context, "stacklit derive --ai-summary") {
		t.Fatalf("startup context should remain useful after stacklit failure, got:\n%s", context)
	}
	if strings.Contains(context, "Stacklit summary:") || strings.Contains(context, "boom") {
		t.Fatalf("failing stacklit output should not be surfaced, got:\n%s", context)
	}
}

func TestSessionContextHook_UsesMultiAgentModeForLizaAgentSessions(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	hookPath := writeSessionContextHook(t)
	projectRoot := t.TempDir()

	output := runSessionContextHook(t, hookPath, sessionStartPayload(t, projectRoot), []string{
		"LIZA_AGENT_ID=coder-1",
	}, 0)
	context := sessionStartAdditionalContext(t, output)
	if !strings.Contains(context, "~/"+paths.GlobalDirName()+"/MULTI_AGENT_MODE.md") {
		t.Fatalf("startup context should name MULTI_AGENT_MODE for Liza agents, got:\n%s", context)
	}
	if strings.Contains(context, "~/"+paths.GlobalDirName()+"/PAIRING_MODE.md") ||
		strings.Contains(context, "REPOSITORY.md") ||
		strings.Contains(context, "docs/USAGE.md") {
		t.Fatalf("Liza agent context should not include Pairing-only docs, got:\n%s", context)
	}
}

func TestSessionContextHook_EmitsInitContextWithoutLizaIndexHook(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	hookPath := writeSessionContextHook(t)
	projectRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectRoot, "stacklit.json"), []byte("{}\n"), 0644); err != nil {
		t.Fatalf("write stacklit index: %v", err)
	}

	output := runSessionContextHook(t, hookPath, sessionStartPayload(t, projectRoot), nil, 0)
	context := sessionStartAdditionalContext(t, output)
	if !strings.Contains(context, "MANDATORY: Read the documents listed as required") {
		t.Fatalf("startup context should include initialization reminder, got:\n%s", context)
	}
	if strings.Contains(context, brand.NameTitle+" repository indexes detected") {
		t.Fatalf("startup context should omit index paths without liza-index hook, got:\n%s", context)
	}
}

func TestSessionContextHook_EmitsInitContextWithoutIndexes(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	hookPath := writeSessionContextHook(t)
	projectRoot := t.TempDir()
	hooksDir := filepath.Join(projectRoot, ".git", "hooks")
	if err := os.MkdirAll(hooksDir, 0755); err != nil {
		t.Fatalf("create git hooks dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(hooksDir, "post-commit"), []byte("#!/bin/sh\n"+brand.BinaryName+"-index\n"), 0755); err != nil {
		t.Fatalf("write post-commit hook: %v", err)
	}

	output := runSessionContextHook(t, hookPath, sessionStartPayload(t, projectRoot), nil, 0)
	context := sessionStartAdditionalContext(t, output)
	if !strings.Contains(context, "MANDATORY: Read the documents listed as required") {
		t.Fatalf("startup context should include initialization reminder, got:\n%s", context)
	}
	if strings.Contains(context, brand.NameTitle+" repository indexes detected") {
		t.Fatalf("startup context should omit index paths without indexes, got:\n%s", context)
	}
}

func TestSessionContextHook_EmitsAdrDirectoryWhenPresent(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	hookPath := writeSessionContextHook(t)
	projectRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projectRoot, "specs", "architecture", "ADR"), 0755); err != nil {
		t.Fatalf("create ADR directory: %v", err)
	}

	output := runSessionContextHook(t, hookPath, sessionStartPayload(t, projectRoot), nil, 0)
	context := sessionStartAdditionalContext(t, output)
	if !strings.Contains(context, " // ADRs: specs/architecture/ADR") {
		t.Fatalf("startup context should include ADR directory, got:\n%s", context)
	}
	if strings.Contains(context, brand.NameTitle+" repository indexes detected") {
		t.Fatalf("ADR-only context should not claim repository indexes, got:\n%s", context)
	}
}

func TestSessionContextHook_OmitsAdrDirectoryWhenMissing(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	hookPath := writeSessionContextHook(t)
	projectRoot := t.TempDir()
	writeIndexedRepoMarkers(t, projectRoot)

	output := runSessionContextHook(t, hookPath, sessionStartPayload(t, projectRoot), nil, 0)
	context := sessionStartAdditionalContext(t, output)
	if strings.Contains(context, " // ADRs: specs/architecture/ADR") {
		t.Fatalf("startup context should omit missing ADR directory, got:\n%s", context)
	}
}

func TestSessionContextHook_EmitsStacklitBlockOnlyWhenStacklitArtifactExists(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	hookPath := writeSessionContextHook(t)
	projectRoot := t.TempDir()
	writeLizaIndexHook(t, projectRoot)
	if err := os.WriteFile(filepath.Join(projectRoot, "stacklit.json"), []byte("{}\n"), 0644); err != nil {
		t.Fatalf("write stacklit index: %v", err)
	}

	output := runSessionContextHook(t, hookPath, sessionStartPayload(t, projectRoot), nil, 0)
	context := sessionStartAdditionalContext(t, output)
	for _, want := range []string{
		brand.NameTitle + " repository indexes detected",
		"Stacklit index: " + emitted(filepath.Join(projectRoot, "stacklit.json")),
		"stacklit derive --ai-summary -i '" + emitted(filepath.Join(projectRoot, "stacklit.json")) + "'",
	} {
		if !strings.Contains(context, want) {
			t.Fatalf("startup context missing %q, got:\n%s", want, context)
		}
	}
	for _, notWant := range []string{
		"SCIP indexes:",
		"scip-search symbols --index",
		"Semble semantic search is available",
	} {
		if strings.Contains(context, notWant) {
			t.Fatalf("startup context should omit unavailable optional block %q, got:\n%s", notWant, context)
		}
	}
}

func TestSessionContextHook_EmitsScipBlockOnlyWhenScipArtifactExists(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	hookPath := writeSessionContextHook(t)
	projectRoot := t.TempDir()
	writeLizaIndexHook(t, projectRoot)
	if err := os.WriteFile(filepath.Join(projectRoot, "go.scip"), []byte("index\n"), 0644); err != nil {
		t.Fatalf("write Go SCIP index: %v", err)
	}

	output := runSessionContextHook(t, hookPath, sessionStartPayload(t, projectRoot), nil, 0)
	context := sessionStartAdditionalContext(t, output)
	for _, want := range []string{
		brand.NameTitle + " repository indexes detected",
		"SCIP indexes:",
		"Go index: " + emitted(filepath.Join(projectRoot, "go.scip")),
		"scip-search symbols --index <index-path> --name Foo --name Bar",
		"scip-search graph --index <index-path> --symbol '<exact-symbol>' --markdown",
	} {
		if !strings.Contains(context, want) {
			t.Fatalf("startup context missing %q, got:\n%s", want, context)
		}
	}
	for _, notWant := range []string{
		"Stacklit index:",
		"stacklit derive --ai-summary",
		"Semble semantic search is available",
	} {
		if strings.Contains(context, notWant) {
			t.Fatalf("startup context should omit unavailable optional block %q, got:\n%s", notWant, context)
		}
	}
}

func TestSessionContextHook_EmitsFunctionalClustersWhenEnabledAndArtifactExists(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	hookPath := writeSessionContextHook(t)
	projectRoot := t.TempDir()
	clustersPath := filepath.Join(projectRoot, "functional-clusters.json")
	if err := os.WriteFile(clustersPath, []byte("{}\n"), 0644); err != nil {
		t.Fatalf("write functional clusters artifact: %v", err)
	}

	output := runSessionContextHook(t, hookPath, sessionStartPayload(t, projectRoot), []string{
		"LIZA_ENABLE_FUNCTIONAL_CLUSTERS=true",
	}, 0)
	context := sessionStartAdditionalContext(t, output)
	for _, want := range []string{
		"Functional clusters artifact: " + emitted(clustersPath),
		"functional-clusters list --clusters '" + emitted(clustersPath) + "'",
		"functional-clusters explain --clusters '" + emitted(clustersPath) + "' '<exact-member-symbol>'",
		"Functional clusters are advisory and may be stale",
	} {
		if !strings.Contains(context, want) {
			t.Fatalf("startup context missing %q, got:\n%s", want, context)
		}
	}
	for _, notWant := range []string{
		brand.NameTitle + " repository indexes detected",
		"Stacklit index:",
		"SCIP indexes:",
		"Semble semantic search is available",
	} {
		if strings.Contains(context, notWant) {
			t.Fatalf("startup context should omit unavailable optional block %q, got:\n%s", notWant, context)
		}
	}
}

func TestSessionContextHook_EmptyBrandedFunctionalClustersGateSuppressesLegacyAlias(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	restore := setSessionContextHookBrandEnvPrefix(t, "ACME_AGENT")
	defer restore()

	hookPath := writeSessionContextHook(t)
	projectRoot := t.TempDir()
	clustersPath := filepath.Join(projectRoot, "functional-clusters.json")
	if err := os.WriteFile(clustersPath, []byte("{}\n"), 0644); err != nil {
		t.Fatalf("write functional clusters artifact: %v", err)
	}

	output := runSessionContextHook(t, hookPath, sessionStartPayload(t, projectRoot), []string{
		"ACME_AGENT_ENABLE_FUNCTIONAL_CLUSTERS=",
		"LIZA_ENABLE_FUNCTIONAL_CLUSTERS=true",
	}, 0)
	context := sessionStartAdditionalContext(t, output)
	if strings.Contains(context, "Functional clusters artifact:") {
		t.Fatalf("startup context should omit functional clusters when branded gate is explicitly empty, got:\n%s", context)
	}
}

func TestSessionContextHook_OmitsFunctionalClustersWithoutGateOrArtifact(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	hookPath := writeSessionContextHook(t)
	projectRoot := t.TempDir()
	clustersPath := filepath.Join(projectRoot, "functional-clusters.json")
	if err := os.WriteFile(clustersPath, []byte("{}\n"), 0644); err != nil {
		t.Fatalf("write functional clusters artifact: %v", err)
	}

	output := runSessionContextHook(t, hookPath, sessionStartPayload(t, projectRoot), nil, 0)
	context := sessionStartAdditionalContext(t, output)
	if strings.Contains(context, "Functional clusters artifact:") {
		t.Fatalf("startup context should omit functional clusters without env gate, got:\n%s", context)
	}

	if err := os.Remove(clustersPath); err != nil {
		t.Fatalf("remove functional clusters artifact: %v", err)
	}
	output = runSessionContextHook(t, hookPath, sessionStartPayload(t, projectRoot), []string{
		"LIZA_ENABLE_FUNCTIONAL_CLUSTERS=true",
	}, 0)
	context = sessionStartAdditionalContext(t, output)
	if strings.Contains(context, "Functional clusters artifact:") {
		t.Fatalf("startup context should omit functional clusters without artifact, got:\n%s", context)
	}
}

func TestSessionContextHook_FiltersMissingPairingProjectDocs(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	hookPath := writeSessionContextHook(t)
	projectRoot := t.TempDir()

	output := runSessionContextHook(t, hookPath, sessionStartPayload(t, projectRoot), nil, 0)
	context := sessionStartAdditionalContext(t, output)
	if !strings.Contains(context, "~/"+paths.GlobalDirName()+"/PAIRING_MODE.md") ||
		!strings.Contains(context, "~/"+paths.GlobalDirName()+"/AGENT_TOOLS.md") ||
		!strings.Contains(context, "~/"+paths.GlobalDirName()+"/COLLABORATION_CONTINUITY.md") {
		t.Fatalf("startup context missing required Pairing globals, got:\n%s", context)
	}
	for _, notWant := range []string{"REPOSITORY.md", "docs/USAGE.md", emitted(projectRoot) + "/GUARDRAILS.md"} {
		if strings.Contains(context, notWant) {
			t.Fatalf("startup context should filter missing %q, got:\n%s", notWant, context)
		}
	}
	// CORE asks for GUARDRAILS.md "if present": silence made agents probe (DEV-1294).
	if !strings.Contains(context, "This checkout has no GUARDRAILS.md: skip it") {
		t.Fatalf("startup context does not say GUARDRAILS.md is absent, got:\n%s", context)
	}
}

func TestSessionContextHook_UsesGlobalDirNameWhenItDiffersFromNameLower(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	previousNameLower, previousGlobalDirName := brand.NameLower, brand.GlobalDirName
	brand.NameLower = "acme"
	brand.GlobalDirName = ".acme-agent"
	t.Cleanup(func() {
		brand.NameLower = previousNameLower
		brand.GlobalDirName = previousGlobalDirName
	})

	hookPath := writeSessionContextHook(t)
	projectRoot := t.TempDir()
	output := runSessionContextHook(t, hookPath, sessionStartPayload(t, projectRoot), nil, 0)
	context := sessionStartAdditionalContext(t, output)

	for _, want := range []string{
		"~/" + paths.GlobalDirName() + "/PAIRING_MODE.md",
		"~/" + paths.GlobalDirName() + "/AGENT_TOOLS.md",
		"~/" + paths.GlobalDirName() + "/COLLABORATION_CONTINUITY.md",
	} {
		if !strings.Contains(context, want) {
			t.Errorf("startup context missing configured global path %q:\n%s", want, context)
		}
	}
	if strings.Contains(context, "~/."+brand.NameLower+"/") {
		t.Fatalf("startup context used name-derived global directory instead of BRAND_GLOBAL_DIRNAME:\n%s", context)
	}
}

func TestSessionContextHook_OmitsDisabledIndexesForAgentSessions(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	hookPath := writeSessionContextHook(t)
	projectRoot := t.TempDir()
	writeIndexedRepoMarkers(t, projectRoot)
	if err := os.WriteFile(filepath.Join(projectRoot, "functional-clusters.json"), []byte("{}\n"), 0644); err != nil {
		t.Fatalf("write functional clusters artifact: %v", err)
	}

	output := runSessionContextHook(t, hookPath, sessionStartPayload(t, projectRoot), []string{
		"LIZA_AGENT_ID=coder-1",
		"LIZA_ENABLE_STACKLIT=false",
		"LIZA_ENABLE_SCIP_SEARCH=false",
		"LIZA_ENABLE_FUNCTIONAL_CLUSTERS=false",
	}, 0)
	context := sessionStartAdditionalContext(t, output)
	if !strings.Contains(context, "MANDATORY: Read the documents listed as required") {
		t.Fatalf("startup context should include initialization reminder for Liza agents, got:\n%s", context)
	}
	if strings.Contains(context, brand.NameTitle+" repository indexes detected") {
		t.Fatalf("startup context should not include repo-root indexes for Liza agent sessions, got:\n%s", context)
	}
	if strings.Contains(context, "Functional clusters artifact:") {
		t.Fatalf("startup context should not include functional clusters for Liza agent sessions, got:\n%s", context)
	}
}

func TestSessionContextHook_EmitsSembleWhenEnabledSafeAndOfflineReady(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	hookPath := writeSessionContextHook(t)
	projectRoot := t.TempDir()
	writeRootSembleIgnore(t, projectRoot)
	binDir := writeFakeSembleTools(t, true)

	output := runSessionContextHook(t, hookPath, sessionStartPayload(t, projectRoot), []string{
		"PATH=" + binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
		"LIZA_ENABLE_SEMBLE=true",
	}, 0)
	context := sessionStartAdditionalContext(t, output)
	for _, want := range []string{
		"Semble semantic search is available for this repo root: " + emitted(projectRoot),
		"semble search \"where is review submission validated?\" '" + emitted(projectRoot) + "'",
		"semble search \"where is task superseding specified?\" '" + emitted(projectRoot) + "' --content all",
		"semble find-related <file_path> <line> '" + emitted(projectRoot) + "' --content all",
		"Use --content all to reuse the prepared corpus; other modes replace it.",
		"Semble returns candidate chunks, not proof",
		"Do not use rg for broad-scope or common-word conceptual queries.",
	} {
		if !strings.Contains(context, want) {
			t.Fatalf("session context missing %q, got:\n%s", want, context)
		}
	}
	if strings.Contains(context, brand.NameTitle+" repository indexes detected") {
		t.Fatalf("Semble-only context should not claim Stacklit/SCIP indexes, got:\n%s", context)
	}
}

func TestSessionContextHook_EmptyBrandedSembleGateSuppressesLegacyAlias(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	restore := setSessionContextHookBrandEnvPrefix(t, "ACME_AGENT")
	defer restore()

	hookPath := writeSessionContextHook(t)
	projectRoot := t.TempDir()
	writeRootSembleIgnore(t, projectRoot)
	binDir := writeFakeSembleTools(t, true)

	output := runSessionContextHook(t, hookPath, sessionStartPayload(t, projectRoot), []string{
		"PATH=" + binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
		"ACME_AGENT_ENABLE_SEMBLE=",
		"LIZA_ENABLE_SEMBLE=true",
	}, 0)
	context := sessionStartAdditionalContext(t, output)
	if strings.Contains(context, "Semble semantic search is available") {
		t.Fatalf("startup context should omit Semble when branded gate is explicitly empty, got:\n%s", context)
	}
}

func TestSessionContextHook_OmitsSembleWithoutRootIgnore(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	hookPath := writeSessionContextHook(t)
	projectRoot := t.TempDir()
	binDir := writeFakeSembleTools(t, true)

	output := runSessionContextHook(t, hookPath, sessionStartPayload(t, projectRoot), []string{
		"PATH=" + binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
		"LIZA_ENABLE_SEMBLE=true",
	}, 0)
	context := sessionStartAdditionalContext(t, output)
	if strings.Contains(context, "Semble semantic search is available") {
		t.Fatalf("startup context should omit Semble without root .sembleignore, got:\n%s", context)
	}
}

func TestSessionContextHook_OmitsSembleWithIncompleteRootIgnore(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	hookPath := writeSessionContextHook(t)
	projectRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectRoot, ".sembleignore"), []byte(paths.ProjectDirName()+"/\n.worktrees/\n"), 0644); err != nil {
		t.Fatalf("write incomplete root .sembleignore: %v", err)
	}
	binDir := writeFakeSembleTools(t, true)

	output := runSessionContextHook(t, hookPath, sessionStartPayload(t, projectRoot), []string{
		"PATH=" + binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
		"LIZA_ENABLE_SEMBLE=true",
	}, 0)
	context := sessionStartAdditionalContext(t, output)
	if strings.Contains(context, "Semble semantic search is available") {
		t.Fatalf("startup context should omit Semble with incomplete root .sembleignore, got:\n%s", context)
	}
}

func TestSessionContextHook_OmitsSembleWhenOfflineValidationFails(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	hookPath := writeSessionContextHook(t)
	projectRoot := t.TempDir()
	writeRootSembleIgnore(t, projectRoot)
	binDir := writeFakeSembleTools(t, false)

	output := runSessionContextHook(t, hookPath, sessionStartPayload(t, projectRoot), []string{
		"PATH=" + binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
		"LIZA_ENABLE_SEMBLE=true",
	}, 0)
	context := sessionStartAdditionalContext(t, output)
	if strings.Contains(context, "Semble semantic search is available") {
		t.Fatalf("startup context should omit Semble when offline validation fails, got:\n%s", context)
	}
}

func TestSessionContextHook_EmitsSembleForAgentSessions(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	hookPath := writeSessionContextHook(t)
	projectRoot := t.TempDir()
	writeRootSembleIgnore(t, projectRoot)
	binDir := writeFakeSembleTools(t, true)

	output := runSessionContextHook(t, hookPath, sessionStartPayload(t, projectRoot), []string{
		"PATH=" + binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
		"LIZA_ENABLE_SEMBLE=true",
		"LIZA_AGENT_ID=coder-1",
	}, 0)
	context := sessionStartAdditionalContext(t, output)
	if !strings.Contains(context, "Semble semantic search is available for this repo root: "+emitted(projectRoot)) {
		t.Fatalf("agent context should name its Semble checkout, got:\n%s", context)
	}
}

func TestD47SessionContextUsesTaskCheckout(t *testing.T) {
	for _, alternate := range []bool{false, true} {
		name := "default brand"
		if alternate {
			name = "alternate brand"
		}
		t.Run(name, func(t *testing.T) {
			if alternate {
				previous := []string{brand.NameLower, brand.NameTitle, brand.BinaryName, brand.EnvPrefix, brand.GlobalDirName, brand.ProjectDirName}
				brand.NameLower, brand.NameTitle, brand.BinaryName = "acme", "Acme", "acme"
				brand.EnvPrefix, brand.GlobalDirName, brand.ProjectDirName = "ACME_AGENT", ".acme-global", ".acme-project"
				t.Cleanup(func() {
					brand.NameLower, brand.NameTitle, brand.BinaryName = previous[0], previous[1], previous[2]
					brand.EnvPrefix, brand.GlobalDirName, brand.ProjectDirName = previous[3], previous[4], previous[5]
				})
			}
			for _, scenario := range []string{"nested cwd", "absent cwd", "main checkout", "disabled gates", "empty branded gates", "missing artifacts"} {
				t.Run(scenario, func(t *testing.T) {
					hook := writeSessionContextHook(t)
					root, err := filepath.EvalSymlinks(t.TempDir())
					if err != nil {
						t.Fatalf("resolve temp project root: %v", err)
					}
					worktree := filepath.Join(root, ".worktrees", "task-1")
					for _, args := range [][]string{
						{"init"}, {"config", "user.email", "test@example.invalid"}, {"config", "user.name", "Test"},
						{"commit", "--allow-empty", "-m", "test: initialize fixture"}, {"worktree", "add", "-b", "task-1", worktree},
					} {
						cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
						if output, err := cmd.CombinedOutput(); err != nil {
							t.Fatalf("git %v: %v\n%s", args, err, output)
						}
					}
					target := worktree
					if scenario == "main checkout" {
						target = root
					}
					nested := filepath.Join(target, "src")
					if err := os.MkdirAll(nested, 0o755); err != nil {
						t.Fatal(err)
					}
					for _, dir := range []string{root, worktree} {
						for _, filename := range []string{"stacklit.json", "functional-clusters.json", "go.scip"} {
							if err := os.WriteFile(filepath.Join(dir, filename), []byte("{}\n"), 0o644); err != nil {
								t.Fatal(err)
							}
						}
						writeRootSembleIgnore(t, dir)
					}
					index := filepath.Join(worktree, paths.ProjectDirName(), "scip", "go.scip")
					if err := os.MkdirAll(filepath.Dir(index), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(index, []byte("worktree index\n"), 0o644); err != nil {
						t.Fatal(err)
					}
					bin := t.TempDir()
					marker := filepath.Join(bin, "called")
					// Presence is sufficient for MAS: startup must never invoke a search/prewarm.
					if err := os.WriteFile(filepath.Join(bin, "semble"), []byte("#!/bin/sh\ntouch '"+emitted(marker)+"'\nexit 42\n"), 0o755); err != nil {
						t.Fatal(err)
					}
					extra := []string{"CLAUDE_PROJECT_DIR=" + root, brand.EnvName("AGENT_ID") + "=coder-1", "PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH")}
					for _, suffix := range []string{"STACKLIT", "SCIP_SEARCH", "SEMBLE", "FUNCTIONAL_CLUSTERS"} {
						value := "true"
						if scenario == "disabled gates" {
							value = "false"
						}
						if scenario == "empty branded gates" {
							value = ""
						}
						extra = append(extra, "LIZA_ENABLE_"+suffix+"=true", brand.EnvName("ENABLE_"+suffix)+"="+value)
					}
					if scenario == "missing artifacts" {
						for _, path := range []string{index, filepath.Join(worktree, "stacklit.json"), filepath.Join(worktree, "functional-clusters.json"), filepath.Join(worktree, ".sembleignore")} {
							if err := os.Remove(path); err != nil {
								t.Fatal(err)
							}
						}
					}
					payload := sessionStartPayload(t, nested)
					if scenario == "absent cwd" {
						payload = `{}`
					}
					cmd := exec.Command("bash", hook)
					cmd.Dir, cmd.Env, cmd.Stdin = nested, sessionContextHookEnv(extra), strings.NewReader(payload)
					output, err := cmd.CombinedOutput()
					if err != nil {
						t.Fatalf("hook failed: %v\n%s", err, output)
					}
					context := sessionStartAdditionalContext(t, string(output))
					available := scenario == "nested cwd" || scenario == "absent cwd" || scenario == "main checkout"
					for _, snippet := range []string{"Stacklit index:", "SCIP indexes:", "Functional clusters artifact:", "Semble semantic search is available"} {
						if strings.Contains(context, snippet) != available {
							t.Fatalf("availability of %q = %v, want %v:\n%s", snippet, strings.Contains(context, snippet), available, context)
						}
					}
					if available {
						wantIndex := index
						if scenario == "main checkout" {
							wantIndex = filepath.Join(root, "go.scip")
						}
						for _, snippet := range []string{"Stacklit index: " + emitted(filepath.Join(target, "stacklit.json")), "Go index: " + emitted(wantIndex), "Functional clusters artifact: " + emitted(filepath.Join(target, "functional-clusters.json")), "Semble semantic search is available for this repo root: " + emitted(target), "exclude the task's own edits", "verify against source files"} {
							if !strings.Contains(context, snippet) {
								t.Fatalf("missing worktree guidance %q:\n%s", snippet, context)
							}
						}
						for _, path := range []string{filepath.Join(root, "stacklit.json"), filepath.Join(root, "functional-clusters.json"), filepath.Join(root, "go.scip"), filepath.Join(worktree, "go.scip")} {
							if scenario == "main checkout" {
								break
							}
							if strings.Contains(context, emitted(path)) {
								t.Fatalf("unsafe root index path leaked: %s", path)
							}
						}
					}
					if strings.Contains(context, "PAIRING_MODE") || !strings.Contains(context, "MULTI_AGENT_MODE") {
						t.Fatalf("wrong initialization mode:\n%s", context)
					}
					if alternate && regexp.MustCompile(`(?i)\bliza\b|LIZA_`).MatchString(context) {
						t.Fatalf("default branding leaked:\n%s", context)
					}
					if _, err := os.Stat(marker); !os.IsNotExist(err) {
						t.Fatalf("MAS startup invoked Semble: %v", err)
					}
				})
			}
		})
	}
}

func setSessionContextHookBrandEnvPrefix(t *testing.T, prefix string) func() {
	t.Helper()
	previous := brand.EnvPrefix
	brand.EnvPrefix = prefix
	return func() {
		brand.EnvPrefix = previous
	}
}

func writeSessionContextHook(t *testing.T) string {
	t.Helper()
	hookPath := filepath.Join(t.TempDir(), "session-context.sh")
	if err := os.WriteFile(hookPath, renderEmbeddedAsset(sessionContextHookContent), 0755); err != nil {
		t.Fatalf("write hook: %v", err)
	}
	return hookPath
}

func writePairingProjectDocs(t *testing.T, projectRoot string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(projectRoot, "REPOSITORY.md"), []byte("# repo\n"), 0644); err != nil {
		t.Fatalf("write REPOSITORY.md: %v", err)
	}
	docsDir := filepath.Join(projectRoot, "docs")
	if err := os.MkdirAll(docsDir, 0755); err != nil {
		t.Fatalf("create docs dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(docsDir, "USAGE.md"), []byte("# usage\n"), 0644); err != nil {
		t.Fatalf("write docs/USAGE.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projectRoot, "GUARDRAILS.md"), []byte("# guardrails\n"), 0644); err != nil {
		t.Fatalf("write GUARDRAILS.md: %v", err)
	}
}

func writeLizaIndexHook(t *testing.T, projectRoot string) {
	t.Helper()

	hooksDir := filepath.Join(projectRoot, ".git", "hooks")
	if err := os.MkdirAll(hooksDir, 0755); err != nil {
		t.Fatalf("create git hooks dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(hooksDir, "post-commit"), []byte("#!/bin/sh\n"+brand.BinaryName+"-index\n"), 0755); err != nil {
		t.Fatalf("write post-commit hook: %v", err)
	}
}

// emitted renders a path the way the hook prints it.
//
// git reports forward-slashed paths even on Windows, and the hook canonicalises
// the cwd it is handed so both sources agree. Expectations built from native
// paths therefore have to be canonicalised too. On Unix this is the identity.
func emitted(path string) string {
	return filepath.ToSlash(path)
}

func sessionStartPayload(t *testing.T, cwd string) string {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"hook_event_name": "SessionStart",
		"cwd":             cwd,
	})
	if err != nil {
		t.Fatalf("marshal session start payload: %v", err)
	}
	return string(payload)
}

func sessionStartAdditionalContext(t *testing.T, output string) string {
	t.Helper()
	var got struct {
		HookSpecificOutput struct {
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(output), &got); err != nil {
		t.Fatalf("session context output is not JSON: %v\n%s", err, output)
	}
	return got.HookSpecificOutput.AdditionalContext
}

func runSessionContextHook(t *testing.T, hookPath, payload string, extraEnv []string, wantCode int) string {
	t.Helper()
	cmd := exec.Command("bash", hookPath)
	cmd.Stdin = strings.NewReader(payload)
	cmd.Env = sessionContextHookEnv(extraEnv)
	output, err := cmd.CombinedOutput()
	if wantCode == 0 {
		if err != nil {
			t.Fatalf("hook exited non-zero: %v\n%s", err, output)
		}
		return string(output)
	}
	exitErr, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatalf("hook exit = %v, want code %d\n%s", err, wantCode, output)
	}
	if exitErr.ExitCode() != wantCode {
		t.Fatalf("hook exit code = %d, want %d\n%s", exitErr.ExitCode(), wantCode, output)
	}
	return string(output)
}

func sessionContextHookEnv(extraEnv []string) []string {
	env := make([]string, 0, len(os.Environ())+len(extraEnv))
	for _, item := range os.Environ() {
		switch {
		case strings.HasPrefix(item, "CLAUDE_PROJECT_DIR="):
			continue
		case strings.HasPrefix(item, "LIZA_AGENT_ID="):
			continue
		case strings.HasPrefix(item, "LIZA_ENABLE_FUNCTIONAL_CLUSTERS="):
			continue
		case strings.HasPrefix(item, "LIZA_ENABLE_STACKLIT="), strings.HasPrefix(item, "LIZA_ENABLE_SCIP_SEARCH="):
			continue
		case strings.HasPrefix(item, "LIZA_ENABLE_SEMBLE="):
			continue
		case strings.HasPrefix(item, brand.EnvName("SYSTEM_PROMPT_CONTRACTS")+"="):
			continue // set when the suite runs inside an injected agent session
		}
		env = append(env, item)
	}
	return append(env, extraEnv...)
}

func writeRootSembleIgnore(t *testing.T, projectRoot string) {
	t.Helper()
	content := strings.Join([]string{
		paths.ProjectDirName() + "/",
		".worktrees/",
		"stacklit.json",
		"*.scip",
		".env",
		".env.*",
		"*.env",
		"credentials.*",
		"secrets.*",
		"*secret*.*",
		"*.pem",
		"*.key",
		"*.p12",
		"*.pfx",
		"*.jks",
		"*_rsa",
		"*_dsa",
		"*_ecdsa",
		"*_ed25519",
		"*.keystore",
		"*.truststore",
		"config/secrets/",
		"**/secrets/",
		"serviceAccountKey.json",
		"*-credentials.json",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(projectRoot, ".sembleignore"), []byte(content), 0644); err != nil {
		t.Fatalf("write root .sembleignore: %v", err)
	}
}

func writeFakeSembleTools(t *testing.T, validationSucceeds bool) string {
	t.Helper()
	binDir := t.TempDir()
	timeoutPath := filepath.Join(binDir, "timeout")
	if err := os.WriteFile(timeoutPath, []byte("#!/bin/sh\nshift\nexec \"$@\"\n"), 0755); err != nil {
		t.Fatalf("write fake timeout: %v", err)
	}
	exitCode := "0"
	if !validationSucceeds {
		exitCode = "42"
	}
	sembleScript := "#!/bin/sh\n" +
		"test \"${HF_HUB_OFFLINE:-}\" = \"1\" || exit 17\n" +
		"test \"$1\" = \"search\" || exit 18\n" +
		"test \"$7\" = \"all\" || exit 19\n" +
		"test -f \"$3/.sembleignore\" || exit 20\n" +
		"exit " + exitCode + "\n"
	if err := os.WriteFile(filepath.Join(binDir, "semble"), []byte(sembleScript), 0755); err != nil {
		t.Fatalf("write fake semble: %v", err)
	}
	// Hook-only fixtures stub the CLI boundary; native corpus locking and the
	// installed provider timeout are exercised by cmd/liza's integration test.
	backend := "#!/bin/sh\ntest \"$1\" = semble-ready || exit 21\nHF_HUB_OFFLINE=1 exec semble search __semble_prewarm__ \"$2\" --top-k 1 --content all\n"
	if err := os.WriteFile(filepath.Join(binDir, brand.BinaryName), []byte(backend), 0755); err != nil {
		t.Fatalf("write fake readiness backend: %v", err)
	}
	return binDir
}
