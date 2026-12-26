package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/smallnest/pigo/desktop/sidecar/internal/jsonrpc"
	"github.com/smallnest/pigo/desktop/sidecar/internal/protocol"
	"github.com/smallnest/pigo/internal/agentcore"
	"github.com/smallnest/pigo/internal/compaction"
	"github.com/smallnest/pigo/internal/livecompact"
	"github.com/smallnest/pigo/internal/provider"
)

func lcBool(v bool) *bool { return &v }
func lcInt(v int) *int    { return &v }

func lcLongText(tag string) string {
	return tag + "\n" + strings.Repeat("output line with some content\n", 220)
}

// lcRows builds a transcript whose rebuilt message list has one assistant
// tool-call batch followed by one tool result per round, matching the shape
// livecompact's round detection expects.
func lcRows(rounds int) []historyMessage {
	rows := []historyMessage{{ID: "u1", Role: "user", Content: "start"}}
	for i := 0; i < rounds; i++ {
		id := "call-" + string(rune('a'+i))
		rows = append(rows,
			historyMessage{ID: "a-" + id, Role: "assistant"},
			historyMessage{ID: "t-" + id, Role: "tool", Content: lcLongText(id),
				ToolCallID: id, ToolName: "Bash"})
	}
	rows = append(rows, historyMessage{ID: "u2", Role: "user", Content: "current task"})
	rows = append(rows,
		historyMessage{ID: "a-call-current", Role: "assistant"},
		historyMessage{ID: "t-call-current", Role: "tool", Content: lcLongText("call-current"),
			ToolCallID: "call-current", ToolName: "Bash"})
	return rows
}

// lcRowsN is lcRows with stable zero-padded tool-call ids for tests that need
// more than 26 rounds.
func lcRowsN(rounds int) []historyMessage {
	rows := []historyMessage{{ID: "u1", Role: "user", Content: "start"}}
	for i := 0; i < rounds; i++ {
		id := fmt.Sprintf("call-%02d", i)
		rows = append(rows,
			historyMessage{ID: "a-" + id, Role: "assistant"},
			historyMessage{ID: "t-" + id, Role: "tool", Content: lcLongText(id),
				ToolCallID: id, ToolName: "Bash"})
	}
	rows = append(rows, historyMessage{ID: "u2", Role: "user", Content: "current task"})
	rows = append(rows,
		historyMessage{ID: "a-call-current", Role: "assistant"},
		historyMessage{ID: "t-call-current", Role: "tool", Content: lcLongText("call-current"),
			ToolCallID: "call-current", ToolName: "Bash"})
	return rows
}

func lcSession(t *testing.T, dataDir string, enabled, recall bool) *Session {
	t.Helper()
	params := protocol.PromptParams{
		SessionID:  "session-1",
		ScratchDir: dataDir,
		LiveCompact: &protocol.LiveCompactParams{
			Enabled:     lcBool(enabled),
			StartTokens: lcInt(1000),
			RecallTool:  lcBool(recall),
		},
	}
	s := &Session{
		sessionID:     "session-1",
		params:        params,
		scratchDir:    dataDir,
		toolErrors:    map[string]bool{},
		turnToolCalls: map[string]struct{}{},
		agentCtx:      &agentcore.AgentContext{},
		liveCompact:   newLiveCompactRuntime(dataDir, "session-1"),
	}
	s.runCfg.LoopConfig.ContextWindow = 200000
	if s.liveCompact == nil {
		t.Fatal("live compact runtime must be available for a temp data dir")
	}
	return s
}

func lcToolResults(msgs agentcore.MessageList) int {
	n := 0
	for _, msg := range msgs {
		if _, ok := msg.(agentcore.ToolResultMessage); ok {
			n++
		}
	}
	return n
}

func lcCardCount(msgs agentcore.MessageList) int {
	n := 0
	for _, msg := range msgs {
		if tr, ok := msg.(agentcore.ToolResultMessage); ok && livecompact.IsCard(livecompact.TextOf(tr.Content)) {
			n++
		}
	}
	return n
}

func TestLiveCompactPrepareNextTurnProducesCards(t *testing.T) {
	dataDir := t.TempDir()
	s := lcSession(t, dataDir, true, false)
	original := historyToMessages(lcRows(5), provider.Model{})
	s.agentCtx.Messages = original
	s.turnToolCalls["call-current"] = struct{}{}

	update := s.prepareNextTurn(context.Background(), s.agentCtx)
	if update == nil || update.Messages == nil {
		t.Fatal("expected a TurnUpdate with cards")
	}
	updated := *update.Messages
	if len(updated) != len(original) || lcToolResults(updated) != lcToolResults(original) {
		t.Fatalf("message shape changed: %d -> %d", len(original), len(updated))
	}
	if lcCardCount(updated) != 3 {
		t.Fatalf("expected 3 cards, got %d", lcCardCount(updated))
	}
	for i := range original {
		before, ok := original[i].(agentcore.ToolResultMessage)
		if !ok {
			continue
		}
		after := updated[i].(agentcore.ToolResultMessage)
		if before.ToolCallID != after.ToolCallID || before.ToolName != after.ToolName {
			t.Fatal("tool result identity changed")
		}
	}
	// State and backups are durable.
	statePath := livecompact.StatePath(dataDir, "session-1")
	if _, err := os.Stat(statePath); err != nil {
		t.Fatalf("state file missing: %v", err)
	}
	state, err := livecompact.Load(dataDir, "session-1")
	if err != nil || len(state.Cuts) != 3 {
		t.Fatalf("unexpected state: %v %+v", err, state)
	}
	for _, rec := range state.Cuts {
		if _, err := os.Stat(rec.BackupPath); err != nil {
			t.Fatalf("backup missing for %s: %v", rec.ToolCallID, err)
		}
	}
	if len(s.turnToolCalls) != 0 {
		t.Fatal("current-turn tool calls must be cleared")
	}
}

func TestLiveCompactDisabledByDefault(t *testing.T) {
	dataDir := t.TempDir()
	s := lcSession(t, dataDir, false, false)
	s.agentCtx.Messages = historyToMessages(lcRows(5), provider.Model{})
	// A missing settings object is also disabled.
	s.params.LiveCompact = nil
	if update := s.prepareNextTurn(context.Background(), s.agentCtx); update != nil {
		t.Fatal("disabled live compact must not change the context")
	}
	if lcCardCount(s.agentCtx.Messages) != 0 {
		t.Fatal("cards produced while disabled")
	}
	if _, err := os.Stat(livecompact.StatePath(dataDir, "session-1")); !os.IsNotExist(err) {
		t.Fatal("state file must not be created while disabled")
	}
}

