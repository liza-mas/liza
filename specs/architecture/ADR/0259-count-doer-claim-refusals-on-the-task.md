# 259 - Count Doer Claim Refusals on the Task

## Status

ACCEPTED. Amends ADR-0160 and ADR-0182.

## Context

ADR-0160 escalates a doer claim refused for its acceptance allocation. Every
other refusal stayed a retry, whatever its cause: a preserved worktree whose
gitfile no longer resolves was refused 507 times in 10.5 hours while doers
idled, with no alert, anomaly or orchestrator wake (issue 233).

Two properties made this worse. The allocation count was keyed on the
integration commit and held in each supervisor's memory, so every merge and
every restart reset it. And a claim pass tried only the top priority tier, so
one refused task there kept doers from all lower work.

A refusal's outcome code does not help: `STATE_CHANGED` labels every failure
after a claim began external work, permanent or not.

## Decision

**Escalation is the default; exclusions are explicit.** The doer supervisor
counts every refusal of a candidate unless something shows it is not the task's
fault. Three things can show it, and none reads the error text:

- *Its type:* a halt, a degraded agent, a failed setup command, a lock error, a
  failed validation preflight, a lost registration.
- *A marker set where it is refused:* faults of the project (pipeline
  configuration, unreadable state, an integration branch that does not resolve,
  a state the claim would make invalid), faults of the claimant (unregistered,
  busy, unusable launch environment), movement proved during the claim, and a
  worktree that could not be created.
- *Current state, in the counting transaction:* the task's boundary moved since
  the candidate was read, it is no longer claimable by this doer, or a live
  agent holds a preparation on it.

An excluded refusal leaves the recorded count alone.

**The count lives on the task**, in `claim_refusal`, so merges, restarts and
other doers share it. It is keyed on the candidate's boundary version
(ADR-0140) and a digest of the refusal text with commit IDs removed. The text
identifies a repeat; it never classifies. A claim, release, block or unblock
changes the boundary and starts a new count. The write touches nothing else:
advancing the lifecycle would retire a concurrent claim's preparation.

**Three identical refusals lasting at least a minute block the task**, in the
same generation-fenced transaction, from its initial, rejected or
`INTEGRATION_FAILED` status. The minute keeps several doers refused by one
momentary fault from blocking a healthy task. The record carries
`claim_refused_repeatedly:` with the masked refusal, one question that ends in
`unblock-task`, and the kept worktree, base commit and acceptance source.

**Acceptance refusals keep ADR-0160's guarded block.** Content and runtime-input
faults still block on the first refusal. Allocation faults use the count above,
block on the third refusal without a minimum duration, and try again on the next
refusal when the block is dropped because integration moved. An unclassified
refusal (a failed Git read) is now counted like any other.

Both blocks start from the same statuses and share one transition. A task
blocked from `INTEGRATION_FAILED` is marked `integration_fix`, as its claim would
have done, because `unblock-task` restores the initial status.

**A claim pass goes down the tiers.** When every candidate of a tier fails, the
doer tries the next one in the same pass. Priority between tiers and the order
within a tier are unchanged. A halt, a degraded agent or a lost registration
ends the pass.

`claim-task` itself still writes nothing for a refusal.

## Consequences

A permanently refused task reaches the orchestrator after about a minute and no
longer idles doers. An episode costs at most three small state writes before the
block.

Residual paths:

1. **A fault nobody excluded** blocks a healthy task after a minute. The cost is
   one orchestrator turn and `unblock-task`; nothing is discarded.
2. **Excluded faults are still only logged and retried**, including a worktree
   creation that fails permanently for a single task. Git runs the repository's
   checkout filters and hooks there, so such a failure cannot be told apart from
   one that refuses every task. Doers move on to other work meanwhile.
3. **Reviewer claims** keep their own breaker and top-tier selection (ADR-0140).

## Alternatives Considered

**Extend the reviewer breaker to doers.** Rejected, as in ADR-0160: quarantine
bounds the retry but wakes nobody, and its counters are per process.

**Count only refusals marked as the task's fault.** Safer against a wrong block,
but every new refusal site would be silent by default, which is this defect.

**Treat the same refusal on several tasks as a shared fault.** Rejected: a lost
`.git/worktrees` directory refuses several tasks identically, and each needs its
own repair.

**Keep the count in memory and only drop the commit from its key.** Smaller, but
a restart still resets it.
