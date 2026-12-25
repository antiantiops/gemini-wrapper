package openai

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"gemini-wrapper/model"
	"gemini-wrapper/service/gemini"
	"gemini-wrapper/service/gemini/gemini_impl"
)

type AntigravityAdapter struct {
	geminiService gemini.GeminiService
	reuse         reuseStore
}

func NewAntigravityAdapter(geminiService gemini.GeminiService) *AntigravityAdapter {
	return &AntigravityAdapter{geminiService: geminiService}
}

// NewGeminiAdapter is kept for backward compatibility.
func NewGeminiAdapter(geminiService gemini.GeminiService) *AntigravityAdapter {
	return NewAntigravityAdapter(geminiService)
}

func (a *AntigravityAdapter) ListModels(ctx context.Context) model.OpenAIModelListResponse {
	now := time.Now().Unix()
	data := []model.OpenAIModel{
		{ID: "antigravity-default", Object: "model", Created: now, OwnedBy: "antigravity"},
	}
	for _, id := range gemini_impl.ListModels(ctx) {
		data = append(data, model.OpenAIModel{
			ID:      id,
			Object:  "model",
			Created: now,
			OwnedBy: "antigravity",
		})
	}
	return model.OpenAIModelListResponse{
		Object: "list",
		Data:   data,
	}
}

func (a *AntigravityAdapter) CreateChatCompletion(req model.OpenAIChatCompletionRequest) (model.OpenAIChatCompletionResponse, error) {
	return a.CreateChatCompletionContext(context.Background(), req)
}
func (a *AntigravityAdapter) CreateChatCompletionContext(ctx context.Context, req model.OpenAIChatCompletionRequest) (model.OpenAIChatCompletionResponse, error) {
	if a.geminiService == nil {
		return model.OpenAIChatCompletionResponse{}, &APIError{HTTPStatus: 500, Type: "server_error", Code: "backend_unavailable", Message: "Antigravity backend is not initialized"}
	}
	if len(req.Messages) == 0 {
		return model.OpenAIChatCompletionResponse{}, &APIError{HTTPStatus: 400, Type: "invalid_request_error", Code: "messages_required", Message: "messages is required"}
	}
	if req.Stream {
		return model.OpenAIChatCompletionResponse{}, &APIError{HTTPStatus: 400, Type: "invalid_request_error", Code: "use_stream_method", Message: "use StreamChatCompletion for stream=true"}
	}
	if req.N < 0 {
		return model.OpenAIChatCompletionResponse{}, &APIError{HTTPStatus: 400, Type: "invalid_request_error", Code: "n_not_supported", Message: "n<0 is not supported"}
	}
	if req.N > 1 {
		return model.OpenAIChatCompletionResponse{}, &APIError{HTTPStatus: 400, Type: "invalid_request_error", Code: "n_not_supported", Message: "n>1 is not supported"}
	}

	modelName := req.Model
	if modelName == "" {
		modelName = "antigravity-default"
	}

	prompt := buildPromptFromRequest(req)
	tc := parseToolChoice(req.ToolChoice)
	var answer string
	var status *model.GeminiStatus
	var err error
	var toolCalls []model.OpenAIToolCall
	var ok bool
	if len(req.Tools) > 0 {
		answer, status, toolCalls, err = a.clientToolResponse(ctx, prompt, modelName, tc, req)
		ok = len(toolCalls) > 0
	} else {
		if backend, ok := a.geminiService.(*gemini_impl.GeminiService); ok && len(req.PreparedPaths) > 0 {
			answer, status, err = backend.AskWithFiles(ctx, prompt, modelName, req.PreparedPaths)
		} else {
			answer, status, err = a.geminiService.Ask(prompt, modelName)
		}
		if len(req.Tools) == 0 {
			toolCalls, ok = parseToolCalls(answer)
		}
	}
	if err != nil {
		return model.OpenAIChatCompletionResponse{}, chatBackendError(err, status)
	}
	resolvedModel := modelName
	if status != nil && strings.TrimSpace(status.Model) != "" {
		resolvedModel = status.Model
	}
	now := time.Now().Unix()
	promptTokens := estimateTokens(prompt)

	completionTokens := estimateTokens(answer)

	message := model.OpenAIChatMessage{
		Role:    "assistant",
		Content: answer,
	}
	finishReason := "stop"
	if ok && len(toolCalls) > 0 {
		if valErr := validateToolCalls(toolCalls, req.Tools, tc); valErr == nil {
			message.Content = nil
			message.ToolCalls = toolCalls
			finishReason = "tool_calls"
		}
	}

	return model.OpenAIChatCompletionResponse{
		ID:      fmt.Sprintf("chatcmpl-%d", now),
		Object:  "chat.completion",
		Created: now,
		Model:   resolvedModel,
		Choices: []model.OpenAIChatCompletionChoice{
			{
				Index:        0,
				Message:      message,
				FinishReason: finishReason,
			},
		},
		Usage: model.OpenAIUsage{
			PromptTokens:     promptTokens,
			CompletionTokens: completionTokens,
			TotalTokens:      promptTokens + completionTokens,
		},
	}, nil
}

