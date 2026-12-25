package runtime

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/smallnest/pigo/desktop/sidecar/internal/protocol"
	"github.com/smallnest/pigo/internal/agentcore"
	"github.com/smallnest/pigo/internal/compaction"
	"github.com/smallnest/pigo/internal/livecompact"
	pigoruntime "github.com/smallnest/pigo/internal/runtime"
)

// liveCompactRuntime owns the durable edit table for one session. It is created
// only when a usable scratch directory exists (params.ScratchDir, falling back
// to PI_DESKTOP_DATA_DIR/scratch/<sid>); otherwise the feature is disabled so
// tests and restricted environments degrade safely.
type liveCompactRuntime struct {
	mu        sync.Mutex
	dir       string
	sessionID string
	state     livecompact.State
	turnIndex int
	// originals caches the pre-cut text of cards created in this process, so
	// turning the switch off can restore them without reading backups.
	originals map[string]string
}

func newLiveCompactRuntime(scratchDir, sessionID string) *liveCompactRuntime {
	dir := strings.TrimSpace(scratchDir)
	if dir == "" || !safeSessionID(sessionID) {
		return nil
	}
	state, err := livecompact.Load(dir, sessionID)
	if err != nil {
		// A corrupted state is not fatal: the session simply starts from the
		// original tool results.
		state = livecompact.State{SchemaVersion: livecompact.SchemaVersion, SessionID: sessionID}
	}
	return &liveCompactRuntime{
		dir:       dir,
		sessionID: sessionID,
		state:     state,
		originals: map[string]string{},
	}
}

// resolveLiveCompactScratchDir picks the per-session scratch root. The prompt's
// ScratchDir is authoritative; PI_DESKTOP_DATA_DIR is only a compatibility
// fallback for hosts that do not send one.
func resolveLiveCompactScratchDir(params protocol.PromptParams, sessionID string) string {
	if dir := strings.TrimSpace(params.ScratchDir); dir != "" {
		return dir
	}
	if dataDir := strings.TrimSpace(os.Getenv("PI_DESKTOP_DATA_DIR")); dataDir != "" && safeSessionID(sessionID) {
		return filepath.Join(dataDir, "scratch", sessionID)
	}
	return ""
}

func cloneState(state livecompact.State) livecompact.State {
	state.Cuts = append([]livecompact.CutRecord(nil), state.Cuts...)
	return state
}

func liveCompactEnabled(params protocol.PromptParams) bool {
	p := params.LiveCompact
	return p != nil && p.Enabled != nil && *p.Enabled
}

// liveCompactOptions resolves the rule set for one evaluation. The window comes
// from the loop config (UpdateParams may override the model's own window), so
// the start/pressure lines stay aligned with auto-compaction. maxOutputTokens
// reserves room for the next model response when capping the pressure line.
func (s *Session) liveCompactOptions(params protocol.PromptParams, window, maxOutputTokens int) livecompact.Options {
	opts := livecompact.DefaultOptionsWithOutput(window, maxOutputTokens)
	p := params.LiveCompact
	if p == nil {
		return opts
	}
	if p.Enabled != nil {
		opts.Enabled = *p.Enabled
	}
	if p.StartTokens != nil && *p.StartTokens > 0 {
		opts.StartTokens = *p.StartTokens
	}
	if p.KeepRounds != nil && *p.KeepRounds >= 0 {
		opts.KeepRounds = *p.KeepRounds
	}
	if p.ChunkMinTokens != nil && *p.ChunkMinTokens > 0 {
		opts.ChunkMinTokens = *p.ChunkMinTokens
	}
	if p.RequireBackup != nil {
		opts.RequireBackup = *p.RequireBackup
	}
	if p.RecallTool != nil {
		opts.HidePaths = *p.RecallTool
	}
	return opts
}

// liveCompactBackup is the BackupStore handed to livecompact.Select. It reuses
// the content-addressed spill path so the card's "Full output" can be paged with
// the ordinary Read tool and backups deduplicate with existing spill files.
func (s *Session) liveCompactBackup(text string) (string, error) {
	lc := s.liveCompact
	if lc == nil {
		return "", fmt.Errorf("livecompact: runtime not available")
	}
	path, ok := storeToolOutputText(lc.dir, s.sessionID, text)
	if !ok {
		return "", fmt.Errorf("livecompact: backup write failed")
	}
	return path, nil
}

func (s *Session) maxOutputTokensLocked(params protocol.PromptParams) int {
	if cfg := params.Provider.ModelConfig; cfg != nil && cfg.MaxTokens > 0 {
		return cfg.MaxTokens
	}
	return s.model.MaxOutputTokens
}

