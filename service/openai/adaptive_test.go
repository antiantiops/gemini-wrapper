package openai

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"gemini-wrapper/model"
	"gemini-wrapper/service/gemini/gemini_impl"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAdaptiveClient(t *testing.T) {
	for _, mode := range []string{"correct", "skip", "wrong", "crash", "cancel", "deadline", "resume", "quota", "mask"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "agy")
			count := filepath.Join(dir, "count")
			script := `#!/usr/bin/env python3
import sys,re,json,os,pathlib,time
mode=os.environ['FAKE_MODE'];path,=pathlib.Path.cwd().glob('prompt-*.txt');data=path.read_text();assert path.stat().st_mode&511==384 and path.parent.stat().st_mode&511==448 and 'OpenClaw' not in data
with open(os.environ['FAKE_COUNT'],'a') as c:print(path,file=c)
def emit(e):print(json.dumps(e),flush=True)
def done(v):emit(dict(event='result',result=dict(status='SUCCESS',conversation_id='12345678-1234-4123-8123-123456789abc',response=json.dumps(dict(tool_calls=[dict(name='read_file',arguments=dict(path=v))])))))
value=re.search(r'\[MASK_[A-Za-z0-9]+_MASK\]',data)[0]+'/đường\\dẫn\n"x"'
if '--conversation' in sys.argv:
 assert mode=='resume' and sys.argv[sys.argv.index('--conversation')+1]=='12345678-1234-4123-8123-123456789abc';done(value);sys.exit()
assert '--input-format' in sys.argv and str(path) in json.loads(input())['message']['content']
if mode=='crash':sys.exit(2)
if mode in ('cancel','deadline'):time.sleep(20)
if mode=='quota':emit(dict(event='result',result=dict(status='ERROR',error='quota exhausted')));sys.exit()
for off in ([0,92160] if mode=='skip' else [0,46080,92160]):
 emit(dict(event='step_update',step_update=dict(step_type='tool',tool_name='read_file',state='DONE',tool_info=dict(name='read_file',parameters=dict(Path=str(path) if mode!='wrong' else '/wrong',ByteOffset=off),output='1 lines, %s bytes'%path.stat().st_size))))
if mode=='resume':os.close(0)
done(123)
if mode!='resume':
 q=json.loads(input())['message']['content'];assert len(q)<1500 and 'OpenClaw' not in q and 'CORRECTIVE RETRY' in q;done('[MASK_unknown_MASK]' if mode=='mask' else value)
`
			if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			// This fixture exercises legacy file fallback, not the 100–250 KiB MCP lane.
			t.Setenv("ANTIGRAVITY_PLAIN_AGENT", "false")
			backend := &gemini_impl.GeminiService{}
			name := "test-" + mode + rand.Text()
			payload := strings.Repeat("x", 96000)
			// Open the argv breaker for this model/size bucket with a missing binary.
			t.Setenv("ANTIGRAVITY_CLI_COMMAND", filepath.Join(dir, "missing"))
			for range 3 {
				var session gemini_impl.ToolSession
				_, _, err := backend.ClientTurn(context.Background(), &session, payload, name)
				session.Close()
				if !os.IsNotExist(err) {
					t.Fatalf("expected missing CLI, got %v", err)
				}
			}
			t.Setenv("ANTIGRAVITY_CLI_COMMAND", bin)
			t.Setenv("FAKE_MODE", mode)
			t.Setenv("FAKE_COUNT", count)
			a := NewGeminiAdapter(backend)
			req := model.OpenAIChatCompletionRequest{Model: name, Messages: []model.OpenAIChatMessage{{Role: "user", Content: "OpenClaw " + payload}}, Tools: []model.OpenAITool{{Type: "function", Function: model.OpenAIFunctionDefinition{Name: "read_file", Parameters: map[string]any{"type": "object", "required": []any{"path"}, "properties": map[string]any{"path": map[string]any{"type": "string"}}}}}}}
			limit := 10 * time.Second
			if mode == "deadline" {
				limit = time.Second
			}
			ctx, cancel := context.WithTimeout(context.Background(), limit)
			defer cancel()
			if mode == "cancel" {
				go func() {
					for ctx.Err() == nil {
						if b, e := os.ReadFile(count); e == nil && len(b) > 0 {
							cancel()
							return
						}
						time.Sleep(5 * time.Millisecond)
					}
				}()
			}
			start := time.Now()
			r, err := a.CreateChatCompletionContext(ctx, req)
			if mode == "deadline" && (ctx.Err() != context.DeadlineExceeded || time.Since(start) > 2*time.Second) {
				t.Fatal("deadline not enforced")
			}
			if mode == "cancel" && time.Since(start) > 2*time.Second {
				t.Fatal("slow cancel")
			}
			b, e := os.ReadFile(count)
			if e != nil {
				t.Fatal(e)
			}
			paths := strings.Fields(string(b))
			n := 1
			if mode == "wrong" || mode == "skip" || mode == "resume" {
				n = 2
			}
			if len(paths) != n {
				t.Fatalf("attempts %d want %d, err=%v", len(paths), n, err)
			}
			for _, p := range paths {
				if _, e := os.Stat(p); !os.IsNotExist(e) {
					t.Fatal("leaked prompt")
				}
			}
			if mode != "correct" && mode != "resume" {
				if err == nil {
					t.Fatal("expected error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var args map[string]string
			if json.Unmarshal([]byte(r.Choices[0].Message.ToolCalls[0].Function.Arguments), &args) != nil || args["path"] != "OpenClaw/đường\\dẫn\n\"x\"" {
				t.Fatal("wrong args")
			}
		})
	}
}
func TestSchemaAndPrecision(t *testing.T) {
	for _, v := range []any{nil, false, "0", []any{}} {
		if validateArgumentSchema(v, map[string]any{"enum": []any{float64(0)}}) == nil {
			t.Fatal("enum type")
		}
	}
	c, ok := parseToolCalls(`{"tool_calls":[{"name":"x","arguments":{"id":9007199254740993}}]}`)
	if !ok || !strings.Contains(c[0].Function.Arguments, "9007199254740993") {
		t.Fatal("lost integer")
	}
}
