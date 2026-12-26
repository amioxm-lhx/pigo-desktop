package livecompact

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/smallnest/pigo/internal/agentcore"
	"github.com/smallnest/pigo/internal/compaction"
)

const testWindow = 200000

func longText(tag string) string {
	return tag + "\n" + strings.Repeat("output line with some content\n", 220)
}

func toolResult(id, name, text string, isError bool) agentcore.ToolResultMessage {
	return agentcore.ToolResultMessage{
		RoleField:  agentcore.RoleToolResult,
		ToolCallID: id,
		ToolName:   name,
		Content:    agentcore.ContentList{agentcore.NewTextContent(text)},
		IsError:    isError,
	}
}

func assistantWithCalls(ids ...string) agentcore.AssistantMessage {
	content := make(agentcore.ContentList, 0, len(ids))
	for _, id := range ids {
		content = append(content, agentcore.NewToolCallContent(id, "Bash", json.RawMessage(`{}`)))
	}
	return agentcore.AssistantMessage{
		RoleField:  agentcore.RoleAssistant,
		Content:    content,
		StopReason: agentcore.StopReasonToolUse,
	}
}

func userMessage(text string) agentcore.UserMessage {
	return agentcore.UserMessage{
		RoleField: agentcore.RoleUser,
		Content:   agentcore.ContentList{agentcore.NewTextContent(text)},
	}
}

// fixture builds nRounds tool rounds followed by a "current task" user message
// and one more round inside that task. It returns the messages and the id of
// each round's result.
func fixture(nRounds int) (agentcore.MessageList, []string) {
	msgs := agentcore.MessageList{userMessage("start")}
	ids := make([]string, 0, nRounds+1)
	for i := 0; i < nRounds; i++ {
		id := "call-" + string(rune('a'+i))
		msgs = append(msgs, assistantWithCalls(id), toolResult(id, "Bash", longText(id), false))
		ids = append(ids, id)
	}
	msgs = append(msgs, userMessage("current task"))
	ids = append(ids, "call-current")
	msgs = append(msgs, assistantWithCalls("call-current"),
		toolResult("call-current", "Bash", longText("call-current"), false))
	return msgs, ids
}

func hotUsage() Usage      { return Usage{Tokens: 60000, Window: testWindow} }
func pressureUsage() Usage { return Usage{Tokens: 180000, Window: testWindow} }

func storeOK(text string) (string, error) { return "/scratch/s/tool-output/sha.txt", nil }

func idsOf(cuts []Cut) []string {
	out := make([]string, 0, len(cuts))
	for _, c := range cuts {
		out = append(out, c.ToolCallID)
	}
	return out
}

func TestSelectOldestFirstAndRetainsRecentRounds(t *testing.T) {
	msgs, _ := fixture(5)
	opts := DefaultOptions(testWindow)
	opts.Enabled = true
	cuts, reason := Select(msgs, opts, hotUsage(), nil, storeOK)
	if len(cuts) != 3 || reason != "evaluated" {
		t.Fatalf("expected 3 cuts, got %d (%s): %v", len(cuts), reason, idsOf(cuts))
	}
	got := idsOf(cuts)
	want := []string{"call-a", "call-b", "call-c"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("expected oldest-first %v, got %v", want, got)
		}
	}
	for _, id := range []string{"call-d", "call-e", "call-current"} {
		for _, cut := range cuts {
			if cut.ToolCallID == id {
				t.Fatalf("protected result %s was cut", id)
			}
		}
	}
}

func TestSelectExclusions(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(agentcore.MessageList)
		unread map[string]bool
		want   []string
	}{
		{
			name: "isError",
			mutate: func(msgs agentcore.MessageList) {
				for i, m := range msgs {
					if tr, ok := m.(agentcore.ToolResultMessage); ok && tr.ToolCallID == "call-a" {
						tr.IsError = true
						msgs[i] = tr
					}
				}
			},
			want: []string{"call-b", "call-c"},
		},
		{
			name: "sidecar spill placeholder",
			mutate: func(msgs agentcore.MessageList) {
				for i, m := range msgs {
					if tr, ok := m.(agentcore.ToolResultMessage); ok && tr.ToolCallID == "call-a" {
						tr.Content = agentcore.ContentList{agentcore.NewTextContent(
							"[tool output stored: 9999 bytes - tool Bash]\n" + longText("call-a"))}
						msgs[i] = tr
					}
				}
			},
			want: []string{"call-b", "call-c"},
		},
		{
			name: "host-core truncated placeholder",
			mutate: func(msgs agentcore.MessageList) {
				for i, m := range msgs {
					if tr, ok := m.(agentcore.ToolResultMessage); ok && tr.ToolCallID == "call-b" {
						tr.Content = agentcore.ContentList{agentcore.NewTextContent(
							"[truncated: kept the first 100 of 900 lines; limit 100 lines / 64KB. Full output saved to /tmp/x.log — Grep it, or Read it with offset/limit.]\n" + longText("call-b"))}
						msgs[i] = tr
					}
				}
			},
			want: []string{"call-a", "call-c"},
		},
		{
			name:   "unread current-turn result",
			unread: map[string]bool{"call-a": true},
			want:   []string{"call-b", "call-c"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msgs, _ := fixture(5)
			if tc.mutate != nil {
				tc.mutate(msgs)
			}
			opts := DefaultOptions(testWindow)
			opts.Enabled = true
			cuts, _ := Select(msgs, opts, hotUsage(), tc.unread, storeOK)
			got := idsOf(cuts)
			if len(got) != len(tc.want) {
				t.Fatalf("want %v, got %v", tc.want, got)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("want %v, got %v", tc.want, got)
				}
			}
		})
	}
}

