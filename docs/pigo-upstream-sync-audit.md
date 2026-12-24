# pigo 上游更新核查与适配建议

- **核查日期**：2026-12-23
- **上游**：`d:\Workspace\golang\pigo` · `github.com/smallnest/pigo` · HEAD `d0aa47c`（v0.5.21）
- **本仓库**：`d:\Workspace\golang\pigo-desktop` · HEAD `59e075b`（同为 `github.com/smallnest/pigo` 模块名）
- **范围**：v0.5.16 → v0.5.21 六个版本（2026-12-22 ~ 12-23）
- **方式**：逐文件源码核对 + 跨仓 `git diff --no-index` + CHANGELOG 对照；**未修改任何代码**
- **复核修订（同日二次核对）**：经 `git diff --no-index` 逐文件比对，改写 8 处结论——`WithWorkingDir` 对桌面不适用、hooks 的 `Block`/`AdditionalContext` 已存在、`TextOf` 实为 `ContentToText` 快路径、批次 B 的「契约夹具 + schema 迁移」成本不成立、`CompactionEvent.Summary` 方向相反（desktop 独有）、`hooks/protocol.go` 与 `tool_executor.go` 是双向分叉而非单向落后、`max_output_tokens`/`session export` 已一致、日期 reminder 不需要。见 §三至 §六。
- **复核修订（第三次核对）**：①方向性订正 1 处——压缩 `Summary` 的同步方向写反，桌面已是上游超集（§四）；②基线重写——不能用单一版本号描述，实为**文件级混合**（§二）；③原「待核实」2 条全部结案，其中 `session export` 升级为 CLI 面同步项（§三）；④批次 B 补齐 3 个必要前提（§六）；⑤§5.3 补上被低估的两个消费点；⑥新增 B0 窗口外补审（§六）；⑦修正 §七/§八 中照抄跑不起来的测试路径。
- **复核修订（第四次核对，逐文件 `git diff --no-index --numstat`）**：全部引用行号与断言已实测复现（`sessioncmd.go:135-141` 静默降级、`bash_tool.go` 无 `Setpgid`/`WaitDelay`、`grep_ripgrep.go` 缺失、`ci.yml` 仅 `js`/`rust` 两个 job、`main.go:249-252`、`pkgcmd.go:125`、`banner.go:10`、上游 `run.go:390`、`providers.go:142/372/608-610` 均成立）。据此改 4 处量化/方向性问题：`hooks/protocol.go` 是**双向分叉**（上游独有 `TranscriptPath`+`LastAssistantMessage`，desktop 独有 `Provider`/`Model`/`MessageCount`）、`tool_executor.go` 的 hooks 末跳需**改签名**而非追加、`telemetry.go` 的 71/30 方向写反、`tokens.go` 补上 150/13 量化；并补录 `internal/runtime/stream_response.go` 这一批次 B 核心移植点。

---

## 一、结论摘要

| 判定 | 条目数 | 代表项 |
|---|---|---|
| 应同步（内核修正） | 4 | cache 两字段、`ContentToText` 快路径、hooks `last_assistant_message`/`additionalContext` 末跳、`SubAgentProgressEvent.Model/Done` |
| 应同步（成本/遥测，需先钉口径） | 3 | prompt-cache 请求注入、cache 计费修正、telemetry 4 个 token 字段（双向合并） |
| 应同步（CLI 面，桌面无即时收益） | 1 | `session export` 拒绝 HTML/未知格式（现为静默降级为 Markdown） |
| 按需新增（桌面可落地） | 3 | `recap`（255 行）、`predict`（224 行）、`subagentstatus`（418 行），均无 TUI 依赖 |
| 不适配 | 11 | `programstatus`（OSC 7501）、TUI 主题/`/config`/status line/表格/工具卡/CR 行修复、`--session-id`、`swarm board` UI、**`WithWorkingDir`**、**日期移入 `<system-reminder>`** |
| 不需要（已具备/无消费方） | 2 | `max_output_tokens`（桌面已有 `maxOutputTokensFor`）、`service_tier`（上游只在 TUI/recap/predict 流转） |
| 单独立项 | 1 | `swarm` 多 LLM 编排（约 2600 行 + 缺编排 UI） |

> 原表「应同步（内核修正）5 项」含压缩 `Summary`，该项已证实方向写反（桌面为上游超集），故减为 4 项。原表「待核实 2 项」全部结案，拆为上面的 CLI 面同步项与「不需要」行。

**一句话**：desktop 与上游是**文件级混合**关系，不存在单一「基线版本」（§二）；v0.5.16 之后的共享内核差异集中在 prompt-cache 一组。**没有 git 共享历史，只能人工移植**。优先级最高的不是新能力，而是 prompt-cache 这一组——它的下游（Rust 结构、持久化 JSON、前端类型与命中率公式、UI 渲染点）**已经全部就绪，只差 Go 侧发值与请求注入**，因此 ROI 最高；硬前提有两条：`InputTokens` 口径（§5.3）与 `LoopConfig.SessionID` 缺失（§六 批次 B）。telemetry 分叉属独立治理项，不阻塞 B。

