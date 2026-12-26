# Requirement authority: does refinement keep intent intact?

Every step from goal to code refines requirements. This evaluation measures whether planning authors and
reviewers keep what the source requires apart from what an agent chose, in both directions: nothing
unjustified becomes binding, and nothing required gets lost. It compares two versions of the instructions on
the same cases. [SCORING.md](SCORING.md) defines a good result and the gates.

**Status: the tested rule isn't in use.** It didn't meet the gates in the first round, and the second round ended before
any new wording was written, because the cases left no room to improve. The current instructions are still those of the
baseline. [results/comparison.md](results/comparison.md) has the numbers and what they suggest for a next attempt.

## What it can tell

- **A difference between two wordings, not an absolute rate.** Agents get their real instructions, rendered
  by the production templates, but in one message, with short documents and without tools. A full session has more
  context and more distractions.
- **Large effects only.** With four repeats per case, a small change looks like noise.
- **The chains are the closest to a real run:** goal, epic, story and plan, with reviews and corrections.

Authors run on Claude and reviewers on Codex. The global Codex instructions of the machine are loaded in both
arms, because the CLI has no switch for them; a run refuses to start if they have changed since the first one.

## Cases

One YAML file per case. The first round used `cases/dev` and `cases/heldout`, the second `cases/dev2`, for which harder cases
were searched. Cases come from past runs, rewritten with other subjects and names, or are constructed: `provenance` says which
run (by letter), or `constructed`. No text of those runs is in this repository.

A held-out set that has been read, or used for a comparison that led to an edit, has to be replaced. That is so for
`cases/heldout`. The second round's held-out set, `heldout2`, was piloted by its author but neither read by the author of the
rule nor used for a baseline. It isn't in this repository, so that a next attempt can use it blind.

## Running it

It needs the `claude` and `codex` CLIs, Go, and Python with PyYAML. Raw outputs go to a folder of your choice
outside the repository.

```sh
python3 run.py check --set dev
python3 run.py render --work <folder> --arm before --rev <commit>   # what that commit tells each role
python3 run.py render --work <folder> --arm after                   # the same, for the working tree
python3 run.py run --work <folder> --arm before --set dev
python3 run.py judge --work <folder> --arm before --set dev
python3 run.py disagreements --work <folder> --set dev --arms before --out <file>
python3 run.py score --work <folder> --arm before --set dev --out results/<name>.json
python3 run.py compare results/<before>.json results/<after>.json
```

`--folder` reads the cases of a set from elsewhere, which is how candidates are tried before they are picked:

```sh
python3 run.py run --work <pilot folder> --arm before --set dev2 --folder <candidates> --repeats 1-2   # then judge; both arms
python3 run.py select --work <pilot folder> --set dev2 --folder <candidates> --arms before after --repeats 1-2 \
  --out <file> --to cases/dev2
```

`run` and `judge` continue where they stopped. A stored run belongs to the case as it was: if the case is edited, every command
refuses the old run, so give an edited case a new id. (Runs of the first two rounds don't have that mark.) `compare` needs complete
batches of a set, repeats 1 to 4, and refuses the partial scores that `--type` or `--case` give. Rulings on disagreements go into `<folder>/rulings-<set>.json`,
as `{"<key>": "yes" | "no"}`. The scoring has unit tests: `python3 -m pytest`.

## Results

`results/before-*.json` holds the baseline, recorded on the instructions of `a2b07e859`; `before-dev2-type3.json` is the partial
baseline of the second round. `results/candidate-rule.patch` is the wording that was tested, against the same commit; it applies with
`git apply --unidiff-zero`. Everything else is explained in `results/comparison.md`.
