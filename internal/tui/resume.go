package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/xrzks/tau/internal/agent"
)

// resumeCommand handles /resume: a bare /resume opens the session picker, and
// an id switches to that session at once.
func (m *model) resumeCommand(sub, args string) {
	if sub != "" {
		m.transcript.add(block{kind: blockNote, text: "usage: /resume [id]"})
		return
	}
	if args != "" {
		m.resumeSession(args)
		return
	}
	m.openPicker()
}

// openPicker reads the sessions of this directory and shows them full screen.
// The list is read once per opening, so the picker never rescans while the
// user filters it, and reopening it finds what was written since.
func (m *model) openPicker() {
	if m.sessions == nil {
		m.transcript.add(block{kind: blockNote, text: "sessions are unavailable"})
		return
	}
	list, err := m.sessions()
	if err != nil {
		m.transcript.add(block{kind: blockNotice, text: "sessions: " + err.Error()})
		return
	}
	if len(list) == 0 {
		m.transcript.add(block{kind: blockNote, text: "no other sessions in this directory"})
		return
	}
	m.picker = resumePicker{open: true, sessions: list}
}

// resumeSession switches to another transcript and redraws it. The transcript
// replaces the one on screen, so the conversation shown is the one the model
// now carries.
func (m *model) resumeSession(id string) {
	if m.busy() {
		return
	}
	if m.resume == nil {
		m.transcript.add(block{kind: blockNotice, text: "sessions are unavailable"})
		return
	}
	replay, notices, err := m.resume(id)
	if err != nil {
		m.transcript.add(block{kind: blockNotice, text: "resume: " + err.Error()})
		return
	}

	// A result pane open on the old conversation would outlive it.
	m.hideOutput()
	m.agent = m.newAgent()
	if replay.Effort != "" {
		m.thinking = replay.Effort
	}
	m.usage = replay.Usage
	m.transcript.reset()
	m.restore(replay.History)
	for _, notice := range notices {
		m.transcript.add(block{kind: blockNote, text: notice})
	}
	m.vp.GotoBottom()
}

// resumePicker is the screen /resume opens: every session of this directory,
// the most recently active first, narrowed by a search / starts.
type resumePicker struct {
	open     bool
	sessions []agent.SessionSummary
	filter   string
	// searching means keys type into the filter; otherwise they navigate, so j
	// and k move rather than search for those letters.
	searching bool
	// sel indexes the filtered list; top is the first entry drawn, kept so the
	// list scrolls only when the highlight leaves the screen.
	sel int
	top int
}

// matches is the sessions whose prompt or id contains every word of the
// filter, ignoring case.
func (p *resumePicker) matches() []agent.SessionSummary {
	words := strings.Fields(strings.ToLower(p.filter))
	if len(words) == 0 {
		return p.sessions
	}
	var out []agent.SessionSummary
	for _, s := range p.sessions {
		hay := strings.ToLower(s.First + " " + s.Sid)
		keep := true
		for _, w := range words {
			if !strings.Contains(hay, w) {
				keep = false
				break
			}
		}
		if keep {
			out = append(out, s)
		}
	}

	return out
}

// move shifts the highlight by delta, stopping at both ends: a long list that
// wraps would hide where it begins.
func (p *resumePicker) move(delta int) {
	p.sel = clamp(p.sel+delta, 0, max(0, len(p.matches())-1))
}

// setFilter narrows the list and starts it again from the top.
func (p *resumePicker) setFilter(filter string) {
	p.filter = filter
	p.sel, p.top = 0, 0
}

// pickerKey handles every key while the picker is open. Only ctrl+c is left to
// the rest of the program, so quitting works from here too.
func (m *model) pickerKey(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	p := &m.picker
	if msg.String() == "ctrl+c" {
		return nil, false
	}
	if p.moveKey(msg.String(), m.pickerVisible()) {
		return nil, true
	}
	if p.searching {
		p.searchKey(msg)
		return nil, true
	}

	switch msg.String() {
	case "esc":
		// A filter left in place is cleared before the picker closes, so esc
		// always steps back one level.
		if p.filter != "" {
			p.setFilter("")
			return nil, true
		}
		m.picker = resumePicker{}
	case "enter":
		matches := p.matches()
		if len(matches) == 0 {
			return nil, true
		}
		id := matches[clamp(p.sel, 0, len(matches)-1)].Sid
		m.picker = resumePicker{}
		m.resumeSession(id)
	case "/":
		p.searching = true
	case "k":
		p.move(-1)
	case "j":
		p.move(1)
	case "g":
		p.move(-len(p.sessions))
	case "G":
		p.move(len(p.sessions))
	}

	return nil, true
}

// moveKey applies the keys that move the highlight in either mode, and reports
// whether key was one.
func (p *resumePicker) moveKey(key string, page int) bool {
	switch key {
	case "up", "ctrl+p":
		p.move(-1)
	case "down", "ctrl+n":
		p.move(1)
	case "pgup":
		p.move(-max(1, page))
	case "pgdown":
		p.move(max(1, page))
	case "home":
		p.move(-len(p.sessions))
	case "end":
		p.move(len(p.sessions))
	default:
		return false
	}

	return true
}