---

## 二、两仓库关系与基线判定

| 事实 | 证据 |
|---|---|
| 无共享 git 历史：desktop 不含上游任何提交对象 | `git cat-file -t d0aa47c` 在 desktop 报 `could not get object info`；`e8f5d2b` 等均 `Not a valid object name` |
| 模块名相同，sidecar 用本地 replace | 根 `go.mod` 为 `module github.com/smallnest/pigo`；`desktop/sidecar/go.mod` 用 `replace github.com/smallnest/pigo => ../..` |
| desktop 缺 5 个上游包 | `internal/{predict,programstatus,recap,subagentstatus,swarm}` |
| desktop 独有 9 个包 | `internal/{contractspec,evals,im,livecompact,mcp,providercfg,serve,telemetry,web}` |

**基线：文件级混合，不能用单一版本号描述**（原写「≈ v0.5.15（推定）」，证据不足）。

可核对锚点：

1. `internal/agentcore/message.go` 的 `Usage` **只有** `InputTokens`/`OutputTokens`，没有上游 v0.5.16 引入的 `CacheReadTokens`/`CacheWriteTokens`。
2. `internal/provider` 中 **没有** `cache_control`、`prompt_cache_key`，也没有上游的 `cache_test.go`；v0.5.20 的 `--session-id` 在 desktop 未出现（`cmd/pigo/main.go:195` 的命中只是 `session export <session-id>` 帮助文案）。

但「缺 v0.5.16+」只说明**这些文件**停在 v0.5.15 之前，**不能**推论其余文件对齐到 v0.5.15。实测 desktop 同时带有更早和更晚的内容，是选择性同步的结果：

| 上游版本 | 能力 | desktop | 证据 |
|---|---|---|---|
| 0.5.13 | 工具级准入控制 `--allowed-tools`/`--disallowed-tools` | **已有** | `cmd/pigo/main.go:249-250`、`internal/cli/run/toolpolicy.go`、`internal/cli/config/config.go:49-55` |
| 0.5.13 | `--resume`/`--continue` | **已有** | `cmd/pigo/main.go:252-253` |
| 0.5.13 | `--name`、`--fork-session`、裸 `--resume` 的项目内选择器 | **缺失** | `cmd/pigo/main.go` 无这两个 flag；上游 `internal/cli/{repl,tui}/sessions.go` 在 desktop 不存在 |
| 0.5.13 | hook 载荷含 `transcript_path` | **缺失** | `internal/hooks/protocol.go` 无该字段 |
| 0.5.13 | 无参 `pigo update` 自更新二进制 | **缺失（旧语义）** | `internal/cli/pkgcmd/pkgcmd.go:125` 仍要求包名；但 `internal/cli/tui/banner.go:10` 已引入 `internal/selfupdate` 做升级提示 |
| 0.5.14 | 状态栏 ribbon、渲染缓存与流式批量、per-token 分配优化 | 桌面无 TUI；分配优化未逐点核对 | — |
| 0.5.19 | hooks `Block`/`AdditionalContext` | **已有**（早于上游发布即已实现） | `internal/hooks/protocol.go:46-73`、`dispatch.go:75-79` |

**结论**：本文只是 v0.5.16–v0.5.21 窗口内的审计，**不代表已与上游整体对齐**。窗口外未审漂移见 §六 B0。后续任何「对齐度」表述都应按文件逐一说，不要引用版本号。

---

## 三、上游 v0.5.16–v0.5.21 逐项判定

