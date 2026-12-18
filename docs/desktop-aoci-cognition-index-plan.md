# 桌面端认知索引（AOCI 对齐）设计与实施计划

> 日期：2026-12-18 ｜ 状态：阶段 0 已实现（配置在设置、生成在项目、条目由对话写）
> 参考：AOCI-CODE v0.2.0（https://github.com/aoci-spec/aoci-code）
> 前置：Repo Wiki 已从本仓库移除（结构索引 / 目录卡 / 4KB brief / 6 个 MCP 工具 / 内置技能 / 桌面面板）

---

## 0. 结论先行

认知层分两步走，**先用官方实现验证价值，再决定是否自研**：

| | 阶段 0：官方 aoci 薄适配（现在做） | 阶段 1：自研兼容实现（闸门通过后） |
|---|---|---|
| 做什么 | 发现并校验 `aoci` 二进制 → 自动注册其 MCP → 只读工具低风险 → 面板入口打开官方 UI | 文件级认知条目 + 4 个内置工具 + 状态注入 + 只读面板，读写 `aoci.*.txt` |
| 为什么 | 能力成熟、接入面小，能最快回答「认知层到底有没有用」 | 默认生效、无 MCP 注册与审批摩擦，才是产品能力 |
| 成本 | 小：Tauri 壳一个模块 + 权限白名单 + 一个入口 | 大：格式/解析/CAS/锁/校验/注入/面板全套 |
| 风险 | 依赖用户安装外部二进制；MCP 审批摩擦仍在 | 治理与验证复杂度被低估；周期长 |
| 产出 | 可验证的使用数据 | 产品默认能力（兼容官方索引格式） |

**闸门**：阶段 0 用真实任务验证「首次建索引成功率」与「agent 主动读取率」。无明显改善就停在阶段 0；有改善再进入阶段 1。

> 2026-12-18 追记：阶段 1（自研兼容实现）**已取消**。配置与生成分离之后的接入面已经完整，再写第二份索引引擎只会与官方实现分叉——这份文档的 §3 保留为历史记录，不再是待办。

## 1. 从 Repo Wiki 得到的四条红线

1. **结构派生不等于认知。** 「共 N 个声明 + 导出符号」回答不了「这个文件负责什么、改它会碰坏什么」，后者只能由读过代码的模型写。
2. **默认不生效等于不存在。** 上一版 brief 只在打开面板后才有、MCP 要手动注册、repo-wiki 技能装进了桌面 agent 读不到的目录。
3. **检索单位要贴着改动。** 条目必须落在文件级，目录级无法回答影响面。
4. **自动注入必须可解释地排序。** 上一版按 card id 字母序取 8 条，结果全被 `.qoder/`、`.github/` 占满。

阶段 0 是对官方实现的「接入」，不改它的方法；阶段 1 才把这些红线固化进我们自己的读写与注入。

## 2. 阶段 0：官方 aoci 薄适配（现在做）

### 2.1 目标与非目标

- **目标**：pigo 用户装好 `aoci` 后，打开项目即可让 agent 用上 AOCI 的认知索引；索引建立、维护、面板全部沿用官方流程。
- **非目标**：不自建索引引擎、不做第二套 UI、不打包分发官方二进制、不改 AOCI 的治理流程、不复制其代码。

### 2.2 接入面（7 项）

