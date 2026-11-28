# Repo Wiki 实施方案 v2.4（子命令 + LSP + 复用 provider）

> 版本 v2.4 ｜ 2026-11-29
> 定位：**pigo-desktop 的产品功能**，帮助开发者理解代码、帮助本地 Agent 理解代码。
> 边界：单用户、本地使用，不涉及多人协同开发。
> 已拍板：① 形态为 `pigo repowiki` 子命令；② 存储为 app data + root hash；③ 注入为 session 级 `workspaceBrief`。
> 相对 v2.1：删除独立二进制与工作区写入；修复 provider/MCP/进程模型/Go 工具链/中文检索/多根等接口假设；补齐一致性与验收规则。
> 相对 v2.2：按二次评审闭合 B1–B8——补全 `providercfg` 字段、修正 MCP 记录形状、写死子命令分发约束、改用 OS 文件锁 + 启动期 GC、补 `workspaceBrief` 的调用点/重置/btw、补数据模型与 FTS 细节、补多根进程与性能上限。
> 相对 v2.3：按三次评审闭合 C1–C9——修正 Go module 测试边界、stdin 单用途、MCP 宿主为 Tauri host、`mcp.remove` 必带 `level`、prompt payload 落点、`update`/`resume` 凭据、`--events` 默认、补 `export`、新增 `resolve_pigo_binary`；并把 P0 收窄为 Go-only 无 LLM 闭环。
> v2.4 微调（2026-11-29，闭合核验后）：补齐 2.3 代码组织清单（Rust host / 前端 / builtin skill / 夹具）、统一第 3 章 P0/P1 节奏标注、2.2 通道表补 `resume` 与 `brief` 两行、P0-a 补 `testdata/go-mini` 前置物料。均为文档级一致性修订，**不改架构与接口**。

---

## 0. 结论与边界

**一句话**：在 `pigo` 二进制内新增 `repowiki` 子命令，产物写入 app data（按 root hash 分库），Go 用官方工具链、其他语言用本机 LSP 取事实，LLM 复用根模块 `internal/provider`；桌面 Work Panel 负责构建、浏览、搜索与证据跳转，Agent 通过 MCP 工具 + 内置技能 + session 级摘要使用知识。

### 0.1 IN / OUT

| IN | OUT |
|---|---|
| `pigo repowiki build/update/serve/status/list/search/card/brief/resume/export/version` | 独立 `repowiki.exe` |
| 桌面 Work Panel 内闭环：构建、浏览、搜索、更新、删除 | CI 流水线 / MR 回写 |
| Go 精确分析（工具链可用时）；非 Go 走 LSP | 自研 parser / tree-sitter / CGO |
| 结构索引秒级可用，语义卡片懒生成 | 向量库 / 自研 embedding（v1 不做） |
| 工作树 hash 增量 | commit diff 增量依赖 |
| 人工补充用 overlay，永不被覆盖 | 三路合并 / tombstone / 冲突报告 |
| MCP 工具 + 内置技能 + session 摘要 | 团队锁 / 版本仲裁 / 多租户 |
| app data 存储 + root hash 分库 | 写入用户工作区 |
| 多根工作区按 root 独立建库 | Web 控制台 / 图谱编辑器 |
| LSP 服务器按需检测，缺失自动降级 | 安装包内置 JVM/Node/语言服务器 |

### 0.2 六条硬约束

1. **纯 Go / 无 CGO**：`pigo` 仍可静态构建；LSP 以子进程方式调用本机语言服务器。
2. **不新增可执行文件**：repowiki 是 `pigo` 的子命令；安装包、NSIS 卸载钩子、资源声明都不新增条目。
3. **不写用户工作区**：知识库、日志、overlay、LSP 缓存全部落在 app data。
4. **事实与叙述分离**：符号、边、坐标来自 Go 工具链或 LSP；LLM 只做命名、摘要、叙事。
5. **证据必须可定位**：每条结论对应 `path:line_range`，并通过路径、行号、quote 子串校验。
6. **LLM 复用 provider**：三种 wire 协议由根模块 `internal/provider` 提供；repowiki 只补结构化输出与流式结果收集。

### 0.3 能力分级

| 级别 | 含义 | 触发条件 |
|---|---|---|
| `exact` | 符号、引用、依赖可信 | Go 工具链可用；或 LSP 服务器就绪且项目可导入 |
| `partial` | 部分语义可用 | LSP 初始化/索引超时；Maven 导入失败；部分请求失败 |
| `overview` | 只有目录/文件级概览 | Go 工具链缺失时退化为 `go/ast`；语言服务器缺失；生成代码 |
| `unsupported` | 不生成知识 | 无分析器且无文档价值（不落卡） |

卡片 JSON 与 UI 都携带 `engine` 与 `confidence`；`unsupported` 不进入数据库。

---

## 1. 版本变化

| 维度 | v2.1 | v2.2 |
|---|---|---|
| 形态 | 独立 `repowiki.exe` | **`pigo repowiki` 子命令**，共享二进制与依赖 |
| 存储 | 工作区 `.repowiki/` | **app data + root hash 分库**，不写工作区 |
| 摘要注入 | 新增 `workspaceBrief`，未定注入点 | **`PromptParams.WorkspaceBrief` + sidecar session 缓存** |
| provider 接入 | 改 `StreamConfig` 接口 | **用 `StreamConfig.Extra` 传结构化输出**，不改公共接口 |
| provider 配置 | 提炼 sidecar `buildProvider`（类型冲突） | **`internal/providercfg` 中性结构**，sidecar 映射 |
| Go 分析 | 默认依赖 `go list` | **工具链探测 + `go/ast` 降级为 overview** |
| MCP 配置 | `${workspace}` + `mcpServers` JSON | **双链路**：桌面 host-core DB / CLI `mcp.toml`，绝对路径 |
| 进程模型 | 构建/MCP/锁混在一起 | **构建进程持锁、MCP serve 只读零凭据**；补通道表 |
| 中文检索 | `unicode61` | **入库前 CJK 切分 + 查询同构切分 + 中文召回夹具** |
| 多根 | 单根假设 | **root 维度分库/分锁/MCP id**；摘要聚合 |
| 打包 | 新增 exe + NSIS 钩子 | **零新增**；只测 `pigo.exe` 体积增量 |
| P0 基准 | pigo-desktop 自身 | **`testdata/go-mini`**；pigo-desktop 放 P1 |

#### v2.3 → v2.4（三次评审闭合）

| 项 | v2.3 | v2.4 |
|---|---|---|
| 契约测试 | 根模块 `go test ./...`，称"无需子模块测试" | **sidecar 子模块单独测试**（`provider_test.go`），CI 加一条命令 |
| stdin | 构建输入与 `--provider-config -` 共用 | **stdin 只放构建输入**；`--provider-config` 只收文件，互斥报错 |
| MCP 进程宿主 | 画在 sidecar | **桌面 Tauri host `mcp.rs`**；`CREATE_NO_WINDOW`/stderr 只对 repowiki 记录 |
| `mcp.remove` | 只说带 `id`/`level`/`projectPath` | **必须显式 `level="project"`**，否则删到 global |
| prompt payload | 称"结构体同步字段" | 实际是 `json!` 动态构造：改 `launch.rs:544` / `router.rs:1710` |
| `update` / `resume` 凭据 | 未定义 | **统一读同一份 stdin JSON** |
| `--events` | 可选，默认未定义 | **`build` 默认 NDJSON**，`--events` 仅切人类可读 |
| `export` | 4.3/10/15 提到，命令表缺失 | 补进 0.1 与 2.4 |
| 定位 pigo | 未写 | 新增 `resolve_pigo_binary()`（2.3.1） |
| P0 范围 | 全功能 80%，跨 5 模块 | **收窄为 Go-only、无 LLM 的 P0-a~d** |

---

## 2. 总体架构

```mermaid
flowchart TB
  subgraph DESKTOP["pigo-desktop (Tauri Host)"]
    UI["Work Panel: Repo Wiki<br/>构建 / 浏览 / 搜索 / 证据跳转"]
    JOB["任务管理<br/>NDJSON 事件 / 取消 / 成本"]
    BRIEF["会话启动<br/>生成 workspaceBrief"]
    MCPRUN["MCP runner（Rust mcp.rs）<br/>按 host-core 记录启动子进程"]
  end

  subgraph SIDECAR["pigo sidecar"]
    SKILL["内置 Skill: repo-wiki"]
    SESS["session state<br/>workspaceBrief 缓存"]
  end

  subgraph PIGO["pigo.exe（子命令）"]
    CMD["cli/repowikicmd<br/>参数 / 事件 / 退出码"]
    ING["Ingest / Unit Planner"]
    ANA["Analyzer Registry"]
    GOA["Go Analyzer<br/>go list → go/ast 降级"]
    LSPC["LSP Client"]
    PROV["Provider Adapter<br/>internal/provider + CollectStream"]
    CARD["Card Synthesizer"]
    IDX["FTS5 + 符号索引"]
    DB[("app data<br/>roots/&lt;hash&gt;/state.db")]
  end

  subgraph EXT["本机语言服务器（可选）"]
    S1["gopls / tsserver / jdtls / volar / pyright / clangd"]
  end

  LLM["LLM 端点<br/>OpenAI Chat / Anthropic Messages / Responses"]

  UI --> JOB
  JOB -->|"子进程 + stdin 凭据 + stdout NDJSON"| CMD
  BRIEF -->|"pigo repowiki brief --root ..."| CMD
  CMD -->|"brief 正文（≤4KB）"| BRIEF
  BRIEF -->|"agent.prompt.workspaceBrief"| SESS
  SESS --> SIDECAR
  SKILL --> SIDECAR
  MCPRUN -->|"stdio JSON-RPC（只读，NDJSON）"| CMD
  CMD --> ING --> ANA
  ANA --> GOA
  ANA --> LSPC
  LSPC <-->|"stdio JSON-RPC"| S1
  GOA --> DB
  LSPC --> DB
  ING --> CARD
  CARD <-->|"片段 + 事实摘要"| PROV
  PROV <--> LLM
  CARD --> DB
  DB --> IDX
  CMD -->|"status/search/card/brief --json"| UI
```

### 2.1 组件职责

