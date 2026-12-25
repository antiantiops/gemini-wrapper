package gemini_impl

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlainChunksSingleProcessAndBadAck(t *testing.T) {
	for _, bad := range []bool{false, true} {
		t.Run(map[bool]string{false: "ok", true: "bad_ack"}[bad], func(t *testing.T) {
			dir := t.TempDir()
			counter := filepath.Join(dir, "launches")
			capture := filepath.Join(dir, "capture")
			bin := filepath.Join(dir, "agy")
			script := `#!/usr/bin/env python3
import json,os,re,sys
with open(os.environ['FAKE_COUNT'],'a') as f: f.write('x')
for line in sys.stdin:
 m=json.loads(line)['message']['content']
 if m.startswith('Data segment '):
  a,b=map(int,re.search(r'Data segment (\d+)/(\d+)',m).groups())
  with open(os.environ['FAKE_CAPTURE'],'a') as f: f.write(m.split('\n',1)[1])
  ack='ACK %d/%d'%(a,b)
  if os.environ.get('FAKE_BAD')=='1': ack='NOPE'
  print(json.dumps({'event':'result','result':{'status':'SUCCESS','conversation_id':'12345678-1234-4123-8123-123456789abc','response':ack}}),flush=True)
 else:
  print(json.dumps({'event':'result','result':{'status':'SUCCESS','conversation_id':'12345678-1234-4123-8123-123456789abc','response':'FINAL'}}),flush=True)
`
			if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("ANTIGRAVITY_CLI_COMMAND", bin)
			t.Setenv("FAKE_COUNT", counter)
			t.Setenv("FAKE_CAPTURE", capture)
			if bad {
				t.Setenv("FAKE_BAD", "1")
			} else {
				t.Setenv("FAKE_BAD", "0")
			}
			data := strings.Repeat("x", ingestLimit-4096-1) + "🙂" + strings.Repeat("y", ingestLimit+100)
			path := filepath.Join(dir, "prompt.txt")
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			s := &ToolSession{dir: dir, path: path, plain: true, size: len(data), model: "test"}
			defer s.stop()
			answer, _, err := s.receivePlainChunks(context.Background(), []byte(data))
			if bad {
				if err == nil || answer != "" {
					t.Fatalf("bad ACK accepted: answer=%q err=%v", answer, err)
				}
			} else if err != nil || answer != "FINAL" {
				t.Fatalf("answer=%q err=%v", answer, err)
			}
			count, e := os.ReadFile(counter)
			if e != nil || strings.Count(string(count), "x") != 1 {
				t.Fatalf("launch count=%q err=%v", count, e)
			}
			if !bad {
				got, e := os.ReadFile(capture)
				if e != nil || string(got) != data {
					t.Fatalf("segments did not reconstruct input: bytes=%d err=%v", len(got), e)
				}
			}
		})
	}
}
