package gemini_impl

import (
	"reflect"
	"testing"
)

func TestPlainAgentExecutionFlags(t *testing.T) {
	t.Run("disabled preserves existing flags", func(t *testing.T) {
		t.Setenv("ANTIGRAVITY_PLAIN_AGENT", "false")
		t.Setenv("ANTIGRAVITY_SKIP_PERMISSIONS", "true")
		t.Setenv("ANTIGRAVITY_SANDBOX", "false")

		if plainAgentEnabled() {
			t.Fatal("expected plainAgentEnabled() to be false")
		}
		got := appendPlainExecutionFlags([]string{"-p"})
		want := []string{"-p", "--dangerously-skip-permissions"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("enabled appends wrapper flags and never skips permissions", func(t *testing.T) {
		t.Setenv("ANTIGRAVITY_PLAIN_AGENT", "true")
		t.Setenv("ANTIGRAVITY_SKIP_PERMISSIONS", "true")
		t.Setenv("ANTIGRAVITY_SANDBOX", "false")

		if !plainAgentEnabled() {
			t.Fatal("expected plainAgentEnabled() to be true")
		}
		got := appendPlainExecutionFlags([]string{"-p"})
		want := []string{
			"-p",
			"--agent", "wrapper-inference",
			"--no-server",
			"--sandbox",
			"--settings", clientSettings(""),
			"--disable-slash-commands",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})
}

func TestPlainAgentCacheKeyIsolation(t *testing.T) {
	s := &GeminiService{}

	t.Setenv("ANTIGRAVITY_PLAIN_AGENT", "false")
	defaultKey := s.buildCacheKey("hello", "auto")

	t.Setenv("ANTIGRAVITY_PLAIN_AGENT", "true")
	plainKey := s.buildCacheKey("hello", "auto")

	if defaultKey == plainKey {
		t.Fatalf("expected distinct cache keys when plain agent enabled, both were %q", defaultKey)
	}
}
