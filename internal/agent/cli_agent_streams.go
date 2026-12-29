package agent

import (
	"context"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

type llmAgentEventWriter struct {
	ctx    context.Context
	sink   LLMAgentEventSink
	base   LLMAgentEvent
	stream string
	ready  <-chan struct{}
}

func (w llmAgentEventWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	// Start activates exec's copy goroutines before its caller can emit Started.
	// Keep output events behind that successful start observation.
	if w.ready != nil {
		<-w.ready
	}
	event := w.base
	event.Kind = LLMAgentEventOutputChunk
	event.Message = string(p)
	event.Payload = map[string]any{
		llmAgentPayloadStream: w.stream,
		llmAgentPayloadBytes:  len(p),
	}
	emitLLMAgentEvent(w.ctx, w.sink, event)
	return len(p), nil
}

// cliRunStreams holds the output sinks of one CLI run.
type cliRunStreams struct {
	stdout, stderr       strings.Builder
	stdoutLog, stderrLog *streamingOutputFile
	// stdoutEvents: the command was asked for JSON events, so what the session
	// quotes is inside an event and never a line of its own.
	stdoutEvents bool
	// ready releases output events once the run's Started event was emitted.
	ready chan struct{}
}

// attachRunStreams wires the provider's stdout and stderr to the console (unless
// the request is quiet), the returned-output buffers, the persisted logs (when
// outputs are kept and the request is not quiet), the event sink and the progress watchdog.
func (d *CLIAgent) attachRunStreams(ctx context.Context, cmd *exec.Cmd, req LLMAgentRunRequest, base LLMAgentEvent) *cliRunStreams {
	s := &cliRunStreams{ready: make(chan struct{}), stdoutEvents: printsEvents(req.BackendName, cmd.Args)}
	events := func(stream string) io.Writer {
		return llmAgentEventWriter{ctx: ctx, sink: req.EventSink, base: base, stream: stream, ready: s.ready}
	}
	stdout := []io.Writer{&s.stdout}
	stderr := []io.Writer{&s.stderr}
	if !req.Quiet {
		stdout = append([]io.Writer{os.Stdout}, stdout...)
		stderr = append([]io.Writer{os.Stderr}, stderr...)
	}
	var progress []io.Writer
	if mark := executionProgressCallback(ctx); mark != nil {
		progress = []io.Writer{progressWriter{mark: mark}}
	}
	if d.outputsDir != "" && !req.Quiet {
		s.stdoutLog, s.stderrLog = newAgentOutputLogs(d.outputsDir, req.AgentID, d.masker)
		stdout = append(stdout, s.stdoutLog, events(llmAgentStreamStdout))
		stderr = append(stderr, s.stderrLog, events(llmAgentStreamStderr))
		stdout, stderr = append(stdout, progress...), append(stderr, progress...)
	} else {
		stdout, stderr = append(stdout, progress...), append(stderr, progress...)
		stdout = append(stdout, events(llmAgentStreamStdout))
		stderr = append(stderr, events(llmAgentStreamStderr))
	}
	cmd.Stdout = io.MultiWriter(stdout...)
	cmd.Stderr = io.MultiWriter(stderr...)
	return s
}

// printsEvents reports whether a started command prints its provider's JSON
// events on stdout. It reads the command, not whether output is logged: a tool
// override can log plain text. Only backends whose events are classified count.
func printsEvents(backend string, args []string) bool {
	switch backend {
	case codexBackend:
		return slices.Contains(args, "--json")
	case claudeBackend:
		return slices.Contains(args, "stream-json")
	}
	return false
}

// newAgentOutputLogs opens the timestamped stdout and stderr logs of one run.
func newAgentOutputLogs(dir, agentID string, masker *SecretMasker) (stdoutLog, stderrLog *streamingOutputFile) {
	timestamp := time.Now().UTC().Format(agentOutputLogTimestampLayout)
	return newStreamingOutputFile(dir, agentID, agentOutputLogStdoutExt, timestamp, masker),
		newStreamingOutputFile(dir, agentID, agentOutputLogStderrExt, timestamp, masker)
}

func closeAgentOutputLogs(stdoutLog, stderrLog *streamingOutputFile, agentID string) {
	if stdoutLog != nil {
		if closeErr := stdoutLog.Close(); closeErr != nil {
			GetLogger().Warn("Failed to stream agent stdout", "error", closeErr, "agent_id", agentID, "ext", "txt")
		}
	}
	if stderrLog != nil {
		if closeErr := stderrLog.Close(); closeErr != nil {
			GetLogger().Warn("Failed to stream agent stderr", "error", closeErr, "agent_id", agentID, "ext", "err")
		}
	}
}
