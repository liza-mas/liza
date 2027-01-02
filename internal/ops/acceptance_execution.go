package ops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/referencecontract"
	"github.com/liza-mas/liza/internal/secretmask"
	"github.com/liza-mas/liza/internal/toolresult"
)

const (
	acceptanceOutputLimit         = 1 << 20
	acceptanceFailureExcerptLimit = 8 << 10
	// defaultAcceptanceTimeoutSeconds is the batch budget when a contract's
	// timeout_seconds is zero.
	defaultAcceptanceTimeoutSeconds = 600
	// acceptanceCommandWaitDelay bounds how long a finished command's output
	// pipes are waited on before they are closed.
	acceptanceCommandWaitDelay = 5 * time.Second
	// acceptanceExitUnknown is the exit code of a command that never reported one.
	acceptanceExitUnknown = -1
	// acceptanceMaskedValue replaces a credential in execution text.
	acceptanceMaskedValue = "***"
	// acceptanceSecretEntryName names the pseudo-variable under which known
	// credentials are fed to the shared masker.
	acceptanceSecretEntryName = "SECRET_ACCEPTANCE"
	// acceptanceEnvSuffixURL and acceptanceEnvSuffixDSN mark an inherited variable
	// as a connection string, whose value is a credential to mask.
	acceptanceEnvSuffixURL = "URL"
	acceptanceEnvSuffixDSN = "DSN"
)

var errAcceptanceOutputLimit = errors.New("acceptance execution output limit exceeded")

// executeAcceptanceCommands returns trusted executions only when every command
// passes, and nil results on any error. Callers own immutable input validation.
func executeAcceptanceCommands(taskID, worktree string, commands []string, timeoutSeconds int) ([]models.AcceptanceCommandResult, error) {
	return executeAcceptanceCommandsWith(context.Background(), taskID, worktree, commands, nil, timeoutSeconds, nil, nil)
}

// acceptanceBatchTimeout is the batch budget a contract's timeout_seconds
// grants; zero means the default.
func acceptanceBatchTimeout(timeoutSeconds int) time.Duration {
	if timeoutSeconds == 0 {
		timeoutSeconds = defaultAcceptanceTimeoutSeconds
	}
	return time.Duration(timeoutSeconds) * time.Second
}

