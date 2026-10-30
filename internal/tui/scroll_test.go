package tui

import (
	"context"
	"strings"
	"testing"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
)

func scrollModel(t *testing.T, lines int) *model {
	t.Helper()

	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	m.transcript.blocks = []block{{kind: blockAssistantText, text: strings.Repeat("line\n", lines-1) + "line"}}

	return m
}

func resize(m *model, height int) {
	m.Update(tea.WindowSizeMsg{Width: m.width, Height: height})
}

func press(m *model, key tea.Key) bool {
	_, handled := m.handleKey(tea.KeyPressMsg(key))

	return handled
}

func pgUp() tea.Key   { return tea.Key{Code: tea.KeyPgUp} }
func pgDown() tea.Key { return tea.Key{Code: tea.KeyPgDown} }
func ctrlD() tea.Key  { return tea.Key{Code: 'd', Mod: tea.ModCtrl} }
func ctrlU() tea.Key  { return tea.Key{Code: 'u', Mod: tea.ModCtrl} }

func TestScrollKeysMoveAndClamp(t *testing.T) {
	m := scrollModel(t, 200)
	m.layout()

	if !m.vp.AtBottom() {
		t.Fatal("a fresh transcript should start at the tail")
	}

	if !press(m, pgUp()) {
		t.Fatal("pgup was not handled")
	}
	if m.vp.AtBottom() {
		t.Fatal("pgup did not scroll away from the tail")
	}

	for i := 0; i < 100; i++ {
		press(m, pgUp())
	}
	if !m.vp.AtTop() {
		t.Fatalf("offset = %d, want a clamp at the top", m.vp.YOffset())
	}

	for i := 0; i < 100; i++ {
		press(m, pgDown())
	}
	if !m.vp.AtBottom() {
		t.Fatalf("offset = %d, want a clamp at the tail", m.vp.YOffset())
	}
}

func TestHalfPageKeys(t *testing.T) {
	m := scrollModel(t, 200)
	m.layout()
	for i := 0; i < 100; i++ {
		press(m, pgUp())
	}

	if !press(m, ctrlD()) {
		t.Fatal("ctrl+d was not handled")
	}
	if got, want := m.vp.YOffset(), m.vp.Height()/2; got != want {
		t.Fatalf("offset = %d after ctrl+d, want half a page (%d)", got, want)
	}

	press(m, ctrlU())
	if !m.vp.AtTop() {
		t.Fatalf("offset = %d, want ctrl+u back at the top", m.vp.YOffset())
	}
}

// cmd+backspace reaches tau as ctrl+u on macOS terminals. With text in the
// prompt it must edit the line instead of scrolling the transcript.
func TestEditKeysBeatScrollingWhileTyping(t *testing.T) {
	m := scrollModel(t, 200)
	m.layout()
	for i := 0; i < 100; i++ {
		press(m, pgUp())
	}
	offset := m.vp.YOffset()

	m.composer.input.SetValue("delete this line")
	m.Update(tea.KeyPressMsg(ctrlU()))
	if got := m.composer.input.Value(); got != "" {
		t.Fatalf("value = %q, want ctrl+u to kill the line", got)
	}
	if got := m.vp.YOffset(); got != offset {
		t.Fatalf("offset = %d, want the view left at %d", got, offset)
	}

	m.composer.input.SetValue("abc")
	m.composer.input.SetCursorColumn(0)
	m.Update(tea.KeyPressMsg(ctrlD()))
	if got := m.composer.input.Value(); got != "bc" {
		t.Fatalf("value = %q, want ctrl+d to delete forward", got)
	}
	if got := m.vp.YOffset(); got != offset {
		t.Fatalf("offset = %d, want the view left at %d", got, offset)
	}
}

// The prompt has to receive d, u, f, b, space and j/k, so the viewport must not
// bind them.
func TestScrollLettersStayWithThePrompt(t *testing.T) {
	m := scrollModel(t, 200)
	m.layout()

	for _, r := range []rune("dufbjk h") {
		key := tea.Key{Code: r, Text: string(r)}
		if press(m, key) {
			t.Fatalf("%q was consumed instead of reaching the prompt", string(r))
		}
	}
}

