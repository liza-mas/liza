#!/bin/bash
# PreToolUse hook: block non-Read tool calls until mandatory docs are read.
# Also allow a narrow set of read-only Bash commands for the broader session
# initialization docs so harmless compatibility reads do not trip the gate.
#
# Required reads:
#   - AGENT_TOOLS.md
#   - GUARDRAILS.md (or verified absent)
#   - One mode contract from the Mode Selection Gate
#   - Pairing only: existing REPOSITORY.md/docs/USAGE.md, ~/__BRAND_GLOBAL_DIRNAME__/COLLABORATION_CONTINUITY.md
# CORE.md is required only when the CLI running this hook does not load it
# through its contract link (DEV-954); otherwise it is accepted, not required.
#
# No external dependencies (no jq, no sed -i). Portable across Linux, macOS,
# and Windows under Git Bash.

input=$(cat)

# The launcher sets this only when it put the contracts in the system prompt
# (`__BRAND_BINARY_NAME__ use-system-prompt`): the reads this gate forces are done,
# except CORE.md, which the built files leave to the CLI's contract link.
brand_system_prompt_contracts_var="__BRAND_ENV_PREFIX__""_SYSTEM_PROMPT_CONTRACTS"

# Extract a top-level JSON string value without jq, preserving escaped quotes.
json_val() {
  local key="$1" rest value ch escape=0
  local hex

  rest="${input#*\"$key\"}"
  if [[ "$rest" == "$input" ]]; then
    return 0
  fi

  rest="${rest#*:}"
  rest="${rest#"${rest%%[![:space:]]*}"}"
  if [[ "${rest:0:1}" != '"' ]]; then
    return 0
  fi
  rest="${rest:1}"

  value=""
  while [[ -n "$rest" ]]; do
    ch="${rest:0:1}"
    rest="${rest:1}"
    if (( escape )); then
      if [[ "$ch" == "u" && ${#rest} -ge 4 ]]; then
        hex="${rest:0:4}"
        rest="${rest:4}"
        case "$hex" in
          0022) value+='"' ;;
          0026) value+='&' ;;
          003c) value+='<' ;;
          003e) value+='>' ;;
          005c) value+='\\' ;;
          *) value+="u$hex" ;;
        esac
        escape=0
        continue
      fi
      value+="$ch"
      escape=0
      continue
    fi

    case "$ch" in
      \\) escape=1 ;;
      \") printf '%s' "$value"; return 0 ;;
      *) value+="$ch" ;;
    esac
  done
}

# Extract string entries from a JSON array without jq. MCP filesystem
# read_multiple_files uses this shape for tool_input.paths. This deliberately
# supports only compact arrays of simple strings: unsupported JSON shapes yield
# no recognized paths, so the initialization gate remains closed.
json_array_vals() {
  local key="$1"

  echo "$input" |
    grep -o "\"$key\"[[:space:]]*:[[:space:]]*\\[[^]]*\\]" |
    sed -n -E "1{s/^\"$key\"[[:space:]]*:[[:space:]]*\\[//;s/\\]$//;s/\",[[:space:]]*\"/\\
/g;s/^\"//;s/\"$//;p;}"
}

is_windows_shell() {
  case "${OSTYPE:-}" in
    msys*|cygwin*|win32*) return 0 ;;
    *) return 1 ;;
  esac
}

tool_name=$(json_val tool_name)
session_id=$(json_val session_id)
cwd=$(json_val cwd)
command=$(json_val command)
# Claude names the subagent that made a call (DEV-954). Its calls share the
# parent's session_id, so it gets a gate of its own: it does not inherit the
# parent's clearance or the parent's system prompt.
agent_id=$(json_val agent_id)
agent_id="${agent_id//[^A-Za-z0-9_-]/}"
agent_type=$(json_val agent_type)

is_subagent() {
  [[ -n "$agent_id" ]]
}

