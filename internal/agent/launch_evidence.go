package agent

import (
	"errors"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/providersignal"
	"github.com/liza-mas/liza/internal/rolemodels"
	"github.com/liza-mas/liza/internal/roles"
	"github.com/liza-mas/liza/internal/sessionvalidation"
)

// launchFailure names why this run shows that the provider could not work, or
// is empty: a session we ended, or a start a gate refused (halt, contention,
// quota admission, lost ownership), says nothing about the provider.
func (l *sessionLaunch) launchFailure(run sessionRun, cliName string) providersignal.LaunchFailureCode {
	refused := !l.startAttempted && l.launchErr != nil
	switch {
	case refused || run.stoppedByUs():
		return ""
	case !l.startAttempted && run.err != nil:
		var failure *sessionvalidation.Error
		if errors.As(run.err, &failure) && failure.Code == sessionvalidation.CodeExecutableMissing {
			return providersignal.LaunchExecutableMissing
		}
		return providersignal.LaunchNotBuilt
	case l.startAttempted && l.launchErr != nil:
		return providersignal.LaunchStartFailed
	case !run.crashed():
		return ""
	}
	output := run.result.Output
	switch {
	case providersignal.DetectQuotaExhaustion(output, cliName) != nil:
		return providersignal.LaunchQuotaExhausted
	case providersignal.DetectProviderUnavailable(output, cliName) != nil:
		return providersignal.LaunchProviderUnavailable
	case run.result.PolicyRefusal != "", refusedForSize(cliName, output, run.lastDiagnostic()):
		return ""
	default:
		return providersignal.LaunchSessionCrashed
	}
}

// recordReviewerLaunch keeps how a reviewer's session on its provider ended.
// The record is evidence for the watcher, never a reason to fail the session.
func recordReviewerLaunch(config SupervisorConfig, failure providersignal.LaunchFailureCode, answered bool, at time.Time) {
	if failure == "" && !answered || !isReviewerRole(config) {
		return
	}
	entry := rolemodels.Entry{CLI: strings.TrimSpace(config.CLIName), Model: strings.TrimSpace(config.Model)}
	var err error
	if answered {
		err = providersignal.RecordReviewerLaunchAnswer(config.ProjectRoot, config.Role, entry, at)
	} else {
		err = providersignal.RecordReviewerLaunchFailure(config.ProjectRoot, config.Role, entry, failure, at)
	}
	if err != nil {
		GetLogger().Warn("Failed to record how the reviewer's session launch ended", "error", err, "agent_id", config.AgentID, "provider", config.CLIName)
	}
}

func isReviewerRole(config SupervisorConfig) bool {
	resolver, err := ops.LoadResolverForModels(config.ProjectRoot)
	if err != nil {
		return false
	}
	roleType, err := resolver.RoleType(config.Role)
	return err == nil && roleType == roles.RoleTypeReviewer
}
