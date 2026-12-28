package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/commands"
	"github.com/liza-mas/liza/internal/identity"
	"github.com/liza-mas/liza/internal/jsonout"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/spf13/cobra"
)

var configCmd = &cobra.Command{
	Use:   "config",
	Short: "Read and update supported runtime configuration",
	Long: fmt.Sprintf(`Read and update runtime configuration using the same dotted keys as %s.
Supported keys: config.post_worktree_cmd, config.auto_resume, config.max_instances,
config.max_agents, config.doer_max_wait, config.reviewer_max_wait, config.await_poll_interval,
config.runtime_input_registry and config.agent_env_deny.
The general state query remains available: %s config.post_worktree_cmd --json`, brand.Command("get"), brand.Command("get")),
}

var configGetCmd = &cobra.Command{
	Use:   "get <key>",
	Short: "Read a supported config key",
	Long:  fmt.Sprintf("Read a supported config key. Equivalent to %s <key>, e.g. %s config.post_worktree_cmd; an unset post_worktree_cmd is null in JSON.", brand.Command("get"), brand.Command("get")),
	RunE: configRun(func(cmd *cobra.Command, args []string) error {
		if err := validateConfigArgs(args, 1); err != nil {
			return err
		}
		return getCmd.RunE(cmd, args)
	}),
}

var configSetCmd = &cobra.Command{
	Use:   "set <key> <value>",
	Short: "Set a supported config key",
	Long: fmt.Sprintf(`Store a supported project-scoped configuration value.

config.post_worktree_cmd stores a setup command without executing it.
Quote the command as one argument.
An identical value is a successful no-op. Replacing a different value requires
--replace and --reason. These flags prevent accidental replacement; they do not
authenticate a human caller. Existing provider sessions are not restarted.

Read the current value with %s config.post_worktree_cmd --json
or %s config.post_worktree_cmd --json.

With an agent ID (flag or environment), the role must allow
config-set-post-worktree-cmd and the current registration generation is required.
No default agent role has this capability. Without an ID this is an operator write.
Audit records are emitted to the process log (stderr), including in JSON mode;
they are not persisted in state.yaml or the activity log.

Agent-pool keys take a positive integer and are operator-only (an identified
agent is refused):
  config.max_instances      live agents per non-orchestrator role without its
                            own max-instances (minimum 1, default 3)
  config.max_agents         live agents across all roles, orchestrator
                            included (minimum 3, default 9); one slot is
                            always held for the orchestrator
  config.doer_max_wait      seconds an idle doer waits before leaving the pool
  config.reviewer_max_wait  seconds an idle reviewer waits before leaving the
                            pool (minimum 300, default 600 for each wait)
Replacing a different value needs --replace and --reason, as above. A changed
wait applies to agents started afterwards; running ones keep theirs. A lowered
max_instances or max_agents applies to running agents: each one over the cap
retires at its next task boundary once it holds no in-flight work.

config.await_poll_interval takes positive seconds (default 10 when unset)
and is operator-only. It controls periodic checks and fallback polling for
await-verdict and await-resubmission, not the foreground POLL slice or total
wait budget. Notifications still trigger checks immediately. Changes apply
at the next invocation (including the next foreground slice).

config.auto_resume takes exactly true or false and is operator-only. The write
itself changes no mode, sprint or task state, but running agents act on it at
their next state poll: enabling it at a CHECKPOINT or COMPLETED sprint releases
that gate (a transition checkpoint only for the orchestrator). Run pause first
if the current gate must hold; pause is never auto-resumed. Repeating the value
succeeds with outcome unchanged. This key does not use --replace or --reason.

config.runtime_input_registry is the repository-relative path of the
runtime-input recipe registry, read at the integration commit. Operator-only.

config.agent_env_deny takes comma-separated variable names withheld from
supervisors, every process they start, agent sessions, gate commands and
copied env files. Operator-only. The value replaces the whole list; an empty
value clears it. Replacing a different list needs --replace and --reason.
Newly denied names reach the next session at once and other processes at the
next supervisor start; a name removed from the list returns only in a fresh
supervisor. Process and engine variables cannot be listed.

Examples:
  %s config.post_worktree_cmd "make setup"
  %s config.max_instances 5 --replace --reason "wider fan-out"`, brand.Command("config", "get"), brand.Command("get"), brand.Command("config", "set"), brand.Command("config", "set")),
	RunE: configRun(func(cmd *cobra.Command, args []string) error {
		if err := validateConfigArgs(args, 2); err != nil {
			return err
		}
		projectRoot, err := requireProjectRoot()
		if err != nil {
			return err
		}
		replace, _ := cmd.Flags().GetBool("replace")
		reason, _ := cmd.Flags().GetString("reason")
		flagID, _ := cmd.Flags().GetString("agent-id")
		agentID, err := identity.Resolve(identity.Config{FlagValue: flagID})
		if err != nil {
			return err
		}
		if args[0] == ops.AutoResumeConfigKey {
			return setAutoResumeConfig(cmd, projectRoot, agentID, args)
		}
		if args[0] == ops.RuntimeInputRegistryConfigKey {
			return setRuntimeInputRegistry(cmd, projectRoot, agentID, args, replace, reason)
		}
		if args[0] == ops.AgentEnvDenyConfigKey {
			return setAgentEnvDeny(cmd, projectRoot, agentID, args, replace, reason)
		}
		if args[0] != ops.PostWorktreeConfigKey {
			return setIntegerConfig(cmd, projectRoot, agentID, args, replace, reason)
		}
		input := ops.SetPostWorktreeCmdInput{Command: args[1], Replace: replace, Reason: reason}
		if agentID != "" {
			authority, err := requireAgentAuthorityForID(cmd, agentID)
			if err != nil {
				return err
			}
			resolver, err := loadResolverForRBAC(projectRoot)
			if err != nil {
				return err
			}
			if err := validateAllowedOperation(resolver, agentID, "config-set-post-worktree-cmd"); err != nil {
				return err
			}
			input.Authority = &authority
		}
		result, err := ops.SetPostWorktreeCmd(projectRoot, input)
		if isJSON(cmd) {
			return jsonout.WriteResult(os.Stdout, result, nil, err)
		}
		if err != nil {
			return err
		}
		cmd.Printf("%s: %s\n", result.Key, result.Outcome)
		return nil
	}),
}

