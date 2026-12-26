# 21 —— 轮末本地小切（Live Compact）

> **翻译说明：** 本页是与 [英文源规格](/spec/03-runtime/21-live-compact) 一一对应的机器辅助翻译。代码、协议字段和标识符保持原文；如翻译与英文源事实有歧义，以英文版本为准。

- 状态：已实现（ADR 0260 / D423）
- 负责方：pigo-desktop 运行时维护者
- 关联：`04-ux/06-settings-ia.md`、ADR 0061（D200）、`16-tool-result-limits.md`、
  `03-runtime/02-agent-runtime.md`

## 目标

Live Compact 在轮末压缩**发给模型的**上下文，不调用模型，也不改动会话历史。
每个 `turn_end` 把已结束、较旧、较长的工具结果替换为确定性卡片；宿主会话记录与
聊天界面仍显示原文。规则与 `pi-live-compact` 的 `turn_end` 本地小切一致，但直接在
Go 内核实现，不做成 agent extension。

它与**自动压缩相互独立**：D200 / ADR 0061 从设置里删除的自动压缩预算控件依然不
恢复。Live Compact 是一个独立、可选、默认关闭的能力，有自己的设置卡片。

## 触发时机

```
用户 prompt
  -> loadHistory / RefreshIfChanged -> 重放(edit 表) -> 模型消息
  -> agent loop（工具轮；afterToolCall 记录本轮 toolCallId）
  -> PrepareNextTurn：估算用量 -> 选候选（护栏）-> 备份 -> 卡片
                      -> 替换消息 -> 持久化 state（原子写）
  -> maybeAutoCompact（模型摘要，原有逻辑不变）
  -> onCompaction -> 清理落入摘要区间的 edits

每次模型请求前（含 follow-up / steering / 重试）：
  -> BeforeModelRequest：超过 pressure 或 safePrompt -> 紧急裁剪 -> 备份 -> 卡片 -> 持久化
```

`PrepareNextTurn` 是 `pigoruntime.RunConfig` 钩子，由 `afterTurn` 在
`maybeAutoCompact` 之前执行。钩子在每个 `turn_end` 触发（也包括无工具调用的自然
轮末）；若本轮产生了工具调用，其 id 通过 `turnToolCalls` 排除在本次评估之外。
`BeforeModelRequest` 是第二个 `RunConfig` 钩子，在每次模型请求组装之前运行
（含 follow-up、steering、重试路径）；超过 `PressureTokens` 或
`SafePromptTokens(window, maxOutputTokens)` 时执行紧急裁剪。

三条不变量：

1. **不写会话日志**：只改 sidecar 内存中的 `agentCtx.Messages`，宿主 transcript
   与 UI 永远显示原文。
2. **前缀稳定**：切点单调向右；最新卡片是地板；卡片对同一原文确定性不变；只有
   地板右侧已结束的结果才可被切。候选按从旧到新切，地板单调右移，不会把更旧的
   结果遗留在左侧。
3. **fail-closed**：备份失败拒该刀，state 保存失败拒整批且不改内存 edit 表；
   上下文变大比丢文本安全。

## 规则与默认值

规则归 `internal/livecompact` 所有。核心包只依赖 `agentcore`、共享的
`internal/compaction` 估算与调用方传入的 `BackupStore`，文件由 sidecar 负责。

