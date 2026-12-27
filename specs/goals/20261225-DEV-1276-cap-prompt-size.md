# Cap prompt size so a review can always start

Status: implemented, see
[ADR-0260](../architecture/ADR/0260-link-work-under-review-and-cap-prompt-size.md). The owner
approved the scope, decisions and priorities on 2026-12-25. No readiness check was run.
Ticket: DEV-1276. It was aligned with this goal on 2026-12-25.
Entry point: `functional-spec`.
Amends, for presentation only:
[ADR-0139](../architecture/ADR/0139-assigned-carrier-reference-rendering.md),
[ADR-0179](../architecture/ADR/0179-scope-assigned-planner-context.md) and
[ADR-0180](../architecture/ADR/0180-master-decomposition-reference-pointers.md).

## Problem

The engine pastes documents into an agent's prompt and never checks the total against what the
provider accepts. Over the limit, the provider refuses the prompt before the agent starts. Every
retry fails the same way, so the work can't be reviewed and everything that depends on it stops.

Observed on 2026-12-25, reviewing a master architecture that consolidates seven story tasks:

- The prompt was 1,105,753 characters. Codex accepts 1,048,576 (`input_too_large`). That limit is a
  constant in its source, `MAX_USER_INPUT_TEXT_CHARS`. It counts the characters of the turn's text
  input, not contracts sent as system instructions.
- 19 reviewer starts failed in about 30 minutes, until an operator paused the run.
- Another review prompt in the same run was at 97% of the limit.

| Content | Characters |
|---|---|
| 8 story documents, in full | 480,000 |
| 112 sections referenced by the design, pasted | 395,000 |
| The design under review, in full | 123,000 |
| Its epic, in full | 65,000 |
| 92 references already shown as links, plus instructions | 42,000 |

Pasting dates from ADR-0133 (2026-09-10). Before it, prompts gave paths and asked the agent to read
them. ADRs 0139, 0179 and 0180 have since turned some categories into links, but nothing caps the
total.

Pasting the work under review is also wrong in itself:

- Code reviewers already work from commits and targeted diffs. Only Markdown documents with a
  `Source References` section are pasted, every one the change touches.
- The prompt introduces them as inherited authority that must not be re-read, although they are
  what the reviewer must question. The code-plan reviewer is also told to inspect the same change
  with `git diff`.

## Outcome

The engine never starts an agent with a prompt it can know the provider will refuse. The work under
review is always given as a link. If the prompt is still too large, pasted references become links
in a fixed, visible order. If that isn't enough, the task is blocked before any start, with a reason
someone can act on.

## Terms

- **Link:** a one-line pointer giving the path, the exact heading if any, and the revision. It names
  no read command, so the reader uses whatever tool it has. Pointers that prompts already contain
  today keep their current form.
- **Resolved text:** the text the engine would paste. It is normally the section at its pinned
  revision. When the engine discloses drift instead of refusing it, there are two cases: if the
  section changed, it is the current text, shown with the original pin; if the section no longer
  resolves at integration HEAD, it is the pinned text, shown with the reason.
- **Effective limit:** 1,000,000 characters (Unicode code points) of prompt text, for every
  provider. A prompt at or under it fits. Every rule below uses this limit.
- **Work under review:** everything in the reviewed commit range.

## Requirements

### Must

1. **Size check before launch.** Count the characters of the assembled prompt and compare them with
   the effective limit. The check covers every role.
2. **The work under review is always a link,** whatever the prompt's size: the changed files, and the
   base and review commits. It is presented as what to assess, not as inherited authority. The task,
   its instructions and any unresolved findings stay pasted.
3. **Reviewers read the documents under review completely,** in sections when they are long. The
   rule against reading a full diff (above about 80,000 characters in total, or 20,000 for one file)
   doesn't excuse skipping part of them.
4. **Fixed reduction order.** Over the effective limit, and only until the prompt fits, pasted
   references become links, largest first, for every role. The same inputs always give the same
   prompt.
5. **Links identify the resolved text.** The path, heading and revision lead to exactly what would
   have been pasted. The link keeps the original pin and any drift notice. The prompt says once to
   read links at the revision shown, not from the worktree copy, which may differ.
6. **Links don't narrow the review.** Reviewers open every declared direct reference of the work
   under review that isn't pasted, and list in the verdict what they opened. They still look for
   obligations that no reference covers. References inherited from parent documents stay "read if
   needed", as today.
7. **Visible reduction.** The prompt says it was reduced and lists each reference replaced by a
   link, with its size and the obligations it supports, taken from `Obligation Coverage`. The list
   is a reading aid, not proof that the coverage is complete.
8. **Block when it can't fit.** The task is blocked with no provider start. The reason gives the
   size, the effective limit, the largest contributors and the suggested next step: split the work
   or shorten the documents named.
9. **A provider's size refusal is permanent for that prompt.** The first one blocks the task. It
   is not retried and doesn't wait for the crash-loop threshold. This holds for a session that has
   not worked yet. A session that answered or used a tool, in this turn or an earlier one, has
   outgrown its context window instead: the crash policy handles it. An ACP session that the
   agent process did not start is taken to have worked, as ADR-0260 records. Work is not seen
   without logging (`--no-log`), where the CLI prints plain text: a refusal after work then blocks
   after one start too.
10. **Nothing else changes.** At or under the effective limit, a prompt with no document under
    review is rendered as it is today. A document review differs only by requirements 2, 3, 5
    and 6. Validation, freshness, drift and proof checks still cover every reference, linked or
    pasted.

