# Configuration Reference

System configuration, tuning parameters, and environment variables.

## Global Setup (`§BRAND_BINARY_NAME§ setup`)

`§BRAND_BINARY_NAME§ setup` writes §BRAND_NAME_TITLE§'s global support files to `~/§BRAND_GLOBAL_DIRNAME§/`:

- `CORE.md`, `PAIRING_MODE.md`, `MULTI_AGENT_MODE.md`, and other contract files
- `AGENT_TOOLS.md`
- `COLLABORATION_CONTINUITY.md`
- default `pipeline.yaml`
- `skills/`
- `support-docs/`

Bare `§BRAND_BINARY_NAME§ setup` is the default global install path. It does not require a
provider flag. Provider flags add provider-specific integrations in the user's
CLI config directories. For Claude, Codex, OpenCode, and Gemini, setup creates
skill symlinks under `~/.claude/skills/`, `~/.codex/skills/`,
`~/.config/opencode/skills/`, or `~/.gemini/skills/` pointing to
`~/§BRAND_GLOBAL_DIRNAME§/skills/`. `--cursor` is a convenience shortcut for the
Claude and Codex global setup Cursor relies on; it does not write Cursor project
rules or MCP configuration. Mistral/Vibe also gets its prompt link under
`~/.vibe/prompts/`. Project hooks, Cursor project activation, and runtime
provider settings are handled by `§BRAND_BINARY_NAME§ init`. Built-in shortcut
flags remain supported; catalog providers use repeatable `--provider <id>`:

```bash
§BRAND_BINARY_NAME§ setup --claude
§BRAND_BINARY_NAME§ setup --codex
§BRAND_BINARY_NAME§ setup --cursor
§BRAND_BINARY_NAME§ setup --opencode
§BRAND_BINARY_NAME§ setup --gemini
§BRAND_BINARY_NAME§ setup --mistral
§BRAND_BINARY_NAME§ setup --provider qwen
```

Use `--force` to refresh existing global files after an upgrade; combine it
with `--yes` to accept overwrite prompts non-interactively. `--yes` also
accepts provider symlink replacement prompts. Use `--agent-tools <path>` to
install a custom `AGENT_TOOLS.md` instead of the embedded default.

When setup cannot create a provider link because a regular file or directory
holds the path, it warns, goes on, and exits **4** instead of 0. The same
applies to `init`; see [Outcome checks](#outcome-checks-and-exit-codes).

## Outcome Checks and Exit Codes

`§BRAND_BINARY_NAME§ init` and `§BRAND_BINARY_NAME§ setup` exit 0 when everything requested was
applied, **4** when they completed but left something not applied (a contract
active elsewhere than requested, an asset or provider link they could not
write), and 1 on a hard failure. Warnings stay on stderr.

With `--json`, stdout carries a single JSON envelope whose `result.checks`
lists one check per item, with `id`, `status` (`ok`, `missing`, `failed`,
`manual`), `severity`, and, when relevant, `provider`, `path`, `message` and
`fix`. The human output of the run goes to stderr. `--json` needs a description
or a provider flag: the interactive wizard has no JSON mode.

```bash
§BRAND_BINARY_NAME§ init --claude --yes --json
§BRAND_BINARY_NAME§ setup --yes --claude --json
```

`toolchain configure --project --agents` reports its activation the same way.
`toolchain doctor --json` emits the same check shape (`toolchain.<tool-id>`)
but always exits 0.

## Update Preferences

Interactive update preferences live in `~/§BRAND_GLOBAL_DIRNAME§/update.json`. Explicit
`--check-update` and `--update-channel` flags persist there so future
interactive `§BRAND_BINARY_NAME§` runs reuse the saved choice.

| Key | Values | Purpose |
|-----|--------|---------|
| `check_update` | `true`, `false`, or unset | Enables or disables interactive update checks |
| `channel` | `stable`, `main`, or unset | Selects release updates or main-branch updates |

Command-line flags take precedence over saved preferences and update the file.
`§BRAND_ENV_PREFIX§_UPDATE_CHANNEL` overrides the saved channel for that process. Saved
`check_update` controls whether update checks run when no explicit flag is
provided.

## Project Initialization (`§BRAND_BINARY_NAME§ init`)

Run `§BRAND_BINARY_NAME§ init` in each project where §BRAND_NAME_TITLE§ should activate the contract. The
interactive wizard walks through mode selection, provider selection, and
project-local setup. Add `--yes` when using explicit init arguments to
auto-confirm approval prompts such as provider config merges, template
overwrites, detected `post_worktree_cmd` suggestions, the missing
`post_worktree_cmd` warning, and removal of existing workspace data before full
initialization. Workspace cleanup lists `§BRAND_PROJECT_DIRNAME§/`,
`.worktrees/`, and associated task branches before deleting them. `--yes` bypasses that confirmation, but never ownership or
live-agent safety checks. Run `§BRAND_BINARY_NAME§ cleanup` to perform the same
cleanup without immediately initializing another goal.

An existing repo contract file does not trigger a conflict prompt when every
affected global-first provider can use its preferred global path. When repo
placement still requires a decision, the wizard asks once per shared repo path,
identifies the affected providers, and offers only destinations that are
currently available to all of them.

Without an explicit conflict action, unavailable repo/global contract locations
fall back to the catalog's local file when supported (for Claude,
`CLAUDE.local.md`). Managed local fallback files are privately excluded from
Git status; existing user files are preserved. If any selected provider remains
inactive, init exits nonzero before deploying new provider hooks/settings and
leaves existing activation metadata unchanged. Skipping placement succeeds only
when a supported contract link is already active. A contract that ends up active
somewhere other than the requested location (for example in the repository
because your own file holds the provider's global path) is a degraded outcome:
init warns and exits **4**. Session startup checks that the CLI's contract
file links to `~/§BRAND_GLOBAL_DIRNAME§/CORE.md`. When it does, startup notes
that CORE.md is already loaded; when it does not, or the check cannot run, the
agent is told to read it and the init gate requires that read. The gate requires
the other mandatory documents, except for lane sessions whose launcher put the
contracts in their system prompt (the lane default, ADR-0236 and ADR-0253).
Those need only the CORE.md read, and the GUARDRAILS.md read when the injected
copy is not confirmed to be the session checkout's (a task worktree can hold
another one). Startup and the gate's refusals say when the checkout has no
GUARDRAILS.md, so agents need not check for it, and give Codex the exact
`cat <path>` command for each document still to read (ADR-0244). A pairing session launched with `pairing.md`
is also told which of that file's sources changed since it was built, and to read
them, and which project documents in it were deleted since, to disregard them;
the gate does not enforce those reads. A Claude subagent has a gate of its own
(ADR-0015): before any ordinary Bash command, read-only ones such as `ls`
included, or state-changing call, it reads CORE.md, SUBAGENT_MODE.md,
AGENT_TOOLS.md and GUARDRAILS.md (when the project has one), or only CORE.md
when its lane launcher gave it the subagent contracts. A fork never receives
them, so it makes all the reads. Until then the gate accepts Read, the MCP
filesystem read tools, Grep, Glob, WebFetch, WebSearch, ToolSearch and
SubagentHandback, so a subagent that uses nothing else can research and return
without those reads. Its Bash accepts only the initialization commands listed
below ("During the initialization gate").

Depending on selected providers and options, `§BRAND_BINARY_NAME§ init` writes or updates:

- provider contract discovery links to `~/§BRAND_GLOBAL_DIRNAME§/CORE.md`.
  Providers with documented global instruction files use those paths; Cursor,
  Kimi, and Devin use repo-root files.
- project-local provider hooks and settings, such as `.claude/settings.json`,
  `.codex/` hook configuration, and standalone `bash-policy` provider hooks
- `.claude/hooks/` and `.codex/hooks/` scripts that enforce session
  initialization, inject project context, guard Git usage, route RTK, and catch
  wrong-worktree paths for providers that support hooks; a hook of the binary itself
  refuses a doer's worktree write that no checkpoint of its current claim declares
- `.codex/config.toml` and `.codex/hooks.json` for project-local Codex hook
  activation
- global `~/.codex/config.toml` entries for Codex's project root, project `.git`
  directory, support/cache writable roots, and noninteractive workspace baseline
- global contract symlinks for global-first providers, including active
  `CLAUDE_CONFIG_DIR`, `CODEX_HOME`, `XDG_CONFIG_HOME`, and `QWEN_HOME`
  overrides
