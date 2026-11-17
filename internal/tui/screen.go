package tui

import (
	"fmt"
	"image/color"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// gutter is the blank columns kept on either side of the transcript.
const gutter = 2

// wheelRows is how far one notch of the mouse wheel scrolls.
const wheelRows = 1

// entry is one block of the transcript. It is laid out again whenever the
// width changes, so a resize reflows the answers instead of cutting them.
type entry struct {
	render func(width int) []string
	width  int
	lines  []string
}

func (e *entry) layout(width int) []string {
	if e.lines == nil || e.width != width {
		e.lines, e.width = e.render(width), width
	}

	return e.lines
}

// transcript is the conversation as the screen shows it, and where the view
// over it is scrolled to.
type transcript struct {
	entries []*entry
	// top is the first row shown while scrolled is set: the user has moved
	// away from the end, so new rows do not pull the view down.
	top      int
	scrolled bool
}

func (t *transcript) add(render func(width int) []string) {
	t.entries = append(t.entries, &entry{render: render})
}

// rows lays every entry out at width.
func (t *transcript) rows(width int) []string {
	var rows []string
	for _, e := range t.entries {
		rows = append(rows, e.layout(width)...)
	}

	return rows
}

// viewTop is the first row shown of total in a view height rows tall.
func (t *transcript) viewTop(total, height int) int {
	last := max(0, total-height)
	if !t.scrolled {
		return last
	}

	return min(t.top, last)
}

// follow returns the view to the end of the transcript.
func (t *transcript) follow() {
	t.scrolled = false
}

// printFunc adds an entry laid out by render at the transcript's width.
func (m *model) printFunc(render func(width int) []string) {
	m.log.add(render)
}

// rows is the transcript as it stands, with the answer streaming at its end.
func (m *model) rows() []string {
	width := m.renderWidth()
	rows := m.log.rows(width)
	if m.answer.Len() > 0 {
		rows = append(rows, m.live.render(m.answer.String(), width)...)
	}

	return rows
}

// scrollBy moves the view over the transcript by n rows, and follows the end
// again once it reaches it.
func (m *model) scrollBy(n int) {
	total, height := len(m.rows()), m.viewportHeight()
	last := max(0, total-height)
	top := clamp(m.log.viewTop(total, height)+n, 0, last)
	m.log.top, m.log.scrolled = top, top < last
}

// screenHeight is the rows the screen has.
func (m *model) screenHeight() int {
	if m.height <= 0 {
		return fallbackHeight
	}

	return m.height
}

// viewportHeight is the rows left for the transcript under the bottom panel.
func (m *model) viewportHeight() int {
	return max(0, m.screenHeight()-lipgloss.Height(m.bottomView()))
}

// screen draws the whole window: the transcript over the prompt and its
// chrome, or the /changes panel on its own.
func (m *model) screen() string {
	if m.review.open {
		return m.reviewView()
	}
	height := m.screenHeight()
	bottom := strings.Split(m.bottomView(), "\n")
	if len(bottom) >= height {
		return strings.Join(bottom[len(bottom)-height:], "\n")
	}

	return m.transcriptView(height-len(bottom)) + "\n" + strings.Join(bottom, "\n")
}

// transcriptView is the part of the transcript in view, height rows tall.
func (m *model) transcriptView(height int) string {
	rows := m.rows()
	top := m.log.viewTop(len(rows), height)
	shown := rows[top:min(len(rows), top+height)]

	pad := strings.Repeat(" ", gutter)
	out := make([]string, height)
	for i, row := range shown {
		if row != "" {
			out[i] = pad + row
		}
	}

	return strings.Join(out, "\n")
}

// bottomView is what sits under the transcript: the form, or the status line,
// what waits on the run, a menu, the prompt and the footer.
func (m *model) bottomView() string {
	if m.ask.open {
		return strings.Join([]string{m.rule(colOverlay), m.ask.view(), m.footer()}, "\n")
	}
	var rows []string
	if m.run.busy() {
		rows = append(rows, m.statusLine())
	}
	rows = append(rows, m.queuedLines()...)
	if menu := m.menuView(); menu != "" {
		rows = append(rows, menu)
	}
	rows = append(rows, m.inputBox(), m.footer())

	return strings.Join(rows, "\n")
}

// rule is a line across the screen.
func (m *model) rule(c color.Color) string {
	return lipgloss.NewStyle().Foreground(c).Render(strings.Repeat("─", max(1, m.width)))
}

// statusLine says what the run is doing and for how long.
func (m *model) statusLine() string {
	status := m.status
	if m.answer.Len() > 0 && status == "thinking" {
		status = "writing"
	}
	line := strings.Repeat(" ", gutter) + styleSpinner.Render(spinnerFrames[m.spinner]) + " " + styleIndicator.Render(status)
	if !m.runStarted.IsZero() {
		line += styleCallArgs.Render(" · " + elapsed(time.Since(m.runStarted)))
	}

	return ansi.Truncate(line, max(1, m.width), "…")
}

// elapsed is a short duration for the status line.
func elapsed(d time.Duration) string {
	s := int(d.Seconds())
	if s < 60 {
		return fmt.Sprintf("%ds", s)
	}

	return fmt.Sprintf("%dm%02ds", s/60, s%60)
}

// inputBox is the prompt between two rules, set in on the transcript's gutter.
// The rules light up while a run is in flight, when what is typed steers it.
func (m *model) inputBox() string {
	border := colMuted
	if m.run.busy() {
		border = colIris
	}

	return lipgloss.NewStyle().
		Border(lipgloss.NormalBorder(), true, false).
		BorderForeground(border).
		Padding(0, gutter).
		Render(m.input.View())
}

// inputWidth is the prompt's width inside its gutters.
func inputWidth(width int) int {
	return max(1, width-2*gutter)
}

// footer is the session on the right: the changes waiting for review, the
// model and its thinking level. On the left it says when the view is scrolled
// away from the end, which is why new output does not show.
func (m *model) footer() string {
	session := styleCallArgs.Render(printable(m.opts.Model) + " · " + m.effort)
	if line := m.pendingLine(); line != "" {
		session = line + styleCallArgs.Render(" · ") + session
	}

	width := max(1, m.width)
	left := ""
	if m.log.scrolled {
		left = strings.Repeat(" ", gutter) + styleCallArgs.Render("scrolled up")
	}
	right := session + " "
	gap := width - ansi.StringWidth(left) - ansi.StringWidth(right)
	if gap < 2 {
		return ansi.Truncate(strings.Repeat(" ", gutter)+session, width, "…")
	}

	return left + strings.Repeat(" ", gap) + right
}

// mouse scrolls the transcript, or the diff while /changes is open.
func (m *model) mouse(msg tea.MouseWheelMsg) {
	n := 0
	switch msg.Button {
	case tea.MouseWheelUp:
		n = -wheelRows
	case tea.MouseWheelDown:
		n = wheelRows
	default:
		return
	}
	switch {
	case m.review.open:
		m.scrollDiff(n)
	case !m.ask.open:
		m.scrollBy(n)
	}
}

// askHeight is the rows the form may take: the screen less its rule, label
// and footer.
func (m *model) askHeight() int {
	return max(1, m.screenHeight()-3)
}
