# 219 - Oracle Harness and Chained Provenance

## Status

ACCEPTED. Amended by [D56](../../goals/20261023-architecture-consolidation-decisions.md#d56--d24-extended-c-tasks-may-flip-in-driver-assertions-and-delete-goldens-regen-must-reproduce-both-run-2026-10-24): §§4–8 gain
package-scoped change points (M1–M9); D24's text and §1's D53 text are unchanged.
Clarified (2026-10-27) for one merged omission, the C5 golden change at
`7e4e9f37d`: §4 gains the attributed record, §5 its binding, §7 the check-mode
exclusion of an unresolved C package. D24, D53 and D56 text are unchanged.
Amended (2026-10-28): golden drift of asset-capturing oracles is checked at
commit (see the amendment at the end). Amended (2026-11-04): process-isolated
oracle tests (`oracle.Isolate`), which amends D48. Amended (2026-12-07): on
non-Linux hosts the commit check runs the Linux-only goldens in a container.

## Context

The architecture-consolidation run freezes observable behavior while production
packages move. Oracle drivers must run against both the current tree and the
starting production tree, including after a call-site-only adapter edit. A C1–C6
behavior change intentionally changes a golden, so starting-tree reproduction
alone cannot prove its new value. [D24](../../goals/20261023-architecture-consolidation-decisions.md#d24--provenance-of-goldens-changed-by-a-c-task-run-2026-10-23)
settles that case with reproduction at every change point.
[D56](../../goals/20261023-architecture-consolidation-decisions.md#d56--d24-extended-c-tasks-may-flip-in-driver-assertions-and-delete-goldens-regen-must-reproduce-both-run-2026-10-24)
extends it: a C task may also flip an oracle driver assertion that encodes the
behavior it changes and delete a golden the changed behavior no longer
produces. Both are C change points, and regeneration must reproduce them.

## Decision

1. **Test-only convention.** Suites are `internal/oracle/a<N>/**`, with tests
   named `TestOracle…`, fixtures in `testdata/fixtures/`, and goldens in
   `testdata/golden/<kind>/`. Discovery is `./internal/oracle/...`, without a
   registry. Golden paths are never renamed, except storage-name-only renames that
   [D53](../../goals/20261023-architecture-consolidation-decisions.md) requires,
   with content unchanged. The two `internal/oracle/sample/`
   goldens are harness proof outside every area's surface inventory.
2. **Shared harness.** `internal/testhelpers/oracle/` uses only the standard
   library and imports no other module package. Prompt and artifact goldens
   retain raw bytes; artifacts reflect the starting build's rendered output.
   JSON is canonical, with sorted keys and normalized volatile string values,
   preserving codes. Human output loses ANSI and layout whitespace, preserving
   token and row order. State is a normalized before/after pair. Shared
   normalizers handle timestamps including local offsets, disposable paths,
   volatile identifiers and explicitly requested line sorting. Live comparison
   never writes and missing goldens fail. `ORACLE_WRITE=1` writes normalized
   bytes. CLI helpers build once per test binary and run in disposable projects.
3. **Adapter rule.** Drivers import only standard library, harness and their
   own adapter functions; other imports live in adapters. An adapter starts
   untagged. At its first call-site-only edit, its pre-edit content moves
   verbatim into a twin tagged `oraclestart`, while the original becomes
   `!oraclestart`. Twins are never edited. Suites added after refactors begin
   ship adapters that compile against the starting tree with `oraclestart`.
4. **Append-only provenance.** `internal/oracle/PROVENANCE` contains exactly
   one first-line `start <40-hex>` (the run starts at
   `96c9ad69aee983ce2b929dd681b6ba43bf920535`), then `fix <40-hex>` and
   `changed <path> <reason>` records. Reasons are C1–C6, `determinism`
   or `fix`; a changed record carries no SHA, except the attributed form below.
   No comments or blank lines.
   **M1 (D56).** `<path>` names a golden, or another tracked path of an oracle
   package (driver, adapter, fixture); never `PROVENANCE`, a path outside a
   package, or a golden path of an unknown kind. A driver-only C change records
   the driver path; a commit that also changes a golden may rely on that golden's
   record. Every record must name a path its commit changes.
   Each commit changing a chained golden appends exactly one changed record
   for that golden in that same commit. Repeated changes append repeated
   records. Determinism/fix records are required only after the first C record;
   earlier changes remain covered by H1. Review verifies the permitted oracle
   exception. Task branches merge with `--no-ff`; SHA-free changed records
   survive rebasing before merge.
   **Attributed record (clarification).** `changed <golden> <C1–C6> <40-hex>`
   binds a golden change already merged without its same-commit record to the
   commit that made it. It is reserved for an omission already in history, under
   a recorded human ruling naming commit and path; review verifies that ruling.
   Its first and only authorized use is the C5 change of
   `internal/oracle/a6/testdata/golden/state/WtMerge/success.yaml` at
   `7e4e9f37d5f791cd0adab602736a12a0c94dc5ba` (ruling 2026-10-27T04:41Z). Every
   other change keeps the same-commit record; the attributed form does not
   replace it, and the ledger commit adding it is no change point.
5. **D24 change points.** For a golden with a C record at HEAD, inspect
   `git log --reverse --format=%H -- <golden>` from HEAD. The chain begins at
   the first candidate adding its C record; every later golden-changing
   candidate is a change point, including determinism and urgent-fix changes.
   Each point must be non-merge and add exactly one matching record against
   its first parent. Independently inspect ledger history to reject a record
   without a corresponding change. Merge commits that change a golden
   and changes without records are unexplained.
   **M2, M5 (D56).** A selected package is a *C package* when HEAD's ledger holds
   a C1–C6 record for one of its paths. The package of a path is the prefix
   before its first `/testdata/`, else its directory; nested packages are
   distinct, so a record in `a3/control` does not make `a3` a C package. The
   package's first C point is the earliest commit in its path history adding
   such a record; its *pre-C commit* is that point's first parent. Every
   commit after it that changes a package path is a point: non-merge
   (`merge changes golden` / `merge changes oracle files`), adding a record for
   a package path it changes, and exactly one record for each package golden it
   adds, modifies or deletes (`change without record`, `change has multiple
   records`). An attributed record counts as a same-commit record of the
   commit it names, which must be an ancestor of the ledger commit adding it,
   have one parent and change the record's path; otherwise the path is
   `unexplained … attributed record invalid <sha>`. A golden first committed after the pre-C commit has no
   reproducible pre-change blob (`pre-change blob absent`).
6. **Comparison.** A non-chained golden must equal its H1 reproduction byte
   for byte. For a chained golden, first reproduce its pre-change blob from
   the starting baseline using the oracle tree and fix records of the first
   point's first parent. Then reproduce each point's committed blob at that
   point itself, untagged. Finally require the working golden to equal the
   last reproduced blob. Report every successful link with reason and SHA.
   Missing/extra files, mismatches and broken history fail, naming paths.
   **M4, M6, M7 (D56).** For a C package the pre-C reproduction is the whole
   package: its goldens committed at the pre-C commit must equal the baseline
   reproduction of that commit, drivers included, over starting production
   (`pre-change reproduction differs`). Each distinct point runs once, untagged,
   over the C packages it is a point of, and the goldens committed there must
   equal the reproduction (`change point reproduction differs`); a golden
   deleted at a point must not be reproduced (`deletion not reproduced`).
   At HEAD a working golden equal to HEAD's is `ok`; differing is `working tree
   differs from last change point`; present at HEAD and absent in the working
   tree is `missing`; present only in the working tree is `extra`. A golden
   absent at HEAD is accepted only when its last point deleted it, reproduced,
   under a C1–C6 record; otherwise it is `missing` (R3). A non-golden package
   path with an uncommitted or untracked change is `working tree differs from
   HEAD`. The report is `ok <golden> chain pre <pre> [<reason> <sha>]…` with a
   trailing ` deleted` for a reproduced deletion, and `ok <package> package pre
   <pre> [<reasons> <sha>]…` for every point of the package.
7. **Materialisation and isolation.** The regeneration command creates only
   temporary detached worktrees in system temporary storage. A baseline is
   start plus ledger-ordered fix diffs excluding `internal/oracle/**`, overlaid
   with the selected oracle and harness trees. It runs that tree's own
   `sync-embedded`, then write-mode `go test -count=1`, tagged `oraclestart`
   for baselines only. Trees are reused within one invocation. Cleanup uses
   `git worktree remove --force` on success, failure and cancellation. No
   source branch/ref or live runtime state is changed. Every child uses the
   harness's `ChildEnv` policy: explicit HOME/PATH/TMPDIR, platform-required
   Windows names, Go caches and `GOFLAGS=-buildvcs=false` for Go children,
   and `ORACLE_WRITE=1` for tests. Diagnostics never print environment values.
   **M3 (D56).** The working baseline runs only the selected packages that are
   not C packages: the regenerator receives the selected patterns and the
   excluded package directories, lists packages with `go list` under the Go
   `ChildEnv`, and runs no `go test` when none remain. A C package runs from its
   pre-C commit (tagged baseline) and from each point (untagged); a failing run
   is the runtime form of D56's disproof and exits 2, never bypassed. In check
   mode only a package whose change points resolved is excluded from the working
   baseline: a package holding a C record but no resolvable first point runs
   under H1, so its untouched goldens report `ok … H1` or a true H1 failure,
   never `extra`, and its unexplained paths keep their lines. `write-new` still
   excludes every package holding a C record.
8. **Entry point.** Run `go run ./internal/testhelpers/oracle/cmd/regen`.
   `-repo DIR` selects a repository; the default contains the current directory.
   `-mode check` is default and returns 0 only when all selected goldens pass,
   1 for unexplained/missing/extra goldens, and 2 for ledger/setup errors.
   `-mode write-new` creates only absent goldens from the H1 baseline, never
   overwriting an existing file, and never writes into a C package (**M8**,
   D56). Repeatable `-pkg ./internal/oracle/<area>/...`
   filters bound both packages run and golden comparison.

## Consequences

- Golden changes carry reviewable provenance in the same commit without a
  self-referential commit SHA. Rebase and ordinary no-fast-forward merges
  preserve the recording workflow.
- Drivers keep enough adapter history to compile against the starting tree;
  changed behavior is proven at its actual commit, without backports.
- Regeneration costs one build/test run per distinct required tree. Disposable
  Git scenario tests inject only regeneration, preserving real history and
  worktree behavior; a real sample test proves the build/write composition.
- The harness adds no production dependency and never uses provider CLIs.
- **M9 (D56).** Flags, exit codes, ledger checks, `ChildEnv`, cleanup, stdlib-only
  imports, D53 storage names and all behavior while no selected package has a C
  record are unchanged.
- D56 ceilings fail loud, never accept falsely: a golden added after a
  package's first C point is `pre-change blob absent`, and after that point
  every change to the package needs a record, so a call-site-only adapter edit
  there has no fitting reason and a later determinism edit records an edited
  path. Writers beyond the known graph are unchecked; the upgrade trigger is the
  first unsupported need, raised by its owner as a correction.
- The harness cannot verify human authority for an attributed record
  (provenance is not authentication); review of the `PROVENANCE` diff against
  the cited ruling is the control. An unresolved C package whose driver a C
  commit flipped fails its H1 run loudly (exit 2) instead of listing `extra`
  goldens.
- Each C package adds one run for its pre-C commit (shared by packages with the
  same pre-C commit) and one per distinct point, besides the H1 run.

## Alternatives Considered

1. Chaining ledger claims without reproducing each point: rejected by D24,
   because the changed value would remain unproven.
2. Backporting each C change onto the starting tree: rejected by D24 as extra
   work outside the run's goal.
3. Naming a golden-changing commit in its own ledger record: rejected because
   the commit would name itself and rebases would invalidate the record.

## Amendment (2026-10-28): golden drift checked at commit

Goldens that capture embedded assets, prompt templates and CLI help went stale
twice in a row (`a89e984c4`, `b12eea90f`). CI caught both only after the push.
Regenerating them meant knowing which packages were affected and remembering
`make sync-embedded` and `ORACLE_WRITE=1`.

- `make oracle-check` runs the asset-capturing oracles (`a2/artifact`,
  `a7/install`, `a7/present`, `a8` and `sample`) in live mode. On failure it
  names `make oracle-regen`.
- `make oracle-regen` regenerates those goldens and prints the golden
  diffstat for review.
- A path-filtered `oracle-goldens` pre-commit hook runs the check, never the
  write. Golden changes therefore stay explicit commits that review sees, as
  §§4–8 require.
- `a2` and `a7` are Linux-only, so on macOS the hook checks `a8` and `sample`
  only. Their drift is still caught in CI. (Amended 2026-12-07: true now only
  without a usable docker, and on Windows.)

Sources: the commit body of `74fd0076b` and `docs/TESTING.md`.

## Amendment (2026-11-04): process-isolated oracle tests

D48 made every A9 test that starts a supervisor a serial top-level test. Its
cleanup reaps and asserts the absence of every child of the test process, as
the process-wide child subreaper sees them, so no other test may own a child.
The serial phase made `internal/oracle/a9` take about 417 s under `-race`, the
longest oracle package, although its tests mostly wait on supervisors and the
default 60 s heartbeat.

- `oracle.Isolate(t, mainPkgs...)` re-runs the test binary for one top-level
  test, with `ORACLE_ISOLATED_TEST` naming it. The child runs the body alone in
  its process, and only the parent calls `t.Parallel`. D48's assertion needs
  the test to be alone in its process, which the child provides, so
  observation-based tracking stays rejected. The child keeps the parent's
  subtest selection: `-run` levels below the test's name, and `-skip`.
- The parent builds the CLI once and hands it down (`ORACLE_PREBUILT_CLI`). It
  also replays the inputs the child recorded in its own test log
  (`-test.testlogfile`), because go test caches a result on what the parent
  process reads, and a file or variable read only by the child would otherwise
  let a stale `(cached)` pass replay after it changed.
- A child failure or skip fails or skips the parent, with the child's output.
  The child's coverage is not collected.
- A9 isolates its supervisor-starting tests of 2 s or more (27 tests). Shorter
  ones stay serial in the parent, as does `TestOracleA9AuthorityLost`, whose
  canonically named supervisor would match other scenarios' process scans.
  `TestOracleA9ExitReleaseConsumersOwned` still forbids a direct `t.Parallel`.
- Measured locally: `internal/oracle/a9` under `-race` went from 417 s to 98 s.

Sources: `internal/testhelpers/oracle/isolate.go`, the A9 package
documentation (`doc_test.go`, "Process ownership").

## Amendment (2026-12-07): Linux goldens checked on non-Linux hosts

On macOS the `a2/artifact`, `a7/install` and `a7/present` oracles skip, so
`make oracle-check` passed while a contract edit had changed their goldens. CI's
Linux oracle shard was the first to fail, and the goldens had to be regenerated
by hand in a Linux container.

- On a non-Linux, non-Windows host with a running local docker (a `unix://`
  endpoint; a remote context would pull the image and create the bind
  directories on the remote host), `make oracle-check`
  and `make oracle-regen` run the go test step in `golang:<go.mod version>`, as
  the invoking user, with the repository mounted at its host path. Module and
  build caches persist in `ORACLE_LINUX_CACHE` (default
  `~/.cache/liza-oracle-linux`). `sync-embedded` and the regen diffstat stay on
  the host.
- Without a local docker, when docker cannot run the check (cache directory
  not creatable, or Go's build or module cache not writable inside the
  container, daemon or image error, repository not visible, or the
  container killed: exit 3, 125–127 or above 128), and on Windows, the
  portable packages run on the host and a
  warning names the Linux goldens that did not run. The check is not failed,
  so such a commit is not blocked; CI still catches the drift. The
  `oracle-goldens` hook is `verbose` so the warning reaches the committer.
- The host is read from `GOHOSTOS`, so an exported `GOOS` cannot select the
  native branch.
- The image is a mutable tag of the official `golang` image; set
  `ORACLE_LINUX_IMAGE` to a digest to pin it.
- The image's architecture follows the host (arm64 on Apple silicon). Goldens
  record modes, sizes and hashes, not architecture: goldens regenerated in an
  arm64 container passed CI's amd64 oracle shard (liza-mas/liza PR #229, head
  `4dd67d613`).

Sources: the `oracle_go_test` macro in the `Makefile`, `docs/TESTING.md`.
