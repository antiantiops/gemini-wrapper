package gemini_impl

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func writeFakeModelsCLI(t *testing.T, scriptBody string) (cliPath, recordPath string) {
	t.Helper()
	dir := t.TempDir()
	cliPath = filepath.Join(dir, "agy")
	recordPath = filepath.Join(dir, "recorded.txt")
	fullScript := "#!/bin/sh\n" +
		"printf '%s\n' \"$*\" > " + recordPath + "\n" +
		"printf 'HOME=%s\nXDG_CONFIG_HOME=%s\nANTIGRAVITY_CONFIG_DIR=%s\n' \"$HOME\" \"$XDG_CONFIG_HOME\" \"$ANTIGRAVITY_CONFIG_DIR\" >> " + recordPath + "\n" +
		scriptBody
	if err := os.WriteFile(cliPath, []byte(fullScript), 0755); err != nil {
		t.Fatalf("write fake CLI: %v", err)
	}
	return cliPath, recordPath
}

func TestListModels_SuccessParsingJunkDedupeAndProfile(t *testing.T) {
	customHome := t.TempDir()
	customConfig := t.TempDir()
	cliPath, recordPath := writeFakeModelsCLI(t, `cat <<'EOF'
Loading account models...

ID
antigravity-default	Default Sentinel
gemini-4-hydrogen-high	Gemini 4 Hydrogen (High)
gemini-4-hydrogen-xhigh	Gemini 4 Hydrogen (XHigh)
gemini-4-hydrogen-high	Duplicate Hydrogen
-bad-leading-dash	Bad
bad space	Bad Space
bad/slash	Bad Slash
no-tab-chatter
	Missing ID
gemini-4-neon-high	Gemini 4 Neon (High)
claude-opus-5-5-high	Claude Opus 5.5 (High)
model_v1.2_beta	Model v1.2 Beta
EOF
echo "stderr noise" >&2
exit 0
`)
	t.Setenv("ANTIGRAVITY_CLI_COMMAND", cliPath)
	t.Setenv("ANTIGRAVITY_HOME", customHome)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", customConfig)
	t.Setenv("ANTIGRAVITY_WORKDIR", "")

	got := ListModels(context.Background())
	want := []string{
		"gemini-4-hydrogen-high",
		"gemini-4-hydrogen-xhigh",
		"gemini-4-neon-high",
		"claude-opus-5-5-high",
		"model_v1.2_beta",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ListModels() = %v, want %v", got, want)
	}

	recBytes, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatalf("read recorded invocation: %v", err)
	}
	rec := string(recBytes)
	for _, expectedLine := range []string{
		"models",
		"HOME=" + customHome,
		"XDG_CONFIG_HOME=" + customHome,
		"ANTIGRAVITY_CONFIG_DIR=" + customConfig,
	} {
		if !strings.Contains(rec, expectedLine+"\n") {
			t.Fatalf("expected %q in recorded CLI invocation:\n%s", expectedLine, rec)
		}
	}
}

func TestListModels_DefaultProfileEnv(t *testing.T) {
	cliPath, recordPath := writeFakeModelsCLI(t, `printf 'gemini-4-carbon-high	Gemini 4 Carbon (High)
'`)
	t.Setenv("ANTIGRAVITY_CLI_COMMAND", cliPath)
	t.Setenv("ANTIGRAVITY_HOME", "")
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", "")

	got := ListModels(context.Background())
	want := []string{"gemini-4-carbon-high"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ListModels() = %v, want %v", got, want)
	}

	recBytes, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatalf("read recorded invocation: %v", err)
	}
	rec := string(recBytes)
	for _, expectedLine := range []string{
		"HOME=/app",
		"XDG_CONFIG_HOME=/app",
		"ANTIGRAVITY_CONFIG_DIR=/app/.gemini",
	} {
		if !strings.Contains(rec, expectedLine+"\n") {
			t.Fatalf("expected %q in recorded CLI invocation:\n%s", expectedLine, rec)
		}
	}
}

func TestListModels_FailedCommandDropsPartialOutput(t *testing.T) {
	cliPath, _ := writeFakeModelsCLI(t, `printf 'gemini-4-hydrogen-high	Gemini 4 Hydrogen (High)
'
echo "auth failed" >&2
exit 1
`)
	t.Setenv("ANTIGRAVITY_CLI_COMMAND", cliPath)

	if got := ListModels(context.Background()); len(got) != 0 {
		t.Fatalf("ListModels() = %v, want empty on failed command", got)
	}
}

func TestListModels_TruncatedOutputRejected(t *testing.T) {
	cliPath, _ := writeFakeModelsCLI(t, `i=0
while [ "$i" -lt 2000 ]; do
  printf 'model_%04d	Display Model Name Extra Padding %04d\n' "$i" "$i"
  i=$((i + 1))
done
`)
	t.Setenv("ANTIGRAVITY_CLI_COMMAND", cliPath)

	if got := ListModels(context.Background()); len(got) != 0 {
		t.Fatalf("ListModels() = len %d, want empty on truncated output", len(got))
	}
}

func TestListModels_CancelledContextRespectsWaitDelay(t *testing.T) {
	cliPath, _ := writeFakeModelsCLI(t, `sleep 2 & wait`)
	t.Setenv("ANTIGRAVITY_CLI_COMMAND", cliPath)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	start := time.Now()
	got := ListModels(ctx)
	elapsed := time.Since(start)

	if len(got) != 0 {
		t.Fatalf("ListModels() = %v, want empty on cancelled context", got)
	}
	if elapsed >= 1500*time.Millisecond {
		t.Fatalf("ListModels() took %v, want < 1.5s", elapsed)
	}
}
