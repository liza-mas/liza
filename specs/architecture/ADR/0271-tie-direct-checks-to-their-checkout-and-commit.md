# 271 - Tie Direct Checks to Their Checkout and Commit

## Status

ACCEPTED.

## Context

Doers and reviewers run tests, linters and builds themselves, besides the
canonical commands the submission gate runs. Every session starts in the main
checkout, so a relative command there tests files that are not the task's. In one
run a full selection failed in the main checkout and the failures were first
attributed to the candidate. In the same run, 111 of the 3,328 checks Claude
sessions started would have worked in the main checkout.
Nothing tied a result to the files it came from either: a check could be followed
by an edit or a rebase and still be quoted.

Acceptance receipts already verify the worktree and commit of the canonical
commands ([ADR-0134](0134-acceptance-evidence-admission.md)). They say nothing about the
commands a session chooses to run.

## Decision

**A check is what the project declares.** A command is one when its program and
operation match a `validation` command of any task in state. The engine names no
test runner. A path given to a check is not an operation, whether it is written
`tests` or `./tests`. A check no task declares is not recognized. Programs that read or
arrange files, git, the engine's own commands and scripts outside the project
never are.

**A check aimed at another checkout is refused before it runs.** The pre-tool hook
of [ADR-0268](0268-bind-writes-to-a-checkpoint-of-the-current-claim.md) also judges
where each check would work, for a doer or reviewer that holds a task with a
worktree:

| The check would work in | Result |
|---|---|
| The task's worktree | Runs |
| The main checkout, or another task's worktree | Refused, naming both directories |
| Outside the project, such as a copy of a base revision | Runs |
| A checkout that cannot be told | Runs |

**The directory follows the command, not its arguments.** It is the call's working
directory, moved by `cd`, by `env -C`, and by the options known to move their
program: `go -C`, `make -C` or `--directory`, `npm --prefix` and `bun --cwd`,
standing before the operation. That list is closed. Any other option that names
another checkout only makes the directory uncertain, since `--output` or `--prefix`
may or may not move the program. A path to run, a script's own included, changes
nothing. A path outside the project that may be an option's value or the script to
run, as in `python -I <path>`, leaves a wrong checkout uncertain too. `admit` and `run-live` are looked through, and their options do not move
the command they carry.

The list decides neither what a check is nor, by a missing entry, a refusal: a
tool that is not in it is judged by the shell's directory.

**What cannot be told lets the command run**, unreadable state included. A false
refusal stops work, and nothing here is a security boundary.

## Consequences

- A check in the wrong checkout no longer reaches the agent's context.
- A replay of 12,395 commands from one run refused 111 checks. One was a false
  refusal: a scratch file built with a declared program from the project root.
  `cd` to the worktree clears any refusal.
- Where the provider has no pre-tool hook, nothing is refused.
- An environment variable that points a tool at other files is not seen, nor is a
  path to run in another checkout.
- A check started through a script or a wrapper the shell parser does not know is
  not seen.

## Alternatives Considered

- **Start sessions in the worktree.** The structural fix for the directory, but
  providers then load no project hook (`TECH_DEBT.md`), and results still go stale.
