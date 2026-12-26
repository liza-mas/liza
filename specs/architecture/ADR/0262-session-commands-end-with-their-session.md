# 262 - Session Commands End With Their Session

## Status

ACCEPTED. Linux only; other systems keep the earlier behavior.

## Context

The engine ran each headless provider in its own process group and killed that
group on cancellation. It took this to cover everything a session started, and
it did not (issue #226):

- Claude Code runs each shell command in a session of its own, so the group kill
  never reaches it.
- Nothing was signalled after a normal exit.

An agent's validation run could therefore outlive its session, its task and its
worktree. One such `pytest` grew to 13.4 GB, and nothing reported it.

## Decision

**When a headless provider ends, the engine stops the commands its session left
running, before the turn returns.** This holds for a normal exit, a cancellation
and a failed ACPX setup. Interactive runs are excluded: a human owns that
terminal.

**A process is stopped only on proof that it is the session's and in the
project.** Rules, in order:

1. Never: a live provider, an engine operation (such as `submit-for-review`) or
   the acpx queue owner, their descendants and their live ancestors. An engine
   operation stops itself once its claim is gone, and killing it could cut a
   transaction short. `admit`, `run-live` and `tool-result` only carry an
   agent's command, so they are not engine operations here.
2. Never: a process working outside the project, or below one of the session's
   that does. A daemon an agent happened to start usually changes directory, and
   peers may be using it and its workers.
3. Never: a process of another user, or whose environment names another
   generation.
4. Stopped: a process whose environment holds the session's registration
   generation, or that descends from one through live parents that pass rules 2
   and 3.
5. Everything else is left alone.

**Missing evidence never permits a kill.** A process is left alone while its
environment, user, directory or line of parents cannot be read, or while it or a
relative might be an engine operation. The engine looks again for up to two
seconds, since a parent may just have ended. A read that fails for any reason
other than permission or a process's end, such as having no free descriptor,
stops the whole attempt.

**A PID is not an identity.** The engine takes a kernel handle (pidfd) on the
process and on the parents that prove its origin, then scans again. It kills only
what both scans select and whose handles are still alive. Without a handle, or
with a procfs of another PID namespace, it kills nothing.

**What cannot be stopped is reported.** Commands of the session that still run
are logged. The watcher raises `PROCESS IN REMOVED WORKTREE` for a process whose
task worktree is gone, and never stops it: a directory does not tell who started
a process. The alert text holds no age or memory, because the text identifies the
alert and a changing one would look resolved.

**ACPX output is bounded after exit too.** A process holding the provider's pipes
used to keep a finished turn waiting. The turn now fails once `WaitDelay` expires,
as a CLI turn does, because its output may be incomplete.

## Consequences

- A service an agent starts in the project for a later session now ends with the
  session that started it.
- The end of a session costs one scan of the process table, and two or more when
  something was left behind. It waits up to two seconds when evidence about a
  leftover is missing.
- Remaining gaps are in `TECH_DEBT.md` ("Session commands are contained by
  procfs evidence"): no memory limit during a session, macOS and Windows, the
  acpx queue owner, and a killed supervisor.

## Alternatives Considered

- **A wrapper process that adopts orphans** (`PR_SET_CHILD_SUBREAPER`). It would
  also catch orphans that cleared their environment, and a killed supervisor. It
  adds a process to every launch, with signal, exit-code and group forwarding,
  and needs the same exclusions. It is the upgrade path if the alert shows real
  escapes.
- **A cgroup per session.** It would add a memory limit, but needs a delegated
  service manager that containers often lack.
- **Stopping whatever runs in a worktree when it is removed.** The directory
  alone could name a human's shell or editor.
- **Clearing each canonical command's leftovers as it ends.** A batch may start a
  service in one command for the next.
