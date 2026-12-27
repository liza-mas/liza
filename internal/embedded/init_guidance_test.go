package embedded

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/paths"
)

// The Codex rule sat under notes that "apply only to Claude sessions" (DEV-1294).
func TestAgentToolsGivesCodexItsRTKRuleOutsideTheClaudeNotes(t *testing.T) {
	content, err := contractsFS.ReadFile("contracts/AGENT_TOOLS.md")
	if err != nil {
		t.Fatal(err)
	}
	checkCodexRTKRule(t, string(content))
}

func checkCodexRTKRule(t *testing.T, tools string) {
	t.Helper()
	const rule = "Codex: Always prefix shell commands with `rtk`"
	before, rest, found := strings.Cut(tools, "### Claude-specific operational notes\n")
	if !found {
		t.Fatal("AGENT_TOOLS.md has no Claude-specific notes")
	}
	claudeNotes, after, _ := strings.Cut(rest, "\n## ")
	if strings.Contains(claudeNotes, rule) || !strings.Contains(before+after, rule) {
		t.Error("the Codex RTK rule must be in AGENT_TOOLS.md, outside the Claude-specific notes")
	}
}

// An existing installation gets the guidance from the two refresh paths: the
// global files, then the project's registered hooks and its built bundles.
func TestUpgradeDeliversTheInitGuidance(t *testing.T) {
	// GIVEN a project installed by an older release and opted into system-prompt mode
	root := setupSystemPromptProject(t)
	if err := os.Remove(filepath.Join(root, "GUARDRAILS.md")); err != nil {
		t.Fatal(err)
	}
	if err := WriteCodexProjectHooks(root, bufio.NewReader(strings.NewReader(""))); err != nil {
		t.Fatal(err)
	}
	if _, err := EnableSystemPromptMode(root, false); err != nil {
		t.Fatal(err)
	}
	globalDir, err := paths.GlobalLizaDir()
	if err != nil {
		t.Fatal(err)
	}
	tools := filepath.Join(globalDir, "AGENT_TOOLS.md")
	startup := filepath.Join(root, ".codex", "hooks", "session-context.sh")
	gate := filepath.Join(root, ".codex", "hooks", "enforce-init.sh")
	bundle := SystemPromptFilePath(root, SystemPromptModePairing)
	for _, path := range []string{tools, startup, gate, bundle} {
		writeTestFile(t, path, "#!/bin/bash\n# an older release\n", 0o755)
	}

	// WHEN refreshing the global files, then the project
	if _, err := WriteGlobalFiles(globalDir, nil); err != nil {
		t.Fatal(err)
	}
	report, err := RefreshInstalledHooks(root)
	if err != nil || len(report.Refreshed) != 2 {
		t.Fatalf("refreshed %v err=%v, want both init hooks", report.Refreshed, err)
	}
	if _, err := RebuildSystemPromptBundles(root); err != nil {
		t.Fatal(err)
	}

	// THEN the installed gate is the one a fresh installation runs, which
	// TestCodexInitGuidanceReplaysAgainstTheInstalledGate replays
	fresh := t.TempDir()
	if err := WriteCodexProjectHooks(fresh, bufio.NewReader(strings.NewReader(""))); err != nil {
		t.Fatal(err)
	}
	if readFile(t, gate) != readFile(t, filepath.Join(fresh, ".codex", "hooks", "enforce-init.sh")) {
		t.Error("the refreshed gate differs from a fresh installation's")
	}

	// AND the contract, the bundle and the startup text are the current ones
	checkCodexRTKRule(t, readFile(t, tools))
	if content := readFile(t, bundle); !strings.Contains(content, "session startup context") {
		t.Error("the rebuilt bundle does not leave the remaining reads to the startup context")
	}
	// AND it recovers a session that checks for GUARDRAILS.md
	sessionID := "upgrade-" + strings.ReplaceAll(filepath.Base(filepath.Dir(root)), "/", "-") + time.Now().Format("150405.000000000")
	t.Cleanup(func() { os.RemoveAll(filepath.Join(os.TempDir(), brand.BinaryName+"-init-gate-"+sessionID)) })
	refusal := runHook(t, gate, bashPayload(t, sessionID, root, "if test -f GUARDRAILS.md; then cat GUARDRAILS.md; else echo absent; fi"), 2)
	if !strings.Contains(refusal, "This checkout has no GUARDRAILS.md: skip it") || !strings.Contains(refusal, "`cat ~/"+paths.GlobalDirName()+"/AGENT_TOOLS.md`") {
		t.Errorf("the refreshed gate gives no recovery:\n%s", refusal)
	}
	context := sessionStartAdditionalContext(t, runSessionContextHook(t, startup, sessionStartPayload(t, root), nil, 0))
	if !strings.Contains(context, "This checkout has no GUARDRAILS.md: skip it") {
		t.Errorf("the refreshed startup hook does not say GUARDRAILS.md is absent:\n%s", context)
	}
}
