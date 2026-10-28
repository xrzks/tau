package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/xrzks/tau/internal/agent"
)

// textFlushMsg releases a batch of streamed text to the transcript.
type textFlushMsg struct{}

const textFlushInterval = time.Second / 30

// queueText collects deltas without repeatedly copying the growing reply or
// reparsing its Markdown. Only one flush timer is outstanding, including when
// a non-text event flushes early; the timer can then serve the next batch.
func (m *model) queueText(text string) tea.Cmd {
	if text == "" {
		return nil
	}
	m.pendingText.WriteString(text)
	m.state = "streaming"
	if m.textFlushArmed {
		return nil
	}
	m.textFlushArmed = true
	return tea.Tick(textFlushInterval, func(time.Time) tea.Msg { return textFlushMsg{} })
}

func (m *model) flushText() {
	if m.pendingText.Len() == 0 {
		return
	}
	text := m.pendingText.String()
	m.pendingText.Reset()
	m.handleEvent(agent.Event{Kind: agent.EventTextDelta, Text: text})
}
