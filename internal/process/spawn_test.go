package process

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/agent"
	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/providersignal"
	"github.com/liza-mas/liza/internal/testhelpers"
)

func TestBuildSpawnCommand_PassesExpectedArgs(t *testing.T) {
	projectRoot := t.TempDir()
	cmd, devNull, readyPath, err := buildSpawnCommand(projectRoot, "coder", "codex", "--agent-id", "coder-9")
	if err != nil {
		t.Fatalf("buildSpawnCommand() error = %v", err)
	}
	defer devNull.Close()
	defer os.Remove(readyPath)

	args, logPaths := splitSupervisorLogArgs(t, cmd.Args)
	wantArgs := []string{"liza", "agent", "coder", "--cli", "codex", "--agent-id", "coder-9"}
	if len(args) != len(wantArgs) {
		t.Fatalf("len(args) = %d, want %d (%v)", len(args), len(wantArgs), args)
	}
	for i, want := range wantArgs {
		if args[i] != want {
			t.Fatalf("args[%d] = %q, want %q (all args: %v)", i, args[i], want, args)
		}
	}
	assertSupervisorLogPaths(t, projectRoot, "coder", logPaths)

	if cmd.Dir != projectRoot {
		t.Fatalf("Dir = %q, want %q", cmd.Dir, projectRoot)
	}
}

func TestBuildSpawnCommand_AddsGoalIDFromState(t *testing.T) {
	projectRoot := t.TempDir()
	statePath, _ := testhelpers.SetupLizaDir(t, projectRoot)
	state := testhelpers.CreateValidState()
	state.Goal.ID = "goal-xyz"
	testhelpers.WriteInitialState(t, statePath, state)

	cmd, devNull, readyPath, err := buildSpawnCommand(projectRoot, "coder", "codex")
	if err != nil {
		t.Fatalf("buildSpawnCommand() error = %v", err)
	}
	defer devNull.Close()
	defer os.Remove(readyPath)

	args, _ := splitSupervisorLogArgs(t, cmd.Args)
	wantArgs := []string{"liza", "agent", "coder", "--cli", "codex", "--goal-id", "goal-xyz"}
	if strings.Join(args, " ") != strings.Join(wantArgs, " ") {
		t.Fatalf("args = %v, want %v", args, wantArgs)
	}
}

func TestBuildSpawnCommand_EmptyCLIOmitsFlag(t *testing.T) {
	projectRoot := t.TempDir()
	statePath, _ := testhelpers.SetupLizaDir(t, projectRoot)
	testhelpers.WriteInitialState(t, statePath, testhelpers.CreateValidState())

	cmd, devNull, readyPath, err := buildSpawnCommand(projectRoot, "coder", "")
	if err != nil {
		t.Fatalf("buildSpawnCommand() error = %v", err)
	}
	defer devNull.Close()
	defer os.Remove(readyPath)

	args, _ := splitSupervisorLogArgs(t, cmd.Args)
	if slices.Contains(args, "--cli") {
		t.Fatalf("args = %v, want no --cli so the agent resolves models.yaml itself", args)
	}
}

func TestBuildSpawnCommand_DoesNotOverrideExplicitGoalID(t *testing.T) {
	projectRoot := t.TempDir()
	statePath, _ := testhelpers.SetupLizaDir(t, projectRoot)
	state := testhelpers.CreateValidState()
	state.Goal.ID = "goal-xyz"
	testhelpers.WriteInitialState(t, statePath, state)

	cmd, devNull, readyPath, err := buildSpawnCommand(projectRoot, "coder", "codex", "--goal-id", "manual-goal")
	if err != nil {
		t.Fatalf("buildSpawnCommand() error = %v", err)
	}
	defer devNull.Close()
	defer os.Remove(readyPath)

	args, _ := splitSupervisorLogArgs(t, cmd.Args)
	wantArgs := []string{"liza", "agent", "coder", "--cli", "codex", "--goal-id", "manual-goal"}
	if strings.Join(args, " ") != strings.Join(wantArgs, " ") {
		t.Fatalf("args = %v, want %v", args, wantArgs)
	}
}

