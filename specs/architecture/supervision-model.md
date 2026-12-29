# Supervision Model: Action Responsibility

Who does what — supervisor vs agent via CLI commands.

## Multiple Agents Per Role

The supervision model supports running multiple agents of the same role concurrently. Each agent operates with its own supervisor loop and claims work independently:

```
Terminal 1: coder-1          Terminal 2: coder-2          Terminal 3: code-reviewer-1
┌─────────────────┐          ┌─────────────────┐          ┌───────────────────┐
│ liza agent coder│          │ liza agent coder│          │ liza agent        │
│ --agent-id      │          │ --agent-id      │          │ code-reviewer     │
│   coder-1       │          │   coder-2       │          │ --agent-id        │
│                 │          │                 │          │   code-reviewer-1 │
│  while true:    │          │  while true:    │          │  while true:      │
│    claim_task() │          │    claim_task() │          │    claim_review() │
│    spawn()      │          │    spawn()      │          │    spawn()        │
│    handle_exit()│          │    handle_exit()│          │    handle_exit()  │
└─────────────────┘          └─────────────────┘          └───────────────────┘
```

**Concurrency is safe because:**
- Task claiming uses atomic file locking (`flock` on `state.yaml`)
- Review claiming uses lease-based exclusive access
- Merging constructs commits without a working tree; a project-scoped file lock serializes integration ref advancement and transient main-index sync/restore

See [Role Definitions](roles.md) for supported agent combinations.

## Design Principle

The supervisor (Go process wrapping the agent CLI) **guarantees** infrastructure actions that agents might forget or do partially. CLI commands provide agent-initiated workflow actions and manual fallback paths for supervisor actions. No action that was supervisor-guaranteed has been delegated to agents.

This continues the principle from [ADR-0006](ADR/0006-supervisor-assigns-work.md) (supervisor assigns work) and [ADR-0011](ADR/0011-script-enforced-agent-status.md) (structural enforcement over behavioral compliance).

## Responsibility Matrix

### Supervisor-Only (agent has no access)

| Action | When | Why Supervisor-Only |
|--------|------|---------------------|
| Agent registration | Startup | Identity + collision detection before agent exists |
| Agent unregistration | Exit (deferred) | Claim release and row removal retry acquisition under a separate 60-second cleanup context, even after supervisor cancellation; SIGKILL, OOM or a longer lock queue leaves the claim until lease expiry |
| Heartbeat | Background goroutine | Agent can't maintain its own liveness signal |
| Post-exit reset to IDLE | After CLI exits | Agent is gone — can't update own status |
| Orchestrator status setup | Before orchestrator launch | Sets WORKING atomically before agent sees blackboard |
| Handoff resume detection | Before fresh claim | Supervisor checks for `handoff_pending` tasks to resume |
| Owned executing recovery | Before fresh claim | Supervisor resumes tasks already assigned to the same doer after child CLI exit/restart |
| Execution progress watchdog | During child CLI execution | Detects stalled provider execution even while heartbeat stays fresh |

### Supervisor-Guaranteed + CLI Fallback

These actions are **automatically triggered by the supervisor loop**. The CLI command exists as a manual/administrative path but is not required for normal operation.

| Action | Supervisor Trigger | CLI Command | Shared Code |
|--------|-------------------|-------------|-------------|
| Coder task claim | Before launch (`claimCoderTask`) | `liza claim-task` | `commands.ClaimTaskCommand` |
| Reviewer task claim | Before launch (`claimReviewerTask`) | *(none)* | *(inline in supervisor)* |
| Worktree merge | Reviewer loop (`handleApprovedMerges`) | `liza wt-merge` | `commands.WtMergeCommand` |
| Stale review clearing | Reviewer startup (`registerAgent`) | `liza clear-stale-review-claims` | `commands.ClearStaleReviewClaimsCommand` |
| Terminal receipt archival | After each newly completed merge (`mergeWorktree`) | `archive-acceptance-receipts` subcommand of the configured executable (operator-only) | `ops.ArchiveTerminalAcceptanceReceipts` |

**Why CLI fallback exists:** Orchestrators or humans may need to trigger these manually (e.g., merge a task approved outside the normal reviewer flow, or clear a stale claim without restarting).

Doer supervisors check work in this order: explicit handoff resume, owned executing recovery, then ordered claims. Owned executing recovery is not a handoff: it applies when an executing task is already assigned to the supervisor's agent ID, `handoff_pending` is false, the registered agent role matches the task role-pair's doer role, and the agent is either idle or already points at that task. Before spawning a replacement child CLI, the supervisor validates the existing worktree; missing or unhealthy worktrees transition the task to `BLOCKED` with a diagnostic instead of entering a restart loop.

