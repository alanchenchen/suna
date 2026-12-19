# Suna Protocol 语义参考

本文面向 Suna 维护者、transport 实现者和高级集成者，说明 Suna protocol 的稳定语义、分层边界和兼容性约束。

如果你是第三方 UI / 桌面端 / IDE 插件 / 本地 Web 服务开发者，想快速接入 Suna TCP daemon，请优先阅读：

```txt
docs/tcp-client.md
```

`tcp-client.md` 是第三方客户端开发者接入手册，包含 daemon 启动、TCP JSON-RPC/NDJSON、握手、session handoff 和最小请求流程。本文不重复完整参数示例，只描述协议设计原则和实现约束。

---

## 1. 核心原则

Suna 只有一套 protocol。官方 TUI、第三方 TCP 客户端和未来 transport 都必须遵守同一套业务语义。

核心规则：

- **method request**：客户端主动请求，必须返回明确 `result` 或结构化 `error`。
- **notification**：daemon 主动推送的异步事件或状态变化，不对应某个 request 的直接返回。
- **response 不能伪装成 notification**：客户端不应把 method response 当成 daemon event；daemon 也不应复用 method 名作为 notification 名。
- **TUI 也是 protocol 客户端**：TUI 不直接访问 agent、runner、tools、guard、memory、skill 或 MCP 业务包，交互必须走 protocol。
- **UI 不解析自由文本判断状态**：状态、错误、retry、resume、usage 等必须通过结构化字段表达。
- **transport 不改变业务语义**：同一个 method / notification 在 local、TCP 或未来 WebSocket 上含义一致。

---

## 2. Transport 边界

当前已使用的 transport：

| Transport | 用途 | Framing | Hello policy | Lifecycle |
|---|---|---|---|---|
| local | 官方 TUI 和本地 CLI 管理命令 | NDJSON over Unix socket / Named Pipe | 不强制 | `idle_exit` |
| tcp | 第三方本地 UI / 客户端 | NDJSON over loopback TCP | 强制 `runtime.hello` | `idle_exit` |

transport 可以决定：

- 连接方式和 framing。
- 是否强制 `runtime.hello`。
- lifecycle retention，例如 `client_bound`、`idle_exit`、`persistent`。
- 未来网络 transport 的鉴权、Origin 检查和连接策略。

transport 不可以决定：

- method 名称。
- params / result schema。
- notification 名称和 schema。
- agent、session、config、memory、skill、MCP 的业务语义。
- 模型 retry、工具 Guard、askuser、session attach/snapshot 等运行语义。

---

## 3. JSON-RPC 承载约束

local / TCP 当前都使用 JSON-RPC 风格消息，framing 是 NDJSON。JSON-RPC 是承载细节；业务语义以 `internal/protocol` 的 method、notification、params 和 result 为准。

TCP 客户端的限制：

- 客户端 request 必须带整数 `id`。
- 暂不支持 string id。
- 暂不支持客户端 notification。
- daemon response 会回传相同整数 `id`。
- 没有 `id` 且有 `method` 的 daemon 消息是 notification。
- TCP connection 中的 JSON-RPC response / notification 都通过同一条 socket 下发；CLI 的 stdout/stderr 只用于 `suna serve --json` 的启动结果和人类诊断。

完整接入流程见 `docs/tcp-client.md`。

---

## 4. Runtime 握手与功能清单

TCP client 连接后，第一条 request 必须是 `runtime.hello`。请求只需要携带客户端自身信息；daemon 返回 Git tag 来源的 Runtime 版本和公开功能清单。

```json
{"jsonrpc":"2.0","id":1,"method":"runtime.hello","params":{"client":{"name":"my-ui","version":"1.0.0","type":"desktop"}}}
```

功能清单固定分为三组：

- `catalog.methods`：客户端可以主动调用的公开 RPC；
- `catalog.notifications`：Runtime 可能主动发送的公开事件；
- `catalog.features`：不能只从 method / notification 名称推断的细粒度能力。

客户端应按清单渐进启用功能，不应根据 `runtime_version` 推断能力。`runtime_version` 只用于展示和诊断。

```json
{
  "runtime_version":"v0.x.x",
  "transport":"tcp",
  "catalog":{"methods":[...],"notifications":[...],"features":[...]},
  "content_sources":{"text":true,"image_path":true,"image_url":true,"image_attachment":true},
  "limits":{"max_tool_result_bytes":16384,"max_steering_messages":32,"max_steering_bytes":65536,"max_image_bytes":10485760}
}
```

- `content_sources`：`agent.sendMessage` 接受的 `parts` 媒体来源；`text` 文本，`image_path` 本地路径（`kind:"path"`），`image_url` http(s) URL（`kind:"url"`），`image_attachment` 附件目录内文件（`kind:"attachment"`）。客户端按此门控输入入口。
- `limits`：协议硬限制；`max_tool_result_bytes` 工具结果展示截断，`max_steering_messages` / `max_steering_bytes` 运行中消息上限，`max_image_bytes` 单张图片字节上限。
- `metadata` 预留给未来诊断，客户端不得依赖。
- `parts` 中图片的 `source` 为 `AttachmentRef`：`kind`（`path` / `url` / `attachment`）、`path`、`url`、`mime_type`、`name`、`size`；只有对应来源字段有值。`size` 为字节数。

### Methods

