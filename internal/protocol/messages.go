package protocol

import "time"

type RuntimeHelloParams struct {
	// Transport 由 JSON-RPC transport 层注入并覆盖客户端输入，用于 runtime.hello 返回真实承载方式。
	Transport string `json:"transport,omitempty"`
	// Client 是第三方 UI/插件的自描述信息，只用于诊断。
	Client RuntimeClient `json:"client,omitempty"`
}

type RuntimeClient struct {
	Name    string `json:"name,omitempty"`
	Version string `json:"version,omitempty"`
	Type    string `json:"type,omitempty"`
}

type RuntimeHelloResult struct {
	RuntimeVersion string         `json:"runtime_version"`
	Transport      string         `json:"transport"`
	Catalog        RuntimeCatalog `json:"catalog"`
	// ContentSources 声明 agent.sendMessage 支持的内容来源。
	ContentSources map[string]bool `json:"content_sources"`
	// Limits 暴露协议层稳定限制，例如 tool result 截断阈值。
	Limits map[string]int `json:"limits,omitempty"`
	// Metadata 预留给未来非关键诊断字段；客户端不应依赖其存在。
	Metadata map[string]interface{} `json:"metadata,omitempty"`
}

type SendMessageParams struct {
	ClientMsgID string `json:"client_msg_id,omitempty"`
	// Parts 是唯一输入载体；纯文本也必须作为 text part 传入，避免回到旧的 content string 分支。
	Parts []MessagePart `json:"parts,omitempty"`
}

type SteerParams struct {
	RunID       string        `json:"run_id"`
	ClientMsgID string        `json:"client_msg_id"`
	Parts       []MessagePart `json:"parts"`
}

type SteerRemoveParams struct {
	RunID string `json:"run_id"`
	ID    string `json:"id"`
}

type SteeringState string

const (
	SteeringQueued   SteeringState = "queued"
	SteeringApplied  SteeringState = "applied"
	SteeringRemoved  SteeringState = "removed"
	SteeringRejected SteeringState = "rejected"
)

type SteeringMessage struct {
	// SessionID 标识事件所属 session，供多 session 并存的客户端区分事件归属。
	SessionID   string        `json:"session_id,omitempty"`
	ID          string        `json:"id"`
	RunID       string        `json:"run_id"`
	ClientMsgID string        `json:"client_msg_id,omitempty"`
	State       SteeringState `json:"state"`
	Sequence    uint64        `json:"sequence"`
	CanControl  bool          `json:"can_control"`
	Parts       []MessagePart `json:"parts,omitempty"`
}

type SteerResult struct {
	Message SteeringMessage `json:"message"`
}

type AgentDeltaKind string

const (
	AgentDeltaAssistant AgentDeltaKind = "assistant"
	AgentDeltaReasoning AgentDeltaKind = "reasoning"
)

type AgentDeltaParams struct {
	// SessionID 标识事件所属 session，供多 session 并存的客户端区分事件归属。
	SessionID string         `json:"session_id,omitempty"`
	RunID     string         `json:"run_id,omitempty"`
	Kind      AgentDeltaKind `json:"kind"`
	Content   string         `json:"content"`
}

type AgentRunState string

const (
	AgentRunRunning    AgentRunState = "running"
	AgentRunRetrying   AgentRunState = "retrying"
	AgentRunCancelling AgentRunState = "cancelling"
	AgentRunDone       AgentRunState = "done"
	AgentRunFailed     AgentRunState = "failed"
	AgentRunCancelled  AgentRunState = "cancelled"
)

type AgentRunPhase string

const (
	AgentRunPhaseModel   AgentRunPhase = "model"
	AgentRunPhaseTool    AgentRunPhase = "tool"
	AgentRunPhaseCompact AgentRunPhase = "compact"
	AgentRunPhaseGuard   AgentRunPhase = "guard"
	AgentRunPhaseAsk     AgentRunPhase = "ask"
	AgentRunPhaseSkill   AgentRunPhase = "skill"
)

type ModelErrorKind string

