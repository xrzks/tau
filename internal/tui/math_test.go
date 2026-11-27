package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestMarkdownInlineMath(t *testing.T) {
	tests := []struct{ text, want string }{
		{`The area is $\pi r^2$.`, "The area is πr²."},
		{`So \(x_1 + x_2\) holds.`, "So x₁ + x₂ holds."},
		{`Inline $$a^2$$ too.`, "Inline a² too."},
		{`Stars stay text: $a*b*c$.`, "Stars stay text: a ∗ b ∗ c."},
		{`It costs $5 and $10.`, "It costs $5 and $10."},
		{`From $5-$10 a day.`, "From $5-$10 a day."},
		{`Pay \$x\$ now.`, "Pay $x$ now."},
		{"Code `$x^2$` stays.", "Code $x^2$ stays."},
		{"Not $10, `$x` either.", "Not $10, $x either."},
		{`Unclosed $x^2 here.`, "Unclosed $x^2 here."},
	}
	for _, tt := range tests {
		got := plainMarkdown(t, tt.text, 80)
		if strings.Join(got, "\n") != tt.want {
			t.Errorf("markdown(%q) = %q, want %q", tt.text, got, tt.want)
		}
	}
}

func TestMarkdownDisplayMath(t *testing.T) {
	text := strings.Join([]string{
		"The roots are",
		"$$",
		`x = \frac{-b \pm \sqrt{b^2 - 4ac}}{2a}`,
		"$$",
		"for any $a \\neq 0$.",
	}, "\n")

	got := plainMarkdown(t, text, 80)
	want := []string{
		"The roots are",
		"",
		"       −b ± √(b² − 4ac)",
		"  x = ──────────────────",
		"              2a",
		"",
		"for any a ≠ 0.",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("markdown =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestMarkdownDisplayMathOneLine(t *testing.T) {
	for _, text := range []string{`\[ E = mc^2 \]`, `$$E = mc^2$$`, `$$E = mc^2$$.`} {
		got := plainMarkdown(t, text, 80)
		want := "  E = mc²"
		if strings.HasSuffix(text, ".") {
			want += "."
		}
		if strings.Join(got, "\n") != want {
			t.Errorf("markdown(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestMarkdownDisplayMathInQuote(t *testing.T) {
	text := strings.Join([]string{
		"> Gauss:",
		`> \[ \sum_{i=1}^n i = \frac{n(n+1)}{2} \]`,
	}, "\n")

	got := plainMarkdown(t, text, 80)
	want := []string{
		": Gauss:",
		":",
		":    n       n(n + 1)",
		":    ∑  i = ──────────",
		":   i=1         2",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("markdown =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestMarkdownDisplayMathInList(t *testing.T) {
	text := strings.Join([]string{
		"1. The identity",
		`   $$\begin{pmatrix} 1 & 0 \\ 0 & 1 \end{pmatrix}$$`,
		"2. next",
	}, "\n")

	got := plainMarkdown(t, text, 80)
	want := []string{
		"1. The identity",
		"  ⎛1  0⎞",
		"  ⎝0  1⎠",
		"2. next",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("markdown =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestMarkdownMathInTable(t *testing.T) {
	text := strings.Join([]string{
		"| f | value |",
		"| - | - |",
		"| $|x|$ | $x_i^*$ |",
	}, "\n")

	joined := strings.Join(plainMarkdown(t, text, 80), "\n")
	for _, want := range []string{"|x|", "xᵢ*"} {
		if !strings.Contains(joined, want) {
			t.Errorf("table = %q, want %q", joined, want)
		}
	}
}

func TestMarkdownLeavesMathInCode(t *testing.T) {
	text := strings.Join([]string{
		"```tex",
		"$$ \\frac{a}{b} $$",
		"```",
	}, "\n")

	got := plainMarkdown(t, text, 80)
	if want := `  $$ \frac{a}{b} $$`; strings.Join(got, "\n") != want {
		t.Fatalf("code = %q, want %q", got, want)
	}
}

// A formula still streaming in shows as written until its end arrives.
func TestMarkdownUnclosedDisplayMath(t *testing.T) {
	got := plainMarkdown(t, "So\n$$\n\\frac{a}{", 80)
	want := []string{"So", "$$", `\frac{a}{`}

	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("lines = %q, want %q", got, want)
	}
}

// The math marker cannot be forged by the model: one in its text is dropped.
func TestMarkdownDropsForgedMathMarker(t *testing.T) {
	text := string(mathMark) + "0" + string(mathMark) + "\n\n$$x$$"

	got := plainMarkdown(t, text, 80)
	want := []string{"0", "", "  x"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("lines = %q, want %q", got, want)
	}
}

func TestMarkdownDisplayMathStaysWithinWidth(t *testing.T) {
	text := `$$\begin{pmatrix} 1 & 2 & 3 & 4 & 5 & 6 & 7 & 8 & 9 & 10 & 11 & 12 \end{pmatrix}$$`
	for _, width := range []int{10, 20, 80} {
		for i, line := range renderMarkdown(text, width) {
			if got := ansi.StringWidth(line); got > width {
				t.Errorf("width %d: line %d is %d cells: %q", width, i, got, ansi.Strip(line))
			}
		}
	}
}
