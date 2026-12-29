# Run Report

`run-report` reads one run's durable records and reports its performance and
execution integrity. It exists so that runs can be compared: each measure is
defined once, here and in `internal/runreport`, instead of again in every
retrospective. See
[ADR-0266](../architecture/ADR/0266-report-runs-from-evidence-with-its-coverage.md).

It is read-only, needs no agent identity and no Git repository, and so also
reads an archived run.

## Evidence

Every figure carries where it comes from and how much of it was seen.

| `basis` | Meaning |
|---|---|
| `computed` | Derived from the run's surviving records, named in `source` |
| `attested` | Recorded by a person who watched the run, in the observations file |
| `cited` | Copied from a written report, named in `source` |
| `unavailable` | Nothing supplies it. Shown as `unavailable`, `null` in JSON, never 0 |

`observed` and `eligible` count the units a figure rests on and should rest on.
`coverage` is `complete`, `partial`, or `unknown` when nothing says what is
missing. A measured zero has a value and a denominator.

An attested count without a coverage attestation is a minimum. Zero incidents
that nobody attests to having watched for is `unavailable`.

A cited value is printed beside the computed one, as `agrees`, `differs` or
`not_computable`. It never fills a computed figure, enters a total or settles a
target.

## Inputs

| Input | Absent or unreadable |
|---|---|
| State, with its terminal archive | Error for the run. For a baseline, the run is reported without the comparison |
| Usage store, saved prompts, alerts log, archived receipts, pipeline configuration | Listed under `missing`; only the figures that rest on it are lost |
| `deferred-validation/` | Listed under `missing`; no figure rests on it, because batch figures come from the state's ledger |
| Observations file | Attested and cited figures are unavailable, free-text interventions unclassified. A file that is given but invalid is an error |

## Definitions

**Run identity.** `run.id` when the state carries one, else the goal's id, which
`init` writes. Both survive a copy to an archive. An observations file names it.

**Run window.** From the goal's creation to its completion, or to the last stop
of a stopped run, the sprint's end, or now for a run still open. Without a
recorded start or end there is no elapsed time and no critical path.

**Implementation settled.** The last settlement of a task before the first
global integration analysis was created. **Post-implementation time** runs from
there to the end of the run.

**Phases.** A task is in one phase at a time: `dependency_wait`, `claim_wait`,
`work`, `review_queue`, `review`, `rework_wait`, `blocked`, `merge_wait`. They
partition its life from creation to settlement. After an approval, a task that
still needs a second reviewer is back in `review_queue`; `merge_wait` starts at
the last approval. A failed fresh recovery starts `blocked` and counts as a
block. A stay whose start or end has no usable time is counted but not
measured, which lowers the coverage of its wait, and its time is unattributed.

**Critical path.** From the last task to settle, back through the predecessor
that settled last among its dependencies, parents, superseded task and amended
plan. An integration analysis records only some of the merges it waited for,
and a task added by the orchestrator records nothing. For those, the last task
settled before the creation counts too, and the link is marked `inferred`. Each
step answers only for the time after its predecessor settled. Time no task
covers is `unattributed`. Phases plus unattributed time equal elapsed time
exactly, so nothing concurrent is counted twice.

**Waits.** Median and p95 are nearest-rank. `wall_clock` is the union of the
intervals; no plain sum is given. When a waiting reviewer takes a resubmission
no claim is recorded, so that wait is unknown and lowers the coverage.

**First-pass approval.** Tasks whose first verdict was an approval, over tasks
with a verdict.

**Findings by round.** Blockers listed in rejections, by the number of the
verdict within the task. A rejection names a place, not which earlier finding it
repeats, so blockers split by whether an earlier round cited the same file. A
rejection whose list does not match its declared count is `unparsed`. Deep
Review findings carry ids and are counted new or repeated by id.

**Rejection causes.** From recorded root-cause analyses of a task's current
cycle. The rest are `unclassified`.

**Infrastructure-affected batch.** A batch where infrastructure kept a command
from being observed: status `infra_failed`, or a result `not_run`, `unavailable`
or `contaminated`, or a bisect probe `unavailable`. A failing command decides a
batch's status over a lane that never started, so the status alone undercounts.
An aborted batch is `undetermined`.

**Command duration** is the command's own run time. **Start delay** runs from
the start of the batch to the start of the command. It includes worktree
preparation and the wait for a slot, which the engine does not record apart. A
missing timestamp, or a finish before its start, is unknown and never 0. When
the results of some batches are gone, both are `partial`: how many commands
those batches ran is unknown.

**Reused results** stand for an earlier execution (`carried_forward`,
`known_red`). **Re-executed passes** ran again at another commit although their
latest execution had passed.

**Alerts** are a cross-check. One failing command raises several alerts, so a
failure is identified by batch and command. Batches that alerts name but no
record holds are listed. No batch figure uses alerts.

