package gemini_impl

import (
	"context"
	"log/slog"
	"time"
)

type clientTimingKey struct{}

type clientTiming struct {
	started      time.Time
	stageStarted time.Time
	stage        string
	startup      time.Duration
	ingestion    time.Duration
	inference    time.Duration
	recovery     time.Duration
	recovered    bool
}

// WithClientTiming tracks serial, non-overlapping client-tool transport stages.
// Only the request goroutine updates the clock, never process callbacks.
func WithClientTiming(ctx context.Context) (context.Context, func()) {
	now := time.Now()
	timing := &clientTiming{started: now, stageStarted: now}
	ctx = context.WithValue(ctx, clientTimingKey{}, timing)
	return ctx, func() {
		now := time.Now()
		finishClientStage(timing, now)
		slog.Info("client_timing",
			"startup_ms", float64(timing.startup)/float64(time.Millisecond),
			"ingestion_ms", float64(timing.ingestion)/float64(time.Millisecond),
			"inference_ms", float64(timing.inference)/float64(time.Millisecond),
			"recovery_ms", float64(timing.recovery)/float64(time.Millisecond),
			"elapsed_ms", float64(now.Sub(timing.started))/float64(time.Millisecond),
			"recovery_attempted", timing.recovered,
		)
	}
}

func clientStage(ctx context.Context, stage string) {
	timing, _ := ctx.Value(clientTimingKey{}).(*clientTiming)
	if timing == nil || (timing.recovered && stage != "end") {
		return
	}
	now := time.Now()
	finishClientStage(timing, now)
	if stage == "recovery" {
		timing.recovered = true
	}
	if stage == "end" {
		stage = ""
	}
	timing.stage = stage
	timing.stageStarted = now
}

func ClientRecovery(ctx context.Context) { clientStage(ctx, "recovery") }
func EndClientStage(ctx context.Context) { clientStage(ctx, "end") }

func finishClientStage(timing *clientTiming, now time.Time) {
	duration := now.Sub(timing.stageStarted)
	switch timing.stage {
	case "startup":
		timing.startup += duration
	case "ingestion":
		timing.ingestion += duration
	case "inference":
		timing.inference += duration
	case "recovery":
		timing.recovery += duration
	}
}
