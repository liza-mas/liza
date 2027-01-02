# Outcome Checks

`init` and `setup` report an outcome that is complete but not what was asked
for (a *degraded* outcome) as structured checks with a dedicated exit code.
Human warnings on stderr are unchanged. Decision record:
[ADR-0247](../architecture/ADR/0247-degraded-outcomes-as-checks.md).

## Format

With `--json`, stdout carries exactly one standard envelope
(`internal/jsonout.Envelope`, unchanged); everything else the command prints
goes to stderr. The result is a report:

```json
{"ok": true, "result": {"checks": [
  {"id": "contract.placement", "status": "failed", "severity": "warn",
   "provider": "claude", "path": "/home/u/.claude/CLAUDE.md",
   "message": "…", "fix": "move /home/u/.claude/CLAUDE.md aside, then re-run <binary> init"}
]}}
```

| Field | Meaning |
|-------|---------|
| `id` | Check definition, e.g. `contract.placement` |
| `status` | `ok`, `missing`, `failed` or `manual` |
| `severity` | `info`, `warn` or `error` (below) |
| `provider` | Provider the check concerns, when one does (optional) |
| `path` | Path the check concerns, when one does (optional) |
| `message` | What happened, in one sentence |
| `fix` | What the user can do (optional) |

Output never carries secrets or a tool's raw output: messages hold ids,
paths and error text from the filesystem only. The Go type is
`jsonout.Check`; `internal/jsonout/testdata/outcome-envelope.golden.json`
pins the wire format.

## Severity

An `ok` check is `info`. Any other status takes the severity its definition
declares, so one status can be a warning for one check and an error for
another. `warn`: the product works in a reduced way, such as a contract
active only for this repository. `error`: the product cannot work at all.
Every check `init`, `setup` and `doctor` declare today is `warn`.

## Outcomes and exit codes

| Outcome | Exit | Envelope |
|---------|------|----------|
| Success | 0 | `ok:true`, every check `ok` |
| Degraded | **4** | `ok:true`, at least one check not `ok` |
| Hard failure | 1 (unchanged) | `ok:false` with `error` |

Exit 4 applies with and without `--json`; in human mode a summary line lists
the non-ok checks on stderr after the warnings. A degraded outcome is always a
check, never a `warnings` string. Exit codes 2, 3 and 42 keep their meanings
(`internal/errors`).

## Producers

