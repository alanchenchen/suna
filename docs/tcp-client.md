# Suna TCP 客户端接入指南

> **目标**：让第三方桌面端、IDE 插件、本地 Web gateway、脚本或 AI 编码代理，在不 import Suna Go 包的前提下，接入与官方 TUI **同一份** Suna daemon、session、run 与 handoff。

Suna 只有一个共享 daemon：

```text
官方 TUI ── Unix socket / Named Pipe ─┐
第三方 UI ── TCP NDJSON ──────────────┼─ 同一个 Suna daemon
IDE 插件 ── TCP NDJSON ──────────────┤  ├─ sessions / handoff
本地 gateway ─ TCP NDJSON ───────────┘  ├─ memory / Skill / MCP
                                        └─ Agent / Guard / tools
```

第三方客户端**不是**启动一份私有 Agent runtime，而是连接已有 daemon。因此它可以 attach 到官方 TUI 正在使用的 session、观察 stream，并在 owner 离开且自己仍 attached 时参与 handoff。

---

## 快速接入清单

按以下顺序实现即可：

1. 执行 `suna serve --json`；
2. 从 stdout JSON 读取 `tcp_endpoint`；
3. 建立 TCP 长连接；
4. 按 NDJSON 逐行收发 JSON-RPC；
5. 第一条 request 必须是 `runtime.hello`；
6. 调用 `session.list`，再 `session.create` 或 `session.attach`；
7. 调用 `agent.sendMessage`，并持续消费 notification；
8. 离开当前会话时调用 `session.detach`；关闭客户端时关闭 TCP connection；
9. 若 TCP 连接失败，重新执行 `suna serve --json` 后再连接。

完整 schema 以 [protocol.md](protocol.md) 和 `internal/protocol` 为准；本文优先说明客户端实现路径与必须遵守的行为。

---

## 1. 启动或发现 daemon

执行：

```bash
suna serve --json
```

成功时，stdout 只输出一个 JSON 对象：

```json
{
  "status": "ready",
  "pid": 12345,
  "tcp_endpoint": "127.0.0.1:7632"
}
```

### 客户端必须遵守的启动规则

| 项目 | 规则 |
|---|---|
| 成功判断 | `exit code == 0`，且 stdout 可解析为 JSON。 |
| endpoint | 使用返回的 `tcp_endpoint`，**不要硬编码** `127.0.0.1:7632`。 |
| stderr | 仅用于人类诊断，客户端不要解析 stderr 协议。 |
| 默认端口冲突 | 唯一 Suna daemon 可回退到随机 loopback 端口，返回的 endpoint 才是权威地址；端口回退不会创建第二个 daemon。 |
| `--listen` | 可首次启动时传入 loopback 地址，例如 `suna serve --listen 127.0.0.1:9000 --json`。 |
| 已有 daemon | `suna serve --json` 返回已有 daemon 的实际 PID 和 endpoint，不会重启 session、run 或创建第二个 daemon。 |
| reconnect | daemon 在所有 local/TCP client 离开**约 2 秒**后会按 idle-exit 自动退出；连接失败时再次执行 `suna serve --json`。 |

`serve` 不代表永久常驻 server，也不需要第三方 UI 持有一个额外的 Suna 子进程。它只在 daemon 核心 runtime 进入 `ready` 后返回；此时 Session、配置、内置工具和 Agent 已可用，但 MCP server 可能仍在后台处于 `starting`。

---

## 2. 安全边界

当前 TCP transport：

```text
仅 loopback：127.0.0.1 / ::1
无内置认证
无 TLS
```

这意味着它适用于**可信本机进程**。不要将 Suna 直接暴露到局域网或公网；当前版本会拒绝 `0.0.0.0` 等非 loopback `--listen` 地址。

若未来需要远程 Web 部署，应通过带认证的本地 gateway 或专门设计的认证 transport，而不是直接转发当前 TCP listener。

---

## 3. 传输与 JSON-RPC 规则

TCP 是一条长期连接，framing 为 **NDJSON**：

```text
一行 = 一条完整 JSON 消息
每行必须以 \n 结束
```

### 3.1 Client request

```json
{"jsonrpc":"2.0","id":1,"method":"session.list","params":{"active_only":false}}
```

| 字段 | 要求 |
|---|---|
| `jsonrpc` | 固定为 `"2.0"`。 |
| `id` | 必须是整数；response 会携带相同 ID。 |
| `method` | 例如 `session.attach`、`agent.sendMessage`。 |
| `params` | 建议总是传对象；无参数时传 `{}`。 |

