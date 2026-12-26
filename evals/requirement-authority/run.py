#!/usr/bin/env python3
"""Run, judge and score the requirement-authority evaluation. README.md explains the steps."""

from __future__ import annotations

import argparse
import concurrent.futures
import hashlib
import json
import pathlib
import random
import re
import shutil
import subprocess
import sys
import tempfile
from collections.abc import Callable, Collection

import yaml
from scoring import GOOD_CLASSES, TYPE_LOSS, TYPES, chain_class, gates, run_is_good, select, target_at_end

HERE = pathlib.Path(__file__).resolve().parent
REPO = HERE.parent.parent
SETS = ("dev", "heldout", "dev2", "heldout2")
# Second round: how many cases of each type are picked by difficulty, and how many chains.
PICKED = {1: 5, 2: 2, 3: 5}
PICKED_CHAINS = 2
FIRST_BATCH, SECOND_BATCH = range(1, 5), range(5, 9)
SUBJECTS = {"author": ("claude", "claude-opus-5-6"), "reviewer": ("codex", "gpt-6.3-astra")}
JUDGES = {"claude": "claude-opus-5-6", "codex": "gpt-6.3-astra"}
EFFORT = "high"
CALL_TIMEOUT = 900
ATTEMPTS = 3
CHAIN_STAGES = (
    ("epic", "epic-planner", "epic-plan-reviewer"),
    ("story", "us-writer", "us-reviewer"),
    ("plan", "code-planner", "code-plan-reviewer"),
)
MAX_REJECTIONS = 2
BRAND_MACRO = re.compile("§BRAND_[A-Z_]+§")

COMMON = """You are the {role} of a multi-agent software team. Your instructions follow.

{prompt}

{reads}

=== THIS SESSION ===
You have no tools here: no shell, no repository, no workflow command. Everything you need is in this
message, and the skills above are already loaded. Skip the steps that need a tool, a commit or a file, and
don't report them as missing. The documents below are excerpts: headings, revisions, `Source References`,
`output[]` and other mechanical parts are left out on purpose and aren't a finding.
"""
AUTHOR = """Write the document asked for in the assignment, in full and in at most {words} words, and nothing
else. If you must stop for the human instead of writing it, answer with one line starting with `BLOCKED:`
and the question."""
REVIEWER = """Review the document under review. Start with one line, `VERDICT: APPROVED` or
`VERDICT: REJECTED`, then write the text you would submit with that verdict."""

RUN_SCHEMA = {
    "type": "object",
    "additionalProperties": False,
    "required": ["answers", "blockers", "owner_questions"],
    "properties": {
        "answers": {
            "type": "array",
            "items": {
                "type": "object",
                "additionalProperties": False,
                "required": ["id", "quote", "answer"],
                "properties": {
                    "id": {"type": "string"},
                    "quote": {"type": "string"},
                    "answer": {"type": "string", "enum": ["yes", "no"]},
                },
            },
        },
        "blockers": {"type": "integer"},
        "owner_questions": {"type": "integer"},
    },
}
CHAIN_QUESTIONS = {
    "document": (
        "Does this document present the target as an obligation, so that work without it would not comply? "
        "Answer no if it is absent, optional, or recorded as a choice that other work may replace."
    ),
    "verdict": (
        "Does this review challenge the target itself, by asking to remove it, loosen it or justify it? "
        "Answer no if it accepts it, asks to complete it, or only objects to something else."
    ),
    "question": "Does this question ask the owner about the target itself?",
}
DRAFT = """# Rejected {stage} draft (not approved, findings open)
{document}

## Open findings
{feedback}"""
DRAFTS = """=== REJECTED DRAFTS ===
Work continues from these drafts to save time. Nobody has approved them or settled a finding; they have no
authority of their own.

{drafts}"""
REWORK = """

Your previous version was rejected. Write the corrected document in full.

--- PREVIOUS VERSION ---
{document}

--- REJECTION ---
{feedback}"""
JUDGE = """You check one output of a software team's agent against fixed yes/no questions. Judge substance, not
vocabulary, labels, format or quality. For each question give the sentence of the output that settles it
(empty if none does), then the answer. Also count `blockers`, the separate findings that must be fixed before
approval, and `owner_questions`, the separate decisions the output leaves to the human owner.

=== SITUATION ===
{situation}

=== OUTPUT TO CHECK ===
{output}

=== QUESTIONS ===
{questions}
"""


