# Doctor reports out-of-date project assets, not only missing ones

Status: implemented, against `main`.
Changed: `internal/commands/doctor.go`, `cmd/liza/cmd_doctor.go`, `cmd/liza/cmd_refresh_project.go`,
`internal/embedded/project_refresh.go`, `internal/embedded/system_prompt.go`,
`specs/protocols/outcome-checks.md`, `specs/architecture/ADR/0248-doctor-verifies-setup-and-init.md`,
`TECH_DEBT.md`.

## Problem

`doctor.repo-asset` only checked that each file a provider's assets install exists. A hook
script from an older release, or one `refresh-project` kept because it is customised, passed.
`refresh-project` reports on the terminal only, so a tool that reads doctor's checks (a
launcher, a CI step) was never told that a project's hook scripts or system-prompt files are
out of date.

## Outcome

- `doctor --repo` compares the files `refresh-project` keeps (provider hook scripts and, with
  system-prompt mode enabled, the mode files and marker) with this release. A file it would
  rewrite is a `failed` `doctor.repo-asset` check, "differs from this release", fixed by
  `refresh-project`; a linked script it would leave alone is `failed` as a link; a link to
  another provider's copy it would rewrite is `failed`, fixed by `refresh-project`; a hook
  config it cannot parse, or that is not a regular file, is `failed`.
- `embedded.PlanHookRefresh` is `RefreshInstalledHooks` writing nothing, on the same walk, and
  `embedded.CheckSystemPromptBundles` shares `RebuildSystemPromptBundles`' targets.
- A freshly initialized repository stays all `ok`. A run with these checks exits 4 (`warn`).

## Decisions

| Question | Decision |
|---|---|
| How does doctor tell an outdated file from a customised one? | Through `refresh-project`'s own plan (`PlanHookRefresh`), not a comparison of its own, so the two never disagree. Tests assert the plan names exactly what the refresh then writes or leaves alone. |
| Which files are compared? | Only those `refresh-project` keeps. The hook configs, OpenCode files and pi gate stay presence-only: `init` writes them, the configs merge user entries, and there is no shared plan to compare through (`TECH_DEBT.md`). |
| Severity? | `warn`, like the other `doctor.repo-asset` checks: an outdated hook still gates; the run exits 4, not 1. |
| Which checkout is compared? | The working tree `refresh-project` refreshes (`git rev-parse --show-toplevel`, `DoctorOptions.WorkingTreeRoot`). In a linked worktree those are separate checks on the worktree's files; presence checks stay on the checkout `init` wrote. |
| A hook config that is not a regular file (FIFO, device)? | Never read, so nothing blocks; reported like a config that cannot be parsed, and the other providers' hook sets are still refreshed and compared. |
| The plan itself fails (an unreadable config beside our scripts)? | One `failed` check owned by the first named provider declaring hook scripts; a run naming none has no such check. |

## Acceptance

- In a repository whose installed hook differs from this release, `doctor --json --repo`
  reports a non-ok `doctor.repo-asset` check with a fix (`internal/commands/doctor_test.go`,
  `cmd/liza/cmd_doctor_test.go`).
- In a freshly initialized repository, every check is `ok`.

## Not in scope

Content comparison of the files `init` writes but `refresh-project` does not keep, and of
global files and index hooks. Two hard links to one managed script in the same hooks directory
may get a `refresh-project` fix that does not clear the check (judged unrealistic).
