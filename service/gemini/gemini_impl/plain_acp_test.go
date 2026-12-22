package gemini_impl

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHelperACPProcess(t *testing.T) {
	if os.Getenv("GO_WANT_ACP_HELPER") != "1" {
		return
	}
	mode := os.Getenv("ACP_HELPER_MODE")
	recordFile := os.Getenv("ACP_HELPER_RECORD")

	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	var rec *os.File
	if recordFile != "" {
		f, err := os.OpenFile(recordFile, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err == nil {
			rec = f
			defer rec.Close()
		}
	}

	writeJSON := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Println(string(b))
	}

	for sc.Scan() {
		line := sc.Text()
		if rec != nil {
			_, _ = rec.WriteString(line + "\n")
		}
		var req struct {
			ID     int             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			os.Exit(2)
		}

		switch req.Method {
		case "initialize":
			if mode == "wrong_id" {
				writeJSON(map[string]any{"jsonrpc": "2.0", "id": 99, "result": map[string]any{}})
				continue
			}
			if mode == "rpc_error" {
				writeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32000, "message": "boom"}})
				continue
			}
			if mode == "server_request" {
				writeJSON(map[string]any{"jsonrpc": "2.0", "id": 7, "method": "fs/read_text_file", "params": map[string]any{"path": "/etc/passwd"}})
				continue
			}
			writeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"protocolVersion": 1}})
		case "session/new":
			writeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"sessionId": "sess-1"}})
		case "session/set_model":
			writeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
		case "session/prompt":
			switch mode {
			case "tool_call":
				writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": "sess-1",
						"update":    map[string]any{"sessionUpdate": "tool_call"},
					},
				})
			case "bad_stop":
				writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": "sess-1",
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "hi"},
						},
					},
				})
				writeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"stopReason": "max_tokens"}})
			case "empty":
				writeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"stopReason": "end_turn"}})
			case "exit_nonzero":
				writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": "sess-1",
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "ok"},
						},
					},
				})
				writeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"stopReason": "end_turn"}})
				os.Exit(3)
			case "hang":
				time.Sleep(30 * time.Second)
			default:
				// Thought chunk should be ignored.
				writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": "sess-1",
						"update": map[string]any{
							"sessionUpdate": "agent_thought_chunk",
							"content":       map[string]any{"type": "text", "text": "secret thought"},
						},
					},
				})
				// Wrong sessionId chunk should be ignored.
				writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": "other",
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "wrong session"},
						},
					},
				})
				writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": "sess-1",
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "hello "},
						},
					},
				})
				writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": "sess-1",
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "world"},
						},
					},
				})
				writeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"stopReason": "end_turn"}})
			}
		}
	}
}

func installFakeACP(t *testing.T, mode string) string {
	t.Helper()
	wrapperDir := t.TempDir()
	recordFile := filepath.Join(wrapperDir, "requests.jsonl")
	script := filepath.Join(wrapperDir, "fake-agy.sh")
	content := fmt.Sprintf("#!/bin/sh\nGO_WANT_ACP_HELPER=1 ACP_HELPER_MODE=%q ACP_HELPER_RECORD=%q exec %q -test.run=TestHelperACPProcess\n", mode, recordFile, os.Args[0])
	if err := os.WriteFile(script, []byte(content), 0o700); err != nil {
		t.Fatalf("write fake script: %v", err)
	}
	t.Setenv("ANTIGRAVITY_CLI_COMMAND", script)
	return recordFile
}

