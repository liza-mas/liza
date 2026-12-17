package ops

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/secretmask"
)

const finalSuiteConfigField = "deferred_validation.final_suites"

type integrationValidationCommands struct {
	all       []models.DeferredValidationCommand
	final     map[string]bool
	mandatory map[string]bool
}

// integrationValidationSet is shared by scheduling, execution and completion.
// The deferral ledger still owns task deferrals and their retirement.
func integrationValidationSet(state *models.State) (integrationValidationCommands, error) {
	set := integrationValidationCommands{
		all:   deferredValidationLedger(state).EffectiveCommands(),
		final: map[string]bool{}, mandatory: map[string]bool{},
	}
	index := map[string]int{}
	for i, command := range set.all {
		index[command.CommandSHA256] = i
		set.mandatory[command.CommandSHA256] = true
	}
	config := state.Config.DeferredValidation
	if config == nil || config.FinalSuites == nil {
		return set, nil
	}
	suites := *config.FinalSuites
	if len(suites) == 0 {
		return set, fmt.Errorf("%s must list at least one command", finalSuiteConfigField)
	}
	for i, suite := range suites {
		if err := models.ValidateValidationCommands(fmt.Sprintf("%s[%d].command", finalSuiteConfigField, i), []string{suite.Command}); err != nil {
			return set, err
		}
		if suite.TimeoutSeconds < 1 || int64(suite.TimeoutSeconds) > (1<<63-1)/int64(time.Second) {
			return set, fmt.Errorf("%s[%d].timeout_seconds must be a positive representable duration", finalSuiteConfigField, i)
		}
	}
	for _, suite := range suites {
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(suite.Command)))
		set.final[digest] = true
		if i, ok := index[digest]; ok {
			set.all[i].TimeoutSeconds = max(set.all[i].TimeoutSeconds, suite.TimeoutSeconds)
			continue
		}
		index[digest] = len(set.all)
		set.all = append(set.all, models.DeferredValidationCommand{
			Command: suite.Command, CommandSHA256: digest, TimeoutSeconds: suite.TimeoutSeconds,
		})
	}
	return set, nil
}

// Repair findings remain in the accepted lifecycle after their repairs merge.
func finalSuitesRequired(state *models.State) bool {
	if lifecycle := state.Goal.Integration; lifecycle != nil {
		for _, record := range lifecycle.Coverage {
			if record.SliceReport != nil && record.SliceReport.Verdict == models.IntegrationAnalysisVerdictFindings {
				return true
			}
		}
		for _, generation := range lifecycle.GlobalGenerations {
			if generation.Verdict == models.IntegrationAnalysisVerdictFindings {
				return true
			}
		}
		for _, generation := range lifecycle.DeepReviews {
			if generation.Verdict == models.IntegrationAnalysisVerdictFindings {
				return true
			}
		}
	}
	for _, discovery := range state.Discovered {
		if discovery.By == models.DeferredValidationDiscoveryBy && discovery.ConvertedToTask != nil &&
			!discoveryDisposition(*discovery.ConvertedToTask).isSentinel() {
			return true
		}
	}
	return false
}

func (set integrationValidationCommands) covered(batch models.DeferredValidationBatch, ledger *models.DeferredValidationLedger) bool {
	if batch.Status == models.DeferredValidationBatchPassed {
		return batch.Covers(set.all)
	}
	if batch.Status != models.DeferredValidationBatchFailed || len(set.final) == 0 {
		return false
	}
	required := make(map[string]bool, len(set.all))
	for _, command := range set.all {
		required[command.CommandSHA256] = true
	}
	for _, result := range batch.Results {
		switch result.Status {
		case models.DeferredValidationResultPassed, models.DeferredValidationResultCarriedForward:
			delete(required, result.CommandSHA256)
		case models.DeferredValidationResultFailed:
			if set.final[result.CommandSHA256] && !set.mandatory[result.CommandSHA256] &&
				slices.ContainsFunc(ledger.ExcusedFailures, func(excuse models.FinalValidationExcuse) bool { return excuse.Matches(batch, result) }) {
				delete(required, result.CommandSHA256)
				continue
			}
			return false
		default:
			return false
		}
	}
	return len(required) == 0
}

// ExcuseFinalValidationFailure records an operator's independently reviewed
// comparison for one retained, complete failure at the live HEAD.
func ExcuseFinalValidationFailure(projectRoot string, excuse models.FinalValidationExcuse) error {
	if strings.TrimSpace(excuse.Reviewer) == "" || strings.TrimSpace(excuse.Evidence) == "" {
		return &PreconditionError{Reason: "a reviewer and independent failure comparison are required"}
	}
	mask := secretmask.New()
	excuse.Reviewer = mask.MaskText(strings.TrimSpace(excuse.Reviewer))
	excuse.Evidence = mask.MaskText(strings.TrimSpace(excuse.Evidence))
	bb := db.For(paths.New(projectRoot).StatePath())
	return withEffectiveIntegrationCompletionLinearization(projectRoot, "record final suite exception", func() error {
		return bb.Modify(func(state *models.State) error {
			head, err := ResolveIntegrationHEAD(projectRoot, state.Config.IntegrationBranch)
			if err != nil {
				return err
			}
			ledger := deferredValidationLedger(state)
			latest := latestDeferredBatchAt(ledger, head)
			if latest == nil || latest.ID != excuse.BatchID || head != excuse.Commit || ledger.Runner != nil {
				return &PreconditionError{Reason: "exception requires the latest settled batch at live integration HEAD"}
			}
			set, err := integrationValidationSet(state)
			if err != nil {
				return err
			}
			if !set.final[excuse.CommandSHA256] || set.mandatory[excuse.CommandSHA256] {
				return &PreconditionError{Reason: "only a configured final suite without a mandatory task deferral can be excused"}
			}
			if !slices.ContainsFunc(latest.Results, func(result models.DeferredValidationResult) bool { return excuse.Matches(*latest, result) }) {
				return &PreconditionError{Reason: "exception requires the complete failed result and its exact output digest"}
			}
			outputs := openDeferredValidationOutputs(projectRoot)
			if outputs == nil {
				return &PreconditionError{Reason: "retained suite output is unavailable"}
			}
			if _, err := outputs.Read(excuse.OutputSHA256, 0, 1); err != nil {
				return &PreconditionError{Reason: fmt.Sprintf("cannot verify retained suite output with %s", brand.Command("tool-result", "read"))}
			}
			if !slices.Contains(ledger.ExcusedFailures, excuse) {
				previous := db.CloneState(state)
				ledger.ExcusedFailures = append(ledger.ExcusedFailures, excuse)
				return validateIntegrationLifecycleTransition(previous, state)
			}
			return nil
		})
	})
}

func (set integrationValidationCommands) finalSuiteDigests() []string {
	return slices.Sorted(maps.Keys(set.final))
}
