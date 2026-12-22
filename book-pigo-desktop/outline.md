# 《pigo-desktop 架构与实现》全书大纲

本书把 pigo 当作**一个完整的软件产品**来厘清，而不是当作一段待拆解的源码。主线是"它是什么 → 由什么构成 → 怎么协作 → 能力怎么长出来 → 怎么交付 → 模型怎么理解它"。全书含**引言**、**导读**、**11 章正文**、**附录**与**后记**。

## 内容速览

| 章号 | 主题 | 一句话核心 | 对应源码 / 材料 |
| --- | --- | --- | --- |
| 引言 | 一个仓库，两种形态 | pigo 既是命令行 Agent，也是 Tauri 桌面工作台 | `README.md`、`aoci.txt` |
| 导读 | 全书地图 | 一条命令在终端与桌面各走一遍，看清四层进程如何接力 | 全仓库综述 |
| 第 1 章 | 项目全景与目录版图 | 从根目录到 desktop/，厘清 monorepo 的边界与许可 | 根、`desktop/`、`contracts/` |
| 第 2 章 | 进程模型与启动序列 | Tauri 壳、host-core、sidecar、Node 插件宿主各自为何独立 | `boot.rs`、`main.rs`、`rpc.rs` |
| 第 3 章 | 跨端契约：一致性的地基 | 五份 JSON 夹具把 Rust 与 Go 钉在同一套契约上 | `contracts/`、`packages/shared` |
| 第 4 章 | Agent 内核：两层循环 | 一条命令如何变成"流式回复→工具→回填"的循环 | `internal/runtime`、`sidecar/runtime` |
| 第 5 章 | Provider 与模型系统 | 统一接口之下多协议、鉴权与凭证边界 | `internal/provider`、`providers/`、`oauth.rs` |
| 第 6 章 | 工具系统与权限边界 | 工具怎么注册、执行、过闸门、受预算约束 | `agenttool`、`host-core/tools`、`permissions.rs` |
| 第 7 章 | 会话、转录与上下文压缩 | 消息落在哪、分叉怎么表达、窗口怎么腾 | `internal/session`、`transcripts.rs`、`compaction` |
| 第 8 章 | 渲染层与工作台 | React 通过一个通道与壳对话，组装出完整工作台 | `desktop/apps/desktop-tauri/src`、`router.rs`、`api.ts` |
| 第 9 章 | 扩展生态 | Skills / Plugins / MCP / 子代理 / Hooks 如何挂载能力 | `internal/plugin`、`plugin_host.js`、`mcp.rs`、`subagent.go` |
| 第 10 章 | 连接外界与远程控制 | IM 通道、RACP、Webhook、控制端点如何把 Agent 接进外部世界 | `internal/im`、`agent-host.ts`、`control_server.rs` |
| 第 11 章 | 认知层与工程交付 | AOCI 认知索引怎样让模型理解代码，构建与发布如何运作 | `aoci.*.txt`、`desktop/docs/AOCI-使用手册`、`build-windows-local.ps1` |
| 附录 | 速查与名词 | 命令、目录、环境变量速查与关键名词解释 | — |
| 后记 | 取舍与延伸 | 从架构看设计取舍与可延伸方向 | — |

## 各章详解

### 引言：一个仓库，两种形态

- pigo 是什么：用 Go 复刻的 pi Agent；两种运行形态——命令行与桌面工作台。
- 为什么需要这本书：与逐行拆解 CLI 的姊妹篇分工，本书负责"全景与对外"。
- 事实来源与读法：AOCI 认知索引作为事实准绳；建议的阅读路径。

### 导读：全书地图

- 一条命令 `pigo "读一下 main.go…"` 在终端走一遍，标出 agentcore / 循环 / Provider / 工具 / 会话各自的位置。
- 同一件事在桌面里怎么走：渲染层 → 壳 → host-core / sidecar → 工具 → 回填。
- 一张"四位一体"的坐标图，之后每章都能在上面定位。

### 第 1 章 项目全景与目录版图

- 一个 monorepo 的边界：根模块（MIT）与 `desktop/`（LGPL-3.0-or-later）的许可分界。
- 目录地图：根层（cmd / internal / agent / contracts / book / docs）、desktop 层（crates / sidecar / apps / packages / docs）。
- 关键"不可为"：`desktop/` 不能独立构建（contracts 编译期嵌入、sidecar replace 指向根）。

### 第 2 章 进程模型与启动序列

- 四个进程：Tauri 壳（主进程）、host-core（Rust 持久化与工具权威）、sidecar（Go agent 循环）、Node 插件宿主。
- 启动序列：`boot.rs` 定位二进制、三级探测数据目录、协议握手、恢复未完成消息、监护进程。
- NDJSON JSON-RPC 客户端：超时、重试、崩溃监护与退避。
- 单一实例与数据目录加锁。