func (a *AntigravityAdapter) CreateCompletion(req model.OpenAICompletionRequest) (model.OpenAICompletionResponse, error) {
	if a.geminiService == nil {
		return model.OpenAICompletionResponse{}, &APIError{HTTPStatus: 500, Type: "server_error", Code: "backend_unavailable", Message: "Antigravity backend is not initialized"}
	}
	if req.Stream {
		return model.OpenAICompletionResponse{}, &APIError{HTTPStatus: 400, Type: "invalid_request_error", Code: "stream_not_supported", Message: "stream=true is not supported"}
	}
	if req.N < 0 {
		return model.OpenAICompletionResponse{}, &APIError{HTTPStatus: 400, Type: "invalid_request_error", Code: "n_not_supported", Message: "n<0 is not supported"}
	}
	if req.N > 1 {
		return model.OpenAICompletionResponse{}, &APIError{HTTPStatus: 400, Type: "invalid_request_error", Code: "n_not_supported", Message: "n>1 is not supported"}
	}

	prompt, err := normalizePrompt(req.Prompt)
	if err != nil {
		return model.OpenAICompletionResponse{}, &APIError{HTTPStatus: 400, Type: "invalid_request_error", Code: "prompt_invalid", Message: err.Error()}
	}

	modelName := req.Model
	if modelName == "" {
		modelName = "antigravity-default"
	}

	answer, status, askErr := a.geminiService.Ask(prompt, modelName)
	if askErr != nil {
		return model.OpenAICompletionResponse{}, convertAntigravityError(askErr, status)
	}
	resolvedModel := modelName
	if status != nil && strings.TrimSpace(status.Model) != "" {
		resolvedModel = status.Model
	}

	now := time.Now().Unix()
	promptTokens := estimateTokens(prompt)
	completionTokens := estimateTokens(answer)

	return model.OpenAICompletionResponse{
		ID:      fmt.Sprintf("cmpl-%d", now),
		Object:  "text_completion",
		Created: now,
		Model:   resolvedModel,
		Choices: []model.OpenAICompletionChoice{
			{
				Text:         answer,
				Index:        0,
				Logprobs:     nil,
				FinishReason: "stop",
			},
		},
		Usage: model.OpenAIUsage{
			PromptTokens:     promptTokens,
			CompletionTokens: completionTokens,
			TotalTokens:      promptTokens + completionTokens,
		},
	}, nil
}

func (a *AntigravityAdapter) CreateResponse(req model.OpenAIResponseRequest) (model.OpenAIResponse, error) {
	if a.geminiService == nil {
		return model.OpenAIResponse{}, &APIError{HTTPStatus: 500, Type: "server_error", Code: "backend_unavailable", Message: "Antigravity backend is not initialized"}
	}

	prompt, err := normalizeResponseInput(req.Input)
	if err != nil {
		return model.OpenAIResponse{}, &APIError{HTTPStatus: 400, Type: "invalid_request_error", Code: "input_invalid", Message: err.Error()}
	}
	if strings.TrimSpace(req.Instructions) != "" {
		prompt = strings.TrimSpace(req.Instructions) + "\n\n" + prompt
	}

	modelName := req.Model
	if modelName == "" {
		modelName = "antigravity-default"
	}

	answer, status, askErr := a.geminiService.Ask(prompt, modelName)
	if askErr != nil {
		return model.OpenAIResponse{}, convertAntigravityError(askErr, status)
	}
	resolvedModel := modelName
	if status != nil && strings.TrimSpace(status.Model) != "" {
		resolvedModel = status.Model
	}

	now := time.Now().Unix()
	responseID := fmt.Sprintf("resp-%d", time.Now().UnixNano())
	promptTokens := estimateTokens(prompt)
	completionTokens := estimateTokens(answer)

	return model.OpenAIResponse{
		ID:        responseID,
		Object:    "response",
		CreatedAt: now,
		Status:    "completed",
		Model:     resolvedModel,
		Output: []model.OpenAIResponseOutput{
			{
				Type: "message",
				Role: "assistant",
				Content: []model.OpenAIResponseContent{
					{Type: "output_text", Text: answer},
				},
			},
		},
		OutputText: answer,
		Usage: model.OpenAIUsage{
			PromptTokens:     promptTokens,
			CompletionTokens: completionTokens,
			TotalTokens:      promptTokens + completionTokens,
		},
	}, nil
}