| 组件 | 输入 | 输出 | 调 LLM |
|---|---|---|---|
| CLI 前端 | 子命令参数、stdin 凭据 | NDJSON 事件 / JSON 查询结果 / 退出码 | 否 |
| Ingest | root、`.gitignore`、排除规则 | `files`、语言识别、工作树 hash | 否 |
| Unit Planner | Go package / Maven module / tsconfig / 目录 | `units` | 否 |
| Go Analyzer | `go` 工具链或源码 | symbols / import edges / 文档 | 否 |
| LSP Client | 文件 + 语言服务器 | symbols / definition / references / callHierarchy / typeHierarchy | 否 |
| Provider Adapter | `providercfg.Config` + 提示词 + JSON Schema | 结构化 JSON + usage | 是 |
| Card Synthesizer | 单元事实摘要 + overlay | 结构卡（无 LLM）+ 语义卡（LLM） | 是 |
| Indexer | 卡片 + 符号 + CJK 切分 | FTS5 / 符号索引 | 否 |
| MCP Server | 只读查询 | 卡片 / 检索 / 影响面 | 否 |

### 2.2 进程与通道（必须按此实现）

| 通道 | 发起方 | 进程 | 协议 | 承载内容 | 凭据 |
|---|---|---|---|---|---|
| 构建/更新 | 桌面 JOB | `pigo repowiki build` / `update`（短生命周期） | stdin JSON + stdout NDJSON | 启停、进度、成本、错误 | stdin 一次性注入 |
| 恢复 | 桌面 JOB | `pigo repowiki resume --job <id>`（短生命周期） | stdin JSON + stdout NDJSON | 续跑 paused job | stdin 一次性注入（同 `build`，见 2.4） |
| 摘要生成 | 桌面 | `pigo repowiki brief --root ... --json`（短生命周期） | stdout JSON | 摘要文本 + digest | 无 |
| UI 查询 | 桌面 UI | `pigo repowiki status/list/search/card --json` | stdout JSON | 列表、详情、状态 | 无 |
| MCP | 桌面 Tauri host（`src-tauri/src/mcp.rs`） | `pigo repowiki serve --mcp --root ...`（每个项目组 1 个常驻进程） | stdio JSON-RPC（NDJSON） | 5 个只读工具 | **零凭据** |
| 摘要注入 | 桌面 | sidecar `agent.prompt` | JSON 字段 | `workspaceBrief` | 无 |
| 桌面记录 | 桌面 | host-core `McpServerRecord` | 内部调用 | MCP 注册、scope | 无 |

**构建事件（stdout NDJSON，一行一个）**：

```json
{"type":"started","roots":[{"root":"D:\\work\\project","buildId":12}]}
{"type":"progress","root":"D:\\work\\project","stage":"structure","done":3,"total":20}
{"type":"unit","root":"D:\\work\\project","id":"example.com/x/pkg","status":"carded","confidence":"exact"}
{"type":"cost","root":"D:\\work\\project","tokens":1420,"usd":0.0031}
{"type":"warning","root":"D:\\work\\project","code":"go_toolchain_missing","message":"已降级为语法概览"}
{"type":"done","root":"D:\\work\\project","buildId":12,"cards":20,"partial":2}
{"type":"error","root":"D:\\work\\project","code":"lsp_init_timeout","message":"jdtls 初始化超时"}
```

规则：

- **锁必须是 OS 级文件锁**（`<root>/state.db.lock`）：Windows 用 `LockFileEx`，Unix 用 `flock`（`golang.org/x/sys`，已是间接依赖，提升为直接依赖）。**不要**用"锁文件是否存在"判断——进程被强杀后内核自动释放锁，存在性锁会永久卡死。
- 构建进程启动时执行 **startup GC**：把上个进程遗留的 `builds.status='running'` 标为 `cancelled`，清理临时目录与 `jobs.status='running'`；再开始新构建。
- 取消 = 终止构建进程树（Windows `taskkill /T /F`，Unix 杀进程组）。**不依赖退出钩子**；`builds.status` 由下次启动的 startup GC 修正，`active_build_id` 始终不变。
- MCP serve 不加锁，以只读方式打开 SQLite（`PRAGMA query_only` + `busy_timeout=5000`，**不设置 `journal_mode`**），每次查询重新读取 `meta.active_build_id`，不缓存。
- MCP serve 不接收、不持有任何 LLM 凭据；构建进程退出即销毁凭据。
- 架构图中的 MCP 方向必须是 **桌面 Tauri host → repowiki**（`src-tauri/src/mcp.rs` 既是 MCP client 也是子进程启动方；`desktop/sidecar/internal/` 内没有 MCP client）。
- MCP 的 stdio 是 **NDJSON**（一行一个 JSON-RPC），不是 LSP 的 `Content-Length` 帧；`serve --mcp` 复用 `internal/cli/headless/subagent_rpc.go` 的 transport 约定（16MB 行上限、`json.Encoder`、日志走 stderr）。
- **构建进程的 stdin 只有一个用途：完整构建输入 JSON**（读到 EOF 后不再读）。不存在 `--provider-config -`，provider 字段就在这份 JSON 里。
- 桌面 Tauri host 以**隐藏窗口**方式启动 MCP 子进程（Windows `CREATE_NO_WINDOW`）；该 flag **只对 repowiki 记录生效**，不改变其他 MCP server 的行为。
- `mcp.rs` 当前对子进程使用 `.stderr(Stdio::null())`；repowiki 记录必须把 stderr 重定向到 `<data-dir>/roots/<hash>/logs/mcp-stderr.log`，否则 `serve --mcp` 的启动/协议错误不可见。同样只对 repowiki 记录生效。
- 退出码：`0` 成功；`2` 用法错误；`3` 构建失败；`4` 已有构建（`build_in_progress`）；`5` schema 不兼容需重建。
- 「摘要生成」（`pigo repowiki brief`）由桌面在根集合或 build 版本变化时调用，结果缓存后经「摘要注入」行随每轮 `agent.prompt` 发给 sidecar——**两行是不同通道**（架构图 `BRIEF → CMD` 指前者）。`resume` 与 `build` 共用同一份 stdin 输入 JSON（含凭据），见 2.4。

### 2.3 代码组织

```
[P0-a~d] / [P1] = 交付批次；本清单覆盖 P0 实际会改到的**全部**位置（含 Rust host、前端、skill 与夹具）。

Go 侧（`pigo` 二进制）
cmd/pigo/main.go                         # [P0-a] 增加 repowiki 子命令分发（pflag 与 applyFileConfig 之前）
internal/cli/repowikicmd/                # [P0-a] 参数解析、NDJSON 事件、退出码
internal/repowiki/
├── ingest/                              # [P0-b] 扫描、hash、排除
├── unit/                                # [P0-b] 目录/包划分（Go 降级）；[P1] Maven / tsconfig
├── analyzer/
│   ├── golang/                         # [P0-b] 工具链探测 + go/ast 降级；[P1] go/packages 精确模式
│   └── lsp/                            # [P1] transport / client / registry / position / extract
├── cards/                              # [P0-b] 结构卡 + evidence 校验；[P1] 语义卡
├── index/                              # [P0-b] FTS5、CJK 切分、符号表
├── store/                              # [P0-a] app data 布局、build generation、OS 锁、startup GC
├── mcp/                                # [P0-c] 只读 5 工具（复用 RunSubAgentRPC transport）
├── brief/                              # [P0-b] digest 生成
└── export/                             # [P1] 导出到指定目录
internal/provider/collect.go             # [P1] 流式结果收集
internal/providercfg/                   # [P1] 中性 ProviderConfig + resolveAPIStyle
internal/builtinskills/skills/repo-wiki/ # [P0-c] 新增 skill + bump collection Version
testdata/go-mini/                        # [P0-a] P0 验收基准夹具（当前不存在，见 12 节）

Rust 侧（Tauri host）
desktop/apps/desktop-tauri/src-tauri/src/
├── pigo_bin.rs                         # [P0-a] 新增 resolve_pigo_binary()
├── mcp.rs                              # [P0-c] repowiki-only CREATE_NO_WINDOW + stderr 落盘（不改其他 MCP server）
├── launch.rs                           # [P0-c] sidecarParams 加 workspaceBrief（json!，launch.rs:544）
└── router.rs                           # [P0-c] prompt 装配带 brief；[P0-d] 新增 files.openAtLine 命令

Rust 侧（sidecar）
desktop/sidecar/internal/protocol/      # [P0-c] PromptParams 增加 workspaceBrief
desktop/sidecar/internal/runtime/       # [P0-c] session brief 缓存 + 系统提示渲染（含 btw.go）

前端（TS/React）
desktop/apps/desktop-tauri/src/components/workpanel/
├── WorkPanel.tsx                       # [P0-d] 注册 Repo Wiki tab
├── RepoWikiTab.tsx（新增，名称可定）  # [P0-d] 状态/列表/搜索/卡片最小面板
└── FileViewer.tsx                      # [P0-d] 接受 revealRange prop 并滚动定位
```

> 补充：`go.mod` 只在 **P1** 新增 `golang.org/x/tools`（精确模式依赖，见 2.3 约束 4 / 3.1），**P0 不改 `go.mod`**；host-core 无需改动——`mcp.upsert` / `mcp.remove` 已存在，桌面只是调用方。

分发位置（`cmd/pigo/main.go`，与 `session`/`evals`/`im` 同一层）：

```go
if len(os.Args) > 1 && os.Args[1] == "repowiki" {
    os.Exit(repowikicmd.Run(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
}
```

**不可变分发约束**（写死，防止后续重构破坏）：

1. 分发位置必须在 `pflag.Parse`、`applyFileConfig`、`config.toml`、`mcp.toml`、builtin skills bootstrap **之前**；否则 `serve --mcp` 会读 `mcp.toml` 并把自己再启动一遍，造成无限递归。
2. `serve --mcp` 与 `build`（默认即 NDJSON 事件）模式下 **stdout 独占协议输出**，任何诊断/日志只能走 stderr。
3. 参数解析后只做本进程需要的初始化，不加载交互式 agent 配置。
4. 不新建 go.mod。精确模式用到的 `golang.org/x/tools` 在 **P1** 才 `import`、才加入根 `go.mod`；它是静态链接，`import` 即进二进制，不存在"仅精确模式运行时加载"。**P0 不引入该依赖**（P0-b 跳过 `go/packages`），但 P0 仍需单独记录加入 repowiki 子命令后 `pigo.exe` 的体积增量——两件事互不相干，见 11 节。
5. **模块测试边界**：根模块 `go test ./...` 只覆盖根模块新增包，**不会递归进 `desktop/sidecar` 子模块**；`internal` 规则也不允许根模块测试 import sidecar 包。`providercfg.Build` 与 sidecar `buildProvider` 的契约测试必须写在 `desktop/sidecar/internal/runtime/provider_test.go`，CI 单独执行 `cd desktop/sidecar && go test ./...`。

### 2.3.1 桌面如何定位 `pigo`（P0 第一件事）

新增 `resolve_pigo_binary()`（落 `desktop/apps/desktop-tauri/src-tauri/src/pigo_bin.rs`）：

