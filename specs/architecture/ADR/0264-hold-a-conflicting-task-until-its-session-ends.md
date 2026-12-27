# 264 - Hold a Conflicting Task Until Its Session Ends

## Status

ACCEPTED.

## Context

`submit-for-review` runs inside the doer's provider session. When its rebase met
a conflict, it moved the task to `INTEGRATION_FAILED` and released it at once.
The session was still running, in the task's worktree, and nothing told it to
stop: the result was `STATE_CHANGED` / `requery`, and the recovery hint asked it
to resolve the conflict and resubmit.

Another doer could claim the task seconds later. Two sessions then edited one
worktree, and one rebased over the other's work (issue #244). Reviewers already
had a watchdog that ends a turn whose claim is gone; doers had none.

## Decision

**A task whose submission met a conflict stays with the submitter until its
session ends.** The transition keeps `assigned_to`, the task lease, and the
submitter's `current_task` and registration lease. The submitter's status becomes
`WAITING`. The session's exit release clears the assignment. What is kept is a
hold for teardown, not permission to go on working.

**The hold is `current_task`, not `assigned_to`.** While a doer with a live
registration has an `INTEGRATION_FAILED` task as its `current_task`, no other
doer can claim that task, and it is not ready work for the role. `assigned_to`
does not decide, because after a post-review conflict it outlives the session.
It is kept because `recover-task` finds a running process through it.

**The submission tells its session to stop.** The result is
`ALREADY_TRANSITIONED` / `stop` with `effects=committed`.

**A supervisor ends a doer session that lost its task.** At each heartbeat
interval it checks whether another agent is assigned, or whether the session's
own submission met a conflict. The turn then ends as a lost claim, not a crash.
A task without an owner, or a state that cannot be read, is not a loss.

**An exit releases only the agent's own claim.** A session can outlive its
claim, so its exit leaves another doer's assignment alone.

**Any doer may still take the fix.** The claim clears the `current_task` of a
holder that is no longer live, in the same transaction.

## Consequences

- A session that ignores the result can still edit the worktree for up to one
  heartbeat interval, but nobody shares the worktree with it.
- A supervisor killed without cleanup holds the task until its registration
  expires. `recover-agent` clears it sooner. After expiry a claim is accepted
  without proof that the old process ended, as for any stranded claim.
- An interactive session has no watchdog. Its hold lasts until the human closes
  it, while its registration is live.
- The fix starts in a new session, without the submitter's context, as before.

## Alternatives Considered

- **Leave the fix with the submitting session.** It would save a session start.
  Conflicts come late in a session, though, and one that exited mid-fix would
  return the task to its initial status, where the preserved claim rebases,
  conflicts again and blocks. It would not end a session that lost its task any
  other way.
- **Only end the session.** It leaves up to one heartbeat interval of overlap.
- **Only refuse the claim.** The submitter could hold the task for the rest of
  its execution timeout.