| 版本 | 能力 | desktop 现状 | 判定 |
|---|---|---|---|
| 0.5.16 | Anthropic 请求注入 `cache_control`（system 块 / 最后一个工具 / 最后一条消息，**上游用 3 处、API 上限 4**） | `internal/provider/providers.go` 无相关代码 | **同步**（批次 B） |
| 0.5.16 | OpenAI Chat/Responses 携带 `prompt_cache_key = session id` | 无 | **同步**（批次 B） |
| 0.5.16 | `agentcore.Usage` 新增 cache 读写字段（OpenAI `cached_tokens`、DeepSeek `prompt_cache_hit_tokens`、Anthropic `cache_*_input_tokens`、Responses `input_tokens_details.cached_tokens`） | `Usage` 只有两字段 | **同步**（批次 B） |
| 0.5.16 | 日期从 system prompt 移入每轮 `<system-reminder>`，保持缓存前缀稳定 | **桌面不适用（已查证）**：sidecar 走自有 `desktop/sidecar/internal/runtime/prompt.go`（开头注释明确不用 `BuildSystemPrompt`、不注入 pigo 的环境/AGENTS 块），system prompt 内无日期；`DateReminderProvider` 只在上游 `internal/cli/run/run.go:390` 注册，sidecar 全仓无 `Reminders` 引用 | **不适配**（桌面不适用；仅本仓库 CLI 面可选跟进） |
| 0.5.16 | telemetry 暴露 `input_tokens`/`cache_read_tokens`/`cache_write_tokens` | desktop 的 `internal/runtime/telemetry_schema.go` 无这 3 个字段，但有独有 `mcp_tools` | **双向合并**（批次 B′） |
| 0.5.17 | 修正 Anthropic cache 计费在压缩/状态栏中的计算 | 无 cache 概念，无从对齐 | **随 B 一起** |
| 0.5.17 | TUI 主题、`/config`、外部 status line、全边框表格、工具卡 3 行上限、resume 重放工具卡 | 桌面无 TUI | **不适配** |
| 0.5.17 | `predict_prompt`：一次隔离请求预填下一条输入 | 无（`internal/predict` 不存在，224 行、无 TUI 依赖） | **可选**（批次 C） |
| 0.5.17 | `subagentstatus`：`task` 生命周期快照写 `$PIGO_HOME/subagents`，供外部面板读 | 无（418 行、无 TUI 依赖）；桌面已有子代理设置页 | **可选**（批次 C） |
| 0.5.17 | TUI 项目信任门禁 | 桌面无 TUI | **不适配** |
| 0.5.17 | `max_output_tokens`/`service_tier` 透传 | `max_output_tokens` **已有**：`internal/provider/providers.go:142,372,608-610` 的 `maxOutputTokensFor` + `responses.go:324`，走 `Extra["max_tokens"]`，sidecar `subagent.go:1538` 已在用。`service_tier` 上游只在 `cli/liveconfig.go`、`recap.go`、`predict.go` 流转，桌面无消费方 | **不需要** |
| 0.5.17 | `session export` 拒绝 HTML/未知格式 | **缺**：桌面 `internal/cli/sessioncmd/sessioncmd.go:135-143` 的 `writeShareFormat` 对 `html` 和任何未知格式都落到 `default:`，**静默降级为 Markdown** | **同步**（CLI 面，改动很小） |
| 0.5.18 | `agent.WithWorkingDir(dir)`：会话根目录、文件工具与 bash 绑定该目录、环境块与 AGENTS.md 发现锚定 | desktop sidecar **不使用 `agent` SDK**：`session.go` 基于 `agentcore` 原语自建 loop，且 `prompt.go:12` 明确不注入 pigo 自身环境/AGENTS.md 块（由宿主下发） | **不适配**（该选项只作用于 SDK 路径，桌面无消费方） |
| 0.5.19 | hooks：Stop/SubagentStop 输入加 `last_assistant_message`；PreToolUse `additionalContext` 追加到工具结果 | `internal/hooks` **已有** `Block` 与 `AdditionalContext`（`protocol.go:46-73`、`dispatch.go:75-79`）；缺 `HookInput.LastAssistantMessage`、`agentcore.BeforeToolCallDecision.AdditionalContext` 与 `agenttool` 的末跳追加（另缺 `HookInput.TranscriptPath`，属 0.5.13 窗口外，见 §二）。**且 desktop sidecar 未接入 hooks，只有 CLI 路径受影响** | **同步**（批次 A；CLI 面收益，桌面侧无即时收益） |
| 0.5.19 | telemetry 汇总增加 `output_tokens`；stream-json `turn_end` 带 `model` | 无 | **双向合并**（批次 B′） |
| 0.5.20 | `--session-id` 固定新会话 id | 桌面会话 id 由 host 生成 | **不需要** |
| 0.5.21 | `swarm` 编排 + 多 LLM 子代理（跨 provider/连接/别名/effort）+ `/swarm board` | sidecar 子代理已支持 pinned `<providerId>/<modelId>`，但无编排层、无看板 UI | **暂不适配**（批次 D 立项）；其中「子代理显示模型」可单独捡（批次 A） |
| 0.5.21 | TUI 跳过多余空行与 CR 行 | 桌面无 TUI 工具卡 | **不适配** |

---

## 四、共享内核文件级漂移

