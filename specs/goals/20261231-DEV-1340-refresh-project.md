# DEV-1340 — refresh-project brings release-owned hooks and retired rules up to date

Status: implemented, tests pass; not tried in a real upgraded project.
Decision record: [ADR-0273](../architecture/ADR/0273-refresh-release-owned-hook-entries.md).

## Problem

`init` merges release-owned settings into a project. After an engine update
nothing brought them to a project already set up: a retired rule stayed and a
new hook was not registered.

## Outcome

In a project `init` prepared, `refresh-project` removes retired allow rules,
registers hooks new in the release and updates unedited release entries, for
Claude, Codex and Copilot, and names every change in its text and `--json`
output. A second run writes nothing.

## Decisions

| Question | Decision |
|---|---|
| May `refresh-project` write hook configs and settings? | Yes, release-owned entries only. |
| A hook the person removed? | Left out; warned once (`manual`, exit 4), then `ok`, exit 0. |
| A release entry the person edited? | Kept; warned once, and again when the release changes it. |
| Removed, or the file went back? | With `HEAD` unmoved since the hook was last seen: removed. After it moved, registered again when the file went back, otherwise left out (table in ADR-0273). |
| Removed or never installed, with no record? | Removed when the file shows a hook of the same tagged release or a later one; otherwise registered. |

## Acceptance

`internal/embedded/project_registrations_test.go`,
`internal/embedded/project_hook_removal_test.go` and
`cmd/liza/cmd_refresh_project_test.go`.

## Not in scope

Adding allow rules, the person's own rules and hooks, starting a run, contract
links, the bash policy, and `doctor` comparing hook configs.