func (s *Session) unreadToolCallsLocked() map[string]bool {
	unread := make(map[string]bool, len(s.turnToolCalls))
	for id := range s.turnToolCalls {
		unread[id] = true
	}
	return unread
}

// selectAndApplyLiveCompact runs one selection pass and applies it fail-closed.
func (s *Session) selectAndApplyLiveCompact(agentCtx *agentcore.AgentContext, opts livecompact.Options, usage livecompact.Usage, unread map[string]bool, emergency bool) (*pigoruntime.TurnUpdate, string) {
	lc := s.liveCompact
	if lc == nil {
		return nil, "disabled"
	}
	var cuts []livecompact.Cut
	var reason string
	if emergency {
		cuts, reason = livecompact.SelectEmergency(agentCtx.Messages, opts, usage, unread, s.liveCompactBackup)
	} else {
		cuts, reason = livecompact.Select(agentCtx.Messages, opts, usage, unread, s.liveCompactBackup)
	}
	if len(cuts) == 0 {
		return nil, reason
	}
	originals := make(map[string]string, len(cuts))
	for i := range cuts {
		cuts[i].BackupBytes = fileSize(cuts[i].BackupPath)
		if tr, ok := toolResultText(agentCtx.Messages, cuts[i].ToolCallID); ok {
			originals[cuts[i].ToolCallID] = tr
		}
	}
	updated := livecompact.Apply(agentCtx.Messages, cuts)

	// Build the next state on a copy and persist it outside the lock; a failed
	// save must leave the in-memory state untouched (fail-closed).
	lc.mu.Lock()
	next := cloneState(lc.state)
	turnIndex := lc.turnIndex + 1
	lc.mu.Unlock()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	next.AddCuts(cuts, turnIndex, now)
	if err := livecompact.Save(lc.dir, lc.sessionID, next); err != nil {
		logf(s.logger, "session %s: live compact: state not saved: %v", s.sessionID, err)
		return nil, "save_failed"
	}
	lc.mu.Lock()
	lc.state = next
	lc.turnIndex = turnIndex
	for id, text := range originals {
		lc.originals[id] = text
	}
	lc.mu.Unlock()
	logf(s.logger, "session %s: live compact: %d cuts", s.sessionID, len(cuts))
	return &pigoruntime.TurnUpdate{Messages: &updated}, "evaluated"
}

// prepareNextTurn is the RunConfig.PrepareNextTurn hook. It runs on every
// turn_end, before maybeAutoCompact, and only ever changes the model-facing
// message list.
func (s *Session) prepareNextTurn(ctx context.Context, agentCtx *agentcore.AgentContext) *pigoruntime.TurnUpdate {
	lc := s.liveCompact
	if lc == nil {
		return nil
	}
	defer func() {
		s.mu.Lock()
		s.turnToolCalls = map[string]struct{}{}
		s.mu.Unlock()
	}()

	s.mu.Lock()
	unread := s.unreadToolCallsLocked()
	params := s.params
	window := s.runCfg.LoopConfig.ContextWindow
	maxOutput := s.maxOutputTokensLocked(params)
	s.mu.Unlock()

	opts := s.liveCompactOptions(params, window, maxOutput)
	msgs := agentCtx.Messages
	usage := livecompact.Usage{Tokens: compaction.EstimateContextTokens(msgs).Tokens, Window: window}
	msgs, usage, archived := s.archiveLiveCompactForUsage(msgs, opts, usage)
	workCtx := *agentCtx
	workCtx.Messages = msgs
	update, reason := s.selectAndApplyLiveCompact(&workCtx, opts, usage, unread, false)
	if update == nil {
		if reason != "disabled" && reason != "below_start" {
			logf(s.logger, "session %s: live compact: %s", s.sessionID, reason)
		}
		if archived {
			return &pigoruntime.TurnUpdate{Messages: &msgs}
		}
		return nil
	}
	return update
}

