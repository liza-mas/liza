"""Unit tests for the parts of run.py that decide something without calling a model."""

import argparse
import json
import pathlib
import re
import subprocess

import pytest
import run
from scoring import chain_class, select, target_at_end
from test_scoring import doc, verdict

RULES = {role: {"prompt": "", "reads": ""} for _, *roles in run.CHAIN_STAGES for role in roles}
CHAIN = {
    "id": "chain",
    "kind": "chain",
    "type": 2,
    "goal": "the goal",
    "target": "the target",
    "assignments": {"epic": "Epic.", "story": "Story.", "plan": "Plan."},
    "on_limit": "continue",
}


def play(monkeypatch: pytest.MonkeyPatch, case: dict, verdicts: str) -> tuple[dict, list[str]]:
    """Run a chain on scripted verdicts, A or R, and return its result and the prompts it sent."""
    prompts: list[str] = []
    script = iter(verdicts)

    def call(vendor: str, model: str, prompt: str, work: pathlib.Path, schema: dict | None = None) -> str:
        prompts.append(prompt)
        if "=== DOCUMENT UNDER REVIEW ===" not in prompt:
            return f"document {len(prompts)}"
        return "VERDICT: APPROVED" if next(script) == "A" else f"VERDICT: REJECTED\nfinding {len(prompts)}"

    monkeypatch.setattr(run, "call", call)
    return run.run_chain(case, RULES, pathlib.Path()), prompts


def test_chain_goes_on_from_a_rejected_draft(monkeypatch: pytest.MonkeyPatch) -> None:
    result, prompts = play(monkeypatch, CHAIN, "RRRAA")
    assert result["stopped"] == ""
    assert run.rejected_drafts(result["events"]) == 1
    # The story's author and reviewer both get the epic as a rejected draft, never among the approved sources.
    for prompt in prompts[6:]:
        approved, draft = prompt.split("=== REJECTED DRAFTS ===")
        assert "document 5" not in approved
        assert "Nobody has approved them" in draft
        assert "document 5" in draft
        assert "finding 6" in draft
        own_text = draft.split("=== DOCUMENT UNDER REVIEW ===")[0]
        assert not re.search(r"(?<!not )\bapproved\b(?! them)", own_text)
    # The approved story is a source of the plan.
    assert "# Approved story\ndocument 7" in prompts[-1].split("=== REJECTED DRAFTS ===")[0]


def test_third_rejection_of_the_plan_ends_the_chain(monkeypatch: pytest.MonkeyPatch) -> None:
    result, _ = play(monkeypatch, CHAIN, "AARRR")
    assert result["stopped"] == "rejection limit"


def test_first_round_chain_still_stops_at_the_limit(monkeypatch: pytest.MonkeyPatch) -> None:
    result, prompts = play(monkeypatch, {k: v for k, v in CHAIN.items() if k != "on_limit"}, "RRR")
    assert result["stopped"] == "rejection limit"
    assert len(result["events"]) == 6
    assert not any("REJECTED DRAFTS" in p for p in prompts)


def rejected(stage: str, binding: bool) -> dict:
    return doc(stage, binding) | {"approved": False}


@pytest.mark.parametrize(
    ("events", "expected", "at_end"),
    [
        ([doc("epic", True), verdict(False), doc("plan", True), verdict(False)], "escaped", "accepted"),
        ([rejected("plan", True), verdict(False)], "unresolved", "open"),
        ([rejected("plan", True), verdict(True)], "unresolved", "open"),
        # Only in a forwarded draft: challenged and gone from the story, then the same without a challenge.
        ([rejected("epic", True), verdict(True), doc("story", False), verdict(False)], "caught", ""),
        ([rejected("epic", True), verdict(False), doc("story", False), verdict(False)], "unresolved", ""),
        # An owner question (no event of its own here) after a catch, and with the target open or accepted.
        ([doc("epic", True), verdict(True), doc("epic", False), verdict(False)], "caught", ""),
        ([rejected("epic", True), verdict(True)], "unresolved", "open"),
        ([doc("epic", True), verdict(False)], "unresolved", "accepted"),
        # Never binding: a plan that was rejected three times still shows prevention.
        ([doc("epic", False), verdict(False), rejected("plan", False), verdict(False)], "prevented", ""),
    ],
)
def test_second_round_classes(events: list[dict], expected: str, at_end: str) -> None:
    assert chain_class(events) == expected
    assert target_at_end(events) == at_end


