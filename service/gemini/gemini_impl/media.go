package gemini_impl

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	mediaResumePrompt = "Answer original request using previously attached media. Preserve its output format."
	mediaResumeCold   = 21 * time.Second
)

// MediaToolBudget covers all ingest turns, final generation and any recovery.
func MediaToolBudget(size int) time.Duration {
	if size > ingestLimit {
		return 300 * time.Second
	}
	return 55 * time.Second
}

func mediaSize(paths []string) int {
	var total int64
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil && st.Size() > 0 {
			total += st.Size()
		}
	}
	if total > int64(^uint(0)>>1) {
		return int(^uint(0) >> 1)
	}
	return int(total)
}

func mediaEstimate(key string, cold time.Duration) time.Duration {
	health.Lock()
	defer health.Unlock()
	if h := health.data[key]; h != nil && len(h.times) >= 5 {
		return h.percentile(95)
	}
	return cold
}

func (s *GeminiService) mediaResume(ctx context.Context, t *ToolSession, key, prompt string, remaining time.Duration, emit func(StreamEvent) error) error {
	if !allowed(key, remaining, mediaResumeCold, false) {
		return ErrTransportUnavailable
	}
	t.stop()
	t.plain = true
	if t.dir == "" {
		dir, err := os.MkdirTemp("", "agy-media-*")
		if err != nil {
			return err
		}
		t.dir = dir
	}
	start := time.Now()
	var err error
	defer func() {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		record(key, "media-resume", time.Since(start), err)
		if err != nil {
			t.stop()
		}
	}()
	if err = t.launch(ctx, true); err != nil {
		return err
	}
	msg := map[string]any{
		"event":   "user",
		"message": map[string]string{"role": "user", "content": prompt},
	}
	if err = json.NewEncoder(t.in).Encode(msg); err != nil {
		return err
	}
	answer, _, recvErr := t.receive(ctx, false)
	if recvErr != nil {
		err = recvErr
		return err
	}
	if strings.TrimSpace(answer) == "" {
		err = errUpstream
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	err = emit(StreamEvent{Type: "delta", Delta: answer})
	return err
}

func (s *GeminiService) mediaTurnRaw(ctx context.Context, t *ToolSession, q, name string, paths []string, emit func(StreamEvent) error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if t.attempt >= 2 {
		return ErrTransportUnavailable
	}

	if t.attempt > 0 {
		i := strings.LastIndex(q, "[CORRECTIVE RETRY]")
		if i < 0 || len(q)-i > 4096 {
			return ErrTransportUnavailable
		}
		if !conversationID.MatchString(t.id) || !mediaReady(t.id, paths) {
			return ErrTransportUnavailable
		}
		t.attempt++
		deadline, hasDeadline := ctx.Deadline()
		remaining := parseEnvSeconds("ANTIGRAVITY_CLI_TIMEOUT_SECONDS", 300)
		if hasDeadline {
			remaining = time.Until(deadline)
		}
		resumeKey := keyFor(name, "media-resume", t.size)
		return s.mediaResume(ctx, t, resumeKey, q[i:], remaining, emit)
	}

	timeout := parseEnvSeconds("ANTIGRAVITY_CLI_TIMEOUT_SECONDS", 300)
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	deadline, _ := runCtx.Deadline()
	now := time.Now()
	t.size = mediaSize(paths)
	t.model = name
	t.start = now
	t.plain = true
	t.attempt++

	acpKey := keyFor(name, "acp", t.size)
	coldFirstOutput := 30 * time.Second
	if len(q) > ingestLimit {
		acpKey = keyFor(name, "acp-multi", len(q))
		limit := ingestSize(name, len(q))
		if t.RecoveryOnly {
			limit = ingestChunkSize
		}
		chunks := (len(q) + limit - 1) / limit
		coldFirstOutput += time.Duration(chunks) * 15 * time.Second
	}
	resumeKey := keyFor(name, "media-resume", t.size)
	remaining := time.Until(deadline)
	if !allowed(acpKey, remaining, 0, true) {
		return ErrTransportUnavailable
	}

	acpCtx, acpCancel := context.WithCancel(runCtx)
	defer acpCancel()

	var (
		mu      sync.Mutex
		emitted bool
		emitErr error
		cutOff  bool
		timer   *time.Timer
	)
	reserve := mediaEstimate(resumeKey, mediaResumeCold) + 2*time.Second
	if !t.RecoveryOnly && remaining > reserve && allowed(resumeKey, remaining, mediaResumeCold, false) {
		// Leave room for recovery even when the caller allows long generations.
		wait := min(remaining-reserve, max(5*time.Second, mediaEstimate(acpKey, coldFirstOutput)*3/2))
		slog.Info("media_budget", "remaining_ms", remaining.Milliseconds(), "first_output_ms", wait.Milliseconds(), "reserve_ms", reserve.Milliseconds())
		timer = time.AfterFunc(wait, func() {
			mu.Lock()
			if !emitted {
				cutOff = true
				mu.Unlock()
				acpCancel()
				return
			}
			mu.Unlock()
		})
	}

	wrappedEmit := func(ev StreamEvent) error {
		mu.Lock()
		if cutOff {
			mu.Unlock()
			return context.Canceled
		}
		if !emitted && strings.TrimSpace(ev.Delta) == "" {
			mu.Unlock()
			return nil
		}
		if !emitted {
			emitted = true
			if timer != nil {
				timer.Stop()
			}
		}
		mu.Unlock()
		if err := emit(ev); err != nil {
			mu.Lock()
			emitErr = err
			mu.Unlock()
			return err
		}
		return nil
	}

	var id string
	acpStart := time.Now()
	acpErr := runACPSession(acpCtx, q, name, paths, wrappedEmit, &id, "", t)
	if timer != nil {
		timer.Stop()
	}

	mu.Lock()
	wasEmitted := emitted
	consErr := emitErr
	wasCutOff := cutOff
	mu.Unlock()

	if conversationID.MatchString(id) {
		t.id = id
	}

	if ctx.Err() != nil {
		record(acpKey, "acp", time.Since(acpStart), ctx.Err())
		return ctx.Err()
	}
	if acpErr == nil && !wasEmitted {
		acpErr = errUpstream
	}
	if acpErr == nil {
		record(acpKey, "acp", time.Since(acpStart), nil)
		return nil
	}

	var quota *QuotaError
	if errors.As(acpErr, &quota) {
		return quota
	}
	recErr := acpErr
	if wasCutOff && errors.Is(acpErr, context.Canceled) {
		recErr = context.DeadlineExceeded
	}
	ready := !wasEmitted && consErr == nil && id != "" && mediaReady(id, paths)
	if consErr != nil {
		recErr = context.Canceled
	} else if id != "" && !wasEmitted && !ready {
		recErr = ErrPromptFileViolation
	}
	record(acpKey, "acp", time.Since(acpStart), recErr)

	if consErr != nil {
		return consErr
	}
	if errors.Is(acpErr, ErrPromptFileViolation) {
		return errUpstream
	}
	if wasEmitted {
		return acpErr
	}
	if t.RecoveryOnly || !ready {
		return acpErr
	}

	ClientRecovery(ctx)
	t.attempt++
	if err := s.mediaResume(runCtx, t, resumeKey, mediaResumePrompt, time.Until(deadline), emit); err != nil {
		if errors.Is(err, ErrTransportUnavailable) {
			return acpErr
		}
		return err
	}
	return nil
}
