# Repo Wiki 可视化闭环交付说明

> 触发：「到目前为止，只有 repowiki 命令行可用，接下来完成可视化操作」
> 状态：**已完成（11-29 22:05 修订）**。可视化界面已可实际操作；安装包打进旧主程序、以及面板 `null.length` 崩溃两个问题均已修复，见 **§7**。
> 日期：2026-11-29

---

## 1. 结论先行（根因）

**不是 UI 代码没写，而是桌面程序从未重新构建。**

| 证据 | 结果 |
|---|---|
| 正在运行的 `D:\pigo-desktop\pigo-desktop.exe`（11-26 14:52） | 二进制内 `pi-desktop/repowiki/status`、`pi-desktop/repowiki/graph`、`workspaceBrief` **全部 ABSENT** |
| `desktop/dist/pigo.exe`（11-26 14:47） | `repowiki version --json` 直接打印 pflag usage，**不认识 `repowiki` 子命令** |
| 源码 | `RepoWikiTab` / `RepoWikiExtras` / `pigo_bin.rs` / `workspaceBrief` 均已存在（11-29 新文件） |

所以你只能靠源码或临时编译的 `pigo.exe` 用命令行；界面跑的是旧二进制，所有 `pi-desktop/repowiki/*` 通道都会被 generic proxy 转发给 host-core 并报错。

**本次把代码变成了能跑的程序**：全量重建 + 一键入口 + 真正的图可视化 + 修掉一个会让图永远没有跨 root 连线的后端 bug。

---

## 2. 本次改动

### 2.1 可视化入口（一键可达）

| 文件 | 改动 |
|---|---|
| `desktop/apps/desktop-tauri/src/components/ConversationTopbar.tsx` | 顶部工具栏新增书本图标按钮，点击 `openWorkPanelTab(repoWikiWorkPanelTab())` 直接打开面板；沿用 `handleOpenWorkspaceFiles` 的无会话时先 `newSession()` 模式 |

此前 Repo Wiki 只藏在 Work Panel 的 `+` launcher 里，用户需要先开面板再找工具；现在从顶栏一步到位。已确认 `openWorkPanelTab` 会置 `workPanelOpen: true`，`useAppShellRuntime` 的呈现 effect 会同步 `presentedWorkPanelOpen`。

### 2.2 真正的图可视化（新增）

| 文件 | 内容 |
|---|---|
| `.../workpanel/RepoWikiGraphView.tsx`（新建） | 纯 SVG 依赖图，无第三方图表库。按 unit 路径深度分列（x）、root 分组分行（y）的确定性布局；三类边：`imports` 实线、`shared_file` 虚线、目录层级 `tree` 点线；hover 高亮相连边、点击节点打开对应结构卡、0.5×–2× 缩放、图例、最多 120 节点截断提示 |
| `.../workpanel/RepoWikiExtras.tsx` | 默认展开（原来要点 `<details>` 才显示）；接入 `RepoWikiGraphView`；Guide 从 `<pre>` 原始 Markdown 改为复用项目 `Markdown` 组件渲染；新增 `onSelectUnit` 回调 |
| `.../workpanel/RepoWikiTab.tsx` | 传入 `onSelectUnit={(unit) => openCard(unit)}`，打通「图节点 → 卡片详情」 |
| `.../styles/repowiki.css` | 新增 `.rwg*` 全套样式；用 `currentColor` + 半透明配色 + `--ds-*` 变量，浅色/深色主题均可读 |

**关键设计**：即使构建时 Go 工具链不可用（`imports` 边为 0），图也会从 `dir:a/b` 的 unit id 派生目录层级边，保证界面始终有结构可看，而不是一片孤立点。

### 2.3 后端真实 bug 修复

`internal/repowiki/enrich.go`：`card_snippets.card_id` 是 `card:dir:x`，而图节点 id 是 `<rootHash>::dir:x`。原代码直接拼 `roothash + "::" + card_id`，导致 `shared_file` 边端点变成 `roothash::card:dir:x`，**永远匹配不到任何节点**，跨 root 图恒为空。

修复：`strings.TrimPrefix(cardID, "card:")` 后再拼节点 id。

