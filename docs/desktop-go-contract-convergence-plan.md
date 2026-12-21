# 桌面端与 Go 后端「不换框架」契约收敛方案

> 日期：2026-12-17 ｜ 基线：HEAD `6c8fad1`（审计报告 v2.7 + 核查报告已入库）
> 前置阅读：`docs/desktop-go-overlap-audit.html`、`docs/desktop-go-overlap-audit-fix-verification.md`
> 定位：**不换框架、不改进程模型、不动前端**的长期收敛路线，替代「用 mygo 重写桌面壳」。
> 修订（2026-12-18）：按代码复核修正四处——`grep.maxHeadLimit` 的 host 值、回合状态修复的写法（原稿的「抽 `endTurn()` 调两次即幂等」不成立）、`skill-limits` 的两侧断言归属、夹具生成器的改写范围；另纠正若干行号与上游 workflow 守卫位置。基线之后仅 `69853bc`（版本号）与 `a4c2b0f`（发布说明）两个提交，均不触及本轮涉及的代码，代码基线仍为 `6c8fad1`。

---

## 0. 结论先行

审计报告 R1–R7 / D1–D9 中 14/16 已在 HEAD 落地（含契约测试）。注意口径：核查报告表格 16 行全部标「到位」，其中 R3/R4/R7/D5/D6/D7 六项是**规格声明类**（decisions-log 记录，非代码改动），按「代码落地」口径约 10/16。这不改变本轮结论——本方案的重点**不是再修一遍冲突**，而是两件事：

1. **把一次性审计变成常驻契约层**：让任何跨端漂移在 CI 变红，而不是靠人眼再审下一份报告。
2. **收口剩下 3 个真实开口**（技能校验口径、模式准入表手抄、CompactionRecord 字段手抄）。

| 手段 | 内容 | 成本 |
|---|---|---|
| ⓪ 前置修复 | sidecar 回合状态清除先于 `agent_end` 发射（既有缺陷，见 §1.4 / §5.1） | 0.3 人日 |
| ① 机读契约夹具 | 仓库根新增 `contracts/*.json`，五个域 | 2.5 人日 |
| ② 双向钉住 | Rust 生成/校验夹具，Go 读取/校验夹具 | 含在 ① |
| ③ 差异显式化 | `host != cli` 的字段必须带 `difference{reason,decision}` | 含在 ① |
| ④ 残留收口 | 技能导入校验、文档纠正 | 0.5 人日 |
| ⑤ CI 接线 | sidecar 模块 job + **host-core 的 rust job**（两者当前都零覆盖，见 §1.2 C6） | 1.0 人日 |
| ⑥ 决策记录 | decisions-log 中英双份补 3 条 | 0.5 人日 |
| **合计** | | **4.8 人日，含缓冲按 5 人日排（与 §7 的 PR 表逐项对齐）** |

对照：`mygo` 换壳 6–8 周且要赌 beta 框架；本方案约 1/12 成本，且不承担迁移风险。

---

## 1. 现状基线（已逐项核实，非引用报告）

### 1.1 已经收敛的

| 域 | 现状 | 证据 |
|---|---|---|
| Skill 工具名/参数 | CLI 与桌面统一为 `Skill` + `{"id"}` | `internal/agenttool/skill_tool.go:35-42`、`contract_test.go:20` |
| Read 语义 | offset 0-based、单行截断 16,384 字符 —— 但**窗口上限未收敛**（host `BUDGET_SEARCH.max_lines=4000`，CLI 硬上限 `readToolMaxLines=2000`），记入 §3.2 | `read_tool.go:20-27,64`、`tools/mod.rs:523,526,1219-1220` |
| Grep 参数面 | `path/include/outputMode/headLimit/caseInsensitive`，默认 200 —— 但 `headLimit` 的**上限**未收敛（CLI 钳 1000 条、无字节预算；host 不钳条数、用 128KiB 字节预算），记入 §3.2 | `search_tool.go:204,25,29,229-233`、`tools/mod.rs:529,1809` |
| Glob 参数面 | CLI `find` 用 `pattern`，host `Glob` 同 | `search_tool.go:383`、`tools/mod.rs:2721` |
| Bash 超时 | 默认 60 s、上限 6 h 两侧一致 —— 但**下限只有 host 有**（`MIN_BASH_TIMEOUT_MS=1000`，CLI 请求值直通），记入 §3.2 | `bash_tool.go:23-28,294-301`、`tools/mod.rs:37-41` |
| 压缩小窗口推导 | 共用 `internal/compaction.SettingsForWindow`，sidecar 删本地副本 | `internal/compaction/tokens.go` |
| Provider 结构 | `protocol.ProviderConfig` 为 `providercfg.Config` 类型别名 | `desktop/sidecar/internal/protocol/protocol.go` |

### 1.2 仍然开口的

| 编号 | 问题 | 证据 | 性质 |
|---|---|---|---|
| **C1** | **两个语言各自手抄契约，互不校验**：Go 的 `toolContracts` 是硬编码 map，Rust 的 `tool_defs_advertise_the_scoping_parameters` 是硬编码断言；改 Rust schema 不会让 Go 变红 | `internal/agenttool/contract_test.go:11-21`；`desktop/crates/host-core/src/tools/mod.rs:3933-3976` | 机制缺口 |
| **C2** | **Go sidecar（57 文件 14k 行）在 CI 零覆盖**：根 CI 只跑根模块（sidecar 是独立 module，`./...` 不含它） | `.github/workflows/ci.yml`（唯一 job 是 `test`，无 `working-directory`） | 机制缺口 |
| **C3** | **技能校验口径两侧不一致**，且共用 `~/.agents/skills`：CLI 的 `validateSkillName` 是**四条**规则——长度按**字节** `len(name)≤64`、字符集 `^[a-z0-9-]+$`、不得以连字符开头/结尾、不得出现 `--`；`description` 必填且按字节 `≤1024`；违规**判非法跳过**。桌面 `name≤120 / desc≤400`（`clip` 按**rune** 计数截断并接受）、`≤128 个`、`≤128KiB`，**无字符集与连字符校验**；更关键的是 `import()` 走 `fs::copy` **原样拷贝**源文件，落地到磁盘的 frontmatter 连桌面自己的 clip 都不经过 | `internal/runtime/skills.go:48-50,60-92,154`；`desktop/crates/host-core/src/user_skills.rs:12-15,60-67,175,325-370` | 真实冲突 |
| **C4** | **模式→准入是手抄的表**：sidecar 的 `hostToolNamesByMode` 与 host-core 的 `plan_mode_allows/goal_mode_allows` 各写一份 | `desktop/sidecar/internal/runtime/tools.go:22-28`；`desktop/crates/host-core/src/permissions.rs:155-176` | 结构重复 |
| **C5** | **CompactionRecord 字段表手抄**：Go 测试硬编码 11 个键，Rust 结构体在 `transcripts.rs` | `desktop/sidecar/internal/runtime/compaction_record_test.go:14-26` | 结构重复 |
| **C6** | **Rust 侧在本仓库 CI 完全没跑**：GitHub 只读仓库根的 `.github/workflows/`，`desktop/.github/workflows/ci.yml`（含 `rust` job 的 `cargo test -p host-core --locked`）在 monorepo 下**不会被执行**；根仓库的 `ci.yml` / `release.yml` 里没有任何 cargo 步骤。因此本方案若要「漂移在 CI 变红」，host-core 的契约断言必须挂到根 workflow 上 | `.github/workflows/ci.yml`（只有 `test` job）、`.github/workflows/release.yml`（只有 GoReleaser）、`desktop/.github/workflows/ci.yml:57-76`（`rust` job，`branches: [main]`，上游 Pi-Desktop 的配置） | 机制缺口 |

