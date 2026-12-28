package ops

import (
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/alerts"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/runreport"
)

// The run report recognizes a failing command by the text of its alerts. This
// builds that text the way the runner does, so rewording it fails here.
func TestRunReportReadsTheRunnersAlertText(t *testing.T) {
	t.Parallel()
	const command = `sh -c 'echo "a b" && exit 1'`
	batch := models.DeferredValidationBatch{ID: 7, Commit: "abc", Results: []models.DeferredValidationResult{{Command: command, CommandSHA256: "digest"}}}
	var seen string
	for _, culprit := range []models.DeferredValidationCulprit{
		{CommandSHA256: "digest", Unattributed: true, Reason: "setup_unavailable at def"},
		{CommandSHA256: "digest", TaskID: "task-1", MergeCommit: "def"},
	} {
		for _, prefix := range []string{"", "deferred-validation-7-1 — "} {
			line := alerts.Alert{Timestamp: time.Now(), Level: alerts.AlertLevelCritical, Category: deferredValidationAlertCategory,
				Message: prefix + deferredCulpritSummary(batch, culprit)}.String()
			id, quoted, ok := runreport.AlertedFailure(line)
			if !ok || id != 7 || (seen != "" && quoted != seen) {
				t.Errorf("read %d, %s, %t from %q; want batch 7 and the same command as before", id, quoted, ok, line)
			}
			seen = quoted
		}
	}
}
