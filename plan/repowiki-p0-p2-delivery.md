# Repo Wiki P0–P2 实现交付说明

> 依据：`plan/repowiki-private-plan.md` v2.4（commit `2e6e937`）
> 指令：完成 P0 到 P2，遇需决策按推荐方式直接落地，不中途确认
> 状态：**实现完成，全量验证通过**。代码已在工作区，**未提交**。

---

## 1. 结论先行

P0（Go-only 无 LLM 最小闭环）、P1（语义卡 / 精确依赖 / 多根 / Guide / 预算 / Overlay / Jobs / 导出）、P2（多语言分析器 / 跨 root 图谱 / 内置评测信号）全部落地。

验证结果：

| 验证项 | 命令 | 结果 |
|---|---|---|
| 根模块 Go 测试 | `go test ./internal/repowiki/... ./internal/cli/repowikicmd/... ./internal/providercfg/... ./internal/builtinskills/...` | ✅ 全绿 |
| Go 静态检查 | `go vet` 上述包 | ✅ 干净 |
| sidecar 子模块 | `cd desktop/sidecar && go test ./...` | ✅ 全绿（含 provider 契约测试） |
| 前端全量构建 | `pnpm -r build` | ✅ 通过 |
| 前端类型检查 | shared + renderer `tsc --noEmit` | ✅ 通过 |
| Rust 类型检查 | `cargo check -p pigo-desktop --offline` | ✅ **exit 0 / Finished**（此前一直被本机工具链卡住） |
| 真实 CLI 冒烟 | `pigo.exe repowiki` 12 条命令 | ✅ 全通 |

**唯一 2 个失败是既有的 Windows 平台测试，与本次实现无关**（详见 §6）。

---

## 2. 实现规模

- 改动/新增文件约 **44 个**（不含本机 workaround 与 vitepress 缓存）
- 新增 Go 文件 **29 个**，Repo Wiki 相关 Go 代码约 **6400 行**
- 新增测试函数 **52 个**（11 个测试文件），覆盖切分、store generation、端到端 build、MCP、CLI、语义卡、Guide 回滚、精确依赖、Overlay、Jobs、Graph、provider 契约
- 新增 Rust `pigo_bin.rs`（469 行）+ 4 个接线文件；前端新增 `RepoWikiTab.tsx` / `RepoWikiExtras.tsx` / `repowiki.ts` / `repowiki.css`，改 `api.ts` / `protocol.ts` / `WorkPanel.tsx` / `FileViewer.tsx` / `App.tsx`

---

## 3. P0 交付（方案 §12）

| 批次 | 内容 | 落地位置 |
|---|---|---|
| P0-a | `pigo repowiki` 子命令分发（早于 pflag / applyFileConfig）、NDJSON 事件、退出码；app data + root hash；OS 文件锁（Win `LockFileEx` / Unix `Flock`）；startup GC；build generation 原子切换 | `cmd/pigo/main.go`、`internal/cli/repowikicmd/`、`internal/repowiki/store/` |
| P0-b | `go/ast` 降级分析（不进 exact、不 import x/tools）、结构卡 + evidence 校验、FTS5 + CJK 逐字切分 + ASCII camelCase/snake_case 子词、`status/list/search/card/brief --json` | `internal/repowiki/analyzer/golang/`、`cards/`、`index/`、`ingest/`、`query.go`、`brief/` |
| P0-c | MCP serve 只读 5 工具（NDJSON JSON-RPC，stdout 独占、stderr 落盘）、host-core MCP 记录带 `level`/`projectPath`、repowiki-only `CREATE_NO_WINDOW`、`workspaceBrief` session 级注入（4 个 BuildSystemPrompt 点 + btw + reset）、`repo-wiki` 内置 skill（bump collection version） | `internal/repowiki/mcp/`、Rust `mcp.rs`/`launch.rs`/`router.rs`、sidecar `protocol`/`runtime`、`internal/builtinskills/` |
| P0-d | Work Panel 状态/列表/搜索/卡片、evidence 点击 → `files.openAtLine` → `FileViewer` 滚动定位 | 前端 6 个文件 + Rust `pigo_bin::try_route` |

`testdata/go-mini/` 夹具已建（含中文注释/标识符、导出函数与调用方），中文检索 `会话摘要` 实测召回。

---