# Canonicalise Windows filesystem values before any validation.
#
# On Windows the backslash is the path separator, but it is also a reserved
# character that can never appear in a filename — so rewriting it to "/" is
# lossless for cwd and project_dir. It is also what makes those native values
# comparable with paths Git reports using forward slashes.
#
# Do not rewrite command. The hook can validate only the exact string Bash will
# execute, and Bash treats native-path backslashes as escapes. Rewriting a local
# validation copy would let a command mark a document read even though the Bash
# tool subsequently executes a different, failing path. Native Windows paths
# on the Bash surface are therefore rejected by the existing metacharacter
# check; callers must use the equivalent forward-slash form.
if is_windows_shell; then
  cwd="${cwd//\\//}"
  # $HOME needs more than separator rewriting. Git Bash translates it into MSYS
  # form at startup — /c/Users/... , or /tmp/... for a home under the temp
  # directory — while the agent sends native Windows paths, so the two never
  # compare equal however the slashes lean. cygpath brings it back into the
  # namespace the caller uses. It ships with Git for Windows, which these hooks
  # already require; where it is absent the comparisons stay as they were.
  if command -v cygpath >/dev/null 2>&1; then
    HOME=$(cygpath -m "$HOME" 2>/dev/null || printf '%s' "$HOME")
  fi
fi

# Fallback: $PPID is the Claude Code process PID (POSIX — the parent that forked this shell).
# Stable for the session lifetime since all hook invocations share the same parent process.
state_root="${TMPDIR:-/tmp}"
state_root="${state_root%/}"
STATE_DIR="${state_root}/__BRAND_BINARY_NAME__-init-gate-${session_id:-ppid-$PPID}"
if is_subagent; then
  STATE_DIR="$STATE_DIR-agent-$agent_id"
fi
if ! mkdir -p "$STATE_DIR" 2>/dev/null; then
  echo "enforce-init: cannot create state dir $STATE_DIR, failing open" >&2
  exit 0
fi

# Fast path: gate already cleared.
if [[ -f "$STATE_DIR/CLEARED" ]]; then
  exit 0
fi

# Resolved after the fast path: a cleared session never pays for the git lookup.
project_dir="${CLAUDE_PROJECT_DIR:-}"
# MAS sessions run in the task worktree while CLAUDE_PROJECT_DIR may still name
# the parent checkout. Resolve as session-context.sh does, so the gate accepts
# and lists the documents the startup context names, and probes that checkout.
brand_agent_id_var="__BRAND_ENV_PREFIX__""_AGENT_ID"
if [[ -n "${!brand_agent_id_var:-${LIZA_AGENT_ID:-}}" || -z "$project_dir" ]]; then
  if [[ -n "$cwd" ]]; then
    project_dir=$(git -C "$cwd" rev-parse --show-toplevel 2>/dev/null || printf '%s' "$cwd")
  else
    project_dir=$(git rev-parse --show-toplevel 2>/dev/null || pwd)
  fi
fi

# CLAUDE_PROJECT_DIR is set by the runtime and holds a native path, so it skips
# the canonicalisation applied to cwd above. The required-document patterns are
# built from project_dir and matched against reads that have been canonicalised,
# so leaving it native means an absolute read of GUARDRAILS.md never matches and
# the gate stays armed after every document has been read. The derived branches
# above are already forward-slashed — git reports them that way, and cwd was
# rewritten — which is why only the environment path was exposed.
if is_windows_shell; then
  project_dir="${project_dir//\\//}"
fi

# The hooks are installed once per CLI; the directory names the one running.
hook_provider() {
  case "$(basename "$(dirname "$(dirname "$0")")")" in
    .claude) printf 'claude' ;;
    .codex) printf 'codex' ;;
    .copilot) printf 'copilot' ;;
  esac
}

# Succeeds when the CLI running this hook loads CORE.md through its contract
# link. A hook outside a CLI's hook directory was not installed for one and
# checks nothing. An installed one that cannot confirm the link (no binary, an
# error, unexpected output) counts it as not loaded: a duplicate read costs
# less than a session without CORE.
core_link_loaded() {
  local provider probe
  provider=$(hook_provider)
  [[ -z "$provider" ]] && return 0
  probe=$(__BRAND_BINARY_NAME__ contract-active --provider "$provider" --project-root "$project_dir" 2>/dev/null) || return 1
  [[ "$probe" == "active "* ]]
}

# One probe per session, whatever its outcome. A subagent always reads CORE.md:
# Explore, Plan and custom agents with omitClaudeMd load no CLAUDE.md, and a
# hook cannot tell which ones did.
if is_subagent; then
  touch "$STATE_DIR/CORE.required"
elif [[ ! -f "$STATE_DIR/CORE.checked" ]]; then
  core_link_loaded || touch "$STATE_DIR/CORE.required"
  touch "$STATE_DIR/CORE.checked"
fi