- Windows：`current_exe().parent()/pigo.exe`（与 `pigo-desktop.exe` 同级，正是 `tauri.windows.conf.json` resources 的映射位置）；
- macOS：`current_exe().parent()/pigo`（`Contents/MacOS`）；
- Linux：`current_exe().parent()/pigo`；
- 找不到时返回明确错误，**不回退到 `PATH`**，避免用到错误版本。

所有 repowiki 子进程（build/status/search/brief）与 MCP 记录的 `command` 都必须走这个函数。`boot.rs:43` 的 `resolve_sidecar_binary` 不能复用（目标文件名不同）；`remote_channel.rs:779` 的 `resolve_binary` 读的是远程通道配置，也不复用。

### 2.4 命令与构建输入

| 命令 | 作用 | stdin / 凭据 |
|---|---|---|
| `pigo repowiki build --root <abs> [--root ...] --data-dir <abs> [--events=ndjson\|text] [--no-llm]` | 全量/自动增量构建；**默认 `ndjson`** | 构建输入 JSON（含 provider） |
| `pigo repowiki update --root <abs> [--data-dir <abs>]` | 等价于 `build --incremental` | 同一份构建输入 JSON |
| `pigo repowiki resume --root <abs> --job <id> [--reset-budget] [--data-dir <abs>]` | 恢复 paused 构建 | 同一份构建输入 JSON |
| `pigo repowiki serve --mcp --root <abs> [--root ...] --data-dir <abs>` | MCP 只读服务（NDJSON） | 无（零凭据） |
| `pigo repowiki status --root <abs> [--data-dir <abs>] --json` | 构建状态、覆盖率、stale、能力等级 | 无 |
| `pigo repowiki list --root <abs> [--data-dir <abs>] --json` | 单元/卡片列表 | 无 |
| `pigo repowiki search --root <abs> --query <q> [--data-dir <abs>] --json` | 检索 | 无 |
| `pigo repowiki card --root <abs> --unit <id> [--data-dir <abs>] --json` | 取卡片 | 无 |
| `pigo repowiki brief --root <a> [--root <b>] [--data-dir <abs>] --max-bytes 4096` | 生成会话摘要（Markdown） | 无 |
| `pigo repowiki export --root <abs> --out <dir> [--data-dir <abs>]` | 复制 cards/guide/digest/overlays 到目标目录 | 无 |
| `pigo repowiki version --json` | 版本与 schema 信息 | 无 |

`--events` 只切换事件格式：缺省 `ndjson`（stdout 独占），`text` 仅调试用人类可读输出。桌面构建一律不传 `--events`，仍能收到进度/成本事件。

桌面/UI 调用 `status/list/search/card/brief` 时统一追加 `--data-dir <abs>`，避免与 CLI 默认目录不一致。

构建输入（stdin 一次性 JSON；`apiKey` 只出现在这里）：

```json
{
  "roots": ["D:\\work\\project"],
  "dataDir": "C:\\Users\\me\\AppData\\Local\\pigo\\repowiki",
  "incremental": true,
  "budget": {"tokens": 1500000},
  "structuredOutput": "auto",
  "provider": {
    "id": "anthropic",
    "name": "Anthropic",
    "apiStyle": "anthropic",
    "modelApi": "",
    "baseUrl": "https://api.anthropic.com",
    "modelId": "claude-sonnet-4-5",
    "apiKey": "<secret>",
    "authKind": "api_key",
    "supportsReasoning": true,
    "supportsImages": true,
    "headers": {},
    "model": {
      "name": "Claude Sonnet 4.5",
      "api": "anthropic",
      "baseUrl": "https://api.anthropic.com",
      "contextWindow": 200000,
      "maxTokens": 8192,
      "reasoning": true,
      "toolCall": true,
      "input": ["text", "image"]
    }
  }
}
```

`--provider-config <file>` 只接受**文件路径**，读取与 stdin 同一结构，用于 CLI 独立运行；**不支持 `-`（stdin）**。stdin 输入与 `--provider-config` 互斥：同时提供即用法错误，退出码 `2`。

配置优先级（从高到低）：**命令行参数 > stdin JSON > `<data-dir>/plan.yaml` > 默认值**。`token_budget`、并发度、`structuredOutput` 按此顺序解析；`apiKey` 只能来自 stdin JSON 或 `--provider-config <file>`。`build`/`update`/`resume` 三个可能调用 LLM 的命令都读同一份 stdin JSON。

---

## 3. 分析后端

### 3.1 Go 分析：先探测工具链，再决定精确还是降级

> 交付节奏：**P0 只实现降级模式**（`go/ast`，纯标准库）。探测顺序仍执行（用于决定 `degraded` / `overview` 标记），但 **P0 不进入 exact 分支、不 `import` `go/packages` 或 `x/tools`**；精确模式与本节其余内容整体在 **P1**。

**探测顺序**：

```
1. exec.LookPath("go")；不存在 → 直接 go/ast
2. 读取 go.mod 的 go/toolchain 指令，与 `go env GOVERSION` 比较
3. 子进程 `cmd.Dir=root`，环境固定：GOTOOLCHAIN=local（禁止静默下载）、
   GOFLAGS=-mod=readonly、离线模式 GOPROXY=off
4. `go list -json -deps ./...` 成功 → exact；失败 → go/ast
```

- **禁止 `GOTOOLCHAIN=auto`**：否则本机 Go 版本低于 `go.mod` 时会自动下载整条工具链（联网且体积大）。本仓库 `go.mod` 是 `go 1.27rc1`，必须显式本地化。
- `go list -deps` 可能触发 `go mod download`；离线模式必须设置 `GOPROXY=off` 并在 UI 提示"缺少依赖，已降级"。
- 精确模式：`go/packages` + `go/types` 取导出符号、签名、方法集；`go/doc` 取注释；import 边来自 `go list`。`go list` 超时 60s；类型检查报错不阻断，降级为语法符号并标 `partial`。
- 降级模式（`go/ast`，纯标准库）：按目录分组、解析声明与注释、记录语法 import；**不做跨包解析**，能力标 `overview`，卡片里明确"未做 import 解析"。
- 降级不阻塞构建，也不影响 LSP 语言分析。
- 已在根 `go.mod` 的 `modernc.org/sqlite`（P0 的存储 / FTS5 直接用）无需新增；`golang.org/x/tools` 是精确模式依赖，**P1 才新增**；「P0 记录 `pigo.exe` 体积增量」是独立事项（见 2.3 约束 4、11 节），与是否引入 `x/tools` 无关。
- **版本比较规则**：只比较 `major.minor`，或用 `golang.org/x/mod/semver` 解析；本仓库 `go 1.27rc1` 这类预发布串**不能直接字符串比较**（`"1.27rc1"` 与 `"1.27"` 的字典序不可靠）。比较失败或无法解析时按"不满足"处理并降级为 `overview`。

### 3.2 LSP 客户端

> 交付节奏：**整节（含附录 A 检查清单）全部属 P1**。P0-b 明确跳过 LSP，不实现本节 transport / 客户端 / 预算，也不要求本机安装任何语言服务器。

实现要点（完整清单见附录 A）：

1. **传输**：stdio + `Content-Length` 帧；UTF-8 字节长度；读循环同时处理响应、通知和服务器发起的请求。
2. **服务器发起请求必须回复**（不能只处理固定几种）：`workspace/configuration`、`client/registerCapability`、`client/unregisterCapability`、`window/workDoneProgress/create`、`window/showMessageRequest`、`window/showDocument`、`workspace/workspaceFolders`、`workspace/applyEdit`、`workspace/semanticTokens/refresh`、`workspace/diagnostic/refresh`、`workspace/codeLens/refresh`、`workspace/inlayHint/refresh`、`workspace/inlineValue/refresh`；未知方法统一返回 `MethodNotFound`，不能静默挂起。通知类 `window/logMessage`、`telemetry/event`、`$/progress` 走日志或进度处理。
3. **位置编码**：客户端声明 `positionEncodings: ["utf-8","utf-16"]`；**实际编码以 `initializeResult.capabilities.positionEncoding` 为准，缺省 utf-16**；内部统一 `(line, byteCol)`。
4. **生命周期**：`initialize` → `initialized` → 等待索引 → 分析 → `shutdown` → `exit`；Windows 杀进程树，Unix 杀进程组。
5. **文档同步**：批处理 `didOpen` → 请求 → `didClose`；常驻模式用 `workspace/didChangeWatchedFiles`；并发打开上限 + LRU。
6. **事实抽取**：`documentSymbol` → `definition` → `references` → `callHierarchy` → `typeHierarchy`，按服务器能力递减；只为导出符号/类型/入口函数发请求。
7. **预算**（必须量化）：每语言 1 个会话；单请求 15s；单语言 wall-clock 10min；单次 build 请求总数上限 2000；超限转 `partial` 并记录。
8. **失败隔离**：单请求失败只丢该条事实；服务器崩溃最多重启 2 次；任何语言失败不阻塞整次构建。

### 3.3 服务器注册与发现

> 交付节奏：**本节属 P1**（依赖 3.2 的 LSP 客户端）；P0 不注册、不发现任何语言服务器。

```yaml
# <data-dir>/lsp.yaml（用户级；可被 --lsp-config 覆盖）
languages:
  typescript:
    server: typescript-language-server
    command: ["typescript-language-server", "--stdio"]
  vue:
    server: vue-language-server
    command: ["vue-language-server", "--stdio"]
  java:
    server: jdtls
    command: ["jdtls", "-data", "{data_dir}/lsp/jdtls"]
    init_timeout: 120s
  python:
    server: pyright-langserver
    command: ["pyright-langserver", "--stdio"]
  cpp:
    server: clangd
    command: ["clangd", "--background-index"]
```

发现顺序：用户配置 → `PATH` → 常见安装路径。v1 不自动下载服务器，只给安装指引与"重新检测"。

### 3.4 单元划分（确定性，不调 LLM）

| 语言 | 单元 | 依据 |
|---|---|---|
| Go 精确 | package | `go list` 的 ImportPath |
| Go 降级 | 目录 | 文件所在目录 |
| Java | Maven/Gradle module | `pom.xml` `<modules>`、`settings.gradle` |
| TypeScript | tsconfig project | `tsconfig.json` 的 include/references |
| Vue | app / 页面组 | 顶层目录 + 路由文件 |
| Python | package | `__init__.py` 或顶层目录 |
| 其他/混合 | 目录组 | 一级目录，标 `doc-group` |
| 生成代码/低代码 JSON | 页面/表单组 | 文件标记 + 目录，标 `generated`，不进符号图 |

规则变化写入 `engine_ver`；变化时触发全量重建。

### 3.5 LLM 接入：复用 `internal/provider`