func TestLiveCompactReplayGateFollowsCurrentPrompt(t *testing.T) {
	dataDir := t.TempDir()
	s := lcSession(t, dataDir, true, false)
	original := historyToMessages(lcRows(5), provider.Model{})
	s.agentCtx.Messages = original
	if update := s.prepareNextTurn(context.Background(), s.agentCtx); update == nil {
		t.Fatal("expected cuts")
	}
	on := s.params
	off := on
	off.LiveCompact = &protocol.LiveCompactParams{Enabled: lcBool(false), StartTokens: lcInt(1000)}
	if got := lcCardCount(s.replayLiveCompact(original, on)); got != 3 {
		t.Fatalf("enabled replay should restore 3 cards, got %d", got)
	}
	if got := lcCardCount(s.replayLiveCompact(original, off)); got != 0 {
		t.Fatalf("disabled replay must restore originals, got %d cards", got)
	}
}

func TestLiveCompactRefreshDoesNotRollBackCards(t *testing.T) {
	dataDir := t.TempDir()
	rows := lcRows(5)
	host := &fakeHost{sessionMessages: rows}
	s := lcSession(t, dataDir, true, false)
	s.host = host
	s.model = provider.Model{}
	s.agentCtx.Messages = historyToMessages(rows, s.model)
	update := s.prepareNextTurn(context.Background(), s.agentCtx)
	if update == nil || update.Messages == nil {
		t.Fatal("expected cuts")
	}
	// The loop applies TurnUpdate through applyTurnUpdate; do the same here.
	s.agentCtx.Messages = *update.Messages
	liveCards := lcCardCount(s.agentCtx.Messages)
	if liveCards == 0 {
		t.Fatal("live context has no cards")
	}
	if err := s.RefreshIfChanged(context.Background(), s.params); err != nil {
		t.Fatal(err)
	}
	if got := lcCardCount(s.agentCtx.Messages); got != liveCards {
		t.Fatalf("refresh rolled back cards: %d -> %d", liveCards, got)
	}
}

func TestLiveCompactRecallToggleRebuildsRuntime(t *testing.T) {
	s := lcSession(t, t.TempDir(), true, false)
	s.mode = normalizeMode(s.params.Mode)
	s.apiStyle = resolveAPIStyle(s.params.Provider.APIStyle, s.params.Provider.ModelConfig)
	s.baseURL = providerBaseURL(s.params.Provider)
	s.model = provider.Model{Provider: s.params.Provider.ID, ID: s.params.Provider.ModelID}
	if !s.Matches(s.params) {
		t.Fatal("an unchanged binding must match")
	}
	withRecall := s.params
	withRecall.LiveCompact = &protocol.LiveCompactParams{
		Enabled: lcBool(true), StartTokens: lcInt(1000), RecallTool: lcBool(true),
	}
	if s.Matches(withRecall) {
		t.Fatal("recallTool is registered at construction, so its toggle must rebuild")
	}
	disabled := s.params
	disabled.LiveCompact = &protocol.LiveCompactParams{Enabled: lcBool(false)}
	if !s.Matches(disabled) {
		t.Fatal("the enabled flag is read per prompt and needs no rebuild")
	}
}

func TestLiveCompactPruneAfterCompaction(t *testing.T) {
	dataDir := t.TempDir()
	s := lcSession(t, dataDir, true, false)
	original := historyToMessages(lcRows(5), provider.Model{})
	s.agentCtx.Messages = original
	if update := s.prepareNextTurn(context.Background(), s.agentCtx); update == nil {
		t.Fatal("expected cuts")
	}
	// A card whose tool result survives the compaction stays in the edit table.
	surviving := agentcore.MessageList{}
	for _, msg := range original {
		if tr, ok := msg.(agentcore.ToolResultMessage); ok && tr.ToolCallID == "call-a" {
			surviving = append(surviving, msg)
		}
	}
	if !s.pruneLiveCompact(surviving) {
		t.Fatal("partial prune should report a change")
	}
	state, err := livecompact.Load(dataDir, "session-1")
	if err != nil || len(state.Cuts) != 1 || state.Cuts[0].ToolCallID != "call-a" {
		t.Fatalf("partial prune kept the wrong cuts: %v %+v", err, state)
	}
	// Compaction keeps only the summary: no tool results survive.
	compacted := agentcore.MessageList{agentcore.CompactionMessage{
		RoleField: agentcore.RoleCompaction, Summary: "summary",
	}}
	if !s.pruneLiveCompact(compacted) {
		t.Fatal("prune should report a change")
	}
	state, err = livecompact.Load(dataDir, "session-1")
	if err != nil || len(state.Cuts) != 0 || state.Stats.Cuts != 0 {
		t.Fatalf("dangling cuts after compaction: %v %+v", err, state)
	}
}

func TestLiveCompactRefreshRollsBackWhenStateLostOrOriginalRewritten(t *testing.T) {
	t.Run("state lost", func(t *testing.T) {
		dataDir := t.TempDir()
		rows := lcRows(5)
		host := &fakeHost{sessionMessages: rows}
		s := lcSession(t, dataDir, true, false)
		s.host = host
		s.model = provider.Model{}
		s.agentCtx.Messages = historyToMessages(rows, s.model)
		update := s.prepareNextTurn(context.Background(), s.agentCtx)
		if update == nil {
			t.Fatal("expected cuts")
		}
		s.agentCtx.Messages = *update.Messages
		s.liveCompact.mu.Lock()
		s.liveCompact.state = livecompact.State{
			SchemaVersion: livecompact.SchemaVersion,
			SessionID:     "session-1",
		}
		s.liveCompact.mu.Unlock()
		if err := s.RefreshIfChanged(context.Background(), s.params); err != nil {
			t.Fatal(err)
		}
		if got := lcCardCount(s.agentCtx.Messages); got != 0 {
			t.Fatalf("state loss must fall back to host originals, got %d cards", got)
		}
	})
	t.Run("original rewritten", func(t *testing.T) {
		dataDir := t.TempDir()
		rows := lcRows(5)
		host := &fakeHost{sessionMessages: rows}
		s := lcSession(t, dataDir, true, false)
		s.host = host
		s.model = provider.Model{}
		s.agentCtx.Messages = historyToMessages(rows, s.model)
		update := s.prepareNextTurn(context.Background(), s.agentCtx)
		if update == nil {
			t.Fatal("expected cuts")
		}
		s.agentCtx.Messages = *update.Messages
		for i := range host.sessionMessages {
			if host.sessionMessages[i].Role == "tool" && host.sessionMessages[i].ToolCallID == "call-a" {
				host.sessionMessages[i].Content = "rewritten by host"
			}
		}
		if err := s.RefreshIfChanged(context.Background(), s.params); err != nil {
			t.Fatal(err)
		}
		text, _ := toolResultText(s.agentCtx.Messages, "call-a")
		if text != "rewritten by host" {
			t.Fatalf("rewritten text = %q, want host rewrite", text)
		}
		if livecompact.IsCard(text) {
			t.Fatal("tampered original must not be replaced by a card")
		}
	})
}

