package gemini_impl

import (
	"sync"
	"testing"
	"time"
)

func TestQuotaGateCooldownAndAlias(t *testing.T) {
	g := &quotaGate{}
	now := time.Date(2026, 12, 23, 16, 0, 0, 0, time.UTC)
	finish, blocked := g.begin("gemini-3.8-flash-high", now)
	if blocked != nil {
		t.Fatalf("initial admission blocked: %v", blocked)
	}
	failure := &QuotaError{}
	finish(now, failure, false)
	if !failure.RetryAt.Equal(now.Add(quotaGateInitialBackoff)) {
		t.Fatalf("RetryAt = %v", failure.RetryAt)
	}
	if f, err := g.begin("gemini-flash-high", now.Add(time.Second)); f != nil || err == nil {
		t.Fatal("alias bypassed cooldown")
	}
	if f, err := g.begin("gemini-flash-high", failure.RetryAt); f == nil || err != nil {
		t.Fatalf("deadline probe not admitted: %v", err)
	}
}

func TestQuotaGateLateSuccessCannotEraseFailure(t *testing.T) {
	g := &quotaGate{}
	now := time.Now()
	f1, _ := g.begin("gemini-2.5-pro", now)
	f2, _ := g.begin("gemini-2.5-pro", now)
	f2(now, &QuotaError{}, false)
	f1(now, nil, true)
	if _, err := g.begin("gemini-2.5-pro", now.Add(time.Second)); err == nil {
		t.Fatal("late success erased quota failure")
	}
}

func TestQuotaGateSingleDeadlineProbe(t *testing.T) {
	g := &quotaGate{}
	now := time.Now()
	f, _ := g.begin("gemini-2.5-pro", now)
	failure := &QuotaError{}
	f(now, failure, false)
	deadline := failure.RetryAt
	const n = 32
	var wg sync.WaitGroup
	var mu sync.Mutex
	var admitted int
	finishes := make([]func(time.Time, *QuotaError, bool), 0, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			probe, err := g.begin("gemini-2.5-pro", deadline)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				admitted++
				finishes = append(finishes, probe)
			}
		}()
	}
	wg.Wait()
	if admitted != 1 {
		t.Fatalf("admitted %d probes, want 1", admitted)
	}
	for _, finish := range finishes {
		finish(deadline, nil, true)
	}
}

func TestQuotaGateCancelAndReset(t *testing.T) {
	g := &quotaGate{}
	now := time.Now()
	f, _ := g.begin("sample", now)
	q := &QuotaError{}
	f(now, q, false)
	probe, blocked := g.begin("sample", q.RetryAt)
	if blocked != nil {
		t.Fatal(blocked)
	}
	probe(q.RetryAt, nil, false)
	probe, blocked = g.begin("sample", q.RetryAt)
	if blocked != nil {
		t.Fatalf("canceled probe stuck: %v", blocked)
	}
	probe(q.RetryAt, nil, true)
	for range 2 {
		if _, blocked := g.begin("sample", q.RetryAt); blocked != nil {
			t.Fatalf("success did not clear cooldown: %v", blocked)
		}
	}
}

func TestQuotaGateBackoffBoundedAndHintResets(t *testing.T) {
	g := &quotaGate{}
	now := time.Now()
	for i, want := range []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second, 80 * time.Second, 160 * time.Second, 300 * time.Second, 300 * time.Second} {
		f, err := g.begin("gemini-2.5-pro", now)
		if err != nil {
			t.Fatalf("attempt %d: %v", i, err)
		}
		upstream := &QuotaError{}
		f(now, upstream, false)
		if got := upstream.RetryAt.Sub(now); got != want {
			t.Fatalf("attempt %d backoff %v, want %v", i, got, want)
		}
		now = upstream.RetryAt
	}
}

func TestQuotaGateModelIsolation(t *testing.T) {
	g := &quotaGate{}
	now := time.Now()
	f, _ := g.begin("gemini-2.5-pro", now)
	f(now, &QuotaError{}, false)
	if other, err := g.begin("gemini-2.5-flash", now); other == nil || err != nil {
		t.Fatalf("separate model blocked: %v", err)
	}
}

func TestQuotaResult(t *testing.T) {
	value := map[string]any{"event": "result", "result": map[string]any{"status": "ERROR", "error": map[string]any{"code": 429, "details": []any{map[string]any{"@type": "type.googleapis.com/google.rpc.RetryInfo", "retryDelay": "12s"}}}}}
	if got := quotaResult(value); got == nil || got.RetryAt.IsZero() {
		t.Fatalf("quota response not parsed: %#v", got)
	}
	if got := quotaResult(map[string]any{"event": "result", "result": map[string]any{"status": "OK", "text": "ordinary output"}}); got != nil {
		t.Fatalf("ordinary output marked quota: %#v", got)
	}
}
