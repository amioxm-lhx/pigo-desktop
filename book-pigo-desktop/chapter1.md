# 项目全景与目录版图

> **主线坐标｜第 ① 站**：本章给出整张地图的边界——一个仓库里究竟装了什么，哪些是内核、哪些是外壳，以及一条容易被忽略的红线：`desktop/` 不能独立构建。

要厘清一个项目，第一件事不是钻进代码，而是画清楚它的**边界**：它是一个仓库还是多个？哪些目录是产品、哪些是工具、哪些是文档？谁依赖谁？哪些看似独立的东西其实剪不断？本章就回答这些问题。

![图1-1 pigo 高层运行架构](images/fig1-1.svg){#fig:1-1 width=100%}

## 一个仓库的两种许可

pigo 的 monorepo 有一个容易被忽略的法律边界：**根目录与 `desktop/` 的许可不同**。

- **仓库根**（`cmd/`、`internal/`、`agent/`、`contracts/` 等）以 **MIT** 许可发布（`LICENSE`）。
- **`desktop/` 子树**整体以 **LGPL-3.0-or-later** 分发（`desktop/LICENSE`）。

这不是笔误，而是移植历史留下的分界：桌面工作台源自上游 Pi-Desktop，其代码沿用了原来的许可；pigo 的 Go 内核则是重新实现。分发组合时，按 LGPL 处理 `desktop/`、按 MIT 处理其余部分。`desktop/README.md` 与 `desktop/README.zh-CN.md` 里那些指向上游仓库的徽章与下载链接，也提醒你这条边界的来源——它们是上游产品的门面，与本仓库路径并不一致。

> 阅读或二次开发时，先确认你要改的是哪一侧：许可、贡献流程、CI 归属都不一样。

## 根目录版图：内核与工具

仓库根层可以从职责上分成几组：

| 目录 | 职责 |
| --- | --- |
| `cmd/pigo/` | CLI 入口，`main()` 只做 flag 解析、配置叠加与分派 |
| `cmd/pigo-mcp-bridge/` | 把用户自有 MCP 服务器桥接成 pigo 插件的过渡实现 |
| `internal/agentcore/` | 贯穿全局的核心类型契约：消息、内容、事件、工具、钩子 |
| `internal/runtime/` | Agent 内核：两层循环、流式回复、压缩、子代理、技能、斜杠命令 |
| `internal/agenttool/` | 内置工具实现：读写、搜索、Bash、Web、Todo、任务委派等 |
| `internal/provider/` | Provider 接口、多协议驱动、注册表、鉴权 |
| `internal/session/` | CLI 会话持久化（JSONL 消息树 + SQLite 后端） |
| `internal/trust/` | 项目信任闸门 |
| `internal/compaction/` | 上下文压缩 |
| `internal/memory/`、`internal/dream/` | 持久记忆与整合蒸馏 |
| `internal/plugin/`、`internal/pkgmgr/` | 插件与包管理 |
| `internal/im/`、`internal/cli/imcmd/` | IM 通道（飞书 / 微信）与远程控制命令 |
| `internal/mcp/`、`internal/jsonrpc/` | MCP 客户端与 JSON-RPC 传输 |
| `internal/remotecontrol/`、`internal/serve/`、`internal/web/` | 局域网远程控制与可嵌入 Web 前端 |
| `agent/` | 可嵌入 Go SDK，公开面不暴露 `internal` 类型 |
| `contracts/` | 跨端契约夹具（本书第 3 章主角） |
| `book/`、`docs/`、`plan/` | 电子书、双语文档站、方案文档 |

`go.mod` 定义了根模块 `github.com/smallnest/pigo`，Go 1.27+。`.goreleaser.yaml` 负责五平台二进制的构建、归档命名、checksums 与 GitHub Release，版本信息靠 `ldflags` 注入 `main` 包的 `version`/`commit`/`date` 变量——重命名这些变量会让构建出的二进制版本信息为空。

`README.md` 是对外门面：特性、架构、命令、Provider、工具、运行模式、SDK、安全边界。它标注"覆盖 CLI 内核 v0.5.6 并混入尚未发版的桌面端与服务端能力"——核对现状时要区分版本口径。`CHANGELOG.md` 按 Keep a Changelog 1.1.0 记录每次变更，Unreleased 段收纳尚未发版的桌面端与 IM 能力。

## desktop/ 版图：工作台的四层

`desktop/` 是一个内部 pnpm 工作区 + Cargo workspace，按职责可以分成四层：

```
desktop/
├── crates/host-core/          # Rust：持久化、工具权威、权限、provider、计划审批
├── sidecar/                   # Go：agent 循环（复用根仓库 internal/）
├── apps/desktop-tauri/        # Tauri 2 壳 + React 渲染层（应用本体）
│   ├── src-tauri/             # Rust 壳：IPC、OAuth、MCP、插件宿主、AOCI
│   └── src/                   # React 渲染层：组件、features、stores、hooks
├── packages/                  # 共享 TS 包：shared / i18n / plugin-sdk / agent-runtime / agent-host
├── docs/                      # VitePress 双语文档站 + 规范 + ADR
├── examples/plugins/          # 示例插件
└── build-windows-local.ps1    # Windows 一键构建脚本
```

**host-core** 是 Rust 进程，也是桌面端的"持久层与工具权威"：SQLite 数据库、会话转录、权限审批队列、provider 行与模型目录、计划审批、工具执行。它经 stdin/stdout 上的 NDJSON JSON-RPC 对外服务（第 2 章详述）。

**sidecar** 是独立 Go module（`desktop/sidecar/go.mod`），通过 `replace github.com/smallnest/pigo => ../..` 复用根仓库的 Go 包。它跑 agent 循环，工具调用全部代理回 host-core——这是"桌面端内部不存在同能力双实现"的关键。

**desktop-tauri** 是应用本体：Rust 壳负责窗口、IPC、OAuth、MCP 运行时、插件宿主、导入器、站点采集；React 渲染层负责 UI 与交互，不直接访问 SQLite。

**packages/** 是 TS 共享层，其中 `packages/shared` 与 `contracts/` 一起构成跨端一致性的地基（第 3 章）。

## 一条红线：desktop/ 不能独立构建

认知索引在 `desktop/AGENTS.md` 与 `contracts/README.md` 的条目里，反复强调一条"不可为"：

> **`desktop/` 不能作为独立树构建或测试。必须检出整个 monorepo。**

原因有两层：

1. **编译期嵌入**：`desktop/crates/host-core/src/contract_tests.rs` 用 `include_str!("../../../../contracts/<name>.json")` 引用契约夹具，路径从 `src/` 上溯四级到仓库根。把 `desktop/` 单独拷出去，这些 `include_str!` 立即找不到文件。
2. **模块依赖**：`desktop/sidecar/go.mod` 用 `replace` 指向 `../..`，即根模块。sidecar 的 agent 循环依赖根仓库的 `internal/*`。

这条约束决定了三件事：CI 必须在仓库根跑（根 `ci.yml` 覆盖 root 模块、sidecar 模块与 host-core 契约测试，而 `desktop/.github/workflows/ci.yml` 属上游、在本仓库**永不执行**）；开发要用完整 checkout；任何"把 desktop 拆成独立仓库"的设想都要先解决这两层依赖。

## 认知层：新增的第三根支柱

本次建索引之后，仓库根多了一组 AOCI 文件（`aoci.txt`、`aoci.meta.txt`、`aoci.code.txt`、`.aoci/`），并在 `AGENTS.md` 里写入了受管的 AOCI 协议段。它们不是源代码，而是**关于代码的认知**：1891 条对象，每条写清职责、关系、API 与约束。

这组文件把"模型如何理解这个仓库"变成了产品能力的一部分——第 11 章会专门讲。对本书而言，它们是写作的事实准绳：全书每个关于路径、常量、进程、契约的陈述，都以它们为起点，再对照源码核对。

## 从版图到进程

至此，我们已经看清了仓库的边界：一个 monorepo，MIT 内核 + LGPL 桌面，四层桌面结构，一条不可独立构建的依赖红线，外加一层新生的认知索引。

但"目录版图"是静态的。真正让这个项目活起来的，是**运行时到底有几个进程、它们怎么启动、怎么对话**。下一章，我们就从静态版图走进动态进程模型。
