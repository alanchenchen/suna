# TUI 架构

本文记录 `internal/tui` 当前重构后的结构和维护约定。TUI 使用 Bubble Tea 组织状态更新，目标是让页面、组件、事件和 transport 边界清晰，同时避免业务逻辑进入 UI 层。

## 目录结构

```text
internal/tui/
├── app_*.go              # root Bubble Tea model、Update、View
├── chat*.go              # root 侧 Chat 适配逻辑和旧状态兼容层
├── config*.go            # root 侧 Config 适配逻辑
├── events.go             # root notification handler
├── local_commands.go     # tea.Cmd 形式的 daemon 请求
├── components/           # 无状态或低状态复用组件
├── events/               # daemon notification 解码与流式合并
├── pages/                # 页面级 model/view/state
├── theme/                # 主题解析、校验与颜色适配（纯子系统）
└── transport/            # TUI 到 daemon 的 local transport 适配
```

## Root TUI 职责

root TUI 负责全局 glue：

- 持有 Bubble Tea program、窗口尺寸和当前页面。
- 管理 daemon 连接和 notification pump。
- 把 daemon notification 分发给对应页面状态。
- 注入主题、i18n、样式和 daemon 命令。
- 在迁移期间保留少量 Chat/Config 兼容适配逻辑。

root TUI 不应承载新的业务逻辑。新增功能如果属于 daemon 状态、工具行为、模型调用或安全策略，应放在对应核心包，并通过 protocol 暴露给 TUI。

## pages

`internal/tui/pages` 放页面级状态和纯页面行为。

当前主要页面：

- `pages/chat`：聊天运行态、输入策略、附件面板、模型选择、Skill 面板、guard 浮层、transcript 编排。
- `pages/config`：配置页状态、表单、模型列表、reasoning 参数、删除确认。
- `pages/welcome`：欢迎页列表和渲染。
- `pages/help`：帮助页渲染。
- `pages/page`：页面枚举，避免裸字符串散落。

页面包可以维护自身状态机，但不直接访问 daemon，也不直接执行副作用。需要副作用时返回结构化结果，由 root 转成 `tea.Cmd`。

`pages/config` 只负责模型配置表单、校验提示和 protocol 参数构造。`context_window` 与 `max_output_tokens` 在 UI 上都是必填字段，`temperature` 为可选字段（留空表示使用模型默认值）；模型能力语义、配置持久化和运行时使用仍由 daemon / agent / model 层处理，TUI 不直接调用 provider 或改写核心状态。

## Chat 输入与附件

Chat 输入区优先处理终端传入的 paste 内容。`tea.PasteMsg` 进入现有文本粘贴路径，可识别普通文本、图片路径、图片 URL 和 `data:image/...;base64`。如果 TUI 收到 `ctrl+v` key event 且短时间内没有对应 PasteMsg，会在 TUI 层读取系统剪贴板图片作为 fallback。

剪贴板图片读取位于 `internal/tui/clipboard`，属于 UI 输入能力：daemon 只通过 protocol 告诉 TUI attachment root，不直接访问系统剪贴板。图片 bytes 进入 `components/attachment` 的统一校验，必须通过 MIME/大小检查后才进入 pending overlay；用户确认后按 SHA-256 落盘到 attachment 目录并作为现有 attachment ref 发送。

## Chat transcript 性能设计

Chat transcript 遵循“完整数据在页面 model、渲染只取可见窗口”的策略，参考 Bubbles `table` / `list` 这类官方组件的窗口化思路，而不是把完整历史长期塞进 viewport。

当前实现边界：