### Should

- Record each prompt's size, its effective limit and what was linked, so reductions and near misses
  can be counted after a run.

### Won't, this run

- **Turn parent documents into links.** The observed case doesn't need it: without the design and
  its references, about 590,000 characters remain, plus the new links. A consolidation review must
  cover every parent, so a skipped link would hide a gap. A larger case blocks.
- **Lower the threshold to save cost or improve focus.** That needs evidence that agents open the
  links they are given.
- **Reduce the volume of the documents, or warn about it when they are submitted.** 480,000
  characters of stories for one epic is a lot to review well at any limit. Needs its own ticket.
- **Split one review into several passes.** This changes the review flow.
- **Let the author's declared read set (ADR-0179) narrow a reviewer's context.** The author under
  review must not choose what the reviewer sees.
- **Change how short failed starts are billed.**

## Changes from the original ticket

DEV-1276 first asked that the document under review is always present in full. Here it is a link:
the reviewer has to read it anyway, a change can touch many documents, and code reviews already work
this way. The ticket also asked for one limit per provider and a read command in each link. It was
aligned with this goal on 2026-12-25.

## Constraints

- **One limit:** a provider gets its own value only when it is shown to need one.
- **No silent truncation:** text is pasted whole, replaced by a link, or the task is blocked.
- **Existing path first:** a prompt that fails to build already blocks its task before launch
  (`internal/agent/supervisor_turn.go`).
- **ADR-0180's objection:** it rejected a global byte budget for lack of a policy on required
  content. Requirements 4 to 6 are that policy: nothing is cut, and required reading stays required.
- **ADR-0179's guarantee:** selected references are shown in full to architects and code planners.
  The amendment must say that this holds only up to the effective limit.
- **Docs to update with the code:** `specs/architecture/roles.md`, which describes what each role
  receives, and the shared Reference-First Authoring contract.

Trade-off priorities:

- **Above all:** the review can start, and its evidence stays complete and reachable.
- **Try to keep:** a small change, other prompts untouched.
- **Gives way first:** token cost of a reduced review.

## Decisions

Proposed by the agent and approved by the owner:

| # | Decision | Why |
|---|---|---|
| D1 | References are pasted by default and linked only over the effective limit | Most prompts are unchanged, and pasted text is certain to reach the agent. Prompts just under the limit stay large |
| D2 | Reviewers must open every linked direct reference of the work under review | The reviewer contract already makes them part of the review. Reading only what supports an accepted obligation would hide the gaps to look for |
| D3 | Parent documents stay pasted | See "Won't, this run" |
| D4 | One effective limit of 1,000,000 characters for every provider | It leaves a 4.6% margin under Codex's 1,048,576, with no table to maintain. A provider that accepts less refuses once, and requirement 9 blocks the task. A session that has worked, or an ACP session found after a restart, is restarted instead, until the crash policy blocks the task (ADR-0260) |
| D5 | The verdict lists what was opened, and the engine doesn't verify it | Small change that can be audited in the logs. It relies on the reviewer's honesty |
| D6 | The work under review is always a link | See "Changes from the original ticket" |

## Risks

- **A link that matters is never opened.** This is the main risk. How reliably agents follow a
  mandatory reading instruction hasn't been measured. The nearest figure is for a skill that was only
  listed, not required: 38 of 61 planner sessions opened it (ADR-0254). Requirements 6 and 7 reduce
  the risk but don't remove it.
- **Links solve the prompt limit, not the context window.** The reviewer still has to read the same
  text, and it accumulates. A review that needs more than one agent can hold must be split.

## Acceptance

Proof uses fixtures and a fake provider. No real provider account is needed.

1. A consolidation review has several large parent documents and more than 100 references. With its
   work under review already linked, its prompt is still over the effective limit. At least one
   pasted reference becomes a link, the final input fits and the agent starts. Every parent document
   stays pasted.
2. No document under review is pasted, at any prompt size. The prompt gives the changed files and both
   commits, and tells the reviewer to read those documents completely, at the review commit.
3. Each reference turned into a link is listed with its size and its obligations when it has any. The
   section found at its path, heading and revision is exactly the resolved text. This is tested for an
   unchanged section, a drifted one, and one that no longer resolves at integration HEAD. The
   instruction to read at the revision shown appears once, and no new link carries a read command.
   The `git diff` in an existing drift notice stays.
4. A linked reference keeps the drift notice it has when pasted. One that is refused today is still
   refused.
5. No line says that text is included in the prompt when it isn't, such as a reference to a section
   of a document under review.
6. A reduced review prompt requires opening every linked direct reference of the work under review
   and listing in the verdict what was opened.
7. A prompt of exactly 1,000,000 characters isn't reduced. One character over, it is. The count is in
   code points, tested with multi-byte text.
8. A prompt that can't be reduced enough blocks the task with zero provider starts. The reason has
   the four elements of requirement 8.
9. A provider's size refusal blocks the task after that one start, for a doer and for a reviewer,
   when the session has not worked yet (requirement 9).
10. At or under the effective limit, prompts with no document under review are byte-identical to
    those rendered before this change.

After release, the next large run should show how often prompts were reduced and whether reviewers
opened the links they were required to open. That result decides whether to lower the threshold.

## Settled questions

- **Prompts with no task to block,** such as the orchestrator's: not launched, and one alert with the
  same reason is raised. The wake is retried, because the state behind the prompt can shrink.