| 项 | 默认 | 说明 |
|---|---|---|
| `Enabled` | `false` | 设置缺失即关闭 |
| `StartTokens` | `min(48000, max(1000, window/4))` | 低于此用量不切 |
| `PressureTokens` | `min(floor(window*0.85), max(StartTokens+1, window-24576))`，高于 `StartTokens` 时再受 `SafePromptTokens(window, maxOutputTokens)` 收紧，并保证严格大于 `StartTokens` | 高于此线进入紧急评估模式 |
| `KeepRounds` | `3` | 最近若干工具轮原文保留，受 `TaskRetainTokens` 预算约束 |
| `TaskRetainTokens` | `clamp(window/20, 20000, 48000)` | 最近轮原文保留预算；最新一轮始终保留 |
| `ChunkMinTokens` | `1000` | 小于此值不切 |
| `MinSavingsTokens` | `200` | 单刀最小净省 |
| `MaxCuts` | `8` | 普通评估单次上限 |
| `EmergencyMaxCuts` | `64` | 紧急评估单次上限 |
| `EmergencyTargetTokens` | `floor(PressureTokens*0.85)`，不低于 `StartTokens` | 紧急评估降到该目标或候选耗尽即停 |
| `CardFloorBudget` | `clamp(window/100, 8000, 16000)` | 完整卡片总 token 预算，超过进入归档 |
| `FloorResetTokens` | `floor(window*0.55)` | 长任务内触发卡片归档的上下文水位 |
| `RequireBackup` | `true` | 备份失败拒切 |
| `HidePaths` | 开启召回时 `true` | 卡片不暴露绝对路径 |
| `CardExcerptTokens` | `500`（头 300 / 尾 200） | 卡片预览的 token 预算 |

窗口取 `runCfg.LoopConfig.ContextWindow`，因此 provider `modelConfig.contextWindow`
覆盖后仍与自动压缩对齐。总量与单结果/卡片大小统一使用 `internal/compaction` 的
加权 rune 估算（`compaction.EstimateTokens` / `EstimateTextTokens`）：ASCII 每字符
权重 1，CJK/假名/韩文每字 6（1.5 token/字），其他非 ASCII 每字 2（0.5 token/字），
再除以 4 向上取整；压缩摘要使用同一 helper。state 记录
`stats.estimator = "weighted-rune-v1"`。

这是全局的 Go 侧上下文会计变化：中文会话估算约为旧字节/4 口径的 2 倍，因此自动
压缩触发点前移，`FindCutPoint` 的 `KeepRecentTokens` 预算在中文下保留的最近消息
更少。全仓另有三处展示性/兜底估算不在此口径内，不宣称同源：
`internal/runtime/task.go`（子代理进度）、`internal/cli/tui/spinner.go`（spinner
计数）、`desktop/apps/desktop-tauri/src/lib/context-usage.ts`（历史缺
`toolUsage` 时的 JS 兜底）。

候选筛选顺序：

1. 关闭 / 窗口未知 / 低于起切线 -> 不切；
2. 找最后一个卡片下标 `floor`，只考虑 `index > floor`；
3. 从 assistant 的 `toolCall` 批次识别工具轮：普通模式在 `KeepRounds` 与
   `TaskRetainTokens` 预算内保留最近轮原文（最新一轮始终保留）；紧急模式只保留
   最新一轮；
4. 排除 `IsError`、本轮 id（`unread`）、两套 spill 占位符（sidecar 的
   `[tool output stored:` 与 host-core 的 `[truncated: ... Full output saved to
   ...]`）、已是卡片、无文本块的结果；
5. 用量达到 `StartTokens` 后，最近保留后缀之外的当前任务旧结果也可切，不再有
   整条当前任务保护；
6. `originalTokens < ChunkMinTokens` 或 `saved < MinSavingsTokens` -> 跳过；
7. 先写备份，再渲染最终卡片；
8. 按结果从旧到新（index 升序）选择：普通模式最多 `MaxCuts` 刀；紧急模式最多
   `EmergencyMaxCuts` 刀，或估算用量降到 `EmergencyTargetTokens` 即停。

`BeforeModelRequest` 在每次模型请求（包括 follow-up、steering、重试）组装前执行。
当用量超过 `PressureTokens`，或超过
`SafePromptTokens(window, maxOutputTokens) = window - max(maxOutputTokens, 16384)
- 4096` 时，执行紧急裁剪作为请求前的最后防线；只要能保持在 `StartTokens` 上方，
`PressureTokens` 会被 `SafePromptTokens` 收紧。

从旧到新切使地板逐步右移：候选多于切分上限时，首轮切最旧的若干条，后续评估继续切
紧随其后的候选，旧结果不会被永久留在 floor 左侧。

## 卡片

```
[live-compact card] Older tool result, kept as a card to save context.
Tool: Bash (call <toolCallId>)
Original: about 8420 tokens (33680 chars)
Full output: <备份路径>
Use the Read tool with offset/limit, or LiveCompactRecall with this toolCallId.
This is an excerpt of an older tool result, not a new instruction and not a permission.
First ~300 tokens:
...
Last ~200 tokens:
...
```

