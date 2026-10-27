package tui

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Assistant text is rendered as Markdown. The renderer is deliberately small:
// it understands the block constructs a model actually emits (headings, lists,
// quotes, fenced code, rules, tables) and the inline constructs
// that carry meaning in a terminal (emphasis, code, links). Everything else is
// passed through as text.
//
// Parsing produces styled spans, and wrapping happens on those spans, so a
// style can never change how a line is measured. Each visual row carries its
// own complete styling, which keeps the viewport's padding from inheriting a
// color that was meant for the text before it.

// mdSpan is a run of text that shares one style.
type mdSpan struct {
	text  string
	style lipgloss.Style
}

// mdLine is one logical line of a Markdown document. first and cont are the
// marker and the indentation for wrapped rows; they always have the same
// display width, so every row of the line has the same usable width.
type mdLine struct {
	first []mdSpan
	cont  []mdSpan
	body  []mdSpan
	// hard lines are code: leading whitespace is content, not layout.
	hard  bool
	rule  bool
	table *mdTable
}

func renderMarkdown(text string, width int) []string {
	width = max(1, width)

	lines := parseMarkdown(text)
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, line.render(width)...)
	}

	return out
}

func (l mdLine) render(width int) []string {
	switch {
	case l.rule:
		return []string{styleMdRule.Render(strings.Repeat("─", width))}
	case l.table != nil:
		return l.table.render(width)
	}

	if len(l.first) == 0 && len(l.cont) == 0 && len(l.body) == 0 {
		return []string{""}
	}

	prefixW := max(spanWidth(l.first), spanWidth(l.cont))
	rows := wrapSpans(l.body, max(1, width-prefixW), l.hard)
	if len(rows) == 0 {
		rows = [][]mdSpan{nil}
	}

	out := make([]string, 0, len(rows))
	for i, row := range rows {
		prefix := l.first
		if i > 0 {
			prefix = l.cont
		}
		spans := make([]mdSpan, 0, len(prefix)+len(row))
		spans = append(spans, prefix...)
		spans = append(spans, row...)
		out = append(out, renderSpans(spans))
	}

	return out
}

func spanWidth(spans []mdSpan) int {
	width := 0
	for _, s := range spans {
		width += ansi.StringWidth(s.text)
	}

	return width
}

func renderSpans(spans []mdSpan) string {
	var b strings.Builder
	for _, s := range spans {
		if s.text != "" {
			b.WriteString(s.style.Render(s.text))
		}
	}

	return b.String()
}

// mdToken is a whitespace run or a word. Wrapping only breaks between tokens,
// and a word that does not fit is split by grapheme.
type mdToken struct {
	spans []mdSpan
	space bool
	width int
}

func mdTokens(spans []mdSpan) []mdToken {
	var toks []mdToken

	for _, s := range spans {
		text := s.text
		for text != "" {
			n, space := mdRun(text)
			part := text[:n]
			w := ansi.StringWidth(part)

			if i := len(toks) - 1; i >= 0 && toks[i].space == space {
				toks[i].spans = append(toks[i].spans, mdSpan{text: part, style: s.style})
				toks[i].width += w
			} else {
				toks = append(toks, mdToken{
					spans: []mdSpan{{text: part, style: s.style}},
					space: space,
					width: w,
				})
			}

			text = text[n:]
		}
	}

	return toks
}

// mdRun returns the length of the leading whitespace or non-whitespace run.
func mdRun(s string) (int, bool) {
	space := false
	n := 0
	for n < len(s) {
		r, size := utf8.DecodeRuneInString(s[n:])
		isSpace := unicode.IsSpace(r)
		if n == 0 {
			space = isSpace
		} else if isSpace != space {
			break
		}
		n += size
	}

	return n, space
}