Ordered claims preserve explicit numerical priority, then favor owned rejection,
other rework, and active dependency demand, shuffling exact ties. A tier whose
candidates all fail falls through to the next one. Rejected work
uses normal reclaim, not executing-task recovery, so its transition, iteration,
lease and worktree checks still run. See [Doer Claim Precedence](../protocols/task-lifecycle.md#doer-claim-precedence)
and [ADR-0182](ADR/0182-doer-rework-and-dependency-impact-priority.md).

During a child CLI run, doer supervisors run an execution progress watchdog for the owned executing task. The watchdog treats task-state changes, worktree HEAD/status changes including untracked files, and provider stdout/stderr writes as progress. It polls at `agent_progress_timeout / 4`, capped at 15 seconds. If no progress occurs before `config.agent_progress_timeout`, the supervisor cancels the child process and waits for it to exit. If the provider output carries a classified quota or provider-unavailable error, the session takes the provider-failure exit (claim released, worktree kept, quota WIP commit). A provider-unavailable signal records the launch tool that failed; a supervisor, spawn or orchestrator wake stops when its own tool shares that tool's provider key, derived when the signal is checked ([ADR-0230](ADR/0230-canonical-provider-unavailable-signals.md)). A session whose provider refused the work under its usage policy is held for a person instead, as after any other exit: the claim is not released first ([ADR-0272](ADR/0272-hold-refused-work-for-a-person.md)). Otherwise the supervisor commits the doer's uncommitted work as a WIP commit and transitions the still-owned executing task to `BLOCKED` with a diagnostic, keeping its worktree and branch ([ADR-0203](ADR/0203-supervisor-blocks-preserve-doer-work.md)). Heartbeat and lease renewal alone are not progress.

Provider output and the changes the watchdog sees mark one progress clock, which the execution timeout reads too ([ADR-0265](ADR/0265-extend-an-active-session-to-a-cap.md)). A session of any role but Deep Review with progress within `agent_progress_timeout` when its execution timeout elapses runs on to twice that timeout. In between, only the watchdog judges its silence. Still active at the cap, it is ended as a spent budget: logged as such, restarted without a crash charge, and counted on its task, which the third such end blocks. Without recent progress, at the timeout or at the cap, it is ended as a possible hang.

The agent's own in-flight `submit-for-review` also keeps the watchdog from firing, and holds the execution timeout ([ADR-0176](ADR/0176-execution-timeout-defers-to-inflight-submit.md)). An agent-authenticated submit writes a marker under the project runtime directory (`inflight-submit/<agent-id>.<nonce>.json`, one per invocation) with a deadline fixed at write time: the acceptance batch timeout plus a 10-minute margin. A marker is honored only while it names the session's task and registration generation, its process is alive, and its deadline is ahead. When the execution timeout elapses with such a marker, cancellation waits until the submit stops running or until the marker's deadline as first observed, never more than `MaxInflightSubmitGrace` (6 h 10 min) past the timeout (or past the cap, for an extended session). Once the submit stops running, the agent gets a fixed 10-minute hand-back to act on the outcome; later markers extend neither wait. If the session then ends with the task still executing under the agent, the supervisor blocks the task with the cause (an interrupted admission when a submit was still running, an unobservable submit with unknown outcome otherwise) instead of releasing it; an admitted task ends the session normally (D-174).

Supervisor metadata writes and exit resets retry lock acquisition with backoff
until cancellation. They never replay a mutation callback that has started.
Contention proven to occur before provider start releases the unstarted claim
and waits for the next role poll without crash/spin accounting. An interrupted
doer claim preserves its worktree and marks the current iteration as a
continuation. Read-only runtime-input discovery uses an atomic snapshot;
authority and prerequisite checks remain at the launch boundary.

Fresh worktrees start at the captured immutable integration SHA and record
their actual HEAD as `base_commit`. Invalid preserved ancestry blocks only
that candidate with a repair hint. When integration history removes its old
base, a clean worktree with HEAD equal to that base can advance to the captured
integration SHA without losing task commits; a worktree containing task work
requires explicit repair.

### Reached Verdict Recovery

An authenticated verdict is saved before submission in a private
`pending-verdicts` directory under the project runtime directory. The envelope
keeps the original registration generation, request identity, transition,
payload digest and reviewed SHA; prose is sanitized. A lock timeout leaves it
available for replay before supervisor registration and after a provider turn.
Replay backs off through acquisition timeouts and settles through the existing
lifecycle receipt or quarantined-evidence boundary. It never adopts a newer
generation or review boundary. Cancellation retains unsettled envelopes.

Heartbeat renews the registration lease while the supervisor lives. It renews
a review lease only while the matching provider session is active, including
that session's passive `WAITING` state. Once the provider exits, verdict recovery
does not keep an otherwise abandoned review claim alive.

Attempt rollover commits its final state before deleting task Git artifacts,
under the task worktree lock. A failed final write retains both the
`$transitioning` sentinel and the branch/worktree for explicit `recover-task`
repair; see [Troubleshooting](../../support-docs/TROUBLESHOOTING.md#interrupted-attempt-rollover).

### Agent-Initiated (via CLI commands)

These are workflow actions that only the agent can trigger — they represent the agent's work output.

| Action | CLI Command | State Transition |
|--------|-------------|------------------|
| Submit work for review | `liza submit-for-review` | task: IMPLEMENTING -> READY_FOR_REVIEW, agent: WORKING -> WAITING |
| Submit review verdict | `liza submit-verdict` | task: -> APPROVED or -> IMPLEMENTING (rejection), agent: REVIEWING -> IDLE |
| Initiate handoff | `liza handoff` | task: sets `handoff_pending`, agent: WORKING -> HANDOFF |
| Mark task blocked | `liza mark-blocked` | task: -> BLOCKED |
| Add task(s) | `liza add-tasks` | Creates new task(s) (orchestrator) |
| Supersede task | `liza supersede-task` | task: -> SUPERSEDED (orchestrator) |
| Release claim | `liza release-claim` | task: -> READY, agent: -> IDLE |

### Administrative (CLI commands, not part of normal flow)

| Action | CLI Command | Use Case |
|--------|-------------|----------|
| Create worktree | `liza wt-create` | Re-create worktree for a claimed task (e.g., `--fresh` after reassignment) |
| Delete worktree | `liza wt-delete` | Manual cleanup |
| Delete agent | `liza delete agent` | Remove stale agent entry |
| Update sprint metrics | `liza update-sprint-metrics` | Recompute metrics on demand |
| Circuit breaker analysis | `liza analyze` | Trigger analysis manually |

### Read-Only (CLI commands)

| CLI Command | Purpose |
|-------------|---------|
| `liza get` | Query blackboard (tasks, agents, logs, config) |
| `liza status` | System status summary |
| `liza validate` | State consistency check |
| `liza version` | Version info |

## Generation-Fenced Recovery Contract

- **Authority:** Current-generation authority is required at every agent-authenticated lifecycle write. The caller's agent ID and opaque registration generation are compared inside the same `Blackboard.Modify` that performs the write, before any mutation. This fence is independent of effective-operation authorization: it does not change RBAC permissions.
- **Provider launch:** One cross-process per-agent lifecycle lock orders registration against provider start. Registration acquires the lifecycle lock before the blackboard lock. A launch holder reads state, verifies current-generation authority, and reaches only the provider's start/session-creation boundary; no provider backend effect runs inside `Blackboard.Modify`. Built-in providers complete start before wait and wait outside both locks. The compatibility adapter holds the lifecycle lock for the complete blocking legacy call because its interface exposes no narrower start boundary. Lock timeout, state-read failure, generation mismatch, setup failure, or process-start failure releases the lock with no successful start event or state rewrite.
- **Liveness:** Ownership is lease-first, and namespace-unverifiable ownership has effective status `unknown/degraded`. A fresh heartbeat and unexpired lease continue to occupy singularity and role capacity despite a raw dead or mismatched PID observation from another namespace, and so does a heartbeat inside the liveness window (heartbeat interval + grace) of a registration whose lease a submit, verdict, release or block cleared until its next beat. Registration and watcher diagnostics preserve the registered PID and report a deterministically correlated observer-visible PID, or explicitly state `correlation unavailable`; that process evidence cannot authorize takeover. Expiry of that evidence (the lease, or the lease-less heartbeat leaving the window) or explicit audited removal remains required. A takeover that replaces a registration whose recorded PID is still live-matching in the registering observer's namespace logs at Warn and writes a `LIVE AGENT TAKEOVER` warning to alerts.log; that evidence does not change the decision.
- **Review retention:** Cleanup first checks the task/reviewer tuple: exact pipeline reviewer role, usable PID, matching `current_task`, appropriate `REVIEWING`/`WAITING` status, and current review lease. A recorded heartbeat and unexpired registration lease preserve a coherent active or passive claim despite raw dead/mismatched PID evidence. Without that registration evidence, the existing live-matching/live-unknown process fallback remains. Missing/expired review leases and inconsistent owner metadata remain stale. A crashed supervisor can therefore reserve review until lease expiry (up to the configured `lease_duration`, default 30 minutes); this trade-off was explicitly accepted on 2026-09-22. See the [ADR-0062 amendment](ADR/0062-ghost-agent-claim-prevention-and-ownership-reconciliation.md#2026-09-22-amendment-lease-first-review-ownership).
- **Review execution:** Headless reviewer turns require current registration authority, registration lease/heartbeat evidence, and matching active review ownership at launch under the lifecycle lock. During execution, the supervisor observes current authority and the task/reviewer tuple at the normalized heartbeat interval (default 60 seconds), without raw PID checks. A successful read proving ownership loss cancels the provider; transient read failures are logged and retried. Observation is bounded by that interval when reads succeed, not atomic with state writes. This turn's own new approved/rejected history permits its final response and legitimate `WAITING` transition; old or foreign verdicts cannot authorize continuation, and active re-review resets the prior verdict allowance. A lost claim at launch or during execution is a coordination outcome: after provider exit (if started), the supervisor uses the generation-fenced reset and waits one configured role poll interval before checking for more work, without crash/spin accounting or replacing another owner. A healthy reviewer registration stays available; lost registration authority still ends the supervisor.
- **Headless cancellation:** CLI and ACPX setup/prompt commands use the subprocess layer's owned process-group/tree termination (SIGKILL on Unix) and five-second `WaitDelay`. ACPX also closes its manually drained output readers after that cancellation delay. Normal completion drains output normally. Detached or remote provider processes are outside the termination guarantee; local output-pipe waiting remains bounded. Provider tool commands can be such processes: Claude Code runs each Bash command in its own session, so a `submit-for-review` it started survives the kill. Submit therefore fences its own canonical execution on claim loss ([acceptance evidence](../protocols/acceptance-evidence.md)). Interactive execution retains its existing terminal semantics. The execution cap remains the outer bound for a legitimate reviewer turn.
- **Approved merge takeover:** If the final approver exits, a deterministic current-generation reviewer may resume the already-approved merge. Takeover preserves immutable approval actors, quorum, provider-diversity evidence, review commit, and reviewer role. Recovery converges from both Git not advanced and Git already advanced while task state remains approved, without duplicating the integration result or merged history. A `wt-merge` preparation left by an earlier owner is settled from Git and receipts, not from its preparer's identity (see [lifecycle results](../protocols/lifecycle-results.md)). Merges run only in reviewer pre-work. A reviewer's wait therefore also ends when the set of approved merges it owns changes, for example when it inherits one from a departed approver. That wake declines the claim step and re-runs pre-work, while an unchanged merge the reviewer already gave up on does not wake it again. This does not serialize issue #129.
- **Stranded doer claim:** An executing doer claim whose task lease has expired and whose holder has no live registration is ready doer work, so autorepair staffs it and any doer of the role takes it over. The takeover releases the claim into the preserved continuation, then claims it; a holder with a live registration keeps its claim.
- **Rejection of a dead doer's work:** A rejection checks the doer's registration under the state lock before renewing its claim. A live doer keeps the rework, reserved no longer than its registration lasts without another beat. A doer with no live registration loses the claim in the same transaction, so the rework is ready for any doer of the role. A doer that has just crashed still counts as live until its registration lease expires, as everywhere else.
- **Rejected-task handoff:** Release and reclaim treat `assigned_to, lease_expires, worktree, base_commit, physical task artifact, and reviewer affinity` as one locked tuple. Recovery reuses a healthy worktree, reattaches a valid task branch when its directory is absent, and recreates from integration only when no reusable valid artifact exists. It fails closed without deleting unclassifiable artifacts.

## Architecture

```
Supervisor (Go)                          Agent (LLM CLI)
═══════════════                          ═══════════════
register agent
start heartbeat goroutine
claim task / detect handoff
build bootstrap prompt
spawn CLI ──────────────────────────────▶ receives pre-claimed work
  │                                        │
  │ heartbeat ticks (background)           │ does work in worktree
  │                                        │ runs CLI commands:
  │                                        │   liza submit-for-review
  │                                        │   liza submit-verdict
  │                                        │   liza mark-blocked
  │                                        │   liza handoff
  │                                        │
CLI exits ◀─────────────────────────────── agent completes/aborts
reset agent status
handle approved merges (reviewer)
loop: wait for work → claim → spawn
```

The `commands` package is the shared implementation layer. Both supervisor and CLI commands call the same `commands.*` functions, ensuring identical logic regardless of caller.

## Related

- [ADR-0006](ADR/0006-supervisor-assigns-work.md) — Supervisor-assigns-work model
- [ADR-0011](ADR/0011-script-enforced-agent-status.md) — Structural enforcement of status transitions
- [ADR-0012](ADR/0012-go-cli-replaces-bash-scripts.md) — Go CLI replaces bash scripts
- [State Machines](state-machines.md) — Task and agent state transitions