> 交付节奏：P0 不启用本节能力（只跑 `--no-llm` 结构卡）；`providercfg`、结构化输出、`CollectStream` 全部在 P1 实现并验收。

**原则**：不复制 `anthropic.go` / `responses.go`；不改 `StreamConfig` 接口；结构化输出通过 `Extra` 传递。

**provider 可选**：`build` 未提供 provider 或带 `--no-llm` 时，只生成结构卡（Go 符号 / LSP 符号 + 注释），不调用模型；状态标 `degraded`，搜索与影响面仍可用。这样未配置模型、离线或隐私敏感场景也能先建立索引。

| 协议 | 现有驱动 | 结构化输出 |
|---|---|---|
| OpenAI Chat Completions | `openAICompatDriver` | body 增加 `response_format: {type:"json_schema", ...}` |
| OpenAI Responses | `responsesDriver` | SDK 的 `Text.Format`（openai-go v1.12 已支持） |
| Anthropic Messages | `anthropicCompatDriver` | 无原生字段：注入 `emit_json` 工具 + `tool_choice:{type:"tool",name:"emit_json"}`，取 `tool_use.input` |

**改动清单**：

1. `internal/provider` 定义公开类型与常量（不改接口）：

```go
const ResponseFormatExtraKey = "response_format"

type ResponseFormat struct {
    Name        string
    Description string
    Schema      json.RawMessage
    Strict      bool
    ToolName    string // Anthropic 用，默认 emit_json
}
```

2. `encodeOpenAIRequest`：从 `req.Config.Extra` 读取并写入 `response_format`。
3. `encodeAnthropicRequest`：已有 `tools`；**仅当 `Extra` 含 `ResponseFormat` 时**注入 `emit_json` 工具与 `tool_choice`，普通 agent 调用不受影响。结构化输出调用必须 `ThinkingLevel=off`（thinking 与强制 tool_choice 存在兼容限制）。
4. `buildResponsesParams`：设置 `Text.Format`；不再需要升级依赖。
5. `internal/provider/collect.go`（新增）：`CollectStream` 汇总文本 / tool calls / usage / stop reason。
6. `internal/providercfg`（新增）：中性配置与构造：

```go
type Config struct {
    ID                string            // provider 实例 id，Anthropic/Responses 构造需要
    Name              string
    APIStyle          string            // openai | anthropic | responses | auto
    ModelAPI          string            // 模型级覆盖
    BaseURL           string
    ModelID           string
    APIKey            string
    AuthKind          string            // api_key | oauth | ...
    SupportsReasoning bool
    SupportsImages    bool
    Headers           map[string]string
    Model             ModelMeta
}

type ModelMeta struct {
    Name          string
    API           string
    BaseURL       string
    ContextWindow int
    MaxTokens     int
    Reasoning     bool
    ToolCall      *bool
    Input         []string // text | image | audio
    Headers       map[string]string
}

func Build(cfg Config) (provider.Provider, provider.Model, error)
func ResolveAPIStyle(style, modelAPI string) string
```

- `Build` 必须完整填充 `provider.Model` 的 `DisplayName / ContextWindow / MaxOutputTokens / SupportsThinking / SupportsTools / SupportsImages`，并把这些字段用于 provider 构造（`cfg.ID` 作为 provider 名传给 Anthropic/Responses 构造器）。
- “避免两份”的目标靠 **契约测试**保证：对一组代表性 `ProviderConfig`，`providercfg.Build` 返回的 `provider.Model` 必须与 sidecar 现有 `buildProvider` 的输出逐字段相等；sidecar 只做机械映射，不再做分支。该测试落在 `desktop/sidecar/internal/runtime/provider_test.go`，用 `cd desktop/sidecar && go test ./...` 执行（见 2.3 约束 5）。
- sidecar 的 `buildProvider` 改为"`protocol.ProviderConfig` → `providercfg.Config` → `providercfg.Build`"；`ResolveAPIStyle` 逻辑上移。
- repowiki 构建进程同样调用 `providercfg.Build`。
- **不设置 `temperature`**：v1 的确定性由 prompt 版本、输入 hash 和 JSON Schema 校验保证；Responses reasoning 模型与部分 Anthropic 网关不接受固定温度，强行下发会 400。后续如需控制，走 `Extra` 并逐驱动判断。

7. `internal/repowiki/llm/complete.go`：`CompleteJSON(ctx, prompt, schema)`：

```
Extra[response_format] = ResponseFormat{...}
→ CollectStream
→ 提取文本或 tool_use.input
→ JSON Schema 校验
→ 400/不支持 → 标记 provider+model 为 prompt 模式
→ prompt 模式 + 校验 + 重试 ≤2
→ 仍失败 → 结构卡
```

**能力探测与缓存**：键为 `providerID/modelID/baseURL`，记录 `native` 或 `prompt`；同一构建内复用，跨构建落配置文件。

**凭据**：

- `build` / `update` / `resume` 三个可能调用 LLM 的命令**统一**从 stdin 读同一份构建输入 JSON（含 `provider.apiKey`）；桌面与 CLI 走同一形态。
- 不写 argv、不落盘、不写日志；构建进程退出即销毁凭据，`update`/`resume` 不复用上次构建缓存里的 key。
- OAuth：桌面在构建启动前刷新，repowiki 只接收 access token，不实现刷新。
- MCP serve：零凭据。
- CLI 独立运行：仍把整份构建输入 JSON 从 stdin 喂入；`--provider-config <file>` 是"不落盘"的**显式例外**，且与 stdin 输入互斥（同时给出退出码 `2`）。构建进程日志不得打印配置内容。

**缓存键**：`sha256(engine_ver|schema_ver|prompt_ver|stage|model|base_url|api_style|structured_mode|input_hashes)`；切换 provider、schema 或 native→prompt 后不得误命中。缓存文件放 `<root>/cache/`。

---

## 4. 存储与多根工作区

### 4.1 app data 布局（按 root hash）

```
<data-dir>/
├── lsp.yaml
├── roots/
│   └── <hash12>/
│       ├── root.json            # 原始绝对路径、创建时间、schema_ver
│       ├── state.db             # SQLite（WAL）
│       ├── state.db.lock        # OS 文件锁（flock / LockFileEx）
│       ├── cards/<unit>.json    # 导出给人工阅读/调试
│       ├── guide/*.md
│       ├── digest.md            # ≤4KB
│       ├── overlays/<unit>.md   # 人工补充，永不覆盖；front-matter 带 source_hash
│       ├── cache/              # LLM 响应缓存（键含 engine/schema/prompt/model）
│       ├── logs/
│       └── lsp/
├── groups/<grouphash>.json      # {roots:[...], mcpId, projectPath}；记录组映射
└── export/                      # 可选导出目标
```

- `<data-dir>` 解析顺序：`--data-dir` > `PIGO_REPOWIKI_HOME` > 桌面传入的 `<DataDir>/repowiki` > OS 标准 app data。
- `hash12 = sha256(canonical(root))[:12]`；`canonical` = `filepath.Abs` → `EvalSymlinks`（存在时）→ `Clean`，Windows 再做大小写归一。MCP 的 `projectPath` 也必须用同一 canonical 结果，避免同一目录产生两个 hash/两条记录。
- **不写工作区**：只读仓库、无写权限目录、多根项目都能工作；`git status` 保持干净。
- 删除知识库 = 删除对应 `<hash12>` 目录；UI 提供确认。

### 4.2 多根工作区

- 每个 root 独立 `state.db`、锁、digest。
- **优先每个项目组注册 1 个 MCP serve 进程**，用重复的 `--root` 传多个 root：`serve --mcp --root A --root B --data-dir ...`。id 为 `repowiki-<grouphash>`，`grouphash = sha256(sorted(abs roots))[:12]`。
- **前提是用户显式指定了一个"项目组根"**（例如 workspace 目录），且该根只包含本组 roots：`McpServerRecord.projectPath` 只能是一个路径，host-core 的 `project_path_matches` 只匹配该路径及其子目录。`projectPath` 必须设为这个专用根；**不能用任意公共祖先**，否则会把工具泄漏到同父目录下的其他项目。
- 若没有专用组根、roots 跨盘符、或组根下还有无关项目：退化为**每个 root 一条记录**（id `repowiki-<roothash>`，各自一个 serve 进程），最多 4 个；超过则只注册主 root，并在 UI 提示拆组。不要用 `level="global"` 兜底——这会让知识库泄漏到所有项目。
- 工具数固定 5 个；`repo_status` 返回组内所有 root；`search_knowledge`/`get_unit_card`/`get_change_impact` 接受可选 `root`（缺省查全部）；unit key 冲突时以 `root_hash/unit_id` 消歧。
- 项目组最多 8 个 root、全组最多 5000 个单元；超限只把主 root 设为精确模式，其余标 `overview` 或要求拆组。避免 N 个常驻进程与 5×N 个工具撑爆 sidecar。
- 根集合或 `--data-dir` 变化时，桌面必须**刷新 MCP 记录**（先删旧 id 再 upsert），否则会读旧库。
- 多根构建按 root 顺序逐个取锁；某个 root 被占用时跳过并发出 `warning: build_in_progress`，不影响其他 root；每个 root 独立维护 active build。
- 组内某个 root 未建/不可读时，MCP 工具降级为其余 root 并在 `repo_status` 标记，结果带 `partial: true`；只有**整组都未建**才返回 `not_built`。
- session 的 `workspaceBrief` 聚合当前会话可见 roots：每个 root 取 top 单元，总字节 ≤4096；超出按 root 轮转裁剪。
- 不做跨 root 的符号合并；跨 root 关系留给 P2。

### 4.3 可选导出

`pigo repowiki export --root <path> --out <dir>`：把 cards/guide/digest/overlays 复制到指定目录，供提交或分享。默认不执行，不参与构建。

---

## 5. 生成流水线

> P0 只跑阶段 1–4 + 7（`--no-llm` 结构卡也要建 FTS）；阶段 5（语义卡）与 6（指南）在 P1。

| 阶段 | 动作 | 断点粒度 | LLM |
|---|---|---|---|
| 1 扫描 | 文件 hash、语言识别、排除 | 文件 | 否 |
| 2 单元 | 单元划分、依赖初始边 | 单元 | 否 |
| 3 结构 | Go/LSP 符号与证据 | 单元 | 否 |
| 4 结构卡 | 注释 + 符号表 + 依赖 | 单元 | 否 |
| 5 语义卡 | 核心单元优先生成，其余懒生成 | 每卡 | 是 |
| 6 指南 | 由核心卡蒸馏 3 页 | 每页 | 是 |
| 7 索引 | CJK 切分 + FTS5 重建 | 成功后一次 | 否 |

