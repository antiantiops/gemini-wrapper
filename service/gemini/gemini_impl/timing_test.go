package gemini_impl

import (
	"context"
	"testing"
	"time"
)

func TestClientTimingStagesAreNonoverlappingAndRecoverySticky(t *testing.T) {
	ctx, finish := WithClientTiming(context.Background())
	timing := ctx.Value(clientTimingKey{}).(*clientTiming)

	clientStage(ctx, "startup")
	timing.stageStarted = timing.stageStarted.Add(-time.Millisecond)
	clientStage(ctx, "ingestion")
	timing.stageStarted = timing.stageStarted.Add(-time.Millisecond)
	clientStage(ctx, "inference")
	timing.stageStarted = timing.stageStarted.Add(-time.Millisecond)
	ClientRecovery(ctx)
	timing.stageStarted = timing.stageStarted.Add(-time.Millisecond)
	before := timing.startup
	clientStage(ctx, "startup")
	clientStage(ctx, "") // Nested process launch ends, recovery continues.
	if timing.stage != "recovery" {
		t.Fatal("recovery was interrupted")
	}
	EndClientStage(ctx)
	finish()

	if timing.startup != before || timing.startup < time.Millisecond || timing.ingestion < time.Millisecond || timing.inference < time.Millisecond || timing.recovery < time.Millisecond || timing.stage != "" {
		t.Fatalf("invalid intervals: %+v", timing)
	}
}