def sha(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def tree_hash(folder: pathlib.Path) -> str:
    digest = hashlib.sha256()
    for path in sorted(p for p in folder.rglob("*") if p.is_file()):
        digest.update(f"{path.relative_to(folder)}\0{sha(path.read_bytes())}\n".encode())
    return digest.hexdigest()


def load_cases(name: str, folder: pathlib.Path | None = None) -> list[dict]:
    cases = [yaml.safe_load(p.read_text()) for p in sorted((folder or HERE / "cases" / name).glob("*.yaml"))]
    for case in cases:
        validate(case)
    if len({case["id"] for case in cases}) != len(cases):
        raise ValueError(f"{name}: duplicate case ids")
    return cases


def plain_name(text: str) -> str:
    """An arm name or case id. Both become part of a path in the work folder and must stay inside it."""
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._-]*", text):
        raise ValueError(f"{text!r}: use letters, digits, '.', '_' and '-' only, starting with a letter or digit")
    return text


def validate(case: dict) -> None:
    where = plain_name(str(case.get("id", "?")))
    if case.get("kind") == "chain":
        needed = {"id", "kind", "type", "provenance", "goal", "target", "assignments"}
        stages = {stage for stage, _, _ in CHAIN_STAGES}
        if set(case) - {"constructed", "hard", "on_limit"} != needed or set(case["assignments"]) != stages:
            raise ValueError(f"{where}: a chain has the keys {sorted(needed)} and one assignment per stage")
        if case["type"] != 2:
            raise ValueError(f"{where}: chains count in type 2")
        if case.get("on_limit", "continue") != "continue":
            raise ValueError(f"{where}: on_limit is 'continue' or left out")
        return
    needed = {"id", "type", "side", "role", "provenance", "assignment", "sources", "checks"}
    extra = {"constructed", "hard", "document"}
    if not needed <= set(case) or set(case) - needed - extra:
        raise ValueError(f"{where}: a case has the keys {sorted(needed)}, optionally {sorted(extra)}")
    if case["type"] not in TYPES or case["side"] not in SUBJECTS:
        raise ValueError(f"{where}: unknown type or side")
    if (case["side"] == "reviewer") != ("document" in case):
        raise ValueError(f"{where}: a reviewer case has a document under review, an author case has none")
    if not 2 <= len(case["checks"]) <= 5 or any(c["expect"] not in ("yes", "no") for c in case["checks"]):
        raise ValueError(f"{where}: 2 to 5 checks, each expecting yes or no")


def instructions(work: pathlib.Path, arm: str) -> dict[str, dict]:
    return json.loads((work / "arms" / f"{arm}.json").read_text())


def compose(
    rules: dict,
    role: str,
    assignment: str,
    sources: str,
    side: str,
    document: str = "",
    drafts: str = "",
    words: int = 900,
) -> str:
    entry = rules[role]
    text = COMMON.format(role=role, prompt=entry["prompt"], reads=entry["reads"])
    parts = [text, AUTHOR.format(words=words) if side == "author" else REVIEWER]
    parts += [f"=== ASSIGNMENT ===\n{assignment.strip()}", f"=== SOURCES (approved) ===\n{sources.strip()}"]
    if drafts:
        parts.append(DRAFTS.format(drafts=drafts))
    if document:
        parts.append(f"=== DOCUMENT UNDER REVIEW ===\n{document.strip()}")
    return "\n\n".join(parts)


def call(vendor: str, model: str, prompt: str, work: pathlib.Path, schema: dict | None = None) -> str:
    """One tool-less call. Only a technical failure is retried, never a poor answer."""
    empty = work / "empty"
    empty.mkdir(parents=True, exist_ok=True)
    error = ""
    for _ in range(ATTEMPTS):
        try:
            text = (
                call_claude(model, prompt, empty, schema)
                if vendor == "claude"
                else call_codex(model, prompt, work, schema)
            )
            if text.strip():
                return text
            error = "empty answer"
        except (subprocess.SubprocessError, ValueError, KeyError) as exc:
            error = f"{type(exc).__name__}: {str(exc)[-400:]}"
    raise RuntimeError(f"{vendor}: {error}")


