package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/alanchenchen/suna/internal/protocol"
)

func TestAccumulateDecodeUsesLastAndFirstToken(t *testing.T) {
	first, last := int64(1200), int64(4200)
	decode, output := accumulateDecode(0, 0, protocol.UsageParams{
		OutputTokens: 100,
		FirstTokenMs: &first,
		LastTokenMs:  &last,
	})
	if decode != 3*time.Second || output != 99 {
		t.Fatalf("decode/output = %s/%d, want 3s/99", decode, output)
	}
}

func TestAccumulateDecodeSkipsInvalidTimingButKeepsTokens(t *testing.T) {
	first := int64(5000)
	same := int64(5000)
	tui := &TUI{i18n: newTranslator(LocaleZH), width: 100}
	for _, p := range []protocol.UsageParams{
		{RunID: "run-1", OutputTokens: 10, InputTokens: 100, FirstTokenMs: &first},
		{RunID: "run-1", OutputTokens: 10, FirstTokenMs: &first, LastTokenMs: &same},
		{RunID: "run-1", OutputTokens: 1, FirstTokenMs: func() *int64 { return &first }(), LastTokenMs: func() *int64 { return &same }()},
	} {
		tui.handleUsageNotification(p)
	}
	if tui.turnOutputTok != 21 || tui.turnInputTok != 100 {
		t.Fatalf("turn tokens = %d/%d, want 21/100", tui.turnOutputTok, tui.turnInputTok)
	}
	if _, ok := tui.turnDecodeSpeed(); ok {
		t.Fatalf("speed available without valid timing")
	}
	got := stripANSIForTest(tui.renderChatStatusBar())
	if !strings.Contains(got, "— token/s") {
		t.Fatalf("status bar = %q, want unavailable speed placeholder", got)
	}
}

func TestUsageNotificationAccumulatesWithinSameRunAndIgnoresStaleRun(t *testing.T) {
	first1, last1 := int64(1000), int64(3000)
	first2, last2 := int64(500), int64(2500)
	tui := &TUI{i18n: newTranslator(LocaleZH), width: 100, activeRunID: "run-1"}
	tui.handleUsageNotification(protocol.UsageParams{RunID: "run-1", InputTokens: 100, OutputTokens: 51, CacheReadTokens: 40, FirstTokenMs: &first1, LastTokenMs: &last1})
	tui.handleUsageNotification(protocol.UsageParams{RunID: "run-1", InputTokens: 200, OutputTokens: 41, CacheReadTokens: 60, FirstTokenMs: &first2, LastTokenMs: &last2})
	tui.handleUsageNotification(protocol.UsageParams{RunID: "run-old", InputTokens: 999, OutputTokens: 999, FirstTokenMs: &first1, LastTokenMs: &last1})
	if tui.turnInputTok != 300 || tui.turnOutputTok != 92 || tui.turnCachedTok != 100 {
		t.Fatalf("turn tokens = %d/%d/%d, want 300/92/100", tui.turnInputTok, tui.turnOutputTok, tui.turnCachedTok)
	}
	speed, ok := tui.turnDecodeSpeed()
	if !ok || speed < 22 || speed > 23 {
		t.Fatalf("speed = %.1f ok=%v, want ~22.5 token/s for 90 tokens over 4s", speed, ok)
	}
}

func TestUsageNotificationUsesEstimatedContextOverWindow(t *testing.T) {
	tui := &TUI{}
	tui.handleUsageNotification(protocol.UsageParams{
		RunID:                  "run-1",
		InputTokens:            160000,
		OutputTokens:           120,
		ContextTokens:          160120,
		EstimatedContextTokens: 98000,
		ContextWindow:          1000000,
	})
	if got, want := tui.contextTokens, 98000; got != want {
		t.Fatalf("contextTokens = %d, want estimated %d", got, want)
	}
	if got, want := tui.contextWindow, 1000000; got != want {
		t.Fatalf("contextWindow = %d, want %d", got, want)
	}
}
