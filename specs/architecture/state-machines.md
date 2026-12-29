# State Machines

## Task State Machine

| State | Description | Valid Transitions |
|-------|-------------|-------------------|
| DRAFT | Task being defined by orchestrator | → READY |
| READY | Task ready, no agent assigned | → IMPLEMENTING |
| IMPLEMENTING | Coder assigned, work in progress | → READY_FOR_REVIEW, BLOCKED, ABANDONED |
| READY_FOR_REVIEW | Coder done, awaiting Code Reviewer | → REVIEWING, ABANDONED |
| REVIEWING | Reviewer assigned, review in progress | → APPROVED, REJECTED, READY_FOR_REVIEW (stale lease), ABANDONED |
| REJECTED | Code Reviewer rejected, feedback provided | → IMPLEMENTING (supervisor reclaims for coder) |
| APPROVED | Code Reviewer approved, merge eligible | → MERGED, INTEGRATION_FAILED |
| MERGED | Successfully merged to integration | Terminal |
| BLOCKED | Cannot proceed, awaiting escalation or repair | → SUPERSEDED, ABANDONED; guarded `unblock-task` exception may restore the role-pair initial status |
| SUPERSEDED | Replaced by rescoped task(s) or completed externally | Terminal |
| ABANDONED | Orchestrator killed task | Terminal |
| INTEGRATION_FAILED | Merge conflict or integration test failure | → IMPLEMENTING (integration-fix scope) |

### Task State Diagram

```
     ┌──────────────────────────────────────────┐
     │              DRAFT                       │
     │  (Orchestrator writing, coders must ignore)   │
     └──────────────────┬───────────────────────┘
                        │ finalize
                        ▼
     ┌──────────────────────────────────────────┐
     │              READY                       │
     │       (Available for claim)              │
     └──────────────────┬───────────────────────┘
                        │ claim
                        ▼
     ┌──────────────────────────────────────────┐
     │           IMPLEMENTING                   │
     │       (Coder working)                    │
     └─────────┬────────────────────┬───────────┘
               │                    │
     request_review             blocked
               │                    │
               ▼                    ▼
     ┌─────────────────┐    ┌──────────────┐
     │ READY_FOR_REVIEW│    │   BLOCKED    │
     └────────┬────────┘    └──────┬───────┘
              │                    │
       assign_reviewer       ┌──────┴──────┐
              │               │             │
              ▼             rescope     abandon
     ┌─────────────────┐     │             │
     │   REVIEWING     │     ▼             ▼
     │ (Reviewer active)│  ┌──────────┐  ┌──────────┐
     └────────┬────────┘  │SUPERSEDED│  │ABANDONED │
              │           └──────────┘  └──────────┘
       ┌──────┴──────┐     Terminal      Terminal
       │             │
    approve       reject
       │             │
       ▼             ▼
┌──────────┐  ┌──────────┐
│ APPROVED │  │ REJECTED │
└────┬─────┘  └────┬─────┘
     │             │
     │      resume (IMPLEMENTING)
     │
     ├─────────────┐
     │             │
   merge      conflict
     │             │
     ▼             ▼
┌──────────┐  ┌───────────────────┐
│  MERGED  │  │ INTEGRATION_FAILED│
└──────────┘  └─────────┬─────────┘
   Terminal             │
                   claim (integration-fix)
                        │
                        ▼
                    IMPLEMENTING

Note: REVIEWING → READY_FOR_REVIEW (stale lease recovery, not shown)
```

### Type-Aware Claimability

For pipeline-configured goals, `role_pair` determines which roles participate in a task lifecycle and which statuses are claimable. When `type` is omitted during task creation, Liza derives it from the selected `role_pair`'s doer role; only legacy/no-role-pair data falls back to `"coding"`. The static workflow registry maps each type to an ordered role sequence; claimable statuses come from the selected pipeline config. The status names below show embedded defaults:

| Type | Role Workflow | Default Doer Claims | Default Reviewer Claims |
|------|--------------|-------------|-----------------|
| `coding` | coder → code-reviewer | DRAFT_CODE, CODE_REJECTED, INTEGRATION_FAILED | CODE_TO_REVIEW |
| `planning` | code-planner → code-plan-reviewer | DRAFT_CODING_PLAN, CODING_PLAN_REJECTED | CODING_PLAN_TO_REVIEW |
| `epic-planning` | epic-planner → epic-plan-reviewer | DRAFT_EPIC_PLAN, EPIC_PLAN_REJECTED | EPIC_PLAN_TO_REVIEW |
| `us-writing` | us-writer → us-reviewer | DRAFT_US, US_REJECTED | US_TO_REVIEW |
| `integration` | integration-analyst → integration-reviewer | DRAFT_INTEGRATION_ANALYSIS, INTEGRATION_ANALYSIS_REJECTED | INTEGRATION_ANALYSIS_TO_REVIEW |
| `architecture` | architect → architecture-reviewer | DRAFT_ARCHITECTURE, ARCHITECTURE_REJECTED | ARCHITECTURE_TO_REVIEW |

Master planning role-pairs use the same role workflows but different configured states and quorum claimability:

| Role-pair | Doer Claims | Reviewer Claims |
|-----------|-------------|-----------------|
| `epic-planning-main-pair` | DRAFT_EPIC_PLAN_MAIN, EPIC_PLAN_MAIN_REJECTED | EPIC_PLAN_MAIN_TO_REVIEW, EPIC_PLAN_MAIN_PARTIALLY_APPROVED |
| `architecture-main-pair` | DRAFT_ARCHITECTURE_MAIN, ARCHITECTURE_MAIN_REJECTED | ARCHITECTURE_MAIN_TO_REVIEW, ARCHITECTURE_MAIN_PARTIALLY_APPROVED |
| `code-planning-main-pair` | DRAFT_CODING_PLAN_MAIN, CODING_PLAN_MAIN_REJECTED | CODING_PLAN_MAIN_TO_REVIEW, CODING_PLAN_MAIN_PARTIALLY_APPROVED |

