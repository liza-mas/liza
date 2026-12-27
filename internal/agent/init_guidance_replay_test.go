package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/embedded"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/prompts"
	"github.com/liza-mas/liza/internal/providers"
)

// A Codex session learns what to read from four texts: the startup context, the
// bootstrap prompt, the header of the injected contracts and the init gate's
// refusals. These tests run only the commands those texts give against the
// installed gate (DEV-1294).

const parentGuardrails = "# guardrails\n\nparent rule\n\n"

// initGuidanceCase is one Codex session. The zero value is a pairing session
// that reads its contracts itself, in a project without GUARDRAILS.md.
type initGuidanceCase struct {
	name       string
	agent      bool // lane session; otherwise pairing
	injected   bool // the contracts are in the system prompt
	guardrails bool // the project root has a GUARDRAILS.md
	core       string
	projectDir string // name of the project directory

	// worktree runs the session in a task worktree of the project, holding
	// worktreeGuardrails (nil: none).
	worktree           bool
	worktreeGuardrails *string
	guardrailsPipe     bool // the worktree's GUARDRAILS.md is a named pipe, not a file
	localBundle        bool // the worktree was opted in and holds its own bundle
	oldLauncher        bool // the launch did not say which GUARDRAILS.md it injected

	guardrailsRead bool // the session must read its checkout's GUARDRAILS.md
}

func initGuidanceCases() []initGuidanceCase {
	var cases []initGuidanceCase
	for _, agent := range []bool{false, true} {
		for _, injected := range []bool{false, true} {
			for _, guardrails := range []bool{true, false} {
				for _, core := range []string{"active", "inactive"} {
					cases = append(cases, initGuidanceCase{
						name: fmt.Sprintf("%s/%s/GUARDRAILS %s/CORE link %s",
							map[bool]string{true: "agent", false: "pairing"}[agent],
							map[bool]string{true: "injected", false: "forced reads"}[injected],
							map[bool]string{true: "present", false: "absent"}[guardrails], core),
						agent: agent, injected: injected, guardrails: guardrails, core: core,
						guardrailsRead: guardrails && !injected,
					})
				}
			}
		}
	}
	differing, identical := "# guardrails\n\ntask rule\n", parentGuardrails
	return append(cases,
		// A probe that cannot answer counts as an inactive link.
		initGuidanceCase{name: "pairing/injected/CORE link error", injected: true, guardrails: true, core: "error"},
		initGuidanceCase{name: "agent/injected/CORE link error", agent: true, injected: true, guardrails: true, core: "error"},
		initGuidanceCase{name: "pairing/path with a space", guardrails: true, core: "active", projectDir: "my project", guardrailsRead: true},
		initGuidanceCase{name: "agent/path with a space", agent: true, guardrails: true, core: "inactive", projectDir: "my project", guardrailsRead: true},
		initGuidanceCase{name: "worktree/forced reads/differs", agent: true, guardrails: true, core: "active",
			worktree: true, worktreeGuardrails: &differing, guardrailsRead: true},
		initGuidanceCase{name: "worktree/forced reads/absent", agent: true, guardrails: true, core: "active", worktree: true},
		initGuidanceCase{name: "worktree/injected/differs", agent: true, injected: true, guardrails: true, core: "active",
			worktree: true, worktreeGuardrails: &differing, guardrailsRead: true},
		initGuidanceCase{name: "worktree/injected/differs, local bundle", agent: true, injected: true, guardrails: true, core: "active",
			worktree: true, worktreeGuardrails: &differing, localBundle: true, guardrailsRead: true},
		initGuidanceCase{name: "worktree/injected/differs, CORE link inactive", agent: true, injected: true, guardrails: true, core: "inactive",
			worktree: true, worktreeGuardrails: &differing, guardrailsRead: true},
		initGuidanceCase{name: "worktree/injected/identical", agent: true, injected: true, guardrails: true, core: "active",
			worktree: true, worktreeGuardrails: &identical},
		initGuidanceCase{name: "worktree/injected/only the worktree has one", agent: true, injected: true, core: "active",
			worktree: true, worktreeGuardrails: &differing, guardrailsRead: true},
		initGuidanceCase{name: "worktree/injected/absent", agent: true, injected: true, guardrails: true, core: "active", worktree: true},
		initGuidanceCase{name: "worktree/injected/not a regular file", agent: true, injected: true, guardrails: true, core: "active",
			worktree: true, guardrailsPipe: true},
		initGuidanceCase{name: "agent/injected/older launcher", agent: true, injected: true, guardrails: true, core: "active",
			oldLauncher: true, guardrailsRead: true},
	)
}

