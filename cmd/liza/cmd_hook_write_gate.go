package main

import (
	"os"

	"github.com/liza-mas/liza/internal/commands"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/spf13/cobra"
)

// hookWriteGateCmd is the backend of the PreToolUse hook installed by init for
// the providers that have one. It is hidden: only the hook should call it.
var hookWriteGateCmd = &cobra.Command{
	Use:       "hook-write-gate [" + commands.WriteGateFormatCopilot + "]",
	Short:     "Refuse undeclared worktree writes and checks aimed at the wrong checkout (PreToolUse hook backend)",
	Hidden:    true,
	Args:      cobra.MatchAll(cobra.MaximumNArgs(1), cobra.OnlyValidArgs),
	ValidArgs: []string{commands.WriteGateFormatCopilot},
	RunE: func(cmd *cobra.Command, args []string) error {
		format := ""
		if len(args) == 1 {
			format = args[0]
		}
		return commands.WriteGateCommand(os.Stdin, os.Stdout, os.Getenv, format, paths.GetProjectRootFromDir)
	},
}

func init() {
	rootCmd.AddCommand(hookWriteGateCmd)
}
