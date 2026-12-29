package agent

import (
	"context"
	"fmt"
	"time"

	"github.com/liza-mas/liza/internal/models"
)

type LLMAgentEventKind string

const (
	LLMAgentEventStarted     LLMAgentEventKind = "started"
	LLMAgentEventOutputChunk LLMAgentEventKind = "output_chunk"
	LLMAgentEventMessage     LLMAgentEventKind = "agent_message_chunk"
	LLMAgentEventThought     LLMAgentEventKind = "agent_thought_chunk"
	LLMAgentEventTrajectory  LLMAgentEventKind = "trajectory"
	LLMAgentEventToolCall    LLMAgentEventKind = "tool_call"
	LLMAgentEventToolUpdate  LLMAgentEventKind = "tool_call_update"
	LLMAgentEventUsage       LLMAgentEventKind = "usage"
	LLMAgentEventCompleted   LLMAgentEventKind = "completed"
)

// LLMAgentEvent is the provider-neutral observability surface for an agent run.
//
// CLIAgent emits process lifecycle and output chunks. A future ACPAgent can emit
// richer ACP trajectory, delta, and tool-call events through the same sink.
type LLMAgentEvent struct {
	Time        time.Time
	Kind        LLMAgentEventKind
	BackendName string
	AgentID     string
	TaskID      string
	SessionID   string
	Message     string
	Payload     map[string]any
}

// LLMAgentEventSink implementations must return promptly: blocking event delivery
// also blocks provider output draining and may stall the child process.
type LLMAgentEventSink interface {
	RecordLLMAgentEvent(ctx context.Context, event LLMAgentEvent)
}

type LLMAgentEventFunc func(ctx context.Context, event LLMAgentEvent)

func (f LLMAgentEventFunc) RecordLLMAgentEvent(ctx context.Context, event LLMAgentEvent) {
	f(ctx, event)
}

// LLMAgentLaunchGate linearizes one provider start against same-ID agent
// registration. Built-in agents call it around setup/start only; compatibility
// adapters without a start boundary hold it for their complete blocking call.
type LLMAgentLaunchGate func(ctx context.Context, start func() error) error

func (g LLMAgentLaunchGate) launch(ctx context.Context, start func() error) error {
	if g == nil {
		return fmt.Errorf("provider launch gate is required")
	}
	return g(ctx, start)
}

var immediateLaunchGate LLMAgentLaunchGate = func(_ context.Context, start func() error) error {
	return start()
}

// LLMAgentRunRequest contains parameters for running one LLM agent turn.
type LLMAgentRunRequest struct {
	BackendName    string
	AgentID        string
	Generation     string
	TaskID         string
	SessionID      string
	WarmSession    bool
	ProfileName    string
	ProfileVars    map[string]string
	Model          string
	Prompt         string
	PromptFile     string
	ProjectRoot    string
	AdditionalDirs []string
	RuntimeConfig  models.Config
	EventSink      LLMAgentEventSink
	LaunchGate     LLMAgentLaunchGate
	// Environment is the frozen launch snapshot also used by task preflight.
	// Nil lets direct adapter callers resolve their environment once.
	Environment  []string
	SessionScope string
	// Quiet keeps the provider's output off this process's own stdout and
	// stderr and out of the persisted output logs. It is still returned in the
	// result, and the provider is still invoked as for a logged run.
	Quiet bool
}

// LLMAgentRunResult contains the result of an LLM agent execution.
type LLMAgentRunResult struct {
	ExitCode int
	Output   string
	Usage    LLMAgentUsage
	// WarmUsage indicates whether this run reused warm session state.
	WarmUsage bool
	// SessionID is the active session for this run.
	SessionID string
	// AbnormalEnd is why a provider process that exited 0 says its session did
	// not finish. Such a run is reported with a non-zero ExitCode.
	AbnormalEnd string
	// PolicyRefusal is our wording for the provider's refusal of the content
	// under its usage policy. Only the backend sets it, on a failed run and from
	// the provider's own events: Output no longer tells them from quoted text.
	PolicyRefusal string
}

