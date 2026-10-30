package tui

import (
	"context"
	"errors"
	"fmt"

	tea "charm.land/bubbletea/v2"
	"github.com/xrzks/tau/internal/agent"
)

// compactedMsg reports that a /compact finished and carries the prompt that was
// waiting behind it. ok is false when the transcript was not rewritten, so the
// prompt is dropped rather than run against the context the user wanted gone.
type compactedMsg struct {
	input string
	ok    bool
}

// compactCommand handles /compact. The summary is built off the update
// goroutine, the way a run is, and a prompt on the same line waits for it: the
// two would otherwise write the transcript at the same time.
func (m *model) compactCommand(next string) tea.Cmd {
	if m.agent == nil {
		return nil
	}
	m.hideOutput()
	m.runPhase = runThinking
	m.spinner = 0

	runCtx, cancel := context.WithCancel(m.ctx)
	m.cancelRun = cancel

	a := m.agent
	prog := m.prog

	return tea.Batch(spinnerTick(), func() tea.Msg {
		_, err := a.Compact(runCtx)
		// Nothing to compact is not a failure: the transcript is already short
		// enough for the prompt behind the command to run.
		prog.Send(runDoneMsg{err: err})
		prog.Send(compactedMsg{input: next, ok: err == nil || errors.Is(err, agent.ErrNothingToCompact)})

		return nil
	})
}

// compactionText is the notice a compaction leaves behind. The scrollback keeps
// what the user watched; only the context the model sees shrinks.
func compactionText(c agent.Compaction) string {
	text := fmt.Sprintf("compacted %d messages into a summary, %d kept", c.Removed, c.Kept)
	if c.Before > 0 {
		text += fmt.Sprintf(" (context was %s tokens)", formatTokens(c.Before))
	}

	return text
}
