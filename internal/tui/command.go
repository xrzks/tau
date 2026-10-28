package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

// command is a slash command typed at the prompt. A command is the whole
// prompt: a slash on its own line inside a longer message is ordinary text.
type command struct {
	name string
	args string
}

func parseCommand(input string) (command, bool) {
	line := strings.TrimSpace(input)
	if strings.Contains(line, "\n") {
		return command{}, false
	}
	rest, ok := strings.CutPrefix(line, "/")
	if !ok {
		return command{}, false
	}

	name, args, _ := strings.Cut(rest, " ")

	return command{name: name, args: strings.TrimSpace(args)}, true
}

// commandSpec is one entry in the slash-command table.
type commandSpec struct {
	name string
	desc string
}

var commandList = []commandSpec{
	{name: "new", desc: "start a new context and clear the transcript"},
	{name: "ro", desc: "toggle read-only mode: sandboxed bash, no write or edit"},
	{name: "skill", desc: "run a skill from ~/.agents/skills"},
}

// commandPrefix returns what has been typed after the slash while the prompt
// is still a bare command name. A newline, a space or an exact name ends the
// name: the first two mean the prompt is text or has arguments, and the last
// means Enter should run the command rather than the completion menu offering
// it back.
func commandPrefix(input string) (string, bool) {
	line := strings.TrimSpace(input)
	if strings.ContainsAny(line, " \n") {
		return "", false
	}
	prefix, ok := strings.CutPrefix(line, "/")
	if !ok {
		return "", false
	}
	for _, spec := range commandList {
		if spec.name == prefix {
			return "", false
		}
	}

	return prefix, true
}

// matchCommands filters names by prefix.
func matchCommands(prefix string, list []commandSpec) []commandSpec {
	var out []commandSpec
	for _, spec := range list {
		if strings.HasPrefix(spec.name, prefix) {
			out = append(out, spec)
		}
	}

	return out
}

// completionKind distinguishes the two things the menu can offer: a command
// name or a path from the working directory.
type completionKind int

const (
	completionCommand completionKind = iota
	completionSkill
	completionFile
)

// completion is one row of the menu.
type completion struct {
	name string
	desc string
	kind completionKind
}

// completions is the menu's contents: empty while a run is live, files while
// the cursor sits in an @mention, and commands while the prompt is being typed
// as a command name.
func (m *model) completions() []completion {
	if m.busy() {
		return nil
	}
	if mention, ok := m.mention(); ok {
		return m.fileCompletions(mention.query)
	}
	if prefix, ok := m.skillPrefix(); ok {
		return m.skillCompletions(prefix)
	}
	prefix, ok := commandPrefix(m.input.Value())
	if !ok {
		return nil
	}

	specs := matchCommands(prefix, commandList)
	out := make([]completion, len(specs))
	for i, spec := range specs {
		out[i] = completion{name: spec.name, desc: spec.desc, kind: completionCommand}
	}

	return out
}

// selectedCompletion is the highlighted match, or false when the menu is
// closed. The index is clamped so a shorter match list never drops the
// highlight.
func (m *model) selectedCompletion() (completion, bool) {
	matches := m.completions()
	if len(matches) == 0 {
		return completion{}, false
	}

	return matches[clamp(m.comp, 0, len(matches)-1)], true
}

// acceptCompletion replaces what the menu completed with the selected item: a
// partial command name becomes the exact name, and an @mention becomes the
// file's path. It reports what it accepted so Enter can tell a command that
// should run from a mention that should stay in the prompt.
func (m *model) acceptCompletion() (completion, bool) {
	item, ok := m.selectedCompletion()
	if !ok {
		return completion{}, false
	}

	switch item.kind {
	case completionCommand:
		m.input.SetValue("/" + item.name)
	case completionSkill:
		m.input.SetValue("/skill " + item.name)
	case completionFile:
		mention, ok := m.mention()
		if !ok {
			return completion{}, false
		}
		m.replaceMention(mention, "@"+item.name)
	}
	m.comp = 0

	return item, true
}

// moveCompletion moves the highlight, wrapping at both ends.
func (m *model) moveCompletion(delta int) bool {
	matches := m.completions()
	if len(matches) == 0 {
		return false
	}
	m.comp = ((m.comp+delta)%len(matches) + len(matches)) % len(matches)

	return true
}

// maxCompletionRows bounds the menu so a broad @ query cannot push the prompt
// off the screen. The window follows the highlight.
const maxCompletionRows = 8

// completionLines renders the menu directly under the rule that opens the
// input area, above the prompt. The highlighted row
// takes a marker, which keeps the selection readable without colour; the name
// and description carry the rest.
func (m *model) completionLines(width int) []string {
	if m.filePickerLoading() {
		return []string{padWith(styleCompletionDesc.Render("  Loading files..."), width, styleBase)}
	}
	matches := m.completions()
	if len(matches) == 0 {
		return nil
	}
	sel := clamp(m.comp, 0, len(matches)-1)

	start := 0
	if sel >= maxCompletionRows {
		start = sel - maxCompletionRows + 1
	}
	end := min(len(matches), start+maxCompletionRows)

	lines := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		item := matches[i]
		mark := "  "
		if i == sel {
			mark = styleCompletionMark.Render("› ")
		}
		name := item.name
		if item.kind == completionCommand {
			name = "/" + name
		}
		line := mark + styleCompletionName.Render(name)
		if item.desc != "" {
			line += "  " + styleCompletionDesc.Render(item.desc)
		}
		lines = append(lines, padWith(line, width, styleBase))
	}

	return lines
}

// runCommand executes a command instead of sending the line to the model.
// Commands report failure as a notice; success is what the run did. The
// returned command is the run to start, if the command starts one. A name that
// is not a command is reported as unhandled and left in the prompt, so the line
// goes to the model as ordinary text: a path or a shell line is a prompt too.
func (m *model) runCommand(cmd command) (tea.Cmd, bool) {
	var run tea.Cmd

	switch cmd.name {
	case "new":
		m.newContext()
	case "ro":
		m.readOnlyCommand(cmd.args)
	case "skill":
		run = m.skillCommand(cmd.args)
	default:
		return nil, false
	}
	m.input.Reset()

	return run, true
}

// newContext starts a fresh conversation. The last token readout goes too: it
// described the context that is now gone.
func (m *model) newContext() {
	m.agent.Reset()
	m.blocks = nil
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
func (m *model) readOnlyCommand(args string) {
	if m.mode == nil {
		m.addBlock(block{kind: blockNotice, text: "read-only mode needs bwrap on PATH"})
		return
	}

	on := !m.mode.ReadOnly()
	switch args {
	case "":
	case "on":
		on = true
	case "off":
		on = false
	default:
		m.addBlock(block{kind: blockNotice, text: "usage: /ro [on|off]"})
		return
	}
	m.mode.SetReadOnly(on)
}