- 阶段 1–4 完成后，状态、搜索、影响面已可用；阶段 5 后台继续。
- 卡片类型：`overview` / `architecture` / `stack` / `conventions`。
- 核心单元选择：入口包 + import PageRank 前 N + 最近变更单元。

### 5.1 Card Schema（关键约束）

```json
{
  "required": ["id","type","title","summary","evidence","engine","confidence"],
  "properties": {
    "id": {"type": "string"},
    "type": {"enum": ["overview","architecture","stack","conventions"]},
    "title": {"type": "string"},
    "summary": {"type": "string", "maxLength": 300},
    "responsibilities": {"type": "array", "items": {"type": "string"}},
    "entrypoints": {"type": "array", "items": {"type": "string"}},
    "dependencies": {"type": "array", "items": {"type": "string"}},
    "constraints": {"type": "array", "items": {"type": "string"}},
    "engine": {"type": "string"},
    "confidence": {"enum": ["exact","partial","overview"]},
    "sources": {"type": "array", "items": {"type": "string"}},
    "evidence": {
      "type": "array", "minItems": 1,
      "items": {
        "required": ["path","start_line","end_line"],
        "properties": {
          "path": {"type": "string"},
          "symbol_key": {"type": "string"},
          "start_line": {"type": "integer"},
          "end_line": {"type": "integer"},
          "quote": {"type": "string", "maxLength": 200}
        }
      }
    }
  }
}
```

- `confidence` 聚合：卡片 = 所有事实来源中的最低级别（exact > partial > overview）；`sources` 记录来源（`go` / `lsp:jdtls` / `overlay`）。
- `unsupported` 不落卡。
- 提示词只给结构化事实（符号、签名、行号窗口、依赖），不塞整文件。
- **`ResponseFormat.Strict` 默认 false**：OpenAI strict 模式要求 `additionalProperties:false` 且所有字段都必须 `required`，本 Schema 含可选字段。需要 strict 时，单独生成"全字段必填 + 可空默认值"的严格变体，不要直接把上面的 Schema 标成 strict。

### 5.2 evidence 校验规则（不通过即重试）

1. `path` 为相对路径、无 `..`、realpath 仍在 root 内；
2. 文件存在、可读；
3. `1 ≤ start_line ≤ end_line ≤ 文件行数`；
4. `quote` 若存在：按"去首尾空白 + 折叠连续空白"归一后，必须是 `[start_line, end_line]` 切片中的子串；
5. `symbol_key` 若存在：必须能在 `symbols` 中解析到同文件、且范围与 evidence 相交的符号；
6. 至少 1 条 evidence 通过；否则重试 2 次，仍失败则生成结构卡。

### 5.3 成本控制

- 并发 3；单次请求 120s 超时；429 指数退避；`token_budget_per_build` 超限暂停（可恢复）。
- 构建前展示：root、语言、文件数、模型、预计 token、将发送的 endpoint；用户确认。
- 核心单元优先 + 懒生成；缓存命中不计费。
- `llm_calls` 记录 `stage/model/endpoint/api_style/structured_mode/tokens/latency/cache_hit`。

---

## 6. 数据模型（build generation + 原子切换）

核心思路：**每次构建写一组带 `build_id` 的行，成功后原子切换 `meta.active_build_id`**；失败/取消不污染当前知识库。

```sql
PRAGMA journal_mode = WAL;
PRAGMA foreign_keys = ON;

CREATE TABLE meta (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
); -- active_build_id（十进制字符串，读取时 ParseInt）, schema_ver, engine_ver, prompt_ver

CREATE TABLE builds (
  id INTEGER PRIMARY KEY,
  tree_hash TEXT NOT NULL,
  status TEXT NOT NULL,          -- running|ok|failed|cancelled
  engine_ver TEXT NOT NULL,
  prompt_ver TEXT NOT NULL,
  schema_ver INTEGER NOT NULL,
  stats_json TEXT,
  started_at TEXT NOT NULL,
  finished_at TEXT
);

CREATE TABLE files (
  build_id INTEGER NOT NULL REFERENCES builds(id) ON DELETE CASCADE,
  path TEXT NOT NULL,
  blob_hash TEXT NOT NULL,
  lang TEXT NOT NULL,
  kind TEXT NOT NULL,            -- source|config|doc|generated|test
  excluded INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (build_id, path)
);

CREATE TABLE units (
  build_id INTEGER NOT NULL REFERENCES builds(id) ON DELETE CASCADE,
  id TEXT NOT NULL,
  kind TEXT NOT NULL,
  display_name TEXT,
  lang TEXT NOT NULL,
  engine TEXT NOT NULL,
  confidence TEXT NOT NULL,
  root_dir TEXT NOT NULL,
  input_hash TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (build_id, id)
);

CREATE TABLE symbols (
  build_id INTEGER NOT NULL REFERENCES builds(id) ON DELETE CASCADE,
  id INTEGER NOT NULL,
  unit_id TEXT NOT NULL,
  file_path TEXT NOT NULL,
  symbol_key TEXT NOT NULL,
  name TEXT NOT NULL,
  kind TEXT NOT NULL,
  start_line INTEGER NOT NULL,
  end_line INTEGER NOT NULL,
  exported INTEGER NOT NULL DEFAULT 0,
  doc TEXT,
  PRIMARY KEY (build_id, id)
);
CREATE INDEX idx_symbols_key ON symbols(build_id, symbol_key);
CREATE INDEX idx_symbols_file ON symbols(build_id, file_path);

CREATE TABLE edges (
  build_id INTEGER NOT NULL REFERENCES builds(id) ON DELETE CASCADE,
  src_symbol INTEGER NOT NULL,
  dst_symbol INTEGER NOT NULL,
  type TEXT NOT NULL,            -- imports|calls|references|extends|implements|assoc
  origin TEXT NOT NULL,
  confidence REAL NOT NULL DEFAULT 1.0,
  evidence_json TEXT,
  UNIQUE (build_id, src_symbol, dst_symbol, type)
);

CREATE TABLE cards (
  build_id INTEGER NOT NULL REFERENCES builds(id) ON DELETE CASCADE,
  id TEXT NOT NULL,
  unit_id TEXT,
  type TEXT NOT NULL,
  title TEXT NOT NULL,
  body_json TEXT NOT NULL,
  search_text TEXT NOT NULL,     -- 已做 CJK 切分
  input_hash TEXT NOT NULL,
  prompt_ver TEXT NOT NULL,
  engine TEXT NOT NULL,
  confidence TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (build_id, id)
);

CREATE TABLE card_snippets (
  build_id INTEGER NOT NULL REFERENCES builds(id) ON DELETE CASCADE,
  card_id TEXT NOT NULL,
  file_path TEXT NOT NULL,
  symbol_key TEXT NOT NULL DEFAULT '',
  start_line INTEGER NOT NULL DEFAULT 0,
  end_line INTEGER NOT NULL DEFAULT 0,
  frag_hash TEXT,
  PRIMARY KEY (build_id, card_id, file_path, symbol_key, start_line)
);
CREATE INDEX idx_snippets_file ON card_snippets(build_id, file_path);

CREATE TABLE overlay_meta (
  unit_id TEXT PRIMARY KEY,
  path TEXT NOT NULL,
  source_hash TEXT,
  updated_at TEXT
);

CREATE VIRTUAL TABLE cards_fts USING fts5(
  card_id UNINDEXED,
  search_text,
  tokenize='unicode61'
);

CREATE TABLE jobs (
  id TEXT PRIMARY KEY,
  type TEXT NOT NULL,            -- build|update|reindex
  build_id INTEGER,
  status TEXT NOT NULL,          -- pending|running|paused|ok|failed|cancelled
  cursor TEXT,
  total INTEGER,
  done INTEGER,
  token_used INTEGER DEFAULT 0,
  token_budget INTEGER,
  error TEXT,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE llm_calls (
  id INTEGER PRIMARY KEY,
  job_id TEXT,
  stage TEXT NOT NULL,
  model TEXT NOT NULL,
  endpoint TEXT NOT NULL,
  api_style TEXT NOT NULL,
  structured_mode TEXT NOT NULL, -- native|prompt
  in_tokens INTEGER,
  out_tokens INTEGER,
  latency_ms INTEGER,
  cache_hit INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);
```

规则：

- 所有读取只认 `active_build_id`；成功后旧 build 保留 1 个用于诊断/回滚（rollback 命令 P1），其余 GC。
- 失败/取消：删除该 build 的行，`active_build_id` 不变。
- **FTS 不做增量行维护**：在同一个事务里完成"重建 FTS + 切换 active"：

  ```sql
  BEGIN;
  DELETE FROM cards_fts;
  INSERT INTO cards_fts SELECT id, search_text FROM cards WHERE build_id = :new;
  UPDATE meta SET value = :new WHERE key = 'active_build_id';
  COMMIT;
  ```

  这样搜索索引与 active build 原子一致，避免幽灵行或新旧混读。必须写显式列名：`INSERT INTO cards_fts(card_id, search_text) SELECT id, search_text ...`。
- `PRAGMA journal_mode=WAL` 只由构建进程（写者）设置；只读 MCP 连接不重复设置。
- MCP 每次查询重新读取 `meta.active_build_id` 并 `ParseInt`，不缓存；若遇 `SQLITE_BUSY`，重试 3 次（100ms 间隔），仍失败返回可读错误。
- overlay 内容在 `<root>/overlays/<unit>.md`，front-matter 必须包含：

  ```yaml
  ---
  unit: example.com/x/pkg
  source_hash: <写入时的 unit input_hash>
  updated_at: 2026-11-28T10:00:00Z
  ---
  ```

  构建时扫描 overlay，写入 `overlay_meta`，删除已不存在 overlay 文件及无对应 unit 的记录；当前 unit `input_hash` 与 `source_hash` 不同则标记 `needs_review`（UI 显示，不阻塞）。overlay 不参与 FTS（P1 再考虑）。
- job `paused` 必须支持 `pigo repowiki resume --root <path> --job <id> [--reset-budget]`（保留 cursor/token_used；`--reset-budget` 清零预算）。`failed` 的 job 不允许 resume，必须新建 build；`cancelled` 同 `failed`。

### 6.1 symbol_key 规则（必须实现）

| 语言 | 规则 | 示例 |
|---|---|---|
| Go | `<importPath>#<Receiver>.<Name>` 或 `#<Type>.<Field>` | `github.com/x/y#Server.Start` |
| TypeScript/JS | `<root 相对路径>#<QualifiedName>` | `src/api.ts#Client.request` |
| Java | `<fqcn>#<method>(<paramTypes>)`；取不到参数类型时用 `<fqcn>#<name>@<ordinal>` | `com.x.OrderService#create(Order)` |
| Python | `<module>.<qualname>` | `app.service.Order.create` |
| 兜底 | `<path>#<kind>:<name>@<occurrence>` | `a.go#func:Foo@0` |

