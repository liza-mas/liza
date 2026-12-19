package toolresult

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
)

// Claude passes successful MCP output as a content-block array, not the
// transport CallToolResult envelope (observed with Claude 2.1.267). Preserve
// non-text blocks verbatim; compact only textual blocks as one invocation.
func claudeMCPPostToolResult(store *Store, hook ClaudeHookInput, metadata Result) (map[string]any, error) {
	blocks, ok := hook.Response.([]any)
	if !ok {
		return nil, fmt.Errorf("invalid Claude MCP content-block shape")
	}
	var texts []any
	for _, block := range blocks {
		value, ok := block.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("invalid Claude MCP block")
		}
		if value["type"] == "text" {
			texts = append(texts, value)
		}
	}
	if len(texts) == 0 {
		return map[string]any{}, nil
	}
	encoded, err := json.Marshal(texts)
	if err != nil {
		return nil, fmt.Errorf("invalid Claude MCP text encoding")
	}
	command, err := json.Marshal(hook.Input)
	if err != nil {
		return nil, err
	}
	metadata.Tool, metadata.Command, metadata.SessionID, metadata.Content = string(hook.Tool), string(command), hook.SessionID, string(encoded)
	metadata.ContentJSON = true
	processed, err := store.Process(metadata)
	if err != nil {
		return nil, err
	}
	if processed == string(encoded) {
		return map[string]any{}, nil
	}
	var textBlocks []any
	if err := json.Unmarshal([]byte(processed), &textBlocks); err != nil {
		textBlocks = []any{map[string]any{"type": "text", "text": processed}}
	}
	replacement := make([]any, 0, len(blocks))
	inserted := false
	for _, block := range blocks {
		if block.(map[string]any)["type"] == "text" {
			if !inserted {
				replacement = append(replacement, textBlocks...)
				inserted = true
			}
		} else {
			replacement = append(replacement, block)
		}
	}
	return map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": string(HookEventPostToolUse), "updatedToolOutput": replacement}}, nil
}

// Failed provider tools do not support output replacement. Externalize the
// available error and stop BEFORE another sampling request instead of leaking
// an oversized/redacted original. Small ordinary failures retain native flow.
func claudeFailureResult(store *Store, hook ClaudeHookInput, metadata Result) (map[string]any, error) {
	if hook.Error == "" {
		return map[string]any{}, nil
	}
	command, err := json.Marshal(hook.Input)
	if err != nil {
		return nil, err
	}
	metadata.Tool, metadata.Command, metadata.SessionID, metadata.Content = string(hook.Tool), string(command), hook.SessionID, hook.Error
	metadata.Truncated = strings.Contains(hook.Error, "characters truncated")
	processed, err := store.Process(metadata)
	if err != nil {
		return nil, err
	}
	if processed == hook.Error {
		return map[string]any{}, nil
	}
	return map[string]any{"continue": false, "stopReason": "Tool-result boundary stopped this session: provider failure output cannot be replaced safely. Sanitized error: " + processed}, nil
}

// Claude 2.1.267 ignores continue:false on PostToolUseFailure; PostToolBatch
// actually stops before sampling. Check only residual unfiltered native/MCP
// content, so successful already-compacted results do not generate duplicate
// telemetry. This is a fail-closed stop, not a failed-tool output rewrite.
// Batch entries carry no failure flag, and native entries arrive as longer
// model-facing text (line-numbered Read), so native byte budgets belong to
// PostToolUse: the size check applies to MCP only, sanitization to both.
func claudeBatchGuard(store *Store, hook ClaudeHookInput, metadata Result) (map[string]any, error) {
	for _, call := range hook.ToolCalls {
		native := call.Tool == HookToolRead || call.Tool == HookToolGrep || call.Tool == HookToolGlob
		if !native && !strings.HasPrefix(string(call.Tool), "mcp__") {
			continue
		}
		content, isJSON, budgeted, err := claudeBatchContent(call.Response)
		if err != nil {
			return nil, err
		}
		oversized := !native && budgeted > store.config.ThresholdBytes
		if !oversized && store.sanitizeContent(content, isJSON) == content {
			continue
		}
		call.Event, call.Error, call.SessionID = HookEventPostToolUseFailure, content, hook.SessionID
		metadata.ContentJSON = isJSON
		return claudeFailureResult(store, call, metadata)
	}
	return map[string]any{}, nil
}

// claudeBatchContent returns the view of a batch response the guard judges, and
// how many bytes of it the text budget covers. Base64 image and PDF payloads
// are opaque: scanned as text they match secret patterns by chance, and the
// budget does not bound them. Only the payload leaves the view. PostToolUse
// ignores non-text Reads, so this guard is the only check on their other
// strings (notebook and PDF text). Media blocks leave the budget whole, which
// keeps it equal to what claudeMCPPostToolResult measured.
func claudeBatchContent(response any) (content string, isJSON bool, budgeted int, err error) {
	if text, ok := response.(string); ok {
		return text, false, len(text), nil
	}
	blocks, ok := response.([]any)
	if !ok {
		encoded, err := json.Marshal(response)
		return string(encoded), true, len(encoded), err
	}
	view, counted := make([]any, 0, len(blocks)), make([]any, 0, len(blocks))
	for _, block := range blocks {
		masked, media := withoutMediaPayload(block)
		view = append(view, masked)
		if !media {
			counted = append(counted, block)
		}
	}
	encoded, err := json.Marshal(view)
	if err != nil {
		return "", true, 0, err
	}
	budget, err := json.Marshal(counted)
	return string(encoded), true, len(budget), err
}

// withoutMediaPayload returns a copy of an image or document block with its
// base64 data replaced by a marker, and whether the block carried such data.
// Any other block is returned as is.
func withoutMediaPayload(block any) (any, bool) {
	value, _ := block.(map[string]any)
	source, _ := value["source"].(map[string]any)
	if value["type"] != "image" && value["type"] != "document" || source["type"] != "base64" {
		return block, false
	}
	if _, ok := source["data"].(string); !ok {
		return block, false
	}
	value, source = maps.Clone(value), maps.Clone(source)
	source["data"] = "[base64 payload omitted]"
	value["source"] = source
	return value, true
}