| 文件 | 上游独有 | desktop 独有 | 移植顺序 |
|---|---|---|---|
| `internal/agentcore/message.go` | `CacheReadTokens`、`CacheWriteTokens`（`json:"cacheReadTokens,omitempty"` 等；numstat **仅 −14/+1 行**，是本批最干净的移植点；desktop `message.go:37-40` 只有 `InputTokens`/`OutputTokens`） | — | 先字段，后消费方 |
| `internal/agentcore/event.go` | `SubAgentProgressEvent.Model/Done`（上游 `event.go:134-151`；desktop `event.go:137-148` 只有 ToolCallID/Description/Activity/Tokens，确无这两字段）、`CacheRead/Write/Input/OutputTokens` | `CompactionEvent.Summary`（desktop `event.go:112-114`）、`MCPTools map[string]ToolTiming` | 字段合并，两者都保留；**`CompactionEvent` 无待同步项** |
| `internal/agentcore/helpers.go` | `ContentToText` 单 text 块快路径（`helpers.go:13-20`，desktop 为裸 `strings.Builder`）；`BeforeToolCallDecision.AdditionalContext`（`Block` desktop 已有，`helpers.go:47-52`） | — | 行为改动，需回归 `agenttool` 测试 |
| `internal/agenttool/tool_executor.go` | PreToolUse 反馈文本追加到工具结果（上游 `tool_executor.go:138` 的 `feedback` 通道）；**`prepareToolCall` 返回 `(tool, args, feedback, result, bool)`** | desktop 独有 `SpillResult`/`CrushResult`（numstat +88 行）；**`prepareToolCall` 返回 `(tool, args, result, bool)`，无 `feedback`** | 不是追加：要改 `prepareToolCall` 签名 + 全部调用点，再在结果里追加文本 |
| `internal/hooks/protocol.go` | `HookInput.TranscriptPath`（`protocol.go:24-28`）、`HookInput.LastAssistantMessage`（`protocol.go:34-36`） | `HookInput.Provider`/`Model`/`MessageCount`（desktop 自己的 request-scoped 事件：TransformContext/BeforeRequest） | **双向分叉**（与 telemetry 同性质）：补上游两字段，保留桌面三字段 |
| `internal/runtime/stream_response.go` | `LoopConfig.SessionID` 与「复制 Extra 后写入 `prompt_cache_key`」（`:94-103`）；`context.WithCancel` 派生取消（`:104-107`） | `LoopConfig.Headers`、`LoopConfig.BeforeRequest` 钩子（桌面独有）；**无派生取消**（直接传 `ctx`，`:108`） | 批次 B 的核心移植点，需先定 `SessionID` 落位（§六 前提 1、2） |
| `internal/runtime/telemetry_schema.go` | `input_tokens`、`output_tokens`、`cache_read_tokens`、`cache_write_tokens` | `mcp_tools,omitempty` | 双向合并，重生两份 golden |
| `internal/runtime/telemetry.go` | 上游独有 **71 行**（4 个 token 汇总与 golden 断言） | desktop 独有 **30 行**（`mcp_tools` 汇总） | 与上一条同批（原写「71+/30−」方向含糊，已按 numstat 明确） |
| `internal/compaction/tokens.go` | 上游独有 13 行 | desktop 独有 **150 行**：`EstimatorVersion = "weighted-rune-v1"`（ASCII 1 / 非 ASCII 2 / CJK·假名·谚文 6，`charsPerToken=4`） | **不可被上游覆盖**（150 行桌面专有，整文件覆盖会静默回退中文估算） |
| `internal/livecompact` | 上游无此包 | Live Compact（ADR 0260/D423） | **不可被上游覆盖** |

> 命名澄清：上游**不存在** `TextOf` 函数；`internal/agentcore/helpers.go` 的新增是 `ContentToText` 内的单 text 块快路径。`TextOf` 是 desktop 自有实现（`internal/livecompact/card.go:67`），不要与上游混同。

> **订正（第三次核对）**：此前把 `CompactionEvent.Summary` 列为「上游独有、应同步」是**方向写反**。上游 `internal/agentcore/event.go:100-115` 的字段只有 Reason/TokensBefore/TokensAfter/SummarizedCount/KeptCount/ErrorMessage；desktop 两者**都有**（`Summary` 在 `event.go:112-114`，`ErrorMessage` 在 `event.go:115-117`），是上游**超集**，没有任何待同步内容。§一摘要的「应同步（内核修正）」因此由 5 项改为 4 项。

> **`internal/provider` 不能整目录对照（第四次核对）**：`git diff --no-index` 显示 24 个文件、**+495/−1004**；desktop 独有 `collect.go`、`extra_test.go`，上游独有 `cache_test.go`、`output_limit_test.go`、`providers_bench_test.go`。批次 B 只能按函数逐处移植（`anthropicSystem`、`applyAnthropicCacheControl`、`promptCacheKeyFor`、三个解码器的 usage 读取），**禁止整文件或整目录覆盖**——桌面 Anthropic 编码器用 `map[string]any`（`providers.go:357-401`），上游用 typed struct，形状不同。

---

## 五、门禁与前置决策（复核后只剩一条硬决策）

### 5.1 契约夹具（只在 `CompactionRecord` 顶层字段变更时触发）

`contracts/compaction-record.json` 钉住的是 `CompactionRecord` 的**顶层字段名**，并标出只有 host 会写的 `usage`。校验方：`desktop/crates/host-core/src/contract_tests.rs`（编译期 `include_str!`）与 `desktop/sidecar/internal/runtime/compaction_record_test.go`。

