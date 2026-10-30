package tui

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestTranscriptIsBounded(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})

	for i := 0; i < maxBlocks+10; i++ {
		m.transcript.add(block{kind: blockNotice, text: "x"})
	}

	if got := len(m.transcript.blocks); got != maxBlocks {
		t.Fatalf("blocks = %d, want the transcript capped at %d", got, maxBlocks)
	}
}

func TestBlocksAreSpacedExceptToolCalls(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	m.transcript.add(block{kind: blockAssistantText, text: "before"})
	m.transcript.add(block{kind: blockToolCall, name: "read", text: "a.go"})
	m.transcript.add(block{kind: blockToolCall, name: "grep", text: "tau"})
	m.transcript.add(block{kind: blockAssistantText, text: "after"})

	lines, _ := m.renderLines()
	var got []string
	for _, line := range lines {
		got = append(got, ansi.Strip(line))
	}

	want := []string{"before", "", "· read a.go", "· grep tau", "", "after"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("lines = %q, want %q", got, want)
	}
}

func TestUserMessageSpacedLikeOtherBlocks(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	m.transcript.add(block{kind: blockAssistantText, text: "before"})
	m.transcript.add(block{kind: blockUserText, text: "question"})
	m.transcript.add(block{kind: blockAssistantText, text: "answer"})

	lines, _ := m.renderLines()
	var got []string
	for _, line := range lines {
		got = append(got, strings.TrimRight(ansi.Strip(line), " "))
	}

	want := []string{"before", "", "", " question", "", "", "answer"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("lines = %q, want %q", got, want)
	}
}

func TestUserMessageKeepsInnerBlankLines(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 10})
	m.transcript.add(block{kind: blockUserText, text: "first\n\n  \nsecond\n\n"})

	lines, _ := m.renderLines()
	var got []string
	for _, line := range lines {
		got = append(got, strings.TrimRight(ansi.Strip(line), " "))
	}

	want := []string{"", " first", "", "", " second", ""}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("lines = %q, want %q", got, want)
	}
}

func TestUserMessageFillsItsRow(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 10})
	m.transcript.add(block{kind: blockUserText, text: "question"})
	m.transcript.add(block{kind: blockAssistantText, text: "answer"})

	lines, _ := m.renderLines()
	for i, line := range lines[:3] {
		if got := ansi.StringWidth(line); got != 40 {
			t.Fatalf("user block line %d width = %d, want the full 40 so the band spans the row", i, got)
		}
	}
	if got := ansi.StringWidth(lines[4]); got != len("answer") {
		t.Fatalf("assistant line width = %d, want it left unpadded", got)
	}
	if got := len(lines); got != 5 {
		t.Fatalf("lines = %d, want 3 padded user lines, a gap and the answer", got)
	}
}
