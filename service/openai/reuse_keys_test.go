package openai

import (
	"testing"

	"gemini-wrapper/model"
)

func TestReuseKeys(t *testing.T) {
	base := model.OpenAIChatCompletionRequest{
		Model: "model-a",
		Messages: []model.OpenAIChatMessage{
			{Role: "user", Content: "question"},
			{Role: "assistant", Content: "", ToolCalls: []model.OpenAIToolCall{{ID: "call-1", Type: "function", Function: model.OpenAIFunctionCall{Name: "lookup", Arguments: `{"x":1}`}}}},
		},
		Tools:      []model.OpenAITool{{Type: "function", Function: model.OpenAIFunctionDefinition{Name: "lookup"}}},
		ToolChoice: "auto",
	}
	var scope [32]byte
	keys, ok := reuseKeys(scope, base)
	if !ok {
		t.Fatal("reuseKeys(base) failed")
	}

	stream := base
	stream.Stream = true
	streamKeys, ok := reuseKeys(scope, stream)
	if !ok || len(streamKeys) != len(keys) || streamKeys[len(keys)-1] != keys[len(keys)-1] {
		t.Fatal("Stream toggle changed final key")
	}

	spaced := base
	spaced.Messages = append([]model.OpenAIChatMessage(nil), base.Messages...)
	spaced.Messages[1].ToolCalls = append([]model.OpenAIToolCall(nil), base.Messages[1].ToolCalls...)
	spaced.Messages[1].ToolCalls[0].Function.Arguments = `{ "x" : 1 }`
	spacedKeys, ok := reuseKeys(scope, spaced)
	if !ok || spacedKeys[len(keys)-1] != keys[len(keys)-1] {
		t.Fatal("equivalent argument JSON changed final key")
	}
	if base.Messages[1].ToolCalls[0].Function.Arguments != `{"x":1}` {
		t.Fatal("reuseKeys mutated request arguments")
	}

	mutations := []struct {
		name string
		edit func(*model.OpenAIChatCompletionRequest)
	}{
		{"model", func(r *model.OpenAIChatCompletionRequest) { r.Model = "model-b" }},
		{"user", func(r *model.OpenAIChatCompletionRequest) { r.User = "user-b" }},
		{"system text", func(r *model.OpenAIChatCompletionRequest) {
			r.Messages[0].Role = "system"
			r.Messages[0].Content = "different"
		}},
		{"tools", func(r *model.OpenAIChatCompletionRequest) { r.Tools[0].Function.Name = "other" }},
		{"tool choice", func(r *model.OpenAIChatCompletionRequest) { r.ToolChoice = "none" }},
	}
	for _, tc := range mutations {
		t.Run(tc.name, func(t *testing.T) {
			changed := base
			changed.Messages = append([]model.OpenAIChatMessage(nil), base.Messages...)
			changed.Tools = append([]model.OpenAITool(nil), base.Tools...)
			tc.edit(&changed)
			got, ok := reuseKeys(scope, changed)
			if !ok || got[len(got)-1] == keys[len(keys)-1] {
				t.Fatal("mutation did not change final key")
			}
		})
	}
	otherScope := scope
	otherScope[0] = 1
	scopeKeys, ok := reuseKeys(otherScope, base)
	if !ok || scopeKeys[len(keys)-1] == keys[len(keys)-1] {
		t.Fatal("scope change did not change final key")
	}
}

func TestToolTail(t *testing.T) {
	msgs := []model.OpenAIChatMessage{
		{Role: "assistant", ToolCalls: []model.OpenAIToolCall{{ID: "a"}, {ID: "b"}}},
		{Role: "tool", ToolCallID: "b"},
		{Role: "tool", ToolCallID: "a"},
		{Role: "assistant", ToolCalls: []model.OpenAIToolCall{{ID: "c"}}},
		{Role: "tool", ToolCallID: "c"},
	}
	if !toolTail(msgs) {
		t.Fatal("complete alternating tool rounds rejected")
	}
	bad := append([]model.OpenAIChatMessage(nil), msgs...)
	bad[len(bad)-1].ToolCallID = "wrong-id"
	if toolTail(bad) {
		t.Fatal("mismatched tool result accepted")
	}
}
