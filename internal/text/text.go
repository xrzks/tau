// Package text holds the truncation helpers shared by the tool, agent and tui
// layers.
package text

import (
	"strings"
	"sync"
	"unicode/utf8"
)

// Ellipsis marks a cut.
const Ellipsis = "…"

// OneLine joins the words of s with single spaces and clips it to 120 bytes, so
// a call's summary stays one readable row. The summary is the model's text on
// its way to a terminal, so control characters are dropped first.
func OneLine(s string) string {
	return Clip(strings.Join(strings.Fields(Printable(s)), " "), 120)
}

// Printable drops the control characters from s except line feeds and tabs. The
// model's text reaches the terminal, and an escape sequence in it, such as one
// copied from a fetched page, would otherwise drive the terminal: write the
// clipboard, retitle the window or move the cursor under the prompt. A carriage
// return goes too, so a CRLF line ends like any other.
func Printable(s string) string {
	if strings.IndexFunc(s, isControl) < 0 {
		return s
	}

	return strings.Map(func(r rune) rune {
		if isControl(r) {
			return -1
		}

		return r
	}, s)
}

// isControl reports a C0 or C1 control character, or DEL, other than a line
// feed or a tab.
func isControl(r rune) bool {
	switch {
	case r == '\n' || r == '\t':
		return false
	case r < 0x20 || r == 0x7f:
		return true
	}

	return r >= 0x80 && r <= 0x9f
}

// Clip cuts s to at most n bytes without splitting a rune, ending a cut with
// Ellipsis.
func Clip(s string, n int) string {
	if len(s) <= n {
		return s
	}

	return s[:runeCutPrefix(s, n)] + Ellipsis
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
	atLineStart := tailStart == 0 || s[tailStart-1] == '\n'
	tailStart = len(s) - len(lineTail(s[tailStart:], atLineStart))
	if tailStart < headEnd {
		tailStart = headEnd
	}

	return s[:headEnd], s[tailStart:]
}

// lineEnds cuts an already gathered head and tail to whole lines and runes.
// atLineStart reports that the tail begins a line, so its first line is whole.
func lineEnds(head, tail string, atLineStart bool) (string, string) {
	for len(head) > 0 {
		if r, size := utf8.DecodeLastRuneInString(head); r != utf8.RuneError || size > 1 {
			break
		}
		head = head[:len(head)-1]
	}
	if i := strings.LastIndexByte(head, '\n'); i >= 0 {
		head = head[:i+1]
	}

	return head, lineTail(tail, atLineStart)
}

// lineTail drops the partial line a tail starts with, unless it starts a line
// already or that line is all there is: the end of a long single-line output,
// often the error, is worth more than a clean edge.
func lineTail(tail string, atLineStart bool) string {
	for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
		atLineStart = false
	}
	if atLineStart {
		return tail
	}
	if i := strings.IndexByte(tail, '\n'); i >= 0 && i+1 < len(tail) {
		tail = tail[i+1:]
	}

	return tail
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
	// The tail keeps one byte more than its budget: the byte before the kept
	// tail tells Cut whether the tail starts a line.
	keep := b.tailMax + 1
	if len(p) >= keep {
		// The tail holds only the newest bytes, so a write at least as long
		// as the budget replaces it whole.
		b.tail = append(b.tail[:0], p[len(p)-keep:]...)

		return n, nil
	}
	b.tail = append(b.tail, p...)
	if over := len(b.tail) - keep; over > 0 {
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
	if b.total-len(head) <= b.tailMax {
		return Cut{Head: head, Tail: tail}, 0
	}
	// The stream overflowed, so the tail holds the extra byte before it.
	atLineStart := tail[0] == '\n'
	head, tail = lineEnds(head, tail[1:], atLineStart)

	return Cut{Head: head, Tail: tail}, b.total - len(head) - len(tail)
}
