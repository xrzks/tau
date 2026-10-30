package tui

import (
	"strings"
	"sync"

	"charm.land/glamour/v2"
	md "charm.land/glamour/v2/ansi"
	"github.com/charmbracelet/x/ansi"
)

// Assistant text is rendered by glamour, so the Markdown the model emits is
// understood the way a reader expects: tables, links, task lists, nested
// blocks and HTML that would otherwise leak into the transcript. The style
// below maps glamour's elements onto the Rose Pine palette and paints the base
// background behind every span, keeping rows continuous.
//
// Glamour wraps the text itself, at exactly the width it is given, so a style
// can never change how a line is measured.

// mdRuleMark stands in for a horizontal rule until the width is known: the
// rule is drawn to the full transcript width, which a glamour format string
// cannot express.
const mdRuleMark = "\x00"

// mdRenderers reuses one renderer per width. A renderer is cheap to reuse and
// creation dominates rendering for short replies; the transcript only ever
// renders at its current width, so caching the last one is enough.
var mdRenderers struct {
	sync.Mutex
	width int
	r     *glamour.TermRenderer
}

func markdownRenderer(width int) (*glamour.TermRenderer, error) {
	mdRenderers.Lock()
	defer mdRenderers.Unlock()

	if mdRenderers.r != nil && mdRenderers.width == width {
		return mdRenderers.r, nil
	}

	r, err := glamour.NewTermRenderer(
		glamour.WithStyles(markdownStyles()),
		glamour.WithWordWrap(width),
		glamour.WithPreservedNewLines(),
		glamour.WithInlineTableLinks(true),
	)
	if err != nil {
		return nil, err
	}

	mdRenderers.width, mdRenderers.r = width, r

	return r, nil
}

func renderMarkdown(text string, width int) []string {
	width = max(1, width)

	r, err := markdownRenderer(width)
	if err != nil {
		return wrapLines(strings.Split(text, "\n"), width)
	}

	// A literal tab would reach the viewport with no cell width, so expand it
	// the way the old renderer did.
	rendered, err := r.Render(strings.ReplaceAll(text, "\t", "    "))
	if err != nil {
		return wrapLines(strings.Split(text, "\n"), width)
	}

	rendered = strings.ReplaceAll(rendered, "\r\n", "\n")
	lines := strings.Split(rendered, "\n")

	// Glamour pads the document with blank rows at both ends.
	for len(lines) > 0 && strings.TrimSpace(ansi.Strip(lines[0])) == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && strings.TrimSpace(ansi.Strip(lines[len(lines)-1])) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return []string{""}
	}

	for i, line := range lines {
		plain := ansi.Strip(line)
		switch trimmed := strings.TrimSpace(plain); trimmed {
		case "":
			lines[i] = ""
		case mdRuleMark:
			lines[i] = styleMdRule.Render(strings.Repeat("─", width))
		default:
			// Glamour pads rows to the full width with styled spaces. Layout
			// pads the row itself, so drop them and keep the content short.
			lines[i] = trimStyledRight(line, ansi.StringWidth(strings.TrimRight(plain, " ")))
		}
	}

	// Glamour wraps to the width it is given, but not every block respects it:
	// a list's level indent and a block quote's indent token are written after
	// the wrap, and a code block is indented without being wrapped at all. A
	// row wider than the width gives the viewport something to scroll to
	// horizontally, so the overflow is wrapped here.
	return wrapLines(lines, width)
}

// trimStyledRight drops glamour's trailing padding, including the escape
// sequences that style it. ansi.Truncate cannot be used here: it keeps
// collecting escapes after the cut, which leaves every row carrying kilobytes
// of invisible sequences that the viewport would then measure.
func trimStyledRight(line string, width int) string {
	var (
		rest  = line
		b     strings.Builder
		state byte
		cells int
	)
	for len(rest) > 0 {
		seq, w, n, next := ansi.DecodeSequence(rest, state, nil)
		if n <= 0 || (w > 0 && cells+w > width) {
			break
		}
		b.WriteString(seq)
		cells += w
		state = next
		rest = rest[n:]
	}
	if len(rest) == 0 {
		return line
	}

	// The cut may have dropped a style or hyperlink reset, so close both.
	b.WriteString(ansi.ResetStyle)
	b.WriteString(ansi.ResetHyperlink())

	return b.String()
}