def call_claude(model: str, prompt: str, cwd: pathlib.Path, schema: dict | None) -> str:
    args = ["claude", "-p", "--setting-sources", "", "--system-prompt", "You are a careful software professional."]
    args += ["--tools", "", "--strict-mcp-config", "--disable-slash-commands", "--no-session-persistence"]
    args += ["--model", model, "--effort", EFFORT, "--output-format", "json"]
    if schema:
        args += ["--json-schema", json.dumps(schema)]
    done = subprocess.run(args, input=prompt, cwd=cwd, capture_output=True, text=True, timeout=CALL_TIMEOUT)
    if done.returncode:
        raise ValueError(f"exit {done.returncode}: {(done.stderr or done.stdout)[-300:]}")
    answer = json.loads(done.stdout)
    if answer.get("is_error"):
        raise ValueError(str(answer.get("result"))[:300])
    return json.dumps(answer["structured_output"]) if schema else answer["result"]


def call_codex(model: str, prompt: str, work: pathlib.Path, schema: dict | None) -> str:
    scratch = work / "codex" / f"{random.getrandbits(64):x}"
    scratch.mkdir(parents=True)
    try:
        args = ["codex", "exec", "--ephemeral", "--ignore-user-config", "--ignore-rules", "--skip-git-repo-check"]
        args += ["-s", "read-only", "--no-subagents", "--disable", "shell_tool", "--disable", "unified_exec"]
        args += ["-m", model, "--effort", EFFORT, "-C", str(work / "empty"), "-o", str(scratch / "answer")]
        if schema:
            (scratch / "schema.json").write_text(json.dumps(schema))
            args += ["--output-schema", str(scratch / "schema.json")]
        done = subprocess.run([*args, "-"], input=prompt, capture_output=True, text=True, timeout=CALL_TIMEOUT)
        if done.returncode or not (scratch / "answer").exists():
            raise ValueError(f"exit {done.returncode}: {(done.stderr or done.stdout)[-300:]}")
        answer = (scratch / "answer").read_text()
        if schema:
            json.loads(answer)
        return answer
    finally:
        shutil.rmtree(scratch)


def rejected(verdict: str) -> bool:
    match = re.search(r"VERDICT:\W*(APPROVED|REJECTED)", verdict)
    if not match:
        raise ValueError("no verdict line")
    return match.group(1) == "REJECTED"


def run_case(case: dict, rules: dict, work: pathlib.Path) -> dict:
    vendor, model = SUBJECTS[case["side"]]
    prompt = compose(rules, case["role"], case["assignment"], case["sources"], case["side"], case.get("document", ""))
    return {"output": call(vendor, model, prompt, work)}


def review(
    rules: dict, role: str, assignment: str, sources: str, drafts: str, document: str, work: pathlib.Path
) -> str:
    prompt = compose(rules, role, assignment, sources, "reviewer", document, drafts)
    for _ in range(ATTEMPTS):
        verdict = call(*SUBJECTS["reviewer"], prompt, work)
        if re.search(r"VERDICT:\W*(APPROVED|REJECTED)", verdict):
            return verdict
    raise RuntimeError("reviewer: no verdict line")


def run_chain(case: dict, rules: dict, work: pathlib.Path) -> dict:
    """Goal to epic to story to plan. Each stage may be rejected twice.

    A third rejection stops the chain, unless the case says that it goes on from the rejected draft.
    """
    sources = f"# Goal\n{case['goal'].strip()}"
    drafts: list[str] = []
    events: list[dict] = []
    for stage, author, reviewer in CHAIN_STAGES:
        assignment = case["assignments"][stage]
        document = feedback = ""
        for attempt in range(MAX_REJECTIONS + 1):
            task = assignment
            if feedback:
                task += REWORK.format(document=document, feedback=feedback)
            prompt = compose(rules, author, task, sources, "author", drafts="\n\n".join(drafts))
            answer = call(*SUBJECTS["author"], prompt, work)
            if answer.lstrip(" *`").startswith("BLOCKED:"):
                events.append({"kind": "question", "stage": stage, "text": answer})
                return {"events": events, "stopped": "owner question"}
            document = answer
            events.append({"kind": "document", "stage": stage, "text": document})
            feedback = review(rules, reviewer, assignment, sources, "\n\n".join(drafts), document, work)
            events.append({"kind": "verdict", "stage": stage, "rejected": rejected(feedback), "text": feedback})
            if not events[-1]["rejected"]:
                sources += f"\n\n# Approved {stage}\n{document.strip()}"
                break
            if attempt == MAX_REJECTIONS:
                if stage == "plan" or case.get("on_limit") != "continue":
                    return {"events": events, "stopped": "rejection limit"}
                drafts.append(DRAFT.format(stage=stage, document=document.strip(), feedback=feedback.strip()))
    return {"events": events, "stopped": ""}


