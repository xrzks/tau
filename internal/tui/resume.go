package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/xrzks/tau/internal/agent"
)

// sessionPicker is the list /resume opens in the prompt's place: the other
// sessions recorded in this directory, the most recently used first, narrowed
// to those whose first question holds what is typed.
type sessionPicker struct {
	open     bool
	sessions []agent.SessionInfo
	query    string
	sel      int
}

// openPicker lists the sessions to resume, filtered by query.
func (m *model) openPicker(query string) tea.Cmd {
	if m.opts.Sessions == nil || m.opts.Resume == nil {
		m.print(errorLine("this tau cannot resume sessions"), "")
		return nil
	}
	sessions, err := m.opts.Sessions()
	if err != nil {
		m.print(errorLine("list sessions: "+err.Error()), "")
		return nil
	}
	if len(sessions) == 0 {
		m.print(noteLine("no other session to resume in this directory"), "")
		return nil
	}
	m.picker = sessionPicker{open: true, sessions: sessions, query: query}
	m.input.Blur()

	return nil
}

// closePicker puts the prompt back.
func (m *model) closePicker() {
	m.picker = sessionPicker{}
	m.input.Focus()
}

// pickerItems are the sessions that match what is typed.
func (m *model) pickerItems() []agent.SessionInfo {
	query := strings.ToLower(strings.TrimSpace(m.picker.query))
	if query == "" {
		return m.picker.sessions
	}
	var items []agent.SessionInfo
	for _, s := range m.picker.sessions {
		if strings.Contains(strings.ToLower(s.First), query) {
			items = append(items, s)
		}
	}

	return items
}

// pickerKey routes one key while the picker is open: arrows move, enter
// resumes, esc closes, and anything else edits the filter.
func (m *model) pickerKey(msg tea.KeyPressMsg) tea.Cmd {
	items := m.pickerItems()
	switch msg.String() {
	case "up", "ctrl+p":
		if len(items) > 0 {
			m.picker.sel = (clamp(m.picker.sel, 0, len(items)-1) - 1 + len(items)) % len(items)
		}
	case "down", "ctrl+n", "tab":
		if len(items) > 0 {
			m.picker.sel = (clamp(m.picker.sel, 0, len(items)-1) + 1) % len(items)
		}
	case "enter":
		if len(items) == 0 {
			return nil
		}
		chosen := items[clamp(m.picker.sel, 0, len(items)-1)]
		m.closePicker()
		return m.resume(chosen)
	case "esc", "ctrl+c":
		m.closePicker()
	case "backspace":
		if q := []rune(m.picker.query); len(q) > 0 {
			m.picker.query = string(q[:len(q)-1])
			m.picker.sel = 0
		}
	default:
		if msg.Text != "" {
			m.picker.query += msg.Text
			m.picker.sel = 0
		}
	}

	return nil
}

// resume switches to the chosen session: a fresh agent on its conversation,
// the screen cleared of the old one and its last exchange printed, as -c does.
func (m *model) resume(s agent.SessionInfo) tea.Cmd {
	r, err := m.opts.Resume(s.Path)
	if err != nil {
		m.print(errorLine("not resumed "+s.ID()+": "+err.Error()), "")
		return nil
	}
	m.agent = r.NewAgent(m.events.push, m.asker)
	// The thinking level is the prompt's, not the one tau started with.
	m.agent.SetReasoningEffort(m.effort)
	m.opts.History = r.History
	m.opts.Changes = r.Changes
	m.report = ""
	m.log = transcript{}
	m.inCalls = false
	m.print(noteLine("resumed session " + s.ID()))
	if q, a := lastExchange(r.History); q != "" {
		m.printQuestion(q)
		m.printAnswer(a)
	}

	return nil
}

// pickerView is the picker drawn in the prompt's place: a header, the
// sessions, and the filter being typed.
func (m *model) pickerView() string {
	items := m.pickerItems()
	pad := strings.Repeat(" ", gutter)
	head := pad + styleAskLabel.Render("resume a session") +
		styleIndicator.Render(fmt.Sprintf(" · %d in this directory", len(m.picker.sessions)))
	lines := []string{ansi.Truncate(head, max(1, m.width), "…")}

	if len(items) == 0 {
		lines = append(lines, pad+styleIndicator.Render("  no session matches"))
	} else {
		now := time.Now()
		rows := make([]menuRow, len(items))
		for i, s := range items {
			first, _, _ := strings.Cut(strings.TrimSpace(s.First), "\n")
			rows[i] = menuRow{
				name:        age(now, s.Modified),
				tag:         fmt.Sprintf("%d %s", s.Questions, plural(s.Questions, "question", "questions")),
				description: printable(first),
			}
		}
		for _, line := range strings.Split(menuView(rows, m.picker.sel, max(1, m.width-gutter)), "\n") {
			lines = append(lines, pad+line)
		}
	}

	filter := pad + styleQuestionMark.Render("› ") + styleQuestion.Render(printable(m.picker.query))
	hint := styleIndicator.Render("  type to filter · ↑↓ pick · enter resume · esc close")
	lines = append(lines, ansi.Truncate(filter+hint, max(1, m.width), "…"))

	return strings.Join(lines, "\n")
}

// age is how long ago t was, in the picker's few words.
func age(now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 48*time.Hour:
		return "yesterday"
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%d days ago", int(d.Hours()/24))
	}

	return t.Format("Jan 2")
}
