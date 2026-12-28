# §BRAND_NAME_TITLE§ - Usage Guide

## §BRAND_NAME_TITLE§

See [DEMO](../docs/DEMO.md) for a full example.

This guide assumes §BRAND_NAME_TITLE§ has already been installed, `§BRAND_BINARY_NAME§ setup` has been run,
`AGENT_TOOLS.md` has been reviewed, and the target project is ready for §BRAND_NAME_TITLE§
initialization. For setup/configuration details, see
[Configuration Reference](CONFIGURATION.md) and
[Customizing AGENT_TOOLS.md](CUSTOMIZING_AGENT_TOOLS.md).

### Key Concepts

**Goal** — A §BRAND_NAME_TITLE§ workspace (`§BRAND_PROJECT_DIRNAME§/`) is bound to a single goal. The goal is defined at `§BRAND_BINARY_NAME§ init` with a description and a spec reference. All tasks, sprints, and agent activity within that workspace serve this goal. To pursue a different goal, stop its agents and run `§BRAND_BINARY_NAME§ cleanup` before re-initializing; full init invokes the same cleanup flow when workspace data remains. One project can only have one active goal at a time.

**Checkpoints** — Hard checkpoints halt execution so a human can review before the system continues. Transition checkpoints for planning output gate only downstream task creation: the orchestrator waits for `§BRAND_BINARY_NAME§ resume`, while doer/reviewer agents may continue already-available work in the current sprint. If you want uninterrupted transition execution, enable auto-resume (`§BRAND_BINARY_NAME§ init --auto-resume`, press `y` in the TUI, or run `§BRAND_BINARY_NAME§ config set config.auto_resume true`).

**Worktrees** — Agents don't work directly on your main branch. Each task gets its own [git worktree](https://git-scm.com/docs/git-worktree) (under `.worktrees/task-N/`), giving agents isolated workspaces that can't interfere with each other or with your working copy. Completed work merges into the integration branch, then into main. This means §BRAND_NAME_TITLE§ requires a git repository and only one §BRAND_NAME_TITLE§ context per repository.

**Git boundary** — §BRAND_NAME_TITLE§ manages local git state: task worktrees, task branches, review commits, and the configured integration branch. Publishing commits to GitHub, opening pull requests, choosing remote PR bases, enabling automerge, or reconciling GitHub-side branch state is an operator-owned handoff workflow, not part of §BRAND_NAME_TITLE§'s lifecycle.

### Project Structure

```
~/§BRAND_GLOBAL_DIRNAME§/                               # Created by `§BRAND_BINARY_NAME§ setup`
├── CORE.md                            # Universal rules + mode selection gate
├── PAIRING_MODE.md                    # Human-supervised collaboration
├── MULTI_AGENT_MODE.md                # Peer-supervised §BRAND_NAME_TITLE§ system
├── AGENT_TOOLS.md                     # Agent tool contracts
├── COLLABORATION_CONTINUITY.md        # Session continuity
├── pipeline.yaml                      # Default pipeline config (role-pairs, transitions, entry-points)
└── skills/                            # Skill definitions
    ├── code-review/SKILL.md
    ├── context-engineering/SKILL.md
    ├── debugging/SKILL.md
    ├── §BRAND_BINARY_NAME§-logs/SKILL.md
    └── ...

<project>/
├── GUARDRAILS.md                  # Project-specific constraints (optional)
├── INVARIANTS.md                  # Project invariants (created when missing)
├── §BRAND_PROJECT_DIRNAME§/
│   ├── state.yaml                 # Current state
│   ├── pipeline.yaml              # Frozen pipeline config (validated at init from --config)
│   ├── log.yaml                   # Activity history
│   └── archive/                   # Terminal-state tasks
└── .worktrees/
    └── task-N/                    # Per-task workspace
```

### Project Guardrails

`GUARDRAILS.md` is an optional file at the project root that defines project-specific constraints for §BRAND_NAME_TITLE§ agents. It uses the same tier system (Tier 0-3) from the core contract:

- **Tier 0 (Inviolable)** — Triggers mandatory halt (RESET) if violated
- **Tier 1 (Hard Constraints)** — Suspended only with explicit waiver
- **Tier 2 (Strong Defaults)** — Best-effort under pressure
- **Tier 3 (Preferences)** — Degraded gracefully

**How it's created:** `§BRAND_BINARY_NAME§ init` writes a template with empty tier sections and a Tier 1 `Invariant compliance` rule whose trigger list you fill in. You can also create it manually.

**How to use it:** Fill in the tier sections with project-specific rules. Agents read and enforce `GUARDRAILS.md` automatically during their initialization sequence. If the file doesn't exist, agents are governed by the core contract only.

**Invariants:** `INVARIANTS.md` is the project's home for its invariants: an altitude rule, an `Invariant | Protects against | Enforced` table and a Protection Matrix. `§BRAND_BINARY_NAME§ init` and `§BRAND_BINARY_NAME§ refresh-project` create the skeleton when it is missing and never touch an existing one. Agents read it when the `Invariant compliance` rule's trigger fires, not at initialization. An existing `GUARDRAILS.md` is yours and is never rewritten: when it has no rule naming `INVARIANTS.md`, both commands report a `guardrails.invariant-pointer` check carrying the rule to add and exit 4 until you add it (once, after upgrading an existing project).

### Quick Start (Target Usage)

Use this section once the global setup is complete.

> **Optional but highly recommended:** enable `scip-search` for
> repository-navigation-heavy MAS runs. `§BRAND_ENV_PREFIX§_ENABLE_SCIP_SEARCH` is the MAS
> activation gate; use repeated `--scip-search <language>` init options when you
> want an explicit allowlist. See [Configuration Reference](CONFIGURATION.md) for
> the canonical details on `config.scip_search`, repeated
> `--scip-search <language>` values, indexer prerequisites, and `§BRAND_PROJECT_DIRNAME§/scip/`
> snapshot index locations.

> **Optional:** enable `stacklit-cli` for low-token repository maps in MAS
> prompts. `§BRAND_ENV_PREFIX§_ENABLE_STACKLIT` is the activation gate. Commit curated
> Stacklit inputs such as `stacklit-insights.json` and `.stacklitrc.json` when
> you use them, and either commit or ignore generated `stacklit.json`. §BRAND_NAME_TITLE§
> copies the repo-root `stacklit.json` into worktrees for prompt context
> without adding it to task diffs. See [Configuration Reference](CONFIGURATION.md)
> for the runtime contract and non-goals.

> **Optional:** enable Semble for semantic discovery when MAS agents need
> natural-language repository search before exact symbols or modules are known.
> `§BRAND_ENV_PREFIX§_ENABLE_SEMBLE` is the activation gate. Run `§BRAND_BINARY_NAME§ init --spec` with
> Semble installed so §BRAND_NAME_TITLE§ can prewarm the model/cache and perform offline
> validation. For unattended work, set `HF_HUB_OFFLINE=1` in the environment that
> launches §BRAND_NAME_TITLE§ agents after Semble is installed or prewarmed. MAS prompts mention
> Semble only when offline validation succeeds and `.sembleignore` safety rules
> protect runtime, generated, and credential files. See
> [Configuration Reference](CONFIGURATION.md) for setup, offline behavior,
> `.sembleignore` scope, routing, and non-goals.

**0. Prepare the Run**

