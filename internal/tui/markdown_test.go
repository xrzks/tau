package tui

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func plainMarkdown(t *testing.T, text string, width int) []string {
	t.Helper()

	var out []string
	for _, line := range renderMarkdown(text, width) {
		out = append(out, strings.TrimRight(ansi.Strip(line), " "))
	}

	return out
}

func TestMarkdownBlocksAndInline(t *testing.T) {
	text := strings.Join([]string{
		"# Title",
		"Some **bold**, *italic*, `code`, and [link](https://example.com).",
		"",
		"- one",
		"- [x] two",
		"1. three",
		"> quoted",
		"",
		"```go",
		"# not a heading",
		"**not bold**",
		"```",
		"---",
	}, "\n")

	got := plainMarkdown(t, text, 80)
	want := []string{
		"Title",
		"",
		"Some bold, italic, code, and link (https://example.com).",
		"",
		"• one",
		"☑ two",
		"",
		"1. three",
		"",
		"│ quoted",
		"",
		"  # not a heading",
		"  **not bold**",
		"",
		strings.Repeat("─", 80),
	}

	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("markdown =\n%q\nwant\n%q", got, want)
	}
}

func TestMarkdownAppliesStyles(t *testing.T) {
	lines := renderMarkdown("# Heading\nplain **bold** *italic* `code`", 80)
	if len(lines) != 3 {
		t.Fatalf("lines = %d, want 3", len(lines))
	}
	for i, line := range lines {
		if strings.TrimSpace(ansi.Strip(line)) == "" {
			continue
		}
		if !strings.Contains(line, "\x1b[") {
			t.Errorf("line %d = %q, want ANSI styling", i, line)
		}
	}
	if strings.Contains(ansi.Strip(lines[0]), "#") {
		t.Errorf("heading kept its marker: %q", ansi.Strip(lines[0]))
	}
}

func TestMarkdownWrapsToWidth(t *testing.T) {
	text := strings.Repeat("word ", 20)
	lines := plainMarkdown(t, text, 20)

	if len(lines) < 2 {
		t.Fatalf("lines = %q, want the paragraph wrapped", lines)
	}
	for _, line := range lines {
		if got := ansi.StringWidth(line); got > 20 {
			t.Fatalf("line %q is %d cells, want at most 20", line, got)
		}
	}
	if got := strings.Join(lines, " "); got != strings.TrimSpace(text) {
		t.Fatalf("wrapped text = %q, want the original words", got)
	}
}

func TestMarkdownListWraps(t *testing.T) {
	got := plainMarkdown(t, "- an item that wraps to the next row here", 16)
	want := []string{
		"• an item that",
		"wraps to the",
		"next row here",
	}

	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("lines = %q, want %q", got, want)
	}
}

func TestMarkdownRendersTable(t *testing.T) {
	text := strings.Join([]string{
		"| Name | Qty |",
		"| :--- | ---: |",
		"| a | 10 |",
	}, "\n")

	lines := plainMarkdown(t, text, 80)
	if len(lines) != 3 {
		t.Fatalf("table = %q, want a header, a rule and one row", lines)
	}
	for _, line := range lines {
		if got := ansi.StringWidth(line); got > 80 {
			t.Fatalf("line %q is %d cells, want at most 80", line, got)
		}
	}
	joined := strings.Join(lines, "\n")
	for _, want := range []string{"Name", "Qty", "a", "10", "┼", "│"} {
		if !strings.Contains(joined, want) {
			t.Errorf("table = %q, want %q", joined, want)
		}
	}
}

// A list's level indent and a quote's indent token are written after glamour
// has wrapped, and a code block is indented without being wrapped at all, so a
// row can come out past the width. The viewport scrolls horizontally as soon as
// one does.
func TestMarkdownStaysWithinWidth(t *testing.T) {
	text := strings.Join([]string{
		"> " + strings.Repeat("quoted ", 20),
		"",
		"- item",
		"  - " + strings.Repeat("nested ", 20),
		"",
		"```",
		strings.Repeat("x", 200),
		"```",
	}, "\n")

	for _, width := range []int{20, 33, 40, 80, 120} {
		for i, line := range renderMarkdown(text, width) {
			if got := ansi.StringWidth(line); got > width {
				t.Errorf("width %d: line %d is %d cells: %q", width, i, got, ansi.Strip(line))
			}
		}
	}
}

func TestMarkdownSanitizesHTML(t *testing.T) {
	got := plainMarkdown(t, "<b>bold</b>", 80)

	if strings.Join(got, "\n") != "bold" {
		t.Fatalf("html = %q, want the markup dropped", got)
	}
}

func TestMarkdownUnclosedFenceStaysCode(t *testing.T) {
	got := plainMarkdown(t, "```sh\ngo test ./...", 80)
	want := []string{"  go test ./..."}

	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("lines = %q, want %q", got, want)
	}
}

func TestMarkdownLeavesLiteralTextAlone(t *testing.T) {
	got := plainMarkdown(t, "2 * 3 = 6 and snake_case_name", 80)
	want := "2 * 3 = 6 and snake_case_name"

	if got[0] != want {
		t.Fatalf("line = %q, want %q", got[0], want)
	}
}

func TestUserPromptStaysLiteral(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 10})
	m.transcript.add(block{kind: blockUserText, text: "**not bold**"})

	lines, _ := m.renderLines()
	got := ansi.Strip(lines[1])
	if !strings.Contains(got, "**not bold**") {
		t.Fatalf("user line = %q, want the prompt rendered literally", got)
	}
}
