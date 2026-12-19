package agent

import (
	"time"

	"github.com/alanchenchen/suna/internal/model"
)

const eventBuffer = 2048

type EventType int

const (
	EventStream EventType = iota
	EventReasoning
	EventUsage
	EventToolCall
	EventToolResult
	EventStatus
	EventAskUser
	EventGuardConfirm
	EventToolGuard
	EventSkillLoad
	EventSkillReview
	EventSteering
	EventAssistantSaved
	EventUserSaved
)

type EventStatusKind string

const (
	StatusWaitingLLM  EventStatusKind = "waiting_llm"
	StatusLLMRetrying EventStatusKind = "llm_retrying"
	StatusDone        EventStatusKind = "done"
)

type Event struct {
	UserInput *Input
	Type      EventType

	Content string
	Error   bool
	Status  EventStatusKind

	ToolName   string
	ToolCallID string
	ToolParams map[string]any
	ToolIntent string

	ToolResult   string
	ToolError    bool
	ToolMetadata map[string]any
	// ToolDuration 是 Guard 通过后到工具返回的执行段墙钟时间；ToolDurationSet 区分 0ms 与未执行。
	ToolDuration    time.Duration
	ToolDurationSet bool

	SkillName         string
	SkillLoadStatus   string
	SkillReview       string
	SkillReviewStatus string

	Steering *SteeringItem

	Question    string
	Options     []string
	AllowCustom bool
	Reply       chan string

	GuardToolCallID string
	GuardTool       string
	GuardParams     map[string]any
	GuardReadOnly   bool
	GuardDecision   string
	GuardSource     string
	GuardReason     string
	GuardReviewCode string
	GuardReviewMsg  string

	InputTokens            int
	OutputTokens           int
	CacheReadTokens        int
	CacheCreationTokens    int
	ContextTokens          int
	EstimatedContextTokens int
	ContextWindow          int
	// Timing 是本次物理请求的计时事实；nil 表示未测量。
	Timing *model.RequestTiming

	ResumeAvailable bool
	Attempt         int
	DelayMs         int64
	ElapsedMs       int64
	BudgetMs        int64
	ModelError      *model.ModelError
	RunError        *RunError
}
