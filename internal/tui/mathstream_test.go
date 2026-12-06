package tui

import (
	"strings"
	"testing"
)

// stream feeds text to a MathStream size bytes at a time.
func stream(text string, size int) string {
	var m MathStream
	var b strings.Builder
	for i := 0; i < len(text); i += size {
		b.WriteString(m.Write(text[i:min(i+size, len(text))]))
	}
	b.WriteString(m.Flush())

	return b.String()
}

func TestMathStreamRewritesFormulas(t *testing.T) {
	text := strings.Join([]string{
		`The area is $\pi r^2$ and it costs $5 and $10.`,
		"```sh",
		`echo $HOME \n`,
		"```",
		"The roots are",
		"$$",
		`x = \frac{-b}{2a}`,
		"$$",
		"> quoted \\(x_1\\)",
		`$$y^2$$ is inline, as is $$z$$.`,
		`Unclosed $$x`,
	}, "\n")

	whole := stream(text, len(text))
	for _, want := range []string{
		"The area is πr² and it costs $5 and $10.\n",
		"```sh\necho $HOME \\n\n```\n",
		"The roots are\n```formula\n",
		"\n```\n> quoted x₁\n",
		"y² is inline, as is z.\n",
		"Unclosed $$x",
	} {
		if !strings.Contains(whole, want) {
			t.Errorf("output lacks %q:\n%s", want, whole)
		}
	}
	if strings.Contains(whole, `\frac`) {
		t.Errorf("display formula left as LaTeX:\n%s", whole)
	}
	for _, size := range []int{1, 2, 3, 7} {
		if got := stream(text, size); got != whole {
			t.Errorf("in chunks of %d:\n%s\nwant\n%s", size, got, whole)
		}
	}
}

// Text that cannot be part of a formula goes out at once.
func TestMathStreamHoldsBackOnlyPossibleFormulas(t *testing.T) {
	var m MathStream
	if got := m.Write("The area is $\\pi"); got != "The area is " {
		t.Fatalf("Write = %q, want the text before the $", got)
	}
	if got := m.Write(" r^2$.\nNext"); got != "πr².\nNext" {
		t.Fatalf("Write = %q, want the formula and the next line", got)
	}
	if got := m.Write("\n$$\nx^2"); got != "\n" {
		t.Fatalf("Write = %q, want the open display formula held", got)
	}
	if got := m.Flush(); got != "$$\nx^2" {
		t.Fatalf("Flush = %q, want the unclosed formula as written", got)
	}
}
