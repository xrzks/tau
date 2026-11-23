package latex

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

type tokenKind uint8

const (
	tokChar tokenKind = iota
	tokCmd
	tokSpace
	tokOpen  // {
	tokClose // }
	tokSup
	tokSub
	tokAmp
)

type token struct {
	kind tokenKind
	// text is the character, or a command's name without its backslash.
	text string
	// pos and end are the token's byte offsets in the source.
	pos, end int
}

func tokenize(src string) []token {
	var toks []token
	for i := 0; i < len(src); {
		r, n := utf8.DecodeRuneInString(src[i:])
		start := i
		i += n

		kind := tokChar
		text := string(r)
		switch {
		case r == '\\':
			if i == len(src) {
				break
			}
			j := i
			for j < len(src) && isLetter(src[j]) {
				j++
			}
			if j == i {
				_, m := utf8.DecodeRuneInString(src[i:])
				j = i + m
			}
			kind, text, i = tokCmd, src[i:j], j
		case r == '~':
			kind, text = tokCmd, " "
		case unicode.IsSpace(r):
			for i < len(src) {
				r, m := utf8.DecodeRuneInString(src[i:])
				if !unicode.IsSpace(r) {
					break
				}
				i += m
			}
			kind = tokSpace
		case r == '{':
			kind = tokOpen
		case r == '}':
			kind = tokClose
		case r == '^':
			kind = tokSup
		case r == '_':
			kind = tokSub
		case r == '&':
			kind = tokAmp
		}
		toks = append(toks, token{kind: kind, text: text, pos: start, end: i})
	}

	return toks
}

