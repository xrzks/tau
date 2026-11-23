package latex

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// Inline renders a formula as one line of Unicode text: x^2 is x², \frac{a+b}{2}
// is (a+b)/2.
func Inline(src string) string {
	return strings.TrimSpace(ctx{}.lin(parse(src)))
}

// Display renders a formula in two dimensions, the way it would be set on its
// own line: fractions stack, matrices and cases line up in columns, and a sum
// takes its limits above and below.
func Display(src string) []string {
	it := ctx{display: true}.render(parse(src))

	rows := make([]string, 0, len(it.rows))
	for _, row := range it.rows {
		rows = append(rows, strings.TrimRight(row, " "))
	}
	for len(rows) > 0 && rows[0] == "" {
		rows = rows[1:]
	}
	for len(rows) > 0 && rows[len(rows)-1] == "" {
		rows = rows[:len(rows)-1]
	}

	// A formula set apart from its text is indented by its common margin only.
	margin := -1
	for _, row := range rows {
		if row == "" {
			continue
		}
		if n := len(row) - len(strings.TrimLeft(row, " ")); margin < 0 || n < margin {
			margin = n
		}
	}
	for i, row := range rows {
		if len(row) >= margin && margin > 0 {
			rows[i] = row[margin:]
		}
	}

	return rows
}

// box is a block of text cells with a baseline, the row the formula around it
// lines up with. Every row is padded to the width.
type box struct {
	rows []string
	base int
	w    int
}

func width(s string) int {
	return ansi.StringWidth(s)
}

func blank(n int) string {
	return strings.Repeat(" ", max(0, n))
}

func line(s string) box {
	return box{rows: []string{s}, w: width(s)}
}

// block pads rows to one width.
func block(rows []string, base int) box {
	w := 0
	for _, r := range rows {
		w = max(w, width(r))
	}
	for i, r := range rows {
		rows[i] = r + blank(w-width(r))
	}

	return box{rows: rows, base: base, w: w}
}

// hcat sets boxes side by side on a common baseline.
func hcat(parts ...box) box {
	up, down := 0, 0
	for _, p := range parts {
		up = max(up, p.base)
		down = max(down, len(p.rows)-1-p.base)
	}

	rows := make([]strings.Builder, up+down+1)
	w := 0
	for _, p := range parts {
		off := up - p.base
		for r := range rows {
			if k := r - off; k >= 0 && k < len(p.rows) {
				rows[r].WriteString(p.rows[k])
			} else {
				rows[r].WriteString(blank(p.w))
			}
		}
		w += p.w
	}

	out := make([]string, len(rows))
	for i := range rows {
		out[i] = rows[i].String()
	}

	return box{rows: out, base: up, w: w}
}

// vstack sets boxes one above another, each centred, with the baseline on row
// base of the result.
func vstack(parts []box, base int) box {
	w := 0
	for _, p := range parts {
		w = max(w, p.w)
	}
	var rows []string
	for _, p := range parts {
		left := (w - p.w) / 2
		for _, r := range p.rows {
			rows = append(rows, blank(left)+r+blank(w-p.w-left))
		}
	}

	return box{rows: rows, base: base, w: w}
}

// pad widens b to w, aligning it left, right or centred.
func pad(b box, w int, align byte) box {
	extra := w - b.w
	if extra <= 0 {
		return b
	}
	left := extra / 2
	switch align {
	case 'l':
		left = 0
	case 'r':
		left = extra
	}
	rows := make([]string, len(b.rows))
	for i, r := range b.rows {
		rows[i] = blank(left) + r + blank(extra-left)
	}

	return box{rows: rows, base: b.base, w: w}
}

type ctx struct {
	// display allows a layout over several rows.
	display bool
	// script sets a sub- or superscript: tight, with no spacing.
	script bool
	// font is the alphabet letters are drawn from.
	font string
}

type item struct {
	box
	// l and r are the classes the item spaces as on its left and right.
	l, r class
}

func (c ctx) lin(n node) string {
	c.display = false

	return c.render(n).rows[0]
}

func (c ctx) inScript() ctx {
	return ctx{script: true, font: c.font}
}

func ordItem(b box) item {
	return item{box: b, l: clsOrd, r: clsOrd}
}

