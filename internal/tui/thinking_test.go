package tui

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func shiftTab() tea.Key {
	return tea.Key{Code: tea.KeyTab, Mod: tea.ModShift}
}

func TestShiftTabCyclesThinkingLevel(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.thinking = "low"
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 10})

	for _, want := range []string{"high", "max", "low"} {
		m.Update(tea.KeyPressMsg(shiftTab()))
		if m.thinking != want {
			t.Fatalf("thinking = %q, want %q", m.thinking, want)
		}
		if got := ansi.Strip(m.statusLine()); !strings.HasSuffix(got, "test  "+want) {
			t.Fatalf("status line = %q, want the level right of the model", got)
		}
	}
}

func TestShiftTabIsIgnoredDuringARun(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.thinking = "low"
	m.runPhase = runThinking

	m.Update(tea.KeyPressMsg(shiftTab()))

	if m.thinking != "low" {
		t.Fatalf("thinking = %q, want a live run to keep its level", m.thinking)
	}
}