func TestSelectShedsOldCurrentTaskRoundsAfterRetention(t *testing.T) {
	// One old round before the last user message, then several rounds inside
	// the current task. Normal mode keeps the recent KeepRounds suffix (c3-c5),
	// so old1, c1 and c2 are eligible even below the pressure line. Emergency
	// mode protects only the newest round (c5), so c3 and c4 become eligible.
	msgs := agentcore.MessageList{userMessage("start")}
	msgs = append(msgs, assistantWithCalls("old1"), toolResult("old1", "Bash", longText("old1"), false))
	msgs = append(msgs, userMessage("current task"))
	for _, id := range []string{"c1", "c2", "c3", "c4", "c5"} {
		msgs = append(msgs, assistantWithCalls(id), toolResult(id, "Bash", longText(id), false))
	}
	opts := DefaultOptions(testWindow)
	opts.Enabled = true
	cuts, _ := Select(msgs, opts, hotUsage(), nil, storeOK)
	wantNormal := []string{"old1", "c1", "c2"}
	got := idsOf(cuts)
	if len(got) != len(wantNormal) {
		t.Fatalf("expected %v below pressure, got %v", wantNormal, got)
	}
	for i := range wantNormal {
		if got[i] != wantNormal[i] {
			t.Fatalf("expected %v below pressure, got %v", wantNormal, got)
		}
	}
	cuts, _ = Select(msgs, opts, pressureUsage(), nil, storeOK)
	wantEmergency := []string{"old1", "c1", "c2", "c3", "c4"}
	got = idsOf(cuts)
	if len(got) != len(wantEmergency) {
		t.Fatalf("expected %v above pressure, got %v", wantEmergency, got)
	}
	for i := range wantEmergency {
		if got[i] != wantEmergency[i] {
			t.Fatalf("expected %v above pressure, got %v", wantEmergency, got)
		}
	}
	for _, c := range cuts {
		if c.ToolCallID == "c5" {
			t.Fatal("the newest round must still be retained under pressure")
		}
	}
}

func TestSelectForcedEmergencyProtectsOnlyNewestRound(t *testing.T) {
	msgs := agentcore.MessageList{userMessage("start")}
	msgs = append(msgs, assistantWithCalls("old1"), toolResult("old1", "Bash", longText("old1"), false))
	msgs = append(msgs, userMessage("current task"))
	for _, id := range []string{"c1", "c2", "c3", "c4", "c5"} {
		msgs = append(msgs, assistantWithCalls(id), toolResult(id, "Bash", longText(id), false))
	}
	opts := DefaultOptions(testWindow)
	opts.Enabled = true
	cuts, reason := SelectEmergency(msgs, opts, hotUsage(), nil, storeOK)
	want := []string{"old1", "c1", "c2", "c3", "c4"}
	got := idsOf(cuts)
	if reason != "evaluated" || len(got) != len(want) {
		t.Fatalf("SelectEmergency: reason=%s cuts=%v, want %v", reason, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("SelectEmergency cuts = %v, want %v", got, want)
		}
	}
}

func TestSelectTaskRetainTokensCapsRecentRounds(t *testing.T) {
	msgs, _ := fixture(5)
	roundToks := 0
	for _, msg := range msgs {
		if _, ok := msg.(agentcore.ToolResultMessage); ok {
			roundToks = compaction.EstimateContextTokens(agentcore.MessageList{msg}).Tokens
			break
		}
	}
	if roundToks <= 0 {
		t.Fatal("expected positive round token estimate")
	}
	opts := DefaultOptions(testWindow)
	opts.Enabled = true
	// Enough budget for three rounds keeps the normal KeepRounds suffix.
	opts.TaskRetainTokens = roundToks*3 + 100
	cuts, _ := Select(msgs, opts, hotUsage(), nil, storeOK)
	if got := idsOf(cuts); len(got) != 3 || got[0] != "call-a" || got[2] != "call-c" {
		t.Fatalf("with three-round budget expected call-a..call-c, got %v", got)
	}
	// A tiny budget still keeps the newest round verbatim but drops older
	// retention, so all five older rounds become eligible.
	opts.TaskRetainTokens = roundToks + 100
	cuts, _ = Select(msgs, opts, hotUsage(), nil, storeOK)
	if got := idsOf(cuts); len(got) != 5 || got[0] != "call-a" || got[4] != "call-e" {
		t.Fatalf("with one-round budget expected call-a..call-e, got %v", got)
	}
}

