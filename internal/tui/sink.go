package tui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/openai"
)

// eventMsg carries one loop event.
type eventMsg struct{ event agent.Event }

// sink applies the loop's events to the transcript, holding the command a
// streamed delta arms or the end of the run starts.
type sink struct {
	m   *model
	cmd tea.Cmd
}

var _ agent.Sink = (*sink)(nil)

func (s *sink) Text(text string) { s.cmd = s.m.queueText(text) }

func (s *sink) Call(c agent.Call) {
	if !c.Started {
		// The tool result goes back to the model, so the loop's next request
		// thinks again before it produces anything.
		s.m.run.phase = runThinking
		s.m.transcript.finishCall(c.Part.ID, c.IsError, c.Result)

		return
	}
	s.m.run.phase = runTool
	s.m.transcript.add(block{
		kind: blockToolCall,
		id:   c.Part.ID,
		name: c.Part.Name,
		text: c.Summary,
	})
}

func (s *sink) Notice(n agent.Notice) {
	text, kind := n.Text, blockNotice
	switch n.Kind {
	case agent.NoticeCompacted:
		text, kind = compactionText(n.Compaction), blockNote
	case agent.NoticeInfo:
		kind = blockNote
	}
	s.m.transcript.add(block{kind: kind, text: text})
}

func (s *sink) Usage(usage *openai.Usage) {
	if usage != nil {
		s.m.usage = usage
	}
}

func (s *sink) Steer(text string) { s.m.steered(text) }

func (s *sink) Done(err error) { s.cmd = s.m.finishRun(err) }

// handleEvent applies one event. Streamed text is queued rather than released,
// so a text event does not flush the batch before it the way every other event
// does.
func (m *model) handleEvent(e agent.Event) tea.Cmd {
	if e.Kind != agent.EventText {
		m.flushText()
	}
	s := sink{m: m}
	e.Present(&s)

	return s.cmd
}