// LLMAgentUsage tracks provider token consumption for a single run.
// InputTokens is always fresh input: cache reads and writes are never in it.
type LLMAgentUsage struct {
	InputTokens       int
	OutputTokens      int
	CachedReadTokens  int
	CachedWriteTokens int
	// CachedWrite1hTokens is the part of CachedWriteTokens written with the 1h
	// TTL, which is priced above the 5m rate.
	CachedWrite1hTokens int
	// ReasoningTokens is informational: Claude and Codex count it inside OutputTokens.
	ReasoningTokens int
	// CostUSD is the provider's own price of the run, meaningful only when CostReported.
	CostUSD      float64
	CostReported bool
	// Model is the requested model; Models holds what each billed model consumed.
	Model             string
	Models            []LLMAgentModelUsage
	ProviderSessionID string
	// Source names the carrier the counts were read from (stream_result, acpx).
	Source            string
	WebSearchRequests int
	WebFetchRequests  int
	APIDurationMs     int64
	TTFTMs            int64
	APICalls          int
	ServiceTier       string
}

// LLMAgentModelUsage is one billed model's share of a run.
type LLMAgentModelUsage struct {
	Model               string
	InputTokens         int
	OutputTokens        int
	CachedReadTokens    int
	CachedWriteTokens   int
	CachedWrite1hTokens int
	ReasoningTokens     int
	CostUSD             float64
	CostReported        bool
	// CostBasis is how the provider priced CostUSD; Claude's "list" is list price,
	// not what a subscription bills.
	CostBasis string
}

// LLMAgentInteractiveRequest contains parameters for interactive mode.
type LLMAgentInteractiveRequest struct {
	BackendName    string
	AgentID        string
	Generation     string
	TaskID         string
	SessionID      string
	ProfileName    string
	ProfileVars    map[string]string
	Model          string
	ProjectRoot    string
	AdditionalDirs []string
	RuntimeConfig  models.Config
	EventSink      LLMAgentEventSink
	LaunchGate     LLMAgentLaunchGate
	Environment    []string
	SessionScope   string
}

// LLMAgent is the semantic boundary for something that can run an LLM agent turn.
//
// The OSS implementation is CLIAgent. Omni can provide an ACPAgent in its fork
// without changing supervisor execution semantics.
type LLMAgent interface {
	Run(ctx context.Context, req LLMAgentRunRequest) (LLMAgentRunResult, error)
	RunInteractive(ctx context.Context, req LLMAgentInteractiveRequest) (exitCode int, err error)
}

// CLIExecutionResult is the legacy result struct name.
//
// Deprecated: use LLMAgentRunResult.
type CLIExecutionResult = LLMAgentRunResult

// CLIExecutor is the legacy CLI executor interface.
//
// Deprecated: implement LLMAgent directly.
type CLIExecutor interface {
	Execute(ctx context.Context, cliName string, agentID string, prompt string, projectRoot string, additionalDirs []string, runtimeConfig models.Config) (CLIExecutionResult, error)
	ExecuteInteractive(ctx context.Context, cliName string, agentID string, projectRoot string, additionalDirs []string) (exitCode int, err error)
}

type legacyCLIExecutorAdapter struct {
	executor CLIExecutor
}

func (a legacyCLIExecutorAdapter) Run(ctx context.Context, req LLMAgentRunRequest) (LLMAgentRunResult, error) {
	var result LLMAgentRunResult
	err := req.LaunchGate.launch(ctx, func() error {
		var err error
		result, err = a.executor.Execute(ctx, req.BackendName, req.AgentID, req.Prompt, req.ProjectRoot, req.AdditionalDirs, req.RuntimeConfig)
		return err
	})
	return result, err
}

func (a legacyCLIExecutorAdapter) RunInteractive(ctx context.Context, req LLMAgentInteractiveRequest) (int, error) {
	var exitCode int
	err := req.LaunchGate.launch(ctx, func() error {
		var err error
		exitCode, err = a.executor.ExecuteInteractive(ctx, req.BackendName, req.AgentID, req.ProjectRoot, req.AdditionalDirs)
		return err
	})
	return exitCode, err
}