func TestBuildSpawnCommand_BindsAllStdioToDevNull(t *testing.T) {
	projectRoot := t.TempDir()
	cmd, devNull, readyPath, err := buildSpawnCommand(projectRoot, "coder", "codex")
	if err != nil {
		t.Fatalf("buildSpawnCommand() error = %v", err)
	}
	defer devNull.Close()
	defer os.Remove(readyPath)

	for name, stream := range map[string]any{
		"stdin":  cmd.Stdin,
		"stdout": cmd.Stdout,
		"stderr": cmd.Stderr,
	} {
		file, ok := stream.(*os.File)
		if !ok {
			t.Fatalf("%s type = %T, want *os.File to preserve detached lifetime", name, stream)
		}
		if file.Name() != os.DevNull {
			t.Fatalf("%s file = %q, want %q", name, file.Name(), os.DevNull)
		}
	}
}

func TestBuildSpawnCommand_DetachedChildSurvivesSpawnerExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("helper uses a POSIX shell")
	}

	projectRoot := t.TempDir()
	binDir := t.TempDir()
	sentinel := filepath.Join(t.TempDir(), "child-survived")
	fakeBinary := filepath.Join(binDir, brand.BinaryName)
	script := "#!/bin/sh\nset -e\nsleep 0.3\nprintf 'detached child output\\n'\nprintf survived > \"$LIZA_TEST_DETACHED_SENTINEL\"\n"
	if err := os.WriteFile(fakeBinary, []byte(script), 0755); err != nil {
		t.Fatalf("write fake agent binary: %v", err)
	}

	spawner := exec.Command(os.Args[0], "-test.run=^TestDetachedSpawnerHelper$")
	spawner.Env = append(os.Environ(),
		"LIZA_TEST_DETACHED_SPAWNER=1",
		"LIZA_TEST_DETACHED_PROJECT="+projectRoot,
		"LIZA_TEST_DETACHED_SENTINEL="+sentinel,
		"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
	)
	if output, err := spawner.CombinedOutput(); err != nil {
		t.Fatalf("helper spawner failed: %v\n%s", err, output)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err := os.ReadFile(sentinel)
		if err == nil {
			if string(data) != "survived" {
				t.Fatalf("sentinel = %q, want survived", data)
			}
			break
		}
		if !os.IsNotExist(err) {
			t.Fatalf("read sentinel: %v", err)
		}
		if time.Now().After(deadline) {
			t.Fatal("detached child did not write after its spawner exited")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestDetachedSpawnerHelper(t *testing.T) {
	if os.Getenv("LIZA_TEST_DETACHED_SPAWNER") != "1" {
		return
	}

	cmd, devNull, _, err := buildSpawnCommand(os.Getenv("LIZA_TEST_DETACHED_PROJECT"), "coder", "codex")
	if err != nil {
		t.Fatalf("buildSpawnCommand() error = %v", err)
	}
	if err := cmd.Start(); err != nil {
		devNull.Close()
		t.Fatalf("start detached child: %v", err)
	}
	if err := devNull.Close(); err != nil {
		t.Fatalf("close parent devnull: %v", err)
	}
}

func TestSpawnAgentWaitsForChildLoggingReadiness(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake agent binary uses a POSIX shell")
	}

	readySentinel := filepath.Join(t.TempDir(), "child-ready")
	projectRoot := setupSpawnHandshakeTest(t, `#!/bin/sh
set -e
ready_file=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--supervisor-ready-file" ]; then
    ready_file="$2"
    shift 2
  else
    shift
  fi
done
sleep 0.3
printf ready > "$LIZA_TEST_READY_SENTINEL"
printf 'ready\n' > "$ready_file"
sleep 2
`)
	t.Setenv("LIZA_TEST_READY_SENTINEL", readySentinel)

	cmd, err := SpawnAgent(projectRoot, "coder", "fake")
	if err != nil {
		t.Fatalf("SpawnAgent() error = %v", err)
	}
	defer cmd.Process.Kill()
	if data, err := os.ReadFile(readySentinel); err != nil || string(data) != "ready" {
		t.Fatalf("SpawnAgent returned before child readiness marker: data=%q err=%v", data, err)
	}
}

func TestSpawnAgentReturnsChildBootstrapFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake agent binary uses a POSIX shell")
	}

	projectRoot := setupSpawnHandshakeTest(t, `#!/bin/sh
set -e
ready_file=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--supervisor-ready-file" ]; then
    ready_file="$2"
    shift 2
  else
    shift
  fi
done
printf 'error: cannot open masked supervisor logs\n' > "$ready_file"
exit 1
`)

	cmd, err := SpawnAgent(projectRoot, "coder", "fake")
	if err == nil {
		t.Fatal("SpawnAgent() error = nil, want bootstrap failure")
	}
	if cmd != nil {
		t.Fatalf("SpawnAgent() command = %#v, want nil", cmd)
	}
	if !strings.Contains(err.Error(), "supervisor bootstrap failed: cannot open masked supervisor logs") {
		t.Fatalf("SpawnAgent() error = %q, want child bootstrap detail", err)
	}
}

