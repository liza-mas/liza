package embedded

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/paths"
)

// A Claude subagent's tool calls carry the parent's session_id plus its own
// agent_id and agent_type (observed on Claude Code 2.1.322, DEV-954). These
// tests drive the installed hooks with such payloads.

type subagentCaller struct {
	id, kind string // agent_id, agent_type; empty id = the parent session
}

func (s coreLinkSession) call(t *testing.T, who subagentCaller, tool string, input map[string]any, extraEnv []string, wantCode int) string {
	t.Helper()
	payload := map[string]any{"session_id": s.sessionID, "cwd": s.root, "tool_name": tool, "tool_input": input}
	if who.id != "" {
		payload["agent_id"], payload["agent_type"] = who.id, who.kind
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		t.Fatal(err)
	}
	return s.gate(t, strings.TrimSpace(buf.String()), extraEnv, wantCode)
}

func globalDoc(name string) string { return "~/" + paths.GlobalDirName() + "/" + name }

func (s coreLinkSession) readDocs(t *testing.T, who subagentCaller, extraEnv []string, names ...string) {
	t.Helper()
	for _, name := range names {
		s.call(t, who, "Bash", map[string]any{"command": "cat " + globalDoc(name)}, extraEnv, 0)
	}
}

func (s coreLinkSession) write(t *testing.T, who subagentCaller, extraEnv []string, wantCode int) string {
	t.Helper()
	return s.call(t, who, "Write", map[string]any{"file_path": filepath.Join(s.root, "out.txt"), "content": "x"}, extraEnv, wantCode)
}

var (
	explorer = subagentCaller{"a1b2c3", "general-purpose"}
	sibling  = subagentCaller{"d4e5f6", "general-purpose"}
	fork     = subagentCaller{"f0f0f0", "fork"}
	parent   = subagentCaller{}

	injectedSubagentContracts = brand.EnvName("SUBAGENT_SYSTEM_PROMPT_CONTRACTS") + "=1"
)

func TestSubagentDoesNotInheritTheParentGate(t *testing.T) {
	s := newCoreLinkSession(t, ".claude", coreLinkProbe{output: "active /x"})
	s.readDocs(t, parent, nil, "AGENT_TOOLS.md", "MULTI_AGENT_MODE.md")
	s.write(t, parent, nil, 0)

	blocked := s.write(t, explorer, nil, 2)
	for _, want := range []string{globalDoc("CORE.md"), globalDoc("SUBAGENT_MODE.md"), globalDoc("AGENT_TOOLS.md")} {
		if !strings.Contains(blocked, want) {
			t.Fatalf("subagent block does not ask for %s:\n%s", want, blocked)
		}
	}
	// The parent's injected-contracts flag is not the subagent's: its prompt is not inherited.
	s.write(t, explorer, []string{injectedContracts}, 2)
}

func TestSubagentReadOnlyToolsWorkBeforeInit(t *testing.T) {
	s := newCoreLinkSession(t, ".claude", coreLinkProbe{output: "active /x"})
	for tool, input := range map[string]map[string]any{
		"Grep":             {"pattern": "x"},
		"Glob":             {"pattern": "*"},
		"WebFetch":         {"url": "https://example.com"},
		"WebSearch":        {"query": "x"},
		"SubagentHandback": {},
		"Read":             {"file_path": filepath.Join(s.root, "README.md")},
	} {
		s.call(t, explorer, tool, input, nil, 0)
	}
	s.call(t, explorer, "Bash", map[string]any{"command": "git status"}, nil, 2)
	s.call(t, explorer, "Bash", map[string]any{"command": "cat " + globalDoc("SUBAGENT_MODE.md")}, nil, 0)
}

