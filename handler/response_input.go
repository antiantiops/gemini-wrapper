package handler

import (
	"fmt"
	"strings"

	"gemini-wrapper/model"
)

func responseChat(req model.OpenAIResponseRequest) (model.OpenAIChatCompletionRequest, error) {
	out := model.OpenAIChatCompletionRequest{Model: req.Model, Stream: false}
	if req.Instructions != "" {
		out.Messages = append(out.Messages, model.OpenAIChatMessage{Role: "system", Content: req.Instructions})
	}
	textOf := func(v any) (string, error) {
		var text strings.Builder
		switch x := v.(type) {
		case string:
			return x, nil
		case []any:
			for _, item := range x {
				m, ok := item.(map[string]any)
				if !ok {
					return "", fmt.Errorf("unsupported input item %T", item)
				}
				t, ok := m["type"].(string)
				if !ok || (t != "input_text" && t != "output_text") {
					return "", fmt.Errorf("unsupported text item type %v", m["type"])
				}
				s, ok := m["text"].(string)
				if !ok {
					return "", fmt.Errorf("%s text must be string", t)
				}
				text.WriteString(s)
			}
			return text.String(), nil
		default:
			return "", fmt.Errorf("unsupported input type %T", v)
		}
	}
	switch input := req.Input.(type) {
	case string:
		out.Messages = append(out.Messages, model.OpenAIChatMessage{Role: "user", Content: input})
	case []any:
		for _, value := range input {
			m, ok := value.(map[string]any)
			if !ok {
				return out, fmt.Errorf("unsupported input item %T", value)
			}
			t, _ := m["type"].(string)
			switch t {
			case "message", "":
				role, ok := m["role"].(string)
				if !ok || role == "" {
					return out, fmt.Errorf("message role must be string")
				}
				text, err := textOf(m["content"])
				if err != nil {
					return out, err
				}
				out.Messages = append(out.Messages, model.OpenAIChatMessage{Role: role, Content: text})
			case "function_call":
				id, idOK := m["call_id"].(string)
				name, nameOK := m["name"].(string)
				args, argsOK := m["arguments"].(string)
				if !idOK || !nameOK || !argsOK || id == "" || name == "" {
					return out, fmt.Errorf("malformed function_call")
				}
				out.Messages = append(out.Messages, model.OpenAIChatMessage{Role: "assistant", ToolCalls: []model.OpenAIToolCall{{ID: id, Type: "function", Function: model.OpenAIFunctionCall{Name: name, Arguments: args}}}})
			case "function_call_output":
				id, ok := m["call_id"].(string)
				if !ok {
					return out, fmt.Errorf("function_call_output call_id must be string")
				}
				output, exists := m["output"].(string)
				if !exists || id == "" {
					return out, fmt.Errorf("function_call_output missing output")
				}
				out.Messages = append(out.Messages, model.OpenAIChatMessage{Role: "tool", ToolCallID: id, Content: output})
			default:
				return out, fmt.Errorf("unsupported input item type %q", t)
			}
		}
	default:
		return out, fmt.Errorf("unsupported input type %T", input)
	}
	for _, tool := range req.Tools {
		if tool.Name == "" || tool.Type != "function" {
			return out, fmt.Errorf("unsupported tool type %q", tool.Type)
		}
		out.Tools = append(out.Tools, model.OpenAITool{Type: tool.Type, Function: tool.OpenAIFunctionDefinition})
	}
	switch choice := req.ToolChoice.(type) {
	case nil:
	case string:
		if choice != "auto" && choice != "none" && choice != "required" {
			return out, fmt.Errorf("invalid tool_choice")
		}
		out.ToolChoice = choice
	case map[string]any:
		name, _ := choice["name"].(string)
		if name == "" || choice["type"] != "function" {
			return out, fmt.Errorf("invalid function choice")
		}
		out.ToolChoice = map[string]any{"type": "function", "function": map[string]any{"name": name}}
	default:
		return out, fmt.Errorf("invalid tool_choice")
	}
	return out, nil
}