// StreamChatCompletion streams chat completion deltas from agy stream-json.
func (a *AntigravityAdapter) StreamChatCompletion(ctx context.Context, req model.OpenAIChatCompletionRequest, emit func(string) error) (model.OpenAIChatCompletionResponse, error) {
	if a.geminiService == nil {
		return model.OpenAIChatCompletionResponse{}, &APIError{HTTPStatus: 500, Type: "server_error", Code: "backend_unavailable", Message: "Antigravity backend is not initialized"}
	}
	if req.N < 0 {
		return model.OpenAIChatCompletionResponse{}, &APIError{HTTPStatus: 400, Type: "invalid_request_error", Code: "n_not_supported", Message: "n<0 is not supported"}
	}
	if req.N > 1 {
		return model.OpenAIChatCompletionResponse{}, &APIError{HTTPStatus: 400, Type: "invalid_request_error", Code: "n_not_supported", Message: "n>1 is not supported"}
	}
	streaming, ok := a.geminiService.(interface {
		Stream(context.Context, string, string, func(gemini_impl.StreamEvent) error) (*model.GeminiStatus, error)
	})
	if !ok {
		return model.OpenAIChatCompletionResponse{}, &APIError{HTTPStatus: 501, Type: "server_error", Code: "stream_not_supported", Message: "Antigravity backend does not support incremental streaming"}
	}
	if len(req.Messages) == 0 {
		return model.OpenAIChatCompletionResponse{}, &APIError{HTTPStatus: 400, Type: "invalid_request_error", Code: "messages_required", Message: "messages is required"}
	}
	modelName := req.Model
	if modelName == "" {
		modelName = "antigravity-default"
	}
	prompt := buildPromptFromRequest(req)
	tc := parseToolChoice(req.ToolChoice)
	var ansStr string
	var status *model.GeminiStatus
	var err error
	var toolCalls []model.OpenAIToolCall
	if len(req.Tools) > 0 {
		ansStr, status, toolCalls, err = a.clientToolResponse(ctx, prompt, modelName, tc, req)
		ok = len(toolCalls) > 0
	} else {
		// Retry only before meaningful content reaches the consumer. Keep
		// leading whitespace buffered so an empty attempt never commits SSE.
		for attempt := 0; attempt < 2; attempt++ {
			var answer strings.Builder
			emitted := false
			question := prompt
			if attempt > 0 {
				question += "\n\n[CORRECTIVE RETRY]: Previous response was empty. Return a nonempty answer."
			}
			onEvent := func(event gemini_impl.StreamEvent) error {
				if event.Delta == "" {
					return nil
				}
				answer.WriteString(event.Delta)
				if len(req.Tools) == 0 {
					if emitted {
						return emit(event.Delta)
					}
					if strings.TrimSpace(answer.String()) != "" {
						emitted = true
						return emit(answer.String())
					}
				}
				return nil
			}
			if backend, ok := streaming.(*gemini_impl.GeminiService); ok && len(req.PreparedPaths) > 0 {
				status, err = backend.StreamWithFiles(ctx, question, modelName, onEvent, req.PreparedPaths)
			} else {
				status, err = streaming.Stream(ctx, question, modelName, onEvent)
			}
			ansStr = answer.String()
			if err != nil || strings.TrimSpace(ansStr) != "" {
				break
			}
			if attempt == 1 {
				err = &APIError{HTTPStatus: 502, Type: "server_error", Code: "empty_response", Message: "AGY returned empty output after one retry"}
			}
		}

		ok = false
		if len(req.Tools) == 0 {
			toolCalls, ok = parseToolCalls(ansStr)
		}
	}
	if err != nil {
		return model.OpenAIChatCompletionResponse{}, chatBackendError(err, status)
	}
	resolvedModel := modelName
	if status != nil && strings.TrimSpace(status.Model) != "" {
		resolvedModel = status.Model
	}
	now := time.Now().Unix()
	promptTokens := estimateTokens(prompt)

	completionTokens := estimateTokens(ansStr)

	message := model.OpenAIChatMessage{Role: "assistant", Content: ansStr}
	finishReason := "stop"
	if ok && len(toolCalls) > 0 {
		if valErr := validateToolCalls(toolCalls, req.Tools, tc); valErr == nil {
			message.Content = nil
			message.ToolCalls = toolCalls
			finishReason = "tool_calls"
		}
	}
	return model.OpenAIChatCompletionResponse{
		ID:      fmt.Sprintf("chatcmpl-%d", now),
		Object:  "chat.completion",
		Created: now,
		Model:   resolvedModel,
		Choices: []model.OpenAIChatCompletionChoice{
			{
				Index:        0,
				Message:      message,
				FinishReason: finishReason,
			},
		},
		Usage: model.OpenAIUsage{
			PromptTokens:     promptTokens,
			CompletionTokens: completionTokens,
			TotalTokens:      promptTokens + completionTokens,
		},
	}, nil
}

