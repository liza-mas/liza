package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/liza-mas/liza/internal/agent"
	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/commands"
	"github.com/liza-mas/liza/internal/jsonout"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/rolemodels"
	"github.com/spf13/cobra"
)

// providerPreflight is the agent runtime's preflight, as the commands package
// takes it.
func providerPreflight(ctx context.Context, projectRoot string) commands.ProviderPreflight {
	return func(role string, entry rolemodels.Entry) error {
		return agent.PreflightProvider(ctx, projectRoot, role, entry)
	}
}

var switchProviderCmd = &cobra.Command{
	Use:   "switch-provider <role|doer|reviewer> --cli <cli> --reason <why>",
	Short: "Change a role's provider after checking it works on this host",
	Long: fmt.Sprintf(`Change the CLI, and optionally the model, that %[1]s selects for one role, or
for every role of a type without its own entry (doer, which also covers the
orchestrator, or reviewer).

The new provider must first pass a preflight on this host: its launch
environment, its executables, no block on the provider, its sign-in, and one
minimal call, which uses a few tokens and can take up to three minutes. If a check
fails, the command names it and the role keeps its provider.

Only agents started afterwards use the new provider. Running agents keep theirs
until they exit; stop them to replace them sooner. For a reviewer switch, the
watcher then alerts if no reviewer on the new provider claims the waiting work,
or if its sessions fail.

A reviewer entry list needs --item. Without --model the entry uses the CLI's
default model. Comments in the file are kept. Identified agent sessions cannot
use this command.

Examples:
  %[2]s
  %[3]s`, paths.ModelsFileName,
		brand.Command("switch-provider", "reviewer", "--cli", "codex", "--reason", `"claude quota used up"`),
		brand.Command("switch-provider", "code-reviewer", "--item", "2", "--cli", "claude", "--model", "<model>", "--reason", `"diversity"`)),
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) (retErr error) {
		defer func() {
			if isJSON(cmd) && retErr != nil && !errors.Is(retErr, jsonout.ErrAlreadyWritten) {
				_ = jsonout.WriteResult(os.Stdout, nil, nil, retErr)
				retErr = jsonout.ErrAlreadyWritten
			}
		}()
		if brand.LookupEnv(os.Getenv, "AGENT_ID").Value != "" {
			return cliValidationError("switch-provider is operator-only; agent sessions cannot change a role's provider")
		}
		item, _ := cmd.Flags().GetInt("item")
		if cmd.Flags().Changed("item") && item < 1 {
			return cliValidationError("--item starts at 1")
		}
		cli, _ := cmd.Flags().GetString("cli")
		model, _ := cmd.Flags().GetString("model")
		reason, _ := cmd.Flags().GetString("reason")
		projectRoot, err := requireProjectRoot()
		if err != nil {
			return err
		}
		result, err := commands.SwitchProvider(commands.SwitchProviderOptions{
			ProjectRoot: projectRoot, Target: args[0], Item: item, CLI: cli, Model: model, Reason: reason,
			Preflight: providerPreflight(cmd.Context(), projectRoot),
		})
		if isJSON(cmd) {
			var warnings []string
			if result != nil {
				warnings = result.Warnings
			}
			return jsonout.WriteResult(os.Stdout, result, warnings, err)
		}
		if err != nil {
			return err
		}
		printSwitchProviderResult(cmd, result)
		return nil
	},
}

func printSwitchProviderResult(cmd *cobra.Command, result *commands.SwitchProviderResult) {
	if !result.Changed {
		cmd.Printf("%s already selects %s; nothing was checked or changed\n", result.Target, commands.DescribeEntry(result.To))
		return
	}
	cmd.Printf("%s: %s -> %s (preflight passed)\n", result.Target, commands.DescribeEntry(result.From), commands.DescribeEntry(result.To))
	if len(result.Roles) > 0 {
		cmd.Printf("Applies to the next agent started for: %s. Running agents keep their provider.\n", strings.Join(result.Roles, ", "))
	}
	if len(result.OwnEntry) > 0 {
		cmd.Printf("Not switched, they have their own entry: %s\n", strings.Join(result.OwnEntry, ", "))
	}
	for _, warning := range result.Warnings {
		cmd.PrintErrf("WARNING: %s\n", warning)
	}
}

func init() {
	switchProviderCmd.Flags().String("cli", "", "CLI to switch to")
	switchProviderCmd.Flags().String("model", "", "Model to run on it (default: the CLI's own default)")
	switchProviderCmd.Flags().Int("item", 0, "Item of a reviewer entry list to change, from 1")
	switchProviderCmd.Flags().String("reason", "", "Reason for the change, kept in the activity log")
	_ = switchProviderCmd.MarkFlagRequired("cli")
	_ = switchProviderCmd.MarkFlagRequired("reason")
	registerCompletion(switchProviderCmd, "cli", completeCLINames)
	addJSONFlag(switchProviderCmd)
	rootCmd.AddCommand(switchProviderCmd)
}
