package models

import (
	"fmt"
	"slices"
	"time"

	"github.com/liza-mas/liza/internal/brand"
)

// SystemMode represents the operational mode of the Liza system
type SystemMode string

const (
	SystemModeRunning               SystemMode = "RUNNING"
	SystemModePaused                SystemMode = "PAUSED"
	SystemModeStopped               SystemMode = "STOPPED"
	SystemModeCircuitBreakerTripped SystemMode = "CIRCUIT_BREAKER_TRIPPED"
)

// IsValid checks if the system mode is valid
func (sm SystemMode) IsValid() bool {
	return sm == SystemModeRunning || sm == SystemModePaused || sm == SystemModeStopped || sm == SystemModeCircuitBreakerTripped
}

// HaltsWork reports whether the mode refuses new claims, provider starts and
// merge preparations while running agents finish their current turn.
func (sm SystemMode) HaltsWork() bool {
	return sm == SystemModePaused || sm == SystemModeCircuitBreakerTripped
}

// IsRunning reports whether the run is meant to be staffed and progressing. An
// unset mode is RUNNING, as for every reader of older state files.
func (sm SystemMode) IsRunning() bool {
	return sm == "" || sm == SystemModeRunning
}

// systemModeTransition defines allowed source modes and rejection messages for a target mode.
type systemModeTransition struct {
	AllowedFrom []SystemMode
	Rejections  map[SystemMode]string
}

// systemModeTransitions declares the valid mode transition graph, keyed by target mode.
// Callers say "transition TO X"; the table says which source modes are valid and what
// error message to return for known-invalid sources.
var systemModeTransitions = map[SystemMode]systemModeTransition{
	SystemModeRunning: {
		AllowedFrom: []SystemMode{SystemModeStopped},
		Rejections: map[SystemMode]string{
			SystemModeRunning: "system is already RUNNING",
			SystemModePaused:  fmt.Sprintf("system is PAUSED - use %q instead", brand.Command("resume")),
		},
	},
	SystemModeStopped: {
		AllowedFrom: []SystemMode{SystemModeRunning, SystemModePaused, SystemModeCircuitBreakerTripped},
		Rejections: map[SystemMode]string{
			SystemModeStopped: "system is already STOPPED",
		},
	},
	SystemModePaused: {
		AllowedFrom: []SystemMode{SystemModeRunning, SystemModeCircuitBreakerTripped},
		Rejections: map[SystemMode]string{
			SystemModePaused:  "system is already PAUSED",
			SystemModeStopped: "cannot pause: system is STOPPED (use resume only from PAUSED state)",
		},
	},
}

// ValidateTransition checks whether transitioning from sm to the target mode is valid.
// Returns nil if allowed, or a descriptive error for known rejections / unknown sources.
func (sm SystemMode) ValidateTransition(to SystemMode) error {
	tr, ok := systemModeTransitions[to]
	if !ok {
		return fmt.Errorf("unknown target mode: %s", to)
	}

	if msg, rejected := tr.Rejections[sm]; rejected {
		return fmt.Errorf("%s", msg)
	}

	if slices.Contains(tr.AllowedFrom, sm) {
		return nil
	}

	return fmt.Errorf("can only transition to %s from %v (current: %s)", to, tr.AllowedFrom, sm)
}

// Default configuration values (seconds) used as fallbacks when config fields are unset.
const (
	DefaultMaxCoderIterations              = 10
	DefaultMaxReviewCycles                 = 5
	defaultMaxGlobalIntegrationGenerations = 3
	DefaultLeaseDurationSeconds            = 1800 // 30 minutes
	DefaultCoderPollInterval               = 30
	DefaultDoerMaxWait                     = 600 // 10 minutes; idle doers leave the pool
	DefaultOrchestratorPollInterval        = 60
	DefaultOrchestratorMaxWait             = 18000 // 5 hours
	DefaultReviewerPollInterval            = 30
	DefaultAwaitPollInterval               = 10
	DefaultReviewerMaxWait                 = 600 // 10 minutes; idle reviewers leave the pool
	DefaultExit42MaxBackoffSec             = 60
	DefaultExit42RestartLimit              = 5
	DefaultCrashRestartThreshold           = 5
	DefaultSpinningRestartThreshold        = 10
	DefaultAgentProgressTimeoutSec         = 1800 // 30 minutes
	// DefaultHighChurnRejectionThreshold is the durable rejection count at
	// which a reviewed task is gated on a classified RCA. It sits below
	// DefaultMaxReviewCycles so the gate fires before the review budget.
	DefaultHighChurnRejectionThreshold = 4
	// DefaultMaxInstances caps live agents per non-orchestrator role when
	// neither the role's max-instances nor config.max_instances is set.
	DefaultMaxInstances = 3
	// DefaultMaxAgents caps live agents across all roles, orchestrator
	// included, when config.max_agents is unset (ADR-0246).
	DefaultMaxAgents = 9
	// MinMaxAgents is the smallest accepted run-wide cap: the orchestrator's
	// held-back slot, a doer and a reviewer. A review loop keeps both alive at
	// once, each waiting on the other (await-verdict, await-resubmission).
	MinMaxAgents = 3
)

