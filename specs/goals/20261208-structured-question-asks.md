# Pairing asks closed-choice questions through the harness's question tool

Status: implemented, against `main` (PR #229).
Changed: `contracts/PAIRING_MODE.md` (rule "Asking the human"), `contracts/CORE.md`,
`skills/{clean-code,debugging,systemic-thinking,code-quality-assessment,software-architecture-review}/SKILL.md`,
`support-docs/USAGE_PAIRING.md`, `internal/embedded/question_tool_contract_test.go`,
`internal/embedded/recurring_review_protocol_test.go`, oracle goldens.

## Problem

Pairing gates ended in letter prompts such as `Proceed (P)?` or `(L)ight / (H)eavy / (S)kip`.
The human had to read the letter convention and type a reply, although every harness the
contracts support now has a native question UI, in its terminal and desktop clients, that
shows the choices as a picker.

## Outcome

- Every closed-choice question that waits on the human (approval, gate, options list) goes
  through the harness's question tool when it has one: one question, short option labels,
  recommended option first. The proposal being decided is written as plain text before the
  call; the question does not repeat it.
- Contract and skill templates use `Ask: <question>? — <option> / <option>`, read as that
  call's question and options. The letter prompts are gone.
- Without a usable tool, the agent ends with the same question and its options numbered.

## Decisions

| Question | Decision |
|---|---|
| Build our own prompt UI or use the harness's? | Use the harness's: Claude Code `AskUserQuestion`, Codex `request_user_input`, Gemini CLI and Copilot CLI `ask_user`, Cursor `AskQuestion`, OpenCode `question`, Mistral Vibe `ask_user_question`, Pi an installed ask extension. Liza ships no UI; the contract names the tools. |
| Which questions? | Closed-choice ones only. An open question (clarification, Agent Duck, an answer the agent cannot list) stays plain text: a picker would force the human into "Other" for every answer. |
| A tool the current mode or model withholds (Codex outside Plan mode)? | Counts as absent: the text fallback with numbered options applies. |
| Does a picker answer count as explicit approval? | Yes. An answer the human gives through the tool is their direct reply and clears the gate as a typed message would. |
| A skipped, dismissed, timed-out or failed call, or text the harness returns instead of an answer? | No reply; it clears nothing. The agent asks again as text with numbered options and waits. Without this, an auto-skipped call in a headless run could be read as consent. |
| Typed authorization phrases (`APPROVED`, `APPROVED: …`) a contract or skill requires? | Never offered as an option, and no selection satisfies them: the human types the phrase. A picker would turn a deliberate act into one click. |
| Conditional replies ("Proceed, but X")? | Any free-text reply counts and is read under Ambiguous Approval. When a picker has no free-text field, the human dismisses it and types the reply once the agent asks again as text. |
| Mode-neutral blocks in `CORE.md` (Tool Failure, Batch Rollback)? | Stay `Options:` lists; only Pairing lines become `Ask:` lines, so Multi-Agent and Subagent modes are unchanged. |

## Acceptance

- `internal/embedded/question_tool_contract_test.go` pins the rule's clauses in
  `PAIRING_MODE.md`; `recurring_review_protocol_test.go` pins the retrospective gate options.
- No `(X)` letter prompt remains in `contracts/`, `skills/` or `support-docs/` outside
  `contracts/_archive/` (`rg '\([A-Z]\)' contracts skills support-docs -g '!contracts/_archive/**'`).

## Not in scope

The Go CLI's own `(y/n)` stdin prompts (`liza init`, `setup`, `cleanup`, delete commands),
which are terminal prompts of the binary, not agent questions. Live picker behavior per
harness is not exercised by CI.
