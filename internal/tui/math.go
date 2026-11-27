package tui

import (
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/xrzks/tau/internal/latex"
)

// mathMark brackets the number of a display formula in the Markdown handed to
// glamour, which sets the marker as a paragraph of its own; renderMarkdown then
// puts the formula's rows where the marker landed. The formula is laid out over
// several rows, which Markdown has no way to keep.
const mathMark = '\uE000'

// extractMath renders the LaTeX in text: a formula inside a line becomes its
// Unicode text, escaped so Markdown takes it literally, and a formula on lines
// of its own is laid out in two dimensions and left as a numbered marker. Code
// is left alone, as is a formula that is still streaming in with no end yet.
func extractMath(text string) (string, [][]string) {
	if !strings.ContainsAny(text, `$\`) {
		return text, nil
	}

	var (
		lines  = strings.Split(text, "\n")
		out    = make([]string, 0, len(lines))
		blocks [][]string
		fence  string
	)
	for i := 0; i < len(lines); i++ {
		prefix, body := splitContainer(lines[i])

		if fence != "" {
			if closesFence(body, fence) {
				fence = ""
			}
			out = append(out, lines[i])

			continue
		}
		if f := openFence(body); f != "" {
			fence = f
			out = append(out, lines[i])

			continue
		}

		if src, trailing, end, ok := displayMath(lines, i, prefix, body); ok {
			rows := latex.Display(src)
			if trailing != "" && len(rows) > 0 {
				rows[len(rows)-1] += trailing
			}
			if len(rows) > 0 {
				marker := prefix + string(mathMark) + strconv.Itoa(len(blocks)) + string(mathMark)
				if strings.TrimLeft(prefix, " \t") == "" && prefix != "" {
					// Under a list item, a blank line would start a paragraph
					// glamour runs into the item's first line; a line break
					// keeps the marker on a row of its own.
					out = append(out, marker)
				} else {
					gap := strings.TrimRight(prefix, " ")
					out = append(out, gap, marker, gap)
				}
				blocks = append(blocks, rows)
			}
			i = end

			continue
		}

		out = append(out, prefix+inlineMath(body))
	}

	return strings.Join(out, "\n"), blocks
}

// splitContainer splits off the indent and block quote markers a line starts
// with.
func splitContainer(line string) (prefix, body string) {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t' || line[i] == '>') {
		i++
	}

	return line[:i], line[i:]
}

// openFence returns the fence a line opens a code block with.
func openFence(body string) string {
	for _, c := range []byte{'`', '~'} {
		n := 0
		for n < len(body) && body[n] == c {
			n++
		}
		if n >= 3 {
			return body[:n]
		}
	}

	return ""
}

func closesFence(body, fence string) bool {
	return strings.HasPrefix(body, fence) && strings.Trim(body, fence[:1]+" \t") == ""
}

// displayMath reads a formula set on lines of its own, opened by $$ or \[ at
// the start of line i. It returns the source, any text after the closing
// delimiter and the line the formula ends on; ok is false when the line opens
// no formula or the formula is not closed yet.
func displayMath(lines []string, i int, prefix, body string) (src, trailing string, end int, ok bool) {
	var closer string
	switch {
	case strings.HasPrefix(body, "$$"):
		closer = "$$"
	case strings.HasPrefix(body, `\[`):
		closer = `\]`
	default:
		return "", "", 0, false
	}

	rest := body[2:]
	var parts []string
	for j := i; j < len(lines); j++ {
		if j > i {
			rest = continuation(lines[j], prefix)
		}
		if k := strings.Index(rest, closer); k >= 0 {
			parts = append(parts, rest[:k])
			trailing = strings.TrimSpace(rest[k+len(closer):])
			if j == i && trailing != "" && !isPunctuation(trailing) {
				// $$x$$ inside a sentence is set inline.
				return "", "", 0, false
			}

			return strings.Join(parts, "\n"), trailing, j, true
		}
		parts = append(parts, rest)
	}

	return "", "", 0, false
}

// continuation strips the container prefix the formula's first line had from
// a line after it.
func continuation(line, prefix string) string {
	if strings.HasPrefix(line, prefix) {
		return line[len(prefix):]
	}
	_, body := splitContainer(line)

	return body
}

func isPunctuation(s string) bool {
	return strings.Trim(s, ".,;:!?") == ""
}

