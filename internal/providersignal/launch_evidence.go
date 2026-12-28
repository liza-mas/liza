package providersignal

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/liza-mas/liza/internal/atomicfile"
	"github.com/liza-mas/liza/internal/filelock"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/rolemodels"
)

// Launch evidence is what the last sessions of a reviewer selection proved: a
// failed launch, or a provider answer. It is kept per role, provider and model,
// so a doer or another model on the same provider says nothing about it. The
// watcher reads it to tell a switched provider that fails from one that works.

// launchEvidenceFile names the record in the project directory.
const launchEvidenceFile = "reviewer-launches.json"

// LaunchFailureCode is the fixed name of a failed launch, the only description
// of it that is stored.
type LaunchFailureCode string

// Launch failure codes.
const (
	LaunchNotPrepared         LaunchFailureCode = "environment_unavailable"
	LaunchNotBuilt            LaunchFailureCode = "launch_unavailable"
	LaunchExecutableMissing   LaunchFailureCode = "executable_missing"
	LaunchStartFailed         LaunchFailureCode = "start_failed"
	LaunchQuotaExhausted      LaunchFailureCode = "provider_quota_exhausted"
	LaunchProviderUnavailable LaunchFailureCode = "provider_unavailable"
	LaunchSessionCrashed      LaunchFailureCode = "session_crashed"
)

// LaunchEvidence is the latest failure and the latest answer of one selection.
type LaunchEvidence struct {
	Role       string            `json:"role"`
	Provider   string            `json:"provider"`
	Model      string            `json:"model,omitempty"`
	FailedAt   time.Time         `json:"failed_at,omitzero"`
	FailedCode LaunchFailureCode `json:"failed_code,omitempty"`
	AnsweredAt time.Time         `json:"answered_at,omitzero"`
}

func (e LaunchEvidence) of(role string, entry rolemodels.Entry) bool {
	return e.Role == role && entry.Matches(e.Provider, e.Model)
}

func launchEvidencePath(projectRoot string) string {
	return filepath.Join(paths.New(projectRoot).LizaDir(), launchEvidenceFile)
}

func readLaunchEvidence(projectRoot string) ([]LaunchEvidence, error) {
	data, err := os.ReadFile(launchEvidencePath(projectRoot))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var evidence []LaunchEvidence
	if err := json.Unmarshal(data, &evidence); err != nil {
		return nil, fmt.Errorf("parse %s: %w", launchEvidenceFile, err)
	}
	return evidence, nil
}

// ReviewerLaunchEvidence returns what is recorded for role's agents on entry;
// the zero value when nothing is.
func ReviewerLaunchEvidence(projectRoot, role string, entry rolemodels.Entry) (LaunchEvidence, error) {
	evidence, err := readLaunchEvidence(projectRoot)
	if err != nil {
		return LaunchEvidence{}, err
	}
	for _, e := range evidence {
		if e.of(role, entry) {
			return e, nil
		}
	}
	return LaunchEvidence{}, nil
}

// RecordReviewerLaunchFailure records that a session of role on entry failed.
func RecordReviewerLaunchFailure(projectRoot, role string, entry rolemodels.Entry, code LaunchFailureCode, at time.Time) error {
	return updateLaunchEvidence(projectRoot, role, entry, func(e *LaunchEvidence) {
		if at.After(e.FailedAt) {
			e.FailedAt, e.FailedCode = at.UTC(), code
		}
	})
}

// RecordReviewerLaunchAnswer records that the provider answered a session of
// role on entry.
func RecordReviewerLaunchAnswer(projectRoot, role string, entry rolemodels.Entry, at time.Time) error {
	return updateLaunchEvidence(projectRoot, role, entry, func(e *LaunchEvidence) {
		if at.After(e.AnsweredAt) {
			e.AnsweredAt = at.UTC()
		}
	})
}

// updateLaunchEvidence applies change to one selection's record. A record that
// cannot be parsed is started again: it only delays an alert to the next
// session.
func updateLaunchEvidence(projectRoot, role string, entry rolemodels.Entry, change func(*LaunchEvidence)) error {
	path := launchEvidencePath(projectRoot)
	return filelock.New(path).WithLockOperation("reviewer-launch-evidence", func() error {
		evidence, _ := readLaunchEvidence(projectRoot)
		i := slices.IndexFunc(evidence, func(e LaunchEvidence) bool { return e.of(role, entry) })
		if i < 0 {
			evidence = append(evidence, LaunchEvidence{Role: role, Provider: entry.CLI, Model: entry.Model})
			i = len(evidence) - 1
		}
		change(&evidence[i])
		data, err := json.MarshalIndent(evidence, "", "  ")
		if err != nil {
			return err
		}
		return atomicfile.Write(path, append(data, '\n'))
	})
}
