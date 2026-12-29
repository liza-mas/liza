# Worktree Management Protocol

## Lifecycle

| Event | Action | Actor |
|-------|--------|-------|
| Task IMPLEMENTING (fresh) | Create worktree via `liza claim-task` | Supervisor |
| Task IMPLEMENTING (re-claim after REJECTED) | Reuse the task worktree and rebase it onto current integration when clean (see Rejected re-claim rule) via `liza claim-task` | Supervisor |
| Task APPROVED | Merge eligible | — |
| Task MERGED | `liza wt-merge task-N` | Supervisor (after Code Reviewer approves) |
| Task BLOCKED | Delete worktree: `liza wt-delete task-N` | Planner |
| Task ABANDONED | Delete worktree: `liza wt-delete task-N` | Planner |
| Task SUPERSEDED (with replacements) | Delete worktree directory (branch preserved for successors): `liza wt-delete task-N` | Planner |
| Task SUPERSEDED (no replacements) | Record recoverability audit command and pre-cleanup branch/worktree snapshot, then delete worktree directory and branch | Planner |
| Task INTEGRATION_FAILED | Worktree retained for conflict resolution | — |

**Note:** Worktree creation is supervisor-only (via `liza claim-task`), not agent-callable. This ensures worktrees exist before agents are spawned.

**Rejected re-claim rule:** A `REJECTED` task keeps its work whether the same coder re-claims it or, after the ownership lease expires, a different coder does: the claim reuses a healthy worktree, reattaches the task branch when the directory is missing, and recreates from integration only when neither exists. When integration has advanced from the task's `base_commit`, the claim rebases the branch onto the captured integration commit and updates `base_commit`, so rework and HEAD-bound work start from current integration. A conflict, a refused rebase, or tracked uncommitted work skips the rebase: branch and `base_commit` stay as they were, the claim history records `rebase_skipped`, and the doer meets the conflict at its own rebase or at submission. The claim fails only when it cannot prove the worktree is back at its pre-rebase HEAD.

**Blocked-task note:** Agent and supervisor blocks keep the worktree and task branch; a supervisor block of an owned doer task first commits its uncommitted work as WIP ([ADR-0203](../architecture/ADR/0203-supervisor-blocks-preserve-doer-work.md)). `unblock-task` resumes from them; delete them with `liza wt-delete task-N` only when the work is not wanted, or let supersede/cancel clean them up.

**Superseded branch preservation:** When a task is superseded with replacement tasks, its worktree directory is removed but its git branch is preserved. Successor tasks may need the branch to access prior artifacts via `git show <branch>:<path>`. The branch is automatically cleaned up when **all** successor tasks listed in `superseded_by` reach terminal status (`MERGED`, `ABANDONED`, or `SUPERSEDED` per `IsTerminal()`). Cleanup is triggered by any successor terminal transition (merge, cancel, or supersede). When a task is superseded without replacements (e.g., work completed externally), the branch is deleted immediately since no successors exist to trigger later cleanup; `supersede-task` requires a single-line `--recoverability-command` audit string and records pre-cleanup branch/worktree status before deleting artifacts. Liza records this command but does not execute it, so do not include secrets.

---

## Naming

`.worktrees/task-{id}/` — one directory per task.

---

## Branch Strategy

```
main
  └── integration  (all approved work merges here)
        ├── .worktrees/task-1/  (branched from integration)
        ├── .worktrees/task-2/
        └── .worktrees/task-3/
```

Merge to main is human-triggered, not part of Liza flow.

---

## Commit Permissions

| Actor | Can Commit To |
|-------|---------------|
| Coder | Task worktree branch only |
| Code Reviewer | None (read-only; approves for merge) |
| Planner | Neither (no code changes) |
| Supervisor | Integration branch (executes merge after APPROVED) |

**Hard rule:** Coders cannot commit to or merge to integration. Only the supervisor can merge, and only after Code Reviewer approval.

---

## Worktree Rules

