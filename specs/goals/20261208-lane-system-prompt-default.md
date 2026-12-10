# Lanes carry the contracts in the system prompt by default

Status: implementation in review; maintainer decisions remain open.
Decision: [ADR-0253](../architecture/ADR/0253-lane-contracts-in-the-system-prompt-by-default.md),
amending ADR-0236.
Changed: `internal/agentlaunch/system_prompt.go`, `internal/embedded/system_prompt.go`,
`cmd/liza/cmd_use_system_prompt.go`, their tests, user docs and oracle goldens.

## Problem

The system-prompt mode (ADR-0236) was opt-in. Nothing in Liza runs `use-system-prompt` for
users, so lane agents read the contracts with tool calls in every session. Default injection
removes that repeated startup work while preserving forced reads when injection cannot be
used safely.

## Outcome

- Without the marker, lane agents on `claude`, and on `codex` outside Windows, get
  `multi_agent.md` in their system prompt. The launch builds the file and sets
  `LIZA_SYSTEM_PROMPT_CONTRACTS=1` only when it injects.
- For a missing contract bundle, a Codex argument that exceeds its limit, or a stale installed
  gate, the default keeps forced reads and logs why. Opted-in projects still fail loudly in
  those cases. A Claude CLI that does not recognize the injected prompt flags can still fail a
  default lane launch; the supported-version or capability-fallback policy awaits maintainer
  decision.
- `use-system-prompt --revert` writes `.liza/do-not-use-system-prompt`, even without a marker,
  so a project can keep forced reads; `use-system-prompt` removes it. Like the rest of the runtime
  directory, the opt-out lasts one run: the next `init` deletes it and lanes inject again.
- ACPX, other providers, Codex on Windows and pairing sessions are unchanged.

## Open maintainer decisions

- Should the opt-out survive `init`, or should users re-run `use-system-prompt --revert` after
  each initialization? The implementation currently stores it in the runtime directory.
- Which Claude CLI versions are supported for the injected prompt flags, or should a capability
  check retain forced reads when the flags are unavailable?

## Not in scope

Pairing defaults. Narrowing the host's personal Claude setup that every agent
loads (skills, connectors, memory, output style). The real-run check (no contract reads in
turns 1–3, first-turn cache read above 20 K) runs on the next lane after release.
