# ADR-0269: Check and Watch a Provider Switch

## Status

ACCEPTED — 2026-12-28. Extends ADR-0167.

## Context

`models.yaml` is read at every agent start, so editing it changes a role's
provider in the middle of a run (ADR-0167). Nothing checked the new provider.
Reviewers switched to a CLI that was not installed, or not signed in, never took
the waiting reviews, and no alert named the cause: the work was claimable, the
file was valid, and each failed start looked like an ordinary one.

`init` refuses a default CLI that is not on `PATH`, but a run outlives its init,
and an executable on `PATH` can still be signed out or blocked.

## Decision

**One command changes a provider during a run.** `switch-provider` changes one
`models.yaml` entry. First it runs a preflight on this host: launch environment,
executables, provider block, sign-in, one minimal call. A failed check is named
and nothing changes. `repair-agent-pool --cli` runs the same preflight before it
puts a role on a CLI the role does not select. `models.yaml` stays the only
selection that agents read.

**Only an answer proves a provider.** The minimal call goes through the launch
path of a session, with the arguments and the filtered environment an agent gets,
and asks for two random numbers joined in the other order. An echo, a login screen
or an empty output with exit 0 does not pass. The call obeys the quota lifecycle:
it is the recovery probe when one is due. Its output is read in memory and
dropped: unlike a session, it keeps no log. A refusal holds a check, a fixed code
and an exit code.

**A switch is watched, whoever made it.** The watcher compares each reviewer
entry with its own record, so it also sees an edit made by hand. A first record is
a baseline, not a switch. Two questions stay open after a switch:

- Do its reviewers claim? `SWITCHED PROVIDER NOT CLAIMING` is raised when a
  matching review waited one reviewer poll interval without any claim since the
  switch. Any claim answers it, even one released or rejected.
- Do its sessions start? `SWITCHED PROVIDER FAILING` is raised when a session of
  the new selection failed and none was answered since.

They are separate because a claim comes before the session. A signed-out
provider claims, fails and releases, over and over; and one reviewer's failed
session does not undo another's claim. A start refused by a halt, a lock, a quota
block or a lost claim is coordination, and is not evidence.

**Claims carry their provenance.** History named only the agent, whose provider
can change under the same ID. The `claimed` event of a review now holds role,
provider, model, slot and the time of the assignment itself. The event's own time
is taken before the claim waits for locks and validation, so it can precede a
switch that the claim follows.

**Publication survives a crash.** `switch-provider` writes a pending switch with
its time, then `models.yaml`, then the finished record, under one lock. The next
holder of the lock decides from `models.yaml` whether the switch happened. It uses
the recorded time, so a claim made in between still counts.

## Consequences

- An edit by hand still works and is not refused; the alert says that it was not
  preflighted.
- The alert is a warning about what was observed. A start slower than one poll
  interval raises it early, once.
- A doer switch is checked by the command but not watched: a doer that cannot
  start already raises `MISSING ROLE` or `AUTO REPAIR FAILED`.
- Running agents keep their provider. An idle reviewer on the old one can hold the
  role's only slot; the alert names it.
- `.liza/` gains two small files whose size depends on the number of roles and
  selections, not on the number of switches or sessions.

## Alternatives rejected

- **Refuse an unchecked edit at agent start.** It would run a paid call at every
  start, and stop a run whose provider works.
- **Infer the provider of a claim from the agent table.** The row is replaced when
  the ID registers again, and removed when the agent leaves.
- **One alert closed by a successful review.** A long first review would keep it
  open, and a released claim would reopen it.