### 1.3 一处需要纠正的既有结论

核查报告 §4.3 称 `resolveAPIStyle` / `providerBaseURL` 是「无调用点的死代码」。**核实为误判**：`session.go:105-106,718` 与 `provider_test.go:103-142` 仍在调用。**处置：保留，不删。**

### 1.4 实测基线（go1.27rc1，`g` 版本管理器装在 `~/.g/versions/1.27rc1/bin/go`）

本节的每个数字都是跑出来的，不是引用报告：

| 命令 | 结果 |
|---|---|
| `go test ./internal/agenttool/...`（根模块） | 通过（1.7 s） |
| `cd desktop/sidecar && go build ./...` | 通过 |
| `cd desktop/sidecar && go vet ./...` | 通过 |
| `cd desktop/sidecar && go test ./...` | 通过（`jsonrpc` / `runtime` / `server` 三个包） |
| `cd desktop/sidecar && go test -race ./...` | **失败**：`--- FAIL: TestExecuteApprovedPlanStartsInternalTurn`，`activity_test.go:91: session still running after agent_end`。复现必须带 `-count=1`（命中测试缓存时会显示 ok）；实测 runtime 包连续 5 次中 1 次红 |
| `cargo test -p host-core --locked` | 通过（499 passed） |

C2 的机制已坐实：根仓库下 `go list ./...` **匹配不到任何 `desktop/sidecar` 包**（嵌套 module 被排除），所以那 14k 行 Go 在根 CI 里确实一个测试都不跑。C6 同样成立：根 `.github/workflows/` 里没有任何 cargo 步骤，host-core 的 499 个测试在本仓库 CI 里也一个都不跑。

**`-race` 那条失败是既有缺陷，不是环境噪声**，且是确定性顺序问题而非偶发抖动（分析见 §5.1）。这条直接决定了新增的 sidecar CI job 不能一上来就带 `-race`。

---

## 2. 方案总览：一个夹具目录 + 两侧钉住

新增仓库根目录 `contracts/`：

```
contracts/
  tool-schemas.json        # 6 个共用工具的参数面 + CLI 额外参数 + Edit 的声明差异
  budgets.json             # 输出预算/超时：host 值、cli 值、差异声明
  mode-tools.json          # agent / plan / goal 三档暴露的工具集
  compaction-record.json   # CompactionRecord 字段表 + host-only 字段
  skill-limits.json        # 技能名称/描述/数量/字节上限（含 C3 的差异声明）
```

### 2.1 位置取舍（`contracts/` 放仓库根的理由与代价）

- Go 侧**不能**用 `go:embed` 嵌入父目录（embed 只允许当前包目录及子目录），所以 Go 无论如何都要**运行时读取**（见 §3.6 的 `contractspec`）。
- Rust 侧用 `include_str!("../../../../contracts/tool-schemas.json")` **编译期**嵌入：从 `desktop/crates/host-core/src/contract_tests.rs` 上溯 4 级即仓库根。在本 monorepo 内它编译得过（整仓 checkout 才有 cargo 构建）；代价是**给 Rust 树加了一条指向仓库外的编译期依赖** —— 一旦有人把 `desktop/` 整个拷去独立仓库构建，`cargo test` 会直接在 `include_str!` 上编译失败。
- 这个代价是可接受的，理由：`desktop/sidecar/go.mod` 早有 `replace github.com/smallnest/pigo => ../..`，desktop 的 Go 侧**本来就已经依赖仓库根**；加上夹具后只是让 Rust 侧也依赖，方向一致。**缓解**：在 `contracts/README.md` 里写清这条依赖，并在 `desktop/AGENTS.md` 或 `desktop/README` 注明「desktop 不可脱离仓库根单独构建」。
- 反方案的代价（把夹具放 `desktop/contracts/`）：根模块的 `go test ./...` 会变成依赖 `desktop/` 目录存在，`go get github.com/smallnest/pigo` 拿到的模块里 `desktop/` 并不完整；且夹具的权威在 Rust、读者主要是 Go，放 `desktop/` 下更别扭。**结论：留在仓库根。**

### 2.2 三条设计原则

1. **权威方向固定**：工具契约以 host-core 为准（Rust 是权威实现），夹具由 Rust 侧生成；Go 断言自己等于夹具。
2. **差异必须显式**：任何 `host != cli` 的字段，夹具里必须带 `difference: { reason, decision }`；缺声明即测试失败。于是「声明过的差异」变成数据，而不是口头约定。
3. **夹具由代码生成，不由人写**：Rust 测试提供 `UPDATE_CONTRACTS=1 cargo test` 改写夹具（写文件时用 `env!("CARGO_MANIFEST_DIR")` 上溯，仓库里已有同样写法：`desktop/apps/desktop-tauri/src-tauri/src/plugin_host.rs:2829`）；CI 只校验不重写。改 Rust 忘更新夹具 → cargo test 红；改夹具不改 Go → go test 红。
   **生成器只改写由 Rust 派生的字段**（`properties`/`required` 与各项的 `host` 值），`cliExtras`、`difference`、`allowedExtra`、`sidecarOwned` 这些手工维护的键必须**定点保留、原样写回**，不得整文件重生成——否则每跑一次 `UPDATE_CONTRACTS=1` 就把「差异必须显式」的声明冲掉，原则 2 自我作废。

---

## 3. W1 契约夹具（2.5 人日，核心）

### 3.1 `contracts/tool-schemas.json`

CLI 是超集（有 `bash_output`/`run_in_background`/旧别名），所以用「基线 + 声明的额外参数」表达，Edit 单独按不兼容登记：

