# Architectural Issues

Persistent record of issues identified by architectural analysis skills.

**Last verified:** 2026-08-20 against the pending worktree.

**Targeted health check:** 2026-09-06 refreshed the claims and measurements noted below; this was not a full revalidation and no issue was closed.

**Run-close reconciliation:** 2026-10-27, at `6eb9f9fab4fd1f4b681d8b6d17a6ea419e9514d0`, the architecture consolidation run's close reviewed every open entry against the merged tree and the nine boundary records ([run close](consolidation-run/run-close.md)). It corrected the code references the run moved and recorded the residual of each partial fix; it closed no further issue. Measurements and sizes not tied to a run move keep their earlier dates.

**Verification pass:** 2026-10-27, at `ca8d76a3e`, every entry open before architecture review pass 23 was checked against the working tree. It closed one issue, corrected stale references and counts in place, and added dated updates where code had moved past an entry. Pass 23's two entries were not part of it.

**Skills that contribute here:**
- `systemic-thinking` — Systemic coherence and risk analysis
- `software-architecture-review` — Code-level architectural patterns and smells

## Update Policy

1. Keep unresolved concerns in their thematic sections (load-bearing, tensions, smells, etc.).
2. When an issue is fixed, record it in `Completed Fixes` and `Fixed (Traceability)` with commit references.
3. Do not delete resolved issues from this document without preserving traceability metadata.
4. If a resolved issue is removed from an active section, add/update its `Fixed (Traceability)` entry in the same change.
5. `Fix Details` keeps the long-form rationale; `Fixed (Traceability)` is the canonical index for historical closure.
6. Keep the **Open Issues Summary** table in sync when adding, resolving, or re-prioritizing issues.
7. This document is the sole lifecycle authority for architectural findings. Reviews and assessments may summarize or prioritize a finding, but they must link its anchor here; open/resolved status changes here.

## Table of Contents

