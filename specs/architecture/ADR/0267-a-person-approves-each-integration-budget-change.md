# 267 - A Person Approves Each Integration Budget Change

## Status

ACCEPTED.

## Context

Four limits bound the integration and Deep Review work a run issues: global
integration generations, Deep Review generations, Deep Review repair rounds and
integration rechecks. The engine enforced each one, but the only way to change
one was to edit the state file, or to ask an agent to. Nothing recorded who
decided, on which figures, or that anyone did.

Raising a limit spends money and postpones the point where the run admits it is
not converging. That is the owner's decision, not the operator's.

A reached repair limit also cost sessions. On a pipeline whose Deep Review
repairs are handed off by the orchestrator, the accepted report still counted as
a hand-off to run, so it woke the orchestrator again and again for a transition
that every pass refused.

## Decision

**One command changes the four budgets, each on its own.**
`integration-budget set <budget> <value>` replaces the state edit. `config set`
refuses the four keys and names the command.

**Each change needs a phrase that names exactly that change:**

```text
APPROVED: run <run-id> created <goal.created>, <budget> change <n>, from <current> to <requested>
```

- The run id has one-second resolution, so the goal's creation instant is part
  of the binding.
- The change number makes the phrase single-use. Going back to an earlier value
  does not revive an old approval.
- Without the phrase, the command refuses and prints it, so a person sees the
  figures before typing them.

**The request is judged on the locked state, and a refusal writes nothing.**
Refused are a missing or stale approval, an approver who is the operator role or
an agent of the run, a missing reason, a value below the work already issued, a
completed goal, and a recorded history that does not add up. Asking for the
value in force changes nothing and needs no approval.

**The change is recorded in the state** in `integration_budget_changes`, with
run, budget, number, both values, actor, approver, reason and time, and in the
activity log. Validation requires the records to chain and the value in force to
equal the last approved one, so a later hand edit shows. The run report counts
each change as a decision of the owner.

**Raising a budget admits work and waives nothing.** The next pass admits the
held repairs once, through the ordinary transition. Their review, the integration
recheck and the next Deep Review stay required.

**A report whose repairs are refused wakes no one.** It becomes a hand-off again
when the refusal ends: a raised limit, or restored token room.

## Consequences

- The phrase is an attestation. The command cannot tell a person from a program
  that types the phrase, and refuses only sessions that identify themselves as
  agents. It makes the decision explicit, attributable and single-use.
- Standing delegation and auto-approval do not cover these four budgets. An
  operator relays the phrase a person typed and never composes it.
- A value edited by hand before any approved change is not detected: the state
  does not record the values a run started with.
- A hand edit after an approved change fails validation. Recovery is to restore
  the last approved value, then request the change.
- An older binary keeps the new state field but does not check it.
- `token_limit` and the Deep Review switch are still set in the state. They are
  not part of this decision.

## Alternatives Considered

- **Extend `config set`.** Its audited keys are the operator's to change, and it
  has no approval to check.
- **A yes/no prompt.** It cannot be relayed or checked against the locked values,
  and a script answers it as easily.
- **An approval bound to the values only.** It becomes valid again as soon as the
  budget returns to the earlier value.
- **A signed approval.** Authenticating a person needs an identity service the
  engine does not have.