```json
{
  "$comment": "authority: desktop/crates/host-core/src/tools/mod.rs::builtin_tool_defs",
  "pairs": [
    { "host": "Read",  "cli": "read",  "properties": ["limit", "offset", "path"], "required": ["path"], "cliExtras": [] },
    { "host": "Glob",  "cli": "find",  "properties": ["limit", "path", "pattern"], "required": ["pattern"], "cliExtras": ["glob"] },
    { "host": "Grep",  "cli": "grep",  "properties": ["caseInsensitive", "headLimit", "include", "outputMode", "path", "pattern"], "required": ["pattern"], "cliExtras": ["glob"] },
    { "host": "Write", "cli": "write", "properties": ["content", "path"], "required": ["path", "content"], "cliExtras": [] },
    { "host": "Bash",  "cli": "bash",  "properties": ["command"], "required": ["command"], "cliExtras": ["run_in_background", "timeoutMs", "timeout_ms"] },
    { "host": "Edit",  "cli": "edit",  "incompatible": true,
      "difference": { "reason": "host-core 用 tag+ops 行寻址（hashline），CLI 暴露 path/old_string/new_string/replace_all 四个属性", "decision": "audit 4.4；decisions-log「2026-12-12 — Desktop↔CLI overlap audit」（desktop/docs/spec/08-meta/decisions-log.md:5006）" } }
  ],
  "sidecarOwned": [
    { "tool": "Skill", "properties": ["id"], "required": ["id"],
      "assertedBy": ["root-go", "sidecar"] }
  ]
}
```

断言规则（写进两侧测试）：

- Rust：`builtin_tool_defs()` 里名为 `host` 的工具，properties 集合 **等于** `properties`，required 集合 **等于** `required`；`incompatible: true` 的项只断言「带 difference 声明」。
- Go（根模块）：名为 `cli` 的工具，properties 集合 **等于** `properties ∪ cliExtras`，required **等于** `required`。
- **`sidecarOwned` 的 `Skill` 两侧都要断言**：根模块的 `SkillTool`（`internal/agenttool/skill_tool.go:41,58`，现被 `contract_test.go` 的 `toolContracts` 覆盖着）与 sidecar 的 `skillToolImpl`（`desktop/sidecar/internal/runtime/skill.go:14,22-28`）各有一份 schema。PR 2 删掉 `toolContracts` 后，若只断言 sidecar，根模块那条断言会**凭空消失**——所以夹具里显式写 `assertedBy: ["root-go", "sidecar"]`，两侧测试都必须读它。断言粒度：properties 键集合与 required 集合相等（两份的 `additionalProperties`/description 本来就不同，不比）。

### 3.1.1 决策引用要可机检

夹具的 `decision` 字段写成「标题 + 文件:行」（如上例），不写自由文本。但**机检只断言标题子串在 decisions-log 中存在**，行号只作定位提示、不参与断言：一旦把行号写成硬断言，任何人在该条目之上插入一行都会让门禁无故变红，方案自己也只能靠「新条目往后追加」来规避，最终必然被绕过。注意同一日期有**多个**条目，`:5006` 是「2026-12-12 — Desktop↔CLI overlap audit」，`:5055` 是「2026-12-12 — Audit follow-ups（Bash 30KB 预算差异就写在这条）」——不要只写日期。

### 3.2 `contracts/budgets.json`

```json
{
  "read": {
    "defaultWindowLines": { "host": 2000,  "cli": 2000,  "difference": null },
    "maxLines":           { "host": 4000,  "cli": 2000,
      "difference": { "reason": "host 的 limit 只被 BUDGET_SEARCH.max_lines(4000) 钳住（tools/mod.rs:1219-1220），默认窗口 2000 与上限 4000 是两个数；CLI 把 readToolMaxLines=2000 同时当默认与硬上限",
                      "decision": "decisions-log「2026-12-12 — Desktop↔CLI overlap audit」（desktop/docs/spec/08-meta/decisions-log.md:5006）" } },
    "maxLineChars":       { "host": 16384, "cli": 16384, "difference": null }
  },
  "grep": {
    "defaultHeadLimit": { "host": 200, "cli": 200, "difference": null },
    "maxHeadLimit":     { "host": 4000, "cli": 1000,
      "difference": { "reason": "CLI 用 searchMaxResults=1000 钳住 headLimit（search_tool.go:229-233）；host 用共享的 BUDGET_SEARCH.max_lines=4000 钳（tools/mod.rs:1723 `.min(BUDGET_SEARCH.max_lines)`），再叠加 128KiB 字节预算",
                      "decision": "同上" } },
    "searchMaxBytes":   { "host": 131072, "cli": null,
      "difference": { "reason": "host 的 Read/Grep 共用 BUDGET_SEARCH.max_bytes=128KiB（tools/mod.rs:1809 `bytes > BUDGET_SEARCH.max_bytes`）；CLI 的 search 没有任何字节预算，只有条数上限",
                      "decision": "同上" } }
  },
  "resultBudget": {
    "executorMaxBytes": { "host": null, "cli": 100000,
      "difference": { "reason": "CLI 在 executor 层对**每个**工具结果统一兜底 toolResultMaxBytes=100_000（tool_executor.go:30），是最后一道闸；host 只有逐工具预算，没有全局层",
                      "decision": "同上" } }
  },
  "bash": {
    "minTimeoutMs":     { "host": 1000,     "cli": null,
      "difference": { "reason": "下限只有 host 有（MIN_BASH_TIMEOUT_MS=1000，tools/mod.rs:37）；CLI 请求值直通，只跟 bashMaxTimeout=6h 比上限（bash_tool.go:294-301），传 500 就是 500ms",
                      "decision": "同上" } },
    "defaultTimeoutMs": { "host": 60000,    "cli": 60000,    "difference": null },
    "maxTimeoutMs":     { "host": 21600000, "cli": 21600000, "difference": null },
    "maxOutputBytes":   { "host": 98304,    "cli": 30000,
      "difference": { "reason": "host 的 96KiB 是**单流**预算：stdout 保头 96KiB、stderr 保尾 96KiB（tools/mod.rs BUDGET_SHELL / BUDGET_SHELL_ERR），单条结果上限实为约 192KiB；CLI 是 stdout+stderr 合并后钳 30KB（bash_tool.go:39）。除预算差异外，CLI 直接把结果灌进终端会话，每轮都付上下文；桌面可 spill 到磁盘再读回",
                      "decision": "decisions-log「2026-12-12 — Audit follow-ups」（desktop/docs/spec/08-meta/decisions-log.md:5055，条目在 :5082 段）" } },
    "spillMaxBytes":    { "host": 524288,   "cli": null,
      "difference": { "reason": "CLI 无 spill 文件：SpillResult 钩子只有 sidecar 接线（desktop/sidecar/internal/runtime/session.go:238 是唯一的 SpillResult: 赋值点，生产代码里 CLI 不设）",
                      "decision": "同上" } }
  }
}
```

通用规则（两侧都跑）：`host != cli` 时必须 `difference != null`。