const (
	ModelErrorUnknown   ModelErrorKind = "unknown"
	ModelErrorHTTP      ModelErrorKind = "http"
	ModelErrorNetwork   ModelErrorKind = "network"
	ModelErrorCancelled ModelErrorKind = "cancelled"
	ModelErrorInternal  ModelErrorKind = "internal"
)

type ModelError struct {
	Kind       ModelErrorKind `json:"kind"`
	Message    string         `json:"message"`
	StatusCode int            `json:"status_code,omitempty"`
	Code       string         `json:"code,omitempty"`
	Type       string         `json:"type,omitempty"`
	Provider   string         `json:"provider,omitempty"`
	Model      string         `json:"model,omitempty"`
}

type RunErrorKind string

const (
	RunErrorNoModelConfigured       RunErrorKind = "no_model_configured"
	RunErrorSessionModelUnavailable RunErrorKind = "session_model_unavailable"
)

// RunError 表示模型请求开始前无法满足的运行前置条件。
// UI/SDK 应只根据 Kind 分支，并使用 ModelRef 作为展示或恢复上下文。
type RunError struct {
	Kind     RunErrorKind `json:"kind"`
	ModelRef string       `json:"model_ref,omitempty"`
}

type AgentRunParams struct {
	// SessionID 标识事件所属 session，供多 session 并存的客户端区分事件归属。
	SessionID string        `json:"session_id,omitempty"`
	RunID     string        `json:"run_id,omitempty"`
	State     AgentRunState `json:"state"`
	Phase     AgentRunPhase `json:"phase,omitempty"`
	// CanControl 表示接收该通知的 client 是否拥有当前 run 的控制权。
	CanControl bool `json:"can_control"`

	Message string `json:"message,omitempty"`

	Attempt   int   `json:"attempt,omitempty"`
	DelayMs   int64 `json:"delay_ms,omitempty"`
	ElapsedMs int64 `json:"elapsed_ms,omitempty"`
	BudgetMs  int64 `json:"budget_ms,omitempty"`
	// DurationMs 只在 run 终态出现，是整个 run 的墙钟时间（从 run 创建起算）；nil 表示缺失。
	DurationMs *int64 `json:"duration_ms,omitempty"`

	Error           *ModelError `json:"error,omitempty"`
	RunError        *RunError   `json:"run_error,omitempty"`
	ResumeAvailable bool        `json:"resume_available,omitempty"`
}

type UserMessageParams struct {
	SessionID   string        `json:"session_id,omitempty"`
	RunID       string        `json:"run_id,omitempty"`
	MessageID   string        `json:"message_id,omitempty"`
	ClientMsgID string        `json:"client_msg_id,omitempty"`
	Parts       []MessagePart `json:"parts,omitempty"`
}

type SessionStateParams struct {
	Session SessionInfo `json:"session"`
}

type SessionStatus string

const (
	SessionStatusIdle       SessionStatus = "idle"
	SessionStatusRunning    SessionStatus = "running"
	SessionStatusWaiting    SessionStatus = "waiting"
	SessionStatusCompacting SessionStatus = "compacting"
)

type SessionInfo struct {
	ID             string        `json:"id"`
	Title          string        `json:"title,omitempty"`
	CWD            string        `json:"cwd"`
	ModelRef       string        `json:"model_ref,omitempty"`
	MessageCount   int           `json:"message_count"`
	CreatedAt      string        `json:"created_at"`
	UpdatedAt      string        `json:"updated_at"`
	LastAttachedAt string        `json:"last_attached_at,omitempty"`
	Status         SessionStatus `json:"status"`
	ClientCount    int           `json:"client_count"`
}

type SessionListParams struct {
	CWD        string `json:"cwd,omitempty"`
	ActiveOnly bool   `json:"active_only,omitempty"`
}

type SessionListResult struct {
	Sessions []SessionInfo `json:"sessions"`
}

type SessionCreateParams struct {
	CWD   string `json:"cwd"`
	Title string `json:"title,omitempty"`
}

type SessionAttachParams struct {
	SessionID string `json:"session_id"`
	// RequireActive 只用于 Join Active 的陈旧 UI 防护；Resume/普通 attach 必须保持 false。
	RequireActive bool `json:"require_active"`
}

