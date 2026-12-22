# 工具系统与权限边界

> **主线坐标｜第 ⑥–⑧ 站**：导读里"过信任闸门 → 执行工具 → 回填"这一串，全在本章。工具是 Agent 的手脚，而让手脚不乱动的，是闸门、边界与预算三道锁。

如果说 Provider 让 Agent 会"想"，工具让它会"做"。pigo 的工具系统回答三个问题：工具有哪些、怎么安全执行、如何不被单个失控的工具拖垮整轮对话。

![图6-1 工具注册与批量执行](images/fig5-1.png){#fig:6-1 width=100%}

## 工具面：从内置到委派

CLI 侧的内置工具集包括：

- **文件读写编辑**：`read` / `write` / `edit`；
- **搜索**：`grep` / `find`；
- **命令执行**：`bash`，支持 `run_in_background` 后台执行，配套 `bash_output` / `kill_bash`；
- **网络**：`webfetch`（含 HTML→Markdown）、`websearch`（Tavily / Brave / 无 key 的 DuckDuckGo 自动选后端）；
- **任务与状态**：`todo`、`schedule_*` 提醒、`goal`、记忆检索；
- **委派**：`task` 子 Agent（第 9 章）。

桌面侧的工具由 host-core 的 `tools/mod.rs` 提供权威定义，sidecar 通过 `tools.list` 拿到目录后代理执行。工具在三种模式下有不同白名单：`agent` 模式全开，`plan` 模式只读（只有 Read/Glob/Grep），`goal` 模式额外放行 Bash 用于检查——这套白名单由 `mode-tools.json` 契约钉住（第 3 章）。

## 执行主干：校验、预算、并发、兜底

工具执行器的价值，不在于"让工具能跑"，而在于"让一个工具崩了也不拖垮整轮对话"。

一次调用走三步：**参数校验 → 执行 → 结果包装**。参数校验用 JSON Schema，拼错字段当场被拒；批量执行时，执行器按工具性质决定串行还是并发——只读工具可并发，有副作用的串行。整个过程有 panic 兜底：单个工具 panic 被 catch 成一条错误结果，而不是让整个 producer goroutine 倒下。

host-core 侧还有 `tool_budget.rs` 管理的**在途配额**：读写、变更、shell 各有并发上限与每会话变更限制。这是桌面端特有的资源护栏，防止一个 run 无节制地铺开工具调用。

![图6-2 工具批量执行工作流](images/fig5-8.svg){#fig:6-2 width=100%}

编辑工具有一处值得单独说：host-core 的 `Edit` 不是常见的 `old_string/new_string` 语义，而是 path + `tag`(4 hex) + `ops` 的 hashline 行寻址 DSL。CLI 的 `edit` 仍是 `old_string/new_string/replace_all`。这是一处**已声明的产品面差异**——移植成本远高于其余对齐项，被明确记录为待单独立项，而不是悄悄当成缺陷。

## 三道锁：信任、准入、预算

工具系统有三道相互独立的锁，理解它们的分工很重要：

### 第一道：项目信任闸门

`internal/trust` 把"目录级副作用放行"的决策持久化。首次进入一个目录，pigo 停下来问一次，把决定记在案；之后 `bash` / `write` / `edit` 这类副作用工具按记录放行或逐次确认，只读工具直接放行。桌面侧对应 host-core 的 `permissions.rs`——权限审批请求的运行时队列，带超时、参数预览裁剪与按 id 解决。

闸门挂在工具执行器的 `BeforeToolCall`（Schema 校验之后、Execute 之前）。这是全局不变量第二条"副作用过闸"的落点。

### 第二道：工具级准入

`--allowed-tools` / `--disallowed-tools` 划定工具边界：黑名单优先、子 Agent 继承、未知工具名以退出码 2 终止、`--approve` 也不能绕过。这是注册层的硬边界——在工具集被装配时就过滤掉了，不是在调用时问。

桌面侧还有风险分级：`permissions.rs` 的 `tool_risk_with_declared` 把 Read/Glob/Grep 归为低风险，Write/Edit/Bash 归为高风险，插件工具按声明风险分级、缺省 Medium 走正常审批。MCP 的只读工具则被声明为低风险白名单，避免每次查询都弹审批。

### 第三道：输出预算

`budgets.json` 钉住工具的输出上限：bash、grep、read 各有预算，超出则截断并提示。这些值与超时一起被契约夹具锁定，host 与 CLI 若有差异必须带 `difference` 声明。预算防止的是另一种失控：工具本身没崩，但吐出海量输出把上下文窗口撑爆。

## 计划审批：一张独立的状态机

桌面端有一套 CLI 没有的能力：计划与目标审批。`host-core/plans/approval.rs` 实现了一个状态机——权限模式校验、到期在首个读写边界惰性过期、状态迁移与审计同事务提交。这套状态机与 sidecar 的 `EnterPlanMode` / `SubmitPlan` 等模式工具配合，构成桌面特有的"先规划、经审批、再执行"流程。

CLI 侧没有 plan 模式，只有 `goal_*` 工具与目标循环。这是又被 decisions-log 明确声明的产品面差异——两套状态机各自闭环，不互相映射。

## 从工具到记忆

工具执行完，结果作为新消息回填进上下文，循环继续。但上下文窗口是有限的：工具读回的大文件、长对话累积的消息，迟早顶到上限。这就引出下一章的两个主题——会话如何持久化，以及上下文如何压缩。