var EnvEnableCopyWorktreeEnvFiles = brand.EnvName("ENABLE_COPY_ENV_FILES")

// EnvAgentEnvDeny seeds config.agent_env_deny at init: comma-separated names.
var EnvAgentEnvDeny = brand.EnvName("AGENT_ENV_DENY")

// Bounds for heartbeat interval validation.
const (
	MinHeartbeatIntervalSeconds = 1
	MaxHeartbeatIntervalSeconds = 300 // 5 minutes
	DefaultHeartbeatIntervalSec = 60
)

// NormalizeHeartbeatInterval validates and normalizes a heartbeat interval value.
// Returns the normalized duration or the default if the value is invalid.
// Invalid values: ≤ 0, > MaxHeartbeatIntervalSeconds (300s / 5min)
func NormalizeHeartbeatInterval(interval int) time.Duration {
	if interval <= 0 || interval > MaxHeartbeatIntervalSeconds {
		return DefaultHeartbeatIntervalSec * time.Second
	}
	return time.Duration(interval) * time.Second
}

// NormalizeGlobalIntegrationGenerationLimit returns the configured positive
// limit or the deterministic default for absent and non-positive values.
func NormalizeGlobalIntegrationGenerationLimit(limit int) int {
	if limit <= 0 {
		return defaultMaxGlobalIntegrationGenerations
	}
	return limit
}

// EffectiveHighChurnRejectionThreshold returns the configured positive
// threshold, or the default when the field is unset or non-positive.
func EffectiveHighChurnRejectionThreshold(config Config) int {
	if config.HighChurnRejectionThreshold <= 0 {
		return DefaultHighChurnRejectionThreshold
	}
	return config.HighChurnRejectionThreshold
}

// DefaultPostWorktreeCmdTimeoutSeconds bounds one claim-time setup call
// (ADR-0117, D-34 amendment); it matches the deferred-validation setup bound.
const DefaultPostWorktreeCmdTimeoutSeconds = 1800

// EffectivePostWorktreeCmdTimeout returns the configured positive setup bound
// or the default.
func EffectivePostWorktreeCmdTimeout(config Config) time.Duration {
	seconds := DefaultPostWorktreeCmdTimeoutSeconds
	if config.PostWorktreeCmdTimeoutSeconds > 0 {
		seconds = config.PostWorktreeCmdTimeoutSeconds
	}
	return time.Duration(seconds) * time.Second
}

// EffectiveMaxInstances returns the live-agent cap for a role: the role's own
// positive max-instances, else the positive project default, else
// DefaultMaxInstances. Registration and pool auto-repair share it.
func EffectiveMaxInstances(roleMax, configured int) int {
	if roleMax > 0 {
		return roleMax
	}
	if configured > 0 {
		return configured
	}
	return DefaultMaxInstances
}

// EffectiveMaxAgents returns the run-wide live-agent cap: the configured
// value when positive, else DefaultMaxAgents. One slot is always held back for
// the orchestrator, so other roles share EffectiveMaxAgents - 1 (ADR-0246).
func EffectiveMaxAgents(configured int) int {
	if configured > 0 {
		return configured
	}
	return DefaultMaxAgents
}

// NonOrchestratorAgentBudget is the number of slots non-orchestrator roles
// share under the run-wide cap.
func NonOrchestratorAgentBudget(config Config) int {
	return EffectiveMaxAgents(config.MaxAgents) - 1
}

