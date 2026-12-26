package livecompact

import (
	"fmt"
	"sort"
	"strings"

	"github.com/smallnest/pigo/internal/agentcore"
	"github.com/smallnest/pigo/internal/compaction"
)

// spill markers produced by the sidecar spill sink and by host-core's tool
// output truncation. Both are already lossy placeholders and must never be cut
// again into a card.
const (
	sidecarSpillPrefix = "[tool output stored:"
	hostSpillMarker    = "[truncated:"
)

func isSpillPlaceholder(text string) bool {
	return strings.HasPrefix(text, sidecarSpillPrefix) || strings.Contains(text, hostSpillMarker)
}

// Cut is one accepted replacement of a tool result's text with a card.
type Cut struct {
	ToolCallID     string
	ToolName       string
	OriginalTokens int
	CardTokens     int
	Card           string
	CardHash       string
	OriginalHash   string
	BackupPath     string
	BackupBytes    int64
}

// round is one assistant tool-call batch and the tool results that follow it,
// mirroring pi's roundsFromProjection.
type round struct {
	start   int
	end     int
	results []int
}

func roundsOf(msgs agentcore.MessageList) []round {
	var rounds []round
	var current *round
	flush := func() {
		if current != nil {
			rounds = append(rounds, *current)
			current = nil
		}
	}
	for i, msg := range msgs {
		switch v := msg.(type) {
		case agentcore.AssistantMessage:
			if len(v.ToolCalls()) > 0 {
				flush()
				current = &round{start: i, end: i}
				continue
			}
			flush()
		case agentcore.ToolResultMessage:
			if current != nil {
				current.results = append(current.results, i)
				current.end = i
				continue
			}
			flush()
		default:
			flush()
		}
	}
	flush()
	return rounds
}

type candidate struct {
	index    int
	msg      agentcore.ToolResultMessage
	text     string
	original int
}

func roundTokens(msgs agentcore.MessageList, r round) int {
	if len(r.results) == 0 {
		return 0
	}
	subset := make(agentcore.MessageList, 0, len(r.results))
	for _, index := range r.results {
		if index >= 0 && index < len(msgs) {
			subset = append(subset, msgs[index])
		}
	}
	return compaction.EstimateContextTokens(subset).Tokens
}

// retainedRounds decides how many of the newest finished rounds stay verbatim.
// Normal mode honors KeepRounds only while the retained suffix fits
// TaskRetainTokens (the newest round is always kept). Emergency mode keeps only
// the newest round so the pass can reduce usage toward the target.
func retainedRounds(msgs agentcore.MessageList, finished []round, opts Options, emergency bool) int {
	keep := opts.KeepRounds
	if keep < 0 {
		keep = 0
	}
	if keep > len(finished) {
		keep = len(finished)
	}
	if keep == 0 || len(finished) == 0 {
		return 0
	}
	if emergency {
		return 1
	}
	budget := opts.TaskRetainTokens
	if budget <= 0 {
		budget = TaskRetainMinTokens
	}
	retained := 0
	used := 0
	for i := len(finished) - 1; i >= 0 && retained < keep; i-- {
		tokens := roundTokens(msgs, finished[i])
		if retained > 0 && used+tokens > budget {
			break
		}
		retained++
		used += tokens
	}
	return retained
}

// Select picks the tool results to cut for one turn_end evaluation. store is
// called only for cuts that already satisfy the size and saving rules, so a
// rejected candidate never writes a backup.
func Select(msgs agentcore.MessageList, opts Options, usage Usage, unread map[string]bool, store BackupStore) ([]Cut, string) {
	return selectCuts(msgs, opts, usage, unread, store, false)
}

// SelectEmergency runs the same selection in emergency mode, even if usage has
// not crossed PressureTokens yet. The pre-request check uses it when reserving
// maxOutputTokens would overrun the window.
func SelectEmergency(msgs agentcore.MessageList, opts Options, usage Usage, unread map[string]bool, store BackupStore) ([]Cut, string) {
	return selectCuts(msgs, opts, usage, unread, store, true)
}