**修正（原判断有误）**：在 `usage` 内部加 cache 两字段**不需要改夹具**。`usage` 在 Rust 侧是自由结构 `Option<Value>`（`transcripts.rs:65`），夹具只比对顶层键集合，sidecar 侧测试也只枚举 marshal 出来的顶层键（`compaction_record_test.go:52-82`）。**只有给 `CompactionRecord` 本身新增/重命名顶层字段时**才需要同步夹具并用 `UPDATE_CONTRACTS=1 cargo test -p host-core contract` 重生成（手工键 `cliExtras`/`difference`/`sidecarOwned`/`allowedExtra` 必须原样保留，CI 只校验不生成）。

### 5.2 持久化：不需要 schema 迁移

**修正（原判断过重）**：cache 字段的落库通道已经存在。message usage 以 JSON 形式写在消息 meta 里（`sessions.rs:294-306`），Rust 侧 `MessageUsage` 已经声明 `cache_read_tokens`/`cache_write_tokens`（`sessions.rs:126-136`），`db/` 下没有也不需要对应的独立列。因此只要 sidecar 把值送上来，命中率随会话持久化，重启后仍可读——原来"进库 vs 不进库"的二选一并不成立，也不存在历史会话回填与升级回滚面。

`SCHEMA_VERSION = 23`（`db.rs:10`）与 `db/schema.rs` 的迁移约束，只在需要**独立列**时才适用，典型场景是把命中率做成跨会话 SQL 聚合。当前没有这个需求，不要为"加两个字段"引入一次 schema 变更。

### 5.3 唯一硬决策 + 一条不可回退约束

1. **`InputTokens` 口径冲突（唯一必须先定的决策）**：上游 `internal/provider/cache_test.go:13,28` 明确「cache 命中数落在 `CacheReadTokens`，`InputTokens` 保持完整 prompt」（断言 100 与 80 并存）；desktop 前端 `context-usage.ts:311` 把 `inputTokens` 定义为**未命中**部分，`promptTokens = inputTokens + cacheReadTokens`，命中率按 `cacheRead/promptTokens` 算。照上游口径原样透传，80/100 会被算成 44% 而正确值是 80%，且数字看起来完全合理、现有单测（自造输入）抓不到。

   **受影响的消费点不止一个（第三次核对补充）**：

   - `desktop/apps/desktop-tauri/src/lib/context-usage.ts:30-38` 的 `contextOccupancyTokens()` = `input + output + reasoning + cacheRead + cacheWrite`，**主 UI 的上下文占用条**就用它。上游语义下 `input` 已含 cache，命中率常见 80%+，占用率会被算成近 **2 倍**，比命中率本身更显眼。
   - `desktop/sidecar/internal/runtime/events.go:185` 的 `TotalTokens = InputTokens + OutputTokens`。若走「sidecar 换算成 uncached」这条路线，**必须同时**把 `TotalTokens` 改成 `uncached + cacheRead + cacheWrite + output`，否则 `usageTokenTotal()`（优先取 `totalTokens`）拿到的总数会少算掉全部缓存部分。

   二选一：**sidecar 映射时换算成 uncached**（前端已发布且有测试，改动面最小，推荐）或 **改前端公式**。验收入口已存在：`desktop/apps/desktop-tauri/test/context-usage.test.mjs:144-155` 已把 `{input:10, cacheRead:80, cacheWrite:2, output:5, reasoning:3} → occupancy 100 / total 15` 钉住；无论选哪条路线，都要据此补一条跨端断言钉住 **3 个数**：送进 `calculateCacheRate` 的两个输入、`contextOccupancyTokens` 的结果、`TotalTokens`。
2. **token 估算口径不可回退**：`internal/compaction/tokens.go:82-85` 已是 `weighted-rune-v1`，且 `internal/livecompact` 为 desktop 独有。上游任何碰 token 估算、压缩切点、usage 汇总的提交**都不能直接照搬**，否则中文会话会回到"被低估约 2 倍、压缩触发延后"的行为。

---

## 六、推荐批次

| 批次 | 内容 | 门禁 | 风险 |
|---|---|---|---|
| **B0** 窗口外加固（第三次核对新增，建议排在 C 之前） | bash 进程组加固 + `grep` 的 ripgrep 快路径（详见本节末） | 各自包测试 + `go test ./...` + 取消/超时场景手测 | 低 |
| **A** 内核低风险 | `agentcore/{message,event}.go` 字段（含 `SubAgentProgressEvent.Model/Done`）、`ContentToText` 快路径、hooks `LastAssistantMessage` + `BeforeToolCallDecision.AdditionalContext` + `tool_executor` 末跳、`session export` 拒绝未知格式 | 根 `go test ./...`；`cd desktop/sidecar && go test ./...`；`cargo test -p host-core` | 低（hooks 仅 CLI 面受影响） |
| **B** 成本（先钉口径） | ① `InputTokens` 口径 decision → ② 打通 `LoopConfig.SessionID`（见「批次 B 三个必要前提」）→ ③ provider 注入 3 处 `cache_control` + `prompt_cache_key` 发值 → ④ `agentcore.Usage` 加两字段 → ⑤ `protocol.MessageUsage` + `events.go:181-185` 映射 → ⑥ 前端不改，补跨端断言。**无契约改动、无 schema 迁移** | 上列全部（`UPDATE_CONTRACTS=1` 不必执行） | 中：语义换算一处；另有 1 个「静默失效」陷阱（见前提 2） |
| **B′** 遥测双向合并（单独成批） | 保留 `mcp_tools`，补 `input_tokens`/`output_tokens`/`cache_read_tokens`/`cache_write_tokens`，重生 `internal/runtime/testdata/telemetry/*.golden` 两份 | `go test ./internal/runtime/...` | 中：golden 字节变动，需能区分哪一半破的 |
| **C** 新能力（按需） | `subagentstatus`（418 行）→ `recap`（255 行）→ `predict`（224 行），均无 TUI 依赖，需各配协议与开关 | 各包测试 + sidecar 契约测试 + 前端 typecheck | 低-中 |
| **D** 单独立项 | `swarm`（`swarm.go` 1098 + `llm.go` 709 + `command.go` 428 + `tool.go` 287 + `workspace.go` 154）+ 桌面编排 UI | — | 高：缺 UI，TUI board 不可复用 |

