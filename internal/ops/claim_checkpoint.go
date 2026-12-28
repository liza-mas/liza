package ops

import (
	"path"
	"path/filepath"
	"strings"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
)

// historyExtraAssignedTo names, on an unblocked entry, the doer the unblock
// assigned directly.
const historyExtraAssignedTo = "assigned_to"

// claimsForDoer reports whether an entry assigns the task to agentID: a claim
// it made, or an unblock that assigned the task to it.
func claimsForDoer(entry models.TaskHistoryEntry, agentID string) bool {
	switch entry.Event {
	case models.TaskEventClaimed, models.TaskEventClaimedForIntegrationFix,
		models.TaskEventReclaimedAfterRejection, models.TaskEventReassignedAfterRejection:
		return entry.Agent != nil && *entry.Agent == agentID
	case models.TaskEventUnblocked:
		assigned, _ := entry.Extra[historyExtraAssignedTo].(string)
		return assigned == agentID
	}
	return false
}

// CurrentCheckpoints returns the pre-execution checkpoints agentID wrote since
// its latest claim of the task, oldest first. A checkpoint of an earlier claim
// authorizes nothing in this one. Resuming an owned task or a handoff keeps the
// claim, and with it the checkpoints.
func CurrentCheckpoints(history []models.TaskHistoryEntry, agentID string) []models.TaskHistoryEntry {
	var current []models.TaskHistoryEntry
	if agentID == "" {
		return nil
	}
	for _, entry := range history {
		switch {
		case claimsForDoer(entry, agentID):
			current = nil
		case entry.Event == models.TaskEventPreExecutionCheckpoint && entry.Agent != nil && *entry.Agent == agentID:
			current = append(current, entry)
		}
	}
	return current
}

// HasCurrentCheckpoint reports whether agentID checkpointed its current claim.
func HasCurrentCheckpoint(history []models.TaskHistoryEntry, agentID string) bool {
	return len(CurrentCheckpoints(history, agentID)) > 0
}

// checkpointFiles returns the files a checkpoint declares: files_to_modify and
// the files of its scope extensions, before or after a YAML round trip.
func checkpointFiles(entry models.TaskHistoryEntry) []string {
	var files []string
	switch declared := entry.Extra["files_to_modify"].(type) {
	case []string:
		files = append(files, declared...)
	case []any:
		for _, item := range declared {
			if file, ok := item.(string); ok {
				files = append(files, file)
			}
		}
	}
	switch extensions := entry.Extra["scope_extensions"].(type) {
	case []map[string]string:
		for _, extension := range extensions {
			files = append(files, extension["file"])
		}
	case []any:
		for _, item := range extensions {
			if extension, ok := item.(map[string]any); ok {
				file, _ := extension["file"].(string)
				files = append(files, file)
			}
		}
	}
	return files
}

// CheckpointsCover reports whether any of the checkpoints declares the
// worktree-relative file: by its path, by a directory above it, or by a glob
// whose wildcards stay within one path segment.
func CheckpointsCover(checkpoints []models.TaskHistoryEntry, taskID, file string) bool {
	for _, checkpoint := range checkpoints {
		for _, declared := range checkpointFiles(checkpoint) {
			if declarationCovers(declared, taskID, file) {
				return true
			}
		}
	}
	return false
}

// relativeDeclaration returns a declared path relative to the worktree, or ""
// when it names no part of it.
func relativeDeclaration(declared, taskID string) string {
	declared = filepath.ToSlash(strings.TrimSpace(declared))
	// Agents also write the path with its worktree prefix, absolute or not.
	if _, relative, ok := strings.Cut(declared, paths.WorktreesDirName+"/"+taskID+"/"); ok {
		declared = relative
	}
	declared = strings.TrimSuffix(declared, "/**")
	if declared == "" || path.IsAbs(declared) {
		return ""
	}
	declared = path.Clean(declared)
	// The whole worktree is not a declaration of what will change.
	if declared == "." || declared == ".." || strings.HasPrefix(declared, "../") {
		return ""
	}
	return declared
}

func declarationCovers(declared, taskID, file string) bool {
	if declared = relativeDeclaration(declared, taskID); declared == "" {
		return false
	}
	if file == declared || strings.HasPrefix(file, declared+"/") {
		return true
	}
	matched, err := path.Match(declared, file)
	return err == nil && matched
}