- [Update Policy](#update-policy)
- [Open Issues Summary](#open-issues-summary)
- [Structural Load-Bearing Elements](#structural-load-bearing-elements)
  - [Mode Selection Trigger Coupled to Prompt Lexeme](#mode-selection-trigger-coupled-to-prompt-lexeme)
- [Systemic Tensions](#systemic-tensions)
  - [Role-Boundary Severity Drift](#role-boundary-severity-drift)
  - [Merge Execution Authority Split](#merge-execution-authority-split)
  - [Commands Layer Imports Agent Runtime](#commands-layer-imports-agent-runtime)
  - [Cross-Pair Knowledge Required by Single-Pair Reviewers](#cross-pair-knowledge-required-by-single-pair-reviewers)
  - [Status Vocabulary Partition Between Go Constants and Declarative Pipeline](#status-vocabulary-partition-between-go-constants-and-declarative-pipeline)
- [Feedback Loops](#feedback-loops)
  - [Contract Complexity vs Context Pressure](#contract-complexity-vs-context-pressure)
  - [Systemic Discovery Channel Has Two Loss Modes](#systemic-discovery-channel-has-two-loss-modes)
  - [Coverage Basis Is Not Reproducible by Repository Tooling](#coverage-basis-is-not-reproducible-by-repository-tooling)
  - [Issue Registry Resolution Drift](#issue-registry-resolution-drift)
  - [Contract-Driven Safety vs Structural Enforcement Asymptote](#contract-driven-safety-vs-structural-enforcement-asymptote)
- [Assumptions](#assumptions)
  - [Spec Maturity Dependency](#spec-maturity-dependency)
  - [Well-Formed Blackboard State](#well-formed-blackboard-state)
  - [Single-Goal Data Model Constrains Applicability](#single-goal-data-model-constrains-applicability)
- [Stress Points](#stress-points)
  - [Filesystem/Git I/O Contention](#filesystemgit-io-contention)
  - [Manual Sprint Transitions as Scaling Bottleneck](#manual-sprint-transitions-as-scaling-bottleneck)
- [Fragility](#fragility)
  - [Cross-Script State Mutation](#cross-script-state-mutation)
  - [File-Based Spec References Without Version Anchors](#file-based-spec-references-without-version-anchors)
  - [State Validation Composition Gap](#state-validation-composition-gap)
  - [INVARIANTS.md §7 Clean Worktree Not Enforced at Submission](#invariantsmd-7-clean-worktree-not-enforced-at-submission)
  - [INVARIANTS.md §6 Provider Diversity Not Enforced at Verdict Time](#invariantsmd-6-provider-diversity-not-enforced-at-verdict-time)
  - [Custom Roles Render Empty Prompt Blocks](#custom-roles-render-empty-prompt-blocks)
  - [Raw Git Calls Bypass gitenv Hardening](#raw-git-calls-bypass-gitenv-hardening)
  - [Provider Support Crosses the Catalog Boundary](#provider-support-crosses-the-catalog-boundary)
  - [Sliced-Integration Capability Detected by Role-Pair Names](#sliced-integration-capability-detected-by-role-pair-names)
  - [TDD Gate Hardcodes Target-Project Test Conventions](#tdd-gate-hardcodes-target-project-test-conventions)
  - [Secret Redaction Strength Depends on Call Site](#secret-redaction-strength-depends-on-call-site)
  - [State Cache Treats mtime as Publication Identity](#state-cache-treats-mtime-as-publication-identity)
- [Blind Spots](#blind-spots)
  - [Contract Effectiveness Self-Certification](#contract-effectiveness-self-certification)
  - [Initialization Completion Unverifiable](#initialization-completion-unverifiable)
  - [Circuit Breaker Depends on Participant Reporting](#circuit-breaker-depends-on-participant-reporting)
  - [No Source Type for Pre-Implementation Spec Findings](#no-source-type-for-pre-implementation-spec-findings)
  - [Prompt-Build-to-Execution State Drift](#prompt-build-to-execution-state-drift)
  - [No Feedback Signal for Specification Quality](#no-feedback-signal-for-specification-quality)
  - [No Reverse Data Channel in Inter-Pair Transitions](#no-reverse-data-channel-in-inter-pair-transitions)
  - [Retrospective Findings Don't Feed Forward to Next Sprint](#retrospective-findings-dont-feed-forward-to-next-sprint)
  - [Sprint Metrics Lossy at Sprint Boundary](#sprint-metrics-lossy-at-sprint-boundary)
  - [Index Discovery Failures Are Unobservable](#index-discovery-failures-are-unobservable)
  - [Destructive-DB Break-Glass Issued and Consumed by the Same Actor Class](#destructive-db-break-glass-issued-and-consumed-by-the-same-actor-class)
- [Trajectory](#trajectory)
  - [Blackboard Growth Without Pruning](#blackboard-growth-without-pruning)
  - [Role Addition Accelerates Contract Complexity Pressure](#role-addition-accelerates-contract-complexity-pressure)
  - [Anomaly Detail Validation Incomplete](#anomaly-detail-validation-incomplete)
  - [Operation Vocabulary Spans Five Registers](#operation-vocabulary-spans-five-registers)
  - [Spec Corpus Lacks Lifecycle Management](#spec-corpus-lacks-lifecycle-management)
  - [Metrics Collection Without Query Interface](#metrics-collection-without-query-interface)
  - [No Query Layer](#no-query-layer)
  - [Ownership Recovery Bound to Process-Shaped Liveness Evidence](#ownership-recovery-bound-to-process-shaped-liveness-evidence)
- [Cascades](#cascades)
  - [Sub-Pipeline Expansion Multiplies Every Existing Issue](#sub-pipeline-expansion-multiplies-every-existing-issue)
  - [Fan-Out Amplifies Decomposition Errors Across Pipeline Stages](#fan-out-amplifies-decomposition-errors-across-pipeline-stages)
- [Accepted v1 Limitations](#accepted-v1-limitations)
  - [Orchestrator as Single Semantic Interpreter](#orchestrator-as-single-semantic-interpreter)
  - [Supervisor as Single Correctness Gate](#supervisor-as-single-correctness-gate)
  - [Spec Completeness vs Reality](#spec-completeness-vs-reality)
  - [Code Reviewer Structural Accountability Gap](#code-reviewer-structural-accountability-gap)
  - [Restart/Lease Churn Under Load](#restartlease-churn-under-load)
  - [Human Availability as Bottleneck](#human-availability-as-bottleneck)
  - [Dual Contract Delivery Paths](#dual-contract-delivery-paths)
  - [Kill Switch Granularity](#kill-switch-granularity)
- [Structural Debt](#structural-debt)
  - [Provider Stop-Signal Recovery Has Multiple Owners](#provider-stop-signal-recovery-has-multiple-owners)
  - [Worktree Intelligence Refresh Has Multiple Owners](#worktree-intelligence-refresh-has-multiple-owners)
  - [CI Does Not Enforce Cross-Language Quality Gates](#ci-does-not-enforce-cross-language-quality-gates)
  - [Control-Flow Vocabulary Bypasses Domain Ownership](#control-flow-vocabulary-bypasses-domain-ownership)
  - [Python Skill Utilities Lack Quality Parity](#python-skill-utilities-lack-quality-parity)
  - [Ops Concern-Family Ownership Is Nominal](#ops-concern-family-ownership-is-nominal)
- [Completed Fixes](#completed-fixes)
- [Fixed (Traceability)](#fixed-traceability)
- [Fix Details](#fix-details)
  - [SetTaskOutput spec_ref Validation Gap](#settaskoutput-spec_ref-validation-gap)

## Open Issues Summary

| Priority | Category | Issue |
|----------|----------|-------|
| **high** | LOAD-BEARING | [Mode Selection Trigger Coupled to Prompt Lexeme](#mode-selection-trigger-coupled-to-prompt-lexeme) |
| **high** | LOAD-BEARING | [Orchestrator as Single Semantic Interpreter](#orchestrator-as-single-semantic-interpreter) |
| **high** | LOAD-BEARING | [Supervisor as Single Correctness Gate](#supervisor-as-single-correctness-gate) |
| **high** | TENSION | [Role-Boundary Severity Drift](#role-boundary-severity-drift) |
| **high** | TENSION | [Code Reviewer Structural Accountability Gap](#code-reviewer-structural-accountability-gap) |
| **high** | FEEDBACK | [Contract Complexity vs Context Pressure](#contract-complexity-vs-context-pressure) |
| **high** | FEEDBACK | [Systemic Discovery Channel Has Two Loss Modes](#systemic-discovery-channel-has-two-loss-modes) |
| **high** | FEEDBACK | [Coverage Basis Is Not Reproducible by Repository Tooling](#coverage-basis-is-not-reproducible-by-repository-tooling) |
| **high** | FRAGILITY | [Dual Contract Delivery Paths](#dual-contract-delivery-paths) |
| **high** | FEEDBACK | [Contract-Driven Safety vs Structural Enforcement Asymptote](#contract-driven-safety-vs-structural-enforcement-asymptote) |
| **high** | CASCADE | [Sub-Pipeline Expansion Multiplies Every Existing Issue](#sub-pipeline-expansion-multiplies-every-existing-issue) |
| **high** | BLIND SPOT | [No Feedback Signal for Specification Quality](#no-feedback-signal-for-specification-quality) |
| **high** | BLIND SPOT | [No Reverse Data Channel in Inter-Pair Transitions](#no-reverse-data-channel-in-inter-pair-transitions) |
| **high** | CASCADE | [Fan-Out Amplifies Decomposition Errors Across Pipeline Stages](#fan-out-amplifies-decomposition-errors-across-pipeline-stages) |
| **high** | TENSION | [Cross-Pair Knowledge Required by Single-Pair Reviewers](#cross-pair-knowledge-required-by-single-pair-reviewers) |
| **high** | TENSION | [Status Vocabulary Partition Between Go Constants and Declarative Pipeline](#status-vocabulary-partition-between-go-constants-and-declarative-pipeline) — mitigated, open |
| **high** | BLIND SPOT | [Destructive-DB Break-Glass Issued and Consumed by the Same Actor Class](#destructive-db-break-glass-issued-and-consumed-by-the-same-actor-class) |
| **medium** | BLIND SPOT | [Retrospective Findings Don't Feed Forward to Next Sprint](#retrospective-findings-dont-feed-forward-to-next-sprint) |
| **medium** | STRESS POINT | [Manual Sprint Transitions as Scaling Bottleneck](#manual-sprint-transitions-as-scaling-bottleneck) |
| **medium** | STRESS POINT | [Filesystem/Git I/O Contention](#filesystemgit-io-contention) |
| **medium** | TENSION | [Merge Execution Authority Split](#merge-execution-authority-split) |
| **medium** | TENSION | [Spec Completeness vs Reality](#spec-completeness-vs-reality) |
| **medium** | FEEDBACK | [Issue Registry Resolution Drift](#issue-registry-resolution-drift) |
| **medium** | FEEDBACK | [Restart/Lease Churn Under Load](#restartlease-churn-under-load) |
| **medium** | ASSUMPTION | [Well-Formed Blackboard State](#well-formed-blackboard-state) |
| **medium** | ASSUMPTION | [Human Availability as Bottleneck](#human-availability-as-bottleneck) |
| **medium** | TRAJECTORY | [Ownership Recovery Bound to Process-Shaped Liveness Evidence](#ownership-recovery-bound-to-process-shaped-liveness-evidence) |
| **medium** | FRAGILITY | [Cross-Script State Mutation](#cross-script-state-mutation) |
| **medium** | FRAGILITY | [File-Based Spec References Without Version Anchors](#file-based-spec-references-without-version-anchors) |
| **medium** | FRAGILITY | [INVARIANTS.md §7 Clean Worktree Not Enforced at Submission](#invariantsmd-7-clean-worktree-not-enforced-at-submission) |
| **medium** | FRAGILITY | [INVARIANTS.md §6 Provider Diversity Not Enforced at Verdict Time](#invariantsmd-6-provider-diversity-not-enforced-at-verdict-time) |
| **medium** | FRAGILITY | [Custom Roles Render Empty Prompt Blocks](#custom-roles-render-empty-prompt-blocks) |
| **medium** | FRAGILITY | [Raw Git Calls Bypass gitenv Hardening](#raw-git-calls-bypass-gitenv-hardening) |
| **medium** | FRAGILITY | [Provider Support Crosses the Catalog Boundary](#provider-support-crosses-the-catalog-boundary) |
| **medium** | BLIND SPOT | [Contract Effectiveness Self-Certification](#contract-effectiveness-self-certification) |
| **medium** | BLIND SPOT | [Initialization Completion Unverifiable](#initialization-completion-unverifiable) |
| **medium** | BLIND SPOT | [Circuit Breaker Depends on Participant Reporting](#circuit-breaker-depends-on-participant-reporting) |
| **medium** | BLIND SPOT | [Sprint Metrics Lossy at Sprint Boundary](#sprint-metrics-lossy-at-sprint-boundary) — mitigated, open |
| **low** | ASSUMPTION | [Spec Maturity Dependency](#spec-maturity-dependency) |
| **low** | ASSUMPTION | [Single-Goal Data Model Constrains Applicability](#single-goal-data-model-constrains-applicability) |
| **low** | BLIND SPOT | [No Source Type for Pre-Implementation Spec Findings](#no-source-type-for-pre-implementation-spec-findings) |
| **low** | BLIND SPOT | [Prompt-Build-to-Execution State Drift](#prompt-build-to-execution-state-drift) |
| **low** | BLIND SPOT | [Index Discovery Failures Are Unobservable](#index-discovery-failures-are-unobservable) |
| **low** | TRAJECTORY | [Blackboard Growth Without Pruning](#blackboard-growth-without-pruning) — mitigated, open |
| **low** | TRAJECTORY | [Role Addition Accelerates Contract Complexity Pressure](#role-addition-accelerates-contract-complexity-pressure) |
| **low** | TRAJECTORY | [Anomaly Detail Validation Incomplete](#anomaly-detail-validation-incomplete) — mitigated, open |
| **low** | TRAJECTORY | [Operation Vocabulary Spans Five Registers](#operation-vocabulary-spans-five-registers) |
| **low** | TRAJECTORY | [Spec Corpus Lacks Lifecycle Management](#spec-corpus-lacks-lifecycle-management) |
| **low** | TRAJECTORY | [Metrics Collection Without Query Interface](#metrics-collection-without-query-interface) — mitigated, open |
| **low** | TENSION | [Commands Layer Imports Agent Runtime](#commands-layer-imports-agent-runtime) |
| **low** | TRAJECTORY | [No Query Layer](#no-query-layer) |
| **low** | ACCEPTED v1 | [Kill Switch Granularity](#kill-switch-granularity) |
| **low** | FRAGILITY | [State Validation Composition Gap](#state-validation-composition-gap) |
| **low** | FRAGILITY | [Sliced-Integration Capability Detected by Role-Pair Names](#sliced-integration-capability-detected-by-role-pair-names) |
| **medium** | STRUCTURAL DEBT | [Provider Stop-Signal Recovery Has Multiple Owners](#provider-stop-signal-recovery-has-multiple-owners) |
| **medium** | STRUCTURAL DEBT | [Worktree Intelligence Refresh Has Multiple Owners](#worktree-intelligence-refresh-has-multiple-owners) |
| **medium** | CROSS-CUTTING | [CI Does Not Enforce Cross-Language Quality Gates](#ci-does-not-enforce-cross-language-quality-gates) |
| **medium** | CROSS-CUTTING | [Control-Flow Vocabulary Bypasses Domain Ownership](#control-flow-vocabulary-bypasses-domain-ownership) |
| **medium** | SUBSYSTEM CONCERN | [Python Skill Utilities Lack Quality Parity](#python-skill-utilities-lack-quality-parity) |
| **medium** | FRAGILITY | [TDD Gate Hardcodes Target-Project Test Conventions](#tdd-gate-hardcodes-target-project-test-conventions) |
| **medium** | STRUCTURAL DEBT | [Ops Concern-Family Ownership Is Nominal](#ops-concern-family-ownership-is-nominal) |
| **medium** | FRAGILITY | [Secret Redaction Strength Depends on Call Site](#secret-redaction-strength-depends-on-call-site) |
| **medium** | FRAGILITY | [State Cache Treats mtime as Publication Identity](#state-cache-treats-mtime-as-publication-identity) |

**Counts:** 17 high, 30 medium, 16 low — 63 open issues total. *(2026-10-27, architecture review Adversarial pass: added the call-site-dependent secret redaction and the mtime-only state cache identity, and extended Control-Flow Vocabulary with the circuit-breaker pattern residue. 2026-10-27, verification pass: closed the sprint-completion scope tension, corrected stale references and counts, and recorded unlisted partial fixes. 2026-10-27, architecture review pass 23 (Complexity lens): added the TDD-gate test-convention fragility and the nominal ops concern-family ownership. 2026-10-27, post-close reassessment: the code quality reassessment and architecture-review health check added the sliced-integration name fingerprint and updated the provider-catalog, coverage-basis and CI-gate entries. 2026-10-27, run close: the final reconciliation corrected moved code references and recorded the residual of the partially fixed entries (Commands Layer Imports Agent Runtime, Coverage Basis, Control-Flow Vocabulary, Provider Stop-Signal Recovery); it closed nothing further, so the counts stand. 2026-10-27: the A9 boundary checkpoint closed the supervisor.go decomposition, with C1 the configured agent lease duration and with C2 and C3 the canonical provider identity gap. 2026-10-26: the A8 boundary checkpoint closed the prompts-to-ops dependency. 2026-10-26: the A7 boundary checkpoint closed the init.go and watch.go decompositions and, with C4, the duplicate initialization implementations. 2026-10-25: the A4 boundary checkpoint closed the proceed.go decomposition; the A2 boundary checkpoint closed the embedded.go split. 2026-09-20: CLI help alignment closed the SetTaskOutput spec_ref gap after register reconciliation added the operation-vocabulary trajectory and mitigated seven issues. 2026-08-20: ADR-0113 and the merged sliced-integration acceptance tests resolved the integration-closure issue. The 2026-07-25 review follow-up added the non-reproducible coverage basis; the Adversarial architecture pass added the canonical-provider-identity concern; a systemic-thinking pass over `specs/architecture/` added the status-vocabulary partition, the destructive-DB break-glass authority, and the process-shaped liveness evidence behind ownership recovery — the last reframed from ASSUMPTION to TRAJECTORY after ADR-0085:68 was found to record the exclusion deliberately. A MAS-focused systemic pass added the discovery-channel, integration-closure, and circuit-breaker sensing issues, and extended Dual Contract Delivery Paths to cover the project pipeline control plane.)*

---

## Structural Load-Bearing Elements

Single points of failure with no redundancy or validation mechanism.

### Mode Selection Trigger Coupled to Prompt Lexeme

**Skill:** systemic-thinking
**Category:** LOAD-BEARING

**Issue:** Mode selection in CORE depends on detecting specific bootstrap wording (`"You are a Liza ... agent"` for Liza mode, `MODE: SUBAGENT` for subagent mode). The prompt template (`base_prompt.tmpl`) currently generates matching wording (`"You are a Liza {{.Role}} agent"`), so there is no active mismatch. However, because gate semantics and approval behavior branch entirely on this lexical detection, the coupling is load-bearing despite being outside the blackboard/state machine. A template edit, prompt builder refactor, or alternative CLI integration that changes the wording would silently change mode without any structural guard.

**Implication:** Mode detection correctness depends on convention alignment between two independently maintained artifacts (CORE.md detection table and prompt templates). No compile-time or runtime check validates this alignment.

**Current mitigation:** Prompt template output currently matches CORE.md detection patterns. Builder tests (`builder_test.go`) assert the expected prefix, providing regression coverage.

**Update (2026-10-27, verification pass):** Partly mitigated, still open. The template and CORE.md now share the brand macro (`base_prompt.tmpl:2`, `contracts/CORE.md:33`). The session-context hook (`internal/embedded/hooks/session-context.sh:180-206`, `6ed315eb4`) also selects the mode contract from the `*_AGENT_ID` environment variable, a second, non-lexical signal. It does not compare that signal with the prompt wording or fail on divergence, and no detected mode is recorded in state.

**Future options:**
- Add explicit mode declaration outside free-text prompt (e.g., structured field/environment variable)
- Add startup self-check that fails fast when expected mode and detected mode diverge
- Record detected mode in blackboard state for runtime observability

---

## Systemic Tensions

Design contradictions that create structural friction.

### Role-Boundary Severity Drift

**Skill:** systemic-thinking
**Category:** TENSION

**Issue:** Vision-level contract text classifies role-boundary violations as Tier 0 (contract termination), while the active Multi-Agent mode contract classifies the same class of violations as Tier 1. The same behavioral breach therefore has two incompatible severities across authoritative artifacts.

**Implication:** Violation handling semantics become document-dependent, so recovery behavior can vary by which artifact an agent or operator treats as canonical.

**Current mitigation:** None structural; conflict is resolved ad hoc by whichever document is consulted first.

**Future options:**
- Align role-boundary severity to a single tier across all mode and vision artifacts
- Add consistency checks in contract maintenance workflow for severity-classified rules
- Publish one canonical severity table referenced by all contracts

### Merge Execution Authority Split

**Skill:** systemic-thinking
**Category:** TENSION

**Issue:** Task/worktree protocols state that Code Reviewer executes merge on approval, while role/supervision architecture defines Code Reviewer as read-only and supervisor as the merge executor. Merge authority and operational responsibility are split across documents.

**Implication:** Integration ownership is ambiguous, weakening accountability and making post-incident reconstruction of merge authority less reliable.

**Current mitigation:** Runtime flow appears supervisor-driven in architecture documents, so practical execution tends to converge despite specification drift.

**Future options:**
- Normalize all protocol docs to one merge authority model
- Record merge executor identity explicitly in task history for auditability
- Add validation/docs linting to flag authority contradictions across artifacts

**Update (2026-10-27, verification pass):** Partly resolved, still open. The second option has landed: `recordMergeCompletion` (`internal/ops/merge_finalize.go:137-150`) records the merging agent and commit on `TaskEventMerged`. The contradiction has moved rather than gone: `specs/protocols/worktree-management.md:10,54,56` now name the Supervisor as merge executor, while `contracts/MULTI_AGENT_MODE.md:41` ("Review and merge") and `specs/build/1 - Vision.md:299` ("Reviews and merges") still give it to the Code Reviewer.

### Commands Layer Imports Agent Runtime

**Skill:** software-architecture-review
**Category:** TENSION
**Coupled with:** [No Query Layer](#no-query-layer)

**Issue:** Three production command files — `status.go`, `repair_agent_pool.go`, and `resume.go` — import `internal/agent`. The CLI presentation/control layer therefore depends directly on runtime implementation for wake-trigger diagnosis and agent-pool lifecycle behavior.

**Implication:** The CLI layer has a compile-time dependency on agent internals. Runtime changes can ripple into command implementations, and query/control responsibilities do not have a stable boundary.

**Current mitigation:** The status dependency is a pure query; the repair and resume dependencies are explicit lifecycle operations rather than hidden mutations.

**Future options:**
- Move `DetectOrchestratorWakeTriggers` to `models/diagnostics.go` (already partially serves as query home)
- Define an application/service boundary for agent-pool repair and resume operations
- Accept and document `commands` as the runtime control adapter

**Update (2026-10-27, A9 boundary and run close):** Partly narrowed, still open. Of the three files named above only `internal/commands/status_orchestrator.go` still imports `internal/agent` (`agent.DetectOrchestratorWakeTriggersForProject`, `agent.OrchestratorWakeResult`); `status.go`, `repair_agent_pool.go` and `resume.go` import none of it, and every launch and provider-signal capability they use lives in `agentlaunch` and `providersignal`. `internal/tui/view_agents.go` keeps one pure query (`agent.RolePauseReason`). Both edges are rationale-carrying entries of the A9 allowlist (`internal/testguard/archguard/area_a9_test.go`), checked by `TestK4ImportDirectionGuard`. The residual is the compile-time dependency for wake-trigger diagnosis; the first option above (a query home in `models`) was not taken, so the entry stays open with [No Query Layer](#no-query-layer). Evidence: [A9 boundary record](consolidation-run/a9-boundary.md), G2 and G6.

### Cross-Pair Knowledge Required by Single-Pair Reviewers

**Skill:** systemic-thinking
**Category:** TENSION
**Related:** [No Feedback Signal for Specification Quality](#no-feedback-signal-for-specification-quality), [No Reverse Data Channel in Inter-Pair Transitions](#no-reverse-data-channel-in-inter-pair-transitions)

**Issue:** Reviewers validate both the doer's artifact and its `output[]` decomposition into downstream tasks. Artifact review is within-domain ("is this plan sound?"). Decomposition review is cross-domain ("will these entries make good inputs for the next pair?"). The Epic Plan Reviewer must understand what makes a good US Writer input; the Code Plan Reviewer must understand what makes a good Coder input. This knowledge remains embedded in reviewer prompt checklists, and the reviewer is the final quality gate before a transition fans out child tasks.

**Implication:** The reviewer's decomposition judgment is the single most consequential quality gate in the pipeline — it controls fan-out scope and shape — yet it operates on cross-pair knowledge that the role's structural position doesn't naturally provide.

**Current mitigation:** The deployed reviewer prompt templates contain decomposition-specific checklists and canonical validation rules. These improve consistency but do not provide a reverse quality signal from downstream execution.

**Future options:**
- Downstream pair signals decomposition quality back to the reviewer pair (structural feedback, not just anomaly logging)
- Decomposition validation as a separate gate from artifact review (two verdicts per submission)
- Iteration cap calibration per role-pair to bound the cost of bad decomposition before detection

### Status Vocabulary Partition Between Go Constants and Declarative Pipeline

**Skill:** systemic-thinking
**Category:** TENSION
**Related:** [Sub-Pipeline Expansion Multiplies Every Existing Issue](#sub-pipeline-expansion-multiplies-every-existing-issue), [Sprint Metrics Lossy at Sprint Boundary](#sprint-metrics-lossy-at-sprint-boundary), [Sprint Completion Signal Diverges from Active Scope](#sprint-completion-signal-diverges-from-active-scope)

**Issue:** The role vocabulary was deliberately unified — ADR-0024 introduced dual role names as acknowledged debt, ADR-0045 made roles derived from YAML with no hardcoded constants, ADR-0047 paid the debt off and deleted the conversion machinery. The status vocabulary never received that treatment and now carries the same duality in a worse form. `internal/models/task_status.go:13-19` binds generic Go identifiers to code-pipeline-specific values: `TaskStatusReady = "DRAFT_CODE"`, `TaskStatusReadyForReview = "CODE_TO_REVIEW"`, `TaskStatusApproved = "CODE_APPROVED"`. Meanwhile `internal/embedded/pipeline.yaml` carries 70 distinct status literals across its 10 role-pairs, and the accessors in `internal/pipeline/resolver_status.go` convert them with a raw `models.TaskStatus(s.Initial)` — no validation against the constant set. Two paths therefore coexist for the same question: resolver lookups that follow the declarative pipeline, and constant comparisons that silently mean "the coding pipeline only." `internal/ops/release_claim_descriptor.go` contains both. The consequence is already visible in generically-named surfaces: `internal/models/sprint.go:134-166` computes in-progress and blocked counts against code-only constants, and `taskStatusSection` (`internal/ops/sprint_summary.go:55-82`) renders a table labeled MERGED/APPROVED/IMPLEMENTING/REJECTED that counts code-only values — so a task sitting in `ARCHITECTURE_APPROVED`, `CODING_PLAN_TO_REVIEW`, or `US_TO_REVIEW` is neither in-progress nor done in the system's own reporting. The architecture states the pipeline is declarative; the status layer is a partial hardcoded mirror of it.

**Implication:** Each new sub-pipeline extends the region of the state space that generically-named Go surfaces cannot see, so the declarative pipeline's reach shrinks relative to its stated scope rather than growing.

**Current mitigation:** Resolver-based accessors (`InitialStatus`, `ExecutingStatus`, `SubmittedStatus`, `ReviewingStatus`, `ApprovedStatus`) exist and are used on the claim/release path; `ComputeSprintMetricsWithTerminalStates` and `AllPlannedTasksTerminalWith` accept pipeline-supplied terminal states. The partition is partially bridged, not closed.

**Traceability (#161, mitigated):** [ADR-0145](ADR/0145-rejection-rca-gate.md) reuses `BLOCKED` with typed reason `rejection_rca_required` and a record/disposition predicate instead of adding another pipeline status. The existing partition remains open.

**Future options:**
- Derive the status constant set from the pipeline YAML at load time, as ADR-0045 did for roles
- Validate YAML status literals against a known set at config-validation time so unknown statuses fail loudly
- Rename code-pipeline constants to match their values, making the remaining hardcoded scope legible at every call site

---

## Feedback Loops

Self-reinforcing patterns that can amplify failures.

### Contract Complexity vs Context Pressure

**Skill:** systemic-thinking
**Category:** FEEDBACK

**Issue:** The contract is the mechanism that suppresses agent failure modes. It competes for the same resource agents need to do work: context tokens. The 2026-09-06 repository baseline is 799 lines of `contracts/CORE.md`, 221 lines of `contracts/MULTI_AGENT_MODE.md`, and 252 lines of `contracts/AGENT_TOOLS.md` — 1,272 lines before repository orientation, role-specific skills, blackboard state, or task specifications. The tier architecture and kernel appendix address degradation after it happens, but each new clause still consumes context that makes the remaining rules harder to retain.

**Implication:** The contract will hit a ceiling where adding another clause to prevent failure mode N+1 degrades compliance with clauses 1 through N, and no tier architecture can compensate because the contract must be loaded before tiers can be evaluated.

**Future options:**
- Contract compression (semantic deduplication, remove examples that models don't need)
- Conditional loading (only load clauses relevant to current role/task type)
- Structural enforcement replacing behavioral rules (move more rules into Go code, reducing contract size)
- Measure contract-to-work ratio across sessions to detect the ceiling empirically

**Partial address (2026-09-14):** measurement of a complete multi-agent run
found the rendered prompt, not the contract, to be the dominant payload —
the resolved reference context (inlined carrier documents) was 85% of all
prompt bytes, and 11.7% of all bytes were direct-reference sections already
present verbatim in a carrier inlined in full in the same prompt.
`internal/referencecontract.RenderCarriers` now emits such a reference as a
one-line pointer to the carrier instead of a second copy; the reference stays
discoverable and its provenance stated, and a reference pinned at a different
blob than the inlined carrier is never elided.
`internal/prompts/promptbench` is the instrument: a synthetic fixture
calibrated to the measured run's shape, a per-section and per-site
measurement, and a committed baseline. On that fixture the change removed
9.5% of the rendered prompt with every non-carrier section byte-identical.
This is the "measure ... empirically" option, partly instrumented; the
contract-side options above are unaddressed.

**Second partial address (2026-09-17):** the same corpus, re-measured at 558
prompts, put the direct references declared by *ancestor* carriers — the
epic behind an architecture plan, the architecture plan behind a code plan —
at 23% of all prompt bytes (31% of coder prompts). `roles.md` already
limited the read set to the assigned carrier and its declared references;
the renderer over-delivered. `RenderCarriers` now renders an ancestor
carrier's references as one-line pointers to their pinned revision
(`Carrier.ElideRefs`, set by the compositor per ADR-0139); validation of
every reference is unchanged. On the calibrated fixture: 413,308 -> 278,994
bytes (-32.5%), all of it in the two ancestor rows. Whether agents re-read
the pointed sections, and how often, is the open question the next run's
cache-read accounting should answer.

**Routed out, open attribution:** the same run showed ~40 KB per session of
duplicate skill/reference reads — two skills read twice each. Those are
agent-side reads, not rendered prompt bytes; the engine emits only the skill
*names* (`skills-affinity` block, `mandatory-docs: []` for every role), so no
render change can dedupe them. Untested either way: the `skills-affinity`
block names skills to roles whose CORE.md Protocol References separately
mandate the same reads, and two independent read instructions for one skill
is a plausible engine-side cause of the doubled read. That attribution is
recorded here as an open question, not a finding, so it is not lost with the
routing.

### Systemic Discovery Channel Has Two Loss Modes

**Skill:** systemic-thinking
**Category:** FEEDBACK
**Related:** [Issue Registry Resolution Drift](#issue-registry-resolution-drift), [Cross-Script State Mutation](#cross-script-state-mutation)

**Issue:** The role contract declares every unresolved `systemic-thinking` discovery an Orchestrator wake trigger, while runtime detection wakes only for `urgency: immediate`. The skill assigns `deferred` urgency by default, so the normal systemic finding does not activate its declared consumer. When an immediate discovery is processed, the wake prompt permits `set-discovery-disposition <id> deferred` without first writing the issue registry, although the blackboard schema defines `deferred` as confirmation that the Orchestrator wrote to `ISSUES_FILE`. The disposition operation mutates only blackboard state.

**Implication:** MAS architectural risks can remain permanently untriaged or appear durably acknowledged when no durable record exists.

**Current mitigation:** Immediate discoveries do wake the Orchestrator, disposition values are validated, and the Git-tracked registry can be audited manually. These controls do not connect default systemic discoveries to a consumer or bind registry persistence to disposition.

**Future options:**
- Add an unresolved-systemic-discovery wake condition distinct from immediate implementation discoveries
- Make deferred disposition and registry persistence one recoverable operation
- Represent evaluation and persistence as separate states so incomplete disposition is observable

### Coverage Basis Is Not Reproducible by Repository Tooling

**Skill:** software-architecture-review
**Category:** FEEDBACK
**Related:** [Issue Registry Resolution Drift](#issue-registry-resolution-drift)

**Issue:** The repository's `make test` target runs without coverage instrumentation. `make coverage` creates a temporary profile without `-coverpkg=./...`, opens the HTML report, and removes the profile on exit. The architecture review's 80.7% result came from a separate cross-package run whose raw profiles and deduplication implementation were not retained, so that exact basis cannot be regenerated from repository tooling. *(Command behavior verified in `Makefile`, 2026-09-06.)*

**Implication:** Coverage claims can look current after their evidence has disappeared, and repeated reviews must trust prose rather than execute a repository command to verify the same measurement.

**Direction:** Make the default coverage command produce the cross-package basis, retain a deterministic summarization method, and replace the dated historical summary with a freshly generated artifact.

**Update (2026-10-27, run close):** Partly resolved, still open. The run's coverage-basis scope merged `de166d2d83ab9d3a5c9bb940add7f8c2295aec46`: `make coverage` now runs `go test -coverpkg=./... -coverprofile=…`, and `docs/TESTING.md` states the whole-module basis (local, non-gating); its acceptance manifest is `consolidation-run/acceptance-coverage-basis.json`. The first Direction clause is therefore delivered and the "without `-coverpkg=./...`" claim in the Issue above is superseded. The residual is the other two clauses: no deterministic summarization method and no freshly generated, retained coverage artifact exist, and the temporary profile is still removed on exit, so a figure cannot be regenerated and compared from a retained artifact.

**Update (2026-10-27, code quality reassessment):** CI coverage regressed from decorative to absent. The non-blocking Codecov upload step was removed from `.github/workflows/`, and no workflow generates or retains a coverage profile. `make coverage` remains interactive and self-deleting, so there is still no reproducible artifact to compare against.

### Issue Registry Resolution Drift

**Skill:** systemic-thinking
**Category:** FEEDBACK

**Issue:** The architectural issues registry is treated as the durable source of resolved-vs-open architectural risk, but its own resolution claims can diverge from live internal behavior. A prior example was the `submit-for-review` `commit_sha` item: the registry treated it as resolved while internal CLI/ops surfaces still required caller-provided SHA. That creates a reinforcing loop where planning and review work trusts the registry, then inherits stale assumptions, then perpetuates stale status.

**Implication:** Architectural debt tracking becomes self-invalidating: "resolved" no longer means the risk is absent in current runtime surfaces.

**Current mitigation:** Manual source verification during reviews can detect the mismatch, but only when a reviewer re-audits internals.

**Update:** The `submit-for-review` example was addressed on 2026-04-25 by allowing worktree-local commit refs (`HEAD`) and defaulting omitted refs to `HEAD`. The meta-risk remains: registry resolution claims need validation artifacts.

**Future options:**
- Add automated checks that verify each "resolved" entry against current code contracts
- Require a validation artifact (test/doc/assertion) link for every resolved architectural issue
- Add a `REGRESSED` status class to avoid binary resolved/unresolved drift

### Contract-Driven Safety vs Structural Enforcement Asymptote

**Skill:** systemic-thinking
**Category:** FEEDBACK
**Related:** [Contract Complexity vs Context Pressure](#contract-complexity-vs-context-pressure)

**Issue:** The architecture has two enforcement strategies operating simultaneously. The 799-line CORE.md suppresses agent failure modes through behavioral rules loaded into context. The Go binary (`liza`) enforces structural invariants through code (supervisor-assigned work, lease management, state-machine validation, and the `ops` layer). ADR-0011 and ADR-0030 explicitly chose structural enforcement over behavioral compliance. Yet the most critical safety properties — no fabrication, no test corruption, no unapproved state change — still require semantic judgment and cannot be fully reduced to runtime checks. Each new structural enforcement removes a mechanical rule from the contract, leaving a higher concentration of the hard-to-enforce behavioral residue.

**Implication:** The contract will asymptotically approach a core of pure behavioral rules that cannot be structurally enforced, and that residue is precisely the set the system was designed to solve.

**Current mitigation:** The tier architecture (Tier 0 hard invariants vs Tier 2-3 best-effort) explicitly acknowledges that some rules are non-negotiable and others degrade gracefully — but doesn't address the dynamic where the non-negotiable set becomes the entire contract.

**Future options:**
- Accept the asymptote explicitly: document which rules are permanently behavioral and invest in detection rather than prevention (e.g., post-hoc audit of fabrication)
- Structural proxies for semantic properties (e.g., require validation command output in commit metadata to structurally enforce "no unvalidated success")
- Adversarial testing to measure behavioral rule compliance under context pressure empirically

---

## Assumptions

Implicit dependencies that constrain system behavior.

### Spec Maturity Dependency

**Skill:** systemic-thinking
**Category:** ASSUMPTION

**Issue:** "Specs substantially complete before work" ties throughput to spec maturity and creates dependency on continuous human availability for spec evolution.

**Implication:** When specs incomplete or human constrained, throughput collapses rather than degrading gracefully.

**Addressed by:** BLOCKED resolution via `human_notes`. Human-owned decisions known at authoring time are Design prerequisites that settle or are explicitly awaited before dependent outputs freeze, with planning doers able to raise `AWAITING HUMAN` ([ADR-0199](ADR/0199-human-decisions-before-freeze-and-reviewed-correction-placement.md)); decisions discovered later still use BLOCKED resolution.

### Well-Formed Blackboard State

**Skill:** systemic-thinking
**Category:** ASSUMPTION

**Issue:** CLI commands assume blackboard fields (current_task, review_lease_expires, integration_branch) are present and well-formed. Limited defensive handling for corrupted or partial state.

**Implication:** Single malformed entry can cascade into systemic stop conditions across all roles.

**Current mitigation:** `liza validate` checks invariants and lists every violation. Mutation-path validation refuses only violations the mutation adds ([ADR-0165](ADR/0165-mutation-validation-refuses-only-introduced-violations.md)), so a malformed record a mutation does not touch no longer stops it; the record is warned about on each mutation until repaired. Every `Modify` transaction refuses anomaly violations it adds ([ADR-0166](ADR/0166-anomaly-records-validated-at-write-boundary.md)), so no writer can persist a record like D83's. Still open: ordinary writes of other entities do not run entity validation, and reads still assume well-formed fields.

**Future options:**
- Schema validation on every state read
- Auto-repair for common corruption patterns
- Quarantine malformed entries rather than fail-stop

### Single-Goal Data Model Constrains Applicability

**Skill:** systemic-thinking
**Category:** ASSUMPTION

**Issue:** The active blackboard schema has exactly one `goal` section, one `sprint` section, and a `tasks` array. Tasks represent hierarchical relationships through `ParentTask` and `ParentTasks` (`internal/models/task.go`), populated by transition execution (`internal/ops/transition_children.go`, `transition_cohort.go`). Completed sprints are preserved in full archive files and summarized in `sprint_history`, so the system now has historical memory. The remaining structural limit is one active goal and sprint at a time: concurrent goals and a visible multi-sprint backlog cannot be represented in active state. Historical summaries also retain only a small subset of sprint metrics. *(Hierarchy claim corrected 2026-09-06.)*

**Implication:** Liza remains structurally a single-goal-at-a-time system. Teams that need concurrent objectives or portfolio planning require a schema and query-model change rather than a configuration switch.

**Future options:**
- Document as explicit v1 limitation in vision and deployment docs
- Extend sprint history with planning-relevant metrics
- Goal array with per-goal task filtering
- Backlog section separate from active sprint scope

---

## Stress Points

Bottlenecks that emerge under load.

### Filesystem/Git I/O Contention

**Skill:** systemic-thinking
**Category:** STRESS POINT

**Issue:** Worktree creation, review assignment, and integration operations still funnel through one repository and filesystem. The former concurrent-merge corruption risk has been addressed: integration now uses working-tree-less `merge-tree`/`commit-tree` construction and compare-and-swap `update-ref` with bounded retries. The remaining concern is shared-resource pressure — concurrent worktree creation, object-database access, hooks, and retrying branch updates can saturate I/O or exhaust the bounded retry budget under load.

**Implication:** The primary failure mode is now throughput degradation or a recoverable integration failure, not silent branch corruption. It becomes relevant as concurrent agent and worktree counts grow.

**Current mitigation:** Agents operate in separate worktrees; integration updates are atomic and retry on concurrent ref changes.

**Future options:**
- Worktree pool pre-creation
- Instrument repository I/O and CAS retry exhaustion before adding serialization
- Queue only the operations shown by measurements to contend

### Manual Sprint Transitions as Scaling Bottleneck

**Skill:** systemic-thinking
**Category:** STRESS POINT
**Related:** [Human Availability as Bottleneck](#human-availability-as-bottleneck)

**Issue:** Manual/checkpoint transitions remain at trust boundaries in the deployed multi-stage topology. The configured pipeline contains 10 role-pairs, and a feature can traverse several reviewed stages before coding and integration. Human checkpoints are therefore structural rather than exceptional, so throughput is partly capped by response time at each manual boundary regardless of available agent capacity.

**Implication:** The system's throughput ceiling shifts from "agent capacity" toward "human gate frequency × pipeline depth" — adding more agents does not help when the bottleneck is response time at configured manual boundaries.

**Current mitigation:** The Planning Transition Gate reduces this from a two-step flow to a single checkpoint: the orchestrator checkpoints with `checkpoint_trigger: PLANNING_COMPLETE`, the human reviews and resumes, and child tasks are created automatically by the resume's transition pass. This eliminates the separate `liza proceed` step for pipeline-configured transitions. Human review at sprint boundaries remains the trust mechanism.

**Future options:**
- Allow configurable auto-proceed for low-risk transitions (e.g., code-plan → coding when plan approval rate is high)
- Batch multiple pipeline transitions into single human review gate
- Async notification with timeout-based auto-proceed for non-critical pipelines

---

## Fragility

Partial failure modes with unclear recovery.

### Cross-Script State Mutation

**Skill:** systemic-thinking
**Category:** FRAGILITY

**Issue:** State mutation distributed across CLI commands (`liza claim-task`, `liza wt-merge`, `liza clear-stale-review-claims`) with shared transactional boundary via the Go binary's internal locking. Cross-command assumptions about state shape are type-checked at compile time.

**Implication:** Partial failure in any command can leave blackboard logically consistent but operationally stuck.

**Future options:**
- State machine validation after each operation
- Transaction log for rollback capability
- Centralized state mutation through single entry point

### File-Based Spec References Without Version Anchors

**Skill:** systemic-thinking
**Category:** FRAGILITY

**Issue:** The `spec_ref` field in tasks and goal uses file paths (e.g., `specs/retry-logic.md`, optionally with `#section` anchors). The anchors refer to headings within the file, not to versions of the file. Git tracks file history, but `spec_ref` contains no commit SHA, no version identifier, and no content hash. When a task cites `specs/api.md#pagination`, it references whatever content currently exists at that heading.

**Implication:** Spec drift during task execution is undetectable. A PRD produced by a spec-authoring agent and consumed by the Orchestrator can change between when the Orchestrator decomposes it and when the Coder implements the resulting tasks. The blackboard's `spec_changes` log tracks that changes occurred, not which tasks were affected by which changes.

**Current mitigation:** Code Reviewer validates against "current spec version" and logs
`spec_changed` when material changes are detected. ADR-0133 adds prospective, strict pre-dispatch
blob-freshness and exact-anchor checks for new reference-first artifacts without changing scalar
state fields. This is a partial mitigation only: marker-free legacy `spec_ref` values remain
unversioned, and semantic changes outside a declared read set still depend on reviewer judgment.

**Future options:**
- Include commit SHA or content hash in `spec_ref`
- Track `spec_version` at task creation and warn on divergence
- Generate spec snapshots when tasks are created

### State Validation Composition Gap

**Skill:** software-architecture-review
**Category:** FRAGILITY
**Status:** Low-visibility concern

**Issue:** `statevalidate` has 166 top-level tests across task, agent, dependency, role, sprint, pipeline, spec-reference, and artifact-reference validation. Pass 20's separate full `-coverpkg` run measured the package at 89.6%, confirming that the inner validators are exercised. The remaining observable gap is narrower: the package has no focused tests named for `ValidateStateFile` or `ValidateAnomalies`, so the public composition behavior is less visible than the validation units it coordinates. *(2026-10-27: `internal/commands/validate_test.go` now has `TestValidateAnomalies_RequiredDetailsByType` and `_RequestedTypeBranchesPassWithValidDetails`, and tests in `ops`, `db` and `integration` call both entry points, which narrows the gap to `ValidateStateFile` composition.)*

**Implication:** A composition-only regression could be harder to localize, but this is not evidence of a broad validation coverage gap and does not warrant blanket coverage work.

**Direction:** Add one focused composition test when the validation entry point next changes, covering representative aggregation behavior. Keep package-wide percentage claims tied to a fresh complete profile rather than the unrelated ignored local `coverage.out`.

### INVARIANTS.md §7 Clean Worktree Not Enforced at Submission

**Skill:** software-architecture-review
**Category:** FRAGILITY
**Related:** [Contract-Driven Safety vs Structural Enforcement Asymptote](#contract-driven-safety-vs-structural-enforcement-asymptote)

**Issue:** INVARIANTS.md §7 states: "Clean sync: before READY_FOR_REVIEW, working tree must be clean (no staged, unstaged, or untracked files)." The submission path (`internal/ops/submission_preconditions.go`, `submission_git_work.go`, `submission_finalize.go`; formerly `submit_review.go`) validates commit SHA match, TDD enforcement, pre-execution checkpoint, rebase onto integration, and re-validates status/assignment under lock — but performs no `git status` or working tree cleanliness check. The invariant is documented but not enforced.

**Implication:** A coder can submit work with uncommitted changes in the worktree. The reviewer sees only the committed code (via `review_commit`), but the coder may have relied on uncommitted files during local testing. If the coder's tests passed partly due to uncommitted state, the reviewer approves code that may fail on integration. This is a concrete instance of the structural enforcement asymptote — the invariant document promises a protection the code doesn't deliver.

**Direction:** Add a clean worktree check (`git status --porcelain` in the worktree) to the submission path before the rebase step in `submission_git_work.go`. This matches the invariant's intent and catches a real failure mode. Alternatively, if clean worktree enforcement is intentionally deferred (e.g., to allow configuration files), narrow the invariant in INVARIANTS.md and the worktree-management spec.

### INVARIANTS.md §6 Provider Diversity Not Enforced at Verdict Time

**Skill:** software-architecture-review
**Category:** FRAGILITY
**Related:** [Contract-Driven Safety vs Structural Enforcement Asymptote](#contract-driven-safety-vs-structural-enforcement-asymptote)

**Issue:** INVARIANTS.md §6 states: "Quorum enforcement: approval count tracked, provider diversity required (≥2 distinct providers for multi-reviewer quorum)" and attributes enforcement to verdict submission. `SubmitVerdict` evaluates quorum count but does not evaluate provider diversity.

Provider diversity is actually enforced at two different points:
1. Reviewer claim filtering in `internal/ops/reviewer_claim_selection.go` (`filterDoerProviderDiversity`, `pickWithApprovalDiversity`) prevents a reviewer with the same provider as the doer from claiming when a diverse provider is available.
2. Merge-readiness evaluation in the runtime (`internal/agent/claiming_merge.go`, through `ops.ApprovalsHaveProviderDiversity`) applies the configured preferred-diversity policy before integration.

Both compare canonical provider keys derived at evaluation time since C2 ([ADR-0229](ADR/0229-policy-time-canonical-provider-keys.md)); that changed which identities count as distinct, not where the rule is enforced. Neither matches the invariant's description of hard enforcement during verdict submission, and no C scope added a verdict-time check: the entry stays open.

**Implication:** If two reviewers from the same provider approve a task, the quorum count is met and the task transitions to APPROVED. The diversity check at merge-readiness uses "preferred" semantics (can be overridden if no diverse reviewers are available). The invariant document implies stronger enforcement than exists. This creates a false confidence surface for security-sensitive review workflows where provider diversity is a compliance requirement.

**Direction:** Either (a) add diversity evaluation to `submit_verdict.go` — when `ProviderDiversity` is configured and quorum > 1, verify `HasProviderDiversity()` before transitioning to APPROVED, or (b) update INVARIANTS.md §6 to accurately describe the current enforcement model: diversity is ensured at claim-time (doer-reviewer) and preferred at merge-time (reviewer-reviewer), not enforced at verdict time.

### Custom Roles Render Empty Prompt Blocks

**Skill:** software-architecture-review
**Category:** FRAGILITY
**Related:** [Mode Selection Trigger Coupled to Prompt Lexeme](#mode-selection-trigger-coupled-to-prompt-lexeme), [Contract-Driven Safety vs Structural Enforcement Asymptote](#contract-driven-safety-vs-structural-enforcement-asymptote)

**Issue:** `internal/agent/supervisor_lifetime.go:93-95` (formerly `supervisor.go:648-650`) documents that the resolver reads role definitions from pipeline YAML, "enabling custom YAML-defined roles without Go code changes". No layer validates the role *name*. Pipeline `validate` (`internal/pipeline/config_validation.go:16`, formerly `config.go:214-221`) checks only that `role.Type` is one of `doer|reviewer|orchestrator`. `Resolver.RoleType` looks the name up in the YAML map itself, so any declared role resolves. `agent/registration.go:18-48` (`validateIdentity`) validates the `{role}-{number}` ID shape and ID/config agreement, but never calls `roles.IsValid`. The closed 13-role registry in `internal/roles` is consulted in exactly one production path (`ops/claim_reviewer_task.go:153`, formerly `:61`), on an already-inferred role. Prompt content, however, is selected by hardcoded `if/else if` chains over role names in `internal/prompts/templates/blocks/review_instructions.tmpl` (521 lines, six roles) and `implementation_phase.tmpl` (404 lines, five roles). Neither chain has an `else` branch.

**Implication:** A YAML-defined role passes config validation, resolves a strategy, registers an agent, and launches successfully — then receives an empty instruction block. Every layer reports success; the agent simply has no role instructions. The declarative-lifecycle capability is real for the state machine and absent for prompt content, and the gap is silent at the boundary where it matters. This is the same failure shape as the mode-selection lexeme coupling: two independently maintained artifacts aligned only by convention, with no structural guard.

**Direction:** Decide whether custom roles are a supported capability. If yes, give both template chains an `else` fallback and validate role coverage where pipeline config is loaded, so an uncovered role fails at config time rather than at prompt render. If no, validate role names against `roles.IsValid` at pipeline load and correct the supervisor comment to describe the actual boundary.

### Raw Git Calls Bypass gitenv Hardening

**Skill:** software-architecture-review
**Category:** FRAGILITY

**Issue:** `internal/gitenv` exists specifically to force `LC_ALL=C` on Git subprocesses and to bound them (`DefaultCommandTimeout`, `DefaultCommandWaitDelay`). Sixteen files route Git through it. `internal/ops/init_project.go` and `cmd/liza/cmd_launch.go` call `exec.Command("git", ...)` directly at five sites. The divergence is visible in a duplicated pair: `commands/init.go:1170` `validateBranchName` uses `gitpkg.Command`, while `ops/init_project.go:300` `validateBranch` performs the same `check-ref-format` check with a raw `exec.Command`.

**Implication:** Git invocations on the unhardened path inherit the operator's locale, so any output parsing is locale-dependent, and they are unbounded — a hung Git process has no timeout. Both sites are in initialization, which runs before any supervisor or watchdog exists to detect the hang. The hardening is real but not structurally enforced, so each new Git call site is a coin flip.

**Direction:** Route all Git invocation through `gitenv`. Consider a pre-commit or lint guard rejecting `exec.Command("git"` outside `internal/gitenv`, which converts a convention into a check.

**Update (2026-10-26):** The initialization half is resolved: C4 (`009d4835a6ab4f0b428a3e97aba13b63297ba9ba`) deleted `internal/ops/init_project.go` and runs the four init helper subprocesses of `internal/commands` through `gitenv` timed runners in the project root. The remaining raw call is `exec.Command("git", "-C", path, "rev-parse", "--show-toplevel")` in `cmd/liza/launch_resolve.go` (formerly `cmd_launch.go`), the `--cwd` path the run keeps out of scope. The entry stays open for it and for the lint guard. *(2026-10-27: 25 non-test files outside `internal/gitenv` now import it, against sixteen when the entry was written.)*

### Provider Support Crosses the Catalog Boundary

**Skill:** software-architecture-review
**Category:** FRAGILITY
**Related:** [Provider Stop-Signal Recovery Has Multiple Owners](#provider-stop-signal-recovery-has-multiple-owners), [Agent Lease Renewal Ignores Configured Lease Duration](#agent-lease-renewal-ignores-configured-lease-duration)

**Issue:** The provider catalog owns detection and launch profiles but not the complete provider-extension contract. `ActivationAssets` exposes provider-named fields; initialization expands Cursor into Claude, Codex, and Cursor-ACP dependencies and maps bash-policy support through provider-specific booleans; Codex audit and availability signatures live separately, since A9 in `internal/providersignal` (`provider_diagnostics.go`, `provider_unavailable.go`; formerly `internal/agent`), not in the catalog.

**Implication:** Adding a catalog entry can make a provider resolvable and launchable without complete setup or operational-diagnostics support. Full onboarding requires coordinated edits across `providers`, `commands/init`, `embedded`, and `agent`, and omissions are discovered only at runtime.

**Direction:** Keep behavioral output parsers in code, but move declarative dependencies and activation assets into catalog-owned data. Maintain one explicit provider-extension checklist; do not introduce a generalized plug-in framework until another implementation proves the need.

**Update (2026-10-27, code quality reassessment):** The duplicated expansion has diverged. `internal/commands/init.go:193` expands `cursor` into `claude`, `codex` and `cursor-acp`, while `internal/commands/setup.go:229` expands it into `claude` and `codex` only. The non-Claude manual-configuration check is likewise repeated at `init_mas_state.go:155` and `setup.go:391`. Whether `setup` should include `cursor-acp` needs a human ruling before the expansion moves into catalog data. Raw provider-ID dispatch also remains outside the catalog in `internal/agent` (`cli_agent_command.go:149`, `session_preflight.go:66`, `tool_result_acp.go:17`), `providers/await.go:16` and `providersignal/quota.go:71`, `quota_reset.go:41,54`.

### Sliced-Integration Capability Detected by Role-Pair Names

**Skill:** code-quality-assessment
**Category:** FRAGILITY
**Assessment:** [2026-10-27 code quality assessment](code_quality_assessment.md#28-declare-the-sliced-integration-capability-instead-of-fingerprinting-names)
**Related:** [Custom Roles Render Empty Prompt Blocks](#custom-roles-render-empty-prompt-blocks)

**Issue:** `internal/pipeline/resolver_sliced.go:31-42` decides whether a workspace supports sliced integration by matching YAML identities. It checks that the role-pairs `slice-integration-pair` and `integration-pair` exist with doer `integration-analyst` and reviewer `integration-reviewer`, that `integration-subpipeline` lists three named steps, and that two transitions have specific names and sources. `preIntegrationPlanningTransitions` (`:62`, `:73`) also excludes and targets role-pairs by literal name (`coding-pair`, `integration-pair`, `slice-integration-pair`). ADR-0045 makes these identities user-configurable YAML data.

**Implication:** A workspace that renames or customizes these role-pairs or transitions degrades to `SlicedIntegrationUpgradeRequired`. The failure is visible, since the guidance asks for a fresh workspace or a manual topology update, so it is not a silent fault. But the domain layer encodes one shipped topology's names, and a custom topology cannot opt in.

**Direction:** Declare the capability in pipeline YAML, or derive it from role types and transition shape, and keep the upgrade-required guidance for workspaces that lack it. This changes the pipeline schema and therefore needs an ADR.

### TDD Gate Hardcodes Target-Project Test Conventions

**Skill:** software-architecture-review
**Category:** FRAGILITY
**Review:** [pass 23, Complexity lens](architecture-review.md#tdd-gate-hardcodes-the-target-projects-test-conventions-pass-23-complexity-lens)
**Related:** GUARDRAILS G1.1

**Issue:** `internal/ops/test_detection.go:62-130` `isTestFile` recognises test files by naming conventions hardcoded for nine languages: Go, Python, JS/TS, shell, Ruby, Java, Kotlin, C# and Rust. `testFileMatcherPatterns` (`:10-31`) is a hand-kept display copy of the same rules. `submissionRun.enforceTDD` (`submission_git_work.go:119-148`) refuses a doer's code submission when no changed file matches. The only bypass is `--tdd-not-required`, which the error text reserves for non-behavioural work. No configuration field reaches the matcher, and languages have been added by fix commits (`66f802f1b` C#, `44035e294` Node modules).

**Implication:** A project whose tests follow another convention, such as PHP `*Test.php`, Swift `*Tests.swift`, Elixir `*_test.exs` or C/C++ under `test/`, has correct code submissions with tests refused. The agent must either misuse the non-behavioural waiver or stall. Liza's stack-agnostic promise stops at its own submission gate.

**Direction:** Keep the current table as the default, and add a project-level pattern list in `Config` that extends or replaces it, set at `init` and editable later. Derive the display patterns from the same table.

### Secret Redaction Strength Depends on Call Site

**Skill:** software-architecture-review
**Category:** FRAGILITY
**Review:** [Adversarial pass](architecture-review.md#secret-redaction-has-three-strengths-chosen-per-call-site-adversarial-pass)

**Issue:** Three policies mask text before it is persisted or shown, and each caller picks one:
- `secretmask.MaskText` (`internal/secretmask/masker.go:23-45`) masks only the values of environment variables whose names match a suffix list and are at least 8 characters long. It is used at 25 `secretmask.New()` sites in 18 files, mostly for text written to state, including integration test output stored as `task.IntegrationFailure` (`ops/merge_failure.go:161`).
- `ops.acceptanceExecutionMaskWith` (`ops/acceptance_execution.go:216-250`) adds `*_URL`/`*_DSN` values, DSN passwords and declared runtime-input secrets with their URL escapes, for acceptance execution and `run-live` only.
- `toolresult.newSanitizer` (`internal/toolresult/redact.go:64-104`) adds JSON-escaped values and pattern rules for bearer/basic values, credential headers, flags and assignments, URL userinfo, private keys and known token shapes.

**Implication:** Masking strength is chosen by whichever helper the author used, not by where the text goes. A failing integration test that prints a credential-bearing `DATABASE_URL` is masked under `run-live` but persisted verbatim into `state.yaml` by merge failure, because `_URL` is not a secret-key suffix and `secretmask` has no URL rule. Nothing checks that state, history, anomaly details or prompt-bound text passed the strongest policy.

**Direction:** Define one redaction policy for persisted and agent-visible text in a leaf package, with `secretmask` as its environment-value primitive rather than an alternative to it. Apply it at the persistence boundaries (task diagnostics, anomaly details, history) so new fields inherit it. Keep the streaming supervisor-log masker value-only only if that is documented as deliberate.

### State Cache Treats mtime as Publication Identity

**Skill:** software-architecture-review
**Category:** FRAGILITY
**Review:** [Adversarial pass](architecture-review.md#state-cache-identity-is-mtime-alone-adversarial-pass)
**Related:** [Cache Coherence Gap in Multi-Process Deployments](#cache-coherence-gap-in-multi-process-deployments) (resolved)

**Issue:** `Blackboard.ReadCached` (`internal/db/blackboard.go:339-374`) reuses its parsed state while `state.yaml`'s modification time is unchanged. Writers publish by atomic rename, so each publication is a new file, but the cache does not compare file identity or size. The TUI already does: `sameStatePublication` (`internal/tui/commands.go:77-80`) uses `os.SameFile`, mtime and size. `ops/review_reservation.go:84-95` re-reads uncached before acting because "mtime caching can lag a write". On the reviewing host (ext4, Linux 6.8), 1,694 of 2,000 back-to-back atomic publications shared an mtime.

**Implication:** A cross-process write in the same timestamp tick as the read that filled the cache stays invisible until the next write. `ReadCached` feeds decisions, not only display: orchestrator wake verification, which can refuse (`agent/orchestrator_verify.go:35`), verdict and resubmission awaits (`ops/await_verdict.go:289`, `await_resubmission.go:331,364`), and reviewer and merge strategy reads. An await can run to its budget on a verdict it missed. How often real state writes share a tick was not measured.

**Direction:** Key the cache on publication identity (`os.SameFile` plus mtime and size), which the existing `os.Stat` result already provides, and then decide whether the local fresh-read workaround stays as defence in depth.

---

## Blind Spots

Unacknowledged forces or gaps the system doesn't model.

### Contract Effectiveness Self-Certification

**Skill:** systemic-thinking
**Category:** BLIND SPOT

**Issue:** The contract's failure mode coverage is self-certified. The failure mode map (`CONTRACT_FAILURE_MODE_MAP.md`) claims 55/55 "Strong" coverage with 0 Partial and 0 Gap. This assessment is produced by the same process that writes the contract — there is no independent validation that clauses actually suppress the failure modes they claim to cover. The map still describes "Contract v3 (882 lines)" and includes line references beyond the current 799-line CORE.md (FM-2.1 cites lines 824-831). The maintenance protocol ("check which failure modes the affected clause covers") is itself a behavioral rule. There is no test suite, simulation, or adversarial probe demonstrating that the 55 claims hold under context pressure, novel model versions, or multi-agent interaction.

**Implication:** The 55/55 coverage claim provides confidence without evidence — the map may be accurate, or it may be a snapshot of aspirational intent that has drifted from reality as the contract evolved.

**Future options:**
- Adversarial testing: deliberately trigger each failure mode and verify the contract suppresses it
- Automated line-number maintenance (extract clause IDs instead of line numbers)
- Periodic red-team exercises using the failure mode map as a checklist

### Initialization Completion Unverifiable

**Skill:** systemic-thinking
**Category:** BLIND SPOT

**Issue:** The contract requires a complex initialization sequence: mode detection → read mode contract → read project files → build 6 mental models → role-specific initialization. Completion of this sequence is entirely self-reported. There is no structural verification that an agent actually read what it was supposed to read, built the models it was supposed to build, or internalized the constraints. In multi-agent mode, the supervisor verifies agent registration (identity, lease) but not contract compliance. An agent that skips initialization or partially completes it enters the same state machine as a fully initialized agent. The "compaction checkpoint" and "working set" mechanisms handle mid-session degradation but assume initialization was complete — if it wasn't, the agent starts in a degraded state without any detection signal.

**Implication:** Contract compliance depends on a bootstrap sequence that cannot be verified from outside the agent — a model that partially follows initialization instructions produces no observable difference from one that follows them completely, until a violation occurs.

**Future options:**
- Initialization checklist emitted as structured output (supervisor verifies before accepting agent as ready)
- Canary questions: supervisor tests agent's knowledge of key contract clauses before allowing work
- Reduce initialization surface by embedding more rules in supervisor-enforced structural mechanisms

### Circuit Breaker Depends on Participant Reporting

**Skill:** systemic-thinking
**Category:** BLIND SPOT

**Issue:** The architecture describes the circuit breaker as a systemic observer with access to anomalies, logs, sprint metrics, and selected durable task state. Most task-semantic inputs remain behavioral logging duties assigned to Coders and Code Reviewers; independently derived provider degradation, planning-review churn and blocked-replacement chains cover only three known cases. Detection therefore still assumes affected agents report and consistently classify other equivalent failures.

**Implication:** Correlated failures that suppress, misclassify, or normalize anomaly reporting are invisible to the mechanism intended to detect systemic failure.

**Current mitigation:** Multiple role classes can report anomalies, anomaly payloads are validated, and operational monitoring observes several direct health signals. `planning_review_churn` is a partial independent mitigation: analysis also reads planning task review evidence, triggers at four or more durable planning rejection cycles, and classifies the signal as `PLANNING_CONVERGENCE_DEGRADED`; `MERGED` tasks remain eligible. `checkBlockedReplacementChain` (`internal/analysis/patterns.go:223`, ADR-0171) derives `RECOVERY_CONVERGENCE_DEGRADED` from task state in the same way. The broader participant-reporting blind spot remains open because other direct signals are not combined with the circuit-breaker pattern model.

**Future options:**
- Derive additional corroborating signals from task history, retries, verdict cycles, and sprint metrics
- Detect expected-but-missing anomaly reports after observable failure events
- Treat degraded or absent reporting as a circuit-breaker input

### No Source Type for Pre-Implementation Spec Findings

**Skill:** systemic-thinking
**Category:** BLIND SPOT

**Issue:** The `Discovery` model has no typed `Source` field. YAML keys such as `source` are absorbed by its inline `Extra` map, while the blackboard schema documents only `null` and `systemic-thinking`. The deployed spec-authoring roles can therefore log pre-implementation findings, but there is no canonical source value for them and no validation of the taxonomy.

**Implication:** Specification-quality issues can be recorded only through an undocumented ad hoc key/value convention. Consumers cannot reliably distinguish implementation discovery, architectural analysis, and spec-production findings.

**Current mitigation:** `by` and `during` identify the reporting agent and task, and `Extra` preserves ad hoc source metadata.

**Future options:**
- Add `spec-authoring` or `prd-validation` as valid `source` values
- Add `urgency: blocks_spec` to distinguish spec-blockers from implementation-blockers
- Track spec-production work separately from implementation tasks

### Prompt-Build-to-Execution State Drift

**Skill:** systemic-thinking
**Category:** BLIND SPOT

**Issue:** The supervisor (`supervisorLifetime.buildTurnPrompt`, `internal/agent/supervisor_turn.go:252`) builds and saves the prompt from its pre-execution state snapshot before starting the agent subprocess. The subprocess may then read a newer state. There is no version marker tying the saved prompt to the state snapshot from which it was constructed.

**Implication:** When debugging failures, the saved prompt may not represent the actual state the agent operated on. Agents can read live state through CLI JSON commands and the blackboard during execution, so the prompt is initial context rather than runtime truth and the behavioral impact remains low.

**Current mitigation:** Agents use current CLI/blackboard reads for state-dependent decisions. Prompts are timestamped and saved for debugging.

**Future options:**
- Include state version/checksum in prompt header for comparison
- Snapshot state.yaml at prompt build time alongside the prompt
- Add prompt-state consistency verification to post-execution diagnostics

### Index Discovery Failures Are Unobservable

**Skill:** software-architecture-review
**Category:** BLIND SPOT

**Issue:** `availablePromptScipIndexRefs`, `availablePromptStacklitIndexRefs`, and `availablePromptFunctionalClusterIndexRefs` (`internal/agent/prompt_intelligence.go:96, :110, :123`, formerly `prompt.go:252, :265, :278`) each discard the discovery error and return `nil`. The callers at `prompt.go:149-151` and `prompt_task_context.go:93-95` (formerly `prompt.go:143-145` and `:355-357`) cannot distinguish "no indexes configured" from "index discovery failed".

**Implication:** Agents receive prompts silently missing their SCIP, Stacklit, or functional-cluster index references and proceed as if the repository were unindexed. Exploration quality degrades — agents fall back to broad grep over targeted symbol lookup — with no error, no log line, and no operator signal. Because the degradation is invisible, it is indistinguishable from a repository that was simply never indexed, so it will not be investigated.

**Direction:** Log at warning level and keep the `nil` return. The graceful degradation is correct; only its invisibility is the defect.

### Destructive-DB Break-Glass Issued and Consumed by the Same Actor Class

**Skill:** systemic-thinking
**Category:** BLIND SPOT
**Related:** [Self-Reported Validation](#self-reported-validation), [Contract-Driven Safety vs Structural Enforcement Asymptote](#contract-driven-safety-vs-structural-enforcement-asymptote)

**Issue:** ADR-0072 made `validation[]` a canonical task field executed by both doer and reviewer — which is how the "Self-Reported Validation" issue was closed. ADR-0084 then layered a break-glass on top: `destructive_db: true` unlocks commands that would otherwise be rejected, provided every one is prefixed `LIZA_ALLOW_DESTRUCTIVE_DB=1 `. The ADR is explicit that "the marker is a human/operator safety contract, not proof that the selected DB target is disposable." But no human sits on that contract in normal operation. `internal/ops/add_tasks.go:38,205` (reached via the orchestrator's `liza add-task`) and `internal/payloadschema/set_task_output.go:122` (reached via the planning doer's `liza set-task-output`) both accept `destructive_db` and the accompanying commands from an agent. The same actor class that authors the destructive command also sets the flag that authorizes it, and a downstream doer or reviewer executes it inside a worktree that ADR-0082 may have provisioned with real credential-bearing env files copied from the project root. Three independently reasonable ADRs compose into a path where an agent writes, authorizes, and has another agent execute a destructive database command against whatever the environment actually points at.

**Implication:** The safety property ADR-0084 claims — human authorization for destructive operations — is not structurally present in the path the system uses by default.

**Current mitigation:** `ValidateValidationSafety` enforces the prefix on every command when the marker is set, so the marker cannot be set without the commands visibly declaring themselves destructive. Worktree env-file provisioning (ADR-0082) is opt-in. Both make the situation legible in the blackboard; neither introduces an approver.

**Future options:**
- Require the marker to originate from project configuration or an operator-set flag rather than from task-writing CLI input
- Gate execution of marked commands on an explicit human acknowledgement recorded in the blackboard
- Separate the authoring authority from the authorizing authority so no single role can do both

### No Feedback Signal for Specification Quality

**Skill:** systemic-thinking
**Category:** BLIND SPOT
**Related:** [Spec Completeness vs Reality](#spec-completeness-vs-reality), [No Source Type for Pre-Implementation Spec Findings](#no-source-type-for-pre-implementation-spec-findings)

**Issue:** The system has rich feedback loops for code quality: reviewers reject work, rejection metrics are tracked, iteration limits catch loops, and circuit breakers detect patterns. Spec-writing roles and their reviewers are now deployed, with decomposition checklists at approval time. What is still missing is an outcome signal that connects an approved specification to downstream implementation results. There is no metric, anomaly type, or circuit-breaker pattern for "approved specs that later produce blocked tasks," and no attribution from a coder's spec failure back to the spec reviewer verdict.

**Implication:** With spec-writing pipelines deployed, the spec reviewer's accuracy is a poorly measured and consequential quality dimension — a bad spec can amplify through every downstream role without an outcome signal before coders burn cycles.

**Current mitigation:** The `spec_changed` anomaly type lets Code Reviewer note spec drift, but this tracks change, not quality. Human checkpoint review provides periodic correction.

**Future options:**
- Track spec provenance on tasks: which spec version was approved, which role approved it, and whether downstream tasks succeeded or blocked
- Add `spec_quality_gap` anomaly type for Coders to log "approved spec was insufficient for implementation"
- Compute spec reviewer accuracy metric: ratio of downstream task success to spec approvals
- Circuit breaker pattern for repeated spec-caused blocks across tasks from the same approved spec

### No Reverse Data Channel in Inter-Pair Transitions

**Skill:** systemic-thinking
**Category:** BLIND SPOT
**Related:** [No Feedback Signal for Specification Quality](#no-feedback-signal-for-specification-quality), [Cross-Pair Knowledge Required by Single-Pair Reviewers](#cross-pair-knowledge-required-by-single-pair-reviewers)

**Issue:** The deployed `output[]` mechanism is the structured forward path between role pairs: a doer writes decomposition entries, a reviewer validates them, and transitions create child tasks. When a downstream pair discovers that scope, completion criteria, validation, or dependencies were wrong, the available path is BLOCKED → orchestrator rescope. Discoveries and anomalies are visible to the orchestrator but are not routed back to the upstream pair or attached as outcome feedback to the originating output entry.

**Implication:** Decomposition quality is a learned skill that cannot improve within the system because the feedback loop is severed at the pair boundary — the entity that could learn (the upstream pair) never sees the signal.

**Current mitigation:** [ADR-0256](ADR/0256-downstream-decomposition-concerns.md)
adds a durable report on the inherited parent revision and routes the existing
planning pair's corrections through orchestrator disposition. Human checkpoint
review and retrospectives still cover recurring decomposition quality patterns.

**Future options:**
- Add structured reverse-channel entries on child tasks (e.g., `parent_feedback: {quality: good|poor, reason: ...}`) populated by downstream doer on completion or blocking
- Route `spec_quality_gap` anomalies to the upstream pair's reviewer, not just the orchestrator
- Compute upstream pair accuracy metric: ratio of downstream child task success to upstream `output[]` entries approved

### Retrospective Findings Don't Feed Forward to Next Sprint

**Skill:** systemic-thinking
**Category:** BLIND SPOT
**Related:** [No Feedback Signal for Specification Quality](#no-feedback-signal-for-specification-quality)

**Issue:** Sprint retrospective data — identified patterns, spec gaps, root causes, corrective actions — is archived with the completed sprint to `.liza/archive/sprint-N.yaml`. Agents in sprint N+1 read `state.yaml`, which contains only lightweight `sprint_history[]` summaries (id, number, status, dates, tasks_done). The detailed retrospective that should inform the next sprint's task creation, scope calibration, and risk awareness is structurally inaccessible to agents unless they explicitly read archive files — which no initialization protocol requires. The human is expected to translate retrospective actions into spec updates, but the *patterns* (iteration count distributions, anomaly frequencies, decomposition quality signals) are lost to agent context.

**Implication:** Each sprint starts with the same naive optimism as the first — agents cannot calibrate based on prior sprint experience because the retrospective data exits the agent-readable surface at archival time.

**Current mitigation:** Human translates retrospective actions into spec updates or task adjustments manually. `spec_changes` in state.yaml provides some continuity, but this tracks changes, not the reasoning behind them.

**Future options:**
- Include a `lessons` summary field in `sprint_history[]` entries (top 3 patterns from retrospective, machine-readable)
- Add agent initialization step to read the most recent archived sprint's retrospective
- Carry forward unresolved retrospective actions as structured items in state.yaml rather than archiving them with the sprint

### Sprint Metrics Lossy at Sprint Boundary

**Skill:** software-architecture-review
**Category:** BLIND SPOT
**Related:** [Retrospective Findings Don't Feed Forward to Next Sprint](#retrospective-findings-dont-feed-forward-to-next-sprint), [Metrics Collection Without Query Interface](#metrics-collection-without-query-interface)

**Issue:** `applySprintAdvance` reduces the current 11-field `SprintMetrics` struct to `TasksDone` in `SprintSummary`. The active history loses in-progress/blocked counts, iteration and review-cycle totals, verdict counts and approval rate, submission count, and task-outcome approval rate. These remain available only in the archived sprint YAML.

The orchestrator context renders each `SprintSummary` as status plus tasks done. Planning for sprint N+1 therefore cannot use prior block, iteration, review, or submission metrics without reading the archive files, which no prompt template requires.

This is distinct from "Retrospective Findings Don't Feed Forward" (which covers qualitative retrospective findings) and "Metrics Collection Without Query Interface" (which covers the absence of a unified query layer). This issue is specifically about the quantitative metrics data being structurally discarded at the sprint boundary.

**Implication:** The system collects detailed sprint performance metrics during execution, then discards all but one at the sprint boundary. Scope calibration decisions (how many tasks to plan, iteration cap tuning, risk assessment) lack quantitative foundation from prior sprints.

**Current mitigation:** Full sprint data is archived to disk. Humans can inspect archives manually. The `SprintSummary` struct was intentionally kept lightweight per ADR-0028.

**Traceability (#160, mitigated):** [Usage Attribution](../protocols/usage-attribution.md#relationship-to-open-architecture-issues) stores usage outside the sprint counter file and queries it by time window, so token records survive sprint boundaries. The loss of other sprint metrics remains open.

**Future options:**
- Extend `SprintSummary` with a small set of decision-relevant metrics (e.g., `AvgReviewIterations`, `ReviewApprovalRate`, `TasksBlockedCount`)
- Add a `MetricsSummary` sub-struct to `SprintSummary` carrying the top 4-5 planning-relevant fields
- Have orchestrator templates reference the previous sprint's archive file (deterministic path: `.liza/archive/sprint-N.yaml`)

---

## Trajectory

Long-term concerns about system evolution.

### Blackboard Growth Without Pruning

**Skill:** systemic-thinking
**Category:** TRAJECTORY

**Issue:** Completed sprint structures are archived and summarized in `sprint_history`, but active `state.yaml` retains the flat task collection and append-oriented discoveries, anomalies, history, and audit data. There is no retention trigger for moving old task/log detail out of the active blackboard.

**Implication:** Sprint archival bounds some active sprint data but does not bound the primary state file. Long-lived goals can still increase read, validation, and prompt-context costs.

**Current mitigation:** Full sprint records are archived to `.liza/archive/`, and current state retains lightweight sprint summaries.

Recording a new orchestrator assessment drops the dependency-descendant wake
snapshots from that task's earlier assessments. Wake detection reads only the
latest assessment, so this bounds one append-only payload without a retention
window. Assessment notes remain unbounded; whole terminal record archival,
on by default for new runs (`internal/ops/init_state.go:121`) and
operator-enabled for older ones, now keeps their payload outside physical live
state.

**Traceability (#157, mitigated):** [Blocked-Assessment Idempotency](../protocols/blocked-assessment-idempotency.md#persistence-and-no-change-result) suppresses content-equivalent appends at the source with `NO_CHANGE`. Existing entries are not pruned; general retention remains open.

Issue #153 adds durable quarantined verdict evidence without automatic
eviction. Its explicit archival trigger and preservation requirements are
tracked in [Quarantined verdict retention](../../TECH_DEBT.md#quarantined-verdict-retention).

**Traceability (D69 step 3, mitigated):** terminal tasks' `acceptance_receipt`
values (about 12% of a measured 5 MB run state) now leave live state for
immutable archive objects after each merge or on operator request; see
[Archived Task Fields](blackboard-schema.md#archived-task-fields). Terminal task
history, assessments, checkpoints, lifecycle receipts and output additionally
leave physical live state through whole-record archival
([ADR-0183](ADR/0183-terminal-archive-and-contention-recovery.md)). Database
boundaries restore complete logical records and preserve history counts;
discoveries, anomalies, notes and active records remain in live state.

**Future options:**
- Archive or compact terminal task history and associated audit entries after a retention window
- Prune history older than N days
- Split blackboard by concern (tasks, agents, anomalies)

### Role Addition Accelerates Contract Complexity Pressure

**Skill:** systemic-thinking
**Category:** TRAJECTORY
**Related:** [Contract Complexity vs Context Pressure](#contract-complexity-vs-context-pressure)

**Issue:** The deployed topology now contains 13 roles and 10 role-pairs. Each additional role still requires coordinated changes across pipeline configuration, role documentation, prompts/context sections, allowed operations, task-type workflow registration, and tests. The baseline contract corpus (CORE, MULTI_AGENT_MODE and AGENT_TOOLS) is already 1,289 lines before role-specific inputs, so role growth continues to consume the same context budget needed for task work.

**Implication:** Topology expansion has moved from a future concern to an active maintenance multiplier. The tier architecture handles mid-session degradation, but initialization and cross-artifact consistency costs grow with each role.

**Current mitigation:** Declarative pipeline configuration centralizes much of the topology, and consistency tests cover rendered embedded artifacts.

**Future options:**
- Conditional contract loading (only load role-relevant sections)
- Structural enforcement replacing behavioral rules (more logic in Go, less in contract)
- Measure contract-to-work ratio empirically before adding roles

### Anomaly Detail Validation Incomplete

**Skill:** code-review
**Category:** FRAGILITY

**Issue:** The merged model accepts 23 anomaly types (`Anomaly.IsValidType`). `internal/models/history.go` (`anomalyRequiredDetails`, enforced by `validate` and, since [ADR-0166](ADR/0166-anomaly-records-validated-at-write-boundary.md), on every `Modify`) declares type-specific detail fields for 13 of them; the other 10, including `reviewer_loop` and `review_exhaustion`, receive no type-specific detail validation even where specs or prompts expect structured fields.

**Traceability (#156, mitigated):** [ADR-0140](ADR/0140-reviewer-claim-circuit-breaker.md) adds `reviewer_claim_circuit_open` with its six required fields, bringing the planned output's counts to 20 accepted / 10 validated. The merged tree additionally contains `obligation_content_drifted`, `pending_merge_stalled` and `runtime_input_unavailable`, each with a detail validator (23 / 13 in total). The ten unvalidated types are unchanged; this issue remains open.

**Implication:** Agents can write structurally valid but informationally empty anomalies. Circuit breaker pattern detection and retrospective analysis degrade when detail fields are missing.

**Future options:**
- Add entries for the 10 unvalidated types to `anomalyRequiredDetails` in `internal/models/history.go`
- Generate validation from a single type→fields declaration (eliminate spec/code/template as three separate lists)

### Operation Vocabulary Spans Five Registers

**Skill:** systemic-thinking
**Category:** TRAJECTORY
**Status:** Open

**Issue:** Operation vocabulary spans `IsLifecycleOperation`, the lifecycle metrics matrix, pipeline `allowed-operations`, and the payload-schema registry. `validate-payload` adds a fifth, implicit attribute: the state-free gated/ungated distinction. It is lifecycle-named and counted but deliberately absent from `allowed-operations`; no central register declares that classification.

**Implication:** Future operations must keep the four lists and the implicit gating decision aligned. Drift can appear as unavailable metrics, an RBAC denial, or accidental gating/ungating by omission.

**Traceability:** The master plan's systemic review and [Payload Validation](../protocols/payload-validation.md#fifth-operation-register-traceability) assign this finding to register reconciliation. [ADR-0142](ADR/0142-payload-preflight-validation.md) records preflight's ungated decision; it does not centralize the vocabulary.

**Update (2026-10-27, verification pass):** The predicted drift has occurred. `heal-orphaned-review-base` is registered in `IsLifecycleOperation` (`internal/models/lifecycle.go:204`) but is absent from `lifecycleMetricOperations` (`internal/ops/lifecycle_metrics.go`), so it is lifecycle-named but not counted. `TestLifecycleMetricsRegistersAgree` checks only that the metrics matrix is a subset of the lifecycle register, so it does not catch this direction.

### Spec Corpus Lacks Lifecycle Management

**Skill:** systemic-thinking
**Category:** TRAJECTORY

**Issue:** The spec-first design requires specifications before implementation, blocks work on missing specs, and logs spec changes to the blackboard. The corpus still has no automated lifecycle management. Commit `ffe89080` manually removed 226 intermediate architecture and code-planning artifacts (150 Markdown and 76 JSON files) from `specs/arch-plan/` and `specs/plans/`, reducing immediate corpus pressure. However, the generation paths still create Git-tracked artifacts, and no policy identifies when a completed run's artifacts may be retired. Durable specifications likewise have no status for superseded or archived content and no staleness detection when their referent code changes.

**Implication:** Without a repeatable retention trigger, intermediate artifacts will accumulate again and humans must periodically distinguish disposable run output from durable product specifications. Long-lived projects still incur maintenance and agent-context costs proportional to corpus age.

**Current mitigation:** Manual pruning can remove completed-run artifacts while Git history preserves the audit trail.

**Future options:**
- Retire intermediate planning artifacts automatically or by checklist when a goal closes
- Spec status field (active, superseded, archived) with archival workflow
- Staleness detection: flag specs not referenced by any task in N sprints
- Hierarchical spec organization with summary documents to reduce agent read cost

### Metrics Collection Without Query Interface

**Skill:** systemic-thinking
**Category:** TRAJECTORY

**Issue:** The system can collect file-lock timing and does collect sprint metrics and diagnostic data, but there is no unified query layer or historical store across those sources. Operators can inspect current sprint metrics through CLI status/JSON commands, but questions such as agent performance over time or current lock contention still require archive inspection or custom code.

**Implication:** Operational visibility requires ad hoc tooling or direct state.yaml inspection. The investment in metrics instrumentation doesn't translate to operational insight because the data is fragmented and inaccessible through standard interfaces.

**Current mitigation:** Current metrics are accessible through `liza inspect metrics` and `liza status`.

**Traceability (#160, mitigated):** [Usage Attribution](../protocols/usage-attribution.md#relationship-to-open-architecture-issues) adds `usage report`, one outcome-scoped query surface over provider records. A general query layer over lock timing and sprint archives remains open.

**Update (2026-10-27, verification pass):** File-lock timing is never enabled in production. `Blackboard.EnableMetrics` (`internal/db/blackboard.go:154`) and `FileLock.EnableMetrics` (`internal/filelock/filelock.go:84`) have no non-test caller, so there is no lock-contention data to query.

**Future options:**
- Unified query interface aggregating all metric sources
- Time-series storage for historical metric analysis
- Dashboard generation from collected metrics

### No Query Layer

**Skill:** systemic-thinking
**Category:** TRAJECTORY
**Coupled with:** [Prompts Layer Imports Business Logic](#prompts-layer-imports-business-logic), [Commands Layer Imports Agent Runtime](#commands-layer-imports-agent-runtime)

**Issue:** The system has a clear mutation layer (`ops`) but no cohesive query layer. Read operations are distributed across `models`, `db`, `commands`, `agent`, and `ops`. `models/diagnostics.go` provides a partial query home, yet commands still import agent runtime functions (`internal/commands/status_orchestrator.go`, for orchestrator wake detection). Prompt assembly no longer imports `ops` since A8 closed [Prompts Layer Imports Business Logic](#prompts-layer-imports-business-logic). Each consumer builds its own view of state rather than depending on a stable structured query boundary.

**Implication:** As dashboards, diagnostics, and prompt context evolve, query logic can be duplicated or exposed through package seams whose primary responsibility is mutation or runtime control.

**Future options:**
- Extract query functions to `ops` or a new `queries` package returning structured data (each presentation layer formats independently)
- Promote `models/diagnostics.go` as the canonical query home and migrate state queries from `commands` and `agent`
- Accept `commands` as the shared query+formatting layer and document or rename to reflect its dual role

### Ownership Recovery Bound to Process-Shaped Liveness Evidence

**Skill:** systemic-thinking
**Category:** TRAJECTORY
**Related:** [Restart/Lease Churn Under Load](#restartlease-churn-under-load), [Agent Lease Renewal Ignores Configured Lease Duration](#agent-lease-renewal-ignores-configured-lease-duration)

**Issue:** Recovery still depends on OS process identity at some boundaries. Stale review-claim clearing now preserves a structurally coherent active/passive claim with a current review lease, nonzero heartbeat and unexpired registration lease despite dead/mismatched PID observations; `AgentProcessStatus(...).IsLiveOrUnknown()` remains its fallback without that registration evidence (`internal/ops/clear_stale_review_claims.go`). Registration uses `AgentProcessOwnership(...).Occupied()` and remains lease-first (`internal/ops/agent_registration.go:57,153`, `internal/ops/agent_process_status.go`). Thus process liveness is no longer the universal ownership authority. ADR-0085 already carries the other half of the picture: `ACPXAgent` exposes `SessionID`/`WarmUsage`, and warm sessions survive across process restarts (`acp-vs-cli.md`: local `seen` map plus `acpx sessions show`), so conversational state can outlive the process that hosted it. This is **not an unnoticed gap** — ADR-0085:68 records the exclusion deliberately: `WarmUsage` "is best-effort operational metadata … It must not drive correctness-sensitive task transitions." The blackboard schema models no session identity accordingly. Remaining process-based recovery and cancellation boundaries assume locally spawned providers. *(Review ownership scope updated 2026-09-22; broader backend concern remains open.)*

**Implication:** The exclusion of session state from correctness paths is sound only while providers remain locally-spawned processes; a remote, daemonized, or pooled backend would make PID liveness answer a different question than the one recovery is asking, with no signal that the recorded decision's premise has lapsed.

**Current mitigation:** Registration and coherent review claims preserve ownership with current lease/heartbeat evidence despite raw dead/mismatched PID observations. Review cleanup still rejects missing/expired review leases and inconsistent owner metadata; its raw-process fallback preserves live/unknown owners. The [ADR-0062 amendment](ADR/0062-ghost-agent-claim-prevention-and-ownership-reconciliation.md#2026-09-22-amendment-lease-first-review-ownership) records the accepted crash-recovery delay of up to the default 30-minute lease. Headless reviewer execution checks state ownership at launch and at the heartbeat interval, cancelling on proven loss; local process-group/tree termination and bounded output-pipe waits do not promise to stop detached or remote providers. ADR-0085 keeps session metadata out of correctness paths; that exclusion remains a constraint to revisit for non-process-shaped backends.

**Future options:**
- Record the premise as an explicit constraint on the `LLMAgent` boundary: backends must be process-addressable for liveness, so a non-conforming backend fails at review rather than silently
- Define a provider-supplied liveness predicate on the boundary (ADR-0085), leaving PID probing as the CLI backend's implementation of it
- Revisit ADR-0085:68 if and when a non-process-shaped backend is proposed, rather than treating the exclusion as permanent

---

## Cascades

Failure propagation and compound interaction effects.

### Sub-Pipeline Expansion Multiplies Every Existing Issue

**Skill:** systemic-thinking
**Category:** CASCADE
**Related:** [Contract Complexity vs Context Pressure](#contract-complexity-vs-context-pressure), [Role Addition Accelerates Contract Complexity Pressure](#role-addition-accelerates-contract-complexity-pressure), [Filesystem/Git I/O Contention](#filesystemgit-io-contention), [Restart/Lease Churn Under Load](#restartlease-churn-under-load)

**Issue:** Sub-pipeline expansion is deployed: 13 roles operate across 10 role-pairs, including epic planning, user-story writing, architecture, code planning, coding, and integration. Concerns that scale with topology now compound in production: contract/context pressure, cross-pair decomposition quality, supervisor process count, restart/lease churn, and filesystem/Git load. The open issues are tracked individually, but their interaction under full topology remains largely unmeasured.

**Implication:** Risks that were tolerable in a smaller topology can amplify one another as task fan-out and agent count increase; the aggregate risk profile is not captured by individual issue severity alone.

**Current mitigation:** Declarative role-pair configuration, generic role strategies, progress watchdogs, atomic blackboard writes, and CAS integration merges prevent several earlier scaling failure modes. Individual concerns remain documented here.

**Future options:**
- Model interaction effects between high-priority issues
- Establish performance baselines at the current full topology
- Prioritize structural fixes for concerns that compound before adding more role-pairs

### Fan-Out Amplifies Decomposition Errors Across Pipeline Stages

**Skill:** systemic-thinking
**Category:** CASCADE
**Related:** [Sub-Pipeline Expansion Multiplies Every Existing Issue](#sub-pipeline-expansion-multiplies-every-existing-issue), [Cross-Pair Knowledge Required by Single-Pair Reviewers](#cross-pair-knowledge-required-by-single-pair-reviewers), [No Reverse Data Channel in Inter-Pair Transitions](#no-reverse-data-channel-in-inter-pair-transitions)

**Issue:** Each `per-subtask` transition multiplies the task count. In the full pipeline, 1 goal produces N epics, each epic produces M user stories, each US produces P code plans, each plan produces Q coding tasks. A decomposition error at stage K propagates as a multiplicative factor across all downstream stages. Sprint serialization means each stage runs to completion before the next begins — the first signal that an epic was wrongly framed arrives from the coding sprint, 3 sprint boundaries later, having generated potentially dozens of mis-scoped tasks that each consumed agent time. The human reviews at each sprint boundary, but reviews a *completed* sprint — the error is visible only in retrospect, after the fan-out has occurred. Unlike "Sub-Pipeline Expansion Multiplies Every Existing Issue" (which concerns *system-level* issues scaling with role count), this concerns *domain-level* errors (wrong decomposition) amplifying through the fan-out topology of per-subtask transitions.

**Implication:** The cost of decomposition errors grows multiplicatively with pipeline depth while detection remains constant (single reviewer at each stage), creating a structural risk gradient that steepens as the pipeline lengthens.

**Current mitigation:** Sprint-boundary human review provides a checkpoint between stages. Deployed reviewer templates include decomposition quality gates, and the sub-pipelines spec acknowledges `output[]` quality as harder than artifact review.

**Future options:**
- Early sampling: downstream pair processes one `output[]` entry as a pilot before the full fan-out is committed
- Decomposition cost estimator: flag `output[]` entries that would produce >N downstream tasks for human review before `liza proceed`
- Cross-sprint error attribution: when downstream tasks block, trace back to the upstream `output[]` entry and accumulate error counts per upstream pair
- Reconciliation join per decomposition root: a planner/reviewer task checks that the reviewed children compose (interfaces, lifecycle, coverage) before the handoff checkpoint, with approval bound to an input snapshot and invalidated when a covered child is revised or superseded. Designed as W7 of the retired local goal `20260913-prevent-blocked-tasks-chains`; start only with a reproducible non-composition case, since the join adds latency and can become a near-global barrier

---

## Accepted v1 Limitations

### Kill Switch Granularity

**Skill:** systemic-thinking

**Issue:** System-wide PAUSE/ABORT switches affect all agents. `cancel-task` now provides task-scoped cancellation and releases task/reviewer state, but it does not immediately terminate a currently running provider subprocess.

**Why accept:** Hard process termination requires supervisor/process ownership coordination and risks interrupting cleanup. The residual window is bounded by the running command or supervisor lifecycle.

**Current mitigation:** `liza cancel-task` prevents further task progression and the supervisor observes the cancelled state.

**Future option:** Supervisor-mediated cancellation signal that terminates the active provider process and then performs normal cleanup.

**Update (2026-10-27, verification pass):** Delivered for reviewers only. `startReviewExecutionWatchdog` (`internal/agent/review_execution.go:135-176`) polls review ownership at the heartbeat interval and cancels the provider turn when ownership is lost, so a cancel that releases the review claim stops the reviewer within one interval. Doer and orchestrator turns still run until their command or progress watchdog ends them.

### Orchestrator as Single Semantic Interpreter

**Skill:** systemic-thinking
**Category:** LOAD-BEARING

**Issue:** The Orchestrator carries the cross-system semantic burden: it selects task topology, interprets failure signals, resolves blocked reviews, converts discoveries to tasks, and maintains goal alignment. Architecture, planning, writing, implementation, and review roles perform substantive reasoning within assigned scopes, but no peer role independently validates the Orchestrator's coordination and rescoping decisions.

**Implication:** Orchestrator drift compounds silently across all tasks until human checkpoint reveals accumulated misalignment. Correction costs scale with drift duration.

**Current mitigation:** Human checkpoints provide periodic correction opportunities.

**Future options:**
- Orchestrator self-review before finalizing task decomposition
- Second Orchestrator instance for cross-validation on critical decisions
- Automated coherence checks against vision.md

### Supervisor as Single Correctness Gate

**Skill:** systemic-thinking
**Category:** LOAD-BEARING

**Issue:** System depends on the shared supervisor implementation (`liza agent`) performing correct pre-claim/assignment for every role. Supervisors run per agent, but all instances execute the same control path; a systematic bug in that path can prevent tasks from progressing or allow agents outside protocol.

**Implication:** A shared supervisor bug or configuration error can affect every role simultaneously even though process instances are distributed.

**Current mitigation:** Supervisor is implemented in the `liza` Go binary with type-safe error handling. `liza validate` catches invalid states.

**Future options:**
- Supervisor health check endpoint
- Redundant supervisor with leader election
- Agent self-validation of claim state on startup

### Spec Completeness vs Reality

**Skill:** systemic-thinking
**Category:** TENSION

**Issue:** The vision positions durable specifications as the mechanism for context survival. Deployed architecture, epic-planning, user-story, and code-planning pipelines can elaborate an input document, but the selected entry point still requires enough domain intent to make downstream criteria testable. Missing product decisions eventually produce blocked tasks or spec-gap escalation that only the human can resolve.

**Implication:** The system handles specification production better than v1 did, but throughput still collapses rather than degrades when requirements must be discovered through implementation or an unavailable domain owner.

**Current mitigation:** Multiple specification-producing entry points, input-readiness checks, and BLOCKED resolution through `human_notes`; Orchestrator reads human notes on wake.

**Future options:**
- Spike mode for spec discovery
- Orchestrator-assisted spec drafting from coder discoveries
- Graceful degradation when specs incomplete (proceed with explicit assumptions)

### Code Reviewer Structural Accountability Gap

**Skill:** systemic-thinking
**Category:** TENSION

**Issue:** The Code Reviewer has binding approval/rejection authority but no structural accountability for verdict quality. The contract specifies detection of reviewer dysfunction in two modes: rubber-stamping (>95% approval rate) and abandonment (review exhaustion — two reviewers exit without verdict, `MULTI_AGENT_MODE.md:150-153`). The approval-rate check is computed in code (`CheckSuspiciousRates`, `internal/ops/update_sprint_metrics.go:71-97`) but only returns CLI warnings from `update-sprint-metrics`; nothing persists or acts on them. Review exhaustion remains contract-specified: `AnomalyTypeReviewExhaustion` exists but has no production emitter. The system cannot directly detect incorrect verdicts with plausible reasoning. A reviewer that rejects valid work forces implement-review cycles before Orchestrator evaluation, while a flawed approval may be caught by canonical validation or downstream integration review without being attributed back to the original verdict. Coders can plead a contested finding and, absent consensus, mark the task BLOCKED for Orchestrator rescope (`MULTI_AGENT_MODE.md`, Iteration Protocol), but verdict quality itself remains unmeasured.

**Implication:** Code review quality is the least observable dimension of system health, yet it gates all task completion — the system optimizes for reviewer throughput signals while reviewer accuracy remains unmeasured.

**Current mitigation:** Task-declared canonical validation commands are rendered to reviewers, reviewer contracts require re-execution, and the deployed Integration Analyst/Integration Reviewer pair checks cross-task integration. These controls catch some bad approvals but do not measure reviewer accuracy, and the bounded contest path is not a first-class persisted appeal.

**Future options:**
- Reviewer accuracy metric (compare rejected items against final merged state)
- First-class persisted appeal (objection recorded as state rather than prose, triggering Orchestrator evaluation before 5 cycles)
- Attribute integration-validation failures back to the approving review cycle

### Restart/Lease Churn Under Load

**Skill:** systemic-thinking
**Category:** FEEDBACK

**Issue:** Protocol restarts agents on exit 42 and uses leases/heartbeats for coordination. Under load or long-running operations, lease pressure and restart frequency can amplify each other. The restart loop is assumed stabilizing but can become self-sustaining when work exceeds lease windows.

**Implication:** Under stress, system enters churn state—progress stops but resource usage and log noise increase.

**Current mitigation:** Grace periods on lease checks, bounded exit-42 restart tracking with increasing backoff, execution progress watchdogs, and spinning/successful-no-progress detection that blocks the affected task.

**Future options:**
- Adaptive lease duration based on task complexity
- Telemetry for restart/backoff and lease-expiry correlation

### Human Availability as Bottleneck

**Skill:** systemic-thinking
**Category:** ASSUMPTION

**Issue:** Human is circuit breaker, final domain authority, checkpoint reviewer, and resolution authority for deadlocks. Sprint governance states hard checkpoints pause agents indefinitely awaiting human action, and manual transition checkpoints still require human approval before downstream work proceeds. The "solo developers, small teams" deployment context is load-bearing, not merely scope-limiting.

If human attention becomes bottleneck (competing priorities, vacation, scaling), system has no degradation path. All escalation paths terminate at same person with no delegation.

**Implication:** Human availability constrains throughput more than agent capacity, inverting goal of reducing human bandwidth as bottleneck.

**Future options:**
- Timeout with automatic abort after N hours without human response
- Delegation mechanism for escalation routing
- Async human review queue with SLA tracking

### Dual Contract Delivery Paths

**Skill:** systemic-thinking
**Category:** FRAGILITY

**Issue:** Contract content exists as repository masters, binary-embedded setup artifacts, and installed copies under `~/.liza/`. Development symlinks can resolve to repository masters immediately, while installed copies change only after `liza setup --force`; the embedded corpus changes only when the binary is rebuilt. The project pipeline adds a fourth version regime: `.liza/pipeline.yaml` freezes topology at initialization, while `LoadFrozen` injects missing allowed operations and selected compatibility metadata from the current binary without migrating topology or task slugs. The pipeline schema carries no version identifying the runtime semantics with which it is compatible. A workspace can therefore combine historical topology, current operation capabilities, current Go behavior, and independently installed contracts.

**Implication:** Control-plane drift is silent — agents may operate under different behavioral rules and orchestration topology than the operator believes are active, with no explicit compatibility boundary.

**Partial mitigation (P1.4, commits `47e5597`, `bab9a78`):** `TestArtifactConsistency` in `internal/embedded/consistency_test.go` compares the rendered repo master corpus against embedded copies and is wired into `make lint` via `make check-embedded`. Pipeline loading validates the frozen document structurally and backfills selected compatibility fields. These checks do not establish semantic compatibility across pipeline, runtime, and installed contract versions.

**Remaining gaps:**
- Installed copies (`~/.liza/`) can still drift from both repo and embedded versions
- No runtime compatibility check between binary version and installed contract version
- `state.yaml`'s `version: 1` field remains inert
- No version or semantic hash links the frozen pipeline to its originating runtime
- Partial in-memory migration creates a hybrid control plane rather than a declared supported version

**Future options:**
- Content hash in contract files, verified at agent startup
- `liza validate` checks embedded vs installed contract consistency
- Single delivery path (eliminate duplication, choose symlinks or embedding)
- Version the pipeline schema and declare runtime compatibility ranges
- Report or migrate semantic differences between frozen and embedded pipeline configuration

---

## Structural Debt

File sizes in issue titles retain the original assessment values to preserve existing anchors. The 2026-09-06 measurements are: `proceed.go` 1,563 lines, `commands/init.go` 1,418, `supervisor.go` 1,131, `watch.go` 1,407, and `embedded.go` 1,635. Function sizes and rankings below are historical 2026-07-24 measurements, not a fresh function-level assessment.

### Provider Stop-Signal Recovery Has Multiple Owners

**Skill:** software-architecture-review
**Category:** STRUCTURAL DEBT
**Related:** [Commands Layer Imports Agent Runtime](#commands-layer-imports-agent-runtime)

**Issue:** Quota exhaustion and provider-unavailable stop states are implemented as parallel agent-runtime helpers, then interpreted and cleared independently by CLI resume and TUI resume. The two presentation paths duplicate signal detection, cleanup, target-state selection, and user-facing reporting, with corresponding duplicated tests. Policy is therefore spread across `internal/agent`, `internal/commands`, and `internal/tui`. Narrowed 2026-10-01 (D58): which quota signals resume clears is decided once, by `agent.ClearExpiredQuotaSignals` (now `providersignal.ClearExpiredQuotaSignals`); provider-unavailable clearing and the rendering of both stay duplicated. *(2026-10-27: A9 moved the signal primitives to `internal/providersignal` and C3 changed how unavailable signals are matched, by canonical provider key and clearable by enumerated handle ([ADR-0230](ADR/0230-canonical-provider-unavailable-signals.md)). Target-state selection is shared through `ops.Resume`, and both surfaces call the same `providersignal` clearing primitives (`internal/commands/resume.go:46,54`, `internal/tui/commands.go:286,288`); CLI resume and TUI resume still sequence the sweeps, aggregate clearing errors and report on their own, in separate tests (`TestC3ResumeCommandListsAndClearsRecordsByHandle`, `TestC3ResumeSystemCmdClearsEveryRecordByHandle`); the single owning operation is not delivered, so the entry stays open.)* *(2026-11-10, #114: resume no longer clears quota signals; both surfaces call `providersignal.ReportQuotaSignals` and render `RecoveringQuotaSignal.Describe`, so only provider-unavailable clearing and the remaining rendering stay duplicated.)* *(2026-12-26, #185: shared crashes reuse the quota lifecycle and add no stop signal of their own; both surfaces render `HeldQuotaSignal.Describe` for them.)*

**Implication:** Adding a provider stop reason or changing recovery semantics requires coordinated edits across runtime and both interaction surfaces. Each surface can remain locally tested while disagreeing about which signals to clear or which agent state to restore.

**Direction:** Give one operation ownership of stop-signal inspection, recovery-policy evaluation, cleanup, and the resulting state mutation. Return a typed recovery result that CLI and TUI render independently; keep provider-specific signal creation in the agent runtime.

### Worktree Intelligence Refresh Has Multiple Owners

**Skill:** software-architecture-review
**Category:** STRUCTURAL DEBT
**Related:** [Duplicate Initialization Implementations](#duplicate-initialization-implementations)

**Issue:** Worktree creation, task claim, periodic worktree health checking, and review submission each orchestrate SCIP, Stacklit, and functional-clusters refreshes. The sequences differ slightly in ordering, enablement checks, warning text, and failure tolerance. Some paths call tool packages directly while review submission adds local wrapper functions around the same operations.

**Implication:** Repository-intelligence freshness and failure policy depend on which lifecycle path triggered the refresh. Adding a tool or correcting refresh behavior requires finding every orchestration copy, and partial updates can produce lifecycle-specific stale indexes without a single failing boundary.

**Direction:** Introduce one refresh coordinator with explicit inputs for trigger, enabled tools, and failure policy. Keep lifecycle-specific decisions at callers and tool-specific execution in the existing adapters; do not collapse distinct tool semantics into a generic command runner.

### CI Does Not Enforce Cross-Language Quality Gates

**Skill:** code-quality-assessment
**Category:** CROSS-CUTTING
**Assessment:** [2026-07-24 code quality assessment](code_quality_assessment.md#16-enforce-the-multi-language-quality-contract-in-ci)

**Issue:** CI runs `make lint`, `make test`, `make test-e2e`, and `make build`, but `make lint` does not run the full pre-commit policy. CI now runs `uv run --frozen python3 -m pytest skills/liza-logs/scripts`, but still omits staticcheck, goimports verification, duplicate detection, ruff, mypy, and the other Python test suites. The 2026-07-24 assessment counted 5,114 Python production LOC and 2,196 test LOC. The pre-commit configuration also resolves goimports and staticcheck through `@latest`. *(CI scope verified in `.github/workflows/ci.yml`, 2026-09-06.)*

**Implication:** The repository advertises a broader quality contract than merge protection enforces. Python regressions and several Go/static-analysis failures can merge successfully, while local results depend on mutable tool versions.

**Direction:** Add a shared, reproducible CI quality target that installs the locked Python development environment and runs pytest, ruff, and mypy alongside the intended Go and cross-language checks. Pin Go lint-tool versions.

**Update (2026-10-27, code quality reassessment and architecture-review health check):** Progress, still open.

*Now in CI:*
- The full Go suite under `-race` on Linux (`ci-test-go-nosync`).
- A reconciled seven-shard native Windows suite.
- `make lint` with gofmt, three-OS `go vet` and the archguard size, import and mutation checks.

*Still local-only:* staticcheck and goimports (both `@latest`), jscpd (unpinned `npx`), ruff and mypy.

*Remaining gaps:*
- CI Python tests cover only `skills/liza-logs/scripts`; the adversarial-pairing and liza-operator suites do not run.
- `ci.yml:171-174` still claims Linux and macOS cover the Python pre-commit hooks.
- `actions/setup-node` is tag-pinned at `ci.yml:167` while `ci-core.yml` pins by SHA.
- The shipped `internal/embedded/opencode-tools/exec.ts` now has a runtime test (`internal/embedded/opencode_exec_runtime_test.go`), but it skips without Bun, and no workflow installs Bun, so CI never executes or type-checks it.

### Control-Flow Vocabulary Bypasses Domain Ownership

**Skill:** code-quality-assessment
**Category:** CROSS-CUTTING
**Assessment:** [2026-07-24 code quality assessment](code_quality_assessment.md#17-own-control-flow-vocabulary)

**Issue:** Role values (`"doer"`, `"reviewer"`, `"orchestrator"`), transition cardinalities (`"per-subtask"`, `"one-to-one"`, `"many-to-one"`), and phase categories participate in control flow across command, agent, operation, and pipeline packages as raw strings. This occurs despite partial typed ownership in `internal/roles` and `internal/pipeline`.

**Implication:** Cross-package behavior is coupled through spelling rather than compiler-checked vocabulary. Typos and renames can create runtime-only failures, and the valid value set is harder to discover.

**Direction:** Define the vocabulary as typed constants at its owning domain boundary and replace raw comparisons incrementally. Keep user-supplied identities and configuration values dynamic rather than disguising them as constants.

**Update (2026-10-27, run close):** Substantially narrowed, still open. The run typed and named the vocabulary area by area (K7 inventories `consolidation-run/a4-k7-inventory.md` to `a7-k7-inventory.md`, and ADRs 0220 to 0228): transition cardinalities are `models.TransitionCardinality` constants (`internal/models/transition_vocabulary.go`) and `internal/roles` owns role and claim types. A residual remains in `internal/agent`: the role value `"orchestrator"` is still a raw string at five production sites (`checkpoint_summary.go:176` and `:450`, `strategy_orchestrator.go:183` and `:255`, `supervisor_restart.go:321`) although `roles.Orchestrator` exists. The entry is left open for those sites and for the unexported `ops` constants the earlier boundary records name; no behaviour changes.

**Update (2026-10-27, architecture review Adversarial pass):** Circuit-breaker patterns are a further residue, outside the run's K7 inventories ([review](architecture-review.md#circuit-breaker-pattern-vocabulary-is-split-across-producer-consumer-and-spec-adversarial-pass)):
- Pattern names and severities are raw strings in `internal/analysis/patterns.go` (`"retry_cluster"`, `"provider_audit_degradation"` at `:401` and `:435`, `"ARCHITECTURE_FLAW"`), and the persisted fields are `string` (`models/history.go:454-455,490-491`).
- `ops/analyze.go:22-24` re-declares `"provider_audit_degradation"` privately and branches on it (`:116`). Only `models.BlockedReplacementChainPattern` is domain-owned.
- Code and spec disagree. `retry_cluster` fires on three retry loops of which two share an error pattern (`patterns.go:275-296`), while `specs/protocols/circuit-breaker.md:146-149` requires three similar ones. `workaround_pattern` also groups by `what` when `root_cause` is absent (`patterns.go:352-357`), which the spec does not state. `thresholds_test.go` pins neither case. Which side is correct needs a human ruling.

### Python Skill Utilities Lack Quality Parity

**Skill:** code-quality-assessment
**Category:** SUBSYSTEM CONCERN
**Assessment:** [2026-07-24 code quality assessment](code_quality_assessment.md#22-restore-python-utility-test-and-structure-parity)

**Issue:** The 2026-07-24 assessment counted 5,114 Python production LOC and 2,196 test LOC (0.43:1), with `analyze-log.py` at 1,924 LOC, `context-corpus-index.py` at 968 LOC, and two blackboard modules above 600 LOC. The context-engineering and white-box-red-testing Python packages still have no tests. CI now runs the log-analyzer pytest suite, but does not run the other Python suites or the ruff/mypy checks. *(CI scope verified in `.github/workflows/ci.yml`, 2026-09-06.)*

**Implication:** A material production surface has weaker regression protection and substantially larger modules than the repository's Go conventions. CLI and serialized-output changes can break skill workflows without blocking a merge.

**Direction:** Extend CI beyond the log-analyzer suite to enforce the remaining Python tests and tooling. Add behavioral tests for the untested skill packages, then split the largest scripts around parsing, analysis/state operations, and rendering boundaries while preserving their CLI contracts.

### Ops Concern-Family Ownership Is Nominal

**Skill:** software-architecture-review
**Category:** STRUCTURAL DEBT
**Review:** [pass 23, Complexity lens](architecture-review.md#ops-concern-family-ownership-is-nominal-pass-23-complexity-lens)

**Issue:** `internal/ops` is one package of 53,699 production lines in 241 files, 35% of production Go, at `ca8d76a3`. ADR-0222 through ADR-0225 assign it to four concern families (A3 to A6). Each rejects sub-packages because "private concern files give the same separation". Nothing checks that separation, and measurement does not show it:
- 47 of the 241 files are cited by none of the four ADRs, although `overview.md` §Permanent component groups says "the ADRs list every file". The 47 include agent registration, health, deletion and lease; state init and migration; checkpoints; and `helpers.go`.
- Only 52% of 1,795 cross-file call sites to package-level `ops` functions stay within one family; method calls are not counted, so the edge counts are lower bounds.
- The kernel A3 calls into A4, A5 and A6 66 times, and A4 and A5 call each other 44 times in each direction.
- `pipeline_ops.go`, filed under A4 "Sprint coordination", is called from 74 of the other 240 files. It holds `loadResolver`, `BuildPipelineTransitions` and the integration-completion authorization.
- Generic helpers sit in whichever family first needed them: `shortSHA` in `wt_merge.go`, `uniqueSortedStrings` in `integration_progress.go`.

**Implication:** The overview's "Where new code goes" rule cannot be followed for a fifth of the files, and nothing fails when a family calls across. The equivalence the ADRs relied on to reject sub-packages erodes one call at a time, so A3 to A6 cannot be reviewed or owned independently.

**Direction:** Keep the one-package decision; its exported-seam cost argument holds. Either:
- make the claim checkable: a K4-style archguard test over file families inside `ops`, with a rationale-carrying allowlist seeded from current edges, plus an owner for the 47 files, with resolver loading and generic helpers moved to the kernel or a leaf; or
- state in `overview.md` that the `ops` groups are review aids, not boundaries.

---

## Completed Fixes

- **2026-03-11:** [MCP Admin Handler Authorization Gap](#mcp-admin-handler-authorization-gap) and [Unbounded Integration Test Execution](#unbounded-integration-test-execution).
- **2026-04-13:** [MCP Cross-Layer Read Dependency](#mcp-cross-layer-read-dependency).
- **2026-07-25:** [Role Pair Field as Single Point of Configuration Truth](#role-pair-field-as-single-point-of-configuration-truth), [Task Type Registry Only Supports Coding Workflows](#task-type-registry-only-supports-coding-workflows), [Task Type Registry is Partial Abstraction](#task-type-registry-is-partial-abstraction), [Orchestrator Role Dissolution Without Replacement](#orchestrator-role-dissolution-without-replacement), [Supervisor Wait-Claim-Spawn Loop](#supervisor-wait-claim-spawn-loop), [Implicit Orchestrator Provenance Default](#implicit-orchestrator-provenance-default), [Orchestrator State Change Verification is Non-Binding](#orchestrator-state-change-verification-is-non-binding), [`one-to-one` Transition Child Field Generation Unspecified](#one-to-one-transition-child-field-generation-unspecified), [Cache Coherence Gap in Multi-Process Deployments](#cache-coherence-gap-in-multi-process-deployments), [Bootstrap Artifact Path Drift](#bootstrap-artifact-path-drift), [Review Lease Orphaning Without Automatic Reclamation](#review-lease-orphaning-without-automatic-reclamation), [Self-Reported Validation](#self-reported-validation), [Hypothesis Exhaustion Without Root Cause](#hypothesis-exhaustion-without-root-cause), and [Supervisor Contention](#supervisor-contention).
- **2026-08-20:** [Integration Closure Is Not Revalidated](#integration-closure-is-not-revalidated).
- **2026-09-20:** [SetTaskOutput spec_ref Validation Gap](#settaskoutput-spec_ref-validation-gap) — help alignment and regression coverage (`43dacebcfd2e61d37456f5104690999202388c95`).
- **2026-10-25:** [Split embedded.go by Artifact Family (1,530 LOC)](#split-embeddedgo-by-artifact-family-1530-loc) — concern-file split with an unchanged exported API (`20d654f7bdbe151fa3e3674c2f034048e9a01ed1`).
- **2026-10-25:** [Decompose proceed.go (1,500 LOC)](#decompose-proceedgo-1500-loc) — responsibility-cluster split within the S1 limits and an unchanged exported A4 surface (`1faa264af5075eae64863726949b1568a20c8008`, `5ebceec54b284cf1b1e677d963df48f315bae485`).
- **2026-10-26:** [Prompts Layer Imports Business Logic](#prompts-layer-imports-business-logic) — A8 resolves the orchestrator inputs in the agent runtime and moves the shared integration records to `models`, so `internal/prompts` imports no `internal/ops` (`492ddace740ce3745a1167724dadc99c2f14c272`, `fd9598786e45ec8f9b762097d7e01a95c76f4541`, `bf33dc001055b73acfa5b627c42cf5f9fa2a46b5`).
- **2026-10-26:** [Decompose init.go (1,268 LOC)](#decompose-initgo-1268-loc) — MAS and pairing init phases split into concern files within the S1 limits (`e11874725b7221a36733ef863557a7aeef6fe85f`, `2c289761fc7ed8da922b9736bd31119d740ded7e`).
- **2026-10-26:** [Decompose watch.go (1,407 LOC)](#decompose-watchgo-1407-loc) — watch checks, diagnosis, auto-repair policy and alert output split into concern files within the S1 limits (`6e24bb215c5a8ad0b0f7e557a5b709f2d446bc49`).
- **2026-10-26:** [Duplicate Initialization Implementations](#duplicate-initialization-implementations) — C4 deleted `ops.InitProject`; the CLI init path is the only implementation and runs its Git through `gitenv` (`009d4835a6ab4f0b428a3e97aba13b63297ba9ba`).
- **2026-10-27:** [Decompose supervisor.go (1,129 LOC)](#decompose-supervisorgo-1129-loc) — `RunSupervisor` is a 29-line coordinator over lifetime, turn, completed-turn, restart and session concern files; `supervisor.go` 198 lines against 663 at the starting commit (`75eb56dde216a9dc0d3ce4491b9ecf63097cd5f3`, `5289fc4b190539db4849451d6ea11250391d9393`, `831ad892ebb929eaaf3f746ece8b2da13b7a7b51`, `e8fca74ee03c918b77bb1720036ec5d71d00a0d7`).
- **2026-10-27:** [Agent Lease Renewal Ignores Configured Lease Duration](#agent-lease-renewal-ignores-configured-lease-duration) — C1: registration, heartbeat, reviewer claim, re-review reclaim and agent-pool repair resolve one `lease_duration`; the terminal value `"terminal-1"` is an unchanged named constant (`8124f434b053bd497133f97f87982d7ce8bf2abb`).
- **2026-10-27:** [Canonical Provider Identity Lost Before Policy Enforcement](#canonical-provider-identity-lost-before-policy-enforcement) — C2 and C3: review diversity, provider-audit grouping and provider-unavailable stop signals compare canonical provider keys derived at evaluation time; stored provider values are unchanged (`1dd4045af1722607e1c4390d639b8d779afbc892`, `e63a111b1975471d998416b642e0ead262a83fc5`, `f751d845c3d48d4a01d330cfd80c37ba41b30116`).
- **2026-10-27:** [Sprint Completion Signal Diverges from Active Scope](#sprint-completion-signal-diverges-from-active-scope) — found resolved by the verification pass: every task-creation path adds the new task to sprint scope (`875a5dc6a`, `3789104b4`).

---

## Fixed (Traceability)

| Issue | Category | Verified |
|-------|----------|----------|
| [MCP Admin Handler Authorization Gap](#mcp-admin-handler-authorization-gap) | FRAGILITY | 2026-07-25 — superseded by removal of the complete MCP surface (`90c132d5`) |
| [Unbounded Integration Test Execution](#unbounded-integration-test-execution) | STRESS POINT | 2026-03-11 — `exec.CommandContext` with `DefaultIntegrationTestTimeout` (10m) + process group kill |
| [MCP Cross-Layer Read Dependency](#mcp-cross-layer-read-dependency) | TENSION | 2026-04-13 — MCP server removed (`90c132d5`, ADR-0057); single consumer (CLI) eliminates cross-layer concern |
| [Role Pair Field as Single Point of Configuration Truth](#role-pair-field-as-single-point-of-configuration-truth) | LOAD-BEARING | 2026-07-25 — pipeline load and task creation validate role-pair references (`581d377f`, `a944248b`) |
| [Task Type Registry Only Supports Coding Workflows](#task-type-registry-only-supports-coding-workflows) | TENSION | 2026-07-25 — six task workflows cover all deployed doer/reviewer pairs (`eb2d271c`, `6de0aba7`) |
| [Task Type Registry is Partial Abstraction](#task-type-registry-is-partial-abstraction) | TRAJECTORY | 2026-07-25 — claimability derives roles and lifecycle states from pipeline role-pairs (`581d377f`) |
| [Orchestrator Role Dissolution Without Replacement](#orchestrator-role-dissolution-without-replacement) | TENSION | 2026-07-25 — roles and pipeline define a unique system-level orchestrator (`540026e8`) |
| [Supervisor Wait-Claim-Spawn Loop](#supervisor-wait-claim-spawn-loop) | FEEDBACK | 2026-07-25 — watchdog and no-progress/spinning guards block non-advancing work (`2bb71dad`, `491d2079`) |
| [Implicit Orchestrator Provenance Default](#implicit-orchestrator-provenance-default) | ASSUMPTION | 2026-07-25 — task creation requires a resolved registered identity (`40f407c2`) |
| [Orchestrator State Change Verification is Non-Binding](#orchestrator-state-change-verification-is-non-binding) | ASSUMPTION | 2026-07-25 — orchestrator spinning detection stops repeated no-progress wakes (`491d2079`) |
| [`one-to-one` Transition Child Field Generation Unspecified](#one-to-one-transition-child-field-generation-unspecified) | ASSUMPTION | 2026-07-25 — `buildOneToOneChild` implements deterministic child construction (`16385d96`) |
| [Cache Coherence Gap in Multi-Process Deployments](#cache-coherence-gap-in-multi-process-deployments) | STRESS POINT | 2026-07-25 — every cached read stats the shared state path before reuse |
| [Bootstrap Artifact Path Drift](#bootstrap-artifact-path-drift) | FRAGILITY | 2026-07-25 — `docs/USAGE.md` exists and active references use the canonical Vision path (`2533585f`) |
| [Review Lease Orphaning Without Automatic Reclamation](#review-lease-orphaning-without-automatic-reclamation) | FRAGILITY | 2026-07-25 — reviewer startup and wait paths reclaim expired claims (`cb6f12d9`, `ebc3f5bd`) |
| [Self-Reported Validation](#self-reported-validation) | ACCEPTED v1 | 2026-07-25 — reviewers must execute task-declared canonical validation (`1e88541f`, `03e2d19f`) |
| [Hypothesis Exhaustion Without Root Cause](#hypothesis-exhaustion-without-root-cause) | FEEDBACK | 2026-07-25 — rescoping requires root cause in role contract and audit log (`99216a33`) |
| [Supervisor Contention](#supervisor-contention) | STRESS POINT | 2026-07-25 — supervisors are per-agent; blackboard writes lock and integration updates use CAS |
| [Integration Closure Is Not Revalidated](#integration-closure-is-not-revalidated) | FEEDBACK | 2026-08-20 — ADR-0113; `TestSlicedIntegrationLifecycle` and `TestSlicedIntegrationFinalizationRace`; merge commit `84159a1eb0593e2e4eb5288e9ed6c65ae4776a4d` |
| [SetTaskOutput spec_ref Validation Gap](#settaskoutput-spec_ref-validation-gap) | FRAGILITY | 2026-09-20 — CLI help requires `spec_ref`; `TestMutationCommandWiring` pins required and optional fields (`43dacebcfd2e61d37456f5104690999202388c95`) |
| [Split embedded.go by Artifact Family (1,530 LOC)](#split-embeddedgo-by-artifact-family-1530-loc) | STRUCTURAL DEBT | 2026-10-25 — `embedded.go` split into artifact-family files with the 38 exported declarations unchanged (`20d654f7bdbe151fa3e3674c2f034048e9a01ed1`); A2 boundary record `specs/architecture/consolidation-run/boundary-a2.md` |
| [Decompose proceed.go (1,500 LOC)](#decompose-proceedgo-1500-loc) | STRUCTURAL DEBT | 2026-10-25 — `proceed.go` split into transition entry plus child, cohort, inherited-dependency, pass and recovery concern files, 638 lines against 2,052 at the starting commit, longest function 53 lines (`1faa264af5075eae64863726949b1568a20c8008`, `5ebceec54b284cf1b1e677d963df48f315bae485`); A4 boundary record `specs/architecture/consolidation-run/boundary-a4.md` |
| [Prompts Layer Imports Business Logic](#prompts-layer-imports-business-logic) | TENSION | 2026-10-26 — `git grep -n 'internal/ops' -- internal/prompts ':!*_test.go'` prints nothing and `go list -deps ./internal/prompts` names no `internal/ops`; the A8 allowlist, ratchet and S2 are empty (`TestAreaA8DataIsEmpty`) (`492ddace740ce3745a1167724dadc99c2f14c272`, `fd9598786e45ec8f9b762097d7e01a95c76f4541`, `bf33dc001055b73acfa5b627c42cf5f9fa2a46b5`); A8 boundary record `specs/architecture/consolidation-run/boundary-a8.md` |
| [Decompose init.go (1,268 LOC)](#decompose-initgo-1268-loc) | STRUCTURAL DEBT | 2026-10-26 — `init.go` 516 lines against 1,684 at the starting commit, `InitCommandWithConfig` 60 lines against 471, init and setup concerns in ten files with the longest function 70 lines (`e11874725b7221a36733ef863557a7aeef6fe85f`, `2c289761fc7ed8da922b9736bd31119d740ded7e`); A7 boundary record `specs/architecture/consolidation-run/boundary-a7.md` |
| [Duplicate Initialization Implementations](#duplicate-initialization-implementations) | STRUCTURAL DEBT | 2026-10-26 — `internal/ops/init_project.go` and its tests deleted, no `InitProject` or `InitProjectParams` reference left in `cmd` or `internal` outside the immutable start snapshot; init Git runs through `gitenv` timed runners in the project root (`009d4835a6ab4f0b428a3e97aba13b63297ba9ba`); A7 boundary record `specs/architecture/consolidation-run/boundary-a7.md` |
| [Decompose watch.go (1,407 LOC)](#decompose-watchgo-1407-loc) | STRUCTURAL DEBT | 2026-10-26 — `watch.go` 151 lines against 2,084 at the starting commit, `RunAutoRepairAgentPool` 35 lines against 133, watch concerns in eleven files with the longest function 76 lines (`6e24bb215c5a8ad0b0f7e557a5b709f2d446bc49`); A7 boundary record `specs/architecture/consolidation-run/boundary-a7.md` |
| [Sprint Completion Signal Diverges from Active Scope](#sprint-completion-signal-diverges-from-active-scope) | TENSION | 2026-10-27 — replan, add-task, replace-task, plan amendment, integration analysis and transition children all add the new task to `sprint.scope.planned[]`; `TestReplan_HappyPath` and `TestReplaceTaskSchemaParity` pin it (`875a5dc6a`, `3789104b4`) |
| [Decompose supervisor.go (1,129 LOC)](#decompose-supervisorgo-1129-loc) | STRUCTURAL DEBT | 2026-10-27 — `supervisor.go` 198 lines against 663 at the starting commit, `RunSupervisor` 29 lines against 521, the 12 A9 function offenders and `systemctl.go` (861 lines, now 57) under the S1 limits with the A9 ratchet and S2 empty (`TestAreaA9RatchetIsEmpty`) (`75eb56dde216a9dc0d3ce4491b9ecf63097cd5f3`, `5289fc4b190539db4849451d6ea11250391d9393`, `831ad892ebb929eaaf3f746ece8b2da13b7a7b51`, `e8fca74ee03c918b77bb1720036ec5d71d00a0d7`, `f915f01ab49bf61921b82c78def9ee3792e485d2`); A9 boundary record `specs/architecture/consolidation-run/a9-boundary.md` |
| [Agent Lease Renewal Ignores Configured Lease Duration](#agent-lease-renewal-ignores-configured-lease-duration) | FRAGILITY | 2026-10-27 — the five lease sites resolve `ops.LeaseDurationSeconds` (`TestC1RegistrationHonoursConfiguredLease`, `TestC1HeartbeatHonoursConfiguredLease*`, `TestC1ReviewerClaimHonoursConfiguredLease`, `TestC1Reclaim*`, `TestC1ReviewerStartPlannerRowsHonourConfiguredLease`); the terminal value stays `"terminal-1"` by C1 (`8124f434b053bd497133f97f87982d7ce8bf2abb`); A9 boundary record `specs/architecture/consolidation-run/a9-boundary.md` |
| [Canonical Provider Identity Lost Before Policy Enforcement](#canonical-provider-identity-lost-before-policy-enforcement) | FRAGILITY | 2026-10-27 — `agentlaunch.ProviderKeys` is consumed by reviewer-claim diversity, the merge gate, provider-audit grouping and provider-unavailable signal matching (`TestC2*`, `TestC3*`); stored `agents[].provider` unchanged (`1dd4045af1722607e1c4390d639b8d779afbc892`, `e63a111b1975471d998416b642e0ead262a83fc5`, `f751d845c3d48d4a01d330cfd80c37ba41b30116`, `cbce741a8771a2021e19d34fbfa1d469a320b0a3`, `ecf80111a4742dc39ff25a3b6108e72a793afe8d`, `225ed0af8c7734e67e83baadebc16817afed8e02`); A9 boundary record `specs/architecture/consolidation-run/a9-boundary.md` |

---

## Fix Details

### Decompose supervisor.go (1,129 LOC)

**Resolution:** `75eb56dde216a9dc0d3ce4491b9ecf63097cd5f3` (`refactor(agent): separate the supervisor lifetime, turn preparation and completed-turn policy`), `5289fc4b190539db4849451d6ea11250391d9393` (`executeAgent` into session preparation, gated start and result classification), `831ad892ebb929eaaf3f746ece8b2da13b7a7b51` (pause gates, usage sink and verification out of `systemctl.go`) and `e8fca74ee03c918b77bb1720036ec5d71d00a0d7` (restart tracking separated from its fenced persistence) replaced the central loop with a 29-line `RunSupervisor` coordinator over `supervisor_lifetime.go`, `supervisor_turn.go`, `supervisor_completed_turn.go`, `supervisor_restart.go`, `supervisor_runtime_failure.go` (runtime-failure tracking) and `session_execution.go`; the `CLIAgent` execution boundary is unchanged. Lease behaviour is resolved once per lifetime (see [Agent Lease Renewal Ignores Configured Lease Duration](#agent-lease-renewal-ignores-configured-lease-duration)). ADR 0228 (`f915f01ab49bf61921b82c78def9ee3792e485d2`) records the layout.

**Evidence:** Measured with `go/parser` at integration `7a44042ba68f09011d6bc92a77ea716c105f029a`: `supervisor.go` 198 lines (663 at the starting commit; the title keeps the original assessment value), `RunSupervisor` 29 lines (521 at the A9 start), `executeAgent` 15 (207), `verifyOrchestratorWakeChanges` 40 (124), `systemctl.go` 57 lines (861); no A9 file is over 800 lines and no A9 function over 100 lines; the A9 ratchet and S2 are empty (`TestAreaA9RatchetIsEmpty`). The deprecated `NewDefaultCLIExecutor` constructor in `cli_agent.go` is the pre-existing alias the entry mentions; the run neither added nor removed it. See [A9 boundary record](consolidation-run/a9-boundary.md#g6--architectural-issues-resolved-by-a9-and-c6-c1-c2-c3).

**Related:** The reviewer-claim circuit breaker traceability (#156) is unchanged. [Provider Stop-Signal Recovery Has Multiple Owners](#provider-stop-signal-recovery-has-multiple-owners) and [Control-Flow Vocabulary Bypasses Domain Ownership](#control-flow-vocabulary-bypasses-domain-ownership) stay open.

### Agent Lease Renewal Ignores Configured Lease Duration

**Resolution:** `8124f434b053bd497133f97f87982d7ce8bf2abb` (`feat(ops): honour configured lease_duration at the five agent and review lease sites`, C1) resolves `lease_duration` once through `ops.LeaseDurationSeconds(models.Config)` (the default 1800 s when unset) at agent registration and heartbeat (`internal/agent/supervisor_lifetime.go`, the heartbeat taking the value registration used), the reviewer claim (`internal/agent/strategy_reviewer.go`), the re-review reclaim (`internal/ops/review_reclaim.go`) and agent-pool repair (`internal/commands/repair_agent_pool_start.go`). The duplicated literal `1800` and the `30 * time.Minute` reclaim constant are gone from those sites; `NewHeartbeat` keeps its default only for standalone construction.

**Evidence:** `TestC1RegistrationHonoursConfiguredLease`, `TestC1HeartbeatHonoursConfiguredLeaseForAgentAndOwnedTask`, `TestC1HeartbeatHonoursConfiguredLeaseForActiveReview`, `TestC1ReviewerClaimHonoursConfiguredLease`, `TestC1ReclaimEarlyResubmissionHonoursConfiguredLease`, `TestC1ReclaimReservationHeldHonoursConfiguredLease` and `TestC1ReviewerStartPlannerRowsHonourConfiguredLease` pass at integration `7a44042ba68f09011d6bc92a77ea716c105f029a`, with a 600 s `lease_duration` giving 600 s leases and the default keeping 1800 s; the mutation table is in `specs/architecture/consolidation-run/c1-lease-duration-evidence.md`.

**Not resolved, by design:** the entry's Direction also suggested deriving the terminal identity from the launch context. C1's acceptance criterion keeps the stored terminal value `"terminal-1"`, now the named constant `terminalPlaceholder`, and `TestC1TerminalPlaceholderKeepsStoredValue` pins it. The closure covers the lease defect the entry's Issue and Implication describe; the terminal identity is unchanged and is not claimed fixed. See [A9 boundary record](consolidation-run/a9-boundary.md#g6--architectural-issues-resolved-by-a9-and-c6-c1-c2-c3).

**Related:** [Restart/Lease Churn Under Load](#restartlease-churn-under-load) stays open.

### Canonical Provider Identity Lost Before Policy Enforcement

**Resolution:** The Direction's single canonical identity is derived at policy-evaluation time rather than carried through `SupervisorConfig` (C2, goal `changes`). `1dd4045af1722607e1c4390d639b8d779afbc892` (`feat(ops): compare canonical provider keys for review diversity and provider-audit grouping`) and `e63a111b1975471d998416b642e0ead262a83fc5` (`fix(analysis): honour an empty canonical provider key in provider-audit grouping`) make reviewer-claim diversity, the merge gate and provider-audit anomaly grouping compare `agentlaunch.ProviderKeys` keys (catalog `provider_key`, overridden by `agent_tools`, falling back to the tool name). `f751d845c3d48d4a01d330cfd80c37ba41b30116` (`feat(providersignal): match provider-unavailable signals by canonical provider keys`), with the follow-ups `cbce741a8771a2021e19d34fbfa1d469a320b0a3`, `ecf80111a4742dc39ff25a3b6108e72a793afe8d`, `225ed0af8c7734e67e83baadebc16817afed8e02`, records the originating tool in provider-unavailable signals and matches them by the same keys at the supervisor, spawn gate and orchestrator wake. The stored `agents[].provider` keeps the tool name and launch lookups keep using it; quota-signal behaviour is unchanged.

**Evidence:** `TestC2*` and `TestC3*` pass at integration `7a44042ba68f09011d6bc92a77ea716c105f029a`: `codex` and `codex-acp` approvals do not satisfy diversity, custom tools sharing a `provider_key` do not, and a provider-unavailable signal raised for `codex` stops a `codex-acp` supervisor and conversely. `git grep -n HasProviderDiversity -- '*.go' ':!*_test.go'` finds only the raw `models.Task` utility and a comment. Evidence records: `specs/architecture/consolidation-run/c2-provider-keys-evidence.md`, `specs/architecture/consolidation-run/c3-unavailable-signals-evidence.md`, ADR 0229 and ADR 0230.

**Related:** [INVARIANTS.md §6 Provider Diversity Not Enforced at Verdict Time](#invariantsmd-6-provider-diversity-not-enforced-at-verdict-time) stays open: C2 changes which provider keys the existing checks compare, not whether a verdict is refused for missing diversity. [Provider Stop-Signal Recovery Has Multiple Owners](#provider-stop-signal-recovery-has-multiple-owners) and [Provider Support Crosses the Catalog Boundary](#provider-support-crosses-the-catalog-boundary) stay open. See [A9 boundary record](consolidation-run/a9-boundary.md#g6--architectural-issues-resolved-by-a9-and-c6-c1-c2-c3).

### Prompts Layer Imports Business Logic

**Resolution:** The caller-resolution option of the entry's Future options was chosen. `492ddace740ce3745a1167724dadc99c2f14c272` (`refactor(models): move the integration progress records and PlanHandoffClass out of ops`) moved the integration-progress records and `PlanHandoffClass` to `internal/models`; `fd9598786e45ec8f9b762097d7e01a95c76f4541` (`refactor(prompts): render the orchestrator from runtime-resolved inputs`) made `internal/agent` resolve the dashboard inputs (`internal/agent/orchestrator_dashboard.go`) and pass them to `internal/prompts` as the `OrchestratorDashboardInput` record, replaced the `ops`-calling template function with resolved matcher text, and removed the last `internal/ops` imports and the A8 allowlist entry; `bf33dc001055b73acfa5b627c42cf5f9fa2a46b5` (`refactor(agent): separate task and reference assembly by concern and empty the A8 guard data`) emptied the A8 guard data. The queries named in the entry (`LoadDetectionContext`, `ManyToOneTransitionInfo`, `IsPlanningPair`, `IsTransitionCycleBlocked`, `CountReadyManyToOneCohorts`, `IsPlanningCompleteEligible`) stay in `ops` and are called from `internal/agent` (`IsPlanningCompleteEligible` through its `ops.PlanHandoffDomain` form, `collectMergedPlanningTasks`); no query package was extracted.

**Evidence:** At integration `73d9f9ac82491471c45b99b835d57921d89903f5`, `git grep -n 'internal/ops' -- internal/prompts ':!*_test.go'` prints nothing and `go list -deps ./internal/prompts` lists no `internal/ops`; `TestAreaA8DataIsEmpty` and the import-direction guard pass with an empty A8 allowlist. The A8 prompt oracle goldens reproduce unchanged and `TestRoleBudget` passes. See [A8 boundary record](consolidation-run/boundary-a8.md#g6--architectural-issues-resolved-by-a8).

**Related:** [No Query Layer](#no-query-layer) stays open: the read paths of `commands` and `agent` are unchanged and no query package exists. [Custom Roles Render Empty Prompt Blocks](#custom-roles-render-empty-prompt-blocks) and [Control-Flow Vocabulary Bypasses Domain Ownership](#control-flow-vocabulary-bypasses-domain-ownership) stay open.

### Decompose init.go (1,268 LOC)

**Resolution:** `e11874725b7221a36733ef863557a7aeef6fe85f` (`refactor(commands): separate MAS init phases out of InitCommandWithConfig`) and `2c289761fc7ed8da922b9736bd31119d740ded7e` (`refactor(commands): separate pairing init, contract placement and setup phases`) replaced the 1,684-line `internal/commands/init.go` (the file had grown beyond the 1,268 LOC in the title) with a 516-line orchestration file and concern files for MAS inputs, layout, installation and state (`init_mas_*.go`), the integration branch (`init_integration_branch.go`), pairing init, contract placement and the Mistral contract (`init_pairing.go`, `init_contract_placement.go`, `init_mistral_contract.go`) and setup (`setup.go`). These are the phases the Direction named.

**Evidence:** Measured with `go/parser` at integration `4cd8d7d7811ea85b5de90484256ab162301f7169`: `InitCommandWithConfig` 60 lines (471 at the starting commit `96c9ad69aee983ce2b929dd681b6ba43bf920535`), `InitPairingCommand` 42 (182), `createContractSymlinksForProviders` 36 (192), `SetupCommand` 28 (114); the init and setup files total ten with the longest 663 lines and the longest function 70 lines. The A7 ratchet, allowlist and S2 are empty (`TestAreaA7RatchetAllowlistAndS2AreEmpty`). A7 boundary record `specs/architecture/consolidation-run/boundary-a7.md`; closure evidence in ADR 0226.

**Related:** [Raw Git Calls Bypass gitenv Hardening](#raw-git-calls-bypass-gitenv-hardening) and [Control-Flow Vocabulary Bypasses Domain Ownership](#control-flow-vocabulary-bypasses-domain-ownership) stay open.

### Duplicate Initialization Implementations

**Resolution:** `009d4835a6ab4f0b428a3e97aba13b63297ba9ba` (`refactor(c4): delete ops.InitProject and run init branch Git in the project root`, merged at `4cd8d7d7811ea85b5de90484256ab162301f7169`) deleted `internal/ops/init_project.go` and `internal/ops/init_project_test.go`. The CLI path in `internal/commands` is the only initialization implementation, and its four branch helper subprocesses (`check-ref-format --branch`, `rev-parse --verify <name>`, `rev-parse --verify HEAD`, `branch <name> HEAD`) run through `gitenv` timed runners in the project root.

**Evidence:** At `4cd8d7d7811ea85b5de90484256ab162301f7169`, `git grep -n -w -e InitProject -e InitProjectParams -- cmd internal` lists only `internal/testguard/archguard/s1_snapshot_test.go` (the immutable start snapshot). `TestInitGitTargetsProjectRoot*`, `TestInitBranchValidationPrecedence_NonRepository` and `TestInitGitTimeout_HelpersReportTimeout` pass; the red run on the pre-C4 tree is recorded in `4cd8d7d78`. The `await` integration fixture initializes through the CLI entry. A7 boundary record `specs/architecture/consolidation-run/boundary-a7.md`.

**Related:** The initialization half of [Raw Git Calls Bypass gitenv Hardening](#raw-git-calls-bypass-gitenv-hardening) is resolved with this entry; the `cmd/liza` `--cwd` call keeps that entry open.

### Decompose watch.go (1,407 LOC)

**Resolution:** `6e24bb215c5a8ad0b0f7e557a5b709f2d446bc49` (`refactor(commands): separate watch checks, diagnosis, auto-repair policy and alert output`) replaced the 2,084-line `internal/commands/watch.go` (the file had grown beyond the 1,407 LOC in the title) with a 151-line loop file and concern files for the state snapshot, task, agent, sprint and sentinel checks (`watch_snapshot.go`, `watch_checks_*.go`), orchestrator checks, diagnosis, auto-repair policy and spawn (`watch_orchestrator.go`, `watch_diagnosis.go`, `watch_repair.go`, `watch_repair_spawn.go`) and alert parsing, keys and output (`watch_reconcile.go`). These are the observation, diagnosis, repair-policy and output concerns the Direction named; alert categories are typed in `alerts.Category`.

**Evidence:** Measured with `go/parser` at integration `4cd8d7d7811ea85b5de90484256ab162301f7169`: `watch.go` 151 lines (2,084 at the starting commit), `RunAutoRepairAgentPool` 35 lines (133); the eleven watch files total 2,328 lines, the largest 447 and the longest function 76. The A7 ratchet, allowlist and S2 are empty (`TestAreaA7RatchetAllowlistAndS2AreEmpty`). A7 boundary record `specs/architecture/consolidation-run/boundary-a7.md`; closure evidence in ADR 0226.

### Decompose proceed.go (1,500 LOC)

**Resolution:** `1faa264af5075eae64863726949b1568a20c8008` (`refactor(ops): separate transition child generation, cohort resolution and crash recovery`) and `5ebceec54b284cf1b1e677d963df48f315bae485` (`refactor(ops): separate transition entry from pass collection, ordering and reporting`), both merged by `4e55d734a` (Merge arm-1-ar-13-cp-3-code-0), replaced the 2,052-line `internal/ops/proceed.go` (the file had grown beyond the 1,500 LOC in the title) with a 638-line file holding transition entry, admission, definition resolution and the available-transitions entries, and concern files for child construction (`transition_children.go`), the many-to-one cohort (`transition_cohort.go`), phase-gate dependency propagation (`transition_inherited_deps.go`), pass collection, topological ordering and SCC cycle detection (`transition_pass.go`) and crash recovery (`transition_recovery.go`). These are the six responsibility clusters the Direction named. `9600d2f0fad2e336c123937f765cdbc144924431` later adopted the typed vocabulary in them.

**Evidence:** Measured with `go/parser` at integration `1e7807b0688691feef5369ff8d06953cfc8c174e`: `proceed.go` 638 lines; longest function in the six files 89 lines (`topoSortPending`); `ExecuteAvailableTransitions` 10 lines (218 when the issue was written) and `recoverCrashedTransition` 15 lines (183). The A4 ratchet is empty (`TestAreaA4RatchetIsEmpty`) and the 181 exported A4 declarations are unchanged from the starting commit `96c9ad69aee983ce2b929dd681b6ba43bf920535` (`a4-closure-readiness.md`). A4 boundary record `specs/architecture/consolidation-run/boundary-a4.md`.

**Related:** The Direction's closing step, evaluating design-level improvements (P3.4) after the structural decomposition, is a recommendation for future work, not part of this closure. [Control-Flow Vocabulary Bypasses Domain Ownership](#control-flow-vocabulary-bypasses-domain-ownership) stays open.

### Split embedded.go by Artifact Family (1,530 LOC)

**Resolution:** `20d654f7bdbe151fa3e3674c2f034048e9a01ed1` (`refactor(embedded): split embedded.go into concern files`) replaced the 1,842-line `internal/embedded/embedded.go` (the file had grown beyond the 1,530 LOC in the title) with a 128-line file and concern files for the global corpus (`global_corpus.go`), Claude settings (`claude_settings.go`), Codex permissions and hooks (`codex_permissions.go`, `codex_hooks.go`, `toml_edit.go`), project artifacts (`project_artifacts.go`), stale-artifact cleanup (`stale_artifacts.go`), and the Copilot, OpenCode and write-policy helpers. The largest file is 344 lines.

**Evidence:** The 38 exported `func`/`type`/`var`/`const` declarations of the package are identical at the starting commit `96c9ad69aee983ce2b929dd681b6ba43bf920535` and at `3ffd032fcb24b9b914c42da29af3d93ed5cc55e5` (the A2 packages are byte-identical to `b3356c3c62742eebd20cfcaa3b36d6c66172c149`, where the first check ran); the change touched only `.go` files, so no embedded artifact changed and `make sync-embedded` leaves the tree unchanged; `make test`, `make lint` and `go test -race ./internal/embedded/...` are green at both revisions. See [A2 boundary record](consolidation-run/boundary-a2.md#g6--architectural-issues-resolved-by-a2).

**Related:** [Control-Flow Vocabulary Bypasses Domain Ownership](#control-flow-vocabulary-bypasses-domain-ownership) stays open.

### SetTaskOutput spec_ref Validation Gap

**Resolution:** The write boundary and preflight require `spec_ref` on every output entry, agreeing with state and transition validation. Commit `43dacebcfd2e61d37456f5104690999202388c95` aligns the CLI help with that requirement and removes the stale-help debt from `TECH_DEBT.md`.

**Evidence:** `TestMutationCommandWiring` pins `spec_ref` in the required fields and excludes it from the optional fields. [Payload Validation](../protocols/payload-validation.md#required-spec_ref-and-stale-help-debt) records payment; [ADR-0142](ADR/0142-payload-preflight-validation.md) preserves the historical decision and debt record.

**Related:** [`one-to-one` Transition Child Field Generation Unspecified](#one-to-one-transition-child-field-generation-unspecified)

### MCP Admin Handler Authorization Gap

**Resolution:** The historical handler-level authorization gap no longer has a runtime surface because MCP was removed in `90c132d5` under ADR-0057. Agents use the CLI JSON interface.

**Evidence:** No MCP server or admin-handler registration remains in the current application.

### Unbounded Integration Test Execution

**Resolution:** Integration commands execute with `DefaultIntegrationTestTimeout` (10 minutes), `exec.CommandContext`, a separate process group, and bounded shutdown behavior.

**Evidence:** The current integration execution path applies the timeout and terminates the command's process group.

### MCP Cross-Layer Read Dependency

**Resolution:** Removing MCP in `90c132d5` removed the `mcp → commands` read dependency. The CLI is the remaining presentation consumer; the broader absence of a query layer remains tracked separately.

**Evidence:** ADR-0057 and the current package graph contain no MCP server package.

### Role Pair Field as Single Point of Configuration Truth

**Resolution:** The role-pair remains authoritative, but it is no longer an unvalidated string boundary. Pipeline loading uses strict YAML fields and validates roles, role-pairs, unique states, sub-pipeline membership, and transitions. `AddTask` rejects missing or unknown role-pairs and task-type mismatches.

**Evidence:** `internal/pipeline/config.go` and `internal/ops/add_tasks.go`; commits `581d377f` and `a944248b`.

### Task Type Registry Only Supports Coding Workflows

**Resolution:** `taskWorkflows` now registers coding, planning, epic-planning, user-story writing, integration, and architecture workflows. Pre-implementation and integration work use the same task system as coding.

**Evidence:** `internal/models/task.go`; commits `eb2d271c` and `6de0aba7`.

### Task Type Registry is Partial Abstraction

**Resolution:** `Task.IsClaimable` no longer hardcodes a task-type/status switch. It resolves the doer, reviewer, and lifecycle states through the task's pipeline role-pair.

**Evidence:** `internal/models/task.go`; commit `581d377f`.

### Orchestrator Role Dissolution Without Replacement

**Resolution:** The Orchestrator is explicitly the system-level coordination role rather than a code-planning role. The role contract assigns rescoping, blocked-review resolution, discovery disposition, and goal alignment; pipeline configuration declares one orchestrator outside the doer/reviewer role-pairs.

**Evidence:** `specs/architecture/roles.md` and `internal/embedded/pipeline.yaml`; commit `540026e8`.

### Supervisor Wait-Claim-Spawn Loop

**Resolution:** Execution progress watchdogs and successful-no-progress/spinning trackers now detect repeated runs that do not advance task or worktree state and block the affected task instead of cycling indefinitely.

**Evidence:** `internal/agent/progress_watchdog.go`, `internal/agent/supervisor.go`, and their tests; commits `2bb71dad` and `491d2079`.

### Implicit Orchestrator Provenance Default

**Resolution:** The synthetic `orchestrator-1` default was removed. CLI commands resolve an explicit flag/environment identity or the registered orchestrator from state, while `ops.AddTask` rejects an empty orchestrator ID.

**Evidence:** `cmd/liza/main.go` and `internal/ops/add_tasks.go`; commit `40f407c2`.

### Orchestrator State Change Verification is Non-Binding

**Resolution:** Warning-only post-run verification is backed by an orchestrator-specific spinning tracker. Repeated wake cycles with the same progress signature are stopped rather than allowed to consume resources indefinitely.

**Evidence:** `internal/agent/systemctl.go`, `internal/agent/supervisor.go`, and associated spinning tests; commit `491d2079`.

### `one-to-one` Transition Child Field Generation Unspecified

**Resolution:** `buildOneToOneChild` deterministically constructs the child from the transition definition and parent task, preserving applicable references, priority, dependencies, and lifecycle metadata.

**Evidence:** `internal/ops/proceed.go` and one-to-one transition tests; commit `16385d96`.

### Cache Coherence Gap in Multi-Process Deployments

**Resolution:** `ReadCached()` performs `os.Stat` on the shared `state.yaml` path for every call and reloads and reparses the file when the file modification time changes. Between changes it serves deep copies of the cached parsed state, so callers keep a mutable result without paying the parse. Independent processes therefore observe atomic writes without process-to-process invalidation messages.

**Evidence:** `internal/db/blackboard.go` and cache invalidation/external-modification tests.

**Update (2026-10-27, architecture review Adversarial pass):** The resolution keys on mtime alone, so a publication in the same timestamp tick goes unobserved. Tracked as the open [State Cache Treats mtime as Publication Identity](#state-cache-treats-mtime-as-publication-identity); this closure stands for the invalidation-message gap it addressed.

### Bootstrap Artifact Path Drift

**Resolution:** The compatibility entry point `docs/USAGE.md` exists, and active repository references use `specs/build/1 - Vision.md`. Remaining references to the former usage arrangement are confined to archived historical contracts.

**Evidence:** Commit `2533585f` and current repository path/reference search.

### Review Lease Orphaning Without Automatic Reclamation

**Resolution:** Reviewer registration clears expired claims, and the reviewer strategy repeats that reclamation before waiting for work. Graceful unregister also releases active review claims. A new reviewer demand therefore repairs a crashed review lease automatically.

**Evidence:** `internal/agent/registration.go`, `internal/agent/strategy_reviewer.go`, and `internal/ops/clear_stale_review_claims.go`; commits `cb6f12d9` and `ebc3f5bd`.

### Self-Reported Validation

**Resolution:** Reviewer contracts now require running validation commands. Tasks can carry canonical `validation[]` commands, and the same executable guidance is rendered to doers and reviewers.

**Evidence:** `specs/architecture/roles.md` and prompt validation blocks; commits `1e88541f` and `03e2d19f`.

### Hypothesis Exhaustion Without Root Cause

**Resolution:** Orchestrator rescoping after hypothesis exhaustion must include what failed and why in both `rescope_reason` and the audit log.

**Evidence:** `specs/architecture/roles.md`; commit `99216a33`.

### Supervisor Contention

**Resolution:** The original issue assumed one central supervisor process. The deployed model runs a supervisor per agent. Shared blackboard mutations are serialized with file locking, while concurrent integration updates use working-tree-less compare-and-swap merges with bounded retries.

**Evidence:** `internal/agent/supervisor.go`, `internal/db/blackboard.go`, and `internal/ops/wt_merge.go`.

### Integration Closure Is Not Revalidated

**Resolution:** ADR-0113 supersedes the accepted no-rescan limitation with independent, bounded global rescans after integration repairs and ties successful completion to clean evidence for the current integration HEAD. Its linearizable finalization and mutation-side invalidation prevent a concurrent HEAD change from leaving stale success.

**Evidence:** `TestSlicedIntegrationLifecycle` and `TestSlicedIntegrationFinalizationRace` both passed for the merged acceptance task at merge commit `84159a1eb0593e2e4eb5288e9ed6c65ae4776a4d`, proving repair rescans, generation exhaustion, current-HEAD closure, and both finalization race orderings.

### Sprint Completion Signal Diverges from Active Scope

**Original issue:** Sprint completion checked only the planned task list, and replacement tasks created by rescoping were not added to it, so a sprint could report completion while replacements were still active. The entry treated this as intentional.

**Resolution:** Every task-creation path in `internal/ops` now adds the new task to `sprint.scope.planned[]`: `ops.Replan` (`replan.go:360`, since `875a5dc6a`), `insertTaskInState` for add-task and `replace-task` (`add_tasks.go:340-342`, `3789104b4`), plan amendment (`plan_amendment_begin.go:160`), integration analysis (`integration_reconcile.go:344`), and transition children, including crash recovery, through `proceed.go:175` and `transition_pass.go:381-382`. Planned-list completion (`models.AllPlannedTasksTerminalWith`) therefore covers replacements.

**Evidence:** `TestReplan_HappyPath` (`internal/ops/replan_test.go:159`) and `TestReplaceTaskSchemaParity` (`internal/ops/replace_task_test.go:131`) assert the replacement is in `Sprint.Scope.Planned`. Verified 2026-10-27 at `ca8d76a3e`.
