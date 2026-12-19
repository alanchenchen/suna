package model

import (
	"testing"
	"time"
)

func TestRequestClockTracksFirstAndLastRawOutput(t *testing.T) {
	clock := NewRequestClock()
	clock.Start()
	time.Sleep(2 * time.Millisecond)
	clock.ObserveContent()
	time.Sleep(5 * time.Millisecond)
	clock.ObserveReasoning()
	time.Sleep(2 * time.Millisecond)
	// 控制事件不调用 Observe，因此不会延长 last token。
	timing := clock.Timing(&Usage{OutputTokens: 3})
	if timing == nil || !timing.HasFirstToken || !timing.HasLastToken {
		t.Fatalf("timing = %+v, want first and last token", timing)
	}
	if timing.FirstToken <= 0 || timing.LastToken <= timing.FirstToken {
		t.Fatalf("timing first/last = %s/%s, want last > first", timing.FirstToken, timing.LastToken)
	}
	if timing.Duration <= timing.LastToken {
		t.Fatalf("duration %s should include trailing tail after last token %s", timing.Duration, timing.LastToken)
	}
}

func TestRequestClockDropsLastTokenForHiddenReasoningSummary(t *testing.T) {
	clock := NewRequestClock()
	clock.Start()
	clock.ObserveReasoningSummary()
	timing := clock.Timing(&Usage{OutputTokens: 4, ReasoningTokens: 2})
	if !timing.HasFirstToken || timing.HasLastToken {
		t.Fatalf("timing = %+v, want first token without last token for hidden reasoning", timing)
	}
	// 原始 reasoning 输出出现后，末 token 可测。
	clock.ObserveReasoning()
	timing = clock.Timing(&Usage{OutputTokens: 4, ReasoningTokens: 2})
	if !timing.HasLastToken {
		t.Fatalf("timing = %+v, want last token after raw reasoning output", timing)
	}
}

func TestRequestClockNoStartProducesNoTiming(t *testing.T) {
	clock := NewRequestClock()
	clock.ObserveContent()
	if timing := clock.Timing(nil); timing != nil {
		t.Fatalf("timing = %+v, want nil before Start", timing)
	}
}
