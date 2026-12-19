package model

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

const adapterChunkBuffer = 2048

// Role 表示发送给模型的消息角色，和主流 Chat Completion 协议保持一致。
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// ContentBlockType 表示多模态消息块类型；当前主路径主要使用文本块。
type ContentBlockType string

const (
	ContentText  ContentBlockType = "text"
	ContentImage ContentBlockType = "image"
)

type MediaKind string

const (
	MediaPath       MediaKind = "path"
	MediaURL        MediaKind = "url"
	MediaAttachment MediaKind = "attachment"
)

// MediaRef 是消息中的大媒体引用。它只保存轻量来源信息，真实 base64 只允许在 provider 请求阶段临时生成。
type MediaRef struct {
	Kind     MediaKind `json:"kind"`
	Path     string    `json:"path,omitempty"`
	URL      string    `json:"url,omitempty"`
	MimeType string    `json:"mime_type,omitempty"`
	Name     string    `json:"name,omitempty"`
	Size     int64     `json:"size,omitempty"`
}

type ResolveMode string

const (
	ResolveAsURL    ResolveMode = "url"
	ResolveAsBase64 ResolveMode = "base64"
)

type ResolvedMedia struct {
	// Missing 表示解析器确认来源已不存在；不携带内容，协议适配时省略该媒体块。
	// 其他读取失败仍通过 error 返回，不能用 Missing 掩盖权限、校验或取消错误。
	Missing  bool
	URL      string
	Base64   string
	MimeType string
	Name     string
	Size     int64
}

// MediaResolver 负责来源读取与结果分类；Missing 不代表模型看过内容，也不改变原始引用。
type MediaResolver interface {
	Resolve(ctx context.Context, ref MediaRef, mode ResolveMode) (ResolvedMedia, error)
}

// ContentBlock 是模型消息的最小内容单元；当前只支持文本和图片。
type ContentBlock struct {
	Type  ContentBlockType `json:"type"`
	Text  string           `json:"text,omitempty"`
	Media *MediaRef        `json:"media,omitempty"`
}

// ToolCall 表示模型请求执行的函数工具调用，Arguments 必须是 JSON 字符串。
type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// Message 是 core 与 provider 之间的统一消息结构，屏蔽 OpenAI/Anthropic 的协议差异。
type Message struct {
	Role        Role           `json:"role"`
	Content     []ContentBlock `json:"content,omitempty"`
	TextContent string         `json:"-"`
	ToolCalls   []ToolCall     `json:"tool_calls,omitempty"`
	ToolCallID  string         `json:"tool_call_id,omitempty"`
}

// NewTextMessage 创建纯文本消息，是 Agent Loop 组装上下文的常用入口。
func NewTextMessage(role Role, text string) Message {
	return Message{
		Role:        role,
		TextContent: text,
		Content:     []ContentBlock{{Type: ContentText, Text: text}},
	}
}

// Text 返回消息中的文本内容，优先使用 TextContent 以避免重复扫描内容块。
func (m Message) Text() string {
	if m.TextContent != "" {
		return m.TextContent
	}
	// 恢复后的纯文本没有缓存；单块正文可直接复用字符串，不必复制整段历史文本。
	if len(m.Content) == 1 && m.Content[0].Type == ContentText {
		return m.Content[0].Text
	}
	var text strings.Builder
	for _, b := range m.Content {
		if b.Type == ContentText {
			if text.Len() > 0 {
				text.WriteByte('\n')
			}
			text.WriteString(b.Text)
		}
	}
	return text.String()
}

// ToolDef 是暴露给模型的工具 schema，来自 internal/tools.Manager。
type ToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// CompletionRequest 是 provider 的统一请求格式，对应设计文档中的 Model Router 输出。
type Invocation struct {
	// SessionScope 是当前会话派生的稳定匿名范围，Adapter 可用于上游会话或缓存路由。
	// 它不是原始 session ID，且不得包含用户内容、路径或凭据。
	SessionScope string `json:"-"`
}