**这五处差异是原方案漏掉或写错的**（对着代码逐个核过，原稿把其中两处标成了 `difference: null`）：

| 字段 | 原稿 | 实情 | 证据 |
|---|---|---|---|
| `read.maxLines` | `{2000, 2000, null}` | `{4000, 2000, 差异}` —— 把「默认窗口」当成了「上限」 | `tools/mod.rs:1219-1220` `.unwrap_or(DEFAULT_READ_LINES).min(BUDGET_SEARCH.max_lines)`；`BUDGET_SEARCH.max_lines = 4000`（:490）；CLI `read_tool.go:20-22` |
| `bash.minTimeoutMs` | `{1000, 1000, null}` | `{1000, null, 差异}` —— CLI 无下限钳制 | `bash_tool.go:294-301` 只有 `timeout > bashMaxTimeout`；host `tools/mod.rs:37` |
| `grep.maxHeadLimit` | 缺 | `{4000, 1000, 差异}` | `search_tool.go:229-233` vs `tools/mod.rs:1720-1725`（host 的钳制就在 `:1723` 的 `.min(BUDGET_SEARCH.max_lines)`，**不是**「完全不钳条数」） |
| `grep.searchMaxBytes` | 缺 | `{131072, null, 差异}` | `tools/mod.rs:1809` |
| `resultBudget.executorMaxBytes` | 缺 | `{null, 100000, 差异}` | `tool_executor.go:30` |

（`read` 的字节预算归到 `grep.searchMaxBytes` 一行——host 侧 Read 与 Grep 共用同一个 `BUDGET_SEARCH`，拆成两行会重复。）

### 3.3 `contracts/mode-tools.json`

```json
{
  "agent": ["Read", "Write", "Edit", "Bash", "Glob", "Grep"],
  "plan":  ["Read", "Glob", "Grep"],
  "goal":  ["Read", "Glob", "Grep", "Bash"],
  "allowedExtra": {
    "plan": ["BrowserPreview", "new_context"],
    "goal": ["BrowserPreview", "new_context"]
  }
}
```

**断言真值来源必须分开**（`contract_mode_allows` 只为 contract mode 定义，对 `agent` 用它会必红）：

- `contract_mode_allows(mode, tool)` 的行为（`desktop/crates/host-core/src/permissions.rs:170-176`）：`if mode == "goal" { goal_mode_allows } else { plan_mode_allows }` —— **任何非 `goal` 的值（包括 `"agent"`）都退化成 plan 的只读集**。所以 `contract_mode_allows("agent", "Write")` 返回 **false**，与夹具里 `agent` 含 `Write/Edit/Bash` 直接矛盾。`sessions.rs:36` 的 `is_contract_mode` 也只认 `plan | goal`。原稿写的「对 agent 三个档位逐一断言 `contract_mode_allows`」写完即红。
- 因此：
  - **Rust，plan / goal**：`contract_mode_allows(mode, tool)` 的真值集合 == `计划集 ∪ allowedExtra[mode]`；反向断言任何不在该集合里的工具（尤其 `Write`/`Edit`，以及 `plugin_*`）为 false。
  - **Rust，agent**：改用 `builtin_tool_defs()` 的 name 集合 == `agent`（已验证：`builtin_tool_defs()` 正好返回 Read/Glob/Grep/Write/Edit/Bash 六个）。并加一句注释说明「agent 不经过 contract 层，集合等于内置工具集」。
  - **`allowedExtra` 是必需的**：`plan_mode_allows` 显式放行 `BrowserPreview` 与 `new_context`（`permissions.rs:158`，注释说明它们是 sidecar/host 侧工具、不碰工作区），它们不在 `builtin_tool_defs()` 里，必须由夹具声明，否则 plan 的 true 集对不上。
- **Go（sidecar）**：断言 `hostToolNamesByMode` 与夹具的 `agent`/`plan`/`goal` 三键逐键相等（sidecar 表不含 `allowedExtra` —— 那两个名字不在 `tools.list` 目录里，sidecar 侧永远过滤不到它们，不需要也不该进表）。

### 3.4 `contracts/compaction-record.json`

```json
{ "fields": ["createdAt", "details", "firstKeptMessageId", "id", "modelId", "providerId", "retainedTail", "summary", "throughMessageId", "tokensBefore", "usage"],
  "hostOnly": ["usage"] }
```

- Rust：`serde_json::to_value(样本 CompactionRecord)` 的键集合 == `fields`。**注意样本必须把每个 `Option` 字段都填上**：`transcripts.rs:57-75` 的九个字段都带 `#[serde(default, skip_serializing_if = "Option::is_none")]`（`usage`、`retained_tail`、`details`、`provider_id`、`model_id`、`first_kept_message_id` 等），空 `None` 会直接从输出里消失，键集合只剩 4~5 个键，断言随机（取决于样本怎么构造）。两种写法二选一并在测试里写明：
  - 构造一个「全字段填满」的样本，断言键集合 == `fields`（顺带验证了 `camelCase` 重命名）；
  - 或者断言结构体字段名（`serde` 反射 / 手写 `const FIELDS: [&str; 11]`），再把「填满样本的序列化键集合 == fields」作为第二条断言，两条一起才能同时防「字段被删」与「改名忘了 `rename_all`」。
- Go（sidecar）：`compactionRecord` 序列化后的键集合 == `fields − hostOnly`（保留现有断言语义，只是数据来源换了）。`usage` 的 host-only 理由已写在 `compaction_record_test.go:29-31`：只有 provider 调用知道这个值，sidecar 宁可不写也不编一个零值。

### 3.5 `contracts/skill-limits.json`

```json
{
  "$comment": "authority: internal/runtime/skills.go::validateSkillName（agentskills.io 规范）",
  "fields": {
    "nameMax":             { "host": 120, "cli": 64, "unit": "host=chars/cli=bytes",
      "difference": { "reason": "CLI 在 64 字节处判非法跳过；桌面用 rune 计数 clip 到 120 并接受",
                      "decision": "decisions-log「2026-12-12 — Desktop↔CLI overlap audit」（desktop/docs/spec/08-meta/decisions-log.md:5006）" } },
    "namePattern":         { "host": null, "cli": "^[a-z0-9-]+$",
      "difference": { "reason": "桌面不做字符集校验，大写/下划线/中文名都能落盘",
                      "decision": "同上" } },
    "nameHyphenRules":     { "host": null, "cli": "no-leading/no-trailing/no-double-hyphen",
      "difference": { "reason": "桌面无连字符规则",
                      "decision": "同上" } },
    "descriptionRequired": { "host": false, "cli": true,
      "difference": { "reason": "CLI 缺 description 判非法跳过；桌面视为可选",
                      "decision": "同上" } },
    "descriptionMax":      { "host": 400, "cli": 1024, "unit": "host=chars/cli=bytes",
      "difference": { "reason": "桌面按 rune 截断到 400；CLI 按字节 1024 判非法",
                      "decision": "同上" } },
    "maxSkills":           { "host": 128, "cli": null,
      "difference": { "reason": "CLI 对目录内技能数无上限；桌面 registry 限 128 条",
                      "decision": "同上" } },
    "maxBytes":            { "host": 131072, "cli": null,
      "difference": { "reason": "桌面限制单个技能文档 128KiB（user_skills.rs:13 MAX_SKILL_BYTES）；CLI 无大小限制",
                      "decision": "同上" } }
  }
}
```

