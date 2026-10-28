package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// Styling runs on plain text and layout truncates and pads the styled strings,
// so a style must never change a line's measured width.
func TestStylesKeepWidth(t *testing.T) {
	blocks := []block{
		{kind: blockUserText, text: "hello"},
		{kind: blockAssistantText, text: "hi"},
		{kind: blockToolCall, name: "bash", text: "ls -1"},
		{kind: blockToolCall, name: "bash", text: "false", failed: true},
		{kind: blockToolCall, text: "no name"},
		{kind: blockNotice, text: "interrupted"},
	}

	for _, b := range blocks {
		raw := b.rawLines()
		styled := renderLines(raw, 0)
		if len(styled) != len(raw) {
			t.Fatalf("kind %d: styled %d lines, plain %d", b.kind, len(styled), len(raw))
		}
		for i := range raw {
			got := ansi.StringWidth(styled[i])
			if want := ansi.StringWidth(raw[i].String()); got != want {
				t.Errorf("kind %d line %d: width %d, want %d", b.kind, i, got, want)
			}
			if plain := ansi.Strip(styled[i]); plain != raw[i].String() {
				t.Errorf("kind %d line %d: text %q, want %q", b.kind, i, plain, raw[i].String())
			}
		}
	}
}

// Styling adds escape sequences and nothing else, so the rows a styled line
// wraps into are the rows its plain text would wrap into.
func TestStylingNeverMovesABreak(t *testing.T) {
	blocks := []block{
		{kind: blockUserText, text: "a prompt that is long enough to wrap somewhere"},
		{kind: blockToolCall, name: "bash", text: "echo a long enough command line", failed: true},
		{kind: blockNotice, text: "a notice that is long enough to wrap somewhere"},
	}

	for _, b := range blocks {
		raw := b.rawLines()
		plain := make([]string, 0, len(raw))
		for _, l := range raw {
			plain = append(plain, l.String())
		}
		for _, width := range []int{1, 4, 12, 20} {
			got := make([]string, 0, len(raw))
			for _, line := range renderLines(raw, width) {
				got = append(got, ansi.Strip(line))
			}
			want := wrapLines(plain, width)
			if strings.Join(got, "|") != strings.Join(want, "|") {
				t.Errorf("kind %d width %d: rows = %q, want %q", b.kind, width, got, want)
			}
		}
	}
}

// Wrapping happens after the spans are styled, and a marker only opens the row
// it belongs to: the continuation rows carry no marker but the same width.
func TestWrappedLineKeepsItsMarker(t *testing.T) {
	b := block{kind: blockToolCall, name: "bash", text: "echo a long enough command line"}
	lines := renderLines(b.rawLines(), 12)
	if len(lines) < 2 {
		t.Fatalf("lines = %d, want the command wrapped", len(lines))
	}
	if got := ansi.Strip(lines[0]); !strings.HasPrefix(got, callMark+"bash ") {
		t.Fatalf("first line = %q, want the call marker and name", got)
	}
	for i, line := range lines {
		if got := ansi.StringWidth(line); got > 12 {
			t.Errorf("line %d width = %d, want at most 12", i, got)
		}
	}
}

// The theme paints a background behind every cell, so a row that underfills
// the terminal would show the terminal's own background as a stripe.
func TestLayoutFillsEveryRow(t *testing.T) {
	m := scrollModel(t, 20)
	m.blocks = append(m.blocks,
		block{kind: blockUserText, text: "hi"},
		block{kind: blockToolCall, name: "bash", text: "exit 1\nboom"},
		block{kind: blockNotice, text: "interrupted"},
	)
	m.input.SetValue("hello\nworld")

	for _, phase := range []runPhase{runIdle, runStreaming, runTool} {
		m.runPhase = phase
		rows, _ := m.layout()
		for i, row := range rows {
			if got := ansi.StringWidth(row); got != m.width {
				t.Errorf("phase=%v row %d: width %d, want %d", phase, i, got, m.width)
			}
		}
	}
}

// The terminal's own colours are the theme's base and text, so the cells the
// app never paints — the alt-screen clear and whatever the terminal erases
// with the default background — show the palette, not the terminal's scheme.
func TestViewSetsTerminalColours(t *testing.T) {
	m := scrollModel(t, 3)
	v := m.View()

	if v.BackgroundColor != colBase {
		t.Errorf("background = %v, want %v", v.BackgroundColor, colBase)
	}
	if v.ForegroundColor != colText {
		t.Errorf("foreground = %v, want %v", v.ForegroundColor, colText)
	}
}
