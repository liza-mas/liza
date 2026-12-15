package ops

import (
	"fmt"
	"slices"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
)

// cleanupPredecessorBranches deletes branches of superseded predecessor tasks
// once all their successors have reached terminal status. This is called after
// any terminal transition (merge, cancel, supersede) to check whether the
// transitioning task was the last active successor of a superseded predecessor.
//
// No state mutation — branch-only cleanup. All errors are non-fatal warnings.
// It reads a lock-free snapshot: it runs inside the halt fence, which takes no
// state lock, and a terminal successor stays terminal, so a snapshot older than
// the caller's commit can only keep a branch.
func cleanupPredecessorBranches(bb *db.Blackboard, gw *git.Git, taskID string, retainedTips ...map[string]string) []string {
	var warnings []string
	retained := len(retainedTips) > 0
	var expectedTips map[string]string
	if retained {
		expectedTips = retainedTips[0]
	}

	state, err := bb.ReadSnapshot()
	if err != nil {
		warnings = append(warnings, fmt.Sprintf("predecessor cleanup: failed to read state: %v", err))
		return warnings
	}

	for i := range state.Tasks {
		predecessor := &state.Tasks[i]
		if predecessor.Status != models.TaskStatusSuperseded {
			continue
		}
		if !slices.Contains(predecessor.SupersededBy, taskID) {
			continue
		}

		// Check if all successors are terminal
		allTerminal := true
		for _, successorID := range predecessor.SupersededBy {
			successor := state.FindTask(successorID)
			if successor == nil {
				// Unresolved successor — treat as not terminal to be safe
				warnings = append(warnings, fmt.Sprintf("predecessor cleanup: successor %s of predecessor %s not found in state", successorID, predecessor.ID))
				allTerminal = false
				break
			}
			if !successor.Status.IsTerminal() {
				allTerminal = false
				break
			}
		}

		if !allTerminal {
			continue
		}

		// All successors terminal — delete predecessor's branch
		branchName := paths.TaskBranchPrefix + predecessor.ID
		exists, err := gw.BranchExists(branchName)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("predecessor cleanup: failed to check branch %s: %v", branchName, err))
			continue
		}
		if exists {
			if retained {
				expected, ok := expectedTips[branchName]
				if !ok || expected == "" {
					warnings = append(warnings, fmt.Sprintf("predecessor cleanup: kept branch %s because its tip was not captured", branchName))
					continue
				}
				actual, readErr := gw.GetCommitSHA("refs/heads/" + branchName)
				if readErr != nil || actual != expected {
					warnings = append(warnings, fmt.Sprintf("predecessor cleanup: kept branch %s because its tip is unreadable or moved", branchName))
					continue
				}
				if err := gw.DeleteBranchIfMatches(branchName, expected); err != nil {
					warnings = append(warnings, fmt.Sprintf("predecessor cleanup: kept branch %s: %v", branchName, err))
				}
				continue
			}
			if err := gw.DeleteBranch(branchName); err != nil {
				warnings = append(warnings, fmt.Sprintf("predecessor cleanup: failed to delete branch %s: %v", branchName, err))
			}
		}
	}

	return warnings
}
