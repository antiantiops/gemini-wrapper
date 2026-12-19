package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gemini-wrapper/model"
	"gemini-wrapper/service/gemini/gemini_impl"
)

type fakeGeminiService struct {
	answer string
	err    error
	status *model.GeminiStatus
}

func (f *fakeGeminiService) Ask(_ string, modelName string) (string, *model.GeminiStatus, error) {
	_ = modelName
	if f.err != nil {
		return "", &model.GeminiStatus{HTTPStatus: 500, Code: "internal_error", Message: f.err.Error()}, f.err
	}
	return f.answer, f.status, nil
}

func (f *fakeGeminiService) AskWithEnv(question string, modelName string, _ map[string]string) (string, *model.GeminiStatus, error) {
	return f.Ask(question, modelName)
}

func TestCreateChatCompletionSuccess(t *testing.T) {
	svc := &fakeGeminiService{answer: "hello"}
	adapter := NewGeminiAdapter(svc)

	resp, err := adapter.CreateChatCompletion(model.OpenAIChatCompletionRequest{
		Model: "gemini-2.5-flash",
		Messages: []model.OpenAIChatMessage{
			{Role: "user", Content: "say hi"},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(resp.Choices) != 1 || resp.Choices[0].Message.Content != "hello" {
		t.Fatalf("unexpected response: %#v", resp)
	}
}

func TestCreateCompletionError(t *testing.T) {
	svc := &fakeGeminiService{err: errors.New("boom")}
	adapter := NewGeminiAdapter(svc)

	_, err := adapter.CreateCompletion(model.OpenAICompletionRequest{Prompt: "test"})
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestCreateChatCompletionRejectsNMoreThanOne(t *testing.T) {
	svc := &fakeGeminiService{answer: "hello"}
	adapter := NewGeminiAdapter(svc)

	_, err := adapter.CreateChatCompletion(model.OpenAIChatCompletionRequest{
		Model: "gemini-2.5-flash",
		Messages: []model.OpenAIChatMessage{
			{Role: "user", Content: "say hi"},
		},
		N: 2,
	})
	if err == nil {
		t.Fatal("expected error")
	}

	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected APIError, got %T", err)
	}
	if apiErr.HTTPStatus != 400 || apiErr.Type != "invalid_request_error" || apiErr.Code != "n_not_supported" {
		t.Fatalf("unexpected api error: %#v", apiErr)
	}
}

func TestCreateChatCompletionRejectsNNegative(t *testing.T) {
	svc := &fakeGeminiService{answer: "hello"}
	adapter := NewGeminiAdapter(svc)

	_, err := adapter.CreateChatCompletion(model.OpenAIChatCompletionRequest{
		Model: "gemini-2.5-flash",
		Messages: []model.OpenAIChatMessage{
			{Role: "user", Content: "say hi"},
		},
		N: -1,
	})
	if err == nil {
		t.Fatal("expected error")
	}

	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected APIError, got %T", err)
	}
	if apiErr.HTTPStatus != 400 || apiErr.Type != "invalid_request_error" || apiErr.Code != "n_not_supported" || apiErr.Message != "n<0 is not supported" {
		t.Fatalf("unexpected api error: %#v", apiErr)
	}
}

func TestCreateCompletionRejectsNMoreThanOne(t *testing.T) {
	svc := &fakeGeminiService{answer: "hello"}
	adapter := NewGeminiAdapter(svc)

	_, err := adapter.CreateCompletion(model.OpenAICompletionRequest{Prompt: "test", N: 2})
	if err == nil {
		t.Fatal("expected error")
	}

	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected APIError, got %T", err)
	}
	if apiErr.HTTPStatus != 400 || apiErr.Type != "invalid_request_error" || apiErr.Code != "n_not_supported" {
		t.Fatalf("unexpected api error: %#v", apiErr)
	}
}

func TestCreateCompletionRejectsNNegative(t *testing.T) {
	svc := &fakeGeminiService{answer: "hello"}
	adapter := NewGeminiAdapter(svc)

	_, err := adapter.CreateCompletion(model.OpenAICompletionRequest{Prompt: "test", N: -1})
	if err == nil {
		t.Fatal("expected error")
	}

	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected APIError, got %T", err)
	}
	if apiErr.HTTPStatus != 400 || apiErr.Type != "invalid_request_error" || apiErr.Code != "n_not_supported" || apiErr.Message != "n<0 is not supported" {
		t.Fatalf("unexpected api error: %#v", apiErr)
	}
}

