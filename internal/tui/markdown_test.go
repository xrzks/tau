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
		"Some bold, italic, code, and link (https://example.com).",
		"",
		"• one",
		"☑ two",
		"1. three",
		"│ quoted",
		"",
		"│ # not a heading",
		"│ **not bold**",
		strings.Repeat("─", 80),
	}

	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("markdown =\n%q\nwant\n%q", got, want)
	}
}

func TestMarkdownAppliesStyles(t *testing.T) {
	lines := renderMarkdown("# Heading\nplain **bold** *italic* `code`", 80)
	if len(lines) != 2 {
		t.Fatalf("lines = %d, want 2", len(lines))
	}
	for i, line := range lines {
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

func TestMarkdownListContinuationAligns(t *testing.T) {
	got := plainMarkdown(t, "- an item that wraps to the next row here", 16)
	want := []string{
		"• an item that",
		"  wraps to the",
		"  next row here",
	}

	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("lines = %q, want %q", got, want)
	}
}

func TestMarkdownTable(t *testing.T) {
	text := strings.Join([]string{
		"| Name | Qty |",
		"| :--- | ---: |",
		"| a | 10 |",
	}, "\n")

	got := plainMarkdown(t, text, 80)
	want := []string{
		"Name │ Qty",
		"─────┼────",
		"a    │  10",
	}

	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("table = %q, want %q", got, want)
	}
}

func TestMarkdownUnclosedFenceStaysCode(t *testing.T) {
	got := plainMarkdown(t, "```sh\ngo test ./...", 80)
	want := []string{"│ go test ./..."}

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
	m.addBlock(block{kind: blockUserText, text: "**not bold**"})

	got := ansi.Strip(m.renderLines()[1])
	if !strings.Contains(got, "**not bold**") {
		t.Fatalf("user line = %q, want the prompt rendered literally", got)
	}
}