// beforeModelRequest is the RunConfig.BeforeModelRequest hook. It is the last
// safety net before a provider request: when usage reaches the pressure line or
// reserving maxOutputTokens would overrun the window, it runs an emergency pass
// that can cut past MaxCuts down to EmergencyTargetTokens.
func (s *Session) beforeModelRequest(ctx context.Context, agentCtx *agentcore.AgentContext) *pigoruntime.TurnUpdate {
	if s.liveCompact == nil {
		return nil
	}
	s.mu.Lock()
	params := s.params
	window := s.runCfg.LoopConfig.ContextWindow
	maxOutput := s.maxOutputTokensLocked(params)
	unread := s.unreadToolCallsLocked()
	s.mu.Unlock()

	opts := s.liveCompactOptions(params, window, maxOutput)
	if !opts.Enabled || window <= 0 {
		return nil
	}
	msgs := agentCtx.Messages
	usage := livecompact.Usage{Tokens: compaction.EstimateContextTokens(msgs).Tokens, Window: window}
	msgs, usage, archived := s.archiveLiveCompactForUsage(msgs, opts, usage)
	if usage.Tokens < opts.StartTokens {
		if archived {
			return &pigoruntime.TurnUpdate{Messages: &msgs}
		}
		return nil
	}
	safe := livecompact.SafePromptTokens(window, maxOutput)
	overBudget := safe > 0 && usage.Tokens > safe
	if !overBudget && (opts.PressureTokens <= 0 || usage.Tokens < opts.PressureTokens) {
		if archived {
			return &pigoruntime.TurnUpdate{Messages: &msgs}
		}
		return nil
	}
	workCtx := *agentCtx
	workCtx.Messages = msgs
	update, reason := s.selectAndApplyLiveCompact(&workCtx, opts, usage, unread, true)
	if update == nil {
		if reason != "disabled" && reason != "below_start" && reason != "no_candidates" {
			logf(s.logger, "session %s: live compact pre-request: %s", s.sessionID, reason)
		}
		if archived {
			return &pigoruntime.TurnUpdate{Messages: &msgs}
		}
		return nil
	}
	return update
}

// archiveLiveCompactFloor converts full cards to minimal archived pointers when
// the active full-card floor exceeds CardFloorBudget. The state is saved before
// the message list is handed back, so a failed save leaves both untouched.
func (s *Session) archiveLiveCompactFloor(msgs agentcore.MessageList, opts livecompact.Options, keepRecentRounds int, requireBudget bool) (agentcore.MessageList, bool) {
	lc := s.liveCompact
	if lc == nil || !opts.Enabled {
		return msgs, false
	}
	lc.mu.Lock()
	state := cloneState(lc.state)
	lc.mu.Unlock()
	if requireBudget && livecompact.ActiveCardTokens(state) <= opts.CardFloorBudget {
		return msgs, false
	}
	updated, next, count := livecompact.ArchiveCards(msgs, state, opts, keepRecentRounds)
	if count == 0 {
		return msgs, false
	}
	if err := livecompact.Save(lc.dir, lc.sessionID, next); err != nil {
		logf(s.logger, "session %s: live compact: archive state not saved: %v", s.sessionID, err)
		return msgs, false
	}
	lc.mu.Lock()
	lc.state = next
	lc.mu.Unlock()
	logf(s.logger, "session %s: live compact: archived %d cards", s.sessionID, count)
	return updated, true
}

// archiveLiveCompactForUsage triggers a mid-task floor reset once context
// usage reaches FloorResetTokens and active full cards exceed CardFloorBudget.
// It protects the newest KeepRounds rounds from archiving.
func (s *Session) archiveLiveCompactForUsage(msgs agentcore.MessageList, opts livecompact.Options, usage livecompact.Usage) (agentcore.MessageList, livecompact.Usage, bool) {
	if !opts.Enabled || opts.FloorResetTokens <= 0 || usage.Tokens < opts.FloorResetTokens {
		return msgs, usage, false
	}
	updated, changed := s.archiveLiveCompactFloor(msgs, opts, opts.KeepRounds, true)
	if !changed {
		return msgs, usage, false
	}
	usage.Tokens = compaction.EstimateContextTokens(updated).Tokens
	return updated, usage, true
}

// archiveLiveCompactOnPrompt runs at a user-task boundary, before the new user
// message is appended. All existing full cards belong to earlier tasks, so they
// are archived in one batch when the floor exceeds the budget.
func (s *Session) archiveLiveCompactOnPrompt() {
	if s.liveCompact == nil {
		return
	}
	s.mu.Lock()
	params := s.params
	window := s.runCfg.LoopConfig.ContextWindow
	maxOutput := s.maxOutputTokensLocked(params)
	msgs := append(agentcore.MessageList(nil), s.agentCtx.Messages...)
	s.mu.Unlock()
	opts := s.liveCompactOptions(params, window, maxOutput)
	updated, changed := s.archiveLiveCompactFloor(msgs, opts, 0, true)
	if !changed {
		return
	}
	s.mu.Lock()
	s.agentCtx.Messages = updated
	s.mu.Unlock()
}