约束：同一 build 内唯一；不包含行号；重命名时按"文件内容 hash + 旧 key"迁移。

---

## 7. 增量更新

```
1. 计算工作树每文件 hash（git hash-object，非 Git 用 sha256）
2. 对比 active build 的 files
3. 变化文件 → 所属 unit
4. 新建 build 行：未变化文件行与 unit/symbol/**edges**/card/**card_snippets** 从 active build
   复制（INSERT ... SELECT），变化 unit 重新分析；保证新 build 的 files、图与反查索引完整
5. 受影响卡片 = unit 卡 + card_snippets 反查命中的卡
6. input_hash 未变的卡片复制，变化的重新生成
7. 成功后：在同一事务内重建 FTS、切换 active_build_id → 导出 cards/guide/digest
```

- **rename**：内容 hash 命中 → 迁移卡片，重写 evidence 路径与 quote，不重算正文。
- **delete**：不复制该 unit 与其 snippets，指南页标 stale。
- **LSP 冷启动**：批处理每语言一次会话；`serve` 常驻时复用 + `didChangeWatchedFiles`。
- **全量重建**：`engine_ver`/`prompt_ver`/`schema_ver` 变化、单元集合变化 >20%、变更文件 >30%、用户显式触发。
- **强杀恢复**：构建进程被强杀后，OS 锁由内核释放；下一次 `build` 在取锁后先把遗留 `running` build 标为 `cancelled`，清理 staging 行与临时文件，再开始新 build。不得依赖 SIGTERM 清理逻辑。
- **单写者**：同一 root 同时只允许一个构建；第二个进程取锁失败立即返回 `build_in_progress`，不开新 build。

---

## 8. 检索与 Agent 接入

### 8.1 FTS5 + 中文切分（必须按此实现）

实测结论：`unicode61` 把连续 CJK 当一个 token，中文子串查询召回为 0；`trigram` 对 2 字词仍失效。因此：

- **预处理**：先把标点与连续空白折叠成单个空格，再做切分；否则 `"会 话 摘 要"` 会被句中标点截断。
- **入库前切分**：`search_text = segment(title + summary + symbols + content)`；
  - CJK 连续段逐字插入空格：`中文注释` → `中 文 注 释`；
  - ASCII 标识符：**保留原 token，同时按 camelCase/snake_case/kebab-case 拆出子词**。例如 `workspaceBrief` 索引为 `workspaceBrief workspace Brief`（大小写由 `unicode61` 折叠），`get_change_impact` 索引为 `get_change_impact get change impact`。只保留整词会导致搜 `workspace`/`brief` 召回不到。
  - 单字符 ASCII 子词（如 `a`）丢弃，避免噪声。
- **查询同构切分**：
  - CJK 连续段变成短语查询：`"会 话 摘 要"`；
  - ASCII token 原样（整词与子词在同一索引里，子词查询可直接命中）；
  - 多段用 AND 组合。
- 符号检索走 `symbols` 精确表，不依赖 FTS；FTS 负责摘要/正文中的标识符子串召回。
- 每次构建成功后重建 FTS（见 6 节）。
- 夹具必须包含：`workspaceBrief` 搜 `workspace`/`brief`、`get_change_impact` 搜 `impact`、带标点的中文句子搜连续 4 字。
- 可选：P2 增加 `trigram` 列服务更短的子串；v1 不做。

检索顺序：符号精确 → FTS BM25 → 一跳 import/call 扩展 → 8K token 预算裁剪。

### 8.2 MCP 工具

| 工具 | 入参 | 用途 |
|---|---|---|
| `repo_status` | — | 是否构建、覆盖率、stale 数、能力等级、root |
| `search_knowledge` | `query`, `top_k?`, `types?` | 卡片检索 |
| `get_unit_card` | `unit_key` | 精确取卡 |
| `get_change_impact` | `changed_files[]`（相对 root 或绝对路径，统一归一）, `root?` | 受影响单元/卡片 |
| `get_guide` | `slug`, `root?` | 人读指南 |

MCP serve 只读、零凭据；未构建时返回明确的 `not_built`，不自动触发构建；`schema_ver` 不匹配时返回 `schema_mismatch`，不读取旧表。`get_unit_card` 返回时追加对应 overlay 正文（若有），并带 `needs_review` 标记。

**边界语义**：整组未构建 → 所有工具返回 `not_built`；组内部分 root 未建（多根）→ 工具在可用 root 上正常返回，结果带 `partial: true` 与 `unavailable_roots[]`，不整体失败。

### 8.3 MCP 配置：桌面与 CLI 两条链路

**桌面（唯一正确路径）**：

- 调用 host-core RPC `mcp.upsert`（参数 `{"server": <McpServerInput>}`；`McpServerRecord` 只是读出形状；见 `desktop/crates/host-core/src/rpc/mod.rs:3848`），不是 `mcp.toml`。
- 刷新时先 `mcp.remove` 再 `mcp.upsert`，**两个调用都必须显式带 `level: "project"` 与 `projectPath`**。`CapabilityLevel::parse` 缺省是 `global`：`remove` 漏传 `level` 会去删 global 层，project 记录仍在，出现同 id 双份。
- `command` 必须是 `resolve_pigo_binary()` 的返回值（见 2.3.1），不要拼 `PATH` 或相对路径。
- 桌面启动 repowiki MCP 子进程时：只对 repowiki 记录加 `CREATE_NO_WINDOW`，并把 stderr 落 `<data-dir>/roots/<hash>/logs/mcp-stderr.log`；`mcp.rs` 的通用行为（`.stderr(Stdio::null())`）对其他 MCP server 保持不变，回归范围仅限 repowiki 记录。
- **真实字段形状**（`#[serde(rename_all="camelCase")]`）：

```json
{
  "id": "repowiki-<grouphash>",
  "label": "Repo Wiki: <project name>",
  "level": "project",
  "projectPath": "<abs root 或项目组根>",
  "transport": "stdio",
  "command": "<解析后的 pigo 绝对路径>",
  "args": ["repowiki", "serve", "--mcp", "--root", "<abs1>", "--root", "<abs2>", "--data-dir", "<abs>"],
  "enabled": true
}
```

- **不要传 `scope`**：`McpServerInput.scope` 仅为协议兼容保留，写入不生效；host-core 由顶层 `level` + `projectPath` 推导 `ActivationScope`。
- `projectPath` 必须是**用户显式指定的项目组根**（只包含本组 roots，`project_path_matches` 支持子目录）；没有专用组根、跨盘符或组根下混有其他项目时，改为每 root 一条记录，不要用 `global` 兜底。
- `level="project"` 时 `projectPath` 必填，否则 `CAPABILITY_INVALID`；`scope.mode` 的真实值是 `global | projects`，不是 `project`，且只有 `projects: []`，没有 `projectPath`。
- `createdAt/updatedAt` 由 host-core 生成，不传。
- `id` 必须满足 `^[A-Za-z][A-Za-z0-9_-]{0,63}$`（`valid_id`），`repowiki-<grouphash>` 与 `repowiki-<roothash>` 均合法。
- 合并沿用现有 `merge_active_records`，不覆盖用户手写记录；根集合或 `--data-dir` 变化时先删旧 id 再 upsert。

**CLI**：

```toml
# ~/.pigo/mcp.toml 或 <cwd>/.pigo/mcp.toml
[[server]]
id = "repowiki-<grouphash>"
transport = "stdio"
command = "C:\\path\\to\\pigo.exe"
args = ["repowiki", "serve", "--mcp", "--root", "D:\\work\\project", "--data-dir", "C:\\Users\\me\\AppData\\Local\\pigo\\repowiki"]
enabled = true
```

- **必须写绝对路径**：仓库没有 `${workspace}` 插值。
- **不要把 API key 放进 `env`**：MCP 子进程只继承 allowlist + 声明项，且 serve 不需要凭据。
- 多根在 `args` 中重复 `--root`，只注册一条记录。

### 8.4 `workspaceBrief`（session 级）

**协议**：`desktop/sidecar/internal/protocol.PromptParams` 增加两个字段：

```go
WorkspaceBrief      string `json:"workspaceBrief,omitempty"`
WorkspaceBriefReset bool   `json:"workspaceBriefReset,omitempty"`
```

桌面 Rust 侧的 prompt payload 是 `serde_json::Value` **动态构造**（没有结构体）：在 `src-tauri/src/launch.rs:544` 的 `sidecar_params = json!({...})` 里加 `workspaceBrief` / `workspaceBriefReset` 两个 camelCase key，并在 `src-tauri/src/router.rs:1710` 每轮装配 prompt 时（`prompt["turnId"]` 附近）重新写入当前 brief，保证多轮都能带上。

**传输**：桌面在**每次 `agent.prompt` 都携带当前 brief**（桌面侧缓存，避免 sidecar 只收到一次），而不是只发首轮。原因：`BuildSystemPrompt` 是纯函数，在 `session.go:176/295/553` 与 `mode.go:298` 共 4 处重建；只发首轮会让后续重建丢失。

**sidecar 行为**：

1. 每个 session 保存一份 brief（`sessionID → brief`），字段受 `session.mu` 保护；
2. 收到 `WorkspaceBriefReset=true` 先清空；随后若非空则覆盖写入（允许项目切换/根集合变化）；
3. 在每次调用 `BuildSystemPrompt` 前，用 helper 把 session brief 合并进参数（不要改纯函数签名）：

```go
func (s *Session) withBrief(p protocol.PromptParams) protocol.PromptParams {
    if s.workspaceBrief != "" {
        p.WorkspaceBrief = s.workspaceBrief
    }
    return p
}
```

  4 处调用点、`btwSystemPrompt`、以及任何未来新增的 prompt 重建点都必须走这个 helper；
4. 渲染顺序：`ProjectInstructions → PluginSkills → Repo Context → ProjectMemory`；
5. `btwSystemPrompt` 也要注入（旁路问答同样需要仓库上下文），位置在 `ProjectInstructions` 之后；
6. 上限 4096 字节，按 section 边界截断，追加 `<!-- truncated -->`；不每轮重新生成；
7. 新 session 自然为空；恢复旧 session 且项目变化时，桌面必须发 `WorkspaceBriefReset=true` + 新 brief，避免带旧项目内容；
8. 清空会话/切换项目由桌面发 reset；sidecar 不自行猜测；session 关闭/删除时从 map 移除。

**生成**：`pigo repowiki brief --root <r1> [--root <r2>] --max-bytes 4096`，纯确定性，不调 LLM；输出**正文，不带标题**（`# Repo Context` 由 sidecar 加）；内容为每个 root 的 top 单元职责、入口、3–5 条约定、构建状态与 stale 提示。桌面缓存结果，根集合或构建版本变化时重新生成。

