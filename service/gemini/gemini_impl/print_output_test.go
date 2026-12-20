package gemini_impl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAskOncePrintOutput(t *testing.T) {
	scriptPath := filepath.Join(t.TempDir(), "fake-cli.sh")
	script := `#!/bin/sh
if [ "$3" != "--model" ] || [ "$4" != "gemini-4-hydrogen-high" ]; then
  printf 'unexpected args: %s %s\n' "$3" "$4" >&2
  exit 2
fi
printf '%s' "$FAKE_CLI_OUT"
`
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake cli: %v", err)
	}

	t.Setenv("ANTIGRAVITY_CLI_COMMAND", scriptPath)
	t.Setenv("ANTIGRAVITY_WORKDIR", t.TempDir())
	svc := &GeminiService{}
	log, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	prev := os.Stdout
	os.Stdout = log
	defer func() { os.Stdout = prev }()

	for _, tc := range []struct {
		name    string
		out     string
		wantErr bool
	}{
		{name: "plain_text", out: "Chào bạn"},
		{name: "raw_json", out: `{"class":"ok"}`},
		{name: "error_json", out: `{"error":{"code":500,"message":"upstream"}}`, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FAKE_CLI_OUT", tc.out)
			got, status, err := svc.askOnce("hi", "gemini-4-hydrogen-high")
			if tc.wantErr {
				if err == nil || status == nil || status.HTTPStatus != 500 {
					t.Fatalf("expected upstream 500, got status=%v err=%v", status, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("askOnce(%q) unexpected error: %v", tc.out, err)
			}
			if got != tc.out {
				t.Fatalf("askOnce(%q) = %q, want %q", tc.out, got, tc.out)
			}
		})
	}
	output, err := os.ReadFile(log.Name())
	if err != nil || strings.Contains(string(output), "Warning:") {
		t.Fatalf("unexpected log %q, read error: %v", output, err)
	}
}
