# ADR-0254: Code-Planning Methodology Stays in Role Guidance

## Status

ACCEPTED — 2026-12-15 (DEV-1224). Extends
[ADR-0192](0192-admission-checks-child-feasibility-known-consumers.md) and relies on
[ADR-0067](0067-master-planning-task-pattern.md) (master and specialized planning) and
[ADR-0133](0133-reference-first-planning-artifacts.md) (one owner per information class).

## Context

A code planner starts from one of four positions: an approved architecture scope,
a master plan's output, a technical spec, or the master task itself. Its guidance
sits in the role templates and in shared references, so a dedicated code-planning
skill was considered, to gather it and to replace the architecture skill the role no
longer loads.

One multi-agent run was examined in full: 41 specialized planning tasks (28 from an
architecture, 13 from a spec), 61 planner sessions, 14 rejections, 8 blocks. Its
traces are not in the repository, and it has no master code-planning task; master
evidence comes from four older runs with older prompts.

- **Delivery.** Checks written in the prompt were in all 61 sessions' input. The skill
  listed in all 61 prompts was opened in 38. A role prompt naming a skill is no
  evidence that it was read.
- **Rejections were specific misses, not missing method.** Undeclared host tools (4),
  source corrections that landed one to seven minutes before submission (3), existing checks the
  plan collided with (2), over-long output fields (2), then single cases. Categories
  overlap.
- **Routing to the owner worked.** All 8 blocks named a conflict, a missing provider
  or an outside owner, and all were resolved. One planner first settled the question
  in its plan and was rejected for it.
- **Existing checks the change trips** (snapshots, inventories, counts) recurred in
  planning and again in coding, where fixing them needs a scope change.
- **Wrong instructions.** A master plan's child was sent to "the supplied technical
  spec" for structure. A master was told to block on the interface decisions it exists
  to make, and to write contracts for coding children it does not have. Every output
  was told to use the same bare plan path, which submission refuses once a plan
  declares two Acceptance Contracts.

## Decision

1. **No code-planning skill.** The planner's procedure and checks stay in its role
   templates, where its reviewer renders the matching rows. The shared authoring
   contract keeps information ownership and field limits; the acceptance guide keeps
   proofs.
2. **One structural authority per position.** The prompt names the architecture, the
   approved plan, both, or the assigned source. A specialized planner decides local
   implementation and allocation. A structural decision or externally observable
   commitment that its sources neither settle nor bound goes to its owner through
   `mark-blocked`, even when no other task consumes it. A master defines what crosses
   its own scopes and routes the rest the same way.
3. **Sharper checks, stated to author and reviewer.** Existing checks a change trips
   get an owner; tools behind selected tests and hooks are declared; a check of new
   behavior is shown to fail before the change; each coding task's `plan_ref` names its
   own heading; field limits stand beside the fields.
4. **Worked examples on demand.**
   [code-planning-examples.md](../../../skills/shared/references/code-planning-examples.md)
   shows a shared file, a missing interface decision and a check that can fail. Its plan
   and output pass the real validators in a test.

## Consequences

- Both entry paths and both planning levels state who owns a structural decision.
- The tripped-check duty also reaches the epic and architecture reviewers, through the
  shared handoff rows, and the architect, whose scopes set the files a child may touch.
- The planner prompt stays long. The role budget bounds its growth.
- Tests prove that the guidance renders and that the examples are executable, not that
  planners follow it. The next multi-agent run is where to recount undeclared tools and
  tripped checks.
- A correction that lands while a plan is being submitted is still found at review. An
  instruction cannot close that race; an admission check could.

**Revisit when** some planner guidance is needed by only some tasks, or when a measured
run shows skills opened about as reliably as prompts are delivered.

## Alternatives Considered

1. **A dedicated code-planning skill.** Rejected: every task needs these duties, so it
   would be a mandatory read of the same bytes over a less reliable channel, and it
   would separate the author's rules from the reviewer rows rendered beside them.
2. **Reuse `architecture-planning`.** Rejected: it decides interfaces and decomposes
   into planning scopes, which is the authority a code planner inherits.
3. **Enforce field limits and declared tools in payload validation.** Stronger than
   wording, but an engine change with its own compatibility questions. Left for a
   separate decision.