**成本**：brief 每轮都在系统提示中，计入每轮 token；通过 cap 与 prompt cache 控制。P0 不做"仅首轮注入"（会导致后续轮丢失）。

**验收**：4 个 `BuildSystemPrompt` 调用点 + btw 都能看到 brief；reset 后消失；跨轮不重复累加；≤4096 字节；resume 换项目不带旧内容。

### 8.5 内置 skill 发布规则

- `repo-wiki` 加入 `internal/builtinskills` 的 collection 时，**必须 bump collection Version**；否则老用户的 `builtin-skills.json` 记录已安装，永远不会复制新 skill。
- bootstrap 对已存在的同名目录保持不动（不覆盖用户改过的副本）；升级说明需提示：删除旧目录后重启，或由 UI 提供"刷新内置技能"。
- skill 正文只写"何时调用 repowiki 的 MCP 工具"，不复制卡片内容，避免与知识库重复。

---

## 9. 桌面 UI

Work Panel 新增 "Repo Wiki"：

- **顶部**：root 选择（多根）、状态（未建/索引中/生成中/就绪/过期）、构建/更新/取消、成本摘要。
- **Guide**：Overview / Architecture / Conventions。
- **Units**：单元列表 + 状态（结构卡/语义卡/overlay/partial）+ 置信度。
- **卡片视图**：摘要、职责、依赖、约束、evidence；点击 evidence 打开对应文件并定位到行。
- **证据跳转通道（新增，P0-d）**：当前前端 `FilesTab`/`FileViewer` 没有按行跳转 API（全仓库无 `openFileAtLine`/`gotoLine`/`revealLine`）。需新增前端↔Rust 通道：Rust 暴露 `files.openAtLine { path, startLine, endLine }`（打开文件并设置选区块），前端 `FileViewer` 接受 `revealRange` prop 并滚动定位；UI 点击 evidence 时先切到 Files 页再调用该命令。
- **搜索**：高亮片段；"在对话中提问"（把卡片 id + 问题发给当前会话）。
- **语言分析器**：逐语言显示 已就绪/未检测到/版本不满足/索引中；提供路径覆盖与"重新检测"。
- **Go 工具链**：显示检测结果；缺失时提示"已降级为语法概览"。
- **首次构建向导**：root、模型、排除项、预计 token、隐私确认；记住选择。
- **新鲜度**：打开工作区时做轻量指纹检查，显示"可能过期"，不引入 fsnotify。
- **知识库位置**：显示 app data 路径；提供"打开目录/删除/导出"。

UI 读取一律走 `pigo repowiki status|search|card|list --json`，不在 Rust 侧重复实现 SQLite 读取。为避免短命进程风暴：

- 搜索输入防抖 ≥300ms，取消上一次未完成的子进程；
- 结果按 `(roots, query, active_build_id)` 做内存缓存；
- 面板打开时只拉一次 `status/list`，构建完成事件触发刷新；
- 不做逐字起进程。

设置页：启用开关、模型、排除规则、token 预算、LSP 服务器路径、知识库位置、删除。设置变化（尤其 `data-dir`）后必须刷新已注册的 MCP 记录。

---

## 10. 隐私与安全

| 项 | 措施 |
|---|---|
| 凭据传递 | 构建进程 stdin 一次性 JSON；不进 argv、不落盘、不写日志；`--provider-config <file>` 仅 CLI 例外，文件由用户保管 |
| Windows 临时文件 | 若必须落盘，使用显式 DACL（`icacls`/`SetNamedSecurityInfo`），不依赖 0600 |
| OAuth | 桌面刷新后传 access token；repowiki 不持久化、不刷新 |
| LLM 范围 | openai / anthropic / responses 三种协议；结构化输出不支持时降级 prompt |
| 首次同意 | 展示 root、文件数、模型、endpoint、预计 token；非内网 endpoint 明确警告 |
| 排除 | `.gitignore` + `.env`、`*.key`、`*.pem`、`secrets/`、`vendor/`、`node_modules/`、`dist/` |
| 生成代码 | `// Code generated`、低代码 JSON 标 `generated`，不进符号图 |
| Go 工具链 | `GOTOOLCHAIN=local`；离线 `GOPROXY=off`；提示可能触发模块下载 |
| LSP 服务器 | 本地进程；jdtls/Maven 可能联网拉依赖，提供离线开关 |
| 工作区 | 不写任何文件；`pigo repowiki export` 才显式导出 |
| 审计 | `llm_calls` 记录 endpoint/token/耗时；可导出 |
| 遥测 | 默认无 |

---

## 11. 打包与版本

- **不新增资源**：`pigo.exe` 已在 `tauri.windows.conf.json` 的 resources 和 NSIS `PREUNINSTALL` 中；repowiki 作为子命令随它分发。
- 构建脚本仍只构建 `pigo.exe`；P0 记录加入 repowiki 后的体积增量（目标：可解释、可接受）。
- macOS/Linux 复用现有 `pigo` 二进制打包路径；不新增 `bundle.macOS.files` 条目。
- 双平台验收：安装包内的 `pigo`/`pigo.exe` 执行 `repowiki version --json` 必须成功，且 `pigo repowiki --help` 列出全部子命令。
- 版本：`pigo repowiki version --json` 输出 `pigo_version/schema_ver/engine_ver`；`schema_ver` 存在 `<root>/state.db` 的 `meta` 表，启动构建/查询时自检；不兼容时提示重建，不静默迁移。桌面无需另存"期望版本"。
- 崩溃隔离：构建与 MCP 都是独立进程；repowiki 崩溃不影响 pigo 会话主进程。

---

## 12. 实施阶段与验收

### P0：Go-only、无 LLM 的最小闭环（按批次独立验收）

> 三次评审结论：原 P0 同时要求完整 LSP 客户端 + `go/packages` + 三协议 provider + UI，跨 5 个模块，第一周必然互相阻塞。收窄为一条不依赖语言服务器、不需要 LLM 凭据的闭环；LSP 与 provider 全部推到 P1。

| 批次 | 内容 | 依赖 |
|---|---|---|
| P0-a | `resolve_pigo_binary()`（2.3.1）+ `pigo repowiki` 子命令分发（早于 `applyFileConfig`）+ NDJSON/退出码；app data + root hash + **OS 文件锁** + startup GC + build generation 原子切换 | 无 |
| P0-b | **只做 `go/ast` 降级**（跳过 `go/packages` 与 LSP）+ 结构卡 + FTS5/CJK/ASCII 子词/标点折叠 + `status/list/search/card/brief --json` | P0-a |
| P0-c | MCP serve（只读 5 工具，复用 `RunSubAgentRPC` transport）+ host-core 记录（`level`/`projectPath`，`mcp.remove` 也带 `level`）+ repowiki-only 隐藏窗口/stderr 落盘 + `workspaceBrief` + `repo-wiki` skill（bump collection version） | P0-b |
| P0-d | Work Panel 最小版：状态/列表/搜索/卡片 + `files.openAtLine` 证据跳转 | P0-b、P0-c |

**P0 前置物料**：`testdata/go-mini/` 是 P0 验收第一条与 13 节 Go 夹具的基准仓库，**当前仓库中不存在**（`testdata/` 为空），须在 **P0-a 内新建并纳入版本控制**：最小 Go module，含 2–3 个 package、中文注释 / 标识符、一个导出函数及其调用方，用于验证 evidence 100% 有效、中文召回与影响面。P0-b 的 FTS/CJK 与整组 P0 验收都依赖它，不能等到写验收时再补。

**P0 验收**：

- `testdata/go-mini`：`pigo repowiki build --no-llm` 成功，结构卡 evidence 100% 有效，状态 `degraded`；
- 不提供 provider 或 `--no-llm`：构建成功，只生成结构卡，搜索/影响面可用；
- 无 Go 工具链/版本不满足：构建成功，标 `overview`，不自动下载工具链；`1.27rc1` 这类版本串按 major.minor 比较；
- 中文检索：`search_knowledge("会话摘要")` 命中；2 字词可召回；`workspaceBrief` 搜 `brief` 命中；带标点句子可召回；
- 构建失败/取消后 `active_build_id` 不变，搜索无幽灵卡；
- **强杀构建进程后，锁自动释放，下一次 build 能直接开始，遗留 `running` 被标 `cancelled`**；
- MCP 记录通过 host-core 校验（`level="project"` + `projectPath`），`mcp.remove` 同样带 `level`，`scope` 不参与写入；
- `serve --mcp` 不读取 `config.toml`/`mcp.toml`，不会递归启动自己；stdout 只有 JSON-RPC；stderr 落到 `logs/mcp-stderr.log`；
- `workspaceBrief` 在 4 个 `BuildSystemPrompt` 调用点与 btw 中可见；跨轮持久、≤4096 字节、reset 后清除、resume 换项目不带旧内容；
- 点击 evidence 能打开文件并定位到行（`files.openAtLine`）；
- 构建/查询后 `git status` 无新增文件（工作区只读）；
- 双平台安装包内 `pigo[.exe]` 含 `repowiki` 子命令；`pigo.exe` 体积增量已记录且可接受。

### P1：语义卡与多语言（P0 之后）

- provider：`providercfg`（完整字段 + **sidecar 契约测试**）+ `Extra` 结构化输出 + `CollectStream` + Anthropic `tool_choice`；
- 三协议 `httptest` 契约测试；Anthropic 强制工具路径；不支持时降级 prompt；
- 语义卡、Guide 三页、成本预估/预算、隐私同意、过期提示；
- TS/Java/Vue LSP（附录 A：typescript-language-server / jdtls / vue-language-server）+ `go/packages` 精确模式；
- 多根聚合：专用组根单记录/跨盘符多记录、摘要聚合；
- overlay 编辑与 stale 标记、影响面 UI、分析器状态页、导出；
- pigo-desktop 作为真实基准。

### P2：增强

- Python/clangd、可选 embedding、跨 root 关系、图谱视图、内部评测基准。

---

## 13. 测试策略

