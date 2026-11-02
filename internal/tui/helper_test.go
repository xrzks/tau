package tui

import (
	"context"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// newTestModel returns a model sized to a terminal and ready for keystrokes.
func newTestModel(t *testing.T) *model {
	t.Helper()

	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})

	return m
}
