package gemini_impl

import (
	"fmt"
	"sync"
	"time"
)

const (
	quotaGateMaxModels      = 1024
	quotaGateAbandonAfter   = 30 * time.Minute
	quotaGateInitialBackoff = 5 * time.Second
	quotaGateMaxBackoff     = 5 * time.Minute
)

// QuotaError reports a sanitized quota block and its next permitted retry time.
type QuotaError struct {
	RetryAt time.Time
}

func (e *QuotaError) Error() string {
	if e == nil || e.RetryAt.IsZero() {
		return "quota temporarily unavailable"
	}
	return fmt.Sprintf("quota temporarily unavailable; retry after %s", e.RetryAt.UTC().Format(time.RFC3339))
}

type quotaGate struct {
	mu      sync.Mutex
	entries map[string]*quotaGateEntry
}

type quotaGateEntry struct {
	retryAt          time.Time
	missingHintCount uint
	probe            bool
}

// begin holds the lock only for admission and completion, never during I/O.
func (g *quotaGate) begin(name string, now time.Time) (func(time.Time, *QuotaError, bool), *QuotaError) {
	key, _ := resolveModelName(name)
	g.mu.Lock()
	entry := g.entries[key]
	if entry != nil {
		if now.Before(entry.retryAt) || entry.probe {
			retryAt := entry.retryAt
			if !retryAt.After(now) {
				retryAt = now.Add(time.Second)
			}
			g.mu.Unlock()
			return nil, &QuotaError{RetryAt: retryAt}
		}
		entry.probe = true
	} else if len(g.entries) >= quotaGateMaxModels {
		for k, e := range g.entries {
			if !e.probe && now.Sub(e.retryAt) >= quotaGateAbandonAfter {
				delete(g.entries, k)
			}
		}
		if len(g.entries) >= quotaGateMaxModels {
			g.mu.Unlock()
			return nil, &QuotaError{RetryAt: now.Add(quotaGateInitialBackoff)}
		}
	}
	g.mu.Unlock()
	return func(now time.Time, upstream *QuotaError, success bool) {
		g.mu.Lock()
		defer g.mu.Unlock()
		current := g.entries[key]
		if upstream == nil {
			if entry != nil && current == entry {
				entry.probe = false
				if success && !entry.retryAt.After(now) {
					delete(g.entries, key)
				}
			}
			return
		}
		if current == nil {
			current = &quotaGateEntry{}
			if g.entries == nil {
				g.entries = make(map[string]*quotaGateEntry)
			}
			if len(g.entries) < quotaGateMaxModels {
				g.entries[key] = current
			}
		}
		if entry != nil && current == entry {
			current.probe = false
		}
		retryAt := upstream.RetryAt
		if !retryAt.After(now) {
			if current.retryAt.IsZero() || entry == current || (!current.probe && !current.retryAt.After(now)) {
				d := quotaGateInitialBackoff << min(current.missingHintCount, 6)
				current.missingHintCount = min(current.missingHintCount+1, 6)
				retryAt = now.Add(min(d, quotaGateMaxBackoff))
			} else {
				retryAt = current.retryAt
			}
		} else if entry == current || current.retryAt.IsZero() {
			current.missingHintCount = 0
		}
		if retryAt.After(current.retryAt) {
			current.retryAt = retryAt
		}
		upstream.RetryAt = current.retryAt
	}, nil
}

// RetryAfter returns an HTTP Retry-After delay in whole seconds, rounded up.
func (e *QuotaError) RetryAfter(now time.Time) string {
	if e == nil || e.RetryAt.IsZero() {
		return ""
	}
	d := e.RetryAt.Sub(now)
	seconds := d / time.Second
	if d%time.Second > 0 {
		seconds++
	}
	return fmt.Sprint(max(1, int64(seconds)))
}

func (g *quotaGate) tracked(name string) bool {
	key, _ := resolveModelName(name)
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.entries[key] != nil
}