Claimability rule:
```
claimable(task, role) =
    if task.role_pair is set:
        role is doer_for(task.role_pair) OR reviewer_for(task.role_pair)
        AND status in claimable_statuses_for(task.role_pair, role)
        AND dependencies_satisfied(task)
    else:
        task.effective_type().has_role(role)
        AND status in claimable_statuses_for(role)
        AND dependencies_satisfied(task)
```

> **Note:** The `depends_on` terminal condition (`all depends_on are MERGED`) applies to the current
> hardcoded system. The [Sub-pipelines spec](../build/2%20-%20Sub-pipelines and spec writing.md) generalizes this:
> a dependency is satisfied when it reaches its role-pair's **successful** sprint-terminal state
> (e.g., CODING_PLAN_APPROVED for code-planning-pair, US_APPROVED for us-writing-pair, MERGED for
> coding-pair). The `role_pair` field on each dependency task determines which terminal applies.
> ABANDONED does **not** satisfy dependencies — it indicates the upstream work was dropped.
> SUPERSEDED **does** satisfy dependencies — the work was either replaced by successor tasks
> (listed in `superseded_by`) or completed externally (empty `superseded_by`). When a dependency
> is SUPERSEDED with replacements, the dependent task should be re-evaluated against the
> replacement task(s) referenced in `superseded_by`.

> **Phase-gate dependency propagation:** When pipeline transitions create child tasks from
> parent tasks that have `depends_on`, the children automatically inherit dependencies on
> upstream parents' children (from the same transition). This propagates the phase-gate
> barrier: if plan-2 depends on plan-1, then plan-2's coding children depend on plan-1's
> coding children. Child dependency composition order is sibling deps from `output[].depends_on`
> index references, then concrete task deps from `output[].task_depends_on`, then inherited
> phase-gate deps. This is transition-specific — only the same transition name contributes.

When new task types are added (e.g., `specification`, `architecture`), they define their own role workflow in the registry. The supervisor and work detection derive behavior from the registry rather than hardcoding role checks.

> **Note:** The `task.type` field and type registry are superseded by the `role_pair` field
> for claimability and state resolution — see [Sub-pipelines spec](../build/2%20-%20Sub-pipelines and spec writing.md)
> §Task model extension. The `type` field may remain as a human-readable category.

### Master Planning Pair State Machines

Master planning pairs follow the ordinary doer/reviewer lifecycle with two quorum states:

```text
initial -> executing -> submitted -> reviewing -> partially-approved -> reviewing-2 -> approved
              |              |             |                |                |
              |              |             v                |                v
              |              |          rejected <----------+------------- rejected
              v
           BLOCKED
```

Configured embedded states:

| Role-pair | Initial | Executing | Submitted | Reviewing | Partially approved | Reviewing 2 | Approved | Rejected |
|-----------|---------|-----------|-----------|-----------|--------------------|-------------|----------|----------|
| `epic-planning-main-pair` | DRAFT_EPIC_PLAN_MAIN | EPIC_PLANNING_MAIN | EPIC_PLAN_MAIN_TO_REVIEW | REVIEWING_EPIC_PLAN_MAIN | EPIC_PLAN_MAIN_PARTIALLY_APPROVED | REVIEWING_EPIC_PLAN_MAIN_2 | EPIC_PLAN_MAIN_APPROVED | EPIC_PLAN_MAIN_REJECTED |
| `architecture-main-pair` | DRAFT_ARCHITECTURE_MAIN | ARCHITECTING_MAIN | ARCHITECTURE_MAIN_TO_REVIEW | REVIEWING_ARCHITECTURE_MAIN | ARCHITECTURE_MAIN_PARTIALLY_APPROVED | REVIEWING_ARCHITECTURE_MAIN_2 | ARCHITECTURE_MAIN_APPROVED | ARCHITECTURE_MAIN_REJECTED |
| `code-planning-main-pair` | DRAFT_CODING_PLAN_MAIN | CODE_PLANNING_MAIN | CODING_PLAN_MAIN_TO_REVIEW | REVIEWING_CODING_PLAN_MAIN | CODING_PLAN_MAIN_PARTIALLY_APPROVED | REVIEWING_CODING_PLAN_MAIN_2 | CODING_PLAN_MAIN_APPROVED | CODING_PLAN_MAIN_REJECTED |

Quorum 2 means two approval events. The first approved verdict records the approval and transitions `reviewing` to `partially-approved`. A reviewer can then claim the partially approved task; claim moves it to `reviewing-2`. The second approved verdict transitions to `approved`, which unlocks the master-to-specialized auto transition. Rejection from either review pass returns to the configured rejected state for the same role-pair.

Architecture's optional exclusive `when: coding-allocation` route changes downstream
generation, not this review lifecycle or quorum. One fully reviewed exact Scope with flat
`coding_allocation: true` units can use manual `architecture-main-to-coding`, omitting
specialized architecture/code-planning, or specialized `architecture-to-coding`, omitting
code-planning. Design and strict acceptance allocation are reviewed together; orchestrator
handoff disposition still binds. `when: scope-decomposition` retains ordinary fanout,
and unmarked output/old frozen configurations retain their routes. RCA-required work and
one-intermediate-layer descendant waits refuse direct allocation. See
[ADR-0198](ADR/0198-frozen-interface-corrections-and-direct-coding-allocation.md).

### Code-Planning Pair State Machine

The code-planning pair introduces a parallel state cycle for plan creation and review,
analogous to the coding pair (IMPLEMENTING → READY_FOR_REVIEW → REVIEWING → APPROVED/REJECTED).

| State | Description | Valid Transitions |
|-------|-------------|-------------------|
| DRAFT_CODING_PLAN | Task created, awaiting Code Planner claim | → CODE_PLANNING |
| CODE_PLANNING | Code Planner working | → CODING_PLAN_TO_REVIEW, BLOCKED, DRAFT_CODING_PLAN |
| CODING_PLAN_TO_REVIEW | Code Planner done, awaiting Code Plan Reviewer | → REVIEWING_CODING_PLAN |
| REVIEWING_CODING_PLAN | Code Plan Reviewer active | → CODING_PLAN_APPROVED, CODING_PLAN_REJECTED, CODING_PLAN_TO_REVIEW (stale lease) |
| CODING_PLAN_REJECTED | Code Plan Reviewer rejected, feedback provided | → DRAFT_CODING_PLAN (supervisor reclaims for planner) |
| CODING_PLAN_APPROVED | Code Plan Reviewer approved | Sprint-terminal (once merged, resuming the planning checkpoint creates the coding tasks) |