// executeAcceptanceCommandsWith runs the canonical commands with the runtime
// inputs grant allows: every reserved name is scrubbed from each command's
// environment and only its authorized variables are overlaid. Masking covers
// the inherited environment, the overlays and the declared secret values, and
// is applied before any result, excerpt or error is built. Cancelling ctx
// kills the running command's process group like the batch timeout does.
// indices[i] is commands[i]'s canonical validation index, which diagnostics
// name; nil means commands is the whole canonical list. Every command inherits
// the admission slots in held, as descriptors and as the claim a nested admit
// reads (ADR-0209).
func executeAcceptanceCommandsWith(ctx context.Context, taskID, worktree string, commands []string, indices []int, timeoutSeconds int, grant *runtimeInputGrant, held *admissionSlots) ([]models.AcceptanceCommandResult, error) {
	environ := held.environment(os.Environ())
	masked := environ
	if grant != nil {
		masked = slices.Clone(environ)
		for _, overlay := range grant.overlays {
			masked = append(masked, overlay...)
		}
	}
	mask := acceptanceExecutionMaskWith(masked, grant.secretValues())
	canonical := func(index int) int {
		if index < len(indices) {
			return indices[index]
		}
		return index
	}
	fail := func(index int, reason string) error {
		return fmt.Errorf("acceptance.execution[%d] for task %s: %s", canonical(index), mask(taskID), mask(reason))
	}
	if timeoutSeconds < 0 || timeoutSeconds > referencecontract.AcceptanceMaxTimeoutSeconds {
		return nil, fail(0, fmt.Sprintf("timeout_seconds must be between 1 and %d", referencecontract.AcceptanceMaxTimeoutSeconds))
	}
	ctx, cancel := context.WithTimeoutCause(ctx, acceptanceBatchTimeout(timeoutSeconds), errAcceptanceBatchTimedOut)
	defer cancel()
	// Only the batch's own deadline is a batch timeout; a cancelled caller
	// reads the same but is not one.
	timedOut := func(index int) error {
		err := fail(index, "command batch timed out")
		if errors.Is(context.Cause(ctx), errAcceptanceBatchTimedOut) {
			return &acceptanceBatchTimeoutError{Index: canonical(index), err: err}
		}
		return err
	}
	results := make([]models.AcceptanceCommandResult, 0, len(commands))
	remaining := acceptanceOutputLimit
	maskedRemaining := acceptanceOutputLimit
	for i, command := range commands {
		if ctx.Err() != nil {
			return nil, timedOut(i)
		}
		output := &acceptanceOutputBuffer{remaining: remaining, cancel: cancel}
		result := models.AcceptanceCommandResult{
			Command:       mask(command),
			CommandSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(command))),
			ExitCode:      acceptanceExitUnknown,
			StartedAt:     time.Now().UTC(),
		}
		cmd, err := shellCommandContext(ctx, command, worktree)
		if err != nil {
			return nil, fail(i, "cannot prepare command: "+err.Error())
		}
		cmd.Stdout, cmd.Stderr = output, output
		cmd.Env = grant.commandEnvironment(environ, command)
		cmd.ExtraFiles = held.files()
		configProcessGroupKill(cmd)
		cmd.WaitDelay = acceptanceCommandWaitDelay
		err = cmd.Run()
		result.FinishedAt = time.Now().UTC()
		if cmd.ProcessState != nil {
			result.ExitCode = cmd.ProcessState.ExitCode()
		}
		if output.overflow {
			// Do not return a truncated prefix that may contain only part of a
			// known secret and therefore evade exact-value masking.
			return nil, fail(i, "combined command output exceeds 1 MiB; produce smaller sanitized output")
		}
		result.Output = mask(output.buffer.String())
		if len(result.Output) > maskedRemaining {
			return nil, fail(i, "masked command output exceeds 1 MiB; produce smaller sanitized output")
		}
		remaining -= output.buffer.Len()
		maskedRemaining -= len(result.Output)
		results = append(results, result)
		if ctx.Err() != nil {
			return nil, timedOut(i)
		}
		if err != nil {
			// Bound only after masking the complete captured output: a raw
			// excerpt could split a credential and evade exact-value redaction.
			reason := fmt.Sprintf("command failed (exit %d): %s", result.ExitCode, err)
			if excerpt := headTailExcerpt(result.Output, acceptanceFailureExcerptLimit); excerpt != "" {
				reason += "\ncommand output (masked):\n" + excerpt
			}
			// Execution errors may contain paths or shell diagnostics; mask them
			// and discard all results from the failed batch.
			return nil, &acceptanceCommandFailure{err: fail(i, reason), output: result.Output, inconclusive: !ordinaryCommandExit(err)}
		}
	}
	return results, nil
}

// acceptanceCommandFailure is a canonical command that exited non-zero. It
// reads as err and carries the command's complete masked output, which the
// caller can keep and reference (issue #214); Error never includes it.
type acceptanceCommandFailure struct {
	err    error
	output string
	// inconclusive: the command gave no ordinary failing exit, so the failure
	// says nothing about the candidate.
	inconclusive bool
}

// ordinaryCommandExit reports whether err is a command that ran and failed by
// its own exit code. 126 and 127 (a tool the shell could not start), a
// signal-style status and an abnormal end are not. The exit code is the only
// evidence: a shell that returns 1 for a missing tool reads as a failing test.
func ordinaryCommandExit(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.Exited() && exit.ExitCode() > 0 && exit.ExitCode() < 126
}

func (e *acceptanceCommandFailure) Error() string { return e.err.Error() }

func (e *acceptanceCommandFailure) Unwrap() error { return e.err }

// acceptanceOutputReference keeps a failed command's masked output in the
// project tool-result store, with no telemetry event, and returns the line
// naming it for the refusal reason. When the output cannot be kept, the line
// says so, so the refusal never claims a copy that does not exist.
func acceptanceOutputReference(projectRoot, output string) string {
	store, err := toolresult.New(projectToolResultsDir(projectRoot), toolresult.Config{}, nil)
	if err == nil {
		var hash string
		if hash, err = store.Persist(output); err == nil {
			return "\nfull masked output: " + brand.Command("tool-result", "read", hash)
		}
	}
	return "\nfull masked output not stored: " + err.Error()
}

