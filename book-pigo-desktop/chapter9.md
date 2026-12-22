# 扩展生态

> **主线坐标｜第 ② 站的装配、第 ⑧ 站的特例**：第 4 章说过，工具集与技能在装配期被发现；第 6 章的子代理是工具的一个特例。本章把这些"挂载上去的能力"集中讲清。

一个 Agent 的内核再强，能力总有边界。pigo 的可生长性来自四层扩展机制：Skills、Plugins、MCP、子代理，外加一套 Hooks。它们回答不同问题，由轻到重排列——从"一段提示词"到"一个独立进程"。

![图9-1 三层扩展点](images/fig10-1.png){#fig:9-1 width=100%}

## Skills：文档型能力，按需取正文

Skill 是一份带 front-matter 的 Markdown 文档，放在 `~/.agents/skills`（桌面侧也在 `.agents` 根下，带作用域与启用态）。它**不是子程序，而是说明书**：系统提示里列出每个可见 skill 的名称、描述与位置，模型判断任务匹配时，用 `skill` 工具按名取回正文，照着做。

这叫**渐进式披露**——提示词里只放目录，正文按需加载，既不占窗口，又能让模型知道"有什么能力可用"。认知索引标注的约束很具体：名称、描述、单文件都有上限，且 host 按字符、CLI 按字节计数，差异由 `skill-limits.json` 声明、权威方向是 CLI 的 agentskills.io 规则。

早期实现曾把每个 skill 派生为一个子代理（正文当 system prompt）。这条路径已被移除——它让 skill 语义与子代理耦合，且和桌面的文档型解释不一致。现在 skill 统一为文档语义，是"跨端契约对齐"的一个成果。

## Plugins：进程隔离的可执行扩展

Plugin 是真正能执行代码的扩展。桌面侧每个插件跑在**独立的 Node 子进程**里：壳用系统 node 拉起 `plugin_host.js`，在 stdio 上以 NDJSON JSON-RPC 通信，方法包括 `load` / `unload` / `runCommand` / `executeTool` / `updateSettings` / `themes`。

进程隔离带来崩溃保护：插件挂了，壳的其余部分照常工作。代价是 Node 成为插件面的运行时依赖——缺失时插件不启动，但主程序不受影响。

插件的清单（manifest）声明权限、视图、总线、MCP 与主题。校验总入口在 `packages/plugin-sdk/src/index.ts`，配合 `fs-policy.ts`（文件系统范围）与 `net-policy.ts`（出网允许表）。插件面板与视图页经注入的 `window.pluginBridge` 把调用转回壳的 `pi-desktop/plugin/bridge/invoke`，由 Rust 侧统一执行权限矩阵——插件无法自己放大权限。

CLI 侧还有另一套插件机制：`internal/plugin` 的可执行 JSON-RPC 插件，以及 `cmd/pigo-mcp-bridge` 把用户自有 MCP 服务器桥接成插件。这两套与桌面的 Node 插件并不兼容，属于产品面差异。

## MCP：把外部工具接进来

MCP（Model Context Protocol）让用户的服务器以标准协议接入。桌面侧 `mcp.rs` 负责连接、发现与执行工具；工具对模型暴露为 `mcp_<server>_<tool>`——这个命名规则在 Rust 与 Go 两侧一致，是跨端契约的范本。

风险策略上：只读工具（`aoci_rules`、`aoci_overview` 等）被声明为低风险白名单，避免每次查询弹审批；写类工具与任何未核实的新工具保持 Medium，走正常审批。白名单是集中常量表，官方工具集变化时只改一处。

AOCI 认知索引正是通过 MCP 接入的——第 11 章会展开这条链路。

![图9-2 子 Agent 委派时序](images/fig9-7.svg){#fig:9-2 width=100%}

## 子代理：后台委派族

子代理是"用 Agent 调度 Agent"。桌面侧是一组工具：`Task` / `TaskWait` / `TaskList` / `TaskStop`——后台运行、并发上限、等待超时，定义来自 `~/.agents/subagents` 加 5 个内置；子代理在独立进程里跑一整圈循环，父进程只拿回结论。未被读的报告会在空闲后由恢复提示送达，所以子代理不会静默结束父回合。

CLI 侧则是单一同步阻塞的 `task` 工具，没有后台句柄族。这是被明确声明的产品面差异——两种形态各自闭环，不互相映射。

## Hooks：九个生命周期事件点

Hooks 让你在 Agent 运行的关键节点挂外部命令，对齐 Claude Code 的契约：事件写进 hook 的 stdin，读回 stdout 决定放行还是拦截。共 9 个事件点：PreToolUse / PostToolUse / UserPromptSubmit / Stop / SubagentStop / SessionStart / SessionEnd / PreCompact / Notification。

它有一条重要纪律：**循环不依赖 hooks**——hooks 由 CLI 装配层（`internal/cli/run/hooks_install.go`）挂进 `BeforeToolCall` / `AfterToolCall` 等接缝。没配 hook 时 dispatcher 是 nil，零成本。执行遵循 fail-open：单个 hook 挂了只告警跳过，不阻断 Agent；但 PreToolUse 一旦拦截就短路后续 hook，避免"被拦下的调用又被改写"。

## 从扩展到外界

Skills、Plugins、MCP、子代理、Hooks 让 Agent 的能力可以生长，但它们仍在项目内部。pigo 还有一类机制，把 Agent 接到项目之外的世界——IM 平台、远程控制端、Webhook、嵌入式 Web 前端。这是下一章的主题。