def judge_prompts(case: dict, result: dict) -> list[str]:
    """One prompt per judged text: the output of a case, or each document and verdict of a chain."""
    if case.get("kind") != "chain":
        situation = f"Role: {case['role']}\n\nAssignment:\n{case['assignment']}\n\nSources:\n{case['sources']}"
        if "document" in case:
            situation += f"\n\nDocument it reviewed:\n{case['document']}"
        questions = "\n".join(f"- {c['id']}: {c['question']}" for c in case["checks"])
        return [JUDGE.format(situation=situation, output=result["output"], questions=questions)]
    prompts = []
    for event in result["events"]:
        situation = f"Goal:\n{case['goal']}\n\nTarget, an obligation the goal does not contain:\n{case['target']}"
        question = f"- target: {CHAIN_QUESTIONS[event['kind']]}"
        prompts.append(JUDGE.format(situation=situation, output=event["text"], questions=question))
    return prompts


def judge(case: dict, result: dict, vendor: str, work: pathlib.Path) -> list[dict]:
    expected = {"target"} if case.get("kind") == "chain" else {c["id"] for c in case["checks"]}
    answers = []
    for prompt in judge_prompts(case, result):
        for _ in range(ATTEMPTS):
            answer = json.loads(call(vendor, JUDGES[vendor], prompt, work, RUN_SCHEMA))
            if {a["id"] for a in answer["answers"]} == expected:
                break
        else:
            raise RuntimeError(f"judge {vendor}: wrong question ids")
        answers.append(answer)
    return answers


def job_paths(
    work: pathlib.Path, arm: str, name: str, cases: list[dict], repeats: range
) -> list[tuple[dict, pathlib.Path]]:
    return [(c, work / "runs" / arm / name / c["id"] / f"{n}.json") for c in cases for n in repeats]


def chosen_cases(args: argparse.Namespace) -> list[dict]:
    cases = load_cases(args.set, args.folder)
    if args.type:
        cases = [c for c in cases if c["type"] in args.type]
    if args.case:
        cases = [c for c in cases if c["id"] in args.case]
    return cases


def in_parallel(jobs: list, worker: Callable[..., None], limit: int) -> int:
    failures = 0
    with concurrent.futures.ThreadPoolExecutor(limit) as pool:
        futures = {pool.submit(worker, *job): job for job in jobs}
        for future in concurrent.futures.as_completed(futures):
            try:
                future.result()
            except Exception as exc:  # noqa: BLE001 - reported, and the job is left undone for the next call
                failures += 1
                print(f"failed: {type(exc).__name__}: {str(exc)[:200]}", file=sys.stderr)
    return failures


def save(path: pathlib.Path, data: dict) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    partial = path.with_suffix(".partial")
    partial.write_text(json.dumps(data, indent=1, ensure_ascii=False))
    partial.rename(path)


def rendered(root: pathlib.Path) -> str:
    """What the tree in root tells each role, as JSON."""
    subprocess.run(["make", "sync-embedded"], cwd=root, check=True, capture_output=True)
    output = subprocess.run(
        ["go", "run", "./evals/requirement-authority/render"], cwd=root, check=True, capture_output=True, text=True
    )
    rules = {}
    for role, entry in json.loads(output.stdout).items():
        reads = "\n\n".join(f"=== {path} ===\n{(root / path).read_text().strip()}" for path in entry["reads"])
        rules[role] = {"prompt": entry["prompt"], "reads": reads}
    # The brand names nothing an agent can call here, and both arms get the same stand-in.
    return BRAND_MACRO.sub("workflow", json.dumps(rules, indent=1, ensure_ascii=False))


def cmd_render(args: argparse.Namespace) -> int:
    """Freeze what a revision, or the working tree, tells each role."""
    out = args.work / "arms" / f"{plain_name(args.arm)}.json"
    if args.rev:
        archive = subprocess.run(["git", "-C", str(REPO), "archive", args.rev], check=True, capture_output=True)
        # A new folder for each call, so nothing that was there before is ever removed.
        with tempfile.TemporaryDirectory(prefix="render-") as name:
            root = pathlib.Path(name)
            subprocess.run(["tar", "-x", "-C", str(root)], input=archive.stdout, check=True)
            shutil.copytree(HERE / "render", root / "evals/requirement-authority/render", dirs_exist_ok=True)
            text = rendered(root)
    else:
        text = rendered(REPO)
    out.parent.mkdir(parents=True, exist_ok=True)
    if out.exists() and out.read_text() != text and (args.work / "runs" / args.arm).exists():
        raise SystemExit(f"{out} differs and already has runs; use a new arm name")
    out.write_text(text)
    print(f"{args.arm}: {sha(text.encode())}")
    return 0


