# Require a person's approval for each integration budget change

Status: implemented, against `main`.
Changed: `internal/ops/integration_budget.go`,
`internal/models/integration_budget.go`, `cmd/liza/cmd_integration_budget.go`,
`internal/ops/plan_handoff.go`, `internal/statevalidate/integration.go`,
`internal/runreport/`.
Decision:
[ADR-0267](../architecture/ADR/0267-a-person-approves-each-integration-budget-change.md).

## Problem

In PI1a, the limits on integration and Deep Review work were raised by editing
the state. The run kept no record of who approved a change or on which figures.
A reached repair limit also kept waking the orchestrator for repairs it could
not start.

## Outcome

- `integration-budget show` gives the four budgets with their value, default,
  issued work and the reports a limit holds.
- `integration-budget set` changes one of them, with an approval bound to the
  run, the budget, its change number, the current value and the requested value.
- Each change keeps its actor, approver, reason, time and both values.
- Refused Deep Review repairs wake no one until something admits them.

## Acceptance

- A missing or stale approval leaves the state file and the activity log as they
  were (`internal/ops/integration_budget_test.go`).
- Two runs created in the same second do not share an approval.
- After the repair limit is reached, one approved extra round admits the repairs
  once and the recheck that proves them once. The recheck and the next Deep
  Review still go through their own reviews.
- The exhausted report starts no orchestrator session before the approval, on
  automatic and manual pipelines (`internal/agent/integration_budget_wake_test.go`).
- The default limits stay 3, 4, 2 and 3.

## Not in scope

The archived PI1a run is not restarted. The token limit, the coding review
limits and an alert for an exhausted budget are unchanged.