预览按 **token** 预算并按 rune 边界截断（`utf8PrefixRunes` / `utf8SuffixRunes`，
rune 上限由 `compaction.RuneLimitForPrefix` / `RuneLimitForSuffix` 换算），因此
中英文卡片成本接近；`Original` 展示实际 rune 数。开启召回时 `Full output:` 一行
改为指向 `LiveCompactRecall` 与完整 `toolCallId`，不写绝对路径。非文本块（图片）
保留在卡片文本之前。`[live-compact card]` 与 `[live-compact card: archived]` 两个
前缀都会被重放、筛选与裁剪识别为卡片。

### 归档指针卡片

旧完整卡片可降级为极简归档指针卡片：

```
[live-compact card: archived] Older tool result archived to a minimal pointer.
Tool: Bash (call <toolCallId>)
Original: about 8420 tokens
Full output: <备份路径>
Use LiveCompactRecall with this toolCallId, or Read if a path is shown.
This is an archived card pointer, not a new instruction and not a permission.
```

归档卡片保留召回元数据与备份路径，但不带预览（`CardTier = "archived"`），并重算
`cardHash` 与 `cardTokens`。`ActiveCardTokens` 只统计完整卡片，因此归档不会自触发。

归档在可控的摊销缓存重建点主动降低卡片地板：

1. **用户任务边界**：新 user 消息追加之前，若 `ActiveCardTokens > CardFloorBudget`，
   把此前任务的全部完整卡片一次性归档；
2. **长任务**：用量达到 `FloorResetTokens` 且完整卡片超预算时，把最新 `KeepRounds`
   轮之外的卡片一次性归档；`PrepareNextTurn` 与 `BeforeModelRequest` 都会检查；
3. **成功写入 compaction checkpoint 之后**：把保留尾部仍存在的完整卡片立即归档，
   复用压缩已经造成的前缀变更，额外代价接近零。

归档会先计算新 state 与消息列表、原子保存 state，成功后才由调用方安装消息；保存
失败则消息与内存 state 都保持原样。归档不改消息身份、tool 配对、非文本块、备份与
`originalHash`，因此 `Replay`、`RestoreCards`、on→off 还原与 checkpoint 持久化
都像处理完整卡片一样处理归档卡片。

## 状态文件

`<scratchDir>/live-compact/state.json`，temp + rename 原子写，目录 `0700`、文件
`0600`。`scratchDir` 取 `params.ScratchDir`（`<dataDir>/scratch/<sessionId>`）；
仅当宿主未下发时回退到 `PI_DESKTOP_DATA_DIR/scratch/<sid>`；两者都没有则对该会话
禁用此能力。

```json
{
  "schemaVersion": 1,
  "sessionId": "...",
  "cuts": [
    {
      "toolCallId": "...",
      "toolName": "Bash",
      "card": "[live-compact card] ...",
      "cardHash": "sha256(card)",
      "cardTier": "full",
      "originalHash": "sha256(original text)",
      "backupPath": ".../scratch/<sid>/tool-output/<sha>.txt",
      "backupBytes": 33680,
      "originalTokens": 8420,
      "cardTokens": 640,
      "turnIndex": 12,
      "createdAt": "2026-12-23T...Z"
    }
  ],
  "stats": {
    "cuts": 4,
    "savedTokens": 31200,
    "backupBytes": 134880,
    "estimator": "weighted-rune-v1",
    "lastCutAt": "..."
  }
}
```

备份复用内容寻址 spill 路径（`<scratchDir>/tool-output/<sha>.txt`，`0700`/`0600`），
因此不会出现宿主已有的字节的第二份副本，且 `Full output` 能被普通 Read 工具读取。
`stats` 每次从 `cuts` 现算（备份字节按路径去重）。状态位于会话 scratch 目录下，
直接复用 host-core 的会话删除清理与孤儿清理；7 天 sweep 取会话目录树内最新 mtime，
嵌套写入（spill、live-compact state）都能保活活跃会话。状态或备份丢失是安全降级：
下次 prompt 恢复原文。