func TestLiveCompactRecallTool(t *testing.T) {
	dataDir := t.TempDir()
	s := lcSession(t, dataDir, true, true)
	s.agentCtx.Messages = historyToMessages(lcRows(5), provider.Model{})
	if update := s.prepareNextTurn(context.Background(), s.agentCtx); update == nil {
		t.Fatal("expected cuts")
	}
	state, err := livecompact.Load(dataDir, "session-1")
	if err != nil || len(state.Cuts) == 0 {
		t.Fatalf("no cuts to recall: %v", err)
	}
	id := state.Cuts[0].ToolCallID
	tool := newLiveCompactRecallTool(s)

	call := func(args string) string {
		t.Helper()
		result, err := tool.Execute(context.Background(), "recall-1", json.RawMessage(args), nil)
		if err != nil {
			t.Fatal(err)
		}
		return agentcore.ContentToText(result.Content)
	}
	runTool := func(toolCallID string, offset, limit int, pattern string) string {
		args := map[string]any{"toolCallId": toolCallID}
		if offset > 0 {
			args["offset"] = offset
		}
		if limit > 0 {
			args["limit"] = limit
		}
		if pattern != "" {
			args["pattern"] = pattern
		}
		raw, _ := json.Marshal(args)
		return call(string(raw))
	}

	text := runTool(id, 1, 0, "")
	if !strings.Contains(text, id) || !strings.Contains(text, "output line with some content") {
		t.Fatalf("recall did not return the original text: %q", text[:min(len(text), 200)])
	}
	if out := call(fmt.Sprintf(`{"toolCallId":%q,"offset":0}`, id)); !strings.Contains(out, "offset must be") {
		t.Fatalf("offset < 1 must be rejected, got %q", out)
	}
	if strings.Contains(runTool(id, 1, 99999, ""), "limit must be") == false {
		t.Fatal("limit above the cap must be rejected")
	}
	if !strings.Contains(runTool(id, 99999, 0, ""), "past the end") {
		t.Fatal("out-of-range offset must be rejected")
	}
	if !strings.Contains(runTool("does-not-exist", 1, 0, ""), "no backed-up result") {
		t.Fatal("unknown toolCallId must be rejected")
	}
	hits := runTool(id, 1, 0, "output line")
	if count := strings.Count(hits, "\nline "); count > 100 {
		t.Fatalf("pattern hits must be capped at 100, got %d", count)
	}
	if !strings.Contains(hits, "hits: 100 (capped)") {
		t.Fatalf("expected capped hit count, got %q", hits[:min(len(hits), 80)])
	}
	if !strings.Contains(runTool(id, 1, 0, "/output line/i"), "hits:") {
		t.Fatal("regex pattern must be supported")
	}

	// A state record pointing outside the session scratch directory is refused.
	s.liveCompact.mu.Lock()
	s.liveCompact.state.Cuts[0].BackupPath = filepath.Join(t.TempDir(), "outside.txt")
	s.liveCompact.mu.Unlock()
	_ = os.WriteFile(s.liveCompact.state.Cuts[0].BackupPath, []byte("secret"), 0o600)
	if _, err := s.recallOriginal(id, 1, recallDefaultLimit, ""); err == nil ||
		!strings.Contains(err.Error(), "outside this session") {
		t.Fatalf("out-of-scratch path must be rejected, got %v", err)
	}
	if !strings.Contains(runTool(id, 1, 0, ""), "outside this session") {
		t.Fatal("tool must surface the path rejection")
	}
}

func TestLiveCompactBeforeModelRequestCutsOverBudget(t *testing.T) {
	dataDir := t.TempDir()
	s := lcSession(t, dataDir, true, false)
	s.params.LiveCompact.StartTokens = nil
	s.params.LiveCompact.KeepRounds = nil
	s.params.Provider.ModelConfig = &protocol.ModelConfig{ContextWindow: 50000, MaxTokens: 25000}
	s.runCfg.LoopConfig.ContextWindow = 50000
	s.agentCtx.Messages = historyToMessages(lcRows(15), provider.Model{})

	opts := s.liveCompactOptions(s.params, 50000, 25000)
	if opts.PressureTokens != livecompact.SafePromptTokens(50000, 25000) {
		t.Fatalf("pressure = %d, want safe prompt %d", opts.PressureTokens, livecompact.SafePromptTokens(50000, 25000))
	}
	update := s.beforeModelRequest(context.Background(), s.agentCtx)
	if update == nil || update.Messages == nil {
		t.Fatal("expected a pre-request emergency TurnUpdate")
	}
	updated := *update.Messages
	s.agentCtx.Messages = updated
	if got := lcCardCount(updated); got == 0 {
		t.Fatal("expected emergency cards")
	}
	after := compaction.EstimateContextTokens(updated)
	if after.Tokens > opts.EmergencyTargetTokens {
		t.Fatalf("after emergency pass usage = %d, want <= target %d", after.Tokens, opts.EmergencyTargetTokens)
	}
	state, err := livecompact.Load(dataDir, "session-1")
	if err != nil || len(state.Cuts) != lcCardCount(updated) {
		t.Fatalf("state cuts = %d, cards = %d, err = %v", len(state.Cuts), lcCardCount(updated), err)
	}
	if update := s.beforeModelRequest(context.Background(), s.agentCtx); update != nil {
		t.Fatal("context shrinking below pressure must stop pre-request cut attempts")
	}
}