func resolveLLMAgent(config SupervisorConfig) (LLMAgent, error) {
	if config.LLMAgent != nil {
		return config.LLMAgent, nil
	}
	if config.Executor != nil {
		return legacyCLIExecutorAdapter{executor: config.Executor}, nil
	}
	return nil, fmt.Errorf("no LLM agent configured")
}

func emitLLMAgentEvent(ctx context.Context, sink LLMAgentEventSink, event LLMAgentEvent) {
	if sink == nil {
		return
	}
	if event.Time.IsZero() {
		event.Time = time.Now().UTC()
	}
	sink.RecordLLMAgentEvent(ctx, event)
}

// Payload keys and mode values of the backend events. The supervisor's event
// sink reads the usage and exit_code entries.
const (
	llmAgentPayloadMode      = "mode"
	llmAgentPayloadACPXAgent = "acpx_agent"
	llmAgentPayloadUsage     = "usage"
	llmAgentPayloadExitCode  = "exit_code"
	llmAgentPayloadQuota     = "quota"
	llmAgentPayloadError     = "error"
	llmAgentPayloadStream    = "stream"
	llmAgentPayloadBytes     = "bytes"

	llmAgentModeRun         = "run"
	llmAgentModeACPX        = "acpx"
	llmAgentModeInteractive = "interactive"
)

// Stream names of output events and the layout and extensions of the persisted
// per-run output logs.
const (
	llmAgentStreamStdout = "stdout"
	llmAgentStreamStderr = "stderr"

	agentOutputLogTimestampLayout = "20060102-150405"
	agentOutputLogStdoutExt       = "txt"
	agentOutputLogStderrExt       = "err"
)

// emitLLMAgentUsage publishes one run's provider usage. Every backend emits it
// on each exit path after the provider could have run, so the supervisor sink
// can tell "no usage reported" (the empty value) from a missing event.
func emitLLMAgentUsage(ctx context.Context, sink LLMAgentEventSink, base LLMAgentEvent, usage LLMAgentUsage) {
	event := base
	event.Kind = LLMAgentEventUsage
	event.Payload = map[string]any{llmAgentPayloadUsage: usage}
	emitLLMAgentEvent(ctx, sink, event)
}

// emitLLMAgentExited publishes the completed event of a run that ended with exitCode.
func emitLLMAgentExited(ctx context.Context, sink LLMAgentEventSink, base LLMAgentEvent, exitCode int) {
	event := base
	event.Kind = LLMAgentEventCompleted
	event.Payload = map[string]any{llmAgentPayloadExitCode: exitCode}
	emitLLMAgentEvent(ctx, sink, event)
}

// emitLLMAgentFailed publishes the completed event of a run that ended with an error.
func emitLLMAgentFailed(ctx context.Context, sink LLMAgentEventSink, base LLMAgentEvent, message string) {
	event := base
	event.Kind = LLMAgentEventCompleted
	event.Message = message
	event.Payload = map[string]any{llmAgentPayloadError: message}
	emitLLMAgentEvent(ctx, sink, event)
}

// emitLLMAgentAbnormalEnd publishes the completed event of a run whose provider
// exited 0 without finishing its session: the run is reported as a failed one.
func emitLLMAgentAbnormalEnd(ctx context.Context, sink LLMAgentEventSink, base LLMAgentEvent, reason string) {
	event := base
	event.Kind = LLMAgentEventCompleted
	event.Message = "terminal_reason=" + reason
	event.Payload = map[string]any{llmAgentPayloadExitCode: 1, llmAgentPayloadError: event.Message}
	emitLLMAgentEvent(ctx, sink, event)
}

// emitLLMAgentQuotaExhausted publishes the completed event of a run whose
// provider printed its quota failure: the run is reported as a failed session.
func emitLLMAgentQuotaExhausted(ctx context.Context, sink LLMAgentEventSink, base LLMAgentEvent, message string) {
	event := base
	event.Kind = LLMAgentEventCompleted
	event.Message = message
	event.Payload = map[string]any{llmAgentPayloadExitCode: 1, llmAgentPayloadQuota: true}
	emitLLMAgentEvent(ctx, sink, event)
}
