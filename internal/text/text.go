// Package text holds the truncation helpers shared by the tool, agent and tui
// layers.
package text

import (
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// Ellipsis marks a cut.
const Ellipsis = "…"

// Clip cuts s to at most n bytes without splitting a rune, ending a cut with
// Ellipsis.
func Clip(s string, n int) string {
	if len(s) <= n {
		return s
	}

	return s[:runeCutPrefix(s, n)] + Ellipsis
}

// ClipCells cuts s to at most width terminal cells, ending a cut with Ellipsis.
// It measures display width and keeps escape sequences intact, unlike Clip.
func ClipCells(s string, width int) string {
	if width < 1 || ansi.StringWidth(s) <= width {
		return s
	}
	if width == 1 {
		return Ellipsis
	}

	return ansi.Truncate(s, width, Ellipsis)
}

// HeadTail splits s into a head and a tail that fit the byte budgets without
// splitting a rune or a line. Both parts are slices of s.
func HeadTail(s string, head, tail int) (string, string) {
	headEnd := runeCutPrefix(s, head)
	if i := strings.LastIndexByte(s[:headEnd], '\n'); i >= 0 {
		headEnd = i + 1
	}
	tailStart := runeCutSuffix(s, tail)
	if i := strings.IndexByte(s[tailStart:], '\n'); i >= 0 {
		tailStart += i + 1
	}
	if tailStart < headEnd {
		tailStart = headEnd
	}

	return s[:headEnd], s[tailStart:]
}

// runeCutPrefix returns the largest index <= max that does not split a rune.
func runeCutPrefix(s string, max int) int {
	if max >= len(s) {
		return len(s)
	}
	for i := max; i > 0; i-- {
		if utf8.RuneStart(s[i]) {
			return i
		}
	}

	return 0
}

// runeCutSuffix returns the smallest index >= len(s)-max that does not split a
// rune.
func runeCutSuffix(s string, max int) int {
	if max >= len(s) {
		return 0
	}
	start := len(s) - max
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}

	return start
}