**这一域必须两侧都有断言**：Go 侧在 `internal/runtime/skills_contract_test.go` 断言 `maxSkillNameLength` / `maxSkillDescriptionLength` / `skillNamePattern` / 四条连字符规则与 `cli` 列相等，Rust 侧在 `contract_tests.rs` 断言 `MAX_NAME_CHARS` / `MAX_DESCRIPTION_CHARS` / `MAX_SKILLS` / `MAX_SKILL_BYTES` 与 `host` 列相等。缺任一侧，本夹具就只是文档：改 Go 的命名规则或改 Rust 的上限都不会变红，「双向钉住」对 C3 失效。

**C3 比原稿描述的更严重**，三处要点必须写进夹具与 W2-1：

1. **CLI 是四条规则，不只是长度**（`internal/runtime/skills.go:60-92`）：`len(name) > 64`（**字节**）、`^[a-z0-9-]+$` 字符集、不得以连字符开头/结尾、不得出现 `--`；`description` **必填**且 `len(description) > 1024`（字节）判非法。原稿 W2-1 的「加 name ≤ 64、desc ≤ 1024 的拒绝」只覆盖了 1/4，`My_Skill`、`Review`（大写）、`my--skill` 这类名字仍会「导入成功、CLI 不认」。
2. **桌面 `clip` 按 rune 计数**（`user_skills.rs:60-67` `trimmed.chars().count()`），CLI 按**字节**计数；中文名 40 个字 = 120 字节，桌面认为没超、CLI 在 64 字节处判非法。
3. **`import()` 是 `fs::copy` 原样拷贝**（`user_skills.rs:364-366`），落到 `~/.agents/skills/<id>.md` 的 frontmatter 连桌面自己的 clip 都不经过 —— 桌面记录里的 `name` 被 clip 过，磁盘文件没有。所以「桌面显示 120 字名字 → 实际文件里是原文」，两侧看到的根本不是同一个值。（仓库里现成的反例：`user_skills.rs:528-545` 的测试导入的 skill 名字就叫 `Review`，大写，CLI 必然跳过。）

这一域的价值是**把 C3 逼成一次明确的决策**：要么改数对齐，要么在 decisions-log 写清为什么允许两边不同（并让桌面导入路径按 CLI 口径校验，见 W2-1）。

### 3.6 需要新增/改动的文件

| 文件 | 动作 | 说明 |
|---|---|---|
| `contracts/*.json` | 新增 5 个 | 夹具 |
| `internal/contractspec/contractspec.go` | 新增 | `Load(name string) ([]byte, error)`：用 `runtime.Caller` 定位仓库根再拼 `contracts/<name>`（见下），根模块与 sidecar 都能 import（sidecar 已有 `replace ../..`）。**只允许 `_test.go` 引用**——产品路径（CLI 二进制、随包分发的 sidecar 可执行）不得 import，否则打包后运行时会去读一个不存在的 `contracts/` |
| `internal/agenttool/contract_test.go` | 改 | 删掉硬编码 `toolContracts`，改读夹具；保留 `TestReadOffsetIsZeroBased`；**保留对 `Skill`（`sidecarOwned`）的断言**（§3.1） |
| `internal/agenttool/budget_contract_test.go` | 新增 | 断言 Go 常量 == `cli`；断言差异有声明；至少覆盖 `readToolMaxLines`、`readToolMaxLineLen`、`searchDefaultHeadLimit`、`searchMaxResults`、`bashDefaultTimeout`、`bashMaxTimeout`、`bashMaxOutputBytes`、`toolResultMaxBytes` |
| `internal/runtime/skills_contract_test.go` | 新增 | 断言 `skills.go` 的四条命名规则 + 64/1024 与 `skill-limits.json` 的 `cli` 列相等；缺这条，C3 的 Go 侧无人守护（§3.5） |
| `desktop/sidecar/internal/runtime/compaction_record_test.go` | 改 | 键表改读夹具 |
| `desktop/sidecar/internal/runtime/tools_contract_test.go` | 新增 | 模式工具集 + `Skill` schema |
| `desktop/crates/host-core/src/contract_tests.rs` | 新增 | `#[cfg(test)]` 模块，`main.rs` 挂 `mod contract_tests;`（host-core 是 bin crate，无 lib 目标；`mod contract_tests;` 需带 `#[cfg(test)]` 否则 release 构建也会编进去）；承载工具参数面、预算、模式准入、技能上限四类断言（技能上限的 host 列见 §3.5） |
| `desktop/crates/host-core/src/tools/mod.rs` | 改 | 保留现有语义断言；参数面断言改为对照夹具 |
| `desktop/sidecar/internal/runtime/activity_test.go` | 改（PR 0） | 给 `:90` 的 `session.Running()` 断言加注释，写明「`agent_end` 到达时会话必须已空闲」这条契约，防止以后有人把顺序改回去；并补一条「收到 `agent_end` 后立刻发起下一轮 `prompt`」的回归测试（§5.1，现有断言抓不到「下一轮被收尾块取消 / 收不到自己的 `agent_end`」） |

Rust 侧用 `include_str!("../../../../contracts/tool-schemas.json")` 编译期嵌入，无需运行时路径解析（代价与缓解见 §2「位置取舍」）。`UPDATE_CONTRACTS=1` 的写回路径用 `env!("CARGO_MANIFEST_DIR")` 上溯四级，不要依赖 cwd —— `cargo test` 的 cwd 是 crate 根而非源文件目录。

**`internal/contractspec` 必须用 `runtime.Caller` 定位，不要 `os.Getwd()` 向上找**：`go test` 的 cwd 是包目录，向上找暂时能work，但编译成二进制后（sidecar 会被 `desktop/scripts/build-agent.mjs` 打成 `build/pi-go-desktop-agent` 并随安装包分发）cwd 是用户机器上任意目录，上溯必然失败。用 `runtime.Caller(0)` 拿源文件路径 → 上溯到仓库根 → 拼 `contracts/<name>`；再给一个 `CONTRACTS_DIR` 环境变量覆盖点，便于打包后把夹具随包发布。运行时读文件的失败要在测试里 fail fast 并打印解析到的路径（否则 CI 上只会看到「key 为空」这种二手错误）。