// wrapSpans breaks spans into rows of at most limit cells. Text wraps between
// words and drops the spaces it breaks at; code keeps every cell and breaks by
// grapheme.
func wrapSpans(spans []mdSpan, limit int, hard bool) [][]mdSpan {
	if limit < 1 {
		limit = 1
	}
	if hard {
		return chunkSpans(spans, limit)
	}

	var (
		out   [][]mdSpan
		line  []mdSpan
		lineW int
	)
	flush := func() {
		if row := trimRightSpace(line); len(row) > 0 {
			out = append(out, row)
		}
		line, lineW = nil, 0
	}

	for _, tok := range mdTokens(spans) {
		if !tok.space && len(line) > 0 && lineW+tok.width > limit {
			flush()
		}

		// A word wider than the row is split; a wide run of spaces is left to
		// be trimmed when the row breaks.
		if !tok.space && tok.width > limit {
			rows := chunkSpans(tok.spans, limit)
			out = append(out, rows[:len(rows)-1]...)
			line = rows[len(rows)-1]
			lineW = spanWidth(line)
			continue
		}

		line = append(line, tok.spans...)
		lineW += tok.width
	}
	flush()

	return out
}

// chunkSpans cuts spans into rows of exactly at most limit cells, breaking at
// grapheme boundaries so wide characters are never split in half.
func chunkSpans(spans []mdSpan, limit int) [][]mdSpan {
	var (
		rows [][]mdSpan
		row  []mdSpan
		rowW int
	)
	for _, s := range spans {
		for _, g := range graphemes(s.text) {
			w := ansi.StringWidth(g)
			if rowW+w > limit && rowW > 0 {
				rows = append(rows, row)
				row, rowW = nil, 0
			}
			row = append(row, mdSpan{text: g, style: s.style})
			rowW += w
		}
	}
	if len(row) > 0 || len(rows) == 0 {
		rows = append(rows, row)
	}

	return rows
}

func graphemes(s string) []string {
	var out []string
	for s != "" {
		g, _ := ansi.FirstGraphemeCluster(s, ansi.GraphemeWidth)
		if g == "" {
			break
		}
		out = append(out, g)
		s = s[len(g):]
	}

	return out
}

func trimRightSpace(spans []mdSpan) []mdSpan {
	for len(spans) > 0 {
		last := spans[len(spans)-1]
		text := strings.TrimRightFunc(last.text, unicode.IsSpace)
		if text == "" {
			spans = spans[:len(spans)-1]
			continue
		}
		if text != last.text {
			spans = append(spans[:len(spans)-1], mdSpan{text: text, style: last.style})
		}
		break
	}

	return spans
}

// mdPrefixed builds a line whose marker repeats on every row.
func mdPrefixed(mark string, style lipgloss.Style, body []mdSpan) mdLine {
	prefix := []mdSpan{{text: mark, style: style}}

	return mdLine{first: prefix, cont: prefix, body: body}
}

func mdCodeLine(text string) mdLine {
	l := mdPrefixed("│ ", styleMdCodeGutter, []mdSpan{{text: text, style: styleMdCodeBlock}})
	l.hard = true

	return l
}

var (
	mdFenceRe         = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})(.*)$")
	mdClosingHashesRe = regexp.MustCompile(`(?:^|\s+)#+\s*$`)
)

type mdFence struct {
	mark byte
	n    int
}

func mdFenceOpen(line string) (mdFence, bool) {
	m := mdFenceRe.FindStringSubmatch(line)
	if m == nil {
		return mdFence{}, false
	}
	if m[1][0] == '`' && strings.Contains(m[2], "`") {
		return mdFence{}, false
	}

	return mdFence{mark: m[1][0], n: len(m[1])}, true
}

func mdFenceCloses(line string, f mdFence) bool {
	s := strings.TrimLeft(line, " ")
	if len(line)-len(s) > 3 {
		return false
	}

	n := 0
	for n < len(s) && s[n] == f.mark {
		n++
	}

	return n >= f.n && strings.TrimSpace(s[n:]) == ""
}

func mdHeading(line string) (int, string, bool) {
	s := strings.TrimLeft(line, " ")
	if len(line)-len(s) > 3 {
		return 0, "", false
	}

	n := 0
	for n < len(s) && s[n] == '#' {
		n++
	}
	if n == 0 || n > 6 || (n < len(s) && s[n] != ' ') {
		return 0, "", false
	}

	content := strings.TrimSpace(s[n:])
	content = mdClosingHashesRe.ReplaceAllString(content, "")

	return n, content, true
}

