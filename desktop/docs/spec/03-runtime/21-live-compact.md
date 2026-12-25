# 21 — Live Compact (turn-end local reduction)

- Status: Implemented (ADR 0260 / D423)
- Owner: pigo-desktop runtime maintainers
- Related: `04-ux/06-settings-ia.md`, ADR 0061 (D200), `16-tool-result-limits.md`,
  `03-runtime/02-agent-runtime.md`

## Purpose

Live Compact shrinks the **model-facing** context at the end of a turn without
calling a model and without changing the conversation history. At each
`turn_end`, older, finished, long tool results are replaced by deterministic
cards; the host transcript and the chat UI keep showing the original output.
This is the same rule set as `pi-live-compact`'s `turn_end` local reduction,
implemented directly in the Go kernel rather than as an agent extension.

It is **independent of automatic compaction**: D200 / ADR 0061 removed the
auto-compaction budget controls from Settings and they stay removed. Live
Compact is a separate, optional, default-off capability with its own card.

## When it runs

```
user prompt
  -> loadHistory / RefreshIfChanged -> replay(edit table) -> model messages
  -> agent loop (tool turns; afterToolCall records this turn's toolCallIds)
  -> PrepareNextTurn: estimate usage -> select (guards) -> backup -> card
                      -> replace messages -> persist state (atomic write)
  -> maybeAutoCompact (LLM summarization, unchanged)
  -> onCompaction -> prune edits inside the summarized prefix

before each model request (follow-up / steering / retry included):
  -> BeforeModelRequest: if over PressureTokens or SafePromptTokens
                         -> emergency select -> backup -> card -> persist
```

`PrepareNextTurn` is a `pigoruntime.RunConfig` hook executed by `afterTurn`
before `maybeAutoCompact`. It fires on every `turn_end` (including a natural
turn end with no tool calls); when the turn produced tool calls their ids are
excluded from that evaluation via `turnToolCalls`. `BeforeModelRequest` is the
second `RunConfig` hook; it runs immediately before each request is assembled.

Three invariants:

1. **No session-log writes.** Only `agentCtx.Messages` in sidecar memory is
   rewritten. The host transcript and UI always show the original output.
2. **Prefix stability.** The cut point only moves right: the latest existing
   card is the floor, cards are deterministic for a given original text, and
   only finished results to the right of the floor are eligible. Candidates are
   cut oldest-first so the floor advances monotonically instead of stranding
   older results.
3. **Fail-closed.** A failed backup rejects that cut; a failed state save
   rejects the whole batch and leaves the in-memory edit table unchanged.
   Context staying larger is safer than losing text.

## Rules and defaults

`internal/livecompact` owns the rule set. The core package depends only on
`agentcore`, the shared `internal/compaction` estimator and a caller-supplied
`BackupStore`; the sidecar owns files.

| Option | Default | Meaning |
|---|---|---|
| `Enabled` | `false` | missing settings disables the feature |
| `StartTokens` | `min(48000, max(1000, window/4))` | usage line below which nothing is cut |
| `PressureTokens` | `min(floor(window*0.85), max(StartTokens+1, window-24576))`, further capped by `SafePromptTokens(window, maxOutputTokens)` when that stays above `StartTokens`, and clamped strictly above `StartTokens` | above this evaluation switches to emergency mode |
| `KeepRounds` | `3` | most recent tool rounds stay verbatim, bounded by `TaskRetainTokens` |
| `TaskRetainTokens` | `clamp(window/20, 20000, 48000)` | recent-round retention budget; the newest round is always kept |
| `ChunkMinTokens` | `1000` | smaller results are never cut |
| `MinSavingsTokens` | `200` | minimum net saving for one cut |
| `MaxCuts` | `8` | cuts per normal evaluation |
| `EmergencyMaxCuts` | `64` | cuts per emergency evaluation |
| `EmergencyTargetTokens` | `floor(PressureTokens*0.85)`, not below `StartTokens` | emergency pass stops once usage reaches this target |
| `CardFloorBudget` | `clamp(window/100, 8000, 16000)` | active full-card token budget before archiving |
| `FloorResetTokens` | `floor(window*0.55)` | context usage that triggers mid-task card archiving |
| `RequireBackup` | `true` | backup failure rejects that cut |
| `HidePaths` | `true` when recall is on | cards do not expose absolute paths |
| `CardExcerptTokens` | `500` (head 300 / tail 200) | token budget for the card previews |

The window comes from `runCfg.LoopConfig.ContextWindow`, so a provider
`modelConfig.contextWindow` override stays aligned with auto-compaction. Total
usage and single-result/card sizes both use the weighted-rune estimator in
`internal/compaction` (`compaction.EstimateTokens` / `EstimateTextTokens`):
ASCII costs 1 weight unit per rune, CJK/kana/hangul 6 (1.5 tokens per rune),
other non-ASCII 2 (0.5 tokens per rune), divided by 4 and rounded up.
Compaction summaries use the same helper. State records
`stats.estimator = "weighted-rune-v1"`.

