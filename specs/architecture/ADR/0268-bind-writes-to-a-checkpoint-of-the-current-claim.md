# 268 - Bind Writes to a Checkpoint of the Current Claim

## Status

ACCEPTED.

## Context

A doer must declare intent, files and validation before it edits. The engine
only asked, at submission, whether the task had a checkpoint, and any checkpoint
of its history answered: one written before a rejection, by another agent, or
after the edit it was meant to precede. Prompts said "REQUIRED before
submission". In one run, seven drafts existed before the checkpoint that
declared them, and a claim could adopt an earlier session's draft into a commit
without anyone having declared it.

A pre-tool hook alone cannot close this. It sees a command, not what a script
does, and not every provider has one. State alone cannot either: it sees what
survives, too late to stop it.

## Decision

**A checkpoint is current when its agent wrote it after its own latest claim of
the task.** Claim, reclaim after a rejection, attempt rollover and direct
assignment each need a new one. A checkpoint limits what is written; it never
widens the task's scope, which `scope_extensions` still declare ([ADR-0206](0206-in-task-scope-exceptions.md)).

**It covers nothing written after its claim ended.** Whatever ends an executing
claim (session exit, block, halt, recovery, a conflicting submission, a takeover)
records in `released` the commit and the uncommitted versions the declared files
then held. The next claim adopts a declared file only in one of those versions
or its expected one. The record follows the engine's own adoption and rebase,
and a repair the engine asked an operator to make by hand. Reading it never
prevents a release: without a record, surviving work is refused, not guessed.

**The engine keeps the last content authorized without a checkpoint.**
`write_boundary` on the task holds the commit, and a digest of each path left
uncommitted, at the claim or the last submission. What each path should hold is
the merge of that commit with the integration commits HEAD contains, so upstream
movement is not the doer's change and an extra line in a file upstream also
changed is. A path that differs in HEAD, index or working tree must be declared
by a current checkpoint. A claim that would start with more than 500 uncommitted
paths is refused until the generated ones are ignored: with no baseline, nothing
could be checked.

**Three gates apply that rule.** A claim of an existing worktree with undeclared
changes blocks the task and changes nothing. `write-checkpoint` refuses, since
declaring a file after writing it would only record the wrong order. Submission,
and `check-submission`, refuse with `checkpoint_coverage`.

**Recovery never picks a version.** `write-checkpoint --set-aside-drafts` moves
undeclared files to `set-aside/<task>/` in the project's runtime directory,
restores the paths and writes the checkpoint, only when each path has one
version to keep. Anything else is refused untouched: a committed change has a
documented route, the rest goes to an operator. It rechecks session and claim
once admitted to change the worktree, and replaces an index entry under git's
index lock, only while it is the version that was moved. The engine never deletes
set-aside files.

**A hook stops what it can recognize.** Where the provider has pre-tool hooks,
`hook-write-gate` refuses a doer's edit, patch or shell write in a task worktree
that no current checkpoint declares, and any write to a worktree the agent does
not hold or by a session another one replaced. Reads, ignored files and paths
outside worktrees pass. A named target is judged by itself: a directory above a
declared file may be created, not moved or removed, and a write through a link is
judged at the file it reaches. A git command that names no file, such as a
rebase, needs only a current checkpoint. Shell commands are parsed, not matched;
a word it cannot resolve is let through, because a false refusal stops work while
the engine still detects the surviving change.

**The record says what was seen.** `first_allowed_attempt` is a write the hook
let through and `first_observed_change` a change the engine found, covered or not;
neither is called the other. `first_undeclared_change` is the first one nothing
covered. The first checkpoint is `order: clean` only when nothing
undeclared was observed before it, otherwise `recovered`. The next claim or
submission moves this to its history entry as `write_evidence`.

## Consequences

- An earlier claim's checkpoint cannot authorize a write, on a retry included.
- **Prevention is narrower than detection.** A script whose writes the command
  does not show, and any write on a provider without the hook, is refused at the
  next checkpoint, claim or submission instead of stopped. A change made and
  undone in between is never seen. This was accepted by the human on 2026-12-28.
- That acceptance covers later detection, not none. The one claim left unchecked
  is that of a task claimed by an earlier version, until its next claim or
  submission.
- A setup command that generates many files git does not ignore stops claims
  until an ignore rule covers them.
- An edit made between a session's death and the takeover of its claim cannot be
  told from the session's own.
- Installed projects get the hook with their next `init` or refresh; the engine's
  gates apply at once.
- A doer that needs an undeclared file writes a second checkpoint. That is the
  intended cost.

## Alternatives Considered

- **Prompt wording only.** The wording was one cause, but nothing would show
  whether it is followed.
- **Read-only worktrees until the checkpoint.** Builds and tests write there, and
  file modes do not hold against the owner.
- **Exempt every file integration changed.** Simple, and it hides an undeclared
  edit to exactly the files most likely to conflict.
- **Set drafts aside automatically at claim.** A failure between the move and the
  assignment could lose the record of where they went.