func TestLiveCompactPromptBoundaryArchivesOldCards(t *testing.T) {
	dataDir := t.TempDir()
	s := lcSession(t, dataDir, true, false)
	original := historyToMessages(lcRows(20), provider.Model{})
	s.agentCtx.Messages = append(agentcore.MessageList(nil), original...)

	for i := 0; i < 4; i++ {
		update := s.prepareNextTurn(context.Background(), s.agentCtx)
		if update == nil {
			break
		}
		s.agentCtx.Messages = *update.Messages
	}
	state, err := livecompact.Load(dataDir, "session-1")
	if err != nil {
		t.Fatal(err)
	}
	opts := s.liveCompactOptions(s.params, s.runCfg.LoopConfig.ContextWindow, 0)
	if livecompact.ActiveCardTokens(state) <= opts.CardFloorBudget {
		t.Fatalf("test setup needs active full cards over budget: active=%d budget=%d cuts=%d",
			livecompact.ActiveCardTokens(state), opts.CardFloorBudget, len(state.Cuts))
	}
	archivedBefore := 0
	for _, rec := range state.Cuts {
		if rec.CardTier == livecompact.CardTierArchived {
			archivedBefore++
		}
	}
	s.archiveLiveCompactOnPrompt()
	after, err := livecompact.Load(dataDir, "session-1")
	if err != nil {
		t.Fatal(err)
	}
	if livecompact.ActiveCardTokens(after) != 0 {
		t.Fatalf("task boundary must archive all full cards, active=%d", livecompact.ActiveCardTokens(after))
	}
	archivedAfter := 0
	for _, rec := range after.Cuts {
		if rec.CardTier == livecompact.CardTierArchived {
			archivedAfter++
		}
	}
	if archivedAfter <= archivedBefore || archivedAfter != len(after.Cuts) {
		t.Fatalf("archived cuts = %d (before %d), total %d", archivedAfter, archivedBefore, len(after.Cuts))
	}
	if got := lcCardCount(s.agentCtx.Messages); got == 0 {
		t.Fatal("cards disappeared during archive")
	}
	for _, msg := range s.agentCtx.Messages {
		if tr, ok := msg.(agentcore.ToolResultMessage); ok && livecompact.IsCard(livecompact.TextOf(tr.Content)) {
			if !livecompact.IsArchivedCard(livecompact.TextOf(tr.Content)) {
				t.Fatalf("card %s was not archived at prompt boundary", tr.ToolCallID)
			}
		}
	}
	before := append(agentcore.MessageList(nil), s.agentCtx.Messages...)
	s.archiveLiveCompactOnPrompt()
	if len(before) != len(s.agentCtx.Messages) {
		t.Fatal("second task-boundary archive must be a no-op")
	}

	// A fresh runtime must replay the archived cards byte-for-byte and an
	// on->off switch must restore the originals from backups.
	reloaded := lcSession(t, dataDir, true, false)
	reloaded.agentCtx.Messages = historyToMessages(lcRows(20), provider.Model{})
	replayed := reloaded.replayLiveCompact(reloaded.agentCtx.Messages, reloaded.params)
	reloaded.agentCtx.Messages = replayed
	if got := lcCardCount(replayed); got != archivedAfter {
		t.Fatalf("replayed archived cards = %d, want %d", got, archivedAfter)
	}
	for _, msg := range replayed {
		if tr, ok := msg.(agentcore.ToolResultMessage); ok && livecompact.IsCard(livecompact.TextOf(tr.Content)) &&
			!livecompact.IsArchivedCard(livecompact.TextOf(tr.Content)) {
			t.Fatalf("replay reverted %s to a full card", tr.ToolCallID)
		}
	}
	off := reloaded.params
	off.LiveCompact = &protocol.LiveCompactParams{Enabled: lcBool(false)}
	if err := reloaded.RestoreLiveCompact(off); err != nil {
		t.Fatalf("RestoreLiveCompact: %v", err)
	}
	if got := lcCardCount(reloaded.agentCtx.Messages); got != 0 {
		t.Fatalf("turning live compact off must restore archived cards, got %d", got)
	}
}

func TestLiveCompactLongTaskFloorResetArchivesCards(t *testing.T) {
	dataDir := t.TempDir()
	s := lcSession(t, dataDir, true, false)
	s.params.LiveCompact.StartTokens = lcInt(1000)
	s.runCfg.LoopConfig.ContextWindow = 100000
	s.agentCtx.Messages = historyToMessages(lcRowsN(50), provider.Model{})
	opts := s.liveCompactOptions(s.params, 100000, 0)

	first := s.prepareNextTurn(context.Background(), s.agentCtx)
	if first == nil {
		t.Fatal("expected first emergency pass cuts")
	}
	s.agentCtx.Messages = *first.Messages
	before, err := livecompact.Load(dataDir, "session-1")
	if err != nil {
		t.Fatal(err)
	}
	if livecompact.ActiveCardTokens(before) <= opts.CardFloorBudget {
		t.Fatalf("first pass should leave full cards over budget: active=%d budget=%d cuts=%d",
			livecompact.ActiveCardTokens(before), opts.CardFloorBudget, len(before.Cuts))
	}
	second := s.prepareNextTurn(context.Background(), s.agentCtx)
	if second == nil {
		t.Fatal("expected floor-reset update")
	}
	s.agentCtx.Messages = *second.Messages
	after, err := livecompact.Load(dataDir, "session-1")
	if err != nil {
		t.Fatal(err)
	}
	archived := 0
	for _, rec := range after.Cuts {
		if rec.CardTier == livecompact.CardTierArchived {
			archived++
		}
	}
	if archived == 0 || archived != len(before.Cuts) {
		t.Fatalf("floor reset archived %d cards, want %d", archived, len(before.Cuts))
	}
	if livecompact.ActiveCardTokens(after) > opts.CardFloorBudget {
		t.Fatalf("active full cards = %d, want <= budget %d",
			livecompact.ActiveCardTokens(after), opts.CardFloorBudget)
	}
	archivedSeen := 0
	for _, msg := range s.agentCtx.Messages {
		if tr, ok := msg.(agentcore.ToolResultMessage); ok &&
			livecompact.IsArchivedCard(livecompact.TextOf(tr.Content)) {
			archivedSeen++
		}
	}
	if archivedSeen != archived {
		t.Fatalf("archived cards in messages = %d, state = %d", archivedSeen, archived)
	}
}

func TestLiveCompactAfterCompactionArchivesRemainingCards(t *testing.T) {
	dataDir := t.TempDir()
	s := lcSession(t, dataDir, true, false)
	s.agentCtx.Messages = historyToMessages(lcRows(5), provider.Model{})
	update := s.prepareNextTurn(context.Background(), s.agentCtx)
	if update == nil {
		t.Fatal("expected cuts")
	}
	s.agentCtx.Messages = *update.Messages
	if got := lcCardCount(s.agentCtx.Messages); got != 3 {
		t.Fatalf("expected 3 cards, got %d", got)
	}
	// After a compaction the prefix already changed, so archiving remaining
	// cards is not gated by CardFloorBudget.
	s.archiveLiveCompactAfterCompaction()
	state, err := livecompact.Load(dataDir, "session-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Cuts) != 3 {
		t.Fatalf("cuts = %d, want 3", len(state.Cuts))
	}
	for _, rec := range state.Cuts {
		if rec.CardTier != livecompact.CardTierArchived {
			t.Fatalf("card %s not archived: %+v", rec.ToolCallID, rec)
		}
	}
	for _, msg := range s.agentCtx.Messages {
		if tr, ok := msg.(agentcore.ToolResultMessage); ok && livecompact.IsCard(livecompact.TextOf(tr.Content)) &&
			!livecompact.IsArchivedCard(livecompact.TextOf(tr.Content)) {
			t.Fatalf("card %s remained full after compaction", tr.ToolCallID)
		}
	}
}

