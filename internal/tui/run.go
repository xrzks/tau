package tui

import (
	"context"
	"errors"

	tea "charm.land/bubbletea/v2"
	"github.com/xrzks/tau/internal/agent"
)

// runPhase is the run's activity; its zero value is idle.
type runPhase uint8

const (
	runIdle runPhase = iota
	// runThinking covers the wait between a request and its first output, which
	// is where a reasoning model spends its thinking tokens.
	runThinking
	runStreaming
	runTool
	// runAsking is a run blocked on the user: the ask tool's form owns the
	// input area until it is submitted or dismissed.
	runAsking
)

// runner is the run's state machine: the phase it is in, the cancellation of
// the run in flight, and the prompt /compact holds until the summary lands.
type runner struct {
	phase  runPhase
	cancel context.CancelFunc
	after  string
}

func (r *runner) busy() bool { return r.phase != runIdle }

func (r *runner) streaming() bool { return r.phase == runStreaming }

// begin enters the thinking phase and returns the context that cancels it.
func (r *runner) begin(parent context.Context) context.Context {
	ctx, cancel := context.WithCancel(parent)
	r.cancel = cancel
	r.phase = runThinking

	return ctx
}

// interrupt cancels the run in flight, if there is one.
func (r *runner) interrupt() {
	if r.cancel != nil {
		r.cancel()
	}
}

// end returns to idle, releasing the run and handing back the prompt a
// compaction held for the next one.
func (r *runner) end() string {
	next := r.after
	r.after = ""
	r.interrupt()
	r.cancel = nil
	r.phase = runIdle

	return next
}

func (m *model) busy() bool { return m.run.busy() }

// streaming reports whether the run is producing text.
func (m *model) streaming() bool { return m.run.streaming() }

// startRun sends input to the model.
func (m *model) startRun(input string) tea.Cmd {
	m.transcript.add(block{kind: blockUserText, text: input})
	m.hideOutput()
	m.composer.reset()
	m.composer.blur()
	m.spinner = 0

	runCtx := m.run.begin(m.ctx)
	a := m.agent

	return tea.Batch(spinnerTick(), func() tea.Msg {
		// The run's Done event is the completion: it travels through the same
		// sink as every other event, so it cannot overtake one.
		_ = a.Run(runCtx, input)

		return nil
	})
}

// finishRun completes the run and starts the prompt /compact held, which only
// runs when the compaction left a transcript worth running it against.
func (m *model) finishRun(err error) tea.Cmd {
	next := m.run.end()
	m.completeRun(err)
	if m.quitting {
		return tea.Quit
	}
	if next != "" && (err == nil || errors.Is(err, agent.ErrNothingToCompact)) {
		return m.startRun(next)
	}

	return nil
}

// completeRun applies the end of a run to the view; every event is already
// applied.
func (m *model) completeRun(err error) {
	m.transcript.complete()
	// A cancelled run ends the asker's wait without a submit, so the form is
	// dropped here rather than by finishAsk.
	m.ask.clear()
	if m.quitting {
		m.composer.blur()
	} else {
		m.composer.focus()
	}

	if err != nil {
		m.transcript.add(block{kind: blockNotice, text: agent.ErrorText(err)})
	}
}

// cycleThinking moves to the next thinking level and passes it to the agent.
func (m *model) cycleThinking() {
	next := thinkingLevels[0]
	for i, level := range thinkingLevels {
		if level == m.thinking {
			next = thinkingLevels[(i+1)%len(thinkingLevels)]

			break
		}
	}

	m.thinking = next
	if m.agent != nil {
		m.agent.SetReasoningEffort(next)
	}
}

// newAgent builds the agent bound to whichever transcript the model is on,
// which is what /resume changes.
func (m *model) newAgent() *agent.Agent {
	return m.spawn(func(e agent.Event) { m.prog.Send(eventMsg{event: e}) }, asker(m.prog))
}