```
     ┌────────────────────────────────────────────┐
     │          DRAFT_CODING_PLAN                  │
     │  (Orchestrator created, planners claim)     │
     └──────────────────┬─────────────────────────┘
                        │ claim
                        ▼
     ┌────────────────────────────────────────────┐
     │           CODE_PLANNING                     │
     │       (Code Planner working)                │
     └─────────┬────────────────────┬─────────────┘
               │                    │
     submit_plan              blocked
               │                    │
               ▼                    ▼
     ┌─────────────────────┐ ┌──────────────┐
     │CODING_PLAN_TO_REVIEW│ │   BLOCKED    │
     └────────┬────────────┘ └──────────────┘
              │
       assign_reviewer
              │
              ▼
     ┌────────────────────────┐
     │ REVIEWING_CODING_PLAN  │
     └────────┬───────────────┘
       ┌──────┴──────┐
       │             │
    approve       reject
       │             │
       ▼             ▼
┌─────────────────────┐  ┌─────────────────────┐
│CODING_PLAN_APPROVED │  │CODING_PLAN_REJECTED │
└─────────────────────┘  └─────────┬───────────┘
  Sprint-terminal                  │
  (merged → coding pair on         resume (DRAFT_CODING_PLAN)
   checkpoint resume)
```

**Sprint-terminal:** CODING_PLAN_APPROVED is terminal for sprint completion (alongside MERGED, ABANDONED, SUPERSEDED).
Once the plan is MERGED, the transition pass of the resume of a `PLANNING_COMPLETE` checkpoint creates its `DRAFT_CODE` child tasks. See [Planning Transition Gate](../protocols/sprint-governance.md#planning-transition-gate).

**Claimability:**

| Role | Claims | States |
|------|--------|--------|
| Code Planner (`code_planner`) | DRAFT_CODING_PLAN | Doer role (supervisor transitions CODING_PLAN_REJECTED → DRAFT_CODING_PLAN first) |
| Code Plan Reviewer (`code_plan_reviewer`) | CODING_PLAN_TO_REVIEW | Reviewer role |

### Integration-Pair State Machine

Integration has two analysis phases. Slice analyses provide bounded local
composition evidence; global generations independently judge the cross-plan
seams of the goal's own changes plus suites at integration HEAD. Both use the integration analyst/reviewer protocol, but
their role pairs and persisted `integration_analysis.phase` values are distinct.

| Phase | Role pair | State cycle |
|-------|-----------|-------------|
| Slice | `slice-integration-pair` | `DRAFT_SLICE_INTEGRATION_ANALYSIS` → `ANALYZING_SLICE_INTEGRATION` → `SLICE_INTEGRATION_ANALYSIS_TO_REVIEW` → `REVIEWING_SLICE_INTEGRATION_ANALYSIS` → `SLICE_INTEGRATION_ANALYSIS_APPROVED`, `SLICE_INTEGRATION_ANALYSIS_REJECTED`, or `SLICE_INTEGRATION_ANALYSIS_CLEAN` |
| Global | `integration-pair` | `DRAFT_INTEGRATION_ANALYSIS` → `ANALYZING_INTEGRATION` → `INTEGRATION_ANALYSIS_TO_REVIEW` → `REVIEWING_INTEGRATION_ANALYSIS` → `INTEGRATION_ANALYSIS_APPROVED`, `INTEGRATION_ANALYSIS_REJECTED`, or `INTEGRATION_ANALYSIS_CLEAN` |

A findings verdict (`output[]` non-empty) reaches the phase's `*_APPROVED`
state. The automatic `slice-integration-to-fix` or `integration-to-fix`
transition then creates ordinary `coding-pair` repairs. An empty output reaches
the phase's `*_CLEAN` terminal state and creates no repair children. Rejection
returns the same immutable analysis task through its configured retry cycle.

The coverage barrier opens only after pre-integration planning is settled and
the contributing set is frozen. With fewer than two contributing scopes it
bypasses slices and requests the first global generation. Otherwise every
contributing scope must have persisted bounded coverage evidence: an
`approval_attestation` for a single root coding lineage or one `slice_report`
for multiple root lineages. Missing slice evidence waits; a blocked or abandoned
slice analysis or unresolved repair blocks fan-in, so no global task is
materialized.

Slice evidence is immutable and remains scoped to its originating plan,
descendant commits, affected paths, and source snapshot. Clean or fully repaired
slices resolve the barrier. Slice task or review exhaustion is an explicit
blocked outcome; it never degrades into absent coverage. Later sibling changes
do not reopen the slice phase.

Once coverage is complete and all coding and integration-repair lineages are
terminal, the global phase creates ordered keys `global:1`, `global:2`, and so
on. A clean global verdict is effective only when its `source_commit` equals
live integration HEAD. Findings, promoted repairs, or any later HEAD mutation
require the next bounded global generation, which reviews by default the delta
since the previous accepted generation's source and escalates to the full seam
and HEAD-suite review on production or contract changes or a named gap
(ADR-0162, D-231). Global generation exhaustion
projects closure status `exhausted`; slice exhaustion projects `blocked`.
Neither outcome permits successful sprint or goal completion.

Reconciliation is idempotent: deterministic analysis keys and task IDs make
concurrent wake or restart attempts either create exactly one requested task or
validate the existing task and planned membership as an unchanged no-op.

**Goal.BaseCommit:** Snapshotted when the first coding-pair children are created
(from any transition). Global analysis receives the goal's own reviewed task
ranges per plan, not the base-to-HEAD branch range. For a zero-scope cohort with no coding children, reconciliation instead
snapshots the first global analysis source commit before creating that task.
Slice metadata records its narrower immutable source surface.

### Blocked Repair Exception

`BLOCKED` is not a generally claimable pipeline state and must not be wired as a broad pipeline transition back to an initial or ready status. The only supported exception is the `unblock-task` operation. After dependency validation, optional preserved-worktree validation, and optional unblock-time rebase validation, unassigned `unblock-task` may move a repaired task with valid pending dependencies from `BLOCKED` to that task's role-pair initial status. That restored task remains dependency-held and unclaimable until every direct dependency is `MERGED`. With `--assign-to`, the same operation may directly resume the role-pair executing status for a registered doer only when every dependency is satisfied; direct assignment remains rejected while any dependency is unmet.

A role-pair initial task with `worktree` still set is a preserved-branch continuation, not stale state. Claiming that shape first rechecks dependencies, captures the current integration commit, and rebases or validates the preserved HEAD on that captured integration SHA. The completion lock then encloses the final integration-ref equality check and assignment so cooperating integration movement is ordered before or after the assignment, without holding the integration mutation lock across the blackboard write. If preservation validation or freshness fails, claim must fail rather than silently deleting or replacing the worktree.

### Forbidden Transitions

- DRAFT → IMPLEMENTING (coders cannot claim drafts)
- IMPLEMENTING → MERGED (skipping review)
- IMPLEMENTING → APPROVED (self-approval)
- READY_FOR_REVIEW → APPROVED (must go through REVIEWING)
- READY_FOR_REVIEW → REJECTED (must go through REVIEWING)
- REJECTED → APPROVED (without addressing feedback)
- BLOCKED → READY or any role-pair initial status through generic pipeline transitions. Only `unblock-task` may apply the guarded blocked-repair exception described above.
- Any terminal state → Any other state (MERGED, ABANDONED, SUPERSEDED are final)

### Transition Requirements

| Transition | Must Set | Must Preserve | Notes |
|------------|----------|---------------|-------|
| READY_FOR_REVIEW → REVIEWING | `reviewing_by`, `review_lease_expires`, status=REVIEWING | `review_commit`, `assigned_to`, `worktree` | Supervisor assigns reviewer |
| REVIEWING → APPROVED | `approved_by`, status=APPROVED | `review_commit` | Clear `reviewing_by`, `review_lease_expires` |
| REVIEWING → REJECTED | `rejection_reason`, status=REJECTED | `output[]` as rework context | Clear `reviewing_by`, `review_lease_expires`, stale review metadata; increment review cycles. Rejection history records the reviewed commit. Renew `lease_expires` for a doer with a live registration, up to the end of that registration; otherwise clear `assigned_to` and `lease_expires` and record `doer_claim_released`. |
| REVIEWING → READY_FOR_REVIEW | status=READY_FOR_REVIEW | `review_commit`, `assigned_to`, `worktree` | Stale lease recovery: clear `reviewing_by`, `review_lease_expires` |
| Submitted, partially approved or second review → BLOCKED (supervisor block) | status=BLOCKED, `blocked_reason`, `blocked_questions` | `review_commit`, `base_commit`, `worktree` | Only the supervisor of the reviewer that holds the review claim, or whose exit just released it, when its sessions loop or its prompt cannot be built. The transition is scoped to that block and absent from the general map, which has it for the first review ([ADR-0203](ADR/0203-supervisor-blocks-preserve-doer-work.md)). Clears ownership and approvals. |
| Active/submitted/reviewing → ABANDONED | status=ABANDONED | `output[]`, `failed_by` as terminal context | Operator cancels mis-framed or no-longer-valid work before approval; clear doer/reviewer claims, live review/failure metadata, and worktree reference. This does not kill a live provider process. |
| REJECTED → IMPLEMENTING (same coder) | `lease_expires` (new); `base_commit` when a clean claim-time rebase succeeds | `worktree`, `review_cycles_current`, `review_cycles_total` | Supervisor reclaims for same coder to address feedback. A reused worktree is rebased onto the captured integration commit when integration advanced from `base_commit`; conflict, refusal or tracked changes keep branch and base and record `rebase_skipped` |
| REJECTED → IMPLEMENTING (different coder) | `lease_expires`, `assigned_to`, `review_cycles_current: 0`; `base_commit` as for the same coder | `review_cycles_total`, `worktree` | After ownership lease expiry, or at once when the rejection released a dead doer's claim; worktree reused and rebased as for the same coder |
| INTEGRATION_FAILED → IMPLEMENTING | `lease_expires`, `integration_fix: true` | `worktree` | Any coder may claim once no other live coder has the task as `current_task`; keeps worktree for conflict resolution. The claim clears the `current_task` of a holder whose registration expired |
| BLOCKED → role-pair initial (`unblock-task`) | status=role-pair initial; clear `assigned_to`, `lease_expires`, blocked metadata; `continuation` set unless `--new-iteration` | valid preserved `worktree`, `base_commit` when present | Operation-scoped exception only; valid pending dependencies may remain, so the task can be dependency-held rather than immediately claimable. If `--rebase-on` succeeds, set `base_commit` to the resolved target SHA. |
| BLOCKED → role-pair executing (`unblock-task --assign-to`) | status=role-pair executing; `assigned_to`, `lease_expires`; clear `continuation`; `iteration` +1 only with `--new-iteration` | valid preserved `worktree`; `base_commit` updated by successful `--rebase-on` | Direct-resume fast path for a registered doer with matching role, no conflicting current task, and every dependency satisfied; no live PID proof required. |
| BLOCKED → SUPERSEDED | `rescope_reason`, status=SUPERSEDED; `superseded_by` optional | `output[]`, `failed_by` as terminal context | Orchestrator supersedes task — with replacements or completed externally; clear live review/failure metadata |
| BLOCKED → ABANDONED | status=ABANDONED | `output[]`, `failed_by` as terminal context | Orchestrator abandons blocked task when no viable continuation exists; clear live review/failure metadata |
| READY → IMPLEMENTING (reassignment) | `lease_expires`, `assigned_to`, `review_cycles_current: 0` | `failed_by`, `review_cycles_total` | Fresh worktree created |
| Any → MERGED | — | — | Must clear `worktree` (cleanup) |

**Review Cycles on Reassignment:**
- `review_cycles_current` resets to 0 when `assigned_to` changes — new coder gets full budget
- `review_cycles_total` never resets — preserves audit trail for retrospectives
- Limit checks (deadlock detection) use `review_cycles_current`

**Worktree on Reassignment:**
- Same coder continuing: worktree preserved (iterating on own work)
- Different coder taking over: worktree deleted and recreated fresh
- Rationale: salvaging failed work often costs more than restarting from spec (see vision.md)
- Exception: INTEGRATION_FAILED keeps worktree (conflict resolution requires seeing the failed merge state)

**Validation Note:** `liza validate` should verify that IMPLEMENTING tasks always have valid `lease_expires`, regardless of prior state.

---

## Review Lease Lifecycle

> **Note:** The review lease below references READY_FOR_REVIEW and Code Reviewer specifically.
> The [Sub-pipelines spec](../build/2%20-%20Sub-pipelines and spec writing.md) generalizes this: tasks at any
> role-pair `submitted` state are reviewable by that pair's reviewer role.

Tasks in READY_FOR_REVIEW state have an independent lease for the Code Reviewer:

| Condition | Review Claimable? |
|-----------|-------------------|
| `reviewing_by` is null | Yes |
| `reviewing_by` set, `review_lease_expires` in past | Yes (stale claim) |
| `reviewing_by` set, `review_lease_expires` in future | No (active claim) |

```
READY_FOR_REVIEW
    │
    ├── reviewing_by: null ──► Supervisor assigns review (sets reviewing_by, review_lease_expires)
    │                              │
    │                              ▼
    │                         reviewing_by: code-reviewer-1
    │                         review_lease_expires: future
    │                              │
    │                    ┌─────────┴─────────┐
    │                    │                   │
    │               verdict              lease expires
    │                    │                   │
    │                    ▼                   ▼
    │            APPROVED/REJECTED      reviewing_by: null
    │            (lease cleared)        (reclaimable)
    │
    └── Supervisor may reassign if lease expired
```

**Key invariants:**
- Supervisor claims review before spawning Code Reviewer (prevents duplicate reviews)
- Active review ownership applies only while the task is in the pipeline
  reviewing state or reviewing-2 state. In those states, `reviewing_by` must
  point to an agent whose role is the exact reviewer role resolved from the
  task's `role_pair`, and that agent must be `REVIEWING` with matching
  `current_task`.
- Code Reviewer must extend lease with heartbeats during long reviews
- On verdict: clear `reviewing_by` and `review_lease_expires`
- On approval: set `approved_by` to Code Reviewer agent ID
- On merge: set `merge_commit` to integration commit SHA
- Stale review lease allows supervisor to reassign (Code Reviewer crash recovery)
- `reviewing_by` on non-reviewing states is stale/orphaned ownership, not an
  active review claim.

See [Blackboard Schema — Lease Model](blackboard-schema.md#lease-model) for field details.

---

## Agent State Machine

| State | Description | Valid Transitions |
|-------|-------------|-------------------|
| STARTING | Agent registered, initializing | → IDLE |
| IDLE | No task assigned | → WORKING (doer), REVIEWING (reviewer) |
| WORKING | Doer actively executing task | → WAITING, IDLE, HANDOFF |
| REVIEWING | Reviewer actively reviewing task | → IDLE (verdict done), HANDOFF |
| WAITING | Doer waiting for review result or escalation, or holding a task whose submission met a conflict until its session ends | → WORKING (continue after feedback), IDLE (task done) |
| HANDOFF | Context exhaustion, preparing handoff notes | → (agent terminates, supervisor restarts fresh) |

**Role-specific states:**
- WORKING and WAITING: Doer roles — current: Coder; planned ([Sub-pipelines spec](../build/2%20-%20Sub-pipelines and spec writing.md)): Code Planner, Epic Planner, US Writer
- WORKING (no WAITING): Dispatcher roles — planned: Orchestrator (pipeline dispatch only — no reviewer, no output[], no sprint-terminal state; creates initial task then exits)
- REVIEWING: Reviewer roles — current: Code Reviewer; planned: Code Plan Reviewer, Epic Plan Reviewer, US Reviewer
- STARTING, IDLE, HANDOFF: All roles

### Agent State Diagram

```
┌───────────┐
│ STARTING  │
│           │
└─────┬─────┘
      │ registration complete
      ▼
┌───────────┐
│   IDLE    │◄──────────────────────────────┐
│           │                               │
└─────┬─────┘                               │
      │                                     │
      ├── assigned task (Coder)             │
      │         ▼                           │
      │   ┌───────────┐                     │
      │   │  WORKING  │─────────────────────┤
      │   │  (Coder)  │    task done/       │
      │   └─────┬─────┘    lost lease       │
      │         │                           │
      │         │ submitted for review      │
      │         ▼                           │
      │   ┌───────────┐      REJECTED       │
      │   │  WAITING  │◄────────────────────┤
      │   │  (Coder)  │                     │
      │   └─────┬─────┘                     │
      │         │                           │
      │         ├── APPROVED ───────────────┤
      │         │                           │
      │         │ context exhaustion        │
      │         ▼                           │
      │   ┌───────────┐                     │
      │   │  HANDOFF  │─────────────────────┘
      │   │           │    (terminated)
      │   └───────────┘
      │
      └── assigned review (Code Reviewer)
                ▼
          ┌───────────┐
          │ REVIEWING │─────────────────────┐
          │(Reviewer) │    verdict done/    │
          └─────┬─────┘    lost lease       │
                │                           │
                │ context exhaustion        │
                ▼                           │
          ┌───────────┐                     │
          │  HANDOFF  │─────────────────────┘
          │           │    (terminated)
          └───────────┘
```

**Registration Failure:** If agent registration fails (ID collision with an active lease whose process identity is live-matching or unknown), the agent process exits immediately with error—it never enters the state machine. Active leases remain a coordination freshness signal; where procfs can prove the registered PID is dead or mismatched, that row does not count as live registration capacity. See [Roles — Agent Identity Protocol](roles.md#agent-identity-protocol).

---

## Goal State Machine

| State | Description | Valid Transitions |
|-------|-------------|-------------------|
| IN_PROGRESS | Goal active, sprints ongoing | → COMPLETED, ABORTED |
| COMPLETED | All planned work done; written by the goal-complete stop (clean integration evidence) | → IN_PROGRESS (that stop undone, or the system started again) |
| ABORTED | Human stopped goal | Terminal |

The goal-complete stop sets the goal COMPLETED in the same write as mode STOPPED. Auto-resume has already opened the next sprint by then; when that sprint has no planned tasks, the stop closes it as COMPLETED with recomputed metrics. Undoing the stop (failed post-check, later integration mutation) or any operator `start` while the goal is COMPLETED reopens both.

Goals span sprints. Unlike sprints, goals have no CHECKPOINT state — checkpoint is a sprint-level concern.

---

## Sprint State Machine

| State | Description | Valid Transitions |
|-------|-------------|-------------------|
| IN_PROGRESS | Sprint active, work ongoing | → CHECKPOINT, COMPLETED, ABORTED |
| CHECKPOINT | Human review (or auto-resumed if `auto_resume` enabled) | → IN_PROGRESS (continue), COMPLETED (resume of a terminal non-transition checkpoint), ABORTED |
| COMPLETED | All planned tasks terminal | → IN_PROGRESS (via `liza resume` or auto-resume: archive + new sprint) |
| ABORTED | Human or circuit breaker stopped | Terminal |

### Sprint Transition Triggers

| Trigger | Target State | Notes |
|---------|--------------|-------|
| All planned tasks terminal, no transition pending, no integration work outstanding | CHECKPOINT | Normal completion; `resume` then marks it COMPLETED when completion checks pass |
| Goal-complete stop on a sprint with no planned tasks | COMPLETED | Reopened to IN_PROGRESS with the goal |
| Calendar deadline reached | CHECKPOINT | Human decides continue/abort |
| `liza sprint-checkpoint` | CHECKPOINT | Manual review request. From an agent, only for a pending hand-off or a complete sprint; otherwise no transition |
| All non-terminal planned tasks BLOCKED | CHECKPOINT | Sprint stalled — human intervention needed |
| Circuit breaker triggered | ABORTED | Systemic issue detected |
| `liza stop` | ABORTED | Manual termination |

**From CHECKPOINT:**
- `liza resume` (planned tasks NOT all terminal) → IN_PROGRESS (continue same sprint)
- `resume` (all planned tasks terminal, non-transition checkpoint, completion checks pass) → COMPLETED (marks sprint done for human review)
- `resume` (transition checkpoint: `PLANNING_COMPLETE` or `MANY_TO_ONE_READY`) → IN_PROGRESS, even when all planned tasks are terminal, so downstream transitions can create work
- Auto-resume (when `auto_resume` enabled): agents call `liza resume` automatically
- `liza stop` → ABORTED (stop)

**From COMPLETED:**
- `liza proceed <task-id> <transition>` → creates child tasks from parent task's `output[]` (manual transitions)
- `liza resume` → archives sprint, creates new sprint (IN_PROGRESS) with child tasks
- Auto-resume (when `auto_resume` enabled): agents call `liza resume` automatically to advance

**Sprint advance flows:**

*Planning tasks (automatic transitions):*
1. Planning tasks merged → orchestrator checkpoints with `checkpoint_trigger: PLANNING_COMPLETE`
2. Human reviews planning output → `liza resume` → IN_PROGRESS (with auto-resume: agents resume automatically)
3. The same resume's post-commit transition pass executes transitions → child tasks created (orchestrator PreWork handles a trigger the pass left behind)
4. Sprint continues or completes → next `liza resume` (or auto-resume) archives sprint

*Manual transitions:*
1. Non-transition CHECKPOINT + all terminal → `liza resume` → COMPLETED (human review gate)
2. Human runs `liza proceed` to create child tasks from approved plans
3. Human runs `liza resume` → archives sprint, creates new sprint with child tasks

---

## Exit Codes

> **Note:** The exit semantics below are role-specific to the current system (Orchestrator, Coder, Code Reviewer).
> The [Sub-pipelines spec](../build/2%20-%20Sub-pipelines and spec writing.md) generalizes these: "no work" detection
> will be derived from the configured role-pair states (e.g., doer exits 0 when no tasks at
> `role-pair.initial` or `role-pair.rejected`; reviewer exits 0 when no tasks at `role-pair.submitted`).
> The DRAFT Task Waiting logic generalizes to: any doer waiting for upstream pairs to produce work.

| Code | Meaning | Supervisor Action |
|------|---------|-------------------|
| 0 | Role-complete (see below) | Stop supervisor |
| 42 | Graceful abort (context exhaustion, lease lost, invariant) | Restart immediately |
| Other | Crash | Restart with backoff |

### Exit Code 0 Semantics

Exit 0 signals "this agent type has no more work to do." Supervisor should stop (not restart).

| Role | Exit 0 When |
|------|-------------|
| Orchestrator | All tasks in terminal state, no blocked tasks, goal complete |
| Coder | No READY tasks AND no REJECTED tasks assigned to this agent |
| Code Reviewer | No READY_FOR_REVIEW tasks |

**Note:** Exit 0 does NOT mean "task done" (use state transitions for that). It means "role complete for this goal/sprint."

### DRAFT Task Waiting

When a Coder or Code Reviewer finds no work and would exit 0, the supervisor first checks for DRAFT tasks:

```
if agent_exit_code == 0 and count(DRAFT tasks) > 0:
    log("Agent found no work, but N DRAFT task(s) exist. Waiting for Orchestrator...")
    sleep(coder_poll_interval)  # Configurable, default 30s
    restart_agent()  # Re-check after Orchestrator may have finalized
```

**Rationale:** DRAFT tasks will become READY when the Orchestrator finalizes them. Rather than stopping the supervisor (exit 0 behavior), we wait briefly and re-check. This avoids a race where:
1. Coder sees no READY tasks → exit 0
2. Orchestrator finalizes DRAFT → READY
3. No Coder running to claim the newly-available task

The delay is configurable via `config.coder_poll_interval` (default 30s) — long enough for Orchestrator to finalize without busy-waiting, short enough for reasonable responsiveness.

### Supervisor Backoff Timing

| Scenario | Delay | Rationale |
|----------|-------|-----------|
| Exit 42 (graceful abort) | 2s | Brief pause before restart |
| Crash (any exit code except 0, 42) | 5s, doubling per consecutive crash on the supervisor (across tasks), capped at 5 min; any exit 0 or 42 resets it | A failure no classifier recognises (an unknown provider limit) fails every task alike; each restart pays a full claim cycle |
| Crash shared by the provider's fleet (three alike, by two agents on two work items) | As a crash, then until the provider's block ends: 5 min, doubling per failed probe up to 30 min | Nothing is claimed or started on the provider, one session probes it per hold, and no task is charged ([ADR-0263](ADR/0263-block-a-provider-whose-sessions-crash-alike.md)) |
| Exit 0 without finishing (Claude `terminal_reason` other than `completed`) | As a crash, after a block as well | The CLI exits 0 when a hook stops the session; restarting at once repeats the stop |
| Still active at the execution cap (twice `timeouts.execution`) | 5s, without counting as a crash | The session was working; nothing suggests that a restart will fail |
| Exit 0 with DRAFT tasks | `coder_poll_interval` (30s) | Wait for Orchestrator to finalize, then re-check |

**v1 Implementation (`f15cd61`):** Per-task `exit42RestartTracker` applies capped exponential backoff (2s, 4s, 8s, ... up to `exit42_max_backoff_seconds`, default 60s). Progress detection via task-state signature comparison resets the counter when meaningful state changes occur between restarts. After `exit42_restart_threshold` (default 5) consecutive restarts without progress, the task transitions to BLOCKED with diagnostic reason and questions. Configurable via `config.exit42_restart_threshold` and `config.exit42_max_backoff_seconds`.

**Exit-0 abnormal end:** An exit-0 Claude session whose last result gives a `terminal_reason` other than `completed` did not finish, and is handled as a failed session. It is charged to the task (`abnormal_end`) while the agent still holds and works it, so every agent and supervisor shares one count. The third with the same reason, and no finished session or progress between them, moves the task to BLOCKED with that reason; an ordinary crash in between neither counts nor resets. A provider outage or quota failure keeps its own path and is not charged ([ADR-0053](ADR/0053-supervisor-resilience-automated-failure-detection.md)).

**Execution budget spent while active:** A session that shows recent progress at its execution timeout is extended to twice that time. One still active there is charged to the task through the same `abnormal_end` count, under the supervisor's own reason. The third, without a submission or a handoff, moves the task to BLOCKED with `execution_budget_exhausted:` ([ADR-0265](ADR/0265-extend-an-active-session-to-a-cap.md)).

**Exit-0 structured failure classification:** Before role-specific exit-0 success handling, the supervisor classifies observed structured CLI/runtime failures from agent output (for example a Liza JSON envelope with `ok:false`). These retries reset the generic same-task spin counter and are counted as tool-failure retries instead. After `spinning_restart_threshold` consecutive observed CLI/runtime failures for the same task, the task transitions to BLOCKED with a tool-failure reason naming the observed command when transcript context proves it, otherwise `liza-json-envelope`. This path uses observed output evidence and does not depend on best-effort persisted anomaly records.

### Graceful Abort Triggers (Exit 42)

Agent should exit with code 42 when:
- Context reaches 90% capacity (set `handoff_pending: true` first)
- Lease expired while working
- Tier 0 invariant violated
- PAUSE file detected
- ABORT file detected
- CHECKPOINT file detected

### Exit 42 with Handoff

When exit 42 is triggered by context exhaustion:

1. Agent sets `handoff_pending: true` on task
2. Agent writes handoff notes to blackboard
3. Agent exits with code 42
4. Supervisor restarts agent process (fresh LLM context)
5. On startup, restarted agent checks `handoff_pending`:
   - `true` → read handoff, clear flag, resume work
   - `false` → normal startup or owned executing recovery

**Distinction:** Exit 42 always restarts the agent process. The `handoff_pending` flag tells the restarted agent whether to read handoff notes or proceed normally.

### Owned Executing Recovery

Before claiming fresh work, doer supervisors also look for executing tasks already assigned to their agent ID with `handoff_pending: false`. This covers cases where the supervisor process is still alive or has restarted, but the child CLI that owned the task is gone. The recovery predicate is state-only and shared by wake detection and claim-time recovery:

- task is in the role-pair executing status
- `assigned_to` equals the supervisor's agent ID
- registered agent role equals the role-pair doer role
- agent has registered provider, PID, and lease metadata
- agent status is `WORKING` or `IDLE`
- agent `current_task` is empty or points at this task

Resume then validates the task's worktree metadata and on-disk health. Healthy worktrees are resumed with an `owned_task_resumed` history event and a renewed lease. Missing or unhealthy worktrees transition the task to `BLOCKED` with a diagnostic instead of spawning a child process that would fail immediately.

A fresh claim refused for its acceptance allocation is escalated the same way (ADR-0160): the doer supervisor moves the task from its role-pair initial or rejected status, or `INTEGRATION_FAILED`, to `BLOCKED` — on the first content refusal, or the third identical allocation refusal — only while the integration commit and the task, parent and reaffirmation records it validated against are unchanged. The record keeps `acceptance_source`, worktree and base commit; `unblock-task` restores it after the orchestrator's repair.

Any other refusal of a doer claim that can be the task's fault moves the task to `BLOCKED` after three identical refusals lasting at least a minute, from the same statuses (ADR-0259). The worktree and base commit are kept. In both cases a task blocked from `INTEGRATION_FAILED` stays an integration fix when `unblock-task` restores it.

`liza validate --repair` may clear invalid or dead doer ownership back to the
role-pair initial status when process checks are available and the assigned PID
is not live. It leaves the physical worktree on disk for inspection, but a later
fresh claim of that task may remove stale worktree resources before recreating
them. If the assigned PID is live, repair refuses and requires explicit recovery
tooling.

`liza unblock-task <id>` is the explicit exception to the broad
`BLOCKED -> initial` prohibition. Without `--assign-to`, it may restore a
BLOCKED task to the role-pair initial status after dependency and optional
rebase validation. If the task still has `worktree` metadata, the initial task
is claimable continuation from the preserved task branch, not stale state. The
next claim must validate the deterministic worktree path, `task/<id>` branch,
HEAD, and `base_commit`; invalid preserved work fails closed instead of being
deleted and recreated.

---

## Validation Rules

> **Note:** The task states below reflect the current hardcoded state machine.
> The [Sub-pipelines spec](../build/2%20-%20Sub-pipelines and spec writing.md) makes these config-driven —
> valid states, terminals, and transitions will be derived from the pipeline YAML.

```yaml
task_states:
  valid:
    - DRAFT
    - READY
    - IMPLEMENTING
    - READY_FOR_REVIEW
    - REVIEWING
    - REJECTED
    - APPROVED
    - MERGED
    - BLOCKED
    - ABANDONED
    - SUPERSEDED
    - INTEGRATION_FAILED
    # Code-planning pair states
    - DRAFT_CODING_PLAN
    - CODE_PLANNING
    - CODING_PLAN_TO_REVIEW
    - REVIEWING_CODING_PLAN
    - CODING_PLAN_APPROVED
    - CODING_PLAN_REJECTED
    # Master epic-planning pair states
    - DRAFT_EPIC_PLAN_MAIN
    - EPIC_PLANNING_MAIN
    - EPIC_PLAN_MAIN_TO_REVIEW
    - REVIEWING_EPIC_PLAN_MAIN
    - EPIC_PLAN_MAIN_PARTIALLY_APPROVED
    - REVIEWING_EPIC_PLAN_MAIN_2
    - EPIC_PLAN_MAIN_APPROVED
    - EPIC_PLAN_MAIN_REJECTED
    # Master architecture pair states
    - DRAFT_ARCHITECTURE_MAIN
    - ARCHITECTING_MAIN
    - ARCHITECTURE_MAIN_TO_REVIEW
    - REVIEWING_ARCHITECTURE_MAIN
    - ARCHITECTURE_MAIN_PARTIALLY_APPROVED
    - REVIEWING_ARCHITECTURE_MAIN_2
    - ARCHITECTURE_MAIN_APPROVED
    - ARCHITECTURE_MAIN_REJECTED
    # Master code-planning pair states
    - DRAFT_CODING_PLAN_MAIN
    - CODE_PLANNING_MAIN
    - CODING_PLAN_MAIN_TO_REVIEW
    - REVIEWING_CODING_PLAN_MAIN
    - CODING_PLAN_MAIN_PARTIALLY_APPROVED
    - REVIEWING_CODING_PLAN_MAIN_2
    - CODING_PLAN_MAIN_APPROVED
    - CODING_PLAN_MAIN_REJECTED
    # Integration-pair states
    - DRAFT_INTEGRATION_ANALYSIS
    - ANALYZING_INTEGRATION
    - INTEGRATION_ANALYSIS_TO_REVIEW
    - REVIEWING_INTEGRATION_ANALYSIS
    - INTEGRATION_ANALYSIS_APPROVED
    - INTEGRATION_ANALYSIS_REJECTED
    - INTEGRATION_ANALYSIS_CLEAN
  terminal:
    - MERGED
    - ABANDONED
    - SUPERSEDED
  sprint_terminal:
    - MERGED
    - ABANDONED
    - SUPERSEDED
    - CODING_PLAN_APPROVED
    - INTEGRATION_ANALYSIS_CLEAN

agent_states:
  - STARTING
  - IDLE
  - WORKING
  - REVIEWING  # Code Reviewer only
  - WAITING
  - HANDOFF

invariants:
  - "DRAFT task cannot have assigned_to"
  - "IMPLEMENTING task must have assigned_to"
  - "IMPLEMENTING task must have worktree"
  - "IMPLEMENTING task must have valid lease_expires"
  - "READY_FOR_REVIEW task must have review_commit"
  - "REVIEWING task must have reviewing_by"
  - "REVIEWING task must have review_lease_expires"
  - "REVIEWING task must have review_commit"
  - "REJECTED task must have rejection_reason"
  - "BLOCKED task must have blocked_reason"
  - "SUPERSEDED task must have rescope_reason (superseded_by is optional)"
  - "MERGED task must not have worktree"
  # Code-planning pair invariants
  - "DRAFT_CODING_PLAN task cannot have assigned_to"
  - "CODE_PLANNING task must have assigned_to"
  - "CODE_PLANNING task must have worktree"
  - "CODE_PLANNING task must have base_commit"
  - "CODE_PLANNING task must have lease_expires"
  - "CODING_PLAN_TO_REVIEW task must have review_commit"
  - "REVIEWING_CODING_PLAN task must have reviewing_by"
  - "REVIEWING_CODING_PLAN task must have review_lease_expires"
  - "REVIEWING_CODING_PLAN task must have review_commit"
  - "CODING_PLAN_APPROVED task must have review_commit"
  - "CODING_PLAN_REJECTED task must have rejection_reason"
  - "Agent WORKING must have task"
  - "Agent WORKING should have lease_expires in future (warning if expired beyond grace period of 60s — may indicate long-running operation)"
  - "No two agents assigned to same task"
  - "Task with integration_fix:true must have prior INTEGRATION_FAILED in history"
```

## Related Documents

- [Task Lifecycle](../protocols/task-lifecycle.md) — operational flow
- [Blackboard Schema](blackboard-schema.md) — state.yaml structure
- [Roles](roles.md) — who can trigger which transitions