| Method | 语义 |
|---|---|
| `runtime.hello` | TCP transport 握手和能力发现。 |
| `agent.sendMessage` | 发送用户消息并创建新 run；response 只表示已接收，模型输出通过 notification 下发。 |
| `agent.steer` | 当前 run owner 在运行中排队一条文本消息；消息在下一安全边界进入同一 run。 |
| `agent.steerRemove` | 按精确消息 ID 撤回一条尚未应用的运行中消息。 |
| `agent.resumeRun` | 当前 run 失败且可恢复时，继续未完成 turn。 |
| `agent.cancel` | 取消当前 run。 |
| `agent.askReply` | 回复 `agent.ask_user`。 |
| `agent.guardReply` | 回复 `agent.guard_confirm`。 |
| `session.list` | 获取全局轻量 Session Catalog 快照。 |
| `session.create` | 创建 session；客户端必须传 cwd，返回 snapshot。 |
| `session.attach` | attach 到已有 session；Resume 和 Join 都使用该方法，返回 snapshot。 |
| `session.detach` | 当前连接离开当前 session。 |
| `session.update` | 更新当前 attached session 的 title 或模型选择；只更新 title 时可在运行中执行，更新 `model_ref` 时必须 idle。 |
| `session.delete` | 删除非当前、非 active、无人 attached 的 idle session。 |
| `session.compact` | 手动压缩当前会话上下文。 |
| `session.usage` | 查询用量摘要。 |
| `config.get` | 读取配置。 |
| `config.set` | 更新配置。 |
| `config.discoverModels` | 用指定 provider 已保存的凭据拉取可用模型列表；只返回模型 ID，不返回 API Key。 |
| `daemon.status` | 查询 Runtime 状态、当前模型、连接数和可选详细统计。 |
| `memory.list` / `memory.delete` / `memory.clear` | 查询、删除或清空 memory。 |
| `skill.list` / `skill.set` | 查询、启用或禁用 Skill。 |
| `mcp.list` / `mcp.toggle` / `mcp.reload` | 查询、启用/禁用或重载 MCP server。 |

Catalog 只列第三方客户端公开支持面。`daemon.stop`、`attachment.*`、`debug.*` 等 local/官方管理接口即使存在，也不属于公开 Catalog。

daemon lifecycle 使用 `starting / ready / stopping`。`ready` 只表示核心 runtime 可服务，不表示所有 MCP 已 active；非 `ready` 时，除 `runtime.hello / daemon.status / daemon.stop` 外的请求返回 `runtime_unavailable`，并通过 `reason` 与 `retryable` 表达恢复语义。

完整参数表和示例见 `docs/tcp-client.md`。

### Notifications

| Notification | 语义 |
|---|---|
| `agent.delta` | assistant / reasoning 文本增量；带 `session_id` 标识归属。 |
| `agent.run` | run 生命周期、retry、失败、取消和恢复能力；带 `session_id` 标识归属。 |
| `agent.steering` | 运行中消息的 queued / applied / removed / rejected 状态；客户端按 `id` 幂等合并；带 `session_id` 标识归属。 |
| `agent.usage` | token、context 与耗时事实；速度由客户端用 tokens 计算；带 `session_id` 标识归属。 |
| `agent.tool_start` | 工具开始执行；带 `session_id` 标识归属。 |
| `agent.tool_guard` | 工具执行前 Guard 决策状态；带 `session_id` 标识归属。 |
| `agent.tool_end` | 工具执行结束；`result` 是 UI 展示内容，可能被截断；带 `session_id` 标识归属。 |
| `agent.ask_user` | agent 请求用户输入；带 `can_reply`。 |
| `agent.guard_confirm` | 非只读工具操作请求用户确认；带 `can_reply`。 |
| `agent.interaction_resolved` | ask/guard 已处理，其他 UI 应关闭残留交互。 |
| `session.user_message` | 同 session 新增的正式 user turn；运行中消息只有在 applied 后才通过该通知出现。 |
| `session.updated` | 全局轻量 Session Catalog 增量；session metadata/status/client_count 变化时向所有已连接且完成握手的客户端广播。 |
| `session.compact_state` | 摘要候选的 preparing / ready / applied / skipped / failed / cancelled；通过 `wait` 区分后台与阻塞等待，带 `session_id` 和 `compact_id`。 |
| `config.state` | 配置变更后的主动状态通知。 |
| `config.models_result` | `config.discoverModels` 的异步结果；只发给发起请求的连接。 |
| `memory.state` | memory 变更后的主动状态通知；只发给发起请求的连接。 |
| `mcp.updated` | 单个 MCP server 的完整状态增量；按 `server.id` 覆盖本地快照。 |
| `skill.load` | Skill load 生命周期通知。 |
| `skill.review` | Skill review 生命周期通知。 |

客户端必须忽略自己不认识的 notification，不能因此关闭连接。Catalog 用于提前初始化功能，但实际接收端仍应保持宽松。

