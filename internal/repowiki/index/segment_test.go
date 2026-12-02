package index

import (
	"strings"
	"testing"
)

func TestSegmentCJKOneTokenPerRune(t *testing.T) {
	got := Segment("会话摘要")
	for _, r := range []string{"会", "话", "摘", "要"} {
		if !strings.Contains(got, r) {
			t.Fatalf("Segment(%q) = %q, missing CJK rune %q", "会话摘要", got, r)
		}
	}
	if strings.Contains(got, "会话") {
		t.Fatalf("CJK run must be split: %q", got)
	}
}

func TestSegmentASCIIIdentifierSubwords(t *testing.T) {
	got := Segment("WorkspaceBrief get_change_impact foo-bar")
	for _, want := range []string{
		"WorkspaceBrief", "Workspace", "Brief",
		"get_change_impact", "get", "change", "impact",
		"foo-bar", "foo", "bar",
	} {
		if !strings.Contains(" "+got+" ", " "+want+" ") {
			t.Fatalf("Segment(%q) = %q, missing term %q", "WorkspaceBrief get_change_impact foo-bar", got, want)
		}
	}
}

func TestSegmentFoldsPunctuation(t *testing.T) {
	got := Segment("代码检索，先做符号精确匹配；再走全文 BM25。")
	if strings.Contains(got, "，") || strings.Contains(got, "；") || strings.Contains(got, "。") {
		t.Fatalf("punctuation must be folded away: %q", got)
	}
	for _, r := range []string{"代", "码", "检", "索"} {
		if !strings.Contains(got, r) {
			t.Fatalf("missing CJK rune %q in %q", r, got)
		}
	}
}

func TestMatchExpressionCJKPhrase(t *testing.T) {
	got := MatchExpression("会话摘要")
	if got != `"会 话 摘 要"` {
		t.Fatalf("MatchExpression = %q, want a CJK phrase query", got)
	}
}

func TestMatchExpressionASCIIQuotedAndAnd(t *testing.T) {
	got := MatchExpression("workspace brief")
	if got != `"workspace" AND "brief"` {
		t.Fatalf("MatchExpression = %q", got)
	}
}

func TestSegmentEmpty(t *testing.T) {
	if got := Segment(""); got != "" {
		t.Fatalf("Segment(\"\") = %q", got)
	}
	if got := MatchExpression(""); got != "" {
		t.Fatalf("MatchExpression(\"\") = %q", got)
	}
}
