package handler

import (
	"context"
	"gemini-wrapper/model"
	"gemini-wrapper/service/openai"
	"github.com/labstack/echo/v5"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type streamFixture struct {
	openai.Service
	text string
	fail bool
}

func (f streamFixture) StreamChatCompletion(_ context.Context, _ model.OpenAIChatCompletionRequest, emit func(string) error) (model.OpenAIChatCompletionResponse, error) {
	if f.text != "" {
		if err := emit(f.text); err != nil {
			return model.OpenAIChatCompletionResponse{}, err
		}
	}
	if f.fail {
		return model.OpenAIChatCompletionResponse{}, &openai.APIError{HTTPStatus: 502, Type: "server_error", Code: "empty_response", Message: "empty"}
	}
	return model.OpenAIChatCompletionResponse{Choices: []model.OpenAIChatCompletionChoice{{Message: model.OpenAIChatMessage{Content: f.text}, FinishReason: "stop"}}}, nil
}
func TestStreamHTTPStatus(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		fail       bool
		status     int
		want       string
	}{
		{"before content", "", true, 502, `"code":"empty_response"`},
		{"after content", "OK", true, 200, `"code":"empty_response"`},
		{"success", "OK", false, 200, `"content":"OK"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := echo.New()
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			h := NewOpenAIHandler(streamFixture{text: tc.text, fail: tc.fail})
			err := h.streamChatCompletion(e.NewContext(req, rec), model.OpenAIChatCompletionRequest{Messages: []model.OpenAIChatMessage{{Role: "user", Content: "test"}}})
			if err != nil || rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.want) {
				t.Fatalf("status=%d body=%s err=%v", rec.Code, rec.Body.String(), err)
			}
			if tc.status == 502 && strings.Contains(rec.Body.String(), "data:") {
				t.Fatal("premature SSE")
			}
		})
	}
}
