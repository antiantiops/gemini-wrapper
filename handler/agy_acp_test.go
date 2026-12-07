package handler

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gemini-wrapper/model"
)

func TestAGYACPFakeProcessProtocol(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "agy")
	script := `#!/bin/sh
[ "$1" = acp ] || exit 20
while IFS= read -r line; do
 method=$(printf '%s' "$line" | sed -n 's/.*"method":"\([^"]*\)".*/\1/p')
 id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
 case "$method" in
 initialize) printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1}}\n' "$id" ;;
 session/new) printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"s1"}}\n' "$id" ;;
 session/prompt)
  printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"hel"}}}}\n'
  printf '{"jsonrpc":"2.0","method":"session/request_permission","id":"perm-7","params":{}}\n'
  printf '{"jsonrpc":"2.0","method":"unknown/request","id":81,"params":{}}\n'
  IFS= read -r reply
  printf '%s\n' "$reply" | grep -F '"id":"perm-7"' >/dev/null || exit 21
  printf '%s\n' "$reply" | grep -F '"outcome":"cancelled"' >/dev/null || exit 22
  IFS= read -r reply
  printf '%s\n' "$reply" | grep -F '"id":81' >/dev/null || exit 23
  printf '%s\n' "$reply" | grep -F '"code":-32601' >/dev/null || exit 24
  printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"lo"}}}}\n'
  printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"
  exit 0 ;;
 *) exit 25 ;;
 esac
done
`
	if err := os.WriteFile(fake, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTIGRAVITY_CLI_COMMAND", fake)
	t.Setenv("ANTIGRAVITY_CLI_TIMEOUT_SECONDS", "5")
	got, err := createAGYACPCompletion(context.Background(), model.OpenAIChatCompletionRequest{Messages: []model.OpenAIChatMessage{{Role: "user", Content: "test"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Choices) != 1 || got.Choices[0].Message.Content != "hello" || got.Choices[0].FinishReason != "stop" {
		t.Fatalf("unexpected response: %#v", got)
	}
	if _, ok := got.Choices[0].Message.Content.(string); !ok {
		t.Fatal("response content must be text")
	}
}

func TestAGYACPEnabled(t *testing.T) {
	for _, tc := range []struct {
		name, enabled, key string
		want               bool
	}{
		{"disabled", "false", "key", false},
		{"missing key", "true", "", false},
		{"enabled", "true", "key", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ANTIGRAVITY_ACP_ENABLED", tc.enabled)
			t.Setenv("OPENAI_API_KEY", tc.key)
			if got := agyACPEnabled(); got != tc.want {
				t.Fatalf("agyACPEnabled() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAGYACPRejectsUnsupportedRequests(t *testing.T) {
	base := model.OpenAIChatCompletionRequest{Messages: []model.OpenAIChatMessage{{Role: "user", Content: "test"}}}
	cases := []struct {
		name   string
		mutate func(*model.OpenAIChatCompletionRequest)
	}{
		{"stream", func(r *model.OpenAIChatCompletionRequest) { r.Stream = true }},
		{"tools", func(r *model.OpenAIChatCompletionRequest) { r.Tools = []model.OpenAITool{{}} }},
		{"nontext", func(r *model.OpenAIChatCompletionRequest) {
			r.Messages[0].Content = []any{map[string]any{"type": "image_url"}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := base
			req.Messages = append([]model.OpenAIChatMessage(nil), base.Messages...)
			tc.mutate(&req)
			if _, err := createAGYACPCompletion(context.Background(), req); err == nil {
				t.Fatal("expected request rejection")
			}
		})
	}
}

func TestAGYACPFailedRPCDoesNotExposeUpstreamError(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "agy")
	script := `#!/bin/sh
while IFS= read -r line; do
 id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
 method=$(printf '%s' "$line" | sed -n 's/.*"method":"\([^"]*\)".*/\1/p')
 case "$method" in
 initialize) printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1}}\n' "$id" ;;
 session/new) printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-1,"message":"secret upstream detail"}}\n' "$id"; exit 0 ;;
 esac
done
`
	if err := os.WriteFile(fake, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTIGRAVITY_CLI_COMMAND", fake)
	t.Setenv("ANTIGRAVITY_CLI_TIMEOUT_SECONDS", "5")
	_, err := createAGYACPCompletion(context.Background(), model.OpenAIChatCompletionRequest{Messages: []model.OpenAIChatMessage{{Role: "user", Content: "test"}}})
	if err == nil || strings.Contains(err.Error(), "secret upstream detail") {
		t.Fatalf("expected sanitized ACP error, got %v", err)
	}
}
