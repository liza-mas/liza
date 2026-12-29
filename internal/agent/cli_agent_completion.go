package agent

import (
	"context"
	"os/exec"

	"github.com/liza-mas/liza/internal/providersignal"
)

func cliRunResult(req LLMAgentRunRequest, exitCode int, output string, usage LLMAgentUsage) LLMAgentRunResult {
	return LLMAgentRunResult{ExitCode: exitCode, Output: output, Usage: usage, WarmUsage: req.WarmSession, SessionID: req.SessionID}
}

// failCLIRun reports a run that never reached a provider outcome: its command
// could not be built or the launch gate refused the start.
func failCLIRun(ctx context.Context, req LLMAgentRunRequest, base LLMAgentEvent, err error) (LLMAgentRunResult, error) {
	emitLLMAgentUsage(ctx, req.EventSink, base, LLMAgentUsage{})
	emitLLMAgentFailed(ctx, req.EventSink, base, err.Error())
	return cliRunResult(req, 0, "", LLMAgentUsage{}), err
}

// completeRun maps the provider's wait outcome to the run result and its
// completed event. Usage is read from the CLI's JSON output stream; a CLI that
// printed none yields the empty usage, still emitted explicitly on every path,
// so the supervisor sink pins unknown provenance instead of inferring zero tokens.
func (d *CLIAgent) completeRun(ctx context.Context, req LLMAgentRunRequest, base LLMAgentEvent, streams *cliRunStreams, waitErr error) (LLMAgentRunResult, error) {
	usage, _ := parseCLIUsage(req.BackendName, streams.stdout.String())
	if usage.Source != "" {
		usage.Model = req.Model
	}
	output := streams.stdout.String() + "\n" + streams.stderr.String()
	if d.masker != nil {
		output = d.masker.MaskText(output)
	}
	emitLLMAgentUsage(ctx, req.EventSink, base, usage)
	// Every run reported as failed below carries the refusal its events show.
	failed := func(exitCode int) LLMAgentRunResult {
		result := cliRunResult(req, exitCode, output, usage)
		if streams.stdoutEvents {
			result.PolicyRefusal = providersignal.DetectPolicyRefusal(streams.stdout.String(), req.BackendName)
		}
		return result
	}
	if waitErr != nil {
		if exitErr, ok := waitErr.(*exec.ExitError); ok {
			exitCode := exitErr.ExitCode()
			emitLLMAgentExited(ctx, req.EventSink, base, exitCode)
			return failed(exitCode), nil
		}
		emitLLMAgentFailed(ctx, req.EventSink, base, waitErr.Error())
		return cliRunResult(req, 0, output, usage), waitErr
	}
	// A CLI may print its quota failure and still exit 0. Report it as a failed
	// session, as the ACPX backend does, so the supervisor's quota path runs.
	if qe := providersignal.DetectQuotaExhaustion(output, req.BackendName); qe != nil {
		emitLLMAgentQuotaExhausted(ctx, req.EventSink, base, qe.Message)
		return failed(1), nil
	}
	// Exit 0 is not proof that the session finished, either.
	if reason := cliAbnormalEnd(req.BackendName, streams.stdout.String()); reason != "" {
		if d.masker != nil && d.masker.MaskText(reason) != reason {
			reason = abnormalEndUnrecognized
		}
		emitLLMAgentAbnormalEnd(ctx, req.EventSink, base, reason)
		result := failed(1)
		result.AbnormalEnd = reason
		return result, nil
	}
	emitLLMAgentExited(ctx, req.EventSink, base, 0)
	return cliRunResult(req, 0, output, usage), nil
}
