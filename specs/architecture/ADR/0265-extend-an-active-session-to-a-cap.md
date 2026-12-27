# 265 - Extend an Active Session to a Cap

## Status

ACCEPTED.

## Context

`timeouts.execution` was a wall clock. It ended an agent that was visibly
working exactly as it ended a hung one: the log said "CLI may be hung", the exit
counted as a crash, and the next session started without the first one's context
(issue #258). The evidence that the session was active existed, but only the
progress watchdog could see it.

## Decision

**A session has one progress clock.** Provider output marks it, and so does a
task-state or worktree change the progress watchdog sees. The watchdog and the
execution deadline read the same clock. A session is *active* when the clock was
marked within `agent_progress_timeout`. Waiting on the session's own submit is
an exemption from the watchdog, not progress, and does not mark the clock.

**An active session is extended once, to twice its execution timeout.** The
deadline looks at the clock twice:

| When | Submit in flight | Active | Otherwise |
|---|---|---|---|
| At the timeout | [ADR-0176](0176-execution-timeout-defers-to-inflight-submit.md) applies | Extended to the cap | Ended as a possible hang |
| At the cap | ADR-0176 applies | Ended as a spent budget | Ended as a possible hang |

Between the two, the deadline ends nothing. Silence of an executing doer stays
the watchdog's to judge: it saves the work and blocks the task, and a second
judge would race it.

**A spent budget is not a crash.** It has its own log line, does not touch the
crash trackers and restarts after the base delay. It is counted on the task like
the abnormal ends of
[ADR-0053](0053-supervisor-resilience-automated-failure-detection.md), under a
reason no provider output can produce. The third, without a submission or a
handoff in between, blocks the task with `execution_budget_exhausted:`.

**Deep Review is not extended.** Its deadline is recorded in the state, where a
later turn reads it as interrupted, and its end already blocks the task with the
evidence kept.

## Consequences

- The longest session is twice the timeout, plus the submit grace and hand-back
  of ADR-0176 when a submit is in flight at the cap.
- Doer and reviewer caps are equal whenever their timeouts are.
- Files left in the worktree reach the next session, as before. Its conversation
  and running commands are lost at the cap.
- Activity is not proof of an end. A command that never returns can keep a
  session active, and costs up to one more budget per session.
- The watchdog does not cover reviewers, the orchestrator or a doer that awaits
  a verdict. One that hangs after it was extended is held until the cap.
- A doer that falls silent for the whole progress window less than one watchdog
  poll (15 s at most) before the timeout or the cap can be ended by the deadline
  first, as before.

## Alternatives Considered

- **Hand the task off at the timeout.** The supervisor cannot write the agent's
  handoff, and running commands would still die.
- **No cap while active.** A command that never returns can stay active for
  ever.
- **A setting for the cap.** `timeouts.execution` already scales it.
