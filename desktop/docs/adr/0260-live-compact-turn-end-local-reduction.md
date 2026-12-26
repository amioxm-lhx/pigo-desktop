# ADR 0260: Live Compact is a turn-end, local, opt-in reduction

- Status: Accepted for implementation (D423)
- Date: 2026-12-23
- Decision owners: pigo-desktop runtime maintainers
- Related: ADR 0061 (D200), ADR 0064 (D203), ADR 0251, `03-runtime/16-tool-result-limits.md`,
  `03-runtime/21-live-compact.md`, `04-ux/06-settings-ia.md`

## Context

Long tool results are the dominant cost in a long agent session. pigo already
spills oversized results to `<dataDir>/scratch/<sid>/tool-output/<sha>.txt` and
lets the model page them back with Read, and `maybeAutoCompact` summarizes the
context with an LLM call when it outgrows the window. Between those two there is
a gap: a finished, older, moderately large result sits in every request at full
size even though the model rarely needs it again.

`pi-live-compact` covers exactly that gap with a `turn_end` local reduction:
replace old results with deterministic cards, keep a shadow copy of the
original, and let the host apply the edits on the next projection. pigo has no
`context_edit` entries or session-entry projection, and its agent extension
channel only exposes read-only loop events, so a plugin port is not available.
The `PrepareNextTurn` seam (`internal/runtime/loop.go`) already exists and runs
before `maybeAutoCompact` but is unused by the sidecar.

D200 / ADR 0061 removed the auto-compaction budget controls from Settings:
protection is always on and its budgets derive from the model window. Any new
Settings surface must not read as restoring those knobs.

## Decision

1. Implement the `pi-live-compact` **rule set**, not its code, in a new
   `internal/livecompact` package plus a sidecar `live_compact.go` wired to
   `RunConfig.PrepareNextTurn` and `RunConfig.BeforeModelRequest` (the
   pre-request emergency safety net). No agent-extension protocol change.
2. Only replace the **model-facing** message list. The host transcript and UI
   keep the original output; the original text is written to a
   content-addressed backup before the cut.
3. **Default off.** A missing `liveCompact` settings object disables the
   feature: no cards, no recall tool, no state file, unchanged request prefix.
4. **Fail-closed.** A failed backup rejects that cut (`RequireBackup=true`); a
   failed state save rejects the whole batch and leaves the in-memory edit table
   untouched. Losing state or backups degrades to a larger context, never to a
   changed history.
5. **Prefix stability with oldest-first cuts, plus controlled floor resets.**
   The latest card is the floor and only results to its right are eligible;
   cards are deterministic; candidates are cut by index ascending so the floor
   advances monotonically. Cutting newest-first was rejected: it would push the
   floor to the newest card and permanently strand older candidates to its
   left. Old full cards are downgraded to minimal archived pointer cards
   (`cardTier: "archived"`, no preview, recall metadata kept) when their active
   token total exceeds `CardFloorBudget` at a user-task boundary, when usage
   passes `FloorResetTokens` inside a long task, or after a successful
   compaction. This trades one amortized cache reset for a lower floor instead
   of paying a permanently high floor on every step.
6. **One token estimator.** Fix `internal/compaction`'s `contentListChars` to
   weighted runes (ASCII 1, CJK/kana/hangul 6, other non-ASCII 2, divided by 4)
   and route `CompactionMessage.Summary` and the sidecar's summary token figure
   through the same helper. `internal/livecompact` keeps no estimator of its
   own; card previews are budgeted in tokens (`CardExcerptTokens = 500`, head
   300 / tail 200) with rune-boundary truncation. This is a global behavior
   change independent of the switch: Chinese sessions estimate about twice the
   old byte/4 figure, so auto-compaction triggers earlier and
   `FindCutPoint`'s `KeepRecentTokens` retains fewer recent messages in Chinese.
   Three display/fallback estimates remain outside the Go context-accounting
   scale (`internal/runtime/task.go`, `internal/cli/tui/spinner.go`,
   `desktop/apps/desktop-tauri/src/lib/context-usage.ts`).
7. **Durable edit table with double hashes.** State lives at
   `<scratchDir>/live-compact/state.json` where `scratchDir` is
   `params.ScratchDir` (falling back to `PI_DESKTOP_DATA_DIR/scratch/<sid>`).
   Each cut records both `originalHash` and `cardHash`; `Replay` verifies both
   and `Load` rejects foreign `sessionId` or unsupported `schemaVersion`.
   `stats` is recomputed from cuts and stamped `estimator: weighted-rune-v1`; a
   changed estimator reconciles token fields instead of discarding cards.
8. **Turn switch handling at the runtime reuse entry point.**
   `RuntimeFor` calls `RestoreLiveCompact` before `UpdateParams`: on→off
   restores existing live cards from the in-memory original map (falling back
   to backups outside the lock), a ScratchDir change restores old cards before
   switching directories, and a restore failure disposes and rebuilds the
   runtime from the host transcript. Toggling the recall tool rebuilds the
   runtime through `Matches`.
9. **Compaction compatibility.** `persistCompaction` replays the edit table onto
   the host-rebuilt messages before comparing signatures (archived cards replay
   identically). Threshold, manual `Compact`, and `compactOverflow` prune cuts
   only after a successful checkpoint persist and then archive any full cards
   left in the retained tail; a failed persist keeps the cuts. Subagents never
   participate.
10. **Scratch lifecycle.** Fix host-core `scratch::sweep` to judge staleness by
    the newest mtime anywhere in the session directory tree, so nested writes
    (`tool-output`, `live-compact/state.json`) keep an active session alive.
11. Keep the D200 / ADR 0061 boundary: auto-compaction budgets remain
    non-configurable. The new Settings card controls only the independent,
    default-off Live Compact capability, and Settings search indexes only its
    own keys.
12. Ship an optional `LiveCompactRecall` tool (registered only when explicitly
    enabled) and a read-only `pi-desktop/liveCompact/stats` RPC. No new database
    migration: settings are stored as JSON.

## Consequences

- The sidecar owns a durable edit table under the session scratch directory and
  replays it every time history is rebuilt (`NewSession` and
  `RefreshIfChanged`). Replay is gated by the *current* prompt's setting.
- `RefreshIfChanged` replays cards onto the host snapshot **before** comparing
  message signatures, or card-bearing live context looks like a host rewrite and
  is rolled back to the original text.
- Cards can postpone an LLM summary; total usage and single-result sizes share
  the weighted-rune estimator, while three display-only estimates remain on
  their own scales as listed above.
- One more per-turn hook does file I/O (backup + atomic state write) and
  compaction persistence does one extra replay; the scratch directory and its
  cleanup rules become part of the runtime contract.
- Chinese sessions compact earlier than before; this is an intentional
  correction of a 2x underestimate and is documented in the spec and CHANGELOG.

## Alternatives

- Port `pi-live-compact` as an extension: rejected; `context`,
  `session_before_compact` and `compact` are not exposed by the current
  extension channel, and adding them widens the protocol.
- Extend auto-compaction with a cheaper pre-summary step: rejected; D200 keeps
  its budgets derived from the window and never user-tunable.
- Cut without a backup (smaller scratch footprint): rejected; a card must be
  recoverable, and the backup path already exists for spill.
- Cut newest-first: rejected; with the latest-card floor it strands older
  results permanently.
- A second CJK estimator inside Live Compact: rejected; two scales make
  thresholds and saved-token stats incomparable, so the shared estimator is
  fixed instead.
- Add turn-internal cuts or a "compacted" UI badge: out of scope; the reference
  implementation only does `turn_end`, and the user chose to leave the UI
  unchanged.