func selectCuts(msgs agentcore.MessageList, opts Options, usage Usage, unread map[string]bool, store BackupStore, forceEmergency bool) ([]Cut, string) {
	if !opts.Enabled {
		return nil, "disabled"
	}
	if usage.Window <= 0 || usage.Tokens < opts.StartTokens {
		return nil, "below_start"
	}
	emergency := forceEmergency || (opts.PressureTokens > 0 && usage.Tokens >= opts.PressureTokens)
	maxCuts := opts.MaxCuts
	if emergency {
		maxCuts = opts.EmergencyMaxCuts
		if maxCuts <= 0 {
			maxCuts = opts.MaxCuts * 4
		}
	}
	if maxCuts <= 0 {
		return nil, "no_candidates"
	}
	target := 0
	if emergency {
		target = opts.EmergencyTargetTokens
		if target <= 0 {
			target = emergencyTarget(opts.PressureTokens, opts.StartTokens)
		}
	}

	// The latest existing card is the floor: only results to its right may be
	// cut, so the prefix before it never changes.
	floor := -1
	for i, msg := range msgs {
		if tr, ok := msg.(agentcore.ToolResultMessage); ok && IsCard(TextOf(tr.Content)) {
			floor = i
		}
	}

	// Identify tool rounds; the retained suffix stays verbatim. Unlike the old
	// whole-current-task guard, rounds older than that suffix are eligible even
	// inside the current task once usage reaches StartTokens.
	var finished []round
	for _, r := range roundsOf(msgs) {
		if len(r.results) > 0 {
			finished = append(finished, r)
		}
	}
	retain := retainedRounds(msgs, finished, opts, emergency)
	eligibleRounds := finished[:len(finished)-retain]

	var candidates []candidate
	for _, r := range eligibleRounds {
		if r.end <= floor {
			continue
		}
		for _, index := range r.results {
			if index <= floor {
				continue
			}
			tr, ok := msgs[index].(agentcore.ToolResultMessage)
			if !ok || tr.IsError || unread[tr.ToolCallID] {
				continue
			}
			text := TextOf(tr.Content)
			if text == "" || IsCard(text) || isSpillPlaceholder(text) {
				continue
			}
			original := compaction.EstimateTextTokens(text)
			if original < opts.ChunkMinTokens {
				continue
			}
			candidates = append(candidates, candidate{
				index: index, msg: tr, text: text, original: original,
			})
		}
	}
	if len(candidates) == 0 {
		return nil, "no_candidates"
	}
	// Oldest first (index ascending): the floor advances gradually from left to
	// right, so a batch larger than MaxCuts never strands the older results to
	// the left of the newest cut.
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].index < candidates[j].index })

	var cuts []Cut
	saved := 0
	backupFailed := false
	for _, c := range candidates {
		if len(cuts) >= maxCuts {
			break
		}
		if emergency && target > 0 && usage.Tokens > target && usage.Tokens-saved <= target {
			break
		}
		in := CardInput{
			ToolCallID: c.msg.ToolCallID,
			ToolName:   c.msg.ToolName,
			Text:       c.text,
			HidePaths:  opts.HidePaths,
		}
		draftTokens := compaction.EstimateTextTokens(RenderCard(in))
		if c.original-draftTokens < opts.MinSavingsTokens {
			continue
		}
		path, err := "", fmt.Errorf("backup store unavailable")
		if store != nil {
			path, err = store(c.text)
		}
		if err != nil {
			backupFailed = true
			if opts.RequireBackup {
				continue
			}
			path = ""
		}
		in.BackupPath = path
		card := RenderCard(in)
		cardTokens := compaction.EstimateTextTokens(card)
		if c.original-cardTokens < opts.MinSavingsTokens {
			continue
		}
		cuts = append(cuts, Cut{
			ToolCallID:     c.msg.ToolCallID,
			ToolName:       c.msg.ToolName,
			OriginalTokens: c.original,
			CardTokens:     cardTokens,
			Card:           card,
			CardHash:       CardHash(card),
			OriginalHash:   hashText(c.text),
			BackupPath:     path,
		})
		saved += c.original - cardTokens
	}
	if len(cuts) == 0 {
		if backupFailed {
			return nil, "backup_failed"
		}
		return nil, "no_candidates"
	}
	return cuts, "evaluated"
}

// Apply replaces the text of the cut tool results with their cards, keeping any
// non-text blocks (images) ahead of the card. The message list is never mutated
// in place; an unchanged input is returned as-is.
func Apply(msgs agentcore.MessageList, cuts []Cut) agentcore.MessageList {
	if len(cuts) == 0 {
		return msgs
	}
	byID := make(map[string]Cut, len(cuts))
	for _, c := range cuts {
		byID[c.ToolCallID] = c
	}
	out := make(agentcore.MessageList, 0, len(msgs))
	changed := false
	for _, msg := range msgs {
		tr, ok := msg.(agentcore.ToolResultMessage)
		if !ok {
			out = append(out, msg)
			continue
		}
		cut, hit := byID[tr.ToolCallID]
		if !hit || IsCard(TextOf(tr.Content)) {
			out = append(out, msg)
			continue
		}
		content := nonTextBlocks(tr.Content)
		content = append(content, agentcore.NewTextContent(cut.Card))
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