func TestSelectEmergencyCutsPastMaxCutsTowardTarget(t *testing.T) {
	msgs := agentcore.MessageList{userMessage("start")}
	for i := 0; i < 40; i++ {
		id := fmt.Sprintf("call-%02d", i)
		msgs = append(msgs, assistantWithCalls(id), toolResult(id, "Bash", longText(id), false))
	}
	opts := DefaultOptions(testWindow)
	opts.Enabled = true
	cuts, reason := Select(msgs, opts, pressureUsage(), nil, storeOK)
	if reason != "evaluated" {
		t.Fatalf("expected emergency cuts, got %s", reason)
	}
	if len(cuts) <= opts.MaxCuts {
		t.Fatalf("emergency should cut past MaxCuts=%d, got %d", opts.MaxCuts, len(cuts))
	}
	saved := 0
	for _, c := range cuts {
		saved += c.OriginalTokens - c.CardTokens
	}
	if remaining := pressureUsage().Tokens - saved; remaining > opts.EmergencyTargetTokens {
		t.Fatalf("emergency stopped at %d tokens, want <= target %d", remaining, opts.EmergencyTargetTokens)
	}
}

func TestSelectLatestCardIsFloor(t *testing.T) {
	msgs, _ := fixture(5)
	opts := DefaultOptions(testWindow)
	opts.Enabled = true
	cuts, _ := Select(msgs, opts, hotUsage(), nil, storeOK)
	if len(cuts) != 3 {
		t.Fatalf("expected 3 cuts, got %v", idsOf(cuts))
	}
	// Apply only the newest cut (call-c). The older call-a/call-b are now left
	// of the floor and must not be selected again.
	msgs = Apply(msgs, []Cut{cuts[2]})
	again, reason := Select(msgs, opts, hotUsage(), nil, storeOK)
	if len(again) != 0 {
		t.Fatalf("expected no cuts left of the floor, got %v (%s)", idsOf(again), reason)
	}
}

func TestSelectOldestEventuallyCutAcrossEvaluations(t *testing.T) {
	msgs, _ := fixture(8)
	opts := DefaultOptions(testWindow)
	opts.Enabled = true
	opts.MaxCuts = 2
	want := []string{"call-a", "call-b", "call-c", "call-d", "call-e", "call-f"}
	got := make([]string, 0, len(want))
	for round := 0; round < 5; round++ {
		cuts, _ := Select(msgs, opts, hotUsage(), nil, storeOK)
		if len(cuts) == 0 {
			break
		}
		got = append(got, idsOf(cuts)...)
		msgs = Apply(msgs, cuts)
	}
	if len(got) != len(want) {
		t.Fatalf("expected every eligible old result to be cut across rounds: got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("expected oldest-first %v, got %v", want, got)
		}
	}
}

func TestCardIsDeterministic(t *testing.T) {
	in := CardInput{ToolCallID: "call-12ab", ToolName: "Bash", Text: longText("call-12ab"),
		BackupPath: "/scratch/s/tool-output/sha.txt"}
	first := RenderCard(in)
	for i := 0; i < 5; i++ {
		if got := RenderCard(in); got != first {
			t.Fatal("card rendering is not deterministic")
		}
	}
	if !IsCard(first) {
		t.Fatal("card must start with the fixed marker")
	}
	if compaction.EstimateTextTokens(first) == 0 {
		t.Fatal("card token estimate must be positive")
	}
	hidden := RenderCard(CardInput{ToolCallID: "call-12ab", ToolName: "Bash",
		Text: in.Text, HidePaths: true})
	if strings.Contains(hidden, "/scratch/") {
		t.Fatal("HidePaths must not expose absolute paths")
	}
	if !strings.Contains(hidden, "call-12ab") {
		t.Fatal("hidden card must still carry the toolCallId for recall")
	}
}

func TestApplyKeepsToolResultShapeAndDoesNotMutateInput(t *testing.T) {
	msgs, _ := fixture(5)
	opts := DefaultOptions(testWindow)
	opts.Enabled = true
	cuts, _ := Select(msgs, opts, hotUsage(), nil, storeOK)
	before := make([]string, len(msgs))
	for i, msg := range msgs {
		if tr, ok := msg.(agentcore.ToolResultMessage); ok {
			before[i] = TextOf(tr.Content)
		}
	}
	out := Apply(msgs, cuts)
	if len(out) != len(msgs) {
		t.Fatalf("message count changed: %d -> %d", len(out), len(msgs))
	}
	cardCount := 0
	for i, msg := range out {
		tr, ok := msg.(agentcore.ToolResultMessage)
		if !ok {
			continue
		}
		original := msgs[i].(agentcore.ToolResultMessage)
		if tr.ToolCallID != original.ToolCallID || tr.ToolName != original.ToolName {
			t.Fatal("tool result identity changed")
		}
		if TextOf(original.Content) != before[i] {
			t.Fatalf("Apply mutated its input at index %d", i)
		}
		if IsCard(TextOf(tr.Content)) {
			cardCount++
		}
	}
	if cardCount != len(cuts) {
		t.Fatalf("expected %d cards, got %d", len(cuts), cardCount)
	}
}

