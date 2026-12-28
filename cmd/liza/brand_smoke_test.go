package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"

	bashpolicycli "github.com/liza-mas/liza/internal/bash-policy-cli"
	"github.com/liza-mas/liza/internal/commands"
	"github.com/liza-mas/liza/internal/testhelpers"
)

var nonDefaultBrandBuild struct {
	sync.Once
	binary  string
	tempDir string
	output  []byte
	err     error
}

func TestMain(m *testing.M) {
	// In-process init must not depend on whether this host has pre-commit or
	// the agent CLIs a test names.
	restorePreCommit := commands.SetInitPreCommitLookPathForTest(func(name string) (string, error) { return "/stub/" + name, nil })
	restoreCLI := commands.SetInitCLILookPathForTest(func(name, _ string, _ []string) (string, error) { return "/stub/" + name, nil })
	// Developer shells set the index env gates and CI does not: with them on,
	// every worktree removal here launches the host's real semble binary.
	// Tests that exercise index activation opt in with t.Setenv.
	testhelpers.DisableIndexEnvGates()
	// The same holds for the opt-in bash-policy gate: with it on, init runs the
	// host's bash-policy, whose prompts fail on test stdin, and init reports a
	// degraded outcome. Tests that exercise bash-policy opt in with t.Setenv.
	_ = os.Setenv(bashpolicycli.EnvEnableBashPolicy, "")
	code := m.Run()
	restoreCLI()
	restorePreCommit()
	if nonDefaultBrandBuild.tempDir != "" {
		if err := os.RemoveAll(nonDefaultBrandBuild.tempDir); err != nil {
			fmt.Fprintf(os.Stderr, "remove non-default-brand test binary: %v\n", err)
			code = 1
		}
	}
	os.Exit(code)
}

func TestNonDefaultBrandBuildSmoke(t *testing.T) {
	t.Parallel()
	bin := buildNonDefaultBrandBinary(t)

	version := runBrandSmokeCommand(t, bin, "version")
	assertContains(t, version, "acme-agent version v9.9.9-smoke")

	rootHelp := runBrandSmokeCommand(t, bin, "--help")
	assertContains(t, rootHelp, "Acme Agent is a multi-agent task execution system")
	assertContains(t, rootHelp, "acme-agent [command]")

	initHelp := runBrandSmokeCommand(t, bin, "init", "--help")
	assertContains(t, initHelp, "~/.acme-agent/CORE.md")
	assertContains(t, initHelp, "Acme Agent contract")

	agentHelp := runBrandSmokeCommand(t, bin, "agent", "--help")
	assertContains(t, agentHelp, "ACME_AGENT_AGENT_ID")
	configHelp := runBrandSmokeCommand(t, bin, "config", "--help")
	assertContains(t, configHelp, "acme-agent get config.post_worktree_cmd")
	configGetHelp := runBrandSmokeCommand(t, bin, "config", "get", "--help")
	assertContains(t, configGetHelp, "acme-agent get config.post_worktree_cmd")
	configSetHelp := runBrandSmokeCommand(t, bin, "config", "set", "--help")
	assertContains(t, configSetHelp, "acme-agent config get config.post_worktree_cmd")
	assertContains(t, configSetHelp, "--replace")

	for label, output := range map[string]string{
		"version":         version,
		"root help":       rootHelp,
		"init help":       initHelp,
		"agent help":      agentHelp,
		"config help":     configHelp,
		"config get help": configGetHelp,
		"config set help": configSetHelp,
	} {
		assertNoDefaultBrandLeaks(t, label, output)
	}
}

func TestNonDefaultBrandRepairAgentPoolHelpDescribesClaimEligibleReviewerCapacity(t *testing.T) {
	bin := buildNonDefaultBrandBinary(t)
	help := runBrandSmokeCommand(t, bin, "repair-agent-pool", "--help")

	for _, required := range []string{
		"reviewer work",
		"existing claim filters",
		"prior-approval",
		"provider-diversity",
	} {
		assertContains(t, help, required)
	}
	assertNoDefaultBrandLeaks(t, "repair-agent-pool help", help)
}

