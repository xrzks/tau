package tui

import (
	"math"
	"strings"
	"sync"

	"charm.land/glamour/v2"
	md "charm.land/glamour/v2/ansi"
	"github.com/charmbracelet/x/ansi"
	"github.com/xrzks/tau/internal/text"
)

// mdRuleMark stands in for a horizontal rule until the width is known: the
// rule is drawn to the full transcript width, which a glamour format string
// cannot express.
const mdRuleMark = "\x00"

// quoteBar marks each row of a block quote.
const quoteBar = ":"

// mdRenderers reuses one renderer per width.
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

// printable drops the control characters from text the model, a file or a
// server wrote, before it is styled: an escape sequence in it would drive the
// terminal. Only the input is cleaned, so the styling added afterwards stands.
var printable = text.Printable

func renderMarkdown(text string, width int) []string {
	width = max(1, width)
	// The rule marker is a control character too, so one in the text cannot
	// pass for a rule.
	text = printable(text)
	// The math marker is a private-use character, so one the model wrote is
	// dropped before it could stand for a formula.
	text = strings.ReplaceAll(text, string(mathMark), "")
	text, formulas := extractMath(text)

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
			lines[i] = mdRule(width)
		default:
			// Glamour pads rows to the full width with styled spaces.
			lines[i] = trimStyledRight(line, ansi.StringWidth(strings.TrimRight(plain, " ")))
		}
	}

	lines = placeMath(lines, formulas)

	// Glamour wraps to the width it is given, but not every block respects it: a
	// list's level indent and a block quote's indent token are written after the
	// wrap, and a code block is indented without being wrapped at all.
	return wrapLines(lines, width)
}

// trimStyledRight drops glamour's trailing padding, including the escape sequences
// that style it.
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

// markdownStyles is glamour's Rose Pine Moon theme.
func markdownStyles() md.StyleConfig {
	return md.StyleConfig{
		Document: md.StyleBlock{
			StylePrimitive: md.StylePrimitive{
				BlockPrefix: "\n",
				BlockSuffix: "\n",
				Color:       mdPtr(hexText),
			},
		},
		BlockQuote: md.StyleBlock{
			StylePrimitive: md.StylePrimitive{Color: mdPtr(hexSubtle)},
			Indent:         mdPtr[uint](1),
			IndentToken:    mdPtr(quoteBar + " "),
		},
		List: md.StyleList{LevelIndent: 2},
		Heading: md.StyleBlock{
			StylePrimitive: md.StylePrimitive{BlockSuffix: "\n"},
		},
		// A heading's level is its density: the top one the densest mark
		// short of @, which mentions a file.
		H1: md.StyleBlock{StylePrimitive: md.StylePrimitive{Prefix: "% ", Color: mdPtr(hexText), Bold: mdPtr(true), Underline: mdPtr(true)}},
		H2: md.StyleBlock{StylePrimitive: md.StylePrimitive{Prefix: "# ", Color: mdPtr(hexText), Bold: mdPtr(true)}},
		H3: md.StyleBlock{StylePrimitive: md.StylePrimitive{Prefix: "* ", Color: mdPtr(hexText), Bold: mdPtr(true)}},
		H4: md.StyleBlock{StylePrimitive: md.StylePrimitive{Prefix: "= ", Color: mdPtr(hexSubtle), Bold: mdPtr(true)}},
		H5: md.StyleBlock{StylePrimitive: md.StylePrimitive{Prefix: "- ", Color: mdPtr(hexSubtle), Bold: mdPtr(true)}},
		H6: md.StyleBlock{StylePrimitive: md.StylePrimitive{Prefix: ": ", Color: mdPtr(hexSubtle), Bold: mdPtr(true)}},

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
		Item:        md.StylePrimitive{Prefix: "+ ", Color: mdPtr(hexMuted)},
		Enumeration: md.StylePrimitive{Prefix: ". ", Color: mdPtr(hexMuted)},
		Task:        md.StyleTask{Ticked: "[#] ", Unticked: "[.] "},

		Link:     md.StylePrimitive{Color: mdPtr(hexMuted), Prefix: "<", Suffix: ">"},
		LinkText: md.StylePrimitive{Color: mdPtr(hexText), Underline: mdPtr(true)},
		Image:    md.StylePrimitive{Color: mdPtr(hexMuted), Prefix: "(", Suffix: ")"},
		ImageText: md.StylePrimitive{
			Color:  mdPtr(hexMuted),
			Format: "Image: {{.text}}",
		},

		Code: md.StyleBlock{
			StylePrimitive: md.StylePrimitive{
				Color:           mdPtr(hexText),
				BackgroundColor: mdPtr(hexOverlay),
			},
		},
		CodeBlock: md.StyleCodeBlock{
			StyleBlock: md.StyleBlock{
				StylePrimitive: md.StylePrimitive{Color: mdPtr(hexSubtle)},
				Indent:         mdPtr[uint](2),
				IndentToken:    mdPtr(": "),
			},
		},

		Table: md.StyleTable{
			CenterSeparator: mdPtr("+"),
			ColumnSeparator: mdPtr("|"),
			RowSeparator:    mdPtr("-"),
		},

		HTMLBlock: md.StyleBlock{StylePrimitive: md.StylePrimitive{Color: mdPtr(hexSubtle)}},
		HTMLSpan:  md.StyleBlock{StylePrimitive: md.StylePrimitive{Color: mdPtr(hexSubtle)}},
	}
}

func mdPtr[T any](v T) *T {
	return &v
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

// mdRule is a Markdown rule: thin at the ends and denser towards the middle.
func mdRule(width int) string {
	vs := make([]float64, max(1, width))
	for i := range vs {
		d := math.Abs(2*(float64(i)+0.5)/float64(len(vs)) - 1)
		vs[i] = 0.45 * (1 - d*d)
	}

	return shade(vs)
}