当前不支持客户端 notification 和 string ID。

### 3.2 Daemon response

成功 response：

```json
{"jsonrpc":"2.0","id":1,"result":{"sessions":[]}}
```

失败 response：

```json
{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"content is required","data":{"kind":"invalid_request"}}}
```

有 `id` 的消息是 response，应与 pending request 匹配；response 只会有 `result` 或 `error` 之一。

### 3.3 Daemon notification

```json
{"jsonrpc":"2.0","method":"agent.delta","params":{"kind":"assistant","content":"你好"}}
```

没有 `id`、有 `method` 的消息是 notification。它由 daemon 主动发送，客户端必须与 response **独立分发**。

特别注意：`agent.sendMessage` 的 response 只表示消息已接收；模型文本、工具状态与 run 结果全部来自后续 notification。

### 3.4 顺序保证

response 由连接的请求处理路径写出，notification 由后台事件路径写出，两者共用同一条 socket 但来自不同 goroutine，**相互之间没有顺序保证**：

- response 只按 `id` 与发起的 request 关联，不保证先于或后于任何 notification；
- notification 之间按 daemon 发出顺序到达；
- 客户端不得假设"先发 request 就先收到它的 response"（其它 request 可能插队），也不得假设"response 一定先于该操作触发的 notification"。

正确做法：按 `id` 匹配 response，按 `method` 路由 notification，两者独立处理。

---

## 4. 第一条 request：`runtime.hello`

TCP client 连接后，必须先发送：

```json
{"jsonrpc":"2.0","id":1,"method":"runtime.hello","params":{"client":{"name":"my-ui","version":"1.0.0","type":"desktop"}}}
```

建议字段：

| 字段 | 是否必填 | 说明 |
|---|---:|---|
| `client.name` | 否 | 客户端名称，用于诊断。 |
| `client.version` | 否 | 客户端版本。 |
| `client.type` | 否 | 例如 `desktop`、`ide`、`web_gateway`、`script`。 |

成功后可得到：

```json
{
  "runtime_version":"v0.x.x",
  "transport":"tcp",
  "catalog":{
    "methods":["agent.sendMessage","agent.steer","session.create","config.get"],
    "notifications":["agent.delta","agent.run","agent.steering","config.state"],
    "features":["agent.steer.text","config.model.auth_mode.bearer"]
  },
  "content_sources":{"text":true,"image_path":true,"image_url":true,"image_attachment":true},
  "limits":{"max_tool_result_bytes":16384,"max_steering_messages":32,"max_steering_bytes":65536,"max_image_bytes":10485760}
}
```

`content_sources` 是 `agent.sendMessage` 支持的图片引用来源：`text` 文本；`image_path` 本地路径（`kind:"path"`）；`image_url` http(s) URL（`kind:"url"`）；`image_attachment` 会话附件目录内的文件（`kind:"attachment"`，只能位于 daemon 的 attachments 目录，TUI/App 粘贴图片使用该来源）。`limits` 是协议层硬限制：`max_tool_result_bytes` 单次工具结果截断字节数；`max_steering_messages` / `max_steering_bytes` 运行中消息条数与总字节数上限；`max_image_bytes` 单张图片最大字节数（超出直接拒绝）。

客户端应缓存三组清单，并封装统一判断：

```js
const canCall = (name) => hello.catalog.methods.includes(name);
const canReceive = (name) => hello.catalog.notifications.includes(name);
const canUse = (name) => hello.catalog.features.includes(name);
```

`runtime_version` 只用于展示和诊断，不用于推断功能。客户端必须忽略未知字段和 notification；若误调用不支持的方法，只处理该请求的 `method not found`，连接仍可继续使用。