**为什么不做 Go/Rust 双端代码生成**：codegen 会引入一个必须维护的生成器 + 生成产物入库策略，收益只是省下 5 个小文件的读取代码；夹具 + 断言已经解决漂移问题，成本更低。

---

## 4. W2 残留收口（0.5 人日）

### W2-1 C3 技能口径（唯一需要产品决策的点）

事实：桌面「导入技能」是 `fs::copy` 原样拷贝进 `.agents/skills`（`user_skills.rs:364-366`，测试 `:529` 即此路径），`clip()` 按 rune 允许 120 字名称、且**不做字符集/连字符校验**；CLI 的 `validateSkillName`（`internal/runtime/skills.go:60-92`）有**四条**规则——按**字节** ≤64、`^[a-z0-9-]+$`、不得以连字符首尾、不得含 `--`，`description` 必填且按字节 ≤1024——违规判非法并在 `LoadSkillsDir` 里跳过该文件（`skills.go:204-244`，`parseErr` 在 :236 累积，不会拖垮整个目录，只累积成非致命 error）。**结果：导入成功、CLI 跳过。** 现成反例就在仓库里：`user_skills.rs:528-545` 的测试导入的 skill 名字是 `Review`（大写），CLI 必然跳过。

推荐处置（二选一，建议 ①）：

1. **桌面导入时按 CLI 口径校验**：在 `user_skills` 的 import/write 路径，按 `validateSkillName` 的**四条规则** + `validateSkillDescription`（必填、字节 1024）拒绝，而不是只加两个长度判断；拒绝时给一条 i18n 文案（8 语言）。改动约 40–60 行 + 文案。**另外要考虑**：正则 `^[a-z0-9-]+$` 会拒掉所有中文/大写名字，直接照搬会让现有用户导入流程大面积失败 —— 更稳的做法是**导入时把 name 规范化为 slug**（`slugify` 已存在于 `agent_capabilities.rs`，create 路径 `user_skills.rs:282` 就在用），并把规范化后的 frontmatter **重写**进目标文件（而不是 `fs::copy` 原样落盘），这样落地文件才和桌面记录一致、CLI 也认。要么就明确拒绝并给出可操作的文案（「名称只能用小写字母/数字/连字符，最多 64 字节」）。**无论选拒绝还是 slug 规范化**，`user_skills.rs` 现有的 `imports_one_file_into_the_selected_agents_directory`（`user_skills.rs:528-557`，断言落盘文件与源文件**字节相等**、名字为 `Review`）都必须同步改；采用规范化时只重写 frontmatter，正文必须逐字节保留。
2. **CLI 放宽到 120/400**：改两个常量，但会偏离 agentskills.io 规范且要放弃字符集校验，不建议。

无论选哪个，夹具里对应字段的 `difference` 与 decisions-log 都要写清。

### W2-2 纠正核查报告 §4.3

`docs/desktop-go-overlap-audit-fix-verification.md` 补一句：「4.3 复核为误判，`resolveAPIStyle`/`providerBaseURL` 在 `session.go:105-106,718` 与 `provider_test.go` 有调用点，保留」。

### W2-3 C4/C5 由夹具取代手抄

`hostToolNamesByMode` 与 `hostCompactionKeys` 不再单独维护注释性镜像 —— 测试改为读夹具（W1 已覆盖），代码本身不动。

---

## 5. W3 CI 接线（1.0 人日）

现状：根 `.github/workflows/ci.yml` 只有一个 `test` job，跑根模块的 `go build/vet/test -race ./...`，**没有 `working-directory`**，所以嵌套 module `desktop/sidecar` 完全不参与（`go list ./...` 在根下匹配不到任何 sidecar 包，已实测）。**14k 行 Go sidecar 与 61k 行 host-core 的测试在本仓库 CI 里都是零覆盖**（C2 + C6）。

原稿此处写「`cargo test -p host-core --locked` 已存在，夹具断言会被它覆盖，无需新增 job」——**这句在本仓库不成立**：GitHub 只读仓库根的 `.github/workflows/`，`desktop/.github/workflows/ci.yml`（`rust` job 所在，`:57-76`）在 monorepo 下不会被执行；它是上游 Pi-Desktop 的配置（`branches: [main]`；`if: github.repository == 'vastsa/PI-Desktop'` 那条守卫在 `mirror-to-cnb.yml`，`ci.yml` 本身没有仓库守卫）。根仓库的 `release.yml` 也只有 GoReleaser、没有 cargo。**若不补 rust job，PR 4 的夹具断言永远不跑，验收第 2 条的漂移演练只在本地生效。**

### 5.1 为什么 sidecar job 必须先不带 `-race`

实测（§1.4）`go test -race ./...` 在 `desktop/sidecar` 上已经失败。根因是一处既有的顺序缺陷，与契约夹具无关：

- `internal/runtime/loop.go:206` 的 `finish()` 会把 `agentcore.AgentEndEvent` 推上 stream；
- `desktop/sidecar/internal/runtime/events.go:342-349` 的 `emitAgentEnd()` **先 `m.emit(AgentEndEvent)`，后 `m.session.markAgentEnded()`**；
- 因此 `mapper.handle` 收到 `AgentEndEvent` 时，协议事件 `agent_end` 已经发给消费者，而 `s.running` 要到 `consume()` 的收尾块（`desktop/sidecar/internal/runtime/session.go:356-370`，其中 `s.running = false` 在 :363）才置假；
- `session.go:372-375` 的注释正是该修复的意图（「agent_end is the last event a consumer sees, so the session must already read idle when it arrives」），但只在收尾块末尾的 `if !s.ended() { mapper.emitAgentEnd() }` 路径成立；**走 loop 内 `AgentEndEvent` 分支时这条不变式是破的**。

所以 `agent_end` 总是先于「会话空闲」被观察到，`activity_test.go:90` 的 `if session.Running()` 只是在这个窗口里调度时红、时绿（单独跑该测试 5/5 通过，整包 `-race` 约 1/5 红）。**这不是测试写错了，是生产语义漏了**：`Running()` 是互斥位，`internal/runtime/runtime.go:131`（rebuild）与 `runtime.go:173`（`RuntimeFor`，即 `agent.prompt` 入口）都靠它返回 `jsonrpc.AppError("AGENT_BUSY", "session already has an active turn")` —— 收到 `agent_end` 就立刻发起下一轮 `agent.prompt` 的消费者会撞上这个窗口，表现为间歇性 `AGENT_BUSY`（前端 `events-slice.ts:293` 在 `agent_end` 后调用的 `refreshQueuedPrompts` 只重列队列、不直接发 prompt，所以生产触发概率低；但任何 RPC 客户端、队列泵与测试都可以立刻开下一轮，§5.1 的修复必须按「会立刻开下一轮」来设计）。