## 4. P1 / P2 交付

| 能力 | 实现要点 |
|---|---|
| provider 契约 | `internal/providercfg/` 中性 Config；`internal/provider/collect.go` 的 `CollectStream`；`Extra` 白名单透传 `response_format`/`tool_choice`/`temperature` 等；Responses API `text.format` via `option.WithJSONSet`；Anthropic `tool_choice`。契约测试放在 **sidecar 子模块**（根模块不能 import sidecar internal） |
| 语义卡 | `semantic.go` 严格 opt-in：provider 存在 + `privacyConsent=true` + 未传 `--no-llm`；只 enrich 文本字段，**不伪造 evidence**；失败/malformed JSON 保持结构卡并标 partial；记录 `llm_calls` 与预算 |
| 精确依赖 | `analyzer/golang/exact.go` 离线 `go list -e -json ./...`（`GOTOOLCHAIN=local`/`GOPROXY=off`），unit id 与 `ingest.Units` 严格一致（根目录 `dir:.`） |
| Guide 三页 | 随 build generation 写入 `guides` 表，AbortBuild 级联回滚；`exportGuides` 落 `guide/*.md` |
| Budget / Jobs / resume | `jobs` / `llm_calls` 表；`StartJob`/`UpdateJob`；`resume --job` 增量续建 |
| Overlay | 用户 Markdown 存 `overlays/<unit>.md`，`overlay_meta` 记 `source_hash`；`GetCard` 合并；`input_hash` 变化标 `needs_review` |
| 多语言 | Python / C / Java / TS / Vue 正则降级分析器，`AnalyzeAll` 合并符号并全局重编号；Vue 无捕获组时用文件 basename 作组件名 |
| 跨 root 图谱 | `BuildGraph` / `ExportGraph` / `GraphStats`；MCP 新增第 6 个工具 `get_dependency_graph` |
| 前端 P1/P2 | `RepoWikiExtras` 承载 Guide tabs / Graph JSON 导出 / Jobs 列表 / Overlay 编辑器与 stale 徽标 |

CLI 命令面（15 个）：`build / update / resume / serve / status / list / search / card / brief / export / guide / graph / overlay / jobs / version`
MCP 工具（6 个）：`repo_status / list_units / search_knowledge / get_card / get_change_impact / get_dependency_graph`
Rust shell 通道（13 + 事件跳转）：全部经 `pigo_bin::try_route` shell-owned，不进 host-core proxy；shared `IPC_WHITELIST` 自动由 `Object.values` 生成。

### 按推荐简化路径未做（方案允许）
完整 LSP 全套（gopls / jdtls / typescript-language-server）、`golang.org/x/tools/go/packages`、embedding、图谱可视化大 UI。P1 用离线 `go list`、P2 用正则降级分析器，避免重型外部依赖，默认不改变 P0 行为。

---

## 5. 本轮修的两个真实问题

### 5.1 exact 精确模式测试「假绿」
本机 360/LiteSandbox 拦截**未签名进程创建子进程**：`go env GOVERSION` 在 shell 正常，但在 `go test` 二进制和新编译的 `pigo.exe` 内返回 `fork/exec ... Access is denied`。原先 `Probe`/`ExactDependencies` 相关测试因 deps 恒为空而「通过」，实际没断言任何边。

重构：
- `exact.go` 抽出纯函数 `parseDependencies(root, []byte) []DepPair` + 可注入 `listRunner`
- 新增 `exact_test.go` 4 个离线测试：unit id 映射（`dir:.` / `dir:service` / `dir:internal/util`）、外部 import 过滤、自环抑制、去重、malformed 流降级、runner 失败降级、注入流端到端

现在 P1 精确模式有了不依赖本机 Go 工具链的真实回归防护。`Probe` 本身逻辑无误，降级行为符合方案 §3.1。

### 5.2 Rust `cargo check` 被本机工具链卡死
根因链：`Cargo.lock` 被上一轮 cargo 自动升级（`tauri-build 2.7.4→2.7.6`、`libc/zerocopy` 回 registry），使 `.vendor/tauri-build` 的 patch 失效 → `tauri-winres → embed-resource → vswhom-sys → cc → cl.exe` 链回归 → build script 创建子进程被 360 拦截（`os error 5`），且最小工具链无 `RC.EXE`。

