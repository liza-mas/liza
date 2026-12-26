# 263 - Block a Provider Whose Sessions Crash Alike

## Status

ACCEPTED. Extends ADR-0053.

## Context

A provider failure that a classifier recognises stops the provider's agents at
provider scope. One that no classifier recognises was handled per task and per
supervisor: each crash backs off its own supervisor (ADR-0053, 2026-10-23), five
crashes block the task, and pool repair keeps staffing the provider (issue 185).
With 14 supervisors on one provider, that is 14 failing claim cycles every five
minutes and a growing number of healthy tasks blocked, for one external fault.

Nothing could tell the difference, because crash evidence lived in each
supervisor's memory. Marking the agents degraded is no answer: they would leave
the capacity count and pool repair would replace them.

The provider quota block already has what such a stop needs: a launch gate, a
spawn gate, pool-repair and watcher handling, an expiry, and one recovery probe
elected across processes (issue 114).

## Decision

**Evidence is shared per provider, in a file.** `provider-crashes-<provider>.json`
holds the crashes of the last 15 minutes: agent, task, time, exit code and
failure id. It is written under the provider's lifecycle lock when a session is
settled, before its claim is released. It is not agent state: a crashing agent
stays capacity.

**A crash counts only if the provider session failed by itself.** A deadline,
watchdog, cancellation or lost review is ours; an exit 0 that did not finish is
charged to its task (issue 257); quota, unavailable and prompt-size failures are
recognised and keep their own path. An interactive session counts on the same
terms, but its output goes to the terminal, so only its exit code identifies the
failure and no classifier sees it.

**The same failure is an identifier, not a text.** It is a digest of the exit
code and the last diagnostic line, without the words that hold a digit (request
IDs, times, task IDs). The line can carry a secret, a user name or a path, so it
is never stored or shown: records and messages name the agents, whose masked
logs hold the wording.

**Three crashes alike, by two agents, on two work items, with no answered
session in between, block the provider.** A session without a task is its
agent's own work item. One crash-looping supervisor, or one bad task handed
between agents, never blocks. Any answered session on the provider forgets the
crashes before it. The numbers are constants: a wrong value costs one short hold.

**The block is the quota signal with a `cause: shared-crashes` line.** Every
existing gate, the expiry and the probe election apply unchanged. It never
replaces a block that still holds, and a recognised quota replaces it. Messages
say what was observed, that the cause is not known, when it lifts and which file
to delete. The file keeps its `provider-quota-exhausted-` name: it is an address
that every version reads, and an older binary treats it as a quota block.

**Recovery is probed, with a growing hold.** The first hold is 5 minutes. A probe
that fails the same way renews the block for twice as long, up to 30 minutes; a
probe that fails another way proves nothing and the next start probes again. An
answer lifts the block, whichever session got it: unlike a quota, one in-flight
session that finishes is direct proof. The answer must have ended after the
block was detected or renewed, at the record's one-second resolution, so a late
settlement never undoes a newer hold. It never touches a quota block.

**A probe never outlives its session.** Its lease lasts as long as its holder's
process, and a waiting supervisor lives on. So a start refused after its
admission gives the probe back, and a supervisor at its loop top, where it runs
no session, first drops any probe it still holds after a failed cleanup.

**Supervisors wait instead of ending.** They hold no claim, stay registered and
count as capacity. An exhausted quota ends them, because its reset can be days
away and pool repair restores them; here the cause is unknown and the hold short,
and a run without pool repair would otherwise never resume.

**A shared crash spends no loop budget.** This covers the crash that raises the
block and those that end under it or renew it; the ones before it were charged
when they happened. Whether a crash is shared is decided once, at settlement, and
travels with the turn: a block lifted or raised afterwards changes nothing. It is not charged to the task's crash count, and the
spinning charge taken before the launch is refunded, as for a start the gate
refused. A refund keeps earlier executions without progress, where a reset would
forget them. The orchestrator's own spinning count, which stops the system, is
refunded the same way.

## Consequences

Once two agents share an unrecognised failure, it stops them after three crashes
in all, plus the sessions already in flight. It then costs one session per hold,
and the run resumes by itself.

- **False positives.** A shared fault that is not the provider's, such as a
  broken CLI configuration, blocks the provider too. Stopping is still right, and
  the message claims no provider fault. If the provider does answer some
  sessions, the first answer lifts the block.
- **The probe is a real turn**, so recovery may be proven only when that turn
  ends (accepted in issue 114). In-flight answers can shorten this.
- **When a hold ends**, several waiting supervisors may each claim a task before
  one wins the probe. The others release it, uncharged, and wait: at most once
  per hold.
- **A late crash.** A crash that ended before an answer but is settled after it
  is still counted. This holds for each such delayed result; several can wait on
  the lock at once.
- **Dirty worktrees.** Work cut off by an unrecognised failure is not committed,
  as a quota cutoff's is; its next claim can still block on it.

## Alternatives Considered

- **A third signal file with its own gates.** A clean name, but a second copy of
  every gate, lease and watcher condition.
- **The circuit breaker.** It halts the whole system and waits for a human; this
  concerns one provider and lifts itself.
- **Evidence in `state.yaml`, or a new agent health state.** A blackboard write
  per crash and a schema change, for data only the provider lifecycle reads.
- **Ending supervisors as a quota does.** Simpler, but it ends an unattended run
  without pool repair on a fault nobody has identified.
