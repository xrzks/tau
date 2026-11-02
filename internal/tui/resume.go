package tui

// resumeCommand handles /resume, which offers the sessions of this directory in
// the menu and switches to the one the prompt names.
func (m *model) resumeCommand(sub, args string) {
	if sub != "" || args == "" {
		m.transcript.add(block{kind: blockNotice, text: m.resumeHint()})
		return
	}
	m.resumeSession(args)
}

// resumeHint explains a /resume that named no session: the menu lists them, so
// the prompt needs only the id the row was accepted as.
func (m *model) resumeHint() string {
	if m.sessions == nil {
		return "sessions are unavailable"
	}
	rows, err := m.sessionRows()
	if err != nil {
		return "sessions: " + err.Error()
	}
	if len(rows) == 0 {
		return "no sessions in this directory"
	}

	return "usage: /resume <id>"
}

// resumeSession switches to another transcript and redraws it. The transcript
// replaces the one on screen, so the conversation shown is the one the model
// now carries.
func (m *model) resumeSession(id string) {
	if m.busy() {
		return
	}
	if m.resume == nil {
		m.transcript.add(block{kind: blockNotice, text: "sessions are unavailable"})
		return
	}
	replay, notices, err := m.resume(id)
	if err != nil {
		m.transcript.add(block{kind: blockNotice, text: "resume: " + err.Error()})
		return
	}

	m.agent = m.newAgent()
	if replay.Effort != "" {
		m.thinking = replay.Effort
	}
	m.usage = replay.Usage
	m.transcript.reset()
	m.restore(replay.History)
	for _, notice := range notices {
		m.transcript.add(block{kind: blockNotice, text: notice})
	}
	m.vp.GotoBottom()
}
