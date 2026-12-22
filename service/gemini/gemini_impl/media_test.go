package gemini_impl

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const fakeMediaAGY = `#!/usr/bin/env python3
import base64, json, os, pathlib, sys, time, uuid

args = sys.argv[1:]
mode = os.environ.get("MEDIA_TEST_MODE", "eof")
record_path = os.environ["MEDIA_TEST_RECORD"]
config_dir = os.environ["ANTIGRAVITY_CONFIG_DIR"]
sid_file = record_path + ".sid"

def rec(obj):
    with open(record_path, "a", encoding="utf-8") as f:
        f.write(json.dumps(obj) + "\n")

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

if args and args[0] == "acp":
    sid = str(uuid.uuid4())
    pathlib.Path(sid_file).write_text(sid, encoding="utf-8")
    rec({"kind": "acp", "argv": args, "sid": sid, "t": time.time()})
    for line in sys.stdin:
        req = json.loads(line)
        method = req.get("method")
        rid = req.get("id")
        if method == "initialize":
            send({"jsonrpc": "2.0", "id": rid, "result": {"protocolVersion": 1}})
        elif method == "session/new":
            send({"jsonrpc": "2.0", "id": rid, "result": {"sessionId": sid}})
        elif method == "session/set_model":
            send({"jsonrpc": "2.0", "id": rid, "result": {}})
        elif method == "session/prompt":
            blocks = req["params"]["prompt"]
            media = [b for b in blocks if b.get("type") == "image"]
            raw = base64.b64decode(media[0]["data"]) if media else b""
            if mode == "mismatch":
                raw = b"mismatch"
            dst = pathlib.Path(config_dir) / "antigravity-cli" / "brain" / sid / ".user_uploaded" / "uploaded_media_0_123.png"
            dst.parent.mkdir(parents=True, exist_ok=True)
            dst.write_bytes(raw)
            if mode == "delta":
                send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "partial"}}}})
                sys.exit(0)
            if mode == "tool":
                send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {"sessionUpdate": "tool_call"}}})
                sys.exit(0)
            if mode == "stall":
                time.sleep(30)
            sys.exit(0)
else:
    sid = pathlib.Path(sid_file).read_text(encoding="utf-8").strip()
    line = sys.stdin.readline()
    payload = json.loads(line) if line else {}
    rec({"kind": "resume", "argv": args, "stdin": payload, "t": time.time()})
    want_pairs = [
        ("--conversation", sid),
        ("--agent", "wrapper-inference"),
        ("--model", "gemini-helium-high"),
    ]
    ok = ("--sandbox" in args and "--no-server" in args)
    for flag, val in want_pairs:
        if flag not in args:
            ok = False
            continue
        i = args.index(flag)
        if i + 1 >= len(args) or args[i + 1] != val:
            ok = False
    if not ok or payload.get("event") != "user" or payload.get("message", {}).get("role") != "user" or not payload.get("message", {}).get("content"):
        sys.exit(2)
    send({"event": "result", "result": {"status": "SUCCESS", "conversation_id": sid, "response": "resumed ok"}})
`

type mediaLaunchRecord struct {
	Kind  string         `json:"kind"`
	Argv  []string       `json:"argv"`
	SID   string         `json:"sid"`
	Stdin map[string]any `json:"stdin"`
	T     float64        `json:"t"`
}

func installFakeMediaAGY(t *testing.T, mode string) string {
	t.Helper()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config")
	if err := os.MkdirAll(cfg, 0o700); err != nil {
		t.Fatalf("mkdir config: %v", err)
	}
	script := filepath.Join(dir, "fake-agy.py")
	if err := os.WriteFile(script, []byte(fakeMediaAGY), 0o700); err != nil {
		t.Fatalf("write fake agy: %v", err)
	}
	record := filepath.Join(dir, "launches.jsonl")
	t.Setenv("ANTIGRAVITY_CLI_COMMAND", script)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", cfg)
	t.Setenv("ANTIGRAVITY_HOME", dir)
	t.Setenv("MEDIA_TEST_MODE", mode)
	t.Setenv("MEDIA_TEST_RECORD", record)
	return record
}

func readMediaLaunches(t *testing.T, record string) []mediaLaunchRecord {
	t.Helper()
	b, err := os.ReadFile(record)
	if err != nil {
		t.Fatalf("read launches: %v", err)
	}
	var out []mediaLaunchRecord
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if line == "" {
			continue
		}
		var r mediaLaunchRecord
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("unmarshal launch %q: %v", line, err)
		}
		out = append(out, r)
	}
	return out
}

func TestMediaTurnFallbackResume(t *testing.T) {
	record := installFakeMediaAGY(t, "eof")
	img := makeAttachment(t, "image-1.png", []byte("abc"))
	var s GeminiService
	var sess ToolSession
	defer sess.Close()
	var out strings.Builder
	err := s.MediaTurn(context.Background(), &sess, "Describe @"+img, "gemini-helium-high", []string{img}, func(ev StreamEvent) error {
		out.WriteString(ev.Delta)
		return nil
	})
	if err != nil {
		t.Fatalf("MediaTurn failed: %v", err)
	}
	if !strings.Contains(out.String(), "resumed ok") {
		t.Fatalf("unexpected output: %q", out.String())
	}
	launches := readMediaLaunches(t, record)
	if len(launches) != 2 {
		t.Fatalf("expected 2 launches, got %d", len(launches))
	}
	if launches[0].Kind != "acp" || launches[1].Kind != "resume" {
		t.Fatalf("unexpected launch sequence: %+v", launches)
	}
}

func TestMediaTurnNoRetry(t *testing.T) {
	for _, mode := range []string{"mismatch", "delta", "tool"} {
		t.Run(mode, func(t *testing.T) {
			record := installFakeMediaAGY(t, mode)
			img := makeAttachment(t, "image-1.png", []byte("abc"))
			var s GeminiService
			var sess ToolSession
			defer sess.Close()
			err := s.MediaTurn(context.Background(), &sess, "Describe @"+img, "gemini-helium-high", []string{img}, func(StreamEvent) error {
				return nil
			})
			if err == nil {
				t.Fatalf("expected error for mode %s", mode)
			}
			launches := readMediaLaunches(t, record)
			if len(launches) != 1 {
				t.Fatalf("expected 1 launch for mode %s, got %d", mode, len(launches))
			}
		})
	}
}

func TestMediaTurnStallResumesBeforeColdReserve(t *testing.T) {
	record := installFakeMediaAGY(t, "stall")
	img := makeAttachment(t, "image-1.png", []byte("abc"))
	ctx, cancel := context.WithTimeout(context.Background(), 24*time.Second)
	defer cancel()
	var s GeminiService
	var sess ToolSession
	defer sess.Close()
	var out strings.Builder
	start := time.Now()
	err := s.MediaTurn(ctx, &sess, "Describe @"+img, "gemini-helium-high", []string{img}, func(ev StreamEvent) error {
		out.WriteString(ev.Delta)
		return nil
	})
	if err != nil {
		t.Fatalf("MediaTurn stall failed: %v", err)
	}
	if !strings.Contains(out.String(), "resumed ok") {
		t.Fatalf("unexpected output: %q", out.String())
	}
	launches := readMediaLaunches(t, record)
	if len(launches) != 2 {
		t.Fatalf("expected 2 launches, got %d", len(launches))
	}
	if elapsed := time.Since(start); elapsed >= 6*time.Second {
		t.Fatalf("resume took %v, want < 6s (24s deadline, 23s cold reserve)", elapsed)
	}
}
