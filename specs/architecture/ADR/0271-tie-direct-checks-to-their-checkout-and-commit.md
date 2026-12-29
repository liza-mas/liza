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

**Attempts are recorded, never results.** The hook sees a command before it runs.
It cannot know that the check ran, let alone passed: `false && check` runs
nothing. So each check leaves one line in `direct-checks/<task>.jsonl`, with its
directory, the commit, the version of each uncommitted path, and why it cannot be
tied to those files if it cannot. The line has no outcome and can never replace a
receipt. The command is shown without the credentials it carries, and a digest tells
apart two commands that then read the same.

**Each attempt is compared with the commit in question.** The first label that
applies is its label:

| Label | When |
|---|---|
| `wrong_checkout` | The hook refused it |
| `unverified` | Its checkout is uncertain; or it was not the first action of its command, so it may not have run or an earlier command may have changed the files; or its own command line writes to the checkout, as `> file` does before the check starts; or its files could not be identified |
| `stale` | A file of the commit had other content or another mode, or a file the commit lacks was tracked |
| `unverified` | Untracked files the commit lacks were present; they are named |
| `matches` | The files were exactly the commit's |

Files are compared, not commits: a check of uncommitted work still matches once
that work is committed unchanged, and no longer does after a rebase that brought
other changes.

**An exclusion stays.** Every check that is not `matches` is listed by
`submit-for-review`, `await-resubmission` and `submit-verdict`, and kept in the
verdict's history entry. Neither a later attempt nor a receipt removes one: a
narrow check on the commit says nothing about a stale full run, and a repeated
command may have been cancelled. Attempts that differ only in their time share a
line.

**No gate reads the labels.** Approval, rejection, receipts and canonical admission
are unchanged. Blocking on evidence that only shows attempts would be wrong both
ways: it would refuse sound reviews and be satisfied by a command that never ran.

**A record belongs to one launch and one task.** Each provider launch gets a random
`SESSION_LAUNCH_ID`, which grants nothing. A session that reclaims its task keeps
its attempts; a relaunch starts empty, since it did not see the earlier results.
The registration generation is never stored.

## Consequences

- A check in the wrong checkout no longer reaches the agent's context.
- A replay of 12,395 commands from one run refused 111 checks. One was a false
  refusal: a scratch file built with a declared program from the project root.
  `cd` to the worktree clears any refusal.
- Sessions often edit and check in one command. In the same replay three checks
  out of four were not the first action, so they are `unverified` even where they
  did run on the commit's files. The label is right: the hook saw the files as they
  were before the edit. An agent that wants a check to count starts it on its own.
- Where the provider has no pre-tool hook, nothing is refused or recorded. Sessions
  over ACP are refused where their provider runs the hook, and not recorded.
- Git-ignored files are not compared, nor are environment variables that point a
  tool at other files, nor a path to run in another checkout.
- A check started through a script or a wrapper the shell parser does not know is
  not seen.
- An agent can ignore the list. The verdict's history then shows it.

## Alternatives Considered

- **A command that runs the check and records its result.** Exact, but agents must
  remember it, and it is a second receipt.
- **Start sessions in the worktree.** The structural fix for the directory, but
  providers then load no project hook (`TECH_DEBT.md`), and results still go stale.
- **Refuse an approval that rests only on stale checks.** Rejected in review: an
  attempt on the right commit would lift the refusal without having run.
- **A post-tool hook.** It would show that the call ended, not that a check inside
  it ran, and needs new wiring for three providers.
- **Compare commits instead of files.** Doers check before they commit, so most
  sound checks would be stale.
