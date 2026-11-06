package tui

import (
	"fmt"
	"strconv"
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
		{kind: blockNote, text: "resumed session 20261028T120000.000-1"},
	}

	for _, b := range blocks {
		raw := b.rawLines(80)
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
		{kind: blockNote, text: "a note that is long enough to wrap somewhere"},
	}

	for _, b := range blocks {
		raw := b.rawLines(80)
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
	lines := renderLines(b.rawLines(80), 12)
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

// Wrap does not always fit: a hyphen at the limit, or a pending space flushed
// past it, leaves the row a cell too wide, which is all the viewport needs to
// offer horizontal scrolling.
func TestWrappedRowStaysWithinWidth(t *testing.T) {
	for _, text := range []string{"abcd efg-", "abcd efgh ", strings.Repeat("hyphen-", 20)} {
		for _, width := range []int{4, 8, 9, 40} {
			for _, line := range wrapLines([]string{text}, width) {
				if got := ansi.StringWidth(line); got > width {
					t.Errorf("%q at width %d: row is %d cells", text, width, got)
				}
			}
		}
	}
}

// Every row is padded to the terminal width, so a row that underfills it cannot
// leave cells from the previous frame behind.
func TestLayoutFillsEveryRow(t *testing.T) {
	m := scrollModel(t, 20)
	m.transcript.add(block{kind: blockUserText, text: "hi"})
	m.transcript.add(block{kind: blockToolCall, name: "bash", text: "exit 1\nboom"})
	m.transcript.add(block{kind: blockNotice, text: "interrupted"})
	m.composer.input.SetValue("hello\nworld")

	for _, phase := range []runPhase{runIdle, runThinking, runStreaming, runTool} {
		m.run.phase = phase
		rows, _ := m.layout()
		for i, row := range rows {
			if got := ansi.StringWidth(row); got != m.width {
				t.Errorf("phase=%v row %d: width %d, want %d", phase, i, got, m.width)
			}
		}
	}
}

// The app sets no background colour, so the terminal's own shows through, and
// sets the theme's text so whatever it draws with the default pen is readable.
func TestViewSetsTerminalColours(t *testing.T) {
	m := scrollModel(t, 3)
	v := m.View()

	if v.BackgroundColor != nil {
		t.Errorf("background = %v, want nil so the terminal's own shows through", v.BackgroundColor)
	}
	if v.ForegroundColor != colText {
		t.Errorf("foreground = %v, want %v", v.ForegroundColor, colText)
	}
}

// Nothing but the user band may paint a background, so the terminal's own shows
// through the transcript, the prompt and the chrome.
func TestViewPaintsNoBaseBackground(t *testing.T) {
	m := scrollModel(t, 10)
	m.transcript.add(block{kind: blockUserText, text: "hi"})
	m.transcript.add(block{kind: blockAssistantText, text: "hello **there**\n\n`code`"})
	m.transcript.add(block{kind: blockToolCall, name: "bash", text: "false", failed: true})
	m.transcript.add(block{kind: blockNotice, text: "interrupted"})
	m.composer.input.SetValue("ask")

	if baseBg := sgrBackground(t, hexBase); strings.Contains(m.View().Content, baseBg) {
		t.Errorf("view paints the base background %s", baseBg)
	}
}

// sgrBackground is a palette hex colour as SGR background parameters, so a check
// does not depend on how a sequence groups its parameters.
func sgrBackground(t *testing.T, hex string) string {
	t.Helper()
	n, err := strconv.ParseUint(strings.TrimPrefix(hex, "#"), 16, 32)
	if err != nil {
		t.Fatalf("colour %q: %v", hex, err)
	}

	return fmt.Sprintf("48;2;%d;%d;%d", n>>16, (n>>8)&0xff, n&0xff)
}

// A tab, a carriage return and an escape sequence have no cell width, but the
// terminal acts on all three: the row they land in is drawn wider than it was
// measured, or its start is overwritten by the padding that follows the carriage
// return.
func TestDrawableTextExpandsTabsAndDropsControls(t *testing.T) {
	got := drawableText("a\tb\r\nc\x1b[2Kd\x7f")
	if want := "a    b\ncd"; got != want {
		t.Fatalf("drawableText = %q, want %q", got, want)
	}
}

func TestRowsCarryNoTabsOrCarriageReturns(t *testing.T) {
	for _, text := range []string{"a\tb", "one\r\ntwo", "col\tcol\tcol"} {
		for _, kind := range []blockKind{blockUserText, blockAssistantText, blockToolCall, blockNotice, blockNote} {
			b := block{kind: kind, text: text, name: "bash"}
			for i, row := range b.lines(20, true) {
				if plain := ansi.Strip(row); strings.ContainsAny(plain, "\t\r") {
					t.Errorf("kind %d: row %d = %q holds a tab or a carriage return", kind, i, plain)
				}
			}
		}
	}
}
