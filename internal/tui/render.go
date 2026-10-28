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
	// Assistant replies are Markdown. Their renderer measures and wraps the
	// styled spans itself, so they skip the plain-text wrap below.
	if b.kind == blockAssistantText {
		return renderMarkdown(b.text, width)
	}

	wrap := width
	if b.kind == blockUserText {
		wrap -= 2 * userPadX
	}

	lines := styleLines(b.kind, b.name, b.failed, wrapLines(b.rawLines(), wrap))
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

func (b block) rawLines() []string {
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
		out := make([]string, 0, len(lines))
		for _, line := range lines {
			if strings.TrimSpace(line) == "" {
				out = append(out, "")
				continue
			}
			out = append(out, "> "+line)
		}
		return out
	case blockAssistantText:
		return strings.Split(b.text, "\n")
	case blockToolCall:
		lines := strings.Split(b.text, "\n")
		out := []string{"· " + b.name + " " + lines[0]}
		// A failed call carries its output under the call line, so the
		// continuation lines sit tight and take the muted call-arg style.
		for _, line := range lines[1:] {
			out = append(out, "  "+line)
		}
		return out
	case blockNotice:
		return []string{"! " + b.text}
	default:
		return nil
	}
}

// styleLines applies the palette to already-wrapped lines. Wrapping happens
// before this so a style can never influence how a line is measured.
func styleLines(kind blockKind, name string, failed bool, lines []string) []string {
	out := make([]string, len(lines))

	for i, line := range lines {
		switch kind {
		case blockUserText:
			out[i] = markedLine(line, "> ", styleUserMark, styleUserText)
		case blockToolCall:
			out[i] = styledCall(line, name, failed)
		case blockNotice:
			out[i] = markedLine(line, "! ", styleNoticeMark, styleNoticeText)
		default:
			out[i] = styleBody.Render(line)
		}
	}

	return out
}

// markedLine colours a line's marker (when it has one) separately from its
// body. Wrapped continuation lines carry no marker and take the body style.
func markedLine(line, mark string, markStyle, bodyStyle lipgloss.Style) string {
	if !strings.HasPrefix(line, mark) {
		return bodyStyle.Render(line)
	}

	return markStyle.Render(mark) + bodyStyle.Render(line[len(mark):])
}

// callMark is the glyph that opens a call line. A failed call swaps it for
// failedMark, which reads even without colour; both are one cell wide, so the
// swap cannot change how the line is measured.
const (
	callMark   = "· "
	failedMark = "✗ "
)

func styledCall(line, name string, failed bool) string {
	mark, glyph := styleCallMark, callMark
	if failed {
		// The failure is carried by the marker alone. The output stays plain
		// instead of ending in an exit-code line of its own.
		mark, glyph = styleCallFailMark, failedMark
	}

	prefix := callMark + name
	if name == "" || !strings.HasPrefix(line, prefix) {
		if strings.HasPrefix(line, callMark) {
			return mark.Render(glyph) + styleCallArgs.Render(line[len(callMark):])
		}
		return styleCallArgs.Render(line)
	}

	return mark.Render(glyph) + styleCallName.Render(name) + styleCallArgs.Render(line[len(prefix):])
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
		out = append(out, strings.Split(ansi.Wrap(line, width, ""), "\n")...)
	}

	return out
}