func TestNonDefaultBrandRuntimeInputHelp(t *testing.T) {
	bin := buildNonDefaultBrandBinary(t)
	provision := runBrandSmokeCommand(t, bin, "provision", "--help")
	assertContains(t, provision, "acme-agent unblock-task <task-id>")
	runLive := runBrandSmokeCommand(t, bin, "run-live", "--help")
	assertContains(t, runLive, "acme-agent provision --record")
	configSet := runBrandSmokeCommand(t, bin, "config", "set", "--help")
	assertContains(t, configSet, "config.runtime_input_registry")
	for label, output := range map[string]string{"provision help": provision, "run-live help": runLive, "config set help": configSet} {
		assertNoDefaultBrandLeaks(t, label, output)
	}
}

func TestNonDefaultBrandPauseHelp(t *testing.T) {
	bin := buildNonDefaultBrandBinary(t)
	help := runBrandSmokeCommand(t, bin, "pause", "--help")
	assertContains(t, help, "starts a provider turn")
	assertContains(t, help, "acme-agent resume")
	assertNoDefaultBrandLeaks(t, "pause help", help)
}

func TestNonDefaultBrandRepairArchRefHelp(t *testing.T) {
	bin := buildNonDefaultBrandBinary(t)
	help := runBrandSmokeCommand(t, bin, "repair-arch-ref", "--help")
	assertContains(t, help, "acme-agent repair-arch-ref <task-id>")
	assertContains(t, help, "Identified agent sessions cannot use this command")
	assertNoDefaultBrandLeaks(t, "repair-arch-ref help", help)
}

func TestNonDefaultBrandIntegrationBudgetHelp(t *testing.T) {
	bin := buildNonDefaultBrandBinary(t)
	help := runBrandSmokeCommand(t, bin, "integration-budget", "set", "--help")
	assertContains(t, help, "acme-agent integration-budget set repair-rounds 3")
	assertContains(t, help, "Identified agent sessions cannot use this command")
	assertNoDefaultBrandLeaks(t, "integration-budget set help", help)
}

func TestNonDefaultBrandDeferProviderDependencyHelp(t *testing.T) {
	bin := buildNonDefaultBrandBinary(t)
	help := runBrandSmokeCommand(t, bin, "defer-provider-dependency", "--help")
	assertContains(t, help, "acme-agent defer-provider-dependency <task-id>")
	assertContains(t, help, "Identified agent sessions cannot use this command")
	assertNoDefaultBrandLeaks(t, "defer-provider-dependency help", help)
}

func TestNonDefaultBrandReleaseBlockedChainHelp(t *testing.T) {
	bin := buildNonDefaultBrandBinary(t)
	help := runBrandSmokeCommand(t, bin, "release-blocked-chain", "--help")
	assertContains(t, help, "acme-agent release-blocked-chain <task-id>")
	assertContains(t, help, "Identified agent sessions cannot use this command")
	assertNoDefaultBrandLeaks(t, "release-blocked-chain help", help)
}

func TestNonDefaultBrandAdmissionLimitHelp(t *testing.T) {
	bin := buildNonDefaultBrandBinary(t)
	help := runBrandSmokeCommand(t, bin, "admission-limit", "--help")
	assertContains(t, help, "acme-agent get config.admission_limits")
	assertNoDefaultBrandLeaks(t, "admission-limit help", help)
	help = runBrandSmokeCommand(t, bin, "admission-limit", "set", "--help")
	assertContains(t, help, "acme-agent admission-limit set db-suite")
	assertNoDefaultBrandLeaks(t, "admission-limit set help", help)
	help = runBrandSmokeCommand(t, bin, "switch-provider", "--help")
	assertContains(t, help, "acme-agent switch-provider reviewer --cli codex")
	assertNoDefaultBrandLeaks(t, "switch-provider help", help)
}

func TestNonDefaultBrandAdmitHelp(t *testing.T) {
	bin := buildNonDefaultBrandBinary(t)
	help := runBrandSmokeCommand(t, bin, "admit", "--help")
	assertContains(t, help, "acme-agent admit -- acme-agent run-live --task <id> -- <command>")
	assertContains(t, help, "Inside a command that already holds the class")
	assertNoDefaultBrandLeaks(t, "admit help", help)
}

