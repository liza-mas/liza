package main

import (
	"fmt"

	"github.com/liza-mas/liza/internal/jsonout"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/spf13/cobra"
)

var integrationImpactCmd = &cobra.Command{
	Use:   "integration-impact <task-id>",
	Short: "Record the current reviewer's independent no-impact integration assessment",
	Long: `Record an optional assessment for the last direct global repair. Use
only after independently verifying every original finding, repair validation,
and intervening change at the reviewed candidate. Ordinary task approval is
still required. The engine only consumes the assessment if the integrated
tree and merge chain match it.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := requireProjectRoot()
		if err != nil {
			return err
		}
		authority, err := requireAgentAuthority(cmd)
		if err != nil {
			return err
		}
		flags := cmd.Flags()
		parent, _ := flags.GetString("parent")
		reviewCommit, _ := flags.GetString("review-commit")
		evidence, _ := flags.GetString("evidence")
		err = ops.RecordIntegrationRepairAssessment(root, args[0], parent, reviewCommit, evidence, authority)
		if isJSON(cmd) {
			return jsonout.WriteResult(cmd.OutOrStdout(), map[string]string{"task_id": args[0]}, nil, err)
		}
		if err == nil {
			fmt.Fprintln(cmd.OutOrStdout(), "Recorded integration impact assessment.")
		}
		return err
	},
}

func init() {
	addAgentIDFlag(integrationImpactCmd)
	addJSONFlag(integrationImpactCmd)
	integrationImpactCmd.Flags().String("parent", "", "integration commit the candidate includes")
	integrationImpactCmd.Flags().String("review-commit", "", "immutable task submission reviewed")
	integrationImpactCmd.Flags().String("evidence", "", "finding closure, validation and impact evidence for the entire candidate")
	for _, flag := range []string{"parent", "review-commit", "evidence"} {
		_ = integrationImpactCmd.MarkFlagRequired(flag)
	}
	rootCmd.AddCommand(integrationImpactCmd)
}
