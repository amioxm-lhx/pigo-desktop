# 导读：全书地图 {.unnumbered}

在正式进入第一章之前，先给你一张可以随身携带的地图。

这本书要厘清的是一个不小的系统：一个仓库、两种形态、四个进程、五份契约、若干可插拔的能力层。如果逐章读下去而不先看清它们的关系，很容易读成"一章一个模块"的散点。这一节就做一件事：**挑一条真实的命令，分别在现代终端和桌面工作台里各走一遍**，让你看清每一步由谁处理、把接力棒交给谁。读完你会得到一张坐标图——之后每进一章，都知道自己站在全书的哪一格。

![图G-1 一条命令的接力：控制权一站站往下传](images/figG-1.png){#fig:G-1 width=100%}

## 第一遍：在终端里走 {.unnumbered}

```bash
pigo "读一下 main.go，帮我总结它做了什么"
```

这条朴素命令足以让 CLI 内核转满一圈。我们把它拆成六个交接点：

**① 入口与分派 —— `cmd/pigo`（第 1、4 章）**

`main()` 先剥掉 `pigo install` 这类包管理子命令，再用 `pflag` 解析剩余参数：`"读一下 main.go…"` 是提示词，没带 `-p` 就意味着走默认运行模式。此刻还没有任何网络请求，程序只是在**搞清楚你想干什么**。随后 `dispatch()` 按运行形态选择 REPL、TUI 或无头路径。

> 交棒：把散落的意图收敛成一个 `RunConfig`，交给装配层。

**② 装配一次运行 —— `internal/cli/run`（第 4、5 章）**

`run.SetupEnv` 一次性备齐：解析出的 Provider（第 5 章）、注册好的工具集（第 6 章）、发现到的技能与插件（第 9 章）、以及拼好的系统提示。这些零件装进 `LoopConfig`，控制权沿 `StartRun` 交给运行时——**从这里开始，就是 Agent 循环的地盘**。

**③ 两层循环启动 —— `internal/runtime`（第 4 章）**

`StartRun` 拉起 producer goroutine 跑 `runLoop`，先 `emit(AgentStartEvent)` 宣告一次 run 开始，再进入内层循环：把上下文塑形成一次请求，调用与协议无关的 `cfg.Stream(...)`，把流式碎片拼成一条完整的 assistant 消息。这条消息里带着一个 `read` 工具调用——模型判断"我得先看到文件"。

> 交棒：工具调用交给执行器，但执行前要先过一道闸门。

**④ 安全闸门与工具执行 —— `internal/trust` + `internal/agenttool`（第 6 章）**

`read` 是只读的，信任闸门放行；若是 `bash rm -rf` 这类副作用操作，闸门会拦下要确认。`ExecuteToolCalls` 批量执行工具，`ReadTool` 打开 `main.go`，把正文包装成 `ToolResultMessage` 回填进上下文。带着文件内容，内层循环再转一圈——这次模型不再点名工具，直接吐出总结文字。

**⑤ 收尾与落盘 —— `internal/runtime` + `internal/session`（第 7 章）**

内层自然收尾，`emit(TurnEndEvent)`，逐轮钩子（`GetSteeringMessages`、`PrepareNextTurn`、`maybeAutoCompact`）依次登场；压缩闸门每轮都在，只是这条短命令用不到。外层问一句"还有下文吗"，没有则 run 结束，`emit(AgentEndEvent)`，本轮消息被追加进 JSONL 会话文件——明天 `--resume` 还能接上。

**⑥ 你看到答案** —— 终端把流式吐出的总结渲染完毕。

> 一句话压缩这条主线：**CLI 装配出一次运行 → 循环反复地「让 Provider 流式回复 → 过信任闸门 → 执行工具 → 回填」，直到某轮不再点名工具 → 落盘到会话。**

## 第二遍：在桌面里走 {.unnumbered}

现在把同一件事搬到桌面工作台。用户点一下发送，故事变长了——因为多了进程边界。

**① 渲染层发起 —— React（第 8 章）**

你在 Composer 里敲下同样的文字，点发送。渲染层不直接碰任何后端，它只调用一个统一通道 `pi_desktop_invoke`，把请求装箱成带类型的信封。所有会话、工具、设置、插件操作都走这一个口子。

**② 壳层路由 —— `router.rs`（第 2、8 章）**

Tauri 壳（主进程）收到 invoke，先走纯转发通道（proxy），再由本地或包裹处理器接手。`launch.rs` 组装这一轮的参数：选定 provider 与模型、解析 API 密钥、加载项目指令，装配好 `agent.prompt` 的 sidecar 参数。

**③ 两个后端进程 —— host-core 与 sidecar（第 2、7 章）**

这里是桌面与终端最大的不同：**后端被拆成了两个进程**。

- **host-core**（Rust）持有持久化与工具权威：SQLite、会话转录、权限审批、provider 行与模型目录、计划审批。它经 NDJSON JSON-RPC 对外服务。
- **sidecar**（Go）跑 agent 循环——它其实就是把 pigo 内核重新用了一遍：一次桌面会话对应一个 pigo agent 会话。工具调用全部代理回 host-core，自己不写第二份执行逻辑。

壳用 `rpc.rs` 这个 JSON-RPC 客户端与两个后端对话，带超时、重试、崩溃监护与退避。

**④ 工具代理回 host-core（第 6 章）**

模型点名 `Read` 时，sidecar 并不自己读文件——它通过 `tools.list` 拿到的工具目录，把调用代理回 host-core 的 `ToolsExecuteParams`。后者做参数校验、预算检查、路径边界判定，真正落地执行，再把结果回传给 sidecar。这条"工具调用全部代理回 host-core"的设计，是桌面端避免双实现的关键。

**⑤ 事件扇出与回填（第 4、8 章）**

sidecar 的 `agent.event` 经壳的 `events.rs` 转成渲染层转录并落盘；权限请求转成审批提示；插件执行交给 Node 运行时。渲染层收到流式事件，实时更新会话树与转录视图。

**⑥ 你看到答案** —— 图形界面里，文字逐字出现，旁边是这次工具调用的卡片。

![图G-2 十个包是同一条河上依次开合的水闸](images/figG-2.png){#fig:G-2 width=100%}

## 把地图记在心里 {.unnumbered}

两遍走完，把它们叠在一起，就得到本书的坐标系：

| 层 | 终端形态 | 桌面形态 | 对应章 |
| --- | --- | --- | --- |
| 交互 | REPL / TUI | React 渲染层 | 第 4、8 章 |
| 入口 | `main()` / `dispatch()` | `router.rs` / `launch.rs` | 第 1、2 章 |
| 内核 | `internal/runtime` 循环 | sidecar 复用同一循环 | 第 4 章 |
| 能力 | `internal/agenttool` | host-core 工具（权威） | 第 6 章 |
| 状态 | `internal/session` | host-core SQLite + JSONL | 第 7 章 |
| 契约 | `contracts/` + `packages/shared` | 同左 | 第 3 章 |
| 扩展 | plugin / skill / MCP / subagent | 同左 + Node 插件宿主 | 第 9 章 |
| 外界 | IM / Webhook / SDK | RACP / 控制端点 | 第 10 章 |

一张关键认知贯穿全书：**终端与桌面不是两套系统，而是同一套内核的两种装配**。区别在进程边界、在持久化归属、在交互门面；而 Agent 循环、Provider 抽象、工具语义、契约约束，都是共享的。理解了这一点，你读每一章时都能立刻判断："这是内核，还是外壳？是共享的，还是形态特有的？"

带着这张地图，我们进入第 1 章——从最外层的项目版图开始，看清这个仓库的边界。