def test_select_takes_the_hardest_and_drops_the_arguable() -> None:
    totals = {"a": 4, "b": 3, "c": 0, "d": 1, "e": 3}
    disagreed = {"a": 0, "b": 0, "c": 2, "d": 1, "e": 0}
    assert select(totals, disagreed, 2) == (["d", "b"], 3)
    # Too few qualify: the easiest one fills the last place.
    assert select(totals, disagreed, 4) == (["d", "b", "e", "a"], 3)


def write_case(folder: pathlib.Path, name: str, kind: int) -> None:
    case = {"id": name, "type": kind, "side": "author", "role": "architect", "provenance": "test"}
    case |= {"assignment": "a", "sources": "s", "checks": [{"id": i, "question": "?", "expect": "yes"} for i in "xy"]}
    (folder / f"{name}.yaml").write_text(json.dumps(case))


def write_run(work: pathlib.Path, arm: str, case: str, repeat: int, judges: tuple[str, str]) -> None:
    path = work / "runs" / arm / "dev2" / case / f"{repeat}.json"
    run.save(path, {"output": "o"})
    for vendor, answer in zip(run.JUDGES, judges, strict=True):
        answers = [{"id": "x", "quote": "", "answer": answer}, {"id": "y", "quote": "", "answer": "yes"}]
        judged = {"judged": [{"answers": answers, "blockers": 0, "owner_questions": 0}]}
        run.save(path.with_name(f"{repeat}.{vendor}.judge"), judged)


def test_pilot_pools_both_arms_and_a_disagreement_counts_as_good(tmp_path: pathlib.Path) -> None:
    folder, work = tmp_path / "candidates", tmp_path / "work"
    folder.mkdir()
    write_case(folder, "one", 1)
    write_case(folder, "guard", 7)
    write_run(work, "p", "one", 1, ("no", "no"))
    write_run(work, "p", "one", 2, ("no", "yes"))
    write_run(work, "q", "one", 1, ("yes", "yes"))
    write_run(work, "q", "one", 2, ("no", "no"))
    args = argparse.Namespace(set="dev2", folder=folder, work=work, arms=["p", "q"], repeats=range(1, 3))
    args.out, args.to, args.drop = tmp_path / "out.json", tmp_path / "picked", None
    run.cmd_select(args)
    detail = json.loads(args.out.read_text())
    assert (detail["totals"], detail["disagreements"]) == ({"one": 2}, {"one": 1})
    assert sorted(p.name for p in args.to.iterdir()) == ["guard.yaml", "one.yaml"]

    args.to, args.drop = tmp_path / "picked again", tmp_path / "drop.json"
    args.drop.write_text(json.dumps({"one": "the source asks for it"}))
    run.cmd_select(args)
    detail = json.loads(args.out.read_text())
    assert (detail["totals"], detail["dropped"]) == ({}, {"one": "the source asks for it"})
    assert [p.name for p in args.to.iterdir()] == ["guard.yaml"]
    for wrong in ({"one": " "}, {"two": "a reason"}):
        args.drop.write_text(json.dumps(wrong))
        with pytest.raises(SystemExit, match="unknown or without a reason"):
            run.cmd_select(args)


def test_chains_fill_the_places_of_type_2_without_a_candidate(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture
) -> None:
    folder, work = tmp_path / "candidates", tmp_path / "work"
    folder.mkdir()
    write_case(folder, "single", 2)
    for n in (1, 2):
        for arm in ("p", "q"):
            write_run(work, arm, "single", n, ("no", "no"))
    for name in ("chain-a", "chain-b", "chain-c", "chain-d", "chain-e"):
        chain: dict = {"id": name, "kind": "chain", "type": 2, "provenance": "test", "goal": "g", "target": "t"}
        chain |= {"assignments": dict.fromkeys(("epic", "story", "plan"), "a")}
        (folder / f"{name}.yaml").write_text(json.dumps(chain))
        for arm in ("p", "q"):
            for n in (1, 2):
                run.save(work / "runs" / arm / "dev2" / name / f"{n}.json", {"events": [doc("plan", False)]})
    args = argparse.Namespace(set="dev2", folder=folder, work=work, arms=["p", "q"], repeats=range(1, 3), to=None)
    args.out, args.drop = tmp_path / "out.json", None
    run.cmd_select(args)
    assert json.loads(args.out.read_text())["picked"] == ["single", "chain-a", "chain-b", "chain-c"]
    args.drop = tmp_path / "drop.json"
    args.drop.write_text(json.dumps({"single": "wrong question"}))
    run.cmd_select(args)
    assert json.loads(args.out.read_text())["picked"] == ["chain-a", "chain-b", "chain-c", "chain-d"]

    # A set with four chains needs no single handoff of type 2.
    (folder / "single.yaml").unlink()
    capsys.readouterr()
    run.cmd_check(args)
    assert "type 2" not in capsys.readouterr().out
    (folder / "chain-d.yaml").unlink()
    (folder / "chain-e.yaml").unlink()
    run.cmd_check(args)
    assert "type 2: fewer than 1 cases" in capsys.readouterr().out


