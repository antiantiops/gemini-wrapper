package gemini_impl

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseAgyStreamEventExtractsTextDelta(t *testing.T) {
	event, err := parseAgyStreamEvent([]byte(`{"event":"step_update","step_update":{"state":"ACTIVE","step_type":"agent_response","text_delta":"hello"}}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if event.Type != "step_update" || event.Delta != "hello" {
		t.Fatalf("unexpected event: %#v", event)
	}
}

func TestParseAgyStreamEventIgnoresMetadata(t *testing.T) {
	event, err := parseAgyStreamEvent([]byte(`{"event":"init","init":{"cwd":"/app"}}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if event.Delta != "" {
		t.Fatalf("unexpected delta: %q", event.Delta)
	}
}

func TestParseAgyStreamEventRejectsMalformedJSON(t *testing.T) {
	if _, err := parseAgyStreamEvent([]byte(`not-json`)); err == nil {
		t.Fatal("expected error")
	}
}

func TestStreamLargePromptUsesAtFileAndCleansUp(t *testing.T) {
	baseDir := t.TempDir()
	promptTmpDir := filepath.Join(baseDir, "tmp")
	if err := os.MkdirAll(promptTmpDir, 0o700); err != nil {
		t.Fatalf("mkdir tmp: %v", err)
	}
	fakeAgy := filepath.Join(baseDir, "agy")
	script := `#!/bin/sh
set -eu
printf '%s' "$2" > "$FAKE_AGY_ARG_FILE"
case "$2" in
  @*)
    cat "${2#@}" > "$FAKE_AGY_CONTENT_FILE"
    ;;
esac
if [ "${FAKE_AGY_FAIL:-0}" = "1" ]; then
  echo "boom" >&2
  exit 1
fi
printf '%s\n' '{"event":"step_update","step_update":{"state":"ACTIVE","step_type":"agent_response","text_delta":"ok-delta"}}'
`
	if err := os.WriteFile(fakeAgy, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake agy: %v", err)
	}

	largePrompt := strings.Repeat("a", 130*1024) + "\nEND_TAIL_MARKER"
	svc := &GeminiService{}

	setupEnv := func(t *testing.T, fail string) (string, string) {
		t.Helper()
		subDir := t.TempDir()
		argFile := filepath.Join(subDir, "arg.txt")
		contentFile := filepath.Join(subDir, "content.txt")
		t.Setenv("TMPDIR", promptTmpDir)
		t.Setenv("ANTIGRAVITY_CLI_COMMAND", fakeAgy)
		t.Setenv("ANTIGRAVITY_HOME", subDir)
		t.Setenv("ANTIGRAVITY_CONFIG_DIR", subDir)
		t.Setenv("ANTIGRAVITY_WORKDIR", subDir)
		t.Setenv("FAKE_AGY_ARG_FILE", argFile)
		t.Setenv("FAKE_AGY_CONTENT_FILE", contentFile)
		t.Setenv("FAKE_AGY_FAIL", fail)
		return argFile, contentFile
	}

	t.Run("success", func(t *testing.T) {
		argFile, contentFile := setupEnv(t, "0")
		var deltas []string
		_, err := svc.Stream(context.Background(), largePrompt, "", func(ev StreamEvent) error {
			if ev.Delta != "" {
				deltas = append(deltas, ev.Delta)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("Stream returned error: %v", err)
		}
		if len(deltas) != 1 || deltas[0] != "ok-delta" {
			t.Fatalf("unexpected deltas: %#v", deltas)
		}
		argBytes, err := os.ReadFile(argFile)
		if err != nil {
			t.Fatalf("read argFile: %v", err)
		}
		arg := string(argBytes)
		if !strings.HasPrefix(arg, "@") {
			t.Fatalf("expected @file arg, got %q", arg)
		}
		promptPath := strings.TrimPrefix(arg, "@")
		gotPrompt, err := os.ReadFile(contentFile)
		if err != nil {
			t.Fatalf("read contentFile: %v", err)
		}
		if !bytes.Equal(gotPrompt, []byte(largePrompt)) {
			t.Fatalf("prompt mismatch: got %d bytes, want %d bytes", len(gotPrompt), len(largePrompt))
		}
		if _, err := os.Stat(promptPath); !os.IsNotExist(err) {
			t.Fatalf("expected temp file %q removed, stat err=%v", promptPath, err)
		}
	})

	t.Run("error_cleanup", func(t *testing.T) {
		argFile, _ := setupEnv(t, "1")
		_, err := svc.Stream(context.Background(), largePrompt, "", func(ev StreamEvent) error {
			return nil
		})
		if err == nil {
			t.Fatal("expected error on failing agy")
		}
		argBytes, err := os.ReadFile(argFile)
		if err != nil {
			t.Fatalf("read argFile: %v", err)
		}
		arg := string(argBytes)
		if !strings.HasPrefix(arg, "@") {
			t.Fatalf("expected @file arg, got %q", arg)
		}
		promptPath := strings.TrimPrefix(arg, "@")
		if _, err := os.Stat(promptPath); !os.IsNotExist(err) {
			t.Fatalf("expected temp file %q removed after error, stat err=%v", promptPath, err)
		}
	})
}

func TestStreamLargeClientPromptUsesMCP(t *testing.T) {
	dir := t.TempDir()
	cli := filepath.Join(dir, "agy")
	input := filepath.Join(dir, "prompt.txt")
	prompt := strings.Repeat("Tiếng Việt \"quoted\"\r\n", 8000) + "END_TAIL_MARKER"
	if err := os.WriteFile(input, []byte(prompt), 0600); err != nil {
		t.Fatal(err)
	}
	script := `#!/usr/bin/env python3
import json, os, pathlib, subprocess, sys
args=sys.argv[1:]
assert len(args[args.index('--print')+1]) < 4096
assert '--sandbox' in args and '--no-server' in args and '--dangerously-skip-permissions' not in args
cfg=json.loads(pathlib.Path('.agents/mcp_config.json').read_text())['mcpServers']
assert len(cfg)==1
name,server=next(iter(cfg.items()))
settings=json.loads(args[args.index('--settings')+1])
assert settings['permissions']['allow']==['mcp('+name+'/read_chunk)']
assert 'read_file(*)' in settings['permissions']['deny']
assert server['tools']['read_chunk']['eager'] is True
p=subprocess.Popen([server['command'],*server['args']],stdin=subprocess.PIPE,stdout=subprocess.PIPE,text=True)
def rpc(method,params):
    p.stdin.write(json.dumps({'jsonrpc':'2.0','id':1,'method':method,'params':params})+'\n');p.stdin.flush()
    return json.loads(p.stdout.readline())
rpc('initialize',{'protocolVersion':'2024-11-05'})
assert rpc('tools/list',{})['result']['tools'][0]['name']=='read_chunk'
for bad in [{'index':-1},{'index':True},{'index':1000000},{'index':0,'path':'/tmp/foo'}]:
    assert 'error' in rpc('tools/call',{'name':'read_chunk','arguments':bad})
expected=pathlib.Path(os.environ['FAKE_AGY_INPUT']).read_bytes().decode()
actual='';i=0
while len(actual)<len(expected):
    if os.environ.get('FAKE_AGY_MISSING') and i==1:break
    result=rpc('tools/call',{'name':'read_chunk','arguments':{'index':i}})['result']['content'][0]['text']
    assert len(result.encode())<=8192
    actual+=result
    tool='mcp_'+name+'_read_chunk'
    for state in ['ACTIVE','DONE']:
        info={'name':tool,'parameters':{'index':i}}
        if state=='DONE':info['output']=result
        print(json.dumps({'event':'step_update','step_update':{'step_type':'tool','tool_name':tool,'tool_info':info,'state':state,'step_index':i+1}}),flush=True)
    i+=1
p.stdin.close();p.wait(timeout=5)
if not os.environ.get('FAKE_AGY_MISSING'):assert actual==expected
print(json.dumps({'event':'step_update','step_update':{'step_type':'agent_response','text_delta':'INTERMEDIATE'}}))
print(json.dumps({'event':'result','result':{'status':'SUCCESS','response':'OK'}}))
`
	if err := os.WriteFile(cli, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTIGRAVITY_CLI_COMMAND", cli)
	t.Setenv("ANTIGRAVITY_WORKDIR", dir)
	t.Setenv("ANTIGRAVITY_HOME", dir)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", dir)
	t.Setenv("ANTIGRAVITY_SKIP_PERMISSIONS", "true")
	t.Setenv("FAKE_AGY_INPUT", input)
	for _, missing := range []bool{false, true} {
		if missing {
			t.Setenv("FAKE_AGY_MISSING", "1")
		}
		var answer strings.Builder
		_, err := (&GeminiService{}).StreamClientTools(context.Background(), prompt, "", func(ev StreamEvent) error { answer.WriteString(ev.Delta); return nil })
		if missing {
			if err == nil || answer.Len() != 0 {
				t.Fatalf("incomplete MCP accepted: %q %v", answer.String(), err)
			}
		} else if err != nil || answer.String() != "OK" {
			t.Fatalf("unexpected MCP result: %q %v", answer.String(), err)
		}
	}
}

func TestStreamTerminalResponseFallback(t *testing.T) {
	for _, delta := range []string{"", "OK"} {
		t.Run(delta, func(t *testing.T) {
			cli := filepath.Join(t.TempDir(), "agy")
			script := `#!/bin/sh
if [ "$FAKE_DELTA" = OK ]; then printf '%s\n' '{"event":"step_update","step_update":{"step_type":"agent_response","text_delta":"OK"}}'; fi
printf '%s\n' '{"event":"result","result":{"status":"SUCCESS","response":"OK"}}'
`
			if err := os.WriteFile(cli, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("ANTIGRAVITY_CLI_COMMAND", cli)
			t.Setenv("FAKE_DELTA", delta)
			var text strings.Builder
			_, err := (&GeminiService{}).Stream(context.Background(), "test", "", func(e StreamEvent) error { text.WriteString(e.Delta); return nil })
			if err != nil || text.String() != "OK" {
				t.Fatalf("text=%q err=%v", text.String(), err)
			}
		})
	}
}