func (c ctx) render(n node) item {
	switch n := n.(type) {
	case *atomNode:
		return c.atom(n)
	case *groupNode:
		return ordItem(c.list(n.items, clsNone).box)
	case *scriptNode:
		return c.scripts(n)
	case *fracNode:
		return c.frac(n)
	case *sqrtNode:
		return c.sqrt(n)
	case *delimNode:
		body := c.list(n.body, clsNone)

		return item{box: c.fence(n.left, n.right, body.box), l: clsOpen, r: clsClose}
	case *accentNode:
		body := c.render(n.body)
		if len(body.rows) > 1 {
			return body
		}

		return item{box: line(accent(body.rows[0], n.mark, n.each)), l: body.l, r: body.r}
	case *fontNode:
		c.font = n.font

		return ordItem(c.render(n.body).box)
	case *textNode:
		return ordItem(line(c.alphabet(n.text, n.font)))
	case *stackNode:
		return c.stack(n)
	case *boxedNode:
		body := c.render(n.body)
		if !c.display || c.script {
			return ordItem(line("[" + body.rows[0] + "]"))
		}
		rows := []string{"┌" + strings.Repeat("─", body.w+2) + "┐"}
		for _, r := range body.rows {
			rows = append(rows, "│ "+r+" │")
		}
		rows = append(rows, "└"+strings.Repeat("─", body.w+2)+"┘")

		return ordItem(box{rows: rows, base: body.base + 1, w: body.w + 4})
	case *phantomNode:
		return ordItem(line(blank(c.render(n.body).w)))
	case *gridNode:
		return c.grid(n)
	}

	return item{box: line("")}
}

func (c ctx) alphabet(s, font string) string {
	a, ok := fonts[font]
	if !ok {
		return s
	}

	return strings.Map(a.apply, s)
}

func (c ctx) atom(n *atomNode) item {
	text := n.text
	if n.body != nil {
		text = c.lin(n.body)
	} else if n.cls == clsOrd {
		text = c.alphabet(text, c.font)
	}

	return item{box: line(text), l: n.cls, r: n.cls}
}

// list sets a row of atoms with the gaps their classes call for. lead is the
// class of what stands before the row, for a cell that goes on from the one
// before it.
func (c ctx) list(nodes []node, lead class) item {
	if c.display && !c.script {
		nodes = matchDelims(nodes)
	}

	items := make([]item, 0, len(nodes))
	for _, n := range nodes {
		if n == nil {
			continue
		}
		items = append(items, c.render(n))
	}
	if len(items) == 0 {
		return item{box: line("")}
	}

	// A binary operator with nothing to join on its left or right is a sign:
	// the minus in -x or (−1).
	prev := lead
	for i := range items {
		if items[i].l == clsSpace {
			continue
		}
		if items[i].l == clsBin {
			next := clsNone
			for _, it := range items[i+1:] {
				if it.l != clsSpace {
					next = it.l

					break
				}
			}
			switch {
			case prev == clsNone || prev == clsBin || prev == clsRel || prev == clsOpen ||
				prev == clsPunct || prev == clsOp,
				next == clsNone || next == clsRel || next == clsClose || next == clsPunct:
				items[i].l, items[i].r = clsOrd, clsOrd
			}
		}
		prev = items[i].r
	}

	parts := make([]box, 0, 2*len(items))
	prev = lead
	for _, it := range items {
		if g := gap(prev, it.l); g > 0 && !c.script {
			parts = append(parts, line(blank(g)))
		}
		parts = append(parts, it.box)
		prev = it.r
	}

	return item{box: hcat(parts...), l: items[0].l, r: items[len(items)-1].r}
}

// gap is the number of cells between two atoms of classes l and r.
func gap(l, r class) int {
	switch {
	case l == clsNone || r == clsNone || l == clsSpace || r == clsSpace:
		return 0
	case l == clsRel:
		if r == clsRel || r == clsClose || r == clsPunct {
			return 0
		}

		return 1
	case r == clsRel:
		if l == clsOpen {
			return 0
		}

		return 1
	case l == clsBin || r == clsBin:
		return 1
	case l == clsPunct:
		if r == clsClose {
			return 0
		}

		return 1
	case l == clsOp:
		if r == clsOpen || r == clsClose || r == clsPunct {
			return 0
		}

		return 1
	case r == clsOp:
		if l == clsOrd || l == clsClose {
			return 1
		}
	}

	return 0
}

// matchDelims pairs each opening delimiter with its closing one, so the pair
// grows with a fraction or a matrix between them.
func matchDelims(nodes []node) []node {
	stack := [][]node{nil}
	var opens []*atomNode
	for _, n := range nodes {
		a, _ := n.(*atomNode)
		switch {
		case a != nil && a.body == nil && a.cls == clsOpen:
			opens = append(opens, a)
			stack = append(stack, nil)
		case a != nil && a.body == nil && a.cls == clsClose && len(opens) > 0:
			body := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			o := opens[len(opens)-1]
			opens = opens[:len(opens)-1]
			stack[len(stack)-1] = append(stack[len(stack)-1], &delimNode{left: o.text, right: a.text, body: body})
		default:
			stack[len(stack)-1] = append(stack[len(stack)-1], n)
		}
	}
	// An opening delimiter that is never closed stays where it was.
	for len(opens) > 0 {
		body := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		o := opens[len(opens)-1]
		opens = opens[:len(opens)-1]
		top := append(stack[len(stack)-1], node(o))
		stack[len(stack)-1] = append(top, body...)
	}

	return stack[0]
}

