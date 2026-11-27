package tui

import (
	"context"
	"fmt"

	tea "charm.land/bubbletea/v2"

	"github.com/xrzks/tau/internal/openai"
)

// meterWarn is the share of the context, in percent, from which the meter is
// drawn as a warning: a few more long steps would fill it.
const meterWarn = 80

// meterWidest is the meter at its widest, which the prompt keeps room for so
// the meter growing a digit does not reflow what was typed.
const meterWidest = "[########] 100%"

// compactPlaceholder says what typing does while /compact runs: there is no
// run to steer, so a message waits for the summary.
const compactPlaceholder = "the conversation is being compacted; enter queues"

// contextTokens is how much of the context a conversation fills: the prompt
// and the completion of its latest step that reported usage, or zero when
// none did.
func contextTokens(history []openai.Message) int {
	for i := len(history) - 1; i >= 0; i-- {
		if u := history[i].Usage; u != nil {
			return u.In + u.Out
		}
	}

	return 0
}

// contextPercent is used tokens as a whole percentage of window, at least 1
// for any use and at most 100, or 0 when there is nothing to show: no usage
// yet, or no window to measure it against.
func contextPercent(used, window int) int {
	if used <= 0 || window <= 0 {
		return 0
	}

	return min(100, max(1, used*100/window))
}

// meter is the share of the context in use, such as "62%", or empty while
// there is nothing to show.
func (m *model) meter() string {
	pct := contextPercent(m.contextUsed, m.opts.ContextWindow)
	if pct == 0 {
		return ""
	}

	return fmt.Sprintf("%s %d%%", meterBar(pct, 8), pct)
}

// meterWarning reports a context meterWarn percent full or more, which the
// meter is drawn as a warning for.
func (m *model) meterWarning() bool {
	return contextPercent(m.contextUsed, m.opts.ContextWindow) >= meterWarn
}

// meterStyled is the meter as the prompt draws it.
func (m *model) meterStyled() string {
	if m.meterWarning() {
		return styleMeterWarn.Render(m.meter())
	}

	return styleCallArgs.Render(m.meter())
}

// setContext records how many tokens the context holds and lays the prompt
// out again, since the meter coming or going changes the room it takes.
func (m *model) setContext(used int) {
	m.contextUsed = used
	m.resizeInput()
}

// compact runs /compact: the model summarizes the conversation, steered by
// focus, and the summary replaces it. typed is the command as it was typed,
// echoed like a question since it reaches the model as one. The review the
// next question carries, and the changes waiting for /changes, are left as
// they are: a compaction changes no files.
func (m *model) compact(focus, typed string) tea.Cmd {
	if !m.agent.HasConversation() {
		m.print(noteLine("nothing to compact yet"), "")
		return nil
	}
	m.printQuestion(typed)
	m.compacting = true
	a := m.agent
	cmd := m.startWork("compacting", func(ctx context.Context) error { return a.Compact(ctx, focus) })
	m.input.Placeholder = compactPlaceholder

	return cmd
}

// compacted ends a /compact: a summary that took the conversation's place
// says so, and the meter waits for the next step to measure the context anew.
func (m *model) compacted(err error) {
	m.compacting = false
	if err != nil {
		return
	}
	m.print(noteLine("conversation compacted: the model continues from its summary"), "")
	m.setContext(0)
}
