package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	cmd "github.com/xrzks/tau/internal/command"
)

// runCommand executes a command instead of sending the line to the model.
// Commands report failure as a notice; success is what the run did. The
// returned command is the run to start, if the command starts one. A name that
// is not a command is reported as unhandled and left in the prompt, so the line
// goes to the model as ordinary text: a path or a shell line is a prompt too.
//
// A command consumes only the words it understands; the rest of the line is a
// prompt and starts a run, so /ro explore the repo switches mode and sends
// "explore the repo". /compact holds its prompt until the summary has landed:
// the two would otherwise write the transcript at the same time.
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
	default:
		return nil, false
	}
	m.composer.reset()

	if rest != "" {
		return m.startRun(rest), true
	}

	return run, true
}

// newContext starts a fresh conversation. The last token readout goes too: it
// described the context that is now gone.
func (m *model) newContext() {
	m.agent.Reset()
	m.transcript.reset()
	m.usage = nil
	m.vp.GotoBottom()
}

// readOnly reports whether the session is read-only. Without a mode there is no
// sandbox on this host, so the answer is always no.
func (m *model) readOnly() bool {
	return m.mode.ReadOnly()
}

// readOnlyCommand handles /ro. The mode is a session property: /new keeps it, a
// restart clears it, and the status line shows it. Read-only is enforced by
// spawning bash inside a sandbox and withholding write and edit, so without one
// the command refuses rather than offering a switch that changes nothing.
//
// /ro toggles the mode; /ro:on and /ro:off set it. The rest of the line is the
// prompt, which the caller sends as the turn. The mode is named after a colon
// so the prompt can start with any word, including "on".
func (m *model) readOnlyCommand(sub, args string) string {
	on := !m.readOnly()
	switch sub {
	case "":
		// The space form used to set the mode; saying so beats sending "off"
		// to the model as a task.
		if word, _, _ := strings.Cut(args, " "); word == "on" || word == "off" {
			m.transcript.add(block{kind: blockNotice, text: "usage: /ro:" + word + " [prompt]"})
			return ""
		}
	case "on":
		on = true
	case "off":
		on = false
	default:
		m.transcript.add(block{kind: blockNotice, text: "usage: /ro [prompt], or /ro:on and /ro:off"})
		return ""
	}

	if !m.setReadOnly(on) {
		// The task is dropped with the mode: running it writable would be the
		// opposite of what the command asked for.
		return ""
	}

	return args
}

// setReadOnly applies the posture and reports whether it could. Without a
// sandbox the mode cannot be enforced, so nothing is flipped and the reason is
// shown instead.
//
// The mode only changes between runs: a live run keeps the posture it started
// with, so a flip mid-run would leave the tool calls it has already planned
// running under a rule the model was never told about. A flip while busy is
// ignored without a notice: the key is a routine miss, not an error worth
// writing into the transcript.
func (m *model) setReadOnly(on bool) bool {
	if m.mode == nil {
		m.transcript.add(block{kind: blockNotice, text: "read-only mode needs bwrap on PATH"})
		return false
	}
	if m.busy() {
		return false
	}

	m.mode.SetReadOnly(on)

	return true
}
