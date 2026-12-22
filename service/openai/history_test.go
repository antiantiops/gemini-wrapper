package openai

import (
	"encoding/json"
	"strings"
	"testing"

	"gemini-wrapper/model"
)

func TestAssistantContentWithToolCalls(t *testing.T) {
	const (
		textMarker       = "TEXT_MARKER_BEFORE_TOOL"
		toolCallID       = "call_marker_123"
		toolResultMarker = "TOOL_RESULT_MARKER_456"
	)

	raw := `{
		"model": "test-model",
		"messages": [
			{
				"role": "assistant",
				"content": "` + textMarker + `",
				"tool_calls": [
					{
						"id": "` + toolCallID + `",
						"type": "function",
						"function": {
							"name": "lookup",
							"arguments": "{\"q\":\"test\"}"
						}
					}
				]
			},
			{
				"role": "tool",
				"tool_call_id": "` + toolCallID + `",
				"content": "` + toolResultMarker + `"
			}
		]
	}`

	var req model.OpenAIChatCompletionRequest
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}

	prompt := buildPromptFromRequest(req)

	textIdx := strings.Index(prompt, textMarker)
	callIdx := strings.Index(prompt, toolCallID)
	resultIdx := strings.Index(prompt, toolResultMarker)

	if textIdx < 0 {
		t.Fatalf("prompt missing text marker %q: %s", textMarker, prompt)
	}
	if callIdx < 0 {
		t.Fatalf("prompt missing tool call ID %q: %s", toolCallID, prompt)
	}
	if resultIdx < 0 {
		t.Fatalf("prompt missing tool result marker %q: %s", toolResultMarker, prompt)
	}
	if !(textIdx < callIdx && callIdx < resultIdx) {
		t.Fatalf("unexpected marker order (text=%d, call=%d, result=%d): %s", textIdx, callIdx, resultIdx, prompt)
	}
}