// searchKey edits the filter. Enter keeps it and goes back to the list, where
// j and k move through what it matched; esc drops it.
func (p *resumePicker) searchKey(msg tea.KeyPressMsg) {
	switch msg.String() {
	case "enter":
		p.searching = false
	case "esc":
		p.searching = false
		p.setFilter("")
	case "backspace":
		r := []rune(p.filter)
		if len(r) == 0 {
			// Deleting past the slash leaves the search, as in a pager.
			p.searching = false
			return
		}
		p.setFilter(string(r[:len(r)-1]))
	case "ctrl+u", "ctrl+w":
		p.setFilter("")
	default:
		if msg.Text != "" && msg.Mod&^tea.ModShift == 0 {
			p.setFilter(p.filter + msg.Text)
		}
	}
}

// pickerHeader is the rows above the list: the title rule, a blank row, the
// filter and another blank row.
const (
	pickerHeader = 4
	// pickerEntry is the rows one session takes: its prompt, its details and
	// the gap before the next.
	pickerEntry = 3
)

// pickerVisible is how many sessions fit on screen at once.
func (m *model) pickerVisible() int {
	rows := m.height - pickerHeader
	// The last entry needs no gap below it.
	return max(1, (rows+1)/pickerEntry)
}

// pickerRows draws the picker over the whole screen and returns where the
// cursor sits in the filter.
func (m *model) pickerRows(now time.Time) ([]string, *tea.Cursor) {
	p := &m.picker
	width := max(1, m.width)
	matches := p.matches()
	p.sel = clamp(p.sel, 0, max(0, len(matches)-1))
	visible := m.pickerVisible()
	switch {
	case p.sel < p.top:
		p.top = p.sel
	case p.sel >= p.top+visible:
		p.top = p.sel - visible + 1
	}
	p.top = clamp(p.top, 0, max(0, len(matches)-visible))

	count := fmt.Sprintf("%d of %d", len(matches), len(p.sessions))
	if len(matches) == len(p.sessions) {
		count = plural(len(p.sessions), "session")
	}
	rows := make([]string, 0, m.height)
	rows = append(rows, ruleWithLabel(width, styleAskLabel.Render("resume a session")+styleCompletionDesc.Render(" · "+count)))
	rows = append(rows, padLine("", width))

	const prompt = "  / "
	var cursor *tea.Cursor
	switch {
	case p.searching:
		rows = append(rows, padLine(styleCompletionMark.Render(prompt)+styleBody.Render(p.filter), width))
		cursor = tea.NewCursor(min(width-1, len(prompt)+ansi.StringWidth(p.filter)), len(rows)-1)
	case p.filter != "":
		rows = append(rows, padLine(styleCompletionDesc.Render(prompt)+styleNoteText.Render(p.filter), width))
	default:
		rows = append(rows, padLine(styleCompletionDesc.Render(prompt+"to search"), width))
	}
	rows = append(rows, padLine("", width))

	listH := max(0, m.height-pickerHeader)
	list := make([]string, 0, listH)
	if len(matches) == 0 {
		list = append(list, padLine(styleCompletionDesc.Render("  no session matches"), width))
	}
	for i := p.top; i < len(matches) && i < p.top+visible; i++ {
		if i > p.top {
			list = append(list, padLine("", width))
		}
		list = append(list, pickerEntryLines(matches[i], i == p.sel, width, now)...)
	}
	for len(list) < listH {
		list = append(list, padLine("", width))
	}
	rows = append(rows, list[:listH]...)

	if len(rows) > m.height {
		rows = rows[:max(0, m.height)]
	}
	if cursor != nil && cursor.Y >= len(rows) {
		cursor = nil
	}

	return rows, cursor
}

// pickerEntryLines draws one session as two rows: the prompt that opened its
// context with when it was last active, then how much it holds and its id.
func pickerEntryLines(s agent.SessionSummary, selected bool, width int, now time.Time) []string {
	mark := "  "
	title, when, detail := styleCompletionName, styleCompletionDesc, styleCompletionDesc
	if selected {
		mark = styleCompletionMark.Render("▌ ")
		title = styleBody.Bold(true)
		when = styleStatusModel
		detail = styleNoteText
	}

	first := s.First
	if first == "" {
		first = "(no prompt since /new)"
	}
	age := relativeTime(s.Updated, now)
	room := max(1, width-ansi.StringWidth(mark)-ansi.StringWidth(age)-2)
	head := mark + title.Render(ansi.Truncate(first, room, "…"))
	if age != "" {
		head = joinStatus(width, head, when.Render(age))
	}

	info := s.Sid
	if s.Prompts > 0 {
		info = plural(s.Prompts, "prompt") + " · " + info
	}

	return []string{
		padLine(head, width),
		padLine(mark+detail.Render(ansi.Truncate(info, max(1, width-2), "…")), width),
	}
}

// relativeTime says how long ago t was in the few words a list row can spare,
// and falls back to the date once that reads better than a count of days.
func relativeTime(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d/time.Hour))
	case d < 48*time.Hour:
		return "yesterday"
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d/(24*time.Hour)))
	}
	t = t.In(now.Location())
	if t.Year() == now.Year() {
		return t.Format("Jan 2")
	}

	return t.Format("Jan 2 2006")
}

// plural counts n things, adding an s for any number but one.
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}

	return fmt.Sprintf("%d %ss", n, noun)
}