func makeAttachment(t *testing.T, name string, data []byte) string {
	t.Helper()
	dir, err := os.MkdirTemp(os.TempDir(), "openai-chat-attachments-*")
	if err != nil {
		t.Fatalf("mkdir attachment dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatalf("write attachment: %v", err)
	}
	return p
}

func TestPlainACPHappyPathWithMedia(t *testing.T) {
	recordFile := installFakeACP(t, "ok")
	imgData := []byte{0x89, 0x50, 0x4e, 0x47}
	audData := []byte("RIFFwave")
	imgPath := makeAttachment(t, "image-1.png", imgData)
	audPath := makeAttachment(t, "audio-2.wav", audData)

	question := "Describe @" + imgPath + " and @" + audPath + " ignore @/etc/passwd"
	var got strings.Builder
	err := plainACP(context.Background(), question, "", []string{imgPath, audPath}, func(ev StreamEvent) error {
		if ev.Type == "delta" {
			got.WriteString(ev.Delta)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("plainACP failed: %v", err)
	}
	if got.String() != "hello world" {
		t.Fatalf("unexpected delta output: %q", got.String())
	}

	raw, err := os.ReadFile(recordFile)
	if err != nil {
		t.Fatalf("read record file: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 RPC requests (no model), got %d", len(lines))
	}
	var promptReq struct {
		ID     int    `json:"id"`
		Method string `json:"method"`
		Params struct {
			SessionID string            `json:"sessionId"`
			Prompt    []acpContentBlock `json:"prompt"`
		} `json:"params"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &promptReq); err != nil {
		t.Fatalf("unmarshal prompt request: %v", err)
	}
	if promptReq.ID != 4 || promptReq.Method != "session/prompt" {
		t.Fatalf("unexpected prompt request header: %+v", promptReq)
	}
	if len(promptReq.Params.Prompt) != 3 {
		t.Fatalf("expected 3 prompt blocks, got %d", len(promptReq.Params.Prompt))
	}
	text := promptReq.Params.Prompt[0].Text
	if strings.Contains(text, imgPath) || strings.Contains(text, audPath) {
		t.Fatalf("expected @path replaced, got %q", text)
	}
	if !strings.Contains(text, "[attachment 1: image-1.png]") || !strings.Contains(text, "[attachment 2: audio-2.wav]") {
		t.Fatalf("missing numbered labels in %q", text)
	}
	if !strings.Contains(text, "@/etc/passwd") {
		t.Fatalf("must not rewrite unprovided @path, got %q", text)
	}
	imgBlock := promptReq.Params.Prompt[1]
	if imgBlock.Type != "image" || imgBlock.MimeType != "image/png" || imgBlock.Data != base64.StdEncoding.EncodeToString(imgData) {
		t.Fatalf("unexpected image block: %+v", imgBlock)
	}
	audBlock := promptReq.Params.Prompt[2]
	if audBlock.Type != "audio" || audBlock.MimeType != "audio/wav" || audBlock.Data != base64.StdEncoding.EncodeToString(audData) {
		t.Fatalf("unexpected audio block: %+v", audBlock)
	}
}

func TestPlainACPRejectsBlockedServerEvents(t *testing.T) {
	modes := []string{"server_request", "tool_call", "rpc_error", "wrong_id", "bad_stop", "empty", "exit_nonzero"}
	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			installFakeACP(t, mode)
			err := plainACP(context.Background(), "hello", "", nil, func(StreamEvent) error { return nil })
			if err == nil {
				t.Fatalf("expected error for mode %s", mode)
			}
		})
	}
}

func TestPlainACPCancelKillsProcess(t *testing.T) {
	installFakeACP(t, "hang")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := plainACP(ctx, "hello", "", nil, func(StreamEvent) error { return nil })
	if err == nil {
		t.Fatal("expected error on canceled context")
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("cancel took too long: %v", time.Since(start))
	}
}

func TestPlainACPRejectsInvalidAttachmentPaths(t *testing.T) {
	tempRoot := filepath.Clean(os.TempDir())
	resolvedTempRoot, err := filepath.EvalSymlinks(tempRoot)
	if err != nil {
		resolvedTempRoot = tempRoot
	}

	dir, err := os.MkdirTemp(tempRoot, "openai-chat-attachments-*")
	if err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	defer os.RemoveAll(dir)

	validFile := filepath.Join(dir, "image-1.png")
	if err := os.WriteFile(validFile, []byte("ok"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	symlinkFile := filepath.Join(dir, "image-2.png")
	if err := os.Symlink(validFile, symlinkFile); err != nil {
		t.Fatalf("symlink file: %v", err)
	}
	symlinkDir := filepath.Join(tempRoot, "openai-chat-attachments-symlink-test")
	_ = os.Remove(symlinkDir)
	if err := os.Symlink(dir, symlinkDir); err != nil {
		t.Fatalf("symlink dir: %v", err)
	}
	defer os.Remove(symlinkDir)

	cases := []struct {
		name string
		path string
	}{
		{"empty", ""},
		{"relative", "openai-chat-attachments-abc/image-1.png"},
		{"etc_passwd", "/etc/passwd"},
		{"wrong_prefix", filepath.Join(tempRoot, "other-dir", "image-1.png")},
		{"bad_ext", filepath.Join(dir, "image-1.txt")},
		{"bad_name", filepath.Join(dir, "secret.png")},
		{"traversal", dir + "/../" + filepath.Base(dir) + "/image-1.png"},
		{"symlink_file", symlinkFile},
		{"symlink_dir", filepath.Join(symlinkDir, "image-1.png")},
		{"directory", dir},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, _, err := validateACPAttachmentPath(tc.path, tempRoot, resolvedTempRoot); err == nil {
				t.Fatalf("expected rejection for %s (%q)", tc.name, tc.path)
			}
		})
	}
}
