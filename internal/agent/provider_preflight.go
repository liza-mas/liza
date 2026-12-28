package agent

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/agentlaunch"
	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/providersignal"
	"github.com/liza-mas/liza/internal/rolemodels"
	"github.com/liza-mas/liza/internal/sessionvalidation"
)

// PreflightCheck names one step of a provider preflight, in the order they run.
type PreflightCheck string

// Preflight checks.
const (
	PreflightEnvironment   PreflightCheck = "environment"
	PreflightExecutable    PreflightCheck = "executable"
	PreflightProviderBlock PreflightCheck = "provider block"
	PreflightSignIn        PreflightCheck = "sign-in"
	PreflightMinimalCall   PreflightCheck = "minimal call"
)

// Preflight codes: the only description of a failure a preflight gives.
const (
	preflightEnvFileUnavailable     = "env_file_unavailable"
	preflightEnvironmentUnavailable = "environment_unavailable"
	preflightExecutableMissing      = "executable_missing"
	preflightProviderUnavailable    = "provider_unavailable"
	preflightQuotaBlocked           = "provider_quota_blocked"
	preflightHeldAfterCrashes       = "provider_held_after_crashes"
	preflightProbeRunning           = "recovery_probe_running"
	preflightSignInRequired         = "sign_in_required"
	preflightCallTimeout            = "call_timeout"
	preflightCallFailed             = "call_failed"
	preflightNoAnswer               = "no_answer"
)

// providerPreflightTimeout bounds the minimal call. A variable so tests can
// shorten it.
var providerPreflightTimeout = 3 * time.Minute

// ProviderPreflightError is why a provider cannot take work on this host. It
// holds fixed names only: the provider's output, environment values and system
// errors are never part of it.
type ProviderPreflightError struct {
	CLI   string
	Check PreflightCheck
	Code  string
	// ExitCode is the provider's, for a call that ended with one.
	ExitCode int
}

func (e *ProviderPreflightError) Error() string {
	detail := e.Code
	if e.ExitCode != 0 {
		detail += ", exit code " + strconv.Itoa(e.ExitCode)
	}
	return fmt.Sprintf("%s failed its preflight at the %s check (%s)", e.CLI, e.Check, detail)
}

// PreflightProvider checks that an agent of role could work on entry's provider
// from this host: its launch environment, its executables, no block on the
// provider, its sign-in, and one minimal call through the same launch path as a
// session. Only an answer the prompt does not hold passes. The provider's
// output is read in memory and dropped: nothing of it is shown or stored.
func PreflightProvider(ctx context.Context, projectRoot, role string, entry rolemodels.Entry) error {
	root, err := filepath.Abs(projectRoot)
	if err != nil {
		return err
	}
	state, err := db.For(paths.New(root).StatePath()).ReadSnapshot()
	if err != nil {
		return fmt.Errorf("read state: %w", err)
	}
	p := &providerPreflight{
		root: root, entry: entry, config: state.Config,
		// No agent registers under number 0, and the generation is this
		// call's own, so it is never taken for a session of the pool.
		agentID:    role + "-0",
		generation: newSupervisorRunID(),
		outputsDir: paths.New(root).AgentOutputsDir(),
	}
	for _, check := range []func() error{p.checkEnvironment, p.checkExecutables, p.checkProviderBlock} {
		if err := check(); err != nil {
			return err
		}
	}
	return p.call(ctx)
}

type providerPreflight struct {
	root        string
	entry       rolemodels.Entry
	config      models.Config
	agentID     string
	generation  string
	plan        agentlaunch.LaunchPlan
	environment []string
	// outputsDir is the agents' own: with it the call uses the arguments of a
	// logged run, as an agent does. The call is quiet, so nothing is kept there.
	outputsDir string
}

func (p *providerPreflight) fail(check PreflightCheck, code string) error {
	return &ProviderPreflightError{CLI: p.entry.CLI, Check: check, Code: code}
}

func (p *providerPreflight) checkEnvironment() error {
	plan, err := agentlaunch.ResolveLaunchPlan(agentlaunch.LaunchPlanRequest{
		ToolName: p.entry.CLI, Model: p.entry.Model, ProjectRoot: p.root,
		AgentID: p.agentID, OutputsDir: p.outputsDir, RuntimeConfig: p.config,
	})
	if err != nil {
		return p.fail(PreflightEnvironment, preflightEnvironmentUnavailable)
	}
	p.plan = plan
	p.environment, err = resolveLaunchEnvironment(plan, p.root, p.agentID, p.generation, nil)
	var failure *sessionvalidation.Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &failure) && failure.Code == sessionvalidation.CodeEnvFileUnavailable:
		return p.fail(PreflightEnvironment, preflightEnvFileUnavailable)
	default:
		return p.fail(PreflightEnvironment, preflightEnvironmentUnavailable)
	}
}

// checkExecutables looks up what the launch runs, in the launch's own PATH.
func (p *providerPreflight) checkExecutables() error {
	launch := p.plan.Executable
	if p.plan.RequiresCodexWrapper {
		// The wrapper runs codex, or npm for a pinned package version.
		launch = "codex"
		if resolveCodexLaunchConfig(p.config, p.environment).PackageVersion != "" {
			launch = "npm"
		}
	}
	required := agentlaunch.AgentToolRegistry(p.config)[p.entry.CLI].RequiredExecutables
	for _, executable := range append([]string{launch}, required...) {
		if _, err := sessionvalidation.LookPath(executable, p.root, p.environment); err != nil {
			return p.fail(PreflightExecutable, preflightExecutableMissing)
		}
	}
	return nil
}

