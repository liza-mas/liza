package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/liza-mas/liza/internal/jsonout"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/spf13/cobra"
)

var reportDecompositionConcernCmd = &cobra.Command{
	Use:   "report-decomposition-concern --report-file <path>",
	Short: "Report an inherited planning decision that puts downstream work at risk",
	Long: `An assigned child planner or reviewer can report an inherited planning decision.
Use existing child task IDs in work and planning source task IDs in handoffs.
Supply at least one of those lists. Reuse the same ID and payload when retrying.
The revision is the parent's current effective review commit.

Example report file:
{
  "id": "stale-settlement",
  "task_id": "child-plan",
  "parent_id": "parent-plan",
  "revision": "0123456789abcdef0123456789abcdef01234567",
  "work": ["affected-sibling"],
  "handoffs": ["affected-plan"],
  "evidence": "The reader captures pending entries before taking the lock.",
  "consequence": "A late entry can be lost.",
  "ask": "Can the parent require a recheck under the lock?"
}`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		root, err := requireProjectRoot()
		if err != nil {
			return err
		}
		authority, err := requireAgentAuthority(cmd)
		if err != nil {
			return err
		}
		var input models.ConcernInput
		if err := readConcernFile(cmd, "report-file", &input); err != nil {
			return err
		}
		result, err := ops.ReportDecompositionConcern(root, authority, input)
		return writeConcernResult(cmd, result, err)
	},
}

var decideDecompositionConcernCmd = &cobra.Command{
	Use:   "decide-decomposition-concern <report-id> --decision-file <path>",
	Short: "Record the orchestrator's evidence-backed disposition of a decomposition concern",
	Long: `The orchestrator records the disposition, rationale and evidence.
Dispositions: acknowledged, clarification, correcting, review, escalated,
dismissed, reconciled. The last two close the report.

For correcting, use correction with route and task_id. Routes: amendment,
replan, replacement, followup. For replacement, commission the task ID
advertised by list-decomposition-concerns for the first report it addresses.
Related reports can share the active correction.
For review, supply review_task, review_sha and that task's boundary token in
boundaries. Review admission keeps the merge and handoff restrictions.
For reconciled, supply every current token from list-decomposition-concerns
in boundaries. Supply compatibility keyed by task ID to explain compatibility
or required rework, and followups to identify reviewed repairs for merged work.

Example decision file:
{
  "disposition": "clarification",
  "rationale": "Identify the lock that guards the second read.",
  "evidence": "The report cites callers that take different locks."
}`,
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
		var decision models.ConcernDecision
		if err := readConcernFile(cmd, "decision-file", &decision); err != nil {
			return err
		}
		if decision.Actor != "" || !decision.At.IsZero() {
			return cliValidationError("concern decisions derive actor and timestamp from the running session")
		}
		result, err := ops.DecideDecompositionConcern(root, args[0], authority, decision)
		return writeConcernResult(cmd, result, err)
	},
}

var listDecompositionConcernsCmd = &cobra.Command{
	Use:   "list-decomposition-concerns [--task <task-id>]",
	Short: "List decomposition concerns, their disposition and affected task boundaries",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		root, err := requireProjectRoot()
		if err != nil {
			return err
		}
		task, _ := cmd.Flags().GetString("task")
		result, err := ops.ListDecompositionConcerns(root, task)
		return writeConcernResult(cmd, result, err)
	},
}

func readConcernFile(cmd *cobra.Command, flag string, result any) error {
	path, _ := cmd.Flags().GetString(flag)
	file, err := os.Open(path)
	if err != nil {
		return cliValidationWrap("open concern input", err)
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(result); err != nil {
		return cliValidationWrap("read concern JSON object", err)
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		return cliValidationError("concern input must contain exactly one JSON object")
	}
	return nil
}

func writeConcernResult(cmd *cobra.Command, result any, err error) error {
	if isJSON(cmd) {
		return jsonout.WriteResult(cmd.OutOrStdout(), result, nil, err)
	}
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(cmd.OutOrStdout())
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(result); err != nil {
		return fmt.Errorf("write decomposition concern: %w", err)
	}
	return nil
}

func init() {
	rootCmd.AddCommand(reportDecompositionConcernCmd, decideDecompositionConcernCmd, listDecompositionConcernsCmd)
	reportDecompositionConcernCmd.Flags().String("report-file", "", "JSON report containing parent revision, affected work, evidence and question")
	_ = reportDecompositionConcernCmd.MarkFlagRequired("report-file")
	decideDecompositionConcernCmd.Flags().String("decision-file", "", "JSON decision containing rationale, evidence and reconciliation")
	_ = decideDecompositionConcernCmd.MarkFlagRequired("decision-file")
	for _, cmd := range []*cobra.Command{reportDecompositionConcernCmd, decideDecompositionConcernCmd} {
		cmd.Flags().String("agent-id", "", "Registered agent identity")
		addJSONFlag(cmd)
	}
	listDecompositionConcernsCmd.Flags().String("task", "", "Filter by reporting, parent or affected task")
	addJSONFlag(listDecompositionConcernsCmd)
}
