package agent

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/providersignal"
	"github.com/liza-mas/liza/internal/rolemodels"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// preflightMarker is what the stubs print around their answer; nothing outside
// the process may hold it.
const preflightMarker = "PREFLIGHT-OUTPUT-MARKER"

// readNumbers leaves the prompt's two numbers in $1 and $2.
const readNumbers = `input="$* $(cat)"
set -- $(printf '%s\n' "$input" | grep -oE '[0-9]{5} [0-9]{5}' | tail -n 1)
`

func preflightProject(t *testing.T, tools map[string]models.AgentToolConfig) string {
	t.Helper()
	root := t.TempDir()
	statePath, _ := testhelpers.SetupLizaDir(t, root)
	state := testhelpers.CreateValidState()
	state.Config.AgentTools = tools
	testhelpers.WriteInitialState(t, statePath, state)
	return root
}

func cliPreflightProject(t *testing.T, script string) string {
	t.Helper()
	stub := testhelpers.WriteShellStub(t, filepath.Join(t.TempDir(), "stubcli"), "#!/bin/sh\n"+script)
	return preflightProject(t, map[string]models.AgentToolConfig{"stubcli": {Executable: stub}})
}

func runPreflight(root, cli string) error {
	return PreflightProvider(context.Background(), root, "code-reviewer", rolemodels.Entry{CLI: cli})
}

func wantPreflightFailure(t *testing.T, err error, check PreflightCheck, code string) {
	t.Helper()
	var failure *ProviderPreflightError
	if !errors.As(err, &failure) || failure.Check != check || failure.Code != code {
		t.Fatalf("preflight = %v, want %s at %s", err, code, check)
	}
	if strings.Contains(err.Error(), preflightMarker) {
		t.Errorf("the refusal holds provider output: %v", err)
	}
}

// captureConsole returns what run writes to this process's stdout and stderr.
func captureConsole(t *testing.T, run func()) string {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = writer, writer
	out := make(chan string, 1)
	go func() {
		data, _ := io.ReadAll(reader)
		out <- string(data)
	}()
	run()
	os.Stdout, os.Stderr = stdout, stderr
	_ = writer.Close()
	return <-out
}

