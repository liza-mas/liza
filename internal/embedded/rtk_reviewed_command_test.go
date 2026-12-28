package embedded

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Claude Code's auto mode reviews a Bash command as the model wrote it. These
// tests keep the command that runs equal to that one (DEV-1303): the contract
// has Claude type the rtk prefix, no shipped rule approves a command for having
// it, and no shipped hook changes a command.

const rtkGuardCommand = `bash "$CLAUDE_PROJECT_DIR/.claude/hooks/rtk-guard.sh"`

func TestAgentToolsHasClaudeTypeTheRTKPrefix(t *testing.T) {
	content, err := contractsFS.ReadFile("contracts/AGENT_TOOLS.md")
	if err != nil {
		t.Fatal(err)
	}
	var rule string
	for line := range strings.Lines(string(content)) {
		if strings.HasPrefix(line, "Claude: ") && strings.Contains(line, "`rtk`") {
			rule = line
		}
	}
	for _, want := range []string{"Type `rtk` yourself before every program you run", "chain or pipeline", "never before a shell builtin", "`cd src && rtk ls", "reviews the command as you wrote it"} {
		if !strings.Contains(rule, want) {
			t.Errorf("the Claude RTK rule must say %q; got %q", want, rule)
		}
	}
	if strings.Contains(string(content), "hook rewrites most Bash commands") {
		t.Error("AGENT_TOOLS.md still has Claude rely on a hook that changes the command after review")
	}
}

func TestShippedClaudeSettingsApproveNothingForItsRTKPrefix(t *testing.T) {
	settings := decodeSettings(t, RenderedClaudeSettings())

	for _, rule := range allowRules(t, settings) {
		if strings.HasPrefix(rule, "Bash(rtk") || strings.Contains(rule, "rtk/tee") {
			t.Errorf("shipped allow rule %q approves RTK use that nobody reviewed", rule)
		}
	}
	for _, matcher := range []string{"Bash", "Read"} {
		if n := countPreToolUse(t, settings, matcher, rtkGuardCommand); n != 1 {
			t.Errorf("rtk-guard.sh is registered %d times for %s, want 1", n, matcher)
		}
	}
}