func TestLiveCompactArchiveSaveFailureIsFailClosed(t *testing.T) {
	dataDir := t.TempDir()
	s := lcSession(t, dataDir, true, false)
	s.agentCtx.Messages = historyToMessages(lcRows(5), provider.Model{})
	update := s.prepareNextTurn(context.Background(), s.agentCtx)
	if update == nil {
		t.Fatal("expected cuts")
	}
	withCards := *update.Messages
	s.agentCtx.Messages = withCards
	// Break the atomic state save path by replacing state.json with a directory.
	statePath := livecompact.StatePath(dataDir, "session-1")
	if err := os.Remove(statePath); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(statePath, 0o700); err != nil {
		t.Fatal(err)
	}
	s.archiveLiveCompactAfterCompaction()
	for _, msg := range s.agentCtx.Messages {
		if tr, ok := msg.(agentcore.ToolResultMessage); ok && livecompact.IsCard(livecompact.TextOf(tr.Content)) &&
			livecompact.IsArchivedCard(livecompact.TextOf(tr.Content)) {
			t.Fatalf("messages changed despite failed archive save: %s", tr.ToolCallID)
		}
	}
	s.liveCompact.mu.Lock()
	defer s.liveCompact.mu.Unlock()
	for _, rec := range s.liveCompact.state.Cuts {
		if rec.CardTier == livecompact.CardTierArchived {
			t.Fatalf("in-memory state changed despite failed archive save: %+v", rec)
		}
	}
}

func TestLiveCompactManualCompactionPersistsWithArchivedCards(t *testing.T) {
	dataDir := t.TempDir()
	rows := lcRows(5)
	host := &checkpointHost{fakeHost: &fakeHost{sessionMessages: rows}}
	emitter := &captureEmitter{ch: make(chan protocol.EventEnvelope, 64)}
	params := historyTestParams("", "")
	params.SessionID = "session-archived-compact"
	params.ScratchDir = dataDir
	params.LiveCompact = &protocol.LiveCompactParams{Enabled: lcBool(true), StartTokens: lcInt(1000)}
	session, err := NewSession(context.Background(), host, emitter, log.New(io.Discard, "", 0),
		params, textStream{}.Stream,
		provider.Model{Provider: "desktop", ID: "test-model", ContextWindow: 200000})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	update := session.prepareNextTurn(context.Background(), session.agentCtx)
	if update == nil {
		t.Fatal("expected cuts")
	}
	session.agentCtx.Messages = *update.Messages
	if got := lcCardCount(session.agentCtx.Messages); got != 3 {
		t.Fatalf("expected 3 cards, got %d", got)
	}
	session.archiveLiveCompactAfterCompaction()
	state, err := livecompact.Load(dataDir, "session-archived-compact")
	if err != nil || len(state.Cuts) != 3 {
		t.Fatalf("archived state = %+v, err = %v", state, err)
	}
	for _, rec := range state.Cuts {
		if rec.CardTier != livecompact.CardTierArchived {
			t.Fatalf("card %s not archived: %+v", rec.ToolCallID, rec)
		}
	}
	if err := session.Compact(context.Background()); err != nil {
		t.Fatalf("Compact with archived cards failed: %v", err)
	}
	call := host.lastCompaction(t)
	if call.Compaction.ThroughMessageID == "" || call.Compaction.Summary == "" {
		t.Fatalf("checkpoint = %#v", call.Compaction)
	}
	pruned, err := livecompact.Load(dataDir, "session-archived-compact")
	if err != nil || len(pruned.Cuts) != 0 {
		t.Fatalf("compaction must prune archived cuts: %v %+v", err, pruned)
	}
}

