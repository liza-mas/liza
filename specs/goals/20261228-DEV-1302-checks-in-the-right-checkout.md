# Tie the checks an agent runs itself to its worktree and commit

Status: implemented, against `main`.
Changed: `internal/shellwrite/calls.go`, `internal/ops/direct_check*.go`,
`internal/git/working_content.go`, the write-gate command, the provider launch
environment, the submission, resubmission and verdict results, and the doer and
reviewer prompts.
Protocol: [Checks the Session Starts Itself](../protocols/task-lifecycle.md#checks-the-session-starts-itself).
Decision: [ADR-0271](../architecture/ADR/0271-tie-direct-checks-to-their-checkout-and-commit.md).

## Problem

Sessions start in the main checkout, so a relative test command there checked files
that were not the task's, and its failures were taken for the candidate's. A result
could also be quoted after an edit or a rebase had changed the files it ran on.

## Outcome

- Where the provider has pre-tool hooks, a declared check aimed at the main checkout
  or at another task's worktree is refused before it runs, for doers and reviewers.
- Each other check is recorded with its directory and the files it would see.
- Submission, resubmission and verdict list the checks that do not describe the
  commit in question, and the verdict's history keeps that list.
- The engine credits none of them: acceptance receipts stay the only proof.

## Acceptance

- Relative commands, working-directory arguments, `cd`, tool directory options and
  engine wrappers resolve to the checkout they act on
  (`internal/shellwrite/calls_test.go`, `internal/ops/direct_check_test.go`).
- A check from the main checkout is refused; reads, git, lifecycle commands and
  checks of a copy outside the project run.
- After an edit or a rebase that changes files, earlier checks are listed as stale,
  also when the same command is attempted again
  (`internal/ops/direct_check_record_test.go`).

## Not in scope

Results of the checks, checks no task declares, and providers without pre-tool
hooks.
