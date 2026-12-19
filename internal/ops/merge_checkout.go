package ops

import (
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/liza-mas/liza/internal/alerts"
	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/paths"
)

const (
	// mergeKeptChangesAlertCategory is the alert category of merged paths that
	// a merge left alone in the main checkout.
	mergeKeptChangesAlertCategory = "MERGE KEPT LOCAL CHANGES"
	// maxReportedPaths bounds how many paths one message names.
	maxReportedPaths = 20
)

// syncCheckout brings the main checkout to the merge this invocation just
// published, and reports the merged paths it left alone. The caller holds the
// integration mutation lock.
func (m *mergeInvocation) syncCheckout() error {
	synced, err := m.git.SyncMergedFiles(m.outcome.preMergeHEAD, m.outcome.mergeCommit)
	if m.outcome.preMergeHEAD != m.outcome.mergeCommit {
		m.synced = &synced
	}
	m.keptPaths = synced.Kept
	if len(synced.Adopted) > 0 {
		log.Printf("wt-merge %s: replaced the integration branch's previous version, staged in the main checkout, at: %s", m.taskID, listPaths(synced.Adopted))
	}
	if len(synced.Kept) > 0 {
		message := fmt.Sprintf("merge of %s left these paths of the main checkout as they were, because they hold uncommitted changes: %s. Integration tests run against them as they are.",
			m.taskID, listPaths(synced.Kept))
		if synced.BranchMoved {
			message += fmt.Sprintf(" %s is checked out and already contains the merge: unless it is rolled back, committing those paths as they are undoes it there. Compare with git diff HEAD first.", m.integrationBranch)
		}
		m.reportKept(message)
	}
	return err
}

// restoreToHead returns the step that undoes the merge's sync in the main
// checkout; the caller runs it under the integration mutation lock. A resumed
// merge has no record of the sync, so every path of the merge counts as synced:
// that is what cleans up after a merge that died before its own restore.
func (m *mergeInvocation) restoreToHead(baseline, mergeCommit string) func() error {
	return func() error {
		record := m.synced
		if record == nil {
			changed, err := m.git.ChangedPaths(baseline, mergeCommit)
			if err != nil {
				return err
			}
			record = &git.CheckoutSync{Moved: changed}
		}
		restored, err := m.git.RestoreSyncedFiles(*record, mergeCommit, m.integrationRef, "HEAD")
		if m.synced == nil && len(restored.Moved) > 0 {
			log.Printf("wt-merge %s: resumed merge returned these main checkout paths to HEAD: %s", m.taskID, listPaths(restored.Moved))
		}
		if len(restored.Kept) > 0 {
			m.reportKept(fmt.Sprintf("merge of %s did not return these paths of the main checkout to HEAD, because they changed while it ran: %s",
				m.taskID, listPaths(restored.Kept)))
		}
		return err
	}
}

// reportKept tells the operator about paths a merge left alone: in the log, in
// the alerts log, and in the result's warnings when the merge succeeds.
func (m *mergeInvocation) reportKept(message string) {
	m.warnings = append(m.warnings, message)
	log.Printf("wt-merge %s: WARNING — %s", m.taskID, message)
	if err := alerts.Write(paths.New(m.projectRoot).AlertsLogPath(), alerts.Alert{
		Timestamp: time.Now().UTC(), Level: alerts.AlertLevelWarning, Category: mergeKeptChangesAlertCategory, Message: message,
	}); err != nil {
		log.Printf("wt-merge %s: WARNING — failed to write alert: %v", m.taskID, err)
	}
}

// mixedTreeDetail qualifies an integration test failure: the tests ran against
// the operator's version of the paths the merge left alone.
func (m *mergeInvocation) mixedTreeDetail() string {
	if m.synced == nil {
		return "the resumed merge could not verify that the tested checkout matched the merged tree"
	}
	if len(m.keptPaths) == 0 {
		return ""
	}
	return "integration tests ran against uncommitted changes in the main checkout, not the merged version, at: " + listPaths(m.keptPaths)
}

// listPaths joins names for one log line, quoting any that would not stay on it.
func listPaths(names []string) string {
	shown := names[:min(len(names), maxReportedPaths)]
	quoted := make([]string, len(shown))
	for i, name := range shown {
		quoted[i] = name
		if strings.ContainsFunc(name, unicode.IsControl) {
			quoted[i] = strconv.Quote(name)
		}
	}
	list := strings.Join(quoted, ", ")
	if extra := len(names) - len(shown); extra > 0 {
		list += fmt.Sprintf(" and %d more", extra)
	}
	return list
}
