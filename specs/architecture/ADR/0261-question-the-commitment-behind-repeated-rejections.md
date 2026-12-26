# 261 - Question the Commitment Behind Repeated Rejections

## Status

ACCEPTED. Amends ADR-0145.

## Context

ADR-0145 stops a task after repeated rejections and asks for their causes. It
accepts `product_defect` as an answer on its own, and the way out of a product
defect is another implementation attempt. Nothing asks what the work was being
held to.

That misses one kind of churn. Each finding is correct, each fix is real, and
the task still does not converge, because the requirement, the design choice or
the proof demanded of it costs more than it is worth or cannot be met as
written. Doer and reviewer both work from the commitment, so neither is placed
to question it. The gate is: it is the first moment someone looks at all the
rejections together.

## Decision

**A product-defect analysis names its commitments and answers for each.** A
commitment is a requirement, a design choice or a demanded proof. The analysis
records its statement, the document that owns it, the findings it explains, the
answer to "does it still hold, given what it has cost?" and why. The answer is
one of three: `holds`, `should_change` or `owner_decides`. Findings are named one
by one because one rejection can hold several unrelated blockers. Every
product-defect rejection must be explained by at least one commitment.
Capability and lifecycle failures question nothing about the work, so an
analysis made only of those carries no commitments.

**The answers decide the way out:**

| Recorded answers | Paths accepted |
|------------------|----------------|
| No commitments (no product defect), or all hold | `implementation_correction`, `capability_reroute`, `lifecycle_repair`, `rescope` |
| At least one should change, none waits for its owner | `rescope`; `commitment_correction` once every such commitment has a recorded correction |
| At least one waits for its owner | none: the task is on hold |
| Any | `human_override`, with its rationale |

**A commitment is corrected in its owning document, not in the task.** The new
path `commitment_correction` needs one correction per changed commitment:

- `reviewed_correction` names a task. The engine checks that it was reviewed
  here by someone other than its author and merged here. A task reconciled after
  landing elsewhere does not count, even with an earlier approval, because
  nobody here reviewed the commit it was reconciled to.
- `authorized_replacement` names a human decision. It is recorded, not looked
  up: the engine has no register of human decisions.

`unblock-task` then checks that the exact commit the task resumes on contains
every reviewed correction. Otherwise the doer would be sent back to the version
that was just found wrong.

**A pending owner decision cannot be bypassed by replacing the task.** While a
gate is open and a commitment waits for its owner, every replacement route
refuses: `supersede-task`, `replace-task` and plan-declared replacement. The
hold ends with a new analysis that records the owner's answer, or with
`human_override`. `cancel-task` still works: it is a human ending the work, not
a way to continue it elsewhere.

**After the resume, doer and reviewer are told what was lifted.** Their prompts
still carry the last rejection, and above it the corrected commitments with the
findings each one explained. Other findings of the same rejection still apply.
The notice disappears at the next rejection, which was made against the
corrected version.

**The engine checks that the question was answered, not that the answer is
right.** It does not judge whether a commitment holds, resolve
`owner_document`, or decide who may answer.

**Both request payloads move to schema version 2.** Stored version 1 records
stay valid. An open one with a product defect must be recorded again before the
task returns to its doer; `rescope` and `human_override` accept it as it is.

## Consequences

- A task that cannot converge as specified leaves the loop through its
  specification instead of consuming more attempts.
- The orchestrator does more work at each product-defect gate, even when every
  commitment holds.
- A version 1 request is refused with a diagnostic on `schema_version`.
- An older binary reports version 2 records as invalid, and its first write to
  the state drops their `commitments`. To roll back, a project with such records
  restores a state snapshot taken before the upgrade.
- Each `rejection_rca_recorded` history entry keeps the full commitments,
  because the next analysis replaces the live record.

## Alternatives Considered

- **One question for the whole analysis.** Rejected: a task often has one
  commitment that holds and one that does not, and a single answer hides which
  findings each explains.
- **Optional commitments, with a warning.** Rejected: the gate exists because
  the default is another attempt, and an optional question keeps that default.
- **Reuse `rescope` for a changed commitment.** Rejected: rescoping replaces the
  task and loses a worktree whose work may be nearly right once the commitment
  is corrected.
- **Accept any merged task as a correction.** Rejected: `MERGED` alone includes
  work reconciled from outside and work nobody but its author reviewed.
- **Check the resume against the integration branch.** Rejected: the branch can
  contain the correction while the preserved worktree, which is what the doer
  works on, does not.
