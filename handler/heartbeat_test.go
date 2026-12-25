package handler

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"gemini-wrapper/model"
	"gemini-wrapper/service/openai"
	"github.com/labstack/echo/v5"
)

type heartbeatService struct {
	openai.Service
	release, canceled chan struct{}
	fail              bool
}

func (s *heartbeatService) wait(ctx context.Context) error {
	select {
	case <-ctx.Done():
		close(s.canceled)
		return ctx.Err()
	case <-s.release:
		if s.fail {
			return errors.New("late failure")
		}
		return nil
	}
}
func (s *heartbeatService) CreateChatCompletionContext(ctx context.Context, _ model.OpenAIChatCompletionRequest) (model.OpenAIChatCompletionResponse, error) {
	return model.OpenAIChatCompletionResponse{Choices: []model.OpenAIChatCompletionChoice{{Message: model.OpenAIChatMessage{Content: "marker"}, FinishReason: "stop"}}}, s.wait(ctx)
}
func (s *heartbeatService) StreamChatCompletion(ctx context.Context, req model.OpenAIChatCompletionRequest, emit func(string) error) (model.OpenAIChatCompletionResponse, error) {
	result, err := s.CreateChatCompletionContext(ctx, req)
	if err == nil && len(req.Tools) == 0 {
		err = emit("marker")
	}
	return result, err
}
func (s *heartbeatService) StreamResponse(ctx context.Context, _ model.OpenAIResponseRequest, emit func(string) error) (model.OpenAIResponse, error) {
	err := s.wait(ctx)
	if err == nil {
		err = emit("marker")
	}
	return model.OpenAIResponse{OutputText: "marker"}, err
}
func TestHeartbeatSSE(t *testing.T) {
	const chat = `"messages":[{"role":"user","content":"hi"}]`
	for _, tc := range []struct{ name, path, input string }{
		{"chat", "/v1/chat/completions", chat},
		{"chat-tools", "/v1/chat/completions", chat + `,"tools":[{"type":"function","function":{"name":"test"}}]`},
		{"responses", "/v1/responses", `"input":"hi"`},
		{"responses-tools", "/v1/responses", `"input":"hi","tools":[{"type":"function","name":"test"}]`},
	} {
		for _, outcome := range []string{"success", "error", "disconnect"} {
			t.Run(tc.name+"/"+outcome, func(t *testing.T) {
				svc := &heartbeatService{release: make(chan struct{}), canceled: make(chan struct{}), fail: outcome == "error"}
				h := NewOpenAIHandler(svc)
				h.heartbeatInterval = 10 * time.Millisecond
				long := os.Getenv("SSE_LONG_TEST") == "1" && tc.name == "chat-tools" && outcome == "success"
				count := 2
				if long {
					h.heartbeatInterval = 0
					count = 6
				}
				e := echo.New()
				e.POST("/v1/chat/completions", h.CreateChatCompletion)
				e.POST("/v1/responses", h.CreateResponse)
				server := httptest.NewServer(e)
				defer server.Close()
				client := server.Client()
				client.Timeout = 3 * time.Second
				if long {
					client.Timeout = 75 * time.Second
				}
				start := time.Now()
				resp, err := client.Post(server.URL+tc.path, "application/json", strings.NewReader(`{"stream":true,`+tc.input+`}`))
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
					t.Fatal(resp.Status, resp.Header)
				}
				reader := bufio.NewReader(resp.Body)
				for i := 1; i <= count; i++ {
					for _, want := range []string{": keep-alive\n", "\n"} {
						line, err := reader.ReadString('\n')
						if err != nil || line != want {
							t.Fatalf("early frame %q, %v", line, err)
						}
					}
					if long {
						elapsed := time.Since(start)
						t.Log(i, elapsed)
						if d := elapsed - time.Duration(i)*10*time.Second; d < -time.Second || d > 3*time.Second {
							t.Fatal(elapsed)
						}
					}
				}
				if outcome == "disconnect" {
					resp.Body.Close()
					select {
					case <-svc.canceled:
						return
					case <-time.After(time.Second):
						t.Fatal("service still running")
					}
				}
				if long {
					time.Sleep(time.Second)
				}
				close(svc.release)
				raw, err := io.ReadAll(reader)
				body := string(raw)
				if err != nil || strings.Count(body, "data: [DONE]") != 1 || !strings.HasSuffix(body, "data: [DONE]\n\n") || strings.Contains(body, "late failure") != svc.fail || strings.Contains(body, "marker") == svc.fail {
					t.Fatal(body, err)
				}
				initial := `"role":"assistant"`
				if tc.path == "/v1/responses" {
					initial = "event: response.created"
				}
				if strings.Contains(body, initial) == svc.fail || strings.Contains(body, "response.completed") && svc.fail {
					t.Fatal(body)
				}
			})
		}
	}
}

func (s *heartbeatService) CreateResponse(_ model.OpenAIResponseRequest) (model.OpenAIResponse, error) {
	<-s.release
	return model.OpenAIResponse{OutputText: "marker"}, nil
}
func TestHeartbeatNonStreaming(t *testing.T) {
	svc := &heartbeatService{release: make(chan struct{})}
	h := NewOpenAIHandler(svc)
	h.heartbeatInterval = time.Millisecond
	e := echo.New()
	e.POST("/chat", h.CreateChatCompletion)
	e.POST("/responses", h.CreateResponse)
	for _, tc := range []struct{ path, body string }{
		{"/chat", `{"messages":[{"role":"user","content":"hi"}]}`},
		{"/responses", `{"input":"hi","stream":false}`},
		{"/responses", `{"input":"hi","tools":[{"type":"function","name":"test"}]}`},
	} {
		gate := make(chan struct{})
		svc.release = gate
		req := httptest.NewRequest("POST", tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		time.AfterFunc(15*time.Millisecond, func() { close(gate) })
		e.ServeHTTP(rec, req)
		if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") || !strings.Contains(rec.Body.String(), "marker") || strings.Contains(rec.Body.String(), ": keep-alive") {
			t.Fatal(rec.Code, rec.Header(), rec.Body.String())
		}
	}
}