// StreamResponse forwards real incremental text from agy 1.1.8 stream-json.
// It requires the configured backend to implement Stream; older custom backends
// that lack Stream will return a "stream_not_supported" error.
func (a *AntigravityAdapter) StreamResponse(ctx context.Context, req model.OpenAIResponseRequest, emit func(string) error) (model.OpenAIResponse, error) {
	if a.geminiService == nil {
		return model.OpenAIResponse{}, &APIError{HTTPStatus: 500, Type: "server_error", Code: "backend_unavailable", Message: "Antigravity backend is not initialized"}
	}
	streaming, ok := a.geminiService.(interface {
		Stream(context.Context, string, string, func(gemini_impl.StreamEvent) error) (*model.GeminiStatus, error)
	})
	if !ok {
		return model.OpenAIResponse{}, &APIError{HTTPStatus: 501, Type: "server_error", Code: "stream_not_supported", Message: "Antigravity backend does not support incremental streaming"}
	}
	prompt, err := normalizeResponseInput(req.Input)
	if err != nil {
		return model.OpenAIResponse{}, &APIError{HTTPStatus: 400, Type: "invalid_request_error", Code: "input_invalid", Message: err.Error()}
	}
	if strings.TrimSpace(req.Instructions) != "" {
		prompt = strings.TrimSpace(req.Instructions) + "\n\n" + prompt
	}
	modelName := req.Model
	if modelName == "" {
		modelName = "antigravity-default"
	}
	var answer strings.Builder
	_, err = streaming.Stream(ctx, prompt, modelName, func(event gemini_impl.StreamEvent) error {
		if event.Delta == "" {
			return nil
		}
		answer.WriteString(event.Delta)
		return emit(event.Delta)
	})
	if err != nil {
		return model.OpenAIResponse{}, convertAntigravityError(err, nil)
	}
	now := time.Now().Unix()
	return model.OpenAIResponse{ID: fmt.Sprintf("resp-%d", time.Now().UnixNano()), Object: "response", CreatedAt: now, Status: "completed", Model: modelName, Output: []model.OpenAIResponseOutput{{Type: "message", Role: "assistant", Content: []model.OpenAIResponseContent{{Type: "output_text", Text: answer.String()}}}}, OutputText: answer.String(), Usage: model.OpenAIUsage{PromptTokens: estimateTokens(prompt), CompletionTokens: estimateTokens(answer.String()), TotalTokens: estimateTokens(prompt) + estimateTokens(answer.String())}}, nil
}

type toolChoiceConfig struct {
	mode     string // "none", "auto", "required", "named"
	funcName string
}

func parseToolChoice(tc interface{}) toolChoiceConfig {
	if tc == nil {
		return toolChoiceConfig{mode: "auto"}
	}
	switch v := tc.(type) {
	case string:
		s := strings.ToLower(strings.TrimSpace(v))
		switch s {
		case "none":
			return toolChoiceConfig{mode: "none"}
		case "required":
			return toolChoiceConfig{mode: "required"}
		default:
			return toolChoiceConfig{mode: "auto"}
		}
	case map[string]interface{}:
		if typ, ok := v["type"].(string); ok && strings.EqualFold(typ, "function") {
			if fn, ok := v["function"].(map[string]interface{}); ok {
				if name, ok := fn["name"].(string); ok && strings.TrimSpace(name) != "" {
					return toolChoiceConfig{mode: "named", funcName: strings.TrimSpace(name)}
				}
			}
		}
	}
	return toolChoiceConfig{mode: "auto"}
}

func validateToolCalls(calls []model.OpenAIToolCall, tools []model.OpenAITool, tc toolChoiceConfig) error {
	if tc.mode == "none" {
		if len(calls) > 0 {
			return fmt.Errorf("tool_choice is none but tool calls were returned")
		}
		return nil
	}
	if len(calls) == 0 {
		if tc.mode == "required" || tc.mode == "named" {
			return fmt.Errorf("tool call is required by tool_choice")
		}
		return nil
	}

	toolMap := make(map[string]model.OpenAITool, len(tools))
	for _, t := range tools {
		toolMap[t.Function.Name] = t
	}

	ids := map[string]bool{}
	for _, call := range calls {
		if call.Type != "" && call.Type != "function" || call.ID != "" && ids[call.ID] {
			return errors.New("invalid tool type or duplicate ID")
		}
		ids[call.ID] = true
		if call.Function.Name == "" {
			return fmt.Errorf("tool call missing function name")
		}
		tDef, exists := toolMap[call.Function.Name]
		if !exists {
			return fmt.Errorf("undeclared tool")
		}
		if tc.mode == "named" && call.Function.Name != tc.funcName {
			return fmt.Errorf("wrong named tool")
		}

		var argsObj map[string]interface{}
		argsBytes := []byte(call.Function.Arguments)
		if json.Unmarshal(argsBytes, &argsObj) != nil || argsObj == nil {
			return errors.New("arguments must be a JSON object")
		}
		if err := validateArgumentSchema(argsObj, tDef.Function.Parameters); err != nil {
			return err
		}
	}
	return nil
}