type SessionUpdateParams struct {
	SessionID string  `json:"session_id"`
	Title     *string `json:"title,omitempty"`
	ModelRef  *string `json:"model_ref,omitempty"`
}

type SessionDeleteParams struct {
	SessionID string `json:"session_id"`
}

type SessionDeleteResult struct {
	Deleted bool `json:"deleted"`
}

// SessionDeletedParams 只携带被删除的 session ID；客户端本地已有缓存，按 ID 移除即可。
type SessionDeletedParams struct {
	SessionID string `json:"session_id"`
}

type SnapshotMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	// Parts 给出结构化文本与图片块，客户端无需解析 Content 字符串。
	// 只有含图片的消息携带；无 Parts 时渲染 Content 文本。
	Parts         []MessagePart       `json:"parts,omitempty"`
	ToolCalls     []SnapshotToolCall  `json:"tool_calls,omitempty"`
	ToolCallID    string              `json:"tool_call_id,omitempty"`
	ToolStatus    string              `json:"tool_status,omitempty"`
	ObservedTools []SnapshotToolLabel `json:"observed_tools,omitempty"`
	Truncated     bool                `json:"truncated,omitempty"`
}

// SnapshotToolLabel 仅描述已压缩历史的工具事实，不携带观察全文或已删除的参数和结果。
// 条目按消息内顺序定位；展示 key 由 TUI 临时生成，不冒充原生调用 ID。
type SnapshotToolLabel struct {
	Name   string `json:"name"`
	Intent string `json:"intent,omitempty"`
	Status string `json:"status,omitempty"`
}

type SnapshotToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Intent    string `json:"intent,omitempty"`
}

type RunWaitingType string

const (
	RunWaitingAsk   RunWaitingType = "ask"
	RunWaitingGuard RunWaitingType = "guard"
)

type CurrentRunView struct {
	// RunID 标识当前活跃运行；客户端可用它避免迟到快照重新激活已终态的 run。
	RunID           string         `json:"run_id,omitempty"`
	State           AgentRunState  `json:"state,omitempty"`
	Status          SessionStatus  `json:"status"`
	Phase           AgentRunPhase  `json:"phase,omitempty"`
	AssistantBuffer string         `json:"assistant_buffer,omitempty"`
	ReasoningBuffer string         `json:"reasoning_buffer,omitempty"`
	WaitingType     RunWaitingType `json:"waiting_type,omitempty"`
	CanControl      bool           `json:"can_control"`
	// ElapsedMs 是 attach 时刻当前 run 已运行的时长，供客户端恢复本地计时起点。
	ElapsedMs       int64             `json:"elapsed_ms,omitempty"`
	PendingSteering []SteeringMessage `json:"pending_steering,omitempty"`
	// PendingAsks / PendingGuards 是 attach 时仍未回复的交互，按当前连接计算 can_reply。
	// 客户端按 id 幂等恢复卡片，不能把它当成新的交互重复创建。
	PendingAsks   []AskUserParams      `json:"pending_asks,omitempty"`
	PendingGuards []GuardConfirmParams `json:"pending_guards,omitempty"`
}

type SessionSnapshot struct {
	Session    SessionInfo       `json:"session"`
	Messages   []SnapshotMessage `json:"messages,omitempty"`
	Compacted  bool              `json:"compacted,omitempty"`
	Compact    *CompactState     `json:"compact,omitempty"`
	CurrentRun *CurrentRunView   `json:"current_run,omitempty"`
}

type UsageParams struct {
	// SessionID 标识事件所属 session，供多 session 并存的客户端区分事件归属。
	SessionID              string `json:"session_id,omitempty"`
	RunID                  string `json:"run_id,omitempty"`
	InputTokens            int    `json:"input_tokens"`
	OutputTokens           int    `json:"output_tokens"`
	CacheReadTokens        int    `json:"cache_read_tokens,omitempty"`
	CacheCreationTokens    int    `json:"cache_creation_tokens,omitempty"`
	ContextTokens          int    `json:"context_tokens,omitempty"`
	EstimatedContextTokens int    `json:"estimated_context_tokens,omitempty"`
	ContextWindow          int    `json:"context_window,omitempty"`
	// DurationMs / FirstTokenMs / LastTokenMs 是请求计时事实；nil 表示未测量，0 是有效测量值。
	// 起点紧邻发出 HTTP 请求之前；首末 token 只统计原始模型输出事件，不含 usage/finish 等控制事件。
	DurationMs   *int64 `json:"duration_ms,omitempty"`
	FirstTokenMs *int64 `json:"first_token_ms,omitempty"`
	LastTokenMs  *int64 `json:"last_token_ms,omitempty"`
}

