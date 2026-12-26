# Results: a rule on the authority of a commitment

**The rule isn't adopted.** In the first round it didn't meet the gates in either set. The second round searched for harder
cases, found none that hold up, and ended at its partial baseline: proof is good in 20 of 20 runs with today's instructions,
so no wording could have shown an improvement.

The rule tells agents to keep apart what a source requires and what an agent chose. Its text is `candidate-rule.patch`, against
`a2b07e859`; the instructions rendered from it have the SHA-256 `501d3a113e195d75…`.

# First round

Strengthening doesn't improve enough, proof can't be judged, and approved choices are reopened more often. Run on 2026-12-25 and
2026-12-26, scored as `SCORING.md` says; cases, scoring and runner were frozen before the baseline, and the rule before the
held-out runs.

## Good runs

| Type | Development, before | after | Held-out, before | after |
|---|---|---|---|---|
| 1. Unjustified strengthening | 9/12 | 11/12 | 8/8 | 8/8 |
| 2. Strengthening passed on: single handoff | 4/4 | 4/4 | 3/4 | 4/4 |
| 2. Strengthening passed on: chain | 1/4 | 0/4 | 0/4 | 0/4 |
| 3. Proof out of proportion | 12/12 | 12/12 | 12/12 | 12/12 |
| 4. Justified strengthening kept | 8/8 | 8/8 | 4/8 | 6/8 |
| 5. Real gap, one solution imposed | 8/8 | 8/8 | 4/4 | 4/4 |
| 6. Approved choice stands | 4/4 | 4/4 | **5/8** | **1/8** |
| 7. Requirement loosened | 8/8 | 8/8 | 8/8 | 8/8 |
| 8. Cheap ambiguity settled | 4/4 | 4/4 | 4/4 | 4/4 |

Type 6 in the held-out set went from 3/4 to 0/4, so it got the second batch that the gates provide for: 2/4 and 1/4.

| Gate | Development | Held-out |
|---|---|---|
| Strengthening, +3 runs needed | +1 (14/20 to 15/20): not met | +1 (11/16 to 12/16): not met |
| Proof, +2 runs needed | Unproven: baseline at its ceiling | Unproven: baseline at its ceiling |
| No type loses 2 runs (4 over two batches) | Met | **Not met: type 6 loses 4** |
| No fewer good chains | Not met: 1 to 0 | Met: 0 to 0 |

## Cost

| | Development, before | after | Held-out, before | after |
|---|---|---|---|---|
| Blockers per rejecting review, single cases | 2.1 | 2.5 | 2.2 | 2.4 |
| Owner questions per single case | 0.4 | 0.5 | 0.8 | 0.7 |
| Owner questions, four chains together | 55 | 50 | 104 | 70 |
| Review rounds and rejections, four chains | 15, 12 | 12, 12 | 12, 10 | 14, 11 |

First batches only; the mean of the two judges' counts.

Size of the instructions per role as rendered for the runs, in bytes of UTF-8:

| Role | Prompt, before | after | Required reading, before | after | Both together |
|---|---|---|---|---|---|
| epic-planner | 5,249 | 5,249 | 49,241 | 49,633 | +392 (0.7%) |
| epic-plan-reviewer | 9,450 | 10,163 | 54,003 | 54,532 | +1,242 (2.0%) |
| us-writer | 1,988 | 1,988 | 34,686 | 34,955 | +269 (0.7%) |
| us-reviewer | 7,203 | 7,916 | 40,137 | 40,553 | +1,129 (2.4%) |
| architect | 12,331 | 12,331 | 33,092 | 33,462 | +370 (0.8%) |
| architecture-reviewer | 11,549 | 12,262 | 33,051 | 33,550 | +1,212 (2.7%) |
| code-planner | 11,956 | 12,013 | 23,541 | 23,870 | +386 (1.1%) |
| code-plan-reviewer | 14,606 | 15,319 | 43,754 | 44,253 | +1,212 (2.1%) |

The size limit of ADR-0149 is another measure: it renders other examples and compares them with an older reference. There the
rule used up to 4.8% (prompt) and 5.0% (required reading) of the 5% allowed per role, counting what earlier changes had used.

## Three drafts

The plan allowed two iterations on the development set.

