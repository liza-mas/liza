package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/spf13/cobra"
)

func init() {
	cmd := &cobra.Command{
		Use:   "record-deep-review <task-id> --source <sha> --input <file>",
		Short: "Record independent Deep Review evidence or reconcile a submitted report",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := requireProjectRoot()
			if err != nil {
				return err
			}
			authority, err := requireAgentAuthority(cmd)
			if err != nil {
				return err
			}
			resolver, err := loadResolverForRBAC(root)
			if err != nil {
				return err
			}
			if err := validateAllowedOperation(resolver, authority.ID, "record-deep-review"); err != nil {
				return err
			}
			flags := cmd.Flags()
			path, _ := flags.GetString("input")
			source, _ := flags.GetString("source")
			report, _ := flags.GetString("report")
			file, err := os.Open(path)
			if err != nil {
				return err
			}
			defer file.Close()
			var data struct {
				Evidence     string                      `json:"evidence"`
				Findings     []models.DeepReviewFinding  `json:"findings"`
				Withdrawals  map[string]string           `json:"withdrawals"`
				Observations []ops.DeepReviewObservation `json:"observations"`
			}
			decoder := json.NewDecoder(file)
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&data); err != nil {
				return fmt.Errorf("decode Deep Review evidence: %w", err)
			}
			if len(data.Observations) > 0 {
				if report != "" || data.Evidence != "" || len(data.Findings) > 0 || len(data.Withdrawals) > 0 {
					return fmt.Errorf("submit follow-up observations separately from assessment or reconciliation")
				}
				return ops.RecordDeepReviewObservations(root, args[0], source, data.Observations, authority)
			}
			return ops.RecordDeepReviewEvidence(root, args[0], source, report, data.Evidence, data.Findings, data.Withdrawals, authority)
		},
	}
	addAgentIDFlag(cmd)
	cmd.Flags().String("source", "", "pinned source commit")
	cmd.Flags().String("report", "", "submitted report commit, for reconciliation")
	cmd.Flags().String("input", "", "JSON file with evidence and findings or withdrawals")
	_ = cmd.MarkFlagRequired("source")
	_ = cmd.MarkFlagRequired("input")
	rootCmd.AddCommand(cmd)
}
