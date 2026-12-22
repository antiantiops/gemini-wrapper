package gemini_impl

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"gemini-wrapper/model"
)

func TestParseGeminiOutputParsesLastJSONObject(t *testing.T) {
	out := "log line\n{\"response\":\"hello\"}\n"
	resp, ok := parseGeminiOutput(out)
	if !ok {
		t.Fatal("expected parse success")
	}
	if resp.Response != "hello" {
		t.Fatalf("unexpected response: %q", resp.Response)
	}
}

func TestParseGeminiOutputParsesFencedJSON(t *testing.T) {
	out := "some heading\n```json\n{\"response\":\"from fence\"}\n```\n"
	resp, ok := parseGeminiOutput(out)
	if !ok {
		t.Fatal("expected parse success")
	}
	if resp.Response != "from fence" {
		t.Fatalf("unexpected response: %q", resp.Response)
	}
}

func TestParseGeminiOutputParsesEscapedJSONBlob(t *testing.T) {
	out := "\"{\\\"response\\\":\\\"escaped\\\"}\""
	resp, ok := parseGeminiOutput(out)
	if !ok {
		t.Fatal("expected parse success")
	}
	if resp.Response != "escaped" {
		t.Fatalf("unexpected response: %q", resp.Response)
	}
}

func TestParseGeminiOutputFailsForMalformedPayload(t *testing.T) {
	out := "not-json at all"
	_, ok := parseGeminiOutput(out)
	if ok {
		t.Fatal("expected parse failure")
	}
}

func TestExtractFencedJSONReturnsLastJSONFence(t *testing.T) {
	out := "```json\n{\"response\":\"first\"}\n```\ntext\n```json\n{\"response\":\"last\"}\n```"
	fenced, ok := extractFencedJSON(out)
	if !ok {
		t.Fatal("expected fenced JSON")
	}
	if fenced != "{\"response\":\"last\"}" {
		t.Fatalf("unexpected fenced JSON: %q", fenced)
	}
}

func TestParseFallbackModelsBracketSyntax(t *testing.T) {
	got := parseFallbackModels("[gemini-2.5-flash, gemini-3.1-lite-flash]")
	want := []string{"gemini-2.5-flash", "gemini-3.1-lite-flash"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected fallback models: got=%v want=%v", got, want)
	}
}

func TestParseFallbackModelsCommaSyntaxWithQuotesAndDedup(t *testing.T) {
	got := parseFallbackModels(" 'gemini-2.5-flash' , \"gemini-2.5-flash\" , gemini-2.5-pro ")
	want := []string{"gemini-2.5-flash", "gemini-2.5-pro"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected fallback models: got=%v want=%v", got, want)
	}
}

func TestBuildAttemptModelsSkipsDuplicatePrimary(t *testing.T) {
	svc := &GeminiService{fallbackModels: []string{"gemini-2.5-flash", "gemini-2.5-pro", "gemini-2.5-pro"}}
	got := svc.buildAttemptModels("gemini-2.5-flash")
	want := []string{"gemini-2.5-flash", "gemini-2.5-pro"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected attempt models: got=%v want=%v", got, want)
	}
}

func TestResolveModelName(t *testing.T) {
	cases := []struct {
		name         string
		input        string
		want         string
		wantHasModel bool
	}{
		{"empty omits model", "", "", false},
		{"sentinel omits model", defaultModelSentinel, "", false},
		{"exact display name", "Claude Opus 4.6 (Thinking)", "Claude Opus 4.6 (Thinking)", true},
		{"case-insensitive display name", "claude opus 4.6 (thinking)", "Claude Opus 4.6 (Thinking)", true},
		{"alias", "claude-opus-4.6", "Claude Opus 4.6 (Thinking)", true},
		{"alias gpt-oss", "gpt-oss", "GPT-OSS 120B (Medium)", true},
		{"alias gemini-3.8-flash-high", "gemini-3.8-flash-high", "Gemini 3.8 Flash (High)", true},
		{"alias gemini-flash-high", "gemini-flash-high", "Gemini 3.8 Flash (High)", true},
		{"alias gemini-flash", "gemini-flash", "Gemini 3.8 Flash (Medium)", true},
		{"unknown forwarded as-is", "totally-made-up", "totally-made-up", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, hasModel := resolveModelName(tc.input)
			if hasModel != tc.wantHasModel || got != tc.want {
				t.Fatalf("resolveModelName(%q) = (%q, %v), want (%q, %v)", tc.input, got, hasModel, tc.want, tc.wantHasModel)
			}
		})
	}
}