1. Coder works only in assigned task's worktree
2. Code Reviewer examines same worktree (read-only)
3. No cross-worktree file access
4. No direct commits to integration branch
5. A provider session starts in the project root, not in the task worktree
   ([validation-prerequisites.md](validation-prerequisites.md#execution-context)).
   The `worktree-rules` prompt block tells every doer and reviewer so, and how to
   run a command that has no directory flag in the worktree. Where the provider has
   pre-tool hooks, a check that a task's `validation` declares is refused in the main
   checkout and in another task's worktree. A copy outside the project, such as one
   of a base revision, is free
   ([ADR-0271](../architecture/ADR/0271-tie-direct-checks-to-their-checkout-and-commit.md))

**Worktree readiness:** When `config.post_worktree_cmd` is set, it runs in the
task worktree before any provider session starts — on initial claim, doer resume
(handoff and restart), review, worktree recovery, and worktree recreation. It
must succeed. A failure fails closed: the doer claim aborts before it is
recorded, a reviewer claim is released back to the task's reviewable status, and
the affected agent is marked degraded so it stops claiming instead of retrying.
Reviewer setup failures do not block the task — blocking would return it to the
doer's executing status and discard review-ready work. Setups of one worktree
are serialized across processes and a failed run is retried once. Each setup
call is bounded by `config.post_worktree_cmd_timeout_seconds` (default 1800 s),
counted from lock acquisition and covering the retry; on expiry the setup's
process group is killed and the call fails closed like any other failure
(ADR-0117 D-34 amendment). The command's
output never reaches logs or state: a setup command can print secrets that
cannot be masked from this process, so only the masked command, the worktree
path, the exit status, and the path of a private output file (0600, the last
64 KiB per failed attempt) are recorded. Read that file or rerun the command in
the named worktree to diagnose a failure. Each run records the worktree's latest
outcome with a sequence number; a later recorded passing run clears that task's
earlier setup degradation and pre-empts a failure published after it. See
ADR-0117 (D-74 amendment).

**Runtime setup configuration:** Operators read and write `config.post_worktree_cmd`
with `config get` and `config set`; the general `get` query remains equivalent.
Setting stores the shell command without executing it. An identical value is a
successful no-op; a different existing value requires `--replace` and a non-empty
`--reason`. Compare and write run in one blackboard transaction: `bb.Modify` for
operators, or `ModifyWithAgentAuthority` for identified, capability-authorized agents.
No default role receives the `config-set-post-worktree-cmd` capability. Replacement
flags prevent accidental writes; they do not establish authenticated human identity.

Existing merge-time detection remains unchanged: after a successful merge, it checks
for an unset value again inside the transaction marking the task MERGED. Thus an
operator write committed first wins; if detection commits first, a different explicit
set returns a conflict. Settings apply when subsequent setup operations read them;
already-running setup and provider sessions are not restarted. No task metadata or
planner activation mechanism is involved.

Before setting a command, validate it against committed scaffolding in a fresh checkout.
Generated artifacts must be gitignored or already committed, and a second run must
change nothing observable. Git status must stay clean, including untracked files.
The setter validates representation, not shell safety or project readiness.
Its `config_set` audit is process-log-only (stderr), including outcome and detector
comparison; it adds no blackboard fields or activity-log entries. See the support
reference's “Changing worktree setup during a run” section for operational details.

**Ignored env-file provisioning:** Worktree env-file copying is disabled by
default. When `config.copy_worktree_env_files` is true, worktree setup may copy
only root-level regular files matching `.env`, `.env.*`, `*.env`, or `.envrc`.
The source path must be ignored by Git, the destination path must be ignored in
the task worktree before copying, through the private worktree exclude or, when a
user `core.excludesFile` prevents installing it, through the effective rules
already in place, and existing destination files are never overwritten. A file
that mentions a runtime-input name or a `config.agent_env_deny` name is not
copied (ADR-0169, ADR-0213). Failures produce path-only warnings and do not block
worktree creation.

---

## Lease Expiration and Worktree State

When a coder's task lease expires, the task stays IMPLEMENTING with `lease_expires` in the past. What happens next depends on the holder's registration, never on process evidence:

1. **Holder registration still live**: the claim stays with the holder, which may return and continue.
2. **Holder gone**: the holder's row is absent, or its registration lease/heartbeat has expired. The claim is *stranded*, and the task counts as ready doer work, so autorepair staffs it when no coder is live. The takeover is one generation-fenced transaction under the task claim lock:
   - it releases the claim into the preserved-branch continuation: initial status, `worktree` and `base_commit` kept;
   - it clears the holder's `current_task` and retires its preparation;
   - it records `doer_claim_released` with `previous_assignee`.

   The claiming doer then resumes the task branch like any preserved initial task. A request pinned to the old executing boundary (`--expected-transition`) is refused with `requery`.
3. **Continuation needs its base**: stranded claims without `base_commit`, such as integration-fix claims, stay manual (`recover-task`).

**Design Rationale:**
- Reusing the worktree preserves the dead holder's committed branch progress for any successor.
- Liveness is lease-first, so an agent with a live registration is never displaced.
- Handoff notes (if written) provide context either way.

---

## Staleness Detection

Before starting work, coder checks if worktree base is stale:

```bash
git fetch origin integration
git merge-base --is-ancestor integration HEAD || echo "STALE"
```

If stale, coder decides based on:

| Condition | Risk | Action |
|-----------|------|--------|
| No conflicts after rebase attempt | Low | Auto-rebase, continue |
| Task touches ≤2 files, no shared modules | Low | Auto-rebase, continue |
| Task touches shared code (utils, models, API) | High | BLOCKED, planner decides |
| Merge conflicts detected | High | BLOCKED, planner decides |
| Integration branch has schema/API changes | High | BLOCKED, planner decides |

**Decision rule:** If in doubt, BLOCKED is safer than silent rebase. Planner can always unblock.

`liza unblock-task <id> --rebase-on <branch>` is an orchestrator repair path for
blocked tasks whose preserved worktree should be rebased before resuming. The
rebase runs outside the blackboard lock, then the final state update revalidates
task status, worktree path, task branch, HEAD, and the resolved target SHA. On
success, `base_commit` becomes the resolved target SHA and history records old
HEAD, new HEAD, target ref, and target SHA. Rebase conflicts are aborted and the
task remains `BLOCKED` with fresh blocked metadata and a repair request; this is
distinct from submit/merge conflicts that move tasks to `INTEGRATION_FAILED`.

When `unblock-task` is run without `--assign-to`, it may restore a repaired task
with valid pending dependencies to the role-pair initial status. The task remains
dependency-held and unclaimable until every direct dependency is `MERGED`;
direct `--assign-to` remains rejected while any dependency is unmet. If
`worktree` remains set, the initial task is a preserved-branch continuation.

Once dependencies merge, claim rechecks them before filesystem work, captures
one integration commit, and rebases or validates the preserved HEAD on that
captured integration SHA. The completion lock then encloses the final ref
equality check and assignment, ordering cooperating integration movement before
or after the assignment without holding the integration mutation lock across the
blackboard write. Uncommitted work in the preserved worktree, typically left by
a doer that died mid-edit, is adopted before the rebase. It becomes one
hook-skipping `WIP: adopt uncommitted work …` commit on the task branch, and the
claim's history records it as `adopted_wip_commit`. Adoption is refused when Git
is mid-operation (merge, rebase, cherry-pick, revert or unmerged entries). A
stale ref, changed HEAD, refused or failed adoption, or failed rebase leaves the
task unassigned and preserves actionable recovery state; no work is deleted. A
commit that fails after staging may leave the work staged. Residue after the WIP
commit keeps that commit.

---

## Drift Tracking

Tasks record `base_commit` (integration HEAD) at claim time. This enables drift visibility:

**At claim:**
```bash
base_commit=$(git rev-parse integration)
# Stored in task.base_commit
```

**At merge** (implemented by `liza wt-merge`):
```bash
current_integration=$(git rev-parse integration)
base_commit=<task.base_commit from blackboard>
drift_commits=$(git rev-list --count $base_commit..$current_integration)
```

**Sprint summary includes drift metrics:**
- Tasks with `drift_commits > 0` at merge indicate accumulated staleness
- High drift correlates with integration failure risk
- "Last task penalty": sequential tasks accumulate drift; later tasks have higher merge conflict probability

**Retrospective signal:** If drift consistently high, consider:
- Smaller sprints
- More frequent integration checkpoints
- Prioritizing tasks that touch shared code early

At `submit-for-review`, the CLI rebases the task worktree onto the current integration head and updates the live review boundary:

```bash
review_commit=$(git -C "$WORKTREE" rev-parse HEAD)
base_commit=$(git merge-base "$review_commit" integration)
# Stored as task.review_commit and task.base_commit
```

For submitted/reviewing tasks with a worktree, this boundary must stay coherent:
- `review_commit` equals the task worktree HEAD
- `base_commit` equals the merge-base of `review_commit` and the configured integration branch

If an external rebase or operator repair changes the worktree after submission, run `liza update-review-commit <task-id>`. The command updates both `review_commit` and `base_commit` and releases any active reviewer claim so review restarts from a coherent boundary.

`update-review-commit` is also the narrow degraded-state repair for a submitted/reviewing task whose `review_commit` is missing while its task worktree still exists. The input state violates the submitted/reviewing boundary invariant; the command repairs it by setting `review_commit` from worktree HEAD, setting `base_commit` from the effective merge-base, and recording the missing old boundary in audit history.

It is not the repair for an *orphaned* base, one no longer on the integration branch after a rolled-back or redone merge or a rewrite: the merge-base it records would pull the orphan's content into the review range. Review assignment reports an orphaned base first, and the reviewer supervisor heals it ([ADR-0200](../architecture/ADR/0200-orphaned-review-base-heal.md)): for a clean submitted task with no approvals and no merge in its range, `git rebase --onto <integration> <base_commit>` replays only the task's commits, which must keep their count and per-commit patch identities; submission's checks and fresh acceptance evidence then run, and the new boundary is recorded for a fresh review. Any other case leaves the worktree untouched and moves the task to `INTEGRATION_FAILED`, with that `rebase --onto` repair in `integration_failure.detail`.

---

## Integration Protocol

After APPROVED, **Code Reviewer** executes:

1. Verify `review_commit` matches current HEAD
2. Run `liza wt-merge task-N`
3. Script constructs the merge commit without a working tree:
   - Read integration HEAD without checkout (`git rev-parse refs/heads/integration`)
   - Detect fast-forward (task commit is descendant of integration)
   - For fast-forward: validate candidate artifact refs against the task commit before `git update-ref`
   - For true merge: compute tree via `git merge-tree`, create commit via `git commit-tree`, validate candidate artifact refs against the merge tree or commit tree before `git update-ref`, then update the ref
   - Integration ref advancement and transient working-tree sync/restore run under a project-scoped file lock; files are restored if the checked-out branch differs from integration
   - The sync replaces only committed content. A merged path where the main checkout holds uncommitted work (staged, unstaged, untracked or ignored) is left alone and reported as `MERGE KEPT LOCAL CHANGES`; the merge continues ([ADR-0258](../architecture/ADR/0258-merges-keep-uncommitted-work-in-the-main-checkout.md))
4. If conflict: task → INTEGRATION_FAILED, Code Reviewer reports
5. If candidate artifact validation fails: reject before integration ref advancement, task → INTEGRATION_FAILED
6. Validate post-merge blackboard artifact references with merge-scoped artifact validation against the synced tree and integration branch. Retired task refs (`SUPERSEDED`, `ABANDONED`) are non-blocking; goal refs, task-level refs, the merging task's output refs, and already-MERGED tasks' output refs remain protected. Unrelated in-flight task output refs are ignored because their artifacts may still exist only in sibling worktrees.
7. If post-merge artifact validation fails: rollback via `git update-ref` to pre-merge HEAD, task → INTEGRATION_FAILED
8. If integration tests fail: rollback via `git update-ref` to pre-merge HEAD, task → INTEGRATION_FAILED
9. On success: the paths the sync moved are restored to checked-out branch HEAD (unless on integration, where no restore needed), task → MERGED, worktree deleted

A rollback (steps 7 and 8) rewinds the ref, then restores the same paths to HEAD on any checkout. A path edited since the sync keeps its file. When the script ran with paths left alone, the failure detail names them: the tests saw the operator's version there.

Candidate artifact validation protects goal `spec_ref`; task `spec_ref`,
`epic_ref`, `plan_ref`, and `arch_ref`; and merge-durable output refs. Output
refs are merge-durable for the task being merged and for already-MERGED tasks.
Each protected ref is a scalar repo-relative path with an optional `#fragment`
anchor; validation strips the fragment before checking the Git tree. The
candidate tree must contain the path as a regular Git file mode `100644` or
`100755`. Missing paths, directories, submodules/gitlinks, symlinks, and other
non-regular object modes are rejected. Invalid artifact refs fail closed,
including semicolon-joined refs, empty paths after stripping `#fragment`, paths
that traverse outside the repository, and absolute refs that cannot be safely
normalized to repo-relative paths. Diagnostics are deterministic and name the
invalid path plus owner provenance: field name, task ID when the owner is a
task, and output index when the owner is an `output[]` entry.

Post-merge merge-scoped artifact validation remains a rollback backstop after
successful ref advancement; it is not replaced by the candidate-tree guard.

---

## Integration-Fix Ownership

When task is INTEGRATION_FAILED:

1. Task becomes claimable by any coder once no other live coder session holds its worktree
2. Claim scope is explicitly "resolve conflicts / fix integration"
3. Original implementation is not re-reviewed
4. Only the conflict resolution is reviewed
5. Mark in blackboard: `integration_fix: true`

This prevents planner paralysis on merge conflicts.

**One session per worktree.** A submission meets its conflict inside the
submitter's provider session, so the task stays with the submitter until that
session ends ([ADR-0264](../architecture/ADR/0264-hold-a-conflicting-task-until-its-session-ends.md)):

- The task keeps `assigned_to` and its lease, and the submitter keeps
  `current_task`. This is a hold for teardown, not permission to go on: the
  submission returns `stop`, and the session must neither resolve the conflict
  nor resubmit.
- The supervisor ends a session that goes on, within one heartbeat interval.
  The session's exit release clears the assignment, and any coder may claim.
- A claim is refused while another coder with a live registration has the task
  as `current_task`. `assigned_to` alone refuses nothing: after a merge conflict
  it outlives the session.

Limits: a supervisor killed without cleanup holds the task until its
registration expires, or until `recover-agent`; after expiry, a claim needs no
proof that the old process ended. An interactive session is not ended by its
supervisor, so it holds the task until the human closes it.

---

## Clean Sync Invariant

Before setting READY_FOR_REVIEW, coder must ensure:

```bash
# Working tree clean
[ -z "$(git -C $WORKTREE status --porcelain)" ] || abort "Uncommitted changes"

# Submit HEAD for Code Reviewer; the CLI resolves HEAD inside the task worktree
liza submit-for-review "$TASK_ID" HEAD --agent-id "$AGENT_ID"
```

**Definition of "clean":**
- No staged changes (index matches HEAD)
- No unstaged changes (working tree matches index)
- No untracked files (except .gitignored)
- `git status --porcelain` returns empty string
- Submodule state is not checked (out of scope for v1)

Blackboard records `review_commit` as the resolved worktree HEAD and `base_commit` as the effective review base. Code Reviewer verifies this boundary before reviewing.

---

## Commit SHA Verification

Code Reviewer must verify before examining work (implemented by supervisor at review claim time):

```
ACTUAL  = git -C $WORKTREE rev-parse HEAD
EXPECTED = task.review_commit from blackboard
EXPECTED_BASE = git merge-base $EXPECTED integration

if ACTUAL != EXPECTED:
    ERROR: Worktree modified since review requested; run liza update-review-commit <task-id>
if task.base_commit != EXPECTED_BASE:
    ERROR: Review base is stale; run liza update-review-commit <task-id>
```

## Concurrent Merge Safety

A task review lock serializes verdict capture, reconciliation, and the complete
merge/finalization path for that task. Both authenticated and supervisor/legacy
merge entries read fresh quarantined evidence before Git effects, including
recovery where the reviewed commit is already an integration ancestor.
Applicable unresolved conflicts refuse merge with finding IDs and
`reconcile-verdict` guidance. A SHA movement alone never silently supersedes a
finding; only explicit `review_commit_updated` lineage carries it forward.

The lock is acquired once at public entry, outside recursive helpers. Existing
outer project/agent lifecycle locks precede task review → completion → mutation
→ blackboard read; writes happen after releasing mutation. No review operation
acquires project/agent lifecycle locks inside this chain. A timeout is an
explicit retryable failure, and a long integration test can delay a same-task
verdict. If merge finishes first, later fenced evidence is retained for operator
review; it does not retroactively reopen or roll back the terminal task.

Multiple reviewers can merge approved tasks concurrently without lost ref updates or shared-index collisions:

**Before (race-prone):**
```
reviewer A: git checkout integration → git merge task-1  [modifies working tree]
reviewer B: git checkout integration → git merge task-2  [concurrent modification → corruption]
```

**After (object-only construction plus serialized index mutation):**
```
reviewer A: lock → read HEAD → merge-tree → commit-tree → update-ref → sync → unlock
reviewer B: wait → lock → read HEAD → merge-tree → commit-tree → update-ref → sync → unlock
```

Git object construction is safe without a checkout. A project-scoped file lock serializes integration ref advancement and every operation that mutates the shared main index, including forward sync, rollback sync/restore, and success restore. Each `update-ref` still uses compare-and-swap (CAS): `git update-ref <ref> <new> <old>`. CAS protects against ref movement by external Git writers and retries from the new HEAD rather than losing an update.

## Related Documents

- [Task Lifecycle](task-lifecycle.md) — claim, iterate, review
- [Tooling](../implementation/tooling.md) — `liza wt-create`, `liza wt-merge`, `liza wt-delete`
- [Roles](../architecture/roles.md) — commit permissions