- **单元**：JSON-RPC 帧（MCP 用 NDJSON，LSP 用 Content-Length）、URI 转换、UTF-16 坐标、超时/取消、hash 增量、schema 校验、CJK/ASCII 切分。
- **模块边界**：根模块 `go test ./...`；sidecar 契约测试单独 `cd desktop/sidecar && go test ./...`（根模块不会递归子模块，`internal` 规则也不允许反向 import）。
- **Provider 契约（P1）**：三协议各用 `httptest` 断言请求体（`response_format` / `tool_choice` / `text.format`）与 JSON 提取；覆盖 native→prompt 降级、OAuth Bearer；`providercfg.Build` 与 sidecar `buildProvider` 的 Model 字段逐项对比。
- **Go 分析**：工具链缺失/版本过低/离线/`go list` 失败 → `go/ast` 降级；禁止 `GOTOOLCHAIN=auto`。
- **LSP 契约（P1）**：gopls 对照组；服务器发起请求全量应答；位置编码 utf-8/utf-16 双测；请求预算超限转 `partial`。
- **夹具**：`testdata/go-mini`、`ts-project`、`java-maven`、`vue-app`、中文文档仓库；含 `workspaceBrief`/`get_change_impact`/带标点中文句。
- **一致性**：构建中途强杀 → active build 不变，锁释放，下次可重建；FTS 重建后无幽灵卡；构建写 FTS 时并发查询能读到旧快照或得到可重试错误；`card_snippets`/`edges` 增量复制完整；rename/delete 迁移正确。
- **MCP**：host-core 记录形状（`level`/`projectPath`，无 `scope`）、`mcp.remove` 也带 `level="project"`、`valid_id`、CLI `mcp.toml` 解析、绝对路径、env 不含密钥；多根重复 `--root` 只一条记录；`serve --mcp` 不加载配置文件、无递归；repowiki 记录 stderr 落到 `logs/mcp-stderr.log`，其他 MCP server 行为不变。
- **stdin/凭据**：构建输入只在 stdin；`--provider-config -` 不存在；stdin 与 `--provider-config <file>` 同时给出 → 退出码 `2`；`update`/`resume` 与 `build` 同形态。
- **桌面定位**：`resolve_pigo_binary()` 在双平台返回安装目录内的 `pigo[.exe]`；缺失时报错不回退 `PATH`。
- **Brief**：4 个 `BuildSystemPrompt` 调用点 + btw 可见、跨轮持久、上限、reset、resume 换项目、多根聚合。
- **UI/进程**：搜索防抖；并发查询取消；无逐字进程风暴。
- **打包**：安装包无新增资源；pigo 体积增量记录。

---

## 14. 风险与对策

| 风险 | 对策 |
|---|---|
| Go 工具链缺失/版本不满足 | 探测 + `GOTOOLCHAIN=local` + `go/ast` 降级 overview |
| `go list` 联网下载 | 离线 `GOPROXY=off` + 构建前提示 |
| LSP 服务器缺失/崩溃 | 自动检测 + 指引 + `partial/overview`，不阻塞 |
| jdtls 冷启动慢 | 结构索引先出；预算与超时；P1 常驻复用 |
| 中文召回失败 | CJK 预切分 + 短语查询 + 中文夹具 |
| 结构化输出不支持 | 能力探测 + 缓存 + prompt 降级 |
| 构建中断污染数据 | build_id + active 指针 + 成功后切换 |
| 强杀后锁残留 / running 卡死 | OS 文件锁（内核释放）+ startup GC + 强杀验收 |
| FTS 幽灵行 | 成功后同事务全量重建 |
| FTS 写锁导致查询 BUSY | WAL 快照读 + 不缓存 active + 3 次重试 |
| 多根进程/工具膨胀 | 每项目组 1 个 serve + 重复 `--root`；roots ≤8；unit ≤5000 |
| brief 在 prompt 重建时丢失 | 4 个调用点统一 helper + 每轮携带 + reset 协议 |
| MCP 配置写错链路 | 桌面写 host-core DB；CLI 写 mcp.toml；绝对路径 |
| `mcp.rs` 通用 runner 被改坏 | `CREATE_NO_WINDOW`/stderr 落盘只对 repowiki 记录生效；其他 MCP server 行为不变，回归范围仅限 repowiki 记录 |
| 桌面找不到 pigo | `resolve_pigo_binary()` 显式报错，不回退 `PATH` |
| 契约测试被放错模块 | 契约测试固定在 `desktop/sidecar`，CI 单独跑子模块 |
| 凭据泄露 | stdin 一次性；MCP 零凭据；不进 argv/日志 |
| pigo.exe 体积膨胀 | P0 记录增量；必要时再评估拆分 |

---

## 15. 明确不做

- CI 流水线、MR 回写、团队锁、版本仲裁、多租户
- 独立 `repowiki.exe`、自研 parser、tree-sitter、CGO、内置语言服务器
- 自研 LLM 协议客户端、复制 `anthropic.go` / `responses.go`
- 向量库 / 自研 embedding（v1）
- 三路合并 / tombstone / 冲突报告
- 写入用户工作区（默认）
- Web 控制台、可视化图谱编辑器、IDE 插件
- 实时文件监听、个人 Memory

---

## 16. 决策记录

| # | 决策 | 结论 | 状态 |
|---|---|---|---|
| 1 | 形态 | `pigo repowiki` 子命令，不新增可执行文件 | ✅ 已定 |
| 2 | 存储 | app data + root hash 分库，不写工作区 | ✅ 已定 |
| 3 | 摘要注入 | `PromptParams.WorkspaceBrief` + sidecar session 缓存 | ✅ 已定 |
| 4 | provider 接入 | `providercfg` 中性结构 + `Extra` 结构化输出 | ✅ 已定 |
| 5 | 中文检索 | 入库/查询同构 CJK 切分 + 中文召回夹具 | ✅ 已定 |
| 6 | Go 降级 | `go/ast` 语法概览，不自动下载工具链 | ✅ 已定 |
| 7 | Java 导入失败 | `partial` 继续 + 提示 | 默认 |
| 8 | LSP 服务器来源 | 只检测，不自动下载 | 默认 |
| 9 | P0 基准 | `testdata/go-mini`；pigo-desktop 放 P1 | 默认 |
| 10 | 构建锁 | OS 文件锁 + startup GC，不用存在性锁 | ✅ 二次评审 |
| 11 | MCP 记录 | `level="project"` + `projectPath`，不传 `scope`；有专用组根时每组 1 条 | ✅ 二次评审 |
| 12 | 子命令分发 | 早于 pflag/applyFileConfig/mcp.toml；stdout 独占 | ✅ 二次评审 |
| 13 | providercfg | 补全 ID/Name/ModelMeta；Model 字段契约测试 | ✅ 二次评审 |
| 14 | 多根进程 | 有专用组根：每组 1 个 serve + 重复 `--root`；否则每 root 1 条，最多 4 个 | ✅ 二次评审 |
| 15 | stdin 用途 | 只放构建输入 JSON；`--provider-config` 只收文件且与之互斥（退出码 2） | ✅ 三次评审 |
| 16 | MCP 宿主与改动范围 | 桌面 Tauri host `mcp.rs`；`CREATE_NO_WINDOW`/stderr 只对 repowiki 记录 | ✅ 三次评审 |
| 17 | P0 范围 | 收窄为 Go-only、无 LLM 的 P0-a~d；LSP 与 provider 推到 P1 | ✅ 三次评审 |
| 18 | pigo 定位 | 新增 `resolve_pigo_binary()`，不回退 `PATH` | ✅ 三次评审 |
| 19 | 模块测试边界 | 契约测试放 sidecar，CI 单独跑子模块 | ✅ 三次评审 |

---

## 附录 A：LSP 实施检查清单

1. `Content-Length` 帧读循环，UTF-8 字节长度，header/body 分片处理。
2. 服务器发起请求必须回复：`workspace/configuration`（按 section 顺序返回数组）、`client/registerCapability`、`client/unregisterCapability`、`window/workDoneProgress/create`、`window/showMessageRequest`、`window/showDocument`、`workspace/workspaceFolders`、`workspace/applyEdit`（返回 `{applied:false}`）、`workspace/semanticTokens/refresh`、`workspace/diagnostic/refresh`、`workspace/codeLens/refresh`、`workspace/inlayHint/refresh`、`workspace/inlineValue/refresh`；未知方法返回 `MethodNotFound`。
3. `initialize` 声明 `positionEncodings`、层级 documentSymbol、call/type hierarchy。
4. 实际编码以 `initializeResult.capabilities.positionEncoding` 为准，缺省 utf-16；UTF-16 代理对按 2 计。
5. URI：`file:///C:/...`，盘符大写、空格编码；封装 path↔URI。
6. 批处理 `didOpen` → 请求 → `didClose`；并发打开上限 + LRU。
7. 索引等待：`$/progress`、jdtls 导入进度；超时转 `partial`。
8. 事实抽取：documentSymbol → definition → references → callHierarchy → typeHierarchy，按能力递减。
9. 预算：每语言 1 会话、单请求 15s、单语言 10min、单 build 2000 请求。
10. 进程管理：隐藏窗口、进程组、崩溃重启 ≤2、stderr 落盘；失败不阻塞构建。

## 附录 B：配置样例

```yaml
# <data-dir>/plan.yaml（可选，仓库级覆盖放 <data-dir>/roots/<hash>/plan.yaml）
version: 2
repo:
  languages: [go, typescript, java, vue]
scope:
  include: ["**/*.go", "src/**", "README.md", "pom.xml", "package.json"]
  exclude: ["vendor/**", "node_modules/**", "dist/**", "**/*.min.js", "**/.env"]
  max_file_size_kb: 512
generation:
  concurrency: 3
  # 不下发 temperature：使用 provider 默认值，避免 reasoning/Anthropic 网关 400
  token_budget_per_build: 1500000
  core_units: 20
  lazy: true
llm:
  provider: inherit          # 桌面 stdin 注入；CLI 用 --provider-config
  structured_output: auto    # auto | native | prompt
go:
  toolchain: local           # 固定 GOTOOLCHAIN=local
  offline: true              # GOPROXY=off
lsp:
  enabled: true
  offline: true
```

```toml
# CLI MCP 配置（桌面不写这里）
[[server]]
id = "repowiki-<grouphash>"
transport = "stdio"
command = "C:\\path\\to\\pigo.exe"
args = ["repowiki", "serve", "--mcp", "--root", "D:\\work\\project", "--data-dir", "C:\\Users\\me\\AppData\\Local\\pigo\\repowiki"]
enabled = true
```

多根时在 `args` 中重复 `--root`，仍只写一条 `[[server]]`。

```json
// 桌面 host-core McpServerRecord（真实形状；不传 scope）
{
  "id": "repowiki-<grouphash>",
  "label": "Repo Wiki: <project name>",
  "level": "project",
  "projectPath": "<abs root 或项目组根>",
  "transport": "stdio",
  "command": "<resolved pigo absolute path>",
  "args": ["repowiki", "serve", "--mcp", "--root", "<abs1>", "--root", "<abs2>", "--data-dir", "<abs>"],
  "enabled": true
}
```

`McpServerInput.scope` 仅为协议兼容保留，写入不生效；host-core 从 `level + projectPath` 推导 `ActivationScope`。