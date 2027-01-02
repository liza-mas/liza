# Tech Debt

Deliberate debt with payback triggers. See CORE.md Rule 3 (DoD) for policy.

## Recorded release of a waiting reviewer cancels the doer's in-flight work

**What:** A reviewer's `await-resubmission` hold is outside the task boundary
(ADR-0054, 2026-12-19), but two ways of ending it append a history event, and
history is part of the transition token: `releaseTaskClaim` when the reviewer's
session exits still holding the wait (after a crash, or after a POLL it did not
retry), and an operator's `release-claim --role reviewer`. A doer claim or
submission in flight at that moment still fails once with `STATE_CHANGED`. A
submission can be repeated in the same session; a re-claim waits for the doer's
next session.

**Why deferred:** the event is what `supersededIn` uses to stop an old await
process from adopting a later hold by the same agent. Leaving it out of the token
changes every stored token of a task that has one. Accepted by the human on
2026-12-19 (issue 186).

**Payback trigger:** a `STATE_CHANGED` on a doer claim or submission that
coincides with a `claim_released` or `review_claim_released` by its reviewer.

## Cancellation can race an in-flight merge's ref update

**What:** `wt-merge` persists its lifecycle preparation, then moves the
integration ref by CAS (`performCASMerge`) without re-checking that the
preparation is still live. A `cancel-task` committed in between retires the
preparation (`AdvanceLifecycle`) and marks the task ABANDONED, yet the merge
still lands its commit. The task stays ABANDONED with its commit in
integration. `amend-plan --withdraw-pending` checks recorded commits against
integration ancestry, so it refuses once the commit lands, but a withdrawal
inside the window passes before it does.

**Why deferred:** pre-existing in every task's cancel/merge path, not
introduced by D-108; the fix touches the integration-mutation boundary and
needs its own review. Found while reviewing D-108.

**Payback trigger:** an ABANDONED task observed with its reviewed commit in
integration ancestry, or the next change to `wt-merge` preparation handling.
Fix: re-validate the preparation revision under the integration mutation lock
before the CAS.

## A failed merge renews a dead doer's claim and registration

**What:** `markIntegrationFailedWithDiagnosticAuthority` renews the doer's task
lease when a reviewer's merge fails, without checking that the doer is alive, and
copies the new lease onto the doer's registration. A doer that died before the
merge then looks live for one more lease duration. If its row still has the task
as `current_task`, `IntegrationFixHolder` refuses every other doer until then.

**Why deferred:** DEV-1324 fixed the same defect in the rejection transition only,
its stated scope. `TestMarkIntegrationFailed_RefreshesLease` asserts that an
expired registration is refreshed here, so changing it is a decision of its own.
`renewOrReleaseDoerClaim` in `internal/ops/lease.go` is the intended replacement.

**Payback trigger:** an INTEGRATION_FAILED task that no doer can claim while its
assigned doer is dead, or the next change to merge-failure ownership.

## Unstarted serial children cannot be bundled in flight

**What:** ADR-0202 makes planners bundle a linear run of units into one task,
but a merged plan's already-allocated chain cannot be merged into one coding
task. Provider selectors follow only a unique same-slot successor
(`ProviderChildSuccessor`), only `replace-task` records that lineage, one source
to one replacement, and a task carries one acceptance source. D-99 fix (c) needs
many-to-one slot lineage, multi-section acceptance and a reviewed bundle
allocation. Today the only path is reviewed `replan` with consumer retirement.

**Why deferred:** it changes provider-slot identity and acceptance
immutability, both invariant-bearing, for a case whose only measured instance
had no critical-path benefit (DEV-766: slack 6 of 31 links). Human scope
decision of 2026-10-11.

**Payback trigger:** a run where unstarted serial children of one plan sit
within about two links of the critical path and reviewed `replan` is too slow
to relieve it.

## Non-commuting shared-definition writers still code serially

**What:** ADR-0201 lets commuting shared-file writers code in parallel, but
writers whose edits do not commute (each replaces one whole definition, or
claims a common key or slot) still wait on every earlier writer. D-96 fix (b)
would let them code in parallel through an ordering-only dependency kind (merge
order without a coding wait), forced re-derivation from the latest definition at
merge, and slot renumbering.

**Why deferred:** a new dependency kind across claim, validation, plan-check,
reservation and prompts. Its gain is bounded by the re-derivation pass and
re-review each writer still needs at merge, which is unmeasured, and ADR-0201
already makes a replace-whole design survive a full-count seam weighing at design
time and at every join.

**Payback trigger:** a run where an additive seam was weighed against the full
writer count and rejected, and the non-commuting chain still binds throughput.

## A merge whose base moved lands a composed tree no validation executed

**What:** `performCASMerge` merges the approved commit into a moved integration
HEAD with `merge-tree`. Admission evidence covers the review commit's tree;
the composed tree is checked only by the optional `scripts/integration-test.sh`.
Two unordered writers that each replace one whole definition in different files
compose without a Git conflict, and the later one silently drops the earlier
one's change (D-96, observed once: a cap-002-21 dispatcher migration merged over
16-3's and removed its two read arms). Replaying the merging task's receipt
would not have caught it: the suite covering the dropped behavior was deferred
(ADR-0204), and only the other task's focused test exercised it. The ordering
edge between the two writers was never planned; no engine rewrite dropped it.

**Why deferred:** the prevention that would have caught it re-runs, on the
composed tree, the executed admission commands of the merging task and of every
task merged since its base. It costs about 20 minutes per intervening task on
every merge whose base moved, which is most merges in a parallel run. That is a
systematic delay against a loss seen once, recovered in hours. Prevention
belongs to planning (ADR-0201 `commuting-edits` and `seam-reassessment`), and
the deferred-validation batch detects the loss after landing and bisects to the
culprit merge; `deferred_validation.batch_every_merges` narrows that window
without code.

**Payback trigger:** a second clean-merge semantic loss in a run that applies
ADR-0201 planning and has deferred-validation batches recording verdicts.
Upgrade path: the re-validation above, run on the merge candidate outside the
locks with a compare-and-swap update only if HEAD is unchanged, and a cap on
intervening tasks above which the merge falls back to the batch.

## Agent deletion and reviewer diversity read a lease-less registration as gone

**What:** Two agent-liveness readers still use the lease alone, not
`models.AgentRegistrationLive` (ADR-0130 2026-10-10 amendment, D-17):
- `validateAgentDeletion` (`internal/ops/delete_agent.go`) lets `delete`
  without `--force` remove a live agent whose lease a submit or release just
  cleared. Only the caller's PID check remains, and an observer in another
  PID namespace cannot see that PID.
- `reviewerCapacityInvalidReasons` (`internal/ops/claim_agent.go`) does not
  count a reviewer that has just released its review as diverse capacity
  for up to one heartbeat, so a same-provider claim may not defer to it.

**Why deferred:** neither path takes over a live registration or reallocates
its ID. Deletion is an explicit operator removal, and the diversity reader
affects only a provider preference. Both rules are separate from the D-17
takeover fix.

**Payback trigger:** an operator deletes a live agent this way, or a review
skips provider diversity while a released reviewer of another provider was
live.

## Descendant declarations hold provider retirement strictly

**What:** A live `descendant_dependencies` declaration (ADR-0193) refuses the
retirement of the provider or selected child it names, with none of the stale
exceptions ordinary declarations have (ADR-0185 to ADR-0190). A provider replan
therefore waits until the holder is re-authored: the owner's output, a replan of
an unexpanded plan, or `replace-task` of an unstarted or BLOCKED code plan.

**Why deferred:** stale routing for descendant declarations needs its own
claim, unblock, generation and re-authoring refusals at every site that
handles ordinary stale declarations; the strict rule is one predicate and
fails closed, reporting the holder before any mutation.

**Payback trigger:** the first provider retirement refused by a descendant
holder where stale routing would have avoided a replacement.

## Provider reservations block permanent provider retirement

**What:** An unsatisfied `provider_reservations` entry (ADR-0195) refuses the
provider's cancel, supersede or plan-check replacement. A correction replaced
permanently needs `reserve-provider` on its successor and `--release` of the
old reservation first; placed writers are also commissioned one per
`add-tasks` request.

**Why deferred:** carrying a reservation through permanent retirement needs a
successor-selection rule per retirement path; refusing fails closed and names
the holder.

**Payback trigger:** the first permanent retirement refused by a reservation
holder in a run, or the first multi-writer commissioning split for this rule.

## Replace-task drops a code plan's decomposition

**What:** `replace-task` builds the replacement from `AddTaskInput`, which has
no `decomposition` field; a same-pair replacement inherits only parents and
`arch_ref` (D-67). Re-authoring a decomposed code plan's provider or descendant
declaration through `replace-task` loses its owned files, read-only
dependencies and interfaces. `defer-provider-dependency` covers the D-79 move
in place; other re-authoring still goes through `replace-task`.

**Why deferred:** pre-existing for every replacement; carrying decomposition is
a replacement-payload change outside D-79.

**Payback trigger:** the first `replace-task` of a decomposed code plan to
re-author a provider or descendant declaration.

## Replan clones a stale consumer's task-level provider declarations

**What:** `replan` copies the original plan's task-level `provider_dependencies`
verbatim to its replacement. When a provider is retired under a stale consumer
plan (ADR-0185) and that plan's own task-level declarations also name the
retired provider, the replacement would be a new task naming a retired
provider, and replan refuses it (an explicit check since ADR-0187 lets
unstarted tasks keep stale declarations). The plan then cannot be
re-authored without manual repair. This also blocks the older consumer-first
order.

**Why deferred:** D-61 concerns output declarations on unexpanded plans; every
observed incident used output declarations only. Rewriting task-level
declarations on replan needs its own rule (drop, keep, or require reviewed
replacement) and is a separate intent.

**Payback trigger:** the first refused replan of a stale consumer in a run, or
the next change to replan cloning of provider declarations.

## Unattributed agent-suite failure during D-45 validation

**What:** On 2026-10-06, one `make test` run failed in `internal/agent` after
the related package suite passed. The tool truncated the test-level failure
details. One diagnostic full-suite run with complete output capture passed;
the first failure's cause and attribution remain unknown. No test expectations
or timeout limits were changed to obtain that result.

**Why deferred:** The diagnostic run did not reproduce the failure, leaving
no specific failing test to qualify. This does not establish a pre-existing
failure or a load-related cause; the validation record retains both outcomes.

**Payback trigger:** The next agent-suite failure in a full or race run.
Retain complete output before further execution, identify the failing test,
then qualify its cause against the reviewed change and unchanged baseline.

**Recurrence (D-67 validation, 2026-10-07):** one `make test` run failed with
its failing package cut from the captured tail, and RTK's single `make_test`
tee log was overwritten by a later run. The next nine full runs passed (six
consecutive, ~55s each). Run 1 was under heavy load (`internal/toolresult`
39.5s vs 17-20s). The human accepted the limitation. Capturing every full
run's complete output to a file closes this gap; it applies to the trigger
above for any package.

**Recurrence (D-10 validation, 2026-10-10):** the first `make test` failed
only in `internal/agent` (264.210s; make exit 2). Its retained session output
also contains the tool's truncation marker and no failing-test assertion;
the original diagnostic could not be recovered from available session/RTK
output artifacts. With no source or expectation changes, an agent-only JSON
run passed, scoped agent/prompts race tests passed (agent 387.109s), and a
saved full `make test` passed all 66 packages (agent 196.966s). Complete
follow-up output was captured at `/tmp/d10-agent-validation.jsonl` and
`/tmp/d10-full-validation.log`; the uncommitted local review record is
`specs/adversarial-pairing/20261008-D10-reach-doers-and-reviewers.md`.
Cause and attribution remain unknown; neither timing nor a pre-existing
failure is established. Resolution is deferred because the diagnostic is
lost and the failure did not reproduce in those follow-ups; unrelated test
repairs or repeated green runs would not qualify it. The payback trigger
remains the next agent-suite failure in a full or race run: capture complete
output to a unique file before any rerun, identify its test/assertion, and
compare the reviewed change against the unchanged baseline before repair.

## Status changes invisible to history-derived time in status

**What:** `models.TimeInStatus` derives time in status from the most recent
status-transition event in task history. Several status changes are not
recoverable that way, so affected tasks report time since their previous
recorded transition, which is too long:

- **Conditional claim release.** `claim_released`
  (`internal/agent/registration.go`), `doer_claim_released` and
  `review_claim_released` (`internal/ops/release_claim.go:206`) assign a
  released status only when the task was in the matching active status; the
  entry records nothing separating that case from a no-op release. The same
  `doer_claim_released` name is also written by
  `internal/ops/await_verdict.go:841`, which clears ownership without touching
  status — one event name, two different status effects.
- **Attempt rollover.** `TransitionToNewAttempt` writes `new_attempt` in phase 1,
  which explicitly preserves status, then transitions to the initial status in
  finalization (`internal/ops/transition_attempt.go`) without writing a further
  entry. The transition has no timestamp of its own; `new_attempt` precedes it.
- **Silent status writes.** `internal/ops/recover_task.go:273` resets status to
  the initial state on the preserve path and
  `internal/ops/validation_preflight.go:398,411` releases ownership, both
  writing no history entry at all.

**Why deferred:** The correct fix is a durable `status_changed_at` on
`models.Task`, assigned at `TransitionWith` plus the direct status writes — a
schema field and every mutation site, to fix a display metric whose three
surfaces had first to agree at all. Convergence was the reported defect; this
residual is a smaller, separable correctness gap. Reclassifying `new_attempt`
as a transition would approximate the rollover case within seconds, but it
  would make a reservation event stand for a finalization effect and still leave the
conditional and silent cases wrong.

**Payback trigger:** The first report of a stale `time_in_status` on a task
that was released, rolled over to a new attempt, or recovered without an
intervening recorded transition, or the first consumer that branches on the
value rather than displaying it. Add `status_changed_at`, set it wherever
`Task.Status` is assigned, and keep the history derivation as the fallback for
tasks predating the field.

## Terminal task history stays in live state

**Resolved for terminal records by
[ADR-0183](specs/architecture/ADR/0183-terminal-archive-and-contention-recovery.md):**
operator-enabled whole-task archival moves history, lifecycle and output into
immutable objects. All ordinary database readers/mutations restore complete
logical tasks, preserving counts, transition identities and downstream outputs.
Physical rows retain identity/status/created and a reference. Active-state
partitioning remains deferred: revisit if active records or archive hydration
still dominate measured full transaction latency. General discoveries, anomalies
and notes retention also remains open. Synthetic cold/warm transaction
measurements belong in the adversarial-pairing validation record; this resolution
does not claim a live-pilot speedup.

The original debt and its trigger follow for provenance:

**What:** Archival moves only terminal tasks' `acceptance_receipt` out of live
`state.yaml` ([Archived Task Fields](specs/architecture/blackboard-schema.md#archived-task-fields)).
Terminal task history stays live, including `orchestrator_assessment` (about
12% of a measured 5 MB run state) and `pre_execution_checkpoint` (about 8%),
as do lifecycle receipts (about 7%).
Whole terminal-record archival and separating hot agent metadata from task
history are follow-ups to [contention-safe recovery](specs/architecture/ADR/0174-contention-safe-agent-recovery.md),
not changes to the current transaction boundary.

**Why deferred:** Removing history entries changes history counts that live
code relies on: `TaskTransitionID` hashes `len(task.History)`
(`internal/models/lifecycle.go`), feeding lifecycle request/replay outcomes;
`ops.TasksAssessedBetween` compares per-task assessment counts across an
orchestrator turn of up to four hours to mark human notes consumed; and
`claim_failure_anomaly.go`, `review_execution.go` and `replace_task.go` use
history lengths or offsets. The usage report, `analyze` and `inspect` also
read the archived kinds. Each needs a logical history count (live plus
archived) or an archive-aware read before any entry can move.

**Payback trigger:** Reached 2026-10-04 on a 5.7 MB run state: a no-op
`Modify` held the lock 4.4–9.2 s under run load (YAML decode, marshal and
re-parse, linear in bytes), and terminal tasks were 80% of the bytes
(`history` 1.68 MB, `lifecycle` 1.36 MB, `output` 0.63 MB). Locked reads now
decode after releasing the lock; writes still pay the full cost.

**Next step:** Terminal status alone does not make these fields dead. A MERGED
task's `output` feeds child generation, transition crash recovery, inherited
dependencies, replan, integration settlement and runtime-input scrubbing;
`TaskTransitionID` hashes `Lifecycle.Revision`, and terminal-task requests
replay from receipts. Beyond the count consumers above, terminal history
content drives the blocked-recovery cap, integration-fix validation,
cycle-blocked planner detection, post-merge verdict matching, acceptance
authorship and sprint metrics, and is appended after terminal transitions.
The only count-preserving slice found, moving note/reason/extra of terminal
`rejected`, `pre_execution_checkpoint` and `orchestrator_assessment` entries,
saves 18% of the bytes. Decide on separate hot-state storage (agent
heartbeats and leases, or terminal-task records) and its cross-record fencing in
an ADR before further archival.

## Direct unblock assignment bypasses claim-stage review caps

**What:** `unblock-task --assign-to` assigns the doer directly instead of going
through `claim-task`'s review-budget escalation. A task unblocked at its review
cap can therefore resume despite retaining that exhausted budget. Ordinary
preserved continuation claims now enforce the review cap.

**Why deferred:** This predates contention recovery and needs the direct-assignment
path reconciled with the explicit review-budget resets in rejection-RCA recovery.
The current fix changes interrupted claims, not direct operator assignment.

**Payback trigger:** The first use of `--assign-to` on a task at its review cap,
or any change making direct unblock assignment share normal claim enforcement.
Add the same escalation check without inventing a budget reset.

## Terminal archive cache sized to working set

**What:** Every database read restores every archived terminal task
([ADR-0183](specs/architecture/ADR/0183-terminal-archive-and-contention-recovery.md)),
so per-read cost grows with history. A live run (615 archived tasks, 32 MiB of
cache cost, about 53 KiB per row) overflowed the former 16 MiB decoded-object
cache: random eviction churned it on every read, and `readTerminalTask` took 52%
of sampled agent CPU in a perf profile. The cache limit is now 128 MiB and a full cache stops
admitting instead of evicting, so hits degrade to about limit/working set.
Instances derived from a `Blackboard` share its cache, and `Modify` decodes
uncached objects before taking the state lock
([ADR-0215](specs/architecture/ADR/0215-archived-history-leaves-the-state-lock-hold.md)),
so an object the full cache refuses is decoded on every transaction, outside
the lock. Entries for terminal tasks rewritten after archival stay cached for
the process's lifetime.

**Why deferred:** Restoring archived rows only for readers that need them, or
caching the restored state between publications, requires auditing which database
read sites may observe stubs and amending ADR-0183's complete-logical-read
rule. Sizing the cache keeps the ADR intact and removed most of the cost
(warm `ReadSnapshot` on the live state: 1.85 s to 0.33-0.43 s CPU, 237 MB to
55 MB allocated per read).

**Payback trigger:** about 1,200 archived rows in `state.yaml` (half the limit
at 53 KiB per row; row size varies, so the count only approximates cache cost),
or `readTerminalTask` above 20% of an agent CPU profile. Then restore archived
rows on demand or cache restored state per publication. D-189's run reached
1104 archived rows (58 MB of objects) without overflowing the cache.

## Archive objects have no sweep; Windows directory durability

**What:** An archive transaction that fails after writing an object (state
publication or durability-barrier failure) leaves a complete, unreferenced
object; a retry reuses it, but an abandoned attempt keeps it forever. A crash
mid-write can also leave a `*.tmp.*` file beside the objects. On Windows the
directory fsyncs of the durability barrier are skipped because a directory
cannot be opened for sync, so crash ordering between an object and the state
that references it is best-effort there, like state publication itself.

**Why deferred:** Orphans are bounded by failed attempts and never read as
objects; a sweep must prove an object is referenced by no state snapshot an
operator may still inspect, which needs a retention policy of its own.

**Payback trigger:** The archive directory holds more unreferenced than
referenced bytes, disk pressure is reported, or a Windows crash is observed to
leave a reference to a missing object. Add a sweep of objects unreferenced by
current state and older than a retention window, and remove stale temp files.

## Quarantined verdict retention

**What:** Issue #153 retains unique quarantined judgments, generation
fingerprints, and append-only reconciliation history in active `state.yaml`.
Deduplication limits repeated identical attempts but does not bound unique
findings or their provenance and decision history.

**Why deferred:** Automatic eviction could erase an unresolved merge barrier or
the reason it was cleared. Safe archival needs a queryable audit identity and a
durable lookup for still-relevant holds across restart.

**Payback trigger:** Before a run reaches 1,000 unique quarantined records or
1 MiB of serialized quarantine evidence, or before operating a run expected to
exceed either threshold. These are operational triggers, not measured
performance cliffs. Archive resolved terminal evidence while preserving
unresolved/relevant holds and queryable audit identity; never silently drop
evidence to enforce a cap.

**Related:** [Blackboard Growth Without Pruning](specs/architecture/architectural-issues.md#blackboard-growth-without-pruning).

## Signed validation artifacts for unavailable execution contexts

**What:** Issue #154's optional signed validation artifact capability is deferred.
`validation_execution: artifact-only` fails closed and cannot exempt a task from
direct session preflight. There is no artifact task field, verifier or trusted-key
configuration in this change.

**Why deferred:** Cryptographic trust setup is separate from assignment and
concurrency enforcement. Keeping it out bounds this change while preventing an
unverified artifact from becoming an execution-readiness bypass.

**Payback trigger:** A project needs a validation exemption for an intentionally
unavailable direct execution context. Before enabling `artifact-only`, define
immutable sanitized payloads, exact task/command/commit binding, explicit project
policy, trust-key handling, and adversarial verification tests for tampering,
staleness and untrusted signers. See [ADR-0136](specs/architecture/ADR/0136-validation-session-prerequisites.md).

## Missing planning output is not a hard status/validate finding

**What:** Issue #150's requested hard `status`/`validate` finding for missing
`output[]` remains unimplemented. The repair-path regression proves that an
integration-fix claim previously erased output, but the reporter's affected task
histories have not been checked, so that mechanism is not yet confirmed as the
cause of the reported incidents.

**Why deferred:** The current change preserves output during integration repair
and adds write receipts and diagnostics. A global validation rule needs to
distinguish tasks whose configured transitions consume output from tasks that
legitimately have none; applying a blanket rule would reject valid state.

**Payback trigger:** Before closing #150, inspect the affected task histories for
`claimed_for_integration_fix` and settle the pipeline-aware missing-output rule.
Add status/validate coverage for output-consuming transitions and valid empty
cases; investigate a second loss path if the histories do not match the repair
reproduction.

## Windows ops tests can retain stdio handles after timeout

**What:** A process started by an `internal/ops` test can retain an inherited
stdout or stderr handle after the parent is terminated, preventing `go test`
from observing EOF and returning. The Windows CI package timeout is 30 minutes;
each Windows test shard bounds its test step at 35 minutes and its job at 45
so this fails visibly instead of occupying a runner indefinitely. Every shard
uploads its `go test -json` stream as the `windows-test-<shard>` artifact, and
its log prints the still-running top-level tests every minute.

**Why deferred:** Isolating the retaining descendant and changing its Windows
process/pipe ownership requires a native handle-level reproduction. The current
Windows-support change establishes a bounded CI signal but does not yet provide
the evidence needed to change process lifetime behavior safely.

**Payback trigger:** On the next Windows CI timeout, use the retained
`go test -json` artifact and heartbeat to name the stalled test, capture the
process tree, identify the descendant holding the pipe, and add
a focused regression that proves the command returns after cancellation. Remove
the job-level workaround once five consecutive Windows CI runs complete without
the package timeout or retained-handle stall.

## Toolchain selects two unusable tools on Windows

**What:** `bash-policy` is selected for Windows but its source fallback does not
compile because file locking uses `syscall.Flock` without platform build tags.
`scip-python` installs but fails during module initialization because it inserts
the Windows backslash separator into a regular expression without escaping it.
Toolchain doctor therefore reports both tools as failed, and Python projects do
not get SCIP indexing on Windows.

**Why deferred:** Both failures originate in upstream tool implementations. A
project-local fork or compatibility shim would create ownership and release
work outside the scope of native Windows support; keeping the failures visible
in doctor is safer than treating installation alone as success.

**Payback trigger:** On the next `bash-policy` or `scip-python` version update,
run each tool's version command and a minimal functional smoke test on Windows.
Remove this entry when upstream releases pass those checks. Before claiming the
full toolchain profile is supported on Windows, either complete that upgrade or
exclude the unsupported tools from Windows selection with an explicit reason.

## RTK has no native Windows arm64 release artifact

**What:** The toolchain catalog uses RTK's
`rtk-x86_64-pc-windows-msvc.zip` for every Windows architecture. The project
ships a Windows arm64 binary, so those users receive the x64 RTK executable and
depend on the host's x64 emulation. RTK v0.46.0 publishes Windows x64 but no
Windows arm64 archive.

**Why deferred:** There is no upstream Windows arm64 artifact to select. Naming
an inferred download URL would make installation fail deterministically, while
maintaining a project-owned RTK cross-build would duplicate another project's
release pipeline.

**Payback trigger:** On each RTK version update, inspect the upstream release
assets. When a Windows arm64 archive appears, make the catalog URL
architecture-aware and cover amd64 and arm64 selection in tests. If x64
emulation fails for a supported Windows arm64 user first, add a documented
source-build fallback or mark RTK unsupported on that architecture.

## Orchestrator wake prompts grew 4.9% without a concision review

**What:** The GH-issues campaign added lifecycle, diagnostics and RCA guidance
across seven outputs. Measured on the tightest variant, orchestrator wake
HUMAN_NOTE grew from 9,918 to 10,401 rendered bytes (+4.9%) before the last
prompt task reached it, consuming 483 of the 496 bytes the 5% per-variant
ceiling allows. All eight over-ceiling variants were orchestrator wake prompts,
the smallest in the pipeline at 9.9-12.6 KB against 20-28 KB elsewhere; no
other variant exceeded +2.1%. The baseline was re-anchored at the new sizes
rather than the growth being reviewed line by line.

**Why deferred:** The alternative was blocking `cpm-1-cp-3-code-5` — which
contributed 177 of those 660 bytes and cannot regenerate the baseline, its plan
placing that outside any child's ownership — behind a concision repair nobody
owned. Re-anchoring keeps the gate enabled at the same 5% and moves the
question off the critical path; it does not answer it.

**Payback trigger:** Before the next campaign adds role-neutral prompt text, or
when any orchestrator wake variant next approaches the ceiling, review what the
campaign added to those templates and reclaim what is not load-bearing.
G2.2 governs the tightening and G2.3 bounds it: a small prompt paying three
times the proportional cost of a large one is the signal that role-neutral
placement is wrong, not that the ceiling is.

## Race-gate tests carry fixed wall-clock tolerances

**What:** Several `internal/ops` tests assert against absolute durations rather
than against progress: `await_resubmission_test.go` allows 800ms for a delayed
watcher to return within its original deadline (`:574`), 2s for a lease to
appear on entry (`:1013`), and 10s for review ownership (`:1075`, racing an
`AwaitResubmission` call given the same 10s). They pass in isolation and fail
under a loaded `make test-race`, measured at 818ms against the 800ms budget.
`make test-race` now runs with `-p 2` to keep the gate trustworthy, which
removes the contention rather than the fragility.

**Why deferred:** Four tasks were simultaneously blocked by the gate they
needed in order to land anything, including the repair tasks routed at the
failures themselves. Capping concurrency unblocks that without touching test
semantics; rewriting the tolerances is a change to shared test files that the
blocked work would have to validate through the same gate. Raising an assertion
limit to make a red test green would be suppression, so the rewrite has to
replace absolute durations with progress-based waits, which is real work.

**Payback trigger:** When the gate next fails on a wall-clock tolerance, or
before `-p 2` is raised for wall-time reasons, convert these assertions to poll
until a package-level deadline instead of a fixed budget. Whoever raises `-p`
owns the evidence that the tolerances survive the contention.

**Recurrence (issue 18 validation, 2026-10-10):** the affected-package race run
with `-p 2` failed `TestAwaitVerdict_Rejected_SameAttempt` after 10.52s:
TIMEOUT with the task still CODE_REJECTED. Its unchanged fixture sleeps 200ms
instead of synchronizing watcher readiness; the default 10s polling interval
equals its 10s deadline, and the timeout path does not consume an arrived verdict.
The inferred missed-notification/deadline path remains to be reproduced with
controlled ordering; isolation passed under race in 2.006s.
`TestHeartbeatRenewsTaskLease` and `TestHeartbeatRenewsReviewLease` also failed:
their unchanged 200ms contexts start before authentication setup, allowing
cancellation before the first heartbeat. Both passed in an isolated race run.
No expectations, deadlines, await or heartbeat code were changed. These are
separate timing repairs, deferred to preserve this feature's bounded corrective
review scope; the existing payback trigger has fired and repair is due.

**Recurrence (D-96 validation, 2026-10-11):** full `make test` failed
`internal/integration` `TestAwaitVerdict_RejectionFlow` at
`await_verdict_test.go:168` ("AwaitVerdict caller did not return within 10s",
18.76s) on a prompt-text-only change set; it passed 3/3 in isolation and in an
earlier full `go test ./...` run. Same fixed 10s receive deadline after
`SubmitVerdict`; not repaired here.

**Additional submit boundary (D-51 validation):**
`TestExecuteAgentLetsLateSubmitPublishPastSupervisorClocks` failed under a full
parallel run with successful submission (`submit error: nil`). The in-flight
marker ends inside `submission_lifecycle.go` before outer lifecycle telemetry
finishes; `execution_deadline.go` can then cancel before the caller receives
the successful return. Those paths and the fixture are unchanged by D-51.
This separate lifecycle defect is deferred to keep the provider-dependency fix
atomic. Lower-concurrency validation is a scheduling counterfactual, not a fix.
**Payback trigger:** next occurrence, or a change to submit markers/telemetry:
reconcile marker lifetime with caller-visible completion and test progress;
do not increase timeout assertions to hide the race.
**Recurrence (D-71 validation, 2026-10-08):** the same failure and symptom in
`make test`; the D-71 diff does not touch these paths. The human accepted it
for D-71 and kept the repair a separate task, so the trigger has fired and
this payback is due.
**Recurrence (D-17 validation, 2026-10-10):** under host load average 12–19,
the full suite failed this submit test and
`TestAwaitResubmission_DelayedWatcherErrorUsesOriginalDeadline` (1.45 s
against 800 ms). The heartbeat pair also failed, in the agent package run on
its own. With `-count=5` and only those tests selected, the unchanged base
`21cc25d` failed the heartbeat pair 3 times in 10 runs. The D-17 diff does not
touch these paths.

**Partial payback (2026-12-25, ported from execution-engine):**
`testhelpers.LivenessTimeout` (60 s) now bounds waits that only assert that
something eventually happens: the stop wait in `heartbeat_test.go`, the launch
after resume in `supervisor_admission_test.go`, the supervisor's context in
`review_execution_test.go` and the agent exit in `a9/lifecycle_test.go`.
Budgets that encode a latency, such as stopping within the pause poll interval,
keep their own values. Still open: the tests this entry first named, and the
other fixed 10–15 s `finish` calls in `internal/oracle/a9`.
It also bounds the wait for beats in `TestHeartbeatConcurrency`, which counts
beats instead of running for a fixed 300 ms, and
`TestRunSupervisor_HeartbeatMissingAgentStopsSupervisor`, which had 5 s for
the whole run. In `TestHeartbeatConcurrency` the deadline is checked between
reads and the test then joins both heartbeats, so a beat stalled inside a
write is bounded only by the package test timeout. It also bounds the shared
waits of `pause_containment_test.go` (5, 10 and 15 s before): on a loaded
Linux worker a reviewer claim took 5 s. In `internal/ops` it bounds the 2 and
5 s waits for a real merge, verdict, lock or subprocess to get somewhere,
first `TestEffectiveIntegrationCompletionGate`, which gave a real merge 2 s.
Waits that prove something does not happen or does not wait, and those of 10 s
or more, keep their own values.

## CLI, commands, and integration tests cache nondeterministically

**What:** Unchanged `make test` runs consistently cache `internal/testguard`
after its source walk was bounded, but `cmd/liza`, `internal/commands`, and
`internal/tui` re-run on every repeat, and `internal/integration` re-runs
intermittently — it reported `(cached)` on one repeat and re-ran on the next
with the tree untouched. Their test logs carry run-specific temporary working
directories and environment/file observations, so Go computes a fresh
test-cache input for some or all of these processes each run. Wall time for an
unchanged repeat therefore varies with which packages happen to hit: measured
repeats span 45.4s to 103.1s across two checkouts.

**Why deferred:** Removing the remaining cache inputs requires a separate audit
of process-wide cwd/environment mutation across the CLI, commands, and
integration suites. That is materially broader than correcting the reviewed
performance claim and the two local Makefile controls.

**Payback trigger:** Before claiming a reliable unchanged full-suite run under
60s, or the next time test-suite latency is prioritized, use
`GODEBUG=gocachetest=1` and test-log traces to remove run-specific inputs from
`cmd/liza`, `internal/commands`, and `internal/integration`. Close on cache
status, not wall clock: two consecutive unchanged runs in which every
test-bearing package reports `(cached)`. A wall-clock threshold can be met by
variance alone — one measured repeat already came in at 45.4s with none of
these inputs removed.

**Partial resolution (2026-11-03):** Go hashes directory mtimes into test-cache
inputs. Three tests resolved the project from the package directory, inside
the real checkout, and so recorded the repo root and `.git`, which any git
command or root-level file change touches:
`TestMASInitDefaultsKeepFormerValues` (commands) and
`TestShellCompleteConfigKeys` / `TestShellCompleteAgentRoleAndCLIFlag`
(cmd/liza). They now run from a temporary directory or with
`--project-root`. Those two packages report `(cached)` across `make
ci-prepare`, `git status` and a root-level file churn; `internal/tui` had no
volatile input. `internal/integration` remains: 17 tests run `go build` with
`cmd.Dir` set to the repo root, and `os.StartProcess` stats that directory.
Making it cacheable is deferred to the fix for the separate hazard below,
because those builds are invisible to the test cache.

**Related hazard, resolved for built binaries (2026-11-03):** a binary built
from source during a test was invisible to the test cache, so a cached
`internal/oracle/sample` stayed `(cached)` after a CLI help change that fails
it. `oracle.RegisterBuildInputs` now opens the built packages' main-module
sources and their directories from the test process, so edits, additions and
removals invalidate; the oracle `BuildCLI`, integration's CLI build and the
shell-stub relay call it, and `TestRegisterBuildInputsInvalidatesCachedResult`
guards it. Still invisible: tests whose inputs come from git history or a
whole-module analysis — the regen tests, `a6/regeneration_proof`,
`a8/mutation` and archguard's guard for added files (it reads the module
sources it type-checks, so edits invalidate). Payback trigger: the
next stale `(cached)` result traced to one of them; CI is unaffected
(`GOFLAGS=-count=1`).

**Resolved (2026-11-03):** `BuildCLI` and integration's CLI build now run
`go -C <root>` instead of starting in the repo root, so integration and the
oracle packages stay `(cached)` across root churn. Two consecutive unchanged
`go test ./...` runs (each after `make ci-prepare`) reported every
test-bearing package `(cached)` except `internal/testguard/archguard`, whose
source walk lists the module tree including the root and so legitimately
re-runs when a file is added or removed anywhere in it (about 7s). The
git-history inputs listed above remain uncovered.

## Legacy built-in readiness surface

**What:** `tasks.legacy_coder_claimable`,
`tasks.legacy_code_reviewer_reviewable`, and their dashboard/work-queue lines
remain always-on for compatibility. They retain the former built-in,
lifecycle-level semantics alongside the ownership-aware, configured-role
`claimable_by_role` and `reviewable_by_role` fields.

**Why deferred:** Removing or redefining the legacy fields can break unknown
structured-output and dashboard consumers. Preserving their historical meaning
keeps those consumers stable while the configured-role surface becomes the
scheduling authority.

**Payback trigger:** Once supported consumers have migrated to
`claimable_by_role` and `reviewable_by_role`, and a repository/integration scan
finds no remaining legacy field or work-queue consumers, announce deprecation
and remove the legacy fields and lines in the next compatible release boundary.

## Free-text mutation flags can consume registered flag tokens

**What:** The CLI guards `--reason` against an empty, unquoted shell variable
causing it to consume the next registered flag token. Other free-text mutation
inputs remain outside that guard:

- `reconcile-merged --pr-url` — **source-verified, not runtime-reproduced**:
  the same scalar-string shape as `--reason`, persisted without URL validation.
  Extending the registered-token guard to this flag is a cheap follow-up;
  validating URL syntax is separate semantic work.
- `mark-blocked --questions` — **source-verified, not runtime-reproduced**:
  a `StringSlice` whose operation validation checks count, not non-empty content,
  so it needs per-element handling in addition to the token guard.
- `mark-blocked --repair-*` text fields — **suspected by source inspection, not
  runtime-reproduced**: their presence-oriented validation may accept consumed
  flag tokens, but the interacting field set needs a dedicated reproduction.

In contrast, `--impact` is domain-validated and `--merge-commit` must resolve
locally before mutation.

**Why deferred:** Adding `--pr-url` to the scalar registered-token guard is
mechanically cheap but outside the reason-specific fix. Questions and repair
fields have different value shapes and need field-specific behavioral tests.
Semantic URL, question-content, and repair-request validation remains distinct
from swallowed-token detection.

**Payback trigger:** The next addition or modification of a free-text mutation
flag, or the first report of swallowed-token corruption outside `--reason`.
At that point, extend the scalar guard to `--pr-url`, census the remaining
free-text flags, and add semantic boundary validation for the affected field
family.

## Concurrent merge sync/test/restore window is not fully isolated

**What:** Each integration ref/index mutation is atomic across processes, but the
integration mutation lock is released while integration tests run. Concurrent
merges that modify the same repo-relative path can therefore interleave one
merge's test window with another merge's sync or restore and leave the checked-out
working tree stale even though the integration ref remains correct. The script
also runs on a mixed tree when the main checkout holds uncommitted work at a merged
path: the merge leaves that path alone and reports it (ADR-0258), so the tests can
pass or fail on the operator's version.

**Why deferred:** Holding the lock across integration tests would serialize the
full pipeline. Running tests in an isolated integration worktree avoids that cost
but is a larger lifecycle change than the index-lock collision fix.

**Payback trigger:** The first project where concurrent merges are observed or
expected to modify the same repo-relative path, or the first integration result found
wrong because of a path the merge left alone. At that point, run integration
tests in isolated worktrees or deliberately serialize the full sync/test/restore
window.

## Provider activation evidence paths duplicate setup-writer knowledge

**What:** `hasRepoContractActivationEvidence` restates five repo-relative
activation artifact paths independently of the code paths that write those
artifacts. A writer-path change can therefore silently weaken legacy ownership
attribution.

**Why deferred:** The artifacts do not share one writer boundary. In particular,
Cursor's hook artifact is not produced by the embedded-writer layer, so extracting
one authoritative path table is not a local mechanical change.

**Payback trigger:** The next time a provider activation artifact path or its
writer changes, centralize the affected path metadata and consume it from both
the writer and legacy activation-evidence detection.

## Retired task artifact refs are non-blocking during merge validation

**What:** `ValidateArtifactRefs` and task invariant artifact-ref checks ignore refs on `SUPERSEDED` and `ABANDONED` tasks. This prevents stale superseded/WIP artifacts from blocking unrelated merges, but it also means retired task artifact loss is not enforced by global validation.

**Why deferred:** The correct lifecycle fix is to require superseded replacements to be self-contained or artifact-backed, and to retire stale refs explicitly when they are no longer protected. The current change is a narrow unblock for cross-task contamination while candidate-scoped validation and supersede invariants are still being implemented.

**Payback trigger:** When the supersede invariant and candidate/lifecycle-scoped artifact validation are implemented, remove the retired-task skip and enforce either artifact presence or explicit ref retirement at supersede time.

## ParentTask (singular) field deprecation

**What:** `models.Task.ParentTask *string` coexists with `ParentTasks []string`. `EffectiveParentTasks()` bridges both, and `buildChildTask` writes only `ParentTasks`. But `ParentTask` remains in the struct and is populated by existing YAML state files.

**Why deferred:** Removing it requires migrating all active state files (in-flight sprints across user projects). No correctness risk while `EffectiveParentTasks()` handles both.

**Payback trigger:** When no active state files use `parent_task` (singular) — check with `grep -r "parent_task:" ~/.liza/state.yaml` across deployments. At that point, remove the field from the struct and drop the fallback branch in `EffectiveParentTasks()`.

## Worktree path guard: unverified payload shapes (MultiEdit, NotebookEdit)

**What:** `internal/embedded/hooks/worktree-path-guard.sh` extracts `file_path` from the PreToolUse payload to catch `.worktrees/<id>/<id>/` duplication. For Read/Write/Edit the field name is documented. For MultiEdit and NotebookEdit it is not — as of 2026-04-17, neither tool has its PreToolUse hook schema in the public Claude Code docs.

**Current state:**
- MultiEdit: matcher IS registered in `claude-settings.json`. Best-effort coverage — if MultiEdit sends `file_path`, the hook catches the bug; if not, it silently no-ops (no false deny because the extraction returns empty). Do NOT treat as confirmed protection.
- NotebookEdit: matcher NOT registered. Less common use, and promoting MultiEdit was the lower-risk experiment.

**Why deferred:** shipping claims of coverage we haven't verified would mislead future maintainers. The asymmetry (MultiEdit registered, NotebookEdit not) is intentional — MultiEdit is a higher-probability vector for the target bug given its Edit-like semantics.

**Payback trigger:** Next time MultiEdit or NotebookEdit is invoked during an agent session, capture the raw PreToolUse payload via a temporary debug hook (e.g., `cat >> /tmp/payloads.jsonl`). Promote MultiEdit to VERIFIED or teach the script the real field name; add NotebookEdit matcher once its shape is confirmed.

## Deferred greenfield reproduction for precommit-bootstrap

**What:** The greenfield reproduction procedure defined in `specs/goals/20260417-precommit-bootstrap.md` §Greenfield Reproduction Procedure is deferred. That procedure seeds two synthetic greenfield projects under a scratch `REPRO_ROOT`, runs `liza init` on each, starts two parallel supervisors against currently-unfixed prompts, waits for both cycles to reach a terminal state (up to 5 iterations per project), captures per-cycle artifacts (`state-snapshots/`, `agent-outputs/`, `supervisor.stdout.log`, `worktree-git-logs/`, `prompts/`, `precommit-config-presence.txt`) via `scripts/repro/precommit-bootstrap-greenfield.sh`, sanitizes user-home prefixes and scrubs credential-shaped files, and commits the sanitized tree under `specs/goals/precommit-bootstrap-repro-artifacts/<YYYY-MM-DD>/`. In place of executing that procedure, the four hypothesized failure modes from §Evidence were accepted on inspection and recorded in §Observed Failure Modes with the evidence pointer `hypothesis inspection only (no empirical run)`.

**Why deferred:** The reproduction is operator-scale wall-clock work — two full supervisor cycles running end-to-end against an intentionally broken baseline, each potentially iterating up to five times, plus capture and sanitization — and the current sprint is prioritizing landing the remediation stack (Q2 dedup, Q3 architect-prompt bootstrap entry, `internal/precommit/` context helpers, ADR-0036 amend) over producing baseline evidence of a failure mode the design already remediates. The four hypothesized modes are mechanically motivated by the combination of `.pre-commit-config.yaml` being absent in a greenfield `liza init` tree and `commit_workflow.tmpl:3` unconditionally instructing coders to run pre-commit on every commit — each mode is a direct consequence of that composition rather than a speculative behavior, so accepting them on inspection is sufficient to justify the scoped design without blocking the sprint on wall-clock reproduction work.

**Payback trigger:** Any production bootstrap failure whose observed mode does not match one of the four hypothesized modes enumerated in specs/goals/20260417-precommit-bootstrap.md §Evidence.

## Provider readiness preflight before agent registration

**What:** `liza agent` registers and heartbeats the supervisor before proving that the selected provider can create a usable session. Provider-scoped crash classification now catches Codex `~/.codex/sessions` access failures after the first failed execution and writes `.liza/provider-unavailable-<provider>`, but the first agent on a broken provider can still register, claim work, and crash once before the signal exists.

**Why deferred:** A correct preflight needs provider-specific readiness semantics that do not consume quota, create durable sessions unnecessarily, or depend on stack-specific project commands. The current fix bounds the production failure from an unbounded restart loop to one classified crash per provider failure, while preserving stack-agnostic runtime behavior.

**Payback trigger:** Add a provider capability/preflight layer when a second provider-startup failure class is observed, or when Codex exposes a stable non-mutating readiness command for session-store accessibility.

## No detection of auto-mode-incapable Claude models

**What:** MAS agents are launched with `--permission-mode auto` (claude entry in `provider-catalog.yaml`, mirrored in `internal/providers/embedded.go`). Auto mode has documented model and organization requirements — see [permission modes](https://code.claude.com/docs/en/permission-modes) for the current list, which names Haiku, Sonnet 4.5, Opus 4.5, and claude-3 models as unsupported on every provider. Liza does not check whether the configured model meets them.

Observed behavior when the model is unsupported (`claude -p --permission-mode auto --model claude-haiku-4-5-20251001`, 2026-08-09): no startup error; the run proceeded, refused its `Write` tool call with a request for permission, wrote no file, and exited 2. The identical invocation with `--permission-mode acceptEdits` created the file. Not established here: whether every unsupported model behaves this way, or whether any warning reaches stderr. An organization-level `permissions.disableAutoMode` is a separate and louder case — documented to reject `--permission-mode auto` at startup — so it is not part of this gap.

**Why deferred:** Detecting it means parsing `--model` out of args and profiles and maintaining Anthropic's list of auto-capable models inside Liza — a vendor-owned list that drifts silently and would be wrong in exactly the cases that matter. Liza also does not set the model by default, so in the common configuration there is nothing to inspect. The constraint is documented in `support-docs/CONFIGURATION.md` instead.

**Payback trigger:** First report of a MAS agent that runs but produces no edits. If Claude Code gains a queryable capability check (something like `claude auto-mode config` reporting gate status for the resolved model), use that rather than a hardcoded list.

## Replan retarget skips terminal producers with unconsumed output

**What:** `replan.go`'s retarget loop rewrites downstream `DependsOn` from the
replanned task to its replacement, but skips tasks where
`Status.IsTerminal()`. `MERGED` is terminal *and* is the status children are
generated from (`proceed.go` accepts it as a source, and
`IsUnconsumedPlanningOutput` in `advance_sprint.go` describes the shape). So a
`MERGED` producer with unconsumed `output[]` keeps pointing at the replanned
upstream. At generation, `computeInheritedDeps` hits the `replanned` guard,
skips that upstream, and the producer's children inherit no phase-gate barrier
from the replacement at all.

**Why deferred:** The fix changes dependency generation for runs that use no
selective inputs, so it is not W6's to make. It needs its own review and its
own regression evidence rather than riding on ADR-0137.

**Findability:** `replan.go` already detects this exact condition and
downgrades it to a human warning — "task %s is %s and depends on replanned
task %s — consider replanning %s too". Treat that warning as the
known-incomplete half of the retarget, not as the mitigation it currently is.
`IsUnconsumedPlanningOutput` (`advance_sprint.go`) is the predicate the fix
needs and already exists.

**Scope note:** ADR-0137's degradation pass makes the *persisted selection*
honest in this case — it retires to whole-phase inheritance and records the
retirement — but it cannot recover the barrier, because a replanned task has
no children by design. The lost barrier is this entry, not that one.

**Payback trigger:** The next observed instance of a phase-gate barrier lost
after a replan, or any change touching `replan.go`'s retarget loop —
whichever comes first. This path currently relies on a human reading a
warning, so it should not wait for a third trigger.

## Prompt benchmark cannot detect fixture drift against a live run

**What:** `internal/prompts/promptbench` measures a synthetic fixture
calibrated once from a real run (`testdata/run-calibration.json`). The plan
that chose a synthetic fixture over vendoring real prompts named drift as its
known limitation and a `-state <path>` mode — render a live `state.yaml` and
report the same per-row table — as the drift detector. The flag exists and
skips; the renderer behind it is not built.

**Why deferred:** Rendering real state needs the full prompt-build path
(carrier resolution against a git repository, role resolution, task graph),
which is a separate piece of work from the measurement pass. Building it under
the same change would have widened a benchmark commit into an agent-package
integration.

**Payback trigger:** Before the next regeneration of `testdata/baseline.json`
for any reason other than an intended payload change, or before the next
multi-agent run at a scale comparable to the calibration run — whichever comes
first. Without it, a fixture that has drifted from real prompt shape will keep
reporting reductions that real runs do not see.

## Blocked-assessment byte aggregate

**What:** Issue #157 returns `suppressed_entry_bytes` for each content-equivalent
`assess-blocked` call, but persists no byte total. The sprint outcome matrix
counts appends and suppressed entries only; per-call byte sizes cannot be
reconstructed from that count alone.

**Why deferred:** The fixed metrics schema has no byte accumulator. Extending
it requires compatible reads, sprint attribution and atomic counter updates;
recording suppression in task history would defeat the no-change invariant.

**Payback trigger:** Before a report or acceptance criterion requires a durable
per-sprint total of assessment bytes avoided, extend the metrics schema and
prove restart/concurrency correctness without adding task history or receipts.
Preserve observation-window and unavailable-data semantics. See the
[protocol](specs/protocols/blocked-assessment-idempotency.md#observability-and-limits)
and [ADR-0141](specs/architecture/ADR/0141-blocked-assessment-idempotency.md).

## Payload-schema path-helper allowlist

**What:** Task-ID syntax and `spec_ref` / `plan_ref` worktree-prefix normalization remain outside schema validation because `internal/paths` is not directly importable.

**Why deferred:** V1 obeys the reviewed direct-import boundary; neither an allowlist expansion nor a pure-helper split is owned by this change. Mutation retains the checks.

**Payback trigger:** A schema needs task-ID syntax or ref normalization. Decide a pure `internal/paths` split or an explicit allowlist revision before extending schema scope.

**Related:** [Allowlist-narrowing debt](specs/protocols/payload-validation.md#allowlist-narrowing-debt), [ADR-0142](specs/architecture/ADR/0142-payload-preflight-validation.md).

## Usage-record retention

**What:** Durable provider records in the runtime directory's `usage/` have no pruning or retention policy; day and size rotation do not bound aggregate storage.

**Why deferred:** Records deliberately survive sprint rollover to preserve the token dimension of sprint history. The usage-attribution change establishes capture and reporting, leaving retention unsettled.

**Payback trigger:** The usage directory growing past the documented per-file cap in aggregate, or a general pruning policy landing for task history. Either requires a retention decision for this store.

**Related:** [Usage retention](specs/protocols/usage-attribution.md#retention), [ADR-0144](specs/architecture/ADR/0144-usage-attribution-by-outcome.md).

## RCA assign restore conflicts with session preflight (F1)

**What:** The runtime defect is fixed by
[ADR-0170](specs/architecture/ADR/0170-continuation-is-the-default-unblock.md):
an `assign`-mode disposition now restores unassigned as a continuation, so a task
with `validation_prerequisites` (which still refuses `--assign-to`) is claimed by
its supervisor after a fresh target-session preflight, without consuming an
iteration. Before, it had no restore form at all. What remains is proof.

**Outstanding proof:** AC-161-6 and AC-161-8 end-to-end recovery proof: for
prerequisite-bearing coding and planning tasks, a successful fresh check, the
supervisor's claim with unchanged product iteration and retained RCA audit, and
no execution ownership after a failed or stale check. `internal/ops` covers the
unassigned restore of a prerequisite-bearing `lifecycle_repair` task only. The
[slice finding](specs/plans/20260918-fix-gh-issues/20260921-integration-slice-cpm-1-cp-6.md#f1--non-product-recovery-strands-prerequisite-bearing-tasks)
records the original reproduction.

**Payback trigger:** The next run that restores a prerequisite-bearing task
after a `capability_reroute` or `lifecycle_repair` disposition, or an
integration test of that path.

## Invocation telemetry conflicts with payload-validation boundaries (F4)

**What:** Invocation-time sprint telemetry takes the exclusive state lock before
structural validation on mutation paths. Project-local preflight computes its
verdict first, but still reads and locks state for telemetry before rendering.
The complete command therefore conflicts with its no-state contract; this is
not a claim that the pure schema validator reads state.

**Contested obligations:** The
[payload-validation boundary](specs/protocols/payload-validation.md#validation-boundary-normative)
still requires both:

> Mutation validation MUST occur before `db.For(...)` acquires the state lock.

> Schema validators MUST take no live state and perform no state, lock or Git operations.

Its [preflight contract](specs/protocols/payload-validation.md#preflight-command)
also retains this row:

| Aspect | Contract |
|---|---|
| State access | None: no `state.yaml` read, state lock, history append, Git operation or lifecycle receipt. Validation works outside an initialized project. |

The outer-observation allowance does not settle whether invocation telemetry
is exempt from that row or the mutation ordering requirement. These obligations
remain visible and contested; this entry grants no exemption.

**Inspected evidence:** The following source locations were verified at worktree
base `952c1cb45b6a6de0fede91a68a134110a88028a6`; the report's line numbers still
match current source:

| Source | Observed ordering |
|---|---|
| [internal/ops/lifecycle_invocation.go:32-40](internal/ops/lifecycle_invocation.go#L32-L40) | `NewLifecycleInvocation` calls `db.For(...).Read()` at line 34 to capture sprint identity before returning. |
| [internal/db/blackboard.go:121-134](internal/db/blackboard.go#L121-L134), [internal/filelock/filelock.go:150-153](internal/filelock/filelock.go#L150-L153) | The read takes the exclusive state lock before reading the state file. |
| [internal/ops/mark_blocked.go:90,154](internal/ops/mark_blocked.go#L90-L154) | Invocation construction (line 90, `markBlockedWithOptionalAuthority`) precedes structural validation (line 154, `markBlockedCall.normalizeInput`), despite the adjacent no-state-path comment. |
| [internal/ops/submission_lifecycle.go:38](internal/ops/submission_lifecycle.go#L38), [internal/ops/submit_review.go:90-94](internal/ops/submit_review.go#L90-L94) | Submission constructs the observation before reaching the structural validator at line 93. |
| [internal/ops/set_task_output.go:64,132-135](internal/ops/set_task_output.go#L64-L135) | The report's additional output-path observation holds: invocation construction precedes manifest validation at line 135. |
| [internal/ops/handoff.go:50,67-69](internal/ops/handoff.go#L50-L69) | The report's additional handoff observation holds: invocation construction precedes structural validation at line 69. |
| [cmd/liza/cmd_validate_payload.go:73-76,91-101](cmd/liza/cmd_validate_payload.go#L73-L101) | Preflight computes the verdict, then synchronously constructs an invocation for telemetry before rendering. Outside a project, the telemetry helper returns without that read. |

Thus a malformed mutation can wait for the state lock before its structural
verdict; preflight can wait after validation but before returning the result.
This is an ordering/contract contradiction, not an allegation of state
corruption or unauthorized writes. No new lock-held runtime probe is claimed.

**Why deferred:** The operator note for `integration-global-2` at
`2026-09-21T03:22:42.896045101Z` authorized recording F4 in this debt entry and
the payload protocol only, not runtime repair or a master-contract amendment.
The preserved evidence is commit `72a9b099d57f8a34bf6214abca66e1d00b3f78d5`,
path `specs/plans/20260918-fix-gh-issues/20260921-integration-global-2.md`,
sections “Blocking source conflict: cp-3 F4 remains unresolved” and “Separately
retained RCA limitation”. It is preserved analysis, not an immutable verdict.

**Decision owner:** The master
[Shared Contracts source owner](specs/plans/20260918-fix-gh-issues/20260918T153055Z-cpm-1-master-plan.md#shared-contracts-owned-by-output-0),
routed through the orchestrator, must decide the boundary and sprint-attribution
semantics and assign authorized shared-boundary repair ownership.

**Candidates, neither adopted:**

1. Explicitly exempt invocation telemetry from the no-state/pre-lock rules.
   This requires an authoritative change to the master/protocol commitments,
   including the preflight State access None row; preserving invocation-time
   attribution does not itself authorize that exception or its blocking read.
2. Move telemetry after validation consistently across `mark-blocked`, submission
   and preflight, also reconciling the output and handoff paths above. Preflight
   already observes after validation: moving mutation calls alone leaves its
   complete CLI state access and pre-render lock wait unresolved. The owner must
   decide whether and how telemetry can coexist with a completely state-free
   preflight. Moving sprint capture later can change attribution across rollover;
   dropping capture loses promised counter observations. Neither trade-off is
   authorized here. The existing
   [counter contract](specs/protocols/lifecycle-results.md#coverage-and-observation-counters)
   attributes late completion to the sprint captured by the invocation.

**Payback trigger:** An authoritative boundary/sprint-attribution decision by
that source owner, followed by authorized repair and contract reconciliation.
Lock-held malformed-payload regression evidence must demonstrate the chosen
response/telemetry behavior at the affected boundaries and preserve the chosen
sprint attribution before this debt can close. A fresh source-bound global
integration review is then required for aggregate acceptance.

**Independent limitation and outstanding proof:** The
[cp-6 F1 debt](#rca-assign-restore-conflicts-with-session-preflight-f1) is
independent; ADR-0170 fixed its runtime defect, and its AC-161-6 and AC-161-8
recovery proof remains outstanding, as the preserved report also records.
Documentation and supersession resolve no runtime defect of F4 and supply no
immutable clean global integration acceptance.

## Supervisor state-read lock exhaustion is still fatal

**What:** D69 gave five supervisor state reads a 60s patient lock wait
(`db.(*Blackboard).ReadContextPatient`):

- the prompt read (`internal/agent/supervisor.go`)
- the provider-start authority read (`internal/agent/systemctl.go`)
- the review-watchdog start read (`internal/agent/review_execution.go`)
- the launch validation-preflight read (`ops.PrepareValidationPreflightContext`)
- agent-ID auto-assignment (`internal/agent/registration.go`)

Once that wait elapses, the lock timeout still exits the supervisor. Supervisor-path
writes still exit after the ordinary 10s wait, including the validation-readiness
write in `prepareValidationPreflight`. A supervisor that dies after a claim can
orphan it until lease expiry (operator note D75). The mitigation's effect on the
death rate was not measured. Agent-ID auto-assignment waits without cancellation,
because its signature carries no context.

**Why deferred:** Making these failures non-fatal needs loop-level recovery in
`RunSupervisor` for a partially executed turn: a claimed task, a built prompt, or a
started preflight. Those semantics have not been designed. Removing the saturation
itself is D69 Steps 2–3: snapshot reads for the TUI and read-only CLI commands,
per-entity validation under the lock, and archiving terminal tasks.

**Payback trigger:** Either of these:

- any supervisor exit whose final error is `lock error (timeout)`;
- D69 Steps 2–3 land and such exits still recur.

## `no_follow_up` runtime policy read outside the mutation lock

**What:** `loadResolverWithRuntimePolicy` (`internal/ops/pipeline_ops.go`) reads
`Config.NoFollowUp` in its own locked read, which `resolverOptionsFromState`
releases before the resolver is used.

- `Proceed` rejects a disabled pipeline transition with that resolver
  (`resolveTransitionDefFrom`).
- `ExecuteAvailableTransitionsReport` selects child-creating transitions with it
  inside `Modify`.

Neither rechecks `NoFollowUp` in the locked `Modify` callback, so a concurrent
policy change can be missed. On any read error, including a lock timeout,
`resolverOptionsFromState` returns no options. The permissive resolver is then
used silently, so `no_follow_up` is ignored for that call.

**Why deferred:** D69 Step 2 converts only observation-only reads to lock-free
snapshots. This read feeds a mutation without being checked again under the lock,
so it stays locked. Fixing it means revalidating the runtime policy inside the
mutation and failing closed on a read error. That is a separate policy change.

**Payback trigger:** Either of these:

- a `no_follow_up` run executes a pipeline transition;
- the next change to how `proceed` loads its resolver.

## Blocked-alert once-ledger grows without pruning

**What:** `alerts.Write` records one key per blocked episode and message in
`alerts.log.once` beside `alerts.log` (D66), and reads the whole ledger under its
lock before every BLOCKED write. Nothing prunes keys of episodes that ended.

**Why deferred:** Growth is bounded by blocked episodes: the 2026-09-23/24 omni
run logged 112 BLOCKED lines, 27 of them same-episode duplicates, so at most 85
keys in two days. alerts.log itself is never pruned either. Pruning needs a rule for when an episode can no longer be
written again, which the ledger cannot tell from its keys alone.

**Payback trigger:** Either of these:

- the ledger exceeds 1 MB;
- BLOCKED writes show up in watch tick latency.

## Creation acceptance check reports inner read failures as invalid input

**What:** `add-task` and `replace-task` run claim's `loadAcceptanceInput` on the
candidate (D52). A Git read failure inside it (`cannot inspect integration
source`, a blob read error, or a parent check that folds an error into "not
allocated") comes back as the same `AcceptanceEvidenceError` as a content fault,
so creation refuses it as `INVALID_INPUT`/`correct_input` instead of
`RETRYABLE`. Only an unresolvable integration commit is classified as retryable.

**Why deferred:** separating them needs an origin class on
`AcceptanceEvidenceError`, which the D63 change adds to the same type and the
same call sites. The refusal is stateless and its reason names the read that
failed, so a spurious one costs the orchestrator one retry.

**Payback trigger:** Either of these:

- D63's fault class on `AcceptanceEvidenceError` merges (map its I/O class to `RETRYABLE` at creation);
- an orchestrator edits a valid task after a creation refusal caused by a read failure.

## Failed-retirement markers outlive a process that never claims again

**What:** A claim or submission that fails after reserving retires its own
lifecycle preparation on the patient state-lock wait; when even that write
fails, only an in-process doer or reviewer claim queues it for its next claim in
the project (D60). The marker still blocks every claim of the task when the
process exits first, when it makes no further claim (for example, it goes on to
work another task for its whole lease), or when the failed invocation was
`submit-for-review`, which runs in a short-lived CLI process and queues
nothing. A restart (new generation) or inspected recovery clears it, as before.

**Why deferred:** a durable pending-retirement record would need the same
contended state lock that failed, and letting a same-generation retry adopt
the marker cannot tell a returned invocation from an abandoned CLI subprocess,
which the lifecycle contract keeps fenced.

**Payback trigger:** any `unresolved preparation remains` stall after this fix
whose preparing invocation had returned, found in supervisor logs as
`failed to retire lifecycle preparation` with no later retirement.

## Critical-path pressure is review-only

**What:** D51 made superfluous dependencies a reviewable defect at every
planning level (ADR-0150 amendment), but two mechanisms stay as they were:

- **Whole-phase inheritance by default.** An output that omits `inherit_inputs`
  still waits for every child of every upstream phase (ADR-0048,
  `models.InheritModeAll`), so one upper-level ordering edge becomes a coding
  barrier unless a planner opts out and a reviewer notices.
- **No critical-path visibility.** No role is shown the dependency chain length
  it creates; planners and reviewers judge each edge alone.

**Why deferred:** changing the inheritance default alters every generated child's
dependencies (ADR-0048 phase-gate contract, replan and narrowing paths) and
would not have caught the implementation-bound client edges that dominated the
incident, which named their consumed artifact. Measuring the chain needs a
graph view in planning context that does not exist yet.

**Payback trigger:** a run after this change where a generated child carries an
inherited edge it does not consume, or where idle agents with zero claimable
tasks recur behind a dependency chain (lean W-1 falsifier).

## Plan-declared replacement leaves three gaps (ADR-0161)

**What:** (1) A task named in `supersedes` by a passed plan that has not yet
transitioned stays claimable until the next transition pass; a coder can start
it minutes before it is retired. (2) A replacement stated only in prose
(no `supersedes`) is still invisible: the original and its duplicate stay live
and `validate` reports nothing. (3) When generation refuses a plan the
classifier passed (pre-existing unrelated corruption, a planner-authored cycle
between outputs, a Kind-dedup skip), the automatic pass only logs a warning:
the plan stays passed, ungenerated and without an orchestrator wake.

**Why deferred:** (1) needs claim eligibility to consult every passed plan's
outputs on each claim, a claim-path cost for a window that had no observed
incident. (2) has no reliable detector: the prose is inconsistent and the tasks
share no structured scope key, so a heuristic would be noisy. (3) needs a
durable refusal record the classifier reads, with a release path once the
cause is repaired; the known causes are rare once inherited dependencies
exclude retired originals.

**Payback trigger:** (1) a claim of a task later retired by the same pass's
plan; (2) any duplicate-work incident on a corrective plan whose outputs omit
`supersedes`; (3) a `Pipeline transition failed` warning naming `plan
replacement` or `supersedes` for a plan classified `passed`.

## Blocked-recovery cap can be bypassed without lineage (ADR-0171)

**What:** The cap counts recoveries only through `superseded_by`/`supersedes`.
An agent that cancels or no-replacement-supersedes a capped task and adds an
unlinked successor (`cancel-task` + `add-tasks`) starts a fresh lineage, and
neither the cap nor `blocked_replacement_chain` sees it. Separately, a plan
output authored before `changed` existed is refused at generation when its
original is now `BLOCKED`, and an automatic pass only logs that refusal: see
gap (3) of the ADR-0161 entry above.

**Why deferred:** Detecting an unlinked successor shares gap (2) above: tasks
share no structured scope key, so a heuristic would be noisy. The lineage
policy already forbids prose-only and unlinked replacement.

**Payback trigger:** A run where a capped task is cancelled or superseded
without replacements and new work for the same scope follows, or a
`blocked_replacement_chain` halt whose lineage omits a predecessor the evidence
shows existed.

## Stranded executing claims without `base_commit` stay manual (D75)

**What:** `models.StrandedDoerClaimReason` requires `worktree` and
`base_commit`, because the takeover continues the preserved branch. An
executing claim without them, such as an integration-fix claim, stays assigned
to its dead holder and needs `recover-task`.

**Why deferred:** Taking such a claim over needs a different continuation per
claim kind (integration-fix recreates from the failed merge), not a preserved
branch. No incident has involved one.

**Payback trigger:** An operator journal records a stranded executing claim
without `base_commit`.

## Unattributable merge effect stays fenced without a recovery command (D106)

**What:** When a `wt-merge` preparation remains and the integration ref reaches
the approved commit with no attributable mutation receipt, the merge owner
refuses: the effect is neither proven nor proven absent. The owner's bounded
retries end in `pending_merge_stalled`, and no command settles the case after
inspection.

**Why deferred:** The case needs a way for Git to carry the approved commit
without this task's receipt, such as a manual merge or a lost receipt write.
Neither has been observed. An inspected-settlement command needs its own
authority and evidence design.

**Payback trigger:** One occurrence of the "without an attributable receipt"
refusal, or a second fenced-merge incident of any case.

## `approvedMergeOwner` keeps an inline registration-liveness copy

**What:** `internal/agent/claiming.go` `approvedMergeOwner` repeats the lease /
heartbeat-window rule that `models.AgentRegistrationLive` now owns for pool
repair, status, watch and stranded-claim takeover.

**Why deferred:** It is out of scope for the D75/D106 fixes and its behavior
is identical today. Changing merge ownership selection belongs in its own
change.

**Payback trigger:** The next change to either liveness rule.

## Failed WIP adoption can leave a staged index or a residual WIP commit (D59)

**What:** When claim-time adoption of a preserved worktree's uncommitted work
fails after `git add -A` (the commit fails), the task is blocked with the work
staged. When the worktree is still dirty after the WIP commit (a writer still
active), the task is blocked with that commit kept on the task branch. Nothing
is deleted, but the repair starts from a state different from the one the
previous owner left.

**Why deferred:** Restoring the exact pre-adoption index and HEAD needs a
restoration transaction, which is more machinery than either rare failure
justifies. Both states are recoverable: after `unblock-task`, the next claim
adopts again (staging is idempotent), or a human commits.

**Payback trigger:** A claim blocked with "adopting it failed" or "still dirty
after adopting".
## File-lock admission waits can exceed the production timeout on loaded Windows hosts

**What:** `filelock.DefaultLockTimeout` (10s) bounds how long `WithLock` waits
for admission. Under synthetic ten-way contention on the 2-vCPU Windows CI
runner, seven of ten contenders exhausted that window while each hold wrote
owner metadata through four file operations (DEV-783). The concurrency test
was decoupled from the production default — it now uses a 2-minute hang guard —
but the production value itself is unvalidated for queued contenders on a
loaded Windows host.

**Why deferred:** The only evidence is one CI observation under synthetic
contention; no Windows user has reported a lock timeout. Changing the default
or making it platform-aware affects every caller on every platform, so it
waits for a real-world signal rather than tuning to a CI runner.

**Payback trigger:** A lock-timeout report from a Windows user, or repeated
Windows CI observations of admission waits approaching `DefaultLockTimeout`.
At that point raise the default, make it configurable, or reduce per-hold
metadata writes; remove this entry once the default is validated under load
on Windows.

## Runtime input provisioning: Should set

**What:** [ADR-0169](specs/architecture/ADR/0169-runtime-input-provisioning.md)
ships the recorded-instance path only. Deferred:

- **Provisioner and approvals.** Recipes are descriptions; the operator produces
  every instance by hand. No recipe execution, first-run approval or new-scope
  approval.
- **Source-bound invalidation.** No `binding: source_commit`: an instance is
  not invalidated when the code that produced or consumes it changes. The key
  is refused at admission rather than accepted and ignored.
- **Churn budget.** No `runtime_input_churn` signal for a task that spends
  fixtures repeatedly.
- **Minted tokens (JWT).** Credentials are static envelope values.
- **Key rotation and identity reset.** A lost operator key fails closed while
  the ledger holds instances; the only recovery is restoring the key from
  backup. A new key cannot recognize spent materializations, so rotation needs
  a design that carries spent identity across key versions.
- **Ledger growth.** `state.runtime_inputs` instances are permanent and never
  archived.

**Why deferred:** The recorded-instance path removes the harms observed (manual
fixture regeneration outside the pipeline, reviewers spending fixtures,
credentials in agent env files) and stands alone. The rest needs its own
review, and rotation needs a safe design.

**Payback trigger:** Provisioner and approvals: the first project needing
unattended re-provisioning. Source binding: the first stale fixture accepted
after its source changed. Churn: a task spending more than a handful of fixtures
without reaching review. Rotation: the first key loss or a required rotation.
Ledger growth: `state.runtime_inputs` noticeably slowing state reads, or more
than a few thousand instances.

## Submit validation still runs inside the doer session

**What:** ADR-0176 fences canonical execution on claim loss, and lets the
execution timeout and progress watchdog wait for an in-flight submit, bounded.
Four gaps remain:

- **Session-charged validation.** Validation still runs in the agent's tool
  call. It holds the coder slot, and is lost when the provider is stopped for
  quota (I-170, I-177), since the deferral covers only the execution timeout.
- **Submit-parent SIGKILL.** If the `submit-for-review` process itself is
  killed, its canonical command group is not stopped: `cmd.Cancel` never runs.
- **Ownership lock across execution.** `submission_lifecycle.go` runs
  `complete()`, canonical execution included, under the task's ownership lock.
  `release-claim`, cancel, supersede, recover and unblock on that task wait up
  to the batch timeout. The fence reacts only to direct state ownership changes.
- **Evidence reuse.** Re-validating an unchanged candidate is not avoided.
  Keying receipts by commit SHA and command digest rarely matches, because
  submit rebases onto a moving integration branch.

**Why deferred:** The structural fix is asynchronous, task-owned validation:
submit records the candidate, and the engine validates and routes failures back
like a rejection. That needs a task status, a runner and failure routing. D-38
needed the bounded fix now.

**Payback trigger:** Async validation: an in-flight submit lost to a quota
stop, or coder slots measurably idle on validation. SIGKILL: an orphaned
canonical command whose submit parent is dead. Lock scope: an operator release
or cancel timing out on a task in canonical execution. Reuse: a resubmission of
an unchanged candidate repeating a batch longer than ten minutes.

## Deferred-validation batches do not run on Windows

**What:** The deferred-validation runner refuses to run on Windows (ADR-0204).
It cannot establish that a command's descendants ended: once the root exited,
its PID may be reused, so killing or probing a tree by it could hit an
unrelated process, and the OS lock does not pass to child processes there.
Triggers start nothing on Windows. Missing coverage for effective deferrals or
required final suites blocks as `deferred_validation_platform_unavailable`.
The supported-host route uses the same project's ledger and integration ref
while the Windows writers are quiescent. Retirement only affects task
deferrals and does not discharge a configured final suite.

**Why deferred:** Owning a batch step's whole process tree on Windows needs a
Job Object per step plus a fence that survives the runner. That is platform
code for a platform no deferred-validation run has used yet.

**Payback trigger:** a repaired Windows goal needs final-suite execution, or a
Windows goal needs a deferred command. Prove native descendant fencing and
runner recovery before removing the supported-host dependency.

## Worktree setup cannot stop a Windows descendant that outlives its shell

**What:** On timeout or failure, claim-time `post_worktree_cmd` kills its
process group and waits for it to empty on Unix (ADR-0117 D-34 amendment).
On Windows it can kill the tree only while the shell runs: once the root
exited, its PID may be reused, so killing a tree by it could hit an
unrelated process. A descendant that outlives its shell there survives the
bound and can keep writing the worktree after the setup lock is released.

**Why deferred:** Owning the tree after its root exits needs a Job Object per
attempt, the same platform work the deferred-validation entry above defers;
no Windows host has run claim-time setup in a recorded run.

**Payback trigger:** Windows becomes a supported agent host for claim-time
setup, or a Windows setup is observed leaving a process behind.

## Deferred-validation batch does not load tool env files

**What:** The deferred-validation batch runs commands in its own worktree,
outside any agent session. It provisions root env files (when
`copy_worktree_env_files` is set) and runs `post_worktree_cmd`, but it does not
load the agent tool's `env_files` or session environment. A deferred command
that passes at admission because a tool env file supplied a variable can fail
in the batch and appear as a regression (ADR-0204).

**Why deferred:** Tool env files are resolved per agent CLI and per session;
the batch has no session to resolve them against. Choosing one tool's files
would make the batch environment depend on which CLI ran last.

**Payback trigger:** a batch failure is traced to a variable that only a tool
env file provides, or a project declares env needs for deferred commands.

## Duplicate acceptance submit fixtures

**What:** `testhelpers.SetupAcceptanceSubmitScenario` overlaps the unexported
`ops` fixtures `setupSuccessfulSubmitScenario`, `setupAcceptanceScenario` and
`completeAcceptanceScenario`, which `internal/agent` tests cannot reach.

**Why deferred:** Migrating the existing `ops` callers is a refactor separate
from the D-38 fix.

**Payback trigger:** The next change that touches any of these fixtures.

## Claude Bash output capture

**What:** Claude Bash output has no engine externalization, sanitization,
deduplication, or capture telemetry in any permission mode. Native
Read/Grep/Glob/MCP coverage is unchanged.

**Why deferred:** A pre-tool wrapper changes native permission matching,
including deny rules under `bypassPermissions`. The maintainer accepted the
degradation for D-37(c) on 2026-10-05 to preserve original-command authority
without upgrading launch modes.
See [ADR-0178](specs/architecture/ADR/0178-claude-capture-preserves-permissions.md).

**Payback trigger:** Claude exposes a supported execution-output boundary that
keeps original-command permissions intact and covers failed/background output;
enable it only after installed-client permission-parity and lifecycle tests pass.

## Role mandatory-document read enforcement

**What:** Role `mandatory-docs` now supply explicit startup reading instructions
and resolved paths, but actual reads are not mechanically enforced. Reviewers
read the doer's worktree version of a document, including its own edits, as with
existing task spec references.

**Why deferred:** A consistent gate needs trusted per-session transport of the
resolved role list and root, full-read tracking in the separate Bash and pi
hooks, and a policy for providers without those hook surfaces. A provider-specific
gate would leave the same requirement unenforced elsewhere. The instruction fix
addresses issue #170's omission and placement without claiming guaranteed reads.

**Payback trigger:** Any observed skipped configured document after this fix, or
introduction of a common provider-independent initialization/read gate. At that
point design the list transport, read-event coverage and reviewed-document trust
boundary together.

## Session commands are contained by procfs evidence

**What:** When a headless provider ends, the engine stops the commands its
session left in the project (ADR-0262, issue #226). These remain:

- No memory limit applies while a session runs: one command can still exhaust
  the host.
- On macOS and Windows nothing is stopped after a normal exit.
- On ACPX, commands under a live queue owner are spared, and no later sweep is
  guaranteed.
- A command that lost both the session's environment and its parent, or whose
  supervisor was killed with SIGKILL, is only reported, and only once its
  worktree is removed.
- That report stops if a worktree is created again under the same task ID while
  the process still runs.
- A shell that starts an engine command between the second scan and the signal
  is killed with it.

**Why deferred:** A memory limit needs a project-specific value and a cgroup,
which containers often cannot delegate. The other gaps need a wrapper process
around every provider launch.

**Payback trigger:** a host exhausted by a command of a live session: add the
limit. A `PROCESS IN REMOVED WORKTREE` alert traced to an agent's command, or an
orphan reported on macOS, Windows or ACPX: add the wrapper (ADR-0262,
alternatives).

## Local admission is agent compliance

**What:** `admit -- <command>` puts a local run of a limited command in the
admission-limit pool (ADR-0209 amendment, D-191), and task prompts name the
match substrings, but nothing stops an agent from running the raw command
unslotted. A descendant that leaves the process group (`setsid`) also
outlives the slot it inherited.

**Why deferred:** a mechanical gate is a PreToolUse guard denying unwrapped
matching shell commands, with per-provider hook configs (Claude, Codex,
Copilot) and deny formats, a Go `hook-*` subcommand reading the classes, and
no coverage for providers without that hook surface. That doubled the D-191
scope; the wrapper is the primitive any such gate would rely on.

**Payback trigger:** a matching command observed running outside `admit`
after deploy (e.g. an unslotted DB suite process mapped to a doer worktree).
Then add the guard on top of `models.AdmissionLimitsFor`.

## D-174 hand-back tests are load-sensitive

**What:** two tests added by `22f7cc1b2` (D-174) in
`internal/agent/inflight_submit_deadline_test.go` failed under full
`make test` load during D-178 validation (2026-10-22), one per run:
`TestExecuteAgentProgressWatchdogStillBlocksDuringHandback` ("the session was
cancelled before the agent saw its submit's outcome": the 2 s progress
timeout ran out before the submit returned) and
`TestExecuteAgentBlocksUnadmittedLateSubmitAfterHandback` ("session ended
330ms after the submit returned, want the 500ms hand-back": the test times the
hand-back from `SubmitForReview`'s return, while the supervisor starts it once
the marker is removed, earlier). Both passed 5/5 alone and in the package
race run; neither configures an admission limit, so D-178 does not reach them.
Not proven pre-existing on the base commit.

**Why deferred:** a separate intent from D-178; the human accepted a
validation exception for the D-178 merge. Fixing them needs their own RCA:
scale the test clocks to scheduling slack or measure from marker removal,
without weakening what each asserts.

**Payback trigger:** the next failure of either test, or before deploying a
binary that contains D-174. Capture full output to a unique file first.

## Live state histories grow without bound

**What:** Run-wide records stay in live `state.yaml` for the whole run and
every transaction decodes, validates and emits them. On D-189's run (3.08 MB
live state): `human_notes` 0.52 MB, `goal` 0.50 MB (`integration` 0.41 MB),
`validation_readiness` 0.49 MB, `anomalies` 0.23 MB, `circuit_breaker` history
0.11 MB. Live YAML decode and emission were 19% of a cold transaction's
in-lock CPU; the share of the four histories D-189 named is estimated, not
measured, at 6-13% of a hold.

**Why deferred:** Each has readers that need retention rules first: agents and
note-consumption tracking read `human_notes`, circuit-breaker analysis and
blocked recovery (`models/blocked_recovery.go`) read history windows, and
validation preflight (`ops/validation_preflight.go`) reads
`validation_readiness`. ADR-0215 removed the larger
per-transaction cost (archived-object decoding and validation).

**Payback trigger:** live `state.yaml` above 2 MB in a run with archival on, or
a profile showing live decode and emission above 30% of a state-lock hold.
Then define per-record retention (cap, archive to immutable objects like
terminal tasks, or move to side records) with each reader's window.

## Real-repo regen check is pinned to the consolidation start

**What:** H1 in `internal/testhelpers/oracle/cmd/regen` compares every
non-chained golden with the output of the ledger's `start` commit (96c9ad69),
and the ledger is append-only, so `start` cannot move. Any post-consolidation
behaviour change (a new CLI command, a hook edit) makes
`go run ./internal/testhelpers/oracle/cmd/regen` report that golden
unexplained. The D56 proof tests no longer depend on it: their clone gets an
orphan root and a ledger that starts there.

**Why deferred:** the manual check is not in CI, and fixing it means deciding
whether the consolidation regime (D24/D56) is retired or rebased. Found when
`use-system-prompt` became the first post-consolidation change to CLI help.

**Payback trigger:** the next time the manual regen check is relied on, or a
decision on the consolidation regime. Then retire H1 or define an explicit
post-consolidation baseline the ledger can express.

## Oracle A9 reap/scan helpers fail intermittently under `make test-par`

**What:** With `internal/oracle/a9` split into 4 processes by
`scripts/test-par.sh`, 2 of about 15 sharded runs failed in a9. Unsharded runs
went 0 for 3, but those were not under the same load.
- `TestOracleA9UnavailableRaise/i20-claude` (shard a9.1) failed at
  `signals_test.go:63` with "a started process outlived the test". The subtest
  took 2.79s against `signalReap`'s 5s deadline, so `signalReap` returned false
  early rather than timing out.
- `TestSignalProviderReap/cancelled` (shard a9.2) failed at
  `signals_reap_linux_test.go:123` with "processes unobservable", meaning
  `signalChildrenOf` returned an error. Line 142 "no provider observed" followed.

The exact error was not captured in either case. `signalChildrenOf` treats
every `/proc/<pid>/stat` read error except `fs.ErrNotExist` as fatal.
`orchChildren` in `orchreap_linux_test.go` skips such errors instead.

Ruled out by a scratch program that scans `/proc` while child processes churn
(single-threaded `true`, up to load ~32): `ESRCH` or other non-`ENOENT` read
errors and truncated stat content were never seen (1,359 scans).

Not tested:
- `ECHILD` from competing `Wait4` callers on the same pid
- churn of multithreaded Go children
- whether load alone, without sharding, triggers it

**Why deferred:** At roughly 1 failure in 7 runs, reproduction with
instrumentation stalled after four attempts. Making the scan tolerant without
a root cause would hide the signal. `test-par` is an opt-in target, so
`make test` (unsharded a9) is unaffected.

**Mitigation (2026-11-03):** `scripts/test-par.sh` now runs a9 as one process
(`a9=1`), which removes about a shard's worth of speedup. If a9 still fails
there, load rather than sharding is implicated.

**Payback trigger:**
- The next a9 failure under `make test-par`, or before `test-par` replaces
  `make test`.
- Capture the `signalChildrenOf` error value and the `Wait4` results first.
- Run a9 unsharded under comparable load to separate load from sharding.
- If sharding is the cause, fix the helper so a9 can be split again. If load
  is the cause, fix the helper at the shared boundary.

**Resolved (2026-11-20):** the cause is the `signalChildrenOf` read
error the entry suspected. Once a process listed in `/proc` is reaped, reading
its already-open `stat` fails with `ESRCH`, not `ENOENT`. A Go scan racing four
goroutines that exec `/bin/true` saw 10,340 `ESRCH` reads in 20 s; the earlier
single-threaded probe never did. CI's oracle job runs a9 beside other oracle
packages (`-p 2`), which is the load that creates that churn. The scan now
skips `ESRCH` too, as `launchChildren` already did, and `signalReap` returns its
error, so cleanup messages carry it. `TestOracleA9QuotaRaise` under
`/bin/true` churn failed 7 of 30 runs before and 0 of 30 after.
`TestSignalChildrenSkipsVanished` stubs the read to prove the skip. Close this
entry once `make test-par` runs a9 sharded again without these failures.

## Claim-loss fence test probes the process group with no grace

**What:** `runClaimLossDuringValidation` (`internal/ops/acceptance_ownership_fence_test.go`)
checks `syscall.Kill(-pgid, 0)` the instant `SubmitForReviewWithAuthority`
returns and fails if the canonical command's process group still exists.
`TestSubmitForReviewStopsCanonicalValidationWhenClaimIsLost` failed once that
way ("process group N still running after submit returned") in a full
`go test ./...` at load average about 12, on 2026-11-03.

Measured under 8 busy loops: 1 failure in 250 runs. A/B with the
`decodeState` memo enabled and disabled gave 0 of 200 each, so the memo is not
implicated. Not established: whether submit returns before the group is
reaped, or the probe only races the kernel's teardown of a group that was
already killed.

**Why deferred:** Too rare to instrument within the CPU work that surfaced it.
Adding a grace period to the probe without knowing which side races would hide
a real fence gap if submit can return while the command still runs.

**Payback trigger:**
- The next failure of either `TestSubmitForReviewStopsCanonicalValidation*` test.
- Capture whether the group's processes are zombies or running at the probe,
  then fix production (wait for the group) or the probe (bounded wait for
  teardown), whichever is the racing side.

## Doctor checks presence, not content, of most installed files

**What:** `doctor` (ADR-0248) checks that files and links exist and
point where setup and init put them; it also compares provider
hook scripts and system-prompt files with this release, the files
`refresh-project` keeps. It does not report: global files or index hooks
that are present but stale (it runs `pairingindex.CheckInstalled`, not
`CheckActivation`'s drift comparison); other release-owned files init
installs that are present but stale (the hook configs `.claude/settings.json`,
`.codex/hooks.json`, `.codex/config.toml` and the Copilot hooks file, the
OpenCode exec tool and result-budget plugin, the pi init gate); a prompt the
user declined, which looks like a missing asset; bash-policy hooks; the
Mistral prompt link and `config.toml` setting; the `.claudeignore` and
`GUARDRAILS.md` templates.

**Why deferred:** Drift needs the configuration each init used, which doctor
does not hold for every repository, so a false "drifted" is likely; the
orchestrator already repairs index-hook drift for MAS. Bash-policy hooks are
owned by the external tool and opt-in. Those other files are written by
`init`, and the hook configs merge user
entries, so "differs" would
flag every user edit. Since DEV-1340 (ADR-0273) `refresh-project` keeps the
release's entries in the hook configs and reports what it leaves; `doctor`
does not yet report a stale entry through that plan. Mistral has no repo contract file. The templates are not functional.

**Payback trigger:**
- A report of stale indexes from present-but-drifted hooks in a pairing repository.
- A support case where a stale global file after an upgrade went unreported.
- A support case where missing Mistral or bash-policy activation went unreported.
- A support case where a stale hook config, OpenCode plugin or pi gate after
  an upgrade went unreported.

## Doctor counts a contract link to a missing CORE.md as active

**What:** `doctor.global-contract` and `doctor.repo-contract` compare a link's
text with the CORE.md path (`inspectLink`). A link whose target is missing, or
is a directory, reports ok although the CLI loads nothing. The session-start
probe `contract-active` (DEV-954) checks the target; doctor does not.

**Why deferred:** DEV-954 item 2 fixes the session-start check, which runs in
every hooked session; changing doctor's report is a separate behavior change
for `liza doctor --json` consumers. Doctor's file check `doctor.global-file`
already reports a missing CORE.md, so the gap shows up there.

**Payback trigger:**
- A report where doctor passed the contract checks while CORE.md was missing.
- The next change to `checkGlobalContract` or `repoContractCheck`.

## Stale pairing.md reads are ordered but not gated

**What:** When `pairing.md` is older than one of its sources, `session-context.sh`
tells an injected pairing session to read the changed files (ADR-0236,
2026-11-13 amendment), and, when the staleness check cannot run, to do the full
forced reads. `enforce-init.sh` still lets every injected session through, so
neither order is enforced.

**Why deferred:** The gate would need the same probe and a per-session record
of the required files; the forced-read text of non-injected sessions has the
same advisory standing before the gate, and DEV-951 asked for the warning.

**Payback trigger:** An observed injected pairing session that skips an ordered
read, or the gate gaining a per-session list of required documents.

## `init` still rewrites other providers' config in place

**What:** `init` writes Codex `.codex/hooks.json` and `config.toml`, the
user-level `~/.codex/config.toml`, the Copilot hooks file, the `.mcp.json`
cleanup and Mistral's `~/.vibe/config.toml` with `os.WriteFile`, so an
interrupted write can truncate them. The Copilot file is also overwritten
without a backup when it differs. `.claude/settings.json` and the hook scripts
of all three providers go through `publishFile` and `overwriteKeepingBackup`
(`internal/embedded/write_policy.go`).

**Why deferred:** issue #191 is about the Claude files. Each of these needs the
same care for links and modes (`readClaudeSettings`), and some are user-level.

**Payback trigger:** A report of one truncated or lost, or the next change to one
of these writers: move it onto the same helpers.

## One production file still resolves the home with `os.UserHomeDir`

**What:** `internal/agent/tool_result_claude.go` (the user-level
`~/.claude/settings.json` it reads for hook activation) calls `os.UserHomeDir`,
which reads `USERPROFILE` on Windows and ignores `HOME`. A test that isolates the
home with `HOME` alone reaches the runner's real profile there. The archguard
home-dir guard lists it in `osHomeBaseline`
(`internal/testguard/archguard/home_dir_guard_test.go`), so no new file may start
calling it.

**Why deferred:** the guard was ported to stop new calls; moving this one changes
the Claude settings lookup and needs its own Windows validation.

**Payback trigger:** The next change to the file, or a Windows test that reads a
real profile through it: switch it to `paths.UserHomeDir` and remove it from
`osHomeBaseline` (the guard then requires the removal).

## Repeated integration conflicts have no cap

**What:** a rebase or merge conflict sends a task to `INTEGRATION_FAILED` and
counts against nobody, and an integration-fix claim does not enforce the
iteration limit (`integrationFixClaimStrategy.enforceIterationLimit`). A task
that conflicts every time is therefore repaired and resubmitted without end.

**Why deferred:** the former cap was an accident of `failed_by`: it needed two
distinct agents and blocked approved work (issue 234), while one doer conflicting
repeatedly was never capped. A useful limit needs its own count and threshold. The
`INTEGRATION FAILED` alert still reports the task.

**Payback trigger:** a task with more than three conflict `integration_failed`
entries in its history and no merge.

## The Deep Review init guard has no end-to-end runtime proof, and misreads a differently cased global path

**What:** `requireDeepReviewTopology` (DEV-1238) refuses at init a
pipeline with `coding-pair` and `integration-pair` but no complete Deep Review
pair, because the runtime would stop at `deep_review_pipeline_upgrade_required`.
Its tests are init-level: they prove the refusal and its exemptions against
the resolver's `DeepReviewAvailable` and the runtime's coding-pair test, but no
test runs a goal on an accepted pipeline until integration repairs reach Deep
Review. Separately, `isRefreshableGlobalPipeline` compares paths after
`filepath.EvalSymlinks`, which keeps the spelling's case: on a case-insensitive
filesystem (macOS default), a `--config` path that spells the global directory in
another case names the regular global pipeline but the refusal gives the manual
repair instead of `setup --force`.

**Why deferred:** both are review findings classed as minor. The runtime side is
already covered by `sliced_integration_test.go`'s zero-scope analysis and the
Deep Review progress tests; a full run would need the multi-agent harness for
one guard. The casing case only changes which fix the message suggests, for a
path spelled differently from the default.

**Payback trigger:** the next change to what the runtime counts as coding work
(`codingRolePair` in `internal/ops`) or to `DeepReviewAvailable`: add a run
that reaches Deep Review on a pipeline init accepted, and one that init refuses.
For the casing case: a report of the wrong advice, or the next change to
`isRefreshableGlobalPipeline`: compare the parent directories with `os.SameFile`
and keep the file-name check that excludes hard links.

## Plain operator resume expands plans past gates opened after its commit

**What:** a plain (unchecked) operator `resume` runs its post-commit transition
pass under operator admission without checking for gates:
`transitionPass.execute` (`internal/ops/transition_pass.go`) refuses while a
sprint `CHECKPOINT`, a circuit-breaker `CHECKPOINT` or a `HALT` is active only
when a checked resume passes its operator review (`p.review`). A gate opened
between a plain resume's commit and its pass therefore does not stop downstream
work, against INVARIANTS.md §12.

**Why deferred:** 2c334d983 scoped the post-commit gate to checked resume;
changing what an operator's plain resume authorizes changes the operator
contract in `sprint-governance.md` and needs its own review.

**Payback trigger:** the next change to `transitionPass.execute` or
`reportResumeTransitions`, or any report of a plain resume creating work past an
open checkpoint or HALT: apply the gate to every operator pass, then remove this
entry.

## The init gate credits a partial read as a full one

**What:** `enforce-init.sh` marks a mandatory document as read for any accepted
form, so `sed -n 1p GUARDRAILS.md` (or a native Read with a limit) counts as the
whole file.

**Why deferred:** the gate sees the command, not what the agent received, and
long documents are legitimately read in several ranges. Startup already asks for
full reads. No skipped content was observed (DEV-1294).

**Payback trigger:** an agent observed skipping required contract content after a
partial read.

## Some undeclared worktree writes are detected, not prevented

**What:** the write gate ([ADR-0268](specs/architecture/ADR/0268-bind-writes-to-a-checkpoint-of-the-current-claim.md))
judges what a tool call shows. Three cases pass it, and the engine refuses the
surviving change at the next checkpoint, claim or submission: a script that writes
by itself, a path the shell computes, and any write on a provider without the hook.
A git command that names no file, such as a rebase or an applied patch, is let
through on any current checkpoint and detected the same way. Accepted by the human
on 2026-12-28 (DEV-1314).

Two cases are seen by neither: a change made and undone within the session by such
a write, and a claim without a stored boundary (a replacement task built on a
preserved base until its first claim completes, or a task last claimed by an
earlier version). The second ends with that claim.

**Why deferred:** closing them needs a sandbox that owns the worktree's files, on
every provider.

**Payback trigger:** a run whose `write_evidence` shows undeclared changes that the
hook let through on a provider that runs it, or a provider without hooks used for
doers in regular runs.

## Task sessions start outside their worktree

**What:** every provider session starts in the project root
(`validation-prerequisites.md`, Execution context), so a command with no
directory of its own acts on the main checkout unless the agent follows the
`worktree-rules` prompt block (issue 268). Two hooks catch part of it: undeclared
writes to another task's worktree ([ADR-0268](specs/architecture/ADR/0268-bind-writes-to-a-checkpoint-of-the-current-claim.md))
and declared checks outside the task's worktree ([ADR-0271](specs/architecture/ADR/0271-tie-direct-checks-to-their-checkout-and-commit.md)).
Neither sees a write to the main checkout, a check no task declares, or anything on
a provider without pre-tool hooks.

**Why deferred:** the root start is what loads the project's hooks. Started in a
worktree without its own copy of that configuration, Claude Code 2.1.358 and
codex-cli 0.180.0 ran no project hook, so the init gate and the git guard were
gone. The other providers were not tested. For Claude, passing the root's hooks
through the launch's `--settings` overlay kept them running in a probe.

**Payback trigger:** a task session that received the rule changes the main
checkout with a relative command: start that provider in the worktree, with its
hooks and configuration following it.

## A paused checkpoint cannot resume while completion waits on a final validation

**What:** a checkpoint whose tasks have all ended is refused by `resume` while
the system is `PAUSED` and integration completion waits on a final validation
(`deferred_validation_pending`): the resume needs the batch's verdict, and the
pause admits no batch start (`deferredValidationAdmitted`,
`internal/ops/deferred_validation_schedule.go`). It happens whenever HEAD has no
covering batch, also after a dead forced rerun. The way out is `stop`, then
`start --runtime`, then `deferred-validation run` unless a trigger already
started it: once its batch covers HEAD the checkpoint can be resumed
(`support-docs/SUPPORT.md`, "Integration waits or blocks on deferred
validation").

**Why deferred:** resuming before the verdict would change what a checkpoint
promises, so it is a decision of its own, outside the DEV-1293 repairs.

**Payback trigger:** a decision on whether a resume may proceed before the
final-validation verdict, or a report of a run stuck at this checkpoint. Then
implement that decision, and remove this entry and the runbook workaround.