func TestSubagentMustReadCoreEvenWhenTheLinkIsActive(t *testing.T) {
	s := newCoreLinkSession(t, ".claude", coreLinkProbe{output: "active /x"})
	s.readDocs(t, explorer, nil, "AGENT_TOOLS.md", "SUBAGENT_MODE.md")
	if blocked := s.write(t, explorer, nil, 2); !strings.Contains(blocked, "CORE.md (read it even if it is already in your context)") {
		t.Fatalf("want CORE.md asked for:\n%s", blocked)
	}
	s.readDocs(t, explorer, nil, "CORE.md")
	s.write(t, explorer, nil, 0)
	if calls := s.probeCalls(t); len(calls) != 0 {
		t.Fatalf("a subagent needs no link probe: %q", calls)
	}
}

func TestSubagentNeedsSubagentModeNotAnotherMode(t *testing.T) {
	s := newCoreLinkSession(t, ".claude", coreLinkProbe{output: "active /x"})
	writePairingProjectDocs(t, s.root)
	s.readDocs(t, explorer, nil, "CORE.md", "AGENT_TOOLS.md", "PAIRING_MODE.md")
	s.call(t, explorer, "Bash", map[string]any{"command": "cat " + filepath.ToSlash(s.root) + "/GUARDRAILS.md"}, nil, 0)
	blocked := s.write(t, explorer, nil, 2)
	if !strings.Contains(blocked, globalDoc("SUBAGENT_MODE.md")) {
		t.Fatalf("PAIRING_MODE.md must not count for a subagent:\n%s", blocked)
	}
	for _, unwanted := range []string{"REPOSITORY.md", "USAGE.md", "COLLABORATION_CONTINUITY.md"} {
		if strings.Contains(blocked, unwanted) {
			t.Fatalf("a subagent is asked for the pairing-only %s:\n%s", unwanted, blocked)
		}
	}
	s.readDocs(t, explorer, nil, "SUBAGENT_MODE.md")
	s.write(t, explorer, nil, 0)
}

func TestSubagentGatesAreIsolated(t *testing.T) {
	s := newCoreLinkSession(t, ".claude", coreLinkProbe{output: "active /x"})
	s.readDocs(t, explorer, nil, "CORE.md", "AGENT_TOOLS.md", "SUBAGENT_MODE.md")
	s.write(t, explorer, nil, 0)
	s.write(t, sibling, nil, 2)
	s.write(t, parent, nil, 2)
}

// subagent.md carries GUARDRAILS.md, so a project with guardrails still leaves
// an injected subagent only the CORE.md read.
func TestInjectedSubagentContractsLeaveOnlyCore(t *testing.T) {
	s := newCoreLinkSession(t, ".claude", coreLinkProbe{output: "active /x"})
	if err := os.WriteFile(filepath.Join(s.root, "GUARDRAILS.md"), []byte("# g\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := []string{injectedSubagentContracts}
	blocked := s.write(t, explorer, env, 2)
	if !strings.Contains(blocked, globalDoc("CORE.md")) || strings.Contains(blocked, "SUBAGENT_MODE.md") || strings.Contains(blocked, "AGENT_TOOLS.md") {
		t.Fatalf("an injected subagent should need only CORE.md:\n%s", blocked)
	}
	s.readDocs(t, explorer, env, "CORE.md")
	s.write(t, explorer, env, 0)
}

// A fork reuses the parent's prompt, so the inherited variable does not mean
// it received subagent.md.
func TestForkKeepsTheReadsDespiteTheInjectedVariable(t *testing.T) {
	s := newCoreLinkSession(t, ".claude", coreLinkProbe{output: "active /x"})
	env := []string{injectedSubagentContracts, injectedContracts}
	s.readDocs(t, fork, env, "CORE.md")
	if blocked := s.write(t, fork, env, 2); !strings.Contains(blocked, globalDoc("SUBAGENT_MODE.md")) {
		t.Fatalf("a fork must still read SUBAGENT_MODE.md:\n%s", blocked)
	}
	s.readDocs(t, fork, env, "AGENT_TOOLS.md", "SUBAGENT_MODE.md")
	s.write(t, fork, env, 0)
}

func subagentStartContext(t *testing.T, s coreLinkSession, agentType string, extraEnv []string) string {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"hook_event_name": "SubagentStart", "session_id": s.sessionID, "cwd": s.root, "agent_id": "a1b2c3", "agent_type": agentType})
	if err != nil {
		t.Fatal(err)
	}
	output := runSessionContextHook(t, s.sessionContext, string(payload), append(append([]string{}, s.env...), extraEnv...), 0)
	var got struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(output), &got); err != nil {
		t.Fatalf("SubagentStart output is not JSON: %v\n%s", err, output)
	}
	if got.HookSpecificOutput.HookEventName != "SubagentStart" {
		t.Fatalf("hookEventName = %q", got.HookSpecificOutput.HookEventName)
	}
	return got.HookSpecificOutput.AdditionalContext
}