- `pages/chat.Model.Messages` 保留当前 TUI 展示窗口的消息和原始内容，是会话展示的业务数据源；它不是 daemon 模型上下文，也不是完整 transcript 归档。
- `TranscriptBlocks` 维护消息到行数的布局信息，`TranscriptYOffset` 是全局滚动位置。
- 每次同步 transcript 时，只把当前窗口加 overscan 的 lines 传给 Bubbles viewport，viewport 不持有完整历史。
- 滚轮和 PageUp/PageDown 会立即更新全局 offset；只有跨出当前 overscan window 时才重新同步 transcript，窗口内滚动只移动 viewport offset。
- 工具块与子任务块支持就地展开（Ctrl+T，与 Ctrl+R 展开思考块同构）：展开/折叠只切换块自身的渲染，不弹模态浮层。同一个 tool 消息会渲染出 tool 盒子与 subtask 面板两个相邻块，两者各自独立展开：Ctrl+T 按“视窗内最近的盒子”选择目标，展开 tool 盒子不会连带激活 subtask 面板，反之亦然。展开态下 PageUp/PageDown 与滚轮按优先级滚动子任务工具详情、子任务结果小节或条目详情窗口，都无剩余内容时继续滚动 transcript。展开态是普通状态而非模态：文本选区、输入历史等能力保持可用。
- reasoning 展开/折叠只渲染主界面实际显示所需的头部或尾部小窗口；已完成 reasoning 离屏时复用 line count，避免长思考链在滚动或 spinner tick 中反复渲染。
- 已完成 assistant 的 Markdown render cache 有内部预算；裁剪时只删除旧 rendered output，不删除原始消息和行数元数据。
- streaming assistant 继续走纯文本渲染，完成后再 Markdown 渲染，避免半截 Markdown 导致行数抖动和高频重排；流式阶段原文进入 append-only buffer，渲染缓存只保留尾部窗口，降低超长单回复每帧 join 全文的 CPU 和内存压力。
- TUI notification pump 仍按短间隔合并文本事件；Chat transcript 自身再用约 16ms 的 dirty sync frame 把正文视觉同步限制在约 60fps。这个限制只作用于 TUI viewport 同步，不改变 daemon 收流和关键事件语义。
- TUI 展示历史有固定内存预算：超过阈值后从最顶部按完整 turn 释放到低水位，裁后第一条真实消息仍是 user，并在顶部保留一个累计摘要块；这个裁剪只影响当前 TUI 展示，不影响 daemon 的 WorkingMemory / Session State，也不持久化。
- session attach/create snapshot 从已提交的有效历史恢复原文、未压缩工具声明／结果和已压缩工具的 `observed_tools` 标签；不重放工具事件，不造 loading 或计时，已压缩条目不展开已删除的参数／结果。较早对话摘要只提示存在，不新增全文查看入口。恢复不是完整事件归档，详见[记忆与后台压缩](memory.md#退出后还能恢复哪些内容)。
- 文本流活跃时，spinner tick 不额外触发完整 transcript sync；文本流停顿或等待首 token 时，spinner 仍正常刷新等待状态。
- 鼠标模式固定为 Bubble Tea 的 cell motion：内容区按住左键拖动即选中（选区锚定内容行，滚动跟随不丢失），`y` 复制纯文本到剪贴板，单击/Esc 清除；拖到内容区边缘自动滚动跨页。输入区同样支持拖选复制草稿。
- window signature 完全一致时跳过重复 `SetContentLines`；这不是帧率限制，不应改成基于时间的节流。

维护约定：

1. 不新增 fullscreen/classic/scrollback 双模式，除非有明确产品决策。
2. 不自己实现 terminal renderer、mouse protocol 或原生 scrollback；系统剪贴板图片读取属于 TUI 输入能力，只能作为用户主动粘贴的 fallback，不能下沉到 daemon/core。
3. 不把 streaming 文本改为高频 Markdown 渲染。
4. 不把 TUI 展示裁剪下沉成 daemon transcript 归档语义；daemon 只负责模型上下文和会话状态，TUI 自己管理展示缓存。
5. 不绕过 daemon/protocol 直接读取核心状态；若要降低渲染压力，优先在 TUI 视觉同步层做可感知性很低的合帧、窗口化或缓存优化。
6. 如果继续优化，优先保持 block/window/cache 边界清晰，并补充状态语义测试；不要为了省 CPU 让 TUI 直接绕过 protocol/daemon 读取核心状态。

## components

`internal/tui/components` 放可复用 UI 组件，优先保持纯函数或低状态：

- `attachment`：附件识别、粘贴图片校验和展示模型。
- `overlay`：简单浮层叠放。
- `scroll`：虚拟滚动数据源和窗口渲染。
- `text`：文本处理辅助。
- `toolview`：工具块、工具详情与子任务结果渲染。

组件包不应读取 root TUI 的全局状态，也不应直接使用 i18n。需要文案、样式或渲染依赖时，由调用方通过 deps/labels/styles 注入。

## events

`internal/tui/events` 负责将 daemon 原始 notification 转成 Bubble Tea 可处理的强类型消息：

- `Decode`：按 protocol method 解码参数。
- `Batcher`：合并高频 `agent.delta` 文本增量。
- `NotificationMsg`：进入 root `Update` 后的强类型消息集合。

必要逻辑：

- 文本流可以按短间隔合并，减少 UI 重绘压力。
- 非文本事件必须先 flush 已合并文本再发送，避免 tool/done 被历史 delta 堵住。
- 解码失败要转成错误消息，不应 panic。

## 主题系统

主题分两层：`internal/tui/theme` 是纯子系统（解析、校验、颜色适配），只依赖标准库与 TOML，不引用任何 TUI 类型；root 侧 `theme.go` 只负责把适配后的调色板铺成样式变量。

内置主题只有一个 `default`：它按深色终端设计，浅色终端由适配逻辑映射，因此只需维护一套。用户主题放在 `~/.suna/themes/*.toml`，文件名即主题名，与内置走同一条解析与适配路径。

主题文件只接受 `#rrggbb`：只有十六进制才能反推出确定的 RGB，从而精确计算对比度；ANSI 索引的真实 RGB 由终端主题决定，Suna 无法测量。

字段分两级：必填 5 个语义色（`accent` / `success` / `info` / `warning` / `error`），可选 4 个中性色（`text` / `muted` / `dim` / `surface`），中性色缺省时按终端背景派生。色块上的文字色（`On*`）由背景亮度自动计算，不需要配置。

适配规则：

- 与终端背景**匹配**的一侧原样使用，一个字节都不改。
- 不匹配的一侧只调整对比度不足的颜色：语义色保留色相，中性色保留**绝对彩度**（避免近白色在浅底上变成高饱和色，让界面整体发蓝）。
- `dim` 只做很低的可见性兜底，保留作者想要的低调装饰色。
- 对比度基于**检测到的真实终端背景**计算；终端不支持查询时回退近似基准，深浅判断仍然有效。

主题列表在配置页 Theme 行打开：`↑↓` 实时预览（不落库）、`Enter` 应用并持久化、`Esc` 取消并恢复进入列表前的主题。每次打开列表都会重新扫描主题目录，因此改完 TOML 无需重启。解析失败的主题会出现在列表里并标注原因，不阻塞 Suna 启动。

面向用户的主题编写、选择与分享指南见 [主题](themes.md)。

## transport

`internal/tui/transport` 是 TUI 侧 local transport 适配层，只负责 protocol request / response / notification：

- 不保存业务状态。
- 不直接修改 UI 状态。
- 不绕过 daemon 调用核心包。
- request 必须由 root 通过 `tea.Cmd` 间接调用，避免阻塞 Bubble Tea `Update` 主循环。

`session.compact` 快速返回 `compact_id`，摘要进度与终态由 `session.compact_state` 异步通知，不靠延长 RPC 超时等待模型生成。TUI 按 ID 合并 response／notification，终态不被迟到进度覆盖；RPC 不确定时不自动重发可能收费的压缩。普通后台 `preparing/ready` 不接管 busy、输入或焦点；只有 `wait=manual/hard_limit` 表示阻塞等待，`applied` 才更新占用和成果提示。

## Update / Cmd 约定

Bubble Tea 的维护约定：

1. `Update` 只做状态转换和返回 `tea.Cmd`。
2. 所有可能阻塞的 daemon request 必须放入 `tea.Cmd`。
3. local transport 的通知读取 goroutine 不直接阻塞在 UI 更新上，统一通过 notification pump 入队；method response 通过 typed local `tea.Msg` 进入 Update。
4. UI 状态只能在 Bubble Tea 事件循环内修改。
5. 页面和组件尽量返回结构化意图，由 root 决定是否执行副作用。
6. 禁止在 `Update` 内调用 `program.Send`：Bubble Tea 的消息 channel 无缓冲，事件循环处理 `Update` 时不会回读，会立即死锁，连 Ctrl+C 都失效。需要投递消息时，只把意图登记到状态，由 `Update` 返回 `tea.Cmd`，在事件循环边界统一转换。

## 注释约定

TUI 代码中的注释使用中文。以下情况必须保留或补充注释：

- goroutine、channel、batcher、timer 等并发逻辑。
- Bubble Tea `Update` 中不直观的状态转移。
- root 与 page/component 的迁移边界。
- 为避免阻塞、背压、重复渲染所做的特殊处理。
- 与 daemon/protocol 语义相关的适配逻辑。

过时注释应随代码调整同步清理，避免描述旧架构。

## 测试建议

TUI 改动优先补以下类型测试：

- 输入锁定和发送策略。
- askuser / guard / cancel 回归。
- notification decode 和 stream batching。
- 配置表单保存参数。
- 工具块渲染与就地展开。
- 主题解析、校验与颜色适配。
- 附件识别与删除。

局部验证命令：

```bash
go test ./internal/tui/...
```