func TestBuildCacheKeyIncludesModel(t *testing.T) {
	svc := &GeminiService{}
	k1 := svc.buildCacheKey("hello", "gemini-a")
	k2 := svc.buildCacheKey("hello", "gemini-b")
	if k1 == k2 {
		t.Fatal("expected different cache keys for different models")
	}
}

func TestCacheSetGetAndExpire(t *testing.T) {
	svc := &GeminiService{
		cacheEnabled: true,
		cacheTTL:     20 * time.Millisecond,
		cacheMaxSize: 10,
		cache:        map[string]cacheEntry{},
	}

	key := svc.buildCacheKey("q", "m")
	svc.diskCacheEnabled = true
	svc.diskCachePath = filepath.Join(t.TempDir(), "cache.db")
	if err := svc.initDiskCache(); err != nil {
		t.Fatal(err)
	}
	defer svc.diskDB.Close()
	svc.setDiskCached(key, "jetski: no output produced", nil, time.Now().Add(time.Minute))
	if _, _, ok := svc.getCached(key); ok {
		t.Fatal("served stale CLI error from disk")
	}
	status := &model.GeminiStatus{HTTPStatus: 429, Model: "gemini-x"}
	svc.setCached(key, "answer", status)

	gotAnswer, gotStatus, ok := svc.getCached(key)
	if !ok || gotAnswer != "answer" || gotStatus == nil || gotStatus.Model != "gemini-x" {
		t.Fatalf("unexpected cache hit: ok=%v answer=%q status=%#v", ok, gotAnswer, gotStatus)
	}

	// Ensure cache status is a copy, not the original pointer.
	status.Model = "changed"
	_, gotStatusAgain, ok := svc.getCached(key)
	if !ok || gotStatusAgain.Model != "gemini-x" {
		t.Fatalf("expected cached status to be immutable copy, got %#v", gotStatusAgain)
	}

	time.Sleep(30 * time.Millisecond)
	if _, _, ok := svc.getCached(key); ok {
		t.Fatal("expected expired cache entry")
	}
}

func TestSetCachedRespectsMaxSize(t *testing.T) {
	svc := &GeminiService{
		cacheEnabled: true,
		cacheTTL:     time.Minute,
		cacheMaxSize: 1,
		cache:        map[string]cacheEntry{},
	}

	svc.setCached("k1", "a1", nil)
	svc.setCached("k2", "a2", nil)
	if len(svc.cache) > 1 {
		t.Fatalf("expected cache size <= 1, got %d", len(svc.cache))
	}
}

func TestParseEnvBoolDefaultsAndTruthy(t *testing.T) {
	t.Setenv("CACHE_BOOL_TEST", "")
	if !parseEnvBool("CACHE_BOOL_TEST", true) {
		t.Fatal("expected default true")
	}
	t.Setenv("CACHE_BOOL_TEST", "yes")
	if !parseEnvBool("CACHE_BOOL_TEST", false) {
		t.Fatal("expected truthy value to be true")
	}
}

func TestDiskCacheReadThrough(t *testing.T) {
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "gemini-cache.db")

	svcWriter := &GeminiService{
		cacheEnabled:     true,
		cacheTTL:         time.Minute,
		cacheMaxSize:     100,
		cache:            map[string]cacheEntry{},
		diskCacheEnabled: true,
		diskCachePath:    dbPath,
		dedupeEnabled:    false,
	}
	if err := svcWriter.initDiskCache(); err != nil {
		t.Fatalf("initDiskCache writer failed: %v", err)
	}

	key := svcWriter.buildCacheKey("disk question", "gemini-2.5-flash")
	svcWriter.setCached(key, "disk-answer", &model.GeminiStatus{Model: "gemini-2.5-flash"})
	if err := svcWriter.diskDB.Close(); err != nil {
		t.Fatalf("close writer db failed: %v", err)
	}

	svcReader := &GeminiService{
		cacheEnabled:     true,
		cacheTTL:         time.Minute,
		cacheMaxSize:     100,
		cache:            map[string]cacheEntry{},
		diskCacheEnabled: true,
		diskCachePath:    dbPath,
		dedupeEnabled:    false,
	}
	if err := svcReader.initDiskCache(); err != nil {
		t.Fatalf("initDiskCache reader failed: %v", err)
	}
	defer svcReader.diskDB.Close()

	answer, status, ok := svcReader.getCached(key)
	if !ok || answer != "disk-answer" || status == nil || status.Model != "gemini-2.5-flash" {
		t.Fatalf("unexpected disk cache read-through: ok=%v answer=%q status=%#v", ok, answer, status)
	}
	if len(svcReader.cache) != 1 {
		t.Fatalf("expected memory cache repopulated from disk, size=%d", len(svcReader.cache))
	}
}