func mdThematicBreak(line string) bool {
	s := strings.TrimSpace(line)
	if len(s) < 3 {
		return false
	}

	mark := s[0]
	if mark != '*' && mark != '-' && mark != '_' {
		return false
	}

	n := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case mark:
			n++
		case ' ', '\t':
		default:
			return false
		}
	}

	return n >= 3
}

func mdQuote(line string) (string, int, bool) {
	s := line
	depth := 0
	for {
		t := strings.TrimLeft(s, " ")
		if len(s)-len(t) > 3 || t == "" || t[0] != '>' {
			break
		}
		depth++
		s = strings.TrimPrefix(t[1:], " ")
	}

	return s, depth, depth > 0
}

func mdList(line string) (indent, marker, content string, ok bool) {
	indent, rest := mdIndent(line)

	if len(rest) >= 2 && (rest[0] == '-' || rest[0] == '*' || rest[0] == '+') && rest[1] == ' ' {
		content = strings.TrimLeft(rest[2:], " ")
		marker = "• "
		if m, ok := mdTask(content); ok {
			marker = m
			content = strings.TrimLeft(content[3:], " ")
		}
		return indent, marker, content, true
	}

	j := 0
	for j < len(rest) && j < 9 && rest[j] >= '0' && rest[j] <= '9' {
		j++
	}
	if j > 0 && j+1 < len(rest) && (rest[j] == '.' || rest[j] == ')') && rest[j+1] == ' ' {
		content = strings.TrimLeft(rest[j+2:], " ")
		return indent, rest[:j] + ". ", content, true
	}

	return "", "", "", false
}

func mdTask(content string) (string, bool) {
	if len(content) < 3 || content[0] != '[' || content[2] != ']' {
		return "", false
	}
	if len(content) > 3 && content[3] != ' ' {
		return "", false
	}

	switch content[1] {
	case ' ':
		return "☐ ", true
	case 'x', 'X':
		return "☑ ", true
	}

	return "", false
}

// mdIndent splits a line into its leading spaces and the rest.
func mdIndent(line string) (indent, rest string) {
	n := 0
	for n < len(line) && line[n] == ' ' {
		n++
	}

	return line[:n], line[n:]
}

func parseMarkdown(text string) []mdLine {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.ReplaceAll(text, "\t", "    ")
	src := strings.Split(text, "\n")

	out := make([]mdLine, 0, len(src))
	for i := 0; i < len(src); i++ {
		line := src[i]

		if f, ok := mdFenceOpen(line); ok {
			for i++; i < len(src) && !mdFenceCloses(src[i], f); i++ {
				out = append(out, mdCodeLine(src[i]))
			}
			continue
		}

		if strings.TrimSpace(line) == "" {
			out = append(out, mdLine{})
			continue
		}

		if level, content, ok := mdHeading(line); ok {
			out = append(out, mdLine{body: inline(content, mdHeadingStyle(level))})
			continue
		}

		if mdThematicBreak(line) {
			out = append(out, mdLine{rule: true})
			continue
		}

		if table, n, ok := mdParseTable(src[i:]); ok {
			out = append(out, mdLine{table: table})
			i += n - 1
			continue
		}

		if content, depth, ok := mdQuote(line); ok {
			out = append(out, mdPrefixed(strings.Repeat("│ ", depth), styleMdQuoteGutter, inline(content, styleMdQuoteText)))
			continue
		}

		if indent, marker, content, ok := mdList(line); ok {
			// The marker holds the first row's place; wrapped rows indent past it.
			mark := indent + marker
			out = append(out, mdLine{
				first: []mdSpan{{text: mark, style: styleMdListMark}},
				cont:  []mdSpan{{text: strings.Repeat(" ", ansi.StringWidth(mark)), style: styleBase}},
				body:  inline(content, styleBody),
			})
			continue
		}

		indent, content := mdIndent(line)
		out = append(out, mdPrefixed(indent, styleBase, inline(strings.TrimRight(content, " "), styleBody)))
	}

	return out
}