type ToolStartParams struct {
	// SessionID 标识事件所属 session，供多 session 并存的客户端区分事件归属。
	SessionID string         `json:"session_id,omitempty"`
	RunID     string         `json:"run_id,omitempty"`
	ID        string         `json:"id"`
	Tool      string         `json:"tool"`
	Params    map[string]any `json:"params"`
	Intent    string         `json:"intent,omitempty"`
}

type ToolEndParams struct {
	// SessionID 标识事件所属 session，供多 session 并存的客户端区分事件归属。
	SessionID       string `json:"session_id,omitempty"`
	RunID           string `json:"run_id,omitempty"`
	ID              string `json:"id"`
	Tool            string `json:"tool"`
	Result          string `json:"result"`
	Error           bool   `json:"error,omitempty"`
	ResultTruncated bool   `json:"result_truncated,omitempty"`
	ResultBytes     int    `json:"result_bytes,omitempty"`
	// DurationMs 是 Guard 通过后到工具返回的执行段墙钟时间，不含审批等待；nil 表示未执行（如 Guard 拒绝）。
	DurationMs *int64         `json:"duration_ms,omitempty"`
	Metadata   map[string]any `json:"metadata,omitempty"`
}

type ToolGuardParams struct {
	// SessionID 标识事件所属 session，供多 session 并存的客户端区分事件归属。
	SessionID     string `json:"session_id,omitempty"`
	RunID         string `json:"run_id,omitempty"`
	ToolCallID    string `json:"tool_call_id"`
	Tool          string `json:"tool"`
	ReadOnly      bool   `json:"readonly"`
	Decision      string `json:"decision"`
	Source        string `json:"source"`
	Reason        string `json:"reason,omitempty"`
	ReviewCode    string `json:"review_code,omitempty"`
	ReviewMessage string `json:"review_message,omitempty"`
}

type AskUserParams struct {
	Question    string   `json:"question"`
	Options     []string `json:"options,omitempty"`
	ID          string   `json:"id"`
	SessionID   string   `json:"session_id,omitempty"`
	CanReply    bool     `json:"can_reply"`
	AllowCustom bool     `json:"allow_custom"`
}

type GuardConfirmParams struct {
	ID            string         `json:"id"`
	ToolCallID    string         `json:"tool_call_id,omitempty"`
	Tool          string         `json:"tool"`
	Params        map[string]any `json:"params"`
	ReadOnly      bool           `json:"readonly"`
	Reason        string         `json:"reason"`
	ReviewCode    string         `json:"review_code,omitempty"`
	ReviewMessage string         `json:"review_message,omitempty"`
	SessionID     string         `json:"session_id,omitempty"`
	CanReply      bool           `json:"can_reply"`
}

type InteractionResolvedParams struct {
	ID        string `json:"id"`
	SessionID string `json:"session_id,omitempty"`
}

type GuardReplyParams struct {
	ID       string `json:"id"`
	Decision string `json:"decision"`
}

type DaemonRuntimeState string

const (
	DaemonRuntimeStarting DaemonRuntimeState = "starting"
	DaemonRuntimeReady    DaemonRuntimeState = "ready"
	DaemonRuntimeStopping DaemonRuntimeState = "stopping"
)

type DaemonStatusRequest struct {
	Detail bool `json:"detail"`
}