func assertNoMarkerUnder(t *testing.T, dir string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(data), preflightMarker) {
			t.Errorf("%s holds provider output", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestPreflightProviderCallOutcomes(t *testing.T) {
	marker := "printf '" + preflightMarker + "\\n'\nprintf '" + preflightMarker + "\\n' >&2\n"
	for name, tc := range map[string]struct {
		script string
		check  PreflightCheck
		code   string
	}{
		"answers":                          {readNumbers + marker + `printf 'sure: %s%s\n' "$2" "$1"`, "", ""},
		"answers, fails":                   {readNumbers + marker + `printf '%s%s\n' "$2" "$1"; exit 3`, PreflightMinimalCall, preflightCallFailed},
		"prints nothing":                   {"cat >/dev/null", PreflightMinimalCall, preflightNoAnswer},
		"echoes":                           {marker + `printf '%s\n' "$*"; cat`, PreflightMinimalCall, preflightNoAnswer},
		"wrong order":                      {readNumbers + marker + `printf '%s%s\n' "$1" "$2"`, PreflightMinimalCall, preflightNoAnswer},
		"asks to sign in":                  {marker + "printf 'Not logged in. Please run /login\\n'", PreflightSignIn, preflightSignInRequired},
		"transcript asks to sign in":       {`printf '{"type":"result","is_error":true,"result":"Invalid API key. Please run /login"}\n'; exit 1`, PreflightSignIn, preflightSignInRequired},
		"transcript lists a login command": {`printf '{"type":"system","subtype":"init","commands":["/login"]}\n'; exit 7`, PreflightMinimalCall, preflightCallFailed},
		"exits non-zero":                   {marker + "exit 7", PreflightMinimalCall, preflightCallFailed},
	} {
		t.Run(name, func(t *testing.T) {
			root := cliPreflightProject(t, tc.script)
			var err error
			console := captureConsole(t, func() { err = runPreflight(root, "stubcli") })
			if tc.check == "" {
				if err != nil {
					t.Fatalf("preflight = %v, want it to pass", err)
				}
			} else {
				wantPreflightFailure(t, err, tc.check, tc.code)
			}
			if strings.Contains(console, preflightMarker) {
				t.Errorf("console shows provider output:\n%s", console)
			}
			assertNoMarkerUnder(t, root)
		})
	}
}

func TestPreflightProviderACPX(t *testing.T) {
	const chunk = `printf '{"params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"text":"%s"}}}}\n'`
	for name, tc := range map[string]struct {
		prompt, ensure string
		check          PreflightCheck
		code           string
	}{
		"answers": {
			prompt: readNumbers + chunk + ` "` + preflightMarker + ` $2$1"; printf '` + preflightMarker + `\n' >&2; printf '{"result":{}}\n'`,
		},
		"prompt fails": {
			prompt: chunk + ` "` + preflightMarker + `"; printf '` + preflightMarker + `\n' >&2; exit 7`,
			check:  PreflightMinimalCall, code: preflightCallFailed,
		},
		"session setup fails": {
			prompt: "exit 0", ensure: `printf '` + preflightMarker + `\n' >&2; exit 5`,
			check: PreflightMinimalCall, code: preflightCallFailed,
		},
	} {
		t.Run(name, func(t *testing.T) {
			bin := t.TempDir()
			testhelpers.WriteShellStub(t, filepath.Join(bin, "acpx"), `#!/bin/sh
case "$*" in
*" sessions show "*) exit 2 ;;
*" sessions ensure "*) `+tc.ensure+`
  exit 0 ;;
*" prompt "*) `+tc.prompt+`
  ;;
esac
`)
			testhelpers.WriteShellStub(t, filepath.Join(bin, "codex"), "#!/bin/sh\nexit 0\n")
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			root := preflightProject(t, nil)
			var err error
			console := captureConsole(t, func() { err = runPreflight(root, "codex-acp") })
			if tc.check == "" {
				if err != nil {
					t.Fatalf("preflight = %v, want it to pass", err)
				}
			} else {
				wantPreflightFailure(t, err, tc.check, tc.code)
			}
			if strings.Contains(console, preflightMarker) {
				t.Errorf("console shows provider output:\n%s", console)
			}
			assertNoMarkerUnder(t, root)
		})
	}
}

// Every provider process of a preflight, the version probe before the call
// included, runs without the variables the configuration withholds.
func TestPreflightProviderWithholdsDeniedVariables(t *testing.T) {
	const denied, allowed = "PREFLIGHT_TEST_WITHHELD", "PREFLIGHT_TEST_ALLOWED"
	for cli, version := range map[string]string{"claude": "2.1.267 (Claude Code)", "codex": "codex-cli 0.154.0"} {
		t.Run(cli, func(t *testing.T) {
			bin, seen := t.TempDir(), t.TempDir()
			// Each run leaves files named after the variables it holds, never
			// their values.
			testhelpers.WriteShellStub(t, filepath.Join(bin, cli), `#!/bin/sh
run=call
case "$*" in *--version) run=version ;; esac
: > `+testhelpers.ShellArg(filepath.ToSlash(seen))+`/$run
[ -z "${`+denied+`+x}" ] || : > `+testhelpers.ShellArg(filepath.ToSlash(seen))+`/$run-denied
[ -z "${`+allowed+`+x}" ] || : > `+testhelpers.ShellArg(filepath.ToSlash(seen))+`/$run-allowed
if [ $run = version ]; then echo '`+version+`'; exit 0; fi
`+readNumbers+`printf '%s%s\n' "$2" "$1"
`)
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("HOME", t.TempDir())
			t.Setenv(denied, "synthetic")
			t.Setenv(allowed, "synthetic")
			root := t.TempDir()
			statePath, _ := testhelpers.SetupLizaDir(t, root)
			state := testhelpers.CreateValidState()
			state.Config.AgentEnvDeny = []string{denied}
			testhelpers.WriteInitialState(t, statePath, state)

			if err := runPreflight(root, cli); err != nil {
				t.Fatalf("preflight = %v, want it to pass", err)
			}
			runs := []string{"version", "call"}
			if cli == "codex" && runtime.GOOS == "windows" {
				runs = []string{"call"} // Launched without the tool-result boundary, so not probed.
			}
			for _, run := range runs {
				if !fileExists(t, filepath.Join(seen, run)) || !fileExists(t, filepath.Join(seen, run+"-allowed")) {
					t.Errorf("the %s run was not observed with the allowed variable", run)
				}
				if fileExists(t, filepath.Join(seen, run+"-denied")) {
					t.Errorf("the %s run held the withheld variable", run)
				}
			}
		})
	}
}

// The preflight launches the provider as an agent does: with the arguments of a
// logged run, although it keeps no log.
func TestPreflightProviderProbesTheLoggedInvocation(t *testing.T) {
	stub := testhelpers.WriteShellStub(t, filepath.Join(t.TempDir(), "stubcli"), `#!/bin/sh
[ "$1" = works ] || exit 7
`+readNumbers+`printf '`+preflightMarker+` %s%s\n' "$2" "$1"
`)
	for name, tc := range map[string]struct {
		run, logged string
		passes      bool
	}{
		"only the plain run works":  {"works", "fails", false},
		"only the logged run works": {"fails", "works", true},
	} {
		t.Run(name, func(t *testing.T) {
			root := preflightProject(t, map[string]models.AgentToolConfig{"stubcli": {
				Executable: stub, RunArgs: []string{tc.run}, LoggedRunArgs: []string{tc.logged},
			}})
			var err error
			console := captureConsole(t, func() { err = runPreflight(root, "stubcli") })
			if !tc.passes {
				wantPreflightFailure(t, err, PreflightMinimalCall, preflightCallFailed)
			} else if err != nil {
				t.Fatalf("preflight = %v, want it to pass", err)
			}
			if strings.Contains(console, preflightMarker) {
				t.Errorf("console shows provider output:\n%s", console)
			}
			if logs, _ := os.ReadDir(paths.New(root).AgentOutputsDir()); len(logs) != 0 {
				t.Errorf("the preflight kept %d output log(s)", len(logs))
			}
			assertNoMarkerUnder(t, root)
		})
	}
}

func TestPreflightProviderTimesOut(t *testing.T) {
	original := providerPreflightTimeout
	providerPreflightTimeout = time.Second
	t.Cleanup(func() { providerPreflightTimeout = original })
	root := cliPreflightProject(t, "exec sleep 30\n")
	wantPreflightFailure(t, runPreflight(root, "stubcli"), PreflightMinimalCall, preflightCallTimeout)
}

// The checks before the call name what is missing without starting the provider.
func TestPreflightProviderRefusesBeforeTheCall(t *testing.T) {
	started := filepath.Join(t.TempDir(), "started")
	stub := testhelpers.WriteShellStub(t, filepath.Join(t.TempDir(), "stubcli"), "#!/bin/sh\n: > "+testhelpers.ShellArg(filepath.ToSlash(started))+"\n")
	tool := models.AgentToolConfig{Executable: stub}
	withTool := func(change func(*models.AgentToolConfig)) map[string]models.AgentToolConfig {
		changed := tool
		if change != nil {
			change(&changed)
		}
		return map[string]models.AgentToolConfig{"stubcli": changed}
	}
	block := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		tools map[string]models.AgentToolConfig
		setup func(t *testing.T, root string)
		check PreflightCheck
		code  string
	}{
		"environment file": {
			tools: withTool(func(c *models.AgentToolConfig) { c.EnvFiles = []string{"absent.conf"} }),
			check: PreflightEnvironment, code: preflightEnvFileUnavailable,
		},
		"launch executable": {
			tools: withTool(func(c *models.AgentToolConfig) { c.Executable = "no-such-provider-cli" }),
			check: PreflightExecutable, code: preflightExecutableMissing,
		},
		"required executable": {
			tools: withTool(func(c *models.AgentToolConfig) { c.RequiredExecutables = []string{"no-such-helper"} }),
			check: PreflightExecutable, code: preflightExecutableMissing,
		},
		"provider outage": {
			tools: withTool(nil),
			setup: func(t *testing.T, root string) {
				block(t, providersignal.WriteProviderUnavailableSignal(root, &providersignal.ProviderUnavailable{Provider: "stubcli", Tool: "stubcli", Message: "down"}))
			},
			check: PreflightProviderBlock, code: preflightProviderUnavailable,
		},
		"quota block": {
			tools: withTool(nil),
			setup: func(t *testing.T, root string) {
				block(t, providersignal.RaiseQuotaExhaustion(root, &providersignal.QuotaExhaustion{Provider: "stubcli", Message: "limit"}))
			},
			check: PreflightProviderBlock, code: preflightQuotaBlocked,
		},
		"another agent's recovery probe": {
			tools: withTool(nil),
			setup: func(t *testing.T, root string) {
				writeExpiredQuotaSignal(t, root, "stubcli")
				admission, err := providersignal.AdmitQuotaStart(root, "stubcli", "coder-1")
				block(t, err)
				if admission.Admission != providersignal.QuotaProbe {
					t.Fatalf("admission = %+v, want coder-1's probe", admission)
				}
			},
			check: PreflightProviderBlock, code: preflightProbeRunning,
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := preflightProject(t, tc.tools)
			if tc.setup != nil {
				tc.setup(t, root)
			}
			wantPreflightFailure(t, runPreflight(root, "stubcli"), tc.check, tc.code)
			if fileExists(t, started) {
				t.Error("the provider was started")
			}
		})
	}
}

