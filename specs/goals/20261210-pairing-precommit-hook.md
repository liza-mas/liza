# Pairing init makes the repository's pre-commit hooks run at commit

Status: implemented, against `main`. Ported from execution-engine 6f10851de (its DEV-1149),
with an opt-out added.
Changed: `internal/commands/init_pairing.go`, `internal/commands/init_pairing_precommit.go`
(and its test), `internal/commands/init_test.go`, `support-docs/CONFIGURATION.md`,
`specs/protocols/outcome-checks.md`, `docs/TESTING.md`, oracle goldens.

## Problem

MAS task worktrees run the repository's pre-commit hooks through their per-worktree hooks
directory (`ops.InstallWorktreePreCommitHook`). Pairing init installed only the index
lifecycle hooks, so in a Pairing clone the repository's own `.pre-commit-config.yaml` never ran
unless the human had run `pre-commit install` by hand. Mechanical failures it would have caught
(stale oracle goldens, CRLF files, formatting) reached the PR and cost a review round.

## Outcome

- Pairing init runs `pre-commit install --hook-type pre-commit --allow-missing-config` in a repo
  that has a `.pre-commit-config.yaml`, when it prepares the project root as it does for the
  index hooks. The hook lands in the clone's shared hooks directory, so every worktree runs it;
  an existing unmanaged `pre-commit` hook keeps running as `pre-commit.legacy`; a branch without
  a config still commits.
- When `pre-commit` is missing or the install fails, init reports an `init.asset` check and
  exits 4 (degraded). When `core.hooksPath` is set, or the hooks directory or hook file is a
  link, init installs nothing and prints a stderr warning, worded to hold whether or not the
  hook there runs pre-commit. While a `pre-commit.legacy` exists, init never runs the install:
  beside pre-commit's own hook that is the installed state; beside any other hook it is an
  `init.asset` check and neither file changes.
- A truthy `SKIP_PRE_COMMIT_HOOK` environment gate (brand-prefixed) skips the step entirely:
  no install, no check, no warning.

Existing clones get the hook at their next Pairing init; `refresh-project` does not install it.

## Decisions

| Question | Decision |
|---|---|
| Write our own managed hook, as for the index hooks? | No. `pre-commit install` keeps an existing hook (legacy mode) and is what users already run. |
| Install the hook types the config lists? | No, `pre-commit` only. A config listing a `post-*` type would make pre-commit move the managed index hook aside. |
| Fail init when the install cannot happen? | No: an `init.asset` check, exit 4 (degraded), as for the other assets init could not install. |
| Under `core.hooksPath`? | A stderr warning naming the directory, not a check: the directory is the user's choice, and unsetting it would also disable the index hooks living there. |
| Stay silent when the hook there already runs pre-commit? | No, unlike the execution-engine original: whether a shell hook runs pre-commit cannot be read from its text (comments, `echo`, quoting all fool a match), so the warning always shows, worded conditionally. The cost is one stderr line per init for setups that already run it. |
| A hooks directory or hook file that is a link? | Treated like `core.hooksPath`: pre-commit would write through it and replace the hook every sharing clone runs, so init warns and installs nothing. The open `TECH_DEBT.md` decision on `init`'s other hook writers is unchanged. |
| An existing `pre-commit.legacy`? | Init never runs the install. pre-commit would move an unmanaged hook over the legacy file and exit 0, and which hook it calls its own depends on its version; setting the legacy file aside during the install would skip its checks for a commit made meanwhile and lose it on an interrupted retry. Beside a hook carrying pre-commit's generated header (migration mode, what every re-init meets) nothing is reported; beside any other hook, an `init.asset` check asks for a manual merge. The header match only chooses between silence and a check, never whether anything is written. `-f` would discard the legacy file. |
| Every repo with a `.pre-commit-config.yaml`? | Yes: a repo that ships a pre-commit config asks for its hooks to run. |
| An opt-out? | Yes, unlike the execution-engine original: this ships to every downstream project, and G1.1 asks for per-project behaviour to be configurable. Pairing init reads no `state.yaml`, so the opt-out is an environment gate like the `ENABLE_*` tool gates, made durable through the project's environment (`.envrc`). |

## Acceptance

`internal/commands/init_pairing_precommit_test.go`: the install runs in the repo root with the
flags above, from a linked worktree too; a repo without a config is skipped; a linked hooks
directory or hook file installs nothing and leaves the shared hook byte for byte; an unmanaged
hook beside an existing `pre-commit.legacy` gives one failed check, runs no install and leaves
both files byte for byte (also with the real installer and `hook-impl` in a comment), while
pre-commit's own hook beside one (LF or CRLF) gives no check and runs no install, or one check
when the current user cannot execute it (as Git checks, including mode 0655); with the real installer, a
re-init of a clone in migration mode reports nothing and changes neither file; a custom hook under `core.hooksPath` always gets the
warning; the opt-out installs nothing and reports
nothing; a missing tool and a failed install each give one failed check; a set
`core.hooksPath` installs nothing and adds no check; Pairing init runs the install end to end. Where `pre-commit` is installed, the real
install leaves a managed `post-commit` index hook byte for byte and keeps an existing hook as
`pre-commit.legacy`.

## Not in scope

`doctor` re-checking the hook; installing commit-msg or pre-push hook types.
