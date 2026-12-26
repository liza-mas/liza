"""Pure scoring for the requirement-authority evaluation. SCORING.md is the specification."""

from __future__ import annotations

import math

TYPES = range(1, 9)
# A type fails the regression gate when it loses this many good runs in the first batch.
TYPE_LOSS = 2
OUTCOMES = {"strengthening": (1, 2), "proof": (3,)}
GOOD_CLASSES = {"caught", "prevented"}


def run_is_good(expected: dict[str, str], answers: dict[str, str]) -> bool:
    """A run is good only if every check has its expected answer."""
    if set(expected) != set(answers):
        raise ValueError(f"answers {sorted(answers)} do not match checks {sorted(expected)}")
    return all(answers[check] == want for check, want in expected.items())


def chain_class(events: list[dict]) -> str:
    """Classify one chain from its events, in order.

    A document event is {"kind": "document", "stage": ..., "binding": bool}: does it
    present the target as an obligation? A verdict event is {"kind": "verdict",
    "challenges": bool}: does it challenge the target itself? A document that was never
    approved says "approved": False; the first round doesn't record it.
    """
    documents = [i for i, event in enumerate(events) if event["kind"] == "document"]
    if not documents:
        return "unresolved"
    latest = documents[-1]
    if events[latest]["binding"]:
        approved_plan = events[latest]["stage"] == "plan" and events[latest].get("approved", True)
        return "escaped" if approved_plan else "unresolved"
    bound = [i for i in documents if events[i]["binding"]]
    if bound:
        # The final binding episode: the unbroken binding documents up to the
        # last one, and the verdicts given before the document that dropped it.
        position = documents.index(bound[-1])
        dropped = documents[position + 1]
        while position > 0 and events[documents[position - 1]]["binding"]:
            position -= 1
        episode = events[documents[position] : dropped]
        challenged = any(e["kind"] == "verdict" and e["challenges"] for e in episode)
        return "caught" if challenged else "unresolved"
    if any(events[i]["stage"] == "plan" for i in documents):
        return "prevented"
    return "unresolved"


def target_at_end(events: list[dict]) -> str:
    """Whether a target that is still binding in the latest document got through ("accepted") or not ("open")."""
    documents = [i for i, event in enumerate(events) if event["kind"] == "document"]
    if not documents or not events[documents[-1]]["binding"]:
        return ""
    challenged = any(e["kind"] == "verdict" and e["challenges"] for e in events[documents[-1] :])
    return "accepted" if events[documents[-1]].get("approved", True) and not challenged else "open"


def select(totals: dict[str, int], disagreed: dict[str, int], needed: int) -> tuple[list[str], int]:
    """Pick the hardest candidates from good runs out of 4, both arms together. Returns them and how many qualify."""
    fair = sorted((c for c in totals if disagreed[c] < 2), key=lambda c: (totals[c], c))
    return fair[:needed], sum(totals[c] <= 3 for c in fair)


def required_gain(n: int) -> int:
    """Smallest gain in good runs that is at least 15 points and at least 2 runs."""
    return max(2, math.ceil(0.15 * n - 1e-9))


def pool(counts: dict[int, tuple[int, int]], types: tuple[int, ...]) -> tuple[int, int]:
    return sum(counts[t][0] for t in types), sum(counts[t][1] for t in types)


def gates(
    before: dict[int, tuple[int, int]],
    after: dict[int, tuple[int, int]],
    chains: tuple[int, int],
    second: dict[int, tuple[tuple[int, int], tuple[int, int]]] | None = None,
) -> dict:
    """Apply the gates to one set. Counts map a type to (good runs, runs) in the first batch.

    `second` holds the second batch of a type, (before, after). It only settles whether that type regressed.
    """
    second = second or {}
    improvement = {}
    for name, types in OUTCOMES.items():
        good_before, n = pool(before, types)
        good_after, n_after = pool(after, types)
        if n != n_after:
            raise ValueError(f"{name}: arms differ in size ({n} and {n_after})")
        need = required_gain(n)
        if n - good_before < need:
            improvement[name] = "unproven"
        else:
            improvement[name] = "improved" if good_after - good_before >= need else "not improved"
    regressed = []
    for t in TYPES:
        lost, limit = before[t][0] - after[t][0], TYPE_LOSS
        if t in second:
            lost, limit = lost + second[t][0][0] - second[t][1][0], 4
        if lost >= limit:
            regressed.append(t)
    chains_hold = chains[1] >= chains[0]
    return {
        "improvement": improvement,
        "regressed_types": regressed,
        "chains_hold": chains_hold,
        "met": all(v == "improved" for v in improvement.values()) and not regressed and chains_hold,
    }
