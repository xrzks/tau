package tui

import (
	"strings"

	"github.com/xrzks/tau/internal/latex"
)

// MathStream rewrites the LaTeX in a Markdown answer as Unicode while it
// streams in, for a piped answer read by a program that renders the Markdown
// but not the math. A formula inside a line becomes its Unicode text, escaped
// as Markdown; one on lines of its own is laid out in two dimensions in a
// fenced block with the info string "formula", not "math", which renderers take
// for LaTeX. Code is left alone. Text goes out
// as soon as it cannot be part of a formula: a line is held back only from its
// first $, \ or backtick until it ends, and a display formula until it closes.
type MathStream struct {
	// pending is the text received but not yet settled: the current line, or
	// the lines of a display formula that has not closed.
	pending string
	// sent is how much of pending's first line has gone out as it was.
	sent int
	// fence is the fence of the code block the text is in, if any.
	fence string
}

// Write takes the next chunk of the answer and returns the text that can go
// out now.
func (m *MathStream) Write(chunk string) string {
	m.pending += chunk

	return m.drain(false)
}

// Flush returns what is still held back, as the answer has ended: a formula
// that never closed goes out as it was written.
func (m *MathStream) Flush() string {
	return m.drain(true)
}

func (m *MathStream) drain(final bool) string {
	var out strings.Builder
	for m.pending != "" {
		end := strings.IndexByte(m.pending, '\n')
		if end < 0 && !final {
			out.WriteString(m.partial())

			return out.String()
		}
		line, rest, nl := m.pending, "", ""
		if end >= 0 {
			line, rest, nl = m.pending[:end], m.pending[end+1:], "\n"
		}
		prefix, body := splitContainer(line)

		if m.fence == "" && (strings.HasPrefix(body, "$$") || strings.HasPrefix(body, `\[`)) {
			written, used, ok := m.display(final)
			if !ok {
				return out.String()
			}
			if used > 0 {
				out.WriteString(written)
				m.consume(used)

				continue
			}
		}

		var settled string
		switch {
		case m.fence != "":
			if closesFence(body, m.fence) {
				m.fence = ""
			}
			settled = line
		case openFence(body) != "":
			m.fence = openFence(body)
			settled = line
		default:
			settled = prefix + inlineMath(body)
		}
		// Rendering leaves the text before the first $, \ or backtick as it
		// was, and only that much went out early.
		out.WriteString(settled[m.sent:] + nl)
		m.pending, m.sent = rest, 0
	}

	return out.String()
}

// partial returns what of the unfinished line can go out already.
func (m *MathStream) partial() string {
	safe := len(m.pending)
	if m.fence == "" {
		if i := strings.IndexAny(m.pending, "$\\`"); i >= 0 {
			safe = i
		}
	}
	if safe <= m.sent {
		return ""
	}
	out := m.pending[m.sent:safe]
	m.sent = safe

	return out
}

// display renders the display formula pending starts with. ok is false while
// it has not closed; used is zero when the line turns out to set it inline,
// like "$$x$$ is", and otherwise counts the bytes of pending it took.
func (m *MathStream) display(final bool) (written string, used int, ok bool) {
	lines := strings.Split(m.pending, "\n")
	complete := lines[:len(lines)-1]
	if final {
		complete = lines
	}
	prefix, body := splitContainer(lines[0])
	src, trailing, end, found := displayMath(complete, 0, prefix, body)
	if !found {
		closer := "$$"
		if strings.HasPrefix(body, `\[`) {
			closer = `\]`
		}
		closed := strings.Contains(strings.Join(complete, "\n")[len(prefix)+2:], closer)
		if !closed && !final {
			return "", 0, false
		}

		// Set inline, or never closed: the line is ordinary text.
		return "", 0, true
	}

	rows := latex.Display(src)
	var b strings.Builder
	b.WriteString(prefix[min(m.sent, len(prefix)):] + "```formula\n")
	for i, row := range rows {
		if i == len(rows)-1 {
			row += trailing
		}
		b.WriteString(prefix + row + "\n")
	}
	b.WriteString(prefix + "```")
	used = len(strings.Join(lines[:end+1], "\n"))
	if end+1 < len(lines) {
		used++
		b.WriteString("\n")
	}

	return b.String(), used, true
}

func (m *MathStream) consume(n int) {
	m.pending, m.sent = m.pending[n:], 0
}
