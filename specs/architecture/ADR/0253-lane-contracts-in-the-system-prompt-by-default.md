# ADR-0253: Lane Contracts in the System Prompt by Default

## Status

PROPOSED — amends [ADR-0236](0236-opt-in-contracts-in-the-cli-system-prompt.md)
(its "default mode stays forced reads" consequence). Maintainer decisions remain
open on opt-out persistence and Claude CLI compatibility.

## Context

ADR-0236 put the multi-agent contracts in the CLI system prompt for projects
that ran `use-system-prompt`. It kept forced reads as the default until there
were measurements on long lanes. Nothing in Liza runs the command for users, so
real runs never got the injection.

No normal lane-start path enables the existing opt-in, so lanes keep reading
the contracts with tools at startup. Injecting them at launch removes those
repeated reads while retaining forced reads when the default cannot safely
inject them.

## Decision

1. **Lanes inject by default.** A lane session (agent ID set) on the direct
   `claude` CLI, or on `codex` outside Windows, gets `multi_agent.md` in its
   system prompt without the marker. The launcher builds the file at launch,
   as it already did for opted-in projects. It does not write the marker,
   which still means "opted in for every mode file" (pairing included).
2. **The default falls back; the opt-in fails loudly.** Without the marker the
   launch keeps the forced reads when the bundle does not build (a missing
   global contract), when Codex's value does not fit in one argument, or when
   the provider's installed `enforce-init.sh`/`session-context.sh` predates the
   bypass. A stale gate would still force the reads that the bootstrap prompt
   no longer asks for. With the marker these cases fail the launch, as before.
3. **Opt-out per project (provisional).** `use-system-prompt --revert` removes the files and
   the marker and writes `.liza/do-not-use-system-prompt`, even in a project
   that never opted in. While that file exists, lanes keep the forced reads.
   `use-system-prompt` removes it.
4. **Unchanged:** ACPX, other providers (pi, copilot, opencode), Codex on
   Windows and pairing sessions keep the forced reads. The env-gated bypass,
   the header and the hooks are those of ADR-0236.

## Consequences

- Every supported Claude/Codex CLI lane shares a cacheable contract prefix
  without a setup step. The effect on real lane work remains to be measured.
- A project whose installed gate scripts predate the bypass stays on forced
  reads until `refresh-project` or `use-system-prompt` refreshes them. `doctor`
  already reports those scripts as out of date.
- `.liza/system-prompts/` now appears in projects that never ran the
  command. `refresh-project` and `doctor` still act on it only with the marker.
- Rollback for one project: `use-system-prompt --revert`. Rollback for
  everyone: restore the marker check in `systemPromptProvider`.

## Open maintainer decisions

- Should `--revert` remain a runtime-only opt-out that `init` clears, requiring
  users to run it again, or should the opt-out survive `init` in a durable
  project location? This implementation uses the runtime directory pending
  that decision.
- Which Claude CLI versions are supported for the injected prompt flags? A
  CLI that does not recognize them can fail a default lane launch. Decide
  whether to document a minimum supported version or add a capability check
  that falls back to forced reads.

## Alternatives Considered

- **Have `liza init` run `use-system-prompt`.** This leaves existing
  projects on forced reads and also opts pairing in, which is a separate
  decision.
- **Make the default fail loudly like the opt-in.** A missing global contract
  or a long `GUARDRAILS.md` would then break Codex lanes that work today,
  for a setting nobody chose.