// inlineMath renders the formulas inside a line: $…$, $$…$$ and \(…\). A $
// opens a formula only before a non-space and closes one only after a
// non-space and before no digit, so "$5 and $10" stays text.
func inlineMath(s string) string {
	if !strings.ContainsAny(s, `$\`) {
		return s
	}

	var b strings.Builder
	for i := 0; i < len(s); {
		switch c := s[i]; {
		case c == '`':
			n := run(s[i:], '`')
			if k := closingRun(s[i+n:], n); k >= 0 {
				b.WriteString(s[i : i+n+k+n])
				i += n + k + n

				continue
			}
			b.WriteString(s[i : i+n])
			i += n

			continue
		case c == '\\' && strings.HasPrefix(s[i:], `\(`):
			if k := strings.Index(s[i+2:], `\)`); k > 0 {
				b.WriteString(mathText(s[i+2 : i+2+k]))
				i += 2 + k + 2

				continue
			}
		case c == '\\' && i+1 < len(s):
			// An escape stays as written for glamour, except \$, which glamour
			// would show with its backslash.
			if s[i+1] == '$' {
				b.WriteByte('$')
			} else {
				b.WriteString(s[i : i+2])
			}
			i += 2

			continue
		case c == '$' && strings.HasPrefix(s[i:], "$$"):
			if k := strings.Index(s[i+2:], "$$"); k > 0 {
				b.WriteString(mathText(s[i+2 : i+2+k]))
				i += 2 + k + 2

				continue
			}
			b.WriteString("$$")
			i += 2

			continue
		case c == '$':
			if k := closingDollar(s, i); k > 0 {
				b.WriteString(mathText(s[i+1 : k]))
				i = k + 1

				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}

	return b.String()
}

// closingDollar finds the $ that closes the formula opened at s[i].
func closingDollar(s string, i int) int {
	if i+1 >= len(s) || s[i+1] == ' ' || s[i+1] == '\t' {
		return -1
	}
	for k := i + 1; k < len(s); k++ {
		switch s[k] {
		case '\\':
			k++
		case '`':
			// A formula does not run into a code span.
			return -1
		case '$':
			if s[k-1] == ' ' || s[k-1] == '\t' {
				return -1
			}
			if k+1 < len(s) && s[k+1] >= '0' && s[k+1] <= '9' {
				return -1
			}

			return k
		}
	}

	return -1
}

func run(s string, c byte) int {
	n := 0
	for n < len(s) && s[n] == c {
		n++
	}

	return n
}

// closingRun finds a run of exactly n backticks, the end of a code span.
func closingRun(s string, n int) int {
	for k := 0; k < len(s); {
		if s[k] != '`' {
			k++

			continue
		}
		m := run(s[k:], '`')
		if m == n {
			return k
		}
		k += m
	}

	return -1
}

// mathText renders a formula and escapes what Markdown would read as markup.
// Glamour shows a backslash before \, $, & and ~ as written, so those go
// unescaped: none of them starts markup in the text a formula renders to.
func mathText(src string) string {
	out := latex.Inline(src)

	var b strings.Builder
	for _, r := range out {
		if r < 0x80 && strings.ContainsRune("`*_{}[]<>()#+-.!|", r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}

	return b.String()
}

// placeMath puts the display formulas where their markers landed in the
// rendered lines, behind whatever indent or quote bar the marker was given.
func placeMath(lines []string, blocks [][]string) []string {
	if len(blocks) == 0 {
		return lines
	}

	out := make([]string, 0, len(lines))
	for _, line := range lines {
		plain := ansi.Strip(line)
		start := strings.IndexRune(plain, mathMark)
		if start < 0 {
			out = append(out, line)

			continue
		}
		rest := plain[start+len(string(mathMark)):]
		end := strings.IndexRune(rest, mathMark)
		n, err := strconv.Atoi(rest[:max(0, end)])
		if end < 0 || err != nil || n < 0 || n >= len(blocks) {
			out = append(out, line)

			continue
		}

		// The rows after the first repeat a quote bar, but not text the
		// marker came to share its row with.
		prefixW := ansi.StringWidth(plain[:start])
		first := ansi.Truncate(line, prefixW, "") + ansi.ResetStyle
		next := first
		if strings.Trim(plain[:start], " "+quoteBar) != "" {
			next = strings.Repeat(" ", prefixW)
		}
		for k, row := range blocks[n] {
			prefix := next
			if k == 0 {
				prefix = first
			}
			out = append(out, prefix+styleMath.Render(mathIndent+row))
		}
	}

	return out
}

// mathIndent sets a display formula in from the text, as a code block is.
const mathIndent = "  "
