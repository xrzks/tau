package tui

import (
	"context"
	"errors"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/xrzks/tau/internal/agent"
)

// runner is the run in flight: whether there is one, and how to cancel it.
type runner struct {
	cancel context.CancelFunc
}

func (r *runner) busy() bool { return r.cancel != nil }

// begin returns the context that cancels the run.
func (r *runner) begin(parent context.Context) context.Context {
	ctx, cancel := context.WithCancel(parent)
	r.cancel = cancel

	return ctx
}

// interrupt cancels the run in flight, if there is one.
func (r *runner) interrupt() {
	if r.cancel != nil {
		r.cancel()
	}
}

// end returns to idle.
func (r *runner) end() {
	r.interrupt()
	r.cancel = nil
}

// startRun sends input to the model.
func (m *model) startRun(input string) tea.Cmd {
	m.status = "thinking"
	m.spinner = 0
	m.answer.Reset()

	ctx := m.run.begin(m.ctx)
	a := m.agent

	return tea.Batch(spinnerTick(), func() tea.Msg {
		// The run's Done event is the completion: it travels through the same
		// pump as every other event, so it cannot overtake one.
		_ = a.Run(ctx, input)

		return nil
	})
}

// flushAnswer prints the text streamed so far: the answer at the end of a run,
// or what the model said before it reached for a tool.
func (m *model) flushAnswer() {
	m.printAnswer(m.answer.String())
	m.answer.Reset()
}

// sink applies the loop's events to the model.
type sink struct{ m *model }

var _ agent.Sink = sink{}

func (s sink) Text(text string) { s.m.answer.WriteString(text) }

func (s sink) Call(c agent.Call) {
	m := s.m
	if !c.Started {
		// The result goes back to the model, which thinks again before it
		// produces anything.
		m.status = "thinking"

		return
	}
	m.flushAnswer()
	m.printCall(c)
	m.status = c.Part.Name
	if c.Summary != "" {
		m.status += ": " + c.Summary
	}
}

func (s sink) Notice(n agent.Notice) {
	if n.Kind == agent.NoticeRetry {
		s.m.status = "retrying: " + n.Text

		return
	}
	s.m.print(noteLine(n.Text))
}

// Steer prints a message sent during the run where the model reads it: after
// the calls it answers, or after the answer it gave so far.
func (s sink) Steer(text string) {
	m := s.m
	m.flushAnswer()
	m.closeCalls()
	m.printQuestion(text)
	if len(m.steers) > 0 {
		m.steers = m.steers[1:]
	}
	m.status = "thinking"
}

func (s sink) Done(err error) {
	m := s.m
	m.flushAnswer()
	m.closeCalls()
	switch {
	case errors.Is(err, context.Canceled):
		if !m.quitting {
			m.print(noteLine("interrupted"), "")
		}
	case err != nil:
		m.print(errorLine(agent.ErrorText(err)), "")
	}
	m.run.end()
	// A cancelled run ends the asker's and the reviewer's wait without an
	// answer, so their panes are dropped here rather than by their finish.
	m.ask.clear()
	if m.review.reply != nil {
		m.review.clear()
	}
	m.input.Focus()
	// What the run never read waits with the follow-ups, ahead of them. A run
	// that did not finish sends none of it: it goes back to the prompt.
	m.followUps = append(m.agent.Unsteer(), m.followUps...)
	m.steers = nil
	if err != nil {
		m.restoreQueued()
	}
}

// handleEvent applies one event. The end of a run is when the changes it left
// staged are put to the user.
func (m *model) handleEvent(e agent.Event) tea.Cmd {
	e.Present(sink{m: m})
	if e.Kind == agent.EventDone {
		// The turn's review report goes out with the first follow-up.
		cmd := m.endOfTurn()
		return tea.Batch(cmd, m.sendFollowUp())
	}

	return nil
}

// liveRender keeps the rendered tail of the answer while it streams, so a frame
// that brings no new text does not render the Markdown again.
type liveRender struct {
	text   string
	width  int
	height int
	out    string
}

// tail renders text and keeps its last height rows: the live region cannot be
// taller than the terminal, and the whole answer is printed once it is done.
func (l *liveRender) tail(text string, width, height int) string {
	if text == l.text && width == l.width && height == l.height {
		return l.out
	}
	lines := renderMarkdown(text, width)
	if len(lines) > height {
		lines = lines[len(lines)-height:]
	}
	l.text, l.width, l.height = text, width, height
	l.out = strings.Join(lines, "\n")

	return l.out
}
