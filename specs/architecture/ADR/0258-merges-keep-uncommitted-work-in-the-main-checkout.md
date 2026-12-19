# ADR-0258: Merges Keep Uncommitted Work in the Main Checkout

## Status

ACCEPTED — 2026-12-19 (issue 225). Extends
[ADR-0112](0112-serialize-integration-working-tree-mutations.md).

## Context

A merge advances the integration ref without a working tree, then syncs the merged
paths into the main checkout so the integration script runs on the result, and
restores them when another branch is checked out. Both steps used forced writes. An
operator's uncommitted work at a merged path, or in the way of one, was lost without
a message, on successful merges and on rollbacks.

## Decision

The main checkout belongs to the operator. A merge replaces content there only when
git proves it is a committed version the merge knows, and undoes only what it
recorded doing.

- Any other path is left alone, and named in the alerts log (`MERGE KEPT LOCAL
  CHANGES`), the merge's log and its warnings. The merge goes on.
- When the integration branch itself is checked out, the index entry of an unstaged
  edit follows the branch while the file stays. Otherwise the operator's next commit
  of anything else would silently undo the merge at that path.
- A rollback rewinds the ref first, then restores to `HEAD`, on any checkout.

The exact rules are on `SyncMergedFiles` and `RestoreSyncedFiles`
(`internal/git/checkout_sync.go`).

## Consequences

- Operators can work in the main checkout while agents merge.
- With a path left alone, the integration script tests a mixed tree and can pass or
  fail wrongly. The alert and the integration failure detail say so; `TECH_DEBT.md`
  holds the payback.
- With another branch checked out, a path staged at exactly the integration branch's
  previous version is restored to `HEAD`: an overlapping or interrupted merge leaves
  the same state. The content is committed on integration, and the log names the path.
- A resumed merge has no record of its first run's sync. If it then rolls back, a file
  the operator already held at exactly the merged version is replaced; the content is
  in the merge commit.
- A file saved between the check and the write can still be lost, as with `git merge`.

## Alternatives Considered

- **Refuse the merge**, as `git merge` does. One uncommitted edit would stall every
  agent's merge of that path.
- **Run the integration script in an isolated worktree** (ADR-0112, option 3). It
  removes the sync only when another branch is checked out, and needs the script's
  environment provisioned. It remains the payback for the mixed tree.
- **Set the operator's changes aside and put them back.** Their files would disappear
  for the length of the test run, and a crash in it would leave them hidden.