| Command | Checks |
|---------|--------|
| `init` (pairing and workspace) | `contract.placement` per contract provider; `init.asset` per asset it could not install (Codex and Copilot settings and hooks, Claude settings only when the merge question could not be answered, policy, templates, bash-policy hooks, and in pairing init the repository's pre-commit hook when `pre-commit` is missing, its install fails, or a `pre-commit.legacy` exists beside a hook pre-commit did not generate, or beside pre-commit's own hook the current user cannot execute (nothing installed); a `core.hooksPath` the user set or a linked hooks directory or hook file is a stderr warning only, and the `SKIP_PRE_COMMIT_HOOK` opt-out reports nothing); workspace init also `guardrails.invariant-pointer` (`manual`) when an existing `GUARDRAILS.md` has no rule naming `INVARIANTS.md`, its fix carrying the template's rule section |
| `setup` | `setup.provider-link` per skill or extra link it could not create; `setup.global-file` per customizable file kept because the answer could not be read; `setup.asset` (pi init gate) |
| `toolchain configure --project --agents` | The activation's `init` checks, under `result.checks` beside the configuration; exit 4 when degraded |
| `toolchain doctor` | `toolchain.<tool-id>` per tool, all `warn`. Report-only: it keeps exit 0, because manual-only tools are never `ok` by design |
| `doctor` | `doctor.*` and `toolchain.<tool-id>` checks of the end state `setup` and `init` leave ([Doctor](#doctor)); exit 0, 4 or 1 like `init` |
| `refresh-project` | `refresh.asset` per release-owned project file: `ok` per file written (a missing `INVARIANTS.md` is created, an existing one never written), `failed` per hook script it did not write because it, or a directory above it in the project, is a link or not regular, unless what it leads to is already this release's script, or per hook config it cannot parse (one that is not a regular file, a FIFO or a device, is never read and counts as one; the other providers' hook sets are still refreshed); `guardrails.invariant-pointer` (`manual`) as for `init`; `refresh.asset` `ok` for each settings or hook config it rewrote, the message naming every change, and `refresh.hook` for each release entry to read: `manual` the first time a hook is left out (removed, or never installed), an edit is kept, or a hook is registered again because the file went back; `ok`, without a `path`, on later runs; `failed` when a due change could not be made (a linked config, a hook script that is not this release's, an unreadable record, Git not answering). In a repository `init` never prepared, no checks and exit 0. A hard failure's `error.message` names the path and the filesystem error, `INVARIANTS.md` included |

Workspace `init`'s Deep Review topology guard refuses before freezing the
pipeline or starting a run. A missing or incomplete Deep Review topology, or
an error from the sliced-integration resolver in this guard, is a hard failure,
not a degraded check. With `--json`, `error.code` is `pipeline_config` and
`error.message` names the config and gives repair advice or the resolver error.

`init` for Claude (and every workspace `init`, which always installs the Claude
settings) treats its settings and hooks the same way: agents without them run
with no gate hooks and no permissions. Settings it cannot merge into (invalid
JSON, not a regular or readable file, a dangling link) and a linked hook script
that is not this release's are hard failures before any change, an earlier
workspace included; the provider catalog cache may be refreshed. A later write
failure is one too, and workspace `init` then removes the runtime directory it
created. With `--json`, `error.code` is `claude_settings` and `error.message`
names the path and the error. Declining the merge is a choice and reports nothing.

In-process callers read the same report through the optional `Report` field
of the init and setup params.

## What becomes a check

A warning becomes a check when the command did not apply something it was
asked to apply, and the user did not choose that. A user answering "no" to a
prompt is a choice, not degraded. Warnings that leave the request applied
stay stderr-only: legacy roots detected, both contract links active,
redundant links left in place, auto-detected index languages skipped,
untrusted activation metadata left unchanged.

`contract.placement` is derived from the final placement, not from the steps
that produced it, because a failed step can be recovered later (the local
fallback). The requested location is the provider's preferred one (global
when `prefer_global`, else the repo file), or the one an explicit conflict
action names: `rename` the repo file, `local` the local fallback, `global` the
global location. For a repo-first provider `global` resolves a conflict, so the
free repo file or the global location both count. `skip` accepts whatever is
active. A contract active anywhere else is `failed` with the requested path.
No active location at all stays a hard failure.

## Doctor

`doctor` checks the end state `setup` and `init` leave, and changes nothing
([ADR-0248](../architecture/ADR/0248-doctor-verifies-setup-and-init.md)).
Neither `setup` nor `init` runs it: the user, an agent or a script does. It
reads the provider catalog cache without loading it, and it never calls
placement, repair or the Semble model query (which writes a temporary fixture).

| Check | When | Item | Severity |
|-------|------|------|----------|
| `doctor.provider-catalog` | always | the catalog cache: ok when it parses or is absent (the embedded catalog is used), `failed` when unreadable | `warn` |
| `doctor.global-file` | always | each contract file, each skill directory (all its files), `support-docs/`, `pipeline.yaml`: `missing` or `failed` (not a regular file) | `warn` |
| `doctor.skill-link` | each provider set up (skills linked into the global directory) or named | each release skill's link: `missing`, or `failed` when it points elsewhere or a file or directory holds it | `warn` |
| `doctor.provider-link` | same providers | each catalog extra link, as `doctor.skill-link` | `warn` |
| `toolchain.<tool-id>`, `doctor.toolchain-profile` | a toolchain profile is configured | each selected tool except manual-only ones; Semble without the model probe. An unreadable profile is one `doctor.toolchain-profile` check | `warn` |
| `doctor.global-contract` | `--provider` | the global contract location: `missing` when absent for a global-first provider (ok for a repo-first one), `failed` when occupied by a file or another link, or when it cannot be resolved | `warn` |
| `doctor.repo-contract` | `--provider` and `--repo` | a named provider with a repo contract file: active at the repo file, local fallback or global location, else `missing` | `warn` |
| `doctor.activation-state` | same | the provider activation state in the git directory: `missing`, or `failed` when untrusted | `warn` |
| `doctor.repo-asset` | same; and `--repo` when system-prompt mode is enabled | each file a named provider's assets install (Claude settings and hooks, Codex config, hooks.json and hook scripts, Copilot hooks file and scripts, OpenCode exec tool and plugin, pi init gate): `missing`, or `failed` when not a regular file. A hook script `refresh-project` would rewrite is `failed`, "differs from this release", with `refresh-project` as the fix; one it would leave alone as a link to something else is `failed` too, and so is a link to another provider's copy it would rewrite (fixed by `refresh-project`); a hook config it cannot parse, or that is not a regular file, is `failed`. When that plan cannot be made, one `failed` check, owned by the first named provider declaring hook scripts, names the error; a run naming no such provider has none. With system-prompt mode, each mode file and the marker: `failed` when `refresh-project` would rebuild it | `warn` |
| `doctor.workspace-state` | `--repo`, in a MAS workspace (MAS init's frozen `pipeline.yaml` or `models.yaml` is in the runtime directory; a pairing repository's runtime directory alone does not count) | `state.yaml`: `missing`, or `failed` when it cannot be read | `warn` |
| `doctor.index-hooks` | `--repo`, when the index plan the matching init uses is active (a MAS workspace without a readable state has no known plan and is not checked) | the index script, dispatcher and managed lifecycle hooks: `missing` names the first absent file | `warn` |

Checks are of presence and link targets, not content, except the hook scripts
and system-prompt files `refresh-project` keeps: those are
compared through `refresh-project`'s own plan, in the working tree it
refreshes (in a linked worktree, the worktree, not the main checkout), so the
two judge each file the same way. `refresh-project` also keeps the release's
entries in the Claude, Codex and Copilot hook configs; doctor checks those
three files only for presence and that they parse, not for a stale or missing
entry (`TECH_DEBT.md`). Any other stale file, and a prompt the user
declined, look installed or missing as they are. Doctor writes no file itself;
the toolchain probes run the user's installed tools with `--version` and
`--help`. A new `setup` or `init` step that installs something adds its check
here in the same change, reading its path through the function the writer
uses. User-owned templates `init` creates
only when missing (`GUARDRAILS.md`, `INVARIANTS.md`) are not checked: the user
may delete or move them.

The fix of `doctor.global-file` is `setup --force`, and of `doctor.skill-link`
and `doctor.provider-link` `setup --force --provider <id>`: `--force` passes an
existing global setup. It leaves out `--yes`, so setup still asks before it
replaces an `AGENT_TOOLS.md`. Setup leaves a `pipeline.yaml` identical to the
release's alone: no question, no backup, no write.

## Changing the format

Agents and scripts parse this output. A change to the fields, the severity
rule or the exit code is a breaking CLI change; the golden test fails until it
is made deliberately.
