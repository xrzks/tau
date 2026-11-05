// Package text holds the truncation helpers shared by the tool, agent and tui
// layers.
package text

import (
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// Ellipsis marks a cut.
const Ellipsis = "…"

// OneLine joins the words of s with single spaces and clips it to 120 bytes, so
// a call's summary stays one readable row.
func OneLine(s string) string {
	return Clip(strings.Join(strings.Fields(s), " "), 120)
}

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

// Cut is a string truncated to the byte budgets of its two ends: each keeps
// whole lines and runes, and Elided is the middle they leave out.
type Cut struct {
	Head   string
	Tail   string
	Elided string
}

// Bytes cuts s so its head and tail fit the byte budgets without splitting a
// rune or a line.
func Bytes(s string, head, tail int) Cut {
	h, t := headTail(s, head, tail)

	return Cut{Head: h, Tail: t, Elided: s[len(h) : len(s)-len(t)]}
}

// Inline joins the kept ends with marker between them.
func (c Cut) Inline(marker string) string {
	var b strings.Builder
	b.WriteString(c.Head)
	if c.Head != "" && !strings.HasSuffix(c.Head, "\n") {
		b.WriteString("\n")
	}
	b.WriteString(marker)
	b.WriteString("\n")
	b.WriteString(c.Tail)

	return b.String()
}

// Block joins the kept ends with marker on a line of its own, set off by a blank
// line on each side.
func (c Cut) Block(marker string) string {
	var b strings.Builder
	if c.Head != "" {
		b.WriteString(c.Head)
		if !strings.HasSuffix(c.Head, "\n") {
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	b.WriteString(marker)
	b.WriteString("\n")
	if c.Tail != "" {
		b.WriteString("\n")
		b.WriteString(c.Tail)
	}

	return b.String()
}

// headTail splits s into a head and a tail that fit the byte budgets without
// splitting a rune or a line. Both parts are slices of s.
func headTail(s string, head, tail int) (string, string) {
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

// lineEnds cuts an already gathered head and tail to whole lines and runes.
func lineEnds(head, tail string) (string, string) {
	for len(head) > 0 {
		if r, size := utf8.DecodeLastRuneInString(head); r != utf8.RuneError || size > 1 {
			break
		}
		head = head[:len(head)-1]
	}
	if i := strings.LastIndexByte(head, '\n'); i >= 0 {
		head = head[:i+1]
	}
	for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	if i := strings.IndexByte(tail, '\n'); i >= 0 {
		tail = tail[i+1:]
	}

	return head, tail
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

// Buffer is a bounded io.Writer that keeps the head and tail of a stream, so a
// command that floods its output cannot exhaust memory. It is the streaming
// form of Bytes.
type Buffer struct {
	mu               sync.Mutex
	head, tail       []byte
	headMax, tailMax int
	total            int
}

// NewBuffer returns a Buffer that keeps head bytes from the start of a stream
// and tail bytes from its end.
func NewBuffer(head, tail int) *Buffer {
	return &Buffer{headMax: head, tailMax: tail}
}

// Write implements io.Writer.
func (b *Buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	n := len(p)
	b.total += n

	if room := b.headMax - len(b.head); room > 0 {
		take := min(room, len(p))
		b.head = append(b.head, p[:take]...)
		p = p[take:]
	}
	if len(p) >= b.tailMax {
		// The tail holds only the newest bytes, so a write at least as long
		// as the budget replaces it whole.
		b.tail = append(b.tail[:0], p[len(p)-b.tailMax:]...)

		return n, nil
	}
	b.tail = append(b.tail, p...)
	if over := len(b.tail) - b.tailMax; over > 0 {
		b.tail = append(b.tail[:0], b.tail[over:]...)
	}

	return n, nil
}

// Cut returns the kept ends and the number of bytes they leave out. When the
// stream fits, the ends join back into it unchanged.
func (b *Buffer) Cut() (Cut, int) {
	b.mu.Lock()
	defer b.mu.Unlock()

	head, tail := string(b.head), string(b.tail)
	if dropped := b.total - len(head) - len(tail); dropped <= 0 {
		return Cut{Head: head, Tail: tail}, 0
	}
	head, tail = lineEnds(head, tail)

	return Cut{Head: head, Tail: tail}, b.total - len(head) - len(tail)
}
