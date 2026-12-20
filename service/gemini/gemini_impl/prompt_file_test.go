package gemini_impl

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStreamClientToolsPromptFileValidation(t *testing.T) {
	t.Setenv("ANTIGRAVITY_CLIENT_PROMPT_FILE", "true")
	dir := t.TempDir()
	command := filepath.Join(dir, "fake-cli")
	script := `#!/usr/bin/env python3
import json
import pathlib
print(json.dumps({"event":"step_update","step_update":{"step_type":"text","text_delta":"discard"}}))

for path in pathlib.Path.cwd().glob("prompt-*.txt"):
    print(json.dumps({"event":"step_update","step_update":{"step_type":"tool","state":"DONE","tool_name":"read_file","tool_info":{"name":"read_file","parameters":{"Path":str(path)},"output":"1 lines, 120380 bytes"}}}))
    print(json.dumps({"event":"result","result":{"status":"SUCCESS","response":"ok"}}))
    break
`

	cases := []struct {
		name    string
		body    string
		wantErr bool
	}{
		{name: "valid prompt file", body: script},
		{name: "wrong sibling path", body: strings.Replace(script, `str(path)`, `str(pathlib.Path.cwd() / "other.txt")`, 1), wantErr: true},
		{name: "run_command instead of read_file", body: strings.Replace(script, `"read_file"`, `"run_command"`, 1), wantErr: true},
		{name: "no read", body: `#!/usr/bin/env python3
import json
print(json.dumps({"event":"result","result":{"status":"SUCCESS","response":"ok"}}))
`, wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(command, []byte(tc.body), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("ANTIGRAVITY_CLI_COMMAND", command)
			var output strings.Builder
			_, err := (&GeminiService{}).StreamClientTools(context.Background(), strings.Repeat("x", 120380), "", func(ev StreamEvent) error {
				output.WriteString(ev.Delta)
				return nil
			})
			if tc.wantErr {
				if !errors.Is(err, ErrPromptFileViolation) {
					t.Fatalf("error = %v, want ErrPromptFileViolation", err)
				}
				if output.Len() != 0 {
					t.Fatalf("output emitted on violation")
				}
			} else if err != nil || output.String() != "ok" {
				t.Fatalf("StreamClientTools error: %v output: %q", err, output.String())
			}
		})
	}
}
