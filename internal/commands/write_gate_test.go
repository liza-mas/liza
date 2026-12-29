package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/testhelpers"
)

func runWriteGate(t *testing.T, agentID, format string, payload map[string]any, root func(string) (string, error)) string {
	t.Helper()
	return runWriteGateAs(t, models.AgentAuthority{ID: agentID, Generation: testhelpers.TestAgentGeneration}, format, payload, root)
}

func runWriteGateAs(t *testing.T, session models.AgentAuthority, format string, payload map[string]any, root func(string) (string, error)) string {
	t.Helper()
	input, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	getenv := func(name string) string {
		switch name {
		case brand.EnvName("AGENT_ID"):
			return session.ID
		case brand.EnvName("AGENT_GENERATION"):
			return session.Generation
		}
		return ""
	}
	if err := WriteGateCommand(bytes.NewReader(input), &out, getenv, format, root); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// A project without readable state refuses what the gate judges, so a deny
// proves which tool calls it recognized as writes to a task worktree.
func TestWriteGateCommandRecognizesEachToolShape(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	wt := filepath.Join(root, ".worktrees", "task-1")
	inProject := func(string) (string, error) { return root, nil }
	patch := "*** Begin Patch\n*** Update File: /tmp/x\n@@\n-x\n+y\n*** Add File: a.go\n+z\n*** End Patch"
	moving := "*** Begin Patch\n*** Update File: /tmp/x\n*** Move to: a.go\n*** End Patch"
	for name, tc := range map[string]struct {
		tool  string
		input any
		deny  bool
	}{
		// Copilot reports apply_patch, edit and str_replace_editor as Edit, with
		// their own arguments, parsed "when possible".
		"copilot edit":               {"Edit", map[string]any{"path": "a.go", "old_str": "x", "new_str": "y"}, true},
		"copilot create":             {"Write", map[string]any{"path": "a.go", "file_text": "x"}, true},
		"copilot patch text":         {"Edit", patch, true},
		"copilot patch that moves":   {"Edit", moving, true},
		"copilot patch field":        {"Edit", map[string]any{"input": patch}, true},
		"copilot encoded arguments":  {"Edit", `{"path":"a.go"}`, true},
		"copilot patch elsewhere":    {"Edit", "*** Begin Patch\n*** Update File: /tmp/x\n*** End Patch", false},
		"copilot editor that views":  {"Edit", map[string]any{"command": "view", "path": "a.go"}, false},
		"copilot editor that writes": {"Edit", map[string]any{"command": "str_replace", "path": "a.go"}, true},
		"no arguments":               {"Edit", nil, false},
		"mcp directory":              {"mcp__filesystem__create_directory", map[string]any{"path": "pkg"}, true},
		"write":                      {"Write", map[string]any{"file_path": filepath.Join(wt, "a.go")}, true},
		"relative edit":              {"Edit", map[string]any{"file_path": "a.go"}, true},
		"multi edit":                 {"MultiEdit", map[string]any{"file_path": "a.go"}, true},
		"notebook":                   {"NotebookEdit", map[string]any{"notebook_path": "a.ipynb"}, true},
		"mcp edit":                   {"mcp__morph-mcp__edit_file", map[string]any{"path": "a.go"}, true},
		"mcp move out":               {"mcp__filesystem__move_file", map[string]any{"source": "a.go", "destination": "/tmp/a.go"}, true},
		"jetbrains":                  {"mcp__jetbrains__create_new_file", map[string]any{"projectPath": wt, "pathInProject": "a.go"}, true},
		"patch":                      {"apply_patch", map[string]any{"command": "*** Begin Patch\n*** Update File: a.go\n@@\n-x\n+y\n*** End Patch"}, true},
		"patch that moves":           {"apply_patch", map[string]any{"input": "*** Begin Patch\n*** Update File: /tmp/x\n*** Move to: a.go\n*** End Patch"}, true},
		"shell":                      {"Bash", map[string]any{"command": "echo x > a.go"}, true},
		"shell with workdir":         {"Bash", map[string]any{"command": "echo x > a.go", "workdir": "/tmp"}, false},
		"read":                       {"Read", map[string]any{"file_path": "a.go"}, false},
		"mcp read":                   {"mcp__filesystem__read_file", map[string]any{"path": "a.go"}, false},
		"write elsewhere":            {"Write", map[string]any{"file_path": filepath.Join(root, "a.go")}, false},
		"shell read":                 {"Bash", map[string]any{"command": "cat a.go"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			payload := map[string]any{"tool_name": tc.tool, "tool_input": tc.input, "cwd": wt}
			out := runWriteGate(t, "coder-1", "", payload, inProject)
			if denied := strings.Contains(out, `"permissionDecision":"deny"`); denied != tc.deny {
				t.Fatalf("output %q, want deny = %v", out, tc.deny)
			}
			if out := runWriteGate(t, "", "", payload, inProject); out != "" {
				t.Fatalf("a session that is not an agent's got %q", out)
			}
		})
	}
}

func TestWriteGateCommandDecisionFormats(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	payload := map[string]any{"tool_name": "Write", "tool_input": map[string]any{"file_path": filepath.Join(root, ".worktrees/task-1/a.go")}, "cwd": root}
	inProject := func(string) (string, error) { return root, nil }

	var nested struct {
		HookSpecificOutput struct{ HookEventName, PermissionDecision, PermissionDecisionReason string }
	}
	if err := json.Unmarshal([]byte(runWriteGate(t, "coder-1", "", payload, inProject)), &nested); err != nil {
		t.Fatal(err)
	}
	if got := nested.HookSpecificOutput; got.HookEventName != "PreToolUse" || got.PermissionDecision != "deny" || got.PermissionDecisionReason == "" {
		t.Fatalf("decision = %+v", got)
	}
	var flat map[string]string
	if err := json.Unmarshal([]byte(runWriteGate(t, "coder-1", WriteGateFormatCopilot, payload, inProject)), &flat); err != nil {
		t.Fatal(err)
	}
	if flat["permissionDecision"] != "deny" || flat["permissionDecisionReason"] == "" || len(flat) != 2 {
		t.Fatalf("copilot decision = %v", flat)
	}
	if out := runWriteGate(t, "coder-1", "", payload, func(string) (string, error) { return "", errors.New("no project") }); out != "" {
		t.Fatalf("outside a project got %q", out)
	}
}

// A Copilot patch is judged file by file against the session's own claim.
func TestWriteGateCommandJudgesEveryFileOfACopilotPatch(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	statePath, _ := testhelpers.SetupLizaDir(t, root)
	state := testhelpers.CreateValidState()
	task := testhelpers.BuildTaskByStatus("task-1", models.TaskStatusImplementing, time.Now().UTC())
	doer := *task.AssignedTo
	state.Tasks = []models.Task{task}
	state.Agents[doer] = testhelpers.RegisteredTestAgent("coder")
	bb := testhelpers.WriteInitialState(t, statePath, state)
	current := models.AgentAuthority{ID: doer, Generation: testhelpers.TestAgentGeneration}
	run := func(session models.AgentAuthority, files ...string) string {
		t.Helper()
		body := "*** Begin Patch\n"
		for _, file := range files {
			body += "*** " + file + "\n@@\n+x\n"
		}
		payload := map[string]any{"tool_name": "Edit", "tool_input": body + "*** End Patch", "cwd": filepath.Join(root, ".worktrees", "task-1")}
		return runWriteGateAs(t, session, WriteGateFormatCopilot, payload, func(string) (string, error) { return root, nil })
	}
	requireDenied := func(what, out, want string) {
		t.Helper()
		if !strings.Contains(out, `"permissionDecision":"deny"`) || !strings.Contains(out, want) {
			t.Errorf("%s: output %q, want a refusal containing %q", what, out, want)
		}
	}
	requireDenied("before the checkpoint", run(current, "Update File: a.go"), "has no checkpoint yet")
	if err := bb.Modify(func(state *models.State) error {
		task := state.FindTask("task-1")
		task.History = append(task.History, models.TaskHistoryEntry{Time: time.Now().UTC(), Event: models.TaskEventPreExecutionCheckpoint, Agent: &doer,
			Extra: map[string]any{"files_to_modify": []string{"a.go", "b.go"}}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if out := run(current, "Update File: a.go", "Add File: b.go"); out != "" {
		t.Errorf("declared files: output %q, want none", out)
	}
	requireDenied("undeclared second target", run(current, "Update File: a.go", "Update File: c.go"), "(c.go)")
	requireDenied("move to an undeclared path", run(current, "Update File: a.go", "Move to: d.go"), "(d.go)")
	stale := models.AgentAuthority{ID: doer, Generation: "replaced-generation"}
	requireDenied("a replaced session", run(stale, "Update File: a.go"), "no longer the current registration")
	requireDenied("a session without a generation", run(models.AgentAuthority{ID: doer}, "Update File: a.go"), "no longer the current registration")
}

// A check is judged where the call puts it: the payload's directory, moved by
// the tool's own working directory and by the command.
func TestWriteGateCommandRefusesChecksAimedElsewhere(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	statePath, _ := testhelpers.SetupLizaDir(t, root)
	state := testhelpers.CreateValidState()
	task := testhelpers.BuildTaskByStatus("task-1", models.TaskStatusImplementing, time.Now().UTC())
	task.Validation = []string{"go test ./..."}
	doer := *task.AssignedTo
	state.Tasks = []models.Task{task}
	registration := testhelpers.RegisteredTestAgent("coder")
	registration.CurrentTask = &task.ID
	state.Agents[doer] = registration
	testhelpers.WriteInitialState(t, statePath, state)
	wt := filepath.Join(root, ".worktrees", "task-1")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		cwd   string
		input any
		deny  string
	}{
		"relative, from the main checkout":     {root, map[string]any{"command": "go test ./..."}, "Check refused (go test ./...)"},
		"relative, from the worktree":          {wt, map[string]any{"command": "go test ./..."}, ""},
		"with a working directory":             {root, map[string]any{"command": "go test ./...", "workdir": wt}, ""},
		"with the main checkout as workdir":    {wt, map[string]any{"command": "go test ./...", "workdir": root}, "Check refused"},
		"encoded arguments":                    {root, `{"command":"go test ./..."}`, "Check refused"},
		"read-only, from the main checkout":    {root, map[string]any{"command": "git log -1; cat go.mod"}, ""},
		"an undeclared write is refused first": {root, map[string]any{"command": "echo x > .worktrees/task-1/a.go; go test ./..."}, "has no checkpoint yet"},
	} {
		for _, format := range []string{"", WriteGateFormatCopilot} {
			payload := map[string]any{"tool_name": "Bash", "tool_input": tc.input, "cwd": tc.cwd}
			out := runWriteGate(t, doer, format, payload, func(string) (string, error) { return root, nil })
			if (out != "") != (tc.deny != "") || !strings.Contains(out, tc.deny) {
				t.Errorf("%s (format %q): output %q, want a refusal containing %q", name, format, out, tc.deny)
			}
		}
	}
}
