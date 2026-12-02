// Package index implements the FTS5 text segmentation used by Repo Wiki.
//
// SQLite's unicode61 tokenizer treats a run of CJK characters as one token, so
// MATCH '中文' returns zero rows. We therefore pre-segment both the indexed text
// and the query with the same rules (plan §8.1): CJK runs become one token per
// character, and ASCII identifiers keep their whole form while also emitting
// camelCase / snake_case / kebab-case subwords. Punctuation and repeated
// whitespace are folded to a single space so phrase queries are not truncated
// by a comma in the middle of a Chinese sentence.
package index

import (
	"strings"
	"unicode"
)

// Segment prepares text for insertion into cards_fts.search_text.
func Segment(text string) string {
	if text == "" {
		return ""
	}
	var out []string
	for _, tok := range splitTokens(text) {
		if tok.cjk {
			// One token per CJK character; unicode61 will fold each into its
			// own term once space-separated.
			out = append(out, strings.Join(tok.parts, " "))
			continue
		}
		word := tok.raw
		out = append(out, word)
		for _, sub := range subwords(word) {
			if sub != word {
				out = append(out, sub)
			}
		}
	}
	return strings.Join(out, " ")
}

// MatchExpression turns a user query into an FTS5 MATCH expression using the
// same segmentation as Segment. CJK runs become phrase queries ("会 话 摘 要");
// ASCII terms are emitted as-is; multiple segments are AND-combined.
func MatchExpression(query string) string {
	tokens := splitTokens(query)
	if len(tokens) == 0 {
		return ""
	}
	var parts []string
	for _, tok := range tokens {
		if tok.cjk {
			parts = append(parts, `"`+strings.Join(tok.parts, " ")+`"`)
		} else {
			parts = append(parts, quoteTerm(tok.raw))
		}
	}
	return strings.Join(parts, " AND ")
}

// quoteTerm keeps an ASCII identifier as a single FTS term. Double quotes make
// FTS5 treat it as a phrase so punctuation such as ':' or '/' cannot be
// parsed as an operator.
func quoteTerm(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

type token struct {
	raw   string
	cjk   bool
	parts []string // only for CJK: one rune per entry
}

func splitTokens(s string) []token {
	var out []token
	var ascii strings.Builder
	var cjk []string

	flushASCII := func() {
		if ascii.Len() > 0 {
			out = append(out, token{raw: ascii.String()})
			ascii.Reset()
		}
	}
	flushCJK := func() {
		if len(cjk) > 0 {
			out = append(out, token{cjk: true, parts: append([]string(nil), cjk...)})
			cjk = nil
		}
	}

	for _, r := range s {
		switch {
		case unicode.Is(unicode.Han, r) ||
			(r >= '\u3400' && r <= '\u4dbf') || // CJK Ext A
			(r >= '\uf900' && r <= '\ufaff'): // compatibility ideographs
			flushASCII()
			cjk = append(cjk, string(r))
		case isASCIIWord(r):
			flushCJK()
			ascii.WriteRune(r)
		default:
			flushASCII()
			flushCJK()
		}
	}
	flushASCII()
	flushCJK()
	return out
}

func isASCIIWord(r rune) bool {
	return r == '_' || r == '-' || r == '.' || r == '/' ||
		(r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

// subwords splits an ASCII identifier on separators and camelCase boundaries.
// Single-character fragments are dropped to avoid noise (plan §8.1).
func subwords(word string) []string {
	var out []string
	fields := strings.FieldsFunc(word, func(r rune) bool {
		return r == '_' || r == '-' || r == '.' || r == '/' || r == ':' || r == '#' || r == '@'
	})
	seen := make(map[string]bool)
	add := func(s string) {
		if len([]rune(s)) < 2 || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	for _, f := range fields {
		add(f)
		for _, piece := range splitCamel(f) {
			add(piece)
		}
	}
	return out
}

func splitCamel(s string) []string {
	rs := []rune(s)
	if len(rs) < 2 {
		return nil
	}
	var out []string
	start := 0
	for i := 1; i < len(rs); i++ {
		prev, cur := rs[i-1], rs[i]
		boundary := false
		if unicode.IsLower(prev) && unicode.IsUpper(cur) {
			boundary = true
		} else if unicode.IsUpper(prev) && unicode.IsUpper(cur) && i+1 < len(rs) && unicode.IsLower(rs[i+1]) {
			boundary = true
		} else if unicode.IsDigit(prev) != unicode.IsDigit(cur) && unicode.IsLetter(prev) && unicode.IsLetter(cur) {
			boundary = true
		}
		if boundary {
			out = append(out, string(rs[start:i]))
			start = i
		}
	}
	out = append(out, string(rs[start:]))
	return out
}