**处置（原稿「把 `session.go:356-370` 抽成 `endTurn()`、收尾块再调一次即幂等」不成立，按字面实现会换来一个更难复现的缺陷）**：`Prompt`（`session.go:288-313`）只凭 `s.running` 放行，并会覆写 `s.cancel` / `currentTurn`，同时把 `agentEnded` 复位为 false。一旦 emit 前清掉 `running`，消费者就能立刻开下一轮；旧 `consume` 的收尾块随后会：① 调用**新一轮**的 `s.cancel`，把刚开的回合取消；② 清掉新一轮的 `running` / `currentTurn`；③ 因为 `agentEnded` 已被 `Prompt` 复位，`session.go:375` 的 `if !s.ended()` 判定为真，旧回合**再发一次 `agent_end`**。所以收尾块必须以回合身份守卫，二选一：

1. **收尾块统一发 `agent_end`（改动更小，已采纳）**：`AgentEndEvent` 分支只关流式行（保留现有 `if m.messageOpen { m.finishAborted() }` 与 `clearActivitySilently()`），不调 `emitAgentEnd()`；由 `consume` 收尾在复位状态的**同一次持锁期间**发（`session.emitAgentEndLocked`）——「已空闲」与「尚未开始下一轮」由此成为同一瞬间，unlock 后再 emit 的窗口也不存在。顺序不变、不新增第二个复位点，也不需要任何幂等约定。
2. **保留 emit 分支、只提前置空闲**：提前的只允许是 `running` / `currentTurn`；`s.cancel` 必须**快照成本地变量**（不可读 `s.cancel`，它可能已指向新一轮）并在复位后调用；收尾块其余动作全部加 `s.currentTurn == turnID` 守卫；`agent_end` 是否已发用 turn 级标志判断，不能用会被 `Prompt` 复位的 `agentEnded`。

无论选哪种，PR 0 都要补一条回归测试：收到 `agent_end` 后**立刻**发起下一轮 `prompt`，断言新一轮不被取消、且能收到属于它自己的 `agent_end`（现有 `activity_test.go` 只观察空闲位，抓不到上面三种回归）。PR 0 合入后 `-race` 才能挂门禁。

### 5.2 要加的两个 job

`.github/workflows/ci.yml` 增加 `sidecar` 与 `rust` 两个 job：

```yaml
  sidecar:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with: { go-version: stable }
      - name: Build & test sidecar (separate module)
        working-directory: desktop/sidecar
        run: |
          go build ./...
          go vet ./...
          go test ./...
          # 以下一行在 PR 0（§7）合入后再启用：
          # go test -race ./...

  rust:
    runs-on: ubuntu-latest
    timeout-minutes: 30
    steps:
      - uses: actions/checkout@v4
      - uses: dtolnay/rust-toolchain@stable
      - uses: Swatinem/rust-cache@v2
        with: { workspaces: "./desktop -> target" }
      - name: Test host-core (contract fixtures)
        working-directory: desktop
        run: cargo test -p host-core --locked
```

关于 `rust` job 的四点注意：

- **不要照抄 `desktop/.github/workflows/ci.yml:57-76`**：那份跑 `cargo clippy --workspace --all-targets --all-features` + `cargo fmt --all`，会把 `apps/desktop-tauri/src-tauri` 的整个 Tauri 壳拖进来（ubuntu 需 webkit 系统依赖、30 min timeout）。本轮只要 `-p host-core`，这也正好是 `desktop/crates/host-core/src/contract_tests.rs` 所在的 crate（host-core 是 bin crate、无 lib 目标，所以 `cargo test -p host-core` 会以 `--bin` 方式跑其 `#[cfg(test)]`）。
- `working-directory: desktop` 是必须的 —— `Cargo.toml` 工作区根在 `desktop/`。
- 实测耗时参考：本机 `cargo test -p host-core --locked` 499 passed / 53 s（有缓存的情况下）。冷缓存首次编译会久一些，所以上面给了 `timeout-minutes: 30`（对齐 `desktop/.github/workflows/ci.yml` 里 rust job 的 30 min）。
- **host-core 可脱离 Tauri 独立构建**：其 `Cargo.toml` 只依赖 anyhow / serde / rusqlite（bundled）/ aes-gcm 等，无 `tauri`、无 `webkit2gtk`，ubuntu-latest 自带 cc 即可，不需要额外系统库；已实测 `cargo test -p host-core --locked` 499 passed。

PR 0 合入时把 sidecar job 的最后一行解注释。切记**不要**在 PR 0 之前就把 `-race` 写进 yml：门禁会以约 1/5 概率红，且红的原因与夹具无关，会被误判为「新夹具的锅」。

至于「workflow 落在哪个仓库」这个悬留项，答案已明确：**只加根仓库的**；`desktop/.github/workflows/` 那三份是上游遗产，本 monorepo 不生效（C6）。

---

## 6. W4 decisions-log 补记（0.5 人日）

`desktop/docs/spec/08-meta/decisions-log.md` 与 `desktop/docs/zh-CN/spec/08-meta/decisions-log.md` 各补 3 条（**写在已有的 2026-12-12 条目之后的新起一节，不要塞进旧条目**，否则夹具里 `decision` 的行号引用会立刻失效）：

- **契约夹具入库**：五个域的权威方向与差异显式化规则（引 `contracts/README.md`）、`contracts/` 在仓库根导致的编译期跨树依赖（§2「位置取舍」）、生成器只改写 host 派生字段而 `cliExtras`/`difference` 等手工键原样保留（§2.2）。
- **技能上限差异**：C3 的决策结论 + 导入校验口径（W2-1 的选择，含「是否把 name 规范化成 slug」这个子决定）。
- **Edit hashline**：重申审计 4.4 的豁免，并写明「CLI 侧的兼容工具是独立项目，未排期」。

另外注意 `desktop/AGENTS.md §1` 要求**仓库文档、代码、标识符、注释、commit 用英文**；中文只出现在 `desktop/docs/zh-CN/**` 的那一份。所以英文那份 decisions-log 与实际代码注释写英文，中文只写 zh-CN 版。

---

## 7. 实施顺序与 PR 拆分

