package livecompact

import (
	"github.com/smallnest/pigo/internal/agentcore"
	"github.com/smallnest/pigo/internal/compaction"
)

// ActiveCardTokens sums the tokens of full (non-archived) cards. Archived
// pointer cards are accepted as a tiny baseline and excluded so archiving does
// not immediately re-trigger itself.
func ActiveCardTokens(state State) int {
	total := 0
	for _, rec := range state.Cuts {
		if rec.CardTier == CardTierArchived {
			continue
		}
		total += rec.CardTokens
	}
	return total
}

// ArchiveCards converts full cards present in msgs to minimal archived pointer
// cards. keepRecentRounds > 0 protects result messages that belong to the newest
// N tool rounds. It returns a new message list and a copied state; inputs are
// not mutated. count is the number of records archived.
func ArchiveCards(msgs agentcore.MessageList, state State, opts Options, keepRecentRounds int) (agentcore.MessageList, State, int) {
	if len(state.Cuts) == 0 || len(msgs) == 0 {
		return msgs, state, 0
	}
	next := state
	next.Cuts = append([]CutRecord(nil), state.Cuts...)

	protected := map[int]bool{}
	if keepRecentRounds > 0 {
		rounds := roundsOf(msgs)
		start := len(rounds) - keepRecentRounds
		if start < 0 {
			start = 0
		}
		for _, r := range rounds[start:] {
			for _, index := range r.results {
				protected[index] = true
			}
		}
	}

	cardIndexes := make(map[string][]int)
	for i, msg := range msgs {
		tr, ok := msg.(agentcore.ToolResultMessage)
		if !ok {
			continue
		}
		if IsCard(TextOf(tr.Content)) {
			cardIndexes[tr.ToolCallID] = append(cardIndexes[tr.ToolCallID], i)
		}
	}

	updates := make(map[string]string)
	for i := range next.Cuts {
		rec := &next.Cuts[i]
		if rec.CardTier == CardTierArchived || !IsCard(rec.Card) {
			continue
		}
		if rec.CardHash != CardHash(rec.Card) || rec.OriginalHash == "" {
			continue
		}
		indexes := cardIndexes[rec.ToolCallID]
		if len(indexes) == 0 {
			continue
		}
		matched := false
		for _, index := range indexes {
			if protected[index] {
				continue
			}
			tr, ok := msgs[index].(agentcore.ToolResultMessage)
			if !ok || TextOf(tr.Content) != rec.Card {
				continue
			}
			matched = true
			break
		}
		if !matched {
			continue
		}
		archived := RenderArchivedCard(ArchivedCardInput{
			ToolCallID:     rec.ToolCallID,
			ToolName:       rec.ToolName,
			OriginalTokens: rec.OriginalTokens,
			BackupPath:     rec.BackupPath,
			HidePaths:      opts.HidePaths,
		})
		rec.Card = archived
		rec.CardHash = CardHash(archived)
		rec.CardTokens = compaction.EstimateTextTokens(archived)
		rec.CardTier = CardTierArchived
		updates[rec.ToolCallID] = archived
	}
	if len(updates) == 0 {
		return msgs, state, 0
	}
	next.RecountStats("")
	return replaceCardTexts(msgs, updates), next, len(updates)
}

// replaceCardTexts rewrites the text block of existing cards for the given
// toolCallIDs while keeping non-text blocks (images) intact.
func replaceCardTexts(msgs agentcore.MessageList, cards map[string]string) agentcore.MessageList {
	out := make(agentcore.MessageList, 0, len(msgs))
	changed := false
	for _, msg := range msgs {
		tr, ok := msg.(agentcore.ToolResultMessage)
		if !ok {
			out = append(out, msg)
			continue
		}
		card, ok := cards[tr.ToolCallID]
		if !ok || !IsCard(TextOf(tr.Content)) {
			out = append(out, msg)
			continue
		}
		content := nonTextBlocks(tr.Content)
		content = append(content, agentcore.NewTextContent(card))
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
