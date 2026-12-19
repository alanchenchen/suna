package model

import (
	"context"
	"fmt"
	"strings"
	"time"
)

const (
	LLMCompactIdleTimeout   = 5 * time.Minute
	LLMGuardReviewTimeout   = 60 * time.Second
	LLMSkillReviewTimeout   = 2 * time.Minute
	LLMMemoryCompactTimeout = 60 * time.Second
)

// ReadStreamTextWithIdle 读取只关心文本结果的 LLM stream，每收到 chunk 后重置空闲计时器。
// 同时返回 provider usage 和 Adapter 提供的计时事实，供旁路调用统一落库。
func ReadStreamTextWithIdle(ctx context.Context, ch <-chan Chunk, timeout time.Duration, timeoutMessage string) (string, *Usage, *RequestTiming, error) {
	if timeout <= 0 {
		return "", nil, nil, fmt.Errorf("LLM stream idle timeout must be positive")
	}
	if timeoutMessage == "" {
		timeoutMessage = fmt.Sprintf("LLM stream idle timeout (%s)", timeout)
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	resetTimer := func() {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(timeout)
	}

	var out strings.Builder
	var usage *Usage
	var timing *RequestTiming
	for {
		select {
		case chunk, ok := <-ch:
			if !ok {
				return out.String(), usage, timing, nil
			}
			resetTimer()
			if chunk.Timing != nil {
				timing = chunk.Timing
			}
			if chunk.Usage != nil {
				usage = chunk.Usage
			}
			if chunk.Error != nil {
				return "", usage, timing, chunk.Error
			}
			out.WriteString(chunk.Content)
			if chunk.Done {
				return out.String(), usage, timing, nil
			}
		case <-timer.C:
			return "", usage, timing, fmt.Errorf("%s", timeoutMessage)
		case <-ctx.Done():
			return "", usage, timing, ctx.Err()
		}
	}
}