| # | PR | 内容 | 人日 |
|---|---|---|---|
| 0 | `fix(sidecar): reset turn state before emitting agent_end` | `events.go` + `session.go`（按 §5.1 的写法一实现：复位与 emit 同锁）+ `activity_test.go` 的顺序契约注释与「`agent_end` 后立刻开下一轮」回归测试；前置，见 §5.1 | 0.3 |
| 1 | `chore(contracts): add contracts/ fixtures and the contractspec reader` | 5 个 JSON + `internal/contractspec` + `contracts/README.md`（含「desktop 不可脱离仓库根构建」的说明） | 0.5 |
| 2 | `test(contracts): read tool/budget/skill contracts from fixtures` | `contract_test.go` 改写（含 `Skill` 的 `assertedBy` 断言）+ `budget_contract_test.go` + `internal/runtime/skills_contract_test.go` | 0.5 |
| 3 | `test(sidecar): read mode tool set and compaction record from fixtures` | 2 个 test 文件 | 0.5 |
| 4 | `test(host-core): assert builtin_tool_defs / budgets / contract_mode_allows against fixtures` | `contract_tests.rs`（agent 用 `builtin_tool_defs()`，plan/goal 用 `contract_mode_allows`，见 §3.3）+ `tools/mod.rs` 调整 | 1.0 |
| 5 | `ci: add sidecar module and host-core rust jobs` | `.github/workflows/ci.yml`（`sidecar` + `rust` 两 job，见 §5.2） | 1.0 |
| 6 | `fix(skills): validate imported skills with the CLI rules + decisions-log` | `user_skills.rs`（四条规则或 slug 规范化）+ 8 语言文案 + 双份 decisions-log + 纠正 4.3 | 1.0 |

PR 1 可先合；PR 2–4 必须一起合（夹具一旦入库，两侧断言要同步到位，否则中间态必红）。PR 6 独立，可并行。**PR 0 是 PR 5 的前置**：它不依赖任何夹具，可最先合；PR 5 里 `-race` 那一行要等 PR 0 落地后解注释（§5.2）。**PR 5 的 `rust` job 是 PR 4 断言真正生效的前提**（C6）。

PR 6 与 PR 0 都会改 `desktop/` 下的代码，按 `desktop/AGENTS.md §1`，commit message 与代码注释用英文（上表标题已按此写）；PR 1–5 主要动根 Go 侧，标题沿用仓库根既有的英文 `type(scope): summary` 风格（见 `git log`）。

---

## 8. 验收标准

1. `contracts/` 五个文件存在；`go test ./internal/agenttool/...`、`cd desktop/sidecar && go test ./...`、`cargo test -p host-core --locked` 全绿。**并且在 PR 0 合入后，`cd desktop/sidecar && go test -race ./...` 也是绿的**（当前实测是红的，见 §1.4）。
2. **漂移演练**（写进 PR 描述，人工做一次后回滚）：
   - 给 Rust 的 `Grep` 加一个参数 → `cargo test -p host-core contract` 失败；
   - 把夹具 `cliExtras` 改掉但不改 Go → `go test ./internal/agenttool` 失败。
3. 夹具中每个 `host != cli` 的字段都有 `difference{reason,decision}`；`decision` 写成「标题 + 文件:行」，机检只断言该标题子串在 decisions-log 中存在——行号仅作定位提示、不参与断言（否则条目之上任何插入都会让门禁无故变红，§3.1）。
4. CI 里 `sidecar` 与 `rust` 两个 job 都实际执行并通过（不是只加了 yml）；`-race` 在 PR 0 之后启用并通过；`rust` job 的日志里能看到 `contract` 断言确实跑了（host-core 是无 lib 的 bin crate，别只看 job 绿）。
5. 除下列路径外无代码改动（符合桌面 `AGENTS.md §2` 行为不变约束）：
   - `contracts/`（含 `contracts/README.md`）、`internal/contractspec/`
   - 测试文件（`contract_test.go`、`budget_contract_test.go`、`internal/runtime/skills_contract_test.go`、sidecar 两个新测试、`desktop/crates/host-core/src/contract_tests.rs`、`activity_test.go` 的顺序契约注释与「`agent_end` 后立刻开下一轮」回归测试）
   - `.github/workflows/ci.yml`
   - `desktop/docs/**` 与 `desktop/docs/zh-CN/**` 下的 decisions-log、以及核查报告 §4.3 的纠正
   - **`desktop/sidecar/internal/runtime/events.go`、`desktop/sidecar/internal/runtime/session.go`（PR 0 的竞态修复，见 §5.1）**
   - `desktop/crates/host-core/src/user_skills.rs`（W2-1 的导入校验）
   - **`desktop/packages/i18n/src/locales/{de,en,es,fr,ko,tr,zh-CN,zh-TW}/`（W2-1 的 8 语言文案，共 8 个文件）**
   - `desktop/AGENTS.md` 或 `desktop/README`（若采纳 §2「位置取舍」的缓解措施，加一句「desktop 不可脱离仓库根构建」）
6. W2-1 的决策落到 decisions-log 中英双份。

---

## 9. 不做的事与淘汰的替代方案

| 替代方案 | 为什么不做 |
|---|---|
| 用 `mygo` 重写桌面壳 | 6–8 周；`mygo` 仍是 v1.0.0-beta.13；内嵌浏览器（child webview）与 Node 插件宿主无等价物 |
| 让 host-core 代理 Go 侧工具（权威搬到 Go） | 权限层、hashline、沙箱、spill 都在 Rust（`desktop/crates/host-core/src/tools/` 共 7,764 行，其中 hashline 1,971 行），搬迁是重写而非搬运 |
| Go/Rust 双端 codegen | 生成器与产物管理成本高于 5 个夹具文件的读取成本 |
| 只加 CI 不做夹具 | 现有「手抄镜像」测试正是漏掉漂移的原因；夹具是唯一能双向变红的手段 |
| 把 `sidecar` 并回根 Go 模块 | 可行但会改变发布/构建单元（`desktop/scripts/build-agent.mjs` 依赖独立 module），收益与风险不成比例 |
| 移植 Edit hashline 到 Go | 1971 行 Rust（`hashline/`: apply 765 + parse 445 + store 336 + tag 257 + mod 168）↔ 373 行 Go（`internal/agenttool/edit_tool.go`）；独立立项（约 1.5–2 周），**不阻塞本轮**；若要做，建议加 `EditHashline` 别名工具而非替换现有 `edit` |

---

## 10. 附：本次不需要动的东西

- 前端 237 文件 / 63,427 行（`apps/`）、`packages/` 348 文件 / 84,233 行：零改动。
- `host-core` 61,138 行、`src-tauri` 34,401 行：除一个 `#[cfg(test)]` 模块外零改动。
- 进程模型（宿主 → sidecar 双向 JSON-RPC、`pi_desktop_invoke` 单命令）：冻结，不变。
- 已声明的产品面差异（Plan/Goal 状态机、定时任务模型、Bash 输出预算、记忆双轨、会话不互通、shell 默认档）：维持现状，仅被夹具固化为数据。
- **`desktop/.github/workflows/` 三份上游 workflow**：不动（本 monorepo 不执行它们，见 C6），只在根 `.github/workflows/ci.yml` 加 job。
- **审计报告与核查报告正文**：不动，只在核查报告的 4.3 处补一句更正（W2-2）。