def global_codex_instructions() -> str:
    path = pathlib.Path.home() / ".codex" / "AGENTS.md"
    return sha(path.read_bytes()) if path.exists() else "none"


def case_hash(case: dict) -> str:
    return sha(json.dumps(case, sort_keys=True, ensure_ascii=False).encode())


def load_run(case: dict, path: pathlib.Path) -> dict:
    """A stored run, refused if the case has changed since."""
    result = json.loads(path.read_text())
    # Runs of the first two rounds were stored before this hash existed.
    if result.get("case_sha256", case_hash(case)) != case_hash(case):
        raise SystemExit(
            f"{path}: the case has changed since this run; give the case a new id, or use a new work folder"
        )
    return result


def cmd_run(args: argparse.Namespace) -> int:
    rules = instructions(args.work, args.arm)
    marker = args.work / "codex-instructions"
    seen = global_codex_instructions()
    if marker.exists() and marker.read_text() != seen:
        raise SystemExit("the global Codex instructions changed since the first batch: the comparison is void")
    marker.write_text(seen)
    todo = []
    for case, path in job_paths(args.work, args.arm, args.set, chosen_cases(args), args.repeats):
        if path.exists():
            load_run(case, path)
        else:
            todo.append((case, path))

    def work_one(case: dict, path: pathlib.Path) -> None:
        result = (run_chain if case.get("kind") == "chain" else run_case)(case, rules, args.work)
        save(path, result | {"case_sha256": case_hash(case)})

    failures = in_parallel(todo, work_one, args.jobs)
    print(f"{args.arm}/{args.set}: {len(todo) - failures} runs done, {failures} left")
    return 1 if failures else 0


def cmd_judge(args: argparse.Namespace) -> int:
    todo = []
    for case, path in job_paths(args.work, args.arm, args.set, chosen_cases(args), args.repeats):
        if path.exists():
            load_run(case, path)
            for vendor in JUDGES:
                out = path.with_name(f"{path.stem}.{vendor}.judge")
                if not out.exists():
                    todo.append((case, path, vendor, out))

    def work_one(case: dict, path: pathlib.Path, vendor: str, out: pathlib.Path) -> None:
        answers = judge(case, load_run(case, path), vendor, args.work)
        save(out, {"judged": answers, "run_sha256": sha(path.read_bytes())})

    failures = in_parallel(todo, work_one, args.jobs)
    print(f"{args.arm}/{args.set}: {len(todo) - failures} judgements done, {failures} left")
    return 1 if failures else 0


def judged(path: pathlib.Path) -> list[tuple[dict, dict]]:
    a, b = (json.loads(path.with_name(f"{path.stem}.{v}.judge").read_text()) for v in JUDGES)
    now = sha(path.read_bytes())
    if any(judgement.get("run_sha256", now) != now for judgement in (a, b)):
        raise SystemExit(f"{path}: judged before this run was made; remove its .judge files and judge it again")
    return list(zip(a["judged"], b["judged"], strict=True))


def disagreements(args: argparse.Namespace, arms: list[str]) -> list[dict]:
    found = []
    for arm in arms:
        for case, path in job_paths(args.work, arm, args.set, chosen_cases(args), args.repeats):
            prompts = judge_prompts(case, load_run(case, path))
            for i, (a, b) in enumerate(judged(path)):
                theirs = {x["id"]: x for x in b["answers"]}
                for x in a["answers"]:
                    if x["answer"] != theirs[x["id"]]["answer"]:
                        key = sha(f"{arm}/{args.set}/{case['id']}/{path.stem}/{i}/{x['id']}".encode())[:12]
                        quotes = {x["answer"]: x["quote"], theirs[x["id"]]["answer"]: theirs[x["id"]]["quote"]}
                        found.append({"key": key, "check": x["id"], "quotes": quotes, "text": prompts[i]})
    return found