1. **二进制发现与版本校验**：查找顺序为「项目菜单 → 认知索引里保存的路径」→ `PI_DESKTOP_AOCI_BIN` → `PATH` → 常见安装目录（`~/.local/bin`、`~/bin`、`~/.aoci/bin`；Windows 另加 `%LOCALAPPDATA%\Programs\aoci`、`%LOCALAPPDATA%\aoci`；Unix 另加 `/usr/local/bin`、`/opt/homebrew/bin`）。设置项保存在 shell 自己的 `<data>/aoci.json`（`binaryPath`），留空即自动检测；**手填路径是权威值**——文件不存在就报错，不回退到别的二进制。执行 `aoci --version` 校验版本（≥ 0.2.0；官方没有 `version` 子命令），每个二进制路径的结果按进程缓存，界面「重新检测」可强制重探；找不到时给安装指引，不自动下载。
2. **项目级识别**：项目根存在 `aoci.txt` 即视为已启用。项目对话框可以手动执行**初始化**（`init --agent pi --locale <l>` + `scan --json`），但**条目本身不代替用户生成**：那是模型经 MCP 工具写的活，入口是「让助手写条目」，只新建会话并预填指令、不自动发送。已有基线时只禁用初始化并引导走对话——`scan` 拒绝覆盖既有基线（Managed Scope 下连 `--force` 也拒绝），覆盖会抹掉未解决的漂移。
3. **MCP 自动注册/注销**：按官方 stdio 合同（`aoci --repo <abs-repo> mcp`）upsert 一条 **project 级** MCP 记录（`id=aoci-mcp`，落在 `<project>/.agents/servers/aoci-mcp.json`）。同步点三处：项目打开、项目切换、每次会话 launch 之前；`aoci.txt` 不在或二进制不可用时注销。**只写、只删 `aoci-mcp` 这一个 id**，用户自建或其它 `aoci-*` 记录一律不碰。记录随项目作用域生效，切换项目时保留（它只在所属项目里被激活），不做跨项目搬运。
4. **只读工具低风险**：官方 `tools/list` 里已确认只读的工具（`aoci_rules`、`aoci_overview`）声明 `risk: "low"`，避免每次查询都弹审批；写类（`aoci_maintain`）与**任何未核实的新工具**保持 `medium`。白名单是 `mcp.rs` 里一张集中常量表，官方工具集变化时只需改这一处。
5. **入口位置（配置与生成分离）**：可执行文件路径与索引语言是**机器级**设置，放在「设置 → 智能体 → 认知索引」；索引本身属于某一个仓库（`aoci.txt` 与 `.aoci/` 都在项目里），所以**初始化 / 校验 / 对话构建**挂在**项目行的「…」菜单**。设置页只读展示本项目的 MCP 记录并解释它与 `.pi/mcp.json` 的关系；项目对话框不再重复一套路径配置。工作面板启动器另有一条 `cognition` 只读入口，点击直接打开官方面板。两处都不自建条目列表。
6. **规则与引导**：`aoci init` 会写入托管的 `AGENTS.md` 规则块，pigo 的项目指令加载器天然读取；我们不重复注入。
7. **诊断**：aoci 的 MCP 子进程 stderr 追加到 `<data>/logs/aoci-mcp.log`（其它 MCP 服务器仍为 `Stdio::null()`，未读管道会阻塞子进程），Windows 下以 `CREATE_NO_WINDOW` 启动，避免重演 Repo Wiki 的静默失败。

### 2.3 具体改造点

| 位置 | 改动 |
|---|---|
| `desktop/apps/desktop-tauri/src-tauri/src/aoci.rs`（新增） | 发现/版本校验（按路径缓存）/项目启用判断/注册与注销/打开面板；含版本解析、URL 抽取、记录比对的单测 |
| `router.rs` | 新增 `pi-desktop/aoci/status|sync|openPanel`；项目打开与项目切换后调用同步 |
| `launch.rs` | 会话 launch 组装工具目录前同步一次（版本探测已缓存，成本为一次 RPC） |
| `mcp.rs` | 工具风险改由 `tool_risk()` 按白名单决定；aoci 记录 stderr 落日志；`McpRuntime` 持有 `data_dir` |
| `host-core` | 不改：project 级 MCP 记录、`declaredRisk: low` 都已贯通到权限层 |
| 前端 | 项目行「…」菜单加「认知索引」→ `ProjectCognitionDialog`（路径 + 选择 + 自动检测 + 状态/版本/索引/MCP 记录 + 重新检测 + 打开面板）；工作面板启动器 `cognition` 行；`api.aociStatus/syncAociIndex/setAociPath/pickAociBinary/openAociPanel`（均带 `projectPath`）；`AociStatus` 类型进 shared |
| `docs/` | 本文件的 2.4 与 2.5 |


### 2.4 验收与决策闸门

用 1–2 个真实项目跑一周，记录四项：

| 指标 | 通过线 |
|---|---|
| 首次建索引成功率 | ≥ 1 个项目完成并处于 aligned |
| agent 主动读取率 | 需要全局理解的任务里，模型确实调用 aoci 工具（抽样 10 次，≥ 5 次） |
| 维护率 | 改完代码后索引在同回合或次回合被更新（抽样 10 次，≥ 5 次） |
| 主观可读性 | 你按 1–5 分打分 ≥ 3 |