func TestCardTokenBudgetIsComparableForCJKAndASCII(t *testing.T) {
	cjk := strings.Repeat("中文输出内容测试", 400) // 2800 runes ~ 4200 tokens
	ascii := strings.Repeat("output line with content\n", 500)
	cjkCard := RenderCard(CardInput{ToolCallID: "c", ToolName: "Bash", Text: cjk, BackupPath: "/p"})
	asciiCard := RenderCard(CardInput{ToolCallID: "c", ToolName: "Bash", Text: ascii, BackupPath: "/p"})
	cjkTokens := compaction.EstimateTextTokens(cjkCard)
	asciiTokens := compaction.EstimateTextTokens(asciiCard)
	if cjkTokens > DefaultCardExcerptTokens+200 {
		t.Fatalf("CJK card costs %d tokens, want near %d", cjkTokens, DefaultCardExcerptTokens)
	}
	if asciiTokens > DefaultCardExcerptTokens+200 {
		t.Fatalf("ASCII card costs %d tokens, want near %d", asciiTokens, DefaultCardExcerptTokens)
	}
	if diff := cjkTokens - asciiTokens; diff < -150 || diff > 150 {
		t.Fatalf("CJK card (%d) and ASCII card (%d) diverge too far", cjkTokens, asciiTokens)
	}
	if !strings.Contains(cjkCard, "chars)") || !strings.Contains(asciiCard, "chars)") {
		t.Fatal("card must report a character count")
	}
	// A 1000-rune CJK result (~1500 tokens) must be eligible under ChunkMinTokens=1000.
	msgs := agentcore.MessageList{
		userMessage("start"),
		assistantWithCalls("cjk"),
		toolResult("cjk", "Bash", strings.Repeat("中文输出内容测试", 150), false),
		userMessage("current task"),
		assistantWithCalls("cjk2"),
		toolResult("cjk2", "Bash", longText("cjk2"), false),
		assistantWithCalls("cjk3"),
		toolResult("cjk3", "Bash", longText("cjk3"), false),
		assistantWithCalls("cjk4"),
		toolResult("cjk4", "Bash", longText("cjk4"), false),
	}
	opts := DefaultOptions(testWindow)
	opts.Enabled = true
	cuts, reason := Select(msgs, opts, hotUsage(), nil, storeOK)
	if reason != "evaluated" || len(cuts) != 1 || cuts[0].ToolCallID != "cjk" {
		t.Fatalf("CJK result should be cut under ChunkMinTokens: %s %v", reason, idsOf(cuts))
	}
}

func TestUTF8RuneTruncation(t *testing.T) {
	if got := utf8PrefixRunes("中文abc", 1); got != "中" {
		t.Fatalf("utf8PrefixRunes = %q, want 中", got)
	}
	if got := utf8PrefixRunes("中文abc", 2); got != "中文" {
		t.Fatalf("utf8PrefixRunes = %q, want 中文", got)
	}
	if got := utf8SuffixRunes("abc中文", 1); got != "文" {
		t.Fatalf("utf8SuffixRunes = %q, want 文", got)
	}
	if got := utf8SuffixRunes("abc中文", 2); got != "中文" {
		t.Fatalf("utf8SuffixRunes = %q, want 中文", got)
	}
	if got := utf8SuffixRunes("😀ab", 2); got != "ab" {
		t.Fatalf("utf8SuffixRunes = %q, want ab", got)
	}
}

func TestRequireBackupFailsClosed(t *testing.T) {
	msgs, _ := fixture(5)
	opts := DefaultOptions(testWindow)
	opts.Enabled = true
	failing := func(string) (string, error) { return "", errors.New("disk full") }
	cuts, reason := Select(msgs, opts, hotUsage(), nil, failing)
	if len(cuts) != 0 || reason != "backup_failed" {
		t.Fatalf("fail-closed violated: %d cuts, %s", len(cuts), reason)
	}
	opts.RequireBackup = false
	cuts, _ = Select(msgs, opts, hotUsage(), nil, failing)
	if len(cuts) != 3 {
		t.Fatalf("RequireBackup=false should allow 3 cuts, got %d", len(cuts))
	}
}

func TestSelectDisabledAndBelowStart(t *testing.T) {
	msgs, _ := fixture(5)
	opts := DefaultOptions(testWindow)
	if cuts, reason := Select(msgs, opts, hotUsage(), nil, storeOK); len(cuts) != 0 || reason != "disabled" {
		t.Fatalf("disabled: %d cuts, %s", len(cuts), reason)
	}
	opts.Enabled = true
	if cuts, reason := Select(msgs, opts, Usage{Tokens: 10, Window: testWindow}, nil, storeOK); len(cuts) != 0 || reason != "below_start" {
		t.Fatalf("below_start: %d cuts, %s", len(cuts), reason)
	}
	if cuts, reason := Select(msgs, opts, Usage{Tokens: 999999, Window: 0}, nil, storeOK); len(cuts) != 0 || reason != "below_start" {
		t.Fatalf("unknown window: %d cuts, %s", len(cuts), reason)
	}
}