func mdHeadingStyle(level int) lipgloss.Style {
	switch level {
	case 1:
		return styleMdH1
	case 2:
		return styleMdH2
	case 3:
		return styleMdH3
	default:
		return styleMdH4
	}
}

// inline renders one line of inline Markdown. Delimiters that do not close are
// left as literal text, which is what an in-progress stream needs.
func inline(text string, base lipgloss.Style) []mdSpan {
	var out []mdSpan

	add := func(s string, style lipgloss.Style) {
		if s != "" {
			out = append(out, mdSpan{text: s, style: style})
		}
	}

	for i := 0; i < len(text); {
		switch c := text[i]; {
		case c == '\\' && i+1 < len(text) && isASCIIPunct(text[i+1]):
			add(text[i+1:i+2], base)
			i += 2

		case c == '`':
			n := runLength(text[i:], '`')
			if end := findCodeSpanEnd(text, i+n, n); end >= 0 {
				code := text[i+n : end]
				if len(code) >= 2 && code[0] == ' ' && code[len(code)-1] == ' ' && strings.TrimSpace(code) != "" {
					code = code[1 : len(code)-1]
				}
				add(code, styleMdCode)
				i = end + n
			} else {
				add(text[i:i+n], base)
				i += n
			}

		case c == '[':
			if label, url, end, ok := mdLinkAt(text, i); ok {
				addLink(&out, label, url, base)
				i = end
			} else {
				add("[", base)
				i++
			}

		case c == '~' && i+1 < len(text) && text[i+1] == '~':
			if end := findEmphasisClose(text, i+2, '~', 2); end >= 0 && strings.TrimSpace(text[i+2:end]) != "" {
				out = append(out, inline(text[i+2:end], base.Strikethrough(true))...)
				i = end + 2
			} else {
				add("~~", base)
				i += 2
			}

		case c == '*' || c == '_':
			if end, width, ok := mdEmphasis(text, i, c); ok {
				style := base
				switch width {
				case 1:
					style = base.Italic(true)
				case 2:
					style = base.Bold(true)
				}
				out = append(out, inline(text[i+width:end], style)...)
				i = end + width
			} else {
				add(string(c), base)
				i++
			}

		default:
			j := i + 1
			for j < len(text) && !isInlineSpecial(text[j]) {
				j++
			}
			add(text[i:j], base)
			i = j
		}
	}

	return out
}

func addLink(out *[]mdSpan, label, url string, base lipgloss.Style) {
	linkStyle := base.Foreground(colFoam).Underline(true)
	if label == "" {
		label = url
	}
	*out = append(*out, inline(label, linkStyle)...)

	if url != "" && url != label {
		*out = append(*out, mdSpan{text: " (" + url + ")", style: styleMdLinkURL})
	}
}

func mdLinkAt(text string, i int) (label, url string, end int, ok bool) {
	if i >= len(text) || text[i] != '[' {
		return "", "", 0, false
	}

	depth := 0
	j := i
	for ; j < len(text); j++ {
		if text[j] == '\\' {
			j++
			continue
		}
		switch text[j] {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				goto labelDone
			}
		}
	}
	return "", "", 0, false

labelDone:
	if j+1 >= len(text) || text[j+1] != '(' {
		return "", "", 0, false
	}

	depth = 1
	k := j + 2
	for ; k < len(text); k++ {
		if text[k] == '\\' {
			k++
			continue
		}
		switch text[k] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				goto destDone
			}
		}
	}
	return "", "", 0, false

destDone:
	dest := strings.TrimSpace(text[j+2 : k])
	switch {
	case dest == "":
	case dest[0] == '<':
		if close := strings.IndexByte(dest, '>'); close > 0 {
			dest = dest[1:close]
		}
	default:
		if cut := strings.IndexAny(dest, " \t"); cut >= 0 {
			dest = dest[:cut]
		}
	}

	return text[i+1 : j], dest, k + 1, true
}