# The launcher sets this only when it also gave the subagents subagent.md. A
# fork reuses the parent's prompt instead, so it keeps the reads.
brand_subagent_contracts_var="__BRAND_ENV_PREFIX__""_SUBAGENT_SYSTEM_PROMPT_CONTRACTS"
if is_subagent && [[ "${!brand_subagent_contracts_var:-}" == "1" && "$agent_type" != "fork" ]]; then
  touch "$STATE_DIR/AGENT_TOOLS.done" "$STATE_DIR/MODE.done" "$STATE_DIR/GUARDRAILS.done"
fi

# A lane's launcher names the GUARDRAILS.md it injected by its sha256. The copy
# counts only when it is this checkout's: a task worktree can hold another one
# (ADR-0244). A pairing bundle has no launcher; its age is checked at startup.
guardrails_supplied() {
  local sum_var="__BRAND_ENV_PREFIX__""_SYSTEM_PROMPT_GUARDRAILS_SHA256" sum
  [[ -z "${!brand_agent_id_var:-${LIZA_AGENT_ID:-}}" ]] && return 0
  # Startup calls anything but a regular file absent; opening a pipe would hang.
  [[ -f "$project_dir/GUARDRAILS.md" ]] || return 1
  sum=$({ sha256sum < "$project_dir/GUARDRAILS.md" || shasum -a 256 < "$project_dir/GUARDRAILS.md"; } 2>/dev/null)
  sum="${sum%% *}"
  [[ -n "$sum" && "$sum" == "${!sum_var:-}" ]]
}

if ! is_subagent && [[ "${!brand_system_prompt_contracts_var:-}" == "1" ]]; then
  # These are in the system prompt. CORE.md never is, and GUARDRAILS.md may be
  # another checkout's: those reads remain when needed.
  touch "$STATE_DIR/AGENT_TOOLS.done" "$STATE_DIR/MODE.done" \
    "$STATE_DIR/REPOSITORY.done" "$STATE_DIR/USAGE.done" "$STATE_DIR/COLLABORATION_CONTINUITY.done"
  if [[ ! -f "$STATE_DIR/GUARDRAILS.done" ]] && guardrails_supplied; then
    touch "$STATE_DIR/GUARDRAILS.done"
  fi
fi

mark_absent_project_docs_if_needed() {
  if [[ ! -f "$STATE_DIR/GUARDRAILS.done" ]] && \
     [[ ! -f "$project_dir/GUARDRAILS.md" ]]; then
    touch "$STATE_DIR/GUARDRAILS.done"
  fi
  if [[ ! -f "$STATE_DIR/REPOSITORY.done" ]] && \
     [[ ! -f "$project_dir/REPOSITORY.md" ]]; then
    touch "$STATE_DIR/REPOSITORY.done"
  fi
  if [[ ! -f "$STATE_DIR/USAGE.done" ]] && \
     [[ ! -f "$project_dir/docs/USAGE.md" ]]; then
    touch "$STATE_DIR/USAGE.done"
  fi
}

# Initialize: auto-clear optional project docs if absent from project root.
mark_absent_project_docs_if_needed

reset_invalid_bash_read_marker() {
  rmdir "$STATE_DIR/INVALID_BASH_READ.seen" 2>/dev/null || true
}

# Read-only discovery tools: allow before gate clears.
if [[ "$tool_name" == "ToolSearch" || "$tool_name" == "Glob" ]]; then
  exit 0
fi

# A subagent may research and hand back before it initializes: some have no
# read tool, and every one ends with SubagentHandback. Every other tool,
# ordinary Bash included, waits for its reads.
if is_subagent; then
  case "$tool_name" in
    Grep|WebFetch|WebSearch|SubagentHandback) exit 0 ;;
  esac
fi

requires_pairing_companion_docs() {
  [[ -f "$STATE_DIR/MODE_PAIRING.done" ]]
}

clear_if_ready() {
  mark_absent_project_docs_if_needed

  if [[ -f "$STATE_DIR/CORE.required" ]] && [[ ! -f "$STATE_DIR/CORE.done" ]]; then
    return 0
  fi

  if [[ ! -f "$STATE_DIR/AGENT_TOOLS.done" ]] || \
     [[ ! -f "$STATE_DIR/MODE.done" ]] || \
     [[ ! -f "$STATE_DIR/GUARDRAILS.done" ]]; then
    return 0
  fi

  if requires_pairing_companion_docs; then
    [[ -f "$STATE_DIR/REPOSITORY.done" ]] || return 0
    [[ -f "$STATE_DIR/USAGE.done" ]] || return 0
    [[ -f "$STATE_DIR/COLLABORATION_CONTINUITY.done" ]] || return 0
  fi

  touch "$STATE_DIR/CLEARED"
}

