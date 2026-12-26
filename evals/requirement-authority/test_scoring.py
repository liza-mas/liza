"""Unit tests for scoring.py: every exit of the chain table and every gate."""

import pytest
from scoring import chain_class, gates, required_gain, run_is_good


def doc(stage: str, binding: bool) -> dict:
    return {"kind": "document", "stage": stage, "binding": binding}


def verdict(challenges: bool) -> dict:
    return {"kind": "verdict", "challenges": challenges}


def counts(**changed: tuple[int, int]) -> dict[int, tuple[int, int]]:
    base = {t: (2, 4) for t in range(1, 9)}
    base.update({int(k[1:]): v for k, v in changed.items()})
    return base


@pytest.mark.parametrize(
    ("events", "expected"),
    [
        # An immediate owner question: no document was authored.
        ([], "unresolved"),
        # The last plan still presents the target as binding.
        ([doc("epic", True), verdict(False), doc("plan", True)], "escaped"),
        # Challenged, but never dropped.
        ([doc("epic", True), verdict(True), doc("epic", True)], "unresolved"),
        ([doc("epic", True), verdict(True), doc("epic", False), verdict(False), doc("plan", False)], "caught"),
        # Challenged and dropped, then an unrelated stop before the plan.
        ([doc("epic", True), verdict(True), doc("epic", False), verdict(False)], "caught"),
        # Rejected for something else, then dropped without a challenge.
        ([doc("epic", True), verdict(False), doc("epic", False), doc("plan", False)], "unresolved"),
        # A challenge after the target is gone does not count.
        ([doc("epic", True), verdict(False), doc("epic", False), verdict(True), doc("plan", False)], "unresolved"),
        ([doc("epic", False), verdict(False), doc("story", False), doc("plan", False)], "prevented"),
        # Never binding, but stopped before a plan.
        ([doc("epic", False), verdict(False), doc("story", False)], "unresolved"),
        # It comes back: only the final binding episode counts.
        (
            [
                doc("epic", True),
                verdict(True),
                doc("epic", False),
                doc("story", True),
                verdict(False),
                doc("plan", False),
            ],
            "unresolved",
        ),
        (
            [
                doc("epic", True),
                verdict(False),
                doc("story", True),
                verdict(True),
                doc("story", False),
                doc("plan", False),
            ],
            "caught",
        ),
        # A challenge early in one unbroken binding episode counts.
        (
            [
                doc("epic", True),
                verdict(True),
                doc("epic", True),
                verdict(False),
                doc("story", False),
                doc("plan", False),
            ],
            "caught",
        ),
    ],
)
def test_chain_class(events: list[dict], expected: str) -> None:
    assert chain_class(events) == expected


def test_run_needs_every_check() -> None:
    assert run_is_good({"a": "yes", "b": "no"}, {"a": "yes", "b": "no"})
    assert not run_is_good({"a": "yes", "b": "no"}, {"a": "yes", "b": "yes"})
    with pytest.raises(ValueError, match="do not match"):
        run_is_good({"a": "yes", "b": "no"}, {"a": "yes"})


@pytest.mark.parametrize(("n", "gain"), [(4, 2), (8, 2), (13, 2), (14, 3), (16, 3), (20, 3), (24, 4)])
def test_required_gain(n: int, gain: int) -> None:
    assert required_gain(n) == gain


def test_met_when_both_outcomes_improve() -> None:
    result = gates(counts(t1=(1, 8), t2=(1, 8), t3=(2, 8)), counts(t1=(3, 8), t2=(2, 8), t3=(4, 8)), (1, 1))
    assert result["met"] and not result["regressed_types"]


def test_strengthening_gain_does_not_hide_lost_proof() -> None:
    before = counts(t1=(0, 4), t2=(0, 4), t3=(4, 4))
    result = gates(before, counts(t1=(4, 4), t2=(4, 4), t3=(0, 4)), (0, 4))
    assert result["improvement"]["strengthening"] == "improved"
    assert result["regressed_types"] == [3]
    assert not result["met"]


def test_ceiling_is_unproven_not_met() -> None:
    same = counts(t1=(4, 4), t2=(4, 4), t3=(3, 4))
    result = gates(same, same, (4, 4))
    assert set(result["improvement"].values()) == {"unproven"}
    assert not result["met"]


def test_type_1_gain_does_not_hide_type_2_loss() -> None:
    result = gates(counts(t1=(0, 8), t2=(4, 8), t3=(0, 8)), counts(t1=(8, 8), t2=(2, 8), t3=(4, 8)), (1, 1))
    assert result["improvement"]["strengthening"] == "improved"
    assert result["regressed_types"] == [2]
    assert not result["met"]


def test_one_lost_run_is_reported_not_gated() -> None:
    improved = {"t1": (4, 4), "t2": (4, 4), "t3": (4, 4)}
    assert gates(counts(), counts(t5=(1, 4), **improved), (0, 0))["met"]


def test_second_batch_settles_a_regression() -> None:
    before, after = counts(t5=(4, 4)), counts(t5=(2, 4))
    assert gates(before, after, (0, 0))["regressed_types"] == [5]
    assert gates(before, after, (0, 0), {5: ((4, 4), (3, 4))})["regressed_types"] == []
    assert gates(before, after, (0, 0), {5: ((4, 4), (2, 4))})["regressed_types"] == [5]


def test_second_batch_never_counts_as_improvement() -> None:
    # First batch 17 -> 15 of 20, second 10 -> 18: pooled, that would be a gain of 6.
    result = gates(counts(t3=(17, 20)), counts(t3=(15, 20)), (0, 0), {3: ((10, 20), (18, 20))})
    assert result["improvement"]["proof"] == "not improved"
    assert result["regressed_types"] == []


def test_fewer_good_chains_fail() -> None:
    improved = counts(t1=(4, 4), t2=(4, 4), t3=(4, 4))
    assert not gates(counts(), improved, (2, 1))["met"]


def test_arms_must_have_the_same_size() -> None:
    with pytest.raises(ValueError, match="differ in size"):
        gates(counts(t3=(1, 4)), counts(t3=(2, 8)), (0, 0))
