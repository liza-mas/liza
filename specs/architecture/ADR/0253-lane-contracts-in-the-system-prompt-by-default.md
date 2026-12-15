# ADR-0253: Lane Contracts in the System Prompt by Default

## Status

PROPOSED — amends [ADR-0236](0236-opt-in-contracts-in-the-cli-system-prompt.md)
(its "default mode stays forced reads" consequence).

## Context

ADR-0236 put the multi-agent contracts in the CLI system prompt for projects
that ran `use-system-prompt`. It kept forced reads as the default until there
were measurements on long lanes. Nothing in Liza runs the command for users, so
real runs never got the injection.

No normal lane-start path enables the existing opt-in, so lanes keep reading
the contracts with tools at startup. Injecting them at launch removes those
repeated reads while retaining forced reads when the default cannot safely
inject them.

ADR-0236 asked for two measurements before this change. For long lanes, the
maintainers accept their own use instead: they ran opted-in projects for several
weeks without issue. The providers that keep their own gates are not affected,
since they stay on forced reads.

## Decision

1. **Lanes inject by default.** A lane session (agent ID set) on the direct
   `claude` CLI, or on `codex` outside Windows, gets `multi_agent.md` in its
   system prompt without the marker. The launcher builds the file at launch,
   as it already did for opted-in projects. It does not write the marker,
   which still means "opted in for every mode file" (pairing included).
2. **The default falls back; the opt-in fails loudly.** Without the marker the
   launch keeps the forced reads when the bundle does not build (a missing
   global contract), when Codex's value does not fit in one argument, when
   the contracts would collide with instructions the user already gives the CLI
   (decision 4), or when the provider's installed `enforce-init.sh`/`session-context.sh` predates the
   bypass. A stale gate would still force the reads that the bootstrap prompt
   no longer asks for. With the marker these cases fail the launch, as before;
   decision 4 covers a collision.
3. **Opt-out per project.** `use-system-prompt --revert` removes the files and
   the marker and writes `.liza/do-not-use-system-prompt`, even in a project
   that never opted in. While that file exists, lanes keep the forced reads.
   `use-system-prompt` removes it. `init` recreates the runtime directory but
   keeps the opt-out: a rollback must not undo itself. `cleanup` deletes it.
4. **The default yields to instructions the user already gives the CLI.** Codex's
   `developer_instructions` holds one value. A value in the user's
   or the project's `config.toml` would be replaced by the contracts, so the
   default keeps forced reads; an opted-in project replaces it, as before. A
   value in the `agent_tools` arguments would replace the contracts while the
   launch still bypassed the gate, so the default keeps forced reads and an
   opted-in project fails to launch. Claude keeps only the last
   `--append-system-prompt-file`, the contracts': when `agent_tools` arguments
   pass one, the default keeps forced reads and an opted-in project replaces it.
5. **Claude Code 2.1.267 is the minimum version.** Headless lanes already refuse
   an older one for tool-result hooks, and 2.1.267 has the three injected flags.
   Interactive lanes do not check it, so an older CLI can reject the flags there.
6. **Unchanged:** ACPX, other providers (pi, copilot, opencode), Codex on
   Windows and pairing sessions keep the forced reads. The env-gated bypass,
   the header and the hooks are those of ADR-0236.

## Consequences

- Every supported Claude/Codex CLI lane shares a cacheable contract prefix
  without a setup step. The cost effect on long lanes remains to be measured.
- A project whose installed gate scripts predate the bypass stays on forced
  reads until `refresh-project` or `use-system-prompt` refreshes them. `doctor`
  already reports those scripts as out of date.
- `.liza/system-prompts/` now appears in projects that never ran the
  command. `refresh-project` and `doctor` still act on it only with the marker.
- Not detected: `developer_instructions` in a file selected with `--profile`, or
  under a `CODEX_HOME` set only in an agent env file. The contracts replace it:
  accepted, since resolving either would duplicate Codex's own config loading.
- Codex marks `-c` deprecated in its help (0.177.4). A release that drops it
  would break Codex lanes until the injection moves to another carrier.
- Rollback for one project: `use-system-prompt --revert`. Rollback for
  everyone: restore the marker check in `systemPromptProvider`.

## Alternatives Considered

- **Have `liza init` run `use-system-prompt`.** This leaves existing
  projects on forced reads and also opts pairing in, which is a separate
  decision.
- **Make the default fail loudly like the opt-in.** A missing global contract
  or a long `GUARDRAILS.md` would then break Codex lanes that work today,
  for a setting nobody chose.
