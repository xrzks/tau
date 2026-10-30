package tui

import (
	"context"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/xrzks/tau/internal/tool"
)

func ctrlR() tea.Key { return tea.Key{Code: 'r', Mod: tea.ModCtrl} }

func TestCtrlRTogglesReadOnly(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	m.mode = &tool.Mode{}

	if !press(m, ctrlR()) {
		t.Fatal("ctrl+r was not handled")
	}
	if !m.readOnly() {
		t.Fatal("read-only mode is off after ctrl+r")
	}

	press(m, ctrlR())
	if m.readOnly() {
		t.Fatal("read-only mode is on after a second ctrl+r")
	}
	if len(m.transcript.blocks) != 0 {
		t.Fatalf("blocks = %+v, want no notices while the mode can be flipped", m.transcript.blocks)
	}
}

func TestCtrlRWithoutASandboxExplains(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})

	press(m, ctrlR())

	if m.readOnly() {
		t.Fatal("read-only mode is on without a sandbox")
	}
	if len(m.transcript.blocks) != 1 || m.transcript.blocks[0].kind != blockNotice {
		t.Fatalf("blocks = %+v, want one notice", m.transcript.blocks)
	}
}