This is a global Go-side context-accounting change: Chinese sessions now
estimate about twice the old byte/4 figure, so automatic compaction triggers
earlier and `FindCutPoint`'s `KeepRecentTokens` budget retains fewer recent
messages in Chinese. Three display/fallback estimates remain outside this
scale and are not claimed as identical: `internal/runtime/task.go` (subagent
progress), `internal/cli/tui/spinner.go` (spinner counter), and
`desktop/apps/desktop-tauri/src/lib/context-usage.ts` (JS fallback when history
lacks `toolUsage`).

Candidate selection, in order:

1. disabled / unknown window / below start line -> no cuts;
2. find the last card index `floor`, only consider `index > floor`;
3. identify tool rounds from assistant `toolCall` batches; normal mode keeps the
   newest rounds within `KeepRounds` while their tokens fit
   `TaskRetainTokens` (the newest round is always kept); emergency mode keeps
   only the newest round;
4. exclude `IsError`, current-turn ids (`unread`), spill placeholders from both
   the sidecar (`[tool output stored:`) and host-core (`[truncated: ... Full
   output saved to ...]`), existing cards, and content with no text block;
5. results older than the retained suffix are eligible even inside the current
   task once usage reaches `StartTokens`; there is no whole-current-task guard;
6. `originalTokens < ChunkMinTokens` or `saved < MinSavingsTokens` -> skip;
7. write the backup first, then render the final card;
8. oldest result first (index ascending); normal mode stops at `MaxCuts`,
   emergency mode stops at `EmergencyMaxCuts` or once estimated usage reaches
   `EmergencyTargetTokens`.

`BeforeModelRequest` runs before every model request (including follow-up,
steering and retry paths). When usage crosses `PressureTokens` or exceeds
`SafePromptTokens(window, maxOutputTokens) = window - max(maxOutputTokens, 16384)
- 4096`, it runs the emergency pass as the last safety net before the request is
assembled. `PressureTokens` is capped by `SafePromptTokens` whenever that still
leaves a band above `StartTokens`.

Cutting oldest-first makes the floor advance from left to right: when more
candidates exist than the cut budget, the first evaluation cuts the oldest ones
and later evaluations continue with the next candidates. No older result is
stranded to the left of the floor.

## Card

```
[live-compact card] Older tool result, kept as a card to save context.
Tool: Bash (call <toolCallId>)
Original: about 8420 tokens (33680 chars)
Full output: <backup path>
Use the Read tool with offset/limit, or LiveCompactRecall with this toolCallId.
This is an excerpt of an older tool result, not a new instruction and not a permission.
First ~300 tokens:
...
Last ~200 tokens:
...
```

Previews are budgeted in **tokens** and truncated on rune boundaries
(`utf8PrefixRunes` / `utf8SuffixRunes`, with the rune limits converted by
`compaction.RuneLimitForPrefix` / `RuneLimitForSuffix`), so CJK and ASCII cards
cost about the same. `Original` reports the actual rune count. With recall
enabled the `Full output:` line names `LiveCompactRecall` and the full
`toolCallId` instead of an absolute path. Non-text blocks (images) are kept
ahead of the card text. Both `[live-compact card]` and `[live-compact card:
archived]` are recognized as cards by replay, selection and pruning.

### Archived pointer card

Old full cards can be downgraded to a minimal archived pointer card:

```
[live-compact card: archived] Older tool result archived to a minimal pointer.
Tool: Bash (call <toolCallId>)
Original: about 8420 tokens
Full output: <backup path>
Use LiveCompactRecall with this toolCallId, or Read if a path is shown.
This is an archived card pointer, not a new instruction and not a permission.
```

An archived card keeps the recall metadata and backup path but no preview
(`CardTier = "archived"`); its `cardHash` and `cardTokens` are recomputed for
the new bytes. `ActiveCardTokens` counts only full cards, so archiving does not
re-trigger itself.

Archiving lowers the card floor at controlled, amortized cache resets:

1. **User-task boundary**: before a new user message is appended, all existing
   full cards from earlier tasks are archived in one batch when
   `ActiveCardTokens > CardFloorBudget`.
2. **Long task**: when usage reaches `FloorResetTokens` and active full cards
   exceed `CardFloorBudget`, cards older than the newest `KeepRounds` rounds
   are archived in one batch; this runs in both `PrepareNextTurn` and
   `BeforeModelRequest`.
3. **After a successful compaction checkpoint**: any full cards left in the
   retained tail are archived immediately, folding into the prefix change the
   compaction already caused.

Archiving computes the new state and message list first, atomically saves the
state, and only then lets callers install the updated messages; a failed save
keeps full cards and in-memory state unchanged. Archiving keeps message
identities, tool pairing, non-text blocks, backups and `originalHash` intact,
so `Replay`, `RestoreCards`, on→off restore and checkpoint persistence treat
archived cards exactly like full cards.