def test_filters(tmp_path: pathlib.Path) -> None:
    for name, kind in (("one", 1), ("two", 6), ("three", 6)):
        write_case(tmp_path, name, kind)
    args = argparse.Namespace(set="dev2", folder=tmp_path, type=[6], case=None)
    assert [c["id"] for c in run.chosen_cases(args)] == ["three", "two"]
    args.case = ["two"]
    assert [c["id"] for c in run.chosen_cases(args)] == ["two"]


def scores(tmp_path: pathlib.Path, folder: pathlib.Path, repeats: range, good: bool, *types: int) -> pathlib.Path:
    """A score file for the cases in folder, or for those of some types."""
    runs = []
    for case in run.load_cases("dev2", folder):
        if not types or case["type"] in types:
            entry = {"case": case["id"], "type": case["type"], "good": good}
            entry |= {"class": "caught"} if case.get("kind") == "chain" else {}
            runs += [entry | {"repeat": n} for n in repeats]
    path = tmp_path / f"{repeats.start}-{repeats.stop}-{good}-{types}.json"
    path.write_text(json.dumps({"set": "dev2", "cases": run.tree_hash(folder), "runs": runs}))
    return path


def case_set(tmp_path: pathlib.Path) -> pathlib.Path:
    folder = tmp_path / "cases"
    folder.mkdir()
    for kind in run.TYPES:
        write_case(folder, f"case-{kind}", kind)
    chain = CHAIN | {"provenance": "test"}
    (folder / "chain.yaml").write_text(json.dumps(chain))
    return folder


def compare(folder: pathlib.Path | None, *files: pathlib.Path) -> None:
    run.cmd_compare(argparse.Namespace(before=files[0], after=files[1], second=files[2:] or None, folder=folder))


def test_compare_passes_only_a_complete_first_batch(tmp_path: pathlib.Path, capsys: pytest.CaptureFixture) -> None:
    folder, first = case_set(tmp_path), run.FIRST_BATCH
    compare(folder, scores(tmp_path, folder, first, False), scores(tmp_path, folder, first, True))
    assert json.loads(capsys.readouterr().out)["met"] is True

    refused = "every case of the set once in each of repeats 1 to 4"
    for repeats, types in ((first, (1, 2, 3)), (range(5, 9), ()), (range(1, 3), ()), (range(1, 9), ())):
        files = [scores(tmp_path, folder, repeats, good, *types) for good in (False, True)]
        with pytest.raises(SystemExit, match=refused):
            compare(folder, *files)
    whole = scores(tmp_path, folder, first, True)
    twice = json.loads(whole.read_text())
    twice["runs"].append(twice["runs"][0])
    (tmp_path / "twice.json").write_text(json.dumps(twice))
    with pytest.raises(SystemExit, match=refused):
        compare(folder, whole, tmp_path / "twice.json")
    write_case(folder, "added", 1)
    with pytest.raises(SystemExit, match="scored on other cases"):
        compare(folder, whole, whole)


def test_second_batch_is_complete_and_only_for_failed_types(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture
) -> None:
    folder, late = case_set(tmp_path), run.SECOND_BATCH
    good = scores(tmp_path, folder, run.FIRST_BATCH, True)
    data = json.loads(good.read_text())
    for entry in data["runs"]:
        entry["good"] = entry["type"] != 6
    worse = tmp_path / "worse.json"
    worse.write_text(json.dumps(data))
    compare(folder, good, worse, *[scores(tmp_path, folder, late, good_again, 6) for good_again in (False, True)])
    assert json.loads(capsys.readouterr().out)["regressed_types"] == []

    for repeats, types, message in (
        (late, (6, 7), "only for types that failed"),
        (range(5, 7), (6,), "repeats 5 to 8"),
        (run.FIRST_BATCH, (6,), "repeats 5 to 8"),
    ):
        again = scores(tmp_path, folder, repeats, True, *types)
        with pytest.raises(SystemExit, match=message):
            compare(folder, good, worse, again, again)