func buildPromptFromRequest(req model.OpenAIChatCompletionRequest) string {
	parts := make([]string, 0, len(req.Messages)+1)
	tc := parseToolChoice(req.ToolChoice)
	if len(req.Tools) > 0 && tc.mode != "none" {
		toolsBytes, _ := json.Marshal(req.Tools)
		extraRule := "4. If no tool is needed, respond normally with plain text."
		if tc.mode == "required" {
			extraRule = "4. MANDATORY: You MUST call at least one available tool. Do not respond with plain text."
		} else if tc.mode == "named" {
			extraRule = fmt.Sprintf("4. MANDATORY: You MUST call the specific tool %q. Do not call other tools or respond with plain text.", tc.funcName)
		}

		sys := "SYSTEM INSTRUCTION FOR TOOL CALLING:\n" +
			"You are a model serving an external API client, not a local coding agent. Only the client executes these tools:\n" +
			string(toolsBytes) + "\n\n" +
			"CRITICAL RULES:\n" +
			"1. Never use AGY built-in tools, run commands, inspect your local workspace, or delegate. Return client tool calls and wait for the client result.\n" +
			"2. If you need to use a tool, respond ONLY with a JSON code block in this format. Use a JSON object for arguments, never a JSON-encoded string.\n" +
			"```json\n" +
			"{\n" +
			"  \"tool_calls\": [\n" +
			"    {\n" +
			"      \"id\": \"call_1\",\n" +
			"      \"type\": \"function\",\n" +
			"      \"function\": {\n" +
			"        \"name\": \"<tool_name>\",\n" +
			"        \"arguments\": {\"param\": \"value\"}\n" +
			"      }\n" +
			"    }\n" +
			"  ]\n" +
			"}\n" +
			"```\n" +
			"3. Do NOT output conversational text or explanations around the JSON block when calling tools.\n" +
			extraRule
		parts = append(parts, sys)
	}
	for _, m := range req.Messages {
		role := strings.TrimSpace(m.Role)
		if role == "" {
			role = "user"
		}
		content := flattenMessageContent(m.Content)
		if len(m.ToolCalls) > 0 {
			callsBytes, _ := json.Marshal(m.ToolCalls)
			toolCallsText := fmt.Sprintf("[assistant tool calls] %s", string(callsBytes))
			if content != "" {
				content = content + "\n" + toolCallsText
			} else {
				content = toolCallsText
			}
		}
		if m.ToolCallID != "" {
			content = fmt.Sprintf("[tool result for %s] %s", m.ToolCallID, content)
		}
		parts = append(parts, fmt.Sprintf("%s: %s", role, content))
	}
	return strings.Join(parts, "\n\n")
}

func buildPromptFromMessages(messages []model.OpenAIChatMessage) string {
	return buildPromptFromRequest(model.OpenAIChatCompletionRequest{Messages: messages})
}

var toolCallRegex = regexp.MustCompile("(?s)^```(?:json)?\\s*(.*?)\\s*```$")

var errNativeTool = errors.New("AGY attempted to use a native tool instead of returning a client tool call")