// The tests below take the documents and tools from the delivered text and
// drive the gate with them, so text and gate cannot drift apart (DEV-1295).

type subagentLaunch struct {
	name     string
	kind     string // agent_type
	env      []string
	injected bool // subagent.md is in this subagent's system prompt
}

var subagentLaunches = []subagentLaunch{
	{"non-fork with the bundle", "general-purpose", []string{injectedSubagentContracts, injectedContracts}, true},
	{"non-fork without a bundle", "general-purpose", nil, false},
	{"fork of a parent with the bundle", "fork", []string{injectedSubagentContracts, injectedContracts}, false},
}

func writeGuardrails(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "GUARDRAILS.md")
	if err := os.WriteFile(path, []byte("# g\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// requiredReads is the ticket's table: what each launch must read explicitly.
func (l subagentLaunch) requiredReads(guardrails string) []string {
	docs := []string{globalDoc("CORE.md")}
	if l.injected {
		return docs
	}
	docs = append(docs, globalDoc("SUBAGENT_MODE.md"), globalDoc("AGENT_TOOLS.md"))
	if guardrails != "" {
		docs = append(docs, guardrails)
	}
	return docs
}

// textBetween returns the part of a SubagentStart text between two markers.
func textBetween(t *testing.T, context, start, end string) string {
	t.Helper()
	_, rest, found := strings.Cut(context, start)
	part, _, closed := strings.Cut(rest, end)
	if !found || !closed {
		t.Fatalf("context has no %q ... %q part:\n%s", start, end, context)
	}
	return part
}

func instructedReads(t *testing.T, context string) []string {
	t.Helper()
	return strings.Split(textBetween(t, context, "Before any ordinary Bash command or state-changing call, read ", " in full, even if already in your context."), ", ")
}

func (s coreLinkSession) bash(t *testing.T, who subagentCaller, command string, extraEnv []string, wantCode int) string {
	t.Helper()
	return s.call(t, who, "Bash", map[string]any{"command": command}, extraEnv, wantCode)
}

// readFile sends a file-read tool call for doc, by absolute path.
func (s coreLinkSession) readFile(t *testing.T, who subagentCaller, doc string, extraEnv []string) {
	t.Helper()
	if rest, ok := strings.CutPrefix(doc, "~/"); ok {
		doc = filepath.Join(os.Getenv("HOME"), rest)
	}
	s.call(t, who, "Read", map[string]any{"file_path": doc}, extraEnv, 0)
}

// unreadDocs lists the documents a refusal names as still unread.
func unreadDocs(refusal string) []string {
	var docs []string
	for _, line := range strings.Split(refusal, "\n") {
		if doc, ok := strings.CutPrefix(line, "  - "); ok {
			doc, _, _ = strings.Cut(doc, " (")
			docs = append(docs, doc)
		}
	}
	return docs
}

// forEachSubagentLaunch runs check for every launch, with and without GUARDRAILS.md.
func forEachSubagentLaunch(t *testing.T, check func(t *testing.T, s coreLinkSession, launch subagentLaunch, guardrails string)) {
	t.Helper()
	for _, launch := range subagentLaunches {
		for _, present := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/guardrails=%v", launch.name, present), func(t *testing.T) {
				t.Parallel() // each hook call is a process
				s := newCoreLinkSession(t, ".claude", coreLinkProbe{output: "active /x"})
				guardrails := ""
				if present {
					guardrails = writeGuardrails(t, s.root)
				}
				check(t, s, launch, guardrails)
			})
		}
	}
}

