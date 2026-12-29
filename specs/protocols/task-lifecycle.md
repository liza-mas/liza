# Task Lifecycle Protocol

## Overview

Tasks flow through a lifecycle managed by Planner, Coder, and Code Reviewer roles. Each transition has explicit triggers and validation requirements.

For state diagrams and valid transitions, see [State Machines](../architecture/state-machines.md).
For duplicate/stale commands, explicit retry identity and safe next actions, see
[Lifecycle Results](lifecycle-results.md). Await review only after the submission
command completes with a result that permits continuing.

## Decomposition concerns

Use the branded project CLI for these commands.

- `report-decomposition-concern --report-file <path>` accepts a JSON object with
  `id`, `task_id`, `parent_id`, effective review `revision`, `evidence`,
  `consequence` and `ask`. Use `work` to name affected child scope task IDs
  and `handoffs` to name planning tasks whose downstream release should wait.
  At least one scope is required. Retry with the original ID and payload.
- `list-decomposition-concerns [--task <task-id>]` shows the report history,
  correction, current affected task boundary tokens and a
  `replacement_plan_id` for the report. Commission a structural corrective
  plan with the first report's suggested task ID, the parent's role pair and
  a `planning_change` of kind `correction` naming the parent as
  `original_task_id`. Related reports share the active correction. A later
  repair can commission a separate plan when the previous correction has
  been reconciled or retired.
- `decide-decomposition-concern <report-id> --decision-file <path>` accepts a
  JSON object with `disposition`, `rationale` and `evidence`. Dispositions
  are `acknowledged`, `clarification`, `correcting`, `review`, `escalated`,
  `dismissed` and `reconciled`. Bind an existing correction with
  `correction: {"route": "...", "task_id": "..."}` and `correcting`.
  Routes are `amendment`, `replan`, `replacement` and `followup`.
  For `review`, provide `review_task`, `review_sha` and its current token
  in `boundaries`. For `reconciled`, copy every current boundary token and
  provide a `compatibility` map of task IDs to supporting observations or
  required rework. Use `followups` to name any reviewed merged repair per
  affected merged task.

Continue safe planning and review. Use the existing block and reject paths for
work that cannot proceed or invalid submissions. For a clarification, submit
new evidence citing the prior report ID, or use an operator note when the pair
cannot answer. An escalation retains the hold while the operator rules.
See [ADR-0256](../architecture/ADR/0256-downstream-decomposition-concerns.md)
for correction eligibility and merge ordering.

## Task Type and Role Workflow

> **Note:** The `task.type` field and static type registry described below reflect the current
> hardcoded system. The [Sub-pipelines spec](../build/2%20-%20Sub-pipelines and spec writing.md) replaces this
> mechanism with the `role_pair` field, which links tasks to their role-pair in the pipeline
> config for claimability and state resolution. The `type` field may remain as a human-readable
> category but will no longer drive role dispatch.

For pipeline-configured goals, `role_pair` determines which roles participate in a task lifecycle. When `type` is omitted during task creation, Liza derives it from the selected `role_pair`'s doer role. For legacy/non-pipeline data, the `type` field maps to an ordered role workflow via a static registry:

| Type | Workflow | Description |
|------|----------|-------------|
| `coding` | coder → code-reviewer | Standard code implementation with review |
| `planning` | code-planner → code-plan-reviewer | Code plan creation with review. TDD gate exempt. |
| `epic-planning` | epic-planner → epic-plan-reviewer | Epic/spec planning with review. TDD gate exempt. |
| `us-writing` | us-writer → us-reviewer | User-story writing with review. TDD gate exempt. |
| `integration` | integration-analyst → integration-reviewer | Branch-wide integration analysis. TDD gate exempt. Analyst produces fix-task definitions as `output[]`; approved findings auto-transition to coding-pair fix tasks. |
| `architecture` | architect → architecture-reviewer | Architecture planning with review. TDD gate exempt. |

When the `type` field is empty and no `role_pair` is available, it defaults to `"coding"` for backward compatibility. Unknown types are rejected by `liza validate`. New task creation rejects explicit `type` values that conflict with the selected `role_pair`.

The task type is normally derived during task creation from the Planner's selected `role_pair`; `liza add-task --type` is an explicit override only when it matches that role-pair. Pipeline-aware claiming uses `role_pair` for role eligibility.

