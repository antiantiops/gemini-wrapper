package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"gemini-wrapper/model"
	"gemini-wrapper/service/openai"

	"github.com/labstack/echo/v5"
)

type OpenAIHandler struct {
	service openai.Service
}

func NewOpenAIHandler(service openai.Service) *OpenAIHandler {
	return &OpenAIHandler{service: service}
}

func (h *OpenAIHandler) ListModels(c *echo.Context) error {
	if h == nil || h.service == nil {
		return writeOpenAIError(c, &openai.APIError{HTTPStatus: 500, Type: "server_error", Code: "backend_unavailable", Message: "OpenAI adapter is not initialized"})
	}
	return c.JSON(http.StatusOK, h.service.ListModels(c.Request().Context()))
}

func (h *OpenAIHandler) CreateChatCompletion(c *echo.Context) error {
	if h == nil || h.service == nil {
		return writeOpenAIError(c, &openai.APIError{HTTPStatus: 500, Type: "server_error", Code: "backend_unavailable", Message: "OpenAI adapter is not initialized"})
	}

	var req model.OpenAIChatCompletionRequest
	if err := c.Bind(&req); err != nil {
		return writeOpenAIError(c, &openai.APIError{HTTPStatus: 400, Type: "invalid_request_error", Code: "invalid_json", Message: "Invalid JSON body"})
	}

	prepared, cleanup, err := openai.PrepareChatAttachments(req)
	if err != nil {
		return writeOpenAIError(c, err)
	}
	defer cleanup()
	req = prepared
	if req.Stream {
		return h.streamChatCompletion(c, req)
	}
	resp, err := h.service.CreateChatCompletion(req)
	if err != nil {
		return writeOpenAIError(c, err)
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *OpenAIHandler) streamChatCompletion(c *echo.Context, req model.OpenAIChatCompletionRequest) error {
	if len(req.Messages) == 0 {
		return writeOpenAIError(c, &openai.APIError{HTTPStatus: 400, Type: "invalid_request_error", Code: "messages_required", Message: "messages is required"})
	}
	if req.N < 0 {
		return writeOpenAIError(c, &openai.APIError{HTTPStatus: 400, Type: "invalid_request_error", Code: "n_not_supported", Message: "n<0 is not supported"})
	}
	if req.N > 1 {
		return writeOpenAIError(c, &openai.APIError{HTTPStatus: 400, Type: "invalid_request_error", Code: "n_not_supported", Message: "n>1 is not supported"})
	}
	r := c.Response()
	flusher, ok := r.(http.Flusher)
	if !ok {
		return writeOpenAIError(c, &openai.APIError{HTTPStatus: 500, Type: "server_error", Code: "streaming_unavailable", Message: "Response writer does not support streaming"})
	}

	completionID := fmt.Sprintf("chatcmpl-%d", time.Now().UnixNano())
	modelName := req.Model
	if modelName == "" {
		modelName = "antigravity-default"
	}

	started := false
	startStream := func() error {
		if started {
			return nil
		}
		started = true
		r.Header().Set(echo.HeaderContentType, "text/event-stream")
		r.Header().Set("Cache-Control", "no-cache")
		r.Header().Set("Connection", "keep-alive")
		r.WriteHeader(http.StatusOK)
		// Send initial chunk with role
		initialChunk := model.OpenAIChatCompletionStreamChunk{
			ID:      completionID,
			Object:  "chat.completion.chunk",
			Created: time.Now().Unix(),
			Model:   modelName,
			Choices: []model.OpenAIChatCompletionStreamChoice{
				{
					Index: 0,
					Delta: model.OpenAIChatDelta{Role: "assistant"},
				},
			},
		}
		body, _ := json.Marshal(initialChunk)
		if _, err := fmt.Fprintf(r, "data: %s\n\n", body); err != nil {
			return err
		}
		flusher.Flush()

		return nil
	}

	resp, err := h.service.StreamChatCompletion(c.Request().Context(), req, func(delta string) error {
		if err := startStream(); err != nil {
			return err
		}
		chunk := model.OpenAIChatCompletionStreamChunk{
			ID:      completionID,
			Object:  "chat.completion.chunk",
			Created: time.Now().Unix(),
			Model:   modelName,
			Choices: []model.OpenAIChatCompletionStreamChoice{
				{
					Index: 0,
					Delta: model.OpenAIChatDelta{Content: delta},
				},
			},
		}
		chunkBody, _ := json.Marshal(chunk)
		if _, err := fmt.Fprintf(r, "data: %s\n\n", chunkBody); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	})
	if err != nil {
		if !started {
			return writeOpenAIError(c, err)
		}
		errPayload := map[string]interface{}{"error": map[string]interface{}{"message": err.Error(), "type": "server_error", "code": "stream_error"}}
		if apiErr, ok := err.(*openai.APIError); ok {
			errPayload["error"].(map[string]interface{})["message"] = apiErr.Message
			errPayload["error"].(map[string]interface{})["code"] = apiErr.Code
			errPayload["error"].(map[string]interface{})["type"] = apiErr.Type
		}
		errBody, _ := json.Marshal(errPayload)
		fmt.Fprintf(r, "data: %s\n\n", errBody)
		fmt.Fprint(r, "data: [DONE]\n\n")
		flusher.Flush()
		return nil
	}

	if err := startStream(); err != nil {
		return err
	}
	finishReason := "stop"
	if len(resp.Choices) > 0 {
		choice := resp.Choices[0]
		finishReason = choice.FinishReason
		// Tool-bearing requests are buffered by adapter. Emit one valid tool-call
		// delta, never model JSON as assistant text.
		if len(req.Tools) > 0 {
			var delta model.OpenAIChatDelta
			if finishReason == "tool_calls" {
				delta.ToolCalls = choice.Message.ToolCalls
			} else if content, ok := choice.Message.Content.(string); ok && content != "" {
				delta.Content = content
			}
			if len(delta.ToolCalls) > 0 || delta.Content != "" {
				toolChunk := model.OpenAIChatCompletionStreamChunk{
					ID: completionID, Object: "chat.completion.chunk", Created: time.Now().Unix(), Model: resp.Model,
					Choices: []model.OpenAIChatCompletionStreamChoice{{Index: 0, Delta: delta}},
				}
				toolBody, _ := json.Marshal(toolChunk)
				if _, err := fmt.Fprintf(r, "data: %s\n\n", toolBody); err != nil {
					return err
				}
				flusher.Flush()
			}
		}
	}

	// Final chunk with finish_reason and usage
	finalChunk := model.OpenAIChatCompletionStreamChunk{
		ID:      completionID,
		Object:  "chat.completion.chunk",
		Created: time.Now().Unix(),
		Model:   resp.Model,
		Choices: []model.OpenAIChatCompletionStreamChoice{
			{
				Index:        0,
				Delta:        model.OpenAIChatDelta{},
				FinishReason: stringPtr(finishReason),
			},
		},
		Usage: &resp.Usage,
	}
	finalBody, _ := json.Marshal(finalChunk)
	fmt.Fprintf(r, "data: %s\n\n", finalBody)
	fmt.Fprint(r, "data: [DONE]\n\n")
	flusher.Flush()
	return nil
}

func stringPtr(s string) *string { return &s }

func (h *OpenAIHandler) CreateCompletion(c *echo.Context) error {
	if h == nil || h.service == nil {
		return writeOpenAIError(c, &openai.APIError{HTTPStatus: 500, Type: "server_error", Code: "backend_unavailable", Message: "OpenAI adapter is not initialized"})
	}

	var req model.OpenAICompletionRequest
	if err := c.Bind(&req); err != nil {
		return writeOpenAIError(c, &openai.APIError{HTTPStatus: 400, Type: "invalid_request_error", Code: "invalid_json", Message: "Invalid JSON body"})
	}

	resp, err := h.service.CreateCompletion(req)
	if err != nil {
		return writeOpenAIError(c, err)
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *OpenAIHandler) CreateResponse(c *echo.Context) error {
	if h == nil || h.service == nil {
		return writeOpenAIError(c, &openai.APIError{HTTPStatus: 500, Type: "server_error", Code: "backend_unavailable", Message: "OpenAI adapter is not initialized"})
	}

	var req model.OpenAIResponseRequest
	if err := c.Bind(&req); err != nil {
		return writeOpenAIError(c, &openai.APIError{HTTPStatus: 400, Type: "invalid_request_error", Code: "invalid_json", Message: "Invalid JSON body"})
	}

	if req.Stream {
		return h.streamResponse(c, req)
	}
	resp, err := h.service.CreateResponse(req)
	if err != nil {
		return writeOpenAIError(c, err)
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *OpenAIHandler) streamResponse(c *echo.Context, req model.OpenAIResponseRequest) error {
	r := c.Response()
	flusher, ok := r.(http.Flusher)
	if !ok {
		return writeOpenAIError(c, &openai.APIError{HTTPStatus: 500, Type: "server_error", Code: "streaming_unavailable", Message: "Response writer does not support streaming"})
	}
	if req.Model == "" {
		req.Model = "antigravity-default"
	}
	r.Header().Set(echo.HeaderContentType, "text/event-stream")
	r.Header().Set("Cache-Control", "no-cache")
	r.Header().Set("Connection", "keep-alive")
	r.WriteHeader(http.StatusOK)
	sequenceNumber := 0
	writeEvent := func(event string, payload interface{}) error {
		sequenceNumber++
		if eventPayload, ok := payload.(map[string]interface{}); ok {
			eventPayload["sequence_number"] = sequenceNumber
		}
		body, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(r, "event: %s\ndata: %s\n\n", event, body); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}
	responseID := fmt.Sprintf("resp-%d", time.Now().UnixNano())
	itemID := fmt.Sprintf("msg-%d", time.Now().UnixNano())
	response := map[string]interface{}{"id": responseID, "object": "response", "status": "in_progress", "model": req.Model}
	item := map[string]interface{}{"id": itemID, "type": "message", "role": "assistant", "status": "in_progress", "content": []interface{}{}}
	if err := writeEvent("response.created", map[string]interface{}{"type": "response.created", "response": response}); err != nil {
		return err
	}
	if err := writeEvent("response.in_progress", map[string]interface{}{"type": "response.in_progress", "response": response}); err != nil {
		return err
	}
	if err := writeEvent("response.output_item.added", map[string]interface{}{"type": "response.output_item.added", "output_index": 0, "item": item}); err != nil {
		return err
	}
	contentPart := map[string]interface{}{"type": "output_text", "text": "", "annotations": []interface{}{}}
	if err := writeEvent("response.content_part.added", map[string]interface{}{"type": "response.content_part.added", "item_id": itemID, "output_index": 0, "content_index": 0, "part": contentPart}); err != nil {
		return err
	}
	resp, err := h.service.StreamResponse(c.Request().Context(), req, func(delta string) error {
		return writeEvent("response.output_text.delta", map[string]interface{}{"type": "response.output_text.delta", "item_id": itemID, "output_index": 0, "content_index": 0, "delta": delta})
	})
	if err != nil {
		errPayload := map[string]interface{}{
			"type":    "error",
			"code":    "stream_error",
			"message": err.Error(),
		}
		if apiErr, ok := err.(*openai.APIError); ok {
			errPayload["message"] = apiErr.Message
			if apiErr.Code != "" {
				errPayload["code"] = apiErr.Code
			}
		}
		if err := writeEvent("error", errPayload); err != nil {
			return err
		}
		_, err := fmt.Fprint(r, "data: [DONE]\n\n")
		flusher.Flush()
		return err
	}
	if err := writeEvent("response.output_text.done", map[string]interface{}{"type": "response.output_text.done", "item_id": itemID, "output_index": 0, "content_index": 0, "text": resp.OutputText}); err != nil {
		return err
	}
	contentPart["text"] = resp.OutputText
	if err := writeEvent("response.content_part.done", map[string]interface{}{"type": "response.content_part.done", "item_id": itemID, "output_index": 0, "content_index": 0, "part": contentPart}); err != nil {
		return err
	}
	item["status"] = "completed"
	item["content"] = []interface{}{contentPart}
	if err := writeEvent("response.output_item.done", map[string]interface{}{"type": "response.output_item.done", "output_index": 0, "item": item}); err != nil {
		return err
	}
	resp.ID = responseID
	if err := writeEvent("response.completed", map[string]interface{}{"type": "response.completed", "response": resp}); err != nil {
		return err
	}
	_, err = fmt.Fprint(r, "data: [DONE]\n\n")
	flusher.Flush()
	return err
}

func writeOpenAIError(c *echo.Context, err error) error {
	if apiErr, ok := err.(*openai.APIError); ok {
		status := apiErr.HTTPStatus
		if status <= 0 {
			status = http.StatusInternalServerError
		}
		errType := apiErr.Type
		if errType == "" {
			errType = "server_error"
		}
		return c.JSON(status, model.OpenAIErrorResponse{Error: model.OpenAIError{
			Message: apiErr.Message,
			Type:    errType,
			Code:    apiErr.Code,
		}})
	}

	return c.JSON(http.StatusInternalServerError, model.OpenAIErrorResponse{Error: model.OpenAIError{
		Message: err.Error(),
		Type:    "server_error",
		Code:    "internal_error",
	}})
}