// A subagent that does what it was told, and nothing else, is never refused.
func TestSubagentStartInstructionsOpenTheGate(t *testing.T) {
	forEachSubagentLaunch(t, func(t *testing.T, s coreLinkSession, launch subagentLaunch, guardrails string) {
		docs := instructedReads(t, subagentStartContext(t, s, launch.kind, launch.env))
		if want := launch.requiredReads(guardrails); !slices.Equal(docs, want) {
			t.Fatalf("instructed reads = %q, want %q", docs, want)
		}
		withCat, withRead := subagentCaller{"cat1", launch.kind}, subagentCaller{"read1", launch.kind}
		for _, doc := range docs {
			s.bash(t, withCat, "cat "+doc, launch.env, 0)
			s.readFile(t, withRead, doc, launch.env)
		}
		s.bash(t, withCat, "ls", launch.env, 0)
		s.bash(t, withRead, "ls", launch.env, 0)
	})
}

func TestSubagentStaysGatedUntilEveryListedRead(t *testing.T) {
	forEachSubagentLaunch(t, func(t *testing.T, s coreLinkSession, launch subagentLaunch, guardrails string) {
		docs := launch.requiredReads(guardrails)
		// The parent and a sibling have cleared their own gates.
		s.readDocs(t, parent, launch.env, "AGENT_TOOLS.md", "MULTI_AGENT_MODE.md")
		if guardrails != "" {
			s.bash(t, parent, "cat "+guardrails, launch.env, 0)
		}
		s.bash(t, parent, "ls", launch.env, 0)
		cleared := subagentCaller{"cleared", launch.kind}
		for _, doc := range docs {
			s.bash(t, cleared, "cat "+doc, launch.env, 0)
		}
		s.bash(t, cleared, "ls", launch.env, 0)

		if len(docs) > 1 {
			// CORE.md alone leaves all the others outstanding.
			coreOnly := subagentCaller{"coreonly", launch.kind}
			s.readDocs(t, coreOnly, launch.env, "CORE.md")
			if got := unreadDocs(s.bash(t, coreOnly, "ls", launch.env, 2)); !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(docs[1:]))) {
				t.Fatalf("after CORE.md alone the refusal names %q, want %q", got, docs[1:])
			}
		}

		for i, omitted := range docs {
			who := subagentCaller{fmt.Sprintf("omits%d", i), launch.kind}
			if got := unreadDocs(s.bash(t, who, "ls", launch.env, 2)); !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(docs))) {
				t.Fatalf("before any read the refusal names %q, want %q", got, docs)
			}
			for _, doc := range docs {
				if doc != omitted {
					s.bash(t, who, "cat "+doc, launch.env, 0)
				}
			}
			if got := unreadDocs(s.bash(t, who, "ls", launch.env, 2)); !slices.Equal(got, []string{omitted}) {
				t.Fatalf("without %s the refusal names %q", omitted, got)
			}
			s.write(t, who, launch.env, 2)
			s.bash(t, who, "cat "+omitted, launch.env, 0)
			s.bash(t, who, "ls", launch.env, 0)
			s.write(t, who, launch.env, 0)
		}
	})
}