- `.claudeignore` when absent or explicitly refreshed (see
  [Files init overwrites](#files-init-overwrites))
- `GUARDRAILS.md` when absent
- a `/§BRAND_PROJECT_DIRNAME§/` line in the repository's private `.git/info/exclude`
  for a MAS workspace, so runtime files stay out of `git status` without
  touching `.gitignore` or your `core.excludesFile` (best effort: a failure is
  a warning)
- `§BRAND_PROJECT_DIRNAME§/state.yaml`, `§BRAND_PROJECT_DIRNAME§/log.yaml`, `§BRAND_PROJECT_DIRNAME§/pipeline.yaml`, and
  `§BRAND_PROJECT_DIRNAME§/models.yaml` (see [Per-role models](#per-role-models)) for a MAS workspace
- the configured integration branch for MAS runs
- optional tool activation artifacts when `§BRAND_ENV_PREFIX§_ENABLE_STACKLIT`,
  `§BRAND_ENV_PREFIX§_ENABLE_SCIP_SEARCH`, or `§BRAND_ENV_PREFIX§_ENABLE_SEMBLE` is enabled
- standalone `.bash-policy.yaml` defaults and selected provider hooks when
  `§BRAND_ENV_PREFIX§_ENABLE_BASH_POLICY` is enabled

### Files init overwrites

`§BRAND_BINARY_NAME§ init` replaces a hook script, `.claudeignore` or
`.bash-policy.yaml` that differs from this release's version, the last two after
asking (`--yes` answers yes). It first copies the file beside itself as
`<file>.bak`, or `.bak.1`, `.bak.2` and so on when that name is taken, and prints
the path. It never overwrites an earlier backup. An older release's hook script
cannot be told from your own, so running `init` after an upgrade also leaves
backups; `§BRAND_BINARY_NAME§ refresh-project` updates the scripts without any.
Delete the backups you do not need.

For these files, what a link leads to is never written:

- A linked `.claudeignore` or `.bash-policy.yaml` becomes a regular file, and the
  link is kept as the backup.
- A linked hook script, or one in a linked directory, is left alone. When it does
  not lead to this release's script, `init` does not register that provider's
  hooks: for Claude it stops before changing anything, for Codex and Copilot it
  reports an `init.asset` check. Bring the linked copy up to date, or replace the
  link with a regular copy.

`.claude/settings.json` is merged, not overwritten, so it has no backup. The
merged file replaces the old one whole. A linked settings file stays a link, and
the file it leads to is the one merged.
When `init` cannot merge into it (invalid JSON, unreadable, a link to a missing
file), it exits 1 before changing anything, an existing workspace included. Fix
the file or move it aside, then run `init` again.

### Role mandatory documents

Set `roles.<role>.mandatory-docs` in the pipeline to a list of files the role
must read in full every session before role work. Populated lists render ahead
of role instructions, independently of `context-sections`; empty lists add no
read step. Relative paths resolve against the assigned task worktree, otherwise
the project root. Absolute paths are preserved. An unreadable file requires
stopping and reporting its path and error through the role's failure protocol.
Reviewers read the doer's worktree version, including edits to the mandatory
document itself, consistent with task spec references. These instructions do
not mechanically enforce reads.

### Task ID slugs

Task IDs use compact, configurable segments so complete IDs remain readable in
the TUI. `role-pairs.<name>.task-slug` controls the prefix for initial tasks;
each transition's `task-slug` controls the segment appended to its child task
IDs. Both fields are optional: role pairs fall back to their name without the
conventional `-pair` suffix, while transitions fall back to their name.

The embedded pipeline supplies compact defaults. Because
`§BRAND_PROJECT_DIRNAME§/pipeline.yaml` is frozen during initialization,
existing workspaces retain their original task IDs and naming behavior.

| Role pair | Default slug |
|-----------|--------------|
| `epic-planning-main-pair` | `epm` |
| `epic-planning-pair` | `ep` |
| `us-writing-pair` | `uw` |
| `architecture-main-pair` | `arm` |
| `architecture-pair` | `ar` |
| `code-planning-main-pair` | `cpm` |
| `code-planning-pair` | `cp` |
| `coding-pair` | `code` |
| `integration-pair` | `ia` |

The `integration-to-fix` transition uses `fix`, distinguishing rework from
normal coding tasks. For example, `epic-1-arm-ar-0-cp-0-code-0` identifies a
coding task reached through architecture and code planning.

Provider catalog metadata defines the active contract location:

| Provider | Active contract path |
|----------|----------------------|
| Claude | `${CLAUDE_CONFIG_DIR:-~/.claude}/CLAUDE.md` |
| Codex | `${CODEX_HOME:-~/.codex}/AGENTS.md` |
| OpenCode | `${XDG_CONFIG_HOME:-~/.config}/opencode/AGENTS.md`; relative `XDG_CONFIG_HOME` values are invalid and fall back to `~/.config` |
| Gemini | `~/.gemini/GEMINI.md` |
| Qwen | `${QWEN_HOME:-~/.qwen}/QWEN.md` for unset, absolute, or `~`-based values; `<repo>/QWEN.md` for relative values |
| Cursor | `<repo>/AGENTS.md` |
| Kimi | `<repo>/CLAUDE.md` |
| Devin | Catalog-defined repo path |

The embedded Devin repo filename is rendered from the build-time product name.
Paths declared by downloaded or operator-supplied catalogs remain literal.

Global-first providers set `contract.prefer_global`. Initialization creates or
verifies the active global link before removing any managed repo link. Repo-only
activations are recorded at
`<main-repository-git-dir>/§BRAND_NAME_LOWER§-provider-activations.json`. §BRAND_NAME_TITLE§
resolves the main repository root before locating its Git directory, so a later
init preserves only paths used by providers activated in that repository.
When this metadata is first introduced, existing managed repo links are
attributed directly when their contract path has only one catalog claimant.
Shared paths require corroborating repo-local activation artifacts for the
repo-only provider; otherwise the link is treated as an unowned global-first
fallback and may be deduplicated. Kimi has no repo-local activation artifact, so
a first post-upgrade Claude initialization may remove a legacy `CLAUDE.md` link
whose Kimi ownership was never recorded; rerun
`§BRAND_BINARY_NAME§ init --provider kimi` to restore it. Paths shared by
providers selected together also remain because another provider's global
activation may fail at runtime. If the global path cannot be resolved or
created, or is occupied by a user-owned file, the repo link is retained or
created instead. Reinitializing a provider also retains its previously recorded
repo or local fallback when no authoritative placement succeeds. After the
preferred global link is verified, that prior managed activation is removed only
when no other provider owns it. Repo-only providers never receive an invented global fallback.
Custom providers without `prefer_global` retain managed links at both declared
locations and emit a duplicate warning.

Malformed, semantically invalid, or unsupported-version activation metadata
emits a warning instead of stopping initialization. The command leaves the
untrusted metadata file unchanged and preserves every managed repo link that the
current provider activation could otherwise remove. Delete the
`§BRAND_NAME_LOWER§-provider-activations.json` file from the main repository Git
directory to rebuild trusted metadata on a later run. Read or write permission
errors still stop initialization; restore access to the Git directory and rerun
the command.

§BRAND_NAME_TITLE§ never overwrites user-owned contract files. If both the repo-root
file and a declared global path are user-owned, `§BRAND_BINARY_NAME§ init` warns and
skips that provider activation path.

During the initialization gate, shell fallbacks read one mandatory document per command;
consecutive invalid reads instruct the agent to stop instead of trying path or command variants.
Whatever the form, the agent is expected to read the whole document. Bash accepts, alone in a call:

- `cat <document>` or `sed -n '<first>[,<last>]p' <document>`, optionally prefixed with `rtk`. The path
  cannot hold spaces: read such a document with a file-read tool.
- for GUARDRAILS.md, an existence test (`test -f <path>`, `[ -f <path> ]` or `[[ -f <path> ]]`),
  `if [ -f <path> ]; then <read of that path>; fi`, or
  `test -f <path> && <read of that path, or echo> || echo <text>`.

Global setup repairs existing provider contract symlinks at both the active environment-resolved
path and the provider's home-default path when they still target the name-derived global root and
`§BRAND_GLOBAL_DIRNAME§` differs. An unresolvable provider root emits a warning without stopping
setup. Repair preserves absent links, regular files, and unrelated symlinks. Codex writable roots
include both `~/.§BRAND_NAME_LOWER§` and `~/§BRAND_GLOBAL_DIRNAME§` when those directories differ.

## Claude Code Settings

**`.claude/settings.json`** — project-level permissions for §BRAND_NAME_TITLE§ CLI commands, skills, git operations, and build commands.

`§BRAND_BINARY_NAME§ init` writes this file automatically from the embedded [`claude-settings.json`](../internal/embedded/claude-settings.json). The master defines all §BRAND_NAME_TITLE§ CLI permissions, skills, and the full set of bash permissions agents need. **Do not hand-craft a subset** — agents will be blocked on any missing permission.

**Key elements:**
- **`enableAllProjectMcpServers`** — enables any project MCP servers (for non-§BRAND_NAME_TITLE§ tools like filesystem, etc.)
- **`idleCompaction: false`** — turns off Claude Code's idle-time context compaction, so a waiting agent's context stays as it is
- **`Bash(§BRAND_BINARY_NAME§:*)`** — grants permission for agents to invoke §BRAND_NAME_TITLE§ CLI commands
- **`Skill(...)`** — contract skills from `~/§BRAND_GLOBAL_DIRNAME§/skills/` (installed by `§BRAND_BINARY_NAME§ setup`)
- **No `defaultMode`** — §BRAND_NAME_TITLE§ never writes one here, and removes any it finds when merging. Claude Code v2.1.142 and later deliberately ignore `auto` in `.claude/settings.json` and `.claude/settings.local.json` "so a repository cannot grant itself auto mode" ([permission modes](https://code.claude.com/docs/en/permission-modes)); a value that *is* honored here shadows the mode you set in your own `~/.claude/settings.json`. Set the mode you want for interactive sessions there. MAS agents do not read it: they are launched with `--permission-mode auto` from the provider catalog, so their mode is the same on every machine. Override it per project with an `agent_tools` entry that restates `run_args` and `logged_run_args` (see [Supported CLIs](#supported-clis)).

  Two consequences worth knowing:

  - **Auto mode has account and model requirements.** Per the [documented requirements](https://code.claude.com/docs/en/permission-modes), it needs Opus 4.6+, Sonnet 4.6+, or Fable 5 on the Anthropic API and Claude Platform on AWS, and Sonnet 5, Opus 4.7+, or Fable 5 on Bedrock, Agent Platform, Foundry, and gateway sessions; Haiku, Sonnet 4.5, Opus 4.5, and claude-3 models are unsupported on every provider. Organization administrators can also disable it via `permissions.disableAutoMode` in managed settings, which rejects `--permission-mode auto` at startup. When the model is merely unsupported there is no startup error: an agent run observed on `claude-haiku-4-5-20251001` proceeded normally and then refused its `Write` tool call, asking for permission and exiting non-zero with no file written — the same invocation with `--permission-mode acceptEdits` succeeded. In a MAS run that presents as an agent that works and produces nothing, so check the model first if agents stop making edits.
  - **Auto mode ignores allow rules it treats as classifier-bypassing**, so the `allow` list below no longer fully determines what agents may do.
- **`permissions.additionalDirectories`** — grants access to required non-project directories such as `~/§BRAND_GLOBAL_DIRNAME§` and `/tmp`
- **Managed hooks on re-init** — an existing hook entry with the same event, matcher and command as a managed one is kept as your customization. When its other fields (such as `timeout`) differ from the managed version, `§BRAND_BINARY_NAME§ init` lists the differences and asks once before replacing them; `--yes` accepts, and declining keeps your values. `.codex/hooks.json` gets the same check.

### Two-Layer Architecture

Claude Code unions permissions from global and project settings:

| Layer | File | Managed by | Contains |
|-------|------|-----------|----------|
| **Project** | `<project>/.claude/settings.json` | `§BRAND_BINARY_NAME§ init` (automatic) | §BRAND_NAME_TITLE§ CLI permissions, skills, git/build commands |
| **Global** | `~/.claude/settings.json` | Manual (one-time) | Personal MCP tools (IDE, search, etc.), machine-specific permissions |

The project layer is portable (team-shared). The global layer is machine-specific (personal tools and paths). Neither alone is sufficient — both are needed.

For global setup and project activation, use `§BRAND_BINARY_NAME§ setup` and `§BRAND_BINARY_NAME§ init`.

## Codex Project Permissions

**`~/.codex/config.toml`** — global Codex CLI settings.

`§BRAND_BINARY_NAME§ init --codex` manages the Codex settings §BRAND_NAME_TITLE§ needs for unattended
supervisor tasks and pairing mode. It adds or corrects the global Codex
baseline (noninteractive approvals, the auto-review preference,
workspace-write sandboxing, and network access). It does not manage model,
reasoning effort, or personality settings. It also adds the active project root
plus the active project `.git` directory to
`sandbox_workspace_write.writable_roots` so Codex can edit project files and
write Git metadata. It also adds Codex/§BRAND_NAME_TITLE§ support directories and user cache
roots to `writable_roots`. If the file already exists, §BRAND_NAME_TITLE§ prompts before
merging those entries and preserves unrelated settings.

Earlier versions wrote `model`, `model_reasoning_effort`, and `personality`.
Upgrades preserve those values because they may have been changed by the user;
remove them from `~/.codex/config.toml` to return to Codex defaults.

When launching headless MAS agents, §BRAND_NAME_TITLE§ relies on this global Codex
configuration for sandbox mode, approval policy, network access, and writable
roots. It does not pass launch-time permission overrides (`-c
sandbox_mode=...`, `-c approval_policy=...`) or explicit `--add-dir` entries.
Git worktrees write the task index under the main repo metadata path
(`.git/worktrees/<task>/index.lock`), not under the worktree directory itself,
so the active project `.git` directory must be present in `writable_roots`.

The managed non-interactive Codex tool-result hook rewrites Bash commands through
the engine runner. Codex evaluates native `prefix_rule` entries against that
wrapper, so `forbidden` and `prompt` rules for the original command can stop
matching. `approval_policy = "never"` does not make those rules redundant:
without the rewrite, both blocked the tested command. The configured OS sandbox
remains a separate boundary; do not rely on rules for the original command to
enforce denials while this hook is active. Observed with Codex 0.160.0; see the
[probe results and sandbox limitation](../docs/tool-result-budget.md#codex-command-rule-limitation).

Pin MAS Codex agents to a specific package version with this durable project
config key:

```yaml
config:
  codex_package_version: "0.125.0"
```

For a temporary process-local fallback when that config field is unset, set this
before running `§BRAND_BINARY_NAME§ agent`:

```bash
export §BRAND_ENV_PREFIX§_CODEX_VERSION=0.125.0
```

`codex_package_version` or `§BRAND_ENV_PREFIX§_CODEX_VERSION` makes §BRAND_NAME_TITLE§ launch headless
Codex agents through
`npm exec --yes --package @openai/codex@<version> -- codex`.
The state config version takes precedence over the environment fallback.
Interactive `§BRAND_BINARY_NAME§ agent -i` keeps using the installed Codex binary.

## Ubuntu 24.04+ AppArmor Sandbox Fix

Ubuntu 24.04+ systems have `kernel.apparmor_restrict_unprivileged_userns=1` enabled by default, which blocks Codex's sandbox from creating user namespaces. This causes errors like:

```
bwrap: setting up uid map: Permission denied
```

The fix is to install and load the `bwrap-userns-restrict` AppArmor profile, which allows `/usr/bin/bwrap` to create user namespaces while keeping the restriction enabled for all other binaries. Codex prefers `/usr/bin/bwrap` when available (since Codex 0.117.0).

### Automatic Detection

The execution engine does not install packages or modify AppArmor automatically. When Codex config is written, it checks for this AppArmor restriction and prints a warning if `/usr/bin/bwrap` or the loaded `bwrap-userns-restrict` profile appears to be missing.

### Manual Setup

```bash
sudo apt update
sudo apt install -y apparmor-profiles bubblewrap
sudo install -m 0644 \
  /usr/share/apparmor/extra-profiles/bwrap-userns-restrict \
  /etc/apparmor.d/bwrap-userns-restrict
sudo apparmor_parser -r /etc/apparmor.d/bwrap-userns-restrict
sudo systemctl reload apparmor
```

### Verify

```bash
# Check the profile is loaded and in enforce mode
sudo aa-status | grep bwrap

# Test bwrap directly
/usr/bin/bwrap --unshare-user --uid 0 --gid 0 \
  --ro-bind /usr /usr --ro-bind /bin /bin \
  --ro-bind /lib /lib --ro-bind /lib64 /lib64 \
  --proc /proc --dev /dev /bin/true

# Test Codex sandbox
codex sandbox linux echo test
```

### Important: Remove Stale Profiles

If you previously created custom AppArmor profiles for Codex or bwrap (e.g., `codex-bwrap`, `codex-native`, `home.livio.npx.codex`), remove them before loading `bwrap-userns-restrict`. Stale profiles with conflicting path attachments can prevent the `bwrap` profile from being applied:

```bash
sudo rm /etc/apparmor.d/codex-bwrap /etc/apparmor.d/codex-native /etc/apparmor.d/home.livio.npx.codex 2>/dev/null
sudo aa-remove-unknown
sudo systemctl reload apparmor
```

The recommended complete setup shape is:

```toml
approval_policy = "never"
approvals_reviewer = "auto_review"

sandbox_mode = "workspace-write"

[permissions.workspace.network]
enabled = true

[sandbox_workspace_write]
network_access = true
exclude_tmpdir_env_var = false
exclude_slash_tmp = false
writable_roots = [
  "/home/<USER>/.codex",
  "/home/<USER>/§BRAND_PROJECT_DIRNAME§",
  "/home/<USER>/.npm",
  "/home/<USER>/.pyenv/shims",
  "/home/<USER>/.cache",
  "/tmp",
  "/path/to/project",
  "/path/to/project/.git",
]
```

`§BRAND_BINARY_NAME§ init --codex` manages the active project entries and preserves unrelated
settings when merging an existing config.

## OpenCode

`§BRAND_BINARY_NAME§ setup --opencode` installs §BRAND_NAME_TITLE§ skill symlinks under
`~/.config/opencode/skills/`.

`§BRAND_BINARY_NAME§ init --opencode` activates the §BRAND_NAME_TITLE§ contract through the shared
`AGENTS.md` discovery file. It does not write Codex hooks or Codex settings. If
the repository already has a non-§BRAND_NAME_TITLE§ `AGENTS.md`, §BRAND_NAME_TITLE§ uses the OpenCode
fallback symlink at `~/.config/opencode/AGENTS.md`.

Init also installs §BRAND_NAME_TITLE§'s managed `.opencode/tools/exec.ts` compatibility tool.
The tool exposes a simple `exec` schema with required `cmd` plus nullable
optional `workdir` and `timeout_ms` fields. OpenCode agents are instructed to
prefer this tool for shell and file operations, omit optional fields when not
needed, avoid repeating successful commands, inspect command results, and move
to the next §BRAND_NAME_TITLE§ protocol step. §BRAND_NAME_TITLE§ only overwrites this file when its managed
header is present; user-owned OpenCode files are preserved.

Headless MAS runs with `--cli opencode` execute:

```bash
opencode run "<prompt>" --dangerously-skip-permissions
```

Logged runs add `--format json`. OpenCode has
[native ACP support](https://opencode.ai/docs/acp/). If another ACP-capable
tool needs an OpenCode agent server, configure it to run the `opencode acp`
command, not an `opencode-acp` executable:

```json
{
  "agent_servers": {
    "OpenCode": {
      "command": "opencode",
      "args": ["acp"]
    }
  }
}
```

Within §BRAND_NAME_TITLE§, `--cli opencode-acp` is the selector for the ACPX-backed runtime
that targets OpenCode. It is not an OpenCode command name.

For Groq-backed OpenCode runs, prefer a stable tool-calling model such as
Llama 3.3 70B over GPT-OSS 120B until Harmony/tool-call behavior is proven
reliable in this path. Always validate the selected model against a real §BRAND_NAME_TITLE§
task before relying on it for unattended work.

### Troubleshooting

**State file errors:**
- Verify project initialized: `§BRAND_BINARY_NAME§ validate`
- Check: `ls -la §BRAND_PROJECT_DIRNAME§/state.yaml`

**Codex `.git` read-only in linked worktrees:**
- Verify `~/.codex/config.toml` includes the project root and project `.git`
  directory in `sandbox_workspace_write.writable_roots`.
- If the failure is version-specific, pin MAS agents with
  `config.codex_package_version` or temporary `§BRAND_ENV_PREFIX§_CODEX_VERSION`.

## Configuration Matrix

All configuration lives in `§BRAND_PROJECT_DIRNAME§/state.yaml` under the `config` section.
The embedded fallback CLI names are `claude`, `codex`, `codex-acp`,
`cursor-acp`, `opencode`, `opencode-acp`, `gemini`, `mistral`, and `kimi`.
Additional catalog entries such as `qwen`, `qwen-acp`, `devin`, and `devin-acp`
are loaded at runtime from the provider catalog.

| Parameter | Default | Min | Max | Unit | Purpose |
|-----------|---------|-----|-----|------|---------|
| `max_coder_iterations` | 10 | 1 | 100 | count | Max iterations per coder per task |
| `max_review_cycles` | 5 | 1 | 20 | count | Max review rejection cycles |
| `high_churn_rejection_threshold` | 4 | 1 | 100 | count | Durable rejections per RCA gate cycle, across all reviewed task types |
| `max_global_integration_generations` | 3 | 1 | — | count | Max aggregate integration scans before exhaustion |
| `max_instances` | 3 | 1 | — | count | Live agents per non-orchestrator role without its own pipeline `max-instances`; enforced at registration, used as the auto-repair pool cap, and lowering it retires surplus agents |
| `max_agents` | 9 | 3 | — | count | Live agents across all roles, orchestrator included, with one slot always held for the orchestrator; enforced at registration and by auto-repair, a role with work and no agent gets the next slot another role gives up at a task boundary, and lowering it retires surplus agents |
| `heartbeat_interval` | 60 | 1 | 300 | seconds | Heartbeat frequency |
| `lease_duration` | 1800 | 300 | 7200 | seconds | Task lease duration |
| `coder_poll_interval` | 30 | 5 | 120 | seconds | Check interval (legacy, now event-driven) |
| `await_poll_interval` | 10 | 1 | duration limit | seconds | Shared periodic checks and fallback polling for `await-verdict` and `await-resubmission`; independent of foreground POLL slices and total wait budgets |
| `doer_max_wait` | 600 | 300 | — | seconds | Max idle before doer-role supervisors exit and leave the pool |
| `orchestrator_poll_interval` | 60 | — | — | seconds | Orchestrator polling interval |
| `orchestrator_max_wait` | 18000 | — | — | seconds | Max orchestrator idle before exit |
| `reviewer_poll_interval` | 30 | — | — | seconds | Reviewer polling interval |
| `reviewer_max_wait` | 600 | 300 | — | seconds | Max idle before reviewer supervisors exit and leave the pool |
| `agent_progress_timeout` | 1800 | — | — | seconds | Max active execution time without state, worktree, or provider-output progress before blocking the task |
| `default_cli` | (none) | — | — | CLI name | Global default coding agent CLI |
| `default_doer_cli` | (none) | — | — | CLI name | Default coding agent CLI for doers and orchestrators; ranks below `models.yaml` |
| `default_reviewer_cli` | (none) | — | — | CLI name | Default coding agent CLI for reviewers; ranks below `models.yaml` |
| `default_profile` | (none) | — | — | profile name | Global default structured launch profile |
| `default_doer_profile` | (none) | — | — | profile name | Default launch profile for doers and orchestrators |
| `default_reviewer_profile` | (none) | — | — | profile name | Default launch profile for reviewers |
| `agent_tools` | built-ins | — | — | map | Custom or overridden CLI launch definitions |
| `agent_profiles` | (none) | — | — | map | Named launch profiles that select a CLI and template variables |
| `codex_package_version` | (none) | — | — | npm package version | Pins headless Codex agents to `@openai/codex@<version>` |
| `post_worktree_cmd` | (none) | — | — | shell cmd | Command run after worktree creation (e.g. `npm install`) |
| `post_worktree_cmd_timeout_seconds` | 1800 | 1 | — | seconds | Bound on one claim-time `post_worktree_cmd` call, retry included; on expiry the setup is killed and fails closed; set by editing state.yaml |
| `copy_worktree_env_files` | false | — | — | boolean | Explicitly authorize copying ignored root env files into task worktrees |
| `runtime_input_registry` | (none) | — | — | repo-relative path | Committed recipe registry for `runtime_inputs`; see [Runtime inputs](#runtime-inputs) |
| `agent_env_deny` | (none) | — | 64 names | variable names | Host variables withheld from supervisors, the deferred-validation runner and agent sessions; operator-only; see [Withheld environment variables](#withheld-environment-variables) |
| `deferred_validation.batch_every_merges` | 5 | 1 | — | count | Forward merges per periodic deferred-validation batch (ADR-0204); set by editing state.yaml |
| `deferred_validation.setup_timeout_seconds` | 1800 | 1 | — | seconds | Bound on `post_worktree_cmd` before each batch probe; set by editing state.yaml |
| `deferred_validation.final_suites` | (missing) | 1 entry | — | list of `command`, `timeout_seconds` | Required final integration suites, independent of task deferrals. See [Final integration suites](#final-integration-suites) |
| `deferred_validation.rulings` | (none) | — | — | list | Exact commands deferred at strict admission on operator authority; written only by `deferred-validation rule`/`unrule` |
| `deferred_validation.inert_paths` | (none) | — | — | Git glob pathspecs | Paths whose changes never stop a command's latest pass from being carried forward to a new HEAD (`**` crosses directories, `*` does not); set by editing state.yaml |
| `deferred_validation.scopes` | (none) | — | — | list of `command`, `paths` | Per exact command, the Git glob pathspecs it covers; a change outside them carries its latest pass forward. Fixing a wrong entry does not reopen a recorded batch: run `deferred-validation run --force`. Set by editing state.yaml |
| `admission_limits` | (none) | 1 | 64 | list | Per class of command substrings, how many canonical commands execute at once; see [Admission limits](#admission-limits); written only by `admission-limit set`/`remove` |
| `admission_timeout_retry` | (none) | — | — | `budget_factor`, `max_timeout_seconds`, `ruling` | Re-run a coding submit's timed-out canonical batch once at a raised budget; see [Admission timeout retry](#admission-timeout-retry); set by editing state.yaml |
| `validation_preflight.probe_timeout_seconds` | 60 | 1 | — | seconds | Deadline per `validation_prerequisites` probe; set by editing state.yaml |
| `validation_preflight.timeout_seconds` | 120 | 1 | — | seconds | Deadline for all probes of one preflight check; checks inside a provider tool call stay capped at 30; set by editing state.yaml |
| `auto_checkpoint_summary` | true | — | — | boolean | Auto-runs checkpoint-summary when the sprint reaches a checkpoint and writes `§BRAND_PROJECT_DIRNAME§/checkpoint-summary.md` |
| `scip_search` | (none) | — | — | language list | Durable allowlist of SCIP languages §BRAND_NAME_TITLE§ may index when `§BRAND_ENV_PREFIX§_ENABLE_SCIP_SEARCH` is truthy |

#### Final integration suites

Before upgrading an active project with integration repairs, add the final
checks under `config` in the project state file while writers are stopped.
Use the project's canonical commands and realistic per-command limits. For
example, a project that exposes these Make targets can use:

```yaml
config:
  deferred_validation:
    final_suites:
      - command: make test
        timeout_seconds: 3600
      - command: make lint
        timeout_seconds: 900
      - command: make typecheck
        timeout_seconds: 900
```

Include the project's required test, lint, type-check and other release suites
as applicable. Keep existing deferred rulings, scopes and inert paths. An
explicit empty or malformed list blocks completion. A legacy run without the
setting still uses first-generation suite review until it has integration
repair work. After a slice or global finding or a deferred-validation repair
allocation it needs configured final suites even when no task deferred work.

`§BRAND_BINARY_NAME§ deferred-validation status` shows missing configuration,
effective commands, final coverage blockers and recorded exceptions. The
runner uses each exact command once even when both sets require it. Periodic
batches due to active task deferrals also run final suites; this uses
the configured admission slots and may report failures before coding settles.
Commands should keep their output under 1 MiB and include individual failure
identities. Setup failure, missing tools, output overflow and interrupted
suites leave coverage incomplete. Native Windows cannot run the batch. When
coverage is missing, use a supported host against the same project and
integration ref with native writers quiescent. Retirement applies to
task deferrals. A configured final suite remains required.

`max_global_integration_generations` has a deterministic default of `3`.
Absent or non-positive values normalize to the default `3`; positive values are
preserved. Each value bounds the number of independent aggregate scans. If the
current integration HEAD still lacks clean evidence after that many global
generations, integration is blocked with a generation-exhausted result rather
than reported as complete.

#### Integration budgets

Four limits bound the integration and Deep Review work a run issues. Each is
separate, and a person approves each change:

| Budget | State key | Default |
|---|---|---:|
| `global-generations` | `max_global_integration_generations` | 3 |
| `deep-review-generations` | `deep_review.generation_limit` | 4 |
| `repair-rounds` | `deep_review.repair_round_limit` | 2 |
| `integration-rechecks` | `deep_review.integration_recheck_limit` | 3 |

```bash
§BRAND_BINARY_NAME§ integration-budget show
§BRAND_BINARY_NAME§ integration-budget set repair-rounds 3   # refuses, and prints the phrase to type
§BRAND_BINARY_NAME§ integration-budget set repair-rounds 3 \
  --approval "<the phrase the person typed>" \
  --approved-by "<person>" --reason "<why>"
```

The phrase names the run, the budget, its change number, the current value and
the requested value. It works once, and is refused as stale when any of them has
moved. A value below the work already issued is refused, and so is any change
once the goal is COMPLETED. The change applies without a restart. `config set`
does not accept these keys. After an approved change, `validate` reports a value
edited by hand.

The command cannot verify who typed the phrase. It refuses identified agent
sessions and records the approver it was given.

#### Deep Review

New implementation goals record `deep_review.enabled: true` at initialization. Pass
`§BRAND_BINARY_NAME§ init --deep-review=false` to opt out. Existing goals with no
recorded setting continue on their frozen workflow. Enabling the stage on an
existing goal requires a frozen pipeline with the Deep Review pair and repair
transition. Goals without implementation work do not run the stage.
While Deep Review is on, `init` refuses a `--config` pipeline that has
`coding-pair` and global integration analysis (`integration-pair`) but no
complete Deep Review pair and repair transition, since the run would stop at
`deep_review_pipeline_upgrade_required`. The orchestrator can add a coding task
directly and global integration analysis sends its findings to coding, so this
holds for every entry point, `--no-follow-up` included. The usual cause
is a `~/§BRAND_GLOBAL_DIRNAME§/pipeline.yaml` installed before Deep Review:
when it is a regular file, `§BRAND_BINARY_NAME§ setup --force` replaces it
with the release pipeline once you accept its `pipeline.yaml` prompt, keeping the
replaced copy as `pipeline.yaml.bak`. Setup would write through a symlink there,
so a symlinked global pipeline, like a custom one, needs the release's `deep-review-analyst` and `deep-review-reviewer` roles,
`deep-review-pair` with its `clean` state, its `integration-subpipeline` step
and the `deep-review-to-fix` transition, or `--deep-review=false`.
Disabling Deep Review skips new generations. An accepted report's outstanding
repairs still govern completion, including after opt-out. To admit repairs that
an exhausted limit holds, have a person approve more `repair-rounds`
(see [Integration budgets](#integration-budgets)).

The `config.deep_review` mapping in state accepts these settings. The three
limits other than `token_limit` change through
[`integration-budget`](#integration-budgets), not by editing the state:

| Key | Default | Effect |
|---|---:|---|
| `enabled` | `true` for newly initialized goals | Require independent evidence for the live integration commit. |
| `generation_limit` | 4 | Maximum accepted Deep Review generations, including stale reports. |
| `repair_round_limit` | 2 | Maximum Deep Review repair rounds automatically admitted. |
| `integration_recheck_limit` | 3 | Separate total allowance for global generations in Deep Review repair loops. An audited skip is free. |
| `token_limit` | 0 | Maximum processed tokens across both agents, retries and generations. Zero disables the limit. |

Set `deep-review-analyst` and `deep-review-reviewer` separately in
`models.yaml` using [per-role models](#per-role-models). Both execution deadlines
default to two hours in the frozen pipeline. A token limit checks the cumulative
fresh input, cached input and output tokens. It does not charge reasoning or
cache-detail subsets twice. A turn in progress can exceed the remaining amount.
An unknown turn or exhausted active limit holds automatic progress, including
goal completion after a clean verdict. Available reported
prices are accumulated separately from usage, with unpriced turns counted.

#### Await poll interval

`await_poll_interval` is read once at each await invocation, including each new
foreground slice. An absent or zero stored value uses 10 seconds; `config get`
reports the stored value, not the effective default. Negative values and values
that overflow Go's duration representation are invalid. Operator writes require
a positive integer:

```bash
§BRAND_BINARY_NAME§ config get config.await_poll_interval --json
§BRAND_BINARY_NAME§ config set config.await_poll_interval 10
§BRAND_BINARY_NAME§ config set config.await_poll_interval 20 --replace --reason "reduce periodic state reads"
```

Existing invocations keep their captured interval. Filesystem notifications
still trigger checks immediately, while missed notifications or a cached read
lagging a write can delay detection until a later check. The reviewer's fresh
periodic read remains its cache-staleness backstop; the doer's mtime-based cache
behavior is unchanged. Cancellation and absolute deadlines do not wait for a
polling tick. This setting does not alter the foreground `POLL` slice length or
the history-anchored total wait budget.

### Admission limits

When heavy suites share a scarce resource (a database, host CPU), cap how many
of them run at once instead of raising budgets or lowering `max_instances`
([ADR-0209](../specs/architecture/ADR/0209-admission-limits.md)):

```bash
§BRAND_BINARY_NAME§ admission-limit set db-suite --max-concurrent 2 --match=--decision-model-db
§BRAND_BINARY_NAME§ get config.admission_limits --json
§BRAND_BINARY_NAME§ admission-limit remove db-suite --reason "suites isolated"
```

A canonical command belongs to a class when its text contains any `--match`
substring. Canonical admission (`submit-for-review`, `update-review-commit`,
the orphaned-base heal) and every deferred-validation probe take a slot of each
matching class first. Each class serves canonical waiters first, then
deferred-validation probes, then local `admit` runs, each group in arrival
order; a running command is never preempted. The wait never counts
against `timeout_seconds`. A submit waits up to the 14400 s acceptance cap
minus that budget, but at least 2 h, so a batch budgeted at the cap still
queues; `update-review-commit` and the heal keep wait plus budget within the
cap. A deferred-validation probe waits until its slots free, or until a halt. A submit waits
before it prepares or rebases; if the class stays full it returns `RETRYABLE`
and the same submission is retried. While it waits and runs, a submit prints its
class, the waiters ahead and its batch budget on stderr every 5 minutes, also
under `--json`. Changes apply to the next acquisition.

Slots are flocks under `§BRAND_PROJECT_DIRNAME§/admission-slots/<class>/`, held
by the running command too. If an owner is killed, the slot frees when its
command exits; a command that daemonized keeps it until it exits (find it with
`fuser §BRAND_PROJECT_DIRNAME§/admission-slots/<class>/slot-*.lock`). On Windows a slot is
held only while its owner lives.

Local runs of a matching command join the same pool through `admit`, behind
every canonical waiter and deferred probe of the class. A local run never takes
a class's last slot, so at most `max_concurrent - 1` local runs hold it at once
and canonical work always keeps a slot; a class of one slot keeps no
reservation, so there a running local command can delay canonical work until it
exits. Agents' task prompts name the substrings:

```bash
§BRAND_BINARY_NAME§ admit -- pytest tests/model --decision-model-db
§BRAND_BINARY_NAME§ admit --max-wait 600 -- sh -c 'cd services/api && make test-db'
§BRAND_BINARY_NAME§ admit -- §BRAND_BINARY_NAME§ run-live --task <id> -- <command>
```

`admit` waits up to `--max-wait` (default 3600 s), runs the command in its own
process group, forwards interrupts to it, and releases its slots once the group
is gone; if a descendant may survive, the slots stay held until it exits and
`admit` fails naming the slot directories. Put `admit` outside `run-live`,
never inside it.

An `admit` started by a command that already holds the class, such as a
canonical validation command or a script it calls, runs at once in that slot
instead of waiting for another. It still waits for any other class it matches.
Whatever stops the outer command stops it too.

### Admission timeout retry

A batch that times out under contention usually passes unchanged or at a larger
budget. Instead of ruling each case with `unblock-task --budget-exception`, the
operator can record a standing ruling
([ADR-0216](../specs/architecture/ADR/0216-admission-timeout-retry-policy.md)):

```yaml
config:
  admission_timeout_retry:
    budget_factor: 2          # 1..14400; 1 re-runs at the same budget
    max_timeout_seconds: 7200 # 0..14400; 0 = the 14400 s cap
    ruling: "decision D-123"  # the human decision; single line, at most 256 bytes
```

When a coding task's `submit-for-review` batch reaches its own budget, the
whole batch re-runs once in the same submit and admission slots, at
`budget_factor` × the budget, lowered to `max_timeout_seconds`, the cap, and
what still fits the submit envelope (slot wait, batch and retry within the cap
plus the 2 h floor). A failing command, a cancelled submit or output overflow is
never re-run, nor is a task declaring a `single_use` runtime input or one whose
timed-out run left files in the worktree. Commands must tolerate a full replay:
only Git cleanliness is checked, not databases or other external state. A
passing retry is recorded as the receipt's `timeout_retry` and shown to the
reviewer. If the retry times out or cannot run, the submit blocks the task for
a budget ruling. An invalid policy is ignored; a timeout under it names the
invalid field. `update-review-commit`, the heal and the deferred runner never
retry.

## Optional Tool Activation

Stacklit,
SCIP Search,
[Semble](https://github.com/MinishLab/semble/), and
Functional Clusters are optional navigation aids.
They are external tools; `§BRAND_BINARY_NAME§ toolchain` can install and verify
the local CLIs it manages, while §BRAND_NAME_TITLE§ activates prompt/index
guidance only when the configured gates and runtime checks pass.
Set the corresponding `§BRAND_ENV_PREFIX§_ENABLE_*` environment variable before running the
`§BRAND_BINARY_NAME§ setup` or `§BRAND_BINARY_NAME§ init` command that should activate that tool.
§BRAND_NAME_TITLE§ separates their activation across setup, pairing init, and MAS runtime:

- `§BRAND_BINARY_NAME§ toolchain` can install and doctor the local CLI prerequisites and write
  `~/§BRAND_GLOBAL_DIRNAME§/toolchain/env.sh` with selected `§BRAND_ENV_PREFIX§_ENABLE_*` gates. It does not
  install provider credentials or MCP connectors.
- `§BRAND_BINARY_NAME§ setup` owns global generic guidance in `~/§BRAND_GLOBAL_DIRNAME§/AGENT_TOOLS.md`. That
  guidance explains how agents should route to optional tools only when a session
  supplies explicit paths or readiness metadata. It must stay generic and must
  not contain project-specific generated paths, readiness state, or claims that
  optional tools are installed.
- Pairing `§BRAND_BINARY_NAME§ init` owns project-local activation artifacts. When an optional
  indexing environment gate is truthy during pairing init, §BRAND_NAME_TITLE§ installs or
  verifies the project-local hooks, generated-artifact cleanliness, SCIP command
  plans, and Semble safety files needed by pairing SessionStart context.
- Pairing `§BRAND_BINARY_NAME§ init` also makes the repository's own pre-commit hooks run at
  commit: when the repository has a `.pre-commit-config.yaml` and init prepares the project
  root (as for the index hooks), it runs
  `pre-commit install --hook-type pre-commit --allow-missing-config`. That writes the
  `pre-commit` hook into the clone's shared Git hooks directory, so every worktree runs it;
  an existing hook keeps running as `pre-commit.legacy`. When `pre-commit` is not on PATH or
  the install fails, init reports an `init.asset` check and exits 4 (degraded), with the
  contract still placed. When `core.hooksPath` is set, or the Git hooks directory or its
  `pre-commit` file is a link that other clones may share, init installs nothing and prints a
  warning naming the directory, every time: it cannot tell from a hook's text whether it
  already runs pre-commit. While a `pre-commit.legacy` exists, init never runs the install, so
  the legacy hook stays in place and keeps running: beside the hook pre-commit generated
  (a clone already installed in migration mode, LF or CRLF endings) it reports nothing, or a
  check when the current user cannot execute that hook and Git ignores it; beside any other hook it
  reports an `init.asset` check, changes neither file, and the two must be merged by hand. To opt out, set
  `§BRAND_ENV_PREFIX§_SKIP_PRE_COMMIT_HOOK` to a truthy value during init (durably, in the
  project's `.envrc`); `pre-commit uninstall --hook-type pre-commit` removes an installed
  hook (without `--hook-type` it removes the config's `default_install_hook_types`).
- MAS runtime owns per-agent prompt activation. MAS prompts include Stacklit,
  SCIP Search, or Semble sections only from target-specific runtime metadata for
  the current project root, task worktree, or reviewer worktree.

Disabled or unavailable optional tools degrade by omission. §BRAND_NAME_TITLE§ omits the
unavailable prompt or SessionStart section and agents fall back to direct source
reads, `rg` for exact literals and path discovery, `ast-grep` for syntax-shaped
search, and any semantic fallback tool exposed by the active tool policy.

When Stacklit or SCIP pairing activation is enabled, `§BRAND_BINARY_NAME§ init` installs a
managed `§BRAND_BINARY_NAME§-index.sh` entrypoint in Git's effective hooks directory, respecting
`core.hooksPath`. Managed wrappers invoke it from `post-commit`,
`post-checkout`, `post-merge`, and `post-rewrite` so repo-root Pairing indexes
stay fresh after normal local history changes. The wrappers skip task worktrees,
the deferred-validation lanes under this project's
`§BRAND_PROJECT_DIRNAME§/deferred-validation/` and file-only checkout events. A
checkout elsewhere with a similar name still refreshes. The `post-commit` wrapper
also skips empty commits and commits changing only `.md`, `.rst`, or `.adoc` files, or `*-output.json`
planning artifacts under `specs/plans/`, `specs/epics/`, or `specs/arch-plan/`
(case-insensitive, including nested directories).
Any other path, including dependency, build, or index configuration, triggers
indexing. Root commits and all parents of merge commits are inspected; renames
from code to documentation still trigger indexing because code was removed.
If Git cannot inspect the commit, indexing runs. Documentation and commit-history
metadata in Stacklit therefore wait until the next refresh. Existing projects
receive the updated dispatcher when init is rerun with indexing enabled, or at
MAS orchestrator startup after upgrading the binary.
This Git hook plumbing is separate from
standalone `bash-policy` provider hooks.

The script generates every artifact in a per-run directory under
`<git-common-dir>/§BRAND_BINARY_NAME§-index-staging/` and publishes it with a rename once its
generator succeeds, so readers never see a partially written index and a failed
generator leaves the previous artifact in place. `stacklit-insights.json` is
copied into staging before `init-insights` or `ai-summary` updates it, so
curated entries survive a refresh. When the Git directory sits on a different
filesystem from the checkout, the rename becomes a copy and publication is no
longer atomic.

Hooks do not run the script themselves. The managed dispatcher runs the hidden
`§BRAND_BINARY_NAME§ index-refresh` coordinator, which serializes every refresh of the repo
root. A trigger records a request marker in the Git common directory, then
tries the refresh lock there without waiting. If another refresh holds the lock,
the trigger returns at once, and the running refresh picks the request up when
it finishes. Each run writes its output to
`<git-common-dir>/§BRAND_BINARY_NAME§-index-refresh.log`, overwritten per run, and a hook
also echoes it to the terminal that ran the Git command. The dispatcher runs the
§BRAND_BINARY_NAME§ binary that installed it and falls back to `§BRAND_BINARY_NAME§` on `PATH` when that
binary is missing or no longer executable; with neither, it skips the refresh
with a warning. If the
coordinator dies mid-run, its script keeps the lock until it ends, and a request
made meanwhile waits for the next trigger. On Windows the script does not
inherit the lock, so a script left running by a dead coordinator can overlap the
next refresh.

Running `§BRAND_BINARY_NAME§-index.sh` directly, for example with its `ai` argument, bypasses
the coordinator. A coordinated refresh clears the staging directory before it
starts and can remove a manual run's work in progress, so run the script by hand
only when no commit, checkout or merge is in flight.

### Stacklit (`§BRAND_ENV_PREFIX§_ENABLE_STACKLIT`)

`stacklit-cli` is an optional external repository-navigation tool. It is strict
opt-in.

`§BRAND_ENV_PREFIX§_ENABLE_STACKLIT` is process-local activation, not durable project state.
Values are trimmed and compared case-insensitively:

| Value | Meaning |
|-------|---------|
| `1`, `true` | Enable Stacklit activation for the current init/runtime process |
| unset, empty, `0`, `false` | Keep Stacklit disabled for the current init/runtime process |

Repository-level Stacklit inputs are operator-owned. Commit curated Stacklit
configuration when used:

```text
<project_root>/.stacklitrc.json
```

`stacklit.json` is generated runtime context. `stacklit-insights.json` may be a
curated input, but pairing hook refresh can also create or update it through
`stacklit init-insights`. Projects may either commit these files for a shared
baseline snapshot or ignore/protect them and regenerate them locally.

§BRAND_NAME_TITLE§ does not create or mutate `.stacklitrc.json`. When Stacklit input files
exist, `stacklit generate-json` consumes them naturally while refreshing
`stacklit.json`.

Pairing init behavior:

- Truthy `§BRAND_ENV_PREFIX§_ENABLE_STACKLIT` during pairing `§BRAND_BINARY_NAME§ init` installs or verifies
  project-local `§BRAND_BINARY_NAME§-index.sh` Git hook plumbing that refreshes the repo-root
  `stacklit.json` at safe lifecycle points.
- Pairing init also keeps generated Stacklit artifacts out of accidental task
  diffs by requiring them to be intentionally tracked, ignored, privately
  excluded, or otherwise protected by the generated project-local setup.
- Automatic pairing lifecycle refresh uses `stacklit diff` to skip no-op refresh,
  runs `stacklit generate-json -o stacklit.json --parse-workers 3`, runs
  `stacklit init-insights`, regenerates `stacklit.json` when insights change, and
  does not run `stacklit ai-summary`. Manual project-local refresh may include
  AI-summary only when the generated hook script is invoked with its explicit AI
  argument.
- Pairing init never writes repo-specific Stacklit paths into
  `~/§BRAND_GLOBAL_DIRNAME§/AGENT_TOOLS.md`.

MAS runtime behavior:

At runtime, §BRAND_NAME_TITLE§ never runs Stacklit in task worktrees. When
`§BRAND_ENV_PREFIX§_ENABLE_STACKLIT` is truthy, worktree creation, claim,
reviewer worktree recovery and submit-for-review copy
`<project_root>/stacklit.json` to `<worktree>/stacklit.json`. Its paths are
relative to the project root, so the copy is used as is. A missing repo-root
index is reported as a warning and leaves the worktree without one.

`<project_root>/stacklit.json` is not refreshed by any agent. It is owned by the
same lifecycle git hooks as in Pairing mode (`post-commit`, `post-checkout`,
`post-merge`, `post-rewrite`), so it tracks committed state and does not reflect
uncommitted changes. `wt-merge` advances the integration branch without firing
those hooks, so a successful merge also starts a detached coordinator run
without waiting for it; a failure to start one is reported as a merge warning.
MAS init installs the hooks when any
`§BRAND_ENV_PREFIX§_ENABLE_*` index gate is truthy, and fails on an unmanaged hook
collision rather than leaving indexes that never refresh. On start, the
orchestrator supervisor reinstalls the hooks when they are missing or no longer
match the current gates, `scip_search` config and repository layout. This
covers projects initialized before MAS init installed them; a failure there is
written to the alerts log and does not stop the supervisor. Worktrees set their
own `core.hooksPath` and therefore do not inherit those hooks, which is why task
worktrees receive copies of the repo-root indexes.

Task-local `stacklit.json` is copied for prompt context only. §BRAND_NAME_TITLE§ requires
`stacklit.json` to be either tracked or ignored before the task-local copy.
When it is tracked, §BRAND_NAME_TITLE§ marks only that task worktree copy as skip-worktree
before replacing it. When it is ignored, the task-local copy remains
ignored. §BRAND_NAME_TITLE§ rejects the unsafe middle state where `stacklit.json` is neither
tracked nor ignored, preserving the clean task-review invariant.

Stacklit generation failures degrade gracefully at runtime. §BRAND_NAME_TITLE§ still spawns
the agent and omits Stacklit prompt guidance when no task-local or project-root
`stacklit.json` is available. If a previously generated project-root index is
available after a failed root refresh, prompts may still include it as an
available repository snapshot; agents are instructed to verify behavior against
source files before editing. Task worktrees run no Stacklit subprocess; a
failed copy is reported as a warning and does not block the lifecycle
transition that requested it.

Pairing SessionStart and MAS prompts advertise Stacklit only when they have an
explicit current-session index path. Agents must not infer index locations from
global guidance.

Explicit non-goals: §BRAND_NAME_TITLE§ does not install `stacklit-cli`, run `stacklit view`,
generate `stacklit.html`, or curate Stacklit insights. Operators install
Stacklit, commit their curated Stacklit inputs, and choose whether to commit or
ignore generated indexes and insights.

### Semble (`§BRAND_ENV_PREFIX§_ENABLE_SEMBLE`)

Semble is an optional external semantic repository search tool. It is strict
opt-in.

`§BRAND_ENV_PREFIX§_ENABLE_SEMBLE` is process-local activation, not durable project state.
Values are trimmed and compared case-insensitively:

| Value | Meaning |
|-------|---------|
| `1`, `true` | Enable Semble activation for the current init/runtime process when Semble is installed and offline-ready |
| unset, empty, `0`, `false` | Keep Semble disabled for the current init/runtime process |

Pairing init behavior:

- Truthy `§BRAND_ENV_PREFIX§_ENABLE_SEMBLE` during pairing `§BRAND_BINARY_NAME§ init` ensures the project root
  has a physical `.sembleignore` safety file before pairing SessionStart
  advertises Semble.
- The pairing `.sembleignore` excludes §BRAND_NAME_TITLE§ runtime state, generated indexes, and
  common credential patterns. Projects with sensitive source-adjacent files
  should add their own project-specific patterns before enabling Semble.
- Pairing SessionStart advertises Semble only when the current project root has
  the required safety artifact and Semble is available for that session.
- Pairing init never writes repo-specific Semble target roots into
  `~/§BRAND_GLOBAL_DIRNAME§/AGENT_TOOLS.md`.

MAS runtime behavior:

§BRAND_NAME_TITLE§ validates Semble and injects MAS Semble prompt guidance only when
`§BRAND_ENV_PREFIX§_ENABLE_SEMBLE` is truthy, the `semble` CLI is present, offline validation
succeeds, and the target root is safe to index.

During `§BRAND_BINARY_NAME§ init --spec`, a truthy `§BRAND_ENV_PREFIX§_ENABLE_SEMBLE` lets §BRAND_NAME_TITLE§ perform a
controlled init-time prewarm when `semble` is available. The prewarm uses a
temporary one-file fixture outside the project/worktree and may contact
Hugging Face or the local model cache path to populate the Semble/model2vec/Hugging
Face cache. After prewarming, §BRAND_NAME_TITLE§ performs offline validation with
`HF_HUB_OFFLINE=1` against the same fixture shape. `§BRAND_BINARY_NAME§ toolchain install`
also prewarms the model, after installing Semble or when an installed Semble's
model is not cached; see TOOLCHAIN.md.

After installing or prewarming Semble, operators should set `HF_HUB_OFFLINE=1`
in the shell or service environment that launches §BRAND_NAME_TITLE§ agents when they want to
guarantee unattended work cannot trigger model downloads. Agent prompt and
SessionStart command examples remain plain `semble ...` commands; offline mode is
an operator/runtime environment choice, not agent routing syntax.

The implementation-owned Semble validation timeout constant applies to both the
init-time prewarm and offline validation and defaults to 30 seconds. The
`§BRAND_BINARY_NAME§ toolchain install` prewarm and `§BRAND_BINARY_NAME§ toolchain doctor` offline check run without
that timeout, like the toolchain's other commands. Semble diagnostics
are bounded diagnostics: §BRAND_NAME_TITLE§ reports concise operator-visible cases such as a
missing executable, model unavailable offline, or Semble execution failure
without dumping raw command output, cache contents, or file contents. A model
unavailable offline, as after a Semble upgrade changes its default model, names
the repair: `§BRAND_BINARY_NAME§ toolchain install --tool semble --yes`. Semble
failures are non-blocking for MAS agent spawn; §BRAND_NAME_TITLE§ omits Semble prompt guidance
when Semble is disabled, unavailable, or not offline-ready.

Semble prompt guidance is scoped to explicit local roots. Task agents search
their task worktree root; reviewer agents search the reviewer worktree root; an
orchestrator may search the project root only when runtime and worktree
exclusions make that root safe. §BRAND_NAME_TITLE§ should prefer local paths over remote Git
URL indexing for MAS.

After removing a task worktree, §BRAND_NAME_TITLE§ starts a detached, best-effort
`semble clear orphans` so deleted worktree indexes do not accumulate. Semble's
cache is per user, so this also clears orphaned indexes of other projects.

Semble reads physical `.sembleignore` files while walking directories.
`.sembleignore` is directory-scoped, not global, so a task worktree needs its
own file before Semble is advertised there. Git private excludes hide generated
worktree `.sembleignore` files from task diffs, but Git excludes do not replace
the physical `.sembleignore` that Semble reads.

Default generated `.sembleignore` entries exclude §BRAND_NAME_TITLE§ runtime state, generated
indexes, and common credential files:

```gitignore
§BRAND_PROJECT_DIRNAME§/
.worktrees/
stacklit.json
*.scip
.env
.env.*
*.env
credentials.*
secrets.*
*secret*.*
*.pem
*.key
*.p12
*.pfx
*.jks
*_rsa
*_dsa
*_ecdsa
*_ed25519
*.keystore
*.truststore
config/secrets/
**/secrets/
serviceAccountKey.json
*-credentials.json
```

Projects with sensitive source-adjacent files should add project-specific
ignore patterns before enabling Semble.

Explicit non-goals: §BRAND_NAME_TITLE§ does not vendor Semble, implement semantic search
inside §BRAND_NAME_TITLE§, automatically install Semble or Python dependencies, automatically
install or download models outside the controlled init and `toolchain install` prewarms, run `semble init`,
use Semble MCP in this milestone, rely on remote Git URL indexing for MAS,
make Semble required, replace Stacklit, SCIP, `rg`, `ast-grep`, or direct
source reads, or guarantee semantic result relevance. Semble results are
candidates only; source reads remain the evidence.

### SCIP Search (`config.scip_search`)

`scip-search` is an optional external repository-navigation tool. It is strict
opt-in.

`§BRAND_ENV_PREFIX§_ENABLE_SCIP_SEARCH` is process-local activation, not durable project
state. Values are trimmed and compared case-insensitively:

| Value | Meaning |
|-------|---------|
| `1`, `true` | Enable SCIP activation for the current init/runtime process |
| unset, empty, `0`, `false` | Keep SCIP disabled for the current init/runtime process |

`config.scip_search` is the durable language allowlist written under
`§BRAND_PROJECT_DIRNAME§/state.yaml` by `§BRAND_BINARY_NAME§ init --spec`. It does not activate MAS indexing by
itself; it only limits which detected languages §BRAND_NAME_TITLE§ may index after the
environment gate is truthy.

Use repeated `--scip-search <language>` options during init to set an explicit
allowlist:

```bash
§BRAND_ENV_PREFIX§_ENABLE_SCIP_SEARCH=1 §BRAND_BINARY_NAME§ init --spec goal.md --scip-search go --scip-search typescript --scip-search python
```

Supported `--scip-search <language>` values are exactly `go`, `typescript`, and
`python`. During MAS `§BRAND_BINARY_NAME§ init --spec`, when no explicit `--scip-search` value
is supplied and `§BRAND_ENV_PREFIX§_ENABLE_SCIP_SEARCH` is truthy, §BRAND_NAME_TITLE§ auto-detects supported
languages from git-tracked code and writes the detected allowlist to
`config.scip_search`.

Pairing init behavior:

- Truthy `§BRAND_ENV_PREFIX§_ENABLE_SCIP_SEARCH` during pairing `§BRAND_BINARY_NAME§ init` asks §BRAND_NAME_TITLE§ to
  autodetect repo-specific SCIP indexing roots and install or verify
  project-local `§BRAND_BINARY_NAME§-index.sh` Git hook plumbing for supported languages.
- Repeated `--scip-search <language>` flags restrict which languages pairing init
  considers, but they are not root or working-directory selections.
- Repeated `--scip-search-plan <language>=<values>` flags provide explicit
  pairing hook roots when monorepo autodetection is not the desired plan:
  `go=<module-root>`, `typescript=<cwd>,<project-root>`, or
  `python=<cwd>[,<target-only>]`. Values may be repo-relative or absolute paths
  under the repo root. Repeating the same language adds multiple input roots to
  that language's aggregate index. Overrides replace autodiscovery for that
  language. These overrides are used only for project-local pairing hook
  generation; full workspace init rejects the flag, and the values are not
  persisted to MAS `config.scip_search`. If `--scip-search <language>` is also
  supplied, every override language must be in that allowlist.
- The generated project-local hook writes one final `<language>.scip` file per
  language by running each per-root indexer into a temporary SCIP file and then
  calling `scip-search aggregate-index --project-root <repo>`. This aggregation
  runs even for a single root so final result paths are repo-root relative.
- Pairing lifecycle refresh skips a language when its generated aggregate index
  exists and is newer than all relevant source roots. If any source root is
  newer, §BRAND_NAME_TITLE§ rebuilds that language's temporary indexes and aggregate output.

MAS runtime behavior:

§BRAND_NAME_TITLE§ generates MAS SCIP indexes and injects `scip-search` prompt guidance only
when `§BRAND_ENV_PREFIX§_ENABLE_SCIP_SEARCH` is truthy and `config.scip_search` contains at
least one supported language for the current target root.

`scip-search` and the language indexers are separate external prerequisites.
Installing `scip-search` does not install the indexers:

| Language | Indexer |
|----------|---------|
| `go` | `scip-go` |
| `typescript` | `scip-typescript` |
| `python` | `scip-python` |

Task indexes live under the task worktree:

```text
<worktree>/§BRAND_PROJECT_DIRNAME§/scip/
```

Project-root indexes are the ones the lifecycle git hooks write, as in Pairing
mode, and no agent refreshes them. The orchestrator prompt lists each configured
language whose index exists at:

```text
<project_root>/<language>.scip
```

A language the hooks stop indexing while it is still in `config.scip_search`,
for example because it no longer has an indexable root, keeps its last
`<language>.scip`, and the orchestrator prompt keeps listing it. Delete the file
to stop that. Projects that ran earlier versions may also have
`<project_root>/§BRAND_PROJECT_DIRNAME§/scip/*.scip` files, written by the orchestrator refresh
those versions ran. Nothing reads or refreshes them any more, and they can be
deleted.

Each repo-root language index is an aggregate index: the hooks run one or more
language indexers into temporary SCIP files, then write the final
`<language>.scip` with `scip-search aggregate-index --project-root <project_root>`.
Document paths are relative to the project root.

A root whose indexer fails is left out of the aggregate, and the hooks say so
on stderr (`failed to index <language> SCIP root <root>; skipping it`). A
TypeScript root gets one retry first: when `scip-typescript` cannot use the
root's own tsconfig, for example one that extends a file a tool generates
outside the repository, the hooks index every source under the root with a
fallback tsconfig written to their staging directory under `.git`, with no
`extends` and neutral compiler options, and say so on stderr (`indexed
typescript SCIP root <root> with a fallback tsconfig`). Cross-file resolution
can then be weaker than with the project's own options (path aliases, JSX),
and files that config excludes are indexed too, except `node_modules` and
independently planned descendant roots. Those roots keep their own index inputs,
so fallback discovery does not duplicate their documents in the aggregate.

Task indexes are never generated. At worktree creation, claim, reviewer worktree
recovery and submit-for-review, §BRAND_NAME_TITLE§ re-roots each repo-root index into the
task worktree:

```bash
scip-search reroot --index <project_root>/<language>.scip --project-root <worktree> --out <worktree>/§BRAND_PROJECT_DIRNAME§/scip/<language>.scip
```

Only the index's project root changes, so `scip-search` output names the
worktree. A task index reflects the repo-root index when it was copied: it can
lag the worktree by one repo-root refresh and never includes the task's own
edits.

Failures degrade gracefully at runtime. If an enabled language has no repo-root
index or fails to re-root, §BRAND_NAME_TITLE§ still spawns the agent and omits that language
from the `scip-search` prompt guidance. If no index is available, §BRAND_NAME_TITLE§ omits the
`scip-search` prompt section entirely. Runtime `scip-search reroot` subprocesses
are bounded by an implementation-owned 90-second timeout; failures are isolated
to the affected language and reported as warnings. A `scip-search` without the
`reroot` command fails every language with a warning naming the upgrade command.

Pairing SessionStart and MAS prompts advertise SCIP only when they have explicit
current-session index paths. Agents must not search for default SCIP indexes or
infer paths from global guidance.

Explicit non-goals: §BRAND_NAME_TITLE§ does not build, vendor, auto-install, daemonize, watch,
cache, or wrap `scip-search` or its language indexers. Operators install and
maintain `scip-search`, `scip-go`, `scip-typescript`, and `scip-python`
separately.

### Functional Clusters (`§BRAND_ENV_PREFIX§_ENABLE_FUNCTIONAL_CLUSTERS`)

`functional-clusters` is an optional external repository-analysis tool. It is
strict opt-in and consumes §BRAND_NAME_TITLE§-generated artifacts when Stacklit and SCIP
prerequisites are also active.

`§BRAND_ENV_PREFIX§_ENABLE_FUNCTIONAL_CLUSTERS` is process-local activation, not durable
project state. Values are trimmed and compared case-insensitively:

| Value | Meaning |
|-------|---------|
| `1`, `true` | Enable Functional Clusters artifact generation, refresh, and prompt guidance when prerequisites are available |
| unset, empty, `0`, `false` | Keep Functional Clusters disabled for the current process |

The standard artifact path is target-local:

```text
<project_root>/functional-clusters.json
<worktree_root>/functional-clusters.json
```

Refresh requires all of these to be true for the current process:

- `§BRAND_ENV_PREFIX§_ENABLE_FUNCTIONAL_CLUSTERS` is truthy.
- `§BRAND_ENV_PREFIX§_ENABLE_STACKLIT` is truthy.
- `§BRAND_ENV_PREFIX§_ENABLE_SCIP_SEARCH` is truthy and `config.scip_search` lists at least one SCIP language.

The repo-root index hooks build Functional Clusters after Stacklit and SCIP,
from temporary exports in this order:

```bash
stacklit export-architecture -i stacklit.json -o <tmp>/stacklit-architecture.json
scip-search graph-export --index <language>.scip -o <tmp>/<language>-scip-graph.json
functional-clusters build --scip-graph <tmp>/<language>-scip-graph.json --stacklit-architecture <tmp>/stacklit-architecture.json -o functional-clusters.json
```

Task worktrees get a copy of `<project_root>/functional-clusters.json` at the
same lifecycle points as the other indexes; §BRAND_NAME_TITLE§ never runs the build there. A
missing repo-root artifact degrades like other refresh failures: §BRAND_NAME_TITLE§ reports a
warning, omits the worktree artifact, and does not block the lifecycle
transition that requested the refresh.

Pairing SessionStart and MAS prompts advertise Functional Clusters only when
`§BRAND_ENV_PREFIX§_ENABLE_FUNCTIONAL_CLUSTERS` is truthy and the target-local
`functional-clusters.json` exists. They supply the explicit artifact path for:

```bash
functional-clusters list --clusters <project_root>/functional-clusters.json
functional-clusters explain --clusters <project_root>/functional-clusters.json '<exact-member-symbol>'
```

The artifact is advisory and may be stale. Agents must verify behavior against
source files before editing or claiming success.

§BRAND_BINARY_NAME§ toolchain can install `functional-clusters`; §BRAND_NAME_TITLE§ does
not infer alternate artifact locations, expose temporary Stacklit architecture or
SCIP graph exports to agents, or make cluster membership authoritative.

### Bash Policy (`§BRAND_ENV_PREFIX§_ENABLE_BASH_POLICY`)

`bash-policy` is an optional standalone CLI that installs provider-aware bash
command policy hooks. `§BRAND_BINARY_NAME§ init` runs `bash-policy init`, then
`bash-policy activation on`, only when `§BRAND_ENV_PREFIX§_ENABLE_BASH_POLICY`
is truthy. Selected providers are delegated to the standalone CLI;
`§BRAND_BINARY_NAME§ toolchain` selects `bash-policy` in the `balanced` and
`full` profiles. §BRAND_NAME_TITLE§ prints a warning and continues when the
executable is missing or either command fails.
§BRAND_NAME_TITLE§ does not vendor or implement the policy engine.
Agents type `rtk` before their commands, and a native `Bash(...)` deny/ask rule does
not match the prefixed form; `bash-policy` in `on` mode evaluates the command
without the prefix and still blocks it. See
[Customizing Agent Tools](CUSTOMIZING_AGENT_TOOLS.md#session-token-reduction-tools).

`§BRAND_ENV_PREFIX§_ENABLE_BASH_POLICY` is process-local activation, not durable project state.
Values are trimmed and compared case-insensitively:

| Value | Meaning |
|-------|---------|
| `1`, `true` | Ask `§BRAND_BINARY_NAME§ init` to write `.bash-policy.yaml`, run `bash-policy init`, and run `bash-policy activation on` for selected providers |
| unset, empty, `0`, `false` | Skip all `bash-policy init` and activation calls for the current init process |

When enabled, `§BRAND_BINARY_NAME§ init` runs:

```bash
bash-policy init --provider <selected_provider> --policy-artifact-root <project_root>
bash-policy activation on --provider <selected_provider> --policy-artifact-root <project_root>
```

Pairing init derives the provider from selected agents. Full workspace init
includes Claude by default and adds selected provider flags. If the executable
is missing or either command fails,
`§BRAND_BINARY_NAME§ init` prints a warning and continues with the rest of
initialization.

### Agent Execution Timeouts

Set per role by `timeouts.execution` in `pipeline.yaml`:

| Role | Timeout |
|------|---------|
| Orchestrator | 4 hours |
| Coder, Code Reviewer | 4 hours |
| All other roles | 2 hours |

A doer and its reviewer must have the same timeout; otherwise the role with the shorter one hits it first and restarts without its earlier context ([await primitives](../specs/protocols/await-primitives.md#the-six-clocks)).

A session that shows progress (below) within the last `agent_progress_timeout` when its timeout elapses is extended, once, to twice the timeout. The two Deep Review roles are not extended.

When the timeout passes without recent progress, or the extension ends, the supervisor kills the CLI, resets the agent to IDLE and retries after a delay. A session ended while still active is not counted as a crash. The third such session on a task without a submission or handoff blocks the task, with a `blocked_reason` starting `execution_budget_exhausted:`.

During active task execution, the supervisor also watches for observable progress. Progress means a meaningful task-state change, worktree HEAD/status change including untracked files, or provider stdout/stderr activity. If no progress is observed for `agent_progress_timeout`, the supervisor cancels the provider process, waits for it to exit, transitions the still-owned executing task to `BLOCKED`, cleans its worktree, and records the diagnostic in `blocked_reason`. The watchdog polls at `agent_progress_timeout / 4`, capped at 15 seconds.

**Note:** Doer roles now use `doer_max_wait`; legacy `coder_max_wait` is still accepted for existing state files but new projects should use `doer_max_wait`.

## Tuning Guidelines

### Short Tasks (<10 min)
```yaml
config:
  heartbeat_interval: 30
  lease_duration: 900       # 15 min
  doer_max_wait: 600       # 10 min
  max_coder_iterations: 5   # Escalate fast
```

### Long Tasks (30min-5hr)
```yaml
config:
  heartbeat_interval: 60
  lease_duration: 3600      # 1 hour
  doer_max_wait: 18000     # 5 hours
  max_coder_iterations: 15  # More iterations
```

### Network Filesystems (NFS, SMB)
```yaml
config:
  heartbeat_interval: 90    # Less frequent writes
  lease_duration: 2700      # 45 min
  # fsnotify may not work -- agents fall back to polling
```

### Fast Feedback
```yaml
config:
  max_coder_iterations: 5   # Escalate faster
  max_review_cycles: 3      # Fewer rejection cycles
  heartbeat_interval: 30    # Faster crash detection
```

### Rejection RCA Gate (`high_churn_rejection_threshold`)

Set `config.high_churn_rejection_threshold` to the number of durable rejections
that requires a classified RCA and recovery disposition before a task can resume.
Unset or non-positive values use **4**. Lower it to investigate churn earlier;
raise it when more review cycles are expected, considering `max_review_cycles`
separately: existing budget escalation takes precedence if both fire on the same
verdict. The count spans attempts, and after a gate closes a further threshold's
worth of rejections is required to re-gate. Review budgets and planning-churn
detection remain active. Recovery uses `record-rejection-rca`, then
`resume-rejection-rca`, then the authorized `unblock-task` form; raising the
threshold does not clear an already-open gate.

When a rejection was a product defect, the RCA also names each requirement,
design choice or demanded proof behind it and whether it still holds. One that
should change is corrected in its own document before the task resumes; one that
waits for its owner keeps the task on hold until the answer is recorded.
`human_override` resumes the task in any case, with a rationale.

### Auto-Resume (`auto_resume`)

When enabled, agents automatically resume the system at CHECKPOINT and COMPLETED sprint states instead of blocking for manual `§BRAND_BINARY_NAME§ resume`. Defaults to `false`.

- **At init time:** `§BRAND_BINARY_NAME§ init --auto-resume "Goal"`
- **At runtime:** Press `y` in the TUI to toggle, or use the operator CLI:

```bash
§BRAND_BINARY_NAME§ config get config.auto_resume --json
§BRAND_BINARY_NAME§ config set config.auto_resume true --json
§BRAND_BINARY_NAME§ config set config.auto_resume false --json
```

The setter accepts exactly `true` or `false`, refuses identified agents, and
returns the committed Boolean `value` with outcome `set` or `unchanged`.
Repeating a value succeeds. This key uses neither `--replace` nor `--reason`;
passing those flags is rejected. Mutation audit metadata goes to stderr, while
`--json` keeps stdout machine-readable.

The write itself changes no mode, sprint or task state, but running agents act
on it at their next state poll. Enabling it while the sprint is at CHECKPOINT
or COMPLETED releases that gate (a transition checkpoint only for the
orchestrator); at COMPLETED this archives the sprint and starts the next one, or
stops the system on goal completion. If the current gate must hold, run
`§BRAND_BINARY_NAME§ pause` before enabling auto-resume.

Use `§BRAND_BINARY_NAME§ pause` (or `p` in TUI) for a hard stop — pause is never auto-resumed.
Neither is `§BRAND_BINARY_NAME§ stop`: it takes precedence over a waiting checkpoint or completed
sprint, so waiting agents exit and the gate stays as it was for the next start.

### No Follow-Up (`no_follow_up`)

When enabled, §BRAND_NAME_TITLE§ suppresses top-level `pipeline-transitions` (cross-sub-pipeline transitions). Subpipeline-local transitions still run normally, but cross-sub-pipeline follow-up transitions are not shown in status, auto-executed, or allowed through `§BRAND_BINARY_NAME§ proceed`. Defaults to `false`.

- **At init time:** `§BRAND_BINARY_NAME§ init --no-follow-up "Goal"`
- **State config:** `no_follow_up: true`

### Worktree Setup (`post_worktree_cmd`)

Worktrees are bare checkouts — they lack build artifacts like `node_modules/`, `vendor/`, or compiled outputs. The `post_worktree_cmd` config field specifies a shell command that runs after every worktree creation, ensuring agents have a build-ready workspace.

**Setting it:**

- **At init time:** `§BRAND_BINARY_NAME§ init "Goal" --post-worktree-cmd "npm install"`
- **Auto-detection:** When `--post-worktree-cmd` is not provided, `§BRAND_BINARY_NAME§ init` checks for `package.json` in the project root (and immediate subdirectories for monorepo layouts) and suggests the appropriate install command based on the lockfile. For a single subdirectory (e.g. `web/`), it suggests `cd web && npm install`. For multiple subdirectories, it prompts for manual configuration:

  | Lockfile detected | Suggested command |
  |-------------------|-------------------|
  | `pnpm-lock.yaml` | `pnpm install` |
  | `yarn.lock` | `yarn install` |
  | `bun.lockb` / `bun.lock` | `bun install` |
  | `package-lock.json` (or none) | `npm install` |

- **After merge:** If `post_worktree_cmd` is still unset and a successful merge introduces an unambiguous Node project layout on the integration branch, `§BRAND_BINARY_NAME§ wt-merge` auto-populates the same detected command. Ambiguous layouts still require manual configuration.
- **After init:** Read with `§BRAND_BINARY_NAME§ config get config.post_worktree_cmd --json`; set with `§BRAND_BINARY_NAME§ config set config.post_worktree_cmd "your command" --json`. The general `get config.post_worktree_cmd` query remains supported. An identical value is a no-op; replacing a different value requires `--replace --reason "..."`. Comparison and mutation are atomic, so merge detection cannot overwrite an operator value committed first. The setter stores the command without running it and does not restart existing sessions. See [Changing worktree setup during a run](SUPPORT.md#changing-worktree-setup-during-a-run) for validation, authority, concurrency, and process-log-only audit semantics.
- **Ignore what it generates:** a claim is refused when setup leaves more than 500 uncommitted files that git does not ignore. Add a rule to `.gitignore`, or to `.git/info/exclude` to keep it out of the repository, then retry.
- **Timeout:** each setup call is bounded by `post_worktree_cmd_timeout_seconds` (default 1800 s), counted once the call holds the worktree and covering the retry. A setup that exceeds it is killed with the processes it started (on Windows, only while its shell lives) and fails closed with a `timed out after` diagnostic. Raise it for slow cold setups; lower it where a hanging network fetch is the likely failure. Set it by editing state.yaml.
- **Missing-command warning:** When `--post-worktree-cmd` is not provided and auto-detection cannot select one command—because no Node layout exists or multiple Node projects are present—`§BRAND_BINARY_NAME§ init` explains the risk (task worktrees are fresh checkouts with no dependencies or build artifacts) and asks for confirmation before creating the workspace. Answering anything but `y` cancels initialization before any workspace data is written. `--yes` auto-confirms; scripted callers with no answerable input get the warning and continue.

For an empty repository, continuing without a command is valid. After scaffolding merges,
an unambiguous supported layout may be detected automatically; otherwise the operator
validates and sets the command. There is no planner declaration or automatic configuration
of custom workflows. Bootstrap artifacts must be gitignored or already committed, and
a second run must change nothing observable. Git status must stay clean.

**Behavior:** The command runs via `sh -c` in the worktree directory, and it must succeed. A failure fails closed rather than warning: a task claim aborts before the claim is recorded (and the claiming agent is marked degraded with reason `claim_worktree_setup_failed`, so it stops claiming instead of retrying every task), a reviewer session releases its claim back to the task's reviewable status (the task is not blocked, so review-ready work survives), and `§BRAND_BINARY_NAME§ wt-create` exits non-zero. Doer resumes after a handoff or restart enforce it too. The failing worktree is left on disk so the command can be re-run against it. Setups of one worktree never run concurrently (a second claim waits up to 30 minutes, then fails closed), and a failed run is retried once after 2 s before anything fails. The recorded diagnostic is the masked, truncated command, the worktree path, the exit status, and the path of a private output file: the last 64 KiB of each failed attempt's output is kept only in `§BRAND_PROJECT_DIRNAME§/worktree-setup/<worktree>-<digest>.log` (mode 0600). The output itself is never logged or stored in state, anomalies or alerts — a setup command can print secrets §BRAND_NAME_TITLE§ has no way to mask, such as a database URL loaded from a worktree env file. Read that file, or rerun the command in the named worktree, to see why it failed. When a later setup of the same worktree passes, setup-failure degradation recorded for that task before it is cleared automatically, and a failure published after that pass does not degrade. There is no warn-only mode.

**Ignored env files:** Worktrees are created from committed files, so untracked `.env` files are not present by default. Set `copy_worktree_env_files: true`, initialize with `§BRAND_BINARY_NAME§ init "Goal" --copy-worktree-env-files`, or set `§BRAND_ENV_PREFIX§_ENABLE_COPY_ENV_FILES=true` during init to explicitly authorize §BRAND_NAME_TITLE§ to copy root-level env files before `post_worktree_cmd` runs. Eligible files are regular files only and must match exactly one of these root-level patterns: `.env`, `.env.*`, `*.env`, `.envrc`. The `*.env` pattern includes names such as `secrets.env` when they are ignored. §BRAND_NAME_TITLE§ verifies the source is ignored, configures the task worktree private exclude (or, when your `core.excludesFile` prevents that, requires your rules to ignore the destination already), verifies the destination path is ignored, and then copies only when the destination is missing. A file that mentions a runtime-input variable name or a `config.agent_env_deny` name is not copied ([Runtime inputs](#runtime-inputs), [Withheld environment variables](#withheld-environment-variables)). Unsafe cases are warning-only and path-only; contents are not logged.

`.envrc` is included because direnv setup is commonly required for build/test commands, but it is shell configuration. Enabling this option authorizes copying local shell environment setup as well as env values. Custom names such as `.flaskenv` are not copied in this v1 behavior.

**Coder fallback:** With `post_worktree_cmd` configured, a coding worktree reaching an agent has already had that command succeed — a failure would have aborted the claim — so this fallback applies mainly when no command is configured, or when the worktree drifts mid-session. If a coding worktree still lacks declared project dependencies during validation, coder prompts pre-authorize rerunning the configured project-scoped bootstrap command. Coders first query `§BRAND_BINARY_NAME§ get config.post_worktree_cmd --json`; when configured, they may run that command from the task worktree. If absent, they may use only the repo's existing lockfile-preserving install workflow. They must not edit manifests or lockfiles, install global/system tools, or add/upgrade/remove dependencies unless the task scope explicitly requires it.

## System Modes

| Mode | Agents | Heartbeats | Set by |
|------|--------|------------|--------|
| `RUNNING` | Work normally | Yes | `§BRAND_BINARY_NAME§ resume` / `§BRAND_BINARY_NAME§ start` |
| `PAUSED` | Block, don't claim | Yes | `§BRAND_BINARY_NAME§ pause` |
| `STOPPED` | Exit cleanly | Stop | `§BRAND_BINARY_NAME§ stop` |
| `CIRCUIT_BREAKER_TRIPPED` | Halt | Yes | `§BRAND_BINARY_NAME§ analyze` on a `HALT` response |

**PAUSED**: Agents stay alive, resume instantly. Use for manual edits.
**STOPPED**: Agents exit, including those waiting at a pause, a checkpoint or a completed sprint, with or without auto-resume. Must restart manually. Use for end of session.

```
RUNNING <-> PAUSED (§BRAND_BINARY_NAME§ pause / §BRAND_BINARY_NAME§ resume)
RUNNING -> STOPPED (§BRAND_BINARY_NAME§ stop)
STOPPED -> RUNNING (§BRAND_BINARY_NAME§ start, then restart agents)
CIRCUIT_BREAKER_TRIPPED -> RUNNING (§BRAND_BINARY_NAME§ resume, after review/remediation)
```

Only `HALT` is a circuit-breaker trigger and selects
`CIRCUIT_BREAKER_TRIPPED`; execution does not continue after that response.
`WARNING` is observation-only. A non-trigger hard `CHECKPOINT` response keeps
mode `RUNNING`, leaves circuit-breaker status `OK` and `current_trigger` empty,
and sets `sprint.status` to `CHECKPOINT`. This gates downstream transition
creation, while doer/reviewer work already available in the sprint may continue.

For provider-audit degradation, analysis classifies qualifying evidence as
`ACKNOWLEDGED_HISTORICAL`, `NEW`, or `CONTINUING`. `NEW` and `CONTINUING`
default to `CHECKPOINT`; `HALT` requires at least one registered agent whose
provider exactly matches the anomaly provider and degraded health for every
exact match at the same agent ID, provider, PID, and registration time. Alias,
missing-identity, missing-health, and stale/mismatched-epoch joins are unknown
and remain non-halting. `OBSERVABILITY_DEGRADED` alone does not trip mode.

After reviewing an active circuit-breaker response, run exactly
`§BRAND_BINARY_NAME§ resume`. Resume resolves its history entry and clears
`current_response`; a `HALT` acknowledgement also clears trigger state. The
resolved response timestamp remains the evidence boundary, so unchanged
evidence is subsequently `ACKNOWLEDGED_HISTORICAL`/`WARNING`. Older state and
history without `current_response`, `response`, `classification`, or
`explanation` remain readable; legacy `TRIGGERED` history still participates in
acknowledgement.

`§BRAND_BINARY_NAME§ tui` also auto-checkpoints when all non-terminal planned tasks are BLOCKED (sprint stalled), since no agent can make further progress without human intervention.

## Status Diagnostics

`tasks.claimable` and `tasks.reviewable` are aggregate task-readiness counts
across all configured doer and reviewer roles, respectively. Their role-level
breakdowns are `tasks.claimable_by_role` and `tasks.reviewable_by_role`; each is
a deterministic, role-sorted list of `role` and `count` entries, including
configured roles whose count is zero. Each aggregate equals the sum of its
role-level entries. Rejected doer work reserved by an unexpired ownership lease
is not available to the role queue, although its current owner can reclaim it
directly. Unowned work and work whose lease expired are ready again; an assigned
task without `lease_expires` fails closed until repaired. Missing-role repair
uses the same readiness boundary, so it does not start an agent for reserved or
malformed ownership.

The explicit legacy fields preserve the former built-in-role counts:
`tasks.legacy_coder_claimable` reports coder work and
`tasks.legacy_code_reviewer_reviewable` reports code-reviewer work. These fields
and the legacy dashboard/work-queue lines are always present. Their historical
lifecycle-level semantics do not account for rejected-task ownership and can
therefore include work reserved by another agent. Use the aggregate and
role-level fields for pipeline-wide scheduling decisions.

Agent capacity is reported separately under `agent_capacity`: `live` counts
current registrations, `free` counts live, non-degraded agents in `IDLE`, and
`degraded` counts current degraded capacity. `agent_capacity.by_role` provides
the same live/free/degraded values in deterministic role order. These capacity
values describe agents, not task readiness, and never change the claimable or
reviewable task counts.

For a completed sprint with approved but unmerged planning output, the
phase-handoff diagnostic uses `phase_handoff.merge_required`. It lists every
blocking task as a `task_id` and an `action`; run the required
`§BRAND_BINARY_NAME§ wt-merge <task-id>` operator action for each entry.
This merge prerequisite is separate from wake-trigger reporting in
`orchestrator_state.trigger`, so an idle wake trigger does not clear or conceal
the handoff blocker.

The `integration` section reports the live integration gate whichever wake
trigger wins: status, reason code, the task IDs holding it and guidance. The
dashboard shows the first ten IDs of each list with a count of the rest;
JSON and YAML carry the full lists.

Status is read-only: it reports these diagnostics but performs no task or
sprint transition and does not merge planning output.

## Checkpoint Summary

When the sprint reaches a checkpoint, §BRAND_NAME_TITLE§ auto-invokes the orchestrator's CLI
(its role default: `default_doer_cli` or `§BRAND_ENV_PREFIX§DEFAULT_DOER_CLI`, then `default_cli`)
with the `checkpoint-summary` skill and writes the latest report to
`§BRAND_PROJECT_DIRNAME§/checkpoint-summary.md`. The operation is best-effort: nothing depends on
the report being created. Set `auto_checkpoint_summary: false` in
`§BRAND_PROJECT_DIRNAME§/state.yaml` to disable it and produce summaries manually instead.

The CLI runs in the background of the orchestrator supervisor, one summary at a time, so the
orchestrator keeps working while it runs. A checkpoint raised meanwhile keeps its obligation, and the
next poll after the running summary ends claims it. Each summary covers only the tasks merged since
the previous checkpoint (or the sprint start), newest first and at most 25; the report says how many
earlier tasks in that window it leaves out. The prompt limits reading to those tasks' own plan,
architecture and spec artifacts, and asks for the report within one turn, without subagents, wakeups or
background work; Claude also runs it with `--disallowedTools Task`. A full review of everything the
run produced remains a manual `checkpoint-summary` skill run.

The orchestrator emits the report once per checkpoint, whichever route created it — its own
`checkpoint` call, the self-heal path, the circuit breaker, the TUI, or a human running the
command. Creating a checkpoint records a durable obligation in `pending_checkpoint_summary`, which the
orchestrator claims and then reports on. It observes that obligation from the two places it
reliably reads fresh state: the pause gate, which covers a supervisor started or parked at a
checkpoint and runs before auto-resume, and its own work-detection poll, which covers a
checkpoint created while it is already waiting. Because the obligation is durable and stored
outside the sprint, it survives another supervisor auto-resuming the checkpoint — including all
the way through sprint completion into a new sprint — and survives a supervisor restart.
Each obligation is claimed once, so a failing CLI is retried no further; the failure is written
to `§BRAND_PROJECT_DIRNAME§/alerts.log` as `CHECKPOINT SUMMARY FAILED`, with the tail of the CLI's output
(secrets masked) when it failed, timed out, or exited without writing the report. Any catalog CLI can emit
the report, launched with its catalog run arguments; an ACP tool (`<cli>-acp`) runs through its CLI
counterpart. The summary does not load the tool's catalog `env_files` (such as `claude.env`); it
inherits the supervisor environment minus `ANTHROPIC_API_KEY`, so settings that exist only in an env file do
not reach it.

The orchestrator also drains any outstanding obligation as its supervisor exits, after waiting for
a summary already running. This covers the
run's last checkpoint: another role can auto-resume a terminal checkpoint through sprint
completion and stop the goal, after which no orchestrator would run again to write the report.
An operator `§BRAND_BINARY_NAME§ stop` starts no new report: one already running is finished, and a
pending obligation stays outstanding for the next orchestrator. A goal-complete stop still gets its report.
The drain is skipped when the supervisor is shutting down on a signal, so an interrupt is not
delayed by report generation: the signal stops a running CLI, and the obligation simply stays
outstanding and is honoured by the next orchestrator, or by running the `checkpoint-summary` skill
manually.
No state lock is held while the CLI runs, and neither the orchestrator nor any reviewer or human
terminal waits for it.

The summary emitter snapshots git status paths and filesystem metadata before
and after the CLI run. Changes outside `§BRAND_PROJECT_DIRNAME§/checkpoint-summary.md` are logged
as an auto-summary failure and change nothing else.

## Task Lifecycle States

| Status | Claimable | Reviewable | Terminal |
|--------|-----------|------------|----------|
| DRAFT | No | No | No |
| DRAFT_CODE | Yes | No | No |
| IMPLEMENTING_CODE | No | No | No |
| CODE_TO_REVIEW | No | Yes | No |
| CODE_REJECTED | Yes | No | No |
| CODE_APPROVED | No | No | No |
| MERGED | No | No | **Yes** |
| BLOCKED | No | No | No |
| ABANDONED | No | No | **Yes** |
| SUPERSEDED | No | No | **Yes** |
| INTEGRATION_FAILED | Yes | No | No |
| | | | |
| **Integration-pair** | | | |
| DRAFT_INTEGRATION_ANALYSIS | Yes | No | No |
| ANALYZING_INTEGRATION | No | No | No |
| INTEGRATION_ANALYSIS_TO_REVIEW | No | Yes | No |
| REVIEWING_INTEGRATION_ANALYSIS | No | No | No |
| INTEGRATION_ANALYSIS_APPROVED | No | No | No |
| INTEGRATION_ANALYSIS_REJECTED | Yes | No | No |
| INTEGRATION_ANALYSIS_CLEAN | No | No | **Yes** |

> **Note:** Status names are pipeline-specific. The tables above show `coding-pair` and `integration-pair` states.
> Other role-pairs use their own names (e.g. `DRAFT_EPIC_PLAN`, `DRAFT_US`).
> See `pipeline.yaml` for the full list.

## Supported CLIs

The `--cli` flag on `§BRAND_BINARY_NAME§ agent` and `§BRAND_BINARY_NAME§ repair-agent-pool` selects which coding agent to invoke. When omitted, the role's [`models.yaml`](#per-role-models) entry applies; otherwise §BRAND_NAME_TITLE§ applies the selected structured profile, then falls back to role-specific config (`config.default_doer_cli` for doers and orchestrators, `config.default_reviewer_cli` for reviewers), role-specific env (`§BRAND_ENV_PREFIX§_DEFAULT_DOER_CLI` for doers and orchestrators, `§BRAND_ENV_PREFIX§_DEFAULT_REVIEWER_CLI` for reviewers), `config.default_cli`, `§BRAND_ENV_PREFIX§_DEFAULT_CLI`, then `claude`. Set built-in defaults at init time with `§BRAND_BINARY_NAME§ init --default-cli <cli>`, `§BRAND_BINARY_NAME§ init --default-doer-cli <cli>`, or `§BRAND_BINARY_NAME§ init --default-reviewer-cli <cli>`; they seed `models.yaml`. Init refuses a CLI whose executable is not on `PATH`, since every agent started with it would fail. `§BRAND_BINARY_NAME§ repair-agent-pool --cli` runs the [`switch-provider`](#per-role-models) checks first when the CLI is not the one the role selects, and starts no agent if one fails.

Use `agent_tools` for project-local custom launch definitions. §BRAND_NAME_TITLE§ executes these as structured argv through `exec.Command`; values are not shell-split. `prompt_transport` is `stdin`, `arg`, or `file`. `contract_key` may reuse a known setup provider such as `codex`, or use `none` when §BRAND_NAME_TITLE§ should not suggest a setup command for the custom tool.

```yaml
config:
  default_doer_profile: careful
  agent_profiles:
    careful:
      cli: cursor
      vars:
        model: gpt-5
  agent_tools:
    cursor:
      executable: cursor-agent
      prompt_transport: file
      run_args: ["--cwd", "{{projectRoot}}", "--prompt-file", "{{promptFile}}", "--model", "{{profile.model}}"]
      contract_key: none
```

Preview the resolved command without launching a provider:

```bash
§BRAND_BINARY_NAME§ agent coder --explain-launch
```

### Per-role models

`§BRAND_PROJECT_DIRNAME§/models.yaml` selects the CLI, and optionally the model, each role launches with. It is read at every agent start, so edits apply to agents started afterwards without re-initialization. `§BRAND_BINARY_NAME§ init --spec` writes it: `--default-doer-cli`, `--default-reviewer-cli` and `--default-cli` seed `defaults`, and roles without a flag stay commented out. A missing or comment-only file changes nothing.

```yaml
defaults:
  doer:     {cli: claude, model: claude-opus-5-5}   # doers and orchestrators
  reviewer: {cli: codex}                             # tool default model
roles:
  architect: {cli: claude, model: claude-fable-5-1}  # overrides the default for one role
```

A model is passed as a first-class launch argument (`--model` for `claude`, `-m` for `codex`); an entry setting a model for any other CLI is refused. Do not also pin a model in an `agent_tools` override of the same CLI. The file is validated at every start: an unknown key, role or CLI, or an empty entry, stops the agent start, and pool repair raises `AUTO REPAIR FAILED`.

A reviewer role, or `defaults.reviewer`, may hold a list that assigns quorum slots in order: item 1 reviews first, item 2 gives the second approval, and slots past the end reuse the last item. A rejection restarts at item 1. With a list, a reviewer claims a task only when its CLI and model match the item for that task's slot, and pool repair starts the reviewer that item names. A single entry binds no claims. Quorum and provider diversity stay in the pipeline; a list shorter than the quorum is valid and means less diversity.

```yaml
roles:
  code-reviewer:
    - {cli: codex, model: gpt-5}     # first review
    - {cli: claude}                  # second review, tool default model
```

An unreadable file stops reviewer claims until it is fixed.

To change a provider during a run, use the command rather than an editor:

```bash
§BRAND_BINARY_NAME§ switch-provider reviewer --cli codex --reason "claude quota used up"
§BRAND_BINARY_NAME§ switch-provider code-reviewer --item 2 --cli claude --model <model> --reason "diversity"
```

The target is a role, or `doer` or `reviewer` for that default; an entry list needs `--item`. Before it changes anything, the command checks the new provider on this host, in this order: launch environment, executables, no block on the provider, sign-in, and one minimal call (a few tokens, three minutes at most). If a check fails, it names the check and the role keeps its provider. The provider's output is neither shown nor stored. A successful switch changes only that entry, keeps the file's comments, and is recorded with its reason in `log.yaml`. Agents already running keep their provider until they exit. Agent sessions cannot use the command.

The watcher follows a reviewer switch, made by the command or by an edit, until the new provider has claimed a review and answered a session. `SWITCHED PROVIDER NOT CLAIMING` means work waited one reviewer poll interval (`reviewer_poll_interval`, else the role's pipeline `poll-interval`, 30 seconds by default) without a claim since the switch. `SWITCHED PROVIDER FAILING` means a session of the new provider failed and none was answered yet. See [Troubleshooting](TROUBLESHOOTING.md#switched-provider-alerts).

An agent start resolves its CLI, model and profile together; the first matching row applies:

| Start | CLI | Model | Profile |
|-------|-----|-------|---------|
| `--profile <p>` | `--cli`, else the profile's CLI | tool default; `--model` is refused | `<p>` |
| `--model <m>` | `--cli`, else the entry's CLI, else the role default CLI | `<m>` | none |
| `--cli <c>` | `<c>` | tool default | default profile vars, as before |
| entry in `roles.<role>`, else `defaults.<doer\|reviewer>` | entry | entry | none |
| none of the above | default profile CLI, then the chain above | tool default | default profile |

Pool repair, and the TUI when its suggested CLI is kept, start a role covered by the file without `--cli`, so the agent applies the same entry, model included; a reviewer list starts with item 1, and pool repair starts each reviewer on its slot's item. `--explain-launch` prints the selection `source` and `model`. The agent record and each approval record the model an agent launched with.

Headless watch automatically runs the repair-agent-pool behavior, which sizes each role's agent pool to its claimable work. For every role it counts the immediately claimable tasks that idle agents do not cover and starts that many agents, up to the role's `max-instances` minus the agents already occupying the role, within the run-wide `max_agents` budget (see [Agent pool sizing](#agent-pool-sizing)). An idle agent covers a task only if it holds no task and could pass claim admission (live process, provider). For reviewer work, capacity requires a live usable agent that can pass the existing claim filters for the task, including prior-approval and configured provider-diversity eligibility. Reviewers are started under an explicit `--agent-id` that the claim filters accept for the task, so a prior approver's ID is not reused after that agent exited; reviewer tasks that no reviewer on the selected CLI could claim are reported as `AUTO REPAIR UNSERVABLE` instead of staffed. An approved task that no live, non-degraded reviewer of its role can merge (its approver stopped) counts as work for one reviewer of that role, which takes the merge over; a reviewer started for review work covers it too. Started agents that have not registered yet count as capacity until they register or exit. It also starts an orchestrator when the goal is IN_PROGRESS, the system is RUNNING, and no orchestrator has held a fresh lease for 60 seconds. Agents are started only while the system is RUNNING: after `§BRAND_BINARY_NAME§ stop` or `§BRAND_BINARY_NAME§ pause`, or once the circuit breaker trips, the watcher starts none, and the first check after `§BRAND_BINARY_NAME§ start` or `§BRAND_BINARY_NAME§ resume` staffs the roles with work. This is enabled by default. Set `§BRAND_ENV_PREFIX§_AUTO_REPAIR_AGENT_POOL=0`, `false`, or `no` to disable it. Unset or empty values enable it; other invalid non-empty values also leave it enabled and emit a warning.

| CLI | Notes |
|-----|-------|
| `claude` | Claude Code (fallback default when no config is set) |
| `codex` | OpenAI Codex CLI |
| `codex-acp` | OpenAI Codex through ACPX. Requires the `acpx` executable on the spawned agent's `PATH`; install it with `npm install -g acpx`. §BRAND_NAME_TITLE§ preflights this prerequisite before direct `§BRAND_BINARY_NAME§ agent` execution and before TUI/API agent spawning. `codex-acp` reuses Codex `AGENTS.md` contract setup and runs ACPX with non-interactive auto-approval inside §BRAND_NAME_TITLE§ task worktrees. During `acpx prompt`, streams stdout JSON-RPC and stderr diagnostics to `§BRAND_PROJECT_DIRNAME§/agent-outputs/`, returns parsed message chunks to the supervisor, and logs lifecycle/usage metadata. Short ACPX session control calls are not transcript-logged. |
| `cursor` | Cursor CLI (`cursor-agent`). Use `§BRAND_BINARY_NAME§ setup --provider cursor` for global skills and `§BRAND_BINARY_NAME§ init --provider cursor` for contract setup. Set `§BRAND_ENV_PREFIX§_ENABLE_BASH_POLICY=1` before init when selected providers should receive standalone bash-policy hooks. |
| `cursor-acp` | Cursor through ACPX. Requires `acpx` on `PATH` and an authenticated Cursor CLI (`cursor-agent`). Reuses the shared `AGENTS.md` contract setup and selects the ACPX Cursor target; it is not a Cursor executable name. Use `§BRAND_BINARY_NAME§ init --cursor` for contract setup; it includes the Claude and Codex project setup Cursor relies on. Set `§BRAND_ENV_PREFIX§_ENABLE_BASH_POLICY=1` before init when selected providers should receive standalone bash-policy hooks. |
| `opencode` | OpenCode CLI through `opencode run`. Requires `§BRAND_BINARY_NAME§ setup --opencode` and `§BRAND_BINARY_NAME§ init --opencode` for contract and skill activation. Logged runs add JSON output. |
| `opencode-acp` | OpenCode through ACPX. Requires `acpx` on `PATH`, reuses OpenCode `AGENTS.md` contract setup, and selects the ACPX OpenCode target; it is not an OpenCode executable name. |
| `gemini` | Google Gemini CLI. Marked `disabled: true` in the catalog — informational only, the provider remains detectable and resolvable. |
| `mistral` | Mistral Le Chat CLI. Marked `disabled: true` in the catalog — informational only, the provider remains detectable and resolvable. |
| `kimi` | Kimi (alias to claude with Kimi-specific env vars) |
| `qwen` | Qwen CLI from the remote provider catalog. Use `§BRAND_BINARY_NAME§ setup --provider qwen` and `§BRAND_BINARY_NAME§ init --provider qwen` for contract and skill activation. |
| `qwen-acp` | Qwen through ACPX from the remote provider catalog. Requires `acpx` on `PATH`, reuses Qwen's `QWEN.md` contract setup, and uses catalog-defined ACPX session and prompt argv. |
| `devin` | Devin CLI from the remote provider catalog. Use `§BRAND_BINARY_NAME§ setup --provider devin` for global skills and `§BRAND_BINARY_NAME§ init --provider devin` to link §BRAND_NAME_TITLE§'s contract at the catalog-defined repo path. |
| `devin-acp` | Devin through ACPX from the remote provider catalog. Requires both `acpx` and `devin` on `PATH`; ACPX is invoked with `--agent "devin acp"` because Devin's ACP server is the `devin acp` command, not a standalone executable. Reuses Devin's catalog-defined contract setup. |
| `pi` | Pi (`pi-coding-agent`) CLI, built into the embedded provider catalog (not yet in the remote catalog). Use `§BRAND_BINARY_NAME§ setup --pi` for global skills and `§BRAND_BINARY_NAME§ init --pi` for global contract activation (`~/.pi/agent/AGENTS.md`); both install the pi init-gate extension at `~/§BRAND_GLOBAL_DIRNAME§/extensions/init-gate.ts`, which spawns load with `pi -p -e` and which blocks mutating tools until the init docs are read. Spawns re-deploy a missing gate. Provider keys go in a repo-root `pi.env`; pin a model with an `agent_tools.pi.run_args` override. |
| `copilot` | GitHub Copilot CLI through `copilot -p`. Use `§BRAND_BINARY_NAME§ setup --copilot` for global skills and `§BRAND_BINARY_NAME§ init --copilot` (or `--provider copilot`) for contract activation at `~/.copilot/copilot-instructions.md` (`COPILOT_HOME` override honored); the repo `AGENTS.md` is the fallback. `init` also installs Copilot command hooks (`.github/hooks/§BRAND_BINARY_NAME§.json` config plus shared scripts under `.copilot/hooks/`) covering session context, init gating, destructive-git, RTK, and worktree-path guards. Repo hooks require a trusted folder. The `powershell` hook variants propagate the script's exit code but have not been exercised in a live Windows session. Provider overrides go in a repo-root `copilot.env`. |

### Agent pool sizing

The pool shrinks on its own: an idle doer or reviewer supervisor exits after `doer_max_wait` / `reviewer_max_wait` (default 10 minutes) with no claimable work, and no minimum pool is kept. Scale-up depends on a running TUI or headless watch with auto-repair enabled; without one, a role whose agents have exited stays empty until you start one.

- Cap: a role's own `max-instances` in the pipeline wins; otherwise `max_instances` (set with `§BRAND_BINARY_NAME§ init --max-instances <n>`, default 3). The orchestrator is always capped at 1.
- Run-wide cap: `max_agents` (set with `§BRAND_BINARY_NAME§ init --max-agents <n>`, default 9, minimum 3) bounds live agents across all roles, orchestrator included. One slot is always held for the orchestrator, so the other roles share `max_agents − 1`, alongside their per-role caps. Registration refuses an agent past it, and auto-repair, manual `repair-agent-pool` and its dry run start none past it (the dry run's `run_budget` shows the budget, occupancy, pending starts, reservations and held roles).
- Starvation relief: when the run is full and a role has actionable work and no agent, auto-repair records a reservation for it (`pool_reservations` in state) and raises one `RUN CAP` warning. Registration then keeps that slot for the reserved role, and an agent of a role with the most agents gives up its slot at its next task boundary, once it holds no in-flight work and has acted since it registered. A doer blocked in `await-verdict` or a reviewer blocked in `await-resubmission` gives up its slot the same way: the wait ends with `ABORTED`, its submitted work or rejection stays on the task, and a fresh session continues the review cycle later. Waiting roles are served by how long their oldest work has waited. Nothing is preempted, so the wait is bounded by a donor's current task, the reservations ordered ahead of it, the watcher tick and agent start-up. A handoff can take the giving role below its own cap, down to zero agents; its remaining work then waits for a slot in turn. A reservation lasts until its role registers, its demand goes, its starts are suppressed or blocked, or the watcher stops refreshing it for 5 minutes.
- After init: `§BRAND_BINARY_NAME§ config set config.max_instances <n>`, `config.max_agents <n>`, `config.doer_max_wait <seconds>` or `config.reviewer_max_wait <seconds>`. These keys are operator-only, and replacing a set value needs `--replace --reason`.
- A changed wait applies to supervisors started afterwards; running ones keep the wait they read at start.
- A lowered cap applies to running agents: a doer or reviewer over its role's cap, or of a role with the most agents while the run is over `max_agents`, retires at its next task boundary, even if work is waiting, once it holds no in-flight work (current task, executing or handoff assignment, rejected rework under its lease, review claim, or pending merge it owns). Retirement releases its other assignments as an idle exit does, and stops as soon as the condition that made the agent surplus clears: the role back within its cap, or the run back within `max_agents`. The orchestrator is not affected.
- Workspaces initialized before pool sizing keep their stored `doer_max_wait` / `reviewer_max_wait` (often 18000) and get the default cap of 3 per role and 9 per run; lower the waits with `config set` to let idle agents leave.

### Validation execution prerequisites

Tasks can declare `validation_prerequisites` for their exact canonical validation
commands. The selected tool must explicitly declare how those checks can run:

```yaml
config:
  agent_tools:
    codex:
      validation_execution: local
      env_files: [validation.env]
```

`local` is an operator assertion that this provider's validation tools execute
locally with the supplied environment and task worktree. `§BRAND_BINARY_NAME§ init
--validation-execution local`, or `y` at init's interactive prompt, writes it for
every CLI the pipeline's roles launch with by default (models.yaml, every item
of a reviewer list included, then the default CLI settings); init lists them. `--yes` and non-interactive runs never
make the assertion. It does not change
permissions or establish equivalence with a sandbox or remote wrapper. Unset or
unsupported values fail closed for tasks with prerequisites. `artifact-only`
also fails closed: signed validation artifacts are not implemented and cannot
grant an exemption. Tasks without prerequisite declarations do not need this
policy.

Each claim/launch attempt freezes its effective environment for both probes and
provider start. Executable lookup uses that snapshot's PATH. Configured env-file
overlays refresh for CLI and ACPX, including interactive launches. Relative paths
are project-root-relative; files retain the existing KEY=VALUE format without
shell expansion or quote interpretation. An explicitly configured unreadable
file fails before execution, including for tasks without prerequisites. Catalog
defaults, including those added by a fetched catalog, may be absent. Empty files
are valid but do not satisfy missing required variables. Do not store credential
values in task declarations or check argv.

Changing `post_worktree_cmd` or merging dependencies does not refresh a running
supervisor's inherited environment. Repair the selected environment/dependencies,
refresh its overlay or restart the supervisor as needed, then let it preflight
again. Protected retained ACPX sessions receive a new scope when relevant
generation, commit or environment identity changes.

Inspect `§BRAND_BINARY_NAME§ repair-agent-pool --dry-run --json` for task-specific
validation capacity. Recent failure is distinct from an absent role; an
unverified registration is not proof of readiness. Automatic selection waits at
least 60 seconds after an unchanged failure in the same process; final launch and
authenticated in-session operations still check afresh. For a blocked task with declared
prerequisites, unblock without `--assign-to` so the target supervisor checks its
own context before claiming it. Diagnostics identify safe codes, check indices
and required variable names, never variable values or probe output.
`probe_timeout` means a probe outlived its deadline, not that a prerequisite is
missing: probes that import a project's dependencies can be slow on a loaded
host, so raise `validation_preflight.probe_timeout_seconds` or `timeout_seconds`
(see the [Configuration Matrix](#configuration-matrix)), or probe for presence
rather than performing full imports.

When every doer and reviewer role of the pair that consumes a code plan's
`output[]` launches on a CLI with `validation_execution: local`, code planners are
told to declare `validation_prerequisites` for each validation command and code
plan reviewers check them. Otherwise nothing changes: declarations would fail
closed. A new failed preflight observation raises a `VALIDATION PREFLIGHT FAILED`
alert naming the task, agent, diagnostic code and check indices; an unchanged
retry does not repeat it.

See the [validation prerequisite protocol](../specs/protocols/validation-prerequisites.md)
for task/output YAML examples, exact command matching, limits and evidence rules.

### Runtime inputs

Do not put live-validation fixtures or credentials in agent env files. Declare
them as `runtime_inputs` of the strict task that needs them and record each
instance as the operator:

```bash
§BRAND_BINARY_NAME§ config set config.runtime_input_registry config/runtime-inputs.yaml
§BRAND_BINARY_NAME§ provision --record --task <task-id> --input <input-id> --file /abs/path/outside/repo.env
```

The registry is a committed YAML file (`version: 1`, `recipes: {<name>:
{description: ...}}`) read at the integration commit; planner prompts mention
runtime inputs only once it is configured. The envelope passed to `--file` is a
`KEY=VALUE` file outside the repository and its worktrees. The submission gate
delivers each value only to the commands that use it and masks secrets; agents
run local live subsets with `§BRAND_BINARY_NAME§ run-live --task <task-id> -- <command>`,
which delivers `reusable` inputs only.

Every runtime-input variable name is removed from agent launches, and an env
file that mentions one is not copied into worktrees (the warning names it). A
`validation_prerequisites` entry cannot require such a name, and process
variables (`PATH`, `HOME`, `LD_*`, ...) and §BRAND_NAME_TITLE§'s own
`§BRAND_ENV_PREFIX§_*` variables cannot be runtime inputs. An agent env file
that sets a runtime-input name fails the launch
(`runtime_input_provider_collision`): never reuse the agent provider's own
variable, such as its API key, as a runtime input.

The first `provision --record` creates the operator key
`runtime-input.key` in the global `§BRAND_GLOBAL_DIRNAME§` directory. Back it up with your secret sources: while
recorded instances exist, a missing or different key fails closed. The key is
shared by all your projects, so restore it before recording in any of them. See the
[runtime inputs protocol](../specs/protocols/runtime-inputs.md).

### Withheld environment variables

Agents and the project commands §BRAND_NAME_TITLE§ runs inherit the launching
host's environment. To keep host variables such as a real provider key away
from them, list the names in `config.agent_env_deny` (ADR-0213):

```bash
§BRAND_BINARY_NAME§ init "Goal" --agent-env-deny OPENAI_API_KEY --agent-env-deny NANGO_SECRET_KEY
§BRAND_BINARY_NAME§ config set config.agent_env_deny OPENAI_API_KEY,NANGO_SECRET_KEY
§BRAND_BINARY_NAME§ config set config.agent_env_deny OPENAI_API_KEY --replace --reason "drop NANGO"
§BRAND_BINARY_NAME§ config set config.agent_env_deny "" --replace --reason "stop withholding"
```

At init, `§BRAND_ENV_PREFIX§_AGENT_ENV_DENY` (comma-separated) adds names after the
flags. After init the key is operator-only. A write replaces the whole list,
and changing a non-empty list needs `--replace --reason`. Names must be
identifiers. Process variables (`PATH`, `HOME`, `LD_*`, ...),
§BRAND_NAME_TITLE§'s own `§BRAND_ENV_PREFIX§_*` variables and the Windows names
`USERPROFILE`, `SYSTEMROOT` and `COMSPEC` are refused.

Supervisors and the deferred-validation runner remove the listed names from
their own environment at startup, so integration tests, deferred validation,
`post_worktree_cmd`, hooks and every other process they start never see them.
Agent launches, gate commands and `run-live` strip them too, read at each call.
A root env file that mentions a listed name is not copied into worktrees.
Names compare case-insensitively on Windows and case-sensitively elsewhere.

Things to know before listing a name:

- **Restart semantics.** A newly listed name reaches the next session, gate and
  `run-live` at once, and other processes at the next supervisor start. A
  removed name returns only in a freshly started supervisor. Running sessions
  are not cleaned retroactively.
- **Provider authentication.** A provider CLI that authenticates through a
  listed variable loses it. Use another mechanism such as a stored login.
  Setting the name in the agent env file (`claude.env`, ...) fails the launch
  with `agent_env_denied:<NAME>` rather than being silently dropped.
- **Prerequisites.** A listed name cannot also be a `validation_prerequisites`
  variable: the write is refused.
- **Runtime inputs.** The list controls host inheritance only. A runtime input
  still delivers its declared value to its declared commands.
- **Scope.** Commands you run from your own shell keep that shell's
  environment.

See [Withheld environment variable refused](SUPPORT.md#withheld-environment-variable-refused-configagent_env_deny)
for the refusals.

## Provider Catalog

§BRAND_NAME_TITLE§ loads provider definitions through a cache at
`~/§BRAND_GLOBAL_DIRNAME§/cache/provider-catalog.yaml` with metadata in
`~/§BRAND_GLOBAL_DIRNAME§/cache/provider-catalog.meta.json`. The default source
is the project raw provider catalog. Override it with
`§BRAND_ENV_PREFIX§_PROVIDER_CATALOG_URL`. Cache freshness defaults to one hour
and can be changed with `§BRAND_ENV_PREFIX§_PROVIDER_CATALOG_TTL`; network
timeout can be changed with `§BRAND_ENV_PREFIX§_PROVIDER_CATALOG_TIMEOUT`.

Use `§BRAND_BINARY_NAME§ providers list`, `§BRAND_BINARY_NAME§ providers detect`,
and `§BRAND_BINARY_NAME§ providers refresh` to inspect and refresh the catalog.
`providers list` outputs four tab-separated columns: provider ID, display name,
backend (`cli` or `acpx`), and disabled (boolean). Synthesized ACP variants
(e.g. `codex-acp`, `cursor-acp`) appear in the list alongside their base
providers. Remote YAML is accepted only after HTTPS fetch (localhost is allowed
for tests) and strict schema validation. Catalog entries describe structured
argv, env-file paths, contract links, and setup assets, not arbitrary shell
scripts. Path fields must stay relative to their intended project or home roots,
and executable names must be bare command names.

**ACP synthesis:** Providers with an `acp_runtime` block automatically
synthesize a virtual `<id>-acp` provider at catalog validation time. The
synthesized provider inherits setup and detection from the base provider and
uses the `acp_runtime` as its runtime. This means `Resolve("codex-acp")` works
without a separate catalog entry. The `disabled` field is informational: it
marks providers that are not yet fully supported, but disabled providers remain
detectable, resolvable, and available for setup.

The provider catalog is a launch trust boundary. Catalog-defined argv can include
provider permission flags such as ACPX `--approve-all` or OpenCode
`--dangerously-skip-permissions`; operators who override
`§BRAND_ENV_PREFIX§_PROVIDER_CATALOG_URL` should treat that source as trusted code
configuration. Explicit `§BRAND_BINARY_NAME§ providers refresh` fails if the
remote catalog cannot be fetched or validated, except for a verified `304 Not
Modified` response that reuses the existing cache and refreshes its metadata.

## Output Logging

`§BRAND_BINARY_NAME§ agent` automatically streams the agent's output to `§BRAND_PROJECT_DIRNAME§/agent-outputs/` while the CLI runs. Stdout is written as `{agent-id}-{timestamp}.txt` and stderr as `{agent-id}-{timestamp}.err`. The directory is created automatically if it does not exist. Pass `--no-log` to disable.

**Secret masking:** Persisted log files are automatically sanitized — environment variable values whose names match sensitive patterns (e.g. `*_API_KEY`, `*_TOKEN`, `*_SECRET`, `*_PASSWORD`, provider-specific keys) are replaced with `***`. Live terminal output is **not** masked, so operators see full output during the session. Values shorter than 8 characters are excluded to avoid false positives.

```bash
§BRAND_BINARY_NAME§ agent coder                  # logging enabled (default)
§BRAND_BINARY_NAME§ agent coder --no-log         # logging disabled
```

Logging is automatically disabled in `-i` (interactive) mode.

## Agent Identity

Agent identity is auto-assigned by default (`coder-1`, or `coder-2` if `coder-1` is active). Override with:

1. **CLI flag**: `§BRAND_BINARY_NAME§ agent coder --agent-id coder-5`
2. **Environment variable**: `export §BRAND_ENV_PREFIX§_AGENT_ID=coder-5`

The `--agent-id` flag takes precedence over `§BRAND_ENV_PREFIX§_AGENT_ID`.
After resolution, `§BRAND_BINARY_NAME§ agent` exports the resolved value as `§BRAND_ENV_PREFIX§_AGENT_ID` to the spawned provider CLI, including `-i` interactive sessions. This environment variable is how SessionStart and guard hooks distinguish §BRAND_NAME_TITLE§ MAS sessions from Pairing sessions. Project env overlays such as `claude.env` cannot override the resolved agent ID.
Claude sessions also get `BASH_MAX_TIMEOUT_MS` raised to the submit grace (22200000 ms, ADR-0176) unless the ambient environment or `claude.env` sets a higher value, so a `submit-for-review` started in the background is not stopped before its canonical batch can finish. A project that declares `BASH_MAX_TIMEOUT_MS` as a runtime input has it stripped instead.

**Agent ID format**: `{role}-{number}` — e.g. `coder-1`, `code-reviewer-1`, `planner-1`.

**System commands** (`pause`, `stop`, `start`, `resume`, `release-claim`) use `--changed-by` for audit trail (defaults to `human`).

## Environment Variables

Environment variables are process-local fallbacks or identity inputs. Durable
project configuration belongs in `§BRAND_PROJECT_DIRNAME§/state.yaml`.

| Variable | Required | Default | Purpose |
|----------|----------|---------|---------|
| `§BRAND_ENV_PREFIX§_AGENT_ID` | For agent commands | -- | Agent identifier input (format: `{role}-{number}`). `§BRAND_BINARY_NAME§ agent` also exports the resolved ID to spawned provider CLIs so hooks select MAS mode. |
| `§BRAND_ENV_PREFIX§_AGENT_GENERATION` | For agent-authenticated lifecycle commands | -- | Registration-scoped fencing token supplied by `§BRAND_BINARY_NAME§ agent`; must match the caller's current registration. |
| `§BRAND_ENV_PREFIX§_DISABLE_CLAUDE_SUBAGENTS` | No | unset | Set to `1` to launch Claude Code agents with `--disallowedTools Task`, disabling Claude subagent delegation. Use only when intentionally waiving Claude subagent delegation; agents may be unable to satisfy contract delegation triggers while this is set. |
| `§BRAND_ENV_PREFIX§_ENABLE_BASH_POLICY` | No | unset | Strict opt-in activation gate for standalone bash-policy init. Truthy values write `.bash-policy.yaml`, run `bash-policy init`, and run `bash-policy activation on` for selected providers when the CLI is installed. Full workspace init includes Claude by default and adds selected provider flags. Missing or failing bash-policy setup is warning-only. Unset, empty, `0`, and `false` skip all bash-policy init and activation calls. Values are trimmed and parsed case-insensitively. |
| `§BRAND_ENV_PREFIX§_ENABLE_SCIP_SEARCH` | No | unset | Strict opt-in activation gate for SCIP. In pairing init, truthy values enable project-local hook planning and installation for detected or selected languages. In MAS, truthy values enable indexing and `scip-search` prompt guidance only when `config.scip_search` also allows a detected language. Unset, empty, `0`, and `false` disable it. Values are trimmed and parsed case-insensitively. |
| `§BRAND_ENV_PREFIX§_ENABLE_SEMBLE` | No | unset | Strict opt-in activation gate for Semble. In pairing init, truthy values enable project-root `.sembleignore` safety setup before SessionStart advertisement. In MAS, truthy values enable prewarm/offline validation and prompt guidance only when Semble is installed, offline-ready, and safe for the target root. Unset, empty, `0`, and `false` disable it. Values are trimmed and parsed case-insensitively. |
| `§BRAND_ENV_PREFIX§_ENABLE_STACKLIT` | No | unset | Strict opt-in activation gate for Stacklit. In pairing init, truthy values enable project-local hook setup for repo-root `stacklit.json` refresh. In MAS, truthy values enable target-local `stacklit.json` refresh and prompt guidance when an index is available. Unset, empty, `0`, and `false` disable it. Values are trimmed and parsed case-insensitively. |
| `§BRAND_ENV_PREFIX§_ENABLE_FUNCTIONAL_CLUSTERS` | No | unset | Strict opt-in activation gate for Functional Clusters. Truthy values enable target-local `functional-clusters.json` refresh and prompt guidance when Stacklit and SCIP prerequisites are also active and an artifact is available. Unset, empty, `0`, and `false` disable it. Values are trimmed and parsed case-insensitively. |
| `§BRAND_ENV_PREFIX§_ALLOW_DESTRUCTIVE_DB` | Per marked validation command | unset | Break-glass marker for task or `output[]` validation declared with `destructive_db: true`. It is not a global configuration switch: every destructive DB validation command must start with `§BRAND_ENV_PREFIX§_ALLOW_DESTRUCTIVE_DB=1 ` or `env §BRAND_ENV_PREFIX§_ALLOW_DESTRUCTIVE_DB=1 `. |
| `§BRAND_ENV_PREFIX§_AGENT_ENV_DENY` | No | unset | Init-only, comma-separated names added to `config.agent_env_deny` after any `--agent-env-deny` flags. See [Withheld environment variables](#withheld-environment-variables). |
| `§BRAND_ENV_PREFIX§_PROVIDER_CATALOG_URL` | No | GitHub raw catalog | Provider catalog source URL. Must be HTTPS except localhost test URLs. |
| `§BRAND_ENV_PREFIX§_PROVIDER_CATALOG_TTL` | No | `1h` | Cache freshness duration for `~/§BRAND_GLOBAL_DIRNAME§/cache/provider-catalog.yaml`. |
| `§BRAND_ENV_PREFIX§_PROVIDER_CATALOG_TIMEOUT` | No | `1500ms` | Network timeout for provider catalog refresh attempts. |
| `§BRAND_ENV_PREFIX§_CODEX_VERSION` | No | unset | Process-local fallback for `config.codex_package_version` when launching headless Codex agents |
| `§BRAND_ENV_PREFIX§_SPECS` | No | `specs/` | Path to specs directory (relative to project root) |
| `§BRAND_ENV_PREFIX§_LOG_LEVEL` | No | `INFO` | Logging verbosity: DEBUG, INFO, WARN, ERROR |

## Making Configuration Changes

1. `§BRAND_BINARY_NAME§ pause --reason "config update"`
2. Use a §BRAND_NAME_TITLE§ command for the config change when one exists. Manual state
   changes are support operations, not the normal config path.
3. `§BRAND_BINARY_NAME§ validate`
4. `§BRAND_BINARY_NAME§ resume`

**Never change state while agents are running** without pausing first.

Do not change a role-pair or transition `task-slug` after related tasks have
been created. Recovery derives deterministic child IDs from the frozen slug;
changing it mid-run can make existing children appear missing.
