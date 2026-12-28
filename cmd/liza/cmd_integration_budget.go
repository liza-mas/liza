package main

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/jsonout"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/spf13/cobra"
)

var integrationBudgetCmd = &cobra.Command{
	Use:   "integration-budget",
	Short: "Show the integration and Deep Review budgets, or change one with a person's approval",
	Long: `Four budgets bound how much integration and Deep Review work a run issues.
Each is separate, and changing one leaves the others as they are:

  global-generations       global integration analyses (default 3)
  deep-review-generations  Deep Review generations (default 4)
  repair-rounds            Deep Review reports whose repairs are admitted (default 2)
  integration-rechecks     global analyses that recheck Deep Review repairs (default 3)`,
}

var integrationBudgetShowCmd = &cobra.Command{
	Use:   "show",
	Short: "Show each integration budget, what is used and what is held",
	Long: `Show the run, and for each integration budget its value, default, issued work and
number of approved changes. HELD names accepted Deep Review reports whose repairs
the repair-round budget refuses. Read-only.`,
	Args: cobra.NoArgs,
	RunE: configRun(func(cmd *cobra.Command, _ []string) error {
		projectRoot, err := requireProjectRoot()
		if err != nil {
			return err
		}
		report, err := ops.IntegrationBudgets(projectRoot)
		if isJSON(cmd) {
			return jsonout.WriteResult(os.Stdout, report, nil, err)
		}
		if err != nil {
			return err
		}
		return printIntegrationBudgets(os.Stdout, report)
	}),
}

var integrationBudgetSetCmd = &cobra.Command{
	Use:   "set <budget> <value> --approval <phrase> --approved-by <person> --reason <reason>",
	Short: "Change one integration budget with a person's approval of that exact change",
	Long: fmt.Sprintf(`Change one integration budget. A person approves each change by typing an exact
phrase that names the run, the budget, its change number, the current value and
the requested value. Run the command without --approval to see the phrase; it
refuses and changes nothing.

An approval works once. It is refused as stale if the run, the value or the
number of changes has moved since. A value below the work already issued is
refused. Asking for the value in force changes nothing.

The change is recorded with its approver, reason, time and both values, in the
state and the activity log. Waiting agents see it without a restart; reviews and
rechecks of the admitted work stay required.

The phrase must come from the person named in --approved-by, for this change. A
standing authorization does not cover it. The command cannot verify who typed the
phrase. Identified agent sessions cannot use this command.

Example:
  %s repair-rounds 3`, brand.Command("integration-budget", "set")),
	Args: cobra.ExactArgs(2),
	RunE: configRun(func(cmd *cobra.Command, args []string) error {
		if brand.LookupEnv(os.Getenv, "AGENT_ID").Value != "" {
			return cliValidationError("integration-budget set is operator-only; agent sessions cannot change integration budgets")
		}
		budget := models.IntegrationBudget(args[0])
		if !budget.IsValid() {
			return cliValidationError(fmt.Sprintf("unknown integration budget %q; budgets: %s", args[0], strings.Join(integrationBudgetNames(), ", ")))
		}
		value, err := strconv.Atoi(args[1])
		if err != nil {
			return cliValidationError(fmt.Sprintf("%s takes an integer value, got %q", budget, args[1]))
		}
		projectRoot, err := requireProjectRoot()
		if err != nil {
			return err
		}
		approval, _ := cmd.Flags().GetString("approval")
		approver, _ := cmd.Flags().GetString("approved-by")
		reason, _ := cmd.Flags().GetString("reason")
		result, err := ops.SetIntegrationBudget(projectRoot, ops.SetIntegrationBudgetInput{
			Budget: budget, Value: value, Approval: approval, Approver: approver, Reason: reason,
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
		if result.Change == nil {
			fmt.Printf("%s: already %d, unchanged\n", budget, value)
			return nil
		}
		fmt.Printf("%s: %d -> %d (change %d, approved by %s)\n", budget, result.Change.From, result.Change.To, result.Change.Number, result.Change.Approver)
		for _, warning := range result.Warnings {
			fmt.Fprintln(cmd.ErrOrStderr(), warning)
		}
		return nil
	}),
}

func printIntegrationBudgets(w io.Writer, report *ops.IntegrationBudgetsReport) error {
	fmt.Fprintf(w, "Run %s created %s\n\n", report.RunID, report.RunCreated.Format(time.RFC3339Nano))
	table := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "BUDGET\tVALUE\tDEFAULT\tUSED\tCHANGES\tHELD")
	for _, budget := range report.Budgets {
		held := "-"
		if len(budget.Held) > 0 {
			held = strings.Join(budget.Held, ", ")
		}
		fmt.Fprintf(table, "%s\t%d\t%d\t%d\t%d\t%s\n", budget.Budget, budget.Current, budget.Default, budget.Used, budget.Changes, held)
	}
	return table.Flush()
}

func integrationBudgetNames() []string {
	names := make([]string, 0, len(models.IntegrationBudgets))
	for _, budget := range models.IntegrationBudgets {
		names = append(names, string(budget))
	}
	return names
}

func init() {
	integrationBudgetSetCmd.Flags().String("approval", "", "The exact phrase the approving person typed for this change")
	integrationBudgetSetCmd.Flags().String("approved-by", "", "The person who approved the change")
	integrationBudgetSetCmd.Flags().String("reason", "", "Reason for the change")
	integrationBudgetSetCmd.ValidArgs = integrationBudgetNames()
	for _, cmd := range []*cobra.Command{integrationBudgetShowCmd, integrationBudgetSetCmd} {
		addJSONFlag(cmd)
		integrationBudgetCmd.AddCommand(cmd)
	}
	rootCmd.AddCommand(integrationBudgetCmd)
}
