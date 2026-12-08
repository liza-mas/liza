---
date: 2026-06-15
refreshed: 2026-12-08
perspective: Authored in Liza's own repo, but written as a deliberately fair, fact-grounded comparison. Each contested theme was argued by an adversarial pro-Liza advocate and an adversarial pro-gascity advocate, then reconciled by a neutral arbitrator instructed to reward genuine advantages, drop overstatements from both sides, and converge. The central honesty constraint here is a DUAL FRAME (see below) — Liza and gascity are different *kinds* of artifact, so any single-axis headline misrepresents one of them. Where a theme genuinely favors one system, it says so; where it is a trade-off, it says that.
method: Adversarial debate + arbitration over 7 contested themes (21 agents). gascity facts verified against the local SDK clone at v1.1.0-1252-g322dc987 (HEAD 322dc987, 2026-06-15); Liza facts from the local repository at v0.8.0. Load-bearing SDK claims (internal/git surface, reviewquorum wiring, pack layout, refinery prompt, Controller) were re-verified in source, not docs alone. REFRESH 2026-12-08: facts re-verified against gascity 939bd8461 (edge, latest release v1.5.1; pack content read at the pinned gascity-packs SHAs) and Liza main 17969814a (v0.10.0-127) by three read-only research agents, with load-bearing claims spot-checked in source. The refresh is a fact pass, not a new adversarial debate: verdicts that changed (default review gate, cost, maturity, provider diversity) were re-argued by the editor, not re-arbitrated.
---

# Liza vs gascity (Gas City) Comparison

## Changes Since the 2026-06-15 Snapshot

Refreshed 2026-12-08 against gascity `939bd8461` and Liza `main` `17969814a`. Sections below are edited in place; this list names what moved.

- **Default review gate (§7, §8, §11, §17, §18, §21, §22, §24).** `gc init` sets up the `gascity` build pack, not the gastown pack, and already did in June (`cmd/gc/cmd_init.go`). Its default formula holds publishing behind a script-checked, multi-lane LLM review. "gascity ships no review gate by default" was wrong; what still holds is that only Liza binds a verdict to the exact commit in compiled code. `mol-polecat-work` hands a branch to the refinery; it does not push straight to main.
- **Misattributed features (§9, §10, §14, §16, §17, §22).** Seance, account-quota rotation, cost-tier steering and the A/B model-eval harness are Gas Town features and were removed from gascity's column. gascity's cost feature is `gc costs`, added 2026-06-20.
- **Authorship and maturity (Source Snapshot, §15).** gascity was never essentially single-author (Julian Knutsen wrote 67% of commits up to June). It now has 117 authors since June, releases up to v1.5.1, and a "Gas City Contributors" license. The maturity verdict now favors gascity.
- **Go-side policy (§2, §4).** A v2 reconciler with a work ladder, and an opt-in work-record close gate. Two cited hard rails were mislocated: the crash tracker path, and ff-only landing, which is pack shell, not Go.
- **Liza side.** Provider diversity is *preferred* on three planning pairs, not a hard filter on spec/arch/integration (§7, §8, §13, §18). Liza now ships `usage report`, per-provider quota recovery and a read-only `doctor` (§14, §16, §21, §22). 57 failure modes; ~163k non-test LOC.
- **New §12b, Decision Flow & First-Pass Intent; Liza's configurability corrected (§1 Frame A, §4, §11, §21).** Liza's pipeline is declarative (new roles, pairs and phase chains in YAML), but every unit is a reviewed doer/reviewer pair; it is not a single fixed pipeline.
- **Counts.** 49 formulas, 18 provider presets, ~62 doctor checks, ~985k non-test LOC; born-split state with a daemonless SQLite infrastructure store (§3).

## The Dual Frame (read this first)

Liza and gascity are **different kinds of thing**, and comparing them fairly requires holding two frames at once. Collapsing to one frame is the single biggest way this document could mislead.

- **Frame A — framework vs framework:** Liza-the-orchestrator vs gascity-the-SDK. Here the question is *"which is the better orchestration toolkit — what can the technology express, and how does it age?"* On this axis **gascity wins decisively**: zero hardcoded roles, pack composition, a formula grammar with multiple topologies, a broad provider matrix, and a Kubernetes-style reconciler. It bundles a complete, SHA-pinned **gastown reference pack** (from the `gascity-packs` Go module) that reconstructs an entire shipping product as pure configuration — proof the genericity is real, not aspirational. Liza's pipeline is declarative (roles, doer/reviewer pairs, sub-pipelines, fan-out and join transitions, entry points), but every unit is a reviewed pair, so it expresses variations of **one opinionated topology** (a doer+reviewer assembly line), not arbitrary orchestration.

- **Frame B — assembled product vs product:** Liza vs gascity as a user actually runs it for "trustworthy autonomous coding **today**": `gc init`'s default `gascity` build pack, or the gastown pack. On this axis **Liza keeps a narrower edge than this survey first claimed**: its code-backed floor (an approval-gated, SHA-bound merge gate and state-machine checks) is **guaranteed by construction in Go**, while its Tier-0 behavioral invariants are enforced by the contract's halt/reset semantics. The equivalent in the gascity world is **assembled from pack config**. The default build pack does gate publishing on review — a plan-review loop and a three-lane implementation review whose `check` script blocks finalize and publish until the synthesized verdict approves — but that verdict carries no commit SHA, and the gate is pack graph ordering, not a Go merge boundary. The gastown pack's mechanical merge gate (the refinery) is not an independent semantic verdict either — the refinery prompt itself says *"All merge/conflict decisions are made by you, not Go code."*

Neither frame is "primary." "What runs trustworthy today" and "what the technology fundamentally is / how it ages" are both legitimate questions answering different needs; naming one primary smuggles in a value judgment. So the rule applied throughout: **credit gascity for genericity/authoring (an SDK-level, verified strength) and Liza for built-in enforcement (a product-level, verified strength) — and never let either borrow the other's axis.** "Can be configured to resemble Liza" is not "enforces Liza's guarantees." Equally, "ships one hardened pipeline" is not "is the whole category."

One artifact-identity note up front, because it recurs: **gascity (the SDK) and Gas Town (the product) are two distinct repositories** under the `gastownhall` organization. gascity lives at `gastownhall/gascity` (`cmd/gc`; surveyed at v1.1.0-1252-g322dc987, refreshed at `939bd8461`, latest release v1.5.1; MIT, © "Gas City Contributors"), and is where "zero hardcoded roles," the bundled packs, and "the SDK ships no mutating git ops" hold. Gas Town the product (`gastownhall/gastown`, `cmd/gt`, role literals in Go) is a separate clone, now in maintenance mode. Per gascity's own docs, **Gas City is the successor that generalizes Gas Town.** Claims below are about gascity unless stated otherwise.

---

## Source Snapshot