func TestLiveCompactSaveFailureIsFailClosed(t *testing.T) {
	dataDir := t.TempDir()
	// Make state.json a directory so the atomic rename fails.
	if err := os.MkdirAll(filepath.Join(dataDir, "live-compact", "state.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	s := lcSession(t, dataDir, true, false)
	s.agentCtx.Messages = historyToMessages(lcRows(5), provider.Model{})
	if update := s.prepareNextTurn(context.Background(), s.agentCtx); update != nil {
		t.Fatal("a failed state save must not return a TurnUpdate")
	}
	s.liveCompact.mu.Lock()
	cuts := len(s.liveCompact.state.Cuts)
	s.liveCompact.mu.Unlock()
	if cuts != 0 {
		t.Fatalf("in-memory state changed after failed save: %d cuts", cuts)
	}
	if got := lcCardCount(s.agentCtx.Messages); got != 0 {
		t.Fatalf("messages were mutated after failed save: %d cards", got)
	}
}

func TestLiveCompactRestoreOnDisable(t *testing.T) {
	dataDir := t.TempDir()
	s := lcSession(t, dataDir, true, false)
	original := historyToMessages(lcRows(5), provider.Model{})
	s.agentCtx.Messages = append(agentcore.MessageList(nil), original...)
	update := s.prepareNextTurn(context.Background(), s.agentCtx)
	if update == nil {
		t.Fatal("expected cuts")
	}
	s.agentCtx.Messages = *update.Messages
	if got := lcCardCount(s.agentCtx.Messages); got != 3 {
		t.Fatalf("expected 3 cards, got %d", got)
	}
	disabled := s.params
	disabled.LiveCompact = &protocol.LiveCompactParams{Enabled: lcBool(false), StartTokens: lcInt(1000)}
	if err := s.RestoreLiveCompact(disabled); err != nil {
		t.Fatalf("RestoreLiveCompact: %v", err)
	}
	if got := lcCardCount(s.agentCtx.Messages); got != 0 {
		t.Fatalf("disabling must restore originals, got %d cards", got)
	}
	text, _ := toolResultText(s.agentCtx.Messages, "call-a")
	if text != lcLongText("call-a") {
		t.Fatalf("restored text = %q, want original", text[:min(len(text), 40)])
	}
	state, err := livecompact.Load(dataDir, "session-1")
	if err != nil || len(state.Cuts) != 3 {
		t.Fatalf("state must be retained for re-enabling: %v %+v", err, state)
	}

	// The same restore works from backups when the in-memory originals are gone.
	replayed := s.replayLiveCompact(original, s.params)
	s.agentCtx.Messages = replayed
	if got := lcCardCount(s.agentCtx.Messages); got != 3 {
		t.Fatalf("expected replayed cards, got %d", got)
	}
	s.liveCompact.mu.Lock()
	s.liveCompact.originals = map[string]string{}
	s.liveCompact.mu.Unlock()
	if err := s.RestoreLiveCompact(disabled); err != nil {
		t.Fatalf("backup restore failed: %v", err)
	}
	if got := lcCardCount(s.agentCtx.Messages); got != 0 {
		t.Fatalf("backup restore left %d cards", got)
	}

	// A missing backup is a restore error so the caller can rebuild the runtime.
	s.agentCtx.Messages = s.replayLiveCompact(original, s.params)
	s.liveCompact.mu.Lock()
	s.liveCompact.originals = map[string]string{}
	s.liveCompact.mu.Unlock()
	if err := os.RemoveAll(filepath.Join(dataDir, "tool-output")); err != nil {
		t.Fatal(err)
	}
	if err := s.RestoreLiveCompact(disabled); err == nil {
		t.Fatal("missing backups must fail the restore")
	}
}

// A manual compaction owns the live context while it runs: it reads and
// replaces agentCtx.Messages outside s.mu, so RestoreLiveCompact must not touch
// cards then. The cards survive and the switch still takes effect afterwards.
func TestLiveCompactRestoreSkippedWhileCompacting(t *testing.T) {
	dataDir := t.TempDir()
	s := lcSession(t, dataDir, true, false)
	original := historyToMessages(lcRows(5), provider.Model{})
	s.agentCtx.Messages = append(agentcore.MessageList(nil), original...)
	update := s.prepareNextTurn(context.Background(), s.agentCtx)
	if update == nil {
		t.Fatal("expected cuts")
	}
	s.agentCtx.Messages = *update.Messages
	if got := lcCardCount(s.agentCtx.Messages); got != 3 {
		t.Fatalf("expected 3 cards, got %d", got)
	}
	disabled := s.params
	disabled.LiveCompact = &protocol.LiveCompactParams{Enabled: lcBool(false), StartTokens: lcInt(1000)}

	s.mu.Lock()
	s.compacting = true
	s.mu.Unlock()
	if err := s.RestoreLiveCompact(disabled); err != nil {
		t.Fatalf("restore during compaction must be a no-op, got %v", err)
	}
	if got := lcCardCount(s.agentCtx.Messages); got != 3 {
		t.Fatalf("restore during compaction changed the cards: %d", got)
	}

	s.mu.Lock()
	s.compacting = false
	s.mu.Unlock()
	if err := s.RestoreLiveCompact(disabled); err != nil {
		t.Fatalf("restore after compaction: %v", err)
	}
	if got := lcCardCount(s.agentCtx.Messages); got != 0 {
		t.Fatalf("restore after compaction left %d cards", got)
	}
}

// RuntimeFor must treat a compacting session as busy, exactly like Prompt and
// Compact do: reusing it would race the compaction and (with the switch
// turned off in the same prompt) lose the restore for good, because UpdateParams
// would record the new settings without restoring the cards.
func TestLiveCompactRuntimeForBusyWhileCompacting(t *testing.T) {
	dataDir := t.TempDir()
	host := revisionHost{fakeHost: &fakeHost{sessionMessages: lcRows(5)}, updatedAt: "2026-12-23T00:00:00Z"}
	manager := NewManager(Options{
		Host:     host,
		Emitter:  &captureEmitter{ch: make(chan protocol.EventEnvelope, 64)},
		Logger:   log.New(io.Discard, "", 0),
		StreamFn: textStream{}.Stream,
		Model:    provider.Model{Provider: "desktop", ID: "test-model", ContextWindow: 200000},
	})
	params := historyTestParams("", "")
	params.SessionID = "session-busy-compacting"
	params.ScratchDir = dataDir
	params.LiveCompact = &protocol.LiveCompactParams{
		Enabled: lcBool(true), StartTokens: lcInt(1000), RecallTool: lcBool(false),
	}
	session, err := manager.RuntimeFor(context.Background(), params)
	if err != nil {
		t.Fatalf("RuntimeFor: %v", err)
	}
	update := session.prepareNextTurn(context.Background(), session.agentCtx)
	if update == nil {
		t.Fatal("expected cuts")
	}
	session.agentCtx.Messages = *update.Messages
	if got := lcCardCount(session.agentCtx.Messages); got != 3 {
		t.Fatalf("expected 3 cards, got %d", got)
	}

	session.mu.Lock()
	session.compacting = true
	session.mu.Unlock()
	params.LiveCompact = &protocol.LiveCompactParams{
		Enabled: lcBool(false), StartTokens: lcInt(1000), RecallTool: lcBool(false),
	}
	_, err = manager.RuntimeFor(context.Background(), params)
	var rpcErr *jsonrpc.Error
	if !errors.As(err, &rpcErr) {
		t.Fatalf("expected a JSON-RPC error while compacting, got %v", err)
	}
	if data, ok := rpcErr.Data.(map[string]string); !ok || data["errorCode"] != "AGENT_BUSY" {
		t.Fatalf("expected AGENT_BUSY, got %v", err)
	}
	if got := lcCardCount(session.agentCtx.Messages); got != 3 {
		t.Fatalf("a busy session must keep its cards: %d", got)
	}

	session.mu.Lock()
	session.compacting = false
	session.mu.Unlock()
	restored, err := manager.RuntimeFor(context.Background(), params)
	if err != nil {
		t.Fatalf("RuntimeFor after compaction: %v", err)
	}
	if restored != session {
		t.Fatal("the restore must reuse the runtime once the compaction settled")
	}
	if got := lcCardCount(restored.agentCtx.Messages); got != 0 {
		t.Fatalf("the deferred restore left %d cards", got)
	}
}

func TestLiveCompactScratchDirChangeResetsState(t *testing.T) {
	oldDir := t.TempDir()
	s := lcSession(t, oldDir, true, false)
	original := historyToMessages(lcRows(5), provider.Model{})
	s.agentCtx.Messages = append(agentcore.MessageList(nil), original...)
	update := s.prepareNextTurn(context.Background(), s.agentCtx)
	if update == nil {
		t.Fatal("expected cuts")
	}
	s.agentCtx.Messages = *update.Messages
	if got := lcCardCount(s.agentCtx.Messages); got != 3 {
		t.Fatalf("expected 3 cards, got %d", got)
	}
	newDir := t.TempDir()
	next := s.params
	next.ScratchDir = newDir
	if err := s.RestoreLiveCompact(next); err != nil {
		t.Fatalf("RestoreLiveCompact: %v", err)
	}
	if got := lcCardCount(s.agentCtx.Messages); got != 0 {
		t.Fatalf("old cards must be restored on ScratchDir change, got %d", got)
	}
	if s.liveCompact == nil || s.liveCompact.dir != newDir {
		t.Fatalf("runtime did not switch scratch dir: %+v", s.liveCompact)
	}
	oldState, err := livecompact.Load(oldDir, "session-1")
	if err != nil || len(oldState.Cuts) != 3 {
		t.Fatalf("old state must stay on disk: %v %+v", err, oldState)
	}
}

func TestLiveCompactKeepsCutsWhenCheckpointFails(t *testing.T) {
	dataDir := t.TempDir()
	s := lcSession(t, dataDir, true, false)
	s.agentCtx.Messages = historyToMessages(lcRows(5), provider.Model{})
	update := s.prepareNextTurn(context.Background(), s.agentCtx)
	if update == nil {
		t.Fatal("expected cuts")
	}
	s.agentCtx.Messages = *update.Messages
	before := append(agentcore.MessageList(nil), s.agentCtx.Messages...)
	// No host → persistCompaction fails; cuts must be retained.
	s.onCompaction(context.Background(), agentcore.CompactionEvent{
		Reason: "threshold", Summary: "summary", SummarizedCount: 4, TokensBefore: 100,
	}, before)
	state, err := livecompact.Load(dataDir, "session-1")
	if err != nil || len(state.Cuts) != 3 {
		t.Fatalf("failed checkpoint must not prune cuts: %v %+v", err, state)
	}
}

func TestLiveCompactManualCompactionPersistsWithCardsAndPrunes(t *testing.T) {
	dataDir := t.TempDir()
	rows := lcRows(5)
	host := &checkpointHost{fakeHost: &fakeHost{sessionMessages: rows}}
	emitter := &captureEmitter{ch: make(chan protocol.EventEnvelope, 64)}
	params := historyTestParams("", "")
	params.SessionID = "session-compact"
	params.ScratchDir = dataDir
	params.LiveCompact = &protocol.LiveCompactParams{Enabled: lcBool(true), StartTokens: lcInt(1000)}
	session, err := NewSession(context.Background(), host, emitter, log.New(io.Discard, "", 0),
		params, textStream{}.Stream,
		provider.Model{Provider: "desktop", ID: "test-model", ContextWindow: 200000})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	update := session.prepareNextTurn(context.Background(), session.agentCtx)
	if update == nil {
		t.Fatal("expected cuts")
	}
	session.agentCtx.Messages = *update.Messages
	if got := lcCardCount(session.agentCtx.Messages); got != 3 {
		t.Fatalf("expected 3 cards, got %d", got)
	}
	if err := session.Compact(context.Background()); err != nil {
		t.Fatalf("Compact with cards failed: %v", err)
	}
	call := host.lastCompaction(t)
	if call.Compaction.ThroughMessageID == "" || call.Compaction.Summary == "" {
		t.Fatalf("checkpoint = %#v", call.Compaction)
	}
	state, err := livecompact.Load(dataDir, "session-compact")
	if err != nil || len(state.Cuts) != 0 {
		t.Fatalf("manual compaction must prune cuts: %v %+v", err, state)
	}
}

func TestLiveCompactOverflowCompactionPersistsWithCardsAndPrunes(t *testing.T) {
	dataDir := t.TempDir()
	rows := lcRows(5)
	host := &checkpointHost{fakeHost: &fakeHost{sessionMessages: rows}}
	emitter := &captureEmitter{ch: make(chan protocol.EventEnvelope, 64)}
	params := historyTestParams("", "")
	params.SessionID = "session-overflow-lc"
	params.ScratchDir = dataDir
	params.LiveCompact = &protocol.LiveCompactParams{Enabled: lcBool(true), StartTokens: lcInt(1000)}
	session, err := NewSession(context.Background(), host, emitter, log.New(io.Discard, "", 0),
		params, textStream{}.Stream,
		provider.Model{Provider: "desktop", ID: "test-model", ContextWindow: 1200})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	update := session.prepareNextTurn(context.Background(), session.agentCtx)
	if update == nil {
		t.Fatal("expected cuts")
	}
	session.agentCtx.Messages = *update.Messages
	if got := lcCardCount(session.agentCtx.Messages); got != 5 {
		t.Fatalf("expected 5 emergency cards, got %d", got)
	}
	// Simulate the next user prompt so FindCutPoint has a cut point at the tail.
	session.agentCtx.Messages = append(session.agentCtx.Messages, agentcore.UserMessage{
		RoleField: agentcore.RoleUser,
		Content:   agentcore.ContentList{agentcore.NewTextContent("next")},
	})
	llm := &provider.LlmContext{Messages: append(agentcore.MessageList(nil), session.agentCtx.Messages...)}
	if ok := session.compactOverflow(context.Background(), llm); !ok {
		t.Fatal("compactOverflow returned false")
	}
	if call := host.lastCompaction(t); call.Compaction.Summary == "" {
		t.Fatalf("checkpoint = %#v", call.Compaction)
	}
	state, err := livecompact.Load(dataDir, "session-overflow-lc")
	if err != nil || len(state.Cuts) != 0 {
		t.Fatalf("overflow compaction must prune cuts: %v %+v", err, state)
	}
}

func TestLiveCompactConcurrentToolBatchAndPrepareNextTurn(t *testing.T) {
	s := lcSession(t, t.TempDir(), true, false)
	s.agentCtx.Messages = historyToMessages(lcRows(5), provider.Model{})
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		id := fmt.Sprintf("call-%d", i)
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.afterToolCall(context.Background(), agentcore.AgentToolCall{ID: id}, agentcore.AgentToolResult{}, false)
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = s.prepareNextTurn(context.Background(), s.agentCtx)
	}()
	wg.Wait()
}

func TestLiveCompactRecallToggleUpdatesExistingSessionTools(t *testing.T) {
	dataDir := t.TempDir()
	emitter := &captureEmitter{ch: make(chan protocol.EventEnvelope, 64)}
	manager := NewManager(Options{
		Host:     &fakeHost{},
		Emitter:  emitter,
		Logger:   log.New(io.Discard, "", 0),
		StreamFn: textStream{}.Stream,
		Model:    provider.Model{Provider: "desktop", ID: "test-model", ContextWindow: 200000},
	})
	params := historyTestParams("", "")
	params.SessionID = "session-toggle"
	params.ScratchDir = dataDir
	params.LiveCompact = &protocol.LiveCompactParams{
		Enabled: lcBool(true), StartTokens: lcInt(1000), RecallTool: lcBool(false),
	}
	first, err := manager.RuntimeFor(context.Background(), params)
	if err != nil {
		t.Fatalf("RuntimeFor: %v", err)
	}
	if _, ok := first.liveTools[LiveCompactRecallToolName]; ok {
		t.Fatal("recall tool must be absent while recallTool is off")
	}

	params.LiveCompact.RecallTool = lcBool(true)
	withRecall, err := manager.RuntimeFor(context.Background(), params)
	if err != nil {
		t.Fatalf("RuntimeFor with recall: %v", err)
	}
	if _, ok := withRecall.liveTools[LiveCompactRecallToolName]; !ok {
		t.Fatal("existing session must expose LiveCompactRecall after enabling recallTool")
	}
	if !toolTableHas(withRecall.agentCtx.Tools, LiveCompactRecallToolName) {
		t.Fatal("agentCtx.Tools must include LiveCompactRecall after enabling recallTool")
	}

	params.LiveCompact.RecallTool = lcBool(false)
	withoutRecall, err := manager.RuntimeFor(context.Background(), params)
	if err != nil {
		t.Fatalf("RuntimeFor without recall: %v", err)
	}
	if _, ok := withoutRecall.liveTools[LiveCompactRecallToolName]; ok {
		t.Fatal("LiveCompactRecall must disappear after disabling recallTool")
	}
}

// revisionHost returns a stable non-empty session revision so RefreshIfChanged
// takes its early return and the live-context restoration really runs through
// RestoreLiveCompact (as it does on an unchanged host transcript).
type revisionHost struct {
	*fakeHost
	updatedAt string
}

func (h revisionHost) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if method == "session.get" {
		reply := sessionDetail{Session: &sessionView{
			Messages:     append([]historyMessage(nil), h.sessionMessages...),
			UpdatedAt:    h.updatedAt,
			MessageCount: len(h.sessionMessages),
		}}
		return json.Marshal(reply)
	}
	return h.fakeHost.Call(ctx, method, params)
}

