// Package textutil separates human-readable text from binary blobs during
// repository ingestion. It is shared by ingest (which decides what enters the
// index) and cards (which decides what can be quoted as evidence).
package textutil

// IsBinary reports whether b looks like a non-text blob.
//
// The check is deliberately conservative: CJK source encoded in GBK/Shift-JIS
// is not valid UTF-8 but must stay in the index, so utf8.Valid is NOT used.
// NUL bytes and a high density of C0 control characters are the reliable
// signals for images, fonts, archives and compiled artifacts.
func IsBinary(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	sample := b
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	controls := 0
	for _, c := range sample {
		if c == 0 {
			return true
		}
		// TAB (0x09), LF (0x0a) and CR (0x0d) are legitimate text whitespace.
		if c < 0x09 || (c >= 0x0b && c <= 0x0c) || (c >= 0x0e && c <= 0x1f) || c == 0x7f {
			controls++
		}
	}
	// Source/config text may contain a handful of control bytes, but never
	// ~10% of the sample; binary headers/palettes routinely do.
	return controls*10 >= len(sample)
}