func (c ctx) scripts(n *scriptNode) item {
	base := c.render(n.base)
	if n.base == nil {
		base.l, base.r = clsOrd, clsOrd
	}
	sc := c.inScript()
	var sub, sup string
	if n.sub != nil {
		sub = sc.lin(n.sub)
	}
	if n.sup != nil {
		sup = sc.lin(n.sup)
	}

	if a, ok := n.base.(*atomNode); ok && a.limits && c.display && !c.script {
		var parts []box
		row := base.base
		if sup != "" {
			parts = append(parts, line(sup))
			row++
		}
		parts = append(parts, base.box)
		if sub != "" {
			parts = append(parts, line(sub))
		}

		return item{box: vstack(parts, row), l: base.l, r: base.r}
	}

	if len(base.rows) == 1 {
		return item{box: line(base.rows[0] + subText(sub) + supText(sup)), l: base.l, r: base.r}
	}

	// Beside a tall base, the superscript goes by its top row and the
	// subscript by its bottom one.
	col := make([]string, len(base.rows))
	col[0] = supText(sup)
	col[len(col)-1] += subText(sub)

	return item{box: hcat(base.box, block(col, base.base)), l: base.l, r: base.r}
}

func (c ctx) frac(n *fracNode) item {
	if c.display && !c.script && n.style != 't' {
		num, den := c.render(n.num), c.render(n.den)
		if n.binom {
			stacked := vstack([]box{num.box, den.box}, len(num.rows)-1)

			return ordItem(c.fence("(", ")", stacked))
		}
		w := max(num.w, den.w) + 2
		rule := line(strings.Repeat("─", w))

		return ordItem(vstack([]box{num.box, rule, den.box}, len(num.rows)))
	}

	c.display = false
	num, den := c.lin(n.num), c.lin(n.den)
	if n.binom {
		return ordItem(line("(" + num + " choose " + den + ")"))
	}
	if v, ok := vulgar[num+"/"+den]; ok {
		return ordItem(line(v))
	}

	return ordItem(line(group(num) + "/" + group(den)))
}

// group wraps s in parentheses unless it reads as one term already.
func group(s string) string {
	if !compound(s) {
		return s
	}

	return "(" + s + ")"
}

func compound(s string) bool {
	if utf8.RuneCountInString(s) <= 1 {
		return false
	}
	// What is inside brackets is one term already: n(n + 1) needs none.
	depth := 0
	for _, r := range s {
		switch {
		case strings.ContainsRune("([{⟨", r):
			depth++
		case strings.ContainsRune(")]}⟩", r):
			depth--
		case depth > 0:
		case !termRune(r):
			return true
		}
	}

	return false
}

// termRune reports a character that keeps a term going: a letter, a digit,
// a script, a mark over a letter.
func termRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) || strings.ContainsRune(".′″√∞^_!", r)
}

func (c ctx) sqrt(n *sqrtNode) item {
	body := c.render(n.body)

	sign := "√"
	if n.index != nil {
		switch index := c.inScript().lin(n.index); index {
		case "":
		case "3":
			sign = "∛"
		case "4":
			sign = "∜"
		default:
			sign = strings.TrimPrefix(supText(index)+sign, "^")
		}
	}

	if len(body.rows) == 1 {
		s := body.rows[0]
		if compound(s) || utf8.RuneCountInString(s) > 1 && strings.TrimLeft(s, "0123456789.") != "" {
			s = "(" + s + ")"
		}

		return ordItem(line(sign + s))
	}

	return ordItem(hcat(box{rows: []string{sign}, w: width(sign)}, c.fence("(", ")", body.box)))
}

// fence encloses b in delimiters as tall as it is.
func (c ctx) fence(left, right string, b box) box {
	if len(b.rows) == 1 {
		return line(left + b.rows[0] + right)
	}

	return hcat(tall(left, len(b.rows), b.base), b, tall(right, len(b.rows), b.base))
}

