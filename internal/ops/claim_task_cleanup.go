package ops

import (
	"log"
)

// cleanupFailedClaim removes the worktree and branch this invocation created
// when the assignment failed. It never runs for resources the claim found
// already present, and it leaves a worktree alone when another claimer won.
// The removal is an attempt cleanup under the halt fence; the claim's task
// lock is held, as a rollover holds it. A halt retains it, and the replay
// removes them only while the task is still live, unassigned and records no
// worktree. Cleanup errors are logged as warnings; the returned claim error
// conveys the failure.
func (op *claimOperation) cleanupFailedClaim(worktreeCreated bool) {
	if !worktreeCreated {
		return
	}
	// Guard: if another claimer won (task status changed), the worktree
	// belongs to them — don't remove it. This prevents a race where a
	// losing claimer's cleanup deletes the worktree the winner depends on.
	// The read stays outside the fence, which holds no state lock.
	readState, readErr := op.bb.Read()
	if readErr != nil {
		log.Printf("WARNING: claim-task %s: cannot verify winner before cleanup: %v", op.taskID, readErr)
	} else if currentTask := readState.FindTask(op.taskID); currentTask != nil && currentTask.Status != op.taskStatus {
		log.Printf("claim-task %s: skipping worktree cleanup — another claimer won (status: %s)", op.taskID, currentTask.Status)
		return
	}
	_, warnings := runRepositoryEffects(op.bb, op.projectRoot, []repositoryEffect{{TaskID: op.taskID, Kind: repositoryEffectAttemptWorktree}})
	for _, warning := range warnings {
		log.Printf("WARNING: claim-task %s: cleanup after claim failure: %s", op.taskID, warning)
	}
}