func TestDefaultOptions(t *testing.T) {
	opts := DefaultOptions(200000)
	if opts.StartTokens != 48000 || opts.PressureTokens != 170000 {
		t.Fatalf("unexpected lines: start=%d pressure=%d", opts.StartTokens, opts.PressureTokens)
	}
	if opts.Enabled || !opts.RequireBackup || opts.KeepRounds != 3 || opts.MaxCuts != 8 {
		t.Fatalf("unexpected defaults: %+v", opts)
	}
	if opts.TaskRetainTokens != TaskRetainMinTokens {
		t.Fatalf("TaskRetainTokens = %d, want %d", opts.TaskRetainTokens, TaskRetainMinTokens)
	}
	if opts.EmergencyMaxCuts != DefaultEmergencyMaxCuts || opts.EmergencyTargetTokens != 144500 {
		t.Fatalf("emergency defaults: maxCuts=%d target=%d", opts.EmergencyMaxCuts, opts.EmergencyTargetTokens)
	}
	for _, window := range []int{4096, 8192, 32768, 65536, 131072} {
		got := DefaultOptions(window)
		eightyFive := window * 85 / 100
		if !(0 < got.StartTokens && got.StartTokens < got.PressureTokens && got.PressureTokens <= eightyFive) {
			t.Fatalf("window %d: start=%d pressure=%d eightyFive=%d", window, got.StartTokens, got.PressureTokens, eightyFive)
		}
	}
	if got := DefaultOptions(8000); got.StartTokens != 2000 || got.PressureTokens != 2001 {
		t.Fatalf("window 8000: start=%d pressure=%d", got.StartTokens, got.PressureTokens)
	}
	if got := DefaultOptionsWithOutput(200000, 32000); got.PressureTokens != 163904 {
		t.Fatalf("with 32k output reserve pressure = %d, want 163904", got.PressureTokens)
	}
	if got := SafePromptTokens(550000, 0); got != 550000-DefaultOutputReserveTokens-DefaultSafetyMarginTokens {
		t.Fatalf("SafePromptTokens = %d", got)
	}
	if got := taskRetainTokens(550000); got != 27500 {
		t.Fatalf("taskRetainTokens(550000) = %d, want 27500", got)
	}
	if opts.CardFloorBudget != CardFloorMinTokens || opts.FloorResetTokens != 110000 {
		t.Fatalf("archive defaults: floorBudget=%d floorReset=%d", opts.CardFloorBudget, opts.FloorResetTokens)
	}
	if got := cardFloorBudget(550000); got != 8000 {
		t.Fatalf("cardFloorBudget(550000) = %d, want 8000", got)
	}
	if got := cardFloorBudget(2000000); got != CardFloorMaxTokens {
		t.Fatalf("cardFloorBudget(2000000) = %d, want %d", got, CardFloorMaxTokens)
	}
}

func TestArchivedCardIsMinimalDeterministicAndRecognized(t *testing.T) {
	in := ArchivedCardInput{
		ToolCallID:     "call-a",
		ToolName:       "Bash",
		OriginalTokens: 8420,
		BackupPath:     "/scratch/tool-output/abc.txt",
	}
	card := RenderArchivedCard(in)
	if card != RenderArchivedCard(in) {
		t.Fatal("archived card must be deterministic")
	}
	if !IsCard(card) || !IsArchivedCard(card) {
		t.Fatalf("archived card not recognized: %q", card)
	}
	full := RenderCard(CardInput{ToolCallID: "call-a", ToolName: "Bash", Text: longText("a"), BackupPath: "/p"})
	if IsArchivedCard(full) || !IsCard(full) {
		t.Fatal("full card must not be classified as archived")
	}
	if tokens := compaction.EstimateTextTokens(card); tokens > 120 {
		t.Fatalf("archived card costs %d tokens, want a minimal pointer", tokens)
	}
	if !strings.Contains(card, "call-a") || !strings.Contains(card, "8420") ||
		!strings.Contains(card, "/scratch/tool-output/abc.txt") {
		t.Fatalf("archived card lost recall metadata: %q", card)
	}
	hidden := RenderArchivedCard(ArchivedCardInput{
		ToolCallID: "call-a", ToolName: "Bash", OriginalTokens: 8420,
		BackupPath: "/scratch/tool-output/abc.txt", HidePaths: true,
	})
	if strings.Contains(hidden, "/scratch/") || !strings.Contains(hidden, "LiveCompactRecall") {
		t.Fatalf("hidden archived card leaked path or lost recall hint: %q", hidden)
	}
}