// markdownStyles is glamour's Rose Pine Moon theme. Every colour comes from the
// palette; the background is inherited from the document, so spans inside
// headings, quotes, lists and code paint the same surface as the rest of the
// row.
func markdownStyles() md.StyleConfig {
	return md.StyleConfig{
		Document: md.StyleBlock{
			StylePrimitive: md.StylePrimitive{
				BlockPrefix:     "\n",
				BlockSuffix:     "\n",
				Color:           mdPtr(hexText),
				BackgroundColor: mdPtr(hexBase),
			},
		},
		BlockQuote: md.StyleBlock{
			StylePrimitive: md.StylePrimitive{Color: mdPtr(hexSubtle)},
			Indent:         mdPtr[uint](1),
			IndentToken:    mdPtr("│ "),
		},
		List: md.StyleList{LevelIndent: 2},
		Heading: md.StyleBlock{
			StylePrimitive: md.StylePrimitive{BlockSuffix: "\n"},
		},
		H1: md.StyleBlock{StylePrimitive: md.StylePrimitive{Color: mdPtr(hexIris), Bold: mdPtr(true)}},
		H2: md.StyleBlock{StylePrimitive: md.StylePrimitive{Color: mdPtr(hexPine), Bold: mdPtr(true)}},
		H3: md.StyleBlock{StylePrimitive: md.StylePrimitive{Color: mdPtr(hexFoam), Bold: mdPtr(true)}},
		H4: md.StyleBlock{StylePrimitive: md.StylePrimitive{Color: mdPtr(hexText), Bold: mdPtr(true)}},
		H5: md.StyleBlock{StylePrimitive: md.StylePrimitive{Color: mdPtr(hexText), Bold: mdPtr(true)}},
		H6: md.StyleBlock{StylePrimitive: md.StylePrimitive{Color: mdPtr(hexText), Bold: mdPtr(true)}},

		Emph:          md.StylePrimitive{Italic: mdPtr(true)},
		Strong:        md.StylePrimitive{Bold: mdPtr(true)},
		Strikethrough: md.StylePrimitive{CrossedOut: mdPtr(true)},
		HorizontalRule: md.StylePrimitive{
			Color:  mdPtr(hexOverlay),
			Format: "\n" + mdRuleMark + "\n",
		},

		// The marker is a Prefix rather than a BlockPrefix: glamour paints
		// block prefixes with the document style, and the marker should carry
		// the list colour.
		Item:        md.StylePrimitive{Prefix: "• ", Color: mdPtr(hexPine)},
		Enumeration: md.StylePrimitive{Prefix: ". ", Color: mdPtr(hexPine)},
		Task:        md.StyleTask{Ticked: "☑ ", Unticked: "☐ "},

		Link:     md.StylePrimitive{Color: mdPtr(hexMuted), Prefix: "(", Suffix: ")"},
		LinkText: md.StylePrimitive{Color: mdPtr(hexFoam), Underline: mdPtr(true)},
		Image:    md.StylePrimitive{Color: mdPtr(hexMuted), Prefix: "(", Suffix: ")"},
		ImageText: md.StylePrimitive{
			Color:  mdPtr(hexMuted),
			Format: "Image: {{.text}}",
		},

		Code: md.StyleBlock{
			StylePrimitive: md.StylePrimitive{
				Color:           mdPtr(hexRose),
				BackgroundColor: mdPtr(hexOverlay),
			},
		},
		CodeBlock: md.StyleCodeBlock{
			StyleBlock: md.StyleBlock{
				StylePrimitive: md.StylePrimitive{Color: mdPtr(hexFoam)},
				Indent:         mdPtr[uint](2),
			},
		},

		Table: md.StyleTable{
			StyleBlock: md.StyleBlock{
				StylePrimitive: md.StylePrimitive{BackgroundColor: mdPtr(hexBase)},
			},
			CenterSeparator: mdPtr("┼"),
			ColumnSeparator: mdPtr("│"),
			RowSeparator:    mdPtr("─"),
		},

		HTMLBlock: md.StyleBlock{StylePrimitive: md.StylePrimitive{Color: mdPtr(hexSubtle)}},
		HTMLSpan:  md.StyleBlock{StylePrimitive: md.StylePrimitive{Color: mdPtr(hexSubtle)}},
	}
}

func mdPtr[T any](v T) *T {
	return &v
}
