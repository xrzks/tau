package tui

import (
	"fmt"
	"image/color"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/xrzks/tau/internal/agent"
)

// gutter is the blank columns kept on either side of the transcript.
const gutter = 2

// wheelRows is how far one notch of the mouse wheel scrolls.
const wheelRows = 1

// entry is one block of the transcript. It is laid out again whenever the
// width changes, so a resize reflows the answers instead of cutting them.
type entry struct {
	render func(width int) []string
	// live marks a row that changes with the run, such as a call's spinner,
	// so it is laid out again every frame while the rows around it stay
	// cached.
	live  bool
	width int
	lines []string
}

func (e *entry) layout(width int) []string {
	if e.lines == nil || e.width != width || e.live {
		e.lines, e.width = e.render(width), width
	}

	return e.lines
}

// settle stops a live entry from being laid out again and drops the frame it
// last drew, so the next layout draws it at rest.
func (e *entry) settle() {
	e.live = false
	e.lines = nil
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

// addLive adds an entry that is laid out again on every frame, for a row the
// run keeps changing.
func (t *transcript) addLive(render func(width int) []string) *entry {
	e := &entry{render: render, live: true}
	t.entries = append(t.entries, e)

	return e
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

// rows is the transcript as it stands, with the answer streaming at its end
// and, while a run is in flight, what it is doing on the line under the answer.
func (m *model) rows() []string {
	width := m.renderWidth()
	rows := m.log.rows(width)
	if m.answer.Len() > 0 {
		rows = append(rows, m.live.render(m.answer.String(), width)...)
	}
	if m.run.busy() && m.toolCalls == 0 {
		rows = append(rows, m.statusRow(width))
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

// viewportHeight is the rows left for the transcript over the bottom panel.
func (m *model) viewportHeight() int {
	return max(0, m.screenHeight()-lipgloss.Height(m.bottomView()))
}

// promptBox is the prompt in its box.
func (m *model) promptBox() string {
	width := m.promptWidth() + 1
	lines := strings.Split(m.inputBox(), "\n")
	for i, line := range lines {
		if pad := width - ansi.StringWidth(line); pad > 0 {
			lines[i] = line + strings.Repeat(" ", pad)
		}
	}
	box := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colHighlightHigh).
		Render(strings.Join(lines, "\n"))
	pad := strings.Repeat(" ", gutter)

	return pad + strings.ReplaceAll(box, "\n", "\n"+pad)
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

// bottomView is what sits under the transcript: the form, what waits on the
// run, a menu, the changes waiting for review, and the prompt with the model
// and its thinking level at its end. What the run is doing is not here: it
// scrolls with the transcript, so it cannot be mistaken for the prompt's own
// chrome.
func (m *model) bottomView() string {
	if m.ask.open {
		return strings.Join([]string{m.rule(colOverlay), m.ask.view(), m.footer()}, "\n")
	}
	if m.picker.open {
		return m.pickerView()
	}
	rows := m.queuedLines()
	if menu := m.menuView(); menu != "" {
		rows = append(rows, strings.Split(menu, "\n")...)
	}
	if line := m.pendingLine(); line != "" {
		rows = append(rows, line)
	}
	rows = append(rows, strings.Split(m.promptBox(), "\n")...)

	return strings.Join(rows, "\n")
}

// rule is a line across the screen.
func (m *model) rule(c color.Color) string {
	return lipgloss.NewStyle().Foreground(c).Render(strings.Repeat(".", max(1, m.width)))
}

// callRow is a tool call in the transcript that is still running. Its mark
// spins and its time counts until the call finishes; the entry it was printed
// in is live, so each frame redraws it.
type callRow struct {
	call    agent.Call
	started time.Time
	entry   *entry
	running bool
}

// callLine is one tool call: its mark, its name and what it was called with.
// A call that is still running takes the spinner as its mark and counts its
// time, so the line the command was announced on is also the line that says it
// is still going.
func (m *model) callLine(row *callRow, width int) string {
	mark := markCall
	if row.running {
		mark = spinnerFrames[m.spinner] + " "
	}
	line := styleCallMark.Render(mark) + styleCallName.Render(printable(row.call.Part.Name))
	if row.call.Summary != "" {
		line += " " + styleCallArgs.Render(printable(row.call.Summary))
	}
	if row.running {
		if d := time.Since(row.started); d >= time.Second {
			line += styleCallArgs.Render(" · " + elapsed(d))
		}
	}

	return ansi.Truncate(line, max(1, width), "…")
}

// statusRow says what the run is doing and for how long, on the line under the
// answer: the spinner, then the step the run reported, or "writing" once text
// streams. A running tool call spins on its own line in the transcript, so it
// is not repeated here. A run that has heard nothing for stallAfter says so
// instead, with a frozen spinner, because the clock keeps ticking whether or
// not the model does.
func (m *model) statusRow(width int) string {
	if m.stalled() {
		line := m.pulse() + styleStalled.Render(" waiting on model")
		line += styleCallArgs.Render(" · " + elapsed(time.Since(m.lastEvent)) + " since last token")

		return ansi.Truncate(line, max(1, width), "…")
	}
	line := m.pulse() + styleIndicator.Render(" "+m.statusText())
	// The timer only comes on once it says something: a run that just started
	// is not slower for being "0s" old.
	if !m.runStarted.IsZero() {
		if d := time.Since(m.runStarted); d >= time.Second {
			line += styleCallArgs.Render(" · " + elapsed(d))
		}
	}
	// The count comes from the stream, so a growing one is evidence the model
	// is alive where the spinner alone only proves the UI loop is.
	if m.received > 0 {
		line += styleCallArgs.Render(fmt.Sprintf(" · ↓ %d", m.received))
	}

	return ansi.Truncate(line, max(1, width), "…")
}

// stalled reports whether the run has gone quiet for long enough that the
// spinner would be lying. A tool that is running keeps the model quiet by
// design, so its time is not counted as a stall.
func (m *model) stalled() bool {
	if !m.run.busy() || m.toolCalls > 0 || m.lastEvent.IsZero() {
		return false
	}

	return time.Since(m.lastEvent) >= stallAfter
}

// statusText is the step the run is on. Text streaming means the model is past
// its thinking and into the answer, whatever the status still says.
func (m *model) statusText() string {
	if m.answer.Len() > 0 && m.status == "thinking" {
		return "writing"
	}

	return m.status
}

// elapsed is a short duration for the status line.
func elapsed(d time.Duration) string {
	s := int(d.Seconds())
	if s < 60 {
		return fmt.Sprintf("%ds", s)
	}

	return fmt.Sprintf("%dm%02ds", s/60, s%60)
}

// promptWidth is the columns the prompt, its padding and its label take inside
// its box. The box spans the transcript's gutters. The label ends a column
// short of the frame, so one column less leaves the box as much room after it
// as before the prompt.
func (m *model) promptWidth() int {
	return max(1, max(1, m.width)-2*gutter-3)
}

// inputBox is the prompt, set in on its padding, with the model and its
// thinking level at the end of its last line.
func (m *model) inputBox() string {
	width := m.promptWidth()
	box := lipgloss.NewStyle().Padding(0, gutter).Render(m.input.View())
	label := m.promptLabel()
	if label == "" {
		return box
	}

	label = ansi.Truncate(label, max(1, m.labelRoom()-1), "…")
	col := max(1, width-1-ansi.StringWidth(label))
	lines := strings.Split(box, "\n")
	last := lines[len(lines)-1]
	if pad := col - ansi.StringWidth(last); pad > 0 {
		last += strings.Repeat(" ", pad)
	} else if pad < 0 {
		last = ansi.Truncate(last, max(0, col-1), "…")
		last += strings.Repeat(" ", max(1, col-ansi.StringWidth(last)))
	}
	lines[len(lines)-1] = last + label + " "

	return strings.Join(lines, "\n")
}

// resizeInput lays the prompt out for the screen and the session it carries.
// It is called wherever either changes, so that drawing only draws.
func (m *model) resizeInput() {
	m.input.SetWidth(m.inputWidth())
}

// inputWidth is the prompt's width: the screen less its gutters and the room
// the session takes at the end of its last line.
func (m *model) inputWidth() int {
	return max(1, m.promptWidth()-2*gutter-m.labelRoom())
}

// labelRoom is the columns kept at the end of the prompt's last line for the
// label and the space after it, at most half the screen; the prompt's own
// gutter is the gap before it. It is sized for the label with its arrow
// whether the view is scrolled or not, so the arrow coming and going does not
// reflow what was typed.
func (m *model) labelRoom() int {
	room := ansi.StringWidth(scrollMark) + ansi.StringWidth(m.sessionText(m.meterRoom())) + 1
	return min(room, m.promptWidth()/2)
}

// scrollMark comes first in the prompt's label while the view is scrolled away
// from the end, which is why new output does not show.
const scrollMark = "↓ · "

// promptLabel is the session at the end of the prompt, after the scroll mark
// while the view is scrolled.
func (m *model) promptLabel() string {
	label := m.sessionLabel()
	if m.log.scrolled {
		label = styleCallArgs.Render(scrollMark) + label
	}

	return label
}

// sessionLabel is the model, the thinking level of the next question and, once
// a step has measured it, how full the context is.
func (m *model) sessionLabel() string {
	label := styleCallArgs.Render(m.sessionText(""))
	if m.meter() != "" {
		label += styleCallArgs.Render(" · ") + m.meterStyled()
	}

	return label
}

// sessionText is the label unstyled, with meter as the context's share, or
// without one when meter is empty.
func (m *model) sessionText(meter string) string {
	text := printable(m.opts.Model) + " · " + m.effort
	if meter != "" {
		text += " · " + meter
	}

	return text
}

// meterRoom is the meter the prompt keeps room for: none while it is hidden,
// and the widest one while it shows, so its digits do not reflow the prompt.
func (m *model) meterRoom() string {
	if m.meter() == "" {
		return ""
	}

	return meterWidest
}

// footer is the session on the right, under the form.
func (m *model) footer() string {
	session := m.sessionLabel()
	if line := m.pendingLine(); line != "" {
		session = line + styleCallArgs.Render(" · ") + session
	}
	width := max(1, m.width)
	right := session + " "
	gap := width - ansi.StringWidth(right)
	if gap < gutter {
		return ansi.Truncate(strings.Repeat(" ", gutter)+session, width, "…")
	}

	return strings.Repeat(" ", gap) + right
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