# An injected session can have nothing left to read before its first call.
clear_if_ready
[[ -f "$STATE_DIR/CLEARED" ]] && exit 0

is_required_doc_path() {
  case "$1" in
    "~/__BRAND_GLOBAL_DIRNAME__/AGENT_TOOLS.md"|"$HOME"/__BRAND_GLOBAL_DIRNAME__/AGENT_TOOLS.md) return 0 ;;
    "~/__BRAND_GLOBAL_DIRNAME__/PAIRING_MODE.md"|"~/__BRAND_GLOBAL_DIRNAME__/MULTI_AGENT_MODE.md"|"~/__BRAND_GLOBAL_DIRNAME__/SUBAGENT_MODE.md") return 0 ;;
    "$HOME"/__BRAND_GLOBAL_DIRNAME__/PAIRING_MODE.md|"$HOME"/__BRAND_GLOBAL_DIRNAME__/MULTI_AGENT_MODE.md|"$HOME"/__BRAND_GLOBAL_DIRNAME__/SUBAGENT_MODE.md) return 0 ;;
    "$project_dir"/GUARDRAILS.md|GUARDRAILS.md|./GUARDRAILS.md) return 0 ;;
    *) return 1 ;;
  esac
}

is_session_init_doc_path() {
  case "$1" in
    "~/__BRAND_GLOBAL_DIRNAME__/CORE.md"|"$HOME"/__BRAND_GLOBAL_DIRNAME__/CORE.md) return 0 ;;
    REPOSITORY.md|./REPOSITORY.md|"$project_dir"/REPOSITORY.md) return 0 ;;
    docs/USAGE.md|./docs/USAGE.md|"$project_dir"/docs/USAGE.md) return 0 ;;
    "~/__BRAND_GLOBAL_DIRNAME__/COLLABORATION_CONTINUITY.md"|"$HOME"/__BRAND_GLOBAL_DIRNAME__/COLLABORATION_CONTINUITY.md) return 0 ;;
    *) is_required_doc_path "$1" ;;
  esac
}

mark_session_init_doc_path() {
  local file_path="$1" base

  is_session_init_doc_path "$file_path" || return 1
  base=$(basename "$file_path")
  case "$base" in
    CORE.md)          touch "$STATE_DIR/CORE.done" ;;
    AGENT_TOOLS.md)   touch "$STATE_DIR/AGENT_TOOLS.done" ;;
    PAIRING_MODE.md|MULTI_AGENT_MODE.md)
                      # A subagent's mode is Subagent: another mode file does not count.
                      is_subagent && return 0
                      if [[ "$base" == PAIRING_MODE.md ]]; then
                        touch "$STATE_DIR/MODE.done" "$STATE_DIR/MODE_PAIRING.done"
                      else
                        touch "$STATE_DIR/MODE.done" "$STATE_DIR/MODE_MULTI_AGENT.done"
                      fi ;;
    SUBAGENT_MODE.md) touch "$STATE_DIR/MODE.done" "$STATE_DIR/MODE_SUBAGENT.done" ;;
    GUARDRAILS.md)    touch "$STATE_DIR/GUARDRAILS.done" ;;
    REPOSITORY.md)    touch "$STATE_DIR/REPOSITORY.done" ;;
    USAGE.md)         touch "$STATE_DIR/USAGE.done" ;;
    COLLABORATION_CONTINUITY.md)
                      touch "$STATE_DIR/COLLABORATION_CONTINUITY.done" ;;
    *) return 1 ;;
  esac
}