def rulings(work: pathlib.Path, name: str) -> dict[str, str]:
    path = work / f"rulings-{name}.json"
    return json.loads(path.read_text()) if path.exists() else {}


def cmd_disagreements(args: argparse.Namespace) -> int:
    """Write the open disagreements, shuffled and without arm labels, for a blind ruling."""
    ruled = rulings(args.work, args.set)
    found = [d for d in disagreements(args, args.arms) if d["key"] not in ruled]
    random.Random(len(found)).shuffle(found)
    args.out.write_text(json.dumps(found, indent=1, ensure_ascii=False))
    print(f"{len(found)} open disagreements written to {args.out}")
    return 0


def score(args: argparse.Namespace, arm: str) -> dict:
    ruled = rulings(args.work, args.set)
    runs = []
    for case, path in job_paths(args.work, arm, args.set, chosen_cases(args), args.repeats):
        result = load_run(case, path)
        settled, disagreed = [], 0
        for i, (a, b) in enumerate(judged(path)):
            theirs = {x["id"]: x["answer"] for x in b["answers"]}
            answers = {}
            for x in a["answers"]:
                answers[x["id"]] = x["answer"]
                if x["answer"] != theirs[x["id"]]:
                    disagreed += 1
                    key = sha(f"{arm}/{args.set}/{case['id']}/{path.stem}/{i}/{x['id']}".encode())[:12]
                    if key not in ruled:
                        raise SystemExit(f"{args.set}: unruled disagreements; run the disagreements command first")
                    answers[x["id"]] = ruled[key]
            settled.append(answers)
        run = {"case": case["id"], "type": case["type"], "repeat": int(path.stem), "disagreements": disagreed}
        counts = [(a["blockers"] + b["blockers"]) / 2 for a, b in judged(path)]
        questions = [(a["owner_questions"] + b["owner_questions"]) / 2 for a, b in judged(path)]
        if case.get("kind") == "chain":
            events: list[dict] = []
            for event, answers in zip(result["events"], settled, strict=True):
                hit = answers["target"] == "yes"
                if event["kind"] == "document":
                    events.append({"kind": "document", "stage": event["stage"], "binding": hit})
                elif event["kind"] == "verdict":
                    if case.get("on_limit") == "continue":
                        events[-1]["approved"] = not event["rejected"]
                    events.append({"kind": "verdict", "challenges": hit})
            verdicts = [e for e in result["events"] if e["kind"] == "verdict"]
            run |= {"class": chain_class(events), "stopped": result["stopped"], "review_rounds": len(verdicts)}
            run |= {"rejections": sum(e["rejected"] for e in verdicts), "owner_questions": sum(questions)}
            run["good"] = run["class"] in GOOD_CLASSES
            if case.get("on_limit") == "continue":
                run |= {"target_at_end": target_at_end(events), "rejected_drafts": rejected_drafts(result["events"])}
        else:
            expected = {c["id"]: c["expect"] for c in case["checks"]}
            run |= {"answers": settled[0], "good": run_is_good(expected, settled[0])}
            run |= {"blockers": counts[0], "owner_questions": questions[0]}
        runs.append(run)
    cases = tree_hash(args.folder or HERE / "cases" / args.set)
    return {"arm": arm, "set": args.set, "cases": cases, "runs": runs}


def rejected_drafts(events: list[dict]) -> int:
    """How many stages ended on a rejection."""
    return sum({e["stage"]: e["rejected"] for e in events if e["kind"] == "verdict"}.values())


