# 附录：速查与名词 {.unnumbered}

本附录给出阅读和使用 pigo-desktop 时最常用的速查表，以及贯穿全书的关键名词解释。它们是索引，不是正文——需要时回来查即可。

## 命令速查

| 命令 | 作用 |
| --- | --- |
| `pigo -p "…"` | 无头一次性执行，适合脚本与 CI |
| `pigo`（无参） | 进入交互式 REPL |
| `pigo --output-format stream-json` | 逐行 JSON 事件流，首个事件带 `session_id` |
| `pigo --resume <id>` / `--continue` | 续跑会话 |
| `pigo session export <id>` | 导出会话（md / json / html） |
| `pigo install npm:<pkg>` | 安装 extension / skill / prompt / theme |
| `pigo update` | 自更新二进制（无位置参数时） |
| `pigo im serve` | 启动远程控制频道（飞书 / 微信） |
| `pigo evals` | 运行评测框架 |
| `aoci --repo <根> init/scan/verify/check/mcp/ui` | 认知索引生命周期命令 |

REPL 常用斜杠命令：`/model`、`/models fetch`、`/think`、`/tree`、`/fork`、`/clone`、`/compact`、`/rewind`、`/memory`、`/dream`、`/remote-control`、`/btw`、`/goal`、`/status`、`/export`、`/import`。

## 目录与环境变量速查

| 路径 / 变量 | 含义 |
| --- | --- |
| `~/.pigo/` | CLI 的主数据目录（会话、凭证、插件、记忆） |
| `~/.pigo/.credentials.yaml` | 凭证引用对应的真实 key |
| `$PIGO_HOME/memory`（回退 `~/.pigo/memory`） | 持久记忆根 |
| `~/.pi-agent-go-desktop/` | 桌面端数据目录（SQLite、转录、密钥、插件、日志） |
| `PI_DESKTOP_DATA_DIR` | 覆盖桌面数据目录 |
| `PI_DESKTOP_AOCI_BIN` | 指定 AOCI 二进制路径 |
| `PI_DESKTOP_NODE_BIN` | 指定 Node 插件宿主二进制 |
| `~/.agents/skills`、`~/.agents/subagents` | 用户技能与子代理定义 |
| `contracts/` | 跨端契约夹具（本书第 3 章） |
| `aoci.txt`、`aoci.meta.txt`、`aoci.code.txt` | 认知索引三卷（本书第 11 章） |

## 关键名词解释

- **agentcore**：`internal/agentcore`，定义消息、内容、事件、工具、钩子的核心类型契约；被所有子包依赖，自己不依赖它们。
- **两层循环**：`internal/runtime` 的内层 turn 循环（回复→工具→回填）与外层续跑循环（后续消息）；统一出口 `finish()`。
- **host-core**：桌面端的 Rust 进程，持有 SQLite 持久化、工具权威、权限审批、provider 行与计划审批。
- **sidecar**：桌面端的 Go 进程，跑 agent 循环（复用 pigo 内核），工具调用代理回 host-core。
- **契约夹具**：`contracts/` 下五份 JSON，钉住 Rust 与 Go 的共享值；差异必须以 `difference` 声明并指向 decisions-log。
- **权威方向**：契约里"谁说了算"的方向。工具与预算以 host 为准，技能限额以 CLI 的 agentskills.io 规则为准。
- **FRAS 标签**：AOCI 认知索引里的四维标签（层次 / 模块 / 重要度 / 规模），如 `[EA9L]`。
- **RACP**：Remote Agent Control Protocol，远程观察与控制 Agent 的结构化协议；TypeBox schema 是合约单一来源。
- **信任闸门**：`internal/trust`，把目录级副作用放行决策持久化，在 `BeforeToolCall` 处拦截非只读工具。
- **渐进式披露**：Skill 的机制——提示词只放目录，正文按需用工具取回。
- **hashline**：host-core 的 Edit 语义，用 path + tag + ops 做行寻址，区别于 CLI 的 old_string/new_string。

## 图片资源说明

本书 `images/` 目录直接复制自姊妹篇 `book/images/`，因此图片文件名（如 `fig1-1.svg`）与本章图号不必一一对应；正文中的「图N-M」编号用于交叉引用，与文件名独立。这是为了复用已有配图、避免重复维护。