type DaemonStatusParams struct {
	State         DaemonRuntimeState `json:"state"`
	PID           int                `json:"pid"`
	Uptime        string             `json:"uptime"`
	Connections   int                `json:"connections"`
	TCPEndpoint   string             `json:"tcp_endpoint,omitempty"`
	Triggers      int                `json:"triggers"`
	AgentStatus   string             `json:"agent_status"`
	Provider      string             `json:"provider,omitempty"`
	Model         string             `json:"model,omitempty"`
	ContextTokens int                `json:"context_tokens,omitempty"`
	ContextWindow int                `json:"context_window,omitempty"`
	Memory        *MemoryStats       `json:"memory,omitempty"`
	Sessions      *SessionStats      `json:"sessions,omitempty"`
	UsageToday    *UsagePeriod       `json:"usage_today,omitempty"`
}

type ConfigParams struct {
	Models      []ConfigModel `json:"models"`
	ActiveModel string        `json:"active_model"`
	Locale      string        `json:"locale,omitempty"`
	Theme       string        `json:"theme,omitempty"`
	GuardMode   string        `json:"guard_mode,omitempty"`
	Workspace   string        `json:"workspace,omitempty"`
}

type ConfigSetParams struct {
	Action       string      `json:"action"`
	Model        ConfigModel `json:"model,omitempty"`
	ModelRef     string      `json:"model_ref,omitempty"`
	ActiveModel  string      `json:"active_model,omitempty"`
	APIKey       string      `json:"api_key,omitempty"`
	DeleteAPIKey bool        `json:"delete_api_key,omitempty"`
	Locale       string      `json:"locale,omitempty"`
	Theme        string      `json:"theme,omitempty"`
	GuardMode    string      `json:"guard_mode,omitempty"`
	Workspace    *string     `json:"workspace,omitempty"`
}

// ConfigDiscoverModelsParams 请求拉取指定 provider 的可用模型列表。
// 只传 provider：key 按 provider 存储，base_url/protocol 同 provider 一致。
type ConfigDiscoverModelsParams struct {
	Provider string `json:"provider"`
}

// ConfigDiscoverModelsResult 是 discoverModels 的同步响应；实际拉取异步进行，
// 结果通过 NotifyConfigModelsResult 通知回传，避免阻塞连接循环。
type ConfigDiscoverModelsResult struct {
	Status string `json:"status"`
}

// ConfigModelsResultParams 是模型列表拉取的异步结果通知。
// 只返回模型 ID，不返回 API Key；错误信息已脱敏。
type ConfigModelsResultParams struct {
	Provider     string   `json:"provider"`
	Models       []string `json:"models,omitempty"`
	ErrorMessage string   `json:"error_message,omitempty"`
}

type MemoryStats struct {
	Active int `json:"active"`
	Core   int `json:"core"`
	Queued int `json:"queued"`
}

// DebugMemoryParams 控制 daemon 内存快照；GC 只在诊断结束时显式请求。
type DebugMemoryParams struct {
	GC bool `json:"gc,omitempty"`
}

// DebugMemoryResult 只包含 Go runtime 的低成本内存统计，不会遍历业务对象。
type DebugMemoryResult struct {
	Timestamp    time.Time `json:"timestamp"`
	PID          int       `json:"pid"`
	HeapAlloc    uint64    `json:"heap_alloc"`
	HeapInuse    uint64    `json:"heap_inuse"`
	HeapIdle     uint64    `json:"heap_idle"`
	HeapReleased uint64    `json:"heap_released"`
	Sys          uint64    `json:"sys"`
	NumGC        uint32    `json:"num_gc"`
	Goroutines   int       `json:"goroutines"`
}

type SessionStats struct {
	Active    int    `json:"active"`
	Completed int    `json:"completed"`
	LastID    string `json:"last_id,omitempty"`
}

type MemoryListResult struct {
	Memories []MemoryItem `json:"memories"`
}

type MemoryDeleteParams struct {
	ID string `json:"id"`
}

type MemoryDeleteResult struct {
	Deleted bool `json:"deleted"`
}

type MemoryClearResult struct {
	DeletedCount int `json:"deleted_count"`
}

type MemoryItem struct {
	ID       string   `json:"id"`
	Content  string   `json:"content"`
	Kind     string   `json:"kind"`
	Tags     []string `json:"tags,omitempty"`
	Priority int      `json:"priority"`
	IsCore   bool     `json:"is_core"`
}

type UsageResult struct {
	Today UsagePeriod `json:"today"`
	Week  UsagePeriod `json:"week"`
	Month UsagePeriod `json:"month"`
}

