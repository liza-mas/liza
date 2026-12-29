package commands

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/shellwrite"
)

// Wire spellings of the PreToolUse hook envelope and decision.
const (
	writeGateEventName     = "PreToolUse"
	writeGateDecisionDeny  = "deny"
	writeGateShellTool     = "Bash"
	writeGateDirectoryTool = "create_directory"
	WriteGateFormatCopilot = "copilot"
)

// nativePathKeys are the input fields an edit tool names its file in. Copilot
// reports its own tools under Claude's names but keeps their arguments.
var nativePathKeys = []string{"file_path", "path", "filePath"}

// writeToolPathKeys maps the edit tools to the input fields naming what they
// write. MCP tools are matched by the name after their server prefix. A tool
// listed here may carry a patch instead, naming files in its headers.
var writeToolPathKeys = map[string][]string{
	"Write":                nativePathKeys,
	"Edit":                 nativePathKeys,
	"MultiEdit":            nativePathKeys,
	"create":               nativePathKeys,
	"edit":                 nativePathKeys,
	"str_replace_editor":   nativePathKeys,
	"apply_patch":          nil,
	"NotebookEdit":         {"notebook_path"},
	"edit_file":            {"path"},
	"write_file":           {"path"},
	writeGateDirectoryTool: {"path"},
	"move_file":            {"source", "destination"},
	"create_new_file":      {"pathInProject"},
	"replace_text_in_file": {"pathInProject"},
}

// patchKeys are the input fields that may hold a patch.
var patchKeys = []string{"input", "patch", "command"}

// viewCommand is the str_replace_editor command that changes nothing.
const viewCommand = "view"

// patchFileHeaders start the lines of an apply_patch body that name a file.
var patchFileHeaders = []string{"*** Update File: ", "*** Add File: ", "*** Delete File: ", "*** Move to: "}

type writeGateEnvelope struct {
	ToolName  string    `json:"tool_name"`
	ToolInput toolInput `json:"tool_input"`
	Cwd       string    `json:"cwd"`
}

// toolInput is a tool call's arguments: an object, also when it is encoded as a
// string, or a bare text such as a patch. Any other shape holds nothing.
type toolInput struct {
	fields map[string]json.RawMessage
	text   string
}

func (in *toolInput) UnmarshalJSON(data []byte) error {
	if json.Unmarshal(data, &in.text) == nil {
		data = []byte(in.text)
	}
	if json.Unmarshal(data, &in.fields) == nil {
		in.text = ""
	}
	return nil
}

// field returns the first non-empty text among keys.
func (in *toolInput) field(keys ...string) string {
	for _, key := range keys {
		var value string
		if json.Unmarshal(in.fields[key], &value) == nil && value != "" {
			return value
		}
	}
	return ""
}

// shellCommand is the command line of a shell tool call.
func (in *toolInput) shellCommand() string {
	if command := in.field("command"); command != "" {
		return command
	}
	return in.text
}

type writeGateDecision struct {
	HookEventName            string `json:"hookEventName,omitempty"`
	PermissionDecision       string `json:"permissionDecision"`
	PermissionDecisionReason string `json:"permissionDecisionReason"`
}

// WriteGateCommand is the backend of the PreToolUse hook that refuses a doer's
// write to a task worktree without a current checkpoint declaring the file
// (ADR-0268), and a doer's or reviewer's check aimed at another checkout than
// its task's worktree (ADR-0271). It writes a deny decision to out, or nothing to
// let the tool run. Only agent sessions are judged. projectRoot resolves the project for the
// session's working directory; outside a project there is nothing to judge.
func WriteGateCommand(in io.Reader, out io.Writer, getenv func(string) string, format string, projectRoot func(dir string) (string, error)) error {
	agentID := brand.LookupEnv(getenv, "AGENT_ID").Value
	if agentID == "" {
		return nil
	}
	input, err := io.ReadAll(in)
	if err != nil {
		return fmt.Errorf("read pre-tool hook input: %w", err)
	}
	var envelope writeGateEnvelope
	if err := json.Unmarshal(input, &envelope); err != nil {
		return nil // Not a tool call this hook knows; the surviving-change rule still applies.
	}
	cwd := envelope.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	dir := cwd
	if workdir := envelope.ToolInput.field("workdir", "projectPath"); workdir != "" {
		dir = joinPath(dir, workdir)
	}
	authority := models.AgentAuthority{ID: agentID, Generation: brand.LookupEnv(getenv, "AGENT_GENERATION").Value}
	reason := ""
	if writes := toolWrites(envelope, dir, getenv); len(writes) > 0 {
		if root, err := projectRoot(cwd); err == nil {
			reason = ops.CheckWorktreeWrite(root, ops.WorktreeWriteAttempt{Authority: authority, Tool: envelope.ToolName, Writes: writes})
		}
	}
	if reason == "" && envelope.ToolName == writeGateShellTool {
		reason = ops.GateDirectChecks(ops.DirectCheckAttempt{
			Authority: authority, TaskID: brand.LookupEnv(getenv, "TASK_ID").Value, LaunchID: brand.LookupEnv(getenv, ops.SessionLaunchIDEnvSuffix).Value,
			Command: envelope.ToolInput.shellCommand(), Dir: dir, Getenv: getenv,
		}, projectRoot)
	}
	if reason == "" {
		return nil
	}
	decision := writeGateDecision{PermissionDecision: writeGateDecisionDeny, PermissionDecisionReason: reason}
	encoder := json.NewEncoder(out)
	encoder.SetEscapeHTML(false)
	if format == WriteGateFormatCopilot {
		return encoder.Encode(decision)
	}
	decision.HookEventName = writeGateEventName
	return encoder.Encode(map[string]writeGateDecision{"hookSpecificOutput": decision})
}

// toolWrites lists what a tool call made in dir would write.
func toolWrites(envelope writeGateEnvelope, dir string, getenv func(string) string) []shellwrite.Write {
	input := &envelope.ToolInput
	if envelope.ToolName == writeGateShellTool {
		return shellwrite.Recognize(input.shellCommand(), dir, getenv)
	}
	name := envelope.ToolName
	if at := strings.LastIndex(name, "__"); at >= 0 {
		name = name[at+2:]
	}
	pathKeys, writer := writeToolPathKeys[name]
	if !writer || input.field("command") == viewCommand {
		return nil
	}
	if name == writeGateDirectoryTool {
		directory := input.field(pathKeys...)
		if directory == "" {
			return nil
		}
		return []shellwrite.Write{{Path: joinPath(dir, directory), Dir: true}}
	}
	files := patchTargets(input.text)
	for _, key := range patchKeys {
		files = append(files, patchTargets(input.field(key))...)
	}
	for _, key := range pathKeys {
		if file := input.field(key); file != "" {
			files = append(files, file)
		}
	}
	// Whether an edit tool writes through a link or replaces it is its own
	// business, so both the link and the file it names are judged.
	var writes []shellwrite.Write
	for _, file := range files {
		file = joinPath(dir, file)
		writes = append(writes, shellwrite.Write{Path: file}, shellwrite.Write{Path: file, Follows: true})
	}
	return writes
}

// patchTargets lists the files the headers of an apply_patch body name.
func patchTargets(patch string) []string {
	var files []string
	for line := range strings.Lines(patch) {
		for _, header := range patchFileHeaders {
			if file, ok := strings.CutPrefix(strings.TrimSpace(line), header); ok {
				files = append(files, file)
			}
		}
	}
	return files
}

func joinPath(dir, file string) string {
	if absolute, ok := shellwrite.AbsolutePath(file); ok {
		return absolute
	}
	return filepath.Join(dir, file)
}