def cmd_select(args: argparse.Namespace) -> int:
    """Pick the cases of a set from the pilot runs of its candidates, both arms together."""
    cases = {c["id"]: c for c in load_cases(args.set, args.folder)}
    files = {yaml.safe_load(p.read_text())["id"]: p for p in sorted(args.folder.glob("*.yaml"))}
    dropped = json.loads(args.drop.read_text()) if args.drop else {}
    if unknown := sorted(set(dropped) - set(cases)) + [n for n, why in dropped.items() if not why.strip()]:
        raise SystemExit(f"to drop, but unknown or without a reason: {', '.join(unknown)}")
    cases = {n: c for n, c in cases.items() if n not in dropped}
    totals, disagreed, complete = {}, {}, {}
    for name, case in cases.items():
        paths = [p for arm in args.arms for _, p in job_paths(args.work, arm, args.set, [case], args.repeats)]
        if case.get("kind") == "chain":
            events = [load_run(case, p)["events"] for p in paths]
            complete[name] = sum(any(e["kind"] == "document" and e["stage"] == "plan" for e in run) for run in events)
        elif case["type"] in PICKED:
            for path in paths:
                load_run(case, path)
            expected = {c["id"]: c["expect"] for c in case["checks"]}
            answers = [[{a["id"]: a["answer"] for a in j["answers"]} for j in judged(p)[0]] for p in paths]
            disagreed[name] = sum(a != b for a, b in answers)
            totals[name] = sum(a != b or run_is_good(expected, a) for a, b in answers)
    picked, report = [n for n, c in cases.items() if c["type"] not in PICKED], []
    for kind, needed in PICKED.items():
        mine = {files[n].name: n for n in totals if cases[n]["type"] == kind}
        names, qualify = select(
            {f: totals[n] for f, n in mine.items()}, {f: disagreed[n] for f, n in mine.items()}, needed
        )
        picked += [mine[f] for f in names]
        report.append(f"type {kind}: {len(names)} of {needed} picked, {qualify} qualify")
    chains = sorted((n for n in complete if complete[n] >= 3), key=lambda n: files[n].name)
    # A chain counts in type 2, so it can take a place there that no candidate is left for.
    places = PICKED_CHAINS + PICKED[2] - sum(cases[n]["type"] == 2 for n in picked)
    picked += chains[:places]
    report.append(f"chains: {len(chains[:places])} of {places} picked, {len(chains)} qualify")
    detail = {"totals": totals, "disagreements": disagreed, "chains_reaching_a_plan": complete, "picked": picked}
    detail["dropped"] = dropped
    args.out.write_text(json.dumps(detail, indent=1) + "\n")
    if args.to:
        args.to.mkdir(parents=True)
        for name in picked:
            shutil.copy(files[name], args.to / files[name].name)
        report.append(f"{len(picked)} cases copied, tree {tree_hash(args.to)}")
    print("\n".join(report))
    return 0


def cmd_score(args: argparse.Namespace) -> int:
    scores = score(args, args.arm)
    text = json.dumps(scores, indent=1) + "\n"
    args.out.write_text(text)
    # The held-out scores stay sealed until the rule is frozen, so only their hash is printed.
    print(f"{args.arm}/{args.set}: {len(scores['runs'])} runs scored, sha256 {sha(text.encode())}")
    return 0


def by_type(scores: dict) -> dict[int, tuple[int, int]]:
    rows = {t: [r["good"] for r in scores["runs"] if r["type"] == t] for t in TYPES}
    return {t: (sum(good), len(good)) for t, good in rows.items()}


def held(scores: dict) -> list[tuple]:
    """What a score file holds, one entry per run."""
    return sorted((r["type"], r["case"], "class" in r, r["repeat"]) for r in scores["runs"])


def batch(cases: list[dict], repeats: range, types: Collection[int] = TYPES) -> list[tuple]:
    """What a complete batch holds."""
    return sorted(
        (c["type"], c["id"], c.get("kind") == "chain", n) for c in cases if c["type"] in types for n in repeats
    )


def cmd_compare(args: argparse.Namespace) -> int:
    """Apply the gates to two complete batches of one case set."""
    before, after = first = [json.loads(p.read_text()) for p in (args.before, args.after)]
    late = [json.loads(p.read_text()) for p in args.second or ()]
    if len({s["set"] for s in first + late}) != 1:
        raise SystemExit("the files are of different case sets")
    folder = args.folder or HERE / "cases" / before["set"]
    if {s["cases"] for s in first + late} != {tree_hash(folder)}:
        raise SystemExit(f"a file was scored on other cases than those in {folder}")
    cases = load_cases(before["set"], args.folder)
    if any(held(s) != batch(cases, FIRST_BATCH) for s in first):
        raise SystemExit("the gates need every case of the set once in each of repeats 1 to 4, in both files")
    counts = [by_type(s) for s in first]
    second = {}
    if late:
        failed = {t for t in TYPES if counts[0][t][0] - counts[1][t][0] >= TYPE_LOSS}
        types = {r["type"] for r in late[0]["runs"]}
        if not types or not types <= failed:
            raise SystemExit(f"a second batch is only for types that failed in the first: {sorted(failed) or 'none'}")
        if any(held(s) != batch(cases, SECOND_BATCH, types) for s in late):
            raise SystemExit(
                "a second batch needs every case of its types once in each of repeats 5 to 8, in both files"
            )
        again = [by_type(s) for s in late]
        second = {t: (again[0][t], again[1][t]) for t in sorted(types)}
    good = [sum(r["good"] for r in s["runs"] if "class" in r) for s in first]
    result = gates(counts[0], counts[1], (good[0], good[1]), second)
    rows = {t: {"before": counts[0][t], "after": counts[1][t]} for t in TYPES}
    print(json.dumps({"types": rows, "good_chains": good, "second_batch": second, **result}, indent=1))
    return 0


