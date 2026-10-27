package tui

import (
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// Styling runs after wrapping, and layout truncates and pads the styled
// strings, so a style must never change a line's measured width.
func TestStyleLinesKeepsWidth(t *testing.T) {
	blocks := []block{
		{kind: blockUserText, text: "hello"},
		{kind: blockAssistantText, text: "hi"},
		{kind: blockToolCall, name: "bash", text: "ls -1"},
		{kind: blockToolCall, name: "bash", text: "false", failed: true},
		{kind: blockNotice, text: "interrupted"},
	}

	for _, b := range blocks {
		plain := b.rawLines()
		styled := styleLines(b.kind, b.name, b.failed, plain)
		if len(styled) != len(plain) {
			t.Fatalf("kind %d: styled %d lines, plain %d", b.kind, len(styled), len(plain))
		}
		for i := range plain {
			got := ansi.StringWidth(styled[i])
			if want := ansi.StringWidth(plain[i]); got != want {
				t.Errorf("kind %d line %d: width %d, want %d", b.kind, i, got, want)
			}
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

	for _, busy := range []bool{false, true} {
		m.busy = busy
		rows, _ := m.layout()
		for i, row := range rows {
			if got := ansi.StringWidth(row); got != m.width {
				t.Errorf("busy=%v row %d: width %d, want %d", busy, i, got, m.width)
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
