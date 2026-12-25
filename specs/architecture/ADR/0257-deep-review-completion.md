# ADR-0257: Independent Deep Review of the Assembled Goal

## Status

Accepted. Extends ADR-0255.

## Decision

After global integration and final-suite coverage, the existing task engine
runs a dedicated sequential analyst/reviewer pair on the assembled source.
The first generation examines the original goal and its reviewed contribution
at system scope, and every other change from the goal's base commit to its
pinned source, as goal-owned too. Later generations verify closure and affected consumers
against intervening changes. The seam-scoped global analysis remains the
authority for integration evidence.

Each generation pins one source and uses one worktree. The accepted report
commit remains evidence even when its task branch is removed. Independent
reviewer assessments are state records limited to the assigned reviewer and
source. Either verdict requires an assessment. An approving reviewer
reconciles all recorded blockers against the exact report submission.
Approved repairs flow through coding review along the existing transition.
The accepted Deep Review findings and source join the adaptive integration
recheck, preserving the global baseline and independent final suite gate.

One completion evaluator requires effective integration and a clean Deep
Review at the live HEAD. Integration rechecks following Deep Review repairs
use a distinct generation allowance, and the stage has limits on generations
and on rounds that send work to repair. Supervisor launch and settlement
record one pending turn and cumulative reported usage, so an interrupted
turn leaves visible uncertainty even when the analytics log has no entry.

## Rationale

Separate roles let operators spend their strongest models on the assembled
review while keeping normal task review settings. Reusing the existing pair
lifecycle preserves its claim fencing, review commit boundary, and reviewed
repair transition. Recording independence as an ordered behavior enables
review on the shared worktree without claiming physical blindness.

See the [lifecycle protocol](../../protocols/task-lifecycle.md#deep-review-of-the-assembled-goal)
and [operator settings](../../../support-docs/CONFIGURATION.md#deep-review).