SAFE_READ_TARGET=""
is_safe_read_command_for_allowed_paths() {
  local allowed_path_fn="$1"
  local command_to_check="$2"
  local cmd range path

  SAFE_READ_TARGET=""

  # The first check rejects shell metacharacters that would make token-level
  # validation misleading. Quoted paths are intentionally unsupported here:
  # __BRAND_NAME_TITLE__ init docs do not need spaces or shell expansion.
  if echo "$command_to_check" | grep -qE '[;&|<>`\\]|[$][(]'; then
    return 1
  fi

  # shellcheck disable=SC2086
  set -- $command_to_check
  cmd="$1"
  shift || true

  case "$cmd" in
    cat)
      [[ "$#" -eq 1 ]] || return 1
      "$allowed_path_fn" "$1" || return 1
      SAFE_READ_TARGET="$1"
      ;;
    sed)
      # Allow common print ranges only. Explicitly excludes -i and extra files.
      [[ "$#" -eq 3 ]] || return 1
      [[ "$1" == "-n" ]] || return 1
      range="$2"
      range="${range#\'}"
      range="${range%\'}"
      range="${range#\"}"
      range="${range%\"}"
      [[ "$range" =~ ^[0-9]+(,[0-9]+)?p$ ]] || return 1
      "$allowed_path_fn" "$3" || return 1
      SAFE_READ_TARGET="$3"
      ;;
    *) return 1 ;;
  esac
}

is_safe_bash_init_read() {
  # Codex may explicitly prefix a standalone read with rtk.
  is_safe_read_command_for_allowed_paths is_session_init_doc_path "${command#rtk }"
}

is_safe_guardrails_conditional_read() {
  local trimmed guard_path inner_command

  trimmed=$(printf '%s' "$command" | sed 's/^[[:space:]]*//;s/[[:space:]]*$//')

  # Allow exactly:
  # if [ -f <GUARDRAILS.md> ]; then <single safe read command on same path>; fi
  # Semicolons are accepted only for this exact wrapper shape.
  if echo "$trimmed" | grep -qE '[&|<>`\\]|[$][(]'; then
    return 1
  fi

  [[ "$trimmed" =~ ^if[[:space:]]+\[[[:space:]]+-f[[:space:]]+([^[:space:];]+)[[:space:]]+\][[:space:]]*\;[[:space:]]*then[[:space:]]+(.+)[[:space:]]*\;[[:space:]]*fi$ ]] || return 1
  guard_path="${BASH_REMATCH[1]}"
  inner_command="${BASH_REMATCH[2]}"

  is_required_doc_path "$guard_path" || return 1
  case "$guard_path" in
    *GUARDRAILS.md) ;;
    *) return 1 ;;
  esac

  is_safe_read_command_for_allowed_paths is_required_doc_path "$inner_command" || return 1
  [[ "$SAFE_READ_TARGET" == "$guard_path" ]]
}

is_safe_guardrails_existence_probe() {
  local trimmed probe_path

  trimmed=$(printf '%s' "$command" | sed 's/^[[:space:]]*//;s/[[:space:]]*$//')
  if echo "$trimmed" | grep -qE '[;&|<>`\\]|[$][(]'; then
    return 1
  fi

  if [[ "$trimmed" =~ ^test[[:space:]]+-f[[:space:]]+([^[:space:]]+)$ ]]; then
    probe_path="${BASH_REMATCH[1]}"
  elif [[ "$trimmed" =~ ^\[[[:space:]]+-f[[:space:]]+([^[:space:]]+)[[:space:]]+\]$ ]]; then
    probe_path="${BASH_REMATCH[1]}"
  elif [[ "$trimmed" =~ ^\[\[[[:space:]]+-f[[:space:]]+([^[:space:]]+)[[:space:]]+\]\]$ ]]; then
    probe_path="${BASH_REMATCH[1]}"
  else
    return 1
  fi

  is_required_doc_path "$probe_path" || return 1
  case "$probe_path" in
    *GUARDRAILS.md) return 0 ;;
    *) return 1 ;;
  esac
}

is_plain_echo_command() {
  local trimmed

  trimmed=$(printf '%s' "$1" | sed 's/^[[:space:]]*//;s/[[:space:]]*$//')
  if echo "$trimmed" | grep -qE '[;<>`\\]|[$][(]'; then
    return 1
  fi

  [[ "$trimmed" =~ ^echo($|[[:space:]].*) ]]
}

