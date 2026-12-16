# ADR-0255: Final Suite Coverage and Adaptive Global Integration

## Status

Accepted. Amends [ADR-0162](0162-seam-scoped-global-integration-analysis.md)
and [ADR-0204](0204-deferred-validation-tier.md).

## Final suite coverage

Task deferrals cannot describe every suite needed to validate a repair.
A repaired integration candidate with no task deferrals can still need the
project's complete test, lint, type-check and other release suites. Explicitly
configure the final suite set per project. A repaired goal needs valid suite
configuration; an unrepaired legacy goal with no suite configuration still
owes the first full global review and any effective task deferrals.

The deferred-validation runner uses the union of final suites and mandatory
deferrals during final integration. The same canonical command runs once in
one prepared lane, using the larger timeout where it is declared twice. Batch
coverage is checked at the live HEAD. When an active deferral makes a periodic
batch due during coding, the runner uses the same union. This anticipates
failures and can use existing admission slots before the final candidate is
assembled. Known-red commands with in-flight repairs remain skipped and fail
the batch. A final-only suite that cannot finish produces an unattributed
discovery and keeps the coverage obligation open.

Per-command reuse follows ADR-0204:
the newest execution must be a certified pass, Git must establish ancestry,
and the command's covered inputs must be unchanged. An incomplete attempt
with no executed result does not by itself contradict a previously certified
pass. The new batch records the original pass commit and reuse reason.

A batch can cover a final suite with a complete failing result only when the
operator records the independent review of all failures in the retained
output. The record names the batch, command, full output digest, HEAD,
reviewer and evidence that each failure is unrelated. For example, reproduce
the same named failures on the appropriate baseline with the same coverage.
A repeated exit code or presence of a known failure alongside an unexplained
one is insufficient. Infrastructure errors, missing dependencies,
interruption and incomplete coverage cannot be excused. Keep the failed
execution and exception in the ledger. A rerun or moved HEAD requires another
comparison, including a fresh assessment of any persistent unrelated failure.
An exception never supplies a pass for later reuse or for a mandatory task
deferral.

The goal base is the fallback starting point for attributing an otherwise
unbaselined final-suite failure. It needs a real probe and must be an
ancestor. Failure evidence remains attributable only when executed probes
confirm a pass to fail transition. A new unattributed failure on a moved HEAD
is routed even when the previous failure was independently excused.

The existing descendant-admission fence still excludes native Windows. An
already recorded covering batch at the same HEAD is valid there; a missing
one reports the platform limitation. A supported host can run the batch from
the same project and integration ref under the existing supported-host
procedure. The runtime has no project-specific command defaults.

## Subsequent global integration

The first global review remains full. Start subsequent reviews from an
accepted report and its source commit, including after recovery. Keep the
report, assessed changes, findings, repair approvals, observed validation
and intervening merges in scope when judging whether a finding closed.

- **Skip.** When all findings have direct repairs with complete review and
  validation evidence, the last repair's independent reviewer may assess the
  complete prospective candidate. The reviewer verifies the closure of each
  finding and finds no production, contract, configuration or cross-plan seam
  impact. An orchestrator reconciliation checks the actual repair approvals,
  merge receipts, Git parents, whole reviewed tree and paths since the
  predecessor, including both sides of renames. Only then does it record an
  audited skip at live HEAD. This spends no generation. A different HEAD or
  mutation history invalidates the decision. Final-suite coverage still gates
  closure. Parallel repairs whose last submitted tree lacks the other merges,
  indirect repair attribution, or incomplete or missing assessments take the
  normal analysis path.
- **Focused.** Review the actual effects of the delta. Both roles test closure
  against the accepted findings, verify interactions among the fixes, and
  follow affected consumers and shared interfaces through unchanged code.
  Production and contract edits can be focused when the effects are bounded.
  Cite applicable validation evidence and run focused checks for gaps.
- **Full.** Expand when a concrete risk warrants it or the impacts cannot be
  bounded. The analyst records the reason and the reviewer challenges coverage
  and scope. At full scope, use covering final-suite passes recorded at the
  source commit, with additional checks for remaining gaps.

In every path a confirmed goal-induced P0–P2 requires a repair even if the
defect predates the latest delta. Keep unresolved blockers open. Record and
route unrelated defects and lower-priority observations as follow-up, and
escalate critical discoveries immediately.

When Deep Review sends a repair back through integration, DEV-1225 owns the
separate recheck budget and hands off its accepted findings and source
commit. Re-establish current integration evidence with the same rules and
keep the accepted integration baseline. Completion still requires final
suite coverage and clean evidence for the live commit. The end-to-end Deep
Review re-entry proof depends on that stage being implemented.