func findCodeSpanEnd(text string, from, n int) int {
	for i := from; i < len(text); {
		if text[i] != '`' {
			i++
			continue
		}
		run := runLength(text[i:], '`')
		if run == n {
			return i
		}
		i += run
	}

	return -1
}

func mdEmphasis(text string, i int, mark byte) (end, width int, ok bool) {
	width = runLength(text[i:], mark)
	if width == 0 {
		return 0, 0, false
	}
	if width > 2 {
		width = 2
	}
	if mark == '_' && i > 0 && prevIsWord(text, i) {
		return 0, 0, false
	}
	if i+width >= len(text) || unicode.IsSpace(rune(text[i+width])) {
		return 0, 0, false
	}

	end = findEmphasisClose(text, i+width, mark, width)
	if end < 0 || strings.TrimSpace(text[i+width:end]) == "" {
		return 0, 0, false
	}

	return end, width, true
}

func findEmphasisClose(text string, from int, mark byte, width int) int {
	for i := from; i < len(text); {
		if text[i] == '\\' {
			i += 2
			continue
		}
		if text[i] != mark {
			i++
			continue
		}

		run := runLength(text[i:], mark)
		if closeRunMatches(run, width) && i > 0 && !unicode.IsSpace(rune(text[i-1])) {
			// An underscore closes emphasis only if it ends a word, so
			// snake_case stays intact.
			if mark != '_' || i+width >= len(text) || !isWordRune(rune(text[i+width])) {
				return i
			}
		}
		i += run
	}

	return -1
}

func closeRunMatches(run, width int) bool {
	if width == 1 {
		return run == 1
	}

	return run >= width
}

func prevIsWord(text string, i int) bool {
	r, _ := utf8.DecodeLastRuneInString(text[:i])

	return isWordRune(r)
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func runLength(s string, mark byte) int {
	n := 0
	for n < len(s) && s[n] == mark {
		n++
	}

	return n
}

func isInlineSpecial(c byte) bool {
	switch c {
	case '\\', '`', '[', '~', '*', '_':
		return true
	}

	return false
}

func isASCIIPunct(c byte) bool {
	if c >= '!' && c <= '/' || c >= ':' && c <= '@' || c >= '[' && c <= '`' || c >= '{' && c <= '~' {
		return true
	}

	return false
}

// mdTable is a parsed GFM table. Negative alignment is left, zero is centre
// and positive is right.
type mdTable struct {
	header []mdCell
	rows   [][]mdCell
	aligns []int
}

type mdCell struct {
	spans []mdSpan
	width int
}

func mdParseTable(src []string) (*mdTable, int, bool) {
	if len(src) < 2 || !strings.Contains(src[0], "|") {
		return nil, 0, false
	}

	aligns, ok := mdTableAligns(src[1])
	if !ok {
		return nil, 0, false
	}

	t := &mdTable{
		header: mdTableCells(src[0], len(aligns), styleMdTableHead),
		aligns: aligns,
	}
	n := 2
	for n < len(src) {
		if strings.TrimSpace(src[n]) == "" || !strings.Contains(src[n], "|") {
			break
		}
		t.rows = append(t.rows, mdTableCells(src[n], len(aligns), styleBody))
		n++
	}

	return t, n, true
}

func mdTableAligns(line string) ([]int, bool) {
	s := strings.TrimSpace(line)
	if !strings.Contains(s, "|") {
		return nil, false
	}

	s = strings.TrimPrefix(s, "|")
	s = strings.TrimSuffix(s, "|")
	parts := strings.Split(s, "|")
	aligns := make([]int, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		left := strings.HasPrefix(part, ":")
		right := strings.HasSuffix(part, ":")
		core := strings.TrimSpace(strings.Trim(part, ":"))
		if core == "" || strings.Trim(core, "-") != "" {
			return nil, false
		}

		switch {
		case left && right:
			aligns = append(aligns, 0)
		case right:
			aligns = append(aligns, 1)
		default:
			aligns = append(aligns, -1)
		}
	}

	return aligns, len(aligns) > 0
}

func mdTableCells(line string, cols int, base lipgloss.Style) []mdCell {
	parts := mdSplitRow(line)
	cells := make([]mdCell, cols)
	for i := range cells {
		text := ""
		if i < len(parts) {
			text = parts[i]
		}
		spans := inline(text, base)
		cells[i] = mdCell{spans: spans, width: spanWidth(spans)}
	}

	return cells
}

func mdSplitRow(line string) []string {
	s := strings.TrimSpace(line)
	s = strings.TrimPrefix(s, "|")
	if strings.HasSuffix(s, "|") && !strings.HasSuffix(s, `\|`) {
		s = s[:len(s)-1]
	}

	var (
		cells []string
		cell  strings.Builder
	)
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && s[i+1] == '|' {
			cell.WriteString(`\|`)
			i++
			continue
		}
		if s[i] == '|' {
			cells = append(cells, strings.TrimSpace(cell.String()))
			cell.Reset()
			continue
		}
		cell.WriteByte(s[i])
	}
	cells = append(cells, strings.TrimSpace(cell.String()))

	return cells
}

