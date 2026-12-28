# ADR-0270: Claude Types the RTK Prefix

## Status

ACCEPTED — 2026-12-29. Extends ADR-0178.

## Context

In auto mode, Claude Code's server reviews a Bash command as the model wrote it.
RTK's own hook (`rtk hook claude`, installed by the person at user level) then
replaces the command with its `rtk` form, so what runs is not what was reviewed.
The tool contract told Claude to rely on that hook.

In one measured run (DEV-1303), 87 calls were refused for lack of a verdict: 58
because the hook had changed them, 29 because it had changed another call of the
same response. All 81 refused Bash calls followed a rewritten one, mostly one that
had failed. Codex agents, told to type the prefix, did so in 22,946 of 22,955
calls.

Typing the prefix has a trap. The shipped rule `Bash(rtk:*)` approved it locally,
and RTK runs any command it does not know. Claude Code ignores rules such as
`Bash(python3:*)` in auto mode because they bypass its classifier, but does not
see through `rtk`: `rtk python3 …` ran unreviewed.

## Decision

- **Claude types `rtk` before every program it runs**, in each part of a chain or
  pipeline, and leaves shell builtins and keywords bare (`rtk cd` fails, and RTK's
  hook does not rewrite them). The hook leaves such a command alone, so the savings
  stay and the reviewed command is the one that runs.
- **No shipped rule approves a command for its `rtk` prefix.** The review, or the
  person, decides. The rules earlier releases shipped are removed when settings
  are merged; a person's own rules stay.
- **`rtk-guard.sh` judges each command of a line on its own**, knows `bypass`, the
  new name of `proxy`, and also covers `Read` of RTK's tee files.
- **No shipped hook returns a changed Bash command for Claude** (ADR-0178). A test
  holds the shipped scripts to it.

## Alternatives

- Ship an `rtk` twin of each allowed command. A native deny or ask on
  `Bash(git push:*)` does not match `rtk git push`, so a twin would approve what
  the person refused. Rejected.
- Silence RTK's hook in auto mode with a wrapper. Without the typed prefix the
  savings are lost, and it edits a user-level file. Rejected.
- Start agents without user settings. That also drops the person's own deny rules
  and hooks. Rejected.
- Compress the output after execution. The replacement does not cover failed
  commands, the limit ADR-0178 records. Rejected.

## Consequences

- A forgotten prefix is still rewritten while RTK's hook is registered. Only
  removing that hook guarantees that nothing changes after review.
- Native deny and ask rules need an `rtk` form, with or without RTK's hook.
  `bash-policy` judges the command without the prefix.
- In permission modes that ask, prefixed commands prompt until the person allows
  them.
- An installed project needs the settings merge before the new contract text is
  used there: the old rule and the typed prefix together skip review.

Revisit if Claude Code reviews the command a hook returns, or if a run shows
prefixes often missed; a `doctor` check for RTK's hook is then the next step.

## Related

[ADR-0178](0178-claude-capture-preserves-permissions.md) set the rule for our own
hook. [Customizing agent tools](../../../support-docs/CUSTOMIZING_AGENT_TOOLS.md#session-token-reduction-tools)
has the migration steps. Upstream report: rtk-ai/rtk#4627.
