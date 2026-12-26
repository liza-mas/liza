package commands

import (
	"fmt"
	"path/filepath"
	"time"

	"github.com/liza-mas/liza/internal/alerts"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/procscan"
)

// checkProcessesInRemovedWorktrees reports the commands a session's end could
// not stop, such as those of a killed supervisor. It only reports them: a
// working directory does not tell who started a process.
func checkProcessesInRemovedWorktrees(projectRoot string) []Alert {
	if projectRoot == "" {
		return nil
	}
	// An unreadable process table is no evidence of a leftover.
	found, _ := procscan.FindRemovedWorktreeProcesses(filepath.Join(projectRoot, paths.WorktreesDirName))
	now := time.Now().UTC()
	raised := make([]Alert, 0, len(found))
	for _, process := range found {
		raised = append(raised, Alert{
			Timestamp: now,
			Level:     AlertLevelWarning,
			Category:  alerts.CategoryRemovedWorktreeProcess.String(),
			// The message is the alert's freshness key: a value that changes
			// between checks, such as memory or age, would resolve it early. A
			// process seldom renames itself, so its name is worth that risk.
			Message: fmt.Sprintf("process %d (%s) still runs in the removed worktree of %s, and nothing will stop it. See its age, memory and command with: ps -o pid,ppid,etime,rss,args -p %d. Stop it if it is a leftover",
				process.PID, process.Name, process.TaskID, process.PID),
			// A reused PID is another process.
			Identity: fmt.Sprintf("%d|%d", process.PID, process.StartTicks),
		})
	}
	return raised
}
