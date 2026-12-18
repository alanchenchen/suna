# 性能优化

本文集中记录 Suna 当前已经实现的性能优化。它只描述当前代码事实，不把 `plans/` 中的未来方向或待验证假设当作已完成能力。

Suna 的性能目标不是通过降低交互体验来省资源，而是在保持 TUI 实时反馈、模型流式输出和安全边界的前提下，减少不必要的传输、渲染、上下文和本地计算开销。

## 总体原则

- **业务语义不下放到 TUI**：TUI 只做交互和渲染，daemon / agent / runner 负责模型、工具、安全、记忆和持久化。
- **稳定前缀优先**：system prompt、项目指令、Skill index 和 tool schema 尽量稳定，降低模型前缀缓存失效概率。
- **长历史分层整理、显示窗口化**：模型使用同一份有效历史的投影，较早工具优先转成观察，必要时再归纳较早对话；TUI transcript 使用业务层虚拟滚动、流式尾部窗口和展示预算，不把完整历史交给 viewport。
- **关键事件不延迟**：stream/reasoning 文本可以短周期合并，tool、ask、guard、done、error、usage 等关键事件必须及时 flush。
- **有界缓存和有界输出**：渲染缓存、工具结果、文件变化统计和压缩请求都按各自预算限制，避免无意处理无限内容；这不代表大窗口请求没有 CPU、内存或 IO 成本。

## Daemon / IPC 流式传输

### 文本 micro-batching

daemon 在 agent 事件出口对 `agent.delta` 文本做传输级 micro-batching：

- 默认 8ms flush 一次。
- 单类文本 batch 超过 32KB 立即 flush。
- 只合并文本 delta，不合并 tool、ask、guard、done、error、cancelled、usage 等状态事件。
- 遇到关键事件前会先 flush pending 文本，避免结束状态被旧 delta 堵住。

相关代码：

- `internal/daemon/service.go`
- `internal/daemon/stream_batcher.go`
- `internal/daemon/stream_batcher_test.go`

这个优化减少 local JSON-RPC notification 数量和 TUI 消息压力，但不改变模型输出文本，也不丢弃 delta。

### 有界事件缓冲

Adapter chunk channel 和 agent event channel 使用有界缓冲，吸收高速碎片化 SSE 的短时尖峰，同时避免 daemon 常驻内存无限增长。

相关代码：

- `internal/model/adapter.go`
- `internal/agent/events.go`

### 连接和写阻塞边界

local transport 发送带 context timeout；daemon 可以支持多个本地连接，并按连接维护 event sink。TUI 的 notification 读取不直接在 UI 渲染上阻塞，避免客户端渲染速度轻易反压 daemon 事件生产。

相关代码：

- `internal/transport/local`
- `internal/tui/local_commands.go`
- `internal/tui/events/events.go`

## Adapter streaming 兼容性

OpenAI Responses 和 OpenAI-compatible Chat streaming 使用 `openai-go` stream；Suna 注册兼容 `text/event-stream` decoder：

- 跳过 heartbeat / comment-only SSE event。
- 跳过空 `data:` event。
- 正常 JSON data 和 `[DONE]` 保持原语义。
- OpenAI-compatible header normalizer 不覆盖 `Accept`，避免破坏 SDK SSE 协议协商。

相关代码：

- `internal/model/sse_decoder.go`
- `internal/model/sse_decoder_test.go`
- `internal/model/openai_chat_adapter.go`
- `internal/model/openai_responses_adapter.go`

这个优化提升中转站兼容性，避免空 SSE payload 被当作 JSON 解析导致 `unexpected end of JSON input`。

## 上下文与模型请求

### 工具优先的后台压缩

Suna 提前生成摘要候选，容量允许时前台继续工作；先整理较早工具，必要时才归纳较早对话，避免每次都把原始讨论压成短摘要。候选准备不改当前历史，采用前复核来源与收益，并保留准备期间新增的消息。

- 压缩使用完整请求预算，包含 system、工具定义、历史摘要、消息、画像和图片估算，不靠省略固定开销伪装能装下。
- 每个独立上下文最多一个在途或就绪候选，主／子任务共用一个生成槽；普通无槽跳过，避免排队积压大快照。
- 普通周期先本地规划工具与必要头部，同一份请求只发不重叠来源和去重背景；候选仍延后采用以保护主请求缓存。手动与硬容量等待复用已有候选；每个候选只请求一次，后台失败退避后由后续维护边界重新规划，同源无收益不反复付费。
- 普通后台生成失败不阻断仍有容量的主任务；达到硬边界时等待或明确失败，不硬裁剪继续。
- 替换历史时复制新的消息 slice，避免仍引用已退出历史的 backing array；不另建原文档案。