func TestCreateResponseSuccess(t *testing.T) {
	svc := &fakeGeminiService{answer: "hello"}
	adapter := NewGeminiAdapter(svc)

	resp, err := adapter.CreateResponse(model.OpenAIResponseRequest{Model: "gemini-2.5-flash", Input: "say hi"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.Object != "response" || resp.OutputText != "hello" {
		t.Fatalf("unexpected response: %#v", resp)
	}
}

func TestCreateResponseRejectsInvalidInput(t *testing.T) {
	svc := &fakeGeminiService{answer: "hello"}
	adapter := NewGeminiAdapter(svc)

	_, err := adapter.CreateResponse(model.OpenAIResponseRequest{Input: []interface{}{123}})
	if err == nil {
		t.Fatal("expected error")
	}

	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected APIError, got %T", err)
	}
	if apiErr.HTTPStatus != 400 || apiErr.Type != "invalid_request_error" || apiErr.Code != "input_invalid" {
		t.Fatalf("unexpected api error: %#v", apiErr)
	}
}

func TestCreateResponseRejectsObjectItemWithoutContentOrText(t *testing.T) {
	svc := &fakeGeminiService{answer: "hello"}
	adapter := NewGeminiAdapter(svc)

	_, err := adapter.CreateResponse(model.OpenAIResponseRequest{Input: []interface{}{map[string]interface{}{"foo": "bar"}}})
	if err == nil {
		t.Fatal("expected error")
	}

	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected APIError, got %T", err)
	}
	if apiErr.HTTPStatus != 400 || apiErr.Type != "invalid_request_error" || apiErr.Code != "input_invalid" {
		t.Fatalf("unexpected api error: %#v", apiErr)
	}
}

func TestCreateResponseSkipsUnsupportedContentArrayElements(t *testing.T) {
	svc := &fakeGeminiService{answer: "hello"}
	adapter := NewGeminiAdapter(svc)

	resp, err := adapter.CreateResponse(model.OpenAIResponseRequest{Input: []interface{}{
		map[string]interface{}{
			"content": []interface{}{"ok", 123},
		},
	}})
	if err != nil {
		t.Fatalf("expected success, got error: %v", err)
	}
	if resp.OutputText != "hello" {
		t.Fatalf("unexpected output: %q", resp.OutputText)
	}
}

func TestCreateResponseRejectsContentArrayMapWithoutNonEmptyText(t *testing.T) {
	svc := &fakeGeminiService{answer: "hello"}
	adapter := NewGeminiAdapter(svc)

	_, err := adapter.CreateResponse(model.OpenAIResponseRequest{Input: []interface{}{
		map[string]interface{}{
			"content": []interface{}{map[string]interface{}{"foo": "bar"}},
		},
	}})
	if err == nil {
		t.Fatal("expected error")
	}

	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected APIError, got %T", err)
	}
	if apiErr.HTTPStatus != 400 || apiErr.Type != "invalid_request_error" || apiErr.Code != "input_invalid" {
		t.Fatalf("unexpected api error: %#v", apiErr)
	}
	if !strings.Contains(apiErr.Message, "input is required") {
		t.Fatalf("expected input-required error, got: %q", apiErr.Message)
	}
}

