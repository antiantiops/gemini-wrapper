package gemini_impl

import (
	"context"

	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestAdaptiveHealthCircuitBreaker(t *testing.T) {
	key := keyFor("test-"+t.Name(), "unique", int(time.Now().UnixNano()%100000)+1)
	for range 3 {
		record(key, "unique", time.Millisecond, io.ErrUnexpectedEOF)
	}
	if allowed(key, time.Hour, 0, false) {
		t.Fatal("circuit breaker allowed request after three failures")
	}
}

func TestAdaptiveHealthPromptViolationsDoNotTripBreaker(t *testing.T) {
	key := keyFor("test-"+t.Name(), "unique", int(time.Now().UnixNano()%100000)+1)
	for range 3 {
		record(key, "unique", time.Millisecond, ErrPromptFileViolation)
	}
	if !allowed(key, time.Hour, 0, false) {
		t.Fatal("native prompt violations tripped circuit breaker")
	}
}

func TestAdaptiveHealthP95AfterFiveSuccesses(t *testing.T) {
	key := keyFor("test-"+t.Name(), "unique", int(time.Now().UnixNano()%100000)+1)
	for _, elapsed := range []time.Duration{time.Second, 2 * time.Second, 3 * time.Second, 4 * time.Second, 5 * time.Second} {
		record(key, "unique", elapsed, nil)
	}
	if allowed(key, 6*time.Second, 0, false) {
		t.Fatal("allowed request at p95 plus one-second safety margin")
	}
	if !allowed(key, 6*time.Second+time.Nanosecond, 0, false) {
		t.Fatal("rejected request above p95 plus one-second safety margin")
	}
}

func TestDenseRoundTrip(t *testing.T) {
	q := "␤" + strings.Repeat("x", 4095) + strings.Repeat("đường\r\n\\\"🧪<&>", 65536)
	packed, marker := packLines(q)
	if strings.ReplaceAll(packed, marker, "\n") != q {
		t.Fatal("dense round trip lost bytes")
	}
}
func TestFileFallbackBudget(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 55*time.Second)
	defer cancel()
	t.Setenv("TMPDIR", t.TempDir()+"/absent")
	var sess ToolSession
	defer sess.Close()
	q := strings.Repeat("x", 1<<20)
	backend := GeminiService{}
	for _, want := range []error{ErrTransportRetry, ErrTransportUnavailable, ErrTransportUnavailable} {
		_, _, err := backend.ClientTurn(ctx, &sess, q, t.Name())
		if !errors.Is(err, want) {
			t.Fatalf("got %v want %v", err, want)
		}
	}
	if sess.attempt != 2 {
		t.Fatal("retry budget exceeded")
	}
}
