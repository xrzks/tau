package tui

import (
	"strings"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
)

// outputPane shows one tool result in full. It is a pane over the transcript
// rather than an expanded block: expanding would re-wrap the whole conversation
// on every resize, shift what the user was reading out from under them, and
// keep every result's full text alive in the render cache.
type outputPane struct {
	open  bool
	title string
	// raw is the result as the tool reported it, and lines is raw wrapped to
	// the pane width. Wrapping here rather than leaving it to the viewport is
	// what keeps a row inside the terminal: a row wider than the width is one
	// the terminal would wrap, and one the viewport could be panned to.
	raw   []string
	lines []string
	// width is the width lines was wrapped at, and zero until the pane is laid
	// out for the first time.
	width int
	// fresh marks a pane whose rows have not been sized yet, which is when the
	// tail has to be found: the offset cannot be clamped before the height is
	// known.
	fresh bool
	vp    viewport.Model
}

func newOutputPane() outputPane {
	return outputPane{vp: newViewport()}
}

// showOutput opens the newest result that has output.
func (m *model) showOutput() {
	i := m.transcript.lastResult()
	if i < 0 {
		return
	}
	b := &m.transcript.blocks[i]

	p := &m.out
	p.open = true
	p.fresh = true
	p.title = strings.TrimSpace(b.name + " " + strings.SplitN(b.text, "\n", 2)[0])
	p.raw = strings.Split(strings.TrimRight(b.output, "\n"), "\n")
	// The rows are wrapped by the next layout, which is the first place the
	// width is known.
	p.width = 0
}

// wrap lays the result out at width, and re-wraps only when the width changed,
// so a resize re-flows the pane and an ordinary frame does not.
func (p *outputPane) wrap(width int) {
	if p.width == width {
		return
	}
	p.width = width
	p.lines = wrapLines(p.raw, width)
	p.vp.SetContentLines(p.lines)
}

func (m *model) hideOutput() { m.out.open = false }

// maxOffset is the last offset that still fills the pane, so a resize cannot
// leave the view scrolled past the end of the result.
func (p *outputPane) maxOffset() int {
	return max(0, len(p.lines)-p.vp.Height())
}

// outputRows draws the pane into the rows the transcript would have used.
func (m *model) outputRows(height int) []string {
	p := &m.out
	p.vp.SetWidth(max(1, m.width))
	p.vp.SetHeight(max(0, height-1))
	p.wrap(max(1, m.width))
	switch {
	case p.fresh:
		// The interesting end of a result is its last line: a failure note, a
		// test summary, a stack trace's root cause.
		p.vp.GotoBottom()
		p.fresh = false
	case p.vp.YOffset() > p.maxOffset():
		p.vp.SetYOffset(p.maxOffset())
	}

	label := styleCallName.Render(p.title) + styleCallHint.Render("  esc to close")
	rows := []string{ruleWithLabel(m.width, label)}
	if height > 1 {
		for _, line := range strings.Split(p.vp.View(), "\n") {
			rows = append(rows, padLine(line, m.width))
		}
	}

	return rows
}

// outputKey handles the keys the pane owns while it is open, so esc closes the
// pane instead of cancelling a run or clearing the prompt.
func (m *model) outputKey(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	switch msg.String() {
	case "esc", "ctrl+o":
		m.hideOutput()
	case "pgup", "pgdown", "up", "down", "ctrl+u", "ctrl+d":
		m.out.vp, _ = m.out.vp.Update(msg)
	case "home":
		m.out.vp.GotoTop()
	case "end":
		m.out.vp.GotoBottom()
	default:
		return nil, false
	}

	return nil, true
}
