# 266 - Report Runs From Evidence With Its Coverage

## Status

ACCEPTED.

## Context

Whether a change made runs faster or safer was answered by a retrospective
written by hand, which defined its measures as it went. Two runs could not be
compared, and a figure did not say whether it was counted, copied or guessed.
Some inputs disappear: the ledger kept 20 batches, so a target over 40
consecutive batches could never be read, and an archived run loses directories.
Some facts never enter a record, such as a file written before its checkpoint.

## Decision

**One read-only command defines the measures.** `run-report` reads the state,
usage records, saved prompts and alerts. `internal/runreport` is pure: the
command loads the inputs, each on its own, and an absent one removes only its
own figures.

**Every figure carries its basis and coverage.** Computed, attested, cited and
unavailable values are different types of evidence and are never merged. An
observer's incidents and values copied from reports come in a separate file,
bound to the run by its id. Unknown is never zero.

**The critical path accounts for all elapsed time.** Task lives are partitioned
into exclusive phases, and what no task covers is shown as unattributed. The sum
equals elapsed time exactly, which makes double counting a test failure.

**A pruned batch leaves a compact outcome.** The ledger keeps up to 200 of them:
identity, times, status, whether infrastructure affected it, and whether an
operator forced or aborted it. No gate, carry-forward or attribution decision
reads them.

**A target met with a weaker safeguard is not met.** Against a baseline, final
review, full validation and proof coverage are compared first.

## Consequences

- A run can be read after the fact, from an archive, without a Git repository.
- The report is only as good as the records. Stage timings, engine versions on
  records and first writes are not recorded yet, and the report names them as
  missing or leaves them to an observer.
- The critical path is a reconstruction. Links no record gives are marked.
- Two checks match text the engine writes: alert lines and the stage of an
  infrastructure failure. Tests build that text with the engine's own code.
- The class of a free-text intervention is a person's judgment, kept in the
  observations file where it can be corrected.
- An older binary drops `pruned_batches` on its next write. Only the report
  loses by it.

## Alternatives Considered

- **A script over the archive.** Each run's script would define the measures
  again, which is the problem to solve.
- **Keep 40 full batches.** Twenty already took 171 KB of a state that is
  rewritten on every mutation.
- **Rebuild lost batches from alerts.** Alerts repeat and cover failures only.
- **Count a batch as affected by its status alone.** A failing command hides a
  lane that never started, so two mixed batches among 40 would read as none.
- **Estimate cost from transcripts.** Their length does not give usage.
