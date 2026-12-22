# 跨端契约：一致性的地基

> **主线坐标｜贯穿全书的底座**：本章讲的不是某一站，而是托住所有站的地板。Rust 与 Go 两边各写了一遍的能力，靠什么保证不漂移？答案是五份 JSON 夹具和一套"权威方向 + 差异声明"的纪律。

第一章埋下一条红线：`desktop/` 不能独立构建，因为 host-core 在编译期 `include_str!` 引用了仓库根的契约夹具。现在我们来拆开这层地基，看清它钉住了什么、由谁说了算、以及改动时怎么不踩线。

## 为什么需要契约层

一个 monorepo 里，同一个能力在两侧各写一遍，是常态也是风险：

- **Rust host-core** 有一套内置工具定义、输出预算、三种模式（agent/plan/goal）的工具白名单、压缩记录结构、技能限额。
- **Go 侧**（根 CLI 与 sidecar）有另一套实现，参数名、默认值、上限稍不留神就与 Rust 对不上。

进程边界会放大这种不一致：模型按一个工具 schema 生成调用，落到另一侧却因为参数缺失被拒。与其靠人记住"改这边也要改那边"，项目选择了**可执行的契约**——把共享值写成 JSON 夹具，两侧测试都读它；一侧改了、另一侧没镜像，测试立即变红。

![图3-1 统一 Provider / 契约架构](images/fig4-1.png){#fig:3-1 width=100%}

## 五份夹具，各钉一层

`contracts/` 目录里有五份 JSON，每一份钉住一层跨端共识：

| 文件 | 钉住什么 | 权威方向 | 由谁校验 |
| --- | --- | --- | --- |
| `tool-schemas.json` | host 内置工具与 CLI 工具的参数面配对 | host-core 的 `builtin_tool_defs` | `internal/agenttool/contract_test.go` + `host-core/contract_tests.rs` |
| `budgets.json` | 工具输出预算与超时（bash / grep / read / 执行器总量） | host 预算，`cli` 列记录 CLI 值 | `budget_contract_test.go` + Rust 契约测试 |
| `mode-tools.json` | agent / plan / goal 三种模式各自允许的工具集 | host-core 权限 + 工具定义 | `sidecar/.../tools_contract_test.go` |
| `compaction-record.json` | `CompactionRecord` 字段集合，标出 host 独有的 `usage` | host-core 的 `transcripts.rs` | `sidecar/.../compaction_record_test.go` |
| `skill-limits.json` | 技能名称与描述的限额 | **例外**：CLI 的 agentskills.io 规则 | `internal/runtime/skills_contract_test.go` |

这张表本身信息量很大：它告诉我们**权威方向不是一刀切的**。工具 schema 与预算以 host 为权威，CLI 向它对齐；技能限额却反过来——权威是 CLI 实现的 agentskills.io 规则，host 向它对齐。理由是技能生态的规范来自 agentskills.io，CLI 先实现、先对齐规范，桌面端跟着走。

## 差异必须声明

契约层最精妙的设计，是它**不假装两侧完全一样**。真实世界里差异不可避免：host 按字符数计技能名，CLI 按字节数计；host 数 128KiB，CLI 有 256KiB 的读取防御上限。硬把差异抹平是自欺欺人，藏起来又是隐患。

项目给出的规则是：**任何 `host != cli` 的字段，必须带 `difference: {reason, decision}`**。

- `reason` 说明为什么不同（例如"host 数字符、CLI 数字节"）；
- `decision` 指向 `decisions-log` 里的一个决定条目。

机器检查会断言：`decision` 指向的条目标题必须存在（行号只是定位器，会漂移）。这样，每一处差异都能追溯到一个被人做过、写下来的决定，而不是无人知晓的历史遗留。

> 这条纪律把"契约"从一组数字，升级成一套**可追溯的决策系统**。

## 生成器边界：机器只拥有派生字段

契约文件里有些字段是机器生成的，有些是人工维护的，两者必须分清楚。`contracts/README.md` 写明：

```bash
UPDATE_CONTRACTS=1 cargo test -p host-core contract
```

这条命令只重写 `tool-schemas.json` 的 `properties`/`required`，以及 `budgets.json` 的 `host` 值。而 `cliExtras`、`difference`、`sidecarOwned`、`allowedExtra` 这些**人工键必须原样保留**——生成器绝不能整体覆盖文件。CI 只做校验，不做改写。

这条边界防止了一个常见事故：生成器一把重写文件，把精心写下的差异声明和理由全冲掉。

## test-only 加载：打包后的二进制身边没有 contracts

Go 侧的契约加载器住在 `internal/contractspec`，有一条硬性规则：**只能被 `_test.go` 文件导入**。

原因很实际：打包后的 CLI 与 sidecar 运行在用户机器上，身边没有 `contracts/` 目录。如果生产代码依赖这些夹具，安装版会当场找不到文件。所以夹具只在测试期存在——它们是开发时的护栏，不是运行时的依赖。真有夹具需要随包分发，得显式设置 `CONTRACTS_DIR`。

## 编译期依赖与决策日志

Rust 侧的依赖更彻底：`contract_tests.rs` 用 `include_str!` 在**编译期**把夹具嵌入二进制。这就是第一章那条"desktop 不能独立构建"红线的由来——`../../../../contracts/<name>.json` 从 `src/` 上溯四级到仓库根，单独拷出 `desktop/` 就断了。

与契约配套的是 `decisions-log`（中英双份）。它从基线 0.3.0 记到 0.4.16，续记到 D422，每个 D 编号决定都写明理由。契约里的差异声明指向它，规格与实际行为的分歧也指向它。可以说：**契约管"值"，决策日志管"为什么是这个值"**。

## 从契约到循环

地基铺好了。现在可以回答导读里那个问题："Rust 与 Go 说的是不是同一种语言？"——在契约覆盖的范围内，是的：工具参数、预算、模式白名单、压缩记录、技能限额，都有夹具钉着，差异都有决策背书。

但契约只保证"接口一致"。真正让 Agent 跑起来的，是那套消费这些接口的循环——两层循环、流式回复、工具回填。下一章，我们就钻进这个内核，看契约如何被一条命令真正用起来。