// archiveLiveCompactAfterCompaction runs after a successful compaction
// checkpoint: the prefix already changed, so archiving remaining full cards is
// folded into the same cache reset.
func (s *Session) archiveLiveCompactAfterCompaction() {
	if s.liveCompact == nil {
		return
	}
	s.mu.Lock()
	params := s.params
	window := s.runCfg.LoopConfig.ContextWindow
	maxOutput := s.maxOutputTokensLocked(params)
	msgs := append(agentcore.MessageList(nil), s.agentCtx.Messages...)
	s.mu.Unlock()
	opts := s.liveCompactOptions(params, window, maxOutput)
	updated, changed := s.archiveLiveCompactFloor(msgs, opts, 0, false)
	if !changed {
		return
	}
	s.mu.Lock()
	s.agentCtx.Messages = updated
	s.mu.Unlock()
}

func fileSize(path string) int64 {
	if path == "" {
		return 0
	}
	if info, err := os.Stat(path); err == nil {
		return info.Size()
	}
	return 0
}

func toolResultText(msgs agentcore.MessageList, toolCallID string) (string, bool) {
	for _, msg := range msgs {
		if tr, ok := msg.(agentcore.ToolResultMessage); ok && tr.ToolCallID == toolCallID {
			return livecompact.TextOf(tr.Content), true
		}
	}
	return "", false
}

// replayLiveCompact restores cards after the model-facing history is rebuilt.
// The gate is the *current* prompt's setting: switching the switch off must
// turn the snapshot back into original text on the very next prompt.
func (s *Session) replayLiveCompact(msgs agentcore.MessageList, params protocol.PromptParams) agentcore.MessageList {
	lc := s.liveCompact
	if lc == nil || !liveCompactEnabled(params) {
		return msgs
	}
	lc.mu.Lock()
	state := cloneState(lc.state)
	lc.mu.Unlock()
	if livecompact.ReconcileEstimates(msgs, &state) {
		if err := livecompact.Save(lc.dir, lc.sessionID, state); err != nil {
			logf(s.logger, "session %s: live compact: reconciled state not saved: %v", s.sessionID, err)
		}
		lc.mu.Lock()
		lc.state = state
		lc.mu.Unlock()
	}
	// Cache originals for the cards that are about to be replayed so a later
	// on->off toggle can restore them from memory instead of reading backups.
	records := make(map[string]livecompact.CutRecord, len(state.Cuts))
	for _, rec := range state.Cuts {
		records[rec.ToolCallID] = rec
	}
	originals := make(map[string]string)
	for _, msg := range msgs {
		tr, ok := msg.(agentcore.ToolResultMessage)
		if !ok {
			continue
		}
		rec, ok := records[tr.ToolCallID]
		if !ok {
			continue
		}
		text := livecompact.TextOf(tr.Content)
		if text == "" || livecompact.IsCard(text) {
			continue
		}
		if rec.OriginalHash == livecompact.TextHash(text) {
			originals[tr.ToolCallID] = text
		}
	}
	if len(originals) > 0 {
		lc.mu.Lock()
		for id, text := range originals {
			lc.originals[id] = text
		}
		lc.mu.Unlock()
	}
	return livecompact.Replay(msgs, state)
}

// pruneLiveCompact drops cuts whose tool results are gone after a compaction.
// It persists a copy outside the lock and only swaps the in-memory state on a
// successful save.
func (s *Session) pruneLiveCompact(msgs agentcore.MessageList) bool {
	lc := s.liveCompact
	if lc == nil {
		return false
	}
	lc.mu.Lock()
	before := len(lc.state.Cuts)
	next := cloneState(lc.state)
	lc.mu.Unlock()
	if before == 0 {
		return false
	}
	livecompact.Prune(msgs, &next)
	if len(next.Cuts) == before {
		return false
	}
	if err := livecompact.Save(lc.dir, lc.sessionID, next); err != nil {
		logf(s.logger, "session %s: live compact: prune state not saved: %v", s.sessionID, err)
		return false
	}
	lc.mu.Lock()
	lc.state = next
	lc.mu.Unlock()
	return true
}