// Config holds system configuration parameters
type Config struct {
	// TerminalTaskArchival is on for runs initialized since ADR-0215; operator
	// maintenance enables it for older runs once every process understands the
	// cold terminal-record format (ADR-0183).
	TerminalTaskArchival            bool              `yaml:"terminal_task_archival,omitempty" json:"terminal_task_archival,omitempty"`
	MaxCoderIterations              int               `yaml:"max_coder_iterations"`
	MaxReviewCycles                 int               `yaml:"max_review_cycles"`
	MaxGlobalIntegrationGenerations int               `yaml:"max_global_integration_generations"`
	DeepReview                      *DeepReviewConfig `yaml:"deep_review,omitempty" json:"deep_review,omitempty"`
	// HighChurnRejectionThreshold is the per-project durable rejection count
	// that gates a task on a classified RCA. Non-positive means the default.
	HighChurnRejectionThreshold int `yaml:"high_churn_rejection_threshold,omitempty"`
	// MaxInstances is the project default live-agent cap for roles without
	// their own max-instances. Non-positive means DefaultMaxInstances.
	MaxInstances int `yaml:"max_instances,omitempty"`
	// MaxAgents caps live agents across all roles, orchestrator included.
	// Non-positive means DefaultMaxAgents (ADR-0246).
	MaxAgents         int `yaml:"max_agents,omitempty"`
	HeartbeatInterval int `yaml:"heartbeat_interval"`
	LeaseDuration     int `yaml:"lease_duration"`
	CoderPollInterval int `yaml:"coder_poll_interval"`
	// AwaitPollInterval controls periodic checks and fallback polling in both
	// awaits, in seconds. Zero uses DefaultAwaitPollInterval; it is not the
	// foreground POLL slice or total wait budget.
	AwaitPollInterval int `yaml:"await_poll_interval,omitempty"`
	DoerMaxWait       int `yaml:"doer_max_wait"`
	// DeprecatedCoderMaxWait preserves read compatibility for state files that
	// still use coder_max_wait. New state files should write doer_max_wait.
	DeprecatedCoderMaxWait   int `yaml:"coder_max_wait,omitempty" inspect:"-"`
	OrchestratorPollInterval int `yaml:"orchestrator_poll_interval"`
	// OrchestratorMaxWait is the maximum time an orchestrator agent will wait for work
	// before exiting. When 0, defaults to DefaultOrchestratorMaxWait (5 hours).
	// The orchestrator will exit earlier if STOPPED mode is detected or context is cancelled.
	OrchestratorMaxWait      int                           `yaml:"orchestrator_max_wait"`
	ReviewerPollInterval     int                           `yaml:"reviewer_poll_interval"`
	ReviewerMaxWait          int                           `yaml:"reviewer_max_wait"`
	Exit42RestartThreshold   int                           `yaml:"exit42_restart_threshold,omitempty"`
	Exit42MaxBackoffSeconds  int                           `yaml:"exit42_max_backoff_seconds,omitempty"`
	CrashRestartThreshold    int                           `yaml:"crash_restart_threshold,omitempty"`
	SpinningRestartThreshold int                           `yaml:"spinning_restart_threshold,omitempty"`
	AgentProgressTimeout     int                           `yaml:"agent_progress_timeout,omitempty"`
	DefaultCLI               string                        `yaml:"default_cli,omitempty"`
	DefaultDoerCLI           string                        `yaml:"default_doer_cli,omitempty"`
	DefaultReviewerCLI       string                        `yaml:"default_reviewer_cli,omitempty"`
	DefaultProfile           string                        `yaml:"default_profile,omitempty"`
	DefaultDoerProfile       string                        `yaml:"default_doer_profile,omitempty"`
	DefaultReviewerProfile   string                        `yaml:"default_reviewer_profile,omitempty"`
	AgentTools               map[string]AgentToolConfig    `yaml:"agent_tools,omitempty"`
	AgentProfiles            map[string]AgentProfileConfig `yaml:"agent_profiles,omitempty"`
	ScipSearch               []string                      `yaml:"scip_search,omitempty"`
	CodexPackageVersion      string                        `yaml:"codex_package_version,omitempty"`
	IntegrationBranch        string                        `yaml:"integration_branch"`
	EscalationWebhook        *string                       `yaml:"escalation_webhook,omitempty"`
	Mode                     SystemMode                    `yaml:"mode,omitempty"`
	ModeChangedAt            *time.Time                    `yaml:"mode_changed_at,omitempty"`
	ModeChangedBy            *string                       `yaml:"mode_changed_by,omitempty"`
	DiagnosticLogging        bool                          `yaml:"diagnostic_logging,omitempty"`
	AutoResume               bool                          `yaml:"auto_resume,omitempty"`
	NoFollowUp               bool                          `yaml:"no_follow_up,omitempty"`
	PostWorktreeCmd          *string                       `yaml:"post_worktree_cmd,omitempty"`
	// PostWorktreeCmdTimeoutSeconds bounds each setup call; non-positive means
	// DefaultPostWorktreeCmdTimeoutSeconds.
	PostWorktreeCmdTimeoutSeconds int  `yaml:"post_worktree_cmd_timeout_seconds,omitempty"`
	CopyWorktreeEnvFiles          bool `yaml:"copy_worktree_env_files,omitempty"`
	// RuntimeInputRegistry is the repository-relative path of the runtime-input
	// recipe registry, read at the integration commit (ADR-0169). Empty means
	// no task may declare runtime inputs.
	RuntimeInputRegistry string `yaml:"runtime_input_registry,omitempty"`
	// AgentEnvDeny names host variables withheld from supervisors, every
	// process they start, agent sessions and copied env files (ADR-0213).
	// Operator-only; empty withholds nothing.
	AgentEnvDeny []string `yaml:"agent_env_deny,omitempty"`
	// DeferredValidation configures the deferred-validation batch and holds
	// operator rulings that defer exact canonical commands (ADR-0204).
	DeferredValidation *DeferredValidationConfig `yaml:"deferred_validation,omitempty"`
	// AdmissionLimits caps how many canonical commands of each resource class
	// execute at once (ADR-0209). Operator-only; empty means no limit.
	AdmissionLimits []AdmissionLimit `yaml:"admission_limits,omitempty"`
	// AdmissionTimeoutRetry re-runs a submit's timed-out canonical batch once
	// (ADR-0216). Operator-only; nil means no retry.
	AdmissionTimeoutRetry *AdmissionTimeoutRetry `yaml:"admission_timeout_retry,omitempty"`
	// ValidationPreflight sets the validation-prerequisite probe deadlines.
	ValidationPreflight *ValidationPreflightConfig `yaml:"validation_preflight,omitempty"`
	// AutoCheckpointSummary controls whether the runtime auto-invokes the
	// checkpoint-summary skill against a task that just reached MERGED and
	// writes the result to the project runtime directory. Default (nil) is ON.
	// Set explicitly to false to opt out.
	AutoCheckpointSummary *bool          `yaml:"auto_checkpoint_summary,omitempty"`
	Extra                 map[string]any `yaml:",inline"`
}