// A preflight on a provider due for recovery is its probe, and settles it.
func TestPreflightProviderSettlesTheRecoveryProbe(t *testing.T) {
	for name, tc := range map[string]struct {
		script     string
		wantSignal bool
	}{
		"answered":     {readNumbers + `printf '%s%s\n' "$2" "$1"`, false},
		"not answered": {"exit 7", true},
	} {
		t.Run(name, func(t *testing.T) {
			root := cliPreflightProject(t, tc.script)
			writeExpiredQuotaSignal(t, root, "stubcli")
			if err := runPreflight(root, "stubcli"); (err != nil) != tc.wantSignal {
				t.Fatalf("preflight = %v", err)
			}
			if got := fileExists(t, providersignal.QuotaSignalPath(root, "stubcli")); got != tc.wantSignal {
				t.Errorf("quota signal present = %v, want %v", got, tc.wantSignal)
			}
			if fileExists(t, providersignal.QuotaProbePath(root, "stubcli")) {
				t.Error("the preflight kept the recovery probe")
			}
		})
	}
}

// Only what a provider did is recorded, and only for reviewers.
func TestReviewerLaunchEvidence(t *testing.T) {
	for name, tc := range map[string]struct {
		result       LLMAgentRunResult
		runErr       error
		wantAnswered bool
		wantCode     providersignal.LaunchFailureCode
	}{
		"answered":           {result: LLMAgentRunResult{Output: "done"}, wantAnswered: true},
		"crashed":            {result: LLMAgentRunResult{ExitCode: 1, Output: "segmentation fault"}, wantCode: providersignal.LaunchSessionCrashed},
		"quota":              {result: LLMAgentRunResult{ExitCode: 1, Output: `{"type":"error","message":"You've hit your usage limit. Upgrade to Pro."}`}, wantCode: providersignal.LaunchQuotaExhausted},
		"ended unfinished":   {result: LLMAgentRunResult{ExitCode: 1, AbnormalEnd: "max_turns"}},
		"stopped by the run": {result: LLMAgentRunResult{ExitCode: 1}, runErr: context.Canceled},
	} {
		t.Run(name, func(t *testing.T) {
			config, _, runtime := reviewExecutionFixture(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			config.LLMAgent = &reviewExecutionProvider{result: tc.result, run: func(context.Context) error {
				if tc.runErr != nil {
					cancel()
				}
				return tc.runErr
			}}
			_, _, _ = executeAgent(ctx, config, "review", nil, "review-task", runtime)

			entry := rolemodels.Entry{CLI: config.CLIName, Model: config.Model}
			got, err := providersignal.ReviewerLaunchEvidence(config.ProjectRoot, config.Role, entry)
			if err != nil {
				t.Fatal(err)
			}
			if got.AnsweredAt.IsZero() == tc.wantAnswered || got.FailedCode != tc.wantCode {
				t.Errorf("evidence = %+v, want answered %v and code %q", got, tc.wantAnswered, tc.wantCode)
			}
			other, err := providersignal.ReviewerLaunchEvidence(config.ProjectRoot, config.Role, rolemodels.Entry{CLI: config.CLIName, Model: "another"})
			if err != nil || other != (providersignal.LaunchEvidence{}) {
				t.Errorf("another model's evidence = %+v, %v; want none", other, err)
			}
		})
	}
	t.Run("environment refused at the claim", func(t *testing.T) {
		config, bb, _ := reviewExecutionFixture(t)
		config.LLMAgent = NewCLIAgent("")
		if err := bb.Modify(func(state *models.State) error {
			state.Config.AgentTools = map[string]models.AgentToolConfig{config.CLIName: {EnvFiles: []string{"absent.conf"}}}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		_, _, _ = (&reviewerStrategy{role: config.Role}).ClaimTask(config, bb)
		got, err := providersignal.ReviewerLaunchEvidence(config.ProjectRoot, config.Role, rolemodels.Entry{CLI: config.CLIName, Model: config.Model})
		if err != nil || got.FailedCode != providersignal.LaunchNotPrepared {
			t.Errorf("evidence = %+v, %v; want %s", got, err, providersignal.LaunchNotPrepared)
		}
	})
	t.Run("doer", func(t *testing.T) {
		config, _, _ := reviewExecutionFixture(t)
		config.Role = "coder"
		recordReviewerLaunch(config, providersignal.LaunchSessionCrashed, false, time.Now())
		recordReviewerLaunch(config, "", true, time.Now())
		if fileExists(t, filepath.Join(paths.New(config.ProjectRoot).LizaDir(), "reviewer-launches.json")) {
			t.Error("a doer's session was recorded")
		}
	})
}

// A start a gate refused is coordination, not the provider's failure, even when
// the backend reports it as a failed run.
func TestLaunchFailureIgnoresRefusedStarts(t *testing.T) {
	run := sessionRun{result: LLMAgentRunResult{ExitCode: 1}, err: errLaunchHalted, execCtx: context.Background()}
	for _, refusal := range []error{errLaunchHalted, errLaunchContended, errLaunchQuotaBlocked, errReviewOwnershipLost} {
		if got := (&sessionLaunch{launchErr: refusal}).launchFailure(run, "codex"); got != "" {
			t.Errorf("launchFailure(%v) = %q, want none", refusal, got)
		}
	}
	started := &sessionLaunch{startAttempted: true, launchErr: errors.New("exec format error")}
	if got := started.launchFailure(run, "codex"); got != providersignal.LaunchStartFailed {
		t.Errorf("launchFailure(start error) = %q, want %q", got, providersignal.LaunchStartFailed)
	}
	if got := (&sessionLaunch{}).launchFailure(run, "codex"); got != providersignal.LaunchNotBuilt {
		t.Errorf("launchFailure(no command) = %q, want %q", got, providersignal.LaunchNotBuilt)
	}
}