func TestJetskiDiagnosticHandlingAndCachePoisoning(t *testing.T) {
	// Fresh detection + sanitized 502 status
	if !isJetskiDiagnostic("  jetski: no output produced; command auto-denied") {
		t.Fatal("expected trimmed jetski prefix to be detected")
	}
	if isJetskiDiagnostic("The model said: jetski: no output produced") {
		t.Fatal("expected model prose mentioning jetski not to match")
	}
	if isJetskiDiagnostic(`{"answer":"jetski: no output produced"}`) {
		t.Fatal("expected JSON payload not to match")
	}

	permStatus, permErr := jetskiDiagnosticError("jetski: no output produced: command rm -rf / was auto-denied")
	if permErr == nil || permStatus == nil || permStatus.HTTPStatus != 502 || permStatus.Code != "agy_permission_denied" {
		t.Fatalf("unexpected permission denied error: status=%#v err=%v", permStatus, permErr)
	}
	if permStatus.Message != "AGY command was auto-denied" {
		t.Fatalf("expected sanitized message, got %q", permStatus.Message)
	}

	genStatus, genErr := jetskiDiagnosticError("jetski: no output produced: internal timeout xyz")
	if genErr == nil || genStatus == nil || genStatus.HTTPStatus != 502 || genStatus.Code != "agy_error" {
		t.Fatalf("unexpected generic AGY error: status=%#v err=%v", genStatus, genErr)
	}
	if genStatus.Message != "AGY returned no output" {
		t.Fatalf("expected sanitized generic message, got %q", genStatus.Message)
	}

	// Poisoned memory cache ignored and not written by setCached
	svc := &GeminiService{
		cacheEnabled: true,
		cacheTTL:     time.Minute,
		cacheMaxSize: 10,
		cache:        map[string]cacheEntry{},
	}
	key := svc.buildCacheKey("q", "m")
	svc.diskCacheEnabled = true
	svc.diskCachePath = filepath.Join(t.TempDir(), "cache.db")
	if err := svc.initDiskCache(); err != nil {
		t.Fatal(err)
	}
	defer svc.diskDB.Close()
	svc.setDiskCached(key, "jetski: no output produced", nil, time.Now().Add(time.Minute))
	if _, _, ok := svc.getCached(key); ok {
		t.Fatal("served stale CLI error from disk")
	}
	svc.setCached(key, "jetski: no output produced", nil)
	if len(svc.cache) != 0 {
		t.Fatalf("expected setCached to reject jetski diagnostic, size=%d", len(svc.cache))
	}
	svc.cache[key] = cacheEntry{
		answer:    "  jetski: no output produced: auto-denied",
		expiresAt: time.Now().Add(time.Minute),
	}
	if _, _, ok := svc.getCached(key); ok {
		t.Fatal("expected getCached to ignore poisoned memory entry")
	}
	if len(svc.cache) != 0 {
		t.Fatalf("expected poisoned entry evicted from memory cache, size=%d", len(svc.cache))
	}

	// End-to-end Ask ignores poisoned cache, returns 502 error, does not cache error
	fakeCLI := filepath.Join(t.TempDir(), "fake-agy")
	script := "#!/bin/sh\necho 'jetski: no output produced: command auto-denied'\n"
	if err := os.WriteFile(fakeCLI, []byte(script), 0700); err != nil {
		t.Fatalf("write fake CLI failed: %v", err)
	}
	t.Setenv("ANTIGRAVITY_CLI_COMMAND", fakeCLI)
	svc.cache[key] = cacheEntry{
		answer:    "jetski: no output produced: cached",
		expiresAt: time.Now().Add(time.Minute),
	}
	_, status, err := svc.Ask("q", "m")
	if err == nil || status == nil || status.HTTPStatus != 502 || status.Code != "agy_permission_denied" {
		t.Fatalf("expected Ask to return 502 agy_permission_denied, got status=%#v err=%v", status, err)
	}
	if len(svc.cache) != 0 {
		t.Fatalf("expected Ask not to cache error result, size=%d", len(svc.cache))
	}
}
