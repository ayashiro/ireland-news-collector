// Package textlimit enforces the per-field length limits from the design doc.
//
// Bluesky counts graphemes and Threads counts runes (Unicode code points). A
// field is within its limit only when both counts are within it, so the stored
// text is safe for either platform.
package textlimit

import (
	"strings"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// Limits for each generated field, in characters.
const (
	Headline = 15
	Lead     = 55
	Detail   = 125
)

const ellipsis = "…"

// Count returns the larger of the grapheme count and the rune count of s.
func Count(s string) int {
	g := uniseg.GraphemeClusterCount(s)
	r := utf8.RuneCountInString(s)
	if r > g {
		return r
	}
	return g
}

// Fit trims whitespace and, when s is longer than limit, cuts it at a grapheme
// boundary and appends "…" so that the result is exactly within limit.
// It reports whether s had to be cut.
func Fit(s string, limit int) (string, bool) {
	s = strings.Join(strings.Fields(s), " ")
	if Count(s) <= limit {
		return s, false
	}
	if limit <= 0 {
		return "", true
	}
	var b strings.Builder
	budget := limit - utf8.RuneCountInString(ellipsis)
	used := 0
	gr := uniseg.NewGraphemes(s)
	for gr.Next() {
		cluster := gr.Str()
		n := utf8.RuneCountInString(cluster) // a cluster is >= 1 rune and counts as 1 grapheme
		if used+n > budget {
			break
		}
		b.WriteString(cluster)
		used += n
	}
	return strings.TrimRight(b.String(), " 、。,.") + ellipsis, true
}
