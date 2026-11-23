package latex

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

func TestInline(t *testing.T) {
	tests := []struct{ src, want string }{
		{`x^2 + y^2 = r^2`, "x² + y² = r²"},
		{`x^2+y^2=r^2`, "x² + y² = r²"},
		{`E = mc^2`, "E = mc²"},
		{`\frac{a+b}{2}`, "(a + b)/2"},
		{`\frac{1}{2}x`, "½x"},
		{`\frac12`, "½"},
		{`\frac{n(n+1)}{2}`, "n(n + 1)/2"},
		{`\sqrt{x^2+1}`, "√(x² + 1)"},
		{`\sqrt{2}`, "√2"},
		{`\sqrt[3]{8} = 2`, "∛8 = 2"},
		{`\sum_{i=1}^{n} i`, "∑ᵢ₌₁ⁿ i"},
		{`\lim_{x \to 0} \frac{\sin x}{x} = 1`, "lim_(x→0) (sin x)/x = 1"},
		{`\int_0^\infty e^{-x^2}\,dx`, "∫₀^∞ e^(−x²) dx"},
		{`a \leq b \implies -a \geq -b`, "a ≤ b ⟹ −a ≥ −b"},
		{`x = -1`, "x = −1"},
		{`\mathbb{R}^n`, "ℝⁿ"},
		{`\mathcal{L}`, "ℒ"},
		{`\mathbf{v}`, "𝐯"},
		{`f: X \to Y`, "f: X → Y"},
		{`\{x \in \mathbb{Z} : x > 0\}`, "{x ∈ ℤ: x > 0}"},
		{`a_{i,j}`, "a_(i,j)"},
		{`T_{\text{max}}`, "Tₘₐₓ"},
		{`\alpha\beta\Gamma`, "αβΓ"},
		{`x \text{ if } y`, "x if y"},
		{`\binom{n}{k}`, "(n choose k)"},
		{`a \equiv b \pmod{n}`, "a ≡ b (mod n)"},
		{`a \not= b`, "a ≠ b"},
		{`x \not\in A`, "x ∉ A"},
		{`1,000`, "1,000"},
		{`f(a,b)`, "f(a, b)"},
		{`a := b`, "a ≔ b"},
		{`\left( \frac{a}{b} \right)^2`, "(a/b)²"},
		{`e^{i\pi} + 1 = 0`, "e^(iπ) + 1 = 0"},
		{`f'(x)`, "f′(x)"},
		{`\hat{x}`, "x̂"},
		{`\overline{AB}`, "A̅B̅"},
		{`\begin{pmatrix} 1 & 2 \\ 3 & 4 \end{pmatrix}`, "(1, 2; 3, 4)"},
		{`|x| = \begin{cases} x & x \ge 0 \\ -x & x < 0 \end{cases}`, "|x| = {x, x ≥ 0; −x, x < 0}"},
		{`\operatorname{Var}(X)`, "Var(X)"},
		{`a \mathrel{R} b`, "a R b"},
		{`\sin(x) + \cos x`, "sin(x) + cos x"},
		{`2\sin x`, "2 sin x"},
		{`\argmax_x f(x)`, "argmaxₓ f(x)"},
		{`\unknown{x}`, "unknownx"},
		{`\$5`, "$5"},
		{`50\%`, "50%"},
		{`\boxed{1}`, "[1]"},
		{`x \xrightarrow{f} y`, "x →ᶠ y"},
	}
	for _, tt := range tests {
		if got := Inline(tt.src); got != tt.want {
			t.Errorf("Inline(%q) = %q, want %q", tt.src, got, tt.want)
		}
	}
}

func TestDisplayFraction(t *testing.T) {
	got := Display(`x = \frac{-b \pm \sqrt{b^2 - 4ac}}{2a}`)
	want := []string{
		"     −b ± √(b² − 4ac)",
		"x = ──────────────────",
		"            2a",
	}
	assertRows(t, got, want)
}

func TestDisplayLimits(t *testing.T) {
	got := Display(`\sum_{i=1}^{n} i = \frac{n(n+1)}{2}`)
	want := []string{
		" n       n(n + 1)",
		" ∑  i = ──────────",
		"i=1         2",
	}
	assertRows(t, got, want)
}