func TestArchiveCardsDegradesFullCardsAndKeepsStateConsistent(t *testing.T) {
	image := agentcore.NewImageContent("AAAA", "image/png")
	msgs, _ := fixture(5)
	for i, msg := range msgs {
		if tr, ok := msg.(agentcore.ToolResultMessage); ok && tr.ToolCallID == "call-a" {
			tr.Content = agentcore.ContentList{
				image, agentcore.NewTextContent(longText("call-a")),
			}
			msgs[i] = tr
			break
		}
	}
	opts := DefaultOptions(testWindow)
	opts.Enabled = true
	cuts, _ := Select(msgs, opts, hotUsage(), nil, storeOK)
	if len(cuts) == 0 {
		t.Fatal("expected cuts")
	}
	state, _ := Load(t.TempDir(), "session-1")
	state.AddCuts(cuts, 1, "2026-12-23T00:00:00Z")
	withCards := Apply(msgs, cuts)
	beforeState := state
	beforeSaved := state.Stats.SavedTokens

	archived, next, count := ArchiveCards(withCards, state, opts, 0)
	if count != len(cuts) {
		t.Fatalf("archived %d records, want %d", count, len(cuts))
	}
	if countCards(archived) != len(cuts) {
		t.Fatalf("cards after archive = %d, want %d", countCards(archived), len(cuts))
	}
	for _, msg := range archived {
		tr, ok := msg.(agentcore.ToolResultMessage)
		if !ok || !IsCard(TextOf(tr.Content)) {
			continue
		}
		if !IsArchivedCard(TextOf(tr.Content)) {
			t.Fatalf("card %s was not archived", tr.ToolCallID)
		}
		if tr.ToolCallID == "call-a" && len(tr.Content) != 2 {
			t.Fatalf("image block lost during archive: %d blocks", len(tr.Content))
		}
	}
	if state.Cuts[0].CardTier == CardTierArchived || state.Stats.SavedTokens != beforeSaved {
		t.Fatal("ArchiveCards mutated its input state")
	}
	if ActiveCardTokens(next) != 0 {
		t.Fatalf("active full-card tokens after archive = %d, want 0", ActiveCardTokens(next))
	}
	if next.Stats.SavedTokens <= beforeSaved {
		t.Fatalf("archived stats saved tokens = %d, want > %d", next.Stats.SavedTokens, beforeSaved)
	}
	for _, rec := range next.Cuts {
		if rec.CardTier != CardTierArchived || !IsArchivedCard(rec.Card) ||
			rec.CardHash != CardHash(rec.Card) {
			t.Fatalf("archived record is inconsistent: %+v", rec)
		}
	}
	// Replay and restore must handle archived cards byte-for-byte.
	scratchDir := t.TempDir()
	if err := Save(scratchDir, "session-1", next); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(scratchDir, "session-1")
	if err != nil {
		t.Fatal(err)
	}
	replayed := Replay(msgs, loaded)
	if countCards(replayed) != len(cuts) {
		t.Fatalf("replayed cards = %d, want %d", countCards(replayed), len(cuts))
	}
	for i, msg := range replayed {
		tr, ok := msg.(agentcore.ToolResultMessage)
		if ok && IsCard(TextOf(tr.Content)) {
			want := TextOf(archived[i].(agentcore.ToolResultMessage).Content)
			if TextOf(tr.Content) != want {
				t.Fatalf("replay card mismatch for %s", tr.ToolCallID)
			}
		}
	}
	originals := make(map[string]string)
	for _, msg := range msgs {
		if tr, ok := msg.(agentcore.ToolResultMessage); ok {
			originals[tr.ToolCallID] = TextOf(tr.Content)
		}
	}
	restored := RestoreCards(replayed, originals)
	if countCards(restored) != 0 {
		t.Fatalf("restored cards = %d, want 0", countCards(restored))
	}
	foundRestored := false
	for _, msg := range restored {
		if tr, ok := msg.(agentcore.ToolResultMessage); ok && tr.ToolCallID == "call-a" {
			if TextOf(tr.Content) != longText("call-a") {
				t.Fatal("restore did not recover the original text")
			}
			foundRestored = true
		}
	}
	if !foundRestored {
		t.Fatal("call-a not found after restore")
	}
	if beforeState.Cuts[0].CardTier != state.Cuts[0].CardTier {
		t.Fatal("beforeState aliases state cuts")
	}
}

func TestArchiveCardsHonorsKeepRecentRounds(t *testing.T) {
	text := longText("call-x")
	card := RenderCard(CardInput{ToolCallID: "call-x", ToolName: "Bash", Text: text, BackupPath: "/p"})
	msgs := agentcore.MessageList{
		userMessage("start"),
		assistantWithCalls("call-x"),
		toolResult("call-x", "Bash", card, false),
	}
	opts := DefaultOptions(testWindow)
	opts.Enabled = true
	state, _ := Load(t.TempDir(), "session-1")
	state.AddCuts([]Cut{{
		ToolCallID: "call-x", ToolName: "Bash", Card: card,
		OriginalHash: TextHash(text), BackupPath: "/p", OriginalTokens: compaction.EstimateTextTokens(text),
	}}, 1, "2026-12-23T00:00:00Z")
	if _, _, count := ArchiveCards(msgs, state, opts, 1); count != 0 {
		t.Fatalf("newest round must be protected, archived %d", count)
	}
	updated, next, count := ArchiveCards(msgs, state, opts, 0)
	if count != 1 || !IsArchivedCard(TextOf(updated[2].(agentcore.ToolResultMessage).Content)) {
		t.Fatalf("archived count = %d", count)
	}
	if next.Cuts[0].CardTier != CardTierArchived {
		t.Fatalf("tier = %q", next.Cuts[0].CardTier)
	}
}

