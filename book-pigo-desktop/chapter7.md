# 会话、转录与上下文压缩

> **主线坐标｜支撑边**：会话与压缩不在请求的关键路径上，却决定 Agent 能不能"记得住、跑得久"。导读第 ⑤ 站"落盘到会话"和逐轮之间的压缩闸门，都在本章展开。

Agent 有两层"记忆"：一层是**当前上下文窗口**里的内容，另一层是**持久化到磁盘**的会话。窗口会满，所以要压缩；会话要能续跑、能分叉，所以要好好存。这一章讲这两件事在两种形态里怎么做——以及它们为何刻意保持不同。

![图7-1 上下文压缩的流程](images/fig6-1.png){#fig:7-1 width=100%}

## 两套会话模型，各有归属

pigo 的两种形态用了两套不同的会话存储，这是有意为之：

**CLI 侧**：`internal/session` 用单个 append-only 的 JSONL 文件表达一棵消息树。首行是元数据头，让"列会话"不必读消息体；`parent_id` 表达分叉，`/tree` `/fork` `/clone` 在此基础上工作。契约默认走 JSONL，另有归一化 SQLite 后端与跨进程文件租约——两条后端共用一致性契约测试，这就是全局不变量第五条"会话写入需持租约"的落点。

**桌面侧**：host-core 持有 SQLite，但**转录内容落 JSONL 磁盘，SQLite 只存索引行**（`transcripts.rs`）。这层分工很关键：结构化查询（列会话、改标题、模式、权限模式）走 SQLite，消息正文走 JSONL，两者用 `session_id` 关联。桌面的 fork/rewind 表达为 host revision 与检查点 generation，而不是 CLI 的 `parent_id`。

一个必须说清的边界：**两套会话不互通，只有单向导入**。桌面的 `importer.rs` 把 `~/.pigo/sessions/*.jsonl` 作为来源 `pi`（与 Claude Code、Codex、OpenCode 并列）导入成 host 会话；但没有桌面→CLI 的导出，也不承诺往返。想要 CLI 副本，用 `pigo session export`。这是 decisions-log 里的规格声明，不是待修缺陷。

![图7-2 JSONL 消息树](images/fig7-1.png){#fig:7-2 width=100%}

## 上下文压缩：在有限窗口里腾地方

`internal/compaction` 负责压缩。当消息累积逼近 token 上限，它要选一个切点、把前文摘要掉，又不丢关键信息：

1. **token 计数**：用字符启发式估算，不依赖特定分词器——这让压缩与具体模型解耦。
2. **切点选择**：在消息列表上找合适的分割位置。
3. **摘要生成**：让模型把切点之前的内容浓缩成摘要。
4. **组装**：摘要 + 保留的近期消息，重建成新的上下文。

压缩嵌在循环的 `afterTurn` 钩子里，每轮都检查阈值（`maybeAutoCompact`），也可 `/compact` 手动触发。它把 pi 基于 entry id 的做法改成了扁平消息列表上的索引操作——这是 Go 复刻时的一个工程取舍。

### 一套推导，两种阈值

这里有一个近期被收口的细节。桌面 sidecar 曾有自己的小窗口推导：按 `reserve = min(window/2, 16384)`、`keep = min(usable/3, 20000)` 计算保留量，与 CLI 固定值不同。修复后，这套推导被收进 `internal/compaction.SettingsForWindow`，成为**单一实现**；sidecar 删掉本地副本改为调用它，CLI 在真实窗口下仍用 `DefaultCompactionSettings`。契约夹具 `compaction-record.json` 钉住了压缩记录结构，差异（host 独有的 `usage` 字段）被明确声明。

压缩记录本身也有讲究：`CompactionRecord` 在 host-core 的 `transcripts.rs` 里定义，sidecar 手工镜像一份，并用 `compaction_record_test.go` 钉住字段集合——任一侧改了字段名，测试就会红。这是"契约优先"在压缩这条线上的体现。

## 持久记忆与 /dream：跨会话的"记得住"

除了会话内压缩，pigo 还有**跨会话的持久记忆**：

- 根目录是 `$PIGO_HOME/memory`，回退 `~/.pigo/memory`，是全局共享存储。
- `internal/memory` 用 SQLite FTS5 + BM25 做检索，按作用域（global / project / CC 等）组织条目。
- `/memory` 命令打印带配色的多段报告：开关状态、条目数、占用。
- `/dream` 是整合蒸馏：去重、合并、裁剪，再让模型蒸馏成更浓缩的笔记；支持 `--dry-run` 预览，用锁文件防并发。

一个被明确写进规格的边界：**桌面端不注入 pigo memory**。桌面模型上下文只来自 host 会话 + `ProjectMemory`；记忆根仅在 `/memory` 计数时打开。`/dream` 的产物在记忆页与 CLI 可见，但有意不进桌面提示词——两个记忆来源会争抢窗口且无排序规则。这个决定避免了"整理成功但行为没变"的困惑，`/dream` 的完成文案也相应改成了"结果只在记忆页可见"。

## 从记忆到门面

到这里，内核部分就齐了：循环（第 4 章）接入 Provider（第 5 章）、消费工具（第 6 章）、把状态落到会话并在必要时压缩（本章）。

剩下的问题是：这些能力如何被用户触及？命令行用终端，桌面用图形界面。下一章，我们走进桌面渲染层，看 React 如何通过一个通道与壳对话，把同样的内核包装成完整工作台。