// CompletionRequest 是 Adapter 的完整调用输入；Adapter 不应修改传入值及其引用成员。
type CompletionRequest struct {
	Model      string     `json:"model"`
	Purpose    string     `json:"purpose,omitempty"`
	RequestID  string     `json:"request_id,omitempty"`
	Invocation Invocation `json:"-"`
	System     string     `json:"system,omitempty"`
	// SessionState 是会话压缩后的连续性上下文，由 provider 序列化为内部上下文块。
	SessionState string    `json:"session_state,omitempty"`
	Messages     []Message `json:"messages"`
	Tools        []ToolDef `json:"tools,omitempty"`
	MaxTokens    int       `json:"max_tokens,omitempty"`
	// Temperature 为 nil 时由调用方不发送该参数；非 nil 时（包括 0）必须原样传给 provider。
	// ModelBinding 会把模型配置的 temperature 注入到所有未显式指定的请求。
	Temperature *float64       `json:"temperature,omitempty"`
	Reasoning   map[string]any `json:"reasoning,omitempty"`
}

// Float64Ptr 用于构造需要区分未设置和显式零值的请求数值。
func Float64Ptr(value float64) *float64 {
	return &value
}

// FinishInfo 是 provider 从协议原生响应中透传的结束信息。
// Adapter 只做字段映射，不在这里判断空回复、reasoning-only 等业务语义。
type FinishInfo struct {
	Reason           string `json:"reason,omitempty"`
	Status           string `json:"status,omitempty"`
	NativeReason     string `json:"native_reason,omitempty"`
	IncompleteReason string `json:"incomplete_reason,omitempty"`
	StopSequence     string `json:"stop_sequence,omitempty"`
}

// Chunk 是 provider 流式输出的原子片段；Error 非空时调用方必须停止并按失败处理。
type Chunk struct {
	Content          string      `json:"content,omitempty"`
	ReasoningContent string      `json:"reasoning_content,omitempty"`
	ToolCalls        []ToolCall  `json:"tool_calls,omitempty"`
	Done             bool        `json:"done"`
	Usage            *Usage      `json:"usage,omitempty"`
	Finish           *FinishInfo `json:"finish,omitempty"`
	Error            *ModelError `json:"error,omitempty"`
	// Timing 只在终态 chunk（Done 或 Error）上由 Adapter 填写，记录本次物理请求的真实计时事实。
	Timing *RequestTiming `json:"-"`
}

// RequestTiming 是一次物理模型请求的计时与用途事实：起点紧邻 SDK 发出 HTTP 请求之前，
// 重试等待、限速、参数校验和请求体预处理不计入。FirstToken / LastToken 以 presence 表达缺失，
// 0ms 是合法测量值。
type RequestTiming struct {
	Duration      time.Duration
	FirstToken    time.Duration
	LastToken     time.Duration
	HasFirstToken bool
	HasLastToken  bool
	Purpose       string
}

// Usage 记录一次模型调用的 token 用量，用于 TUI 状态栏和 usage_log。
type Usage struct {
	InputTokens         int `json:"input_tokens"`
	CacheReadTokens     int `json:"cache_read_tokens"`
	CacheCreationTokens int `json:"cache_creation_tokens"`
	OutputTokens        int `json:"output_tokens"`
	TotalTokens         int `json:"total_tokens"`
	// ReasoningTokens 是 provider 输出明细中的隐藏 reasoning token；仅用于判断流式输出是否覆盖完整 output token。
	ReasoningTokens int `json:"reasoning_tokens,omitempty"`
}

// Adapter 抽象具体模型供应商，Agent 只依赖这个接口而不直接依赖 SDK。
type Adapter interface {
	Complete(ctx context.Context, req CompletionRequest) (<-chan Chunk, error)
	EstimateTokens(text string) int
	ContextWindow() int
	MaxOutputTokens() int
}

// ParseToolCallArguments 将模型返回的工具参数 JSON 解为 map；非法 JSON 会显式保留 raw 字段便于排错。
func ParseToolCallArguments(raw string) map[string]any {
	var result map[string]any
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		result = map[string]any{"raw": raw}
	}
	return result
}
