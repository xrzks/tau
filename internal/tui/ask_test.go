package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/xrzks/tau/internal/tool"
)

// askModel is a model mid-run with a form open, which is the state the input
// area is in while the ask tool waits.
func askModel(t *testing.T, width int, questions ...tool.Question) (*model, chan askReply) {
	t.Helper()

	m := newModel(t.Context(), "test-model")
	m.width, m.height = width, 40
	reply := make(chan askReply, 1)
	m.startAsk(askMsg{questions: questions, reply: reply})

	return m, reply
}

// settle pumps the messages a form dispatches to itself until the form asks for
// nothing more. A cursor blink is a sleep, so a command that does not answer
// promptly is dropped rather than waited on.
func settle(t *testing.T, m *model, msg tea.Msg) {
	t.Helper()

	for range 20 {
		var cmd tea.Cmd
		msg, cmd = pumpOne(m, msg)
		if cmd == nil {
			return
		}
		if msg = runCmd(cmd); msg == nil {
			return
		}
	}
	t.Fatal("form did not settle")
}

func pumpOne(m *model, msg tea.Msg) (tea.Msg, tea.Cmd) {
	if msg == nil {
		return nil, nil
	}
	_, cmd := m.Update(msg)

	return msg, cmd
}

func runCmd(cmd tea.Cmd) tea.Msg {
	if cmd == nil {
		return nil
	}

	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()

	select {
	case msg := <-done:
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, c := range batch {
				if m := runCmd(c); m != nil {
					return m
				}
			}

			return nil
		}

		return msg
	case <-time.After(50 * time.Millisecond):
		return nil
	}
}

func typeKey(s string) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: pressCode(s), Text: pressText(s)}
}

func pressCode(s string) rune {
	switch s {
	case "enter":
		return tea.KeyEnter
	case "tab":
		return tea.KeyTab
	case "esc":
		return tea.KeyEsc
	case "space":
		return tea.KeySpace
	}

	return []rune(s)[0]
}

func pressText(s string) string {
	switch s {
	case "enter", "tab", "esc":
		return ""
	case "space":
		return " "
	}

	return s
}

func TestAskFormFitsTheInputArea(t *testing.T) {
	questions := []tool.Question{
		{ID: "scope", Question: "Which scope should this change cover?", Type: "single",
			Options:     []string{"internal/tool only", "internal/tool and internal/agent", "the whole module"},
			Description: "Everything under internal/ keeps its current contract."},
		{ID: "extras", Question: "Which extras do you want in the same change?", Type: "multi",
			Options: []string{"read", "write", "edit", "bash", "search", "fetch"}},
		{ID: "notes", Question: "Anything else tau should keep in mind?", Type: "text"},
		{ID: "proceed", Question: "Apply the change now?", Type: "confirm"},
	}

	m, _ := askModel(t, 60, questions...)
	for _, line := range m.inputLines() {
		if got := len([]rune(line)); got > 60 && !strings.Contains(line, "\x1b") {
			t.Errorf("row wider than the terminal: %q", line)
		}
	}

	if m.askProgress() != "Question 1 of 4" {
		t.Errorf("progress = %q, want %q", m.askProgress(), "Question 1 of 4")
	}

	rows, _ := m.layout()
	if len(rows) > m.height {
		t.Errorf("layout drew %d rows into %d", len(rows), m.height)
	}
}

// huh blocks a text area's cursor by reversing the cell's colour, which it
// takes from the theme cursor style's background. A style that sets only the
// foreground leaves the block in the band's own colour, where it cannot be
// seen — the text page then reads as an input nothing is typing into.
func TestAskTextCursorShows(t *testing.T) {
	m, _ := askModel(t, 60, tool.Question{ID: "notes", Question: "Notes?", Type: "text"})
	settle(t, m, nil)

	want := lipgloss.NewStyle().Reverse(true).Foreground(colIris).Render(" ")
	if rows := strings.Join(m.inputLines(), "\n"); !strings.Contains(rows, want) {
		t.Error("the text field draws no cursor")
	}
}

func TestAskAnswers(t *testing.T) {
	questions := []tool.Question{
		{ID: "scope", Question: "Scope?", Type: "single", Options: []string{"tool", "tui"}},
		{ID: "extras", Question: "Extras?", Type: "multi", Options: []string{"read", "bash"}, AllowOther: true},
		{ID: "notes", Question: "Notes?", Type: "text"},
		{ID: "proceed", Question: "Proceed?", Type: "confirm"},
		{ID: "other", Question: "Where?", Type: "single", Options: []string{"a", "b"}, AllowOther: true},
	}

	m, _ := askModel(t, 60, questions...)
	m.ask.single[0] = "tui"
	m.ask.multi[1] = []string{"read", tool.AskOtherKey}
	m.ask.other[1] = "  fetch  "
	m.ask.text[2] = "keep the 120s timeout\nand the budget"
	m.ask.confirm[3] = true
	m.ask.single[4] = tool.AskOtherKey
	m.ask.other[4] = "somewhere else"

	want := strings.Join([]string{
		"- scope: tui",
		"- extras: read, fetch",
		"- notes: keep the 120s timeout",
		"  and the budget",
		"- proceed: yes",
		"- other: somewhere else",
	}, "\n")
	if got := m.answerText(); got != want {
		t.Errorf("answerText() =\n%s\nwant\n%s", got, want)
	}
}

func TestAskConfirmSubmitsOnEnter(t *testing.T) {
	m, reply := askModel(t, 60, tool.Question{ID: "proceed", Question: "Apply?", Type: "confirm"})
	settle(t, m, typeKey("y"))

	select {
	case r := <-reply:
		if r.err != nil {
			t.Fatalf("reply err = %v", r.err)
		}
		if r.text != "- proceed: yes" {
			t.Errorf("reply = %q", r.text)
		}
	default:
		t.Fatal("no answer was sent")
	}

	if m.askForm != nil {
		t.Error("form still open after submitting")
	}
}

// shift+tab steps back a page. The prompt's thinking-level cycle used to own
// the key, and the form only sees it because it is bound to ctrl+t now.
func TestAskShiftTabGoesBack(t *testing.T) {
	m, _ := askModel(t, 60,
		tool.Question{ID: "a", Question: "A?", Type: "single", Options: []string{"x", "y"}},
		tool.Question{ID: "b", Question: "B?", Type: "single", Options: []string{"x", "y"}},
	)
	settle(t, m, nil)
	settle(t, m, typeKey("tab"))

	if got := m.askProgress(); got != "Question 2 of 2" {
		t.Fatalf("progress after tab = %q, want the second question", got)
	}

	settle(t, m, tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})

	if got := m.askProgress(); got != "Question 1 of 2" {
		t.Errorf("progress after shift+tab = %q, want the first question", got)
	}
}

func TestAskEscDismisses(t *testing.T) {
	m, reply := askModel(t, 60, tool.Question{ID: "proceed", Question: "Apply?", Type: "confirm"})
	m.Update(typeKey("esc"))

	select {
	case r := <-reply:
		if r.err != tool.ErrDismissed {
			t.Errorf("reply err = %v, want ErrDismissed", r.err)
		}
	default:
		t.Fatal("esc sent no reply")
	}
}