// configRun preserves a single JSON error envelope for admission errors too.
// Unlike commands that suppress logs in JSON mode, config set keeps its audit
// on stderr; stdout remains the machine-readable envelope only.
func configRun(run func(*cobra.Command, []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		err := run(cmd, args)
		if err != nil && isJSON(cmd) && !errors.Is(err, jsonout.ErrAlreadyWritten) {
			return jsonout.WriteResult(os.Stdout, nil, nil, err)
		}
		return err
	}
}

// setAutoResumeConfig exposes the native policy setter on the operator path.
// The two values config.auto_resume accepts.
const (
	boolArgTrue  = "true"
	boolArgFalse = "false"
)

func setAutoResumeConfig(cmd *cobra.Command, projectRoot, agentID string, args []string) error {
	if agentID != "" {
		return cliValidationError("config.auto_resume is operator-only; identified agents cannot set it")
	}
	if cmd.Flags().Changed("replace") || cmd.Flags().Changed("reason") {
		return cliValidationError("config.auto_resume does not use --replace or --reason")
	}
	if args[1] != boolArgTrue && args[1] != boolArgFalse {
		return cliValidationError("config.auto_resume takes exactly true or false")
	}
	result, err := ops.SetAutoResumeWithResult(projectRoot, args[1] == boolArgTrue)
	if isJSON(cmd) {
		return jsonout.WriteResult(os.Stdout, result, nil, err)
	}
	if err != nil {
		return err
	}
	cmd.Printf("%s: %t (%s)\n", result.Key, result.Value, result.Outcome)
	return nil
}