// tall draws a delimiter over h rows from the pieces Unicode has for it.
func tall(d string, h, base int) box {
	if d == "" {
		return box{rows: make([]string, h), base: base}
	}

	var top, mid, bot, ext string
	switch d {
	case "(":
		top, ext, bot = "⎛", "⎜", "⎝"
	case ")":
		top, ext, bot = "⎞", "⎟", "⎠"
	case "[":
		top, ext, bot = "⎡", "⎢", "⎣"
	case "]":
		top, ext, bot = "⎤", "⎥", "⎦"
	case "{":
		top, mid, ext, bot = "⎧", "⎨", "⎪", "⎩"
	case "}":
		top, mid, ext, bot = "⎫", "⎬", "⎪", "⎭"
	case "⌊":
		top, ext, bot = "⎢", "⎢", "⎣"
	case "⌋":
		top, ext, bot = "⎥", "⎥", "⎦"
	case "⌈":
		top, ext, bot = "⎡", "⎢", "⎢"
	case "⌉":
		top, ext, bot = "⎤", "⎥", "⎥"
	case "|", "‖", "⟦", "⟧":
		top, ext, bot = d, d, d
		if d == "⟦" || d == "⟧" {
			top, ext, bot = "‖", "‖", "‖"
		}
	case "⟨", "⟩":
		up, down := "╱", "╲"
		if d == "⟩" {
			up, down = down, up
		}
		rows := make([]string, h)
		for i := range rows {
			switch {
			case h%2 == 1 && i == h/2:
				rows[i] = d
			case i < h/2:
				rows[i] = up
			default:
				rows[i] = down
			}
		}

		return block(rows, base)
	default:
		rows := make([]string, h)
		rows[base] = d

		return block(rows, base)
	}

	rows := make([]string, h)
	for i := range rows {
		rows[i] = ext
	}
	rows[0], rows[h-1] = top, bot
	if mid != "" && h >= 3 {
		rows[(h-1)/2] = mid
	}
	return block(rows, base)
}

func (c ctx) stack(n *stackNode) item {
	base := c.render(n.base)
	sc := c.inScript()
	var over, under string
	if n.over != nil {
		over = sc.lin(n.over)
	}
	if n.under != nil {
		under = sc.lin(n.under)
	}

	if !c.display || c.script {
		return item{box: line(base.rows[0] + subText(under) + supText(over)), l: base.l, r: base.r}
	}

	if n.arrow != "" {
		base.box = line(stretch(n.arrow, max(width(over), width(under))+2))
	}
	var parts []box
	row := base.base
	if over != "" {
		parts = append(parts, line(over))
		row++
	}
	parts = append(parts, base.box)
	if under != "" {
		parts = append(parts, line(under))
	}

	return item{box: vstack(parts, row), l: base.l, r: base.r}
}

// stretch draws an arrow w cells long.
func stretch(arrow string, w int) string {
	w = max(w, 2)
	shaft := "─"
	if arrow == "⇒" || arrow == "⇐" || arrow == "⇔" || arrow == "=" {
		shaft = "═"
	}
	run := func(n int) string { return strings.Repeat(shaft, max(0, n)) }
	switch arrow {
	case "→", "⇒", "↠", "⇀":
		return run(w-1) + arrow
	case "←", "⇐":
		return arrow + run(w-1)
	case "↔":
		return "←" + run(w-2) + "→"
	case "⇔":
		return "⇐" + run(w-2) + "⇒"
	case "↦":
		return "├" + run(w-2) + "→"
	case "↪":
		return "↪" + run(w-2) + "→"
	case "=":
		return run(w)
	}

	return run(w-1) + arrow
}

// subText writes s as a subscript, in subscript characters when Unicode has
// them all.
func subText(s string) string {
	if s == "" {
		return ""
	}
	if m, ok := mapAll(s, subscripts); ok {
		return m
	}
	if utf8.RuneCountInString(s) == 1 || strings.IndexFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}) < 0 {
		return "_" + s
	}

	return "_(" + s + ")"
}

// supText writes s as a superscript, in superscript characters when Unicode
// has them all.
func supText(s string) string {
	if s == "" {
		return ""
	}
	if m, ok := mapAll(s, superscripts); ok {
		return m
	}
	if utf8.RuneCountInString(s) == 1 {
		return "^" + s
	}

	return "^(" + s + ")"
}

func mapAll(s string, table map[rune]rune) (string, bool) {
	var b strings.Builder
	for _, r := range s {
		m, ok := table[r]
		if !ok {
			return "", false
		}
		b.WriteRune(m)
	}

	return b.String(), true
}

