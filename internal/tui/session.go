package tui

import tea "charm.land/bubbletea/v2"

// newSession runs /new: the session this prompt was in is closed and a session
// of its own starts in its place, so what was said in the old one stays whole
// and reachable with /resume. rest, when not empty, is submitted in the new
// session.
func (m *model) newSession(rest string) tea.Cmd {
	if m.opts.New == nil {
		m.print(errorLine("this tau cannot start a new session"), "")
		return nil
	}
	r, err := m.opts.New()
	if err != nil {
		m.print(errorLine("no new session: "+err.Error()), "")
		return nil
	}
	m.switchSession(r, "new session "+r.ID)
	if rest == "" {
		return nil
	}

	return m.submit(rest)
}

// switchSession takes the prompt to the session r, printed as label: a fresh
// agent on its conversation, the screen cleared of the old one and its
// conversation printed, as -c does.
func (m *model) switchSession(r Resumed, label string) {
	m.agent = r.NewAgent(m.events.push, m.asker)
	// The thinking level is the prompt's, not the one tau started with.
	m.agent.SetReasoningEffort(m.effort)
	m.opts.History = r.History
	m.opts.Changes = r.Changes
	m.report = ""
	// The old conversation leaves the screen with the model's memory of it.
	m.log = transcript{}
	m.inCalls = false
	m.print(noteLine(label))
	m.printHistory(r.History)
	m.setContext(contextTokens(r.History))
	m.resizeInput()
}