**Checkpoint order.** Two measures, never added. Submissions without a
checkpoint since the doer's last claim are computed. Writes made before the
checkpoint leave no record and are only attested.

**Cost** is the provider's own price, not billed spend. It is complete only when
every known turn is authoritative and priced. Known turns are usage records of
any provenance and malformed lines, or saved prompts when there are more. A turn
that left neither is not known.

**Malformed prompts.** A canonical validation block where two of the task's
commands run together on one line. Commands are compared as text with the task's
own list. A block that is not exactly one task's current list is
`unrecognized`.

## Operator interventions

Counted from records with a human or operator actor, notes sent with
`add-human-note`, fresh recoveries, approved integration budget changes, and
forced or operator-aborted batches (a forced batch whose runner died, retired
by its successor or by `settle`, still counts as forced, unless the runner
started before the upgrade that added `forced` to its record, or an engine
older than that upgrade rewrote the state while the record was there). Each has a `ref`: `note:<time>`,
`<event>:<task>:<time>`, `integration-budget:<budget>:<number>`,
`batch-force:<id>` or `batch-abort:<id>`, with times in UTC milliseconds.

| Field | Values |
|---|---|
| `automation` | `automatable`, `assisted` (a person decides on prepared evidence), `manual` |
| `authority` | `engine_rule`, `operator`, `owner`: the least that could decide it |
| `reversibility` | `reversible`, `costly`, `irreversible` |
| `judgment` | `none`, `confirm` (check a known condition), `required` |

An intervention is **routine** when it is reversible, does not need the owner
and needs at most a confirmation.

| Kind | Default class |
|---|---|
| Claim releases | automatable, engine_rule, reversible, none |
| `batch-force` | automatable, operator, reversible, confirm |
| `batch-abort`, dependency edits and deferrals, reference repairs, chain releases | assisted, operator, reversible, confirm |
| Fresh recovery | assisted, operator, costly, confirm |
| Plan checks and amendments | assisted, operator, reversible, required |
| `integration-budget` | assisted, owner, reversible, required |
| Notes, unblocks, any other operator event | none: unclassified until the observations file classifies the `ref` |

Two populations have a routine count, and each is a baseline only when
`established`:

- `decisions`: every event is classified and no task was deleted with its history;
- `batch_control`: no batch id is lost.

An operator journal's own cost entries can be carried as context. They are not
interventions and enter no count.

## Safeguards and comparison

| Safeguard | Held when |
|---|---|
| Final review | The latest Deep Review is clean at the closure commit, and the reviewer who approved it recorded an assessment of that task and commit |
| Full validation | The newest batch at the closure commit passed, and passed or carried forward every final suite and deferred command. An earlier batch never stands in for it. An excused failure is shown apart and is not a pass |
| Proof coverage | Every merged task that required an acceptance receipt has a readable one |

With `--baseline-run`, each safeguard is `preserved`, `weakened` or
`unverified`. Weakened makes the comparison `not_comparable`, unverified makes
it `undetermined`, and a target that was `met` takes that status. Neither run
size nor outcome decides it, and the run's own figures are always printed.

## Targets

| Target | Read from | Rule |
|---|---|---|
| 0 writes before the checkpoint | attested | |
| 0 malformed canonical blocks | saved prompts | `undetermined` when a prompt may be missing or a block is unrecognized |
| At most 1 infrastructure-affected batch in 40 | ledger | The 40 consecutive batches up to the newest id, whatever their outcome. Fewer: `pending`. A lost id ends the window, the newest included. Aborted batches that could change the answer: `undetermined` |
| 0 execution-affecting version changes | attested | |
| 0 false completion signals | attested | |
| Half the baseline's routine interventions | history, with a baseline | Only populations the baseline established. `undetermined` when this run did not establish them |

A run whose id starts with `fixture-` is a committed test projection. It counts
0 comparable batches.

## Observations file

```yaml
version: 1
run_id: goal-1797957382  # the run id the report prints
coverage:                # measures someone watched for the whole run
  - {measure: checkpoint_order, source: operator journal}
incidents:               # checkpoint_order, version_drift or false_completion
  - {measure: version_drift, at: 2026-01-02T03:04:05Z, source: journal D-1, execution_affecting: true}
interventions:
  - {ref: "note:2026-01-02T03:04:05.000Z", automation: assisted, authority: operator, reversibility: reversible, judgment: confirm}
cited:                   # batch only for results_reused and commands_passed
  - {measure: batches_infra_failed, value: 11, of: 20, source: log-analysis.md}
journal_cost_entries: 194
```

Unknown fields, measures and refs are errors: a misspelling would otherwise read
as nothing observed.

## Checking the report on the next run

The first run made after this command exists still has its batch and command
records. While they are retained, run the report, compare its validation section
with those records, and file each difference as a follow-up. The PI1a archive no
longer holds the runner's directory, so only the ledger could be checked there.