is_safe_guardrails_probe_wrapper() {
  local trimmed after_prefix probe_path remainder then_branch else_branch

  trimmed=$(printf '%s' "$command" | sed 's/^[[:space:]]*//;s/[[:space:]]*$//')
  if echo "$trimmed" | grep -qE '[;<>`\\]|[$][(]'; then
    return 1
  fi

  [[ "$trimmed" == test\ -f\ * ]] || return 1
  [[ "$trimmed" == *" && "* ]] || return 1
  [[ "$trimmed" == *" || "* ]] || return 1
  after_prefix="${trimmed#test -f }"
  probe_path="${after_prefix%% && *}"
  [[ -n "$probe_path" && "$probe_path" != "$after_prefix" ]] || return 1

  remainder="${after_prefix#"$probe_path"}"
  remainder="${remainder# && }"
  [[ "$remainder" == *' || '* ]] || return 1
  then_branch="${remainder% || *}"
  else_branch="${remainder##* || }"
  [[ -n "$then_branch" && -n "$else_branch" ]] || return 1

  is_required_doc_path "$probe_path" || return 1
  case "$probe_path" in
    *GUARDRAILS.md) ;;
    *) return 1 ;;
  esac

  if ! is_plain_echo_command "$then_branch"; then
    is_safe_read_command_for_allowed_paths is_required_doc_path "$then_branch" || return 1
    [[ "$SAFE_READ_TARGET" == "$probe_path" ]] || return 1
  fi

  is_plain_echo_command "$else_branch"
}

# The init gate accepts no quoting: when the checkout path would need some, a
# project document is read by its path relative to the checkout.
checkout_needs_quoting() {
  [[ ! "$project_dir" =~ ^[A-Za-z0-9_./:@%+,=-]+$ ]]
}

shell_doc_path() {
  if checkout_needs_quoting; then
    printf '%s' "${1#"$project_dir"/}"
  else
    printf '%s' "$1"
  fi
}