### 第 3 章 跨端契约：一致性的地基

- 五份夹具：`tool-schemas.json` / `budgets.json` / `mode-tools.json` / `compaction-record.json` / `skill-limits.json`。
- 权威方向：工具与预算以 host 为准，技能限额以 CLI 的 agentskills.io 规则为准。
- 差异必须声明：`difference: {reason, decision}` 指向 decisions-log。
- 生成器边界与 test-only 加载；编译期 `include_str!` 依赖仓根。

### 第 4 章 Agent 内核：两层循环

- agentcore 核心契约：消息与内容、AgentEvent、EventStream、工具抽象。
- 两层循环：内层"流式回复→执行工具→回填"，外层"后续消息续跑"，统一出口 `finish()`。
- CLI 与 sidecar 共用同一循环：sidecar 的一次桌面会话就是一个 pigo agent 会话。
- 事件归一：`eventMapper` 把内部事件映射成桌面事件。

### 第 5 章 Provider 与模型系统

- 统一 Provider 接口：OpenAI 兼容、Anthropic Messages、Responses API 多协议驱动。
- 模型目录：models.dev 快照、按 URL 与前缀查找、回退默认值。
- 凭证：配置里只写引用，真实 key 独立存放；OAuth 每登录一行 provider + 一条加密凭证，短期令牌按请求解析。
- 子进程环境清洗与密钥不外泄。

### 第 6 章 工具系统与权限边界

- 工具注册、参数校验、单调用与批量执行、panic 兜底。
- 内置工具面：读写、搜索、Bash 后台、Web、Todo、记忆、子 Agent 委派。
- 信任闸门与路径边界：副作用工具需确认；`--allowed-tools` / `--disallowed-tools` 硬边界。
- 预算与审批：输出预算、超时、计划审批状态机、风险分级。

### 第 7 章 会话、转录与上下文压缩

- 两套会话模型：CLI 的 JSONL 消息树 vs 桌面的 host-core SQLite + JSONL 转录。
- 分叉与还原：revision、fork/rewind、检查点 generation。
- 上下文压缩：切点、摘要、阈值，CLI 与桌面共享 `SettingsForWindow`。
- 持久记忆与 `/dream`：FTS5 + BM25、作用域、记忆何时进（不进）桌面提示词。

### 第 8 章 渲染层与工作台

- 通道式 bridge：渲染层只经 `pi_desktop_invoke` 一个 Tauri 命令与壳对话，信封一律 resolve。
- 路由：`router.rs` 先走转发行，再走本地/包裹处理器，未承载通道返回显式标记。
- 状态：单一 zustand store + 各切片；Composer / 会话树 / 侧栏 / 工作面板如何组装。
- 类型来源：packages/shared 的协议类型与 i18n（英文为权威源）。

### 第 9 章 扩展生态

- Skills：文档型技能，渐进式披露，`skill` 工具按名取正文。
- Plugins：Node 子进程隔离，manifest + 权限 + 视图 + MCP，插件面板桥。
- MCP：用户自有服务器，工具名 `mcp_<server>_<tool>`，只读低风险白名单。
- 子代理与 Hooks：后台委派族、9 个生命周期事件点、fail-open。

### 第 10 章 连接外界与远程控制

- IM 通道：飞书 WebSocket、微信长轮询，路由中枢按聊天排队、绑定会话、推送进度卡。
- RACP 远程 Agent 控制协议：TypeBox schema 为单一来源，session/turn/event/approval 编排。
- 控制端点：回环令牌守护的窄目录，只暴露只读与已授权操作。
- Webhook 与 Web 前端：review 会话、REST + SSE 的 `http.Handler`。

### 第 11 章 认知层与工程交付

- AOCI 认知索引：为什么结构派生不等于认知；配置（设置页）、生成（项目菜单）、条目（对话）三层分离。
- 索引格式与治理：根清单 / meta 卷 / code 卷、FRAS 标签、基线与对齐、MCP 项目级注册。
- 构建与交付：Windows manifest 注入的来龙去脉、NSIS 打包、CI 矩阵、双语文档检查。
- 从认知索引到本书：本书自身如何以索引为事实源写就。

### 附录：速查与名词

- 命令速查、目录与环境变量速查、关键名词解释（agentcore / host-core / sidecar / FRAS / RACP 等）。

### 后记：取舍与延伸

- 从架构图看设计取舍：进程隔离、契约优先、权限默认收紧、认知层为何外接。
- 可延伸方向与读者如何继续。
