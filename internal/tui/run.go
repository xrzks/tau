package tui

import (
	"context"
	"errors"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/openai"
)

// stallAfter is how long the run may go without a word from the model before
// the indicator stops claiming to work. It is long enough for a slow first
// token and short enough to tell the user that a stream has died.
const stallAfter = 20 * time.Second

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
	a := m.agent

	return m.startWork("thinking", func(ctx context.Context) error { return a.Run(ctx, input) })
}

// startWork starts one piece of the agent's work, such as a run, that ends
// with a Done event, showing status until the work reports what it is doing.
// work runs on a goroutine of its own, so it must not reach for the model: the
// agent it drives is taken beforehand.
func (m *model) startWork(status string, work func(context.Context) error) tea.Cmd {
	m.status = status
	m.spinner = 0
	m.runs++
	m.answer.Reset()
	m.runStarted = time.Now()
	m.lastEvent = m.runStarted
	m.received = 0
	m.toolCalls = 0
	m.input.Placeholder = busyPlaceholder
	m.log.follow()

	ctx := m.run.begin(m.ctx)

	return tea.Batch(spinnerTick(m.runs), func() tea.Msg {
		// The work's Done event is the completion: it travels through the same
		// pump as every other event, so it cannot overtake one.
		_ = work(ctx)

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

func (s sink) Text(text string) {
	s.m.answer.WriteString(text)
	s.m.received += utf8.RuneCountInString(text)
}

func (s sink) Call(c agent.Call) {
	m := s.m
	if !c.Started {
		if m.toolCalls > 0 {
			m.toolCalls--
		}
		m.settleCall()
		// The result goes back to the model, which thinks again before it
		// produces anything.
		m.status = "thinking"

		return
	}
	// The call's own line carries the spinner while it runs, so the status row
	// stays off the screen and the command is not said twice.
	m.toolCalls++
	m.flushAnswer()
	m.printCall(c)
}

func (s sink) Notice(n agent.Notice) {
	if n.Kind == agent.NoticeRetry {
		s.m.status = "retrying: " + printable(n.Text)

		return
	}
	s.m.print(noteLine(n.Text))
}

// Usage updates the share of the context the conversation fills.
func (s sink) Usage(u openai.Usage) {
	s.m.setContext(u.In + u.Out)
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
	if m.compacting {
		m.compacted(err)
	}
	m.run.end()
	m.runStarted = time.Time{}
	m.lastEvent = time.Time{}
	m.settleCalls()
	m.toolCalls = 0
	m.input.Placeholder = idlePlaceholder
	// A cancelled run ends the asker's wait without an answer, so its pane is
	// dropped here rather than by its finish.
	m.ask.clear()
	m.input.Focus()
	// What the run never read waits with the follow-ups, ahead of them. A run
	// that did not finish sends none of it: it goes back to the prompt.
	m.followUps = append(m.agent.Unsteer(), m.followUps...)
	m.steers = nil
	if err != nil {
		m.restoreQueued()
	}
}

// handleEvent applies one event. A run's end sends the next follow-up, or
// leaves when a quit waited for it.
func (m *model) handleEvent(e agent.Event) tea.Cmd {
	// Every event is word from the run, so it resets the stall clock. A run
	// that ends clears it with the rest of its state.
	if m.run.busy() && e.Kind != agent.EventDone {
		m.lastEvent = time.Now()
	}
	e.Present(sink{m: m})
	if e.Kind == agent.EventDone {
		if m.quitting {
			return tea.Quit
		}
		return m.sendFollowUp()
	}

	return nil
}

// liveRender keeps the rendered answer while it streams, so a frame that
// brings no new text does not render the Markdown again.
type liveRender struct {
	text  string
	width int
	out   []string
}

// render lays text out at width.
func (l *liveRender) render(text string, width int) []string {
	if text == l.text && width == l.width {
		return l.out
	}
	l.text, l.width = text, width
	l.out = renderMarkdown(text, width)

	return l.out
}