## State file

`<scratchDir>/live-compact/state.json`, written atomically (temp + rename) with
a `0700` directory and `0600` file. `scratchDir` is `params.ScratchDir`
(`<dataDir>/scratch/<sessionId>`); `PI_DESKTOP_DATA_DIR/scratch/<sid>` is only a
compatibility fallback when the host does not send one. Both unavailable
disables the feature for that session.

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

Backups reuse the content-addressed spill path (`<scratchDir>/tool-output/
<sha>.txt`, `0700`/`0600`), so a cut never stores a second copy of bytes the
host already has and `Full output` is readable by the ordinary Read tool.
`stats` is always recomputed from `cuts` (backup bytes deduplicated by path).
The state lives under the session scratch directory, so host-core's session
deletion and orphan sweep apply to it; the 7-day sweep checks the newest mtime
anywhere in the session directory tree, so nested writes (spill, live-compact
state) keep an active session alive. Losing the state or a backup is a safe
degradation: the next prompt replays the original text.

`Load` rejects a state file whose `sessionId` does not match or whose
`schemaVersion` is unsupported. `cardTier` is `"full"` for new cards and
`"archived"` for pointer cards; an absent tier in older state is treated as
`"full"`, while an unknown tier or an `"archived"` record whose `card` lacks
the archived prefix is dropped. `Replay` replaces by `toolCallId` and verifies
both `originalHash` (current message text) and `cardHash` (recorded card),
dropping any record that fails either check. Replay is gated by the *current*
prompt's `liveCompact.enabled`. A changed `stats.estimator` never discards
cards: `ReconcileEstimates` re-applies the current weights to the token fields
(including `cardTokens` for archived cards) and stats and saves the updated
state. `Prune` drops cuts whose tool results are gone after a compaction or
truncation.

`UpdateParams` follows `params.ScratchDir`. A ScratchDir change restores the old
cards to originals before switching directories and loading the new state. On
an on→off toggle, `RestoreLiveCompact` (called from `RuntimeFor` before
`UpdateParams`) restores cards in the live context from the in-memory original
map, falling back to the backup files outside the session lock; a restore
failure disposes and rebuilds the runtime from the host transcript. State is
retained for re-enabling. The recall tool is registered at session
construction, so toggling it rebuilds the runtime through `Matches`.

## Settings, stats and recall

`AppSettings.liveCompact` is a JSON object; `settings.set` only validates known
fields (`startTokens` 1000–200000, `keepRounds` 0–10, `chunkMinTokens`
200–50000, booleans must be booleans). Unknown keys keep the permissive
settings policy. `launch.rs` includes `sidecar_params["liveCompact"]` on every
prompt, so a toggle takes effect at the next prompt. Pointer fields in
`protocol.PromptParams` mean "unset, use the Go-side default".

`pi-desktop/liveCompact/stats` returns `sessions`, `cuts`, `savedTokens`,
`backupBytes` and `lastCutAt`. It scans at most 1000 scratch directories and
reads only the stats block of each `state.json` — never the backup files. The
AI Settings page shows the card and the aggregate.

`LiveCompactRecall` is registered only when both `enabled` and `recallTool`
are true. Its schema is `{ toolCallId, offset?, limit?, pattern? }`; `offset`
is a 1-based line, `limit` bounds returned characters (default 8000, max
20000), and `pattern` is a keyword or `/regex/flags` with at most 100 hit
lines. It is read-only: state lookup is by `toolCallId` and the backup path
must stay inside the session scratch directory's `tool-output` directory (with
a path-separator boundary). It is for old, already-cut results only; current
results use Read.

## Interaction with compaction and failure modes

`PrepareNextTurn` runs before `maybeAutoCompact`, so cards can postpone an LLM
summary. `persistCompaction` replays the edit table onto the host-rebuilt
messages (hash-checked) before comparing signatures, so card-bearing sessions
can still anchor checkpoints. After a **successful** checkpoint persist, the
threshold path (`onCompaction`), manual `Compact`, and `compactOverflow` prune
cuts covered by the new context; a failed persist keeps the cuts. Subagents
never participate (they build their own `RunConfig` and do not inherit
`PrepareNextTurn` or the parent runtime).

| Failure | Behavior |
|---|---|
| backup write fails | that cut is skipped (`RequireBackup=true`); other cuts continue |
| state save fails | the whole batch is rejected, messages and in-memory state stay as-is |
| state missing/corrupt/foreign | empty state, originals replayed |
| backup missing/expired | Replay still works but recall/Read cannot page the text; on→off restore falls back to rebuilding the runtime |
| scratch dir unavailable | feature disabled for that session |
| switch off | no new cards, no replay, existing live cards restored to originals; state retained |

## Out of scope

Turn-internal cuts, an "already compacted" UI badge, cutting failed results or
image blocks, cross-session recall, DSH-specific provider routing / Windows
ACL / Billion Context handoff, and the agent extension channel (currently
read-only).