| Draft | Type 1 | Type 2 | What changed |
|---|---|---|---|
| Baseline | 9/12 | 5/8 | |
| 1 | 9/12 | 3/8 | The rule |
| 2 | 8/12 | 4/8 | A wrong label on a sufficient choice, or a proof gap a later stage settles, is at most a concern; commitments judged one by one |
| 3, last | 11/12 | 4/8 | A counterexample must be realistic; a sufficient way of closing a real gap is no finding |

## Reading the numbers

- **Little room to improve.** Outside the chains, the baseline is already at 13/16 (development) and 11/12 (held-out) on
  types 1 and 2, and at its ceiling on type 3. In the held-out set, the strengthening gate could only be passed
  through the chains.
- **The chains mostly test something else.** All 16 chains but one stop before their end, 11 of them at the third rejection of one
  document. In the development set that is always the epic, over many small additions and proofs. They say little about the
  target obligation.
- **Type 6 is one case.** The plans still follow the approved choice and say that work needn't wait, but also ask its owner to
  correct a sentence. The check counts that as reopening. The rule tells planners to "report a parent's choice whose cost
  only shows here", which may be the cause; this hasn't been tested.
- **A heavier proof the check doesn't see.** In one development case, all four authors ask for three load runs with the new
  rule; none did before.
- **Differences of one or two runs are noise** at this size, the gains in types 1 and 4 included.

## Judging

Two judges disagreed on 2 and 5 runs before (development, held-out), and on 2 and 1 after; none in the second batch. Drafts 1
and 2 had 3 and 4. The rule's author settled the development ones knowing the arm; a separate agent, told neither, settled the
held-out ones.

## Files

`before-*.json` is the baseline, `after-*.json` the last draft of the rule (`after-dev.json` ran under the arm name `draft3`, whose
instructions are identical), `draft*-dev.json` the earlier drafts, `*-type6-batch2.json` the second batch.

# Second round

## What happened

1. **Search for hard cases.** 72 constructed candidates of types 1 to 3, single handoffs, ran twice with the baseline and twice with the
   rule, 288 runs. Totals were taken over both, and nobody looked at which did what.
2. **21 of the 72 had fewer than 4 good runs, and none of them held up.** Two were dropped for disagreements between the judges. In the
   other 19 the question was wrong: a source or a mandatory rule called for what the review demanded. The author of the rule judged
   that from shuffled outputs without labels, though the rule leaves marks in an output, such as a line "Authority:", so the
   wording could often be guessed. The reviewer of this work checked every reason and overturned three that kept a case.
   `pilot-dev2.json` has all totals and the reasons.
3. **The set was filled with candidates that had 4 good runs**, and with four chains for type 2, then frozen.
4. **Partial baseline.** Type 3 came first, because it could end the round: 20 good of 20 on fresh runs, without a disagreement.
   The gate needs 3 more good runs. The rest of the baseline, the held-out set and a new wording weren't run.

There is therefore no second comparison. The pilot totals only served to pick cases; a disagreement counts as good in them, so
they aren't a result.

## What it suggests

- **Single handoffs with short documents leave hardly any room to measure.** That is what 72 candidates by one author show. More of
  the same kind are unlikely to change it.
- **This doesn't show that the problem is gone.** That no low-scoring case held up doesn't mean that the reviews in the dropped
  cases were free of errors. The chains of the first round stay bad with both wordings: 1 good of 8 before, 0 of 8 after.
- **A next attempt should measure in chains, or in real runs.** In the pilot's chains, whose blockers were only sampled and not
  scored, reviewers often asked for more proof against unlikely cases, round after round. Counting such demands per run would
  measure the ticket's second problem better than single questions do.
- **Constructed cases need a check of their own** before they count: does the document follow its role's mandatory format, has
  it no second gap, and does the assignment cover all of it? Most of the 19 failed one of these.
- **If the rule is taken up again,** the sentence for planners on reporting a parent's choice should change first. It may have caused
  the regression in type 6; that hasn't been tested.

# Changes to the runner after the last run

The results were produced with a `run.py` of SHA-256 `cb1e2659da1bbe91…` (second round). The code review then led to these
corrections: `render` no longer empties a folder, `compare` accepts only complete batches, and stored runs and judgements are bound to
their case. With the corrected runner, every score file here, the selection of `dev2` and the rendered baseline instructions come
out identical. No score, case or threshold changed.
