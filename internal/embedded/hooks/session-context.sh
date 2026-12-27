#!/bin/bash
# SessionStart hook: provide proactive __BRAND_NAME_TITLE__ startup context.

input=$(cat)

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

is_windows_shell() {
  case "${OSTYPE:-}" in
    msys*|cygwin*|win32*) return 0 ;;
    *) return 1 ;;
  esac
}

quote_for_shell() {
  local value="$1"
  printf "'%s'" "$(printf '%s' "$value" | sed "s/'/'\\\\''/g")"
}

json_escape() {
  local value="$1"
  value=${value//\\/\\\\}
  value=${value//\"/\\\"}
  value=${value//$'\n'/\\n}
  value=${value//$'\r'/\\r}
  value=${value//$'\t'/\\t}
  printf '%s' "$value"
}

bounded_output() {
  local value="$1"
  printf '%s' "$value" | head -c 3000
}

repo_brand_index_hook_path() {
  local hook_path

  hook_path=$(git -C "$project_dir" rev-parse --git-path hooks/post-commit 2>/dev/null || true)
  if [[ -n "$hook_path" ]]; then
    # git returns this path relative to the repository, unless core.hooksPath is
    # absolute — then it hands back whatever form that setting holds, which on
    # Windows is C:\... and starts with no slash. Prefixing project_dir to that
    # yields a path that exists nowhere, and every index section below is then
    # silently skipped.
    case "$hook_path" in
      /*|[A-Za-z]:*) printf '%s' "$hook_path" ;;
      *) printf '%s/%s' "$project_dir" "$hook_path" ;;
    esac
    return 0
  fi

  printf '%s/.git/hooks/post-commit' "$project_dir"
}

truthy_env() {
  local value="$1"

  value="${value#"${value%%[![:space:]]*}"}"
  value="${value%"${value##*[![:space:]]}"}"
  value=$(printf '%s' "$value" | tr '[:upper:]' '[:lower:]')
  [[ "$value" == "1" || "$value" == "true" ]]
}

branded_env_gate() {
  local branded_name="$1"
  local legacy_name="$2"

  if [[ "${!branded_name+x}" == "x" ]]; then
    printf '%s' "${!branded_name}"
    return 0
  fi
  printf '%s' "${!legacy_name:-}"
}

semble_offline_ready() {
  command -v __BRAND_BINARY_NAME__ >/dev/null 2>&1 || return 1
  # The engine bounds the offline query to 30 seconds and shares preparation's
  # corpus lock. A busy/failed probe omits only Semble, preserving other context.
  __BRAND_BINARY_NAME__ semble-ready "$project_dir" >/dev/null 2>&1
}

root_sembleignore_safe() {
  local ignore_file="$project_dir/.sembleignore"
  local required_patterns=(
    "__BRAND_PROJECT_DIRNAME__/"
    ".worktrees/"
    "stacklit.json"
    "*.scip"
    ".env"
    ".env.*"
    "*.env"
    "credentials.*"
    "secrets.*"
    "*secret*.*"
    "*.pem"
    "*.key"
    "*.p12"
    "*.pfx"
    "*.jks"
    "*_rsa"
    "*_dsa"
    "*_ecdsa"
    "*_ed25519"
    "*.keystore"
    "*.truststore"
    "config/secrets/"
    "**/secrets/"
    "serviceAccountKey.json"
    "*-credentials.json"
  )
  local pattern

  [[ -f "$ignore_file" ]] || return 1
  for pattern in "${required_patterns[@]}"; do
    grep -Fxq "$pattern" "$ignore_file" 2>/dev/null || return 1
  done
}

cwd=$(json_val cwd)

# Canonicalise Windows path separators, as enforce-init.sh does.
#
# git rev-parse --show-toplevel reports a forward-slashed path even on Windows,
# while the cwd the agent sends is backslashed. Without this, whichever of the
# two answers wins decides the separator, and the fallback branch below emits
# paths like C:\Users\proj/stacklit.json — half native, half POSIX. On Windows
# the backslash is a reserved character that can never appear in a filename, so
# the rewrite is lossless; on Unix it is a legal filename character, so it must
# not be touched there.
if is_windows_shell; then
  cwd="${cwd//\\//}"
fi

brand_agent_id_var="__BRAND_ENV_PREFIX__""_AGENT_ID"
agent_id_value="${!brand_agent_id_var:-${LIZA_AGENT_ID:-}}"

project_dir="${CLAUDE_PROJECT_DIR:-}"
# MAS sessions run in the task checkout; CLAUDE_PROJECT_DIR may still name
# the parent checkout. Resolve from the event cwd (or actual cwd if absent).
if [[ -n "$agent_id_value" || -z "$project_dir" ]]; then
  if [[ -n "$cwd" ]]; then
    project_dir=$(git -C "$cwd" rev-parse --show-toplevel 2>/dev/null || printf '%s' "$cwd")
  else
    project_dir=$(git rev-parse --show-toplevel 2>/dev/null || pwd)
  fi
fi

# CLAUDE_PROJECT_DIR is set by the runtime and holds a native path, so it skips
# the canonicalisation applied to cwd above. Every path this hook prints is
# derived from project_dir, which would then be emitted half native and half
# POSIX depending only on which source supplied it.
if is_windows_shell; then
  project_dir="${project_dir//\\//}"
fi

# Claude runs this hook as SubagentStart too (DEV-954): a subagent gets no
# SessionStart and does not inherit the parent's system prompt, so it is told
# here how to initialize. The text stays short: Claude saves a large context to
# a file and shows the subagent only a preview.
if [[ "$(json_val hook_event_name)" == "SubagentStart" ]]; then
  brand_subagent_contracts_var="__BRAND_ENV_PREFIX__""_SUBAGENT_SYSTEM_PROMPT_CONTRACTS"
  subagent_docs="~/__BRAND_GLOBAL_DIRNAME__/CORE.md"
  guardrails_doc=""
  # A fork reuses the parent's prompt, so it never received subagent.md.
  if [[ "${!brand_subagent_contracts_var:-}" == "1" && "$(json_val agent_type)" != "fork" ]]; then
    supplied_docs="AGENT_TOOLS.md"
    [[ -f "$project_dir/GUARDRAILS.md" ]] && supplied_docs+=" and GUARDRAILS.md"
    subagent_intro="You are a __BRAND_NAME_TITLE__ subagent: follow SUBAGENT_MODE.md, which is in your system prompt with $supplied_docs."
  else
    subagent_docs+=", ~/__BRAND_GLOBAL_DIRNAME__/SUBAGENT_MODE.md, ~/__BRAND_GLOBAL_DIRNAME__/AGENT_TOOLS.md"
    [[ -f "$project_dir/GUARDRAILS.md" ]] && guardrails_doc=", $project_dir/GUARDRAILS.md"
    subagent_intro="You are a __BRAND_NAME_TITLE__ subagent (Mode Selection Gate: Subagent)."
  fi
  # Say what enforce-init.sh accepts, by name: it refuses read-only Bash too, so
  # "read-only tools work" would be false (DEV-1295).
  subagent_text() {
    printf '%s' "$subagent_intro Before any ordinary Bash command or state-changing call, read $subagent_docs$guardrails_doc in full, even if already in your context. Until then a hook refuses other calls, read-only Bash such as ls or grep included. Exempt: Read, mcp__filesystem__read*, Grep, Glob, WebFetch, WebSearch, ToolSearch, SubagentHandback. Bash accepts only init commands: one-document reads (cat or sed -n) and GUARDRAILS.md existence checks. To read a document in full, use Read, or cat <path> alone in a call; if the path has spaces, a file-read tool."
  }
  # A long project path must not push the text over 1 KB.
  if [[ -n "$guardrails_doc" ]] && (( $(subagent_text | wc -c) >= 1024 )); then
    guardrails_doc=", GUARDRAILS.md at the project root (use its absolute path)"
  fi
  printf '{"hookSpecificOutput":{"hookEventName":"SubagentStart","additionalContext":"%s"}}\n' "$(json_escape "$(subagent_text)")"
  exit 0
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
# link (DEV-954). A hook outside a CLI's hook directory was not installed for
# one and checks nothing. An installed one that cannot confirm the link (no
# binary, an error, unexpected output) counts it as not loaded, as the init
# gate does.
core_link_loaded() {
  local provider probe
  provider=$(hook_provider)
  [[ -z "$provider" ]] && return 0
  probe=$(__BRAND_BINARY_NAME__ contract-active --provider "$provider" --project-root "$project_dir" 2>/dev/null) || return 1
  [[ "$probe" == "active "* ]]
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

# Codex reads with the shell only: it gets each document as the command the
# init gate accepts. The other CLIs get the path, for their Read tool.
doc_ref() {
  if [[ "$(hook_provider)" == "codex" ]]; then
    printf '`cat %s`' "$(shell_doc_path "$1")"
  else
    printf '%s' "$1"
  fi
}

# A lane's launcher names the GUARDRAILS.md it injected by its sha256. The copy
# counts only when it is this checkout's: a task worktree can hold another one
# (ADR-0244). A pairing bundle has no launcher; its age is checked at startup.
guardrails_supplied() {
  local sum_var="__BRAND_ENV_PREFIX__""_SYSTEM_PROMPT_GUARDRAILS_SHA256" sum
  [[ -z "$agent_id_value" ]] && return 0
  sum=$({ sha256sum < "$project_dir/GUARDRAILS.md" || shasum -a 256 < "$project_dir/GUARDRAILS.md"; } 2>/dev/null)
  sum="${sum%% *}"
  [[ -n "$sum" && "$sum" == "${!sum_var:-}" ]]
}

core_not_loaded=""
if ! core_link_loaded; then
  core_not_loaded="~/__BRAND_GLOBAL_DIRNAME__/CORE.md is NOT loaded: your CLI's contract file does not link to it."
fi
guardrails_absent=""
if [[ ! -f "$project_dir/GUARDRAILS.md" ]]; then
  guardrails_absent="This checkout has no GUARDRAILS.md: skip it and do not check for it"
fi

brand_system_prompt_contracts_var="__BRAND_ENV_PREFIX__""_SYSTEM_PROMPT_CONTRACTS"
# Set by the launcher (or a pairing user) only when the contracts were injected
# into the system prompt (`__BRAND_BINARY_NAME__ use-system-prompt`); reading them again would waste the cache.
contracts_injected=0
[[ "${!brand_system_prompt_contracts_var:-}" == "1" ]] && contracts_injected=1
# Nothing rebuilds pairing.md at launch (DEV-951): ask the binary which of its
# sources changed or were removed since it was built. A bundle it cannot
# confirm gets the forced reads, as an unconfirmed CORE link does.
stale_names=()
stale_paths=()
removed_docs=()
if [[ "$contracts_injected" == "1" && -z "$agent_id_value" && -f "$project_dir/__BRAND_PROJECT_DIRNAME__/system-prompt-mode.json" ]]; then
  if stale_lines=$(__BRAND_BINARY_NAME__ system-prompt-stale --project-root "$project_dir" 2>/dev/null); then
    while IFS= read -r stale_line; do
      label="${stale_line#* }"
      case "$stale_line" in
        "removed "*) removed_docs+=("$label") ;;
        "changed ~/"*)
          stale_names+=("${label#\~/*/}")
          stale_paths+=("$label")
          ;;
        "changed "*)
          stale_names+=("$label")
          stale_paths+=("$project_dir/$label")
          ;;
      esac
    done <<< "$stale_lines"
  else
    contracts_injected=0
  fi
fi
if [[ "$contracts_injected" == "1" ]]; then
  if [[ -n "$agent_id_value" ]]; then
    injected_docs=(MULTI_AGENT_MODE.md AGENT_TOOLS.md)
  else
    injected_docs=(PAIRING_MODE.md AGENT_TOOLS.md COLLABORATION_CONTINUITY.md)
  fi
  [[ -z "$core_not_loaded" ]] && injected_docs=(CORE.md "${injected_docs[@]}")
  # The built files skip absent project documents: name only those present.
  guardrails_unconfirmed=0
  if [[ -z "$guardrails_absent" ]]; then
    if guardrails_supplied; then
      injected_docs+=(GUARDRAILS.md)
    else
      guardrails_unconfirmed=1
    fi
  fi
  if [[ -z "$agent_id_value" ]]; then
    [[ -f "$project_dir/REPOSITORY.md" ]] && injected_docs+=(REPOSITORY.md)
    [[ -f "$project_dir/docs/USAGE.md" ]] && injected_docs+=(docs/USAGE.md)
  fi
  claimed_docs=""
  for doc in "${injected_docs[@]}"; do
    [[ " ${stale_names[*]} " == *" $doc "* ]] && continue
    claimed_docs+="${claimed_docs:+, }$doc"
  done
  context="The __BRAND_NAME_TITLE__ contracts ($claimed_docs) are in your system prompt. Treat them as read; do not re-read those files."
  if [[ -n "$core_not_loaded" ]]; then
    # The built files leave CORE.md to the contract link, which is not there.
    context="$core_not_loaded MANDATORY: Read $(doc_ref "~/__BRAND_GLOBAL_DIRNAME__/CORE.md") fully before anything else. The other __BRAND_NAME_TITLE__ contracts are in your system prompt ($claimed_docs). Treat them as read; do not re-read those files."
  fi
  if (( guardrails_unconfirmed )); then
    guardrails_turn="before anything else"
    [[ -n "$core_not_loaded" ]] && guardrails_turn="right after CORE.md"
    context+=" A GUARDRAILS.md section in your system prompt is not confirmed to be this checkout's: disregard it. MANDATORY: Read $(doc_ref "$project_dir/GUARDRAILS.md") fully $guardrails_turn."
  elif [[ -n "$guardrails_absent" ]]; then
    context+=" $guardrails_absent, and disregard any GUARDRAILS.md section in your system prompt."
  fi
  if (( ${#stale_paths[@]} > 0 )); then
    stale_list=""
    for doc_path in "${stale_paths[@]}"; do
      stale_list+="${stale_list:+, }$(doc_ref "$doc_path")"
    done
    context+=" These changed since __BRAND_PROJECT_DIRNAME__/system-prompts/pairing.md was built, so its copy in your system prompt is outdated: $stale_list. MANDATORY: read them fully, one tool call at a time, before anything else."
  fi
  if (( ${#removed_docs[@]} > 0 )); then
    removed_list=""
    for doc in "${removed_docs[@]}"; do
      removed_list+="${removed_list:+, }$doc"
    done
    context+=" These were removed from the project since __BRAND_PROJECT_DIRNAME__/system-prompts/pairing.md was built, yet your system prompt still holds them: $removed_list. Disregard those sections."
  fi
  if (( ${#stale_paths[@]} + ${#removed_docs[@]} > 0 )); then
    context+=" To rebuild the file for the next session, run \`__BRAND_BINARY_NAME__ use-system-prompt\`."
  fi
else
if [[ -n "$core_not_loaded" ]]; then
  context="$core_not_loaded MANDATORY: Read it fully before anything else. "
else
  context="~/__BRAND_GLOBAL_DIRNAME__/CORE.md is already in your system prompt; do not re-read it at session start. "
fi
context+="MANDATORY: Read the documents listed as required. DO NOT fake reads. DO read them FULLY, one tool call at a time in the required order. DO NOT batch or parallelize reads. Complete the initialization sequence before doing ANYTHING else. User prompt is not a replacement and should be considered only after the init sequence is complete. "
required_docs=()
[[ -n "$core_not_loaded" ]] && required_docs+=("~/__BRAND_GLOBAL_DIRNAME__/CORE.md")
if [[ -n "$agent_id_value" ]]; then
  required_docs+=("~/__BRAND_GLOBAL_DIRNAME__/MULTI_AGENT_MODE.md")
else
  required_docs+=("~/__BRAND_GLOBAL_DIRNAME__/PAIRING_MODE.md")
fi
required_docs+=("~/__BRAND_GLOBAL_DIRNAME__/AGENT_TOOLS.md")
[[ -z "$guardrails_absent" ]] && required_docs+=("$project_dir/GUARDRAILS.md")
if [[ -z "$agent_id_value" ]]; then
  [[ -f "$project_dir/REPOSITORY.md" ]] && required_docs+=("$project_dir/REPOSITORY.md")
  [[ -f "$project_dir/docs/USAGE.md" ]] && required_docs+=("$project_dir/docs/USAGE.md")
  required_docs+=("~/__BRAND_GLOBAL_DIRNAME__/COLLABORATION_CONTINUITY.md")
fi
required_list=""
for doc_path in "${required_docs[@]}"; do
  required_list+="${required_list:+, }$(doc_ref "$doc_path")"
done
context+="$required_list."
[[ -n "$guardrails_absent" ]] && context+=" $guardrails_absent."
context+=" Only after those reads, answer the user."
fi
if [[ "$context" == *'`cat '* ]]; then
  context+=" Run each read command exactly as given, one per tool call"
  checkout_needs_quoting && context+=", from $project_dir"
  context+=": the init gate accepts an rtk prefix, but no condition, pipe or second document."
fi

hook_path=$(repo_brand_index_hook_path)

scip_files=()
if [[ -n "$agent_id_value" ]]; then
  brand_stacklit_gate_var="__BRAND_ENV_PREFIX__""_ENABLE_STACKLIT"
  stacklit_gate=$(branded_env_gate "$brand_stacklit_gate_var" "LIZA_ENABLE_STACKLIT")
  stacklit_path="$project_dir/stacklit.json"
  if truthy_env "$stacklit_gate" && [[ -f "$stacklit_path" ]]; then
    shell_stacklit_path=$(quote_for_shell "$stacklit_path")
  fi

  brand_scip_gate_var="__BRAND_ENV_PREFIX__""_ENABLE_SCIP_SEARCH"
  scip_gate=$(branded_env_gate "$brand_scip_gate_var" "LIZA_ENABLE_SCIP_SEARCH")
  if truthy_env "$scip_gate"; then
    scip_dir="$project_dir/__BRAND_PROJECT_DIRNAME__/scip"
    git_dir=$(git -C "$project_dir" rev-parse --path-format=absolute --git-dir 2>/dev/null || true)
    common_dir=$(git -C "$project_dir" rev-parse --path-format=absolute --git-common-dir 2>/dev/null || true)
    # Main-checkout agents (e.g. the orchestrator) use hook-published indexes.
    # Linked worktrees only use rerooted runtime copies, never root *.scip.
    if [[ -n "$git_dir" && "$git_dir" == "$common_dir" ]]; then
      scip_dir="$project_dir"
    fi
    for scip_path in "$scip_dir"/*.scip; do
      [[ -f "$scip_path" ]] || continue
      scip_files+=("$scip_path")
    done
  fi
elif [[ -f "$hook_path" ]] && grep -q '__BRAND_BINARY_NAME__-index' "$hook_path" 2>/dev/null; then
  stacklit_path="$project_dir/stacklit.json"
  if [[ -f "$stacklit_path" ]]; then
    shell_stacklit_path=$(quote_for_shell "$stacklit_path")
  fi

  for scip_path in "$project_dir"/*.scip; do
    [[ -f "$scip_path" ]] || continue
    scip_files+=("$scip_path")
  done
fi

semble_enabled=false
brand_semble_gate_var="__BRAND_ENV_PREFIX__""_ENABLE_SEMBLE"
semble_gate=$(branded_env_gate "$brand_semble_gate_var" "LIZA_ENABLE_SEMBLE")
if truthy_env "$semble_gate" && root_sembleignore_safe; then
  if { [[ -n "$agent_id_value" ]] && command -v semble >/dev/null 2>&1; } ||
    { [[ -z "$agent_id_value" ]] && semble_offline_ready; }; then
    semble_enabled=true
    shell_project_dir=$(quote_for_shell "$project_dir")
  fi
fi

functional_clusters_enabled=false
functional_clusters_path="$project_dir/functional-clusters.json"
brand_functional_clusters_gate_var="__BRAND_ENV_PREFIX__""_ENABLE_FUNCTIONAL_CLUSTERS"
functional_clusters_gate=$(branded_env_gate "$brand_functional_clusters_gate_var" "LIZA_ENABLE_FUNCTIONAL_CLUSTERS")
if truthy_env "$functional_clusters_gate" && [[ -f "$functional_clusters_path" ]]; then
  functional_clusters_enabled=true
  shell_functional_clusters_path=$(quote_for_shell "$functional_clusters_path")
fi

adr_dir_available=false
if [[ -d "$project_dir/specs/architecture/ADR" ]]; then
  adr_dir_available=true
fi

hook_output_format="${1:-}"

emit_context() {
  if [[ "$hook_output_format" == "copilot" ]]; then
    printf '{"additionalContext":"%s"}\n' "$(json_escape "$1")"
  else
    printf '{"hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"%s"}}\n' "$(json_escape "$1")"
  fi
}

if [[ -z "${shell_stacklit_path:-}" && "${#scip_files[@]}" -eq 0 && "$semble_enabled" != "true" && "$functional_clusters_enabled" != "true" && "$adr_dir_available" != "true" ]]; then
  emit_context "$context"
  exit 0
fi

if [[ "$adr_dir_available" == "true" ]]; then
  context+="
 // ADRs: specs/architecture/ADR"
fi

if [[ -n "$agent_id_value" ]] && [[ -n "${shell_stacklit_path:-}" || "${#scip_files[@]}" -gt 0 || "$semble_enabled" == "true" || "$functional_clusters_enabled" == "true" ]]; then
  context+="
 __BRAND_NAME_TITLE__ repository indexes detected. Multi-agent sessions can use these explicit paths for the current checkout. Worktree copies can lag a repo-root refresh and exclude the task's own edits; verify against source files before editing. Do not refresh indexes."
elif [[ -n "${shell_stacklit_path:-}" || "${#scip_files[@]}" -gt 0 ]]; then
  context+="
 __BRAND_NAME_TITLE__ repository indexes detected. Pairing mode can use these explicit repo-root index paths. They are refreshed after commits and do not reflect uncommitted changes; verify against source files before editing."
fi

if [[ -n "${shell_stacklit_path:-}" ]]; then
  context+="
 // Stacklit index: $stacklit_path
 // stacklit derive --ai-summary -i $shell_stacklit_path
 // stacklit find-module <query> -i $shell_stacklit_path
 // stacklit get-module <module> -i $shell_stacklit_path
 // stacklit get-dependencies <module> -i $shell_stacklit_path
 // stacklit get-hints -i $shell_stacklit_path
 // stacklit get-hot-files -i $shell_stacklit_path"
fi

if [[ "${#scip_files[@]}" -gt 0 ]]; then
  context+="
 // SCIP indexes:"
  for scip_path in "${scip_files[@]}"; do
    language=$(basename "$scip_path" .scip)
    case "$language" in
      go) display_language="Go" ;;
      typescript) display_language="TypeScript" ;;
      python) display_language="Python" ;;
      *) display_language="$language" ;;
    esac
    context+="
 // $display_language index: $scip_path"
  done
  context+="
 // scip-search symbols --index <index-path> --name Foo --name Bar
 // scip-search packages --index <index-path> --prefix com.example
 // scip-search references --index <index-path> --name Handler --one-line
 // scip-search references --index <index-path> --symbol '<exact-foo>' --symbol '<exact-bar>' --location-only
 // scip-search implementations --index <index-path> --name Interface --one-line (implementation rows may be absent for Python)
 // scip-search impact --index <index-path> --symbol '<exact-symbol>' --one-line
 // scip-search graph --index <index-path> --symbol '<exact-symbol>' --markdown
 // Use impact first for pre-edit blast radius; graph/impact can be noisy for large functions and Python indexes."
fi

if [[ -n "${shell_stacklit_path:-}" ]] && [[ "${#scip_files[@]}" -gt 0 ]]; then
  context+="
 // Orient with Stacklit first, then trace precisely with scip-search."
fi

if [[ -n "${shell_stacklit_path:-}" ]]; then
  context+="
 === Run \`stacklit derive --ai-summary -i $shell_stacklit_path\` at the end of the session initialization."
fi

if [[ "$semble_enabled" == "true" ]]; then
  context+="
 // Semble semantic search is available for this repo root: $project_dir
 // semble search \"where is review submission validated?\" $shell_project_dir --content all
 // semble search \"agent CLI defaults\" $shell_project_dir --top-k 10 --content all
 // semble search \"where is task superseding specified?\" $shell_project_dir --content all
 // semble search \"default CLI config\" $shell_project_dir --content all
 // semble find-related <file_path> <line> $shell_project_dir --content all
 // Use --content all to reuse the prepared corpus; other modes replace it.
 // Semble returns candidate chunks, not proof; verify source files before editing.
 // Do not use rg for broad-scope or common-word conceptual queries."
fi

if [[ "$functional_clusters_enabled" == "true" ]]; then
  context+="
 // Functional clusters artifact: $functional_clusters_path
 // functional-clusters list --clusters $shell_functional_clusters_path
 // functional-clusters explain --clusters $shell_functional_clusters_path '<exact-member-symbol>'
 // Functional clusters are advisory and may be stale; verify against source files before editing."
fi

emit_context "$context"