func TestCreateChatCompletionUsesResolvedModelFromStatus(t *testing.T) {
	svc := &fakeGeminiService{
		answer: "hello",
		status: &model.GeminiStatus{Model: "gemini-2.5-flash"},
	}
	adapter := NewGeminiAdapter(svc)

	resp, err := adapter.CreateChatCompletion(model.OpenAIChatCompletionRequest{
		Model: "gemini-3.1-pro-preview",
		Messages: []model.OpenAIChatMessage{
			{Role: "user", Content: "say hi"},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.Model != "gemini-2.5-flash" {
		t.Fatalf("expected fallback model in response, got %q", resp.Model)
	}
}

type toolRetryService struct {
	fakeGeminiService
	answers []string
	calls   int
}

func (f *toolRetryService) Ask(_, _ string) (string, *model.GeminiStatus, error) {
	f.calls++
	return f.answers[f.calls-1], nil, nil
}

func (f *toolRetryService) Stream(_ context.Context, prompt, modelName string, emit func(gemini_impl.StreamEvent) error) (*model.GeminiStatus, error) {
	answer, _, err := f.Ask(prompt, modelName)
	if err != nil {
		return nil, err
	}
	if answer == "native-tool-event" {
		return nil, emit(gemini_impl.StreamEvent{Type: "step_update", RawEvent: map[string]interface{}{
			"step_update": map[string]interface{}{"step_type": "tool", "state": "ACTIVE", "tool_name": "run_cmd"},
		}})
	}
	return nil, emit(gemini_impl.StreamEvent{Delta: answer})
}

func TestAutoToolResponseRetry(t *testing.T) {
	invalid := `{"tool_calls":[{"name":"unknown","arguments":{}}]}`
	valid := `{"tool_calls":[{"name":"read_file","arguments":{}}]}`
	for _, stream := range []bool{false, true} {
		for _, tc := range []struct {
			name    string
			answers []string
			want    string
		}{
			{"retry", []string{invalid, valid}, "tool_calls"},
			{"mixed prose", []string{"Workspace unavailable. Client should take over.\n" + valid, valid}, "tool_calls"},
			{"mixed reordered", []string{"progress\n" + `{"note":"running","tool_calls":[{"name":"read_file","arguments":{}}]}`, valid}, "tool_calls"},
			{"mixed fenced", []string{"```json\n" + valid + "\n```\nI will continue.", valid}, "tool_calls"},
			{"mixed reject", []string{"progress\n" + valid, "progress\n" + valid}, "error"},
			{"native retry", []string{"native-tool-event", valid}, "tool_calls"},
			{"native reject", []string{"native-tool-event", "native-tool-event"}, "error"},
			{"native then prose", []string{"native-tool-event", "ordinary prose"}, "error"},
			{"ordinary mention", []string{"The tool_calls field contains calls."}, "stop"},
			{"reject", []string{invalid, invalid}, "error"},
			{"retry prose", []string{invalid, "ordinary prose"}, "error"},
			{"empty", []string{`{"tool_calls":[]}`, invalid}, "error"},
			{"prose", []string{"ordinary prose"}, "stop"},
		} {
			t.Run(fmt.Sprintf("stream=%t/%s", stream, tc.name), func(t *testing.T) {
				svc := &toolRetryService{answers: tc.answers}
				a := NewGeminiAdapter(svc)
				req := model.OpenAIChatCompletionRequest{Messages: []model.OpenAIChatMessage{{Role: "user", Content: "test"}}, Tools: []model.OpenAITool{{Type: "function", Function: model.OpenAIFunctionDefinition{Name: "read_file"}}}}
				var resp model.OpenAIChatCompletionResponse
				var err error
				if stream {
					resp, err = a.StreamChatCompletion(context.Background(), req, func(delta string) error { t.Fatalf("unexpected raw delta: %s", delta); return nil })
				} else {
					resp, err = a.CreateChatCompletion(req)
				}
				if svc.calls != len(tc.answers) {
					t.Fatalf("calls=%d, want %d", svc.calls, len(tc.answers))
				}
				if tc.want == "error" {
					if e, ok := err.(*APIError); !ok || e.Code != "invalid_tool_call" {
						t.Fatalf("unexpected error: %v", err)
					}
					return
				}
				if err != nil || len(resp.Choices) != 1 || resp.Choices[0].FinishReason != tc.want {
					t.Fatalf("unexpected response: %#v, %v", resp, err)
				}
				if tc.want == "tool_calls" && (resp.Choices[0].Message.Content != nil || len(resp.Choices[0].Message.ToolCalls) != 1 || resp.Choices[0].Message.ToolCalls[0].Function.Name != "read_file") {
					t.Fatalf("not a client tool call: %#v", resp.Choices[0])
				}
			})
		}
	}
}

// Exercise the real backend's NDJSON transport without executing any client tool.
func TestClientToolGuardWithFakeCLI(t *testing.T) {
	for _, streaming := range []bool{false, true} {
		for _, rejectRetry := range []bool{false, true} {
			t.Run(fmt.Sprintf("stream=%t/reject=%t", streaming, rejectRetry), func(t *testing.T) {
				dir := t.TempDir()
				cli := filepath.Join(dir, "agy")
				count := filepath.Join(dir, "calls")
				script := `#!/bin/sh
set -eu
printf 'call\n' >> "$FAKE_COUNT"
case " $* " in *' --sandbox '*) ;; *) exit 10;; esac
case " $* " in *' --dangerously-skip-permissions '*) exit 11;; esac
case " $* " in *' --output-format stream-json '*) ;; *) exit 12;; esac
case "$2" in
  *'[CORRECTIVE RETRY]'*)
    case "$2" in *'Only the external client executes declared tools'*) ;; *) exit 13;; esac
    if [ "$FAKE_REJECT_RETRY" = false ]; then
      printf '%s\n' '{"event":"step_update","step_update":{"step_type":"agent_response","text_delta":"{\"tool_calls\":[{\"name\":\"read_file\",\"arguments\":{}}]}"}}'
      exit 0
    fi
    ;;
esac
printf '%s\n' '{"event":"step_update","step_update":{"step_type":"agent_response","text_delta":"local workspace missing"}}'
printf '%s\n' '{"event":"step_update","step_update":{"step_type":"tool","state":"ACTIVE","tool_name":"run_cmd"}}'
printf '%s\n' '{"event":"step_update","step_update":{"step_type":"agent_response","text_delta":"must not leak"}}'
`
				if err := os.WriteFile(cli, []byte(script), 0700); err != nil {
					t.Fatal(err)
				}
				t.Setenv("ANTIGRAVITY_CLI_COMMAND", cli)
				t.Setenv("ANTIGRAVITY_WORKDIR", dir)
				t.Setenv("ANTIGRAVITY_HOME", dir)
				t.Setenv("ANTIGRAVITY_CONFIG_DIR", dir)
				// Even unsafe native-route settings must not apply to this route.
				t.Setenv("ANTIGRAVITY_SKIP_PERMISSIONS", "true")
				t.Setenv("ANTIGRAVITY_SANDBOX", "false")
				t.Setenv("FAKE_COUNT", count)
				t.Setenv("FAKE_REJECT_RETRY", fmt.Sprint(rejectRetry))
				a := NewGeminiAdapter(&gemini_impl.GeminiService{})
				req := model.OpenAIChatCompletionRequest{Messages: []model.OpenAIChatMessage{{Role: "user", Content: "read a file using the client"}}, Tools: []model.OpenAITool{{Type: "function", Function: model.OpenAIFunctionDefinition{Name: "read_file"}}}}
				var resp model.OpenAIChatCompletionResponse
				var err error
				if streaming {
					resp, err = a.StreamChatCompletion(context.Background(), req, func(delta string) error { t.Fatalf("unexpected delta: %s", delta); return nil })
				} else {
					resp, err = a.CreateChatCompletion(req)
				}
				calls, readErr := os.ReadFile(count)
				if readErr != nil || string(calls) != "call\ncall\n" {
					t.Fatalf("expected exactly two CLI calls: %q, %v", calls, readErr)
				}
				if rejectRetry {
					if apiErr, ok := err.(*APIError); !ok || apiErr.Code != "invalid_tool_call" {
						t.Fatalf("unexpected error: %v", err)
					}
					return
				}
				if err != nil || len(resp.Choices) != 1 || resp.Choices[0].FinishReason != "tool_calls" || resp.Choices[0].Message.Content != nil {
					t.Fatalf("unexpected response: %#v, %v", resp, err)
				}
			})
		}
	}
}

func TestEmptyClientToolOutput(t *testing.T) {
	for _, streaming := range []bool{false, true} {
		for _, tc := range []struct{ name, first, retry, choice, want, code string }{
			{"metadata only then text", "", "hello", "auto", "stop", ""},
			{"whitespace then tool", " ", `{"tool_calls":[{"name":"read_file","arguments":{}}]}`, "auto", "tool_calls", ""},
			{"empty twice", "", "", "auto", "error", "empty_response"},
			{"required then text", "", "hello", "required", "error", "invalid_tool_call"},
			{"required then tool", "", `{"tool_calls":[{"name":"read_file","arguments":{}}]}`, "required", "tool_calls", ""},
		} {
			t.Run(fmt.Sprintf("stream=%t/%s", streaming, tc.name), func(t *testing.T) {
				dir := t.TempDir()
				cli := filepath.Join(dir, "agy")
				count := filepath.Join(dir, "calls")
				first, _ := json.Marshal(map[string]interface{}{"event": "step_update", "step_update": map[string]interface{}{"step_type": "agent_response", "text_delta": tc.first}})
				retry, _ := json.Marshal(map[string]interface{}{"event": "step_update", "step_update": map[string]interface{}{"step_type": "agent_response", "text_delta": tc.retry}})
				script := `#!/bin/sh
set -eu
printf 'call\n' >> "$FAKE_COUNT"
case "$2" in
  *'[CORRECTIVE RETRY]'*) printf '%s\n' "$FAKE_RETRY" ;;
  *) if [ "$FAKE_FIRST_EMPTY" != true ]; then printf '%s\n' "$FAKE_FIRST"; fi ;;
esac
printf '%s\n' '{"event":"result","result":{"status":"SUCCESS"}}'
`
				if err := os.WriteFile(cli, []byte(script), 0700); err != nil {
					t.Fatal(err)
				}
				t.Setenv("ANTIGRAVITY_CLI_COMMAND", cli)
				t.Setenv("ANTIGRAVITY_HOME", dir)
				t.Setenv("ANTIGRAVITY_CONFIG_DIR", dir)
				t.Setenv("ANTIGRAVITY_WORKDIR", dir)
				t.Setenv("FAKE_COUNT", count)
				t.Setenv("FAKE_FIRST_EMPTY", fmt.Sprint(tc.first == ""))
				t.Setenv("FAKE_FIRST", string(first))
				t.Setenv("FAKE_RETRY", string(retry))
				a := NewGeminiAdapter(&gemini_impl.GeminiService{})
				req := model.OpenAIChatCompletionRequest{Messages: []model.OpenAIChatMessage{{Role: "user", Content: "test"}}, Tools: []model.OpenAITool{{Type: "function", Function: model.OpenAIFunctionDefinition{Name: "read_file"}}}, ToolChoice: tc.choice}
				var resp model.OpenAIChatCompletionResponse
				var err error
				if streaming {
					resp, err = a.StreamChatCompletion(context.Background(), req, func(delta string) error { t.Fatalf("unexpected raw delta: %q", delta); return nil })
				} else {
					resp, err = a.CreateChatCompletion(req)
				}
				calls, readErr := os.ReadFile(count)
				if readErr != nil || string(calls) != "call\ncall\n" {
					t.Fatalf("expected exactly two CLI calls, got %q; response=%+v err=%v", calls, resp, err)
				}
				if tc.want == "error" {
					if apiErr, ok := err.(*APIError); !ok || apiErr.HTTPStatus != 502 || apiErr.Code != tc.code {
						t.Fatalf("expected 502 %s, got %v", tc.code, err)
					}
					return
				}
				if err != nil || len(resp.Choices) != 1 || resp.Choices[0].FinishReason != tc.want || resp.Usage.CompletionTokens == 0 {
					t.Fatalf("unexpected response: %+v, %v", resp, err)
				}
				if tc.want == "stop" && resp.Choices[0].Message.Content != tc.retry {
					t.Fatalf("unexpected text: %+v", resp.Choices[0])
				}
				if tc.want == "tool_calls" && (resp.Choices[0].Message.Content != nil || len(resp.Choices[0].Message.ToolCalls) != 1) {
					t.Fatalf("invalid tool call: %+v", resp.Choices[0])
				}
			})
		}
	}
}

func TestHasToolCallEnvelope(t *testing.T) {
	if !hasToolCallEnvelope("```json\n{\"tool_calls\":[{\"name\":\"missing\"}]}\n```") {
		t.Fatal("expected fenced tool_calls envelope detection")
	}
	if hasToolCallEnvelope("ordinary prose") || hasToolCallEnvelope(`{"tool_calls":null}`) {
		t.Fatal("ordinary prose and empty envelope must not be detected")
	}
}

func TestParseToolCalls(t *testing.T) {
	raw := "```json\n{\"tool_calls\": [{\"id\": \"call_123\", \"type\": \"function\", \"function\": {\"name\": \"read_file\", \"arguments\": \"{\\\"path\\\": \\\"README.md\\\"}\"}}]}\n```"
	calls, ok := parseToolCalls(raw)
	if !ok {
		t.Fatalf("expected parseToolCalls to succeed")
	}
	if len(calls) != 1 {
		t.Fatalf("expected 1 call, got %d", len(calls))
	}
	if calls[0].Function.Name != "read_file" {
		t.Fatalf("expected read_file, got %s", calls[0].Function.Name)
	}
	if calls[0].ID != "call_123" {
		t.Fatalf("expected call_123, got %s", calls[0].ID)
	}
}

func TestBuildPromptFromRequestWithTools(t *testing.T) {
	req := model.OpenAIChatCompletionRequest{
		Tools: []model.OpenAITool{
			{
				Type: "function",
				Function: model.OpenAIFunctionDefinition{
					Name:        "read_file",
					Description: "Read a file",
				},
			},
		},
		Messages: []model.OpenAIChatMessage{
			{
				Role:    "user",
				Content: "Please read README.md",
			},
			{
				Role: "assistant",
				ToolCalls: []model.OpenAIToolCall{
					{
						ID:   "call_1",
						Type: "function",
						Function: model.OpenAIFunctionCall{
							Name:      "read_file",
							Arguments: "{\"path\":\"README.md\"}",
						},
					},
				},
			},
			{
				Role:       "tool",
				ToolCallID: "call_1",
				Content:    "# Title",
			},
		},
	}

	prompt := buildPromptFromRequest(req)
	if !strings.Contains(prompt, `"name":"read_file"`) {
		t.Fatalf("tool schema missing from prompt: %q", prompt)
	}
	if !strings.Contains(prompt, "[tool result for call_1] # Title") {
		t.Fatalf("tool result missing from prompt: %q", prompt)
	}
}

func TestParseToolCallsIgnoresPlaceholdersAndEmpty(t *testing.T) {
	raw := "```json\n{\"tool_calls\": [{\"id\": \"call_1\", \"type\": \"function\", \"function\": {\"name\": \"<tool_name>\", \"arguments\": \"{}\"}}]}\n```"
	calls, ok := parseToolCalls(raw)
	if ok || len(calls) != 0 {
		t.Fatalf("expected placeholder <tool_name> to be ignored, got ok=%v, calls=%v", ok, calls)
	}

	rawEmpty := "```json\n{\"tool_calls\": [{\"id\": \"call_2\", \"type\": \"function\", \"function\": {\"name\": \"   \", \"arguments\": \"{}\"}}]}\n```"
	callsEmpty, okEmpty := parseToolCalls(rawEmpty)
	if okEmpty || len(callsEmpty) != 0 {
		t.Fatalf("expected empty name to be ignored, got ok=%v, calls=%v", okEmpty, callsEmpty)
	}
}

func TestParseToolChoice(t *testing.T) {
	if cfg := parseToolChoice(nil); cfg.mode != "auto" {
		t.Fatalf("expected auto, got %s", cfg.mode)
	}
	if cfg := parseToolChoice("none"); cfg.mode != "none" {
		t.Fatalf("expected none, got %s", cfg.mode)
	}
	if cfg := parseToolChoice("required"); cfg.mode != "required" {
		t.Fatalf("expected required, got %s", cfg.mode)
	}
	namedMap := map[string]interface{}{
		"type":     "function",
		"function": map[string]interface{}{"name": "read_file"},
	}
	if cfg := parseToolChoice(namedMap); cfg.mode != "named" || cfg.funcName != "read_file" {
		t.Fatalf("expected named read_file, got %s %s", cfg.mode, cfg.funcName)
	}
}

func TestValidateToolCalls(t *testing.T) {
	tools := []model.OpenAITool{
		{
			Type: "function",
			Function: model.OpenAIFunctionDefinition{
				Name: "read_file",
				Parameters: map[string]interface{}{
					"type":     "object",
					"required": []interface{}{"filePath"},
				},
			},
		},
	}

	validCalls := []model.OpenAIToolCall{
		{
			Function: model.OpenAIFunctionCall{
				Name:      "read_file",
				Arguments: `{"filePath":"README.md"}`,
			},
		},
	}

	if err := validateToolCalls(validCalls, tools, toolChoiceConfig{mode: "auto"}); err != nil {
		t.Fatalf("expected valid, got %v", err)
	}

	// Missing required param
	invalidCalls := []model.OpenAIToolCall{
		{
			Function: model.OpenAIFunctionCall{
				Name:      "read_file",
				Arguments: `{"other":"README.md"}`,
			},
		},
	}
	if err := validateToolCalls(invalidCalls, tools, toolChoiceConfig{mode: "auto"}); err == nil {
		t.Fatalf("expected error for missing required param")
	}

	// Unknown tool
	unknownCalls := []model.OpenAIToolCall{
		{
			Function: model.OpenAIFunctionCall{
				Name:      "write_file",
				Arguments: `{}`,
			},
		},
	}
	if err := validateToolCalls(unknownCalls, tools, toolChoiceConfig{mode: "auto"}); err == nil {
		t.Fatalf("expected error for unknown tool")
	}
}

func TestEmptyPlainStreamRetry(t *testing.T) {
	for _, choice := range []string{"no-tools", "none"} {
		for _, retry := range []string{"OK", " \n"} {
			t.Run(choice+fmt.Sprint(len(strings.TrimSpace(retry))), func(t *testing.T) {
				svc := &toolRetryService{answers: []string{" \n", retry}}
				req := model.OpenAIChatCompletionRequest{Messages: []model.OpenAIChatMessage{{Role: "user", Content: "test"}}}
				if choice == "none" {
					req.Tools = []model.OpenAITool{{Type: "function", Function: model.OpenAIFunctionDefinition{Name: "read_file"}}}
					req.ToolChoice = "none"
				}
				var content strings.Builder
				resp, err := NewGeminiAdapter(svc).StreamChatCompletion(context.Background(), req, func(s string) error { content.WriteString(s); return nil })
				if svc.calls != 2 {
					t.Fatalf("calls=%d", svc.calls)
				}
				if strings.TrimSpace(retry) == "" {
					if e, ok := err.(*APIError); !ok || e.Code != "empty_response" || content.Len() != 0 {
						t.Fatalf("err=%v content=%q", err, content.String())
					}
					return
				}
				if err != nil || resp.Choices[0].Message.Content != "OK" || resp.Usage.CompletionTokens == 0 {
					t.Fatalf("resp=%+v err=%v", resp, err)
				}
				if choice == "no-tools" && content.String() != "OK" {
					t.Fatalf("content=%q", content.String())
				}
			})
		}
	}
}