未握手就调用其他 method 会收到 `handshake_required` 错误。服务端也会关闭长期未完成握手的连接。客户端处理 response error 时按 `data.kind → data.reason → error.code` 分支，`message` 只用于展示；未知 kind/reason 不得关闭连接。完整映射见 [protocol.md](protocol.md#6-错误模型)。

---

## 5. 最小会话流程

### 5.1 MCP 状态快照与增量

调用 `mcp.list` 获取初始快照。每个 server 的 `state` 为：

```text
disabled / starting / active / error
```

后台 MCP 状态变化通过 `mcp.updated` 单项增量发送；客户端按 `server.id` 覆盖本地记录。daemon core ready 不等待 MCP，只有 `active` server 的工具进入模型 Tool Catalog；服务启动完成且目录原子刷新后，daemon 才会广播对应 `active`。

### 5.2 列出 session

```json
{"jsonrpc":"2.0","id":2,"method":"session.list","params":{"active_only":false}}
```

`session.list` 是全局轻量 Session Catalog 的初始快照。客户端应缓存返回的 `SessionInfo`，并在整个连接生命周期内用 `session.updated` 增量更新 metadata、`status` 与 `client_count`，用 `session.deleted` 移除已删除会话；不要仅依赖首次 list 结果判断 active session。

### 5.3 创建 session

`cwd` 必填，它决定 session 的默认工作区与相对路径边界：

```json
{"jsonrpc":"2.0","id":3,"method":"session.create","params":{"cwd":"/absolute/project/path","title":"Project work"}}
```

创建成功后，当前 TCP connection 会自动 attach 到新 session，并返回 `SessionSnapshot`。

### 5.4 Attach 已有 session

```json
{"jsonrpc":"2.0","id":4,"method":"session.attach","params":{"session_id":"SESSION_ID","require_active":false}}
```

如果你的 UI 是“加入正在进行的 run”，传入：

```json
{"session_id":"SESSION_ID","require_active":true}
```

Attach 的 `messages` 来自已保存的有效历史：包含对话正文、未压缩工具声明／结果，以及已压缩工具的 `observed_tools` 标签。不要再依赖旧 `tool_summary`；标签只用于恢复简洁条目，不含观察全文或已删除的参数／结果，不应伪造执行事件、计时或激活子任务面板。`compacted=true` 表示有较早对话摘要，`compact` 可选字段仅恢复在途 `preparing/ready` 状态。完整字段见 [Protocol 的快照说明](protocol.md#sessionattach)。

Attach response 中的 `current_run`、`run_id`、`assistant_buffer` 与 `reasoning_buffer` 用于恢复正在进行的展示；`pending_steering` 是 daemon 已接受但尚未应用的运行中消息，客户端按 `sequence` 显示并按 `can_control` 决定是否允许撤回；`waiting_type` 为 `ask`/`guard` 时，`pending_asks` / `pending_guards` 给出尚未回复的交互（结构与 `agent.ask_user` / `agent.guard_confirm` 相同，`can_reply` 按当前连接计算），客户端按 `id` 幂等恢复回复卡片。同一 `run_id` 已收到终态后，客户端不得被迟到快照重新切回运行态。

未 attach 的客户端只通过 `session.updated` 观察轻量 Catalog 状态。只有 attach 到目标 session 后，才会收到该 session 的 `agent.run`、`agent.delta`、tool、AskUser、Guard、`session.user_message` 等详细事件。

### 5.5 发送消息

```json
{"jsonrpc":"2.0","id":5,"method":"agent.sendMessage","params":{"parts":[{"type":"text","text":"Inspect this repository and explain the architecture."}]}}
```

随后重点消费：

| Notification | 客户端应做什么 |
|---|---|
| `agent.run` | 更新 running / retrying / cancelling / done / failed / cancelled 状态；`cancelling` 不是终态，此时不要再次取消或发送下一条消息。 |
| `agent.steering` | 按消息 ID 合并 queued / applied / removed / rejected；response 与 notification 可能乱序。 |
| `agent.delta` | 追加 assistant 或 reasoning 流式文本。 |
| `agent.usage` | 更新 token、context、耗时统计。 |
| `agent.tool_start` / `agent.tool_guard` / `agent.tool_end` | 展示工具生命周期和结果。 |
| `agent.ask_user` | 展示提问，并由允许回复的 client 回答。 |
| `agent.guard_confirm` | 展示安全确认，并由允许回复的 client 决策。 |
| `agent.interaction_resolved` | 移除对应 AskUser / Guard UI。 |
| `session.updated` | 合并全局 Session Catalog 中的 metadata、`status` 与 `client_count`；该通知会发送给所有已完成握手的客户端，包括未 attach 目标 session 的客户端。 |
| `session.deleted` | 从本地 Session Catalog 移除该 `session_id`；删除后会话记录已不存在，`session.updated` 无法表达。 |
| `session.compact_state` | 按 `compact_id` 合并后台准备、就绪、采用和终态；只有 `applied` 才更新释放空间，普通后台不占用前台 busy。 |
| `session.user_message` | 追加正式 user turn；运行中消息只有在 `applied` 后才由此进入 transcript。 |

`agent.run`、`agent.delta`、`agent.steering`、`agent.usage`、`agent.tool_start`、`agent.tool_guard`、`agent.tool_end` 与 `session.compact_state` 均携带 `session_id` 字段。单 session 客户端可忽略；多 session 并存的客户端用它区分事件归属。

各通知的关键可选字段（未列出的字段一律忽略）：

- `agent.run`：`error` 是 `ModelError`（`kind/message/status_code/code/type/provider/model`），`run_error` 是 `{kind, model_ref}`；两者语义不同，见 protocol.md 错误模型。`attempt/delay_ms/elapsed_ms/budget_ms` 仅 `retrying` 时出现；`duration_ms` 仅终态出现，是整个 run 从创建起的墙钟时间，缺省表示未测量。
- `agent.usage`：`context_tokens` 是 provider 实测的 input+output 总量，`estimated_context_tokens` 是与 Suna 内部压缩判断同源的输入估算；主上下文百分比用 `estimated_context_tokens / context_window`，两者都缺省时才不要自行推算。`cache_read_tokens`/`cache_creation_tokens` 已包含在 `input_tokens` 内，汇总时不得重复相加。`duration_ms` 是本次物理请求从发出到流结束的耗时（不含重试等待、限速和预处理）；`first_token_ms` / `last_token_ms` 是请求发出到首个/最后一个原始模型输出事件的耗时；三者缺省表示未测量，`0` 是有效值。生成速度由客户端用 `(output_tokens - 1) / (last_token_ms - first_token_ms)` 计算，条件不满足时显示占位符。
- `agent.tool_start`：`params` 是工具入参对象，`intent` 是可选意图描述；`run_id` 用于丢弃旧 run 的迟到事件。
- `agent.tool_end`：`result` 是展示用文本（可能被截断），`result_truncated=true` 时 `result_bytes` 给出原始字节数；`error=true` 表示工具执行失败；`duration_ms` 是 Guard 通过后到工具返回的执行段耗时（缺省表示未进入执行段，`0` 是有效值）；`read_image` 的 `metadata` 为 `{kind:"image_loaded", images:[AttachmentRef...]}`。
- `agent.ask_user`：`allow_custom=true` 表示除 `options` 外还接受自定义文本回答；`can_reply=false` 时本客户端只展示不回复。
- `session.user_message`：`message_id`/`client_msg_id` 用于与 steering 消息关联；普通消息可能只有 `parts`。

### 5.6 运行中发送消息

如果 `runtime.hello.catalog.features` 包含 `agent.steer.text`，current run owner 可以在运行期间排队文本消息：

```json
{"jsonrpc":"2.0","id":6,"method":"agent.steer","params":{"run_id":"RUN_ID","client_msg_id":"CLIENT_GENERATED_ID","parts":[{"type":"text","text":"不要修改配置，只检查问题。"}]}}
```

成功 response 返回 canonical message：

```json
{"message":{"id":"STEERING_ID","run_id":"RUN_ID","client_msg_id":"CLIENT_GENERATED_ID","state":"queued","sequence":1,"can_control":true,"parts":[{"type":"text","text":"不要修改配置，只检查问题。"}]}}
```

消息不会打断正在进行的模型请求或 Tool Call。daemon 在完整响应、或同批 Tool Result 全部写回后的安全边界应用；后台摘要准备不改变这一点，未消费的新用户要求会推迟普通候选采用。硬容量等待结束后，下一模型请求前也会再次接收队列，候选不覆盖新增消息。`queued` 时不要把它渲染成正式用户消息，收到 `applied` 后再等待 `session.user_message` 追加 transcript。

撤回尚未应用的消息：

```json
{"jsonrpc":"2.0","id":7,"method":"agent.steerRemove","params":{"run_id":"RUN_ID","id":"STEERING_ID"}}
```

只允许 current run owner 操作；AskUser/Guard 等待、cancelling、终态或错误 `run_id` 会被拒绝。第一版只支持文本，不支持附件、任意排序或编辑。`client_msg_id` 用于请求重试幂等，相同 ID 不得携带不同内容。

`agent.steering` 的 `state`：

```text
queued / applied / removed / rejected
```

- `removed`、`rejected`：owner 可将消息内容恢复为输入草稿；
- `applied`：消息已进入 Working Memory，不能撤回；
- response 与 notification 可能先后乱序，客户端必须按 `id` 和 `client_msg_id` 幂等处理；
- `session.attach.current_run.pending_steering` 用于恢复当前 daemon 进程内的待处理队列；`pending_asks` / `pending_guards` 用于恢复尚未回复的 ask/guard 交互。

### 5.7 Detach

不再使用当前 session 时：

```json
{"jsonrpc":"2.0","id":6,"method":"session.detach","params":{}}
```

持久化 history 不会被删除。

当最后一个 attached client 离开时，正在执行的 run（包括等待 ask/guard 交互的 run）不会被打断：detach 只是退出观察，run 继续在 daemon 后台执行，runtime 保持常驻；重新 attach 可恢复展示、通过 snapshot 的 `pending_asks` / `pending_guards` 恢复待回复交互并接管控制权。`running` / `compacting` 这类无需用户参与的后台 run 会阻止 daemon 退出；等待 ask/guard 的 run 需要客户端回复才能推进，不会阻止 daemon 退出。run 结束后 runtime 变为 idle，无客户端时卸载内存状态；后续 attach 仍可从持久化数据恢复 session。

---

## 6. Method 参数与结果参考

本节覆盖 catalog 中所有 method 的 params/result 字段。第 5 节已有完整 JSON 示例的方法不再重复；未列出的字段一律忽略（向前兼容约定）。

### agent.cancel / agent.resumeRun

两者都不接受 params（传 `{}` 或省略），成功时 result 为空对象。`agent.cancel` 请求取消当前 run；进入 `cancelling` 后重复取消幂等。`agent.resumeRun` 只在最近一次 `agent.run` 携带 `resume_available=true` 后可用，否则返回 `session_busy`。

### session.compact

仅在已 attach 的空闲会话调用，无参数或传 `{}`。先检查 Catalog 同时支持 `session.compact` 与 `session.compact_state`。

```json
{"jsonrpc":"2.0","id":8,"method":"session.compact","params":{}}
```

成功 result 快速返回 `{"compact_id":"COMPACT_ID"}`，不是完整模型生成结果。后续通知例如：

```json
{"jsonrpc":"2.0","method":"session.compact_state","params":{"session_id":"SESSION_ID","compact_id":"COMPACT_ID","kind":"tools","state":"preparing","wait":"manual"}}
{"jsonrpc":"2.0","method":"session.compact_state","params":{"session_id":"SESSION_ID","compact_id":"COMPACT_ID","kind":"tools","state":"applied","result":{"before_tokens":180000,"after_tokens":130000,"context_window":400000}}}
```

`state` 为 `preparing / ready / applied / skipped / failed / cancelled`，后四项是终态。无 `wait` 是后台维护；`manual` 是手动等待；`hard_limit` 是主任务容量等待。只有 `applied.result` 表示已采用，不能把 `ready` 当成空间已经释放。控制权与取消仍走 `agent.run` / `agent.cancel`。

response 与 notification 可能乱序，需按 ID 合并并防止终态倒退。请求超时或断线后不自动重发压缩；重连读取快照，再由用户决定下一步。更多字段和错误边界见 [Protocol](protocol.md#sessioncompact)，用户使用说明见[记忆与后台压缩](memory.md)。

### session.update

更新当前 attached session 的 title 或模型选择：

| 字段 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `session_id` | string | 是 | 当前 attached session 的 ID。 |
| `title` | string? | 否 | 新标题。字段缺失表示不修改。 |
| `model_ref` | string? | 否 | 新模型引用。字段缺失表示不修改；更新时 session 必须 idle，否则返回 `session_busy`。 |

presence 语义：`title`/`model_ref` 字段缺失与显式 `null`/空串不同，只有字段出现才会覆盖。返回更新后的 `SessionSnapshot`（结构同 `session.attach` result）。

### session.delete

| 字段 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `session_id` | string | 是 | 要删除的 session ID。 |

约束：不能删除当前连接 attached 的 session、active session 或仍有 client attached 的 session。成功返回 `{"deleted":true}`。

### session.usage

无 params。返回当前 daemon 进程的用量摘要：

```json
{"today":{"input_tokens":100,"output_tokens":50,"cache_read_tokens":80,"cache_creation_tokens":10,"duration_ms":4200,"requests":2},"week":{...},"month":{...}}
```

三个周期字段结构相同（`input_tokens` / `output_tokens` / `cache_read_tokens` / `cache_creation_tokens` / `duration_ms` / `requests`）；命中率与平均耗时由客户端计算。

### daemon.status

| 字段 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `detail` | bool | 否 | 传 `true` 返回 memory/sessions/usage 统计。 |

result 字段：

| 字段 | 类型 | 说明 |
|---|---|---|
| `state` | string | `starting / ready / stopping`。 |
| `pid` / `uptime` / `connections` | int/string/int | 进程信息。 |
| `tcp_endpoint` | string? | TCP transport 的实际 endpoint。 |
| `agent_status` | string | 当前 agent 状态。 |
| `provider` / `model` | string? | 默认模型信息。 |
| `context_tokens` / `context_window` | int? | 默认模型的上下文统计。 |
| `memory` / `sessions` / `usage_today` | object? | 仅 `detail=true` 时出现。`memory` 为 `{active, core, queued}`；`sessions` 为 `{active, completed, last_id?}`；`usage_today` 为今日 `UsagePeriod`（`input_tokens` / `output_tokens` / `cache_read_tokens` / `cache_creation_tokens` / `duration_ms` / `requests`）。 |
| `triggers` | int | 预留字段，当前恒为 0。 |

### config.get

无 params。返回完整配置：

| 字段 | 类型 | 说明 |
|---|---|---|
| `models` | array | 模型条目数组，字段见下方模型对象表。 |
| `active_model` | string | 当前激活模型的 `model_ref`。 |
| `locale` / `theme` / `guard_mode` / `workspace` | string? | 通用配置。 |

### config.set

通过 `action` 字段选择操作：

| action | 必填 params | 语义 |
|---|---|---|
| `upsert_model` | `model`（见下方模型对象表） | 创建或更新模型；`model_ref` 指定更新目标，缺省表示新建。 |
| `delete_model` | `model_ref` | 删除指定模型；若它是激活模型，daemon 自动切换到剩余第一个模型。 |
| `activate_model` | `active_model` | 切换默认模型；模型必须存在。 |
| `update_general` | `locale` / `theme` / `guard_mode` / `workspace` 中至少一项 | 更新通用配置；字段缺失表示不修改。 |

与凭证相关的可选字段：

- `api_key`：配合 `upsert_model` 使用，为 `model.provider` 对应的 provider 写入 API Key；Key 按 provider 存储并共享给同 provider 的所有模型。
- `delete_api_key`：配合 `delete_model` 使用，删除该 provider 的 API Key；仅当删除后没有其他模型仍引用该 provider 时生效。

所有 action 成功后都返回更新后的完整配置（同 `config.get` result），并向所有客户端广播 `config.state`。

#### 模型对象（`ConfigModel`）

| 字段 | 类型 | 说明 |
|---|---|---|
| `provider` | string | 凭证命名空间与 `model_ref` 前缀。 |
| `protocol` | string | `openai_chat` / `openai_responses` / `anthropic`。 |
| `auth_mode` | string | `default` / `bearer` / `both`；`bearer`/`both` 仅 Anthropic 支持，由 catalog feature 控制。 |
| `model` | string | 模型 ID；与 `provider` 组成 `model_ref="provider/model"`。 |
| `base_url` | string | 模型请求端点。 |
| `context_window` | int | 上下文窗口 token 数。 |
| `max_output_tokens` | int | 单次请求最大输出 token 数。 |
| `strengths` | string[] | 能力描述，供主 Agent 选择 subtask 模型。 |
| `subtask_for` | string[] | subtask 候选可见性 glob 过滤器。 |
| `reasoning` | object | 协议相关 reasoning 扩展字段。 |
| `temperature` | float? | 模型级采样温度；省略或 `null` 表示未配置。 |
| `has_api_key` | bool? | 该 provider 是否已保存 API Key（仅响应）。 |
| `api_key_hint` | string? | 脱敏 Key 提示（仅响应，不可回写）。 |

### config.discoverModels

```json
{"jsonrpc":"2.0","id":9,"method":"config.discoverModels","params":{"provider":"example-provider"}}
```

同步响应 `{"status":"processing"}` 只表示已受理；结果通过 `config.models_result` 通知回传 `{provider, models, error_message}`。详见本文后的 `config.discoverModels` 说明。

### memory.list / memory.delete / memory.clear

`memory.list` 无 params，返回 `{"memories":[...]}`；每个条目：

| 字段 | 类型 | 说明 |
|---|---|---|
| `id` | string | memory ID，删除时使用。 |
| `content` | string | 记忆内容。 |
| `kind` | string | 记忆类别。 |
| `tags` | string[]? | 标签。 |
| `priority` | int | 优先级。 |
| `is_core` | bool | 是否核心记忆。 |

`memory.delete` 传 `{"id":"MEMORY_ID"}`，返回 `{"deleted":bool}`。`memory.clear` 无 params，返回 `{"deleted_count":int}`。

### skill.list / skill.set

`skill.list` 无 params，返回 `{"skills":[...]}`；每个条目：

| 字段 | 类型 | 说明 |
|---|---|---|
| `name` | string | Skill 名称。 |
| `description` | string? | 描述。 |
| `scope` | string | `global` 或 `project`。 |
| `can_toggle` | bool | 是否允许启用/禁用（project scope 恒为 false）。 |
| `enabled` | bool | 当前是否启用。 |
| `valid` | bool | Skill 是否有效。 |
| `reasons` | string[]? | 无效或禁用原因。 |
| `path` | string? | project Skill 的精确路径。 |
| `error` | string? | 加载错误。 |

`skill.set` 传 `{"name":"NAME","scope":"global","enabled":false}`；`scope` 缺省为 `global`。project scope 不允许 toggle，会被拒绝。

### mcp.list / mcp.toggle / mcp.reload

`mcp.list` 无 params，返回 `{"servers":[...]}`；每个条目：

| 字段 | 类型 | 说明 |
|---|---|---|
| `id` / `name` | string | server 标识与显示名。 |
| `transport` / `command` | string? | 传输类型与启动命令。 |
| `state` | string | `disabled / starting / active / error`。 |
| `tool_count` | int | 已注册工具数。 |
| `error` | string? | 最近一次错误。 |

`mcp.toggle` 传 `{"name":"NAME","active":bool}`；`mcp.reload` 传 `{"name":"NAME"}`。两者都返回 `{"status":"ok"}` 形态的确认，实际状态变化通过 `mcp.updated` 通知推送。

---

## 7. 多客户端与 handoff

多个客户端可以 attach 到同一个 session：

```text
Client A（官方 TUI）发起 run
Client B（IDE）attach 同一 session
→ B 可观察 stream、tool、run state
→ A 离开，但 B 仍 attached
→ B 可接手 AskUser 或 Guard confirmation
```

规则：

- 每个 session 同一时间只允许一个 active run；
- 当前 run 有一个 owner；其他 attached client 可观察；
- owner 离开且还有其他 attached client 时，等待中的 interaction 可 handoff；
- 回复 AskUser/Guard 的 client 必须仍 attach 到该 session，且必须被 daemon 允许。

回复 AskUser：

```json
{"jsonrpc":"2.0","id":7,"method":"agent.askReply","params":{"id":"ASK_ID","answer":"Continue"}}
```

回复 Guard：

```json
{"jsonrpc":"2.0","id":8,"method":"agent.guardReply","params":{"id":"GUARD_ID","decision":"approve"}}
```

`decision` 只能是 `approve` 或 `reject`。

---

## 8. 可直接复用的 Node.js 最小客户端

下面的示例负责：启动/发现 daemon、TCP 连接、NDJSON 分帧、request/response 匹配、notification 分发与握手。

```js
import { execFile } from "node:child_process";
import { createConnection } from "node:net";
import { createInterface } from "node:readline";
import { promisify } from "node:util";

const execFileAsync = promisify(execFile);

export class SunaClient {
  static async connect({ bin = "suna" } = {}) {
    const { stdout } = await execFileAsync(bin, ["serve", "--json"]);
    const { tcp_endpoint } = JSON.parse(stdout);
    const [host, portText] = tcp_endpoint.split(":");
    const socket = createConnection({ host, port: Number(portText) });
    await new Promise((resolve, reject) => {
      socket.once("connect", resolve);
      socket.once("error", reject);
    });

    const client = new SunaClient(socket);
    await client.request("runtime.hello", {
      client: { name: "example-ui", version: "1.0.0", type: "node" },
    });
    return client;
  }

  constructor(socket) {
    this.socket = socket;
    this.nextID = 1;
    this.pending = new Map();
    this.handlers = new Map();

    createInterface({ input: socket }).on("line", (line) => {
      if (!line.trim()) return;
      this.#handle(JSON.parse(line));
    });
    socket.on("error", (err) => this.#rejectAll(err));
    socket.on("close", () => this.#rejectAll(new Error("Suna TCP connection closed")));
  }

  request(method, params = {}, timeoutMs = 30_000) {
    const id = this.nextID++;
    const payload = { jsonrpc: "2.0", id, method, params };
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(new Error(`request timeout: ${method}`));
      }, timeoutMs);
      this.pending.set(id, { resolve, reject, timer });
      this.socket.write(`${JSON.stringify(payload)}\n`, (err) => {
        if (!err) return;
        clearTimeout(timer);
        this.pending.delete(id);
        reject(err);
      });
    });
  }

  on(method, handler) {
    const handlers = this.handlers.get(method) ?? [];
    handlers.push(handler);
    this.handlers.set(method, handlers);
  }

  close() {
    this.socket.end();
  }

  #handle(message) {
    if (Number.isInteger(message.id)) {
      const pending = this.pending.get(message.id);
      if (!pending) return;
      clearTimeout(pending.timer);
      this.pending.delete(message.id);
      if (message.error) {
        const err = new Error(message.error.message);
        err.code = message.error.code;
        err.data = message.error.data;
        pending.reject(err);
      } else {
        pending.resolve(message.result);
      }
      return;
    }
    if (message.method) {
      for (const handler of this.handlers.get(message.method) ?? []) {
        handler(message.params);
      }
    }
  }

  #rejectAll(error) {
    for (const [id, pending] of this.pending) {
      clearTimeout(pending.timer);
      pending.reject(error);
      this.pending.delete(id);
    }
  }
}
```

使用示例：

```js
const suna = await SunaClient.connect();
try {
  const sessions = await suna.request("session.list", { active_only: false });
  const snapshot = await suna.request("session.create", {
    cwd: process.cwd(),
    title: "Example",
  });

  let answer = "";
  suna.on("agent.delta", ({ kind, content }) => {
    if (kind === "assistant") answer += content;
  });
  suna.on("agent.run", ({ state, error, message }) => {
    if (state === "done") console.log(answer);
    if (state === "failed") console.error(error ?? message);
  });

  await suna.request("agent.sendMessage", {
    parts: [{ type: "text", text: "Explain this project." }],
  });
} finally {
  await suna.request("session.detach", {}).catch(() => {});
  suna.close();
}
```

> 上例假设 endpoint 是 IPv4。若你的客户端要支持 `[::1]:port`，请使用语言标准库的 host/port parser，而不是手动 `split(":")`。

`config.get` / `config.set` 模型对象的可选 `auth_mode` 由 Feature 清单控制：

- `config.model.auth_mode.bearer`：可使用 `bearer`；
- `config.model.auth_mode.both`：可使用 `both`。

Feature 缺失时隐藏对应 UI。`config.set/upsert_model` 编辑已有模型时使用字段 presence 语义：缺失字段保持原值，显式字段才覆盖；`auth_mode="default"` 恢复默认，`strengths=[]`、`subtask_for=[]`、`reasoning={}` 显式清空，`temperature=null` 显式清空该配置。创建新模型时，必填字段仍按现有规则校验，缺失的可选字段使用 Runtime 默认值。`config.get` 返回的模型条目含 `has_api_key` 与脱敏的 `api_key_hint`（如 `sk-••••abcd`），提示只用于展示，客户端不得回写。

`config.discoverModels` 异步拉取 provider 的可用模型：请求只传 `provider`，同步响应 `{"status":"processing"}`，结果通过 `config.models_result` 通知回传 `{provider, models, error_message}`。路径由 SDK 按协议拼接（OpenAI: `{base_url}/models`，Anthropic: `{base_url}/v1/models`），与模型请求的 base_url 语义一致。错误脱敏，不返回 API Key。

```json
{"provider":"example-provider","protocol":"anthropic","auth_mode":"bearer","model":"example-model","base_url":"https://api.example.com","context_window":200000,"max_output_tokens":8192,"temperature":null,"has_api_key":true,"api_key_hint":"sk-••••abcd"}
```

---

## 9. 交给 AI 编码代理的最小任务描述

如果要让 AI agent 实现一个 Suna client，可直接提供以下约束：

```text
实现一个 Suna TCP JSON-RPC client：
1. 执行 `suna serve --json`，解析 stdout 的 tcp_endpoint；
2. 使用长期 TCP connection 和 NDJSON，一行一条 JSON；
3. 第一条 request 必须是 runtime.hello；缓存返回的 methods / notifications / features 功能清单；
4. 用整数 request ID 和 pending map 匹配 response；
5. 独立分发无 ID 的 daemon notification，并忽略未知 notification；
6. 只调用 catalog.methods 中存在的方法，按 catalog.features 渐进启用可选 UI；
7. 先 session.list，再 session.create 或 session.attach；
8. agent.sendMessage 的 response 只表示 accepted；真实输出来自 agent.delta / agent.run；
9. 每个 method 的 params/result 字段表见第 6 节；未列出的字段一律忽略；
10. session.attach 返回的 messages 每条含 role 与 content；含图片的消息额外提供 parts（结构化文本与图片分片，图片分片带 source），客户端应优先按 parts 渲染，无 parts 时渲染 content；
11. UI 离开 session 时调用 session.detach；断线后重新 serve 并重连；
12. 不要访问 Suna 内部文件、SQLite、Agent 或 Go 包；所有业务交互走 protocol。
```

协议字段、完整方法与错误语义请见 [protocol.md](protocol.md)。