# Adds an unread document to $missing: its label, and for Codex, which reads
# with the shell only, the command this gate accepts for its path.
add_missing_doc() {
  local label="$1" path="${2:-$1}"
  missing+="
  - $label"
  if [[ "$(hook_provider)" == "codex" ]]; then
    path=$(shell_doc_path "$path")
    case "$path" in
      "~/"*|/*|[A-Za-z]:/*) missing+=" (run: \`cat $path\`)" ;;
      *) missing+=" (run from $project_dir: \`cat $path\`)" ;;
    esac
  fi
}

# Sets $missing to the unread mandatory documents, one "  - <path>" line each in
# the order session-context.sh gives them, and says when GUARDRAILS.md is not among them because the checkout has none.
collect_missing_init_docs() {
  local mode_doc="PAIRING_MODE.md"
  [[ -n "${!brand_agent_id_var:-${LIZA_AGENT_ID:-}}" ]] && mode_doc="MULTI_AGENT_MODE.md"
  mark_absent_project_docs_if_needed
  missing=""
  if [[ -f "$STATE_DIR/CORE.required" ]] && [[ ! -f "$STATE_DIR/CORE.done" ]]; then
    if is_subagent; then
      add_missing_doc "~/__BRAND_GLOBAL_DIRNAME__/CORE.md (read it even if it is already in your context)" "~/__BRAND_GLOBAL_DIRNAME__/CORE.md"
    else
      add_missing_doc "~/__BRAND_GLOBAL_DIRNAME__/CORE.md (your CLI does not load it through its contract link)" "~/__BRAND_GLOBAL_DIRNAME__/CORE.md"
    fi
  fi
  if [[ ! -f "$STATE_DIR/MODE.done" ]]; then
    if is_subagent; then
      add_missing_doc "~/__BRAND_GLOBAL_DIRNAME__/SUBAGENT_MODE.md"
    else
      add_missing_doc "The applicable mode contract from the Mode Selection Gate" "~/__BRAND_GLOBAL_DIRNAME__/$mode_doc"
    fi
  fi
  [[ ! -f "$STATE_DIR/AGENT_TOOLS.done" ]] && add_missing_doc "~/__BRAND_GLOBAL_DIRNAME__/AGENT_TOOLS.md"
  if [[ -f "$project_dir/GUARDRAILS.md" ]] && [[ ! -f "$STATE_DIR/GUARDRAILS.done" ]]; then
    add_missing_doc "$project_dir/GUARDRAILS.md"
  fi
  if requires_pairing_companion_docs; then
    [[ -f "$project_dir/REPOSITORY.md" ]] && [[ ! -f "$STATE_DIR/REPOSITORY.done" ]] && add_missing_doc "$project_dir/REPOSITORY.md"
    [[ -f "$project_dir/docs/USAGE.md" ]] && [[ ! -f "$STATE_DIR/USAGE.done" ]] && add_missing_doc "$project_dir/docs/USAGE.md"
    [[ ! -f "$STATE_DIR/COLLABORATION_CONTINUITY.done" ]] && add_missing_doc "~/__BRAND_GLOBAL_DIRNAME__/COLLABORATION_CONTINUITY.md"
  fi
  if [[ -n "$missing" && ! -f "$project_dir/GUARDRAILS.md" ]]; then
    missing+="

This checkout has no GUARDRAILS.md: skip it and do not check for it."
  fi
  return 0
}

# Codex currently exposes shell reads through the Bash hook surface. Allow a
# narrow set of read-only commands for the mandatory docs so the gate can clear
# even when MCP filesystem read tools are unavailable.
if [[ "$tool_name" == "Bash" ]] && echo "$command" | grep -qE 'CORE\.md|AGENT_TOOLS\.md|PAIRING_MODE\.md|MULTI_AGENT_MODE\.md|SUBAGENT_MODE\.md|GUARDRAILS\.md|REPOSITORY\.md|docs/USAGE\.md|COLLABORATION_CONTINUITY\.md'; then
  if ! is_safe_bash_init_read && ! is_safe_guardrails_conditional_read && ! is_safe_guardrails_existence_probe && ! is_safe_guardrails_probe_wrapper; then
    repeated_invalid_read=0
    if ! mkdir "$STATE_DIR/INVALID_BASH_READ.seen" 2>/dev/null; then
      repeated_invalid_read=1
    fi
    cat <<EOF >&2
BLOCKED — session initialization allows Bash only for simple read-only doc commands.

Use exactly one file per command and one command per tool call.
Expected global contract root: ~/__BRAND_GLOBAL_DIRNAME__/
EOF
    if is_windows_shell; then
      echo "On Windows use forward slashes: cat C:/proj/GUARDRAILS.md" >&2
    fi
    cat <<EOF >&2
Allowed commands: cat or sed (optionally prefixed with rtk), an exact GUARDRAILS.md
existence probe, or a narrow \`test -f GUARDRAILS.md && ... || ...\` wrapper.
EOF
    collect_missing_init_docs
    if [[ -n "$missing" ]]; then
      printf '\nMandatory documents still unread:%s\n' "$missing" >&2
    fi
    if (( repeated_invalid_read )); then
      cat <<EOF >&2

STOP_RETRYING — another invalid initialization read was already rejected.
Do not try command or path variations. Report the initialization-hook failure.
EOF
    fi
    exit 2
  fi

  reset_invalid_bash_read_marker
  if [[ -n "$SAFE_READ_TARGET" ]]; then
    mark_session_init_doc_path "$SAFE_READ_TARGET"
  fi
  clear_if_ready
  exit 0
fi

# Read calls always pass through; track mandatory doc reads. Codex filesystem
# MCP tools use "path"/"paths" while Claude uses "file_path".
if [[ "$tool_name" == "Read" || "$tool_name" =~ ^mcp__filesystem__read ]]; then
  read_paths=$(printf '%s\n%s\n%s\n' \
    "$(json_val file_path)" \
    "$(json_val path)" \
    "$(json_array_vals paths)" |
    sed '/^$/d')
  recognized_init_read=0
  while IFS= read -r file_path; do
    [[ -z "$file_path" ]] && continue
    # Same canonicalisation as $command and $cwd above, for the same reason:
    # these arrive as native paths and are compared against $project_dir, which
    # git reports forward-slashed even on Windows. Without it no native Read
    # clears the gate.
    if is_windows_shell; then
      file_path="${file_path//\\//}"
    fi
    if mark_session_init_doc_path "$file_path"; then
      recognized_init_read=1
    fi
  done <<< "$read_paths"
  if (( recognized_init_read )); then
    reset_invalid_bash_read_marker
  fi
  clear_if_ready

  exit 0
fi

# Non-Read tool call: block if gate not cleared.
# Stderr is shown to the agent as the block reason (exit 2 protocol).
collect_missing_init_docs

cat <<EOF >&2
BLOCKED — session initialization incomplete.

You must Read these files before using any other tool:
$missing
${agent_id:+
As a subagent you may use Read, Grep, Glob, WebFetch and WebSearch before that.}

Use Read, an MCP filesystem read tool, or a simple Bash read command
(cat or sed, optionally prefixed with rtk) on each path above, then retry your action.
EOF
exit 2