- **Produce the goal document.** See [How to Produce a Goal](how-to-produce-a-goal.md). In a Pairing session, the `goal-writing` skill coaches you through it so decisions are made before agents run.
- **Confirm the entry point.** Run `check-§BRAND_NAME_LOWER§-input-readiness` on the document for the entry point you plan to pass to init (see [Pipeline & Entry Points](#pipeline--entry-points)).
- **Fill in and commit `GUARDRAILS.md`** before launching agents: required validation commands, compatibility requirements, architectural boundaries. Project activation creates an empty template; see [Project Guardrails](#project-guardrails).
- **Allow the tools your project needs.** Agents run non-interactively and cannot answer permission prompts. Check the selected provider's permissions; for Claude, add missing build/test tools to `.claude/settings.json`. Naming a tool in `AGENT_TOOLS.md` does not grant permission to execute it.

**1. Initialize Project**

> **Commit your spec file and `.pre-commit-config.yaml` before running `§BRAND_BINARY_NAME§ init`.** Worktrees are created from the configured integration branch, so uncommitted files won't be visible to agents unless you explicitly enable ignored root env-file copying with `--copy-worktree-env-files` or `§BRAND_ENV_PREFIX§_ENABLE_COPY_ENV_FILES=true`.

```bash
# Interactive wizard: walks through setup choices.
§BRAND_BINARY_NAME§ init

# Project initialization only: activates provider contract links/hooks/config.
§BRAND_BINARY_NAME§ init --claude --codex

# MAS run initialization: creates §BRAND_PROJECT_DIRNAME§/state.yaml from a goal/spec.
§BRAND_BINARY_NAME§ init "[Goal description]" --spec [spec_ref]

# Auto-confirm init approval prompts such as config merges and setup suggestions.
§BRAND_BINARY_NAME§ init "[Goal description]" --yes

# spec_ref: Path to goal specification (default: specs/vision.md)
# .pre-commit-config.yaml must exist on the configured integration branch,
# and the pre-commit executable must be on PATH.
# --validation-execution local: agent CLIs validate locally, so planners declare
# validation prerequisites and agents are checked before claiming.
# Examples:
#   §BRAND_BINARY_NAME§ init "Implement retry logic"                        # uses specs/vision.md
#   §BRAND_BINARY_NAME§ init "Add auth" --spec specs/auth-feature.md        # uses custom spec
#
# Pipeline config (--config defaults to ~/§BRAND_GLOBAL_DIRNAME§/pipeline.yaml, installed by §BRAND_BINARY_NAME§ setup):
#   §BRAND_BINARY_NAME§ init "Sub-pipelines phase 2" \
#     --post-worktree-cmd "make sync-embedded" \
#     --spec specs/build/2\ -\ Sub-pipelines\ and\ spec\ writing.md
#
# Worktree setup: If package.json is detected and --post-worktree-cmd is not set,
# §BRAND_BINARY_NAME§ init auto-suggests the right install command (npm/yarn/pnpm/bun).
# If no single setup command can be detected and the flag is still unset, init warns
# that worktrees will have no dependencies or build artifacts and asks for confirmation
# (--yes skips it).
# Empty repos may continue without a command. After scaffolding merges, supported
# layouts may be detected automatically; otherwise validate and configure setup:
#   §BRAND_BINARY_NAME§ config get config.post_worktree_cmd --json
#   §BRAND_BINARY_NAME§ config set config.post_worktree_cmd "make setup" --json
# A different existing value requires --replace and --reason. See SUPPORT.md,
# "Changing worktree setup during a run", including process-log-only audit details.
# Once configured, the command must succeed: a failure stops the claim, resume, or
# review rather than warning, and degrades that agent (ADR-0117).
# See CONFIGURATION.md "Worktree Setup" for details.
#
# Integration branch (--branch sets the branch name, default: "integration"):
#   §BRAND_BINARY_NAME§ init "Build auth system" --branch develop
#
# Entry points (--entry-point selects which sub-pipeline to start from):
#   §BRAND_BINARY_NAME§ init "Build auth system" --entry-point general-objective   # full pipeline: epic → US → architecture → code-plan → code
#   §BRAND_BINARY_NAME§ init "Implement from functional spec" --entry-point functional-spec  # architecture → code-plan → code
#   §BRAND_BINARY_NAME§ init "Implement from technical spec" --entry-point technical-spec    # code-plan → code
#   # detailed-spec is a legacy alias for functional-spec.
#   # Add --no-follow-up to execute only the entry-point sub-pipeline.
#   # Simple entry-point work creates one specialized planning task.
#   # Fan-out or uncertain work creates one mapped master planning task first.
#   # Existing frozen §BRAND_PROJECT_DIRNAME§/pipeline.yaml files are not rewritten; manually update them to receive new topology.
#   # With Deep Review on, init refuses a --config pipeline that has coding-pair and global
#   # integration but a missing or incomplete Deep Review pair (roles, clean state, step, deep-review-to-fix);
#   # for ~/§BRAND_GLOBAL_DIRNAME§/pipeline.yaml as a regular file run §BRAND_BINARY_NAME§ setup --force,
#   # otherwise add those parts by hand, or pass --deep-review=false (CONFIGURATION.md "Deep Review").
#   # If omitted, the orchestrator auto-classifies from the spec content.

# Verify
cat §BRAND_PROJECT_DIRNAME§/state.yaml
```

`§BRAND_BINARY_NAME§ init` creates:
- `§BRAND_PROJECT_DIRNAME§/state.yaml` — Blackboard state
- `§BRAND_PROJECT_DIRNAME§/pipeline.yaml` — Frozen pipeline config (validated copy of the selected `--config`, default: `~/§BRAND_GLOBAL_DIRNAME§/pipeline.yaml`)
- `§BRAND_PROJECT_DIRNAME§/log.yaml` — Activity log
- `.claude/settings.json` — Claude Code project permissions (§BRAND_NAME_TITLE§ CLI, skills, git/build commands)
- provider contract symlinks to `~/§BRAND_GLOBAL_DIRNAME§/CORE.md`: Claude,
  Codex, OpenCode, Gemini, and Qwen prefer their documented global instruction
  paths; Cursor, Kimi, and Devin use repo-root files
- `GUARDRAILS.md` — Project-specific constraints template (if not already present)
- `INVARIANTS.md` — Invariants skeleton (if not already present)
- `.bash-policy.yaml` and standalone provider hooks when
  `§BRAND_ENV_PREFIX§_ENABLE_BASH_POLICY=1` is set before init, the
  `bash-policy` CLI is installed, and hook setup succeeds
- Integration branch (default `integration`, configurable via `--branch`) — For merging completed work

Contracts and skills live in `~/§BRAND_GLOBAL_DIRNAME§/` (global, from `§BRAND_BINARY_NAME§ setup`), not in the project.
Operational reference content (blackboard fields, anomaly types, etc.) is inlined directly into agent prompts.

**2. Start Agents**

Start by spawning an orchestrator. Auto-repair also starts one once a
running goal has had none for 60 seconds, but starting it yourself avoids
the wait. Press `s` in the TUI and select `orchestrator`, run
`§BRAND_BINARY_NAME§ agent orchestrator` in another terminal, or use one of
the launcher presets below.

The TUI (`§BRAND_BINARY_NAME§ tui`) is the primary way to spawn and monitor agents. Press `s` to spawn with the configured default CLI (role names autocomplete from the pipeline config), or `S` to pick a specific CLI.

**Keep `§BRAND_BINARY_NAME§ tui` running for the whole run**, or `§BRAND_BINARY_NAME§ tui --headless` without a terminal UI (alerts go to stderr and `§BRAND_PROJECT_DIRNAME§/alerts.log`). It starts doers and reviewers as work becomes claimable and restores a missing orchestrator. Without it, agents that exit idle are never replaced, and work waits indefinitely at the next hand-off.

Alternatively, spawn agents from the CLI: `§BRAND_BINARY_NAME§ agent <role>`. Agent identity defaults to the first `{role}-N` not already registered with a valid lease (e.g., `coder-1`, or `coder-2` if `coder-1` is active). Override with `--agent-id` or the `§BRAND_ENV_PREFIX§_AGENT_ID` environment variable. After resolution, `§BRAND_BINARY_NAME§ agent` exports that ID as `§BRAND_ENV_PREFIX§_AGENT_ID` to the spawned provider CLI, including `-i` interactive sessions, so hooks select Multi-Agent mode rather than Pairing mode.

To launch a whole role set in one WezTerm window, use `§BRAND_BINARY_NAME§ launch wezterm mas`.
It starts `§BRAND_BINARY_NAME§ tui` in the first pane and one `§BRAND_BINARY_NAME§ agent <role>` process per
additional pane:

```bash
§BRAND_BINARY_NAME§ launch wezterm mas --preset technical-spec
§BRAND_BINARY_NAME§ launch wezterm mas --preset functional-spec
§BRAND_BINARY_NAME§ launch wezterm mas --preset general-objective
```

**CMUX support:** §BRAND_NAME_TITLE§ also supports CMUX as an alternative to WezTerm. Use
`§BRAND_BINARY_NAME§ launch cmux mas` with the same flags and presets:

```bash
§BRAND_BINARY_NAME§ launch cmux mas --preset technical-spec
§BRAND_BINARY_NAME§ launch cmux mas --preset functional-spec
§BRAND_BINARY_NAME§ launch cmux mas --preset general-objective
```

Both WezTerm and CMUX launchers support the same flags: `--preset`, `--role`,
`--cli`, `--no-tui`, `--class`/`--workspace`, `--cwd`, and `--dry-run`. CMUX
launchers create a CMUX workspace and use `cmux send` + `cmux send-key enter`
for prompt injection, avoiding TUI slash command issues.

| Launch command | Equivalent panes |
|----------------|------------------|
| `§BRAND_BINARY_NAME§ launch wezterm mas --preset technical-spec` | `§BRAND_BINARY_NAME§ tui`; `§BRAND_BINARY_NAME§ agent orchestrator`; `§BRAND_BINARY_NAME§ agent code-planner`; `§BRAND_BINARY_NAME§ agent code-plan-reviewer`; `§BRAND_BINARY_NAME§ agent coder`; `§BRAND_BINARY_NAME§ agent code-reviewer` |
| `§BRAND_BINARY_NAME§ launch wezterm mas --preset functional-spec` | Everything in `technical-spec`, plus `§BRAND_BINARY_NAME§ agent architect`; `§BRAND_BINARY_NAME§ agent architecture-reviewer` |
| `§BRAND_BINARY_NAME§ launch wezterm mas --preset general-objective` | Everything in `functional-spec`, plus `§BRAND_BINARY_NAME§ agent epic-planner`; `§BRAND_BINARY_NAME§ agent epic-plan-reviewer`; `§BRAND_BINARY_NAME§ agent us-writer`; `§BRAND_BINARY_NAME§ agent us-reviewer` |

Pass `--cli <name>` to force the same backend for every launched role, or repeat
`--role <role>` to launch a custom role set instead of a preset:

```bash
§BRAND_BINARY_NAME§ launch wezterm mas --role orchestrator --role coder --role code-reviewer --cli codex
§BRAND_BINARY_NAME§ launch cmux mas --role orchestrator --role coder --role code-reviewer --cli codex
```

CMUX equivalents provide the same pane layouts as WezTerm but in a CMUX workspace.


Supported CLI names for `--cli`, `--default-cli`, `--default-doer-cli`, and
`--default-reviewer-cli` include the embedded providers `claude`, `codex`,
`codex-acp`, `cursor-acp`, `opencode`, `opencode-acp`, `gemini`, `mistral`,
`kimi`, and `copilot`, plus catalog-backed providers loaded at runtime, such as
`qwen`, `qwen-acp`, `devin`, `devin-acp`, and `pi`. Use `§BRAND_BINARY_NAME§ providers list`,
`§BRAND_BINARY_NAME§ providers detect`, and `§BRAND_BINARY_NAME§ providers refresh`
to inspect or refresh the provider catalog.

For OpenCode, run both `§BRAND_BINARY_NAME§ setup --opencode` and `§BRAND_BINARY_NAME§ init --opencode`
before spawning agents. Init installs §BRAND_NAME_TITLE§'s managed
`.opencode/tools/exec.ts` compatibility tool, which OpenCode agents should use
for shell and file operations instead of relying on stricter built-in tool
schemas.

The interactive TUI and headless watch automatically size each role's agent pool to its claimable work while the system is RUNNING: they start one agent per claimable task that idle agents of the role do not cover, up to the role's `max-instances` (its own pipeline value, else `config.max_instances`, default 3). Idle doers and reviewers exit on their own after `doer_max_wait` / `reviewer_max_wait` (default 10 minutes), so the pool shrinks when work runs out; after the cap is lowered, agents over it retire at their next task boundary even while work remains and grows again only while a TUI or headless watch runs with auto-repair enabled. For reviewer work, capacity requires a live usable agent that can pass the existing claim filters for the task, including prior-approval and configured provider-diversity eligibility. An idle agent covers a task only if it holds no task and passes those filters; tasks a new reviewer on the selected CLI could not claim raise `AUTO REPAIR UNSERVABLE` instead of starting one. Approved tasks that no live, non-degraded reviewer of their role can merge count as work for one reviewer of that role, which takes the merges over. Change the cap or waits after init with `§BRAND_BINARY_NAME§ config set config.max_instances <n> --replace --reason "<why>"` (and `config.doer_max_wait` / `config.reviewer_max_wait`); init stores all three, so a change is a replacement. While the goal is IN_PROGRESS and the system is RUNNING, auto-repair also restores a missing orchestrator (none holding a fresh lease for 60 seconds), whether it crashed, hit a provider quota, or exited idle. Successful auto-repair spawns are written to `log.yaml` as informational events and do not raise alerts; failed spawns raise `AUTO REPAIR FAILED`. Work whose configured CLI is quota-blocked is not started: it raises `NO USABLE PROVIDER` once per role and quota event, across every watcher and restart, and waits for the block to lift, or for a CLI change in `models.yaml`; the lift raises `PROVIDER BLOCK LIFTED` once, with how long the block lasted. Agents marked degraded for the current process epoch do not count as usable role capacity, and their health remains visible after unregister as degraded capacity context. Disable auto-repair with `§BRAND_ENV_PREFIX§_AUTO_REPAIR_AGENT_POOL=0` (or `false`/`no`). To repair manually, run `§BRAND_BINARY_NAME§ repair-agent-pool`. Add `--cli <name>` to choose the backend for newly spawned agents, or `--dry-run` to print the exact spawn commands and per-role counts without launching them.

Avoid running multiple headless watchers for the same project. Auto-repair backoff is per watcher process. §BRAND_NAME_TITLE§'s agent registration and `max-instances` guards prevent invalid ownership, but two watchers can briefly observe the same capacity gap before a newly spawned agent registers; each watcher tracks only the agents it started.

Roles are organized into four sub-pipelines (specification, architecture, coding, integration). Which agents you need depends on your entry point:

```
Roles:
  orchestrator            - Creates and manages task breakdown

  Specification phase (general-objective entry point):
  epic-planner            - Decomposes vision into epics; in the master pair, defines the epic-level decomposition framework
  epic-plan-reviewer      - Reviews epic decomposition; in the master pair, verifies boundaries, refs, and manifest coverage
  us-writer               - Writes user stories from epics
  us-reviewer             - Reviews user stories

  Architecture phase (general-objective, functional-spec, detailed-spec):
  architect               - Defines component boundaries, interfaces, and structural decisions
                            (receives parent task context from upstream US tasks or goal spec; in the master pair, owns architectural decomposition)
  architecture-reviewer   - Reviews architectural coherence and structural soundness; in the master pair, verifies decomposition coherence

  Coding phase (all entry points):
  code-planner            - Claims and produces coding plans; in the master pair, defines implementation workstream boundaries
  code-plan-reviewer      - Reviews coding plans and submits verdicts; in the master pair, verifies typed decomposition and artifact refs
  coder                   - Claims and implements coding tasks
  code-reviewer           - Reviews coding tasks and submits verdicts

  Integration phase (post-coding, orchestrator-triggered):
  integration-analyst     - Scans full branch diff for cross-task integration issues
  integration-reviewer    - Validates and enriches integration findings
  deep-review-analyst     - Reviews the assembled implementation against the original goal
  deep-review-reviewer    - Independently assesses the source and reconciles the submitted report
```

**Functional-spec setup (`functional-spec` or legacy `detailed-spec`) — 7 agents:**
Use `§BRAND_BINARY_NAME§ launch wezterm mas --preset functional-spec`, or spawn from the TUI (`s`): orchestrator, architect, architecture-reviewer, code-planner, code-plan-reviewer, coder, code-reviewer.

**Technical-spec setup (`technical-spec`) — 5 agents:**
Use `§BRAND_BINARY_NAME§ launch wezterm mas --preset technical-spec`, or spawn from the TUI (`s`): orchestrator, code-planner, code-plan-reviewer, coder, code-reviewer.

**Full pipeline (general-objective entry point) — 11 agents:**
Use `§BRAND_BINARY_NAME§ launch wezterm mas --preset general-objective`. This launches all functional-spec roles plus: epic-planner, epic-plan-reviewer, us-writer, us-reviewer.

**Integration phase** agents (integration-analyst, integration-reviewer) are spawned by the orchestrator after all coding tasks for a goal complete. They are not needed at startup — spawn them when the orchestrator triggers the integration sub-pipeline.

When Deep Review is enabled, start the Deep Review analyst and reviewer when the Deep Review task is queued after clean integration. The reviewer claims the same worktree after the analyst submits. See [Deep Review settings](CONFIGURATION.md#deep-review) for opt-out, role models, and limits.

Each agent command accepts a `--cli` flag to select the coding agent CLI: `claude`, `codex`, `codex-acp`, `cursor-acp`, `opencode`, `opencode-acp`, `gemini`, `mistral`, `kimi`, `copilot`, catalog providers such as `qwen`, `devin`, or `pi`, or any custom tools configured in `§BRAND_PROJECT_DIRNAME§/state.yaml` under `config.agent_tools`. When `--cli` is omitted, the role's `§BRAND_PROJECT_DIRNAME§/models.yaml` entry applies, CLI and model (see [Per-role models](CONFIGURATION.md#per-role-models)); otherwise §BRAND_NAME_TITLE§ applies the selected structured profile, then resolves role-specific config (`config.default_doer_cli` for doers and orchestrators, `config.default_reviewer_cli` for reviewers), role-specific env (`§BRAND_ENV_PREFIX§_DEFAULT_DOER_CLI` for doers and orchestrators, `§BRAND_ENV_PREFIX§_DEFAULT_REVIEWER_CLI` for reviewers), `config.default_cli`, `§BRAND_ENV_PREFIX§_DEFAULT_CLI`, then `claude`. Set built-in defaults at init time with `§BRAND_BINARY_NAME§ init --default-cli codex --default-reviewer-cli gemini "..."`. Use `§BRAND_BINARY_NAME§ agent coder --explain-launch` to inspect the resolved executable and argv before spawning a provider. To change a role's provider during a run, use `§BRAND_BINARY_NAME§ switch-provider`, which checks the new one on this host first.
`codex-acp`, `cursor-acp`, and catalog-backed ACP providers such as `qwen-acp` and `devin-acp` use §BRAND_NAME_TITLE§'s ACPX runtime. They require the `acpx` executable on the spawned agent's `PATH`; install it with `npm install -g acpx`. Provider-specific commands may also be required: `cursor-acp` needs an authenticated Cursor CLI (`cursor-agent`), and `devin-acp` needs the `devin` executable because ACPX runs it as `--agent "devin acp"`. Use `§BRAND_BINARY_NAME§ init --cursor` for Cursor's project-local contract setup; it includes the Claude and Codex project setup Cursor relies on. Set `§BRAND_ENV_PREFIX§_ENABLE_BASH_POLICY=1` before init when selected providers should receive standalone bash-policy hooks. The runtime CLI name remains `cursor-acp`. §BRAND_NAME_TITLE§ preflights these prerequisites before direct `§BRAND_BINARY_NAME§ agent` execution and before TUI/API agent spawning, so a missing binary fails before the ACP session is started. ACPX providers run with catalog-defined target names, session templates, and prompt argv while preserving §BRAND_NAME_TITLE§'s event parsing, usage capture, session reuse, output logging, and approval behavior. During `acpx prompt`, stdout JSON-RPC and stderr diagnostics are streamed to `§BRAND_PROJECT_DIRNAME§/agent-outputs/`; parsed message chunks are returned to the supervisor and lifecycle/usage metadata is logged. Short ACPX session control calls are not transcript-logged.
In the TUI, `s` spawns with the configured default CLI; `S` prompts for CLI selection.

For CLI-backed runtimes, agent output is automatically streamed to `§BRAND_PROJECT_DIRNAME§/agent-outputs/` while the CLI runs (stdout as `.txt`, stderr as `.err`). Pass `--no-log` to disable. Persisted files are automatically masked — secret values from environment variables (API keys, tokens, passwords) are replaced with `***`. Live terminal output remains unmasked. Logging is automatically disabled in `-i` (interactive) mode. Raw provider transcripts and `item.completed` payloads stay in these logs; `state.yaml` stores only bounded summaries and references back to log evidence.
See [Analyzing Agent Logs](#analyzing-agent-logs) for analysis tools.

Multiple agents of the same role can run in parallel (IDs auto-increment):
```bash
§BRAND_BINARY_NAME§ agent coder              # auto-assigns coder-1
§BRAND_BINARY_NAME§ agent coder              # auto-assigns coder-2
§BRAND_BINARY_NAME§ agent coder --agent-id coder-5   # explicit ID
```

**3. Observe and control**

`§BRAND_BINARY_NAME§ tui` shows live system state — agents, tasks, alerts, sprint metrics. Keyboard shortcuts: `s` spawn (default cli), `S` spawn (pick cli), `p` pause, `r` resume, `a` add task, `c` checkpoint, `y` yolo (toggle auto-resume), `Q` stop.

**Tip:** watch host resources alongside the run (for example with `btop`) and adjust `config.max_instances` when CPU or memory saturates, or when the host sits idle while work waits: `§BRAND_BINARY_NAME§ config set config.max_instances <n> --replace --reason "<why>"`.

**Recommended:** Alongside the TUI, open a separate Pairing-mode coding-agent
session in the project directory and invoke `/§BRAND_BINARY_NAME§-operator`.
The operator skill continuously watches the run, intervenes when progress or
agent capacity becomes a concern, settles low-impact rulings under a standing
delegation logged in the goal's decision record, and records interventions and significant
agent friction in `§BRAND_PROJECT_DIRNAME§/operator-notes.md`.
Before leaving the run unattended, send the operator `auto-approve` (optionally `until <time>`): it then
applies its own recommendations instead of holding decisions for you, except irreversible or destructive
moves, and reports them first when you return.

From the CLI:
```bash
# Pause all agents
§BRAND_BINARY_NAME§ pause

# Resume
§BRAND_BINARY_NAME§ resume

# Abort
§BRAND_BINARY_NAME§ stop

# Checkpoint (halt + generate summary). Run it yourself: an agent asked to do it
# gets a no-op unless a hand-off waits for review or the sprint is complete
§BRAND_BINARY_NAME§ sprint-checkpoint

# Activity log
cat §BRAND_PROJECT_DIRNAME§/log.yaml
```

**Signal handling:** Agents cleanly exit on `Ctrl+C` (SIGINT) or `kill` (SIGTERM). On exit, the agent unregisters and atomically releases any active task claim — the task returns to its initial state (doer, e.g. DRAFT_CODE) or submitted state (reviewer, e.g. CODE_TO_REVIEW; legacy configs may use CODE_READY_FOR_REVIEW) — so no orphaned claims are left behind.

**If you close a terminal:** from the project directory, reopen the dashboard with `§BRAND_BINARY_NAME§ tui`. It shows the run's current state; it does not restore the closed terminal's conversation. Saved output under `§BRAND_PROJECT_DIRNAME§/agent-outputs/` shows what happened before the terminal closed.

**4. Review Results**
```bash
# Integration branch
git log integration --oneline
```

Publishing commits and opening remote pull requests are operator-owned steps. Review the integration branch content before publishing, including planning documents agents committed alongside the code.

### Run Skills and Reports

Invoke these from a Pairing-mode session in the project directory.

| Skill | When | Output |
|-------|------|--------|
| `goal-writing` | Before init: produce the input document | The goal document |
| `check-§BRAND_NAME_LOWER§-input-readiness` | Before init: confirm the document fits the chosen entry point | Readiness verdict in the session |
| `§BRAND_BINARY_NAME§-operator` | Throughout the run, beside the TUI | `§BRAND_PROJECT_DIRNAME§/operator-notes.md` |
| `checkpoint-summary` | At each checkpoint, before resuming | Walks through each open decision and collects yours |
| `§BRAND_BINARY_NAME§-logs` | After the first sprint, when progress stalls, at run end | `§BRAND_PROJECT_DIRNAME§/log-analysis.md` |
| `context-engineering` | After `§BRAND_BINARY_NAME§-logs` | `§BRAND_PROJECT_DIRNAME§/context-engineering.md` |

To see how a run performed, and to compare it with another, run
`§BRAND_BINARY_NAME§ run-report`. It only reads. Each figure says whether it was
computed, attested by an observer, cited from a report or is unavailable.
`--run-root <dir>` reads an archived run from the directory holding its
`§BRAND_PROJECT_DIRNAME§`, `--observations <file>` adds what the operator saw,
and `--baseline-run <dir>` compares the two. See
[run-report.md](../specs/protocols/run-report.md) for the definitions and the
file format.

### Running Multiple Sprints

Resuming a transition checkpoint (`PLANNING_COMPLETE`, `MANY_TO_ONE_READY`) keeps the sprint IN_PROGRESS, even when all its tasks are sprint-terminal, and executes the available pipeline transitions.

From any other checkpoint, when all tasks in a sprint reach sprint-terminal state, `§BRAND_BINARY_NAME§ resume` marks the sprint COMPLETED when completion checks pass. Running `§BRAND_BINARY_NAME§ resume` a second time archives the completed sprint, creates a new IN_PROGRESS sprint, and executes available pipeline transitions — creating child tasks for the next role-pair. Approved transition-source output may be sprint-terminal before it is integrated; if so, merge it first with `§BRAND_BINARY_NAME§ wt-merge <task-id>` before the second resume can advance.

#### Auto-Resume (Yolo Mode)

By default, checkpoints and sprint completions require manual `§BRAND_BINARY_NAME§ resume`. Enable auto-resume to skip these gates and keep the system rolling:

- **At init time:** `§BRAND_BINARY_NAME§ init --auto-resume "Goal"`
- **At runtime:** Press `y` in the TUI to toggle (shows "Auto-resume: ON/OFF" on the status line), or run `§BRAND_BINARY_NAME§ config set config.auto_resume true|false`. Enabling it while a checkpoint or completed sprint is waiting releases that gate at the agents' next poll; pause first if it must hold.

When auto-resume is enabled, agents automatically call `§BRAND_BINARY_NAME§ resume` when they detect CHECKPOINT or COMPLETED sprint status. Use `p` (pause) for a hard stop — pause is never auto-resumed.

To start a completely fresh goal, stop the agents, clean the existing
workspace, and re-initialize:

```bash
§BRAND_BINARY_NAME§ cleanup
§BRAND_BINARY_NAME§ init "<new goal>" --spec <spec_ref>
```

Full init calls the same cleanup flow when existing workspace data is present,
so the separate cleanup command may be omitted when re-initializing immediately.
Cleanup lists and confirms removal of runtime state, task worktrees,
uncommitted worktree files, and associated task branches.

### Sprint Lifecycle & Human Gates

§BRAND_NAME_TITLE§ runs in sprints. A sprint executes one or more role-pairs (doer + reviewer) from the pipeline: resuming a transition checkpoint adds the next pair's tasks to the same sprint.
Human checkpoints gate transitions between pairs (unless auto-resume is enabled).

#### Pipeline & Entry Points

The pipeline defines which role-pairs execute and how tasks flow between them:

```
general-objective entry point (full pipeline):
  simple: epic-planning-pair → us-writing-pair → architecture-main-pair → architecture-pair → code-planning-pair → coding-pair
  fan-out or uncertain: epic-planning-main-pair → epic-planning-pair → us-writing-pair → architecture-main-pair → architecture-pair → code-planning-pair → coding-pair

functional-spec entry point (architecture pipeline):
  simple: architecture-pair → code-planning-pair → coding-pair
  fan-out or uncertain: architecture-main-pair → architecture-pair → code-planning-pair → coding-pair

technical-spec entry point (coding pipeline):
  simple: code-planning-pair → coding-pair
  fan-out or uncertain: code-planning-main-pair → code-planning-pair → coding-pair

detailed-spec entry point:
  legacy alias for functional-spec

integration sub-pipeline (post-coding, orchestrator-triggered):
  slice-integration-pair (when required) → integration-pair → coding-pair (fix tasks)
```

The configured entry points still name the specialized planning pairs. During `INITIAL_PLANNING`, §BRAND_NAME_TITLE§ resolves the mapped `decomposition-root` role-pair and creates exactly one first task: the specialized task for simple work, or the master task when the work would otherwise fan out. The master task's quorum-approved `output[]` entries create the specialized children.

#### Defect Objectives (`rca_required`)

During `INITIAL_PLANNING` the orchestrator classifies direct or fallback specialized
objectives. When the goal spec describes a failure of existing behavior — a bug,
regression, or incident — rather than a new capability, it sets
`rca_required: true` on that specialized task. A mapped decomposition-root task
always starts with `rca_required: false`; its master code planner classifies every
output independently after defining the structural scopes.

On per-subtask transitions, an explicit `output[].rca_required` true or false
overrides the parent task default. An omitted value inherits the default for
non-master compatibility. Every decomposition-root output that routes by configured
topology to a `code-planner` doer must provide the field; omission is rejected when
output is set and again during normal or crash-recovery transition execution.
One-to-one inheritance, many-to-one fan-in (true when any parent is true), and
`§BRAND_BINARY_NAME§ replan` preservation are unchanged. Integration-analysis tasks
remain excluded because their prompts do not use the flag.

When it is true, two things change downstream. The code-planner must produce a
`## Root Cause Analysis` section in the plan file — source and code-path claims cited
as `file:line` and runtime claims backed by a checkable artifact (exact command and
output, log excerpt, or explicit reporter attribution), the code path that produces the
failure rather than its category, the concrete state that
reproduces it, an honest split between what was verified and what was inferred,
whether fixing the named cause makes the failure impossible, and adjacent defects
recorded but not planned. At least one `output[]` `done_when` must reference the
reproduction, so the coder's failing test exercises the real path. And the
code-plan-reviewer gates on that section first: an unsound root cause is rejected on
its own, without reviewing the task breakdown.

When reads cannot establish the cause, the code-planner blocks and names the minimum
missing observations. If an agent can capture them within authorized scope, the
block names that capture and its bound, and the orchestrator commissions a
separately reviewed capture task. The owner then waits on that task, by a dependency
edge where pipeline direction allows it, otherwise with `assess-blocked --awaits`.
Once the capture merges with the observations, the same owner resumes and judges
the cause. Otherwise (the evidence is lost, capture needs authority the task lacks,
or the capture failed or exhausted its bound), the task goes to AWAITING HUMAN with
two options: authorize capture, or waive attribution for a defensive repair. Under a
recorded waiver the plan cites it, states the waived cause as not established and
proves its observed symptom path; the reviewer rejects any attribution of the waived
cause. Causes established by evidence in the same plan stay established and pass
every normal RCA gate. See
[ADR-0194](../specs/architecture/ADR/0194-rca-evidence-unavailable-route.md).

For a master code-planning task, the planner may inspect source far enough to identify
safe boundaries, ownership, interfaces, shared files, dependencies, and coverage. It
must not establish root cause or write detailed implementation plans. If unresolved
diagnosis prevents a safe split, it groups the affected scope or blocks the master
task. The master reviewer checks every output classification and that grouping/block
decision, but does not verify the root cause; specialized tasks classified true own
that work.

Nothing detects a mis-classified direct objective. If you know a direct specialized
task is a fix, check its task-level flag with
`§BRAND_BINARY_NAME§ get <task-id> --json` before letting the sprint run. For a master
task, inspect every persisted output entry instead; explicit false values are visible
because output classification is tri-state rather than an omitted false default.

No command changes task-level classification on an existing task, and `replan`
deliberately preserves it. Correcting a direct task in either direction means
abandoning it and creating a replacement while it is still in its initial state:

```bash
§BRAND_BINARY_NAME§ cancel-task <task-id> "misclassified objective: rca_required"
# edit the task JSON: set or remove "rca_required": true, and give it a fresh id
§BRAND_BINARY_NAME§ add-tasks --tasks-file <path.json> --agent-id orchestrator-1 --json
```

`add-tasks` runs in the orchestrator's session only: it needs the orchestrator's registration
generation, so an operator shell gets `agent generation required`. From an operator shell, write
the JSON where the orchestrator can read it, relay it with
`§BRAND_BINARY_NAME§ add-human-note all --note-file <note>` naming that path, and check with
`§BRAND_BINARY_NAME§ get <new-id>` that the replacement exists.

The replacement needs a new task ID — `add-tasks` rejects an ID that already exists,
and `cancel-task` keeps the original for audit rather than removing it. A master
planner corrects an output classification by updating and resubmitting its master
artifact and task-output JSON before approval. Do not edit `state.yaml` directly.

During master decomposition, compare interface ownership and consumption with
the plan's stated data flow before declaring dependencies. Enforce
provider-before-consumer ordering: a consumer may depend on its provider, but a
provider must not depend on its consumer merely because both tasks share a
role-pair. An inverse edge is valid only when the plan names another explicit
relationship that requires it.

Each transition between pairs is a **human gate** (unless auto-resume is enabled): the orchestrator checkpoints, the human reviews, then runs `§BRAND_BINARY_NAME§ resume`, which creates the child tasks. `§BRAND_BINARY_NAME§ proceed <task-id> <transition>` is the manual alternative on a COMPLETED sprint. With auto-resume, these transitions happen automatically.

The intra-subpipeline master-to-specialized transitions (`epic-decompose`, `arch-decompose`, `code-plan-decompose`) are `trigger: auto` and run after the master task reaches its quorum-approved state. `architecture-to-code-plan` is still Case A: specialized `architecture-pair` output goes directly to `code-planning-pair` children and does not create a `code-planning-main-pair` task. Specialized epic outputs still use `epic_ref` for `us-writing-pair`; the epic master framework uses `plan_ref`.

Use `§BRAND_BINARY_NAME§ init --no-follow-up` to suppress top-level `pipeline-transitions`. The selected entry-point sub-pipeline still runs normally, but §BRAND_NAME_TITLE§ will not show, auto-execute, or allow manual `§BRAND_BINARY_NAME§ proceed` for cross-sub-pipeline follow-up transitions.

The `integration-to-fix` transition is an exception — it uses `trigger: auto`, meaning fix tasks are created automatically when the integration reviewer approves findings, without a human gate.

#### Sliced Integration

Integration coverage opens only after planning reaches the settled barrier:
every pre-integration planning source is terminal, every eligible coding output
and transition has been consumed, and the resulting coding work is terminal.
The contributing scope set is then frozen once. If fewer than two contributing
scopes exist, the workflow persists no coverage records, creates zero slice
analyses, and proceeds directly through an existing valid global
`integration-pair`.

Only with multiple contributing scopes does every contributing scope supply
bounded coverage. A one-lineage scope reuses its coding-review approval
attestation; the attestation records the reviewed task and acceptance criteria,
reviewed and merge commits, approver, and validation, without persisted reviewer
reasoning. A qualifying multi-lineage scope—one with at least two distinct coding
lineages that produced merged work—receives exactly one slice analysis. This
coverage map is navigation evidence, not proof of aggregate correctness.

Global analysis begins only after all required coverage and slice repairs are
resolved. It then checks only the seams between plans (paths or declared
interfaces two plans share, over the goal's own reviewed changes) and runs the
suites at integration HEAD. Defects in code the goal did not change are reported
as observations, never fix tasks. Global fixes or later integration-HEAD
mutations cause the next global generation while budget remains. That
generation reviews only the delta since the previous one's source, reusing the
repairs' approval evidence, and runs the full seam review and suites at HEAD
only when the delta touches production code or contracts, or a concrete gap is
named. A blocked
slice blocks global integration; exhausting the configured global generation
limit returns `global_generations_exhausted` instead of successful completion.
A person can approve a higher limit with
[`integration-budget`](CONFIGURATION.md#integration-budgets).

Validation remains stack-agnostic: analysts use the affected paths and declared
project validation rather than an assumed language, framework, or build tool.
Review approval boundaries are unchanged: the integration reviewer still
approves analysis findings or clean results, and the supervisor retains merge
authority.

Frozen sliced-integration capability fails closed only when the frozen cohort
requires slice topology. If such a qualifying cohort's frozen pipeline lacks
the required topology, it returns `pipeline_upgrade_required`; the operator
must create a fresh workspace or perform a manual topology update instead of
silently skipping required slices. A zero- or one-scope cohort needs neither
coverage records nor sliced-integration capability, so incomplete unused slice
topology does not block its direct-global bypass when the existing global
`integration-pair` is valid.

#### Sprint Phases

```
┌─────────────────────────────────────────────────────────┐
│                                                         │
│  1. Orchestrator creates task for current pair          │
│  2. Doer claims task, does work, populates output[]     │
│  3. Reviewer approves → task merges                     │
│  4. Manual transition ready → checkpoint → HUMAN GATE   │
│     resume: child tasks join the same sprint (step 2)   │
│  5. All done, nothing pending → SPRINT_COMPLETE         │
│     Sprint checkpoints → HUMAN GATE (or auto-resumed)   │
│                                                         │
│  Human reviews results, then (manual mode):             │
│    §BRAND_BINARY_NAME§ resume  (complete sprint)        │
│    §BRAND_BINARY_NAME§ resume  (start next sprint)      │
│                                                         │
└─────────────────────────────────────────────────────────┘
```

Transitions create child tasks from the parent's `output[]` entries (per-subtask cardinality), from the parent task itself (one-to-one cardinality), or from multiple parent tasks in a cohort (many-to-one cardinality). Available transitions are defined in `§BRAND_PROJECT_DIRNAME§/pipeline.yaml`.

#### What Humans Do at Checkpoints

When a sprint checkpoints (status: CHECKPOINT), behavior depends on the trigger. Hard checkpoints
pause all agents. Transition checkpoints (`PLANNING_COMPLETE`, `MANY_TO_ONE_READY`) pause
orchestrator transition execution only; doer/reviewer agents may continue already-available
claimable/reviewable work in the current sprint. The human reviews what agents produced and decides
what to do next.

**Start with a summary.** Run `/checkpoint-summary` in any pairing agent session to get
a prioritized digest of agent decisions, open points, and risks — what needs your input,
what needs confirmation, and what's just informational. This is faster than reading every
artifact yourself and surfaces unflagged decisions agents baked in without marking.

Answer every open decision before `§BRAND_BINARY_NAME§ resume`: downstream agents proceed on whatever stays open. Keep manual checkpoints for your first run; enable [auto-resume](#auto-resume-yolo-mode) once you are comfortable with the review flow.

| Action | Command | When                                                                                                 |
|--------|---------|------------------------------------------------------------------------------------------------------|
| Accept & resume | `§BRAND_BINARY_NAME§ resume` | Satisfied with planner output or fan-in readiness, continue the sprint, start next sprint            |
| Amend & replan | Edit plan file, commit, then `§BRAND_BINARY_NAME§ replan` | Want to change a planner's output before proceeding                                                  |
| Release a held plan | Do the ask, then `§BRAND_BINARY_NAME§ plan-check <task-id> --clear` | The orchestrator held a plan for a human action (`AWAITING HUMAN` alert); the plan returns to its review |
| Answer a human-owned block | Do the ask, then its closure step or `§BRAND_BINARY_NAME§ add-human-note <task-id> --note-file <path>` | A BLOCKED task named an action only a human can take (`AWAITING HUMAN` alert); the orchestrator unblocks it |
| Pipeline transition | `§BRAND_BINARY_NAME§ proceed <task-id> <transition>` | Create child tasks for the next role-pair from output or a ready cohort; needs a COMPLETED sprint. `§BRAND_BINARY_NAME§ resume` of a transition checkpoint does it in batch |
| Pause for manual work | (no command) | Want to make manual changes before continuing                                                        |
| Record a decision in a cited spec | Write it outside every cited section, commit, then `§BRAND_BINARY_NAME§ add-human-note <task-id\|all> --note-file <path>` | A human decision must reach running tasks; see SUPPORT.md "Recording a human decision in a cited spec section mid-run" |
| Abort | `§BRAND_BINARY_NAME§ stop` | Want to stop entirely                                                                                |

**`§BRAND_BINARY_NAME§ proceed`** creates child tasks from a completed task's `output[]` entries based on the pipeline transition's cardinality (`per-subtask`: one child per output entry, `one-to-one`: single child from parent, `many-to-one`: all sibling tasks in a cohort must reach approved status, then one child is created linked to all parents — used by the `us-to-coding` transition to fan N approved user stories into one architecture task). Per-subtask children copy `output[].validation` and `output[].destructive_db`; explicit `output[].rca_required` overrides the parent default, while omission inherits it. One-to-one and many-to-one children do not inherit parent task validation metadata. Use `§BRAND_BINARY_NAME§ status` to see available transitions for tasks at terminal states. Transition checkpoints run this in batch during `§BRAND_BINARY_NAME§ resume`; manual use is for explicit one-off transition execution.

For `per-subtask` output, `depends_on` names sibling output indexes (`"0"` means `output[0]`). Use `task_depends_on` when the generated child must depend on existing concrete task IDs outside the current `output[]`. Generated children inherit dependency children only when both tasks execute the same transition name. Different transition names do not propagate child ordering. For cross-transition child ordering, use explicit `output[].task_depends_on` entries containing existing concrete task IDs. Concrete dependencies must follow pipeline direction: a generated child cannot depend on a task whose role-pair is downstream from the child's role-pair, including through `superseded_by` resolution paths.

If task or `output[]` validation may reset/drop DB state, set `destructive_db: true`. Validation must be non-empty, and every command must start with `§BRAND_ENV_PREFIX§_ALLOW_DESTRUCTIVE_DB=1 ` or `env §BRAND_ENV_PREFIX§_ALLOW_DESTRUCTIVE_DB=1 `. The marker is part of the canonical command and should only target disposable DB state.

Master planning output entries also carry `decomposition` metadata. `read_only_depends_on` and `read_only_task_depends_on` describe read-only use only; scheduling still comes from mirrored `depends_on` and `task_depends_on` entries. Master outputs must include the inherited framework ref configured by the role-pair's `decomposition-output-ref`: `plan_ref` for `epic-planning-main-pair`, `arch_ref` for `architecture-main-pair`, and `plan_ref` for `code-planning-main-pair`. Code-planning master outputs additionally require an explicit boolean `rca_required` on every entry.

#### Replanning at Checkpoint

When a transition checkpoint fires, the human reviews the proposed downstream work before child tasks are created. `PLANNING_COMPLETE` means planner `output[]` entries represent the proposed task breakdown; `MANY_TO_ONE_READY` means a fan-in cohort is ready to create its consolidated child task. The human may:

1. **Accept the transition** — run `§BRAND_BINARY_NAME§ resume` to continue
2. **Amend the plan** — edit the plan markdown file, commit, then run `§BRAND_BINARY_NAME§ replan`

Editing a section that a carrier's `Source References` cites makes that citation drift: a carrier under review or an approved proof blocks its task. Before editing a spec that running tasks cite, follow SUPPORT.md "Recording a human decision in a cited spec section mid-run".

`§BRAND_BINARY_NAME§ replan` invalidates the old planning task's output and creates a new planning task with the same role-pair and spec. At CHECKPOINT the sprint returns to IN_PROGRESS; at IN_PROGRESS it stays as is. The planner agent picks up the new task, re-reads the amended plan, and regenerates `output[]`. `--reason "<text>"` is appended to the new task's description so the planner and plan reviewer see what must change. A plan held for a human action cannot be replanned until its hold is cleared.

#### Orchestrator Plan Hand-off

Under auto-resume nobody reviews a `PLANNING_COMPLETE` checkpoint, so the orchestrator reviews each merged plan before its children exist. For a plan whose manual `per-subtask` or `one-to-one` transition creates children, it checks the plan against the repository (declared validation commands actually run their checks, coding children own admitted test paths, `plan_ref` anchors name one heading, prerequisites have producers) and records a disposition:

- `replan <task-id> --reason "..."` — a defect the planner can fix
- `plan-check <task-id> --hold "<ask>"` — a human action is needed first; an `AWAITING HUMAN` alert names it
- `plan-check <task-id> --pass` — ready

Automatic paths (auto-resume, supervisor transition passes) create children only from passed plans. When you resume a checkpoint yourself, undispositioned plans are expanded too — your resume is the review — but a held plan never is, and the sprint does not complete while one is held. After doing the held plan's ask, run `§BRAND_BINARY_NAME§ plan-check <task-id> --clear`; the orchestrator then reviews it again. Many-to-one cohorts and automatic transitions need no disposition. If a `PLANNING_COMPLETE` turn leaves a plan undecided, the unchanged plan stops waking the orchestrator, keeps the sprint open and raises `PLAN DISPOSITION MISSING`; an operator note to the plan re-admits it for one turn, or `§BRAND_BINARY_NAME§ proceed` expands it directly.

An initial output-validation, selective-inheritance or provider-retirement
refusal raises `PLAN HANDOFF FAILED` and remains visible in status. Unchanged
inputs stop automatic retries/planning wakes while keeping the sprint open;
relevant repair allows retry. A replacement that splits a child a writer
reserved through its parent is such a refusal (a unique replacement carries the
reservation to its successor), and `plan-check --pass`
refuses it up front: move the placement with `§BRAND_BINARY_NAME§
reserve-provider`. Other skips of a passed plan alert once ("was skipped") and
keep retrying. If a separate correction is already merged, an operator can retire
the unused original with `§BRAND_BINARY_NAME§ plan-check ORIGINAL --replaced-by
MERGED_CORRECTION`; see
[ADR-0159](../specs/architecture/ADR/0159-orchestrator-plan-handoff-disposition.md)
for its preconditions. When a ruling retires the hand-off with no replacement,
use `§BRAND_BINARY_NAME§ plan-check ORIGINAL --retire --ruling DECISION`
instead; it also ends a hold. Retirement cannot be cleared or revived. The
same ruling settles a merged, outputless many-to-one source added outside any
cohort, which can never run its transition, once a downstream task outside its
role-pair merged and none is live; status lists such tasks under INTEGRATION
while integration waits on `planning_unsettled`.

```bash
# Typical replan workflow
vim specs/plan.md                      # edit the plan
git add specs/plan.md && git commit -m "amend plan"
§BRAND_BINARY_NAME§ replan                            # auto-detects the planning task
# or, if multiple planning tasks exist:
§BRAND_BINARY_NAME§ replan code-planning-1            # specify task ID explicitly
```

The old task's output is preserved for audit (not cleared), just marked as superseded. Multiple replans increment the counter: `code-planning-1-replan-1`, `code-planning-1-replan-2`, etc.

#### Sprint Status Flow

```
IN_PROGRESS → CHECKPOINT ──→ COMPLETED ──→ (new sprint) IN_PROGRESS
                  │  ↑            ↑              ↑
                  │  │            │              └── §BRAND_BINARY_NAME§ resume (2nd: archive & advance)
                  │  │            └── §BRAND_BINARY_NAME§ resume (1st: non-transition checkpoint, all tasks terminal → mark COMPLETED)
                  │  └── orchestrator calls §BRAND_NAME_LOWER§_sprint_checkpoint
                  │
                  ├── §BRAND_BINARY_NAME§ resume  (mid-sprint: not all terminal → back to IN_PROGRESS)
                  ├── §BRAND_BINARY_NAME§ resume  (transition checkpoint → back to IN_PROGRESS, create child tasks)
                  └── §BRAND_BINARY_NAME§ replan  (amend plan → new planning task → back to IN_PROGRESS)
```

**`§BRAND_BINARY_NAME§ resume` at CHECKPOINT depends on the checkpoint and its tasks:**
- **Transition checkpoint** (`PLANNING_COMPLETE`, `MANY_TO_ONE_READY`): resumes the current sprint as IN_PROGRESS, even when all tasks are terminal, and executes the available pipeline transitions
- **Any other checkpoint** (not all tasks terminal): resumes the current sprint as IN_PROGRESS
- **Any other checkpoint** (all tasks terminal): marks sprint COMPLETED when completion checks pass. Run `§BRAND_BINARY_NAME§ resume` a second time to archive the sprint, create a new one, and execute available pipeline transitions. Approved transition-source output must be merged before this second resume can advance

### CLI Commands

The `§BRAND_BINARY_NAME§` binary provides all system operations. Key commands:

Use `§BRAND_BINARY_NAME§ -C <project-root> ...` to select a §BRAND_NAME_TITLE§ project root when invoking state commands from a task worktree or any directory inside it. `-C` does not change the process working directory for unrelated relative file arguments; pass absolute paths or run from the intended directory for those.

**Agent authority:** Agent-authenticated lifecycle commands, including `unblock-task`,
require `§BRAND_ENV_PREFIX§_AGENT_GENERATION` in addition to the agent ID.
The supervisor creates an opaque generation on each successful agent registration
and supplies it, together with `§BRAND_ENV_PREFIX§_AGENT_ID`, to the launched agent
process. Child commands must preserve this environment. The legacy alias named
in the CLI diagnostic is also accepted; the branded value takes precedence when both are set.
The generation must match the caller's current registration; it is not a permanent
user setting and grants no additional role permissions. Re-registration invalidates
the previous generation.

A regular shell or Pairing session does not acquire that authority by supplying
`--agent-id` or by auto-resolving an orchestrator ID. Run these operations through
the appropriate supervisor-launched agent session. See
[missing agent generation](TROUBLESHOOTING.md#agent-generation-required) for diagnosis.

**Operator recovery:** `cancel-task`, `unblock-task`, `retarget-dependency`,
`repair-superseded-dependencies`, `apply-dependency-repair` and `reconcile-merged`
also run from a shell with no agent identity (neither
`§BRAND_ENV_PREFIX§_AGENT_ID` nor `--agent-id`). That operator path needs no
generation and no role permission; `--changed-by` (default `human`) is the audit
actor, and every operation-level check still applies. Operator authority is only
the absence of an agent identity, so an agent that strips its own environment can
take it ([ADR-0130](../specs/architecture/ADR/0130-generation-fenced-agent-authority.md)).

| Command | Purpose                                                                                                              |
|---------|----------------------------------------------------------------------------------------------------------------------|
| **Setup & Init** |                                                                                                                      |
| `§BRAND_BINARY_NAME§ setup [--yes]` | One-time global setup of contracts, skills and support docs to `~/§BRAND_GLOBAL_DIRNAME§/`; `--yes` auto-confirms approval prompts |
| `§BRAND_BINARY_NAME§ init <goal> [--spec <spec_ref>] [--branch <name>] [--yes]` | Initialize `§BRAND_PROJECT_DIRNAME§/` directory with blackboard; `--yes` auto-confirms init approval prompts |
| `§BRAND_BINARY_NAME§ cleanup [--yes]` | Remove runtime state, owned task worktrees, and associated task branches after checking for live agents and confirming exact targets |
| **Agents & Monitoring** |                                                                                                                      |
| `§BRAND_BINARY_NAME§ agent <role> [--agent-id <id>]` | Agent supervisor (start, restart, backoff loop; ID auto-assigned if omitted)                                         |
| `§BRAND_BINARY_NAME§ launch wezterm mas --preset <name>` | Launch `§BRAND_BINARY_NAME§ tui` plus a MAS role preset in one WezTerm window                                                     |
| `§BRAND_BINARY_NAME§ repair-agent-pool [--cli <name>] [--dry-run]` | Start agents for claimable work idle agents do not cover, up to each role's `max-instances`, and a missing orchestrator |
| `§BRAND_BINARY_NAME§ tui` | Live TUI: spawn agents, monitor state, manage system                                                                 |
| `§BRAND_BINARY_NAME§ status` | Show system and task status at a glance                                                                              |
| `§BRAND_BINARY_NAME§ run-report [--run-root <dir>] [--observations <file>] [--baseline-run <dir>]` | Report a run's performance and integrity, with the basis and coverage of each figure (read-only) |
| `§BRAND_BINARY_NAME§ mark-agent-degraded <agent-id>` / `§BRAND_BINARY_NAME§ clear-agent-degraded <agent-id>` | Record or clear role-capacity health for an agent epoch                                                            |
| **System Control** |                                                                                                                      |
| `§BRAND_BINARY_NAME§ pause` / `§BRAND_BINARY_NAME§ resume` | Pause/resume system (resume also advances CHECKPOINT → COMPLETED → new sprint)                                       |
| `§BRAND_BINARY_NAME§ replan [task-id] [--reason <text>]` | Amend a planner's output before its children exist (invalidate old task, create new planning task)                  |
| `§BRAND_BINARY_NAME§ plan-check <task-id> --clear` | Release a plan the orchestrator held for a human action (operator only; `--pass`/`--hold` are the orchestrator's)    |
| `§BRAND_BINARY_NAME§ stop` / `§BRAND_BINARY_NAME§ start` | Stop/start system                                                                                                    |
| `§BRAND_BINARY_NAME§ sprint-checkpoint` | Create a checkpoint (halt + summary)                                                                                 |
| **Task Operations** |                                                                                                                      |
| `§BRAND_BINARY_NAME§ replace-task --replacement-file <path> --request-id <id> --expected-transition <token> --json` | Orchestrator-only atomic replacement: create the successor, retarget consumers and supersede the source; exact retained replay returns `ALREADY_COMPLETED` with `changed=false`. |
| `§BRAND_BINARY_NAME§ add-task` | Add a new task to the state. The new task is scoped-validated before persistence; if unrelated existing state corruption keeps full validation degraded, the command succeeds with a warning. Refuses a task of a dead-end stage (every transition out of its role-pair is many-to-one, e.g. a story): use `add-tasks` with its delivery task. |
| `§BRAND_BINARY_NAME§ add-tasks --tasks-file <path>` | Add multiple tasks independently from JSON. Valid items can persist even while unrelated state remains degraded; each successful item carries a warning when the post-add full validation still fails. A dead-end-stage task (e.g. a supplemental story) needs a task of its transition's target role-pair that depends on it in the same request; they commit together or not at all, with any item on a dependency cycle through them, in dependency order. Results stay positional ([ADR-0217](../specs/architecture/ADR/0217-dead-end-stages-commissioned-with-their-delivery-task.md)). |
| `§BRAND_BINARY_NAME§ claim-task <task-id> <agent-id>` | Atomically claim a task for a doer agent (creates worktree, updates state)                                           |
| `§BRAND_BINARY_NAME§ submit-for-review <task-id> [commit-ref]` | Submit a task for review (doer agents; defaults to worktree `HEAD`)                                                  |
| `§BRAND_BINARY_NAME§ submit-verdict <task-id> <APPROVED\|REJECTED> --review-commit <full-sha> [--reason "<reason>"]` | Submit a verdict bound to the immutable commit inspected; rejection requires a nonblank reason |
| `§BRAND_BINARY_NAME§ get quarantined_verdicts --json` | Read fenced review evidence and its reconciliation audit |
| `§BRAND_BINARY_NAME§ reconcile-verdict <task-id> <finding-id> <disposition> --reason "<reason>" --agent-id <orchestrator-id>` | Current-generation orchestrator records accepted, refuted, superseded, or escalated judgment; conflicts hold approval/merge until resolved |
| `§BRAND_BINARY_NAME§ mark-blocked <task-id>` | Mark a task as BLOCKED with reason/questions; optional `--depends-on` records blocking task IDs for scheduling and orchestrator re-wake. Use `--repair-request-file <path>` for a complete declarative dependency repair; individual `--repair-*` flags remain for command-based non-dependency repairs. |
| `§BRAND_BINARY_NAME§ assess-blocked <task-id>` | Reconcile a BLOCKED task's canonical reason, questions, and optional repair request after partial repair, or use `--note` alone for a history-only assessment that raises an `UNRESOLVED BLOCKED` alert. `--awaits <id>[,<id>]` names all the existing unfinished tasks the hold waits for; it wakes once they have all merged or one fails, and later assessments keep the set until `--clear-awaits` |
| `§BRAND_BINARY_NAME§ retarget-dependency <task-id> <old-dep-id> <new-dep-ids> --reason "..."` | Orchestrator or operator repair for one direct edge on a non-terminal task. Replaces the old edge with one or more existing task IDs, canonicalizes dependencies, validates the full candidate state, and leaves task status unchanged. |
| `§BRAND_BINARY_NAME§ apply-dependency-repair <blocked-task-id> --reason "..."` | Orchestrator or operator consumer for one stored declarative dependency repair. Atomically compares every expected list, commits every canonical desired list and audit entry, and clears the request only on complete success; the source remains BLOCKED. |
| `§BRAND_BINARY_NAME§ repair-superseded-dependencies <task-id> --reason <reason>` | Orchestrator or operator repair for one SUPERSEDED task. Atomically removes all illegal downstream direct dependencies, retains legal edges and terminal/replacement metadata, audits removed and retained IDs, and validates the full candidate state. |
| `§BRAND_BINARY_NAME§ unblock-task <task-id> --reason "..." [--assign-to <agent-id>] [--rebase-on <branch>] [--allow-dirty]` | Restore a repaired BLOCKED task. Without `--assign-to`, valid pending dependencies are allowed: the task returns to its role-pair initial status but stays dependency-held and unclaimable until every direct dependency is `MERGED`. Direct `--assign-to` remains rejected while any dependency is unmet. `--rebase-on` handles unblock-time repair; once dependencies merge, preserved-worktree claim rebases and validates on one captured integration SHA, then uses the completion lock to order the final ref equality check and assignment against cooperating integration movement, without holding the integration mutation lock across the blackboard write. |
| `§BRAND_BINARY_NAME§ provision --record --task <task-id> --input <input-id> --file <envelope>` | Operator-only. Record a hand-produced runtime input instance (fixture or credential) from a `KEY=VALUE` file outside the repository into the consumption ledger. Repeat `--task` to bind a `reusable` input to several tasks. See [Runtime inputs](#runtime-inputs-blocked-at-first-claim). |
| `§BRAND_BINARY_NAME§ run-live --task <task-id> [--timeout <seconds>] -- <command> [args...]` | Run a local live command with the task's `reusable` runtime inputs, output masked, exit code propagated. For the assigned doer, the claiming reviewer or the operator; refuses canonical commands that use a `single_use` input. |
| `§BRAND_BINARY_NAME§ assess-hypothesis-exhausted <task-id>` | Record orchestrator assessment of a hypothesis-exhausted task (2+ coders failed)                                     |
| `§BRAND_BINARY_NAME§ cancel-task <task-id> "reason"` | Cancel a non-approved, non-terminal task, including active/submitted/reviewing work, by transitioning it to ABANDONED with audit trail. Releases §BRAND_NAME_TITLE§ state claims and removes the task worktree/branch best-effort; it does not kill a live provider process. |
| `§BRAND_BINARY_NAME§ handoff <task-id> <summary> <next-action>` | Context-exhaustion handoff for a doer agent's claimed task                                                           |
| `§BRAND_BINARY_NAME§ supersede-task <task-id> [replacements] --reason "..."` | Mark a task as SUPERSEDED. The same transaction prunes the retiring task's illegal downstream edges, retains legal historical edges, audits removed IDs, rewrites active consumers, and validates the candidate. With no replacements, `--recoverability-command "<single-line command>"` is also required; do not include secrets. |
| `§BRAND_BINARY_NAME§ proceed <task-id> <transition>` | Execute inter-pair pipeline transition (e.g., code-plan-to-coding)                                                   |
| **Worktree Management** |                                                                                                                      |
| `§BRAND_BINARY_NAME§ wt-create <task-id>` | Create a worktree for an executing task                                                                              |
| `§BRAND_BINARY_NAME§ wt-merge <task-id>` | Merge an approved task into the integration branch (reviewer agents)                                                 |
| `§BRAND_BINARY_NAME§ wt-delete <task-id>` | Delete a worktree for a completed/abandoned task                                                                     |
| **Recovery** |                                                                                                                      |
| `§BRAND_BINARY_NAME§ recover-task <task-id>` | Recover by task ID while preserving coherent worktree/branch state by default; use `--fresh` to discard intentionally |
| `§BRAND_BINARY_NAME§ recover-agent <agent-id>` | Recover by agent ID (release claim + remove worktree + delete agent)                                                 |
| `§BRAND_BINARY_NAME§ release-claim <task-id> [--role R]` | Release claim on a task. For `MERGED` tasks, doer release clears ownership and lease only; output, approvals, commit evidence, and status are preserved. |
| `§BRAND_BINARY_NAME§ delete agent <id>` / `§BRAND_BINARY_NAME§ delete task <id>` | Delete an agent or task from state                                                                                   |
| **Analysis** |                                                                                                                      |
| `§BRAND_BINARY_NAME§ validate` | Validate blackboard state against schema invariants                                                                  |
| `§BRAND_BINARY_NAME§ analyze` | Run circuit breaker pattern detection                                                                                |
| `§BRAND_BINARY_NAME§ update-sprint-metrics` | Recompute sprint metrics from current state                                                                          |
| `§BRAND_BINARY_NAME§ clear-stale-review-claims` | Clear expired review leases                                                                                          |
| `§BRAND_BINARY_NAME§ get <query>` | Query state data (tasks, agents, etc.)                                                                               |

For replacement work, use `§BRAND_BINARY_NAME§ replace-task` instead of composing
creation, dependency repair and supersession commands. Inspect the source with
`§BRAND_BINARY_NAME§ get <source-task-id> --json`, then bind its transition token
and a request ID to one file containing `source_task_id`, `reason`, `replacement`
(the `add-task` object), `consumers` (explicit expected/desired dependency lists),
and optional `preserved_base`. Preflight with
`§BRAND_BINARY_NAME§ validate-payload replace-task --payload <path>`. Both identity
flags are mandatory: preserve their original values and the payload across
retries, and follow the returned `outcome` and single `safe_action`, including
on failure. Preserved work requires both a commit and an existing healthy
canonical successor worktree; the command validates them without constructing
the worktree and refuses a commit-only declaration. Omit preservation for an
ordinary claim from integration HEAD. Complete-candidate validation fails closed;
receipt pruning and re-registration limit replay proof. See
[Replacement Transactions](../specs/protocols/replacement-transactions.md) for
the payload, outcomes and remaining limits.

A corrective plan that replaces several tasks names each original in its
outputs' `supersedes` field instead of in prose. Generating the plan's children
retires each original and retargets its consumers in the same transaction, or
changes nothing and reports why in the transition failures. A plan naming a
missing or already delivered task cannot be passed and must be replanned; one
naming a task still in flight waits for it. A dependency update that would give
an executing task an unmet dependency returns `ALREADY_TRANSITIONED` with
`details.prerequisite = consumer_not_executing`: wait for that task to leave
execution, or block it, before retrying. See
[Plan-declared replacement](../specs/protocols/replacement-transactions.md#plan-declared-replacement).

For a repair spanning multiple active tasks or complete dependency lists, write
a JSON request with operation `apply-dependency-repair`, the blocked source task
as `target`, unique `dependency_updates`, structured evidence, and validation.
Each update supplies a `task_id` plus explicit `expected_depends_on` and
`desired_depends_on` arrays; `[]` is meaningful. Omit `command`, then run
`§BRAND_BINARY_NAME§ mark-blocked <blocked-task-id> --repair-request-file <path>
--reason "..." --questions "..."`. Do not encode dependency repairs as command
sequences or mix file input with individual `--repair-*` flags.

Before `retarget-dependency`, the orchestrator re-reads the affected tasks and
their planning/decomposition context and applies the same
provider-before-consumer ordering. The repair reason identifies the verified
direction or the explicit relationship that justifies an inverse edge.

For a stored declarative repair, the orchestrator re-reads the blocked task and
runs
`§BRAND_BINARY_NAME§ apply-dependency-repair <blocked-task-id> --reason "..."`.
The operation rejects stale expected lists or an invalid complete candidate
without changing dependencies, history, or the request. Success reports every
committed canonical list and clears the request in the same transaction. Run
the request's validation and unblock separately.

After any graph repair, run
`§BRAND_BINARY_NAME§ get <task-id> --json`; it is the canonical current view of
`depends_on`, `blocked_reason`, `blocked_questions`, and `repair_request`.
History remains audit evidence, not an alternate current view.

After a partial repair, replace stale canonical blocker metadata atomically:

```bash
§BRAND_BINARY_NAME§ assess-blocked <task-id> --reason "<current blocker>" \
  --question "<current question>" [--question "<another current question>"] \
  --agent-id <orchestrator-id> --json
```

`--reason` and one to three repeatable `--question` values are required
together. With no replacement request, the command clears the previous
`repair_request`. A command-style replacement is all-or-nothing: provide
`--repair-operation`, `--repair-target`, `--repair-command`, one or more
`--repair-evidence` values, and one or more `--repair-validation` values
together. For a command-free declarative `apply-dependency-repair` replacement
that preserves `dependency_updates`, put the complete JSON request in a file
and pass `--repair-request-file <path>`; it cannot be combined with individual
`--repair-*` fields. These two replacement paths are mutually exclusive.

The note-only form,
`§BRAND_BINARY_NAME§ assess-blocked <task-id> --note "<assessment>"`, remains
history-only compatibility for a blocker whose canonical metadata is already
current. It does not replace reason, questions, or the repair request.
When the hold waits on existing unfinished tasks that the dependency direction
forbids as edges, add `--awaits <id>[,<id>]` to either form, naming all of
them: the task wakes once they have all merged or one fails, instead of on
generated descendants or partial progress, while other dependency, blocker,
human-note and the task's own changes still wake it. The command rejects a
self-wait, unknown, settled or failed IDs, and a wait that would deadlock. A
later assessment without `--awaits` keeps the set minus merged tasks within the
same blocked episode; `--clear-awaits` drops it.
After a full repair, use `§BRAND_BINARY_NAME§ unblock-task <task-id> --reason "..."`
instead; that guarded transition clears canonical blocker metadata. It returns
the task to its role-pair initial status, but claimability still depends on direct dependencies:
valid pending dependencies keep it dependency-held and unclaimable until every direct
dependency is `MERGED`.

#### Runtime inputs: BLOCKED at first claim

A task declaring `runtime_inputs` (live fixtures or credentials, see
[the protocol](../specs/protocols/runtime-inputs.md)) is normally BLOCKED at its
first doer claim until you record its instances: the reason reads
`runtime_input_unavailable: runtime_input_missing:<input-id>` and the question
gives the exact `provision --record` command. Record each input, then
`§BRAND_BINARY_NAME§ unblock-task <task-id> --reason "inputs recorded"`. Recording
them as soon as the plan's children exist avoids the block. A spent
`single_use` fixture blocks the next submission the same way
(`runtime_input_consumed`): record a fresh instance and unblock. Each refusal
also appends one `runtime_input_unavailable` anomaly per task and input. The
block raises `AWAITING HUMAN` with the same question.

If `§BRAND_BINARY_NAME§ retarget-dependency A old-dependency B --reason "..."
--json` would create a cycle, full candidate-state validation returns this safe
validation envelope:

```json
{
  "ok": false,
  "result": null,
  "error": {
    "code": "validation",
    "message": "retarget dependency rejected because the candidate state contains a dependency cycle",
    "details": {
      "operation": "retarget-dependency",
      "task_id": "A",
      "old_dependency": "old-dependency",
      "new_dependencies": ["B"],
      "phase": "candidate-state-validation",
      "cycle_path": ["A", "B", "C", "A"],
      "diagnostic_action": "retarget_dependency_rejected"
    }
  }
}
```

With `--json -v`, stdout contains exactly one JSON envelope and stderr contains only the classified safe message and details; the raw underlying error is not emitted. The ordered string-array `cycle_path` closes the cycle and identifies the edges to repair.

The candidate dependency, repair request, and task history remain unchanged, and no `retarget-dependency` success activity is recorded. The activity log instead records `retarget_dependency_rejected` with masked, bounded rejection evidence. In retry tracking, the supervisor attributes the failure to `retarget-dependency` and uses the envelope's `validation` code.

For legacy terminal dependency corruption, run exactly
`§BRAND_BINARY_NAME§ repair-superseded-dependencies <task-id> --reason <reason>`
as the orchestrator. The task must already be `SUPERSEDED` and contain at least
one downstream direct dependency. The operation removes every illegal edge in
one transaction, preserves legal dependencies and all other terminal metadata,
records task-history and activity-log audit evidence, and commits only after
full candidate-state validation. Failed candidates leave state unchanged;
post-commit activity-log failures are warnings. Never edit
`§BRAND_PROJECT_DIRNAME§/state.yaml` directly.

When passing a shell variable to `--reason`, always quote it:
`--reason "$reason"`. If an unquoted empty variable causes `--reason` to
consume the next token, §BRAND_NAME_TITLE§ rejects the value when that token is
a flag registered on the command. This guard intentionally does not reject
unknown flag-shaped prose, and a literal one-token reason matching a registered
flag or shorthand (for example `-C`) must be rewritten as descriptive prose.

**Important:** The supervisor claims tasks *before* starting the agent CLI. This avoids interactive permission prompts in non-interactive mode. Agents receive their assigned task in the bootstrap prompt and should NOT call claim commands directly.

See [Architecture Overview](../specs/architecture/overview.md) for detailed component descriptions.

### Configuring Claude Code

`§BRAND_BINARY_NAME§ init` creates the Claude Code configuration automatically:

**`.claude/settings.json`** — Permissions for Claude Code agents (§BRAND_NAME_TITLE§ CLI permissions shown, hooks, MCP servers).

The full template also pre-approves skills (code-review, testing, debugging, etc.), git read/write commands, build tools, shell utilities, and web access (WebFetch, WebSearch, LSP). See `internal/embedded/claude-settings.json` for the complete list.

> ️⚠️ To use Claude Code with your Claude subscription, make sure the ANTHROPIC_API_KEY environment variable is not set by default on a new shell start ([Claude support](https://support.claude.com/en/articles/12304248-managing-api-key-environment-variables-in-claude-code), not specific to §BRAND_NAME_TITLE§).

**Claude environment overrides:** Create a `claude.env` file at your project root
to inject environment variables into Claude CLI agent processes. The supervisor
reads this file automatically if it exists. Format: `KEY=VALUE`, one per line
(comments with `#`). See https://code.claude.com/docs/en/env-vars.

```bash
# claude.env — example
# Mitigate recent token usage spike, https://x.com/kunchenguid/status/2043511416448307378
CLAUDE_CODE_EFFORT_LEVEL=high
CLAUDE_CODE_DISABLE_ADAPTIVE_THINKING=1
CLAUDE_CODE_DISABLE_AUTO_MEMORY=1
CLAUDE_CODE_DISABLE_1M_CONTEXT=0
CLAUDE_AUTOCOMPACT_PCT_OVERRIDE=30
CLAUDE_CODE_SUBAGENT_MODEL=sonnet
§BRAND_ENV_PREFIX§_DISABLE_CLAUDE_SUBAGENTS=1
```

Rationale:
- High is probably the optimal reasoning effort - thoughtfulness without excessive token consumption.
- The new adaptive thinking contributed to the degradation of Opus performance since March 2026.
- Auto-memory is investment without return because Claude Code never considers it in practice.
- 1M context is too much - Claude's performance degrades much before hitting a fraction of it: either disable it or set an aggressive autocompact threshold.
- Use Sonnet for subagents in pairing.
- Subagents are useful in general to save context on the master session, but §BRAND_NAME_TITLE§'s contract is heavy, cannot be disabled for subagents, and §BRAND_NAME_TITLE§'s sessions are task bounded.

> **⚠️ Dev ecosystem tools must be allowed.** Agents run non-interactively — they cannot
> answer permission prompts. Any tool not listed in `permissions.allow` will silently fail
> or stall the agent. The default template pre-configures common ecosystems:
>
> | Ecosystem | Pre-configured tools |
> |-----------|---------------------|
> | Python | `uv`, `ruff`, `pytest`, `mypy`, `pip`, `pre-commit` |
> | Go | `go`, `make` |
> | Rust | `cargo`, `rustfmt`, `clippy-driver` |
> | Node.js | `node`, `npm`, `npx`, `yarn`, `pnpm`, `bun`, `eslint`, `prettier`, `tsc` |
>
> If your project uses tools not in this list, add them to `.claude/settings.json` before
> spawning agents. Run `/§BRAND_BINARY_NAME§-logs` after your first sprint to catch any remaining
> permission denials. Run `/context-engineering` when logs point to prompt bloat,
> missing context, or poor handoffs.

CLI commands (e.g., `§BRAND_BINARY_NAME§ add-task`) operate on `§BRAND_PROJECT_DIRNAME§/state.yaml` with proper locking. Agents use CLI commands via Bash with `--json` for structured output and never edit the blackboard directly.

The settings template is embedded into the binary. `§BRAND_BINARY_NAME§ init` writes the active copy to `.claude/settings.json` in the project directory.

### Analyzing Agent Logs

Agent logs are your primary diagnostic tool for understanding what agents actually did and where they got stuck. **Use `/§BRAND_BINARY_NAME§-logs` early and often** — it cross-correlates logs across agents, surfaces patterns that slow down the execution and increase token usage, and proposes actionable fixes. Use `/context-engineering` when the likely cause is prompt payload shape, context bloat, missing or duplicated context, cacheability, or weak handoff fit.

#### Identifying Frictions

Log analysis serves different purposes depending on where you are in your §BRAND_NAME_TITLE§ journey:

**New users — misconfiguration detection.** Most early failures come from setup issues, not agent logic. Common culprits: incomplete `AGENT_TOOLS.md` (missing tool permissions, wrong MCP server names), missing `GUARDRAILS.md` constraints, incorrect `--post-worktree-cmd`, or stale `~/§BRAND_GLOBAL_DIRNAME§/` files after an upgrade. Run `/§BRAND_BINARY_NAME§-logs` after your first sprint — it will flag permission denials, tool failures, and initialization errors that point straight to the misconfiguration.

**Seasoned users — regression and drift detection.** Once your setup is stable, log analysis shifts to catching new frictions: provider CLI updates that change output formats or break flags, context budget regressions from prompt growth, new tool failure patterns, or behavioral drift after contract changes. Run `/§BRAND_BINARY_NAME§-logs` when a previously-smooth pipeline starts producing unexpected checkpoints, rejections, or BLOCKED tasks.

In both cases, the pattern is the same: run the analysis, read the friction report, fix the root cause, re-run. Logs are cheap; debugging blind is expensive. When `/§BRAND_BINARY_NAME§-logs` shows token pressure, repeated broad searches, or handoff/rejection patterns, follow with `/context-engineering` to inspect the paired `§BRAND_PROJECT_DIRNAME§/agent-prompts/` and `§BRAND_PROJECT_DIRNAME§/agent-outputs/` evidence.

#### Log Format

Logs are captured by default (disable with `--no-log`) as incrementally written NDJSON files (one JSON object per line) from `claude --verbose --output-format stream-json`. Two formats exist depending on the agent role:

| Format | First event | Seen in | Token detail |
|--------|-------------|---------|--------------|
| **Rich** | `type: system` | Orchestrator | Per-API-call breakdown (input, cache, output) |
| **Sparse** | `type: thread.started` | All doer and reviewer roles | Aggregate only (`turn.completed`) |

Both analysis tools auto-detect the format.

**LLM-assisted analysis** — use a coding agent to cross-correlate logs, diagnose patterns and propose fixes:

```
/§BRAND_BINARY_NAME§-logs
```

This works with any coding agent (Claude Code, Codex, etc.) in pairing mode. The agent runs the analyzer, reads the reports, correlates errors across agents, and suggests actionable fixes.

For prompt/context-specific diagnosis, run:

```
/context-engineering
```

That skill pairs prompts and outputs by role and timestamp, then audits context quality, cacheability, load-on-demand opportunities, tool-output pressure, and cross-agent handoff fit. Its corpus indexer supports both Claude rich stream-json logs and Codex sparse `item.completed` logs.

**CLI analyzer** (`~/§BRAND_GLOBAL_DIRNAME§/skills/§BRAND_BINARY_NAME§-logs/scripts/analyze-log.py`) — stdlib-only Python 3.12+, for batch/CI use:

```bash
# Single file
python3 ~/§BRAND_GLOBAL_DIRNAME§/skills/§BRAND_BINARY_NAME§-logs/scripts/analyze-log.py §BRAND_PROJECT_DIRNAME§/agent-outputs/orchestrator-1-*.txt

# Multiple files
python3 ~/§BRAND_GLOBAL_DIRNAME§/skills/§BRAND_BINARY_NAME§-logs/scripts/analyze-log.py §BRAND_PROJECT_DIRNAME§/agent-outputs/*.txt
```

Report sections: session header, token summary (fresh/cached/output, cache hit rate), content breakdown by type (chars, estimated tokens, share %), top 10 items by size, tool call frequency. Rich format adds per-turn context growth and cost breakdown.

**Browser analyzer** (`§BRAND_BINARY_NAME§-session-analyzer.html`) — drag-and-drop, visual charts:

```bash
open ~/§BRAND_GLOBAL_DIRNAME§/skills/§BRAND_BINARY_NAME§-logs/tools/§BRAND_BINARY_NAME§-session-analyzer.html   # or xdg-open on Linux
```

Drop one or more log files. Produces the same analysis with bar charts for content breakdown and context growth.

**Raw inspection** with `jq` (no dependencies):

```bash
# Sparse format: extract items
jq -c 'select(.item) | .item | {type, text, command, tool, usage}
  | with_entries(select(.value != null))' §BRAND_PROJECT_DIRNAME§/agent-outputs/coder-1-*.txt

# Rich format: extract token usage per API call
jq -c 'select(.type == "assistant") | {id: .message.id, usage: .message.usage}' \
  §BRAND_PROJECT_DIRNAME§/agent-outputs/orchestrator-1-*.txt
```

**Interactive diagnosis** — open a regular coding agent session (`claude`, `codex`, etc.) in the project directory. It can read `§BRAND_PROJECT_DIRNAME§/state.yaml`, agent logs, and prompts — everything needed to diagnose issues interactively. The `/§BRAND_BINARY_NAME§-logs` and `/context-engineering` skills work this way.

### Submit, Await Verdict, Handle Result

Doer agents (coders, planners, writers) use a blocking workflow for review cycles:

1. `§BRAND_BINARY_NAME§ submit-for-review <task-id> --agent-id <agent-id> --json` — submit completed work
2. `§BRAND_BINARY_NAME§ await-verdict <task-id> --agent-id <agent-id> --json` — wait for the reviewer within the remaining overall budget; one foreground call lasts at most 100 seconds
3. Handle verdict:
  - **POLL**: Call `await-verdict` again in the foreground with the smaller returned `timeout_seconds`
  - **REJECTED**: Fix issues, resubmit (session stays alive — no cold restart)
  - **TIMEOUT**: The overall budget is exhausted; stop waiting and exit normally
  - **APPROVED** / **NEW_ATTEMPT** / **ABORTED**: Exit normally

`--timeout-seconds` is the remaining overall budget, not the duration of one blocking call. This reduces per-rejection overhead from ~47s (cold restart) to near-zero. The call is also iteration-budget-aware — it refuses if the iteration limit would be exceeded on rejection.

### Review, Reject, Await Resubmission

Reviewer agents use a blocking workflow after non-terminal rejections:

1. `§BRAND_BINARY_NAME§ submit-verdict <task-id> REJECTED --review-commit <full-reviewed-sha> --agent-id <agent-id> --reason <feedback> --json` — issue the rejection
2. `§BRAND_BINARY_NAME§ await-resubmission <task-id> --agent-id <agent-id> --json` — wait for the doer within the remaining overall budget; one foreground call lasts at most 100 seconds
3. Handle result:
  - **POLL**: Call `await-resubmission` again in the foreground with the smaller returned `timeout_seconds`
  - **RESUBMITTED**: Review the new changes and pass the returned `review_commit` in the next verdict (session stays alive — no cold restart)
  - **TIMEOUT**: The overall budget is exhausted; stop waiting and exit normally
  - **TERMINAL** / **ABORTED**: Exit normally

`--timeout-seconds` has the same remaining-budget meaning as it does for `await-verdict`. This reduces per-rejection overhead from ~47s (cold restart) to near-zero for reviewers. Do not call after terminal rejections (`EscalatedToBlocked` or `NewAttemptTriggered`).

Generation-fenced substantive verdicts remain available as quarantined evidence
without gaining task or quorum authority. A conflicting same-boundary approval
or merge requires an authorized orchestrator's justified reconciliation.
Existing scripts must now pass the full SHA they reviewed. See
[quarantine recovery](SUPPORT.md#quarantined-verdicts-and-conflicting-approval)
for disposition semantics, automatic frozen-role capability migration, and
post-merge handling.

### Differences from Pairing Mode

| Aspect | Pairing Mode | Multi-Agent Mode |
|--------|--------------|------------------|
| Approval | Human approves | Peer agent approves |
| Gates | Approval request → wait | Checkpoint before the first edit of each iteration → proceed |
| Communication | Conversation | Blackboard |
| Iteration | Human feedback | Reviewer agent feedback |
| Debugging | Debugging skill | Log anomaly, BLOCKED |
| Magic Phrases | Active | Not applicable |
| Session Init | Greet user | Silent execution |

### Supervisor Circuit Breaker

The supervisor automatically handles these conditions (transparent to agents):

| Condition | Action |
|-----------|--------|
| Agent crash loop (3× in 5min) | Supervisor stops the agent |
| Blackboard validation fails | All agents pause |
| Submit/merge integration branch conflict | Task set to INTEGRATION_FAILED |
| Unblock-time `--rebase-on` conflict | Task remains BLOCKED with fresh repair metadata |
| Circuit-breaker pattern detected in anomalies | Set mode to `CIRCUIT_BREAKER_TRIPPED`, create sprint `CHECKPOINT`, write reports |
