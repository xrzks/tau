package tui

import (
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
	m.spinner = 0
	m.run.after = next

	runCtx := m.run.begin(m.ctx)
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
	if len(c.Stubs) > 0 {
		text = fmt.Sprintf("dropped %d old tool results, about %s tokens", len(c.Stubs), formatTokens(c.Saved))
	}
	if c.Before > 0 {
		text += fmt.Sprintf(" (context was %s tokens)", formatTokens(c.Before))
	}

	return text
}
