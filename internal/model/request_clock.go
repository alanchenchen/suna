package model

import "time"

// RequestClock 提供一次物理模型请求的共享计时事实，Adapter 只负责声明
// 发请求前 Start、收到原始输出事件时调用 Observe*、流结束时 Timing。
// 控制事件（role-only、message_start、response.created、usage、finish）不属于输出，
// 不应调用 Observe*；合并后的聚合 chunk 也不能补记输出，否则首末 token 会被推迟到流结束。
type RequestClock struct {
	started       time.Time
	startedSet    bool
	firstToken    time.Duration
	lastToken     time.Duration
	hasFirstToken bool
	hasLastToken  bool
	// rawReasoningOutput 记录本次流中是否真正输出过原始 reasoning/thinking；
	// 仅输出 reasoning summary 不覆盖 provider 隐藏的原始 reasoning token。
	rawReasoningOutput bool
}

func NewRequestClock() *RequestClock { return &RequestClock{} }

// Start 紧邻 SDK 发出 HTTP 请求之前调用，避免把限速、校验和预处理算入请求计时。
func (c *RequestClock) Start() {
	if c == nil {
		return
	}
	c.started = time.Now()
	c.startedSet = true
}

// ObserveContent 记录文本、工具参数等模型输出。
func (c *RequestClock) ObserveContent() { c.observe(false) }

// ObserveReasoning 记录原始 reasoning/thinking 输出；它能覆盖 provider 的 reasoning token 区间。
func (c *RequestClock) ObserveReasoning() { c.observe(true) }

// ObserveReasoningSummary 记录 reasoning 摘要输出；它计入首末 token，但不代表隐藏的原始 reasoning 已输出。
func (c *RequestClock) ObserveReasoningSummary() { c.observe(false) }

func (c *RequestClock) observe(rawReasoning bool) {
	if c == nil || !c.startedSet {
		return
	}
	elapsed := time.Since(c.started)
	if !c.hasFirstToken {
		c.firstToken = elapsed
		c.hasFirstToken = true
	}
	c.lastToken = elapsed
	c.hasLastToken = true
	if rawReasoning {
		c.rawReasoningOutput = true
	}
}

// Timing 在 provider 流结束后产出计时事实。provider 返回了 reasoning token 明细，
// 但本次流只输出摘要或完全没有原始 reasoning 时，last_token_ms 不可测，避免用缺失的生成区间计算假速度。
func (c *RequestClock) Timing(usage *Usage) *RequestTiming {
	if c == nil || !c.startedSet {
		return nil
	}
	timing := &RequestTiming{
		Duration:      time.Since(c.started),
		FirstToken:    c.firstToken,
		LastToken:     c.lastToken,
		HasFirstToken: c.hasFirstToken,
		HasLastToken:  c.hasLastToken,
	}
	if usage != nil && usage.ReasoningTokens > 0 && !c.rawReasoningOutput {
		timing.LastToken = 0
		timing.HasLastToken = false
	}
	return timing
}
