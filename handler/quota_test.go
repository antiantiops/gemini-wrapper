package handler

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gemini-wrapper/service/gemini/gemini_impl"
	"gemini-wrapper/service/openai"
	"github.com/labstack/echo/v5"
)

func TestQuotaErrorCachedAcrossHTTPHandlers(t *testing.T) {
	dir := t.TempDir()
	counter := filepath.Join(dir, "calls")
	agy := filepath.Join(dir, "agy")
	script := fmt.Sprintf("#!/bin/sh\nprintf 'call\\n' >> %q\nprintf '%%s\\n' '{\"error\":{\"code\":429,\"headers\":{\"Retry-After\":\"60\"}}}' >&2\nexit 1\n", counter)
	if err := os.WriteFile(agy, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTIGRAVITY_CLI_COMMAND", agy)
	t.Setenv("ANTIGRAVITY_CLI_TIMEOUT_SECONDS", "5")

	adapter := openai.NewAntigravityAdapter(&gemini_impl.GeminiService{})
	e := echo.New()
	h := NewOpenAIHandler(adapter)
	e.POST("/v1/chat/completions", h.CreateChatCompletion)
	e.POST("/v1/responses", h.CreateResponse)

	check := func(path, body string) {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("%s status = %d, want 429; body=%s", path, rec.Code, rec.Body.String())
		}
		retry := rec.Header().Get("Retry-After")
		if retry != "60" && retry != "59" {
			t.Errorf("%s Retry-After = %q, want 60 or 59", path, retry)
		}
		if strings.Contains(rec.Header().Get(echo.HeaderContentType), "text/event-stream") || strings.Contains(rec.Body.String(), "data:") {
			t.Errorf("%s emitted stream response on quota error: headers=%v body=%s", path, rec.Header(), rec.Body.String())
		}
	}

	check("/v1/chat/completions", `{"model":"gemini-2.5-flash","messages":[{"role":"user","content":"quota fixture chat"}]}`)
	if data, err := os.ReadFile(counter); err != nil || strings.Count(string(data), "call\n") != 1 {
		t.Fatalf("first JSON request calls=%q err=%v", data, err)
	}
	check("/v1/chat/completions", `{"model":"gemini-2.5-flash","stream":true,"messages":[{"role":"user","content":"quota fixture prompt one"}]}`)
	check("/v1/responses", `{"model":"gemini-2.5-flash","stream":true,"input":"quota fixture responses"}`)
	if data, err := os.ReadFile(counter); err != nil || strings.Count(string(data), "call\n") != 1 {
		t.Fatalf("cached stream requests reran AGY: calls=%q err=%v", data, err)
	}

	check("/v1/chat/completions", `{"model":"gemini-2.5-pro","stream":true,"messages":[{"role":"user","content":"quota fixture prompt two"}]}`)
	if data, err := os.ReadFile(counter); err != nil || strings.Count(string(data), "call\n") != 2 {
		t.Fatalf("different model did not execute AGY once: calls=%q err=%v", data, err)
	}
	check("/v1/responses", `{"model":"gemini-other","stream":true,"input":"First failure in Responses SSE"}`)
	if b, err := os.ReadFile(counter); err != nil || strings.Count(string(b), "call\n") != 3 {
		t.Fatalf("Responses SSE calls=%q err=%v", b, err)
	}
}
