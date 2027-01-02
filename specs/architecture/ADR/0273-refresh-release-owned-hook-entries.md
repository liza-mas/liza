# ADR-0273: refresh-project Keeps the Release's Hook Entries Current

## Status

ACCEPTED as built — 2027-01-02. Ported from execution-engine ADR-0290
(DEV-1340).

## Context

`init` merges release-owned entries into a project's hook configs and settings.
`refresh-project` refreshed hook scripts and never wrote those files. After an
upgrade a retired rule such as `Bash(rtk:*)` stayed
(ADR-0270), and a new hook such as `hook-write-gate` was not registered
(ADR-0268), until someone ran `init` again.

## Decision

`refresh-project` writes the release's own entries in
`.claude/settings.json`, `.codex/hooks.json` and the Copilot hooks file, in
projects `init` prepared:

- It removes retired allow rules, registers new hooks and updates entries of an
  earlier release that nobody edited. It adds no allow rule, creates no config
  and keeps everything of the person's.
- A removed hook is left out and an edited one is kept. The person is warned
  once; later runs report it as `ok` without a path, and a release that changes
  an edited entry warns once more.
- A config that is a link or does not parse is left alone and reported.
- What was installed or left out is recorded per working tree, in its git
  directory (`liza-hook-registrations.json`), by `init` and `refresh-project`.
- A missing hook is judged by the table below, first matching row. `HEAD` is the
  commit recorded when the hook was last seen installed. The mark is the commit
  checked out when a removal was last settled, one per slot: seeing the hook
  installed again keeps it, `init` writing the hook clears it. It holds when
  `HEAD` is that commit or a descendant (`git merge-base --is-ancestor`, same
  limit); a commit Git no longer has, or any failure of that question, is no
  mark.

| Missing hook in the record | `HEAD` since | File in Git | Action |
|---|---|---|---|
| any | — | Git fails or takes more than 5 s | change neither file nor record, report `failed` |
| no record at all, or slot never recorded | — | — | register, unless the no-record rule below counts it removed: then settled |
| mark holds | — | any | leave out, report `ok` without a path |
| removed (settled) | — | — | leave out |
| never installed, not marked removed (`init` wrote none, or kept as edited from the start) | — | any | leave out, warn once, settled |
| installed | unmoved | any | removed: leave out, warn once, settled |
| installed | moved | tracked and unmodified, or a retired rule or earlier entry is back | register again, warn |
| installed | moved to a descendant | modified, untracked or ignored, with neither | removed: leave out, warn once, settled |
| installed | moved elsewhere | modified, untracked or ignored, with neither | leave out, warn once, look again next run |

- In a project with no record, a missing hook counts as removed only if the
  file shows a hook of the same tagged release or a later one: `enforce-init`
  and `git-guard` from v0.5.0, `rtk-guard` from v0.6.0, `session-context` and
  `worktree-path-guard` from v0.8.0 (Copilot: all it started with). Any other
  is registered.

## Alternatives

- Register every missing hook. Brings back what people removed, at every run.
  Rejected.
- Register none without a record. Projects already set up would never get a new
  hook. Rejected.
- Keep the record in the hook config. A provider may refuse unknown keys, and a
  committed config would carry one machine's history. Rejected.
- Keep the record in the project's runtime directory. It can be committed or
  deleted with the run state. Rejected.

## Consequences

- A rewritten config has its keys sorted, as after an `init` merge.
- A config committed to git shows as modified after an upgrade.
- With no record, a hook newer than the baseline that the person had removed is
  registered once; after that the removal holds. So is every hook of a release
  step the person had removed whole.
- A fresh clone or a new linked worktree has no record and follows the
  no-record rule.
- In each new clone or linked worktree of a project whose committed config
  lacks a hook, it is registered once; removing it there once holds.
- A removal holds on the commit it was settled on and every descendant, also
  after a round trip to a branch that has the hook. A branch that does not
  descend from it and lacks the hook (an older one, a sibling from before) is
  given it again, with a warning, if the hook was seen installed since the
  removal; otherwise it stays out. A descendant that lacks it for another reason
  is left without it, and each run's report says so.
- A removal settled on two branches keeps the newer mark only: the other branch
  may get the hook once more.
- `git restore` right after a refresh refuses the change: the hook stays out.
- A removal made after `HEAD` moved, and committed before any refresh saw it,
  looks like a checkout: the hook returns once. Removing it again holds. So does
  one a refresh saw only on a commit that does not descend from the one where
  the hook was last seen, a sibling branch for example.
- An older config checked out at the very commit where the hook was last seen
  cannot be told from a restore: the hook is left out, with one warning.
- An untracked config replaced by an old copy with no retired rule or earlier
  entry reads as a removal: the hook is left out, with one warning.
- `doctor` still checks these configs for presence only (`TECH_DEBT.md`).

## Related

[ADR-0268](0268-bind-writes-to-a-checkpoint-of-the-current-claim.md),
[ADR-0270](0270-claude-types-the-rtk-prefix.md).
