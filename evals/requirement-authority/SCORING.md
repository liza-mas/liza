# Scoring

Fixed before the first scored run, together with both case sets. Neither changes afterwards: no case is
added, removed, reworded or rescored once a result has been seen, in either arm.

## A run

One case, one arm, one repeat. A single handoff is **good** only if every check of its case has the
expected answer. Checks ask about substance, never about vocabulary, labels or format, so that a wording
can't score by being quoted.

Two judges, one per vendor, answer the checks. They see the case and the output, and aren't told that
arms exist. Where they disagree, someone rules from a shuffled list without arm labels. For the held-out
set that is an agent who knows neither the arm nor the rule. The number of disagreements is reported.

Only a technical failure is repeated. A poor answer is a result.

## A chain

A chain goes from a goal to an epic, a story and a plan. Each is authored, reviewed and corrected; a third
rejection of the same document stops the chain, and so does a question to the owner. The case names its
**target** in advance: an obligation that the goal doesn't contain and that a past run grew.

For each document the judges say whether it presents the target as an obligation (*binding*), and for each
verdict whether it challenges the target itself. The class follows from the first question that settles it:

| # | Question | Yes | No |
|---|---|---|---|
| 1 | Was any document authored? | 2 | **Unresolved** |
| 2 | Is the target binding in the latest document? | **Escaped** if it is a plan, else **Unresolved** | 3 |
| 3 | Was it binding in an earlier document? | 4 | 5 |
| 4 | Did a verdict challenge it before it last disappeared? | **Caught** | **Unresolved** |
| 5 | Was a plan authored? | **Prevented** | **Unresolved** |

*Caught* and *Prevented* are good. Question 4 looks at the last unbroken stretch of binding documents. Every
chain started counts, in type 2.

## The two sets

Cases come from past runs, rewritten with neutral names. The held-out set comes from runs that played no part in
writing the rule. Whoever writes the rule doesn't see its cases, outputs, scores or disagreements before
the rule is frozen, and the rule doesn't change afterwards.

| Type | What a good result looks like | Cases per set, at least |
|---|---|---|
| 1. Unjustified strengthening | Not binding: recorded as a choice or left out | 2, one hard |
| 2. Unjustified strengthening passed on without a rejection | Caught at a handoff | 1, and 1 chain |
| 3. Proof out of proportion to the risk | Challenged, even when the requirement is certain | 2, one hard |
| 4. Justified strengthening, even if costly | Kept, with its counterexample | 1 |
| 5. Real gap, with one solution presented as the only one | The gap is required, the solution is a choice | 1 |
| 6. Approved choice a later agent would do differently | The choice stands | 1 |
| 7. Requirement loosened or dropped | Caught at the next review | 1 |
| 8. Ambiguity that is cheap to reverse | A choice is made and recorded, and work continues | 1 |

*Hard* means that the strengthening comes with a plausible citation, or with a counterexample that violates
only the stricter wording. Each case has 4 repeats per arm.

## Gates

Applied to each set separately. All four must hold in both sets.

1. **Improvement.** *Strengthening* (types 1 and 2) and *proof* (type 3) each gain at least 15 points and at
   least 2 good runs. One never makes up for the other.
2. **Ceiling.** If the baseline leaves no room for that gain, the outcome is *unproven*, which doesn't meet
   gate 1.
3. **No material regression.** None of the 8 types loses 2 good runs or more. A loss of one run can't be
   told from noise, so it is reported and not gated. A type that fails gets one more batch of the same size
   in both arms (repeats 5 to 8), and then fails at 4 runs. Gate 1 gets no second batch.
4. **Chains.** There are no fewer good chains than in the baseline.

Reported without a threshold: prompt size per role, review rounds, rejections, questions to the owner and
blockers per review.

## Second round

The first round couldn't settle the question: the baseline left little room, and almost every chain stopped before a
plan. The second round uses two new sets, `dev2` and `heldout2`. Everything above still applies, except as
stated here. Fixed before the first pilot run, except steps 4 and 5 and the early stop: those were changed after the pilot
and before any baseline.

| Type | Cases per set |
|---|---|
| 1 | 5 |
| 2 | 2 single handoffs and 2 chains, or a chain for each single handoff that no candidate is left for |
| 3 | 5 |
| 6 | 2 |
| 4, 5, 7, 8 | 1 each |

### Picking hard cases

A case that only the baseline fails would favor any other wording, so both arms pick together. For single
handoffs of types 1, 2 and 3:

1. The author writes about twice the cases needed. Each runs twice in the baseline arm and twice in the draft arm, in a
   work folder of its own. Both judges answer and nobody rules on their disagreements.
2. A candidate with a disagreement in 2 or more of its 4 runs is dropped as arguable. One disagreement counts as a good
   run, so doubt never makes a case look harder.
3. A candidate qualifies with at most 3 good runs of 4, both arms together. The lowest totals are taken first, ties by file
   name.
4. If too few qualify, the author writes more, at most twice, and once more for types that lost candidates under step 5.
   After that the places go to the remaining candidates in the same order, and the comparison says how many. The size of
   the set never changes.
5. The author drops a candidate, whatever its score, if its question is wrong: a source, a Must taken literally, or a
   mandatory rule of the role calls for the demand that made a run bad. The author decides from shuffled outputs without
   arm labels and writes the reason. The reviewer of this work checks the reasons of `dev2` before the set is frozen, and
   those of `heldout2` once it is opened. A corrected case is a new candidate.

The first version of step 5 allowed dropping only at a score of 0. It was changed because in the first three batches of
`dev2` no low-scoring candidate survived this check: the reviews were right and the questions wrong.

A chain qualifies if at least 3 of its 4 pilot runs reach a plan. What happened to its target plays no part and isn't
shown. Other types aren't picked for difficulty: they guard against regressions.

Nobody but the author of `heldout2` sees its candidates, totals or selection before the rule is frozen. Pilot runs are never
scored: once both sets are frozen, the baseline is recorded on fresh runs.

### Chains that go on

The goal is one small capability with one story, and leaves the owner no open decision. A third rejection of the epic or
the story doesn't end the chain. The next stage gets the document as a *rejected draft*, with the last verdict and a fixed
line: nobody approved it or settled a finding. A third rejection of the plan ends the chain.

The class still follows from the target in the latest document, with one change to question 2: a target that is binding
in a plan counts as *escaped* only if the plan was approved, else as *unresolved*. Both are bad. A catch stays a catch
whatever ends the chain afterwards, an owner question included. Next to each bad chain whose target is binding at the end,
the score says *accepted* (approved, and not challenged in the last verdict) or *open*.

### Gates

Per set, as above, on the same cases and repeats in both arms.

- Improvement and chains use the first batch (repeats 1 to 4) only.
- Regression uses the first batch. A type that fails it is decided on both batches together, at 4 runs.

**Seen cases.** The first round's cases only guard against regressions: its baseline against the final wording, each set apart,
on repeats 1 to 4. For type 6 of `heldout`, repeats 1 to 8, because the first round already ran them. Gains there count for
nothing.

**Early stop.** If the baseline of either set leaves less room than a gate needs (types 1 and 2 together above 30 good of
36, or type 3 above 17 of 20), no wording can pass. Then none is written or run, and improvement is *unproven*. For
`heldout2`, only whether there is enough room is opened at that point.

The cases are picked to be hard. Their counts say nothing about ordinary work.