新增回归测试 `TestGraphSharedFileEdgesResolveToNodes`（`internal/repowiki/p1p2_test.go`）：复制 go-mini 到两个 root 分别构建，断言产生 `shared_file` 边、且所有边端点都能在 `nodes` 中解析、不含 `card:` 前缀；`TestBuildGraphAndExport` 也加了边端点有效性断言。

### 2.4 链路核对（静态验证）

`图节点 unitId` → `openCard(unit)` → `api.repowikiCard({roots, unit})` → Rust `query()` 加 `--unit` → Go `cmdCard` → `GetCard()` 同时按 `id = "card:"+key` 与 `unit_id = unitKey` 查询 → 命中。链路完整。

---

## 3. 全量重建产物

构建前删除了过期 `apps/desktop-tauri/dist/`（脚本「产物存在则跳过」会打进旧前端），并确认 sidecar 产物为空从而强制重建。

| 产物 | 时间 | 校验 |
|---|---|---|
| `desktop/dist/pigo.exe` | 11-29 07:56 | `repowiki version --json` ✅ |
| `desktop/sidecar/build/pi-go-desktop-agent.exe` | 11-29 07:58 | 22.9 MB，含 `workspaceBrief` |
| `desktop/target/release/pi-desktop-host-core.exe` | 11-29 07:58 | ✅ |
| `desktop/target/release/pigo-desktop.exe` | 11-29 08:04 | 含 `pi-desktop/repowiki/status`、`/graph`、`workspaceBrief`；RT_MANIFEST + icon `HAS resource` |
| `desktop/apps/desktop-tauri/dist/` | 11-29 07:59 | 含 `Unit dependency graph` / `Open Repo Wiki` / `rwg-edge` |
| **`desktop/target/release/bundle/nsis/pigo-desktop_0.15.0_x64-setup.exe`** | **11-29 22:01（§7 重打）** | **47,545,794 B；包内主 exe 已验证含 repowiki 通道** |
| **`D:\pigo-desktop-visual\`** | 11-29 08:05（21:59 换 `pigo.exe`） | **免安装便携目录，全套就绪** |

`installer.nsi` 已核对：`File /oname=pigo.exe`、`bin\pi-go-desktop-agent.exe`、`bin\pi-desktop-host-core.exe`，卸载段含 `Delete "$INSTDIR\pigo.exe"`。

> ⚠️ **本节记录的 08:07 安装包不可用**（打进了 11-26 旧主程序）。根因与修复见 **§7**，请以 22:01 重打的版本为准。

---

## 4. 验证结果

| 项 | 结果 |
|---|---|
| Go 全量测试（含新增跨 root 图测试） | ✅ 全绿 |
| `go vet` / shared + renderer `tsc --noEmit` | ✅ 通过 |
| 新 `pigo-desktop.exe` 含 Repo Wiki 通道 | ✅ FOUND |
| 新 `pigo.exe` 正式 CLI 冒烟（version / build / status / list / 中文检索 / guide / graph / jobs / overlay） | ✅ 9 条全通 |
| 工作区只读（build 不改仓库文件） | ✅ |
| 便携 exe 与打包源 exe 的 Windows 资源注入 | ✅ `HAS resource` |
| 前端 dist 含新 UI 代码 | ✅ |

---

## 5. 怎么运行（两步）

> ⚠️ **必须先完全退出当前正在运行的 `pigo-desktop`**（含托盘图标，任务管理器确认 `pigo-desktop.exe` / `pigo.exe` / `pi-desktop-host-core.exe` 都已结束）。项目启用了 `tauri-plugin-single-instance`，不关旧进程的话，双击新 exe 会被转发给旧实例，看起来「还是没有可视化」。

1. **免安装（最快）**：双击 `D:\pigo-desktop-visual\pigo-desktop.exe`
   - 目录已含 `pigo.exe`、`bin\*.exe`、`models.dev\api.json`、`licenses\`，前端已嵌入 exe。
2. **或覆盖安装**：运行 `desktop\target\release\bundle\nsis\pigo-desktop_0.15.0_x64-setup.exe`

启动后打开一个项目，点击**顶部工具栏的书本图标**（tooltip：`Repo Wiki — repository structure cards, search & evidence`）：

- 点 **Build** 建立索引 → 面板显示状态、单元卡片列表、中文检索、结构卡详情、evidence 跳转；
- 下方 **Unit dependency graph** 可点节点打开卡片、hover 看连线、缩放、切换 tree 显示；
- **Guide pages** 已按 Markdown 排版；**Build jobs / Overlays** 可直接查看与编辑。

---

## 6. 已知限制与边界

- **本机 360/LiteSandbox** 会拦截未签名 exe 创建 go 子进程，因此用便携目录的 `pigo.exe` 直接 build 时会出现 `go_toolchain_missing` 降级、`graph` 里 `imports` 边为 0。安装到正式环境或把目录加入白名单后 exact 模式恢复；即便降级，图仍用目录层级边呈现结构，不影响可视化操作。
- `D:\pigo-desktop` 已在 §7 把主程序覆盖为新版本（含 Repo Wiki 按钮），`pigo.exe` 也换成修复版；**无需重装即可直接使用**（仍须先完全退出旧进程，见 §5 的 single-instance 警告）。
- **代码仍未提交**。沿用此前「只提交方案 v2.4（`2e6e937`）」的要求，实现与本次可视化改动全部留在工作区，是否提交由你决定。
- 本机 local-only 构建 workaround（`.cargo/config.toml`、`.vendor/vswhom-sys/`、`Cargo.lock` 版本对齐、`.bak`、`.msvc/`）不属于产品代码，勿混入提交；装有官方 VS BuildTools 的机器按 config 头注删除整套 patch 即可。
- 3 个 Rust warning（`unused import Manager`、`CommandExt`、未用变量 `terminal`）是 HEAD 既有，与本次改动无关。
- 构建日志：`desktop/build-windows-local.log`、`desktop/build-visual-run.log`、`desktop/build-nsis-retry.log`。

---

## 7. 11-29 晚间修复（两个真实问题）

用户反馈：① 装了 `pigo-desktop_0.15.0_x64-setup.exe` 却**没有 Repo Wiki 按钮**；② 便携版点 Repo Wiki 报 **「界面出现了问题 / Cannot read properties of null (reading 'length')」**。两者都已定位并修复。

### 7.1 问题①：安装包打进的是 11-26 旧主程序

**结论：UI 代码没问题，是打包用的 exe 被替换成了旧二进制。**

| 位置 | PE 编译时间戳 | 内嵌前端入口 | `pi-desktop/repowiki/status` |
|---|---|---|---|
| 便携目录 08:05（正确） | 2026-11-29 08:04 | `index-00zz_L98.js`（新） | ✅ 有 |
| 安装目录 08:06（旧包） | **2026-11-26 06:51** | `index-DJfgy2KI.js`（旧） | ❌ 无 |
| `target/release` 08:07 | **2026-11-26 06:51** | 旧 | ❌ 无 |

根因链：

1. `scripts/embed-manifest.py` 为保证幂等，**每次注入前先恢复 `<exe>.bak`**；`build-windows-local.ps1` 第 156 行专门在重试前 `Remove-Item "$MainExe.bak"` 来规避这一点。
2. 上一轮 NSIS 首次打包因下载 `nsis-3.13.zip` TLS 断开失败，我**手动**给 `target/release/pigo-desktop.exe` 补注资源时没删 `.bak`，注入器把 11-26 旧 exe 恢复了回来。
3. 随后重试打包日志 `Finished ... in 0.94s`（**未重新编译**），`File "${MAINBINARYSRCPATH}"` 直接把这个旧 exe 打进了安装包。
4. 旧 exe 内嵌旧前端 → 顶栏没有书本按钮，Rust 也没有 `pi-desktop/repowiki/*` 通道。

其余资源（`pigo.exe`、sidecar、host-core、`models.dev/api.json`）比对 hash 均为新版，只有主程序是旧的。

### 7.2 问题②：`null.length` 崩溃

**结论：Go 的 nil slice 被序列化成 `null`，前端直接读 `.length`。**

真实 CLI 输出（修复前）：

```
graph            {"graph":{"roots":[...],"nodes":null,"edges":null},"stats":...}
overlay list    {"overlays":null}
overlay stale   {"stale":null}
```

`RepoWikiExtras.refresh()` 对 `pages/jobs/overlays/stale` 都用了 `?? []`，但 `setGraph(graphResult?.graph ?? null)` 未归一化；渲染时 `graph.nodes.length` / `graph.edges.length` 对 `null` 取值即崩。**未构建的仓库必现**（面板初始 refresh 就会拉 graph）。

### 7.3 修复内容

| 层 | 文件 | 改动 |
|---|---|---|
| Go 根因 | `internal/repowiki/enrich.go` | `BuildGraph` 初始化 `Nodes: []GraphNode{}`、`Edges: []GraphEdge{}`；MCP `get_dependency_graph` 与 CLI 同时受益 |
| Go 兜底 | `internal/cli/repowikicmd/run.go` | `writeJSON` 在**唯一输出边界**把 JSON 里所有 `null` 归一化为 `[]`（`json.Decoder.UseNumber()` 保证 int64 计数不丢精度），一处覆盖 `list/search/guide/graph/jobs/overlay/card/brief` 全部命令及未来命令 |
| 测试 | `internal/cli/repowikicmd/jsonout_test.go`（新建） | `emptyArrays` 嵌套归一化单测 + 未构建/已构建两种状态下 10 条命令「输出无 null」回归 |
| 测试 | `internal/repowiki/graph_nonnil_test.go`（新建） | `BuildGraph` 对未构建 root 返回空 slice（覆盖不走 CLI 的 MCP 路径） |
| 打包 | `makensis` 直接编译 `installer.nsi` | 绕开被本机 360 拦截的 `cargo build`；主 exe 用已验证的便携版，`pigo.exe` 用重新编译的修复版 |

> 为什么没有重新编译前端 exe：`cargo clean -p pigo-desktop` 后重链时 `tauri-plugin-notification` 的 build script 被本机 360 以 `os error 5` 拦截（环境问题，非代码问题）。由于两处修复都在独立的 `pigo.exe`（按子进程调用、作为 NSIS 资源打包）与已验证正确的主 exe 上，**前端源码/dist 无需改动**，交付保持自洽。

### 7.4 交付与验证

| 产物 | 时间 | 状态 |
|---|---|---|
| `desktop/dist/pigo.exe`、`desktop/target/release/pigo.exe` | 11-29 21:59 | 重编译，4 处 hash 一致 |
| `D:\pigo-desktop-visual\pigo.exe`、`D:\pigo-desktop\pigo.exe` | 11-29 21:59 | 已替换 |
| `D:\pigo-desktop\pigo-desktop.exe` | 11-29 21:59 | **已覆盖为正确新版**（含按钮 + 通道 + `HAS resource`） |
| `desktop\target\release\bundle\nsis\pigo-desktop_0.15.0_x64-setup.exe` | 11-29 22:01 | **重打**，47,545,794 B |

验证结果：

- 真实 `pigo.exe`：未构建 / 已构建两种状态下，`status/list/search/card/guide/graph/jobs/overlay` 输出**全部无 `:null`**；`graph` 返回 `{"nodes":[],"edges":[]}`，已构建时 `edges` 还有 1 条 `imports` 边。
- Go 测试：新增 3 个测试 + 全量 `go test ./internal/repowiki/... ./internal/cli/repowikicmd/...` ✅ 全绿。
- 包内程序：另编译一个 `SetCompress off` 的验证包（同样的 `File` 指令），grep 到 `pi-desktop/repowiki/status`、`/graph`、`workspaceBrief`、`index-00zz_L98.js`、`repowiki: not_built`、`go-ast-1` —— 证明**包内主 exe 与新 pigo.exe 都是正确版本**。验证包已删除。
- 三个位置主 exe 的 PE 时间戳、大小、内嵌前端、通道数完全一致；`git status` 无删除（0 个）。

### 7.5 现在怎么用

> ⚠️ 仍须**完全退出**当前 `pigo-desktop`（含托盘），否则 `tauri-plugin-single-instance` 会把双击转发给旧实例。

1. 直接双击 `D:\pigo-desktop\pigo-desktop.exe` 或 `D:\pigo-desktop-visual\pigo-desktop.exe`（两个目录都已修好，无需重装）；
2. 或运行 22:01 的 NSIS 安装包做覆盖安装；
3. 进入**会话/对话页**（顶栏只在 `page === "chat"` 渲染），点右上角**书本图标** → **Build** → 搜索 / 点卡片 / 在 `Unit dependency graph` 里点节点。

已构建仓库的 `graph` 现在会正常返回 `nodes`/`edges` 数组，面板不再抛 `null.length`。