**闸门**：前两项任一不达标 → 停止阶段 1，保留阶段 0（或直接再评估是否值得做）；达标 → 进入阶段 1。

### 2.5 使用与自检

1. **安装**：按官方文档装好 AOCI-CODE，确认 `aoci --version` ≥ 0.2.0。装在非常规目录时到「设置 → 智能体 → 认知索引」点「选择…」指定二进制（也可改 `PI_DESKTOP_AOCI_BIN`）。该页同时显示来源、版本、索引语言与本项目的 MCP 记录（只读）。pigo 不下载、不打包、不代升级。
2. **初始化**：项目行「…」→「认知索引」→「初始化索引」。这在项目根执行 `init --agent pi --locale <界面语言>` 与 `scan --json`，产出 `aoci.txt` / `aoci.meta.txt` / `aoci.code.txt`、托管的 `AGENTS.md` 规则块、`.aoci/` 与 `.gitattributes`（确认区会先列出这些写入物）。`init` 也会写 `.pi/mcp.json`，那是 aoci 自产的文件，pigo 不读它。
3. **写条目**：同对话框点「让助手写条目」——新建会话并预填指令，**不自动发送**。指令只点名 `aoci_rules`，其余按项目 `AGENTS.md` 的协议与 aoci 返回的 Guide 执行。首次构建按官方估算约 1 小时 / 20 万行，可分批续跑；期间工作树会有未提交改动。
4. **校验**：点「校验对齐」跑 `verify --json` + `check --json`，给出结构是否有效、是否 aligned、未覆盖文件与下一步建议。两者未对齐时退出码是 1，属于状态而非失败。
5. **看面板**：「打开面板」或工作面板启动器 →「认知索引」。
6. **排障**：工具没出现 → 看 `<data>/logs/aoci-mcp.log`；要确认 pigo 眼中的状态，调 `pi-desktop/aoci/status`。
7. **退出**：删掉项目的 `aoci.txt`（或卸载二进制）后下一次同步会自动注销 `aoci-mcp` 记录；用户自建的 MCP 记录不受影响。

**已知边界**（都由官方行为决定，不在 pigo 侧修补）：

- pigo 的 MCP 客户端 `initialize` 只发 `capabilities: {}`，不声明 elicitation，所以需要人类批准的 AOCI 操作会返回 `host_dialog_unavailable`，只能在终端执行 —— 界面如实显示 aoci 给出的命令，不假装自动化。
- MCP 工具结果在 pigo 里是 JSON 包装后交给模型的。若构建时发现大段索引可读性变差或被截断，用 `aoci --repo . config set overview_delivery.chunk_tokens 4000` 收小分块。
- 记录**必须**保持项目级：`aoci mcp` 绑定启动时的仓库，全局记录会让所有项目共用同一个仓库的工具。

## 3. 阶段 1：自研兼容实现（已取消，仅作历史记录）

阶段 1 才把认知读写内置化，**沿用官方 `aoci.*.txt` 文件格式**，保证与官方索引互读。

### 3.1 概念映射

| AOCI 概念 | 落地 |
|---|---|
| Root / Meta / Code / Database | 仓库根 `aoci.txt` / `aoci.meta.txt` / `aoci.code.txt`；Database 留到 P2 |
| FRAS 标签 / Entry | 每条 entry：`role`、`state`、`hash`、`responsibility`、`relations`、`contracts`、`constraints`、`evidence` |
| Managed Scope | 从 git tracked + gitignore 推导的受管文件集 |
| Alignment | 条目带源码 `hash`；变化即 `stale`，未写过即 `unindexed` |
| Receipts / Recovery | P0 简化为原子写 + 单写者锁 + 上一版备份 |
| 9 个 MCP 工具 | 收敛为 4 个内置工具；官方 MCP 退化为可选后端 |

### 3.2 条目格式（示例）

```text
## internal/runtime/session.go
role: service
state: aligned
hash: 3f9c2a7d1b4e6c80
responsibility: 会话生命周期与回合状态机的宿主侧实现。
relations: prompt.go, events.go, runtime.go
contracts: agent_end 到达时会话必须已空闲
constraints: 回合状态复位与终端事件必须在同一把锁内完成
evidence: L354-L395
```