// setIntegerConfig writes a supported integer key on the operator path only.
func setIntegerConfig(cmd *cobra.Command, projectRoot, agentID string, args []string, replace bool, reason string) error {
	if agentID != "" {
		return cliValidationError(fmt.Sprintf("%s is operator-only; agent %s cannot set it", args[0], agentID))
	}
	value, err := strconv.Atoi(args[1])
	if err != nil {
		return cliValidationError(fmt.Sprintf("%s takes an integer value, got %q", args[0], args[1]))
	}
	var result *ops.ConfigSetResult
	if args[0] == ops.AwaitPollIntervalConfigKey {
		result, err = ops.SetAwaitPollInterval(projectRoot, value, replace, reason)
	} else {
		result, err = ops.SetPoolConfig(projectRoot, ops.SetPoolConfigInput{Key: args[0], Value: value, Replace: replace, Reason: reason})
	}
	if isJSON(cmd) {
		return jsonout.WriteResult(os.Stdout, result, nil, err)
	}
	if err != nil {
		return err
	}
	cmd.Printf("%s: %s\n", result.Key, result.Outcome)
	return nil
}

// setRuntimeInputRegistry writes the recipe registry path on the operator
// path only: the registry decides which recipes a plan may name.
func setRuntimeInputRegistry(cmd *cobra.Command, projectRoot, agentID string, args []string, replace bool, reason string) error {
	if agentID != "" {
		return cliValidationError(fmt.Sprintf("%s is operator-only; agent %s cannot set it", args[0], agentID))
	}
	result, err := ops.SetRuntimeInputRegistry(projectRoot, ops.SetRuntimeInputRegistryInput{Path: args[1], Replace: replace, Reason: reason})
	if isJSON(cmd) {
		return jsonout.WriteResult(os.Stdout, result, nil, err)
	}
	if err != nil {
		return err
	}
	cmd.Printf("%s: %s\n", result.Key, result.Outcome)
	return nil
}

func setAgentEnvDeny(cmd *cobra.Command, projectRoot, agentID string, args []string, replace bool, reason string) error {
	if agentID != "" {
		return cliValidationError(fmt.Sprintf("%s is operator-only; agent %s cannot set it", args[0], agentID))
	}
	var names []string
	for _, name := range strings.Split(args[1], ",") {
		if name = strings.TrimSpace(name); name != "" {
			names = append(names, name)
		}
	}
	result, err := ops.SetAgentEnvDeny(projectRoot, ops.SetAgentEnvDenyInput{Names: names, Replace: replace, Reason: reason})
	if isJSON(cmd) {
		return jsonout.WriteResult(os.Stdout, result, nil, err)
	}
	if err != nil {
		return err
	}
	cmd.Printf("%s: %s\n", result.Key, result.Outcome)
	return nil
}

func supportedConfigKeys() []string {
	keys := append([]string{ops.PostWorktreeConfigKey, ops.AutoResumeConfigKey}, ops.PoolConfigKeys...)
	return append(keys, ops.AwaitPollIntervalConfigKey, ops.RuntimeInputRegistryConfigKey, ops.AgentEnvDenyConfigKey)
}

func validateConfigArgs(args []string, count int) error {
	keys := supportedConfigKeys()
	if len(args) != count {
		return cliValidationError(fmt.Sprintf("expected %d arguments; supported keys: %s", count, strings.Join(keys, ", ")))
	}
	for _, budget := range models.IntegrationBudgets {
		if args[0] == budget.ConfigKey() {
			return cliValidationError(fmt.Sprintf("%s changes only with a person's approval; use %s, then %s", args[0],
				brand.Command("integration-budget", "show"), brand.Command("integration-budget", "set", string(budget))))
		}
	}
	if !slices.Contains(keys, args[0]) {
		return cliValidationError("unsupported config key; supported keys: " + strings.Join(keys, ", "))
	}
	return nil
}

func init() {
	rootCmd.AddCommand(configCmd)
	configCmd.AddCommand(configGetCmd, configSetCmd)
	for _, cmd := range []*cobra.Command{configGetCmd, configSetCmd} {
		addJSONFlag(cmd)
		cmd.ValidArgsFunction = completeConfigKeys
	}
	configGetCmd.Flags().String("format", commands.InspectFormatValue, "Output format: json, yaml, table, value")
	configSetCmd.Flags().Bool("replace", false, "Replace a different existing value (requires --reason)")
	configSetCmd.Flags().String("reason", "", "Reason for the configuration change")
	addAgentIDFlag(configSetCmd)
	registerCompletion(configSetCmd, "agent-id", completeAgentIDs)
}