// accent puts a combining mark over the last character of s, or over each.
func accent(s string, mark rune, each bool) string {
	if !each {
		trimmed := strings.TrimRight(s, " ")

		return trimmed + string(mark) + s[len(trimmed):]
	}

	var b strings.Builder
	for _, r := range s {
		b.WriteRune(r)
		if r != ' ' && !unicode.IsMark(r) {
			b.WriteRune(mark)
		}
	}

	return b.String()
}

// matrixFences are the delimiters around each matrix environment.
var matrixFences = map[string][2]string{
	"matrix": {"", ""}, "smallmatrix": {"", ""}, "pmatrix": {"(", ")"},
	"bmatrix": {"[", "]"}, "Bmatrix": {"{", "}"}, "vmatrix": {"|", "|"},
	"Vmatrix": {"‖", "‖"}, "array": {"", ""}, "darray": {"", ""},
	"subarray": {"", ""}, "tabular": {"", ""}, "cases": {"{", ""},
	"dcases": {"{", ""}, "rcases": {"", "}"}, "numcases": {"{", ""},
}

var alignEnvs = map[string]bool{
	"aligned": true, "align": true, "split": true, "eqnarray": true,
	"alignat": true, "alignedat": true, "flalign": true, "multlined": true,
}

func (c ctx) grid(n *gridNode) item {
	if len(n.rows) == 1 && len(n.rows[0]) == 1 && matrixFences[n.env] == ([2]string{}) && n.env != "substack" {
		return ordItem(c.list(n.rows[0][0], clsNone).box)
	}

	cases := n.env == "cases" || n.env == "dcases" || n.env == "rcases" || n.env == "numcases"
	fences, matrix := matrixFences[n.env]
	align := alignEnvs[n.env]
	if !matrix && !align {
		// gather, an unknown environment or rows at the top: a column of
		// lines, aligned on & where there are any.
		for _, row := range n.rows {
			if len(row) > 1 {
				align = true
			}
		}
	}

	// A cell that goes on from the one before it, as the = after & does,
	// spaces as if that one were beside it.
	lead := func(j int) class {
		if align && j%2 == 1 {
			return clsOrd
		}

		return clsNone
	}

	if !c.display || c.script || n.env == "substack" {
		c.display = false
		rowSep, cellSep := "; ", ", "
		switch {
		case n.env == "substack":
			rowSep = ", "
		case align || !matrix:
			cellSep = ""
		}
		rows := make([]string, 0, len(n.rows))
		for _, row := range n.rows {
			cells := make([]string, 0, len(row))
			for j, cell := range row {
				cells = append(cells, c.list(cell, lead(j)).rows[0])
			}
			rows = append(rows, strings.Join(cells, cellSep))
		}
		s := strings.Join(rows, rowSep)
		if matrix {
			left, right := fences[0], fences[1]
			switch {
			case cases && left != "":
				right = "}"
			case cases:
				left = "{"
			case left == "" && right == "":
				left, right = "[", "]"
			}
			s = left + s + right
		}

		return ordItem(line(s))
	}

	cols := 0
	for _, row := range n.rows {
		cols = max(cols, len(row))
	}
	cells := make([][]item, len(n.rows))
	colW := make([]int, cols)
	for i, row := range n.rows {
		for j, cell := range row {
			it := c.list(cell, lead(j))
			cells[i] = append(cells[i], it)
			colW[j] = max(colW[j], it.w)
		}
	}

	alignOf := func(j int) byte {
		switch {
		case align:
			if j%2 == 0 {
				return 'r'
			}

			return 'l'
		case cases:
			return 'l'
		case j < len(n.aligns):
			return n.aligns[j]
		}

		return 'c'
	}
	sepOf := func(j int) int {
		if align {
			if j%2 == 0 {
				return 0
			}

			return 3
		}

		return 2
	}

	var rows []string
	for _, row := range cells {
		parts := make([]box, 0, 2*cols)
		for j := range cols {
			b := line("")
			if j < len(row) {
				b = row[j].box
			}
			parts = append(parts, pad(b, colW[j], alignOf(j)))
			if j < cols-1 {
				parts = append(parts, line(blank(sepOf(j))))
			}
		}
		rows = append(rows, hcat(parts...).rows...)
	}

	b := block(rows, (len(rows)-1)/2)
	switch {
	case cases:
		// The brace stands off from the cases it gathers.
		h := len(b.rows)
		parts := []box{b}
		if fences[0] != "" {
			parts = []box{tall(fences[0], h, b.base), line(" "), b}
		}
		if fences[1] != "" {
			parts = append(parts, line(" "), tall(fences[1], h, b.base))
		}
		b = hcat(parts...)
	case matrix:
		b = c.fence(fences[0], fences[1], b)
	}

	return ordItem(b)
}