func TestTailFollowsNewOutput(t *testing.T) {
	m := scrollModel(t, 200)
	m.layout()

	m.transcript.add(block{kind: blockAssistantText, text: "more output"})
	m.layout()
	if !m.vp.AtBottom() {
		t.Fatal("new output did not follow the tail")
	}

	// Once the user scrolls away, growing the transcript must not move the view.
	for i := 0; i < 3; i++ {
		press(m, pgUp())
	}
	off := m.vp.YOffset()

	m.transcript.add(block{kind: blockAssistantText, text: "even more"})
	m.layout()
	if got := m.vp.YOffset(); got != off {
		t.Fatalf("offset = %d after growth, want it to stay at %d", got, off)
	}
}

func TestResizeKeepsOffsetInRange(t *testing.T) {
	m := scrollModel(t, 200)
	m.layout()
	for i := 0; i < 5; i++ {
		press(m, pgUp())
	}

	for _, height := range []int{20, 6, 10} {
		resize(m, height)
		rows, _ := m.layout()
		if len(rows) != m.height {
			t.Fatalf("height %d: rows = %d", height, len(rows))
		}
		lines, _ := m.renderLines()
		if off := m.vp.YOffset(); off < 0 || off > m.vp.Height()+len(lines) {
			t.Fatalf("height %d: offset = %d out of range", height, off)
		}
	}
}

func TestLayoutFitsMultiLineInput(t *testing.T) {
	m := scrollModel(t, 200)
	for _, value := range []string{"", "one", "one\ntwo\nthree\nfour"} {
		m.composer.input.SetValue(value)
		if rows, _ := m.layout(); len(rows) != m.height {
			t.Errorf("input %q: rows = %d, want %d", value, len(rows), m.height)
		}
	}
}

func TestRenderFollowsGrowthAndWidth(t *testing.T) {
	m := scrollModel(t, 3)
	lines, _ := m.renderLines()
	if got, want := len(lines), 3; got != want {
		t.Fatalf("lines = %d, want %d", got, want)
	}

	m.transcript.appendText("\nmore")
	lines, _ = m.renderLines()
	if got, want := len(lines), 4; got != want {
		t.Fatalf("after growth: lines = %d, want %d", got, want)
	}

	m.transcript.appendText(strings.Repeat("x", 100))
	m.width = 20
	lines, _ = m.renderLines()
	if got := len(lines); got < 5 {
		t.Fatalf("after narrowing: lines = %d, want the long line wrapped", got)
	}
}

// A terminal shorter than the prompt plus the chrome is clipped, never
// scrolled: the alt screen has no scrollback to lose.
func TestTinyTerminalFillsItsHeight(t *testing.T) {
	m := scrollModel(t, 200)
	m.composer.input.SetValue("a\nb\nc\nd\ne\nf\ng")

	for _, height := range []int{9, 6, 3} {
		resize(m, height)
		if rows, _ := m.layout(); len(rows) != height {
			t.Fatalf("height %d: rows = %d", height, len(rows))
		}
	}
}

// tau never offers horizontal scrolling: nothing may pan a viewport sideways,
// not a tilted wheel, not the horizontal component of a trackpad gesture, not
// an arrow key. Only the vertical offsets move.
func TestViewportsNeverScrollHorizontally(t *testing.T) {
	wide := []string{strings.Repeat("x", 60)}

	// A stock viewport does pan, which is what makes the cases below a
	// regression test rather than a description of the library.
	stock := viewport.New()
	stock.SetWidth(20)
	stock.SetHeight(4)
	stock.SetContentLines(wide)
	stock, _ = stock.Update(tea.MouseWheelMsg{Button: tea.MouseWheelRight})
	if stock.XOffset() == 0 {
		t.Fatal("a stock viewport no longer scrolls horizontally")
	}

	for _, msg := range []tea.Msg{
		tea.MouseWheelMsg{Button: tea.MouseWheelRight},
		tea.MouseWheelMsg{Button: tea.MouseWheelLeft},
		tea.MouseWheelMsg{Button: tea.MouseWheelDown, Mod: tea.ModShift},
		tea.MouseWheelMsg{Button: tea.MouseWheelUp, Mod: tea.ModShift},
		tea.KeyPressMsg(tea.Key{Code: tea.KeyRight}),
		tea.KeyPressMsg(tea.Key{Code: tea.KeyLeft}),
	} {
		vp := newViewport()
		vp.SetWidth(20)
		vp.SetHeight(4)
		vp.SetContentLines(wide)
		vp, _ = vp.Update(msg)

		if got := vp.XOffset(); got != 0 {
			t.Errorf("%v panned the viewport to %d cells", msg, got)
		}
	}
}