func TestReplayRejectsInvalidArchivedRecords(t *testing.T) {
	msgs, _ := fixture(3)
	opts := DefaultOptions(testWindow)
	opts.Enabled = true
	cuts, _ := Select(msgs, opts, hotUsage(), nil, storeOK)
	state, _ := Load(t.TempDir(), "session-1")
	state.AddCuts(cuts, 1, "2026-12-23T00:00:00Z")
	withCards := Apply(msgs, cuts)
	_, archived, _ := ArchiveCards(withCards, state, opts, 0)

	invalidTier := archived
	invalidTier.Cuts = append([]CutRecord(nil), archived.Cuts...)
	invalidTier.Cuts[0].CardTier = "bogus"
	if got := countCards(Replay(msgs, invalidTier)); got != len(archived.Cuts)-1 {
		t.Fatalf("bogus tier should be rejected, got %d cards", got)
	}
	mismatched := archived
	mismatched.Cuts = append([]CutRecord(nil), archived.Cuts...)
	full := RenderCard(CardInput{ToolCallID: mismatched.Cuts[0].ToolCallID, ToolName: "Bash", Text: "x"})
	mismatched.Cuts[0].Card = full
	mismatched.Cuts[0].CardHash = CardHash(full)
	if got := countCards(Replay(msgs, mismatched)); got != len(archived.Cuts)-1 {
		t.Fatalf("archived tier with a full card should be rejected, got %d cards", got)
	}

	// Estimator reconciliation must refresh cardTokens for archived cards too.
	aged := archived
	aged.Cuts = append([]CutRecord(nil), archived.Cuts...)
	aged.Stats.Estimator = "legacy-v0"
	aged.Cuts[0].CardTokens = 0
	if !ReconcileEstimates(msgs, &aged) {
		t.Fatal("stale estimator should reconcile")
	}
	if aged.Cuts[0].CardTokens <= 0 || aged.Cuts[0].CardTier != CardTierArchived {
		t.Fatalf("archived record not reconciled: %+v", aged.Cuts[0])
	}
}

func TestApplyReplayRestoreKeepImageBlocks(t *testing.T) {
	image := agentcore.NewImageContent("AAAA", "image/png")
	text := longText("img")
	original := toolResult("call-img", "Bash", text, false)
	original.Content = agentcore.ContentList{image, agentcore.NewTextContent(text)}
	card := RenderCard(CardInput{ToolCallID: "call-img", ToolName: "Bash", Text: text, BackupPath: "/p"})
	cut := Cut{
		ToolCallID:   "call-img",
		ToolName:     "Bash",
		Card:         card,
		CardHash:     CardHash(card),
		OriginalHash: TextHash(text),
	}
	check := func(label string, content agentcore.ContentList, wantText string) {
		t.Helper()
		if len(content) != 2 {
			t.Fatalf("%s: content blocks = %d, want 2", label, len(content))
		}
		if _, ok := content[0].(agentcore.ImageContent); !ok {
			t.Fatalf("%s: first block = %T, want ImageContent", label, content[0])
		}
		if got := TextOf(content); got != wantText {
			t.Fatalf("%s: text was not replaced correctly", label)
		}
	}
	applied := Apply(agentcore.MessageList{original}, []Cut{cut})
	check("apply", applied[0].(agentcore.ToolResultMessage).Content, card)

	state := State{
		SchemaVersion: SchemaVersion,
		SessionID:     "session-1",
		Cuts: []CutRecord{{
			ToolCallID:   "call-img",
			ToolName:     "Bash",
			Card:         card,
			CardHash:     CardHash(card),
			OriginalHash: TextHash(text),
		}},
	}
	replayed := Replay(agentcore.MessageList{original}, state)
	check("replay", replayed[0].(agentcore.ToolResultMessage).Content, card)

	restored := RestoreCards(replayed, map[string]string{"call-img": text})
	check("restore", restored[0].(agentcore.ToolResultMessage).Content, text)
}

func TestChineseSessionReachesStartLineWithoutProviderUsage(t *testing.T) {
	msgs := agentcore.MessageList{userMessage(strings.Repeat("中", 32000))}
	usage := compaction.EstimateContextTokens(msgs)
	opts := DefaultOptions(testWindow)
	if usage.Tokens < opts.StartTokens {
		t.Fatalf("32000 Han estimated %d tokens, want >= start line %d", usage.Tokens, opts.StartTokens)
	}
}

