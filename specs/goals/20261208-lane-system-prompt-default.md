# Lanes carry the contracts in the system prompt by default

Status: implementation in review.
Decision: [ADR-0253](../architecture/ADR/0253-lane-contracts-in-the-system-prompt-by-default.md),
amending ADR-0236.
Changed: `internal/agentlaunch/system_prompt.go`, `internal/agentlaunch/instructions_conflict.go`,
`internal/embedded/system_prompt.go`, `internal/commands/init_mas_layout.go`,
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
  those cases.
- A user's own Codex `developer_instructions` or Claude prompt file is not lost by default, and
  `developer_instructions` in `agent_tools` arguments cannot displace the contracts while the gate is bypassed.
- The injected flags need Claude Code 2.1.267, which headless lanes already require.
- `use-system-prompt --revert` writes `.liza/do-not-use-system-prompt`, even without a marker,
  so a project can keep forced reads; `use-system-prompt` removes it. The
  opt-out survives `init`; `cleanup` deletes it.
- ACPX, other providers, Codex on Windows and pairing sessions are unchanged.

## Not in scope

Pairing defaults. Narrowing the host's personal Claude setup that every agent
loads (skills, connectors, memory, output style). The real-run check (no contract reads in
turns 1–3, first-turn cache read above 20 K) runs on the next lane after release.
