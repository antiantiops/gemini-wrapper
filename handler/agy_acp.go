package handler

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"gemini-wrapper/model"
	openai "gemini-wrapper/service/openai"
)

const agyACPModel = "antigravity-acp"
const agyACPMax = 1 << 20

var agyACPBusy atomic.Bool

func agyACPEnabled() bool {
	return strings.EqualFold(os.Getenv("ANTIGRAVITY_ACP_ENABLED"), "true") && strings.TrimSpace(os.Getenv("OPENAI_API_KEY")) != ""
}

func agyACPError(status int, code, message string) *openai.APIError {
	return &openai.APIError{HTTPStatus: status, Type: "invalid_request_error", Code: code, Message: message}
}

func createAGYACPCompletion(parent context.Context, req model.OpenAIChatCompletionRequest) (model.OpenAIChatCompletionResponse, error) {
	fail := func(code, msg string) (model.OpenAIChatCompletionResponse, error) {
		return model.OpenAIChatCompletionResponse{}, agyACPError(http.StatusBadRequest, code, msg)
	}
	if req.Stream || req.N > 1 || req.N < 0 || req.Temperature != nil || req.TopP != nil || req.Stop != nil || req.MaxTokens != 0 || len(req.Tools) > 0 || (req.ToolChoice != nil && req.ToolChoice != "none") || req.User != "" {
		return fail("unsupported_parameter", "Request uses unsupported ACP parameters")
	}
	if len(req.Messages) == 0 {
		return fail("messages_required", "messages is required")
	}
	var prompt strings.Builder
	for _, m := range req.Messages {
		if m.Name != "" || m.ToolCallID != "" || len(m.ToolCalls) > 0 || (m.Role != "system" && m.Role != "user" && m.Role != "assistant" && m.Role != "developer") {
			return fail("unsupported_message", "Only plain system, user, assistant, and developer text messages are supported")
		}
		s, ok := m.Content.(string)
		if !ok {
			return fail("unsupported_content", "Only text message content is supported")
		}
		fmt.Fprintf(&prompt, "%s: %s\n", m.Role, s)
		if prompt.Len() > agyACPMax {
			return fail("context_length_exceeded", "Conversation exceeds ACP input limit")
		}
	}
	if !agyACPBusy.CompareAndSwap(false, true) {
		return model.OpenAIChatCompletionResponse{}, &openai.APIError{HTTPStatus: 429, Type: "server_error", Code: "agy_busy", Message: "ACP process is busy"}
	}
	defer agyACPBusy.Store(false)
	seconds := 300
	if n, e := fmt.Sscanf(os.Getenv("ANTIGRAVITY_CLI_TIMEOUT_SECONDS"), "%d", &seconds); e != nil || n != 1 || seconds <= 0 {
		seconds = 300
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(seconds)*time.Second)
	defer cancel()
	home := os.Getenv("ANTIGRAVITY_HOME")
	if home == "" {
		home = "/app"
	}
	config := os.Getenv("ANTIGRAVITY_CONFIG_DIR")
	if config == "" {
		config = filepath.Join(home, ".gemini")
	}
	tmp, err := os.MkdirTemp("", "agy-acp-")
	if err != nil {
		return model.OpenAIChatCompletionResponse{}, agyStartError()
	}
	defer os.RemoveAll(tmp)
	binary := os.Getenv("ANTIGRAVITY_CLI_COMMAND")
	if binary == "" {
		binary = "agy"
	}
	cmd := exec.CommandContext(ctx, binary, "acp")
	cmd.Dir = tmp
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "XDG_CONFIG_HOME=" + home, "ANTIGRAVITY_CONFIG_DIR=" + config, "LANG=" + os.Getenv("LANG")}
	in, err := cmd.StdinPipe()
	if err != nil {
		return model.OpenAIChatCompletionResponse{}, agyStartError()
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return model.OpenAIChatCompletionResponse{}, agyStartError()
	}
	if err = cmd.Start(); err != nil {
		return model.OpenAIChatCompletionResponse{}, agyStartError()
	}
	defer func() {
		cancel()
		_ = in.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()
	scanner := bufio.NewScanner(out)
	scanner.Buffer(make([]byte, 4096), agyACPMax)
	enc := json.NewEncoder(in)
	var next int64
	write := func(v any) error { return enc.Encode(v) }
	rpc := func(method string, params any) (json.RawMessage, error) {
		next++
		id := next
		if err := write(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
			return nil, err
		}
		for scanner.Scan() {
			var v struct {
				ID     json.RawMessage `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  json.RawMessage `json:"error"`
				Method string          `json:"method"`
			}
			if json.Unmarshal(scanner.Bytes(), &v) != nil {
				return nil, fmt.Errorf("invalid JSON-RPC")
			}
			if v.Method != "" {
				if err := handleAGYNotification(write, scanner.Bytes()); err != nil {
					return nil, err
				}
				continue
			}
			var got int64
			_ = json.Unmarshal(v.ID, &got)
			if got != id {
				continue
			}
			if len(v.Error) > 0 && string(v.Error) != "null" {
				return nil, fmt.Errorf("RPC error")
			}
			return v.Result, nil
		}
		return nil, scanner.Err()
	}
	result, err := rpc("initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}})
	if err != nil {
		return model.OpenAIChatCompletionResponse{}, agyProtocolError()
	}
	var init struct {
		ProtocolVersion int `json:"protocolVersion"`
	}
	_ = json.Unmarshal(result, &init)
	if init.ProtocolVersion != 1 {
		return model.OpenAIChatCompletionResponse{}, agyProtocolError()
	}
	result, err = rpc("session/new", map[string]any{"cwd": tmp, "mcpServers": []any{}})
	if err != nil {
		return model.OpenAIChatCompletionResponse{}, agyProtocolError()
	}
	var session struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(result, &session)
	if session.SessionID == "" {
		return model.OpenAIChatCompletionResponse{}, agyProtocolError()
	}
	next++
	promptID := next
	if err = write(map[string]any{"jsonrpc": "2.0", "id": promptID, "method": "session/prompt", "params": map[string]any{"sessionId": session.SessionID, "prompt": []any{map[string]string{"type": "text", "text": prompt.String()}}}}); err != nil {
		return model.OpenAIChatCompletionResponse{}, agyProtocolError()
	}
	var answer strings.Builder
	for scanner.Scan() {
		line := append([]byte(nil), scanner.Bytes()...)
		var v struct {
			ID     json.RawMessage `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
			Method string          `json:"method"`
			Params struct {
				SessionID string `json:"sessionId"`
				Update    struct {
					SessionUpdate string `json:"sessionUpdate"`
					Content       struct {
						Type string `json:"type"`
						Text string `json:"text"`
					} `json:"content"`
				} `json:"update"`
			} `json:"params"`
		}
		if json.Unmarshal(line, &v) != nil {
			return model.OpenAIChatCompletionResponse{}, agyProtocolError()
		}
		if v.Method != "" {
			if v.Method == "session/update" && v.Params.SessionID == session.SessionID && v.Params.Update.SessionUpdate == "agent_message_chunk" && v.Params.Update.Content.Type == "text" {
				answer.WriteString(v.Params.Update.Content.Text)
				if answer.Len() > agyACPMax {
					return model.OpenAIChatCompletionResponse{}, agyProtocolError()
				}
			}
			if err := handleAGYNotification(write, line); err != nil {
				return model.OpenAIChatCompletionResponse{}, agyProtocolError()
			}
			continue
		}
		var got int64
		_ = json.Unmarshal(v.ID, &got)
		if got != promptID {
			continue
		}
		if len(v.Error) > 0 && string(v.Error) != "null" {
			return model.OpenAIChatCompletionResponse{}, agyProtocolError()
		}
		var terminal struct {
			StopReason string `json:"stopReason"`
		}
		_ = json.Unmarshal(v.Result, &terminal)
		reason := "stop"
		if terminal.StopReason == "max_tokens" {
			reason = "length"
		} else if terminal.StopReason != "end_turn" {
			return model.OpenAIChatCompletionResponse{}, agyProtocolError()
		}
		if answer.Len() == 0 {
			return model.OpenAIChatCompletionResponse{}, agyProtocolError()
		}
		return model.OpenAIChatCompletionResponse{ID: fmt.Sprintf("chatcmpl-%d", time.Now().UnixNano()), Object: "chat.completion", Created: time.Now().Unix(), Model: agyACPModel, Choices: []model.OpenAIChatCompletionChoice{{Index: 0, Message: model.OpenAIChatMessage{Role: "assistant", Content: answer.String()}, FinishReason: reason}}}, nil
	}
	if ctx.Err() != nil {
		return model.OpenAIChatCompletionResponse{}, &openai.APIError{HTTPStatus: 504, Type: "server_error", Code: "agy_timeout", Message: "ACP request timed out"}
	}
	return model.OpenAIChatCompletionResponse{}, agyProtocolError()
}

func handleAGYNotification(write func(any) error, line []byte) error {
	var v struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
	}
	if json.Unmarshal(line, &v) != nil || v.Method == "" {
		return nil
	}
	if v.Method == "session/update" {
		return nil
	}
	if len(v.ID) == 0 || string(v.ID) == "null" {
		return nil
	}
	if v.Method == "session/request_permission" {
		return write(map[string]any{"jsonrpc": "2.0", "id": v.ID, "result": map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}})
	}
	return write(map[string]any{"jsonrpc": "2.0", "id": v.ID, "error": map[string]any{"code": -32601, "message": "Method not found"}})
}

func agyStartError() *openai.APIError {
	return &openai.APIError{HTTPStatus: 502, Type: "server_error", Code: "agy_unavailable", Message: "ACP backend unavailable"}
}
func agyProtocolError() *openai.APIError {
	return &openai.APIError{HTTPStatus: 502, Type: "server_error", Code: "agy_protocol_error", Message: "ACP backend returned an invalid response"}
}