- **Liza**: local repository on `main` at `17969814a` (v0.10.0-127; releases v0.9.0, v0.9.1 and v0.10.0 since June). Go, ~163k non-test LOC + ~370k lines of tests (~2.3:1 test-to-code). The June figures (~61k + ~145k) were measured on `main` at `5282d8e29`, not on the v0.8.0 tag as first labelled. Apache 2.0. Single primary author (~97% of non-merge commits since v0.8.0, plus agent-generated work via Liza's own MAS mode). Created January 2026. Stack- and provider-agnostic by design. Now also upstream of a commercial white-label fork (ADR-0092).
- **gascity**: local clone at `939bd8461` (2026-12-08; `edge`, latest release v1.5.1 of 2026-10-24; 3,917 commits since the June snapshot `322dc987`). Go, MIT (© Gas City Contributors). gascity's *own* code (`internal/` + `cmd/`) is ~985k non-test LOC (~925k without the generated API client) + ~1.9M test (~1.9:1); June: ~353k + ~561k. **Not single-author**, which this survey first got wrong: up to June, Julian Knutsen authored 67% of commits and Steve Yegge 4; since June there are 117 author names (Knutsen ~47%, top three ~68%, bot identities ~10%) and none from Yegge. The larger surface reflects a different *kind* of artifact — an SDK + control plane + bundled state substrate + web dashboard — and a larger contributor base.

Liza is a solo-author project; gascity is a maintainer-led, multi-contributor project with a release train (1.2.0 to 1.5.1 since May 2026). Governance now favors gascity (§15), but the more interesting question remains **design intent**: gascity deliberately refuses to be a finished product (no decision logic in Go, no hardcoded roles), and Liza deliberately *is* one (a hardened, opinionated pipeline with code-enforced guarantees).

---

## 1. Identity & Positioning

**Liza** — "Hardened Multi-Agent Coding System." A standalone Go CLI that supervises long-lived role agents running concurrently on isolated git worktrees, coordinated through a file-backed YAML blackboard. Liza wraps agents in control machinery and treats LLMs as unreliable components to be mechanically constrained where it matters. Its defining features are the **behavioral contract** (57 catalogued failure modes, 14 mapped to the MAST taxonomy, with tiered countermeasures) and a **binding adversarial review gate** with commit-SHA verification. It is **an opinionated product**: you install it and you get this pipeline.

**gascity** — An **orchestration-builder SDK** that extracts Gas Town's infrastructure into a configurable toolkit whose central invariant is **ZERO HARDCODED ROLES** ("if a role name appears in Go source, it's a bug") layered with **ZFC (Zero Framework Cognition)**: "Go handles transport, not reasoning; if a line of Go contains a judgment call, it's a violation." It is **a substrate, not a finished product** — a CI engine to Liza's single pipeline. Gas Town becomes "one pack among many" running on it, and the SDK bundles that pack offline from the SHA-pinned `gascity-packs` Go module (`internal/config/public_packs.go`), alongside its own default `gascity` build pack, so `gc init` resolves a curated, versioned product as pure config.

The positioning gap is a **category gap**, not a slogan war. Liza answers "give me a trustworthy coding pipeline." gascity answers "give me the toolkit to build *any* coding-agent orchestration, of which a Liza-like pipeline is one expressible point." Both use code where code is reliable and models where judgment is irreducible — but gascity draws the code/model line far more aggressively toward the model (Go may transport and detect, never judge), while Liza is willing to compile a mechanical *backstop* for its highest-stakes guarantees.

---

## 2. Core Philosophy — Enforcement Floor vs Zero Framework Cognition

**Liza** starts from the premise that LLM agents are unreliable by default, and that the cheapest place to contain that unreliability is a **compiled enforcement floor**. The behavioral contract was developed incrementally as countermeasures to observed misbehavior — agents altering tests to pass, fabricating completions, drifting from scope. The contract is an *additive* quality layer; the load-bearing safety lives in Go: the supervisor validates every state transition, and **nothing merges without an approved, commit-SHA-verified reviewer verdict** (`internal/ops/wt_merge.go`). Delete `CORE.md` and all 57 failure-mode clauses and that floor still holds.

**gascity** organizes around a coherent engineering thesis:

- **ZFC (Zero Framework Cognition)**: the Go layer transports content and detects observable facts (session alive? heartbeat stale?); agents do all the interpreting. Even "if stuck then restart" is framework intelligence to be moved into the prompt — replaced by objective failure-*counting* plus evidence-before-restart.
- **Bitter Lesson alignment**: every primitive must become *more* useful as models improve, so nothing in the substrate may be a heuristic that ages against the model.
- **GUPP** (propulsion: "if there is work on your hook, you must run it" — liveness over caution) and **NDI** (Nondeterministic Idempotence: sessions die, persistent beads survive; reliability through redundancy, not prevention).

Two corrections keep this fair. First, **ZFC is a relocation of the floor, not its removal.** gascity keeps hard, model-independent invariants in Go that it refuses to delegate: a counting crash tracker (`cmd/gc/crash_tracker.go` — restarts ≥ max within a window → Erlang/OTP-style quarantine), a process-table health patrol with zero LLM references, idempotency keys, a hard `max_iterations` cap (`internal/convergence/create.go`), and a crash-adoption barrier (`cmd/gc/adoption_barrier.go`). (An earlier version also listed ff-only landing; that lives in pack shell scripts, not Go.) Since June the default v2 reconciler adds a Go **work ladder** — timed nudge back-off, one claim recycle before escalation, release after unanswered nudges, an exemption for claims awaiting a human, per-seat rate-limit episodes — and an opt-in **work-record close gate** (`internal/workrecord`: a `shipped` outcome needs a commit reachable on the work branch; it blocks only when `GC_WORK_RECORD_ENFORCE` is set). These count and time observable facts, which ZFC allows, but they put more progress policy in Go than "transport and detect" suggests. The accurate phrasing is *"no code-quality / work-correctness **judgment** in Go,"* not "no coded decision rails at all." Second, the "no role name in Go" doctrine is **aspirational shorthand**: 116 non-test Go files (52 in June, in a codebase that has since tripled) reference role names — mostly comments, the tmux role-emoji map and the embedded mayor prompt fallback; no role-conditioned logic was found. The *doctrine* (no role-conditioned reasoning in Go) holds; it is not a grep-clean guarantee.

The honest epistemic difference is about **which failure class each guarantee covers**, and they do not overlap:

- **Liza's guarantee is a MERGE-SOUNDNESS floor:** "an unapproved or different-than-reviewed change does not become durable shared state." Its semantic half (the reviewer verdict) is model-dependent; the *binding* of that verdict to the exact commit is compiled and model-independent.
- **gascity's guarantee is a LIVENESS floor:** "work eventually completes despite failing runs." It is genuinely model-invariant, but says nothing about a latent defect that merged green.

The Bitter-Lesson critique ("heuristics age badly") splits cleanly: it **does not reach** Liza's Go-backed merge invariant — "don't merge what no independent reviewer approved at this exact SHA" is the same structural kind of rule as git's own refusal to fast-forward a diverged ref, and it does not decay as models improve. It **does reach** Liza's *additive contract* parts (the bespoke regex repair pass for LLM-authored YAML, context-tier downgrades, prompt clauses tuned to 2026-era models), which will become friction as models stop committing those failures. gascity's "ages better" claim is correct about the substrate and overstated if applied to Liza's merge-soundness invariant.

**Verdict — trade-off, goal-relative.** Liza's coded floor is sounder for a trustworthy mainline at human-supervisable scale (one bad merge is expensive). gascity's opinion-free substrate ages better and scales further (the model is the bottleneck, and nothing in the substrate depreciates). It is **not** "rigid vs flexible" — both keep hard rails in Go; they disagree specifically about whether the **merge/review boundary** belongs there.

---

## 3. State Substrate — Where the Plan Lives

**Liza** — State lives in `.liza/state.yaml`, a file-backed YAML blackboard serialized through file locks. The write path is crash-safe despite being "just a file": flock + temp-file + fsync + atomic rename + read-modify-write under lock. The entire dependency closure is pure-Go (`gofrs/flock`, `yaml.v3`, `fsnotify`, `cobra`, charm) — **no SQL driver, no daemon, no listening port, no external binary.** State is one human-readable file you can `cat`/`grep`/`diff`/hand-edit, and recovery can be literally editing the file. Since v0.10.0 an opt-in terminal archive (ADR-0183) moves completed task records out of `state.yaml` into digest-verified `archive/objects/`; with it enabled, archived tasks are no longer hand-editable in the file (`--restore-inline` reverses it; still daemonless).

**gascity** — State lives in **Beads**, with **pluggable store providers**, which makes it a *strict superset* of Liza's option space:

- `bd` (default) — Dolt-backed SQL with Git-like versioning (branch/merge/diff; durable per-row history). Since June a fresh `gc init` creates a bd-owned proxied Dolt server (bd ≥ 1.3) instead of gc spawning one.
- `file` — a single JSON file, no dependencies (this matches Liza's zero-ops floor almost exactly).
- `exec:` — a pluggable external provider.
- Embedded Dolt ("doltlite") scopes remain for reads; the older sqlite/coordstore providers now fail with a pointer to doltlite.

Since November new cities are **born split** (`internal/storebinding`, six storage classes): the work ledger stays on bd/Dolt, while sessions, mail, workflow steps, order runs and nudges go to a local, daemonless SQLite infrastructure store (`.gc/store`).

So gascity can *be* Liza-shaped (the `file` provider) and then graduate to SQL-queryable per-row history by changing a provider setting rather than the orchestrator — a dial Liza does not offer. The honest seam: the work ledger — the plan this section is about — still defaults to the heavier `bd`/Dolt path; the daemonless SQLite store covers only infrastructure state. gascity's high-concurrency story mainly requires the server mode, so you still cannot fully "have it both ways" (Liza-light *and* high-concurrency) for the plan itself. (The single-writer limitation of embedded Dolt cited in June could not be re-located in current docs or code.)

| | Liza | gascity |
|:--|:--|:--|
| State format | YAML file | Beads — 4 providers (Dolt server / embedded Dolt / JSON file / exec) |
| Concurrency control | Single global file lock + whole-file rewrite | Per-row SQL transactions (server mode) |
| Operational footprint | Zero (no daemon, no port, no external binary) | Zero with `file`; default work ledger needs `bd` + a (bd-owned) Dolt server; infrastructure state on daemonless SQLite |
| Versioning/history | None built-in (`.liza` is committable, not auto-committed) | Durable per-row history (server/embedded Dolt) |
| Query model | Load YAML into a Go struct, walk in-process | SQL queries, cross-rig aggregation |
| Scaling shape | Caps concurrency by construction | Independent row commits scale to many writers (server mode) |

**Verdict — trade-off, persona-decided.** For Liza's design center (one human, a handful of agents, one project), the YAML blackboard's zero-ops and hand-auditability are a real, verified advantage on *every* sprint. gascity wins **substrate flexibility**: it can collapse to Liza's zero-ops floor *and* scale past it, a move Liza cannot make in reverse (it cannot become SQL-queryable). One fragility Liza's file approach pays: it ships a bespoke regex repair pass for block-scalar indentation in emitted YAML — a class of bug a typed schema does not have.

---

## 4. Agent Architecture & Roles

**Liza** — 13 roles across 4 pipeline phases (Specification, Architecture, Coding, Integration), but they are one conceptual machine — a doer+reviewer adversarial pair — instanced across phases, declared in `pipeline.yaml` plus a small `roles.go`. (Precisely: one mandatory, unique orchestrator + six doer/reviewer pairs across four sub-pipelines.) Agents are long-lived concurrent processes on isolated worktrees, leased and heartbeat-monitored. Supervision and recovery are centralized and **deterministic** in the Go binary (lease expiry, circuit breaker, `liza recover-agent`).

**gascity** — Roles are **pure configuration**; the SDK hardcodes none. The bundled gastown pack defines **seven role directories** (`boot`, `deacon`, `dog`, `mayor`, `polecat`, `refinery`, `witness`; the pack now owns its `dog` maintenance pool) plus an *inline* `crew` (a human workspace declared in `city.toml`, not an agent directory). The default `gc init` pack is not gastown but the `gascity` build pack, whose default formula runs requirements → plan → plan review → decompose → implement → review → finalize → publish. What runs the fleet is the **Controller**: a Kubernetes-style **level-triggered reconciler** (`cmd/gc/city_runtime.go`; since June a keyed "v2" reconciler by default, with fenced effects, an allocator ledger and an operation journal) that each tick diffs desired-vs-running sessions and starts/wakes/stops to converge. Liveness is purely mechanical (process table: `pgrep`/`tmux`/`lsof`/`/proc`, never agent status files); crash-loops are handled by *counting* into an Erlang/OTP quarantine; a crash-adoption barrier reattaches live sessions on startup. The Controller makes **no code-quality or correctness judgment** — it only keeps the fleet alive and the session count satisfied.

| | Liza | gascity |
|:--|:--|:--|
| Roles | 13, baked into pipeline + supervisor | Zero in Go; defined per pack (default `gascity` build pack; gastown pack = 7 dirs + inline crew) |
| Worker model | Long-lived, leased, heartbeat-monitored | Persistent identity, ephemeral sessions (pack-defined) |
| Supervision judgment | Go binary (deterministic) | Controller is mechanical; *behavioral* supervision lives in pack prompts |
| Re-skinnable topology | Partly: new roles, pairs, phases and fan-out patterns are YAML (ADR-0035, ADR-0045), but every unit stays a doer/reviewer pair, and a new role lacks the bespoke prompts the 13 shipped roles carry | Yes (a different pack = a different system on the same engine) |
| Worker isolation | Git worktrees (structural) | Git worktrees (structural) |

**Verdict — split.** On **genericity** (Frame A) gascity is in a different category: the same engine hosts gastown, a security-audit pack, or any user pack with **zero Go changes** — Liza can declare new roles, pairs and phase chains in YAML, but only as doer/reviewer pairs, so its range is variations of one assembly line. On **a code-enforced authority model** (Frame B) Liza is simpler and stronger: one binary, one lock-guarded state object, one place transitions are validated, with deterministic supervision that needs no watchdog-of-watchdog. gascity's Controller is excellent mechanical engineering, but it is **orthogonal** to the merge-safety question — keeping the fleet alive is not judging whether a change should land.

---

## 5. Task Decomposition — From Goal to Work Units

**Liza** — Adversarially reviewed decomposition at every level. The Orchestrator reads a goal and creates planning tasks; each doer (Epic Planner, US Writer, Architect, Code Planner) writes `output[]` subtask definitions that the paired reviewer validates *before* the supervisor mechanically fans out downstream tasks. A bad decomposition is **rejected before it propagates**, because every level carries a binding verdict.

**gascity** — Decomposition is **a formula, not a built-in.** The gastown pack's `mol-idea-to-plan` is one representative example (intake → draft PRD → parallel PRD review legs → human-clarification gate → parallel plan designers → alignment/self-review rounds → create beads → bead-verification passes) — potentially 20+ agent invocations for one decomposition. But it is *one expressible shape*; a user can author an entirely different decomposition as a formula. The review rounds are **corrective, not gating** (polecats reviewing polecats). In the gastown pack the bare-bead path (`mol-polecat-work`) ships *self-review only* and hands a feature branch to the refinery (an earlier version said it pushed straight to main; that is `mol-polecat-commit`, a core formula for installations that skip merge review). The default `gascity` pack's `build-basic` formula instead loops a plan review before decomposition.

| | Liza (default pipeline) | gascity (`mol-idea-to-plan`, as an example) |
|:--|:--|:--|
| Decomposition author | Doer/reviewer pairs per phase | Crew worker + parallel polecat swarms |
| Review of decomposition | Adversarial — reviewer validates before fan-out | Self-review / alignment rounds |
| Review binding? | Yes (verdict blocks fan-out) | No (corrective, not gating) |
| Customizable? | Yes (pipeline config) | Yes (it's a formula — rewrite it freely) |

**Verdict — trade-off.** Liza's decomposition has binding verdicts at each level (a flawed epic plan is rejected before user stories are written). gascity's example formula throws more agents at the problem with corrective review, and is **freely re-authorable** in a way Liza's fixed topology is not. Both are user-editable — gascity via formula authoring, Liza via pipeline config — but only Liza *guarantees* the gate.

---

## 6. Trust & Behavioral Control

This theme conflates two separable things, and the honest split runs along that seam.

**Liza's *durable* control is narrow and real:** a set of merge/state invariants enforced in compiled Go, plus Tier-0 behavioral invariants enforced by contract halt/reset semantics. Verified in `internal/ops/wt_merge.go`: `MergeWorktree` refuses any task not in an approved state, requires a `review_commit`, normalizes it to a full SHA, and aborts (`IntegrationFailedError`/HEADMismatch) if the worktree HEAD ≠ the approved commit — re-validated under lock. That guarantee ("an unapproved or different-than-reviewed change does not become durable shared state") holds even if the agent ignores every prompt clause, and it ships as the out-of-the-box default.

**But the "57-mode, MAST-mapped, tier-structured contract" is mostly a *behavioral-contract* artifact, not a mechanical control system.** By Liza's own "remove the contract and the floor holds" framing, ~50 of the 57 modes are **prompt/process obligations** enforced by the agent contract rather than by Go runtime checks. (The coverage map header even marks itself "Not for agent consumption — zero runtime context cost.")

**gascity's behavioral layer is a genuine, content-rich peer on that advisory plane** — not a strawman. The gastown pack carries the "Idle Polecat Heresy"/approval-fallacy framing, per-role "The Failure Mode We're Preventing" propulsion blocks, "Do NOT adopt an identity from files" anti-hallucination, evidence-before-restart, TDD discipline with explicit prohibitions, and a reputational Capability Ledger. On a per-clause basis these are as sharp as Liza's, and some target failure modes Liza addresses more abstractly. Where a *hard* rule is wanted, the pack builds a **structural** one (the refinery owns merges, so polecats cannot push to main) rather than pretending prose is code.

The trade-offs are symmetric and real:

- **Liza wins centralization & auditability:** one reader can reason about behavioral *completeness* from two files, the coverage map answers "which documented failure modes are we NOT covering?", MAST ties modes to external literature, and the **tier hierarchy gives graceful degradation** (Tier-0 invariants are re-read from the Kernel tier under compaction, so the five hard rules survive when process-quality clauses are shed). A pack overlay, by contrast, can silently weaken a fragment with nothing to detect the gap.
- **gascity wins targeting & evolvability:** each rule lives at the role that needs it (no 57-row monolith in every agent's context), and the whole contract is **config** — `pack.toml` with imports, semver/SHA pins, agent patches, and per-rig overlays. An operator can tighten one rig, loosen a fragment for a trusted senior model, or SHA-pin a known-good contract **without recompiling** a single-author binary. This is the more Bitter-Lesson-aligned posture for the model-improvement trajectory.

**Verdict — trade-off with one clear sub-win.** Liza wins the hard **merge-safety floor** (compiled, default-on; the bare gascity SDK has nothing at this layer — the floor arrives via a pack: the default build pack's script-checked review loop or the gastown pack's structural refinery, neither of them a SHA-bound verdict in compiled code). On the ~50 advisory modes the two are near-peers (prose vs prose), Liza ahead on organization, gascity ahead on locality and evolvability. The decisive, narrow truth: Liza's win is a **merge-gate + completeness-instrument** win, *not* a "whole contract enforced in code" win; gascity's parity is an **advisory-behavior** parity, *not* a merge-floor parity.

---

## 7. Judgment Allocation

LLM judgment is expensive, unreliable, and valuable; the architectural question is *where to spend it.* The honest framing is a precise **SPLIT, not an "inversion."** Both systems run mechanical pre-merge test/lint/build gates and both keep liveness/scheduling deterministic. The single difference is **one judgment — "is this code correct?" — at one boundary — entry into durable shared state.**

**Liza** places a **binding** semantic verdict there and enforces the *placement* (not the verdict) in compiled Go. The "judged commit IS the merged commit" guarantee is real and code-backed (`wt_merge.go`: approval gate, SHA normalization, HEAD-mismatch tamper detection, TOCTOU re-validation under lock, compare-and-swap ref update with rollback). This is principled: the one irreducibly-fuzzy call is delegated to a swappable model, while the only thing frozen in Go — the *binding* — is the Bitter-Lesson-safe part (a smarter reviewer is worthless if the system can still merge a different commit than the one reviewed).

**gascity** spends determinism precisely where determinism is trustworthy (process-table liveness, crash-loop counting, level-triggered reconciliation, convergence-loop bookkeeping with a hard iteration cap) and **refuses to dress an LLM opinion as a mechanical guarantee.** Its convergence design cleanly separates the mechanical *loop* (Go owns iteration counting + idempotency + crash recovery) from the delegated *verdict* (a gate mode: manual / condition-shell-script exit code / hybrid). An exit code is deterministic, reproducible, and auditable in a way an uncalibrated LLM verdict is not — strictly more trustworthy for any correctness class you can actually express as an executable.

**Two honest bounds keep this fair:**

1. **Liza's win is bounded by its own default.** The coder→code-reviewer pair that actually gates the *code* merge defaults to **quorum 1 with no provider diversity** (`internal/embedded/pipeline.yaml:490-495`) — so at its shipped setting the binding code verdict is a single opinion and provider separation is not mechanically required by the coding-pair policy. Operators can still make doer/reviewer model separation easy through `LIZA_DEFAULT_DOER_CLI` and `LIZA_DEFAULT_REVIEWER_CLI`, or per-role CLI/model selection in `.liza/models.yaml` (ADR-0167). Quorum 2 with *preferred* provider diversity applies only to the three decomposition-root pairs (epic-planning-main, code-planning-main, architecture-main); every other pair, integration included, is quorum 1. "Preferred" is not a guarantee (an earlier version called it a hard filter): a same-provider reviewer is blocked at claim time only while a different-provider reviewer is registered, and merge readiness records `diversity_not_met` without blocking — an open issue in `specs/architecture/architectural-issues.md`. A binding gate that is confidently wrong manufactures false assurance — a failure mode gascity's refusal-to-assert structurally avoids.
2. **gascity's "gap" is narrower than "no gate."** The bare SDK genuinely has *no* correctness judgment before durable state (`internal/git` has no mutating merge/commit/push ops; `reviewquorum` is still unwired). But the **assembled products** close much of it. The default `gascity` pack's `build-basic` formula runs a three-lane implementation review (acceptance, test evidence, simplicity — each a separate reviewer role — then a synthesizer) inside a `check` loop: an exec script fails until `code_review.verdict` approves (at most 6 attempts), and `needs` edges hold finalize and publish behind it; push and PR creation are opt-in. The gastown pack's `mol-refinery-patrol` is a mechanical Bors-style gate (run tests → merge-push the tested SHA on pass, reject/`FIX_NEEDED` on fail). The surviving, precise gap is **"no independent semantic verdict bound to the exact commit, in compiled code, at the durability boundary"**: the build-pack verdict carries no commit SHA, its reviewer roles are providerless (no diversity), and nothing in Go stops a different formula — `mol-polecat-commit` commits directly to the base branch — from bypassing it.

**Verdict — split with one clear edge each.** On the contested axis (*does merged code carry a binding semantic verdict tied to the exact commit?*) Liza owns it: it is the only system of the two that binds a semantic verdict to the exact commit in compiled Go. "One reviewer, bound" beats "several reviewers, unbound and bypassable" on the binding, not on review breadth. gascity wins the opposite goal profile: higher concurrency, a model-agnostic re-derivable substrate, and exploratory / throwaway / open-a-PR (human-reviewed-downstream) workflows where a mandatory binding gate is overhead and verification-by-executable is the more honest correctness primitive. (NDI does **not** close this: it guarantees *delivery*, not *correctness* — a wrong-but-idempotent change converges reliably to the wrong durable state.) One economic caveat against "gascity should just move that spend to the merge gate": a binding per-activity LLM review at high concurrency is a throughput tax its design center cannot afford.

---

## 8. Review & Verification

**Liza** — Adversarial doer/reviewer pairs on every task; a separate reviewer issues a **binding verdict**, and approval means merge eligibility. Commit-SHA verification binds the verdict to the exact reviewed commit (judged == merged), with a compare-and-swap ref update (`internal/git/merge.go`, `RefConflictError`/retry) preventing a clobber under concurrency — equivalent serialization to a merge-slot lock, but with no external store to depend on. A dedicated **Integration phase** (integration-analyst + integration-reviewer) re-reviews cross-task interactions after individual merges — a second-order semantic gate catching emergent breakage that per-branch gating structurally cannot. **Caveat (carried honestly):** the *code-review* step defaults to quorum 1 with no provider diversity; quorum 2 with preferred (best-effort) diversity applies only to the three decomposition-root planning pairs (§7).

**gascity** — In the bare SDK there is **no merge gate at all** (`internal/git` exposes no merge, commit or push). Gates come from packs. The default **`gascity` build pack** holds finalize and publish behind a script-checked, multi-lane LLM review verdict (§7): agent reviewers, a mechanical exit check, no commit-SHA binding, no provider diversity, and publishing opt-in. The gastown pack's gate is its **refinery**: a single-owner, Bors-style processor that rebases onto a fresh target, runs the project's mechanical gates, and merges-and-pushes **only on green**, mechanically reopening a failing branch to the pool. It is deterministic and reproducible — but it is **agent-executed**: the refinery prompt states verbatim, *"You are the decision maker. All merge/conflict decisions are made by you, not Go code,"* and its test/merge steps are guarded by FORBIDDEN-text, not by code that can refuse. Its human review route (`merge_strategy` `mr`/`pr`, handing off to a GitHub PR) is **off by default** (`direct`); `reviewquorum` is unwired. Optional batch-then-bisect (upstream Gas Town) can localize a breaking commit before merge; Liza bisects only after merge, over deferred validation suites (ADR-0204).

| | Liza | gascity (default `gascity` pack / gastown pack) |
|:--|:--|:--|
| Review model | Binding adversarial doer/reviewer | Build pack: multi-lane LLM review behind an exit-code check. Gastown: mechanical test gate, agent-executed |
| Review blocks merge? | Yes (binding, SHA-bound verdict) | Build pack: review blocks finalize/publish, verdict not SHA-bound. Gastown: tests block; human PR route off by default |
| Provider diversity | Preferred on 3 planning pairs, best-effort; none on code review | No (reviewer roles providerless) |
| Judged == merged | SHA-bound, compiled | Gastown refinery merges the tested SHA (script-checked); build-pack verdict not tied to a commit |
| Cross-task review | Dedicated Integration phase | Per-branch only; rides on the test suite |

**Verdict — genuine trade-off; Liza safer at the exact moment of merge.** On the literal question — *does merged code carry a correctness signal beyond "tests pass"?* — Liza is genuinely stronger and it is the **default you must work to remove**: it is the only system here putting a binding, independent, SHA-bound semantic verdict on the critical path, plus a cross-task integration pass. But that verdict is an uncalibrated LLM opinion (binding a possibly-wrong verdict makes it *attributable*, not *correct*), it is the most token-expensive topology, and on the highest-volume gate (code review) its default is a single reviewer with no provider-diversity requirement in policy, though doer/reviewer CLI separation is easy to configure. gascity's default build pack does run LLM review before publishing, but leaves the verdict unbound to a commit and bypassable by choosing another formula; its gastown pack trades review for a deterministic, reproducible, higher-throughput floor. Decision rule: if "only an approved, exact reviewed commit becomes durable, by default, including cross-task, even if someone weakens the config" is the requirement → Liza. If "maximize verified-green throughput on a reproducible floor and place strong verdicts surgically" is the requirement → gascity.

---

## 9. Coordination & Communication

**Liza** — Coordination through the YAML blackboard: a **broadcast, shared-state** model. Every agent sees every task's full state, history, and PR-like review comments without explicit routing. Coordination is implicit through state transitions — the blackboard is simultaneously the task board, the communication channel, and the audit trail. Situational awareness is automatic.

**gascity** — A **point-to-point** architecture with more primitives, because supervision is distributed across communicating agents: **Mail** (persistent inter-agent messages as beads), **Nudge** (lightweight tmux notifications), **Hook** (a pinned bead serving as an agent's work queue), **Escalate** (structured severities routed up the hierarchy), plus beads-native groups/queues/channels and convoy/cross-rig dependency notifications. (An earlier version also credited gascity with **Seance**, retrospective session query; that is a Gas Town `gt` command, and gascity's own command map lists it as having no direct equivalent beyond session resume and metadata.)

**Verdict — different trade-offs, not a clear winner.** gascity has more communication *primitives* enabling point-to-point patterns (requests, clarifications, handoffs, escalation), which Liza lacks. Liza's blackboard is a more powerful *coordination substrate* at its scale: shared state gives global visibility without routing decisions, and review interaction is structured communication *through* state. gascity requires explicit routing ("who do I message?"); Liza makes coordination implicit ("what changed on the board?").

---

## 10. Persistence & Recovery

**Liza** — Built for failure: leases expire and tasks become reclaimable; crashed agents/tasks are recoverable (`liza recover-agent`, `recover-task`); a circuit breaker detects systemic failure; failure is a *recorded state transition* (BLOCKED, REJECTED, SUPERSEDED). Recovery is centralized and deterministic — fewer moving parts, no watchdog-of-watchdog. Handoff is structured but forward-only (notes on completion), not retrospective.

**gascity** — Also built for failure, with richer mechanisms: NDI + persistent beads mean "sessions die, work survives"; the Controller's crash-loop counting → quarantine and crash-adoption barrier keep the fleet self-healing; session resume, fork flags and transcript capture let a successor pick up a predecessor's session; session handoff cycles at context limits (PreCompact hooks); the projection of session state is a pure function over observed facts, so a wrong agent action is recoverable and auditable rather than silently durable.

**Verdict — both serious; gascity's is richer, Liza's is simpler.** gascity's self-healing reconciler and session resume/fork are capabilities Liza lacks. Liza's recovery is centralized and deterministic — no retrospective session archaeology, but no quarantine timers to tune and nothing to monitor.

---

## 11. Workflow Definition & Configurability

**This is the heart of Frame A, and gascity wins it decisively.**

**Liza** — Two tiers, one topology family. The full MAS pipeline is a declarative YAML pipeline — roles (type, skills, mandatory docs, allowed operations, timeouts, instance caps), doer/reviewer role-pairs with a review policy, sub-pipelines whose transitions fan out per subtask, go one-to-one or join many-to-one, manually or automatically, and entry points — configurable three ways: a global `~/.liza/pipeline.yaml`, a per-project frozen `.liza/pipeline.yaml`, and `--entry-point` to start mid-pipeline. For lighter work, the **adversarial-pairing skill** coordinates doer/reviewer sessions through a Markdown blackboard. It is opinionated around a doer+reviewer assembly line — and crucially, **review is the grammar's atomic unit**: `internal/pipeline/config.go` hard-rejects any role-pair whose reviewer does not resolve to a real role, so you *cannot author a doer-only pair* through the supported pipeline path. The steps inside a pair are fixed by design (ADR-0035). The shipped roles also carry role-specific prompt blocks; whether a wholly new role runs end to end without Go changes has not been verified.

**gascity** — A genuine small **composition language**:

- **Three validated formula topologies** — `workflow` (sequential steps with a `needs` DAG), `expansion` (parameterized template), `aspect` (parallel analysis passes). *(Upstream Gas Town adds a fourth, `convoy`; the gascity SDK validates three.)*
- **Typed inputs/vars**, single- and multi-parent **inheritance** (`extends`, with circular-extends detection), and **composition** (`compose`/`expand`).
- **Pack composition**: imports, semver/SHA pins, agent patches, per-rig **overlays** with CSS-like per-step overrides, and a 3-layer resolution (rig → town → embedded) that survives upgrades.
- **49 bundled formulas** (core 7, gastown pack 8, default `gascity` pack 34; an earlier ~23 undercounted), a broad **provider-preset catalog** (18 presets), progressive capability levels, and several runtime providers (tmux/subprocess/exec/acp…).

| | Liza | gascity |
|:--|:--|:--|
| Workflow definition | YAML pipeline + Markdown-blackboard skill | TOML formulas (3 topologies) + packs |
| Topologies | One (doer+reviewer chain) | Three (workflow/expansion/aspect) |
| Composition / inheritance / overlays | No (fork-and-edit the frozen pipeline) | Yes (`extends`, `compose`, per-step overlays, SHA pins) |
| Re-skin into a different system | Partly (new role chains in YAML, always as reviewed pairs) | Yes (a different pack = a different product) |
| Built-in review guarantee | **Yes** — binding review is the default floor | **Partial** — the default `gascity` pack's formula reviews, but a formula need not, and `mol-polecat-commit` commits straight to the base branch |

**Verdict — split on two orthogonal axes, no overall winner.** **Expressiveness/genericity: gascity wins clearly** — more topologies, real composition and overlays, typed vars, and a demonstrated ability to reconstruct a whole product (gastown) as config. **Built-in guarantee: Liza wins clearly** — independent adversarial review is a Go-enforced merge precondition and the *default*; its grammar cannot even *name* an unreviewed-merge workflow through the supported path, whereas gascity's grammar can, and ships one (`mol-polecat-commit`), even though its default build formula reviews. A superset grammar raises the expressive ceiling **and** lowers the safe-default floor simultaneously; these are independently dialable. "A grammar that can express 'no review' is not more powerful *for the goal of trustworthy autonomous merges*; a single opinionated topology is not more powerful *for arbitrary orchestration authoring*" — which matters more is goal-relative. (Do not double-book: counting Liza's safety default as an authoring win, or gascity's breadth as a merge-trust win, mis-scores one axis against the other.)

---

## 12. Human Role

**Liza** — The human owns intent and acts as observer/circuit-breaker. Within a sprint, agents are autonomous; between sprints, the human reviews artifacts and steers via CLI. In **Pairing mode**, the human is an active collaborator with approval gates and structured postures (Coach, Challenger, Spike, User Duck). Since June Liza also ships an operator skill (continuous run watching with an incident journal), goal-writing and input-readiness skills, and human-owned `AWAITING HUMAN` blocks.

**gascity** — The human is a **Crew member** with a long-lived workspace (a full git clone, pushing directly to main — "no feature branches"). Interaction is mediated through pack-defined roles (in the gastown pack, "tell the Mayor what you want"). Some formulas include explicit human gates (e.g. `mol-idea-to-plan`'s clarification step), and since June human-gate orders re-nudge pending ones; a rig can route merges to a GitHub PR for human approval (`default_merge_strategy = mr`). An embedded web dashboard (`gc dashboard`) shows per-run detail, transcripts, and stalled or waiting-on-human work.

**Verdict — both keep the human at the boundary; different shapes.** Liza's human steers between sprints with a richer synchronous Pairing mode (collaboration postures gascity has no equivalent of). gascity's is more federated — the human works alongside agents in their own managed Crew workspace, which Liza does not model as a first-class entity. gascity's web dashboard has no Liza counterpart beyond the terminal TUI.

---

## 12b. Decision Flow & First-Pass Intent

*Added 2026-12-08.* Liza's stated design objective is production-ready work on the first pass, without human correction rounds (`README.md`). The human is moved to the edges of the run, not removed: decisions before it, rulings at forks during it. gascity's default build pack is framed differently: a "beginner-friendly" software factory whose full-lifecycle formulas end in "a complete, tested, and reviewed implementation ... The result may remain local, be pushed, or be published as a PR", with a final report naming the "next human action" (gascity-packs `gascity/README.md`, `assets/workflows/build-basic/finalize.md`). Neither project has measured a first-pass production-readiness rate (Liza's README says so explicitly), so this section compares design intent and controls, not outcomes.

| | Liza | gascity default (`gascity` build pack) |
|:--|:--|:--|
| Upfront decisions | The goal-writing skill makes the human take every decision the chosen entry point needs; an independent input-readiness check follows (ADR-0094, ADR-0132) | An agent writes requirements from an "idea" bead, asking "only the minimum question" in interactive mode; headless runs record gaps as Open Questions and continue. No input-readiness check, no decision records. The optional mayor skill interviews the human and asks approval of requirements, plan and task list |
| Behavioral control per agent | 57-mode contract with Tier 0–3 and halt/reset semantics (anti-fabrication, no test tampering, scope discipline) | One shared 4,107-byte worker fragment (claim, close, continuation, PR handoff) for all 14 roles; no failure-mode catalog, tiers or halt conditions ("A successful claim is authorization to execute immediately"). Control is mechanical instead: orchestrator-run, fail-closed check scripts; schema-validated artifacts with traceability IDs; reviewers barred from writing the final verdict |
| Decomposition review | Every planning level is a reviewed pair, rejected before fan-out; quorum 2 on the three decomposition roots | One plan-review step (single synthesizer, no loop); the decomposition itself is not reviewed, has no sizing rule, and does not require per-item acceptance criteria |
| Implementation review | One reviewer per coding task (quorum 1), then an integration phase | Three lanes (acceptance, test evidence, simplicity) plus a synthesizer, looping up to 6 times after parallel implementation |
| During the run | The operator skill watches continuously, keeps a journal, and escalates only at genuine forks; human-owned blocks (ADR-0172) | No build-basic step stops for a human; an exhausted loop fails and blocks downstream work; humans learn of it by mail and the dashboard's "needs operator" view |
| End state | Merged change on the integration branch | Local result by default (push and PR opt-in); workers are told never to merge |

**Verdict — different objectives.** Liza is designed for unattended, first-pass delivery behind decisions a human made in advance, at the cost of a heavy per-agent contract and single-reviewer code review. gascity's default relies on mechanical checks and a strong post-implementation review loop, but leaves intake quality, decomposition review and the merge to the human; it does not aim at first-pass, unattended delivery. Sources: gascity-packs at `5bf643ca`. The decomposition, intake and run-time rows come from a research agent's read of the pack; the worker fragment, the single plan-review step and the intake wording were re-checked in source.

---

## 13. Provider Support

**Liza** — Multi-provider through a data-driven catalog (`provider-catalog.yaml`: Claude Code, Codex, Cursor, OpenCode, Gemini, Mistral, Kimi, Qwen, Copilot, Devin; plus pi built in, and ACP variants). The behavioral contract improves agent quality but is additive; mechanical enforcement constrains any model regardless. Provider diversity is a *preferred*, best-effort review mode on the three planning pairs (§7), not a filter. Integration is effectively binary: a model handles the contract or it doesn't.

**gascity** — Providers are a **configurable data axis, not a Go enum**: builtin presets keyed by typed capability flags (e.g. `SupportsACP`, `SupportsHooks`), so adding an agent is adding a preset entry, not Go branching. A broad catalog (18 presets: claude, codex, gemini, grok, kimi, kiro, cursor, copilot, amp, opencode, mimocode, groq, cerebras, auggie, pi, omp, antigravity, zcode) with progressive capability tiers (terminal-via-tmux at the floor; deeper hooks/session-forking/wrappers above).

**Verdict — gascity is more inclusive here.** Any terminal CLI participates at the floor tier, with deeper capability unlocked progressively, and the provider set is pure config. Liza's catalog is now data-driven too and about ten entries wide, but each CLI needs a catalog entry; there is no terminal floor tier.

---

## 14. Scale & Cost

**Liza** — Cost is dominated by the behavioral contract (every agent pays for it in context), the multi-sprint lifecycle, and the binding-review topology. Context tiers (Full → Working Set → Kernel) manage degradation. A handful of agents per sprint. Since September it ships `liza usage report` (ADR-0144): durable per-turn usage records outside `state.yaml`, provider-reported cost, breakdowns by model, role, agent, task or provider, and attribution to task outcomes. Quota handling moved to `internal/providersignal`: a per-provider block until the announced reset, an elected recovery probe, and auto-commit of work in progress when a session is ended by quota. **No account rotation, cross-provider failover or budget cap.** Concurrency is capped by configuration (3 instances per role, 9 agents per run; admission limits for heavy validation commands, ADR-0209).

**gascity** — Designed for higher concurrency, with first-class machinery and a **governed-resource** model (per-tick wake/create budgets, per-agent `MaxActiveSessions`). It ships **cost visibility** through `gc costs` (added 2026-06-20, after the original snapshot): list-price estimates per run and session, grouped by formula, with unpriced invocations excluded, plus a rolling 24-hour aggregate. Its throttling response is the work ladder's per-seat rate-limit episode (one fresh restart, one alert, the seat paced as degraded). **Correction:** the account-quota rotation (`gt quota rotate`) and cost-tier steering an earlier version credited here are Gas Town (`gt`) features; neither was found in gascity. Neither system *enforces* a budget — enforcement is a 0-0 draw.

**Verdict — roughly even on visibility; gascity ahead on throttling resilience.** Both now record and report cost (Liza attributes it to task outcomes; gascity groups it by run and formula and shows it in a dashboard). gascity's governed dispatch and rate-limit episodes degrade more gracefully than Liza's per-provider block. Neither rotates accounts or enforces a budget.

---

## 15. Maturity & Adoption

**Liza** — `v0.10.0` (2026-11-02) plus 127 commits on `main`; v0.9.0, v0.9.1 and v0.10.0 since June. Single primary author (~97% of non-merge commits since v0.8.0), created January 2026, Apache 2.0, self-implementing since v0.4.0. ~163k non-test LOC + ~370k test (~2.3:1; ~69% of the Go code is tests — verification depth, not API breadth). Upstream of a commercial white-label fork (ADR-0092). Small but real adoption; design coherence from one author, with the corresponding single-maintainer continuity risk.

**gascity** — latest release v1.5.1 (2026-10-24), `edge` at `939bd8461`; releases 1.2.0 to 1.5.1 since May, with a CHANGELOG and release-gate docs. MIT, © Gas City Contributors, organization repo `gastownhall/gascity`. **Not single-author** (an earlier version said it was): Julian Knutsen authored 67% of history up to June and ~47% since; 117 author names since June, top three ~68%, bot identities ~10%; Steve Yegge has no commits since June. ~985k non-test LOC + ~1.9M test in its own code, about 2.8x June — a broader *kind* of artifact (SDK + control plane + bundled state substrate + provider matrix + dashboard) built by a larger team.

**Verdict — gascity is now materially ahead on maturity and governance.** It has a multi-contributor core, a release train and about six times Liza's code, and stays ahead on *operational* and *expressive* surface (control plane, formula grammar, provider breadth, ops tooling); Liza is a single-author project ahead on *correctness* surface (binding gate, failure-mode rigor, test density). Neither has the community scale of CrewAI or BMAD; the design divergences remain more interesting than the adoption counts.

---

## 16. Auditability & Continuous Improvement

**Liza** — Full audit trail as a design feature: the blackboard records every transition, assignment, verdict, rejection reason, and rescoping event (durable, human-readable YAML). Since June it also keeps per-turn usage records, liveness side records and content-addressed tool-result artifacts, and ships a read-only `liza doctor` for install state. Two analysis skills operate on the trail: `/liza-logs` (anomaly patterns, token usage, behavioral signals at sprint boundaries) and `/context-engineering` (context budget, duplicated/missing context, prompt drift). Sprint checkpoints feed findings into the next sprint's configuration. The feedback loop is **built-in and actionable**, but self-contained (grepping your own logs).

**gascity** — A broader, **exported** observability stack: **OpenTelemetry** (OTLP logs+metrics to external backends), an internal event bus + decision-trace recorder, raw event logs and session transcripts, an operation journal, `gc costs`, an embedded **web dashboard** (per-run detail, transcripts, stalled and waiting-on-human cues), and **`gc doctor`** (~62 check constructors, 45 in June, spanning workspace/infra/store health/lifecycle, with blocking-vs-advisory severity and autofix). (An earlier version also listed a Capability Ledger, Seance and an A/B model-eval harness: those are Gas Town features; in gascity the Capability Ledger exists only as a gastown-pack prompt fragment.)

| | Liza | gascity |
|:--|:--|:--|
| Audit trail | Blackboard (YAML, durable, human-readable) + usage records | Beads/Dolt history + event logs + transcripts |
| Analysis tooling | `/liza-logs` + `/context-engineering` (built-in skills), `usage report` | OTLP backends + decision-trace + web dashboard |
| Diagnostics | Circuit breaker, `validate`/`analyze`, read-only `doctor` (install scope) | `gc doctor` (~62 checks + autofix) |
| Telemetry | Agent logs + local usage/liveness records | OTel (metrics + logs to external backends) |

**Verdict — both serious; gascity broader on ops observability.** Liza's analysis is *built-in* and produces actionable findings at sprint boundaries; gascity's telemetry is *exported* (standard OTel, external backends) and its `gc doctor` is a genuine operational capability Liza lacks at that breadth; Liza's `doctor` covers install state only and has no fix mode.

---

## 17. Notable gascity Capabilities

### Genuine, demonstrated strengths (Frame A)

1. **Zero-hardcoded-roles SDK** — the entire product surface is config; the same engine hosts gastown or any user pack with no Go changes. This *is* the genericity the comparison turns on.
2. **Formula/pack composition language** — typed vars, `extends`/`compose`, per-rig overlays, semver/SHA pins, 3-layer resolution. The most expressive workflow-authoring model in this survey.
3. **Kubernetes-style level-triggered Controller** — mechanical liveness (process table, never status files), Erlang/OTP crash-loop quarantine, crash-adoption barrier, typed session state machine. Excellent ops engineering (and a clean Bitter-Lesson/ZFC exemplar).
4. **Beads substrate with 4 providers** — collapses to a JSON file (Liza-light) or scales to SQL-queryable per-row history; a dial Liza lacks.
5. **Cost visibility and rate-limit episodes** — `gc costs` per run and formula; throttled seats restart once and are paced as degraded.
6. **OTel telemetry, `gc doctor` (~62 checks + autofix), web dashboard** — a real operational/observability stack.
7. **A reviewing default** — `gc init`'s default `gascity` pack reviews the plan and the implementation with separate reviewer roles before anything is published.
8. **Broad provider matrix** — 18 presets, capability-flag-typed, any terminal CLI at the floor.
9. **A bundled, SHA-pinned reference pack (gastown)** — proves the SDK's generality is not vaporware; it reconstructs a whole shipping product as config.

### Honest limits of that reach

- gascity's reach is **"can express," not "enforces."** No bundled pack today reconstructs Liza's specific trust stack (binding SHA-bound semantic verdict + Tier-0 behavioral-contract hierarchy). The default build pack's review verdict is not tied to a commit and another formula can bypass it; the gastown pack's refinery is mechanical-but-**agent-executed**.
- The Controller's quality is **orthogonal** to merge-safety: it is pure liveness/scheduling and "makes no code-quality or work-correctness judgment."

---

## 18. Notable Liza Features gascity Lacks

1. **Binding adversarial review with commit-SHA verification** — an independent reviewer's verdict gates merge **by default**, in compiled Go; gascity's default pack reviews before publishing, but the verdict is neither SHA-bound nor compiled.
2. **Failure-mode catalog (57, 14 MAST-mapped) with a completeness instrument** — answers "which documented failure modes are we NOT covering?"; gascity has rich per-role behavioral prose but no central catalog, no MAST mapping, no coverage map.
3. **Tiered invariant system (Tier 0-3) with graceful degradation** — Tier-0 invariants survive context compaction via the Kernel tier; gascity's per-role prompts have no priority structure.
4. **Code-enforced state machine** — the Go supervisor validates every transition; gascity delegates transition judgment to agents (ZFC).
5. **Provider-diversity review (preferred)** — best-effort cross-provider reviewer routing on the three planning pairs; gascity's reviewer roles are providerless.
6. **Pairing mode with collaboration postures** — Coach, Challenger, Spike, User Duck.
7. **Dedicated Integration phase** — a post-merge review of cross-task interactions; gascity gates each branch in isolation.
8. **Explicit context-degradation tiers** — Full → Working Set → Kernel, with defined re-read protocols.
9. **Zero-ops by construction as the default** — pure-Go, single hand-editable file; gascity's *default* work ledger is on the heavier bd/Dolt path (the `file` provider matches Liza but is not the default; infrastructure state is now on daemonless SQLite).

---

## 19. Where They Overlap (The Convergence)

Two Go projects by adjacent design lineages, reaching for the same primitives:

- **Git worktree isolation** as the concurrency boundary.
- **Structured state persistence** surviving crashes.
- **Role-based agent organization** with distinct boundaries.
- **Multi-provider support** — the agent CLI as a replaceable component.
- **Crash recovery** as a first-class concern.
- **Mechanical quality gates before merge** — both require tests/lint/build to pass.
- **CLI-mediated agent interaction.**
- **Human at the boundary** — approve-then-observe, not per-action queues.
- **Runtime-configurable workflows** — pipeline config (Liza) / formulas+packs (gascity), not hard-coded behavior.
- **Deterministic infrastructure invariants in Go** — both keep liveness/scheduling/idempotency mechanical; they differ on whether *merge/review* joins them.
- **Go as implementation language.**

The independent convergence on these suggests they are load-bearing decisions for multi-agent coding systems, not arbitrary choices.

---

## 20. Where They Diverge Most

The fundamental divergence is **what kind of artifact each chooses to be**, and downstream of that, **where each draws the line of Go's authority** and **what each guarantees**.

**Liza** is a **product** that spends determinism on an enforcement *floor* (state machine, forbidden operations, a binding merge gate) and spends LLM judgment on *code review with binding authority*. Its guarantee: an unapproved or different-than-reviewed change does not become durable shared state. Its design center is **correctness-bounded, human-supervisable-scale delivery** where a binding gate is affordable and one bad merge is expensive.

**gascity** is an **SDK** that, by ZFC, refuses to put code-quality judgment in Go — Go transports and detects; agents (via packs) interpret. Its guarantee: work eventually completes despite failing runs (a liveness/idempotency floor), plus whatever a chosen pack assembles on top. Its design center is **a maximally general, well-aging substrate** on which high-concurrency, federated, throughput-oriented orchestrations can be built.

These are not symmetric "rigid vs flexible." Liza's real risk is over-constraint, a lower concurrency ceiling, and an additive contract layer that ages against improving models. gascity's real risk is that **review is not bound to what merges**: its default pack's verdict is not tied to a commit and another formula can bypass it, the bare SDK has no gate, and its trust properties must be *correctly assembled* rather than being guaranteed by construction. Both risks are genuine; neither system is incoherent.

---

## 21. Framework Failure Modes

**Liza** struggles when:
- Work needs flexible, ad-hoc orchestration that fits neither the MAS pipeline nor adversarial-pairing — the pipeline is declarative, but every step must be a doer/reviewer pair.
- High agent counts are needed — a single global state lock + whole-file rewrite caps concurrency by construction.
- Fleet-scale quota governance matters — Liza reports usage and cost and recovers per provider after quota resets, but does not rotate accounts or fail over.
- A workflow author wants composition, inheritance, or overlays — Liza offers fork-and-edit, not a grammar.
- *(Note: the behavioral contract is additive. A model that ignores it is still constrained by the Go supervisor's merge/state floor — but most contract modes are behavioral obligations rather than Go-backed runtime checks.)*

**gascity** struggles when:
- Judgment-level code quality matters beyond what tests catch — there is **no semantic verdict bound to the exact commit at any layer** (the default pack's review gate is LLM-judged but unbound and bypassable; the gastown refinery is mechanical and agent-executed).
- Trustworthy-by-construction is wanted — the default `gc init` pack reviews, but the guarantees still depend on assembly (correct `pack.toml`, the right SHA pin, the right formula: `mol-polecat-commit` skips review).
- A single reader needs to reason about behavioral completeness — the contract is distributed prose fragments with no central catalog, MAST mapping, or tier system, and an overlay can silently weaken a fragment.
- Provider diversity in review is wanted — reviewer roles are providerless.
- Zero-ops simplicity is wanted by default — the default work ledger on `bd` needs a (bd-owned) Dolt server + binaries (which `gc doctor` exists partly to manage); the `file` provider matches Liza but is opt-in.

---

## 22. What Each Could Steal

### What Liza could steal from gascity

1. **A more composable workflow grammar** — formula-style inheritance/overlays/SHA-pins would extend Liza's two-tier model toward per-task reuse without forking pipelines.
2. **Rate-limit resilience** — Liza now reports usage and cost (ADR-0144) and recovers per provider after quota resets; gascity's per-seat rate-limit episodes (restart once, alert once, pace as degraded) are what remains worth taking. (Account rotation, listed here earlier, is a Gas Town feature.)
3. **State and lifecycle health checks** — Liza's `doctor` (ADR-0248) checks install state only and is read-only by design; gascity's covers store health and lifecycle, with autofix.
4. **A web dashboard** — per-run detail, transcripts and waiting-on-human cues served from the binary. (Session query, listed here earlier, is Gas Town's Seance; see [liza-vs-gastown.md](liza-vs-gastown.md).)
5. **Exported OTel telemetry** — for running Liza as fleet infrastructure rather than a solo tool.
6. **A pluggable state substrate** — a `file`-vs-SQL provider dial would let Liza keep zero-ops by default and scale when needed.

### What gascity could steal from Liza

1. **Bind the review verdict to the commit** — the default build pack already blocks publishing on review; recording the reviewed SHA in the verdict and checking it at the durability boundary would close the remaining gap.
2. **Selective code-enforced enforcement at high-stakes boundaries** — for merge authority and review verdicts, a mechanical backstop (a doctor check, a tool-guard hook, or a pack-structural constraint) provides guarantees prompt conventions cannot. ZFC is a fine default; selective enforcement at the durability boundary would strengthen it without abandoning the principle.
3. **A failure-mode catalog with a completeness instrument** — a central, MAST-grounded map so an operator can answer "which modes are uncovered?" instead of assembling the picture from per-role prompts.
4. **A tiered invariant hierarchy** — an explicit priority structure so the load-bearing rules survive context compaction.
5. **Provider-diversity review** — route review to a different model family to break correlated blind spots.
6. **A non-bypassable default** — `gc init`'s default pack already reviews; a structural constraint keeping no-review formulas (`mol-polecat-commit`) out of review-configured cities would make the trustworthy configuration the one you must work to *leave*, not the one you must work to *reach*.

---

## 23. Layering & Integration — Can They Compose?

gascity and Liza sit at the same architectural layer — both external orchestrators wrapping agent CLIs — so direct composition is awkward (you would not run Liza supervising a gascity town or vice versa). But there is a real asymmetry: **gascity can host a "Liza-like" pack** (a doer+reviewer pipeline expressed as formulas), and its default build pack is already close to one — but it reproduces Liza's *shape*, not its *guarantees*, since the binding SHA-bound semantic verdict and Tier-0 behavioral-contract hierarchy are exactly the parts ZFC declines to compile.

The realistic path is **idea exchange, not system layering**:

- Liza adopting gascity's substrate/observability/cost patterns (provider dial, OTel, dashboard, rate-limit pacing) without adopting Dolt or ZFC wholesale.
- gascity adopting Liza's enforcement patterns (a promoted blocking review, selective structural enforcement, a tier system, a completeness map) at high-stakes boundaries without abandoning ZFC everywhere — routed through its own sanctioned mechanisms (doctor checks, hooks, pack-structural constraints) rather than judgment-in-Go.
- A shared standard for agent session events both systems could produce and consume, enabling cross-system session discovery.

---

## 24. Bottom Line

gascity is **a different kind of artifact** from Liza, so the fair verdict is explicitly two-framed:

- **As frameworks (Frame A), gascity wins decisively.** It is a substrate — a CI engine to Liza's single pipeline — with zero hardcoded roles, the most expressive workflow-authoring model in this survey (formulas, composition, overlays, SHA pins), a broad provider matrix, a clean level-triggered control plane, a pluggable state substrate, and real ops/observability tooling. It demonstrably reconstructs a whole product (gastown) as config and can express topology families Liza structurally cannot. If the question is "what is this technology, what range of systems can it express, and how does it age," gascity is the answer.

- **As products (Frame B), Liza keeps a narrower edge.** For "what gives me trustworthy autonomous coding I can run **today**, with minimal ops," Liza's code-backed floor is **guaranteed by construction**: an approval-gated, SHA-bound, independent adversarial review gate as the default (the one place it puts judgment, and it puts it where tests can't reach), plus a code-enforced state machine. Its behavioral-contract layer adds a documented failure-mode catalog with a completeness instrument and a tiered invariant hierarchy, and it keeps a genuinely zero-ops footprint. gascity's default build pack does gate publishing on LLM review, so the difference is not review versus no review but a verdict bound to the exact commit in compiled Go versus an unbound, pack-level verdict another formula can bypass.

The sharpest lesson is about **judgment allocation**, stated precisely. Both systems use code where code is reliable and models where judgment is irreducible — they disagree about which problems fall where, and about whether a *mechanical backstop* for the merge/review boundary is wisdom or a Bitter-Lesson violation. gascity's allocation is coherent and well-aging: gating merges on mechanical truth is correct, spending judgment on fuzzy fleet-liveness is defensible, and refusing to dress an LLM opinion as a guarantee avoids manufacturing false assurance. But no layer binds a correctness judgment to the exact commit before a change becomes durable shared state — and that is a real gap for the "trustworthy today" use case. Liza's allocation puts binding judgment exactly at that boundary and compiles the *binding* (not the opinion) into Go — at the cost of throughput gascity's scale target can't pay per-activity, and with an honest soft spot of its own (the code-review gate defaults to a single reviewer with no provider-diversity requirement, though doer/reviewer CLI separation is easy to configure).

So the recommendation is workload-shaped, and the frame you are in decides which strength is "primary":

- **Building an orchestration system, or betting on how the technology ages?** gascity is the more capable, more general, better-aging foundation — and Liza-like trust can be *assembled* on it, with effort.
- **Running trustworthy autonomous coding today at human-supervisable scale, where one bad merge is expensive and ops should be near-zero?** Liza's enforced floor is the stronger out-of-the-box guarantee, and gascity's assembled equivalent does not yet match its binding semantic verdict.

Each is, in its own design center, the better choice — and neither frame may borrow the other's axis.