水位、输出预留和估算安全垫的精确定义集中见[记忆与后台压缩](memory.md#容量和调度)，这里不重复维护公式。

相关代码：

- `internal/runner/context_budget.go`、`context_memory.go`
- `internal/memory/compact_plan.go`、`compress.go`、`history.go`
- `internal/agent/memory.go`
- `internal/model/session_state.go`

### 会话整理的本地开销

后台生成摘要的模型耗时，与 Suna 本地 CPU／分配／磁盘成本需要分开看。目前已减少以下可避免开销：

- token 估算不再对每个 ASCII 字符做冗余 Unicode 查询，估算结果不变；
- 恢复后无文本缓存的单块正文直接复用字符串，不复制全文；
- 检查点直接把 JSON 编码到字符串，减少中间字节副本，同时保持原持久化内容；
- 摘要规划增量计算来源／背景成本，只序列化实际选区，不为无关长尾编码 JSON；头部扫描只记录边界，最后构造一次候选，避免逐边界复制历史；估算时直接统计编码器输出，不再复制整段 JSON 字节和字符串。
- 来源指纹直接使用标准 JSON 编码到 SHA-256，不维护自定义正文分帧或跨请求缓存；清理时全部有效键已找到便结束扫描。明确保留的工具组不构造无用替换对象。

本次统一规划的独立微基准（同机、三次运行）另记录如下；这里的分配是每次操作累计分配，不是活跃堆或 RSS，不能与下面的整轮耗时混用：

| 操作 | 500k 优化前 → 后 | 1M 优化前 → 后 |
|---|---:|---:|
| 选区累计分配 | 约1.10MB → 0.10MB | 约2.00MB → 0.10MB |
| 选区耗时 | 约1.13ms → 1.1–1.2ms | 约2.15ms → 2.1–2.2ms |
| 来源指纹清理耗时（标准 JSON＋SHA-256） | 约1.50ms | 约2.93ms |
| 有效结果本地替换耗时 | 约0.17ms | 约0.32ms |

为降低维护成本，没有保留自定义正文分帧哈希：1M历史整批指纹清理约2.9ms，单份计划指纹约0.66ms；它在压缩维护边界执行，不在逐 token 热路径。保留标准实现，不为这一级开销增加专用状态。

这些只覆盖本地算法，不能推导模型生成更快或真实费用固定下降。没有为优化增加全局池、跨请求正文缓存或后台执行器。

本地隔离验证使用 Apple M4、darwin/arm64、Go 1.27.1：约 500k／1M token 历史，10 个立即返回的工具，实际 Runner／Agent／SQLite 链路，一轮含两次本地模拟响应和 13 次保存；没有真实模型耗时。前后交替运行三组的中位数如下：

| 混合工具观察的历史 | 优化前 | 优化后 |
|---|---:|---:|
| 500k，单会话一轮 | 132ms | 105ms |
| 1M，单会话一轮 | 257ms | 198ms |
| 500k，3 会话同时完成一轮 | 307ms | 268ms |
| 1M，3 会话同时完成一轮 | 582ms | 555ms |

这些是一次隔离测量记录，不是所有机器的承诺，也不是 TUI 帧率或模型响应速度。临时全链路探针已清理；持续维护的微基准可以重新运行：

```bash
go test ./internal/model -run '^$' -bench 'Benchmark(EstimateTokensLargeText|MessageTextSingleBlock)$' -benchmem
go test ./internal/memory -run '^$' -bench '^BenchmarkLargeSessionMemory$' -benchmem
```

三个约 1M 历史会话连续完成 780 次保存时，显式回收后的活跃堆约 7.7–7.8MiB、goroutine 数稳定，SQLite `quick_check` 正常；另一次独立压力进程峰值 RSS 约 171MiB。活跃堆、RSS、累计分配是不同口径，这些都不是完整 daemon＋TUI 的固定占用或长期无泄漏保证。

**仍有真实成本：每个必要检查点会完整序列化并写入有效历史。**快工具、大历史和多会话同时写库会累积 CPU、GC、磁盘及写锁等待；本地取消也不能撤销已发生的 IO。不以减少必要保存、降低 SQLite 持久化可靠性或把失败隐藏到异步队列来换取更漂亮的数字。

### 数据库文件不保留空洞

`audit_log` 和 `usage_log` 按 30 天保留期删除，但 SQLite 默认只把删除的页放进 freelist，文件不会缩小。库文件因此可能长期大于有效数据，尤其是一次性删除大量过期行之后。

连接串固定声明 `auto_vacuum=FULL`，由 SQLite 在每次提交时把空闲页归还文件。该模式只能在建库时生效，因此升级用户的旧库会在打开时用一次 `VACUUM` 完成切换；切换后模式写在库头，旧版本二进制也会继续按该模式回收。`VACUUM` 需要约等于库大小的临时空间并独占连接，调用点在构造 daemon 之前，失败只记录日志而不阻止启动。

代价是每次提交多一次页移动：实测 3 个约 1MB 会话的检查点写入反而更快（128ms → 109ms，页更紧凑），prune 型批量删除慢约 5%。

### 缓存友好请求结构

模型请求保持自然前缀稳定：

- tool schema 由 `tools.Manager` 统一维护，顺序和 schema 尽量稳定。
- tool definitions 每次请求都计入上下文，因此 description 和参数说明保持紧凑、单意，避免冗长重复；默认值/上限统一写成 `Default X, max Y` 形式。
- user profile memory 靠近 latest user，而不是插在 prior conversation 前破坏大段前缀。
- Suna 不注入 Anthropic `cache_control`：当前 SDK 固定 `anthropic-version: 2023-06-01`，该版本面没有顶层字段，块级断点则需要按模型逐个验证；等 SDK 版本面明确后再开启。
- OpenAI 系协议发送 `prompt_cache_key`，按端点、模型、会话和 purpose 分片。各 purpose 的 system 前缀互不重叠，共用分片只会让可复用前缀失配。

相关文档：

- `docs/design.md`
- `docs/architecture.md`

## 记忆与后台整理

user profile memory 不保存完整对话，也不保存项目任务日志。主链路只用规则提取结构化候选进入 `memory_queue`，daemon worker 再批量合并：

- 候选提取不调用 LLM，避免每轮对话增加额外模型请求。
- `memory_queue` 只保存结构化候选，不保存原始长对话。
- worker 默认按 batch size / timeout 处理，少量候选不会永远停留在队列。
- daemon 退出时不强制 drain 未处理队列；pending item 留在 SQLite，下次启动后继续处理。

相关代码：

- `internal/memory/queue.go`
- `internal/memory/worker.go`
- `internal/memory/active.go`
- `internal/memory/store.go`

### 同源历史恢复

会话不再维护独立的 UI-only 工具聚合。`memory.Message` 保存单份有效历史，模型投影读取工具观察正文；UI 快照只读取工具名、意图和状态等标签，不复制观察全文。未压缩工具沿用既有详情展示上限；压缩后不保留原参数／结果供展开，恢复不伪造原生执行事件或激活子任务面板。

保存／恢复使用 `internal/memory/conversation.go`、`messages.go`，快照与展示使用 `internal/daemon/session_manager.go`、`internal/protocol/messages.go`、`internal/tui/compact.go`。

## 工具和大输出控制

### 工具结果上下文截断

工具结果进入模型历史前有安全限额：不超过 50KiB 时原样保留，超过后按最多 500 行／50KiB 截断。它与后台语义摘要是两回事。TUI 实时及恢复结果沿用 16KiB 展示上限；Ctrl+T 能展开的是仍保留的详情，不能取回已截断或已被摘要替换的原结果。

相关代码：

- `internal/memory/messages.go`
- `internal/runner/runner.go`
- `internal/daemon/service.go`
- `internal/agent/tools.go`

### 文件变化统计有上限

文件写入 / 编辑返回摘要时，不生成完整 diff。行数统计只在变化片段较小时使用 LCS；变化过大时退化为前后缀差异统计，避免 `O(n*m)` 计算爆炸。

相关代码：

- `internal/tools/builtin/filechange.go`
- `internal/tools/builtin/writefile.go`
- `internal/tools/builtin/editfile.go`

### 精确编辑失败诊断

`editfile` 成功路径仍只做原有精确替换，不执行模糊写入。失败路径逐行扫描文件，不再为整份文件和 `old_string` 创建行切片；候选排序最多比较前 8 行、每个候选的前 4KiB，选中后仅一次完整前缀比较定位原始差异。输出保留整条差异行，使用标准库转义缩进、尾空白、换行、不可见字符和无效 UTF-8 字节；不会将归一化后的候选文字当作可直接替换的原文。

本地微基准（Apple M4、darwin/arm64、Go 1.27.1，同机各三次）中，约 1MB 普通代码的诊断从约 0.38ms／328KB 累计分配变为约 0.28ms／0.87KB；一万个重复代码块从约 0.56ms／484KB 变为约 0.89ms／0.91KB，因为现在实际比较上下文以避免指错块。100KB 单行完整转义约 0.33ms，相比旧版未经转义的回显更慢，但不为少见长行增加自定义编码器，也不截去模型修正所需的真实字节。成功替换基准约 0.70ms、一次结果字符串分配，未增加诊断扫描。

候选位置只是诊断建议，不保证唯一；有限窗口无法区分时明确提示读取目标范围。上述数字不包含磁盘读写、Guard、模型响应或完整 Agent 循环。

### 内置工具输出边界

- `exec` 前台 stdout / stderr 分别做有界 head/tail 收集；后台输出使用有界 cursor ring，`status` 只返回 cursor 之后仍保留的增量。
- `exec` 后台任务有硬上限：每个 session 最多 8 个 active、全局最多 32 个 active；完成记录每个 session 最多 32 个、全局最多 128 个，默认保留 15 分钟并每 30 秒回收一次。
- `exec` timeout、cancel、stop 和生命周期 cleanup 都使用固定有界的进程树终止、Wait 与 pipe drain 窗口，避免后代持有管道导致工具无限等待。
- `http` 默认限制响应 body，可通过 `max_body_bytes` 调整。
- `readfile` / tail 相关逻辑按行范围、tail 或块读取，避免无意读取超大内容。
- `read_image` 受 `media.Store.ValidateImage` 约束（MIME 白名单、10MB 上限、attachment 目录约束、symlink 拒绝）；base64 只在模型请求阶段临时生成。图片块只活当前 run：工具产出的图片消息不落库，用户图片保留结构化内容块但请求时降级为文字引用；同次工具批次去重，后续再次读取仍可重新发送图片。
- `search` 支持目录和单文件搜索，`auto` 模式按 path / symbol / content 分组返回少量上下文；其中 symbol 是文档标题、配置段/key、常见定义/声明等轻量结构入口，不限于代码。仍默认排除常见依赖、构建、缓存和敏感文件，并限制单文件大小、扫描文件数、结果数和输出字节数。空结果或截断诊断写入正文，不破坏 TUI metadata contract。

相关代码：

- `internal/tools/builtin/exec.go`
- `internal/tools/builtin/exec_process.go`
- `internal/tools/builtin/exec_output.go`
- `internal/tools/builtin/exec_registry.go`
- `internal/tools/builtin/process_unix.go`
- `internal/tools/builtin/process_windows.go`
- `internal/tools/builtin/http.go`
- `internal/tools/builtin/readfile.go`
- `internal/tools/builtin/read_image.go`
- `internal/tools/builtin/readtail.go`
- `internal/tools/builtin/search.go`
- `internal/tools/builtin/search_format.go`

## TUI 流式与渲染

### TUI notification batching

TUI notification pump 会合并连续 `agent.delta` 文本：

- 默认约 8ms flush 一次。
- 非文本事件前先 flush pending 文本。
- local transport read loop 不阻塞在 Bubble Tea `program.Send` 上。

这里的 8ms 是 TUI 接收 daemon notification 后的文本事件合并间隔，不是聊天正文最终同步到 viewport 的帧率上限。Chat transcript 还有单独的脏标记同步帧，默认约 16ms flush 一次，把正文视觉刷新限制在约 60fps；daemon 收流、关键事件和文本 delta 语义不受影响。

相关代码：

- `internal/tui/events/events.go`
- `internal/tui/local_commands.go`

### streaming 轻量渲染、增量 wrap cache 与 spinner 协调

assistant / reasoning streaming 阶段使用传输级 micro-batching；runner 内部用 append-only builder 累计最终文本，避免长回复中 `fullContent += chunk` 造成反复复制。TUI 侧再使用轻量 wrap + indent，不高频运行 Glamour Markdown。收到 done 后清除 streaming 标记，再对最终 assistant 内容做完整 Markdown 渲染。

streaming 文本只追加时，TUI 会把原文写入 append-only buffer，完成时再 materialize 成最终 assistant 文本；渲染侧复用当前消息已经 wrap 好的尾部行，并只增量处理新 delta、换行状态和最后一行宽度。窗口宽度变化时才完整重算当前 streaming 文本。这个优化不丢弃 delta、不延迟 done/tool/guard 等关键事件，而是避免 `prev + chunk` 反复复制和长回复 O(n²) 重排 CPU。

流式渲染缓存只保留尾部行窗口，主界面无需每帧 join 已生成全文；完整原文仍在 streaming buffer 中，done 后进入最终 Markdown 渲染。因此超长单次回复的流式 CPU 峰值主要与尾部窗口和新 delta 相关，而不是与当前回复全文线性绑定。

TUI 聊天正文同步使用 16ms 左右的帧间隔合并 dirty transcript 更新，约等于 60fps。这个合帧只发生在 TUI 视觉同步层，不改变 daemon 传输 micro-batching，也不降低模型流式读取或关键事件投递语义。

这个设计保留流式实时反馈，同时避免半截 Markdown 造成行数抖动、viewport 抖动和高频重排。最终 completed 内容仍是 Markdown，不降低最终阅读体验。

spinner tick 不再无条件触发完整 transcript sync：当最近 120ms 内收到 assistant / reasoning 文本流，且当前仍有 streaming 文本消息时，文本流事件本身负责驱动 UI 刷新，spinner tick 只更新 spinner 状态；如果文本流停顿或尚未开始，spinner tick 仍会刷新等待状态。这个策略不降低 stream flush 频率，也不关闭 spinner，只避免长回复期间多一条重复的 transcript 同步来源。

相关代码：

- `internal/tui/chat_render.go`
- `internal/tui/chat.go`
- `internal/tui/events.go`
- `internal/tui/pages/chat/runtime.go`

### Chat transcript windowed rendering / 虚拟滚动

长历史 Chat transcript 使用窗口化渲染。这里的“虚拟滚动”指 Suna 在 Chat 业务层维护当前 TUI 展示历史和全局滚动位置，但只把当前可见窗口交给 viewport；它不是自定义 terminal renderer，也不是依赖宿主终端原生 scrollback：

- 当前 TUI 展示消息保留在 `pages/chat.Model.Messages`，它不是 daemon 模型上下文，也不是完整 transcript 归档。
- `TranscriptBlocks` 维护消息行数和布局信息。
- `TranscriptYOffset` 是全局滚动位置。
- 每次只把当前可见区域上下各一屏 overscan 的 lines 传给 Bubbles viewport。
- viewport 不再持有完整 transcript。
- 鼠标滚轮、触控板、PageUp/PageDown、跳到回复开头/底部语义保持不变；内容区按住左键拖动即选中（选区锚定内容行，滚动跟随不丢失），`y` 复制纯文本到剪贴板，单击/Esc 清除，拖到边缘自动滚动跨页。
- 滚动仍然即时应用；只有跨出当前 transcript window 时才重新同步 transcript，在当前 overscan window 内只移动 viewport offset，避免连续滚动时每个 wheel event 都触发完整同步。

相关代码：

- `internal/tui/pages/chat/transcript.go`
- `internal/tui/pages/chat/model.go`
- `internal/tui/chat.go`
- `internal/tui/chat_view.go`
- `internal/tui/pages/chat/transcript_test.go`

该设计参考 Bubbles `table` / `list` 的窗口化思路：展示数据留在业务 model，View 只渲染当前窗口，而不是把无限增长的历史交给 viewport。因此滚动成本主要跟终端高度、overscan 和当前窗口内容相关。连续滚动不会被延迟或丢弃；优化点是跳过未跨窗口滚动时的 transcript 重建。

### 正文增量布局与变化记账

Chat 正文复用既有 `TranscriptBlocks`，而不是每次同步重建全部历史。消息按角色预留紧凑槽位，Fenwick 行高索引用于更新变化块高度和直接定位可见窗口；工具、技能与流式消息的变化登记到所属消息。正文只在窗口附近保留文本，离屏保存高度，滚回和复制时在同一次操作中补齐，复制结束后释放临时补齐的离屏正文。

- 普通更新只处理变化消息和可见窗口，不反复渲染未变化历史工具块。
- 展示数据和 Markdown 输出按消息变化记账，不逐帧扫描历史计算预算；原估算口径、预算和完整 turn 裁剪规则不变。
- 状态栏、输入选区和列表通知不再无条件触发正文同步；输入资格改变时仍及时更新子任务面板提示。
- 流式、滚动、选区、展开与跟随底部保持原有交互；正文同步帧间隔仍为 16ms。
- 初次布局、改变宽度或主题、实际历史裁剪仍需历史级处理；不保证任意输出或终端环境下 CPU 无波动。

没有新增第二套完整正文缓存；索引只保存布局和所有权元数据。性能回归基准覆盖短消息、文本、工具和子任务历史，以及流式、活跃面板和滚动；主题刷新单独测量，不能套用稳定帧的增量更新结果。它们不能替代 VSCode 终端长时间使用、RSS 与终端输出测量。

```bash
go test ./internal/tui -run '^$' -bench '^BenchmarkChatHistory' -benchmem
```

主题切换仍会使 Markdown 样式缓存失效，并在正文帧中同步重建。16ms 帧门用于合并刷新请求，不代表重建耗时被限制在 16ms 内；长正文可能出现短暂停顿。非聊天页保留刷新待办，返回 Chat 后自动结算，不需要点击恢复正文。主题处理不在 `Update` 内同步调用 `program.Send`，避免广播主题变更导致接收方 TUI 事件循环死锁。

相关代码：

- `internal/tui/pages/chat/transcript_retained.go`
- `internal/tui/pages/chat/transcript_index.go`
- `internal/tui/pages/chat/transcript_mutations.go`
- `internal/tui/pages/chat/display_budget.go`
- `internal/tui/chat_performance_test.go`

### TUI 展示历史预算

TUI 不把展示历史下沉成 daemon 归档语义。Chat 页面维护自己的展示内存软上限：超过阈值后，从最顶部按完整 turn 裁剪到低水位，裁后第一条真实消息必须仍是 user；顶部只保留一个累计摘要块。该裁剪只影响当前 TUI 进程的显示缓存，不影响 daemon `WorkingMemory`、`Session State`、模型上下文或会话恢复语义。

相关代码：

- `internal/tui/pages/chat/display_trim.go`
- `internal/tui/pages/chat/transcript.go`
- `internal/tui/chat.go`

### reasoning detail 可见窗口渲染

reasoning 展开/折叠不通过降低刷新率解决性能问题，而是只渲染主界面实际会显示的源文本窗口：

- 折叠态摘要只从 reasoning 尾部小窗口提取最后一句，避免长思考链每帧全量扫描。
- 运行中的 detail 只取尾部有限行数/字节后再 wrap，因为主界面只展示最新少量行。
- 已完成的 detail 只取头部有限行数/字节后再 Markdown，避免为了主界面的小框对完整 reasoning 做 Glamour 渲染。
- 已完成 reasoning 离屏时复用已缓存的 line count，不重复调用 reasoning 渲染函数；进入可见窗口时再按需渲染。
- tab 会先展开为空格再进行 wrap，避免终端 tab stop 和宽度计算不一致导致边框错位。

相关代码：

- `internal/tui/chat_render.go`
- `internal/tui/pages/chat/transcript.go`

### Markdown render cache 有界

已完成 assistant 的 Markdown render cache：

- 命中条件使用 width、theme、content length 和 content hash。
- cache 不保存额外完整原文。
- 超过内部预算时，只裁剪远离当前窗口的旧 rendered output。
- 保留原始消息和行数元数据，滚回旧内容时按需重新渲染。
- 保留当前窗口附近和最近消息，避免正常阅读时出现可见重渲染抖动。

相关代码：

- `internal/tui/chat_render.go`
- `internal/tui/pages/chat/transcript.go`

### 重复窗口刷新跳过

transcript viewport window 使用内容签名：window start/end、width/height、total lines 和 visible lines hash 完全一致时，跳过重复 `SetContentLines`。这不是帧率限制，也不是 stream 节流；Bubble Tea 仍正常处理输入和事件，只是不重复塞同一份内容给 viewport。滚动路径会区分“只移动当前窗口内 offset”和“跨出 window 需要重建可见内容”，避免未跨窗口滚动也触发完整 `syncContent()`。

相关代码：

- `internal/tui/pages/chat/transcript.go`

### 工具详情虚拟滚动

就地展开的工具块详情使用 `LineSource` 和窗口渲染：

- 工具详情被拆成 section。
- 只渲染当前可见窗口。
- wrap 后行不需要完整常驻缓存。
- 详情窗口内滚动不触发整个 Chat transcript 重建。

相关代码：

- `internal/tui/components/scroll/scroll.go`
- `internal/tui/components/toolview/detail.go`

## 多 session 已知资源风险

当前 multi-session 版本采用 **单 daemon、全局 runtime、多 session 状态隔离**：DB 中存在的历史 session 不会自动加载为内存 runtime；只有本次 daemon 生命周期内被 attach 过的 session 才会创建 in-memory runtime。空 session detach 后会按生命周期规则清理；非空 idle session 的 runtime 当前会作为热缓存保留，后续 attach 可直接复用。

这些风险是当前设计下的已知边界，不是提交阻塞项：

- **idle runtime 热缓存增长**：长期运行 daemon 且打开过大量非空 session 时，`sessionRuntime`、per-session agent、working memory、media store 和 guard/run 状态会增加常驻内存。正常几十个 session 风险较低；几百/上千个被打开过的 session 可能需要后续做 idle runtime LRU / unload。
- **无全局 run limiter**：不同 session 允许并行运行。多个 session 同时调用模型、工具、subtask 或 MCP server 时，CPU、网络、磁盘 IO 和模型请求压力会随 active run 数线性上升。这是 v1 的设计选择。
- **running buffer 峰值**：为了 Join active session，daemon 在运行中保存轻量 `CurrentRunView` buffer，包括 assistant / reasoning 当前输出。超长回复或多个长 run 并发时会增加短期内存峰值；run idle 后会清理。
- **broadcast fan-out**：同一 session 多个 client attach 时，stream、tool、run、usage 等事件会按 client fan-out。Handoff 目标是少量窗口接力/观察，不按多人协同会议场景优化。
- **TUI 长输出渲染成本**：Chat 已有窗口化渲染、增量 wrap cache 和有界 Markdown cache，但超长输出、多个 TUI 观察同一长 run 时仍会增加终端渲染压力。
- **SQLite 写入竞争**：多 session 的用户消息、完整响应、工具结果和摘要采用共享同一个 SQLite。大历史与快速工具批次会放大完整检查点成本，可能出现写锁等待或短时抖动；见上方[本地开销](#会话整理的本地开销)。
- **MCP / tools 全局瓶颈**：tools manager 和 MCP runtime 是 daemon-global；多个 session 同时调用同一 MCP server 时，瓶颈取决于该 server 的并发能力。
- **附件目录 IO 峰值**：`attachment.clear` 和 `session.delete` 会删除当前 session 的附件目录；大量大文件会造成短时磁盘 IO。
- **session.list 无分页**：v1 按设计不分页。几十/几百个 session 可接受；上千/上万个 session 会增加 DB 查询、JSON payload 和 TUI 列表渲染成本。

后续优先考虑的优化：

1. **idle session runtime eviction**：对 `client_count=0`、`status=idle`、状态已持久化且一段时间未使用的 session 卸载内存 runtime，下次 attach 再从 DB 恢复。
2. **可配置全局并发上限**：限制同时 active 的 session run 数，避免误操作把本机、MCP server 或模型额度打满。

## 仍然刻意不做的事


- 不为了性能关闭 mouse capture；Mac 触控板滚动依赖 Bubble Tea cell motion。
- 不把 streaming 文本改成高频 Markdown 渲染。
- 不靠明显降帧、延迟 chunk 或用户可感知的输出合并解决性能。
- 不自己实现 terminal renderer、mouse protocol、clipboard 或原生 scrollback 双模式。
- 不注入协议未定义或当前版本面不支持的厂商专属请求字段。
- 不把完整会话历史、完整 tool result 或完整 rendered transcript 无限塞进模型上下文或 viewport。
- 不把 TUI 展示裁剪升级成 daemon transcript 归档；不同 UI 可以有自己的展示缓存策略。

## 验证建议

性能相关改动至少运行：

```bash
gofmt -w <changed-go-files>
go test ./internal/tui ./internal/tui/pages/chat
go test ./internal/daemon ./internal/model ./internal/memory ./internal/runner ./internal/tools/builtin
git diff --check
```

较大范围改动建议执行：

```bash
go test ./...
```
