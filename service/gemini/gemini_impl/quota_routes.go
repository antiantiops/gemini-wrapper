package gemini_impl

import (
	"context"
	"errors"
	"time"

	"gemini-wrapper/model"
)

// RunQuotaTurn shares admission across transports backed by this AGY profile.
// Each callback runs its own prompt; only admission is single-flight.
func (s *GeminiService) RunQuotaTurn(name string, run func() error) (err error) {
	finish, blocked := s.quota.begin(name, time.Now())
	if blocked != nil {
		return blocked
	}
	success := false
	defer func() {
		var quota *QuotaError
		errors.As(err, &quota)
		finish(time.Now(), quota, success)
	}()
	err = run()
	success = err == nil
	return err
}

func (s *GeminiService) askOnce(q, name string) (answer string, status *model.GeminiStatus, err error) {
	err = s.RunQuotaTurn(name, func() error {
		answer, status, err = s.askOnceRaw(q, name)
		if err == nil && isQuotaWarning(answer) {
			return quotaFromError(answer, time.Now())
		}
		if err == nil && isJetskiDiagnostic(answer) {
			status, err = jetskiDiagnosticError(answer)
			answer = ""
		}
		return err
	})
	return
}

func (s *GeminiService) stream(ctx context.Context, q, name string, emit func(StreamEvent) error, tools bool, route string) (status *model.GeminiStatus, err error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	err = s.RunQuotaTurn(name, func() error {
		status, err = s.streamRaw(ctx, q, name, emit, tools, route)
		return err
	})
	return
}

func (s *GeminiService) ClientTurn(ctx context.Context, t *ToolSession, q, name string) (answer string, status *model.GeminiStatus, err error) {
	if ctx.Err() != nil {
		return "", nil, ctx.Err()
	}
	err = s.RunQuotaTurn(name, func() error {
		answer, status, err = s.clientTurnRaw(ctx, t, q, name)
		return err
	})
	return
}

func (s *GeminiService) MediaTurn(ctx context.Context, t *ToolSession, q, name string, paths []string, emit func(StreamEvent) error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return s.RunQuotaTurn(name, func() error { return s.mediaTurnRaw(ctx, t, q, name, paths, emit) })
}

// SessionQuotaError classifies a terminal NDJSON event for retained AGY sessions.
func SessionQuotaError(event map[string]any) error {
	if q := quotaResult(event); q != nil {
		return q
	}
	return nil
}
