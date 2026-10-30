package tui

import (
	"fmt"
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
	kind blockKind
	text string
	name string
	// id pairs a call with the result that closes it. closeCalls emits a start
	// and an end for calls that never ran, so starts and ends do not alternate
	// and position alone cannot pair them.
	id     string
	failed bool
	// meta is the result's status row, empty when the call has none to show.
	meta string
	// preview is what the result shows unasked, already sanitized and capped
	// by tool.Summarise, joined into one string so the render key stays
	// comparable without an allocation per frame.
	preview string
	// more is how many result lines the preview left out.
	more int
	// output is the whole result, kept so ctrl+o can reveal what the preview
	// folded away.
	output string

	rendered blockCache
}

// lines is the uncached styled and wrapped form of b at width. A reply still
// streaming is rendered literally: Markdown's own syntax can change mid-token,
// and re-parsing the whole reply on every flush is what the cache exists to
// avoid.
func (b block) lines(width int, plain bool) []string {
	// The text is made drawable once, before anything measures it. b is a copy,
	// so the block itself keeps the text it was given.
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
// recognise a marker in a styled string afterwards. width is how wide the rows
// will be drawn, which only the tool result measures against: its preview is
// clipped rather than wrapped, so one long line cannot become twenty rows.
func (b block) rawLines(width int) []line {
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
		// A success reads as its call line alone: the result is there behind
		// ctrl+o when it is wanted. Only a failure earns rows of its own, since
		// its output is the answer.
		if b.meta == "" || !b.failed {
			return out
		}

		// The result rows are indented under the call they answer. Their text
		// is clipped, never wrapped, so the block's height stays the sum of its
		// parts however long a single line is.
		metaStyle := styleCallOk
		if b.failed {
			metaStyle = styleCallErr
		}
		out = append(out, line{{text: "  " + b.meta, style: metaStyle}})
		for _, text := range splitPreview(b.preview) {
			out = append(out, line{{text: "    " + clip(text, max(1, width-4)), style: styleCallArgs}})
		}
		if b.more > 0 {
			// A folded result names how much it hid; one whose preview was
			// withheld entirely would only repeat the count above it.
			hint := "    … ctrl+o for the full output"
			if b.preview != "" {
				hint = fmt.Sprintf("    … %d more lines · ctrl+o", b.more)
			}
			out = append(out, line{{text: clip(hint, width), style: styleCallHint}})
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
		out = append(out, wrapStyled(text, width)...)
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

// splitPreview returns the preview's rows. The empty preview has none, so a
// block that shows no output is one row shorter than one that shows a blank
// row.
func splitPreview(preview string) []string {
	if preview == "" {
		return nil
	}

	return strings.Split(preview, "\n")
}

// clip cuts a row to width cells so a result line can never wrap, ending a cut
// row with an ellipsis.
func clip(s string, width int) string {
	if width < 1 || ansi.StringWidth(s) <= width {
		return s
	}
	if width == 1 {
		return "…"
	}

	return ansi.Truncate(s, width, "…")
}

// drawableText makes raw text fit to be measured. A tab has no cell width but
// the terminal expands it to the next stop, and a carriage return or an escape
// sequence moves the cursor, so a row built from the raw text is drawn at a
// different width than ansi reports. The row then either overflows the terminal
// or, worse, the padding that follows a carriage return lands on the start of
// the row and erases it from the left, which reads as the view having scrolled
// sideways.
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

// wrapStyled wraps one styled line to width, and cuts what the wrap could not
// fit. A word wrap does not always land inside the limit: a break flushes a
// pending space past it, if the word before it ended exactly on the limit, and
// a run of hyphens has nowhere to break. One cell of overflow is enough for the
// viewport to offer horizontal scrolling, so nothing wider than the width
// leaves this function.
func wrapStyled(text string, width int) []string {
	out := strings.Split(ansi.Wrap(text, width, ""), "\n")
	for i, line := range out {
		if ansi.StringWidth(line) > width {
			out[i] = ansi.Truncate(line, width, "")
		}
	}

	return out
}
