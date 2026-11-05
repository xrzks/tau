package tui

import (
	"context"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/xrzks/tau/internal/testutil"
)

// newTestModel returns a model sized to a terminal and ready for keystrokes.
func newTestModel(t *testing.T) *model {
	t.Helper()

	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})

	return m
}

// golden compares rendered output with one file per case, so a deliberate
// change is a fixture update rather than a string literal in each test.
func golden(t *testing.T, name, got string) {
	t.Helper()
	testutil.Golden(t, filepath.Join("testdata", "render", name+".golden"), []byte(got))
}
