# 260 - Link the Work Under Review and Cap Prompt Size

## Status

ACCEPTED. Amends the presentation rules of ADR-0139, ADR-0179 and ADR-0180.

## Context

Since ADR-0133 the compositor pastes strict documents into prompts, and nothing
compared the total with what a provider accepts. A review consolidating seven
stories reached 1,105,753 characters; Codex accepts 1,048,576. It was refused
before it started, 19 times in 30 minutes, and everything behind it waited.

The work under review was pasted too, introduced as inherited authority not to
be re-read, although it is what a reviewer must question. Code reviews already
work from commits and diffs.

The goal, its decisions and its evidence are in
[Cap prompt size so a review can always start](../../goals/20261225-DEV-1276-cap-prompt-size.md).

## Decision

**The work under review is a link at any size.** A document under review is a
strict carrier of the current review range. Its body is never rendered. The
prompt gives the range, each document with its size and the other changed files,
says they are what to assess, and requires reading the documents completely at
the review commit. References to text such a document holds are links too. The
direct references it declares are still pasted.

**One limit of 1,000,000 Unicode code points applies to every provider.** Over
it, the compositor renders the same validated composition again with one more
pasted reference as a link, largest first with ties broken by identity, until
the prompt fits. Carrier documents stay pasted. The final text is counted once
more for every role just before launch.

**A link identifies the text it replaces:** path, exact heading, and the revision
the text was read at, which is integration HEAD for a drifted section. It keeps
the drift notice and names no read command; the prompt says once to read at the
revision shown. When several carriers declare the same text there is one link,
marked REQUIRED if a document under review declares it, whichever carrier emits
it, with the obligations mapped by every carrier that would have pasted it;
ancestors only point at it, and theirs are not listed. The prompt lists every
reference it linked, with its size and obligations.

**Links change where text is read, not what must be read.** A reviewer opens
every linked reference the work under review declares and lists in the verdict
what was opened, through the recipe the prompt gives for both outcomes; inherited ones stay "read if needed". For a doer every linked
reference is required, since it had been selected as required context. This
bounds ADR-0179's promise that selected spans are shown in full: it holds up to
the limit.

**A prompt that cannot fit blocks its task before any start.** The reason gives
the size, the limit, the largest contributors and what to do. A prompt with no
task to block, the orchestrator's, is not launched: one alert is raised, no spin
is charged, and the wake is retried since the state behind it can shrink.

**A provider's size refusal blocks the task after that one start.** It is
recognized from provider diagnostics, and only when the session produced no
output: later, the same text means the conversation outgrew the context window,
which a new session may not reproduce, so the crash policy keeps handling it.
Counted tokens, an answer, a thought or a tool call each show output, since a
failed run may report no counts. A message Claude Code writes itself does not on
the CLI path; the ACP path cannot tell it from the model's.

An ACP session is reused across turns, so an agent process remembers whether each
session it started has worked in any of them. One refused before it ever worked
is refused for its size again when the task is unblocked and retried. One the
process finds and did not start, such as after an agent restart, is taken to have
worked, because the process cannot tell: its task blocks as a crash loop
(`crash_restart_threshold`), not with the size reason. This is the one task
decision that depends on the session probe ADR-0085 keeps out of transitions. A
probe that fails counts as a new session. A cached provider catalog that still
probes with `sessions show --name <name>`, which acpx rejects, does not replace a
built-in provider's probe; a project's own `agent_tools` override does.

Work is read from the CLI's JSON events, printed only when output is logged. With
`--no-log`, a refusal after work therefore still blocks after one start.

A size refusal never counts as shared-crash evidence against its provider
(ADR-0263), whether or not the session had worked: the task is too big, the
provider is not down.

The block commits while the refused agent still holds its claim. Blocking after
the release, as the crash loop does, would leave a window in which a peer claims
the task and starts the same prompt.

## Consequences

- A review over the limit starts, with every parent document in full.
- A document review reads its subject through tools, which costs turns.
- Nothing proves that a link was opened. The verdict's list can be audited in
  the agent's output; the engine does not check it.
- The limit is about the prompt, not the context window. A review that needs
  more than one agent can hold still has to be split.
- Prompts with no document under review and at or under the limit are unchanged.
- "Prompt saved" records each prompt's size and limit and "Prompt reduced" what
  was linked, so near misses can be counted after a run.

ADR-0180 rejected a global byte budget because it had no policy on required
content. This is that policy: nothing is cut, and required reading stays
required.

## Alternatives Considered

- **Link every reference of a review, always.** Simpler, but pasted text is
  certain to reach the agent and most prompts fit.
- **Link parent documents as well.** A consolidation must cover every parent, so
  a link that is skipped would hide a gap. The observed case does not need it.
- **Truncate.** It hides what is missing from the agent and from its reviewer.
- **One limit per provider.** A table to maintain for a 4.6% margin. A provider
  that accepts less refuses once and the task blocks.
- **Wait for the crash-loop threshold after a refusal.** Every retry sends the
  same prompt.

## Related

- [ADR-0133](0133-reference-first-planning-artifacts.md): the strict contract and
  its validation, which still covers every reference, linked or pasted.
- [ADR-0139](0139-assigned-carrier-reference-rendering.md),
  [ADR-0179](0179-scope-assigned-planner-context.md) and
  [ADR-0180](0180-master-decomposition-reference-pointers.md): the rendering this
  bounds.
