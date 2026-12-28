package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/commands"
	"github.com/liza-mas/liza/internal/jsonout"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/spf13/cobra"
)

// run-report is read-only: it reads one run's records and mutates nothing, so
// like usage it carries no RBAC entry and no agent identity.
var runReportCmd = &cobra.Command{
	Use:   "run-report",
	Short: "Report a run's performance and execution integrity",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) (retErr error) {
		if isJSON(cmd) {
			log.SetOutput(io.Discard)
			defer log.SetOutput(os.Stderr)
			defer func() {
				if retErr != nil && !errors.Is(retErr, jsonout.ErrAlreadyWritten) {
					_ = jsonout.WriteResult(os.Stdout, nil, nil, retErr)
					retErr = jsonout.ErrAlreadyWritten
				}
			}()
		}

		opts := commands.RunReportOptions{Internal: isJSON(cmd)}
		opts.Format, _ = cmd.Flags().GetString("format")
		opts.RunRoot, _ = cmd.Flags().GetString("run-root")
		opts.Observations, _ = cmd.Flags().GetString("observations")
		opts.BaselineRun, _ = cmd.Flags().GetString("baseline-run")
		opts.BaselineObservations, _ = cmd.Flags().GetString("baseline-observations")
		if opts.RunRoot == "" {
			projectRoot, err := requireProjectRoot()
			if err != nil {
				return err
			}
			opts.RunRoot = projectRoot
		}
		for _, dir := range []*string{&opts.RunRoot, &opts.BaselineRun} {
			if *dir == "" {
				continue
			}
			absolute, err := filepath.Abs(*dir)
			if err != nil {
				return err
			}
			*dir = absolute
		}

		result, err := commands.RunReportCommand(opts)
		if err != nil {
			return err // deferred guard handles JSON
		}
		if isJSON(cmd) {
			return jsonout.WriteResult(os.Stdout, result, nil, nil)
		}
		// cmd.Print would write to stderr, which a redirection leaves behind.
		_, err = fmt.Fprint(cmd.OutOrStdout(), result)
		return err
	},
}

func runReportLong() string {
	return fmt.Sprintf(`Report one run's performance and execution integrity from its durable records.

The report shows what the run reached, elapsed and post-implementation time, a
reconstructed critical path, waits, first-pass approval, rejection causes,
findings by review round, validation batches with proof reuse and invalidation,
operator interventions, checkpoint order, provider usage with cost coverage,
and where each experimental target stands.

Every figure names its basis (computed, attested, cited or unavailable) and its
coverage. A value no record gives is unavailable, never zero. An absent input
removes only the figures that rest on it.

--run-root reads another run, such as an archived one: the directory that holds
its %[2]s directory. It need not be a Git repository.
--observations adds what a person watching the run recorded: incidents,
intervention classes and values cited from written reports.
--baseline-run compares the run with another. The comparison says whether final
review, full validation and proof coverage were kept.

Examples:
  %[1]s
  %[1]s --json
  %[1]s --run-root /archive/run-1 --observations run-1.yaml
  %[1]s --baseline-run /archive/run-1 --baseline-observations run-1.yaml`,
		brand.Command("run-report"), paths.ProjectDirName())
}

func init() {
	runReportCmd.Long = runReportLong()
	rootCmd.AddCommand(runReportCmd)
	runReportCmd.Flags().String("format", commands.InspectFormatTable, "output format: table, json, or yaml")
	runReportCmd.Flags().String("run-root", "", "directory holding the run's runtime directory; defaults to the project root")
	runReportCmd.Flags().String("observations", "", "observations file (YAML) for this run")
	runReportCmd.Flags().String("baseline-run", "", "directory holding a baseline run's runtime directory")
	runReportCmd.Flags().String("baseline-observations", "", "observations file (YAML) for the baseline run")
	addJSONFlag(runReportCmd)
}