func TestSubagentStartNamesWhatTheGateAccepts(t *testing.T) {
	forEachSubagentLaunch(t, func(t *testing.T, s coreLinkSession, launch subagentLaunch, guardrails string) {
		context := subagentStartContext(t, s, launch.kind, launch.env)
		if !strings.Contains(context, "Until then a hook refuses other calls, read-only Bash such as ls or grep included.") {
			t.Fatalf("context does not say that read-only Bash is refused:\n%s", context)
		}
		fresh := subagentCaller{"fresh", launch.kind}
		s.bash(t, fresh, "ls", launch.env, 2)
		s.bash(t, fresh, "grep -n x README.md", launch.env, 2)

		exempt := strings.Split(textBetween(t, context, "Exempt: ", ". Bash accepts only init commands"), ", ")
		want := []string{"Read", "mcp__filesystem__read*", "Grep", "Glob", "WebFetch", "WebSearch", "ToolSearch", "SubagentHandback"}
		if !slices.Equal(exempt, want) {
			t.Fatalf("exempt tools = %q, want %q", exempt, want)
		}
		for _, tool := range exempt {
			tool = strings.Replace(tool, "read*", "read_text_file", 1)
			s.call(t, fresh, tool, map[string]any{}, launch.env, 0)
		}

		if !strings.Contains(context, "one-document reads (cat or sed -n) and GUARDRAILS.md existence checks") {
			t.Fatalf("context does not name the accepted Bash commands:\n%s", context)
		}
		for i, command := range []string{"cat " + globalDoc("CORE.md"), "sed -n '1,80p' " + globalDoc("CORE.md"), "test -f GUARDRAILS.md"} {
			s.bash(t, subagentCaller{fmt.Sprintf("bash%d", i), launch.kind}, command, launch.env, 0)
		}
	})
}

// moveProject makes dir, below the installed hooks' root, the project: a git
// repository of its own, so the hooks resolve it from any directory inside.
func (s coreLinkSession) moveProject(t *testing.T, dir string) coreLinkSession {
	t.Helper()
	root, err := filepath.EvalSymlinks(s.root)
	if err != nil {
		t.Fatal(err)
	}
	s.root = filepath.Join(root, dir)
	if err := os.MkdirAll(s.root, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "-q", s.root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	return s
}

// dirOfLength returns a relative directory path of n bytes, in short segments.
func dirOfLength(n int) string {
	dir := []byte(strings.Repeat("d", n))
	for i := 200; i < n-1; i += 200 {
		dir[i] = '/'
	}
	return string(dir)
}

// Claude shows a subagent only a preview of a context over 1 KB. The brand
// names count too, so the limits run again under long ones.
func TestSubagentStartStaysUnderOneKilobyte(t *testing.T) {
	t.Run("default brand", subagentStartStaysUnderOneKilobyte)
	t.Run("long brand", func(t *testing.T) {
		title, dir := brand.NameTitle, brand.GlobalDirName
		t.Cleanup(func() { brand.NameTitle, brand.GlobalDirName = title, dir })
		brand.NameTitle = "Enterprise-Development-Assistant-Tools"
		brand.GlobalDirName = ".enterprise-development-assistant-tools"
		subagentStartStaysUnderOneKilobyte(t)
	})
}

func subagentStartStaysUnderOneKilobyte(t *testing.T) {
	const rootReference = "GUARDRAILS.md at the project root (use its absolute path)"
	for _, tc := range []struct {
		name, dir string
		size      int  // when set, pad the project directory until the text giving its path has this many bytes
		byPath    bool // the text gives the file's path
	}{
		{name: "short path", dir: "p", byPath: true},
		{name: "longest path that fits", size: 1023, byPath: true},
		{name: "shortest path that does not fit", size: 1024},
		{name: "long path", dir: strings.Repeat("nested/", 90)},
		{name: "long multibyte path", dir: strings.Repeat("éééééé/", 50)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			installed := newCoreLinkSession(t, ".claude", coreLinkProbe{output: "active /x"})
			dir := tc.dir
			if tc.size > 0 {
				probe := installed.moveProject(t, "p")
				writeGuardrails(t, probe.root)
				dir = dirOfLength(len("p") + tc.size - len(subagentStartContext(t, probe, "general-purpose", nil)))
			}
			s := installed.moveProject(t, dir)
			guardrails := writeGuardrails(t, s.root)
			// The subagent works below the root, next to another GUARDRAILS.md.
			nested := s
			nested.root = filepath.Join(s.root, "pkg")
			if err := os.Mkdir(nested.root, 0o755); err != nil {
				t.Fatal(err)
			}
			decoy := writeGuardrails(t, nested.root)

			for _, launch := range subagentLaunches {
				context := subagentStartContext(t, nested, launch.kind, launch.env)
				if len(context) >= 1024 {
					t.Fatalf("%s: context is %d bytes:\n%s", launch.name, len(context), context)
				}
				if launch.injected {
					continue
				}
				if tc.byPath && tc.size > 0 && len(context) != tc.size {
					t.Fatalf("%s: context is %d bytes, want the limit %d", launch.name, len(context), tc.size)
				}
				docs := instructedReads(t, context)
				reference := guardrails
				if !tc.byPath {
					reference = rootReference
				}
				if got := docs[len(docs)-1]; got != reference {
					t.Fatalf("%s: GUARDRAILS.md is given as %q, want %q", launch.name, got, reference)
				}
				obeys, misled := subagentCaller{"obeys-" + launch.kind, launch.kind}, subagentCaller{"misled-" + launch.kind, launch.kind}
				for _, doc := range docs[:len(docs)-1] {
					nested.readFile(t, obeys, doc, launch.env)
					nested.readFile(t, misled, doc, launch.env)
				}
				nested.readFile(t, obeys, guardrails, launch.env)
				nested.bash(t, obeys, "ls", launch.env, 0)
				nested.readFile(t, misled, decoy, launch.env)
				if got := unreadDocs(nested.bash(t, misled, "ls", launch.env, 2)); !slices.Equal(got, []string{guardrails}) {
					t.Fatalf("%s: after reading the nested file the refusal names %q", launch.name, got)
				}
			}
		})
	}
}