// AgentToolConfig describes how Liza launches a CLI-backed agent tool.
type AgentToolConfig struct {
	Backend string `yaml:"backend,omitempty"`
	// ValidationExecution explicitly declares local validation or unsupported artifact-only execution.
	ValidationExecution string   `yaml:"validation_execution,omitempty"`
	ProviderKey         string   `yaml:"provider_key,omitempty"`
	Executable          string   `yaml:"executable,omitempty"`
	PromptTransport     string   `yaml:"prompt_transport,omitempty"`
	RunArgs             []string `yaml:"run_args,omitempty"`
	LoggedRunArgs       []string `yaml:"logged_run_args,omitempty"`
	InteractiveArgs     []string `yaml:"interactive_args,omitempty"`
	// ModelArgs passes a selected model to the tool; {{model}} is the model.
	// A tool without it cannot take a first-class model selection.
	ModelArgs           []string `yaml:"model_args,omitempty"`
	EnvFiles            []string `yaml:"env_files,omitempty"`
	RequiredExecutables []string `yaml:"required_executables,omitempty"`
	ContractKey         string   `yaml:"contract_key,omitempty"`
	ACPXAgent           string   `yaml:"acpx_agent,omitempty"`
	ACPXSessionName     string   `yaml:"acpx_session_name,omitempty"`
	ACPXShowArgs        []string `yaml:"acpx_show_args,omitempty"`
	ACPXEnsureArgs      []string `yaml:"acpx_ensure_args,omitempty"`
	ACPXSetModeArgs     []string `yaml:"acpx_set_mode_args,omitempty"`
	ACPXPromptArgs      []string `yaml:"acpx_prompt_args,omitempty"`
	ACPXEventMode       string   `yaml:"acpx_event_mode,omitempty"`
}

// AgentProfileConfig selects a tool and supplies profile-scoped template values.
type AgentProfileConfig struct {
	CLI  string            `yaml:"cli,omitempty"`
	Vars map[string]string `yaml:"vars,omitempty"`
}
