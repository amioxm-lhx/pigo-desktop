package livecompact

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/smallnest/pigo/internal/agentcore"
	"github.com/smallnest/pigo/internal/compaction"
)

// SchemaVersion is the on-disk state format version.
const SchemaVersion = 1

// CutRecord is one durable card replacement. Replay matches it back to a live
// message by ToolCallID and verifies both the original text and the card.
type CutRecord struct {
	ToolCallID     string `json:"toolCallId"`
	ToolName       string `json:"toolName"`
	Card           string `json:"card"`
	CardHash       string `json:"cardHash"`
	CardTier       string `json:"cardTier,omitempty"`
	OriginalHash   string `json:"originalHash"`
	BackupPath     string `json:"backupPath"`
	BackupBytes    int64  `json:"backupBytes,omitempty"`
	OriginalTokens int    `json:"originalTokens"`
	CardTokens     int    `json:"cardTokens"`
	TurnIndex      int    `json:"turnIndex"`
	CreatedAt      string `json:"createdAt"`
}

// Stats is the aggregate reported by the host's stats RPC. It is always
// recomputed from the cuts, never accumulated.
type Stats struct {
	Cuts        int    `json:"cuts"`
	SavedTokens int    `json:"savedTokens"`
	BackupBytes int64  `json:"backupBytes"`
	Estimator   string `json:"estimator,omitempty"`
	LastCutAt   string `json:"lastCutAt,omitempty"`
}

// State is the persisted edit table for one session. Losing it is safe: the
// next prompt simply replays the original text instead of the cards.
type State struct {
	SchemaVersion int         `json:"schemaVersion"`
	SessionID     string      `json:"sessionId"`
	Cuts          []CutRecord `json:"cuts"`
	Stats         Stats       `json:"stats"`
}

func hashText(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// TextHash is the sha256 hex digest used for both originalHash and cardHash.
func TextHash(text string) string {
	return hashText(text)
}

// CardHash binds a card to its bytes so a corrupted state file cannot inject a
// different replacement.
func CardHash(card string) string {
	return hashText(card)
}

func validSessionID(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	for _, r := range sessionID {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

// StateDir returns `<scratchDir>/live-compact`, or "" when the scratch dir is
// empty or the session id could escape the scratch base.
func StateDir(scratchDir, sessionID string) string {
	if scratchDir == "" || !validSessionID(sessionID) {
		return ""
	}
	return filepath.Join(scratchDir, "live-compact")
}

// StatePath returns the state.json path for one session.
func StatePath(scratchDir, sessionID string) string {
	dir := StateDir(scratchDir, sessionID)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "state.json")
}

// Load reads the state. A missing or corrupted file yields an empty state so a
// session is never blocked; the error is returned for logging only. A state
// file whose sessionId or schemaVersion does not match is rejected as a whole.
func Load(scratchDir, sessionID string) (State, error) {
	path := StatePath(scratchDir, sessionID)
	if path == "" {
		return State{}, fmt.Errorf("livecompact: invalid scratch dir or session id")
	}
	empty := State{SchemaVersion: SchemaVersion, SessionID: sessionID}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return empty, nil
		}
		return State{}, err
	}
	var state State
	if err := json.Unmarshal(data, &state); err != nil {
		return empty, err
	}
	if state.SessionID != sessionID {
		return empty, fmt.Errorf("livecompact: state belongs to another session")
	}
	if state.SchemaVersion != SchemaVersion {
		return empty, fmt.Errorf("livecompact: unsupported schema version %d", state.SchemaVersion)
	}
	state.SessionID = sessionID
	state.SchemaVersion = SchemaVersion
	return state, nil
}