type UsagePeriod struct {
	InputTokens         int   `json:"input_tokens"`
	OutputTokens        int   `json:"output_tokens"`
	CacheReadTokens     int   `json:"cache_read_tokens,omitempty"`
	CacheCreationTokens int   `json:"cache_creation_tokens,omitempty"`
	DurationMs          int64 `json:"duration_ms,omitempty"`
	Requests            int   `json:"requests"`
}

type CompactKind string

const (
	CompactTools   CompactKind = "tools"
	CompactHistory CompactKind = "history"
	CompactMixed   CompactKind = "mixed"
)

type CompactState struct {
	SessionID        string         `json:"session_id"`
	CompactID        string         `json:"compact_id"`
	Kind             CompactKind    `json:"kind,omitempty"`
	State            string         `json:"state"`
	Wait             string         `json:"wait,omitempty"`
	PrepareElapsedMs int64          `json:"prepare_elapsed_ms,omitempty"`
	WaitElapsedMs    int64          `json:"wait_elapsed_ms,omitempty"`
	Result           *CompactResult `json:"result,omitempty"`
	Reason           string         `json:"reason,omitempty"`
	Error            string         `json:"error,omitempty"`
}
type CompactResult struct {
	BeforeTokens  int `json:"before_tokens"`
	AfterTokens   int `json:"after_tokens"`
	ContextWindow int `json:"context_window"`
}
type CompactAccepted struct {
	CompactID string `json:"compact_id"`
}

type AttachmentStatusResult struct {
	SessionID string `json:"session_id,omitempty"`
	Root      string `json:"root"`
	Bytes     int64  `json:"bytes"`
	Count     int    `json:"count"`
}

type AttachmentClearResult struct {
	SessionID    string `json:"session_id,omitempty"`
	Root         string `json:"root"`
	BytesRemoved int64  `json:"bytes_removed"`
	CountRemoved int    `json:"count_removed"`
	Bytes        int64  `json:"bytes"`
	Count        int    `json:"count"`
}

type AskUserReply struct {
	ID     string `json:"id"`
	Answer string `json:"answer"`
}

type MCPServerState string

const (
	MCPServerDisabled MCPServerState = "disabled"
	MCPServerStarting MCPServerState = "starting"
	MCPServerActive   MCPServerState = "active"
	MCPServerError    MCPServerState = "error"
)

type MCPServerInfo struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Transport string         `json:"transport,omitempty"`
	Command   string         `json:"command,omitempty"`
	State     MCPServerState `json:"state"`
	ToolCount int            `json:"tool_count"`
	Error     string         `json:"error,omitempty"`
}

type MCPUpdatedParams struct {
	Server MCPServerInfo `json:"server"`
}

type MCPListResult struct {
	Servers []MCPServerInfo `json:"servers"`
}

type MCPSetParams struct {
	Name   string `json:"name"`
	Active bool   `json:"active"`
}

type MCPSetResult struct {
	Status string `json:"status"`
}

type MCPReloadParams struct {
	Name string `json:"name"`
}

type MCPReloadResult struct {
	Status string `json:"status"`
}

type SkillInfo struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Scope       string   `json:"scope"`
	CanToggle   bool     `json:"can_toggle"`
	Enabled     bool     `json:"enabled"`
	Valid       bool     `json:"valid"`
	Reasons     []string `json:"reasons,omitempty"`
	Path        string   `json:"path,omitempty"`
	Error       string   `json:"error,omitempty"`
}

type SkillListResult struct {
	Skills []SkillInfo `json:"skills"`
}

type SkillSetParams struct {
	Name    string `json:"name"`
	Scope   string `json:"scope,omitempty"`
	Enabled bool   `json:"enabled"`
}

type SkillSetResult struct {
	Status string `json:"status"`
}

type SkillLoadParams struct {
	Name   string `json:"name"`
	Status string `json:"status,omitempty"`
}

type SkillReviewParams struct {
	Name   string `json:"name"`
	Status string `json:"status,omitempty"`
	Review string `json:"review,omitempty"`
	Error  string `json:"error,omitempty"`
}