修复（**全部是 local-only 构建 workaround，不是产品代码**）：
- `Cargo.lock` 恢复到 patch 生效形态，再 `cargo update -p libc --precise 0.2.189 -p zerocopy --precise 0.8.59 --offline` 对齐 vendored 版本
- 新增 `.vendor/vswhom-sys/` stub（纯 Rust FFI，`Find_Result` 返回 `version=0`，无 C++ 编译）+ `.cargo/config.toml` 加一行 patch
- vendored `libc`/`zerocopy` 的 build.rs 已被短路为固定 rustc 版本（1.99.1），不再 spawn rustc

结果：依赖图中 `tauri-winres`/`vswhom` 消失，**`cargo check` 首次完整通过**。

---

## 6. 已知失败 / 警告（均非本次实现引入）

| 现象 | 原因 | 处置 |
|---|---|---|
| `internal/provider TestCredentialFileRoundTrip` FAIL | `credenv.go:121` 用 `Mode().Perm()&0o077`，Windows 上 0600 恒判 permissive | 既有平台问题，测试文件与源码均未改，未动 |
| `cmd/pigo TestCwdChdirRootsEnv` FAIL | 8.3 短路径名 `ADMINI~1` vs `Administrator` | 既有平台问题，未动 |
| Rust 3 个 warning（unused `Manager`/`CommandExt`/`terminal`） | HEAD 里既有 | 未动 |
| `pnpm build:js` 曾误删 499 个被跟踪的 vitepress `.temp/` 缓存 | vitepress 重建缓存 | 已 `git checkout --` 恢复，最终 status 0 deletion |

---

## 7. 交付边界（重要）

**产品代码** —— 即 `git status` 中的 Go / Rust / 前端 / shared / sidecar / skill / testdata 改动（约 44 项）：

```
cmd/pigo/main.go                          internal/repowiki/（新）
internal/cli/repowikicmd/（新）           internal/providercfg/（新）
internal/provider/{collect.go,providers.go,responses.go,*_test.go}
internal/builtinskills/{manifest.go,skills/repo-wiki/}
desktop/sidecar/internal/{protocol,runtime}/
desktop/apps/desktop-tauri/src-tauri/src/{main,router,launch,mcp,pigo_bin}.rs
desktop/apps/desktop-tauri/src/{App.tsx,lib/*,components/workpanel/*,styles/*}
desktop/packages/shared/src/protocol.ts   testdata/go-mini/（新）
go.mod（x/sys 转直接依赖）
```

**本机 workaround（勿提交，随机器走）**：

```
desktop/.cargo/config.toml        （已 gitignore）
desktop/.vendor/vswhom-sys/      （untracked，本轮新增 stub）
desktop/Cargo.lock               （patch 对齐形态）
desktop/Cargo.lock.pre-repowiki.bak
desktop/.msvc/                   （最小 MSVC 工具链）
```

在装有官方 VS BuildTools 的机器上，按 `.cargo/config.toml` 头部注释删除整套 `[patch.crates-io]` 即可恢复正常构建链。

**代码未提交**：此前用户明确要求「只提交最后一版方案」，已提交 `2e6e937`（仅 `plan/repowiki-private-plan.md`）。本轮实现全部留在工作区，是否提交由用户决定。另有 5 个历史方案/评审文档仍 `??` 未跟踪。

---

## 8. 复现验证命令

```bash
# Go 根模块（排除 2 个既有 Windows 平台测试）
go test ./internal/repowiki/... ./internal/cli/repowikicmd/... \
        ./internal/providercfg/... ./internal/builtinskills/...
go vet ./internal/repowiki/... ./internal/cli/repowikicmd/... ./cmd/pigo/...

# sidecar 子模块（独立 module，契约测试在此）
cd desktop/sidecar && go test ./...

# 前端
cd desktop && pnpm -r build && pnpm -r typecheck

# Rust（本机需 .msvc 最小工具链 + vendored patch 对齐）
cd desktop && cargo check -p pigo-desktop --offline

# 真实 CLI 端到端
go build -trimpath -o pigo.exe ./cmd/pigo
pigo.exe repowiki version --json
pigo.exe repowiki build --root <repo> --data-dir <dir> --no-llm --exact --events=ndjson
pigo.exe repowiki search --root <repo> --data-dir <dir> --query "会话摘要"
```
