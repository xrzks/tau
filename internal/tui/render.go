package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type blockKind int

const (
	blockUserText blockKind = iota
	blockAssistantText
	blockToolCall
	blockNotice
)

type block struct {
	kind   blockKind
	text   string
	name   string
	failed bool

	rendered blockCache
}

// lines is the uncached styled and wrapped form of b at width.
func (b block) lines(width int) []string {
	// Assistant replies are Markdown. Glamour styles and wraps them at the
	// viewport width, so they skip the plain-text wrap below.
	if b.kind == blockAssistantText {
		return renderMarkdown(b.text, width)
	}

	wrap := width
	if b.kind == blockUserText {
		wrap -= 2 * userPadX
	}

	lines := renderLines(b.rawLines(), wrap)
	if b.kind == blockUserText {
		lines = padUser(lines, width)
	}

	return lines
}

// Padding inside the user surface band. The text is inset from the row edges
// and given a row of breathing room above and below, so the band reads as a
// padded card rather than a tinted line.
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

// line is one row of a block, as the spans it is drawn from. The text is plain
// until it is styled, so a style can never change how a row is measured.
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

// rawLines is the block's rows, before wrapping, as plain text and the style
// each run of it takes. Reaching for the palette here means no caller has to
// recognise a marker in a styled string afterwards.
func (b block) rawLines() []line {
	switch b.kind {
	case blockUserText:
		lines := strings.Split(b.text, "\n")
		// A prompt keeps the blank lines between its own lines: they are part
		// of what the user wrote. Only the trailing ones are dropped, since a
		// prompt that ends with a newline would otherwise add empty rows to
		// the band.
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
		return out
	case blockNotice:
		return []line{{
			{text: "! ", style: styleNoticeMark},
			{text: b.text, style: styleNoticeText},
		}}
	default:
		return nil
	}
}

// renderLines styles the block's rows and wraps them. The wrap runs on the
// styled text: an escape sequence has no width, so a style cannot move a break.
func renderLines(lines []line, width int) []string {
	out := make([]string, 0, len(lines))

	for _, l := range lines {
		text := l.styled()
		if text == "" || width < 1 {
			out = append(out, text)
			continue
		}
		out = append(out, strings.Split(ansi.Wrap(text, width, ""), "\n")...)
	}

	return out
}

// callMark is the glyph that opens a call line. A failed call swaps it for
// failedMark, which reads even without colour; both are one cell wide, so the
// swap cannot change how the line is measured.
const (
	callMark   = "· "
	failedMark = "✗ "
)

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
		out = append(out, strings.Split(ansi.Wrap(line, width, ""), "\n")...)
	}

	return out
}