// Both chat paths buffer output and reject native tool events before exposing it.
func (a *AntigravityAdapter) clientToolResponse(ctx context.Context, prompt, modelName string, tc toolChoiceConfig, req model.OpenAIChatCompletionRequest) (string, *model.GeminiStatus, []model.OpenAIToolCall, error) {
	ctx, finishTiming := gemini_impl.WithClientTiming(ctx)
	defer finishTiming()
	tools, paths := req.Tools, req.PreparedPaths
	var session gemini_impl.ToolSession
	defer session.Close()
	plan := a.planReuse(ctx, req, len(prompt))
	session.KeepWarm = plan.enabled
	defer plan.warm.Discard()
	tokenBySpelling := plan.masks
	mask := func(question string) string {
		return regexp.MustCompile(`(?i)open[ _-]*claw|harness|gemini[ _-]*wrapper`).ReplaceAllStringFunc(question, func(spelling string) string {
			if token, ok := tokenBySpelling[spelling]; ok {
				return token
			}
			token := "[MASK_" + rand.Text() + "_MASK]"
			tokenBySpelling[spelling] = token
			return token
		})
	}
	unmask := func(answer string) string {
		for spelling, token := range tokenBySpelling {
			answer = strings.ReplaceAll(answer, token, spelling)
		}
		return answer
	}
	if tc.mode == "none" {
		prompt = "Answer only in plain text. Do not use tools or perform actions.\n" + prompt
	}
	question := mask(prompt)
	budget := 55 * time.Second
	if len(paths) > 0 {
		budget = gemini_impl.MediaToolBudget(len(question))
	} else if _, ok := a.geminiService.(*gemini_impl.GeminiService); ok {
		if route, selected, skip := gemini_impl.ClientToolPolicy(len(question)); selected != 0 {
			session.PinClientToolPolicy(route, skip)
			budget = selected
		}
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	ask := func(question string) (string, *model.GeminiStatus, error) {
		slog.Info("request_prompt", "bytes", len(question), "tools", len(tools), "masked", strings.Count(question, "[MASK_"))
		if backend, ok := a.geminiService.(*gemini_impl.GeminiService); ok {
			if plan.id != "" && session.Attempts() == 0 {
				return plan.resume(ctx, backend, &session, mask(plan.delta), modelName, paths)
			}
			if len(paths) > 0 {
				var answer strings.Builder
				err := backend.MediaTurn(ctx, &session, question, modelName, paths, func(event gemini_impl.StreamEvent) error {
					answer.WriteString(event.Delta)
					return nil
				})
				return answer.String(), nil, err
			}
			return backend.ClientTurn(ctx, &session, question, modelName)
		}
		var stream func(context.Context, string, string, func(gemini_impl.StreamEvent) error) (*model.GeminiStatus, error)
		if backend, ok := a.geminiService.(interface {
			StreamClientTools(context.Context, string, string, func(gemini_impl.StreamEvent) error) (*model.GeminiStatus, error)
		}); ok {
			stream = backend.StreamClientTools
		} else if backend, ok := a.geminiService.(interface {
			Stream(context.Context, string, string, func(gemini_impl.StreamEvent) error) (*model.GeminiStatus, error)
		}); ok {
			stream = backend.Stream
		} else {
			return a.geminiService.Ask(question, modelName)
		}
		var answer strings.Builder
		status, err := stream(ctx, question, modelName, func(event gemini_impl.StreamEvent) error {
			if step, ok := event.RawEvent["step_update"].(map[string]interface{}); ok && step["step_type"] == "tool" {
				return errNativeTool
			}
			answer.WriteString(event.Delta)
			return nil
		})
		return answer.String(), status, err
	}
	fallback := func() {
		session.Close()
		session = gemini_impl.ToolSession{RecoveryOnly: true}
		route, _, skip := gemini_impl.ClientToolPolicy(len(question))
		session.PinClientToolPolicy(route, skip)
		plan.id = ""
		slog.Info("reuse_fallback")
	}
	strictRetry := false
	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return "", nil, nil, err
		}
		if attempt == 1 {
			gemini_impl.ClientRecovery(ctx)
		}
		answer, status, err := ask(question)
		gemini_impl.EndClientStage(ctx)
		answer = unmask(answer)
		if ctx.Err() != nil {
			return "", nil, nil, ctx.Err()
		}
		if attempt == 0 && plan.id != "" && err != nil {
			var quota *gemini_impl.QuotaError
			if errors.As(err, &quota) || errors.Is(err, gemini_impl.ErrPromptFileViolation) {
				return "", status, nil, err
			}
			fallback()
			continue
		}
		if errors.Is(err, gemini_impl.ErrTransportRetry) && attempt == 0 {
			continue
		}
		if err != nil && !errors.Is(err, errNativeTool) && !errors.Is(err, gemini_impl.ErrPromptFileViolation) {
			return "", status, nil, err
		}
		if err == nil && strings.TrimSpace(answer) == "" {
			if plan.id != "" {
				fallback()
				continue
			}
			if attempt == 1 || session.Attempts() >= 2 {
				return "", status, nil, &APIError{HTTPStatus: 502, Type: "server_error", Code: "empty_response", Message: "AGY returned empty output after one retry"}
			}
			question = mask(prompt + "\n\n[CORRECTIVE RETRY]: Your previous response was empty. Return a nonempty response following the original tool choice. Do not use AGY built-in tools or execute commands locally. If a client tool is needed, return only its declared tool_calls JSON envelope; otherwise answer normally if allowed by tool_choice.")
			continue
		}
		calls, ok := parseToolCalls(answer)
		if err == nil {
			err = validateToolResponse(answer, calls, tools, tc)
			if strings.Contains(answer, "[MASK_") || strings.Contains(answer, "_MASK]") {
				err = errors.New("unresolved placeholder")
			}
			for _, call := range calls {
				var compact any
				if json.Unmarshal([]byte(call.Function.Arguments), &compact) == nil {
					b, _ := json.Marshal(compact)
					if strings.Contains(string(b), "[MASK_") || strings.Contains(string(b), "_MASK]") {
						err = errors.New("unresolved placeholder")
					}
				}
			}
			if err == nil && strictRetry && (!hasToolCallEnvelope(answer) || !ok) {
				err = errors.New("corrective retry did not return usable tool_calls")
			}
		}
		if err == nil {
			session.Validated()
			if plan.enabled && len(calls) > 0 && attempt == 0 {
				a.remember(plan, req, session.ContinuationID(paths), calls, &session)
			}
			return answer, status, calls, nil
		}
		if attempt == 1 || session.Attempts() >= 2 {
			return "", status, nil, invalidToolCallError(err)
		}
		if plan.id != "" {
			fallback()
			continue
		}
		strictRetry = tc.mode != "none"
		question = mask(correctiveToolRetryPrompt(prompt, err))
		if !strictRetry {
			question = mask(prompt + "\n\n[CORRECTIVE RETRY]: Only plain text, no tools.")
		}
	}
	panic("unreachable")
}