### 批次 B 的三个必要前提（第三次核对补充）

上游的 `prompt_cache_key` **不是 provider 注入的**，而是 `internal/runtime/stream_response.go:94-103` 用 `LoopConfig.SessionID` 复制一份 `Extra` 后写入（`internal/provider/providers.go:491` 只负责读取并上到 wire）。桌面移植前必须先解决：

1. **桌面 `LoopConfig` 没有 `SessionID` 字段**。桌面 `internal/runtime/stream_response.go:57-64` 只有 `Extra`。桌面把 `SessionID` 放在**外层** `RunConfig`（`loop.go:112`），而 `RunConfig` **内嵌** `LoopConfig`。
2. **字段遮蔽陷阱（最危险）**：若只在 `LoopConfig` 加同名 `SessionID`，`RunConfig{SessionID: x}` 会被外层字段遮蔽，内层恒为空 → 注入逻辑永不触发，**编译器和现有测试都不会报错**。要么按上游把 `SessionID` 下移到 `LoopConfig`，要么在 `runLoop` 里显式赋值。落地时必须配一条「请求体确实带 `prompt_cache_key`」的断言。
3. **子代理路径漏设 SessionID**：sidecar 的 `session.go:261` 与 `btw.go:149` 已设 `RunConfig.SessionID`，但 `subagent.go:1595` 的子代理 `RunConfig` **没有设** → 子代理请求不会带 `prompt_cache_key`。需决定是否继承父 session id（上游 `internal/runtime/cache_friendly_test.go` 含「不污染调用方共享 `Extra`」的断言，建议一并移植）。

另外 `cache_control` 那 3 处，上游 `providers.go:421` 把 Anthropic 的 `System` 从**字符串**改成「单块数组 + `cache_control`」。桌面 `encodeAnthropicRequest`（`providers.go:357`）目前是顶层字符串字段——这是**形状变更**，应按行为改动而非「加字段」来排期与回归。

### B0 详情（窗口外遗漏，第三次核对发现）

这两项引入于 2026-12-21，**落在 v0.5.16–v0.5.21 审计窗口之外**，因此此前未被列出；价值可能高于批次 C。

- **bash 进程组加固**：desktop `internal/agenttool/bash_tool.go` **没有** `SysProcAttr{Setpgid}`、**没有** `cmd.Cancel` 杀整个进程组、**没有** `WaitDelay`；而它自己的注释（`bash_tool.go:3`）写着「context cancellation (which kills the child process group)」——**注释与实现不符**。上游 `bash_proc_unix.go` 用 `Setpgid` + `Kill(-pid, SIGKILL)` + `WaitDelay = 2s`，`bash_proc_windows.go` 至少设了 `WaitDelay = 2s`；调用点在 `bash_tool.go:322,398`。Windows 缺 `WaitDelay` 会让被杀的孙进程占着管道把 `cmd.Wait` 挂住，正是「用户点停止后 turn 卡住」的常见来源——桌面主力平台就是 Windows，**ROI 高于批次 C**。
- **ripgrep 快路径**：desktop `GrepTool`（`search_tool.go:192,209`）是纯 Go 实现，无 ripgrep 快路径（上游 `agenttool/grep_ripgrep.go`），大仓库搜索差异明显。

---

## 七、验证建议（避免假绿）