每个 notification 的完整 payload 字段、类型、语义和客户端职责见下方 [Notification 字段参考](#notification-字段参考)。

`agent.delta`、`agent.run`、`agent.steering`、`agent.usage`、`agent.tool_start`、`agent.tool_guard`、`agent.tool_end` 与 `session.compact_state` 均携带 `session_id` 字段。单 session 客户端可忽略该字段；多 session 并存的客户端用它区分事件归属，避免把不同 session 的事件路由到错误视图。

`mcp.list` 与 `mcp.updated` 采用相同的 snapshot + delta 语义。MCP server 的 `state` 只能是 `disabled / starting / active / error`；daemon core ready 不等待 MCP，只有 `active` server 的工具进入模型 Tool Catalog。多个 server 短时间完成时，Agent 会合并刷新目录，并在目录发布完成后再发送 `active` 增量。

`session.list` 与 `session.updated` 共同维护全局轻量 Session Catalog：连接建立后用 `session.list` 获取初始快照，之后用 `session.updated` 合并 metadata、`status` 与 `client_count` 变化，用 `session.deleted` 移除已删除会话。详细 agent 事件仍只发送给已 attach 目标 session 的客户端。

#### Notification 字段参考

本节是 method 参数参考的对称清单，逐字段列出公开 notification 的 payload、类型、语义与客户端职责。未列出的字段一律忽略；类型后缀 `?` 表示可选（可能缺省）。

`范围` 列取值：

- `session`：只发给已 attach 该 session 的客户端。
- `全局`：发给所有已完成握手的连接，包括未 attach 该 session 的客户端。
- `请求方`：只发给触发该操作的连接。

| Notification | 范围 | 字段 | 类型 | 语义 | 客户端应做什么 |
|---|---|---|---|---|---|
| `agent.delta` | session | `session_id` | string? | 事件归属 session。 | 多 session 客户端据此路由。 |
| | | `run_id` | string? | 事件归属 run。 | 关联同一 run 的事件。 |
| | | `kind` | string | `assistant` 或 `reasoning`。 | 分别渲染正文与思考内容。 |
| | | `content` | string | 文本增量。 | 追加到对应缓冲，不要据此推断 run 状态。 |
| `agent.run` | session | `session_id` | string? | 事件归属 session。 | 多 session 客户端据此路由。 |
| | | `run_id` | string? | 事件归属 run。 | 关联同一 run 的事件。 |
| | | `state` | string | `running` / `retrying` / `cancelling` / `done` / `failed` / `cancelled`。 | 只有 `done` / `failed` / `cancelled` 是终态；`cancelling` 期间不得再发送、排队或取消。 |
| | | `phase` | string? | 当前阶段：`model` / `tool` / `compact` / `guard` / `ask` / `skill`。 | 用于展示阶段，不用于状态判断。 |
| | | `can_control` | bool | 本连接是否拥有当前 run 控制权。 | 为 false 时隐藏发送与取消入口。 |
| | | `message` | string? | 可读描述（如 retry 原因）。 | 仅展示。 |
| | | `attempt` | int? | 仅 `retrying` 出现，第几次自动重试，从 `1` 开始。 | 展示重试进度。 |
| | | `delay_ms` | int? | 仅 `retrying` 出现，下一次重试前的等待时间。 | 展示倒计时。 |
| | | `elapsed_ms` / `budget_ms` | int? | 当前恢复已持续时间 / 本次恢复总预算。 | 展示恢复进度；不要据此推算尝试次数。 |
| | | `duration_ms` | int? | 仅终态出现，整个 run 从创建起的墙钟时间。 | 展示本轮总耗时，覆盖客户端本地计时。 |
| | | `error` | object? | `ModelError`：`kind` / `message` / `status_code` / `code` / `type` / `provider` / `model`。 | 展示上游错误；不据此判断 retry。 |
| | | `run_error` | object? | `{kind, model_ref}`，模型请求前的前置条件失败。 | 按 `kind` 分支引导用户处理。 |
| | | `resume_available` | bool? | 仅 `failed` 时可能为 true。 | 提供“继续/恢复”，调用 `agent.resumeRun`。 |
| `agent.steering` | session | `session_id` | string? | 事件归属 session。 | 多 session 客户端据此路由。 |
| | | `id` | string | steering 消息 ID。 | 与 response、`session.user_message.message_id` 关联。 |
| | | `run_id` | string | 事件归属 run。 | 关联同一 run 的事件。 |
| | | `client_msg_id` | string? | 客户端提供的幂等 ID。 | 与本地排队请求关联。 |
| | | `state` | string | `queued` / `applied` / `removed` / `rejected`。 | `queued` 不渲染为正式消息；`removed` / `rejected` 恢复为草稿；`applied` 后等待 `session.user_message`。 |
| | | `sequence` | int | 同一 run 内递增序号。 | 用于排序，不用于幂等。 |
| | | `can_control` | bool | 本连接是否可撤回该消息。 | 为 false 时隐藏撤回入口。 |
| | | `parts` | array? | 消息内容 parts。 | 展示排队内容。 |
| `agent.usage` | session | `session_id` | string? | 事件归属 session。 | 多 session 客户端据此路由。 |
| | | `run_id` | string? | 事件归属 run。 | 关联同一 run 的事件。 |
| | | `input_tokens` / `output_tokens` | int | 本次请求输入 / 输出 token。 | 累加展示。 |
| | | `cache_read_tokens` / `cache_creation_tokens` | int? | 缓存读写明细，**已包含在 `input_tokens` 内**。 | 汇总时不得重复相加。 |
| | | `context_tokens` | int? | 最近一次请求 provider 实测的 input+output 总量。 | 诊断用途，不用于主上下文百分比。 |
| | | `estimated_context_tokens` | int? | 校准后的输入估算，与 Suna 内部压缩判断同源。 | 与 `context_window` 计算主上下文百分比；两者都缺省时不要自行推算。 |
| | | `context_window` | int? | 模型上下文窗口。 | 计算占用比例。 |
| | | `duration_ms` | int? | 本次物理模型请求从紧邻发出 HTTP 请求前到流结束的耗时，不含重试等待、限速和预处理；缺省表示未测量。 | 展示耗时；速度由客户端用 tokens 计算。 |
| | | `first_token_ms` | int? | 请求发出到首个原始模型输出事件（reasoning / content / tool call）的耗时；控制事件不算；缺省表示未测量。 | 展示首 token 延迟；与 `last_token_ms` 一起计算生成速度。 |
| | | `last_token_ms` | int? | 请求发出到最后一个原始模型输出事件的耗时；provider 返回隐藏 reasoning token 且流中无 reasoning 输出时缺省。 | 与 `first_token_ms` 算 decode 区间。 |
| `agent.tool_start` | session | `session_id` | string? | 事件归属 session。 | 多 session 客户端据此路由。 |
| | | `run_id` | string? | 事件归属 run。 | 丢弃旧 run 的迟到事件。 |
| | | `id` | string | 工具调用 ID。 | 与 `tool_guard` / `tool_end` 关联。 |
| | | `tool` | string | 工具名。 | 展示工具名。 |
| | | `params` | object | 工具入参。 | 展示入参。 |
| | | `intent` | string? | 可选意图描述。 | 展示意图。 |
| `agent.tool_guard` | session | `session_id` | string? | 事件归属 session。 | 多 session 客户端据此路由。 |
| | | `run_id` | string? | 事件归属 run。 | 丢弃旧 run 的迟到事件。 |
| | | `tool_call_id` | string | 工具调用 ID。 | 与 `tool_start` / `tool_end` 关联。 |
| | | `tool` | string | 工具名。 | 展示工具名。 |
| | | `readonly` | bool | 是否只读调用。 | 区分展示样式。 |
| | | `decision` | string | `approve` / `reject` / `confirm`。 | `confirm` 表示等待用户确认，随后会有 `agent.guard_confirm`；`reject` 展示为拒绝。 |
| | | `source` | string | 决策来源：`rule` / `static` / `user` / `llm` / `fallback`。 | 展示来源标签，不用于业务分支。 |
| | | `reason` | string? | 决策原因。 | 展示原因。 |
| | | `review_code` / `review_message` | string? | Smart Review 的稳定 code 与说明。 | 展示审核信息。 |
| `agent.tool_end` | session | `session_id` | string? | 事件归属 session。 | 多 session 客户端据此路由。 |
| | | `run_id` | string? | 事件归属 run。 | 丢弃旧 run 的迟到事件。 |
| | | `id` | string | 工具调用 ID。 | 与 `tool_start` 关联。 |
| | | `tool` | string | 工具名。 | 展示工具名。 |
| | | `result` | string | 展示用结果文本，可能被截断。 | 展示结果。 |
| | | `error` | bool? | 工具是否执行失败。 | 展示失败样式。 |
| | | `result_truncated` | bool? | `result` 是否被截断。 | 截断时提示。 |
| | | `result_bytes` | int? | 原始结果字节数。 | 展示原始大小。 |
| | | `duration_ms` | int? | Guard 通过后到工具返回的执行段墙钟时间，不含审批等待；字段缺省表示未进入执行段，`0` 是有效值。 | 展示工具耗时；缺省时客户端退回本地计时。 |
| | | `metadata` | object? | 工具附加元数据（如 exec 退出码；`read_image` 为 `{kind:"image_loaded", images:[AttachmentRef...]}`）。 | 按需展示。 |
| `agent.ask_user` | session | `session_id` | string? | 事件归属 session。 | 多 session 客户端据此路由。 |
| | | `id` | string | 交互 ID。 | 回复 `agent.askReply` 时回传。 |
| | | `question` | string | 问题文本。 | 展示问题。 |
| | | `options` | string[]? | 预设选项。 | 展示选项。 |
| | | `allow_custom` | bool | 是否接受自定义文本。 | 为 true 时才提供自由输入。 |
| | | `can_reply` | bool | 本连接是否可回复。 | 为 false 时只展示不回复。 |
| `agent.guard_confirm` | session | `session_id` | string? | 事件归属 session。 | 多 session 客户端据此路由。 |
| | | `id` | string | 交互 ID。 | 回复 `agent.guardReply` 时回传。 |
| | | `tool_call_id` | string? | 工具调用 ID。 | 关联工具块。 |
| | | `tool` | string | 工具名。 | 展示工具名。 |
| | | `params` | object | 待确认的工具入参。 | 展示入参。 |
| | | `readonly` | bool | 是否只读调用。 | 区分展示样式。 |
| | | `reason` | string | 需要确认的原因。 | 展示原因。 |
| | | `review_code` / `review_message` | string? | Smart Review 的稳定 code 与说明。 | 展示审核信息。 |
| | | `can_reply` | bool | 本连接是否可回复。 | 为 false 时只展示。 |
| `agent.interaction_resolved` | session | `session_id` | string? | 事件归属 session。 | 多 session 客户端据此路由。 |
| | | `id` | string | 已解决的交互 ID。 | 关闭对应交互。 |
| `session.user_message` | session | `session_id` | string? | 事件归属 session。 | 多 session 客户端据此路由。 |
| | | `run_id` | string? | 事件归属 run。 | 关联同一 run 的事件。 |
| | | `message_id` | string? | 消息 ID；steering applied 时为 steering 消息 ID。 | 与 `agent.steering.id` 关联。 |
| | | `client_msg_id` | string? | 客户端幂等 ID。 | 与本地请求关联。 |
| | | `parts` | array? | 消息内容 parts（`type` / `text` / `source`）。 | 展示用户消息；**直接发送时本连接不会收到**（发送方应本地渲染）；steering applied 时所有 attached 客户端都会收到。 |
| `session.updated` | 全局 | `session` | object | `SessionInfo`：`id` / `title` / `cwd` / `model_ref` / `message_count` / `created_at` / `updated_at` / `last_attached_at` / `status` / `client_count`。 | 按 `id` 合并 metadata、`status` 与 `client_count`。 |
| `session.deleted` | 全局 | `session_id` | string | 已删除的 session ID。 | 从本地 Session Catalog 移除；`session.updated` 无法表达删除。 |
| `session.compact_state` | session | `session_id` | string | 事件归属 session。 | 按 session 路由。 |
| | | `compact_id` | string | 候选／本次手动操作的关联 ID。 | 按 ID 合并，终态不被迟到进度覆盖。 |
| | | `kind` | string? | `tools` / `history` / `mixed`；尚未选到来源时可缺省。准备时表示计划范围，`applied` 表示实际采用范围；`mixed` 指历史头部与头部之外的独立工具替换。 | 展示一次整体操作与成果；未知值使用通用文案，不默认为工具摘要。 |
| | | `state` | string | `preparing` / `ready` / `applied` / `skipped` / `failed` / `cancelled`。 | 只有 `applied` 表示历史已替换；后四项为终态。 |
| | | `wait` | string? | 缺省表示可选后台；`manual` / `hard_limit` 表示当前阻塞等待原因。 | 不因后台 preparing/ready 抢 busy、焦点或 Loading。 |
| | | `prepare_elapsed_ms` / `wait_elapsed_ms` | int? | 准备耗时／阻塞等待耗时，毫秒。 | 不混作前台模型响应速度。 |
| | | `result` | object? | 仅 `applied` 携带 `{before_tokens, after_tokens, context_window}`；为完整输入占用的估算前后值和模型总窗口。 | 此时才更新空间成果；ready 不下调 ctx。 |
| | | `reason` | string? | 跳过原因，如 `no_source` / `no_gain` / `source_changed`。 | 未知值只展示通用未采用，不解析自由文本。 |
| | | `error` | string? | 生成或保存诊断。 | 保留原诊断；普通后台生成失败不等于主 run 失败，历史保存失败需停止后续工作。 |
| `config.state` | 全局 | `models` | array | 模型条目数组。 | 重建模型列表。 |
| | | `active_model` | string | 当前默认模型 ref。 | 更新当前模型展示。 |
| | | `locale` / `theme` / `guard_mode` / `workspace` | string? | 通用配置。 | 同步 UI 设置。 |
| `config.models_result` | 请求方 | `provider` | string | 目标 provider。 | 与发起时的 provider 匹配。 |
| | | `models` | string[]? | 可用模型 ID。 | 展示候选。 |
| | | `error_message` | string? | 脱敏错误信息。 | 展示错误。 |
| `memory.state` | 请求方 | `memories` | array | `MemoryItem`：`id` / `content` / `kind` / `tags` / `priority` / `is_core`。 | 重建 memory 列表。 |
| `mcp.updated` | 全局 | `server` | object | `MCPServerInfo`：`id` / `name` / `transport` / `command` / `state` / `tool_count` / `error`。 | 按 `server.id` 覆盖本地快照；`state` 只能是 `disabled` / `starting` / `active` / `error`，只有 `active` server 的工具进入 Tool Catalog。 |
| `skill.load` | session | `name` | string | Skill 名称。 | 展示名称。 |
| | | `status` | string? | 加载状态。 | 展示状态。 |
| `skill.review` | session | `name` | string | Skill 名称。 | 展示名称。 |
| | | `status` | string? | 审核状态。 | 展示状态。 |
| | | `review` | string? | 审核内容。 | 展示审核结果。 |
| | | `error` | string? | 审核错误。 | 展示错误。 |

`daemon.full_status` 不在公开 Catalog 中，schema 不承诺稳定；其广播时机与处理约束见第 10 节。

### Features

| Feature | 相关协议 | 客户端行为 |
|---|---|---|
| `agent.steer.text` | `agent.steer`、`agent.steerRemove`、`agent.steering` |允许 current run owner 排队和撤回纯文本消息。缺失时隐藏运行中输入。 |
| `config.model.auth_mode.bearer` | `ConfigModel.auth_mode="bearer"` |在 Anthropic 模型配置中提供 Bearer 选项。 |
| `config.model.auth_mode.both` | `ConfigModel.auth_mode="both"` |提供双认证头选项；只应向已知兼容端点展示。 |
| `config.model.temperature` | `ConfigModel.temperature` |支持读写模型级采样温度；缺失时隐藏温度编辑入口。 |
| `session.attach.pending_interactions` | `CurrentRunView.pending_asks`、`pending_guards` |重新 attach 时按快照恢复挂起的 ask/guard 交互卡片。 |
| `session.handoff` | multi-attach、`can_control`、`can_reply` |允许 observer 在 owner 离开后接管交互。 |
| `skill.project` | `skill.list` 的 project scope、精确 `path` |展示项目 Skill，且不提供 toggle。 |

Feature 名称一经公开，其语义保持不变。新增能力增加新的稳定名称，不为普通增量功能维护重复的代际编号。

`config.set` 通过 `action` 字段选择操作：`upsert_model`（创建或更新模型）、`delete_model`（删除模型）、`activate_model`（切换默认模型）、`update_general`（更新 locale/theme/guard_mode/workspace）。

`upsert_model` 使用字段 presence 更新已有模型：`model` 中缺失的可选字段保持原值，显式值才会覆盖。`auth_mode="default"` 恢复协议默认；`strengths=[]`、`subtask_for=[]` 和 `reasoning={}` 分别显式清空对应配置；`temperature=null` 显式清空该配置，省略则保持原值。创建新模型时，必填字段仍按现有规则校验，缺失的可选字段使用 Runtime 默认值。客户端不应为了修改单个字段而回写自己不理解的默认值。

与凭证相关的可选字段：`api_key` 配合 `upsert_model` 为 `model.provider` 写入 API Key（Key 按 provider 存储并共享给同 provider 的所有模型）；`delete_api_key` 配合 `delete_model` 删除该 provider 的 API Key，仅当删除后没有其他模型仍引用该 provider 时生效。`config.get` 返回的每个模型条目包含 `has_api_key` 和 `api_key_hint`；`api_key_hint` 是脱敏提示（如 `sk-••••abcd`），只用于展示，不是可用凭据，客户端不得回写。

`config.discoverModels` 是异步拉取：请求只传 `provider`，同步响应 `{"status":"processing"}` 表示已受理；结果通过 `config.models_result` 通知回传 `{provider, models, error_message}`。模型列表由 SDK 按协议拼接路径（OpenAI: `{base_url}/models`，Anthropic: `{base_url}/v1/models`），与模型请求的 base_url 语义一致。错误信息已脱敏，不包含 API Key。

---

## 5. Agent 事件分层

Agent 运行事件必须按语义拆分，避免 UI 从文本流里推导状态。

### `agent.delta`

只表示模型输出的一段内容：

- `kind=assistant`：assistant 可见回复。
- `kind=reasoning`：reasoning 增量。

`agent.delta` 不表示 run 是否完成、失败、retry、usage 或 resume 能力。

### `agent.run`

表示 run 生命周期：

- `running`：run 正在执行；这是新 run 的首条 Agent 生命周期通知，先于该 run 的 delta/tool/终态事件。
- `retrying`：模型请求临时失败，Runner 将自动重试。
- `cancelling`：daemon 已接受取消请求，run 仍在收尾；`can_control=false`，重复 cancel 幂等且不重复通知。
- `done`：run 正常结束。
- `failed`：run 失败。
- `cancelled`：run 被取消。

`retrying` 和 `cancelling` 不是终态。进入 `cancelling` 后 daemon 不再发布该 run 的 `running`、`retrying` 或 `done`，context 取消及其他竞态终态统一收敛为唯一 `cancelled`。客户端可以在 cancelling 期间保留或编辑下一份本地草稿，但不得发送、排队消息或再次取消。只有 `done`、`failed`、`cancelled` 表示当前 run 结束。

`resume_available=true` 只在失败后表示客户端可以提供“继续/恢复”按钮，并调用 `agent.resumeRun`。

### 运行中消息

Feature `agent.steer.text` 支持 current run owner 在运行期间调用 `agent.steer` 排队文本消息。该能力不打断正在进行的模型请求或工具调用：

- 完整模型响应结束后才可能应用；Thinking 结束不是独立注入点。
- 模型返回 Tool Calls 时，必须等同一批全部 Tool Result 写回后再应用，不能破坏调用配对。
- 模型返回纯文本且队列非空时，先保留该 assistant 响应，再应用消息并继续同一个 run。
- 后台摘要准备不改变排队规则；新用户要求尚未被模型消费时，普通候选暂缓采用。硬容量等待结束后、下一主请求前会再次吸收队列，新增消息不被候选旧快照覆盖。
- AskUser / Guard 等待、cancelling 和终态不接受新消息；立即停止仍使用 `agent.cancel`。

`agent.steer` 第一版只接受 text parts。`client_msg_id` 在单个 run 内用于幂等：相同 ID 与相同文本返回 canonical 状态，不重复排队；相同 ID 与不同文本返回冲突。daemon 通过 `runtime.hello.limits` 声明消息数和总字节上限。

状态通过 `agent.steering` 通知：

- `queued`：daemon 已接受，但模型尚未看到；此时 owner 可按消息 `id` 撤回。
- `applied`：消息已写入 Working Memory，即将参与下一次模型请求；随后 `session.user_message` 将它作为正式 user turn 广播。
- `removed`：owner 已成功撤回；客户端可将内容恢复为草稿。
- `rejected`：run 失败或取消前未能应用；owner 应将内容恢复为草稿。

Method response 与 notification 共用连接，可能因并发先后到达。客户端必须按 `id` / `client_msg_id` 幂等合并，不能假设 response 一定先于 notification。`session.attach.current_run.pending_steering` 返回当前仍在内存队列中的消息，`pending_asks` / `pending_guards` 返回当前尚未回复的交互，供重连或第三方客户端恢复；两者都不承诺跨 daemon 进程崩溃持久化。

### `agent.usage`

只承载模型使用量、上下文和计时事实。客户端不应从 `agent.delta` 或 `agent.run` 推导 token/context；速度（tokens/s）、缓存命中率等派生值由客户端自己计算。

`duration_ms` 是本次物理模型请求从发出到流结束的墙钟时间，不含重试等待、限速和预处理；`first_token_ms` / `last_token_ms` 是请求发出到首个/最后一个原始模型输出事件的时长，控制事件（role-only、`message_start`、`response.created`、usage、finish）不计入。三者都用字段缺省表达未测量，`0` 是有效值。

生成速度由客户端用 `(output_tokens - 1) / (last_token_ms - first_token_ms)` 计算（`output_tokens >= 2` 且 `last_token_ms > first_token_ms`）；任一条件不满足时不要编造速度。

`context_tokens` 是 provider 实测的 input+output 总量，`estimated_context_tokens` 是与 Suna 内部压缩判断同源的输入估算；客户端主上下文百分比应使用 `estimated_context_tokens / context_window`，`context_tokens` 只作为诊断。

`cache_read_tokens` 与 `cache_creation_tokens` 是 `input_tokens` 的可选明细，已包含在 `input_tokens` 中；汇总时不得重复相加。

### 工具、AskUser、Guard

工具和交互事件保持独立：

- `agent.tool_start` / `agent.tool_guard` / `agent.tool_end` 用于工具展示和 Guard 状态；`tool_end.duration_ms` 是 Guard 通过后到工具返回的执行段耗时，不含审批等待；字段缺省表示未进入执行段，`0` 是有效执行耗时。
- `agent.ask_user` 表示 Agent 需要用户输入；客户端必须调用 `agent.askReply` 回复。
- `agent.guard_confirm` 表示非只读工具操作需要用户确认；客户端必须调用 `agent.guardReply` 回复。

---

## 6. 错误模型

Suna 有三类主要错误对象：

1. JSON-RPC method response error。
2. 模型请求已经发起后的 `ModelError`。
3. 模型请求开始前的结构化 `RunError`。

### JSON-RPC error

method 参数错误、未握手、未知 method、内部错误等通过 JSON-RPC `error` 返回。

结构：

```json
{
  "code":-32602,
  "message":"content is required",
  "data":{"kind":"invalid_request"}
}
```

`data.kind` 是稳定大类，`data.reason` 是客户端需要采取不同恢复动作时的可选细分。客户端应依次判断 `kind → reason → code`，`message` 只用于展示。

公开 code/kind 映射：

| code | kind | 含义 |
|---:|---|---|
| `-32700` | `parse_error` | 输入行不是合法 JSON。 |
| `-32600` | `invalid_request` | JSON-RPC 请求结构无效。 |
| `-32601` | `unsupported_method` | method 不存在或不公开。 |
| `-32602` | `invalid_request` |参数或引用的资源无效。 |
| `-32602` | `session_required` |当前连接需要先 attach session。 |
| `-32602` | `session_busy` | Session/Run 当前由其他流程控制或不允许该操作。 |
| `-32603` | `runtime_unavailable` | Runtime 尚未 ready 或正在停止。 |
| `-32603` | `internal_error` | daemon 内部操作失败。 |
| `-32010` | `handshake_required` | TCP 客户端未先调用 `runtime.hello`。 |

稳定 reason：

| reason |常见 kind |客户端行为 |
|---|---|---|
| `starting` | `runtime_unavailable` | `retryable=true` 时稍后重试。 |
| `stopping` | `runtime_unavailable` |等待 Runtime 重新启动。 |
| `interaction_not_found` | `invalid_request` |刷新或关闭已经过期的 AskUser/Guard 交互。 |
| `interaction_pending` | `session_busy` |先完成当前 AskUser/Guard。 |
| `run_not_steerable` | `session_busy` |将消息保留为下一轮草稿。 |
| `steering_not_found` | `invalid_request` |移除本地已过期的排队消息。 |
| `steering_queue_full` | `invalid_request` |等待消息应用或减少排队内容。 |
| `client_msg_conflict` | `invalid_request` |换用新的 `client_msg_id`。 |

`unsupported_capability` 保留为未来细粒度能力拒绝分类；当前客户端主要通过 Runtime Catalog 在调用前判断能力。

### ModelError

模型请求失败不作为 `agent.sendMessage` response error 返回。`agent.sendMessage` 的 response 只表示“消息已接收”；后续模型失败通过：

```txt
agent.run state=failed error=ModelError
```

下发。

`ModelError` 描述错误事实，不承载 retry、attempt、delay 或 resume 语义；这些属于 `agent.run`。

字段语义：

| 字段 | 说明 |
|---|---|
| `kind` | `http`、`network`、`cancelled`、`internal`、`unknown`。 |
| `message` | 上游可读错误信息。 |
| `status_code` | HTTP 错误状态码。 |
| `code` / `type` | provider 提供的错误 code/type。 |
| `provider` / `model` | 可选诊断信息。 |

### RunError

`RunError` 表示模型请求开始前无法满足的运行前置条件，通过失败的 `agent.run.run_error` 下发；它不替代上游请求失败的 `ModelError`。

| kind | 含义 | 客户端恢复动作 |
|---|---|---|
| `no_model_configured` | 尚未配置可用于新会话的模型。 | 引导用户配置模型。 |
| `session_model_unavailable` | 当前 session 选择的 `model_ref` 已不在模型目录中。 | 保留该 session，不做默认模型 fallback；引导用户更新 `session.update.model_ref`。 |

客户端必须按 `kind` 分支，并可使用 `model_ref` 展示失效的会话模型；不能解析 daemon 的自由文本错误。

---

## 7. Model request recovery

Runner 在模型请求边界做自动 recovery：

- 总恢复预算：2 分钟；不以固定重试次数作为策略约束。
- 退避：初始 2 秒，按 2 倍增长，单次最多 30 秒，并加入 ±20% jitter。
- 仅在尚未产生 assistant/reasoning/tool call 可见输出前自动 retry。
- 重试状态码：HTTP `408`、`425`、`429`、`500`、`502`、`503`、`504`、`520`、`521`、`522`、`523`、`524`、`529`，以及 network / timeout。
- 不根据错误字符串判断是否 retry；用户取消、配置和模型绑定等请求前错误不会进入该 recovery。

retry 期间 daemon 发送：

```txt
agent.run state=retrying phase=model attempt=N delay_ms=... elapsed_ms=... budget_ms=...
```

如果 recovery 耗尽或遇到不可 retry 错误，daemon 发送：

```txt
agent.run state=failed
```

如果同时带 `resume_available=true`，客户端可以让用户通过 `agent.resumeRun` 手动继续。

日志边界：Router 只表示单次物理模型请求；Runner 单独记录 recovery 语义，例如 retrying、recovered 或 exhausted。

---

## 8. Session attach 和 compact 语义

### `session.attach`

`session.attach` 是 Resume 和 Join Active 的共同原语，method response 直接返回 snapshot：

- `session`：session metadata，包括 cwd、`model_ref`、status、client_count 和 message_count。
- `messages`：当前有效历史的展示投影，不是仅最近几条文本，也不是完整事件录像。按原顺序包含 `user` / `assistant` / `tool`；通用字段为 `role / content`，含图片的消息额外提供 `parts`（结构化文本与图片分片，图片分片带 `source`），客户端优先按 `parts` 渲染，无 `parts` 时渲染 `content`。
  - 未压缩声明含 `tool_calls[{id,name,arguments,intent?}]`；工具结果含 `tool_call_id / tool_status / truncated`。客户端按 ID 配对，结果展示应沿实时工具的上限，不把缺失状态猜成成功。
  - 已压缩工具只含 `observed_tools[{name,intent?,status?}]` 和保留的助手正文，不含观察全文、旧参数／结果或可永久复用的调用 ID。按消息内顺序展示简洁工具条目，不制造工具开始／结束事件、计时或子任务运行。
- `compacted`：是否存在较早历史的连续性摘要；不等同于“曾整理过工具”。不返回摘要全文供 UI 展开。
- `compact`：可选 `CompactState`，只恢复当前 `preparing/ready` 轻量状态，不重放旧成果。
- `current_run`：Join running session 时的轻量当前 run 视图，含稳定 `run_id`、`state` 和实时 `can_control`；`state=cancelling` 时 `can_control=false`。`elapsed_ms` 是 attach 时刻已运行的时长，客户端据此恢复本地计时起点。客户端应避免让同一 `run_id` 的迟到快照重新激活已终态运行。`assistant_buffer`/`reasoning_buffer` 是 attach 时刻的流式缓冲快照；`waiting_type`（`ask`/`guard`）表示 run 正在等待的交互类型；`pending_asks` / `pending_guards` 是该 run 尚未回复的交互内容，字段结构与 `agent.ask_user` / `agent.guard_confirm` 相同，`can_reply` 按当前连接计算。客户端按 `id` 幂等恢复卡片，重复通知不得重复创建交互。

`session.attach.require_active=true` 只用于 Join Active 的陈旧 UI 防护；Resume 应传 false 或省略。

snapshot 不保证完整 tool timeline / event replay。

### `session.detach`

`session.detach` 表示当前连接离开当前 session，但保持 transport 连接。官方 TUI 从 Chat 回 Welcome 时会调用它。

### `session.compact`

当前 attached session 空闲且通过既有运行控制准入时，调用 `session.compact`（无参数或 `{}`）。method 只做准入并快速返回：

```json
{"compact_id":"COMPACT_ID"}
```

随后通过 `session.compact_state` 接收生成、等待和终态。优先复用已有候选；无候选才选来源，不保证产生新模型请求或成功释放空间。手动运行的控制权／取消仍走 `agent.run phase=compact` 和 `agent.cancel`，具体摘要结果以 `CompactState` 为准，不从 run 的 `done` 推断一定已采用。

客户端必须处理：

- response 与 notification 可能乱序，按 `compact_id` 关联；同 ID 的终态不得被迟到 preparing/ready 覆盖。
- `preparing/ready` 且无 `wait` 只是后台维护，不把主任务改成 busy，也不更新 ctx。`applied` 才说明已保存并替换历史。
- 主任务触及硬容量时，`wait=hard_limit` 可能伴随该主 run 的 `phase=compact`；它不是独立手动请求。真正失败仍通过原 run 的失败语义报告。
- `skipped/failed/cancelled` 不代表已释放空间；取消也不能撤销已经完成的采用。
- RPC 超时或断线不自动重发可能收费的压缩；重连先读取快照，缺少在途状态不等于应自动补发。

当前 Catalog 使用 `session.compact_state`；旧 `session.compact_result` 不再发送。客户端按 `runtime.hello.catalog.notifications` 判断，不按 Runtime 版本号猜测。用户层流程见[记忆与后台压缩](memory.md)。

---

## 9. Handoff 语义

Handoff 在 daemon 中只表现为 multi-attach、run owner 和权限字段，不引入 host/guest：

- 同一 session 可被多个 client attach。
- 同一 session 同一时间只能一个 active run。
- 当前 run owner 收到 `can_control=true`。
- ask/guard owner 在线时只有 owner `can_reply=true`。
- owner 断开后，daemon 可把 pending ask/guard 重新发给仍 attached 的 client，并让实际回复者成为新的 run owner。
- 重新 attach 正在等待 ask/guard 的 session 时，snapshot 的 `current_run.pending_asks` / `pending_guards` 携带未回复交互与按当前连接计算的 `can_reply`，客户端据此恢复回复卡片。

TUI 的“本会话 / 已加入 / 观察中”是 UI 根据 attach 方式、client_count、status 和权限字段派生的产品表达。

---

## 10. Public / internal 边界

公开支持面以 `runtime.hello.catalog` 为准。第三方 UI 不应该直接读取 `.suna` 内部状态，也不应该自己实现 agent loop。推荐通过 `suna serve --json` 获取 TCP endpoint 后接入。

以下接口偏官方 TUI / local 管理用途，不进入公开 Catalog：

- `daemon.stop`；
- `attachment.status` / `attachment.clear`；
- `debug.*`；
- local transport endpoint、PID 文件、Named Pipe / Unix socket 细节。

内部管理接口的字段仅供官方 TUI/local CLI 使用，第三方客户端不得依赖：`attachment.status` 返回 `{session_id, root, bytes, count}`；`attachment.clear` 返回 `{session_id, root, bytes_removed, count_removed, bytes, count}`；`debug.memory` 返回 `{timestamp, pid, heap_alloc, heap_inuse, heap_idle, heap_released, sys, num_gc, goroutines}`。

关于 `daemon.full_status`：它不在公开 Catalog 中，schema 不承诺稳定；但 daemon 当前会在 run 生命周期结束、config 变更等时机向所有已连接客户端广播它（携带与 `daemon.status detail=true` 相同的结构）。第三方客户端可以监听它刷新状态，但必须按"忽略未知字段"原则处理，且不应将业务逻辑绑定在它必然到达的假设上；公开的替代是主动调用 `daemon.status`。

---

## 11. 演进规则

修改 protocol 时必须遵守：

- `runtime_version` 只用于展示和诊断，不用于判断功能。
-新增公开 method、notification 或 feature 时同步更新 `internal/protocol` Catalog 与本文对应分组，并同步 [Notification 字段参考](#notification-字段参考) 的字段行。
-已有 Catalog 名称的语义保持稳定；增量能力增加新名称。
-客户端只调用 `catalog.methods` 中存在的方法，并按 `catalog.features` 渐进启用细粒度 UI。
-客户端必须忽略未知字段和 notification。
-未知或不支持的 method 只让当前请求失败，不能关闭连接。
-不复用 method 名作为 notification 名，不把 method response 伪装成 notification。
-不让 transport 改变业务语义。
- `agent.delta`、`agent.run`、`agent.usage` 的职责边界不能混淆。

---

## 12. 文档分工

| 文档 | 面向对象 | 职责 |
|---|---|---|
| `docs/tcp-client.md` | 第三方 UI 开发者 | 如何确保 daemon 已启动、连接 TCP、写 JSON-RPC client、调用 method、处理 notification 和错误。 |
| `docs/protocol.md` | Suna 维护者 / transport 实现者 / 高级集成者 | protocol 语义边界、分层约束、错误模型、recovery 和兼容性规则；notification 字段参考。 |
| `docs/architecture.md` | 架构读者 | CLI、TUI、daemon、agent、transport、config、memory、skill、MCP 的整体分层。 |