func (h revisionHost) CallInto(ctx context.Context, method string, params any, out any) error {
	raw, err := h.Call(ctx, method, params)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func TestLiveCompactRuntimeForRestoresOnDisable(t *testing.T) {
	dataDir := t.TempDir()
	rows := lcRows(5)
	host := revisionHost{fakeHost: &fakeHost{sessionMessages: rows}, updatedAt: "2026-12-23T00:00:00Z"}
	emitter := &captureEmitter{ch: make(chan protocol.EventEnvelope, 64)}
	manager := NewManager(Options{
		Host:     host,
		Emitter:  emitter,
		Logger:   log.New(io.Discard, "", 0),
		StreamFn: textStream{}.Stream,
		Model:    provider.Model{Provider: "desktop", ID: "test-model", ContextWindow: 200000},
	})
	params := historyTestParams("", "")
	params.SessionID = "session-runtime-restore"
	params.ScratchDir = dataDir
	params.LiveCompact = &protocol.LiveCompactParams{
		Enabled: lcBool(true), StartTokens: lcInt(1000), RecallTool: lcBool(false),
	}
	session, err := manager.RuntimeFor(context.Background(), params)
	if err != nil {
		t.Fatalf("RuntimeFor: %v", err)
	}
	original := append(agentcore.MessageList(nil), session.agentCtx.Messages...)
	update := session.prepareNextTurn(context.Background(), session.agentCtx)
	if update == nil {
		t.Fatal("expected cuts")
	}
	session.agentCtx.Messages = *update.Messages
	if got := lcCardCount(session.agentCtx.Messages); got != 3 {
		t.Fatalf("expected 3 cards, got %d", got)
	}

	params.LiveCompact = &protocol.LiveCompactParams{
		Enabled: lcBool(false), StartTokens: lcInt(1000), RecallTool: lcBool(false),
	}
	restored, err := manager.RuntimeFor(context.Background(), params)
	if err != nil {
		t.Fatalf("RuntimeFor disabled: %v", err)
	}
	if restored != session {
		t.Fatal("turning the switch off must reuse the runtime, not rebuild it")
	}
	if got := lcCardCount(restored.agentCtx.Messages); got != 0 {
		t.Fatalf("RuntimeFor on->off left %d cards", got)
	}
	if len(restored.agentCtx.Messages) != len(original) {
		t.Fatalf("message count changed: %d -> %d", len(original), len(restored.agentCtx.Messages))
	}
	text, _ := toolResultText(restored.agentCtx.Messages, "call-a")
	if text != lcLongText("call-a") {
		t.Fatalf("original text not restored: %q", text[:min(len(text), 40)])
	}
}

func TestLiveCompactRuntimeForRebuildsWhenRestoreFails(t *testing.T) {
	dataDir := t.TempDir()
	rows := lcRows(5)
	host := revisionHost{fakeHost: &fakeHost{sessionMessages: rows}, updatedAt: "2026-12-23T00:00:00Z"}
	emitter := &captureEmitter{ch: make(chan protocol.EventEnvelope, 64)}
	manager := NewManager(Options{
		Host:     host,
		Emitter:  emitter,
		Logger:   log.New(io.Discard, "", 0),
		StreamFn: textStream{}.Stream,
		Model:    provider.Model{Provider: "desktop", ID: "test-model", ContextWindow: 200000},
	})
	params := historyTestParams("", "")
	params.SessionID = "session-restore-fail"
	params.ScratchDir = dataDir
	params.LiveCompact = &protocol.LiveCompactParams{
		Enabled: lcBool(true), StartTokens: lcInt(1000), RecallTool: lcBool(false),
	}
	session, err := manager.RuntimeFor(context.Background(), params)
	if err != nil {
		t.Fatalf("RuntimeFor: %v", err)
	}
	update := session.prepareNextTurn(context.Background(), session.agentCtx)
	if update == nil {
		t.Fatal("expected cuts")
	}
	session.agentCtx.Messages = *update.Messages
	if got := lcCardCount(session.agentCtx.Messages); got != 3 {
		t.Fatalf("expected 3 cards, got %d", got)
	}
	// Drop both the in-memory originals and the backup files so the restore
	// cannot succeed and RuntimeFor must dispose and rebuild from the host.
	session.liveCompact.mu.Lock()
	session.liveCompact.originals = map[string]string{}
	session.liveCompact.mu.Unlock()
	if err := os.RemoveAll(filepath.Join(dataDir, "tool-output")); err != nil {
		t.Fatal(err)
	}
	params.LiveCompact = &protocol.LiveCompactParams{
		Enabled: lcBool(false), StartTokens: lcInt(1000), RecallTool: lcBool(false),
	}
	rebuilt, err := manager.RuntimeFor(context.Background(), params)
	if err != nil {
		t.Fatalf("RuntimeFor rebuild: %v", err)
	}
	if rebuilt == session {
		t.Fatal("a failed restore must dispose and rebuild the runtime")
	}
	if got := lcCardCount(rebuilt.agentCtx.Messages); got != 0 {
		t.Fatalf("rebuilt session still has %d cards", got)
	}
}

func toolTableHas(tools []agentcore.AgentTool, name string) bool {
	for _, tool := range tools {
		if tool.Name() == name {
			return true
		}
	}
	return false
}

func TestPathWithinUsesSeparatorBoundary(t *testing.T) {
	if !pathWithin("/scratch/session-1", "/scratch/session-1/tool-output/a.txt") {
		t.Fatal("child path should be within its directory")
	}
	if pathWithin("/scratch/session-1", "/scratch/session-10/tool-output/a.txt") {
		t.Fatal("prefix-only sibling must not match")
	}
	if pathWithin("/scratch/session-1", "/scratch/session-1/../other/a.txt") {
		t.Fatal("path traversal must not match")
	}
}
