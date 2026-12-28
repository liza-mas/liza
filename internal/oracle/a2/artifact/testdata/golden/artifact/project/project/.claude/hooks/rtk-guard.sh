#!/bin/bash
# PreToolUse hook: block RTK anti-patterns in both multi-agent and pairing modes.
# Enforces AGENT_TOOLS.md rules:
#   - Do not read RTK tee files — the compressed summary is the authoritative output.
#   - Do not use rtk proxy, or rtk bypass, its name since RTK 1.0.
# Registered for Bash (tool_input.command) and Read (tool_input.file_path).
# It never returns updatedInput: Claude Code reviews the command as written.
# No external dependencies (no jq). Portable across Linux and macOS.

input=$(cat)

# Extract a JSON string value without jq, up to its closing quote: an escaped
# quote inside the value does not end it.
json_val() { printf '%s\n' "$input" | grep -oE "\"$1\"[[:space:]]*:[[:space:]]*\"([^\"\\\\]|\\\\.)*\"" | head -1 | sed -E 's/^"[^"]*"[[:space:]]*:[[:space:]]*"//;s/"$//'; }

# One simple command per line. Splitting ignores quoting, which can only
# separate a flag from its command: a denial at worst.
commands=$(json_val command | sed -e 's/\\\\\\n/ /g' -e 's/\\[nr]/\
/g' -e 's/\\t/ /g' | tr ';|&()`' '\n')
file_path=$(json_val file_path)

tee_dir='\.local/share/rtk/tee'
sp='[[:space:]]'
raw_rtk="(^|[^[:alnum:]_.-])rtk($sp+-[^[:space:]]+)*$sp+(proxy|bypass)($sp|\$)"
# The one permitted use (https://github.com/rtk-ai/rtk/pull/925) must be the whole
# command, in plain words: a quote, a comment or an expansion could make the flag
# something other than an argument of pytest.
word='-{0,2}[[:alnum:]_./:=,@%+][[:alnum:]_./:=,@%+-]*'
pytest_collection="^$sp*rtk$sp+(proxy|bypass)$sp+(python[0-9.]*$sp+-m$sp+)?pytest($sp+$word)*$sp+--collect-only($sp+$word)*$sp*\$"

reason=""

if printf '%s\n%s\n' "$commands" "$file_path" | tr -d "\"'\\\\" | grep -qE "$tee_dir"; then
  reason="RTK compressed output is authoritative. Do not read tee files — diagnose from the summary. Do not try to work around RTK."
elif printf '%s\n' "$commands" | grep -vE "$pytest_collection" | tr -d "\"'\\\\" | grep -qE "$raw_rtk"; then
  reason="RTK compressed output is authoritative. In case of error, fix your command. Do not try to work around RTK."
fi

if [[ -n "$reason" ]]; then
  if [[ "${1:-}" == "copilot" ]]; then
    printf '{"permissionDecision":"deny","permissionDecisionReason":"%s"}\n' "$reason"
  else
    cat <<EOF
{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"$reason"}}
EOF
  fi
fi