单条正文 ≤ 1.5KB；`state` 由 hash 对比得出，不由模型自填。

### 3.3 内置工具（不走 MCP）

| 工具 | 风险 | 行为 |
|---|---|---|
| `CognitionStatus` | 低 | 计数、未索引清单（分页） |
| `CognitionRead` | 低 | 按 path/模块读条目，单次 ≤ 20 条 |
| `CognitionSearch` | 低 | 关键字检索，返回 path + 一行摘要 |
| `CognitionUpsert` | 高（审批） | 写入/更新条目，`baseHash` CAS |

### 3.4 注入策略

- 只在会话首轮/项目切换后首轮注入 `<cognition>` 状态块：managed/indexed/stale/unindexed 计数 + 按「本会话改动优先、其次 path 升序」的 stale 清单（≤ 10 条）。
- 条目正文按需 `CognitionRead`，不整份灌入（官方 70 万行项目的索引约 300K token）。
- 无索引时只注入一句提示，不自动建、不编造。

### 3.5 维护流程

1. 建立：`CognitionStatus` 取未索引清单 → 每批 10–20 文件读源码 → `CognitionUpsert` 逐条写入，可断点续跑。
2. 维护：回合结束扫描本会话改动文件 → 重算 hash → 标 `stale` → 下一轮注入提示。
3. 规则：在 `AGENTS.md` 写入带标记的托管块（`<!-- aoci:begin -->` … `<!-- aoci:end -->`）。
4. 并发：单写者文件锁 + CAS；冲突返回新 hash 由 agent 重试。

### 3.6 桌面面板

工作面板 `cognition`：覆盖率条、按 path 的条目列表（可过滤 stale）、条目详情 + 打开文件、待更新清单。不做图视图、不做构建按钮矩阵——建立与更新由对话驱动。

## 4. 许可与分发

- AOCI-CODE 为 FSL-1.1-MIT（source-available）：阶段 0 只做**外部二进制接入**，由用户自行安装、升级，**不把二进制打进 pigo 安装包**，不复制其代码。
- 阶段 1 的自研实现不派生自官方代码，只对齐公开的索引格式与字段语义；与官方互通属于数据互操作。
- 若未来要在 pigo 内分发官方组件，需先做法务确认。

## 5. 分期与验收

**阶段 0**：2.4 的四项指标达标，且 MCP 注册/注销、只读低风险、面板入口在 macOS 与 Windows 上都能工作。

**阶段 1**
- P0：索引读写 + 4 工具 + 首轮注入 + 只读面板；验收：本仓库自身建索引（Go/Rust 文件都能写条目）、注入块 < 2KB、`CognitionRead` 可命中、写工具走审批、重启后索引仍在 Git 里。
- P1：回合后自动标 stale + 下轮提示；`CognitionVerify` 校验 hash/格式/证据路径；托管 AGENTS.md 规则块。
- P2：数据库表级认知；与官方 AOCI 的导入/导出；索引体积治理。

## 6. 风险与对策

| 风险 | 阶段 | 对策 |
|---|---|---|
| 用户没装 aoci | 0 | 入口与设置页给安装指引，不自动下载 |
| MCP 只读工具仍逐次审批 | 0 | 集中白名单声明 `risk: low`；未识别工具保持 medium |
| 官方工具集/索引格式升级 | 0/1 | 版本校验 + 白名单单点维护；阶段 1 读写格式时做版本兼容 |
| 把二进制打进安装包的许可风险 | 0 | 明确不打包、只接外部安装 |
| 模型写的条目质量不稳 | 1 | `evidence` 必填、`CognitionVerify` 抽样、单条限长 |
| 重蹈「默认不生效」 | 1 | 工具内置默认可用、注入默认开启、面板只做观察窗 |
| 多会话并发写 | 1 | 单写者锁 + CAS + 上一版备份 |

## 7. 不做的事

- 阶段 0 不自建索引引擎、不重建 UI、不碰 AOCI 的治理流程。
- 阶段 1 不用 AST/正则生成「伪认知」；语言分析器最多给「未索引文件」候选清单。
- 不做图数据库/向量库：P0 是纯文本 + 关键字检索。
- 不把认知层做成需要用户点按钮才生效的可选功能。