func chatBackendError(err error, status *model.GeminiStatus) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return &APIError{HTTPStatus: 504, Type: "server_error", Code: "deadline_exceeded", Message: "Request budget exhausted"}
	}
	if errors.Is(err, gemini_impl.ErrTransportUnavailable) {
		return &APIError{HTTPStatus: 503, Type: "server_error", Code: "transport_unavailable", Message: "No healthy transport within budget"}
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr
	}
	return convertAntigravityError(err, status)
}

func correctiveToolRetryPrompt(prompt string, validationErr error) string {
	return prompt + fmt.Sprintf("\n\n[CORRECTIVE RETRY]: Your previous output was rejected by the client. Fix this exact validation error: %v. You are the model, not the agent executing the task. Only the external client executes declared tools. Never inspect your local workspace, run commands, delegate, or use AGY built-in tools. Use only declared tool names and provide required arguments; do not force an unrelated tool or fabricate arguments. Use a JSON object for arguments, never a JSON-encoded string. Output only a JSON envelope with tool_calls, with no prose. Wait for the client tool result.", validationErr)
}

// Detect an explicit tool_calls array key even amid prose or an incomplete
// fence; never extract calls from mixed text. A bare mention is not enough.
var embeddedToolEnvelope = regexp.MustCompile(`[,{]\s*"tool_calls"\s*:`)

func hasToolCallEnvelope(rawText string) bool {
	target := strings.TrimSpace(rawText)
	if matches := toolCallRegex.FindStringSubmatch(target); len(matches) == 2 {
		target = strings.TrimSpace(matches[1])
	}
	var envelope struct {
		ToolCalls json.RawMessage `json:"tool_calls"`
	}
	return json.Unmarshal([]byte(target), &envelope) == nil && len(envelope.ToolCalls) > 0 && string(envelope.ToolCalls) != "null"
}

func validateToolResponse(raw string, calls []model.OpenAIToolCall, tools []model.OpenAITool, tc toolChoiceConfig) error {
	if len(calls) == 0 && (hasToolCallEnvelope(raw) || embeddedToolEnvelope.MatchString(raw)) {
		return fmt.Errorf("tool_calls envelope is malformed, contains surrounding prose, or has no usable calls")
	}
	return validateToolCalls(calls, tools, tc)
}

func invalidToolCallError(err error) *APIError {
	return &APIError{HTTPStatus: 502, Type: "server_error", Code: "invalid_tool_call", Message: fmt.Sprintf("Gemini returned invalid tool call: %v", err)}
}

func parseToolCalls(rawText string) ([]model.OpenAIToolCall, bool) {
	target := strings.TrimSpace(rawText)
	if matches := toolCallRegex.FindStringSubmatch(target); len(matches) == 2 {
		target = strings.TrimSpace(matches[1])
	}

	type function struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	type entry struct {
		ID       string    `json:"id"`
		Type     string    `json:"type"`
		Function *function `json:"function"`
		function
	}
	var list []entry
	if strings.HasPrefix(target, "[") {
		if json.Unmarshal([]byte(target), &list) != nil {
			return nil, false
		}
	} else {
		var env struct {
			Calls []entry `json:"tool_calls"`
		}
		if json.Unmarshal([]byte(target), &env) != nil {
			return nil, false
		}
		list = env.Calls
	}
	var calls []model.OpenAIToolCall
	for i, t := range list {
		f := t.function
		if t.Function != nil {
			if f.Name != "" || f.Arguments != nil {
				return nil, false
			}
			f = *t.Function
		}
		if f.Name == "<tool_name>" || strings.TrimSpace(f.Name) == "" {
			return nil, false
		}
		args := string(f.Arguments)
		if strings.HasPrefix(args, `"`) {
			if json.Unmarshal(f.Arguments, &args) != nil {
				return nil, false
			}
		}
		if t.ID == "" {
			t.ID = fmt.Sprintf("call_%d", i+1)
		}
		if t.Type == "" {
			t.Type = "function"
		}
		calls = append(calls, model.OpenAIToolCall{Index: &i, ID: t.ID, Type: t.Type, Function: model.OpenAIFunctionCall{Name: f.Name, Arguments: args}})
	}
	return calls, len(calls) > 0
}