// A project keeps its settings file across releases, so a merge has to take out
// what an older release shipped and add what this one ships.
func TestMergeMigratesAnOlderProjectsRTKSettings(t *testing.T) {
	const mine = "my-audit-hook"
	retired := []any{"Bash(rtk:*)", "Bash(rtk grep:*)", "Bash(rtk proxy:*)", "Read(~/.local/share/rtk/tee/**)"}
	own := []any{"Bash(rtk my-tool:*)", "Bash(mine:*)"}
	command := func(cmd string) any { return map[string]any{"type": "command", "command": cmd, "timeout": 5} }

	cases := []struct {
		name  string
		hooks []any
		mine  int
	}{
		{"guard as shipped", []any{command(rtkGuardCommand)}, 0},
		{"guard bundled with the person's own hook", []any{command(rtkGuardCommand), command(mine)}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// GIVEN the settings of a project set up by an older release
			root := t.TempDir()
			path := filepath.Join(root, ".claude", "settings.json")
			older, err := json.Marshal(map[string]any{
				"permissions": map[string]any{"allow": slices.Concat(retired, own)},
				"hooks":       map[string]any{"PreToolUse": []any{map[string]any{"matcher": "Bash", "hooks": tc.hooks}}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, path, string(older), 0o644)
			merge := func() []byte {
				t.Helper()
				if err := WriteClaudeSettings(root, bufio.NewReader(strings.NewReader("y\ny\n"))); err != nil {
					t.Fatal(err)
				}
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				return data
			}

			// WHEN merging this release's settings
			first := merge()

			// THEN the retired rules are gone and the person's own stay
			settings := decodeSettings(t, first)
			rules := allowRules(t, settings)
			for _, rule := range retired {
				if slices.Contains(rules, rule.(string)) {
					t.Errorf("retired rule %q survived the merge", rule)
				}
			}
			for _, rule := range own {
				if !slices.Contains(rules, rule.(string)) {
					t.Errorf("the person's own rule %q was lost", rule)
				}
			}
			// AND the guard covers both tools, once each, beside the person's hook
			for _, matcher := range []string{"Bash", "Read"} {
				if n := countPreToolUse(t, settings, matcher, rtkGuardCommand); n != 1 {
					t.Errorf("rtk-guard.sh is registered %d times for %s, want 1", n, matcher)
				}
			}
			if n := countPreToolUse(t, settings, "Bash", mine); n != tc.mine {
				t.Errorf("the person's hook is registered %d times, want %d", n, tc.mine)
			}
			// AND merging again changes nothing
			if second := merge(); !bytes.Equal(first, second) {
				t.Error("a second merge changed the settings")
			}
		})
	}
}

func TestRTKGuard(t *testing.T) {
	bash := func(command string) map[string]any {
		return map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": command, "description": "d"}}
	}
	read := func(path string) map[string]any {
		return map[string]any{"tool_name": "Read", "tool_input": map[string]any{"file_path": path}}
	}
	cases := []struct {
		name    string
		payload map[string]any
		deny    bool
	}{
		{"proxy", bash("rtk proxy git status"), true},
		{"bypass, proxy's new name", bash("rtk bypass git status"), true},
		{"option before proxy", bash("rtk --skip-env proxy git status"), true},
		{"proxy after a double quote", bash(`grep "a" f && rtk proxy git status`), true},
		{"proxy on a second line", bash("echo hi\nrtk proxy git status"), true},
		{"tee file after a double quote", bash(`echo "x"; cat ~/.local/share/rtk/tee/1.log`), true},
		{"collect-only without pytest", bash("rtk proxy git status --collect-only"), true},
		{"pytest as an argument", bash("rtk proxy git log pytest --collect-only"), true},
		{"collection, then another proxy", bash("rtk proxy pytest --collect-only && rtk proxy git status"), true},
		{"another proxy inside a collection", bash("rtk proxy pytest --collect-only $(rtk bypass git status)"), true},
		{"another proxy in backquotes", bash("rtk proxy pytest --collect-only `rtk proxy git status`"), true},
		{"flag belongs to the next command", bash("rtk proxy pytest; echo --collect-only"), true},
		{"flag in a comment", bash("rtk proxy pytest -q # --collect-only"), true},
		{"collection as a search string", bash("rtk proxy git log --grep='rtk proxy pytest --collect-only'"), true},
		{"flag inside a quoted argument", bash(`rtk proxy pytest -k "a --collect-only b"`), true},
		{"flag from an expansion", bash("rtk proxy pytest $X --collect-only"), true},
		{"quoted proxy", bash(`rtk "proxy" git status`), true},
		{"Read of a tee file", read("/home/u/.local/share/rtk/tee/1.log"), true},

		{"typed prefix", bash(`rtk git log --grep "proxy" | rtk grep bypass`), false},
		{"pytest collection", bash("rtk proxy pytest --collect-only -q"), false},
		{"pytest collection of one test", bash("rtk proxy pytest tests/test_a.py::test_b --collect-only"), false},
		{"pytest collection through python", bash("cd x && rtk proxy python3 -m pytest tests --collect-only"), false},
		{"Read of another file", read("/p/docs/rtk.md"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := runShippedHook(t, rtkGuardHookContent, tc.payload, 0)
			if !tc.deny {
				// Silence, not an approval: an allow would skip the review.
				if out != "" {
					t.Errorf("the guard must say nothing, got %q", out)
				}
				return
			}
			var got struct {
				HookSpecificOutput struct{ PermissionDecision string }
			}
			if err := json.Unmarshal([]byte(out), &got); err != nil || got.HookSpecificOutput.PermissionDecision != "deny" {
				t.Errorf("the guard must deny; err=%v output %q", err, out)
			}
		})
	}
}

func TestShippedClaudeHooksNeverChangeACommand(t *testing.T) {
	const blocked = 2 // the init gate refuses everything before its reads
	for _, hook := range []struct {
		name    string
		content []byte
		exit    int
	}{
		{"rtk-guard.sh", rtkGuardHookContent, 0},
		{"git-guard.sh", gitGuardHookContent, 0},
		{"enforce-init.sh", enforceInitHookContent, blocked},
	} {
		for _, command := range []string{"git status", "ls | grep a", "git push --force", "rtk proxy git status"} {
			out := runShippedHook(t, hook.content, map[string]any{
				"session_id": "s", "permission_mode": "auto", "hook_event_name": "PreToolUse",
				"tool_name": "Bash", "tool_input": map[string]any{"command": command},
			}, hook.exit)
			if strings.Contains(out, "updatedInput") {
				t.Errorf("%s changes %q after review: %s", hook.name, command, out)
			}
		}
	}
}

// runShippedHook feeds payload to a shipped hook in an empty project and an
// environment that inherits nothing but PATH, and returns what it printed. Any
// other exit status than wantExit is a broken script, not an answer.
func runShippedHook(t *testing.T, content []byte, payload map[string]any, wantExit int) string {
	t.Helper()
	root := t.TempDir()
	script := filepath.Join(root, "hook.sh")
	writeTestFile(t, script, string(renderEmbeddedAsset(content)), 0o755)
	var stdin, out bytes.Buffer
	encoder := json.NewEncoder(&stdin)
	encoder.SetEscapeHTML(false) // Claude Code sends & < > as they are
	if err := encoder.Encode(payload); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(resolveBashForScripts(t), filepath.ToSlash(script))
	cmd.Dir = root
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "TMPDIR=" + root, "CLAUDE_PROJECT_DIR=" + root}
	cmd.Stdin = &stdin
	cmd.Stdout = &out
	err := cmd.Run()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != wantExit {
		t.Fatalf("hook ended with %v, want exit status %d", err, wantExit)
	}
	return out.String()
}

func decodeSettings(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var settings map[string]any
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatal(err)
	}
	return settings
}

func allowRules(t *testing.T, settings map[string]any) []string {
	t.Helper()
	permissions, _ := settings["permissions"].(map[string]any)
	allow, _ := permissions["allow"].([]any)
	if len(allow) == 0 {
		t.Fatal("settings have no allow rules")
	}
	rules := make([]string, 0, len(allow))
	for _, rule := range allow {
		rules = append(rules, rule.(string))
	}
	return rules
}

// countPreToolUse counts how often command is registered for matcher.
func countPreToolUse(t *testing.T, settings map[string]any, matcher, command string) int {
	t.Helper()
	hooks, _ := settings["hooks"].(map[string]any)
	entries, _ := hooks["PreToolUse"].([]any)
	count := 0
	for _, entry := range entries {
		if m, _ := entry.(map[string]any)["matcher"].(string); m != matcher {
			continue
		}
		for _, c := range hookEntryCommands(entry) {
			if c == command {
				count++
			}
		}
	}
	return count
}