func (p *providerPreflight) checkProviderBlock() error {
	if providersignal.CheckProviderUnavailableSignal(p.root, p.entry.CLI, providerKeysOfConfig(p.config)) {
		return p.fail(PreflightProviderBlock, preflightProviderUnavailable)
	}
	return nil
}

// admit takes the quota lifecycle's admission for the call, as a session start
// does: the call then is the provider's recovery probe when one is due.
func (p *providerPreflight) admit() error {
	admission, err := providersignal.AdmitQuotaStart(p.root, p.entry.CLI, p.agentID)
	if err != nil {
		return fmt.Errorf("quota recovery admission: %w", err)
	}
	if admission.Admission != providersignal.QuotaRefused {
		return nil
	}
	if admission.AttemptHolder != "" {
		return p.fail(PreflightProviderBlock, preflightProbeRunning)
	}
	if _, shared := providersignal.SharedCrashBlock(p.root, p.entry.CLI); shared {
		return p.fail(PreflightProviderBlock, preflightHeldAfterCrashes)
	}
	return p.fail(PreflightProviderBlock, preflightQuotaBlocked)
}

// call makes the minimal call. Asking for two numbers joined in the other order
// proves an answer: a tool that echoes its prompt, prints a login screen or
// prints nothing never outputs them so.
func (p *providerPreflight) call(ctx context.Context) error {
	first, second := preflightNumber(), preflightNumber()
	for second == first {
		// Equal numbers would read the same in either order.
		second = preflightNumber()
	}
	prompt := fmt.Sprintf("This is a connectivity check, not a work session: read no file and use no tool. Reply only with the two numbers below joined together without a space, the second one first.\n\n%s %s\n", first, second)

	callCtx, cancel := context.WithTimeout(ctx, providerPreflightTimeout)
	defer cancel()
	var admissionErr error
	started := false
	result, runErr := NewLLMAgentForCLIWithConfig(p.entry.CLI, p.outputsDir, p.config).Run(callCtx, LLMAgentRunRequest{
		BackendName: p.entry.CLI, AgentID: p.agentID, Generation: p.generation,
		Model: p.entry.Model, Prompt: prompt, ProjectRoot: p.root,
		RuntimeConfig: p.config, Environment: p.environment,
		SessionScope: "preflight", Quiet: true,
		LaunchGate: func(_ context.Context, start func() error) error {
			if admissionErr = p.admit(); admissionErr != nil {
				return admissionErr
			}
			started = true
			return start()
		},
	})
	if admissionErr != nil {
		return admissionErr
	}
	answered := runErr == nil && result.ExitCode == 0 && result.AbnormalEnd == "" && strings.Contains(result.Output, second+first)
	p.settle(started, answered)
	switch {
	case answered:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case callCtx.Err() != nil:
		return p.fail(PreflightMinimalCall, preflightCallTimeout)
	}
	return p.classify(result, runErr)
}

// settle ends the recovery probe the call may have been.
func (p *providerPreflight) settle(started, answered bool) {
	outcome := providersignal.QuotaProbeAbandoned
	if answered {
		outcome = providersignal.QuotaProbeRecovered
	} else if started {
		outcome = providersignal.QuotaProbeInconclusive
	}
	if err := providersignal.ResolveQuotaProbe(p.root, p.entry.CLI, p.agentID, outcome); err != nil {
		GetLogger().Warn("Failed to settle the recovery probe of a provider preflight", "error", err, "provider", p.entry.CLI)
	}
}

// classify names why a call without an answer failed, from output that goes no
// further than this function.
func (p *providerPreflight) classify(result LLMAgentRunResult, runErr error) error {
	output := result.Output
	if runErr != nil {
		output += "\n" + runErr.Error()
	}
	switch {
	case asksForSignIn(output):
		return p.fail(PreflightSignIn, preflightSignInRequired)
	case providersignal.DetectQuotaExhaustion(output, p.entry.CLI) != nil:
		return p.fail(PreflightMinimalCall, preflightQuotaBlocked)
	case providersignal.DetectProviderUnavailable(output, p.entry.CLI) != nil:
		return p.fail(PreflightMinimalCall, preflightProviderUnavailable)
	case runErr != nil || result.ExitCode != 0:
		return &ProviderPreflightError{CLI: p.entry.CLI, Check: PreflightMinimalCall, Code: preflightCallFailed, ExitCode: result.ExitCode}
	default:
		return p.fail(PreflightMinimalCall, preflightNoAnswer)
	}
}

// signInPhrases are what the supported CLIs print when nobody is signed in.
// They are read only once the call failed, so a miss or a false match changes
// the name of a refusal, never whether there is one.
var signInPhrases = []string{
	"/login", "please log in", "not logged in", "login required", "codex login",
	"please sign in", "not signed in", "failed to authenticate", "authentication required",
	"not authenticated", "oauth session expired", "invalid api key", "401 unauthorized",
}

// asksForSignIn reads the provider's own diagnostics only: the transcript of a
// logged run also lists commands and quotes text.
func asksForSignIn(output string) bool {
	output = strings.ToLower(strings.Join(providersignal.DiagnosticLines(output), "\n"))
	for _, phrase := range signInPhrases {
		if strings.Contains(output, phrase) {
			return true
		}
	}
	return false
}

func preflightNumber() string {
	return strconv.Itoa(10000 + rand.IntN(90000))
}