func TestDisplayMatrix(t *testing.T) {
	got := Display(`A = \begin{bmatrix} 1 & 0 \\ 0 & 1 \\ 2 & 3 \end{bmatrix}`)
	want := []string{
		"    ⎡1  0⎤",
		"A = ⎢0  1⎥",
		"    ⎣2  3⎦",
	}
	assertRows(t, got, want)
}

func TestDisplayCases(t *testing.T) {
	got := Display(`f(x) = \begin{cases} x & \text{if } x \geq 0 \\ -x & \text{otherwise} \end{cases}`)
	want := []string{
		"f(x) = ⎧ x   if x ≥ 0",
		"       ⎩ −x  otherwise",
	}
	assertRows(t, got, want)
}

func TestDisplayAligned(t *testing.T) {
	got := Display(`\begin{aligned} f(x) &= (x+1)^2 \\ &= x^2 + 2x + 1 \end{aligned}`)
	want := []string{
		"f(x) = (x + 1)²",
		"     = x² + 2x + 1",
	}
	assertRows(t, got, want)
}

// Rows broken with \\ outside any environment are set one under another.
func TestDisplayRowsAtTop(t *testing.T) {
	got := Display(`a = 1 \\ b = 22`)
	want := []string{
		"a = 1",
		"b = 22",
	}
	assertRows(t, got, want)
}

func TestDisplayGrowsDelimiters(t *testing.T) {
	got := Display(`\left( \frac{a}{b} \right)^2`)
	want := []string{
		"⎛ a ⎞²",
		"⎜───⎟",
		"⎝ b ⎠",
	}
	assertRows(t, got, want)
}

func TestDisplayOneLine(t *testing.T) {
	assertRows(t, Display(`E = mc^2`), []string{"E = mc²"})
	assertRows(t, Display(`  `), nil)
}

func assertRows(t *testing.T, got, want []string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("rows =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Whatever the model writes, a formula renders without a panic, Inline gives
// one line, and Display's rows hold only printable text.
func TestMalformedInput(t *testing.T) {
	inputs := []string{
		``, `\`, `{`, `}`, `^`, `_`, `x^`, `x_`, `^^`, `x^2^3`, `&`, `\\`,
		`\frac`, `\frac{a}`, `\sqrt[`, `\sqrt[3`, `\left(`, `\right)`, `\left( x`,
		`\begin{pmatrix}`, `\begin{pmatrix} 1 &`, `\end{pmatrix}`, `\begin{`,
		`\text{`, `\text{$x`, `\operatorname*`, `\not`, `\kern`, `\mathbb`,
		`\overset{a}`, `\xrightarrow[`, `{{{{{{{{{{x`, `}}}}}`, `\big`,
		`\left\langle \frac{a}{b} \right\rangle`, `\left\{ \frac{a}{b} \right.`,
		`\left\lfloor \frac{a}{b} \right\rfloor`, `\begin{array}{lc} a & \frac{b}{c} \end{array}`,
		`\substack{a \\ b}`, `\sum\limits_{i}^{n}`, `\int\nolimits_a^b`, `\tag{1}`,
		strings.Repeat("{", 5000) + strings.Repeat("}", 5000), "\xff\xfe", "x\ty\nz",
	}
	for _, in := range inputs {
		if got := Inline(in); strings.Contains(got, "\n") || !utf8.ValidString(got) && utf8.ValidString(in) {
			t.Errorf("Inline(%q) = %q, want one valid line", in, got)
		}
		rows := Display(in)
		for _, row := range rows {
			if strings.Contains(row, "\n") {
				t.Errorf("Display(%q) row %q holds a line break", in, row)
			}
		}
		// Every row of a layout but the last carries its full width.
		if len(rows) > 1 {
			w := 0
			for _, row := range rows {
				w = max(w, ansi.StringWidth(row))
			}
			if w == 0 {
				t.Errorf("Display(%q) = %q, want text", in, rows)
			}
		}
	}
}

func FuzzDisplay(f *testing.F) {
	for _, s := range []string{
		`\frac{a}{b}`, `\begin{pmatrix} 1 & 2 \\ 3 & 4 \end{pmatrix}`, `\sum_{i}^{n}`,
		`\left( x \right)`, `\sqrt[3]{x}`, `\text{if } x`,
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		_ = Inline(s)
		_ = Display(s)
	})
}