// flattenMessageContent accepts the OpenAI chat `content` field, which may be a
// plain string or a structured array of content parts (e.g.
// [{"type":"text","text":"..."}]). Non-text parts (images, etc.) are skipped.
func flattenMessageContent(raw interface{}) string {
	switch v := raw.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(v)
	case []interface{}:
		parts := make([]string, 0, len(v))
		for _, item := range v {
			switch p := item.(type) {
			case string:
				if trimmed := strings.TrimSpace(p); trimmed != "" {
					parts = append(parts, trimmed)
				}
			case map[string]interface{}:
				if text, ok := p["text"].(string); ok {
					if trimmed := strings.TrimSpace(text); trimmed != "" {
						parts = append(parts, trimmed)
					}
				}
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

func normalizePrompt(raw interface{}) (string, error) {
	switch v := raw.(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return "", fmt.Errorf("prompt is required")
		}
		return v, nil
	case []interface{}:
		if len(v) == 0 {
			return "", fmt.Errorf("prompt is required")
		}
		parts := make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return "", fmt.Errorf("prompt array must contain only strings")
			}
			parts = append(parts, s)
		}
		return strings.Join(parts, "\n"), nil
	default:
		return "", fmt.Errorf("prompt must be a string or array of strings")
	}
}

func normalizeResponseInput(raw interface{}) (string, error) {
	switch v := raw.(type) {
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return "", fmt.Errorf("input is required")
		}
		return trimmed, nil
	case []interface{}:
		if len(v) == 0 {
			return "", fmt.Errorf("input is required")
		}
		parts := make([]string, 0, len(v))
		for _, item := range v {
			s, err := normalizeResponseInputItem(item)
			if err != nil {
				return "", err
			}
			if s != "" {
				parts = append(parts, s)
			}
		}
		if len(parts) == 0 {
			return "", fmt.Errorf("input is required")
		}
		return strings.Join(parts, "\n"), nil
	default:
		return "", fmt.Errorf("input must be a string or array")
	}
}

func normalizeResponseInputItem(item interface{}) (string, error) {
	switch t := item.(type) {
	case string:
		return strings.TrimSpace(t), nil
	case map[string]interface{}:
		if content, ok := t["content"]; ok {
			s, err := normalizeResponseInputContent(content)
			if err != nil {
				return "", err
			}
			return s, nil
		}
		if text, ok := t["text"].(string); ok {
			return strings.TrimSpace(text), nil
		}
		// Tolerate non-text items (reasoning, function_call, tool output, etc.)
		// that Responses-API clients interleave; skip instead of failing the
		// whole request. The caller errors only if nothing usable remains.
		return "", nil
	default:
		// Skip unsupported scalar item types (numbers, bools, null).
		return "", nil
	}
}

func normalizeResponseInputContent(content interface{}) (string, error) {
	switch c := content.(type) {
	case string:
		return strings.TrimSpace(c), nil
	case []interface{}:
		parts := make([]string, 0, len(c))
		for _, p := range c {
			switch v := p.(type) {
			case string:
				trimmed := strings.TrimSpace(v)
				if trimmed != "" {
					parts = append(parts, trimmed)
				}
			case map[string]interface{}:
				// Skip non-text content parts (input_image, refusal, etc.).
				if text, ok := v["text"].(string); ok {
					if trimmed := strings.TrimSpace(text); trimmed != "" {
						parts = append(parts, trimmed)
					}
				}
			default:
				// Skip unsupported element types instead of failing.
			}
		}
		return strings.Join(parts, "\n"), nil
	default:
		return "", fmt.Errorf("input content has unsupported type")
	}
}

func convertAntigravityError(err error, status *model.GeminiStatus) error {
	if err == nil {
		return nil
	}

	var quota *gemini_impl.QuotaError
	if errors.As(err, &quota) {
		return &APIError{HTTPStatus: 429, Type: "rate_limit_error", Code: "resource_exhausted", Message: "Upstream quota temporarily unavailable", RetryAt: quota.RetryAt}
	}
	httpStatus := 500
	errType := "server_error"
	errCode := "antigravity_error"
	if status != nil {
		if status.HTTPStatus > 0 {
			httpStatus = status.HTTPStatus
		}
		if status.Code != "" {
			errCode = strings.ToLower(status.Code)
		}
		if httpStatus == 429 {
			errType = "rate_limit_error"
		} else if httpStatus >= 400 && httpStatus < 500 {
			errType = "invalid_request_error"
		}
	}

	log.Printf("openai adapter upstream error: status=%d type=%s code=%s", httpStatus, errType, errCode)

	message := "Upstream processing error"
	if httpStatus >= 500 {
		message = "An internal service error occurred"
	}
	if errCode == "agy_permission_denied" {
		message = "AGY command was auto-denied"
	} else if errCode == "agy_error" {
		message = "AGY returned no output"
	}

	return &APIError{
		HTTPStatus: httpStatus,
		Type:       errType,
		Code:       errCode,
		Message:    message,
	}
}

func estimateTokens(text string) int {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0
	}
	return (len([]rune(trimmed)) + 3) / 4
}
