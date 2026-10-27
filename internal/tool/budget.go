package tool

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Truncate applies the output budget. It keeps the head and the tail of text at
// line boundaries and elides the middle. The result is what both the model and
// the UI see.
func Truncate(text string, budget int, isError bool) (string, bool) {
	if budget <= 0 || len(text) <= budget {
		return text, false
	}

	headBudget, tailBudget := budget/2, budget-budget/2
	if isError {
		// Errors live at the end, so give the tail the larger share.
		headBudget = budget / 4
		tailBudget = budget - headBudget
	}

	// Cut at runes first, then round each cut out to a line boundary.
	headEnd := runeCutPrefix(text, headBudget)
	if i := strings.LastIndexByte(text[:headEnd], '\n'); i >= 0 {
		headEnd = i + 1
	}
	tailStart := runeCutSuffix(text, tailBudget)
	if i := strings.IndexByte(text[tailStart:], '\n'); i >= 0 {
		tailStart += i + 1
	}

	head := text[:headEnd] // ends at a newline, or is the whole prefix
	tail := text[tailStart:]

	marker := fmt.Sprintf("[tau: %d of %d lines elided]", countLines(text[headEnd:tailStart]), countLines(text))

	var b strings.Builder
	if head != "" {
		b.WriteString(head)
		if !strings.HasSuffix(head, "\n") {
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	b.WriteString(marker)
	b.WriteString("\n")
	if tail != "" {
		b.WriteString("\n")
		b.WriteString(tail)
	}

	return b.String(), true
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}

	return n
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
