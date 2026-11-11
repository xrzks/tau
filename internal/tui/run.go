package tui

import (
	"context"
	"errors"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/xrzks/tau/internal/agent"
	cmd "github.com/xrzks/tau/internal/command"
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
// runs when the compaction left a transcript worth running it against. Text sent
// during the run that the model never read follows it: a run that ended cleanly
// carries on with it, and any other hands it back to the prompt.
func (m *model) finishRun(err error) tea.Cmd {
	next := m.run.end()
	unread := m.unsteer()
	m.completeRun(err)
	if m.quitting {
		return tea.Quit
	}
	if err != nil && !errors.Is(err, agent.ErrNothingToCompact) {
		m.composer.restore(unread)

		return nil
	}
	if len(unread) > 0 {
		if next != "" {
			unread = append([]string{next}, unread...)
		}
		next = strings.Join(unread, "\n\n")
	}
	if next != "" {
		return m.startRun(next)
	}

	return nil
}

// steer sends the prompt to the run in flight, which reads it once the step it
// is on has every call answered. A command waits for the run to end, since
// most of them replace what the run is working on.
func (m *model) steer() {
	value := m.composer.value()
	if strings.TrimSpace(value) == "" {
		return
	}
	if c, ok := cmd.Parse(value); ok && cmd.Known(c.Name) {
		m.transcript.add(block{kind: blockNote, text: "/" + c.Name + " has to wait until the run ends"})

		return
	}
	m.queued = append(m.queued, value)
	m.agent.Steer(value)
	m.composer.reset()
}

// steered moves the oldest queued message into the transcript, at the point
// the model read it.
func (m *model) steered(text string) {
	if len(m.queued) > 0 {
		m.queued = m.queued[1:]
	}
	m.transcript.add(block{kind: blockUserText, text: text})
}

// unsteer takes back every message the run never read.
func (m *model) unsteer() []string {
	m.queued = nil
	if m.agent == nil {
		return nil
	}

	return m.agent.Unsteer()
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
	return m.spawn(m.events.push, asker(m.prog))
}
