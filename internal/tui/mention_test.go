package tui

import "testing"

func TestBareAtOffersEveryFile(t *testing.T) {
	m := testModel(t)
	m.input.SetValue("@")
	m.mentions.files = []string{"README.md", "go.mod"}

	if got := m.mentionItems(); len(got) != 2 {
		t.Fatalf("items for a bare @ = %q, want every file", got)
	}
	if !m.mentionKey("esc") {
		t.Fatal("esc did not dismiss the menu")
	}
	if got := m.mentionItems(); got != nil {
		t.Fatalf("items after esc = %q, want none", got)
	}
}