// Save writes the state atomically (temp + rename) with 0700 dir / 0600 file.
func Save(scratchDir, sessionID string, state State) error {
	dir := StateDir(scratchDir, sessionID)
	if dir == "" {
		return fmt.Errorf("livecompact: invalid scratch dir or session id")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	state.SchemaVersion = SchemaVersion
	state.SessionID = sessionID
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, "state-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, filepath.Join(dir, "state.json"))
}

// AddCuts merges newly accepted cuts into the state (upsert by toolCallId) and
// recomputes the stats from the cuts.
func (s *State) AddCuts(cuts []Cut, turnIndex int, now string) {
	if len(cuts) == 0 {
		return
	}
	index := make(map[string]int, len(s.Cuts))
	for i, rec := range s.Cuts {
		index[rec.ToolCallID] = i
	}
	for _, cut := range cuts {
		rec := CutRecord{
			ToolCallID:     cut.ToolCallID,
			ToolName:       cut.ToolName,
			Card:           cut.Card,
			CardHash:       CardHash(cut.Card),
			CardTier:       CardTierFull,
			OriginalHash:   cut.OriginalHash,
			BackupPath:     cut.BackupPath,
			BackupBytes:    cut.BackupBytes,
			OriginalTokens: cut.OriginalTokens,
			CardTokens:     cut.CardTokens,
			TurnIndex:      turnIndex,
			CreatedAt:      now,
		}
		if i, ok := index[rec.ToolCallID]; ok {
			s.Cuts[i] = rec
		} else {
			index[rec.ToolCallID] = len(s.Cuts)
			s.Cuts = append(s.Cuts, rec)
		}
	}
	s.RecountStats(now)
}

// RecountStats recomputes every aggregate from the cuts: saved tokens, the
// number of cuts, and the deduplicated sum of backup sizes. The estimator
// version is stamped as the current one.
func (s *State) RecountStats(lastCutAt string) {
	saved := 0
	seenBackup := make(map[string]bool)
	var backupBytes int64
	for _, rec := range s.Cuts {
		saved += rec.OriginalTokens - rec.CardTokens
		if rec.BackupPath != "" && !seenBackup[rec.BackupPath] {
			seenBackup[rec.BackupPath] = true
			backupBytes += rec.BackupBytes
		}
	}
	s.Stats.Cuts = len(s.Cuts)
	s.Stats.SavedTokens = saved
	s.Stats.BackupBytes = backupBytes
	s.Stats.Estimator = compaction.EstimatorVersion
	if lastCutAt != "" {
		s.Stats.LastCutAt = lastCutAt
	}
}

// Replay replaces the text of recorded tool results with their cards. Records
// whose cardHash or originalHash does not match are dropped, so a damaged state
// or an externally rewritten result degrades to the original output instead of
// injecting altered content.
func Replay(msgs agentcore.MessageList, state State) agentcore.MessageList {
	if len(state.Cuts) == 0 {
		return msgs
	}
	records := make(map[string]CutRecord, len(state.Cuts))
	for _, rec := range state.Cuts {
		if rec.Card == "" || rec.CardHash != CardHash(rec.Card) || rec.OriginalHash == "" {
			continue
		}
		if rec.CardTier != "" && rec.CardTier != CardTierFull && rec.CardTier != CardTierArchived {
			continue
		}
		if rec.CardTier == CardTierArchived && !IsArchivedCard(rec.Card) {
			continue
		}
		records[rec.ToolCallID] = rec
	}
	if len(records) == 0 {
		return msgs
	}
	out := make(agentcore.MessageList, 0, len(msgs))
	changed := false
	for _, msg := range msgs {
		tr, ok := msg.(agentcore.ToolResultMessage)
		if !ok {
			out = append(out, msg)
			continue
		}
		rec, hit := records[tr.ToolCallID]
		if !hit {
			out = append(out, msg)
			continue
		}
		text := TextOf(tr.Content)
		if IsCard(text) || hashText(text) != rec.OriginalHash {
			out = append(out, msg)
			continue
		}
		content := nonTextBlocks(tr.Content)
		content = append(content, agentcore.NewTextContent(rec.Card))
		updated := tr
		updated.Content = content
		out = append(out, updated)
		changed = true
	}
	if !changed {
		return msgs
	}
	return out
}

// ReconcileEstimates re-applies the current token weights to a state written by
// an older estimator. Cards are never discarded for a version mismatch: their
// correctness only depends on the double hash check in Replay. It reports
// whether the state changed and should be saved.
func ReconcileEstimates(msgs agentcore.MessageList, state *State) bool {
	if state == nil {
		return false
	}
	if state.Stats.Estimator == compaction.EstimatorVersion {
		return false
	}
	originals := make(map[string]string, len(state.Cuts))
	for _, msg := range msgs {
		tr, ok := msg.(agentcore.ToolResultMessage)
		if !ok {
			continue
		}
		text := TextOf(tr.Content)
		if text == "" || IsCard(text) {
			continue
		}
		originals[tr.ToolCallID] = text
	}
	for i := range state.Cuts {
		rec := &state.Cuts[i]
		rec.CardTokens = compaction.EstimateTextTokens(rec.Card)
		text, ok := originals[rec.ToolCallID]
		if !ok || hashText(text) != rec.OriginalHash {
			continue
		}
		rec.OriginalTokens = compaction.EstimateTextTokens(text)
	}
	state.Stats.Estimator = compaction.EstimatorVersion
	state.RecountStats("")
	return true
}

// RestoreCards replaces card text blocks back with their original text while
// keeping any non-text blocks (images). originals is keyed by toolCallId; cards
// without an entry are left untouched so the caller can detect the gap.
func RestoreCards(msgs agentcore.MessageList, originals map[string]string) agentcore.MessageList {
	if len(originals) == 0 {
		return msgs
	}
	out := make(agentcore.MessageList, 0, len(msgs))
	changed := false
	for _, msg := range msgs {
		tr, ok := msg.(agentcore.ToolResultMessage)
		if !ok {
			out = append(out, msg)
			continue
		}
		text := TextOf(tr.Content)
		if !IsCard(text) {
			out = append(out, msg)
			continue
		}
		original, hit := originals[tr.ToolCallID]
		if !hit {
			out = append(out, msg)
			continue
		}
		content := nonTextBlocks(tr.Content)
		content = append(content, agentcore.NewTextContent(original))
		updated := tr
		updated.Content = content
		out = append(out, updated)
		changed = true
	}
	if !changed {
		return msgs
	}
	return out
}

// Prune drops cuts whose toolCallId no longer exists in the message list (after
// compaction or truncation) and refreshes the stats.
func Prune(msgs agentcore.MessageList, state *State) {
	if state == nil || len(state.Cuts) == 0 {
		return
	}
	live := make(map[string]bool, len(msgs))
	for _, msg := range msgs {
		if tr, ok := msg.(agentcore.ToolResultMessage); ok {
			live[tr.ToolCallID] = true
		}
	}
	kept := make([]CutRecord, 0, len(state.Cuts))
	for _, rec := range state.Cuts {
		if live[rec.ToolCallID] {
			kept = append(kept, rec)
		}
	}
	state.Cuts = kept
	state.RecountStats("")
}
