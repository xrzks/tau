package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/xrzks/tau/internal/text"
)

type blockKind int

const (
	blockUserText blockKind = iota
	blockAssistantText
	blockToolCall
	// blockNotice reports something that went wrong.
	blockNotice
	// blockNote reports what the session is doing, such as the sandbox it runs
	// under or a compaction.
	blockNote
)

type block struct {
	kind blockKind
	text string
	name string
	// id pairs a call with the result that closes it.
	id     string
	failed bool
	// output is the whole result, kept for ctrl+o.
	output string

	rendered blockCache
}

// lines is the uncached styled and wrapped form of b at width.
func (b block) lines(width int, plain bool) []string {
	// The text is made drawable once, before anything measures it.
	b.text = drawableText(b.text)

	// Glamour styles and wraps a settled reply at the viewport width, so it
	// skips the plain-text wrap below.
	if b.kind == blockAssistantText && !plain {
		return renderMarkdown(b.text, width)
	}

	wrap := width
	if b.kind == blockUserText {
		wrap -= 2 * userPadX
	}

	lines := renderLines(b.rawLines(wrap), wrap)
	if b.kind == blockUserText {
		lines = padUser(lines, width)
	}

	return lines
}

// Padding inside the user surface band.
const (
	userPadX = 1
	userPadY = 1
)

// padUser insets the user lines and extends them, and the blank rows around
// them, to the full width so the surface spans the row.
func padUser(lines []string, width int) []string {
	blank := styleUserText.Render(strings.Repeat(" ", width))
	inset := styleUserText.Render(strings.Repeat(" ", userPadX))

	out := make([]string, 0, len(lines)+2*userPadY)
	for range userPadY {
		out = append(out, blank)
	}
	for _, line := range lines {
		line = inset + line
		if pad := width - ansi.StringWidth(line); pad > 0 {
			line += styleUserText.Render(strings.Repeat(" ", pad))
		}
		out = append(out, line)
	}
	for range userPadY {
		out = append(out, blank)
	}

	return out
}

// span is a run of text with the style it is drawn in.
type span struct {
	text  string
	style lipgloss.Style
}

// line is one row of a block, as the spans it is drawn from.
type line []span

// String returns the row's text without its styling.
func (l line) String() string {
	var b strings.Builder
	for _, s := range l {
		b.WriteString(s.text)
	}

	return b.String()
}

// styled returns the row with each span in its style.
func (l line) styled() string {
	var b strings.Builder
	for _, s := range l {
		if s.text != "" {
			b.WriteString(s.style.Render(s.text))
		}
	}

	return b.String()
}

// rawLines is the block's rows, before wrapping, as plain text and the style each
// run of it takes.
func (b block) rawLines(width int) []line {
	switch b.kind {
	case blockUserText:
		lines := strings.Split(b.text, "\n")
		// A prompt keeps the blank lines between its own lines: they are part of what
		// the user wrote.
		for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
			lines = lines[:len(lines)-1]
		}
		out := make([]line, 0, len(lines))
		for _, text := range lines {
			if strings.TrimSpace(text) == "" {
				out = append(out, nil)
				continue
			}
			out = append(out, line{{text: text, style: styleUserText}})
		}
		return out
	case blockAssistantText:
		lines := strings.Split(b.text, "\n")
		out := make([]line, 0, len(lines))
		for _, text := range lines {
			out = append(out, line{{text: text, style: styleBody}})
		}
		return out
	case blockToolCall:
		// A failed call carries the failure in its marker alone; the glyph
		// reads without colour.
		mark, markStyle := callMark, styleCallMark
		if b.failed {
			mark, markStyle = failedMark, styleCallFailMark
		}

		lines := strings.Split(b.text, "\n")
		head := line{{text: mark, style: markStyle}}
		if b.name != "" {
			head = append(head, span{text: b.name + " ", style: styleCallName})
		}

		out := []line{append(head, span{text: lines[0], style: styleCallArgs})}
		// A failed call carries its output under the call line, so the
		// continuation lines sit tight and take the muted call-arg style.
		for _, text := range lines[1:] {
			out = append(out, line{{text: "  " + text, style: styleCallArgs}})
		}
		// The result never sits in the transcript: it is behind ctrl+o, where it costs
		// no rows and stays whole.
		if !b.failed || b.output == "" {
			return out
		}
		out = append(out, line{{text: text.ClipCells("    … ctrl+o for the full output", width), style: styleCallHint}})

		return out
	case blockNotice:
		return []line{{
			{text: "! ", style: styleNoticeMark},
			{text: b.text, style: styleNoticeText},
		}}
	case blockNote:
		return []line{{
			{text: noteMark, style: styleNoteMark},
			{text: b.text, style: styleNoteText},
		}}
	default:
		return nil
	}
}

// renderLines styles the block's rows and wraps them.
func renderLines(lines []line, width int) []string {
	out := make([]string, 0, len(lines))

	for _, l := range lines {
		text := l.styled()
		if text == "" || width < 1 {
			out = append(out, text)
			continue
		}
		out = append(out, wrapStyled(text, width)...)
	}

	return out
}

// callMark is the glyph that opens a call line.
const (
	callMark   = "· "
	failedMark = "✗ "
)

// noteMark opens a note line.
const noteMark = "› "

// drawableText makes raw text fit to be measured.
func drawableText(s string) string {
	// A whole escape sequence goes, not only its introducer: the rest of it
	// would otherwise print as literal text.
	s = ansi.Strip(s)

	var b strings.Builder
	b.Grow(len(s))

	for _, r := range s {
		switch {
		case r == '\t':
			b.WriteString("    ")
		case r == '\n' || (r >= 0x20 && r != 0x7f):
			b.WriteRune(r)
		}
	}

	return b.String()
}

func wrapLines(lines []string, width int) []string {
	if width < 1 {
		return lines
	}
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if line == "" {
			out = append(out, "")
			continue
		}
		out = append(out, wrapStyled(line, width)...)
	}

	return out
}

// wrapStyled wraps one styled line to width, and cuts what the wrap could not fit.
func wrapStyled(text string, width int) []string {
	out := strings.Split(ansi.Wrap(text, width, ""), "\n")
	for i, line := range out {
		if ansi.StringWidth(line) > width {
			out[i] = ansi.Truncate(line, width, "")
		}
	}

	return out
}
