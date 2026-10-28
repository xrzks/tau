package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"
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
	m.runPhase = runStreaming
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
	m.appendAssistantText(text)
}

// appendAssistantText extends the reply in progress, or starts a new one when
// the last block is something else.
func (m *model) appendAssistantText(text string) {
	if text == "" {
		return
	}
	if n := len(m.blocks); n > 0 && m.blocks[n-1].kind == blockAssistantText {
		m.blocks[n-1].text += text
		return
	}
	m.addBlock(block{kind: blockAssistantText, text: text})
}