See [State Machines — Type-Aware Claimability](../architecture/state-machines.md#type-aware-claimability) for the formal claimability rule.

### Multi-Phase Planning

For complex goals (>3 functional areas or >~8 estimated output entries), the orchestrator
creates multiple sequential planning tasks instead of one. Each phase covers a non-overlapping
scope boundary of the goal. Tasks use the same role-pair and are chained with sequential
`depends_on` (phase-2 depends on phase-1, phase-3 on phase-2, etc.).

Planners in later phases see a PHASE CONSISTENCY RULE requiring them to mark BLOCKED
(via `liza_mark_blocked`) if their plan cannot reconcile with prior phases' plans.
This blocking path is orthogonal to attempt exhaustion — it does not increment the task's attempt counter.

## Provider Output Prerequisites

Authors encode every Scope task/code-plan precondition in legal concrete task
dependencies or typed `provider_dependencies`; reviewers and the orchestrator's
`plan-check` reconcile those fields with the plan before handoff. Runtime
scheduling enforces structured data, not arbitrary prose. A dependency on a merged
architecture does not imply a wait for its future code plans.

`provider_dependencies` names an existing provider, its configured per-subtask
transition and selected output indexes. Children may be unborn. The consumer stays
held until the provider is `MERGED`, the transition is executed, and every selected
child exists with the expected parent/target role-pair and is `MERGED`;
`APPROVED` alone is insufficient. Discovery and under-lock claim/reclaim checks
agree. Unassigned unblock may restore a dependency-held task; assignment remains
refused while a prerequisite is unmet. Task reads report the same unmet set and
its chain heads as `waiting_on`; readiness assessments use it, never `depends_on`
alone.

A wait that orders the generated plan's writers rather than the plan goes in
`descendant_dependencies`: the plan stays claimable, and every output it writes
receives the wait as an ordinary declaration, so its writers keep their order
([ADR-0193](../architecture/ADR/0193-descendant-provider-dependencies.md)).

An added task has no parent, so a stage whose every outgoing transition is
many-to-one (default: a story) cannot move it on. It is commissioned in one
`add-tasks` request with a task of the transition's target role-pair that
depends on it, committed atomically; `add-task` refuses it alone
([ADR-0217](../architecture/ADR/0217-dead-end-stages-commissioned-with-their-delivery-task.md)).

A writer inserted ahead of an existing one is placed with `provider_reservations`
(single-item `add-tasks` with `reserve_successors`, or `reserve-provider`): the
reserved writer stays unclaimable until every child the provider generates at
the transition has merged, however many outputs it authors
([ADR-0195](../architecture/ADR/0195-provider-reservations-for-inserted-writers.md)).
A correction writer's plan or direct allocation records a reviewed `## Placement`
under the governing rule's correction case; the orchestrator rechecks each named
successor is unstarted and reserves it before passing the hand-off
([ADR-0199](../architecture/ADR/0199-human-decisions-before-freeze-and-reviewed-correction-placement.md)).

This is an explicit cross-stage exception, leaving ordinary downstream
`depends_on`/`task_depends_on` invalid. Authoring, handoff and crash recovery
validate the combined graph, including future production and inherited/sibling
edges. Invalid, missing, partial or retired provider evidence fails closed.
Selected outputs with nonempty `kind` are unsupported because deduplication
can change child identity.

Missing generated declaration copies keep affected children held and producer
output live until recovery restores them, even with an executed transition marker.

Consumer replan and direct-edge repairs preserve declarations. A referenced
provider or selected child cannot be retired/replanned while live declarations
name it. Before retrying a provider change, cancel or replace the referencing
consumer through authorized lifecycle operations; a reviewed replacement must
omit that reference or name another intended provider. Retaining the same reference
retains the refusal. Retire any live producer declaration likewise; concrete
`retarget-dependency` does not rewrite provider declarations. Never blindly
retarget output positions. An unexpanded MERGED provider may instead receive a
bounded independently reviewed amendment under its existing identity; see
[Reviewed plan corrections](#reviewed-plan-corrections). Legacy prose-only blocks require
reviewed structured correction before restoration; merely unblocking repeats
the missing-edge failure. Omitted fields retain legacy runtime behavior; no
automatic migration or promotion of architecture dependencies occurs.

Exception (ADR-0185, ADR-0186): the output of an unexpanded plan (MERGED, no
transition marker, no child) holds neither a provider it names directly nor a
selected child retired other than by replan (a child replan still holds, since
lineage would hide the change). Such a retirement leaves that declaration stale
but retained: plan-check refuses to pass
the plan (or reports it as needing reconciliation once passed), every hand-off
refuses the entry, and `replan` warns. Re-author through reviewed amendment when
existing slot identities can remain fixed, otherwise replan with authorized
consumer retirement.

Exception (ADR-0187, ADR-0190): the task-level declaration of an unstarted
consumer (initial status or BLOCKED, never claimed, no assignee, lease, worktree
or pending hand-off) does not hold them either. The retirement, or the replan of
a directly named provider, blocks the consumer,
naming the declaration; replace or cancel it. Unblock, claim and `replan`
refuse to carry the stale declaration forward. A refused retirement names
every holder.

Exception (ADR-0188): draft output, whose owner is in its initial, executing,
rejected, submitted, reviewing or quorum status, BLOCKED or
INTEGRATION_FAILED (not approved), follows the unexpanded-plan rule above. The
consumer re-authors it in place: `set-task-output` refuses a stale declaration,
submission refuses stored output still carrying one, and an approving verdict
is refused so the reviewer rejects. A BLOCKED consumer gains a re-authoring
question and a `provider_declaration_stale` history entry, which wake its
triage. An externally reconciled INTEGRATION_FAILED draft becomes a stale
unexpanded plan (ADR-0185).

A replanned selected child resolves to its replan successor (same slot, same
parent), a child replaced by same-pair `replace-task` resolves to its
replacement (ADR-0191), and a child replaced by a unique same-pair
plan-declared successor resolves to that successor (ADR-0214): the
replacement neither refuses on nor blocks its consumers, which wait for the
successor. Without a unique successor the child
stays retired. A replanned provider
is never remapped. Replan clones dependencies through live successors. A MERGED,
untransitioned plan still naming a replanned upstream is repaired with
`retarget-dependency` only toward that upstream's MERGED successor, and only when
its output already names the successor and no longer names the retired lineage;
otherwise replan it.

See [Provider Dependencies](../architecture/blackboard-schema.md#provider-dependencies),
[ADR-0181](../architecture/ADR/0181-provider-output-dependencies.md),
[ADR-0184](../architecture/ADR/0184-replan-lineage-dependency-repair.md),
[ADR-0185](../architecture/ADR/0185-stale-provider-declarations-on-unexpanded-plans.md),
[ADR-0186](../architecture/ADR/0186-stale-selected-child-slots-on-unexpanded-plans.md),
[ADR-0187](../architecture/ADR/0187-stale-provider-declarations-on-unstarted-consumers.md),
[ADR-0188](../architecture/ADR/0188-stale-provider-declarations-in-draft-output.md),
[ADR-0190](../architecture/ADR/0190-replanned-providers-release-unstarted-direct-declarations.md),
[ADR-0191](../architecture/ADR/0191-replace-task-successors-carry-selected-child-slots.md) and
[ADR-0214](../architecture/ADR/0214-plan-declared-replacements-carry-selected-child-slots.md).

## Reviewed Plan Corrections

`amend-plan ORIGINAL --reason TEXT` creates a separate initial same-pair
correction with `amends_plan: ORIGINAL`; it follows ordinary claim, submission,
independent review and merge. ORIGINAL remains MERGED with its review metadata,
provider identity and satisfied ordinary dependencies. Begin requires planning
output, no children/executed transition/retirement/human hold and installs a
pending fence atomically. This is the legacy empty-mode amendment; explicit modes below
may also correct expanded architecture. Every generation path, including operator proceed,
many-to-one and crash recovery, respects that fence. Correction tasks never
generate ordinary children or serve as providers.

After review and merge, `amend-plan ORIGINAL --apply CORRECTION` adopts its
output under ORIGINAL only after independent review/ancestry, unchanged existing
slot identity and prospective-graph checks. Dependencies, inherited inputs,
validation/prerequisites and runtime inputs may change; producer slots may
append. Description, completion criteria, scope, refs, kind, supersession,
decomposition and permission/classification fields stay fixed. Other material
changes require a reviewed replan and authorized consumer retirement. Apply
retains original attribution, appends provenance, clears pending and old
pass/notes, preserves a later human hold, and retires only the correction's
handoff. The original then requires fresh handoff review. Repeated apply is a
no-op, never a hold release.

A merged correction can fail apply after provider retirement or integration
drift. `amend-plan ORIGINAL --replace-pending CORRECTION --reason TEXT`
quarantines the exact unapplied MERGED or normally cancelled ABANDONED
correction and creates fresh same-pair review work while preserving the original
fence and hold. Active or applied corrections refuse. Reconcile already merged
artifact changes in the new review; no terminal task reopens and no abort drops
the fence over unreviewed evidence. When every correction since the last
applied one is ABANDONED with no recorded commit in integration, an operator
may instead release it with `--withdraw-pending
CORRECTION --reason TEXT`.

The original output manifest and ordered correction history preserve allocation
authorship. Latest applied independent review controls current authority;
earlier independently reviewed merged manifests, including reconciled
quarantined predecessors, may establish unchanged allocation origins. Validate
matching spans, allocations, proofs and review/merge ancestry; do not overwrite
original review facts or use a discarded draft as authority. Children retain
the original parent ID and actual effective review commit, and reference context
retains relevant original/correction carriers. An already-started child may keep its adopted
historical review SHA only while that independent review remains in ancestry and its
allocation and resolved proofs match current authority; stored receipts are not rewritten.
Fresh children adopt the latest applied review.

`amend-plan ORIGINAL --contract --reason TEXT` commissions existing referenced
architecture contract-prose correction. `replan ORIGINAL --preserve-output-identity`
commissions same-pair `ORIGINAL-replan-N` through `amends_plan`, leaving ORIGINAL
MERGED and provider selectors unchanged. Both adopt with `amend-plan ORIGINAL
--apply CORRECTION`, preserve the complete ordered manifest (refs, ownership,
classifications, commands, provider/runtime declarations, prerequisites and fanout),
and refuse changed acceptance allocations or approved resolved proofs. Architecture edits
are limited to the referenced Scope's exact nested `#### CONTRACT` subsection;
surrounding Scope metadata/other subsections stay byte-identical, and bare refs refuse
edits. Unused nonarchitecture planning originals may preserve referenced plan prose
outside frozen strict acceptance allocations. New files and implementation edits refuse.
Expanded originals must be architecture tasks; preserving an unused planning output is
also supported. Pending corrections fence applicable consumer admission/submission along
declared ancestry while correction work remains runnable. Incompatible apply retains the
fence for `--replace-pending` review. Ordinary destructive replan and legacy scheduling
amendments keep their earlier semantics. `--trigger` records explicit repair attribution;
omission is unknown, never inferred from the reason or task ID.

Architecture may generate coding children directly only through an explicitly configured
exclusive `coding-allocation` route. Flat output entries all set `coding_allocation: true`
and share one exact `arch_ref` Scope; each distinct exact `plan_ref` names an allocation
heading inside it with strict Acceptance Contract, future coder-authored manifest path,
`decomposition.owned_files` and nonempty matching canonical validation. Architecture review
covers design and allocation; manual handoff disposition and quorum remain. Specialized
`architecture-to-coding` omits code-planning; master `architecture-main-to-coding` also
omits specialized architecture. Fanout, RCA-required work, kind markers and
`descendant_dependencies` retain ordinary stages; direct allocation refuses those markers
rather than dropping writer waits. Immediate provider dependencies remain supported.
Legacy unmarked output and frozen topologies keep their prior routes; marked output on
an unsupported topology refuses. See [ADR-0198](../architecture/ADR/0198-frozen-interface-corrections-and-direct-coding-allocation.md).

For harmless supplemental hook/probe guidance, `plan-check ORIGINAL --pass
--notes-file FILE` selects output indexes through strict JSON records
`{output_index, message}`. Unique non-dedup slots receive bounded advisory notes
with original parent/output provenance during normal generation and recovery;
both doer and reviewer see them. Notes cannot replace missing producers,
provisioning or durable runtime-input declarations, or change canonical
acceptance, scope, contracts or order. Identical passed replay is a no-op;
changed notes require clear/recheck before generation. See
[ADR-0197](../architecture/ADR/0197-reviewed-plan-amendments-and-validation-notes.md)
and [schema](../architecture/blackboard-schema.md#reviewed-plan-amendments).

## Iteration Protocol

**Assignment ownership:** An agent may be assigned to only one non-terminal task.
When it claims new work, the final claim transaction clears `assigned_to` and the
doer lease on its other dormant tasks, including rejected work and submitted
attempts still under review. Their status, worktree, base/review evidence,
reviewer ownership and counters survive. Each release advances the task lifecycle
to retire stale preparations and appends `doer_claim_released` naming the agent,
`previous_assignee` and newly `claimed_task`. Released rejected work is immediately
available to another eligible doer. Another executing assignment refuses the
claim, even if the agent's `current_task` is empty; a failed claim publishes no
releases. Terminal tasks and pipeline-declared clean states retain historical
assignments. Validation reports each conflicting pair of non-terminal assignments.

### Checkpoint Before the First Write

Every claim, reclaim after a rejection, attempt rollover and direct assignment
needs its own `write-checkpoint` before anything in the worktree changes,
uncommitted drafts included. A checkpoint counts only when its agent wrote it
after its own latest claim of the task, and it covers nothing written after that
claim ended. It declares files; it never widens the task's scope. See [ADR-0268](../architecture/ADR/0268-bind-writes-to-a-checkpoint-of-the-current-claim.md).

| Moment | What happens to an undeclared file |
|--------|------------------------------------|
| Tool call, where the provider has pre-tool hooks | A recognized edit, patch or shell write is refused. Reads, ignored files and paths outside worktrees pass |
| `write-checkpoint` | Refused if the file already changed. `--set-aside-drafts` moves such drafts to a directory it reports, restores the paths and writes the checkpoint |
| `submit-for-review`, `check-submission` | Refused by `checkpoint_coverage`, naming the paths |
| Claim of an existing worktree | The task becomes BLOCKED and the worktree is left as it is, so a retry meets the same refusal. So does a declared file edited since the claim that declared it ended |

A change is what differs from the last claim or submission, integration commits
taken by a rebase left out. `--set-aside-drafts` refuses, changing nothing, when a
path holds more than one version: a committed change, or staged content that
differs from the file. The refusal names the way out for each case.

### Checks the Session Starts Itself

The submission gate runs the canonical commands and signs a receipt. Whatever else
a doer or reviewer runs proves nothing to the engine, but agents quote it. Where the
provider has pre-tool hooks, the engine therefore compares each such check with the
commit it is quoted for ([ADR-0271](../architecture/ADR/0271-tie-direct-checks-to-their-checkout-and-commit.md)):

| Moment | What happens |
|--------|--------------|
| Before the check runs | Refused in the main checkout or another task's worktree. Otherwise its directory and the files it would see are recorded |
| `submit-for-review` | Lists the checks whose files were not the submitted commit's |
| `await-resubmission` | Lists the reviewer's checks that do not describe the new commit |
| `submit-verdict` | Lists those that do not describe the reviewed commit, and keeps the list in the verdict's history entry |

Each listed check is `wrong_checkout`, `stale` (other content) or `unverified` (its
checkout, its files or its place in the command leave a doubt). It stays listed when
the same command is attempted again. The list blocks nothing: the agent reruns what it
relies on, as a command of its own.

### Doer Claim Precedence

After handoff and owned-executing recovery, doer supervisors try eligible
candidates by tier, lowest numerical `priority` first, and go down to the next
tier only when every candidate of the one above failed. Within a tier they
prefer the agent's own rejected task, then other rejected or `INTEGRATION_FAILED`
rework, then fresh work. Within each class, more unique active transitive
dependents take precedence; exact ties are shuffled. Explicit priority remains
authoritative, including over lower-priority owned rework.

Impact follows unmet ordinary dependencies through replacement lineage and valid
typed provider prerequisites, including all selected pending children. It counts
materialized operationally active consumers, excluding terminal/clean history and
unborn output demand. This is a dependency-demand heuristic, not a duration-based
critical path. A halt, a degraded agent or a lost registration ends the pass;
any other failure moves on to the next candidate. Rejected work uses the normal reclaim transaction and iteration rules;
ranking never bypasses ownership, prerequisite, validation or pause checks.
See [ADR-0182](../architecture/ADR/0182-doer-rework-and-dependency-impact-priority.md)
and [ADR-0259](../architecture/ADR/0259-count-doer-claim-refusals-on-the-task.md).

### Ralph-Style Loop

Coder iterates until externally approved:

```
while task.state != APPROVED and iterations < max_iterations:
    extend_lease()
    work on task
    log_anomalies_as_they_occur()  # see roles.md for required types
    if ready:
        ensure_clean_git_status()
        record_commit_sha()
        request_review()
        # Wait model: exit and let supervisor restart
        exit(42)  # supervisor restarts; on restart, re-read blackboard for verdict

# After restart, check verdict:
if task.state == REJECTED:
    read feedback
    iterations++
    # continue loop on next restart

if iterations >= max_iterations and task.state != APPROVED:
    mark_blocked("max iterations reached without approval")
    exit(42)
```

**Wait Model:** Agents hold their session across the review boundary. After requesting review the doer calls `await-verdict`; after a REJECTED verdict the reviewer calls `await-resubmission`. Both use 540-second calls for registered Claude Code and 100-second calls for other tools, within the history-anchored wait budget. Reviewers retain their reservation across POLL; native tool yielding continues the same process. A system halt returns PAUSED with stop/resume guidance and releases the departed hold while preserving submitted work. A session never survives exit, so this is the only mechanism preserving context across a review cycle. On final expiry the agent exits and a fresh session picks the task up — affinity is best-effort, not guaranteed. See [Await Primitives](await-primitives.md).

**Logging:** Coder MUST log anomalies as they occur (not at end of task). See [Roles](../architecture/roles.md#coder-logging-duties) for required anomaly types.

### Quarantined Verdicts

Authenticated `submit-verdict` requires `--review-commit FULL_SHA`, the immutable
40- or 64-hex commit actually reviewed. A fenced substantive attempt is retained
as bounded evidence while the caller still receives an authority error. It
cannot advance task state, release a replacement agent, or contribute quorum.
Missing generation, malformed input, or an unknown task does not manufacture
substantive evidence. A valid unknown boundary is retained as permanently
unmatched, non-gating evidence for operator review.

An unresolved rejection blocks approval and merge of its matched boundary.
A stale approval conflicting with authoritative rejection history must also be
reconciled before that unchanged boundary can later merge. A current authorized
rejection may proceed; quarantined approval never forces acceptance. Matching
judgments without an opposite authoritative verdict do not impose a hold.
Evidence at A follows explicit chronological `review_commit_updated` A→B
history, including chains; unrelated resubmission does not inherit it. Relevant
ambiguous lineage fails closed with reconciliation guidance.

`reconcile-verdict TASK FINDING_ID DISPOSITION --reason TEXT --agent-id ORCHESTRATOR`
requires current registered orchestrator authority and capability. `refuted`
and `superseded` resolve a hold with justification; accepted rejection still
blocks the unchanged boundary, accepted approval creates no quorum, and
`escalated` keeps the hold pending for further judgment. Decisions append
actor/time/reason without changing the task lifecycle. Identical retries are
idempotent; changed decisions retain their predecessors. Findings arriving
after merge remain visible for operator reconciliation without reopening the
terminal task.

### Iteration Limits

| Role | Default Max | Rationale |
|------|-------------|-----------|
| Coder | 10 per attempt | Enough for complex tasks, bounded |
| Code Reviewer | 1 per review | Review should be decisive |
| Review cycles | 5 per attempt | Coder-Code Reviewer loop cap |
| Rejection RCA gate | 4 durable rejections per gate cycle | `high_churn_rejection_threshold`; classified RCA and disposition required before restore |

### Early Warning Thresholds

`liza tui` alerts before limits are hit (trajectory visibility):

| Metric | Warning | Cliff | Condition |
|--------|---------|-------|-----------|
| Coder iterations | Two below effective cap (8 by default) | Effective task/configured cap (10 by default) | Executing task in any role pair |
| Review cycles | Two below configured cap (3 by default) | Configured cap (5 by default) | Nonterminal tasks in any role pair |
| Rejection RCA gate | — | 4 (configurable) | Every reviewed task type; cycle-relative threshold, not a separate TUI warning |
| Attempt | — | 2 | Warning at attempt 2 start |

### Attempt Transitions

Tasks have at most two attempts. Each attempt is a structural lifecycle unit
with independent iteration and review cycle budgets.

| Trigger | Attempt 1 Result | Attempt 2 Result |
|---------|------------------|------------------|
| Iteration cap (10) reached | New attempt: Attempt=2, counters reset, worktree deleted | BLOCKED |
| Review cycle cap (5) reached | New attempt: Attempt=2, counters reset, worktree deleted | BLOCKED |

Attempt transitions are independent of agent identity. Within an attempt, all
claims share the same counter budget regardless of which coder is assigned.
An interrupted executing claim preserves the current iteration through the
`continuation` marker, including takeover after the old holder's lease expires.
Explicit rework and `--new-iteration` still consume a cycle. A preserved claim
without that marker must enforce the same effective cap as a fresh claim.
Continuation exempts only the iteration charge; exhausted review budgets still
escalate unless an authorized recovery explicitly resets that budget.

**Orthogonal to hypothesis exhaustion:** `failed_by` tracks agents whose
integrated change failed (see [Hypothesis Exhaustion Rule](#hypothesis-exhaustion-rule)).
Cap-triggered attempt transitions do not write to `failed_by`.

**Orthogonal to phase-consistency blocking:** Multi-phase planning allows later
planning phases to BLOCK immediately via PHASE CONSISTENCY RULE. That path is a
spec conflict / planning-scope escalation, not attempt exhaustion, and does not
increment `attempt` or trigger attempt transitions.

---

## Hypothesis Exhaustion Rule

If two different agents are recorded in a task's `failed_by`:

1. Task framing presumed wrong
2. Task cannot be reassigned unchanged
3. Planner must: rescope (→ SUPERSEDED), split, or abandon
4. Planner must identify and record root cause before rescoping; include it in `rescope_reason` and the log entry.

This prevents infinite polite failure.

**What counts:** a merge that fails because of the change itself — integration tests failed, post-merge state validation failed, or the worktree HEAD is not the approved commit — adds the merging agent to `failed_by`. The second distinct agent blocks the task in the same transaction.

**What does not:** a rebase or merge conflict (the integration branch moved), a broken review boundary (the reviewer only found it), and cap-triggered paths (iteration or review cycle limits). They neither write to `failed_by` nor block the task as exhausted, so a conflict on approved work always goes to `INTEGRATION_FAILED` for repair.

**After an unblock:** `failed_by` is kept, so the task wakes the orchestrator as `HYPOTHESIS_EXHAUSTED` until the orchestrator assesses it. `assess-hypothesis-exhausted` records the decision and changes neither status nor owner. The task then stays quiet until it is rejected or unblocked again, its dependencies change or become satisfied, or a human note targets it. Claims, checkpoints, submissions, approvals and conflicts do not wake the orchestrator.

If the task becomes BLOCKED during the turn, leave its disposition to
`assess-blocked`. A hypothesis assessment cannot replace an existing blocked
assessment or human request. A new attempt that clears exhaustion also
resolves the wake for that task.

Tracked via:
```yaml
tasks:
  - id: task-3
    failed_by:
      - coder-1  # first failure
      - coder-2  # second failure → hypothesis exhaustion
```

---

## Rescoping Audit Trail

When planner rescopes a blocked task:

1. Original task → `SUPERSEDED`
2. New task(s) created with:
   - `supersedes: [original-task-id]`
   - `rescope_reason: [root cause + rationale — ambiguity | missing dependency | architecture mismatch | invalid assumption | ...]`
3. Log entry records the rescope
4. Log entry includes a one-sentence root cause (what failed and why).

Original task history is preserved. No silent rewrites.

A corrective plan declares the original on each replacing output
(`output[].supersedes`); generating the children performs steps 1-2 and
retargets the original's consumers in one transaction. See
[Plan-declared replacement](replacement-transactions.md#plan-declared-replacement).

---

## Blocked Escalation

| Condition | Escalation |
|-----------|------------|
| Coder BLOCKED | Planner notified, may rescope |
| Code Reviewer and Coder deadlocked (5 cycles) | Planner intervenes (see Review Deadlock Protocol) |
| Integration failed | Task reclaimable with integration-fix scope |
| Review boundary metadata stale | Operator/supervisor runs `liza update-review-commit <task-id>`; task remains submitted/reviewable |
| Review base orphaned (no longer on the integration branch) | Reviewer supervisor heals it in place, or routes it to `INTEGRATION_FAILED` with the `rebase --onto` repair (ADR-0200) |
| Two agents recorded in `failed_by` | Hypothesis exhaustion → mandatory rescope |

### Review Budget Exhaustion Protocol

When Coder and Code Reviewer reach `max_review_cycles` (default: 5) without approval:

1. **Task transitions to BLOCKED** with `blocked_reason: "review_budget_exhausted"`
2. **Planner evaluates** the rejection/revision history:

| Planner Assessment | Action |
|--------------------|--------|
| Coder not addressing feedback | Reassign to different coder (preserves worktree) |
| Code Reviewer criteria unclear/shifting | Clarify spec, reset review_cycles, same coder continues |
| Genuine disagreement on approach | Rescope task with clearer constraints |
| Task fundamentally misframed | SUPERSEDED, create replacement task(s) |
| No viable path forward | ABANDONED (requires rationale in log) |

3. **Planner must log** `review_budget_exhausted` anomaly with assessment
4. **Work is NOT discarded** unless Planner explicitly chooses ABANDONED after assessment

**Key invariant:** Review-budget escalation waits for its own cap. The independent
rejection-RCA gate below may intervene earlier; it does not disable that backstop.

### Rejection RCA Gate

Every reviewed task type, including implementation and planning tasks, is gated
at `config.high_churn_rejection_threshold` durable rejections (default **4**;
unset or non-positive values use the default). `DurableRejectionCount()` uses
`review_cycles_total`, falling back when zero to history entries named `rejected`
or `review_verdict_rejected`. The count survives attempt transitions.

The REJECTED verdict transaction evaluates the gate after ordinary iteration and
review-budget escalation, and only if neither already escalated. At the threshold
it atomically transitions the task to `BLOCKED`, clears assignment and lease,
releases the doer, and seeds `task.rejection_rca`. The typed reason token
`rejection_rca_required` prefixes `blocked_reason` and is the blocked event's
`blocked_class`. Consumers use `RejectionRCAGateOpen()` (record present and no
disposition), not prose matching. `BLOCKED` prevents normal claim and submission;
`unblock-task` refuses an open gate.

A closed gate does not fire again on the next rejection: the next cycle is due
when the durable count reaches the previous record's `rejection_count` plus the
configured threshold. With no record the baseline is zero; an open gate is never
re-seeded. A new cycle replaces the live record, clearing the prior caller fields
and disposition; immutable history retains every earlier cycle.

#### RCA and disposition requests

The orchestrator records the classified RCA with
`record-rejection-rca <task-id> --rca-file <file> --agent-id <orchestrator-id> --json`.
The JSON file is exactly `RejectionRCARequest`:

```json
{
  "schema_version": 2,
  "summary": "Three attempts to prove every file open is recorded; one session lacked the tool.",
  "contributions": [
    {
      "rejection_index": 1,
      "categories": ["capability_failure"],
      "evidence": ["Review history entry 1: required validation tool unavailable."]
    },
    {
      "rejection_index": 2,
      "categories": ["product_defect"],
      "evidence": ["Review history entry 2: the recorder misses symlinks."]
    }
  ],
  "commitments": [
    {
      "kind": "demanded_proof",
      "statement": "the test recorder lists every file the process opens",
      "owner_document": "specs/plans/recorder.md#validation",
      "findings": [{"rejection_index": 2, "finding": "the recorder misses symlinks"}],
      "answer": "should_change",
      "reason": "Three attempts went into the recorder and none into shipped behavior.",
      "correction": {"kind": "reviewed_correction", "reference": "recorder-plan-fix"}
    }
  ]
}
```

Contributions classify rejection causes as one or more of `product_defect`,
`capability_failure`, `lifecycle_retry` or `unknown`. Mixed causes use multiple
categories; unrecognized categories remain verbatim and visible, with telemetry
grouping them under unknown while distinguishing them from explicit `unknown`.
The summary is non-empty and bounded to 4096 bytes; there are at most 32
contributions with unique positive rejection indices, 1–8 categories per
contribution (64 bytes each), and at most four evidence entries (256 bytes each).
An index above the task's durable rejection count fails a state precondition,
not structural validation.

**Commitments.** A `product_defect` says the work missed something it was held
to; `commitments` says what that was and whether it still holds, given what it
has cost ([ADR-0261](../architecture/ADR/0261-question-the-commitment-behind-repeated-rejections.md)).
They are required when any contribution is a `product_defect` and refused
otherwise, because capability and lifecycle failures question nothing about the
work. Each commitment has:

| Field | Content |
|-------|---------|
| `kind` | `requirement`, `design_choice` or `demanded_proof` |
| `statement` | What the work was held to (512 bytes) |
| `owner_document` | The document that owns it (256 bytes); recorded, not resolved |
| `findings` | 1–16 of `{rejection_index, finding}` (256 bytes each): the findings it explains. An index must name a `product_defect` contribution, and every such contribution needs at least one finding |
| `answer` | `holds`, `should_change` or `owner_decides` |
| `reason` | Why, given the cost so far (1024 bytes) |
| `correction` | Only with `should_change`, once it is corrected: `{kind, reference}` (256 bytes), see below |

A request holds at most eight commitments. A `reviewed_correction` references a
task merged here after an independent review; a task merged by external
reconciliation does not qualify. An `authorized_replacement` references a human
decision, which is recorded and not looked up. The engine checks that each
commitment is answered and each correction recorded, not that the answers are
right.

The stored `RejectionRCARecord` separates provenance: the gate seeds
`schema_version`, `threshold`, `rejection_count`, `gated_at` and `gating_commit`;
recording writes normalized `summary`, `contributions` and `commitments`, then derives
`fingerprint`, `recorded_at` and `recorded_by`. Seeded values remain unchanged,
except that `schema_version` becomes the request's.
Requests cannot supply record-only fields. Identity covers only the normalized
request, so whitespace/category-order-equivalent resubmissions return `NO_CHANGE`
without another history entry; materially changed RCA content replaces the caller
fields and appends `rejection_rca_recorded`.

Next, the orchestrator calls
`resume-rejection-rca <task-id> --disposition-file <file> --agent-id <orchestrator-id> --json`
with exactly `RejectionRCADispositionRequest`:

```json
{
  "schema_version": 2,
  "recovery_path": "commitment_correction",
  "rationale": "The plan now asks for a smaller proof; resume against it."
}
```

The recovery path is a closed enum from the table below. Rationale is bounded to
4096 bytes and required for `human_override`. A recorded RCA is required before
resume. The stored disposition contains `recovery_path` and `rationale` plus
derived `restore_mode`, `actor` (authenticated agent), `lifecycle_version`
(task lifecycle revision), `decided_at` (transaction time) and `iteration_exempt`.
Resume closes the gate but leaves the task `BLOCKED`.

The recorded commitments decide which path resume accepts:

| Recorded commitments | Accepted paths |
|----------------------|----------------|
| None, or every one `holds` | every path except `commitment_correction` |
| One `should_change`, without its correction | `rescope`, `human_override` |
| One or more `should_change`, all corrected | `commitment_correction`, `rescope`, `human_override` |
| One `owner_decides` | `human_override` only |

While the gate is open and a commitment is `owner_decides`, the task is on hold:
`supersede-task`, `replace-task` and plan-declared replacement refuse it too, so
the question cannot be dropped with the task. A new analysis that records the
owner's answer, or `human_override`, releases it. `cancel-task` stays available.

A record stored with schema version 1 stays valid. If it is still open and holds
a `product_defect`, only `rescope` and `human_override` accept it as it is; the
other paths need a new analysis.

Resume never stores a path its analysis refuses. State that holds such a pair is
invalid, and `unblock-task` refuses it before any Git effect. A version 1 record
that is already closed keeps the path it was closed with.

#### Restore modes

Only `unblock-task` restores a `BLOCKED` task, preserving dependency, worktree and
`--rebase-on` validation. By default every restore is a continuation: the resume
consumes no iteration. `--new-iteration` makes it consume one; `--assign-to` only
picks the doer that resumes now (see
[ADR-0170](../architecture/ADR/0170-continuation-is-the-default-unblock.md)). An
unassigned continuation sets `continuation`; the next claim of the preserved
worktree consumes it instead of incrementing `iteration`, and any attempt-state
reset clears it. For a closed gate, the restore mode fixes the iteration choice:

| Recovery path | Restore mode | Authorized restoration |
|---------------|--------------|------------------------|
| `implementation_correction` | `claimable` | Requires `--new-iteration`, assigned or not |
| `commitment_correction` | `claimable` | Requires `--new-iteration`, and a resume commit that contains every reviewed correction |
| `capability_reroute` | `assign` | Refuses `--new-iteration`; reroute validation without forcing a code change |
| `lifecycle_repair` | `assign` | Refuses `--new-iteration`; repair ownership without consuming a product iteration |
| `rescope` | `none` | Unblock refused; route to supersession |
| `human_override` | `claimable` | Requires `--new-iteration`, with a recorded rationale |

For `commitment_correction`, `unblock-task` checks the exact commit the task
resumes on: the `--rebase-on` target, else the preserved worktree's HEAD, else
the commit a fresh claim starts from. It refuses, before changing anything, when
that commit lacks a reviewed correction. Until the next rejection, doer and
reviewer prompts name the corrected commitments above the prior rejection, with
the findings each one lifts; its other findings still apply.

For capability and lifecycle paths, resume sets `iteration_exempt` and resets
`review_cycles_current` to zero; it leaves `iteration` and the durable total
unchanged. The continuation restore, not the exemption field, avoids the next
increment. The RCA record survives successful unblock. Dependency-held unassigned
restores remain unclaimable until dependencies finish; assignment still requires
satisfied dependencies. A task with `validation_prerequisites` refuses
`--assign-to`, so it restores unassigned and its supervisor claims it after a
fresh target-session preflight.

`--scope-exception-file` adds a bounded in-task scope exception to a coding
task's restore: 1-8 repository-relative files, the change permitted there and
what must stay unchanged, recorded on the `unblocked` history entry. Later doer
and reviewer prompts treat it as added file scope only; acceptance, provider
dependencies, review boundary and lifecycle gates are unchanged. The
orchestrator uses it instead of a correction plan when the blocked task can
close the gap in test support, fixtures or its own constants with production
code and merged contracts unchanged
([ADR-0206](../architecture/ADR/0206-in-task-scope-exceptions.md)).

`--budget-exception <seconds> --budget-ruling <decision-id>` records a
human-ruled canonical admission budget raise on a coding task's restore
(1-14400 s, ruling required). Admission then uses the larger of the reviewed
`timeout_seconds` and the largest recorded exception; commands, order and
acceptance are unchanged. The orchestrator uses it instead of a correction plan
when admission timed out and only the budget is wrong
([ADR-0207](../architecture/ADR/0207-admission-budget-exceptions.md)).

#### Infrastructure-only contention holds

`mark-blocked --state-lock-timeout` or explicit assessment adoption records a
`state_lock_hold` bound to the current BLOCKED episode and canonical reason/
questions. The tag's publication sequence is insufficient for recovery: only a
strictly later successful state mutation signals restored acquisition.
The orchestrator uses the existing unassigned unblock path as a continuation
after rechecking authority, original transition/tag, RUNNING mode, sprint
admission, fully satisfied direct/provider dependencies and worktree health.
Human asks, repairs, any rejection-RCA obligation and unresolved lifecycle
preparation exclude automatic recovery. A changed block cannot inherit the tag.
Refused holds stay BLOCKED; unchanged refusals neither republish metadata nor
repeatedly wake a provider. Physical worktree health is rechecked while waiting.

#### Durable event details and backstops

The inline `TaskHistoryEntry.Extra` keys form the telemetry contract:

| Event | Detail keys |
|-------|-------------|
| `blocked` from the gate | `blocked_class` = `rejection_rca_required`, `threshold`, `rejection_count`, `gated_at`, `first_rejection_at` (earliest durable rejection) |
| `rejection_rca_recorded` | `fingerprint`, `threshold`, `rejection_count`, `gated_at`, `causes` (sorted distinct categories, retaining unknown values), `contribution_count`, `recorded_by`, `commitments` (as recorded; absent when there are none) |
| `rejection_rca_resumed` | `fingerprint`, `recovery_path`, `restore_mode`, `actor`, `lifecycle_version`, `decided_at`, `iteration_exempt`, `gated_at` (cycle being closed) |

Event timestamps use RFC3339. Cumulative gate counts, causes, escalation timing,
dispositions and convergence come from history; only the currently open gate is
read from the live record. Re-gating therefore cannot erase earlier audit evidence.
Token attribution is reported separately by usage reporting.

Existing review-budget limits and `planning_review_churn` detection remain active
backstops. The default gate at four rejections precedes the default budget cap of
five; after recovery, budget escalation still applies at its own cap (with only
the capability/lifecycle current-cycle reset described above). Lifecycle outcomes,
replay and safe actions follow [Lifecycle Results](lifecycle-results.md#result-contract).
See [ADR-0145](../architecture/ADR/0145-rejection-rca-gate.md) and
[ADR-0261](../architecture/ADR/0261-question-the-commitment-behind-repeated-rejections.md)
for the decisions.

### Integration-Fix Protocol

When merge fails (INTEGRATION_FAILED):

1. **Any coder may claim** — not restricted to original coder, but refused while another live coder's session still has the task as `current_task` ([ownership](worktree-management.md#integration-fix-ownership))
2. **Worktree is reused** — contains the conflicting state
3. **Claimer must set** `integration_fix: true` on claim
4. **Scope is limited** — resolve conflict only, no new features
5. **After resolution** — normal review cycle applies

```bash
# Claim integration-fix task
liza claim-task task-3 coder-2
```

---

## Scope Discipline

### Task Scope is Hard Boundary

- Work only on claimed task
- No modifications outside task scope, even if "obviously needed"
- No "while I'm here" fixes
- No prerequisite work unless explicitly part of task

### Discovery Protocol

If coder discovers adjacent problem:

1. Do not fix
2. Log to blackboard as potential new task:

```yaml
discovered:
  - id: disc-1
    by: coder-1
    during: task-3
    description: "API client has no timeout, could hang indefinitely"
    severity: high
    recommendation: "New task: add configurable timeout"
```

3. Continue with original task

Planner decides whether to create new task.

---

## Context Exhaustion Handoff

At 90% context capacity:

1. STOP at next safe point (not mid-edit)
2. Commit any pending changes
3. Write structured handoff to blackboard:

```yaml
handoff:
  task: task-3
  agent: coder-1
  context_used: 92%
  timestamp: 2025-01-17T15:00:00Z
  # REQUIRED (1 phrase max each — degraded agent can still produce this)
  summary: "Implementing retry logic, core mechanism done"
  next_action: "Add exponential backoff for 429 responses"
  # OPTIONAL (include if context allows)
  approach: "Using tenacity library. Decorator pattern."
  blockers: "Edge case: API returns 429 with Retry-After"
  files_modified:
    - src/api/client.py
    - tests/test_client.py
  next_steps:
    - Add exponential backoff
    - Handle 429 with Retry-After header
```

### Handoff Field Requirements

| Field | Required | Constraint | Rationale |
|-------|----------|------------|-----------|
| `summary` | Yes | 1 phrase max | What state is the task in? |
| `next_action` | Yes | 1 phrase max | What should replacement do first? |
| `approach` | No | — | How was it being implemented? |
| `blockers` | No | — | What's blocking progress? |
| `files_modified` | No | — | Which files were touched? |
| `next_steps` | No | — | Remaining work items |

**Rationale:** An agent at 90% context is degraded but can still produce two phrases. Required fields bound the minimum viable handoff; optional fields capture richer context when available. This doesn't solve degradation but bounds its impact on handoff quality.

4. Set `handoff_pending: true` on task in blackboard
5. Exit with code 42
6. Supervisor restarts agent process (fresh context)
7. On startup, agent checks task's `handoff_pending` flag:
   - If `true` AND agent ID matches handoff → verify the preserved worktree, clear the flag, read the handoff and resume.
     Missing metadata or an unhealthy worktree immediately blocks the task for repair.
     The supervisor clears the pending flag and releases ownership only if the
     observed handoff still matches. It can then claim other work.
   - If `true` AND agent ID differs → this is the replacement agent, read handoff, claim task
   - If `false` → normal startup (context exhaustion was for different reason)

**Note:** "Fresh agent" means fresh LLM context, not necessarily different agent ID. The supervisor restarts the same agent process; whether it's the "same" agent depends on whether handoff was to self or replacement.

### Context Tracking (v1 Limitation)

Claude Code does not expose token usage programmatically. The `context_percent` field in the blackboard is aspirational for v1.

**v1 Approach: Iteration Proxy**

Instead of measuring context, agents use iteration count as proxy for context pressure:

- After N iterations on a single task without resolution → consider handoff
- If response quality degrades noticeably → initiate handoff
- Agent self-reports: "Context feels constrained, initiating handoff"

The 90% trigger becomes heuristic, not measured:
- Many tool calls in sequence
- Repeated re-reading of same files
- Difficulty holding task state

**Handoff remains mandatory behavior.** The trigger is approximate.

---

## Integration-Fix Ownership

See [Worktree Management — Integration-Fix Ownership](worktree-management.md#integration-fix-ownership) for the canonical definition.

---

## Session Initialization

### Human Bootstrap Sequence

Before agents can run, human must initialize the project:

1. **Write goal spec:** Create a goal specification document
   - Default location: `specs/vision.md` (copy from `templates/vision-template.md`)
   - Alternative: Use a custom path for feature-specific goals
   - Fill in goal context and success criteria
   - Planner cannot decompose goal without this document

2. **Initialize Liza state:** `liza init "Goal description" --spec [spec_ref]`
   - `spec_ref` defaults to `specs/vision.md` if not provided
   - Requires the spec file to exist at the specified path
   - Creates `.liza/` directory structure
   - Creates `state.yaml` with goal (including `spec_ref`) and sprint initialized
   - Creates `log.yaml`

3. **Start watcher:** `liza tui` in separate terminal
   - Monitors for CHECKPOINT, anomalies, circuit breaker triggers

4. **Start agents:** Launch Planner, then Coders/Code Reviewers as needed
   - Each in separate terminal for observation

### Agent Startup Sequence

1. Read `~/.liza/CORE.md` → symlink to `<project>/contracts/CORE.md`
2. CORE.md contains universal rules and mode selection
3. State: `"Mode: Liza [role]"` (Planner/Coder/Code Reviewer)
4. Read `contracts/MULTI_AGENT_MODE.md` (Liza-specific rules)
5. Read project context: `REPOSITORY.md`, `specs/`, relevant docs
6. Read `.liza/state.yaml`
7. Check for PAUSE/ABORT/CHECKPOINT files → if found, exit(42) immediately
8. Read `human_notes` if present
9. **Verify lease if resuming task** — abort if lease lost
10. Read `handoff` notes if present for assigned task
11. Role-specific initialization (below)
12. Announce ready: `"[Role] ready. Reading blackboard."`

### Planner Initialization

1. Read specs to understand goal context
2. If no goal defined: exit(42) — human must define goal via bootstrap sequence
3. If goal defined but no tasks: decompose into tasks (write as DRAFT first)
4. Verify specs exist for tasks; if not, flag for human
5. Finalize DRAFT → READY when plan complete
6. If tasks exist: monitor for blocked/escalation conditions
7. Write initial goal-alignment summary

### Coder Initialization

**Note:** The supervisor (`liza agent`) claims tasks and creates worktrees BEFORE spawning the coder. The coder receives its assigned task in the bootstrap prompt.

1. Extract task ID and worktree path from bootstrap prompt
2. Verify assignment in state.yaml (status IMPLEMENTING, assigned_to matches self)
3. Read the **full task entry** from blackboard (all fields: description, done_when, validation, destructive_db, scope, iteration, rejection_reason, etc.)
4. Read specs relevant to task (using task's `spec_ref`)
5. **For iteration 2+:** Read and address prior `rejection_reason` (extracted into prompt by supervisor)
6. If task under-specified (no clear spec) → BLOCKED with clarifying questions (see [Blocking Protocol](../architecture/roles.md#blocking-protocol))
7. Enter worktree, begin iteration loop

### Code Reviewer Initialization

**Note:** The supervisor (`liza agent`) assigns review tasks BEFORE spawning the reviewer. The reviewer receives its assigned task in the bootstrap prompt.

1. Extract review task ID and worktree path from bootstrap prompt
2. Verify assignment in state.yaml (status READY_FOR_REVIEW, reviewing_by matches self)
3. Verify commit SHA matches worktree HEAD
4. Read the **full task entry** from blackboard (all fields including `validation`, `destructive_db`, and prior `rejection_reason` for iteration 2+)
5. Read specs relevant to task (using task's `spec_ref`)
6. Examine worktree, validate against spec and `done_when` criteria, run task-declared `validation` commands when present, preserve any destructive DB marker exactly, and produce verdict
7. **For iteration 2+:** Compare current submission against prior rejection — report which issues are RESOLVED, STILL PRESENT, or PARTIAL
8. On approval: execute merge

## Validation Session Readiness

For tasks declaring `validation_prerequisites`, successful worktree setup is
followed by checks in the effective assigned session environment before fresh
claim, owned/handoff resume, reviewer claim or await-based executable reclaim.
A passive reviewer waiting for resubmission must check the submitted commit
before resuming review. The final provider launch gate revalidates independently.
Legacy tasks without declarations retain their existing prerequisite behavior.

The checks bind to the current generation, exact canonical command contract,
worktree/review commit and integration revision. They run outside the blackboard
lock, with identity revalidation before assignment/start. A merged dependency
or a prior success cannot make an existing session ready without a fresh check.
Failure preserves worktree, output and review evidence, releases executable
ownership coherently, and does not count as a coding/review iteration failure.

An operator unblocks a declared task without `--assign-to`; the target supervisor
must claim it from its own execution context. Pool repair distinguishes recent
task-specific prerequisite failure from absent role capacity. See the
[validation prerequisite protocol](validation-prerequisites.md) for declarations,
bounded retry, safe diagnostics, and repaired-session revalidation.

## Integration Phase

Integration first establishes bounded local coverage, then independently reviews
the seams between plans across global generations. `goal.base_commit` remains
the stable goal lower bound. Each analysis pins an immutable source commit.

### Deep Review of the assembled goal

After clean adaptive integration and required final-suite coverage, an enabled
implementation goal schedules one Deep Review task per generation. The analyst
and reviewer use the same worktree in sequence. Both assess the pinned source,
and the binding verdict covers the analyst's submitted report commit. The
reviewer records a separate assessment before reading the current report, then
reconciles all recorded assessments against that report. A rejection stays
within the generation. Replacing a reviewer preserves earlier independent
findings.

The first generation challenges the original goal, governing documents, tests,
and every goal-owned reviewed change at system scope. It also reviews every
change from the goal's base commit to the pinned source, commits outside any
reviewed task range included (a direct commit, a task outside any plan, a merge
from another branch), because the listed task ranges leave those out. All
of it counts as goal-owned: a P0–P2 found in any of it is the goal's to repair.
Later generations check
the prior closure conditions, intervening changes and their transitive effects.
Every confirmed goal-induced P0–P2 requires a repair even if found late or in an
unchanged consumer. Critical observations escalate immediately, and unrelated
or lower-priority observations enter the discovery queue. An observation ID
names one observation across the whole Deep Review task, analyst and reviewer
alike: recording the same observation again (same author, description,
recommendation and severity) is a harmless replay, also when repeated within
one call, but an ID already recorded, earlier or within the same call, with a
different author or content refuses the whole submission and records nothing
from it; record a new observation under its own ID.

Approved findings generate ordinary reviewed coding repairs. Their accepted
report, source and closure conditions feed the adaptive skip, focused or full
integration paths in ADR-0255, using a separate recheck allowance. Repairs that
a reached limit refuses stay recorded in the report and wake no one. A person's
approved budget change
([ADR-0267](../architecture/ADR/0267-a-person-approves-each-integration-budget-change.md))
admits them once, through the same reviews. Completion
requires both clean verdicts and the applicable suite evidence at live HEAD.
The [Deep Review decision](../architecture/ADR/0257-deep-review-completion.md)
records how the engine owns these boundaries.

### Lifecycle

1. **Settle and freeze planning exactly once.** Planning is settled only after
   every pre-integration planning source is terminal, each eligible
   coding-producing output and transition is consumed, and the resulting coding
   work is terminal. Partial planning handoff does not open this boundary. The
   first settled evaluation persists `integration.contributing_set`; subsequent
   evaluations validate and reuse that frozen cohort rather than recomputing it.
   A contributing scope is a pre-integration `code-planning-pair` with at least
   one distinct root coding lineage that produced merged work.
2. **Apply the zero-slice rule.** Fewer than two contributing scopes means no
   coverage records, zero slice analyses, and direct global analysis through an
   existing valid `integration-pair`. Only with multiple scopes does every
   contributing scope require one coverage record. A one-lineage scope reuses
   approval attestation evidence for every merged leaf: reviewed task and
   acceptance criteria, reviewed commit, approver, validation, and merge commit.
   It does not persist reviewer reasoning and creates no slice. A scope with at
   least two distinct root lineages is a multi-lineage scope and receives
   exactly one slice analysis, identified by the deterministic key
   `slice:<plan-task-id>`.
3. **Review the bounded slice surface.** Slice metadata records the originating
   plan, root task IDs, merged descendant changes, affected paths, immutable
   source commit, and source snapshot paths that exist at that commit. This is a
   bounded review surface for intra-plan composition, not the entire goal.
   Coding, fix, and replacement lineage determines which merged leaves and
   repairs belong to the slice. Later sibling mutations do not reopen completed
   slices; their cross-scope effects belong to global review.
4. **Resolve findings fail closed.** Empty `output[]` records verdict `clean`.
   Findings record verdict `findings`, and the automatic phase transition creates
   standard reviewed coding fixes. A repair is resolved only by a merged fix or
   merged replacement lineage; superseded work waits for its replacement leaves.
   Unresolved blocked or abandoned findings fail closed and block fan-in. Slice
   task or review exhaustion likewise becomes explicit blocked closure rather
   than silently satisfying coverage.
5. **Run independent global analysis.** Global analysis waits for planning to be
   settled and all coding and integration repair work to be terminal. When the
   frozen cohort has multiple scopes, it additionally waits for complete
   coverage for every contributing scope and every created slice to be resolved;
   a zero- or one-scope cohort has no coverage records to await. Local records,
   when present, are navigation evidence, not proof of aggregate correctness.
   The `integration-pair` independently checks only the seams between plans and
   the suites at the current integration HEAD (ADR-0162). Its surface is the
   goal's own reviewed task ranges attributed per plan, never the branch range,
   so work merged into the integration branch by others is absent. A seam is a
   path or declared interface touched by two or more plans; a single-plan cohort
   has none. Findings are seam disagreements or suite failures at HEAD in code or
   tests the goal changed; plan-internal code is not audited without such a
   failure, and defects confined to code the goal did not change are
   observations, never fix tasks.
6. **Repeat bounded global generations.** Global metadata uses deterministic
   keys `global:<generation>` and binds each verdict and report commit to an
   immutable source commit. Promoted integration-escalation repairs remain
   repair work outside the frozen cohort and create no new slice. A later
   global review starts from the last accepted global report and source.
   The last direct repair's independent reviewer can assess the complete
   candidate for no impact, before issuing the ordinary repair verdict.
   When reconciliation verifies the actual integrated history and exact
   approved tree against that assessment, it records a skip without spending
   another generation. Otherwise the next analysis verifies previous closure
   conditions, repair interactions and the delta's effects, tracing through
   affected consumers and interfaces. Production or contract repairs may be
   focused when bounded. An evidenced risk or an unbounded effect expands the
   review to full scope. Each confirmed goal-induced P0–P2 keeps a repair
   obligation even if it predates the latest delta.
   See [ADR-0255](../architecture/ADR/0255-adaptive-global-integration-validation.md).
   Slice exhaustion is explicitly blocked; global generation exhaustion is
   explicitly `exhausted`. Neither is successful completion.
7. **Complete only on current clean evidence.** Closure counts only once the
   latest batch at the final integration HEAD covers every effective deferred
   command and every configured final suite. Once there are integration repair
   findings or a deferred repair allocation, missing final-suite configuration
   blocks completion. A completed final-suite failure has coverage only through
   an independent comparison recorded for that exact result, with all its
   failures attributed outside the goal. Task deferrals still need a pass.
   A global generation does not wait for the batch: a HEAD
   without a verdict requests a batch that runs alongside the analysis. With the
   latest generation clean or an independently approved skip at HEAD, completion then waits
   (`deferred_validation_pending`) or
   blocks (`deferred_validation_failed` naming culprit tasks, or
   `deferred_validation_infra` after three batches without a verdict,
   `deferred_validation_unsettled` while a runner record awaits settlement, or
   `deferred_validation_aborted` after an operator abort,
   `final_suite_configuration_required` for missing or invalid suite
   configuration, or `deferred_validation_platform_unavailable` when a
   covering batch needs a supported host). A merge
   that moves HEAD re-evaluates
   ([ADR-0204](../architecture/ADR/0204-deferred-validation-tier.md)). An empty
   global output records a
   clean generation, but clean closure is projected only when the reviewed
   source commit equals live integration HEAD. Sprint progression and automatic
   goal stop re-evaluate that authoritative completion decision rather than
   deriving success from terminal task counts.

### Persisted Evidence

`goal.integration` is an append-only lifecycle ledger plus a current closure
projection:

- `contributing_set.scopes[]` freezes each `plan_task_id` and its root task IDs;
- `coverage[]` remains empty for a frozen cohort with fewer than two scopes;
  when the cohort has at least two scopes, it is a tagged union of
  `approval_attestations[]` or one `slice_report` for every contributing scope;
- slice reports and `global_generations[]` record analysis task ID, analysis
  key, verdict (`clean` or `findings`), immutable `source_commit`, and reviewed
  `report_commit`;
- `mutation_receipts[]` records task ID plus before/after integration commits;
- `deferred_validation` records merged receipt deferrals and operator
  retirements (both append-only), batch results with bisect culprits (never
  edited, identities never reused via `last_batch_id`; retention keeps the
  newest 20 plus each command's latest pass), and
  the single live runner's fencing token;
- `closure` projects `clean`, `blocked`, or `exhausted`, with clean closure also
  naming its generation, analysis key, and source commit.

Approval attestations intentionally contain approval facts, not persisted
reviewer reasoning. Slice analysis task metadata holds the more detailed bounded
surface (`descendant_changes`, `affected_paths`, and `source_snapshot_paths`).

### Auto-Transitions

`slice-integration-to-fix` and `integration-to-fix` have `trigger: auto` and
create one `coding-pair` child per approved output entry. They fan out from the
analysis `APPROVED` state, not `MERGED`, because analysts do not merge code.
Large findings may be promoted through `code-planning-pair`, but that plan and
its coding descendants retain the originating analysis as an ancestor and are
therefore integration repairs outside the frozen contributing cohort.

### Reconciliation and Recovery

The pure progress evaluator returns waiting, blocked, exhausted, slice-request,
global-request, or complete outcomes without mutating state. Reconciliation
projects those outcomes atomically. Analysis keys map to deterministic task IDs;
an existing task must match its phase, metadata, parents, initial status, and
planned membership. Consequently wake and restart reconciliation creates no
duplicate analyses: exactly one writer creates each requested slice or global
analysis and every later invocation is a no-op or fails on an evidence
collision. Authoritative wake projection reports reconciliation work,
waiting, blocked, exhausted, unavailable, or complete without inventing tasks
from terminal-count heuristics.

### Goal BaseCommit

`goal.base_commit` is snapshotted when the first coding-pair children are
created (from any pipeline transition). It records the integration branch HEAD
at that point, the stable lower bound of the goal. Global analysis does not
diff from it: it uses the goal tasks' reviewed ranges (ADR-0162). If a settled goal has no contributing coding scopes and therefore never
created coding children, reconciliation snapshots the first global analysis's
immutable source commit as `goal.base_commit` before materializing that task.
Per-slice immutable source snapshots are recorded separately.

---

## Related Documents

- [Acceptance Evidence](acceptance-evidence.md) — strict coding-task admission, execution receipts and evidence repair
- [Agent Initialization](agent-initialization.md) — startup sequence from spawn to first action
- [State Machines](../architecture/state-machines.md) — state transitions
- [Lifecycle Results](lifecycle-results.md) — authoritative outcomes, bounded replay and crash recovery
- [Roles](../architecture/roles.md) — role responsibilities
- [Worktree Management](worktree-management.md) — worktree operations
- [Sprint Governance](sprint-governance.md) — checkpoints, retrospectives