// initGuidanceSession is a prepared case: the checkout with its installed
// Codex hooks, their environment and the texts delivered at launch.
type initGuidanceSession struct {
	checkout string
	env      []string
	startup  string
	prompt   string // bootstrap prompt (lanes only)
	header   string // injected contracts, up to the first source (injected only)
	sessions int
}

func (tc initGuidanceCase) hasGuardrails() bool {
	if tc.worktree {
		return tc.worktreeGuardrails != nil
	}
	return tc.guardrails
}

// wantReads are the only commands the session needs, in reading order.
func (tc initGuidanceCase) wantReads(checkout string) []string {
	global := func(name string) string { return "cat ~/" + paths.GlobalDirName() + "/" + name }
	project := func(name string) string {
		if strings.Contains(checkout, " ") {
			return "cat " + name
		}
		return "cat " + checkout + "/" + name
	}
	var reads []string
	if tc.core != "active" {
		reads = append(reads, global("CORE.md"))
	}
	if !tc.injected {
		mode := "PAIRING_MODE.md"
		if tc.agent {
			mode = "MULTI_AGENT_MODE.md"
		}
		reads = append(reads, global(mode), global("AGENT_TOOLS.md"))
	}
	if tc.guardrailsRead {
		reads = append(reads, project("GUARDRAILS.md"))
	}
	if !tc.injected && !tc.agent {
		reads = append(reads, project("REPOSITORY.md"), project("docs/USAGE.md"), global("COLLABORATION_CONTINUITY.md"))
	}
	return reads
}