// acceptanceBatchTimeoutError is a batch that reached its own budget while
// canonical command Index ran or was next; it matches errAcceptanceBatchTimedOut.
type acceptanceBatchTimeoutError struct {
	Index int
	err   error
}

func (e *acceptanceBatchTimeoutError) Error() string { return e.err.Error() }

func (e *acceptanceBatchTimeoutError) Is(target error) bool {
	return target == errAcceptanceBatchTimedOut
}

// Bound raw bytes before masking: redaction must not let a noisy process evade
// the limit. Cancellation also stops writers that never close their pipes.
type acceptanceOutputBuffer struct {
	mu        sync.Mutex
	buffer    bytes.Buffer
	remaining int
	overflow  bool
	cancel    context.CancelFunc
}

func (w *acceptanceOutputBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(p) <= w.remaining {
		w.remaining -= len(p)
		return w.buffer.Write(p)
	}
	n, _ := w.buffer.Write(p[:w.remaining])
	w.remaining = 0
	w.overflow = true
	w.cancel()
	return n, errAcceptanceOutputLimit
}

var acceptanceDSNPassword = regexp.MustCompile(`(?i)(?:^|[\s;])(?:password|pwd)\s*=\s*(?:'((?:[^'\\]|\\.)*)'|"((?:[^"\\]|\\.)*)"|([^\s;]+))`)
var acceptanceDSNEscape = regexp.MustCompile(`\\(.)`)

// Extend the standard environment masker for URL/DSN variables. Explicit
// passwords also need local replacement because secretmask excludes short values.
func acceptanceExecutionMask(environ []string) func(string) string {
	return acceptanceExecutionMaskWith(environ, nil)
}

// acceptanceExecutionMaskWith also masks a declared set of values regardless
// of the variable names that carry them: brokered runtime-input secrets
// (ADR-0169), with their URL and path escapes.
func acceptanceExecutionMaskWith(environ []string, declared []string) func(string) string {
	masker := secretmask.NewFromEnv(environ)
	var credentials []string
	for _, value := range declared {
		if value != "" {
			credentials = append(credentials, value, url.QueryEscape(value), url.PathEscape(value))
		}
	}
	for _, entry := range environ {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || value == "" {
			continue
		}
		upper := strings.ToUpper(key)
		connection := strings.HasSuffix(upper, acceptanceEnvSuffixURL) || strings.HasSuffix(upper, acceptanceEnvSuffixDSN)
		generation := key == brand.EnvName(agentGenerationEnvSuffix) || key == brand.LegacyEnvName(agentGenerationEnvSuffix)
		if connection || generation || secretmask.IsSecretKey(key) {
			credentials = append(credentials, value)
		}
		if !connection {
			continue
		}
		if parsed, err := url.Parse(value); err == nil && parsed.User != nil {
			if password, present := parsed.User.Password(); present && password != "" {
				credentials = append(credentials, password, url.QueryEscape(password), url.PathEscape(password))
			}
		}
		for _, match := range acceptanceDSNPassword.FindAllStringSubmatch(value, -1) {
			for _, password := range match[1:] {
				if password != "" {
					credentials = append(credentials, password, acceptanceDSNEscape.ReplaceAllString(password, "$1"))
				}
			}
		}
	}
	// Feed known connection values to the shared masker too. The local pass
	// additionally handles short passwords without weakening global defaults.
	entries := make([]string, len(credentials))
	for i, value := range credentials {
		entries[i] = acceptanceSecretEntryName + "=" + value
	}
	masker.AddEntries(entries)
	sort.Slice(credentials, func(i, j int) bool { return len(credentials[i]) > len(credentials[j]) })
	replacements := make([]string, 0, 2*len(credentials))
	for _, credential := range credentials {
		replacements = append(replacements, credential, acceptanceMaskedValue)
	}
	replacer := strings.NewReplacer(replacements...)
	return func(text string) string {
		return replacer.Replace(masker.MaskText(text))
	}
}