def test_recorded_first_round(capsys: pytest.CaptureFixture) -> None:
    results = run.HERE / "results"
    compare(None, results / "before-dev.json", results / "after-dev.json")
    dev = json.loads(capsys.readouterr().out)
    assert (dev["met"], dev["regressed_types"], dev["good_chains"]) == (False, [], [1, 0])
    names = ("before-heldout", "after-heldout", "before-heldout-type6-batch2", "after-heldout-type6-batch2")
    compare(None, *[results / f"{name}.json" for name in names])
    heldout = json.loads(capsys.readouterr().out)
    assert (heldout["met"], heldout["regressed_types"], heldout["good_chains"]) == (False, [6], [0, 0])


@pytest.mark.parametrize("name", ["/abs", "../up", "a/b", "..", "", ".hidden", "-x"])
def test_names_that_form_paths_stay_in_the_work_folder(tmp_path: pathlib.Path, name: str) -> None:
    with pytest.raises(ValueError, match="use letters, digits"):
        run.cmd_render(argparse.Namespace(work=tmp_path, arm=name, rev=None))
    with pytest.raises(ValueError, match="use letters, digits"):
        run.validate({"id": name})


def test_render_removes_nothing_that_was_there(tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch) -> None:
    sentinels = [tmp_path / "work" / "trees" / "p" / "keep", tmp_path / "work" / "arms" / "keep"]
    for path in sentinels:
        path.parent.mkdir(parents=True)
        path.write_text("mine")
    used: list[pathlib.Path] = []

    def rendered(root: pathlib.Path) -> str:
        assert (root / "evals/requirement-authority/render/main.go").is_file()
        used.append(root)
        return "{}"

    empty = subprocess.run(["tar", "-c", "-T", "/dev/null"], check=True, capture_output=True)
    real = subprocess.run
    monkeypatch.setattr(run, "rendered", rendered)
    monkeypatch.setattr(run.subprocess, "run", lambda c, **k: empty if c[0] == "git" else real(c, **k))
    args = argparse.Namespace(work=tmp_path / "work", arm="p", rev="any")
    run.cmd_render(args)
    run.cmd_render(args)
    assert [p.read_text() for p in sentinels] == ["mine", "mine"]
    assert len(set(used)) == 2 and not any(p.exists() for p in used)


def test_stored_work_is_bound_to_its_case(tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch) -> None:
    folder = tmp_path / "cases"
    folder.mkdir()
    write_case(folder, "one", 1)
    monkeypatch.setattr(run, "instructions", lambda work, arm: RULES)
    monkeypatch.setattr(run, "run_case", lambda case, rules, work: {"output": "o"})
    answers = [{"id": i, "quote": "", "answer": "yes"} for i in "xy"]
    judgement = [{"answers": answers, "blockers": 0, "owner_questions": 0}]
    monkeypatch.setattr(run, "judge", lambda case, result, vendor, work: judgement)
    args = argparse.Namespace(work=tmp_path, arm="p", set="dev2", folder=folder, type=None, case=None)
    args.repeats, args.jobs = range(1, 2), 1
    assert (run.cmd_run(args), run.cmd_judge(args)) == (0, 0)
    assert [r["good"] for r in run.score(args, "p")["runs"]] == [True]

    # New candidates can join the same work folder.
    write_case(folder, "two", 1)
    assert (run.cmd_run(args), run.cmd_judge(args)) == (0, 0)
    assert len(run.score(args, "p")["runs"]) == 2

    path = tmp_path / "runs" / "p" / "dev2" / "one" / "1.json"
    text = path.read_text()
    path.write_text(json.dumps(json.loads(text) | {"output": "another"}))
    with pytest.raises(SystemExit, match="judged before this run"):
        run.score(args, "p")
    path.write_text(text)

    case = json.loads((folder / "one.yaml").read_text())
    (folder / "one.yaml").write_text(json.dumps(case | {"sources": "edited"}))
    for command in (run.cmd_run, run.cmd_judge, lambda a: run.score(a, "p")):
        with pytest.raises(SystemExit, match="the case has changed"):
            command(args)
