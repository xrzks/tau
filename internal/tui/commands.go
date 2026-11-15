package tui

import (
	"strings"
	"unicode"

	"github.com/xrzks/tau/internal/catalog"
)

// commandMenu completes the /name a prompt starts with: the built-ins, then
// the user's commands and skills.
type commandMenu struct {
	// sel is the highlighted row.
	sel int
	// dismissed hides the menu until the prompt is edited.
	dismissed string
}

// commandItems is what the menu offers for the prompt as typed: the names that
// start with it, then the ones that contain it. The menu is open only while
// the prompt is a single slash word.
func (m *model) commandItems() []catalog.Entry {
	value := m.input.Value()
	query, ok := strings.CutPrefix(value, "/")
	if !ok || value == m.commands.dismissed || strings.ContainsFunc(value, unicode.IsSpace) {
		return nil
	}
	var prefix, inside []catalog.Entry
	for _, e := range m.commandEntries() {
		switch {
		case strings.HasPrefix(e.Name, query):
			prefix = append(prefix, e)
		case strings.Contains(e.Name, query):
			inside = append(inside, e)
		}
	}

	return append(prefix, inside...)
}

// commandKey handles a key the menu claims, and reports whether it did.
func (m *model) commandKey(key string) bool {
	items := m.commandItems()
	if len(items) == 0 {
		return false
	}
	sel := clamp(m.commands.sel, 0, len(items)-1)
	switch key {
	case "up", "ctrl+p":
		m.commands.sel = (sel - 1 + len(items)) % len(items)
	case "down", "ctrl+n":
		m.commands.sel = (sel + 1) % len(items)
	case "tab", "enter":
		name := "/" + items[sel].Name
		// Enter runs the prompt once it already reads as the choice.
		if key == "enter" && m.input.Value() == name {
			return false
		}
		// The space closes the menu and leaves the cursor where the arguments
		// go.
		m.input.SetValue(name + " ")
		m.commands.sel = 0
	case "esc":
		m.commands.dismissed = m.input.Value()
	default:
		return false
	}

	return true
}

// commandView is the menu drawn under the prompt.
func (m *model) commandView() string {
	items := m.commandItems()
	if len(items) == 0 {
		return ""
	}
	rows := make([]menuRow, len(items))
	for i, e := range items {
		rows[i] = menuRow{name: "/" + e.Name, description: e.Description}
		// A skill runs like a command but the model may also pick it on its
		// own, so the menu says which is which.
		if e.Kind == catalog.Skill {
			rows[i].tag = "skill"
		}
	}

	return menuView(rows, m.commands.sel, m.width)
}