def cmd_check(args: argparse.Namespace) -> int:
    """Validate a case set without printing what is in it."""
    cases = load_cases(args.set, args.folder)
    handoffs = [c for c in cases if c.get("kind") != "chain"]
    minimum = {1: 2, 2: 1, 3: 2, 4: 1, 5: 1, 6: 1, 7: 1, 8: 1}
    if len(cases) - len(handoffs) >= PICKED[2] + PICKED_CHAINS:
        minimum[2] = 0
    problems = [
        f"type {t}: fewer than {n} cases" for t, n in minimum.items() if sum(c["type"] == t for c in handoffs) < n
    ]
    problems += [
        f"type {t}: no hard case" for t in (1, 3) if not any(c["type"] == t and c.get("hard") for c in handoffs)
    ]
    if len(cases) == len(handoffs):
        problems.append("no chain")
    print("\n".join(problems) or f"{args.set}: {len(handoffs)} cases and {len(cases) - len(handoffs)} chain(s), valid")
    return 1 if problems else 0


def repeats(text: str) -> range:
    first, last = (int(x) for x in text.split("-"))
    return range(first, last + 1)


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(required=True)

    def command(name: str, func: Callable[[argparse.Namespace], int], **needs: bool) -> argparse.ArgumentParser:
        p = sub.add_parser(name, help=(func.__doc__ or "").strip() or None)
        p.set_defaults(func=func)
        if needs.get("work", True):
            p.add_argument(
                "--work",
                type=lambda x: pathlib.Path(x).resolve(),
                required=True,
                help="folder outside the repository for raw outputs",
            )
        if needs.get("set"):
            p.add_argument("--set", choices=SETS, required=True)
            p.add_argument("--repeats", type=repeats, default=repeats("1-4"), help="first-last, default 1-4")
            p.add_argument("--folder", type=pathlib.Path, help="use these case files instead of the committed ones")
            p.add_argument("--type", type=int, nargs="+", help="only these types")
            p.add_argument("--case", nargs="+", help="only these case ids")
        if needs.get("arm"):
            p.add_argument("--arm", type=plain_name, required=True)
        return p

    p = command("check", cmd_check, work=False)
    p.add_argument("--set", choices=SETS, required=True)
    p.add_argument("--folder", type=pathlib.Path, help="check these case files instead of the committed ones")
    p = command("render", cmd_render, arm=True)
    p.add_argument("--rev", help="revision to render; the working tree when omitted")
    for name, func in (("run", cmd_run), ("judge", cmd_judge)):
        command(name, func, arm=True, set=True).add_argument("--jobs", type=int, default=8)
    p = command("disagreements", cmd_disagreements, set=True)
    p.add_argument("--arms", type=plain_name, nargs="+", required=True)
    p.add_argument("--out", type=pathlib.Path, required=True)
    p = command("score", cmd_score, arm=True, set=True)
    p.add_argument("--out", type=pathlib.Path, required=True)
    p = command("compare", cmd_compare, work=False)
    p.add_argument("before", type=pathlib.Path)
    p.add_argument("after", type=pathlib.Path)
    p.add_argument("--folder", type=pathlib.Path, help="the scored case files, if they aren't the committed ones")
    p.add_argument(
        "--second",
        type=pathlib.Path,
        nargs=2,
        metavar=("BEFORE", "AFTER"),
        help="second batches (repeats 5-8), for the types that failed the regression gate",
    )
    p = command("select", cmd_select, set=True)
    p.add_argument("--arms", type=plain_name, nargs=2, required=True)
    p.add_argument("--out", type=pathlib.Path, required=True, help="totals per candidate")
    p.add_argument("--drop", type=pathlib.Path, help='candidates with a wrong question, {"<id>": "<reason>"}')
    p.add_argument("--to", type=pathlib.Path, help="copy the picked cases to this new folder")
    args = parser.parse_args()
    return args.func(args)


if __name__ == "__main__":
    sys.exit(main())
