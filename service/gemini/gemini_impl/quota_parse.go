package gemini_impl

import (
	"encoding/json"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	quotaDiagnosticRE  = regexp.MustCompile(`(?i)\b(?:http(?:/\d(?:\.\d)?)?\s+(?:status\s+)?429|status(?: code)?[: ]+429|429 too many requests|ratelimitexceeded)\b`)
	quotaExplicitRE    = regexp.MustCompile(`(?i)\b(?:quota\s+(?:is\s+)?(?:exhausted|exceeded)|resource_exhausted|third-party quota reached|5-hour third-party usage limit reached)\b`)
	quotaStatusRE      = regexp.MustCompile(`(?i)^(?:429|resource_exhausted)$`)
	quotaKeyNormalizer = strings.NewReplacer("_", "", "-", "")
	durationRE         = regexp.MustCompile(`^(\d+(?:\.\d+)?)s$`)
	quotaResetRE       = regexp.MustCompile(`(?i)\bResets in ([0-9hms]+)\b`)
)

// ACP can deliver a quota warning as an ordinary text chunk followed by end_turn.
func isQuotaWarning(text string) bool {
	text = strings.TrimSpace(text)
	return strings.HasPrefix(text, "⚠ Third-party quota reached.") || strings.HasPrefix(text, "⚠ 5-hour third-party usage limit reached.")
}

// quotaFromError extracts explicit quota and retry diagnostics from an upstream
// error payload. It deliberately does not inspect arbitrary success prose.
func quotaFromError(payload any, now time.Time) *QuotaError {
	root, ok := quotaObject(payload)
	if !ok {
		return nil
	}
	q := &QuotaError{}
	found := false
	var visit func(any, int)
	visit = func(v any, depth int) {
		if depth > 8 {
			return
		}
		switch x := v.(type) {
		case json.RawMessage:
			var decoded any
			if json.Unmarshal(x, &decoded) == nil {
				visit(decoded, depth+1)
			}
		case string:
			if quotaExplicitRE.MatchString(x) || quotaDiagnosticRE.MatchString(x) {
				found = true
				if match := quotaResetRE.FindStringSubmatch(x); len(match) == 2 {
					if d, err := time.ParseDuration(match[1]); err == nil && d > 0 && d <= 24*time.Hour {
						setLater(q, now.Add(d))
					}
				}
			}
		case map[string]any:
			if isRetryInfo(x) {
				if t, ok := retryDelay(firstPresent(x, "retryDelay", "retry_delay"), now); ok {
					setLater(q, t)
				}
			}
			for k, value := range x {
				key := strings.ToLower(quotaKeyNormalizer.Replace(k))
				switch key {
				case "code", "type", "status", "httpstatus", "httpstatuscode":
					if quotaCode(value) {
						found = true
					}
				case "message", "error", "reason", "description":
					if s, ok := value.(string); ok && quotaExplicitRE.MatchString(s) {
						found = true
					}
				case "retryafter":
					if t, ok := retryAfter(value, now); ok {
						setLater(q, t)
					}
				case "retryinfo":
					if m, ok := value.(map[string]any); ok {
						if t, ok := retryDelay(firstPresent(m, "retryDelay", "retry_delay"), now); ok {
							setLater(q, t)
						}
					}
				case "quotaresettime":
					if s, ok := value.(string); ok {
						if t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(s)); err == nil && t.After(now) {
							setLater(q, t)
						}
					}
				case "quotaresetdelay":
					if t, ok := retryDelay(value, now); ok {
						setLater(q, t)
					}
				}
				if key != "response" && key != "content" && key != "prompt" {
					visit(value, depth+1)
				}
			}
		case []any:
			for _, item := range x {
				visit(item, depth+1)
			}
		}
	}
	visit(root, 0)
	if !found {
		return nil
	}
	return q
}

// quotaResult recognizes only terminal AGY result events; ordinary result text
// and non-error statuses are not quota signals.
func quotaResult(event map[string]any) *QuotaError {
	result, _ := event["result"].(map[string]any)
	state := strings.TrimSpace(stringValue(result["status"]))
	if event["event"] != "result" || !strings.EqualFold(state, "ERROR") && !strings.EqualFold(state, "FAILED") {
		return nil
	}
	return quotaFromError(result, time.Now())
}

func isRetryInfo(m map[string]any) bool {
	t := strings.TrimSpace(stringValue(m["@type"]))
	return strings.HasSuffix(t, "google.rpc.RetryInfo")
}

func firstPresent(m map[string]any, keys ...string) any {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return v
		}
	}
	return nil
}

func quotaObject(v any) (any, bool) {
	switch x := v.(type) {
	case error:
		if x == nil {
			return nil, false
		}
		return map[string]any{"message": x.Error()}, true
	case string:
		var obj map[string]any
		if json.Unmarshal([]byte(x), &obj) == nil && obj != nil {
			return obj, true
		}
		return map[string]any{"message": x}, true
	case json.RawMessage:
		var decoded any
		if json.Unmarshal(x, &decoded) == nil {
			return decoded, true
		}
	case map[string]any:
		return x, true
	}
	return nil, false
}

func quotaCode(v any) bool {
	switch x := v.(type) {
	case float64:
		return x == http.StatusTooManyRequests
	case int:
		return x == http.StatusTooManyRequests
	case json.Number:
		n, err := x.Int64()
		return err == nil && n == http.StatusTooManyRequests
	case string:
		return quotaStatusRE.MatchString(strings.TrimSpace(x))
	}
	return false
}

func retryAfter(v any, now time.Time) (time.Time, bool) {
	s, ok := v.(string)
	if !ok {
		if n, ok := numericSeconds(v); ok {
			return addSeconds(now, n)
		}
		return time.Time{}, false
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	if n, err := strconv.ParseFloat(s, 64); err == nil {
		return addSeconds(now, n)
	}
	t, err := http.ParseTime(s)
	return t, err == nil && t.After(now)
}

func retryDelay(v any, now time.Time) (time.Time, bool) {
	switch x := v.(type) {
	case string:
		m := durationRE.FindStringSubmatch(strings.TrimSpace(x))
		if m == nil {
			return time.Time{}, false
		}
		n, err := strconv.ParseFloat(m[1], 64)
		if err != nil {
			return time.Time{}, false
		}
		return addSeconds(now, n)
	case map[string]any:
		var sec, nanos float64
		if sv, ok := x["seconds"]; ok {
			n, ok := numericSeconds(sv)
			if !ok || n < 0 {
				return time.Time{}, false
			}
			sec = n
		}
		if nv, ok := x["nanos"]; ok {
			n, ok := numericSeconds(nv)
			if !ok || n < 0 || n >= 1e9 {
				return time.Time{}, false
			}
			nanos = n
		}
		return addSeconds(now, sec+nanos/1e9)
	}
	return time.Time{}, false
}

func numericSeconds(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case json.Number:
		n, err := x.Float64()
		return n, err == nil
	case string:
		n, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return n, err == nil
	}
	return 0, false
}

func addSeconds(now time.Time, seconds float64) (time.Time, bool) {
	const maxSeconds = float64(math.MaxInt64/int64(time.Second)) - 1
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds <= 0 || seconds > maxSeconds {
		return time.Time{}, false
	}
	d := time.Duration(seconds * float64(time.Second))
	if d <= 0 {
		return time.Time{}, false
	}
	return now.Add(d), true
}

func setLater(q *QuotaError, t time.Time) {
	if t.After(q.RetryAt) {
		q.RetryAt = t
	}
}

func stringValue(v any) string {
	s, _ := v.(string)
	return s
}
