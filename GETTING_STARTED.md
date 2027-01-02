# Getting Started with Liza

This guide is the first-run path for installing Liza, setting up the global
contract files, activating a project, and choosing Pairing or Multi-Agent mode.

## Requirements

- Linux, macOS, or Windows (experimental).
- On Windows (experimental): **native Windows 11 ARM64 or x64 only**. WSL1 and
  WSL2 are not supported — install and run on the Windows side, not inside a
  WSL distribution. Git for Windows is required, with its `bash.exe` on PATH
  ahead of the WSL launcher in `system32`. The installed hooks are POSIX shell
  scripts and run through Git Bash; the WSL launcher cannot reach `C:/...`
  paths, so it is not a substitute. Symlink creation also needs either
  Developer Mode or an elevated shell, see
  [Troubleshooting](support-docs/TROUBLESHOOTING.md#symlink-creation-fails-on-windows).
- On Windows, interactive paths require a real terminal — conhost, Windows
  Terminal, or an interactive PowerShell session. The TUI and guided CLI
  selection cannot run with redirected stdin; use a terminal window, not a
  piped or non-interactive shell.
- Git 2.38+: merges and worktree checks run `git merge-tree --write-tree`, which
  older versions lack. Ubuntu 22.04 ships an older Git; upgrade it from the
  `ppa:git-core/ppa` archive.
- A supported coding agent CLI: Claude Code, Codex, OpenCode, Kimi, Mistral,
  or Gemini.
  Claude and Codex are the recommended providers.
- `ripgrep` (`rg`), used by contracts and skills as the default code search
  tool.
- Go 1.25.5+ only when building from source. Pre-built binaries are available
  through `install.sh`.

## Install Liza

Quick install for the latest release on macOS/Linux:

```bash
curl -fsSL https://raw.githubusercontent.com/liza-mas/liza/main/install.sh | bash
```

On Windows, from PowerShell:

```powershell
irm https://raw.githubusercontent.com/liza-mas/liza/main/install.ps1 | iex
```

The installer adds its install directory to your user PATH exactly once,
keeping existing `%VARIABLE%` entries unexpanded, and to the current session,
so the binary resolves right away and in new terminals. Rerunning it is safe.

Install options:

```bash
# Specific version
curl -fsSL https://raw.githubusercontent.com/liza-mas/liza/main/install.sh | VERSION=v1.0.0 bash

# Build from a branch, requires Go and make
curl -fsSL https://raw.githubusercontent.com/liza-mas/liza/main/install.sh | BRANCH=main bash

# Custom install directory
curl -fsSL https://raw.githubusercontent.com/liza-mas/liza/main/install.sh | INSTALL_DIR=~/.local/bin bash
```

From a local clone:

```bash
git clone https://github.com/liza-mas/liza.git
cd liza
make install
```

Verify the binary:

```bash
liza version
```

## Global Setup

Run setup once per machine:

```bash
liza setup
```

Bare `liza setup` writes contracts, skills, support docs, default pipeline
configuration, and the default `AGENT_TOOLS.md` to `~/.liza/`.

Provider flags add provider-specific integrations in the user's CLI config
directories. For Claude, Codex, OpenCode, and Gemini, setup creates skill
symlinks under `~/.claude/skills/`, `~/.codex/skills/`,
`~/.config/opencode/skills/`, or `~/.gemini/skills/` pointing to
`~/.liza/skills/`. `--cursor` is a convenience shortcut for the Claude and Codex
global setup Cursor relies on; it does not write Cursor project rules or MCP
configuration. Mistral/Vibe also gets its prompt link under `~/.vibe/prompts/`.
Catalog-backed providers use repeatable `--provider <id>` without requiring a
new Liza binary. Project hooks, Cursor project activation, and runtime provider
settings are handled by `liza init`:

```bash
liza setup --cursor
liza setup --claude --codex
liza setup --claude --codex --opencode --gemini --mistral
liza setup --provider qwen
liza setup --provider devin
```

Use `--force` after an upgrade when you want to refresh existing global files;
combine it with `--yes` to accept overwrite prompts non-interactively. `--yes`
also accepts provider symlink replacement prompts. Use `--agent-tools` if you
maintain your own tool contract:

```bash
liza setup --agent-tools ~/my-agent-tools.md
```

Then, in each repository you initialized, refresh the files `init` installed
there: the hook scripts of each agent whose hook config registers the Liza gate,
and the `system-prompts/` files when the project uses system-prompt mode. In
the settings and hook configs `init` wrote, it removes allow rules a release
retired, registers new hooks and updates release entries you have not edited;
it adds no allow rule and keeps your own entries, a hook you removed stays out
and one you edited is kept. It names every change, leaves a symlinked script or
config alone, and writes nothing in a repository `init` never prepared:

```bash
liza refresh-project
```

## Customize Agent Tools

**️️️⚠ Do not skip `AGENT_TOOLS.md` customization before a serious run.**

Agents treat `~/.liza/AGENT_TOOLS.md` as their operational tool contract. If it
names tools you do not have, or routes agents to tools that are wrong for your
environment, agents will waste turns, bloat context, and make weaker decisions.

Review the installed file against your actual MCP servers, CLI tools, and editor
integrations. The detailed guide is
[Customizing AGENT_TOOLS.md](support-docs/CUSTOMIZING_AGENT_TOOLS.md).

The default `AGENT_TOOLS.md` references optional tools. Before running agents,
either install the CLI tools you intend agents to use or remove/adapt the
corresponding guidance. Leaving instructions for missing tools is not harmless:
agents will follow the contract, spend turns on unavailable commands or MCP
servers, and then recover noisily.

Use `liza toolchain` to install and configure the local no-secret CLI tools:

```bash
liza toolchain install --profile balanced --yes
liza toolchain configure --profile balanced --write-shell-profile
```

Use `liza toolchain doctor` to verify the selected profile. MCP/provider tools
such as postgres, filesystem, context7, Ref, fetch, Perplexity, DeepWiki, and
Morph are reported as manual capabilities; configure those in the active
provider or MCP host.

See [Liza Toolchain](support-docs/TOOLCHAIN.md) for profiles, include/exclude
flags, and project activation.

`bash-policy` is the optional (installed by toolchain --profile balanced)
standalone command-policy layer for agent shell use. When
`LIZA_ENABLE_BASH_POLICY=1` is set before `liza init`, Liza writes
`.bash-policy.yaml`, then delegates to the installed `bash-policy` CLI to
install and activate provider-aware bash hooks for the selected providers. Init
warns and continues if the executable is missing or setup fails. For the full
setup, activation, tuning, and
update lifecycle, see the
[bash-policy configuration guide](https://github.com/liza-mas/bash-policy/blob/main/docs/CONFIGURATION.md).

If you keep the default SCIP guidance, install `scip-search` plus the language
indexers for the stacks you want Liza to index. Installing `scip-search` alone
is not enough:

```bash
liza toolchain install --profile balanced --yes
liza toolchain doctor --tool scip-search
```

For manual installs and source-build fallbacks, see
[Liza Toolchain](support-docs/TOOLCHAIN.md#install-fallbacks).

Enable SCIP before project init when you want Liza to generate indexes:

```bash
export LIZA_ENABLE_SCIP_SEARCH=1
liza init --spec goal.md --scip-search go --scip-search typescript --scip-search python
```

Omit `--scip-search ...` to let Liza autodetect supported languages from
tracked files. In monorepos, start with explicit languages and see the
[Configuration Reference](support-docs/CONFIGURATION.md#scip-search-configscip_search)
for `--scip-search-plan`.

## Initialize a Project

Run `liza init` in each repository where you want Liza contract activation:

```bash
liza init
```

The interactive wizard walks through mode selection, provider selection, and
project-local activation. You can also pass provider flags explicitly:

```bash
liza init --claude --codex
liza init --cursor
liza init --opencode
```

`liza init` activates contract discovery, installs project-local hooks/settings
for selected providers, and creates Liza project state when a goal is supplied.

For Claude, this writes project-local `.claude/settings.json` and `.claude/hooks/`.
For Codex, it writes project-local `.codex/` hooks and updates global
`~/.codex/config.toml` with the project and `.git` writable roots. Cursor init
includes the Claude and Codex project setup Cursor relies on. For GitHub
Copilot CLI, it writes `.github/hooks/liza.json` plus shared hook scripts under
`.copilot/hooks/`. Claude, Codex,
OpenCode, Gemini, Qwen, and GitHub Copilot CLI prefer their documented global
instruction files, including `CLAUDE_CONFIG_DIR`, `CODEX_HOME`,
`XDG_CONFIG_HOME`, `QWEN_HOME`, and `COPILOT_HOME` overrides. Because Qwen
resolves relative `QWEN_HOME` values from each process's current working
directory, Liza retains the repo `QWEN.md` for those values; absolute and
`~`-based values use global-first activation.
Cursor remains repo-local through `AGENTS.md`; Kimi and Devin also retain
repo-local activation because no supported global instruction file is declared.
OpenCode activation does not install Codex hooks or settings.

Liza never overwrites user-owned contract files. If a preferred global path is
occupied, initialization retains or creates the provider's repo contract. A
managed repo link is removed only after the active global link is verified.

### Contracts in the system prompt

Without it, every agent session reads the contracts (about 70 KB) with tool
calls before it can work, and the `enforce-init.sh` hook enforces it. With the
contracts in the CLI system prompt, sessions skip the read turns and
multi-agent sessions share an identical, cacheable prompt prefix. See
[ADR-0236](specs/architecture/ADR/0236-opt-in-contracts-in-the-cli-system-prompt.md)
and [ADR-0253](specs/architecture/ADR/0253-lane-contracts-in-the-system-prompt-by-default.md).

Multi-agent lanes on `claude`, and on `codex` outside Windows, get the
contracts this way by default. The command opts a project in for every mode
file, pairing included (re-run to refresh, `--dry-run` to preview), or opts it
out:

```bash
liza use-system-prompt
liza use-system-prompt --revert   # back to forced reads, lanes included
```

What happens depends on the session:

| Session | Default | After `use-system-prompt` | After `--revert` |
|---------|---------|---------------------------|------------------|
| Multi-agent on `claude` | Contracts injected, and `subagent.md` into a headless lane's subagents | Same | Forced reads |
| Multi-agent on `codex` (Linux, macOS) | Contracts injected (see Codex limits) | Same | Forced reads |
| Multi-agent on `codex` (Windows), ACPX, other providers | Forced reads | Forced reads | Forced reads |
| Pairing on `claude` | Forced reads | Forced reads unless you start the session as shown below | Forced reads |
| Pairing on `codex` | Forced reads | Forced reads | Forced reads |

Without the marker, a lane falls back to forced reads, without failing, when
the contracts do not build, when Codex's do not fit in one argument, when
they would collide with instructions you already give the CLI, or when the
provider's installed `enforce-init.sh`/`session-context.sh` predates the bypass (`liza refresh-project` updates them). After `use-system-prompt`,
those cases fail the launch with an error instead, except a collision: the
limits below say which side wins.

**Pairing on Claude.** Claude has no settings key that appends to the system
prompt, so start the session yourself:

```bash
LIZA_SYSTEM_PROMPT_CONTRACTS=1 claude --append-system-prompt-file .liza/system-prompts/pairing.md
```

The variable tells the hooks the contracts are already loaded; `liza` sets it
for the agents it launches. Set it on that command line only, never export it:
a session that has it without `pairing.md` skips the reads and runs without the
pairing contract. Unlike the multi-agent file, `pairing.md` is not rebuilt at
launch: when one of its sources changed since it was built (an installed contract,
your collaboration letter, `GUARDRAILS.md`, `REPOSITORY.md` or `docs/USAGE.md`),
session start names those files and tells the agent to read them; a project
document deleted since is named for the agent to disregard. Re-run
`liza use-system-prompt` or `liza refresh-project` to rebuild it.

**Codex limits.** The contracts travel as one command-line argument. Past the
128 KiB Linux argument limit, a lane falls back to forced reads, or fails with a
clear error in an opted-in project (keep `GUARDRAILS.md` lean, or revert).
Codex keeps a single `developer_instructions` value. A lane therefore falls back
to forced reads when `~/.codex/config.toml` (or `$CODEX_HOME`) or the project's
`.codex/config.toml` sets one; in an opted-in project the contracts replace it.
When `agent_tools` arguments set one, a lane falls back too, and an opted-in
project fails to launch. Liza does not read a file selected with `--profile`, or
a `CODEX_HOME` set only in `codex.env`: the contracts replace a value set there.

**Claude limits.** Claude keeps only the last `--append-system-prompt-file`. When
`agent_tools` arguments pass one, or its subagent counterpart, a lane falls back
to forced reads; in an opted-in project the contracts replace it. The
injected flags need Claude Code 2.1.267 or newer, the version headless lanes
already require. Interactive lanes do not check it: an older CLI can reject the
flags, so update it or run `--revert`.

**What the command writes.** `.liza/system-prompts/{multi_agent,pairing,subagent}.md`,
built verbatim from the installed contracts (except `CORE.md`, which your CLI
already loads through its contract link) and the project `GUARDRAILS.md`
(plus `REPOSITORY.md`/`docs/USAGE.md` for pairing), and the marker
`.liza/system-prompt-mode.json`; it removes the opt-out
`.liza/do-not-use-system-prompt` that `--revert` writes. `liza init`
deletes the marker with the rest of `.liza/` but keeps the opt-out;
`liza cleanup` deletes both. Lanes build
`multi_agent.md` at launch, marker or not, and headless Claude lanes also
`subagent.md`. It does not edit `.claude/settings.json` or
`.codex/hooks.json`; it refreshes installed `enforce-init.sh`/`session-context.sh`
scripts that predate the bypass, except one that is a symlink or in a linked
directory, which it names and leaves alone. Each file's header gives the contracts the
weight of files read at session start: they do not outrank your own
`CLAUDE.md`/`AGENTS.md`. `subagent.md` reaches Claude lane subagents through
`--append-subagent-system-prompt-file` in headless (`-p`) lanes; a fork, which
reuses its parent's prompt, and subagents of interactive or pairing sessions
read the subagent contracts instead.

## Manual Provider Notes

Claude and Codex are the recommended providers. OpenCode is supported through
`opencode run` for headless agents; ACP server integrations should invoke
OpenCode as `opencode acp`. `liza setup` and `liza init` handle the normal Liza
activation paths. OpenCode support
requires both `liza setup --opencode` and `liza init --opencode`; init also
installs Liza's managed `.opencode/tools/exec.ts` compatibility tool so
OpenCode agents have a simple shell/file-operation tool with tolerant optional
arguments.

When using Groq-backed OpenCode models, prefer a stable tool-calling model such
as Llama 3.3 70B over GPT-OSS 120B until Harmony/tool-call behavior is proven
reliable in this path. Verify the selected model against your real Liza flow.

Gemini and Mistral have weaker instruction-following compatibility than Claude
and Codex. They are not recommended as primary Liza providers. When using them,
verify activation by starting the provider and prompting explicitly that it must
follow the contract.

For Gemini, add `~/.liza` to `~/.gemini/settings.json`:

```json
{
  "context": {
    "includeDirectories": [
      "~/.liza"
    ]
  }
}
```

Mistral through the Vibe CLI may require a filesystem MCP server in
`~/.vibe/config.toml` so it can read `~/.liza` and your workspace:

```toml
[[mcp_servers]]
name = "filesystem"
transport = "stdio"
command = "npx"
args = ["-y", "@modelcontextprotocol/server-filesystem", "/home/<USER>/.vibe", "/home/<USER>/Workspace", "/home/<USER>/.liza"]
```

Kimi can be used through Claude CLI once Claude setup is in place. Create a
local `kimi` wrapper adapted to your credential storage and model settings:

```bash
cat > ~/.local/bin/kimi <<'EOF'
#!/bin/bash
source ~/.llm-credentials
ANTHROPIC_BASE_URL=https://api.kimi.com/coding/ ANTHROPIC_API_KEY=$KIMI_API_KEY ANTHROPIC_MODEL='kimi-k2.5' claude "$@"
EOF
chmod +x ~/.local/bin/kimi
```

Then run `kimi`. It uses Claude's config automatically.

For the detailed files and settings that `liza setup` and `liza init` write, see
[Configuration Reference](support-docs/CONFIGURATION.md).

## Choose a Mode

**Pairing mode** is the fastest way to experience the contract. Start your CLI
session in the initialized project and greet the agent. The session should select
Pairing mode automatically, read the contract files, and show the hello
protocol.

Pairing needs only `liza setup` and a bare `liza init`. `liza init --spec`,
`liza tui` and `liza status` belong to Multi-Agent mode.

Use [Pairing Usage](support-docs/USAGE_PAIRING.md) for the first task cycle,
collaboration modes, approval gates, steering tools, and safety model.

**Plan work in Pairing.** You can break an objective into an implementation
plan without starting Multi-Agent or Adversarial Pairing mode. For example:

> Help me break this objective into ordered steps, with dependencies, open
> questions, and a success criterion for each step. Don't implement yet.

Use the [goal-writing skill](skills/goal-writing/SKILL.md) when you need to
clarify the objective and produce an input specification. To stress-test an
existing plan, ask to switch to
[Challenger](support-docs/USAGE_PAIRING.md#challenger). These are distinct from
planning the implementation steps, which you can request directly in Pairing.

**Adversarial Pairing** adds reviewer agents to Pairing mode without launching
the full autonomous system. Use it for higher-stakes work that benefits from a
doer/reviewer blackboard loop. See
[Adversarial Pairing](support-docs/ADVERSARIAL_PAIRING.md).

**Multi-Agent mode** runs an autonomous spec-to-code pipeline. It starts from a
goal document you write; no example spec is installed. `specs/vision.md` below
is only an example path. To write it step by step, ask a Pairing session to use
the [goal-writing skill](skills/goal-writing/SKILL.md). It only activates when
named. See also [How to Produce a Goal](support-docs/how-to-produce-a-goal.md).

### Before Your First Multi-Agent Run

- **Commit the spec and `.pre-commit-config.yaml`.** Init requires both;
  the pre-commit configuration must also exist on the configured integration
  branch if that branch already exists, and the `pre-commit` executable must be
  on PATH (the toolchain installer can provide it). Commit other files agents need, too:
  task worktrees are created from the integration branch, so they do not inherit
  uncommitted changes in your working directory.
- **Configure worktree setup when needed.** Fresh worktrees do not contain your
  installed dependencies or generated build artifacts. Pass
  `--post-worktree-cmd "<your setup command>"` to init; for example, `npm ci`
  for an npm project with a lockfile. Automatic detection covers supported Node
  layouts, so check the suggested command. Empty repositories can start without
  one and configure it after scaffolding. See
  [Worktree Setup](support-docs/CONFIGURATION.md#worktree-setup-post_worktree_cmd).
- **Let agents check validation tools before claiming work.** If your agent
  CLIs run validation commands locally, pass `--validation-execution local`
  to init (or answer `y` at its prompt). Code planners then declare what each
  validation command needs, and an agent missing a tool is refused the claim,
  with an alert, instead of discovering the gap after finishing the work. See
  [Validation execution prerequisites](support-docs/CONFIGURATION.md#validation-execution-prerequisites).
- **Fill in `GUARDRAILS.md`.** Project activation creates an empty template.
  Add and commit project constraints before launching agents, such as required
  validation commands, compatibility requirements, and architectural boundaries.
- **Allow the tools your project needs.** Agents run non-interactively and
  cannot answer permission prompts. Check the selected provider's permissions;
  for Claude, add any missing build/test tools to `.claude/settings.json`.
  Naming a tool in `AGENT_TOOLS.md` does not grant permission to execute it.

Choose an entry point that matches your input: `general-objective` starts with
epics and user stories, `functional-spec` starts with architecture, and
`technical-spec` starts with code planning. Pass `--entry-point <name>` to init,
or omit it to let the orchestrator classify the document. Before init, run the
[check-liza-input-readiness skill](skills/check-liza-input-readiness/SKILL.md)
in a Pairing session to confirm the document is ready for that entry point. See
[Pipeline & Entry Points](support-docs/USAGE_MULTI_AGENTS.md#pipeline--entry-points).

After preparing the files above, initialize the run:

```bash
git add specs/vision.md .pre-commit-config.yaml GUARDRAILS.md
git commit -m "docs: prepare first multi-agent run"
liza init "Project goal" --spec specs/vision.md
```

Before opening the multi-agent console, choose the provider defaults. Agents
fall back to `claude` when no CLI is configured; provider activation alone does
not select the runtime default. For example, to use OpenCode for all roles,
set these variables in the shell that will launch the TUI and agents:

```bash
export LIZA_DEFAULT_DOER_CLI=opencode
export LIZA_DEFAULT_REVIEWER_CLI=opencode
```

`LIZA_DEFAULT_DOER_CLI` applies to doers and the orchestrator;
`LIZA_DEFAULT_REVIEWER_CLI` applies to reviewers. You can choose different
providers for the two groups. An explicit `--cli`, a role entry in `.liza/models.yaml`, a selected profile's
CLI, or the corresponding role-specific default in project state takes
precedence over these environment variables. See
[CLI selection](support-docs/USAGE_MULTI_AGENTS.md) for details.

Set the exports before starting the TUI or agent processes: changing them in
another shell does not update an already-running process's environment.

Then open the multi-agent console from that shell:

```bash
liza tui
```

`liza tui` reads the project state that `liza init --spec` creates. Without it,
the TUI fails with `failed to initialize TUI: no such file or directory`.

After the TUI opens, press `s` and spawn `orchestrator` first. Other roles are
auto-spawned, and the TUI restarts a missing orchestrator after 60 seconds.

Alongside the TUI, open a separate Pairing-mode coding-agent session in the
project and invoke the [operator skill](skills/liza-operator/SKILL.md). Keep
that session running to supervise progress, intervene on concerns, and record
operational issues.

You can ask the operator anything at any point: "Why is this task blocked?",
"What should I review here?", "I closed a terminal; what now?", or "Help me
change direction." It is your ongoing conversation partner throughout the run.
You do not need to know the right command or wait for a checkpoint to ask.

### What to Expect While It Runs

The TUI automatically spawns missing agents as work becomes claimable; keep it
running after starting the orchestrator. Use `liza status` to inspect progress.

**At your first CHECKPOINT.** A checkpoint requests human review; it does not
necessarily indicate a failure. Read the checkpoint reason and referenced
planning artifacts. In your Pairing session, invoke
[checkpoint-summary](skills/checkpoint-summary/SKILL.md) for a digest of agent
decisions, open points, and risks; it walks you through each open decision.
Resume only once they are answered: agents proceed on whatever stays open.
For a planning checkpoint, check:

- Does the proposed work match your goal and exclusions?
- Are requirements missing or assumptions still unresolved?
- Are the proposed steps, dependencies, and acceptance criteria sensible?

If satisfied, press `r` in the TUI or run `liza resume`. If changes are needed,
ask your operator session to help amend the plan and replan before continuing;
see [Replanning at Checkpoint](support-docs/USAGE_MULTI_AGENTS.md#replanning-at-checkpoint).
Completing a sprint and advancing to the next can require two resume actions;
see [Running Multiple Sprints](support-docs/USAGE_MULTI_AGENTS.md#running-multiple-sprints).

Press `p` or run `liza pause` to pause work while keeping agents alive, then
resume when ready. Keep manual checkpoints for your first run. Once comfortable
with the review flow, `y` toggles auto-resume; an explicit pause is never
auto-resumed.

**If you close a terminal.** From the project directory, reopen the dashboard
with `liza tui`. This shows the run's current state; it does not restore the
closed terminal's conversation. Once reopened, the TUI restarts a missing
orchestrator after 60 seconds; press `s` and select `orchestrator` to restart it sooner.

When logging is enabled, saved agent output is under `.liza/agent-outputs/`:
CLI-backed agents write stdout to `.txt` files and stderr to `.err` files.
Logging is disabled with `--no-log` or `-i`. See
[Analyzing Agent Logs](support-docs/USAGE_MULTI_AGENTS.md#analyzing-agent-logs)
to inspect what happened before the terminal closed.

Approved task work merges into the configured integration branch (`integration`
by default). Inspect it with `git log integration --oneline`, substituting your
branch name if different. Publishing commits and opening remote pull requests
are operator-owned steps.

Read [Multi-Agent Usage](support-docs/USAGE_MULTI_AGENTS.md) before running a
multi-agent pipeline. Liza is a complex system, and the usage guide explains
roles, checkpoints, worktrees, TUI controls, and review flow.

Analyze logs after the first sprint, or earlier if progress stalls or agents
repeatedly fail. Repeat the analysis when the run finishes before starting the
next one. From the same Pairing session, invoke the
[liza-logs skill](skills/liza-logs/SKILL.md) to find operational friction —
repeated review cycles, blocked or superseded tasks, tool and permission
failures, setup problems — written to `.liza/log-analysis.md`. Then invoke the
[context-engineering skill](skills/context-engineering/SKILL.md) to judge
whether prompt and context design caused or amplified what the first report
found, written to `.liza/context-engineering.md`. The two are complementary:
the first says what went wrong, the second says whether the agents were given
the right information to avoid it.

Fixing what those reports identify is usually cheaper than absorbing the same
friction again. Every run pays for its frictions in tokens and wall time, and
most recur until something changes in a contract, skill, prompt template, or
project setup.

## Common First Commands

Pairing:

```bash
liza setup --claude --codex
liza setup --opencode
liza setup --agent-tools ~/my-agent-tools.md
liza init --claude --codex --yes
liza init --cursor
liza init --opencode
```

Multi-Agent, after completing the first-run checklist above:

```bash
liza init "Project goal" --spec specs/vision.md
liza tui
liza validate
liza status
```

## Next Reading

- [Pairing Usage](support-docs/USAGE_PAIRING.md)
- [Adversarial Pairing](support-docs/ADVERSARIAL_PAIRING.md)
- [Multi-Agent Usage](support-docs/USAGE_MULTI_AGENTS.md)
- [Run Skills and Reports](support-docs/USAGE_MULTI_AGENTS.md#run-skills-and-reports)
- [Configuration Reference](support-docs/CONFIGURATION.md)
- [Troubleshooting](support-docs/TROUBLESHOOTING.md)
- [Recipes](docs/RECIPES.md)
- [Demo](docs/DEMO.md)