func TestNonDefaultBrandRefreshProjectHelp(t *testing.T) {
	bin := buildNonDefaultBrandBinary(t)
	help := runBrandSmokeCommand(t, bin, "refresh-project", "--help")
	assertContains(t, help, "registers the Acme Agent gate hook")
	assertContains(t, help, ".github/hooks/acme-agent.json")
	assertNoDefaultBrandLeaks(t, "refresh-project help", help)
}

func TestNonDefaultBrandReserveProviderHelp(t *testing.T) {
	bin := buildNonDefaultBrandBinary(t)
	help := runBrandSmokeCommand(t, bin, "reserve-provider", "--help")
	assertContains(t, help, "acme-agent reserve-provider <task-id> <provider-task-id>")
	assertContains(t, help, "acme-agent reserve-provider vb-cp-0 corr")
	assertNoDefaultBrandLeaks(t, "reserve-provider help", help)
}

func buildNonDefaultBrandBinary(t *testing.T) string {
	t.Helper()

	nonDefaultBrandBuild.Do(func() {
		nonDefaultBrandBuild.tempDir, nonDefaultBrandBuild.err = os.MkdirTemp("", "liza-brand-smoke-")
		if nonDefaultBrandBuild.err != nil {
			return
		}
		binName := "acme-agent"
		if runtime.GOOS == "windows" {
			binName = "acme-agent.exe"
		}
		nonDefaultBrandBuild.binary = filepath.Join(nonDefaultBrandBuild.tempDir, binName)
		ldflags := strings.Join([]string{
			"-X github.com/liza-mas/liza/internal/brand.NameLower=acme-agent",
			"-X github.com/liza-mas/liza/internal/brand.NameUpper=ACME_AGENT",
			"-X 'github.com/liza-mas/liza/internal/brand.NameTitle=Acme Agent'",
			"-X github.com/liza-mas/liza/internal/brand.Repo=acme/agent",
			"-X github.com/liza-mas/liza/internal/brand.BinaryName=acme-agent",
			"-X github.com/liza-mas/liza/internal/brand.GlobalDirName=.acme-agent",
			"-X github.com/liza-mas/liza/internal/brand.ProjectDirName=.acme-agent",
			"-X github.com/liza-mas/liza/internal/brand.EnvPrefix=ACME_AGENT",
			"-X github.com/liza-mas/liza/internal/brand.ArchivePrefix=acme-release",
			"-X github.com/liza-mas/liza/internal/brand.ReleaseRepo=acme/agent",
			"-X github.com/liza-mas/liza/internal/brand.ReleaseBaseURL=https://github.com/acme/agent/releases/download",
			"-X github.com/liza-mas/liza/internal/brand.ChecksumBaseURL=https://github.com/acme/agent/releases/download",
			"-X main.Version=v9.9.9-smoke",
		}, " ")

		build := exec.Command("go", "build", "-o", nonDefaultBrandBuild.binary, "-ldflags", ldflags, ".")
		build.Env = append(os.Environ(), "CGO_ENABLED=0")
		nonDefaultBrandBuild.output, nonDefaultBrandBuild.err = build.CombinedOutput()
	})
	if nonDefaultBrandBuild.err != nil {
		t.Fatalf("go build failed: %v\n%s", nonDefaultBrandBuild.err, nonDefaultBrandBuild.output)
	}
	return nonDefaultBrandBuild.binary
}

func runBrandSmokeCommand(t *testing.T, bin string, args ...string) string {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), "ACME_AGENT_SKIP_AUTO_UPDATE=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s failed: %v\n%s", bin, strings.Join(args, " "), err, out)
	}
	return string(out)
}

func assertContains(t *testing.T, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Fatalf("output missing %q:\n%s", want, got)
	}
}

var defaultBrandLeakRE = regexp.MustCompile(`(?i)(^|[^A-Za-z])liza($|[^A-Za-z0-9])|liza-mas/liza`)

func assertNoDefaultBrandLeaks(t *testing.T, label, got string) {
	t.Helper()
	if match := defaultBrandLeakRE.FindString(got); match != "" {
		t.Fatalf("%s output leaked default brand token %q:\n%s", label, match, got)
	}
}