- **命令必须分开**：sidecar 是独立 module（`desktop/sidecar/go.mod`），根 `go test ./...` 覆盖不到，需 `cd desktop/sidecar && go test ./...`；契约用 `UPDATE_CONTRACTS=1 cargo test -p host-core contract` 生成、CI 只校验（**仅 `CompactionRecord` 顶层字段变更时才需要，批次 B 不涉及**）。
- **订正 `ci.yml` 的结论**：`desktop/.github/workflows/ci.yml` **不是**「属于上游、永不执行」——本仓库 `pull_request` 会触发它（`push` 只匹配 `branches: [main]`，而本仓库默认分支是 `master`，故 push 路径确实不跑；另有 `workflow_dispatch`）。但它只有 `js` 与 `rust` 两个 job，**没有 Go job**，所以**不能作为 Go 侧改动的门禁**。
- **会静默跳过 / 误报的用例**（路径均在 `desktop/apps/desktop-tauri/test/` 下，本次修正原写的 `test/`）：`e2e/app-boot.test.mjs`（无 `PI_E2E_APP_BIN` 即跳过，跳过≠通过）、`plugin-node-bridge.test.mjs`（无 node 是真失败）、`mcp-market-panel.test.mjs`、`skill-market-panel.test.mjs`（依赖 `packages/shared` 构建产物，需先 build）、`token-usage-settings.test.mjs`（仅源码契约断言）、`context-usage.test.mjs`（批次 B 的验收锚点，见 §5.3）。
- **本机已知环境性失败（非回归）**：`internal/agenttool` 的 `TestFindGlob`（Windows 反斜杠）、`TestBashToolGuard*`（无 bash/wsl）；`internal/runtime` 的 `TestFormatSkillsForPrompt*`（POSIX 路径断言）；`internal/cli/run` 的 hooks 系列（无 `sh`）；`TestResolveAppendInstructionsUnreadableFile`（Windows 权限）。
- **hooks 改动没有桌面回归面**：desktop sidecar 未接入 hooks，`HookInput.LastAssistantMessage` / `tool_executor` 末跳只能由 `internal/cli/run` 的 hooks 系列验证；而这些用例在无 `sh` 的 Windows 上会失败。批次 A 交付时必须说明 hooks 部分"仅 CLI 验证"，不要把它当成桌面侧已验证。
- **批次 B 必须一并移植上游的两份测试作锚点**：`internal/provider/cache_test.go`（182 行）与 `internal/runtime/cache_friendly_test.go`（121 行，含「不污染调用方共享 `Extra`」断言）。这两份是桌面**完全缺失**的文件（numstat 显示为上游独有），不移植的话，§5.3 的口径换算与 §六 前提 2 的字段遮蔽陷阱都没有任何自动化保护——症状是"数字看起来合理"或"静默未生效"。

---

## 八、附：证据索引