// RestoreLiveCompact runs at the runtime reuse entry point (RuntimeFor), before
// UpdateParams. It handles the three cases that cannot be expressed by a
// per-prompt gate alone:
//
//   - on -> off: cards already in the live context are restored to the original
//     text (from the in-memory originals map, falling back to backups);
//   - ScratchDir change: restore the old cards, switch directories, load the
//     new state and replay it when the feature is enabled;
//   - first-time scratch dir availability: create the runtime.
//
// A restore failure is returned so the caller can dispose and rebuild the
// runtime from the host transcript.
//
// While a manual compaction is in flight the live context belongs to the
// compaction path (it reads and replaces agentCtx.Messages outside s.mu), so
// this is a no-op: RuntimeFor already answers AGENT_BUSY for a compacting
// session, and skipping here keeps the cards intact so the next prompt after
// the compaction still performs the restore.
func (s *Session) RestoreLiveCompact(params protocol.PromptParams) error {
	newScratch := resolveLiveCompactScratchDir(params, s.sessionID)
	s.mu.Lock()
	if s.disposed || s.compacting {
		s.mu.Unlock()
		return nil
	}
	lc := s.liveCompact
	oldParams := s.params
	s.mu.Unlock()
	if lc == nil && newScratch == "" {
		return nil
	}
	oldEnabled := liveCompactEnabled(oldParams)
	newEnabled := liveCompactEnabled(params)
	dirChanged := (lc == nil && newScratch != "") || (lc != nil && lc.dir != newScratch)

	if lc != nil && !dirChanged && oldEnabled && !newEnabled {
		return s.restoreLiveCompactCards(lc)
	}
	if !dirChanged {
		return nil
	}
	if lc != nil {
		if err := s.restoreLiveCompactCards(lc); err != nil {
			return err
		}
	}
	next := newLiveCompactRuntime(newScratch, s.sessionID)
	if next != nil && newEnabled {
		s.mu.Lock()
		msgs := append(agentcore.MessageList(nil), s.agentCtx.Messages...)
		s.mu.Unlock()
		replayed := livecompact.Replay(msgs, next.state)
		s.mu.Lock()
		s.agentCtx.Messages = replayed
		s.mu.Unlock()
	}
	s.mu.Lock()
	s.liveCompact = next
	s.scratchDir = newScratch
	s.mu.Unlock()
	return nil
}

// restoreLiveCompactCards replaces cards in the live context back with their
// original text. It never holds s.mu while reading backups.
func (s *Session) restoreLiveCompactCards(lc *liveCompactRuntime) error {
	s.mu.Lock()
	msgs := append(agentcore.MessageList(nil), s.agentCtx.Messages...)
	s.mu.Unlock()
	lc.mu.Lock()
	state := cloneState(lc.state)
	memory := make(map[string]string, len(lc.originals))
	for id, text := range lc.originals {
		memory[id] = text
	}
	lc.mu.Unlock()

	records := make(map[string]livecompact.CutRecord, len(state.Cuts))
	for _, rec := range state.Cuts {
		records[rec.ToolCallID] = rec
	}
	restore := make(map[string]string)
	for _, msg := range msgs {
		tr, ok := msg.(agentcore.ToolResultMessage)
		if !ok || !livecompact.IsCard(livecompact.TextOf(tr.Content)) {
			continue
		}
		rec, ok := records[tr.ToolCallID]
		if !ok {
			return fmt.Errorf("live compact: no state record for card %s", tr.ToolCallID)
		}
		text, ok := memory[tr.ToolCallID]
		if !ok || text == "" {
			if rec.BackupPath == "" {
				return fmt.Errorf("live compact: no backup for card %s", tr.ToolCallID)
			}
			data, err := os.ReadFile(rec.BackupPath)
			if err != nil {
				return fmt.Errorf("live compact: read backup for %s: %w", tr.ToolCallID, err)
			}
			text = string(data)
		}
		if rec.OriginalHash != "" && livecompact.TextHash(text) != rec.OriginalHash {
			return fmt.Errorf("live compact: backup for %s does not match originalHash", tr.ToolCallID)
		}
		restore[tr.ToolCallID] = text
	}
	if len(restore) == 0 {
		return nil
	}
	restored := livecompact.RestoreCards(msgs, restore)
	s.mu.Lock()
	s.agentCtx.Messages = restored
	s.mu.Unlock()
	lc.mu.Lock()
	for id := range restore {
		delete(lc.originals, id)
	}
	lc.mu.Unlock()
	return nil
}

// liveCompactRecallEnabled reports whether the recall tool should be registered
// for this prompt's settings.
func (s *Session) liveCompactRecallEnabled(params protocol.PromptParams) bool {
	p := params.LiveCompact
	return s.liveCompact != nil && liveCompactEnabled(params) &&
		p.RecallTool != nil && *p.RecallTool
}