func isLetter(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// Nodes of a parsed formula.
type (
	node any

	atomNode struct {
		text   string
		cls    class
		limits bool
		// body, when set, is rendered in place of text: an operator name or a
		// group given a class of its own.
		body node
	}

	// groupNode is a braced group, set as one ordinary atom.
	groupNode struct{ items []node }

	scriptNode struct{ base, sub, sup node }

	fracNode struct {
		num, den node
		style    byte // 'd' always stacked, 't' never, 0 stacked in a display
		binom    bool
	}

	sqrtNode struct{ index, body node }

	// delimNode is a pair of delimiters that grow with what they enclose.
	delimNode struct {
		left, right string
		body        []node
	}

	accentNode struct {
		mark rune
		each bool
		body node
	}

	fontNode struct {
		font string
		body node
	}

	textNode struct{ text, font string }

	// stackNode sets over and under above and below base; an arrow base is
	// drawn as long as the widest of them.
	stackNode struct {
		over, under, base node
		arrow             string
	}

	boxedNode   struct{ body node }
	phantomNode struct{ body node }

	gridNode struct {
		env    string
		aligns string
		rows   [][][]node
	}
)

// The tokens that end a list.
const (
	stopBrace = 1 << iota
	stopRow
	stopRight
	stopBracket
	stopEnd
)

type parser struct {
	src  string
	toks []token
	i    int
}

func parse(src string) node {
	p := &parser{src: src, toks: tokenize(src)}
	rows := p.rows(0)
	if len(rows) == 1 && len(rows[0]) == 1 {
		return &groupNode{items: rows[0][0]}
	}
	env := "gather"
	for _, row := range rows {
		if len(row) > 1 {
			env = "aligned"
		}
	}

	return &gridNode{env: env, rows: rows}
}

func (p *parser) peek() (token, bool) {
	if p.i >= len(p.toks) {
		return token{}, false
	}

	return p.toks[p.i], true
}

func (p *parser) skipSpace() {
	for p.i < len(p.toks) && p.toks[p.i].kind == tokSpace {
		p.i++
	}
}

func (p *parser) isCmd(name string) bool {
	t, ok := p.peek()

	return ok && t.kind == tokCmd && t.text == name
}

func isNewline(t token) bool {
	return t.kind == tokCmd && (t.text == "\\" || t.text == "cr" || t.text == "newline")
}

// list parses atoms until a token in stop, which it leaves unread. A token
// that cannot start an atom and does not stop the list is dropped.
func (p *parser) list(stop int) []node {
	var out []node
	for p.i < len(p.toks) {
		t := p.toks[p.i]
		switch {
		case t.kind == tokSpace:
			p.i++
		case t.kind == tokClose:
			if stop&stopBrace != 0 {
				return out
			}
			p.i++
		case t.kind == tokAmp || isNewline(t):
			if stop&stopRow != 0 {
				return out
			}
			p.i++
		case t.kind == tokCmd && t.text == "right":
			if stop&stopRight != 0 {
				return out
			}
			p.i++
			p.delim()
		case t.kind == tokCmd && t.text == "end":
			if stop&stopEnd != 0 {
				return out
			}
			p.i++
			p.braceText()
		case t.kind == tokChar && t.text == "]" && stop&stopBracket != 0:
			return out
		case t.kind == tokSup || t.kind == tokSub:
			p.i++
			out = attachScript(out, t.kind == tokSup, p.arg())
		case t.kind == tokCmd && (t.text == "limits" || t.text == "nolimits"):
			p.i++
			if len(out) > 0 {
				if a, ok := out[len(out)-1].(*atomNode); ok && a.cls == clsOp {
					a.limits = t.text == "limits"
				}
			}
		default:
			if n := p.atom(); n != nil {
				out = append(out, n)
			}
		}
	}

	return out
}

// attachScript sets arg as a superscript or subscript of the last node in out.
func attachScript(out []node, sup bool, arg node) []node {
	if len(out) > 0 {
		if s, ok := out[len(out)-1].(*scriptNode); ok && (sup && s.sup == nil || !sup && s.sub == nil) {
			if sup {
				s.sup = arg
			} else {
				s.sub = arg
			}

			return out
		}
	}

	s := &scriptNode{}
	if len(out) > 0 {
		s.base = out[len(out)-1]
		out = out[:len(out)-1]
	}
	if sup {
		s.sup = arg
	} else {
		s.sub = arg
	}

	return append(out, s)
}

// rows parses the rows of an environment, each a list of cells.
func (p *parser) rows(stop int) [][][]node {
	var (
		rows [][][]node
		row  [][]node
	)
	for {
		row = append(row, p.list(stop|stopRow))
		t, ok := p.peek()
		if ok && t.kind == tokAmp {
			p.i++

			continue
		}
		if ok && isNewline(t) {
			p.i++
			// \\[2pt] sets the gap to the next row.
			if n, ok := p.peek(); ok && n.kind == tokChar && n.text == "[" {
				p.optional()
			}
			rows = append(rows, row)
			row = nil

			continue
		}

		break
	}
	rows = append(rows, row)

	// A row break at the end leaves an empty row behind.
	for len(rows) > 1 && emptyRow(rows[len(rows)-1]) {
		rows = rows[:len(rows)-1]
	}

	return rows
}

func emptyRow(row [][]node) bool {
	for _, cell := range row {
		if len(cell) > 0 {
			return false
		}
	}

	return true
}

// arg parses a command's argument: a braced group or a single atom.
func (p *parser) arg() node {
	p.skipSpace()
	t, ok := p.peek()
	if !ok {
		return nil
	}
	switch t.kind {
	case tokOpen, tokChar, tokCmd:
		if t.kind == tokCmd && (t.text == "right" || t.text == "end" || isNewline(t)) {
			return nil
		}

		return p.atom()
	}

	return nil
}

// optional parses a bracketed optional argument, if one follows.
func (p *parser) optional() node {
	save := p.i
	p.skipSpace()
	t, ok := p.peek()
	if !ok || t.kind != tokChar || t.text != "[" {
		p.i = save

		return nil
	}
	p.i++
	items := p.list(stopBracket | stopBrace)
	if t, ok := p.peek(); ok && t.kind == tokChar && t.text == "]" {
		p.i++
	}

	return &groupNode{items: items}
}

// star reports and consumes the star of a starred command.
func (p *parser) star() bool {
	if t, ok := p.peek(); ok && t.kind == tokChar && t.text == "*" {
		p.i++

		return true
	}

	return false
}

// braceText returns the source of a braced argument as written, or of the one
// token that stands in for it.
func (p *parser) braceText() string {
	p.skipSpace()
	t, ok := p.peek()
	if !ok {
		return ""
	}
	p.i++
	if t.kind != tokOpen {
		return p.src[t.pos:t.end]
	}

	depth := 1
	for ; p.i < len(p.toks); p.i++ {
		switch p.toks[p.i].kind {
		case tokOpen:
			depth++
		case tokClose:
			depth--
			if depth == 0 {
				end := p.toks[p.i].pos
				p.i++

				return p.src[t.end:end]
			}
		}
	}

	return p.src[t.end:]
}

// delim reads the delimiter after \left, \right or \big.
func (p *parser) delim() string {
	p.skipSpace()
	t, ok := p.peek()
	if !ok {
		return ""
	}

	var key string
	switch t.kind {
	case tokChar:
		key = t.text
	case tokCmd:
		key = "\\" + t.text
	case tokOpen, tokClose:
		return ""
	default:
		return ""
	}
	p.i++
	if d, ok := delimiters[key]; ok {
		return d
	}
	if t.kind == tokChar {
		return t.text
	}
	if s, ok := symbols[t.text]; ok {
		return s.text
	}

	return ""
}

func (p *parser) atom() node {
	t, ok := p.peek()
	if !ok {
		return nil
	}
	p.i++

	switch t.kind {
	case tokOpen:
		items := p.list(stopBrace)
		if t, ok := p.peek(); ok && t.kind == tokClose {
			p.i++
		}

		return &groupNode{items: items}
	case tokChar:
		return p.char(t)
	case tokCmd:
		return p.command(t.text)
	}

	return nil
}

func (p *parser) char(t token) node {
	r, _ := utf8.DecodeRuneInString(t.text)

	// := is one relation.
	if r == ':' {
		if n, ok := p.peek(); ok && n.kind == tokChar && n.text == "=" {
			p.i++

			return &atomNode{text: "≔", cls: clsRel}
		}
	}

	cls, ok := charClasses[r]
	if !ok {
		cls = clsOrd
	}
	// A comma between digits groups them: 1,000.
	if r == ',' && p.i >= 2 && p.i < len(p.toks) && isDigitToken(p.toks[p.i-2]) && isDigitToken(p.toks[p.i]) &&
		p.toks[p.i-2].end == t.pos && p.toks[p.i].pos == t.end {
		cls = clsOrd
	}
	text := t.text
	if s, ok := mathChars[r]; ok {
		text = s
	}

	return &atomNode{text: text, cls: cls}
}

func isDigitToken(t token) bool {
	return t.kind == tokChar && len(t.text) == 1 && t.text[0] >= '0' && t.text[0] <= '9'
}

// arrows maps an extensible arrow to the glyph it is drawn with.
var arrows = map[string]string{
	"xrightarrow": "→", "xleftarrow": "←", "xRightarrow": "⇒", "xLeftarrow": "⇐",
	"xleftrightarrow": "↔", "xLeftrightarrow": "⇔", "xmapsto": "↦", "xlongequal": "=",
	"xhookrightarrow": "↪", "xhookleftarrow": "↩", "xtwoheadrightarrow": "↠",
	"xrightharpoonup": "⇀", "xrightleftharpoons": "⇌",
}

// classCommands give their argument a class of its own.
var classCommands = map[string]class{
	"mathop": clsOp, "mathbin": clsBin, "mathrel": clsRel, "mathopen": clsOpen,
	"mathclose": clsClose, "mathpunct": clsPunct, "mathord": clsOrd, "mathinner": clsOrd,
}

func (p *parser) command(name string) node {
	if s, ok := symbols[name]; ok {
		return &atomNode{text: s.text, cls: s.cls, limits: s.limits}
	}
	if n, ok := spaces[name]; ok {
		return &atomNode{text: strings.Repeat(" ", n), cls: clsSpace}
	}
	if ignored[name] {
		return nil
	}
	if a, ok := accents[name]; ok {
		return &accentNode{mark: a.mark, each: a.each, body: p.arg()}
	}
	if f, ok := fontCommands[name]; ok {
		return &fontNode{font: f, body: p.arg()}
	}
	if f, ok := textCommands[name]; ok {
		return &textNode{text: textify(p.braceText()), font: f}
	}
	if c, ok := classCommands[name]; ok {
		body := p.arg()

		return &atomNode{cls: c, limits: c == clsOp, body: body}
	}
	if a, ok := arrows[name]; ok {
		under := p.optional()

		return &stackNode{over: p.arg(), under: under, base: &atomNode{text: a, cls: clsRel}, arrow: a}
	}

	switch name {
	case "frac", "dfrac", "tfrac", "cfrac", "binom", "dbinom", "tbinom":
		f := &fracNode{num: p.arg(), den: p.arg(), binom: strings.HasSuffix(name, "binom")}
		switch name[0] {
		case 'd', 'c':
			f.style = 'd'
		case 't':
			f.style = 't'
		}

		return f
	case "sqrt":
		index := p.optional()

		return &sqrtNode{index: index, body: p.arg()}
	case "left":
		left := p.delim()
		body := p.list(stopRight | stopBrace | stopRow | stopEnd)
		right := ""
		if p.isCmd("right") {
			p.i++
			right = p.delim()
		}

		return &delimNode{left: left, right: right, body: body}
	case "big", "Big", "bigg", "Bigg", "bigl", "Bigl", "biggl", "Biggl",
		"bigr", "Bigr", "biggr", "Biggr", "bigm", "Bigm", "biggm", "Biggm", "middle":
		d := p.delim()
		cls := clsOrd
		switch name[len(name)-1] {
		case 'l':
			cls = clsOpen
		case 'r':
			cls = clsClose
		case 'm', 'e':
			cls = clsRel
		default:
			if c, ok := charClasses[[]rune(d + " ")[0]]; ok && (c == clsOpen || c == clsClose) {
				cls = c
			}
		}

		return &atomNode{text: d, cls: cls}
	case "begin":
		return p.env()
	case "not":
		p.skipSpace()
		n := p.atom()
		if a, ok := n.(*atomNode); ok && a.body == nil {
			if neg, ok := negations[a.text]; ok {
				a.text = neg
			} else {
				a.text += "̸"
			}
		}

		return n
	case "operatorname":
		limits := p.star()

		return &atomNode{cls: clsOp, limits: limits, body: &fontNode{body: p.arg()}}
	case "phantom", "hphantom":
		return &phantomNode{body: p.arg()}
	case "vphantom", "label", "vspace", "color", "pagecolor":
		p.star()
		p.arg()

		return nil
	case "hspace":
		p.star()
		p.arg()

		return &atomNode{text: " ", cls: clsSpace}
	case "kern", "mkern", "mskip", "hskip":
		// The length runs on with no braces: \kern 2mu.
		p.skipSpace()
		for t, ok := p.peek(); ok && t.kind == tokChar && strings.ContainsAny(t.text, "0123456789.-+abcdefghijklmnopqrstuvwxyz"); t, ok = p.peek() {
			p.i++
		}

		return nil
	case "textcolor", "colorbox":
		p.arg()

		return p.arg()
	case "boxed", "fbox", "framebox":
		return &boxedNode{body: p.arg()}
	case "tag":
		p.star()
		tag := textify(p.braceText())

		return &groupNode{items: []node{
			&atomNode{text: "    ", cls: clsSpace},
			&textNode{text: "(" + tag + ")"},
		}}
	case "pmod", "pod":
		word := "(mod "
		if name == "pod" {
			word = "("
		}

		return &groupNode{items: []node{
			&atomNode{text: " ", cls: clsSpace},
			&textNode{text: word},
			p.arg(),
			&textNode{text: ")"},
		}}
	case "overset", "stackrel":
		over := p.arg()

		return &stackNode{over: over, base: p.arg()}
	case "underset":
		under := p.arg()

		return &stackNode{under: under, base: p.arg()}
	case "substack":
		p.skipSpace()
		if t, ok := p.peek(); !ok || t.kind != tokOpen {
			return p.arg()
		}
		p.i++
		rows := p.rows(stopBrace)
		if t, ok := p.peek(); ok && t.kind == tokClose {
			p.i++
		}

		return &gridNode{env: "substack", rows: rows}
	case "\\", "cr", "newline", "right", "end":
		// Handled by the list; reached only as a stray argument.
		return nil
	}

	// A command not known here keeps its name, which says more than nothing.
	return &atomNode{text: name, cls: clsOrd}
}

// env parses \begin{name} … \end{name}.
func (p *parser) env() node {
	name := strings.TrimSpace(p.braceText())
	base := strings.TrimSuffix(name, "*")

	var aligns string
	switch base {
	case "array", "darray", "tabular", "subarray":
		for _, r := range p.braceText() {
			if r == 'l' || r == 'c' || r == 'r' {
				aligns += string(r)
			}
		}
	case "alignat", "alignedat":
		p.braceText()
	}

	rows := p.rows(stopEnd)
	if p.isCmd("end") {
		p.i++
		p.braceText()
	}

	return &gridNode{env: base, aligns: aligns, rows: rows}
}

// textify turns the argument of \text into what it reads as.
func textify(raw string) string {
	var b strings.Builder
	for i := 0; i < len(raw); {
		c := raw[i]
		switch {
		case c == '$':
			if j := strings.IndexByte(raw[i+1:], '$'); j >= 0 {
				b.WriteString(Inline(raw[i+1 : i+1+j]))
				i += j + 2

				continue
			}
			b.WriteByte(c)
			i++
		case c == '\\':
			i++
			if i == len(raw) {
				break
			}
			j := i
			for j < len(raw) && isLetter(raw[j]) {
				j++
			}
			if j == i {
				r, n := utf8.DecodeRuneInString(raw[i:])
				switch r {
				case '\\', ',', ';', ':', ' ', '>':
					b.WriteByte(' ')
				case '!', '/':
				default:
					b.WriteRune(r)
				}
				i += n

				continue
			}
			name := raw[i:j]
			i = j
			if s, ok := symbols[name]; ok {
				b.WriteString(s.text)
			} else if n, ok := spaces[name]; ok {
				b.WriteString(strings.Repeat(" ", n))
			}
			// A command not known here drops, and its argument stays as text.
		case c == '{' || c == '}':
			i++
		case c == '~':
			b.WriteByte(' ')
			i++
		case strings.HasPrefix(raw[i:], "---"):
			b.WriteString("—")
			i += 3
		case strings.HasPrefix(raw[i:], "--"):
			b.WriteString("–")
			i += 2
		case strings.HasPrefix(raw[i:], "``"):
			b.WriteString("“")
			i += 2
		case strings.HasPrefix(raw[i:], "''"):
			b.WriteString("”")
			i += 2
		default:
			r, n := utf8.DecodeRuneInString(raw[i:])
			if unicode.IsSpace(r) {
				r = ' '
			}
			b.WriteRune(r)
			i += n
		}
	}

	// Runs of spaces fold to one, as in TeX, but a space at either end stays:
	// \text{ if } is spaced from what is around it.
	var out strings.Builder
	space := false
	for _, r := range b.String() {
		if r == ' ' {
			if !space {
				out.WriteRune(r)
			}
			space = true

			continue
		}
		space = false
		out.WriteRune(r)
	}

	return out.String()
}
