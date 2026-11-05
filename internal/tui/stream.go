package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"
)

// textFlushMsg releases a batch of streamed text to the transcript.
type textFlushMsg struct{}

const textFlushInterval = time.Second / 30

// queueText collects deltas so a burst of small chunks lands as one append.
func (m *model) queueText(text string) tea.Cmd {
	if text == "" {
		return nil
	}
	m.run.phase = runStreaming
	if !m.transcript.queue(text) {
		return nil
	}

	return tea.Tick(textFlushInterval, func(time.Time) tea.Msg { return textFlushMsg{} })
}

func (m *model) flushText() {
	m.transcript.flush()
}
