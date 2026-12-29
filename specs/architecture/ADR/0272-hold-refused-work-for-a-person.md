# 272 - Hold Work a Provider Refuses for a Person

## Status

ACCEPTED. Extends ADR-0053, ADR-0172 and ADR-0260.

## Context

A provider can refuse to work on a request under its usage policy. Codex then
prints an `error` and a `turn.failed` event with plain text, no code, and exits
1. The supervisor read exit 1 as a crash, released the task, and another agent
claimed it. In one run (DEV-1320) the same work was sent three times: refused,
refused again fourteen minutes later, then accepted. No person was told.

A refusal is an answer about the content. Sending it again, to the same provider
or another, is a decision for the person responsible for the work. Counting it
as a crash also counted it against the provider (ADR-0263), so a few refusals
could stop every agent on it.

## Decision

**The work is held before the claim is released.** The task goes from held to
`BLOCKED` in one transaction, after a doer's uncommitted work is saved as a WIP
commit. No peer can claim it in between. Nothing retries it, and no crash,
launch failure or shared-crash evidence is recorded. This applies whether or not
the session had worked, unlike a size refusal (ADR-0260).

**The block asks a person, once.** It records an `awaiting_human` ask, so the
watch raises one `AWAITING HUMAN` (ADR-0172). The ask and the reason use our own
wording. The provider's text can name accounts and links, and stays in the agent
logs.

**Only the provider's own events count.** The backend classifies them, because
only it knows the stream they came from: stdout of a CLI started in JSON mode, or
stderr of acpx. Once stdout and stderr are joined, a refusal the session quoted
looks the same. The message must start with a known text.

**A quota or an outage in the same session changes nothing for the task.** The
hold comes first; the provider failure is then handled as usual.

**Where no task can be held, the run is.** The orchestrator has no task, and a
block can fail. The run is then paused, with one `PROVIDER POLICY REFUSAL` alert
that says why. A run already halted or stopped keeps its mode, which is checked in
the transaction that would pause it.

**No path releases the claim before the refusal is settled.** The supervisor
records the refusal as soon as the session ends. If the hold and the pause both
fail, or another error ends the turn first, such as a verdict that cannot be
replayed, the supervisor's exit settles it before it gives up the claim. If the
state still cannot be written, the exit keeps the claim and raises one alert.

**Only the provider's exit code counts, not the supervisor's.** A deadline can end
a refused session and be classified as handled. A deadline around the session's
own submission would block the task without asking anyone, so the hold takes its
place. The one ask then also says that the submission's outcome is unknown.

**A block refused because the task changed is tried again.** The transition ID
also moves when the refused session's own late checkpoint lands. The task is read
again, up to three times. It is left alone only when this agent no longer
executes or reviews it, such as after a submission; one alert says so. A reviewer
waiting for a resubmission does not review: it gives up its reservation, and the
doer keeps the task.

## Consequences

- A refusal that a retry would have passed now waits for a person.
- An unknown refusal text is still a crash. New texts are added to
  `policy_refusal.go`.
- With `--no-log` or in an interactive session there are no events to read, so a
  refusal there is still a crash.
- Claude Code's text comes from its error reference and has not been seen in a
  run.
- A claim kept because the state could not be written still ends with its lease.
  The task can then be claimed again, so the alert asks for the run to be stopped.
- The engine does not stop the orchestrator from unblocking the task. As for
  every human-owned block, its instructions require a human note first.

## Alternatives Considered

- **Extend the size-refusal detector.** It ignores a refusal after work and
  accepts plain text. A policy refusal needs the opposite of both.
- **Stop the provider, as for a quota.** The refusal is about one task's content;
  the provider was serving the others.
- **Classify the joined output.** Simpler, but a quoted refusal would block a
  healthy task.
