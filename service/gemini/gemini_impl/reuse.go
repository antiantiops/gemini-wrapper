package gemini_impl

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"
)

func (t *ToolSession) ContinuationID(paths []string) string {
	if t == nil || !t.plain || t.attempt != 1 || !t.valid || !conversationID.MatchString(t.id) {
		return ""
	}
	if len(paths) > 0 && !mediaReady(t.id, paths) {
		return ""
	}
	return t.id
}

func (s *GeminiService) ResumeDelta(ctx context.Context, t *ToolSession, id, q, name string, paths []string) (string, error) {
	return s.ResumeWarmDelta(ctx, t, id, q, name, paths, nil)
}

func (s *GeminiService) ResumeWarmDelta(ctx context.Context, t *ToolSession, id, q, name string, paths []string, h *WarmHandle) (string, error) {
	if !conversationID.MatchString(id) || !plainAgentEnabled() || q == "" || len(q) > ingestLimit {
		return "", errors.New("invalid continuation request")
	}
	if t == nil || t.attempt != 0 {
		return "", errors.New("nil tool session")
	}
	if len(paths) > 0 && !mediaReady(id, paths) {
		return "", errors.New("continuation media unavailable")
	}

	w := h.take()
	if w != nil && (!t.KeepWarm || w.id != id || w.model != name || (w.acpNext != 0) != (len(paths) > 0)) {
		w.reset()
		return "", ErrPromptFileViolation
	}
	if w != nil {
		*t = *w
		t.KeepWarm = true
	}

	t.plain = true
	t.id = id
	t.start = time.Now()
	t.model = name
	t.size = len(q)
	t.attempt = 1

	route := "delta-cli"
	if len(paths) > 0 {
		route = "delta-acp"
	}
	if w != nil {
		if len(paths) > 0 {
			route = "warm-acp"
		} else {
			route = "warm-cli"
		}
	}
	key := keyFor(name, route, len(q))
	deadline, _ := ctx.Deadline()
	if !allowed(key, time.Until(deadline), 0, true) {
		return "", ErrTransportUnavailable
	}
	var answer string
	err := s.RunQuotaTurn(name, func() error {
		defer t.detach()
		if len(paths) > 0 {
			var buf strings.Builder
			err := runACPSession(ctx, q, name, nil, func(ev StreamEvent) error { buf.WriteString(ev.Delta); return nil }, nil, id, t)
			answer = buf.String()
			return err
		}

		if w != nil {
			t.bind(ctx)
		} else {
			dir, err := os.MkdirTemp("", "gemini-resume-")
			if err != nil {
				return err
			}
			t.dir = dir
			if err := t.launch(ctx, true); err != nil {
				return err
			}
		}
		clientStage(ctx, "inference")
		if err := t.sendPlainTurn(q); err != nil {
			return err
		}
		var err error
		answer, _, err = t.receive(ctx, false)
		return err
	})
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	record(key, route, time.Since(t.start), err)
	return answer, err
}