// Bash reads take no quoted path, so the text sends a path with spaces to a
// file-read tool.
func TestSubagentReadsAGuardrailsPathWithSpaces(t *testing.T) {
	s := newCoreLinkSession(t, ".claude", coreLinkProbe{output: "active /x"}).moveProject(t, "my project")
	guardrails := writeGuardrails(t, s.root)
	context := subagentStartContext(t, s, "general-purpose", nil)
	if !strings.Contains(context, "if the path has spaces, a file-read tool") {
		t.Fatalf("context gives no way to read a path with spaces:\n%s", context)
	}
	for i, tool := range []struct{ name, param string }{{"Read", "file_path"}, {"mcp__filesystem__read_text_file", "path"}} {
		who := subagentCaller{fmt.Sprintf("spaces%d", i), "general-purpose"}
		s.readDocs(t, who, nil, "CORE.md", "SUBAGENT_MODE.md", "AGENT_TOOLS.md")
		s.bash(t, who, "cat '"+guardrails+"'", nil, 2)
		s.call(t, who, tool.name, map[string]any{tool.param: guardrails}, nil, 0)
		s.bash(t, who, "ls", nil, 0)
	}
}

func TestSubagentStartSaysWhatIsInTheSystemPrompt(t *testing.T) {
	forEachSubagentLaunch(t, func(t *testing.T, s coreLinkSession, launch subagentLaunch, guardrails string) {
		context := subagentStartContext(t, s, launch.kind, launch.env)
		if got := strings.Contains(context, "in your system prompt"); got != launch.injected {
			t.Fatalf("claims injection = %v, want %v:\n%s", got, launch.injected, context)
		}
		if launch.injected {
			// subagent.md skips an absent GUARDRAILS.md.
			want := "SUBAGENT_MODE.md, which is in your system prompt with AGENT_TOOLS.md. "
			if guardrails != "" {
				want = "SUBAGENT_MODE.md, which is in your system prompt with AGENT_TOOLS.md and GUARDRAILS.md. "
			}
			if !strings.Contains(context, want) {
				t.Fatalf("context lacks %q:\n%s", want, context)
			}
		}
		if calls := s.probeCalls(t); len(calls) != 0 {
			t.Fatalf("SubagentStart probed the link: %q", calls)
		}
	})
}
