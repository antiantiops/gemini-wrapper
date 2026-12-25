package gemini_impl

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestACPMultiTurn(t *testing.T) {
	const fake = `#!/usr/bin/env python3
import sys,json,os,base64
sid='123e4567-e89b-12d3-a456-426614174000'
mode=os.environ['ACP_MODE']
parts=[]
for line in sys.stdin:
 r=json.loads(line); n=r['id']; p=r['params']; result={}
 if n==2: result={'sessionId':sid}
 if n==3: assert p['modelId']=='gemini-4-neon-high'
 if n>=4:
  assert p['sessionId']==sid and r['method']=='session/prompt'
  blocks=p['prompt']; text=blocks[0]['text']
  if n<6:
   assert len(blocks)==1 and len(text.encode())<=131072
   parts.append(text.split('\n',1)[1]); msg='ACK %d/2'%(n-3)
   if mode=='bad': msg='ACK 9/9'
   if mode=='quota': msg='\n⚠ Third-party quota reached. Resets in 19h30m1s.\n'
  else:
   assert n==6 and ''.join(parts)=='界'*50000+'[attachment 1: image-1.png]'
   assert len(blocks)==2 and base64.b64decode(blocks[1]['data'])==b'abc'
   msg='answer only'
  update={'sessionUpdate':'agent_message_chunk','content':{'type':'text','text':msg}}
  if mode=='tool': update={'sessionUpdate':'tool_call'}
  print(json.dumps({'method':'session/update','params':{'sessionId':'other' if mode=='wrong' else sid,'update':update}}))
  result={'stopReason':'cancelled' if mode=='stop' else 'end_turn'}
 print(json.dumps({'id':n,'result':result}),flush=True)
`
	path := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(path, []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTIGRAVITY_CLI_COMMAND", path)
	t.Setenv("ANTIGRAVITY_PLAIN_AGENT", "true")
	img := makeAttachment(t, "image-1.png", []byte("abc"))
	for _, mode := range []string{"ok", "bad", "wrong", "tool", "stop", "quota"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("ACP_MODE", mode)
			var out strings.Builder
			var s GeminiService
			_, err := s.StreamWithFiles(t.Context(), strings.Repeat("界", 50000)+"@"+img, "gemini-4-neon-high", func(e StreamEvent) error { out.WriteString(e.Delta); return nil }, []string{img})
			if mode == "ok" {
				if err != nil || out.String() != "answer only" {
					t.Fatalf("%q %v", out.String(), err)
				}
				return
			}
			if err == nil || out.Len() != 0 {
				t.Fatalf("%q %v", out.String(), err)
			}
			if mode == "quota" {
				var q *QuotaError
				if !errors.As(err, &q) || time.Until(q.RetryAt) < 19*time.Hour {
					t.Fatal(err)
				}
			}
		})
	}
}
func TestThirdPartyWindow(t *testing.T) {
	now := time.Now()
	q := quotaFromError("5-hour third-party usage limit reached. Resets in 47m37s.", now)
	if q == nil || q.RetryAt.Sub(now) != 47*time.Minute+37*time.Second {
		t.Fatal(q)
	}
	if MediaToolBudget(ingestLimit) != 55*time.Second || MediaToolBudget(ingestLimit+1) != 300*time.Second {
		t.Fatal("wrong media budget")
	}
}
