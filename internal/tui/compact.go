package tui

import (
	"context"
	"fmt"

	tea "charm.land/bubbletea/v2"
	"github.com/xrzks/tau/internal/agent"
)

// compactCommand handles /compact.
func (m *model) compactCommand(next string) tea.Cmd {
	if m.agent == nil {
		return nil
	}
	m.hideOutput()
	m.runPhase = runThinking
	m.spinner = 0
	m.afterCompact = next

	runCtx, cancel := context.WithCancel(m.ctx)
	m.cancelRun = cancel

	a := m.agent

	return tea.Batch(spinnerTick(), func() tea.Msg {
		// The Done event finishes the compact and starts next.
		_, _ = a.Compact(runCtx)

		return nil
	})
}

// compactionText is the notice a compaction leaves behind.
func compactionText(c agent.Compaction) string {
	text := fmt.Sprintf("compacted %d messages into a summary, %d kept", c.Removed, c.Kept)
	if c.Before > 0 {
		text += fmt.Sprintf(" (context was %s tokens)", formatTokens(c.Before))
	}

	return text
}
