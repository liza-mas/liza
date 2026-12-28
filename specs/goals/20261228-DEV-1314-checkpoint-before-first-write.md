# Require a current claim and checkpoint before the first write of every iteration

Status: implemented, against `main`.
Changed: `internal/ops/write_boundary.go`, `claim_checkpoint.go`,
`set_aside_drafts.go`, `released_work.go`, `worktree_write_gate.go`, `internal/shellwrite/`,
`internal/git/surviving_changes.go`, `path_versions.go`, `index_entry.go`, the claim and submission paths, the provider
hook configurations, the writer prompts and the multi-agent contract.
Protocol: [Checkpoint Before the First Write](../protocols/task-lifecycle.md#checkpoint-before-the-first-write).
Decision: [ADR-0268](../architecture/ADR/0268-bind-writes-to-a-checkpoint-of-the-current-claim.md).

## Problem

Doers edited before declaring what they would edit. Nothing stopped them:
submission accepted any checkpoint in the task's history, including one written
after the edit or under an earlier claim, and the prompts called the checkpoint
a submission requirement.

## Outcome

- A checkpoint counts only for the claim it was written in, and covers nothing
  written after that claim ended.
- Where the provider has pre-tool hooks, an edit, patch or shell write no current
  checkpoint declares is refused before it runs.
- An undeclared change that survives is refused at the next checkpoint, claim and
  submission, with a recovery that keeps every version.
- The order of the first write and the checkpoint is recorded per claim.
- Every writer role is told to write the checkpoint before the first edit.

## Acceptance

- Shell writes and native edits are refused without a current checkpoint after a
  fresh claim, interruption, failed reclaim, rejection, supersession and attempt
  rollover (`internal/ops/worktree_write_gate_test.go`, `write_boundary_test.go`).
- However a claim ends, the next one adopts the work it left and refuses a later
  edit, also of a declared file (`internal/ops/released_work_test.go`).
- Reading, checks, ignored output and scratch files outside worktrees need none.
- A first claim that loses the race with an unrelated merge, then retries, is not
  authorized by an earlier claim's checkpoint.
- The rendered prompts of all seven writer roles carry the instruction
  (`internal/agent/prompt_checkpoint_first_test.go`).

## Not in scope

Writes to the main checkout, reviewer visibility, and preventing writes the
command does not show, which are detected instead (see `TECH_DEBT.md`).