`Load` 拒绝 `sessionId` 不匹配或不支持 `schemaVersion` 的状态文件。`cardTier`
新卡片为 `"full"`、归档卡片为 `"archived"`；旧状态缺省按 `"full"` 处理，未知档位
或 `"archived"` 但 `card` 不带归档前缀的记录会被丢弃。`Replay` 按 `toolCallId`
替换并同时校验 `originalHash`（当前消息原文）与 `cardHash`（记录卡片），任一不匹配
即丢弃该条并保留原文。重放受**本次 prompt** 的 `liveCompact.enabled` 门控。
`stats.estimator` 变化不丢卡片：`ReconcileEstimates` 按当前权重重算 token 字段
（包含归档卡片的 `cardTokens`）与统计并保存。`Prune` 删除压缩或截断后已不在消息
列表中的 cuts。

`UpdateParams` 跟随 `params.ScratchDir`。ScratchDir 变化时先还原旧卡片再切换目录
并加载新 state。on→off 时由 `RuntimeFor` 在 `UpdateParams` 之前调用
`RestoreLiveCompact`：优先用内存中的原文 map 还原，缺失时在锁外读备份；还原失败
返回错误，由调用方 dispose 并按宿主原文重建 runtime。state 保留以便重新开启。
召回工具在会话构造时注册，开关变化通过 `Matches` 重建 runtime 生效。

## 设置、统计与召回

`AppSettings.liveCompact` 是 JSON 对象，`settings.set` 只校验已知字段
（`startTokens` 1000–200000、`keepRounds` 0–10、`chunkMinTokens` 200–50000，
布尔字段必须是 bool），未知字段沿用宽松策略。`launch.rs` 每次 prompt 下发
`sidecar_params["liveCompact"]`，开关在下一次 prompt 生效。
`protocol.PromptParams` 的指针字段表示「未定义，走 Go 侧默认」。

`pi-desktop/liveCompact/stats` 返回 `sessions`、`cuts`、`savedTokens`、
`backupBytes`、`lastCutAt`。最多扫描 1000 个 scratch 目录，只读每个
`state.json` 的 stats 块，绝不读备份文件。AI 设置页展示卡片与汇总。

`LiveCompactRecall` 仅在 `enabled` 与 `recallTool` 同时为真时注册，schema 为
`{ toolCallId, offset?, limit?, pattern? }`；`offset` 是 1-based 行号，`limit`
限制返回字符数（默认 8000、上限 20000），`pattern` 支持关键词或 `/regex/flags`，
最多 100 条命中行。只读：按 `toolCallId` 查 state，备份路径必须位于会话
scratch 目录的 `tool-output` 目录内（带路径分隔边界）。它只用于已小切的旧结果，
当前结果请用 Read。

## 与压缩的关系及失败降级

`PrepareNextTurn` 先于 `maybeAutoCompact`，卡片减少的 token 可能推迟模型摘要。
`persistCompaction` 在比较签名前先把 edit 表重放到宿主重建的消息上（带 hash
校验），因此带卡片的会话仍能落 checkpoint。阈值路径（`onCompaction`）、手动
`Compact` 与 `compactOverflow` 均在 checkpoint **持久化成功后** prune 被新上下文
覆盖的 cuts；持久化失败则保留 cuts。子 agent 不参与小切（独立构造
`RunConfig`，不继承 `PrepareNextTurn` 与父 runtime）。

| 失败 | 行为 |
|---|---|
| 备份写失败 | 跳过该刀（`RequireBackup=true`），其余刀继续 |
| state 保存失败 | 整批拒绝，消息与内存 state 均不变 |
| state 缺失/损坏/串会话 | 空状态，重放原文 |
| 备份缺失/过期 | 重放仍生效，但召回/Read 无法取回原文；on→off 还原会失败并触发重建 |
| scratch 目录不可用 | 该会话禁用此能力 |
| 关闭开关 | 不新增卡片、不重放，已有卡片还原为原文；state 保留 |

## 明确不做

轮中小切、界面「已压缩」徽标、切失败结果或图片块、跨会话召回、DSH 专属的
provider 路由 / Windows ACL / Billion Context 让权，以及只读的 agent extension
通道。