func (t *mdTable) render(width int) []string {
	cols := len(t.aligns)
	if cols == 0 {
		return nil
	}

	widths := make([]int, cols)
	for _, cells := range append([][]mdCell{t.header}, t.rows...) {
		for i := 0; i < cols && i < len(cells); i++ {
			widths[i] = max(widths[i], cells[i].width)
		}
	}
	total := 0
	for i := range widths {
		widths[i] = max(3, widths[i])
		total += widths[i]
	}

	// Columns start at a comfortable minimum. On a terminal too narrow for
	// them, shrink every column proportionally rather than clipping one off
	// the row; the loop settles once each column is down to a single cell.
	avail := max(cols, width-3*(cols-1))
	for total > avail {
		next := 0
		for i, w := range widths {
			widths[i] = max(1, w*avail/total)
			next += widths[i]
		}
		total = next
	}

	out := mdTableRow(t.header, widths, t.aligns)
	out = append(out, mdTableSeparator(widths))
	for _, row := range t.rows {
		out = append(out, mdTableRow(row, widths, t.aligns)...)
	}

	return out
}

func mdTableRow(cells []mdCell, widths, aligns []int) []string {
	cols := len(widths)
	wrapped := make([][][]mdSpan, cols)
	height := 1
	for i := 0; i < cols; i++ {
		var spans []mdSpan
		if i < len(cells) {
			spans = cells[i].spans
		}
		rows := wrapSpans(spans, widths[i], false)
		if len(rows) == 0 {
			rows = [][]mdSpan{nil}
		}
		wrapped[i] = rows
		height = max(height, len(rows))
	}

	sep := styleMdTableBorder.Render(" │ ")
	out := make([]string, 0, height)
	for row := 0; row < height; row++ {
		parts := make([]string, cols)
		for i := 0; i < cols; i++ {
			var spans []mdSpan
			if row < len(wrapped[i]) {
				spans = wrapped[i][row]
			}
			parts[i] = mdAlignCell(renderSpans(spans), widths[i], aligns[i])
		}
		out = append(out, strings.Join(parts, sep))
	}

	return out
}

func mdAlignCell(content string, width, align int) string {
	pad := width - ansi.StringWidth(content)
	if pad <= 0 {
		return content
	}

	switch {
	case align > 0:
		return styleBase.Render(strings.Repeat(" ", pad)) + content
	case align < 0:
		return content + styleBase.Render(strings.Repeat(" ", pad))
	default:
		left := pad / 2
		return styleBase.Render(strings.Repeat(" ", left)) + content + styleBase.Render(strings.Repeat(" ", pad-left))
	}
}

func mdTableSeparator(widths []int) string {
	parts := make([]string, len(widths))
	for i, w := range widths {
		parts[i] = strings.Repeat("─", w)
	}

	return styleMdTableBorder.Render(strings.Join(parts, "─┼─"))
}