func newInitGuidanceSession(t *testing.T, tc initGuidanceCase) *initGuidanceSession {
	t.Helper()
	root := systemPromptModeProject(t, false)
	if tc.projectDir != "" {
		root = filepath.Join(root, tc.projectDir)
	}
	writeGuidanceFile(t, filepath.Join(root, "REPOSITORY.md"), "# repo\n")
	writeGuidanceFile(t, filepath.Join(root, "docs", "USAGE.md"), "# usage\n")
	if tc.guardrails {
		writeGuidanceFile(t, filepath.Join(root, "GUARDRAILS.md"), parentGuardrails)
	}
	guidanceGit(t, root, "init", "-q")
	guidanceGit(t, root, "-c", "user.email=t@example.invalid", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "test: fixture")
	root = guidanceGit(t, root, "rev-parse", "--show-toplevel")

	checkout := root
	if tc.worktree {
		checkout = filepath.Join(root, paths.WorktreesDirName, "task-1")
		guidanceGit(t, root, "worktree", "add", "-q", "-b", "task-1", checkout)
		if tc.worktreeGuardrails != nil {
			writeGuidanceFile(t, filepath.Join(checkout, "GUARDRAILS.md"), *tc.worktreeGuardrails)
		}
		if tc.guardrailsPipe {
			if output, err := exec.Command("mkfifo", filepath.Join(checkout, "GUARDRAILS.md")).CombinedOutput(); err != nil {
				t.Fatalf("mkfifo: %v\n%s", err, output)
			}
		}
		if tc.localBundle {
			if _, err := embedded.EnableSystemPromptMode(checkout, false); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := embedded.WriteCodexProjectHooks(checkout, bufio.NewReader(strings.NewReader(""))); err != nil {
		t.Fatal(err)
	}

	// The engine is a boundary here: the stub answers the CORE link probe as
	// the case asks and finds no stale pairing source.
	binDir := t.TempDir()
	probe := map[string]string{"active": "echo 'active /x'", "inactive": "echo inactive", "error": "exit 1"}[tc.core]
	stub := "#!/bin/sh\ncase \"$1\" in\n  contract-active) " + probe + " ;;\nesac\n"
	writeGuidanceFile(t, filepath.Join(binDir, brand.RuntimeValues().BinaryName), stub)
	if err := os.Chmod(filepath.Join(binDir, brand.RuntimeValues().BinaryName), 0o755); err != nil {
		t.Fatal(err)
	}
	s := &initGuidanceSession{checkout: checkout, env: []string{
		"PATH=" + binDir + ":/usr/local/bin:/usr/bin:/bin", "HOME=" + os.Getenv("HOME"), "TMPDIR=" + t.TempDir(),
	}}

	bypass := brand.EnvName("SYSTEM_PROMPT_CONTRACTS")
	var bundle string
	switch {
	case tc.agent:
		s.env = append(s.env, brand.EnvName("AGENT_ID")+"=coder-1")
		if !tc.injected {
			if _, err := embedded.DisableSystemPromptMode(root, false); err != nil {
				t.Fatal(err)
			}
		}
		launchEnv, args := codexLaunch(t, root)
		for _, entry := range launchEnv {
			name, _, _ := strings.Cut(entry, "=")
			if strings.Contains(name, "SYSTEM_PROMPT") && (name == bypass || !tc.oldLauncher) {
				s.env = append(s.env, entry)
			}
		}
		if injected := slices.Contains(s.env, bypass+"=1"); injected != tc.injected {
			t.Fatalf("launch injected = %v, want %v", injected, tc.injected)
		}
		if tc.injected {
			bundle = strings.ReplaceAll(args[1], `\n`, "\n")
		}
		prompt, err := prompts.BuildBasePrompt(baseConfigFrom(&models.State{}, SupervisorConfig{
			AgentID: "coder-1", Role: "coder", CLIName: "codex", ProjectRoot: root,
		}, "task-1", nil, nil, nil, prompts.SembleSearchMetadata{}, false))
		if err != nil {
			t.Fatal(err)
		}
		s.prompt = prompt
	case tc.injected:
		if _, err := embedded.EnableSystemPromptMode(root, false); err != nil {
			t.Fatal(err)
		}
		content, err := os.ReadFile(embedded.SystemPromptFilePath(root, embedded.SystemPromptModePairing))
		if err != nil {
			t.Fatal(err)
		}
		bundle = string(content)
		s.env = append(s.env, bypass+"=1")
	}
	if tc.injected {
		header, _, found := strings.Cut(bundle, "# Source:")
		if !found {
			t.Fatal("the injected contracts name no source")
		}
		s.header = header
	}

	output, code := s.hook(t, "session-context.sh", map[string]any{"hook_event_name": "SessionStart", "cwd": checkout})
	var event struct {
		HookSpecificOutput struct {
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(output), &event); err != nil || code != 0 {
		t.Fatalf("startup hook exit=%d err=%v:\n%s", code, err, output)
	}
	s.startup = event.HookSpecificOutput.AdditionalContext
	return s
}

// codexLaunch returns the environment and arguments of a real headless Codex
// lane launch in root.
func codexLaunch(t *testing.T, root string) (env, args []string) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd, cleanup, err := NewCLIAgent("").buildRunCommand(context.Background(), LLMAgentRunRequest{
		BackendName: "custom-codex", AgentID: "coder-1", ProjectRoot: root, Environment: []string{"PATH=/bin"},
		RuntimeConfig: models.Config{AgentTools: map[string]models.AgentToolConfig{"custom-codex": {
			Backend: string(providers.BackendCLI), ProviderKey: "codex", Executable: executable, RunArgs: []string{"--version"},
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	return cmd.Env, cmd.Args[1:]
}

func (s *initGuidanceSession) hook(t *testing.T, script string, payload map[string]any) (string, int) {
	t.Helper()
	var input, output bytes.Buffer
	encoder := json.NewEncoder(&input)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(payload); err != nil {
		t.Fatal(err)
	}
	// Far above a hook's run time; only a hook that never ends reaches it.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", filepath.Join(s.checkout, ".codex", "hooks", script))
	cmd.WaitDelay = time.Second
	cmd.Dir, cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr = s.checkout, s.env, &input, &output, &output
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("%s did not finish", script)
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return output.String(), cmd.ProcessState.ExitCode()
}

// newSession returns a gate for one more session of the same checkout.
func (s *initGuidanceSession) newSession(t *testing.T) func(command string) (string, int) {
	s.sessions++
	id := fmt.Sprintf("replay-%d", s.sessions)
	return func(command string) (string, int) {
		return s.hook(t, "enforce-init.sh", map[string]any{
			"session_id": id, "cwd": s.checkout, "tool_name": "Bash", "tool_input": map[string]any{"command": command},
		})
	}
}

var guidanceCommand = regexp.MustCompile("`(cat [^`<]+)`")

// commandsIn returns the read commands a delivered text gives.
func commandsIn(text string) []string {
	var commands []string
	for _, match := range guidanceCommand.FindAllStringSubmatch(text, -1) {
		commands = append(commands, match[1])
	}
	return commands
}

const ordinaryOperation = "git status --short"

// checkOutstanding verifies that a refusal gives every remaining read, in the
// order startup gave them. A pairing session's companion documents are due
// once it has read its mode contract.
func checkOutstanding(t *testing.T, refusal string, want []string, modeRead bool) {
	t.Helper()
	due := slices.DeleteFunc(slices.Clone(want), func(command string) bool {
		if modeRead {
			return strings.HasSuffix(command, "PAIRING_MODE.md")
		}
		return slices.ContainsFunc([]string{"REPOSITORY.md", "docs/USAGE.md", "COLLABORATION_CONTINUITY.md"}, func(companion string) bool {
			return strings.HasSuffix(command, companion)
		})
	})
	if got := commandsIn(refusal); !slices.Equal(got, due) {
		t.Errorf("refusal gives %q, want the remaining reads in startup order %q:\n%s", got, due, refusal)
	}
}

func TestCodexInitGuidanceReplaysAgainstTheInstalledGate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stub engine is a shell script, which Windows does not run by name")
	}
	for _, tc := range initGuidanceCases() {
		t.Run(tc.name, func(t *testing.T) {
			s := newInitGuidanceSession(t, tc)
			want := tc.wantReads(s.checkout)

			// THEN startup gives exactly the reads that remain, as commands
			if got := commandsIn(s.startup); !slices.Equal(got, want) {
				t.Errorf("startup gives %q, want %q:\n%s", got, want, s.startup)
			}

			// AND the gate lets the session through after them, without a
			// refusal, each with or without the prefix Codex is told to use
			gate := s.newSession(t)
			for i, command := range commandsIn(s.startup) {
				if i%2 == 0 {
					command = "rtk " + command
				}
				if output, code := gate(command); code != 0 {
					t.Errorf("the gate refuses the startup command %q:\n%s", command, output)
				}
			}
			if output, code := gate(ordinaryOperation); code != 0 {
				t.Errorf("first ordinary operation refused after the startup reads:\n%s", output)
			}

			// AND a session that starts with the operation is given the same
			// reads, in the same order
			if len(want) > 0 {
				gate := s.newSession(t)
				refusal, _ := gate(ordinaryOperation)
				checkOutstanding(t, refusal, want, false)
				if !tc.agent && !tc.injected {
					gate("cat ~/" + paths.GlobalDirName() + "/PAIRING_MODE.md")
					refusal, _ = gate(ordinaryOperation)
					checkOutstanding(t, refusal, want, true)
				}
			}

			// AND any read left out blocks the operation until the command the
			// refusal itself gives is run. With an active CORE link the other
			// reads are those of the inactive case: only GUARDRAILS.md varies.
			for _, omitted := range want {
				if tc.core == "active" && !strings.HasSuffix(omitted, "GUARDRAILS.md") {
					continue
				}
				gate := s.newSession(t)
				for _, command := range want {
					if command != omitted {
						gate(command)
					}
				}
				refusal, code := gate(ordinaryOperation)
				if code != 2 {
					t.Errorf("operation allowed (exit %d) without %q", code, omitted)
					continue
				}
				recovery := commandsIn(refusal)
				if !slices.Equal(recovery, []string{omitted}) {
					t.Errorf("refusal gives %q, want only %q:\n%s", recovery, omitted, refusal)
				}
				for _, command := range recovery {
					gate(command)
				}
				if output, code := gate(ordinaryOperation); code != 0 {
					t.Errorf("operation still refused after the recovery for %q:\n%s", omitted, output)
				}
			}
			tc.checkClaims(t, s)
		})
	}
}

// suppliedClaim is the startup phrase naming the injected contracts.
var suppliedClaim = regexp.MustCompile(`contracts( \([^)]*\))? are in your system prompt( \([^)]*\))?`)

// checkClaims compares what each text says about CORE.md and GUARDRAILS.md
// with what the session has.
func (tc initGuidanceCase) checkClaims(t *testing.T, s *initGuidanceSession) {
	t.Helper()
	if absent := strings.Contains(s.startup, "This checkout has no GUARDRAILS.md: skip it"); absent == tc.hasGuardrails() {
		t.Errorf("startup says GUARDRAILS.md is absent = %v, want %v:\n%s", absent, !tc.hasGuardrails(), s.startup)
	}
	if !tc.injected {
		return
	}
	supplied := suppliedClaim.FindString(s.startup)
	if !strings.Contains(supplied, "AGENT_TOOLS.md") {
		t.Errorf("startup does not name the supplied contracts:\n%s", s.startup)
	}
	if got := strings.Contains(supplied, "CORE.md"); got != (tc.core == "active") {
		t.Errorf("startup claims CORE.md is supplied = %v with the CORE link %s:\n%s", got, tc.core, s.startup)
	}
	wantSupplied := tc.hasGuardrails() && !tc.guardrailsRead
	if got := strings.Contains(supplied, "GUARDRAILS.md"); got != wantSupplied {
		t.Errorf("startup claims GUARDRAILS.md is supplied = %v, want %v:\n%s", got, wantSupplied, s.startup)
	}
	// An unconfirmed copy may be identical, but it must not be relied on.
	if tc.guardrailsRead && !strings.Contains(s.startup, "not confirmed to be this checkout's") {
		t.Errorf("startup does not say the supplied GUARDRAILS.md is unconfirmed:\n%s", s.startup)
	}
	if !tc.hasGuardrails() && !strings.Contains(s.startup, "disregard any GUARDRAILS.md section in your system prompt") {
		t.Errorf("startup does not set aside a supplied GUARDRAILS.md the checkout lacks:\n%s", s.startup)
	}
	// The other two texts are built before the session exists: they leave
	// both files to the startup context.
	if !strings.Contains(s.header, "session startup context") || strings.Contains(s.header, "CORE.md is not repeated here: your CLI loads it") {
		t.Errorf("the injected header decides what to read by itself:\n%s", s.header)
	}
	if tc.agent {
		_, step, _ := strings.Cut(s.prompt, "FIRST ACTIONS:")
		step, _, _ = strings.Cut(step, "\n2. ")
		if !strings.Contains(step, "session startup context") || strings.Contains(step, "CORE.md") || strings.Contains(step, "GUARDRAILS.md") {
			t.Errorf("the bootstrap prompt decides what to read by itself:\n%s", step)
		}
	}
}

// The forms reported in DEV-1294 stay refused; the refusal alone must lead
// the session to its first operation.
func TestCodexRefusedGuardrailsCheckRecoversFromTheRefusal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stub engine is a shell script, which Windows does not run by name")
	}
	for _, tc := range initGuidanceCases() {
		if tc.injected || (tc.core != "active" && tc.projectDir == "") {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			s := newInitGuidanceSession(t, tc)
			checks := []string{
				"if test -f GUARDRAILS.md; then cat GUARDRAILS.md; else echo absent; fi",
				"if [ -f GUARDRAILS.md ]; then cat GUARDRAILS.md; else echo absent; fi",
				"test -f GUARDRAILS.md && rtk cat GUARDRAILS.md || echo absent",
			}
			if tc.worktree || tc.projectDir != "" {
				checks = checks[:1] // the forms differ in the parser, not in the checkout
			}
			for _, check := range checks {
				gate := s.newSession(t)
				refusal, code := gate(check)
				if code != 2 {
					t.Fatalf("%q accepted (exit %d)", check, code)
				}
				if absent := strings.Contains(refusal, "This checkout has no GUARDRAILS.md: skip it"); absent == tc.hasGuardrails() {
					t.Errorf("refusal says GUARDRAILS.md is absent = %v, want %v:\n%s", absent, !tc.hasGuardrails(), refusal)
				}
				checkOutstanding(t, refusal, tc.wantReads(s.checkout), false)
				// A pairing session learns its companion documents only after
				// it has read the mode contract: one more refusal at most.
				for round := 0; code != 0 && round < 3; round++ {
					for _, command := range commandsIn(refusal) {
						if output, readCode := gate(command); readCode != 0 {
							t.Errorf("the gate refuses its own recovery command %q:\n%s", command, output)
						}
					}
					refusal, code = gate(ordinaryOperation)
				}
				if code != 0 {
					t.Errorf("after %q the refusals do not lead to the first operation:\n%s", check, refusal)
				}
			}
		})
	}
}

func writeGuidanceFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func guidanceGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	output, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}