func TestStateLoadSaveReplayPrune(t *testing.T) {
	scratchDir := t.TempDir()
	const sid = "session-1"
	state, err := Load(scratchDir, sid)
	if err != nil || len(state.Cuts) != 0 {
		t.Fatalf("missing state should be empty: %v %+v", err, state)
	}
	msgs, _ := fixture(5)
	opts := DefaultOptions(testWindow)
	opts.Enabled = true
	cuts, _ := Select(msgs, opts, hotUsage(), nil, storeOK)
	for i := range cuts {
		cuts[i].BackupBytes = 100
	}
	state.AddCuts(cuts, 3, "2026-12-23T00:00:00Z")
	if state.Stats.Cuts != 3 || state.Stats.SavedTokens <= 0 || state.Stats.BackupBytes != 100 {
		t.Fatalf("unexpected stats: %+v", state.Stats)
	}
	if state.Stats.Estimator != compaction.EstimatorVersion {
		t.Fatalf("estimator = %q", state.Stats.Estimator)
	}
	if err := Save(scratchDir, sid, state); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(scratchDir, sid)
	if err != nil || len(loaded.Cuts) != 3 {
		t.Fatalf("round-trip failed: %v %+v", err, loaded)
	}
	replayed := Replay(msgs, loaded)
	if countCards(replayed) != 3 {
		t.Fatalf("expected 3 replayed cards, got %d", countCards(replayed))
	}
	// A tampered card hash is discarded.
	tamperedCard := loaded
	tamperedCard.Cuts = append([]CutRecord(nil), loaded.Cuts...)
	tamperedCard.Cuts[0].Card = "tampered"
	if got := countCards(Replay(msgs, tamperedCard)); got != 2 {
		t.Fatalf("tampered card record should be dropped, got %d cards", got)
	}
	// A rewritten original is left untouched.
	rewritten := append(agentcore.MessageList(nil), msgs...)
	for i, msg := range rewritten {
		if tr, ok := msg.(agentcore.ToolResultMessage); ok && tr.ToolCallID == "call-a" {
			tr.Content = agentcore.ContentList{agentcore.NewTextContent("rewritten by host")}
			rewritten[i] = tr
		}
	}
	if got := countCards(Replay(rewritten, loaded)); got != 2 {
		t.Fatalf("rewritten original should be dropped, got %d cards", got)
	}
	// Prune after compaction/truncation.
	pruned := agentcore.MessageList{msgs[0]}
	state2 := loaded
	Prune(pruned, &state2)
	if len(state2.Cuts) != 0 || state2.Stats.Cuts != 0 || state2.Stats.BackupBytes != 0 {
		t.Fatalf("prune should clear all cuts: %+v", state2)
	}
}

func TestStateLoadRejectsForeignIdentity(t *testing.T) {
	scratchDir := t.TempDir()
	msgs, _ := fixture(5)
	opts := DefaultOptions(testWindow)
	opts.Enabled = true
	cuts, _ := Select(msgs, opts, hotUsage(), nil, storeOK)
	state, _ := Load(scratchDir, "session-1")
	state.AddCuts(cuts, 1, "2026-12-23T00:00:00Z")
	if err := Save(scratchDir, "session-1", state); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(scratchDir, "session-2"); err == nil || len(got.Cuts) != 0 {
		t.Fatalf("foreign sessionId must be rejected: %v %+v", err, got)
	}
	// A state file with an empty sessionId is also rejected.
	path := StatePath(scratchDir, "session-3")
	if err := os.MkdirAll(StateDir(scratchDir, "session-3"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"schemaVersion":1,"sessionId":"","cuts":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(scratchDir, "session-3"); err == nil || len(got.Cuts) != 0 {
		t.Fatalf("empty sessionId must be rejected: %v %+v", err, got)
	}
	// An unsupported schema version is rejected.
	if err := os.WriteFile(path, []byte(`{"schemaVersion":99,"sessionId":"session-3","cuts":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(scratchDir, "session-3"); err == nil || len(got.Cuts) != 0 {
		t.Fatalf("unsupported schema must be rejected: %v %+v", err, got)
	}
}

func TestReconcileEstimatesKeepsCards(t *testing.T) {
	msgs, _ := fixture(5)
	opts := DefaultOptions(testWindow)
	opts.Enabled = true
	cuts, _ := Select(msgs, opts, hotUsage(), nil, storeOK)
	state, _ := Load(t.TempDir(), "session-1")
	state.AddCuts(cuts, 1, "2026-12-23T00:00:00Z")
	state.Stats.Estimator = "legacy-v0"
	state.Cuts[0].OriginalTokens = 0
	state.Cuts[0].CardTokens = 0
	if !ReconcileEstimates(msgs, &state) {
		t.Fatal("stale estimator should be reconciled")
	}
	if state.Stats.Estimator != compaction.EstimatorVersion {
		t.Fatalf("estimator = %q", state.Stats.Estimator)
	}
	if state.Cuts[0].OriginalTokens <= 0 || state.Cuts[0].CardTokens <= 0 || state.Stats.SavedTokens <= 0 {
		t.Fatalf("token fields were not recomputed: %+v %+v", state.Cuts[0], state.Stats)
	}
	if countCards(Replay(msgs, state)) != 3 {
		t.Fatal("cards must still apply after reconciling the estimator")
	}
	if ReconcileEstimates(msgs, &state) {
		t.Fatal("current estimator must be a no-op")
	}
}

func countCards(msgs agentcore.MessageList) int {
	n := 0
	for _, msg := range msgs {
		if tr, ok := msg.(agentcore.ToolResultMessage); ok && IsCard(TextOf(tr.Content)) {
			n++
		}
	}
	return n
}