| 结论 | 证据位置 |
|---|---|
| 无共享 git 历史 | `git cat-file -t d0aa47c` / `e8f5d2b` 在 desktop 均失败 |
| 基线为文件级混合 | §二表格；关键锚点 `cmd/pigo/main.go:249-253`（已有准入控制与 `--resume`/`--continue`）、`internal/cli/pkgcmd/pkgcmd.go:125`（仍为旧 update 语义）、`internal/cli/tui/banner.go:10`（已引入 `internal/selfupdate`）、`internal/hooks/protocol.go`（无 `transcript_path`） |
| 压缩 `Summary` 属 desktop 独有（方向订正） | 上游 `internal/agentcore/event.go:100-115`（无 Summary，有 ErrorMessage）；desktop `internal/agentcore/event.go:100-117`（两者都有） |
| `SubAgentProgressEvent` 缺 Model/Done（真 delta） | 上游 `internal/agentcore/event.go:134-151`；desktop `internal/agentcore/event.go:137-148` |
| 前端 cache 管道已就绪 | `desktop/packages/shared/src/types/messages.ts:7-14,26-45`、`desktop/apps/desktop-tauri/src/lib/context-usage.ts:309-331`、`desktop/apps/desktop-tauri/src/components/ContextUsageInspector.tsx:84,325-327`、`desktop/apps/desktop-tauri/test/context-usage.test.mjs:144-155` |
| `InputTokens` 口径相反 | 上游 `internal/provider/cache_test.go:13,28`；desktop `context-usage.ts:311` |
| 口径有两个消费点（不止命中率） | `desktop/apps/desktop-tauri/src/lib/context-usage.ts:30-38`（`contextOccupancyTokens`）、`desktop/sidecar/internal/runtime/events.go:185`（`TotalTokens`） |
| cache_control 注入 3 处 | 上游 `internal/provider/providers.go:478`、`:497-509`、`:511-538`；`cache_test.go:85` |
| `prompt_cache_key` 由 runtime 注入，非 provider | 上游 `internal/runtime/stream_response.go:94-103`（写入）；`internal/provider/providers.go:491`（读取上 wire） |
| 桌面 `LoopConfig` 无 `SessionID` | desktop `internal/runtime/stream_response.go:57-64`（只有 `Extra`）；外层 `internal/runtime/loop.go:112` |
| 子代理未设 SessionID | `desktop/sidecar/internal/runtime/session.go:261`、`btw.go:149` 已设；`subagent.go:1595` 未设 |
| `cache_control` 是形状变更 | 上游 `internal/provider/providers.go:421`（System 由字符串改为单块数组）；desktop `internal/provider/providers.go:357`（仍为顶层字符串字段） |
| `hooks/protocol.go` 双向分叉 | 上游 `protocol.go:24-28`（`TranscriptPath`）、`:34-36`（`LastAssistantMessage`）；desktop `protocol.go` 有 `Provider`/`Model`/`MessageCount` 三个自有用字段（`git diff --no-index` 可复现） |
| `tool_executor` 签名不同 | 上游 `prepareToolCall` 返回 `(tool, args, feedback, result, bool)`；desktop 同函数无 `feedback`，且 desktop 独有 `SpillResult`/`CrushResult`（numstat +88 行） |
| `stream_response.go` 双向分叉 | 上游 `internal/runtime/stream_response.go:94-107`（`SessionID` + Extra 副本 + `context.WithCancel`）；desktop 同文件 `:57-64`（`Headers`、`BeforeRequest`）、`:108-113`（直传 `ctx`，无派生取消） |
| `internal/provider` 整体漂移 | `git diff --no-index --stat`：24 文件 **+495/−1004**；desktop 独有 `collect.go`/`extra_test.go`；上游独有 `cache_test.go`/`output_limit_test.go`/`providers_bench_test.go` |
| `session export` 静默降级 | desktop `internal/cli/sessioncmd/sessioncmd.go:135-143`（`default:` 落回 Markdown）；上游 `internal/cli/sessioncmd/sessioncmd.go:112` 用法串列 `md\|json\|html` 并拒绝未知格式 |
| 日期 reminder 桌面不适用 | `desktop/sidecar/internal/runtime/prompt.go`（注释明确不用 `BuildSystemPrompt`）；上游 `internal/cli/run/run.go:390` 注册 `DateReminderProvider`；sidecar 全仓无 `Reminders` 引用 |
| `max_output_tokens` 桌面已有 | desktop `internal/provider/providers.go:142,372,608-610`（`maxOutputTokensFor`）、`responses.go:324`；sidecar `subagent.go:1538` 已用；`service_tier` 上游仅 `cli/liveconfig.go:42,184`、`recap.go:25`、`predict.go:25` 流转 |
| bash 进程组加固为窗口外遗漏 | 上游 `internal/agenttool/bash_proc_unix.go`（Setpgid + `Kill(-pid, SIGKILL)` + `WaitDelay 2s`）、`bash_proc_windows.go`（`WaitDelay 2s`）、调用点 `bash_tool.go:322,398`；desktop `internal/agenttool/bash_tool.go` 无对应实现且注释 `:3` 与实现不符 |
| 窗口外遗漏文件的引入时间 | `grep_ripgrep.go`（`645cd05`，12-21）、`bash_proc_{unix,windows}.go`（`d8d8bb1`，12-21）、`cli/{repl,tui}/sessions.go`（`05ad61b`，12-21）、`provider/output_limit_test.go`（`b16fe46`，12-21）、`cli/{doctorcmd,initcmd,providercmd}` 与 `cli/config/{io,validate}.go`（`645cd05`，12-21） |
| telemetry 双向分叉 | 两侧 `internal/runtime/telemetry_schema.go`（上游 4 个 token 字段 / desktop `mcp_tools`）；两份 golden 两侧都有 |
| 契约夹具只钉顶层字段 | `contracts/compaction-record.json:3`；`transcripts.rs:65` 的 `usage: Option<Value>`；`compaction_record_test.go:52-82` 只枚举顶层键 |
| usage 已可持久化 | `sessions.rs:126-136`（`MessageUsage` 含两 cache 字段）、`sessions.rs:294-306`（写入消息 meta JSON） |
| 桌面不消费 `agent` SDK | `desktop/sidecar` 全仓无 `smallnest/pigo/agent` 导入；`session.go:197-270` 直接构造 `agentcore.AgentContext`；`prompt.go:12` 不注入环境/AGENTS 块 |
| hooks 协议已就绪 | `internal/hooks/protocol.go:46-73`、`dispatch.go:75-79`（`Block`/`AdditionalContext` 已存在）；缺 `LastAssistantMessage` |
| 桌面未接入 hooks | `desktop/sidecar` 全仓无 `hooks` 引用；hooks 消费方仅 `internal/cli/*` |
| schema 迁移面（当前不触发） | `db.rs:10`（`SCHEMA_VERSION = 23`）、`db/schema.rs`；cache 字段走 JSON，不新增列 |
| 加权 rune 估算 | `internal/compaction/tokens.go:82-108`（`weighted-rune-v1`） |
| 上游变更原文 | `..\pigo\CHANGELOG.md:14-134`（v0.5.16–v0.5.21） |
| 可选包规模 | `internal/{predict,recap,subagentstatus}` 分别 224 / 255 / 418 行，均无 `internal/cli/tui` 依赖 |
| 书稿路径 | `book-pigo-desktop/`（`book/` 已改名，`.gitignore` 已按新路径） |
