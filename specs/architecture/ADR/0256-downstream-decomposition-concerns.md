# ADR-0256 — Downstream decomposition concerns

## Status

Accepted. Implements DEV-1227 and builds on the inherited-evidence checks in DEV-1228.

## Context

An authorized child planner or reviewer may find evidence that an inherited
allocation, interface or prerequisite puts a sibling at risk. Discoveries and
blocked tasks can raise the issue with the orchestrator. Protecting the affected
work also requires a restriction before the next release, claim or merge.

## Decision

The reviewed parent task carries an append-only report per reporter-supplied ID,
grouped by effective review revision. A named handoff is an atomic generation
unit. Work roots select concrete tasks, their successors and downstream
consumers. Recording the report under the state lock makes that scope
restricted and makes the orchestrator eligible to wake from the same
publication. Independent operator holds retain their authority.

Claims and transition generation consult the current scope under the state
lock. Existing owners can submit, reject or block while held. The merge CAS
guard checks the concern under the completion lock shared with reporting.
An earlier attributable publication follows normal recovery and the concern
restricts its consumers and goal completion. Submit and verdict responses
surface the report to affected owners without interrupting their sessions.

The orchestrator records the disposition, rationale and cited evidence for
each report. Dismissal requires evidence that the restriction is unnecessary.
Acknowledgement, clarification, escalation, review-only admission and pending
correction preserve the fence. Review-only admission grants fresh review of an
exact submitted commit so an incompatible artifact can receive a verdict
while merge stays fenced. Corrected dispositions check the live scope,
recorded task boundaries and reviewed correction evidence. Compatibility or
required rework is an explicit orchestrator judgment for each existing
affected artifact. Existing work that is still executing must reach a stable
boundary first.

- Use the eligible unused-plan amendment or replan path before expansion.
- Adopt a bounded contract correction through [ADR-0198](0198-frozen-interface-corrections-and-direct-coding-allocation.md)
  after expansion, with the original allocation and output identities.
- Commission the responsible pair's reviewed structural plan and release its
  eligible replacements through [ADR-0161](0161-plan-declared-replacement.md).
  Retain the fence until the replacements and their dependency updates are
  recorded. Existing active or ineligible work stays in place and the
  orchestrator escalates when it has no safe route.
- Preserve merged history. Link reviewed follow-up for affected merged work
  that needs repair. Keep consumers and completion fenced until reconciliation.

The report, related decisions and completed-turn attention signal persist
across restart. Relevant changes to correction or task boundaries can wake
orchestration again. Unchanged clarification waits for a response, a new
report, or loss of the reporting task's live owner. The existing operator
alert and human-note paths carry escalations and rulings.

## Alternatives

Keeping concerns in discoveries would require an additional restriction
record with its own lifetime. Storing them as plan holds would mix agent
reconciliation with operator authority. Parent tasks already retain reviewed
decision lineage and reach the admission predicates.