func setupSpawnHandshakeTest(t *testing.T, script string) string {
	t.Helper()
	projectRoot := t.TempDir()
	statePath, _ := testhelpers.SetupLizaDir(t, projectRoot)
	state := testhelpers.CreateValidState()
	state.Config.AgentTools = map[string]models.AgentToolConfig{
		"fake": {
			Executable:  "unused",
			ContractKey: "none",
		},
	}
	testhelpers.WriteInitialState(t, statePath, state)

	binDir := t.TempDir()
	fakeBinary := filepath.Join(binDir, brand.BinaryName)
	if err := os.WriteFile(fakeBinary, []byte(script), 0755); err != nil {
		t.Fatalf("write fake agent binary: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return projectRoot
}

func splitSupervisorLogArgs(t *testing.T, args []string) ([]string, map[string]string) {
	t.Helper()
	clean := make([]string, 0, len(args))
	paths := make(map[string]string, 3)
	for i := 0; i < len(args); i++ {
		name := strings.TrimPrefix(args[i], "--")
		if name == agent.SupervisorStdoutLogFlag || name == agent.SupervisorStderrLogFlag || name == agent.SupervisorReadyFileFlag {
			if i+1 >= len(args) {
				t.Fatalf("missing value after %s", args[i])
			}
			paths[name] = args[i+1]
			i++
			continue
		}
		clean = append(clean, args[i])
	}
	if len(paths) != 3 {
		t.Fatalf("supervisor paths = %v, want stdout, stderr, and readiness", paths)
	}
	return clean, paths
}

func assertSupervisorLogPaths(t *testing.T, projectRoot, role string, logPaths map[string]string) {
	t.Helper()
	outputsDir := filepath.Join(projectRoot, paths.ProjectDirName(), "agent-outputs")
	for flag, suffix := range map[string]string{
		agent.SupervisorStdoutLogFlag: ".stdout.log",
		agent.SupervisorStderrLogFlag: ".stderr.log",
		agent.SupervisorReadyFileFlag: ".ready",
	} {
		path := logPaths[flag]
		if filepath.Dir(path) != outputsDir {
			t.Fatalf("--%s directory = %q, want %q", flag, filepath.Dir(path), outputsDir)
		}
		base := strings.TrimPrefix(filepath.Base(path), ".")
		if !strings.HasPrefix(base, "supervisor-"+role+"-") || !strings.HasSuffix(base, suffix) {
			t.Fatalf("--%s path = %q, want .?supervisor-%s-*%s", flag, path, role, suffix)
		}
	}
}

func TestSpawnAgent_QuotaSignalBlocksSpawnAndAlerts(t *testing.T) {
	projectRoot := t.TempDir()
	lizaDir := filepath.Join(projectRoot, paths.ProjectDirName())
	if err := os.MkdirAll(lizaDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := providersignal.WriteQuotaSignal(projectRoot, "codex", "quota hit"); err != nil {
		t.Fatal(err)
	}

	cmd, err := SpawnAgent(projectRoot, "coder", "codex")
	if err == nil {
		t.Fatal("SpawnAgent error = nil, want quota refusal")
	}
	if cmd != nil {
		t.Fatalf("SpawnAgent command = %#v, want nil", cmd)
	}
	if !strings.Contains(err.Error(), "provider quota exhausted for codex") {
		t.Fatalf("SpawnAgent error = %q, want quota refusal", err)
	}

	alertsPath := filepath.Join(lizaDir, "alerts.log")
	data, readErr := os.ReadFile(alertsPath)
	if readErr != nil {
		t.Fatalf("failed to read alerts log: %v", readErr)
	}
	alerts := string(data)
	if !strings.Contains(alerts, "PROVIDER QUOTA SPAWN BLOCKED") {
		t.Fatalf("alerts log missing spawn-blocked alert:\n%s", alerts)
	}
	if !strings.Contains(alerts, "codex: refused to spawn coder while quota signal is set") {
		t.Fatalf("alerts log missing spawn-blocked details:\n%s", alerts)
	}
	signalFile := filepath.Join(paths.ProjectDirName(), "provider-quota-exhausted-codex")
	if !strings.Contains(alerts, "it lifts automatically then, or delete "+signalFile+" to lift it earlier") {
		t.Fatalf("alerts log missing recovery hint:\n%s", alerts)
	}
	if strings.Contains(alerts, "resume") {
		t.Fatalf("recovery hint still offers resume, which keeps an unexpired signal:\n%s", alerts)
	}
}

// #185: a provider whose sessions crash alike is refused like an exhausted one,
// and the refusal says what was observed instead of naming a quota.
func TestSpawnAgent_SharedCrashBlockRefusesSpawnAndSaysWhy(t *testing.T) {
	projectRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projectRoot, paths.ProjectDirName()), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, agent := range []string{"coder-1", "coder-2", "coder-1"} {
		if _, err := providersignal.RecordSessionCrash(projectRoot, "codex", providersignal.SessionCrash{AgentID: agent, TaskID: "task-of-" + agent, ExitCode: 1, Diagnostic: "denied for margaretdoe", EndedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}

	cmd, err := SpawnAgent(projectRoot, "coder", "codex")

	if err == nil || cmd != nil {
		t.Fatalf("SpawnAgent = %v, %v; want a refusal", cmd, err)
	}
	alerts, readErr := os.ReadFile(paths.New(projectRoot).AlertsLogPath())
	if readErr != nil || !strings.Contains(string(alerts), "PROVIDER SHARED CRASHES SPAWN BLOCKED") {
		t.Fatalf("alerts = %s, %v; want the refused spawn", alerts, readErr)
	}
	for name, text := range map[string]string{"error": err.Error(), "alerts": string(alerts)} {
		if !strings.Contains(text, "3 sessions of coder-1, coder-2") || strings.Contains(text, "margaretdoe") || strings.Contains(strings.ToLower(text), "quota exhausted") {
			t.Errorf("%s = %s\nwant the observation, without provider text or a quota", name, text)
		}
	}
}

func TestSpawnAgent_ExpiredQuotaSignalNoLongerBlocksSpawn(t *testing.T) {
	// GIVEN a quota signal whose recorded expiry has passed, and a
	// provider-unavailable signal that stops the spawn at the next gate
	projectRoot := t.TempDir()
	lizaDir := filepath.Join(projectRoot, paths.ProjectDirName())
	if err := os.MkdirAll(lizaDir, 0755); err != nil {
		t.Fatal(err)
	}
	past := time.Now().UTC().Add(-time.Hour)
	expired := "provider: codex\n" +
		"detected: " + past.Add(-time.Hour).Format(time.RFC3339) + "\n" +
		"message: You've hit your usage limit\n" +
		"resets_at: " + past.Format(time.RFC3339) + "\n" +
		"expires: " + past.Format(time.RFC3339) + "\n"
	if err := os.WriteFile(providersignal.QuotaSignalPath(projectRoot, "codex"), []byte(expired), 0644); err != nil {
		t.Fatal(err)
	}
	if err := providersignal.WriteProviderUnavailableSignal(projectRoot, &providersignal.ProviderUnavailable{Provider: "codex", Message: "session access denied"}); err != nil {
		t.Fatal(err)
	}

	// WHEN auto-repair spawns a coder
	cmd, err := SpawnAgent(projectRoot, "coder", "codex")

	// THEN the quota gate is passed and the provider-unavailable gate refuses
	if cmd != nil {
		t.Fatalf("SpawnAgent command = %#v, want nil", cmd)
	}
	if err == nil || !strings.Contains(err.Error(), "provider unavailable for codex") {
		t.Fatalf("SpawnAgent error = %v, want the provider-unavailable refusal after the quota gate", err)
	}
	data, readErr := os.ReadFile(filepath.Join(lizaDir, "alerts.log"))
	if readErr != nil {
		t.Fatalf("failed to read alerts log: %v", readErr)
	}
	if strings.Contains(string(data), "PROVIDER QUOTA SPAWN BLOCKED") {
		t.Fatalf("expired quota signal still blocked the spawn:\n%s", data)
	}
}

// #114: after a quota block expires, one spawn per provider starts the agent
// that probes recovery; others are refused while that attempt is coordinated.
func TestSpawnAgent_ExpiredQuotaSignalAdmitsOneRecoverySpawn(t *testing.T) {
	// GIVEN an expired quota signal whose recovery attempt another spawn holds
	projectRoot := t.TempDir()
	lizaDir := filepath.Join(projectRoot, paths.ProjectDirName())
	if err := os.MkdirAll(lizaDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeExpiredSpawnQuotaSignal(t, projectRoot, "codex")
	if got, err := providersignal.ReserveQuotaProbe(projectRoot, "codex", "coder"); err != nil || got.Admission != providersignal.QuotaReserved {
		t.Fatalf("ReserveQuotaProbe = %+v, %v; want reserved", got, err)
	}

	// WHEN another role is spawned on the same provider
	cmd, err := SpawnAgent(projectRoot, "code-reviewer", "codex")

	// THEN it is refused, naming the attempt, and the alert says how to lift it
	if cmd != nil {
		t.Fatalf("SpawnAgent command = %#v, want nil", cmd)
	}
	if err == nil || !strings.Contains(err.Error(), "provider quota recovery in progress for codex (reservation by spawn:coder") {
		t.Fatalf("SpawnAgent error = %v, want the recovery-in-progress refusal", err)
	}
	data, readErr := os.ReadFile(filepath.Join(lizaDir, "alerts.log"))
	if readErr != nil {
		t.Fatalf("failed to read alerts log: %v", readErr)
	}
	for _, want := range []string{
		"PROVIDER QUOTA SPAWN BLOCKED",
		"codex: refused to spawn code-reviewer while the quota recovery reservation by spawn:coder",
		"delete " + filepath.Join(paths.ProjectDirName(), "provider-quota-exhausted-codex") + " and " + filepath.Join(paths.ProjectDirName(), "provider-quota-probe-codex") + " to lift the block now",
	} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("alerts log lacks %q:\n%s", want, data)
		}
	}
}

func TestSpawnAgent_FailedRecoverySpawnReleasesItsReservation(t *testing.T) {
	// GIVEN an expired quota signal and a provider-unavailable signal that
	// stops the spawn after the quota gate reserved the recovery attempt
	projectRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projectRoot, paths.ProjectDirName()), 0755); err != nil {
		t.Fatal(err)
	}
	writeExpiredSpawnQuotaSignal(t, projectRoot, "codex")
	if err := providersignal.WriteProviderUnavailableSignal(projectRoot, &providersignal.ProviderUnavailable{Provider: "codex", Message: "session access denied"}); err != nil {
		t.Fatal(err)
	}

	// WHEN the spawn fails
	if _, err := SpawnAgent(projectRoot, "coder", "codex"); err == nil || !strings.Contains(err.Error(), "provider unavailable for codex") {
		t.Fatalf("SpawnAgent error = %v, want the provider-unavailable refusal", err)
	}

	// THEN its reservation is released, so the next spawn may take it
	if _, err := os.Stat(providersignal.QuotaProbePath(projectRoot, "codex")); !os.IsNotExist(err) {
		t.Fatalf("recovery reservation survived the failed spawn: %v", err)
	}
	if got, err := providersignal.ReserveQuotaProbe(projectRoot, "codex", "code-reviewer"); err != nil || got.Admission != providersignal.QuotaReserved {
		t.Fatalf("next reservation = %+v, %v; want reserved", got, err)
	}
}

func writeExpiredSpawnQuotaSignal(t *testing.T, projectRoot, provider string) {
	t.Helper()
	past := time.Now().UTC().Add(-time.Hour)
	expired := "provider: " + provider + "\n" +
		"detected: " + past.Add(-time.Hour).Format(time.RFC3339) + "\n" +
		"message: You've hit your usage limit\n" +
		"resets_at: " + past.Format(time.RFC3339) + "\n" +
		"expires: " + past.Format(time.RFC3339) + "\n"
	if err := os.WriteFile(providersignal.QuotaSignalPath(projectRoot, provider), []byte(expired), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestSpawnAgent_ProviderUnavailableSignalBlocksSpawnAndAlerts(t *testing.T) {
	projectRoot := t.TempDir()
	lizaDir := filepath.Join(projectRoot, paths.ProjectDirName())
	if err := os.MkdirAll(lizaDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := providersignal.WriteProviderUnavailableSignal(projectRoot, &providersignal.ProviderUnavailable{Provider: "codex", Message: "session access denied"}); err != nil {
		t.Fatal(err)
	}

	cmd, err := SpawnAgent(projectRoot, "coder", "codex")
	if err == nil {
		t.Fatal("SpawnAgent error = nil, want provider-unavailable refusal")
	}
	if cmd != nil {
		t.Fatalf("SpawnAgent command = %#v, want nil", cmd)
	}
	if !strings.Contains(err.Error(), "provider unavailable for codex") {
		t.Fatalf("SpawnAgent error = %q, want provider-unavailable refusal", err)
	}

	alertsPath := filepath.Join(lizaDir, "alerts.log")
	data, readErr := os.ReadFile(alertsPath)
	if readErr != nil {
		t.Fatalf("failed to read alerts log: %v", readErr)
	}
	alerts := string(data)
	if !strings.Contains(alerts, "PROVIDER UNAVAILABLE SPAWN BLOCKED") {
		t.Fatalf("alerts log missing spawn-blocked alert:\n%s", alerts)
	}
	if !strings.Contains(alerts, "codex: refused to spawn coder while provider-unavailable signal is set") {
		t.Fatalf("alerts log missing spawn-blocked details:\n%s", alerts)
	}
	if !strings.Contains(alerts, "repair the provider, then delete the flag file or run liza pause then liza resume") {
		t.Fatalf("alerts log missing recovery hint:\n%s", alerts)
	}
}

func TestSpawnAgent_CodexACPRequiresACPXBeforeSpawn(t *testing.T) {
	projectRoot := t.TempDir()
	t.Setenv("PATH", t.TempDir())

	cmd, err := SpawnAgent(projectRoot, "coder", "codex-acp")
	if err == nil {
		t.Fatal("SpawnAgent error = nil, want acpx prerequisite error")
	}
	if cmd != nil {
		t.Fatalf("SpawnAgent command = %#v, want nil", cmd)
	}
	if !strings.Contains(err.Error(), "spawn coder with codex-acp") {
		t.Fatalf("SpawnAgent error = %q, want spawn context", err)
	}
	if !strings.Contains(err.Error(), "npm install -g acpx") {
		t.Fatalf("SpawnAgent error = %q, want install hint", err)
	}
}

// PB-9 (A9 extraction): the spawn gate checks the quota signal, then the
// provider-unavailable signal, then the CLI prerequisites, and a refusal stops
// at the first failing check.
func TestA9SpawnCheckOrder(t *testing.T) {
	setup := func(t *testing.T) (string, string) {
		t.Helper()
		projectRoot := t.TempDir()
		lizaDir := filepath.Join(projectRoot, paths.ProjectDirName())
		if err := os.MkdirAll(lizaDir, 0755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", t.TempDir())
		return projectRoot, filepath.Join(lizaDir, "alerts.log")
	}
	alerts := func(t *testing.T, path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return string(data)
	}

	t.Run("quota before unavailable and prerequisites", func(t *testing.T) {
		projectRoot, alertsPath := setup(t)
		if err := providersignal.WriteQuotaSignal(projectRoot, "codex-acp", "quota hit"); err != nil {
			t.Fatal(err)
		}
		if err := providersignal.WriteProviderUnavailableSignal(projectRoot, &providersignal.ProviderUnavailable{Provider: "codex", Tool: "codex-acp", Message: "session access denied"}); err != nil {
			t.Fatal(err)
		}
		_, err := SpawnAgent(projectRoot, "coder", "codex-acp")
		if err == nil || err.Error() != "provider quota exhausted for codex-acp; refusing to spawn coder" {
			t.Fatalf("SpawnAgent error = %v, want the quota refusal first", err)
		}
		got := alerts(t, alertsPath)
		if !strings.Contains(got, "PROVIDER QUOTA SPAWN BLOCKED") || strings.Contains(got, "PROVIDER UNAVAILABLE SPAWN BLOCKED") {
			t.Fatalf("alerts = %q, want only the quota spawn-blocked alert", got)
		}
	})
	t.Run("unavailable before prerequisites", func(t *testing.T) {
		projectRoot, alertsPath := setup(t)
		if err := providersignal.WriteProviderUnavailableSignal(projectRoot, &providersignal.ProviderUnavailable{Provider: "codex", Tool: "codex-acp", Message: "session access denied"}); err != nil {
			t.Fatal(err)
		}
		_, err := SpawnAgent(projectRoot, "coder", "codex-acp")
		if err == nil || err.Error() != "provider unavailable for codex-acp; refusing to spawn coder" {
			t.Fatalf("SpawnAgent error = %v, want the provider-unavailable refusal before the prerequisite check", err)
		}
		if got := alerts(t, alertsPath); !strings.Contains(got, "PROVIDER UNAVAILABLE SPAWN BLOCKED") {
			t.Fatalf("alerts = %q, want the unavailable spawn-blocked alert", got)
		}
	})
	t.Run("prerequisites last, with no alert", func(t *testing.T) {
		projectRoot, alertsPath := setup(t)
		_, err := SpawnAgent(projectRoot, "coder", "codex-acp")
		if err == nil || !strings.HasPrefix(err.Error(), "spawn coder with codex-acp: codex-acp requires acpx on PATH") {
			t.Fatalf("SpawnAgent error = %v, want the prerequisite refusal", err)
		}
		if got := alerts(t, alertsPath); got != "" {
			t.Fatalf("alerts = %q, want none for a prerequisite refusal", got)
		}
	})
}
