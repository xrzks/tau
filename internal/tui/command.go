package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	cmd "github.com/xrzks/tau/internal/command"
)

// runCommand executes a command instead of sending the line to the model.
func (m *model) runCommand(c cmd.Command) (tea.Cmd, bool) {
	var (
		run  tea.Cmd
		rest string
	)

	switch c.Name {
	case "new":
		m.newContext()
		rest = c.Args
	case "compact":
		run = m.compactCommand(c.Args)
	case "ro":
		rest = m.readOnlyCommand(c.Sub, c.Args)
	case "skill":
		run = m.skillCommand(c.Sub, c.Args)
	case "resume":
		m.resumeCommand(c.Sub, c.Args)
	default:
		return nil, false
	}
	m.composer.reset()

	if rest != "" {
		return m.startRun(rest), true
	}

	return run, true
}

// newContext starts a fresh conversation. The view is cleared before the agent
// resets, so the guidance reset announces again lands in the fresh transcript
// rather than the one it replaces.
func (m *model) newContext() {
	m.transcript.reset()
	m.usage = nil
	m.vp.GotoBottom()
	m.agent.Reset()
}

// readOnly reports whether the session is read-only.
func (m *model) readOnly() bool {
	return m.mode.ReadOnly()
}

// readOnlyCommand handles /ro.
func (m *model) readOnlyCommand(sub, args string) string {
	on := !m.readOnly()
	switch sub {
	case "":
		// The space form used to set the mode; saying so beats sending "off"
		// to the model as a task.
		if word, _, _ := strings.Cut(args, " "); word == "on" || word == "off" {
			m.transcript.add(block{kind: blockNote, text: "usage: /ro:" + word + " [prompt]"})
			return ""
		}
	case "on":
		on = true
	case "off":
		on = false
	default:
		m.transcript.add(block{kind: blockNote, text: "usage: /ro [prompt], or /ro:on and /ro:off"})
		return ""
	}

	if !m.setReadOnly(on) {
		// The task is dropped with the mode: running it writable would be the
		// opposite of what the command asked for.
		return ""
	}

	return args
}

// setReadOnly applies the posture and reports whether it could.
func (m *model) setReadOnly(on bool) bool {
	if !m.mode.Available() {
		m.transcript.add(block{kind: blockNotice, text: "read-only mode needs bwrap on PATH, which only Linux has"})
		return false
	}
	if m.busy() {
		return false
	}

	m.mode.SetReadOnly(on)
	if m.agent != nil {
		m.agent.RecordConfig()
	}

	return true
}
