# ADR-0088: Aggregate SCIP Indexes Across Language Roots

## Status

ACCEPTED

## Context

Complex repositories are where indexing is most valuable, but multiple detected
language roots previously produced an ambiguous-root skip. That meant no usable
SCIP index for those repositories.

## Decision

Generate indexes for each detected language root and aggregate them into one
repository-relative index per language. Pairing hooks and worktree refreshes
consume the aggregate paths. Write aggregate temporary files beside their final
paths so replacement remains atomic.

TypeScript projects with overlapping declared source roots share one indexer
invocation. Separate inputs for those projects would give the aggregate
competing ownership claims for the same document. A shared invocation retains
each project's configuration and lets the aggregator merge repeated documents
within that input. Freshness checks and fallback indexing use the source roots
of the group.

Python projects keep separate indexer invocations so each uses its own project
configuration. If the planned input roots are nested and the aggregator
advertises `--prefer-nested-roots`, the hook enables it. The deepest input
that emits an overlapping document supplies its index data. A file emitted
only by an ancestor remains searchable when a nested input omits it or fails.

## Consequences

- Multi-root repositories receive repository navigation support instead of
  being skipped.
- Index generation and refresh gain a per-root aggregation step.
- A failed language refresh does not leave an unusable failed-language index
  exposed to runtime consumers.

## Alternatives Considered

No formal alternatives were considered.

---

Reconstructed from commit c950158b (2026-06-11). User context confirmed
2026-07-16.
