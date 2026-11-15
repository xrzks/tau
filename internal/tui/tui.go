// Package tui is tau's inline front end: a prompt under the shell line, one
// status line while a run works, and the question and its answer printed into
// the terminal's scrollback, where they stay after tau exits.
package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/apply"
	"github.com/xrzks/tau/internal/catalog"
	"github.com/xrzks/tau/internal/change"
	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

// Options wires the front end to the agent factory.
type Options struct {
	NewAgent func(agent.Events, tool.Asker, tool.Reviewer) *agent.Agent
	Model    string
	// ReasoningEffort is the thinking level ctrl+t cycles from.
	ReasoningEffort string
	// Notices are printed once, before the prompt: the sandbox state and a
	// resume.
	Notices []string
	// History is a resumed conversation; its last exchange is printed so the
	// follow-up has something to follow.
	History []openai.Message
	// First is a question to send as soon as the prompt is up.
	First string
	// Changes are the edits the model stages, or nil in a read-only session.
	Changes *change.Set
	// Catalog is the user's commands and skills, run as /name.
	Catalog *catalog.Catalog
	// Applier makes the changes the user approves.
	Applier apply.Applier
	// Yes applies staged changes without review.
	Yes bool
}

// thinkingLevels are the effort levels ctrl+t cycles through, in increasing
// order.
var thinkingLevels = []string{"low", "high", "max"}

// spinnerFrames drive the status line.
var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

const spinnerInterval = 100 * time.Millisecond

// fallbackWidth is used before the terminal has reported its size.
const fallbackWidth = 80

type spinnerTickMsg struct{}

// eventMsg carries one loop event.
type eventMsg struct{ event agent.Event }

// startMsg sends the question tau was started with.
type startMsg struct{ text string }

type model struct {
	ctx  context.Context
	opts Options

	agent  *agent.Agent
	input  textarea.Model
	width  int
	height int
	effort string

	run runner
	// status names what the run is doing, for the status line.
	status string
	// inCalls is set while the last lines printed are tool calls, which
	// closeCalls separates from what comes next.
	inCalls bool
	// answer is the text streamed since it was last printed.
	answer strings.Builder
	// live caches the rendered tail of answer.
	live liveRender

	ask      askPane
	review   reviewPane
	mentions mentionMenu
	commands commandMenu
	// report is what the user did with the last turn's changes, sent to the
	// model ahead of the next question.
	report string
	// steers are the messages sent to the run in flight that the model has not
	// read yet, and followUps the questions queued for after it, oldest first.
	steers    []string
	followUps []string

	// events carries the agent's events to the program, and out carries what
	// is printed into scrollback, each from its own goroutine and in order.
	events *eventPump
	out    *printer

	started  bool
	quitting bool
	spinner  int
}

func newModel(ctx context.Context, opts Options) *model {
	in := textarea.New()
	in.ShowLineNumbers = false
	in.DynamicHeight = true
	in.MinHeight = 1
	in.MaxHeight = 8
	in.MaxContentHeight = 10000
	in.SetStyles(inputStyles())
	in.SetPromptFunc(2, func(info textarea.PromptInfo) string {
		if info.LineNumber == 0 {
			return "› "
		}

		return "  "
	})
	in.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("shift+enter", "alt+enter", "ctrl+j"))
	in.Focus()

	return &model{
		ctx:    ctx,
		opts:   opts,
		input:  in,
		effort: opts.ReasoningEffort,
		events: newEventPump(),
		out:    newPrinter(),
	}
}

func (m *model) Init() tea.Cmd { return nil }

// Update handles one message.
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.input.SetWidth(max(1, m.width))
		if m.ask.open {
			m.ask.resize(m.askWidth(), m.height)
		}
		if !m.started {
			// The first size is the first moment anything can be laid out, so
			// the startup notices and the first question wait for it.
			m.started = true
			return m, m.start()
		}
		return m, nil

	case startMsg:
		return m, m.submit(msg.text)

	case askMsg:
		return m, m.startAsk(msg)

	case reviewMsg:
		return m, m.startReview(msg.paths, msg.reply)

	case filesListedMsg:
		m.acceptFiles(msg)
		return m, nil

	case eventMsg:
		return m, m.handleEvent(msg.event)

	case spinnerTickMsg:
		if !m.run.busy() {
			return m, nil
		}
		m.spinner = (m.spinner + 1) % len(spinnerFrames)
		return m, spinnerTick()

	case tea.KeyPressMsg:
		return m, m.handleKey(msg)
	}

	if m.ask.open {
		return m, m.updateAsk(msg)
	}
	if m.review.open {
		if m.review.noting {
			var cmd tea.Cmd
			m.review.note, cmd = m.review.note.Update(msg)
			return m, cmd
		}
		return m, nil
	}

	return m, m.updateInput(msg)
}

// updateInput feeds one message to the prompt and keeps the @ menu in step
// with it.
func (m *model) updateInput(msg tea.Msg) tea.Cmd {
	before := m.input.Value()
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)

	return tea.Batch(cmd, m.afterEdit(before))
}

// start prints what the session starts with and sends the first question.
func (m *model) start() tea.Cmd {
	for _, n := range m.opts.Notices {
		m.print(noteLine(n))
	}
	for _, n := range m.shadowNotes() {
		m.print(noteLine(n))
	}
	if q, a := lastExchange(m.opts.History); q != "" {
		m.printQuestion(q)
		m.printAnswer(a)
	}
	if m.opts.First == "" {
		return nil
	}

	return func() tea.Msg { return startMsg{text: m.opts.First} }
}

// handleKey routes one key.
func (m *model) handleKey(msg tea.KeyPressMsg) tea.Cmd {
	if m.ask.open {
		return m.askKey(msg)
	}
	if m.review.open {
		return m.reviewKey(msg)
	}
	if m.mentionKey(msg.String()) || m.commandKey(msg.String()) {
		return nil
	}

	switch msg.String() {
	case "ctrl+c":
		switch {
		case m.input.Value() != "":
			m.input.Reset()
		case m.run.busy():
			m.run.interrupt()
		default:
			return m.quit()
		}
		return nil

	case "ctrl+d":
		if !m.run.busy() && m.input.Value() == "" {
			return m.quit()
		}

	case "esc":
		if m.run.busy() {
			m.run.interrupt()
		} else {
			m.input.Reset()
		}
		return nil

	case "ctrl+t":
		// The run reads the effort as it goes, so it changes between runs only.
		if !m.run.busy() {
			m.cycleThinking()
		}
		return nil

	case "enter":
		text := m.takeInput()
		if m.run.busy() {
			m.steer(text)
			return nil
		}
		return m.submit(text)

	case "tab":
		if m.run.busy() {
			m.queue(m.takeInput())
			return nil
		}
	}

	return m.updateInput(msg)
}

// takeInput empties the prompt and returns what it held.
func (m *model) takeInput() string {
	text := m.input.Value()
	m.input.Reset()
	m.stopListing()
	m.mentions.active = false

	return text
}

// steer sends text to the run in flight. The model reads it once the calls it
// is making are answered, or straight after the answer it is giving. A /name
// waits for the run to end instead: it stands for a prompt of its own.
func (m *model) steer(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if name, _ := firstWord(text); isCommand(name, m.commandNames()) {
		m.queue(text)
		return
	}
	if m.opts.Changes != nil {
		m.opts.Changes.Mention(text)
	}
	m.steers = append(m.steers, text)
	m.agent.Steer(text)
}

// queue keeps text to submit once the run in flight ends.
func (m *model) queue(text string) {
	if text = strings.TrimSpace(text); text != "" {
		m.followUps = append(m.followUps, text)
	}
}

// sendFollowUp submits the oldest queued follow-up, and the next one whenever
// a follow-up starts no run, such as a refused command. A follow-up that
// opens the /apply panel hands the rest back to the prompt.
func (m *model) sendFollowUp() tea.Cmd {
	var cmds []tea.Cmd
	for len(m.followUps) > 0 && !m.run.busy() && !m.quitting {
		if m.review.open {
			m.restoreQueued()
			break
		}
		text := m.followUps[0]
		m.followUps = m.followUps[1:]
		cmds = append(cmds, m.submit(text))
	}

	return tea.Batch(cmds...)
}

// restoreQueued puts the follow-ups no run will send back in the prompt, ahead
// of whatever is typed there, so nothing the user wrote is lost.
func (m *model) restoreQueued() {
	if len(m.followUps) == 0 {
		return
	}
	parts := m.followUps
	if typed := strings.TrimSpace(m.input.Value()); typed != "" {
		parts = append(parts, typed)
	}
	m.input.SetValue(strings.Join(parts, "\n\n"))
	m.followUps = nil
}

// submit runs one prompt: a built-in command, a command or skill from the
// catalog, or a question for the model.
func (m *model) submit(text string) tea.Cmd {
	text = strings.TrimSpace(text)
	name, rest := firstWord(text)
	switch {
	case text == "":
		return nil
	case (name == "/exit" || name == "/quit" || name == "/apply") && rest != "":
		m.print(errorLine(name + " takes no arguments"))

		return nil
	case name == "/exit" || name == "/quit":
		return m.quit()
	case name == "/apply":
		return m.openApply()
	case name == "/new":
		m.agent.Reset()
		m.report = ""
		m.print(noteLine("new conversation"))
		if rest == "" {
			return nil
		}

		return m.submit(rest)
	}

	// The scrollback shows what was typed; the model gets what /name stands
	// for.
	input := text
	if prompt, ok, err := m.opts.Catalog.Expand(text); ok {
		if err != nil {
			m.print(errorLine(err.Error()))

			return nil
		}
		input = prompt
	} else if isCommand(name, m.commandNames()) {
		m.print(errorLine("unknown command " + name))

		return nil
	}

	m.printQuestion(text)
	if m.opts.Changes != nil {
		m.opts.Changes.Mention(input)
	}
	// What the user did with the last changes reaches the model with the
	// question, not on screen: the scrollback already shows it.
	if m.report != "" {
		input = m.report + "\n\n" + input
		m.report = ""
	}

	return m.startRun(input)
}

// builtins are the slash words submit handles itself, ahead of the catalog.
var builtins = []catalog.Entry{
	{Name: "apply", Description: "review the staged edits and apply them"},
	{Name: "exit", Description: "quit"},
	{Name: "new", Description: "start a fresh conversation, optionally with a question"},
	{Name: "quit", Description: "quit"},
}

// commandEntries are the built-ins, then the catalog's entries that they do
// not shadow.
func (m *model) commandEntries() []catalog.Entry {
	entries := append([]catalog.Entry(nil), builtins...)
	for _, e := range m.opts.Catalog.Entries() {
		if !slices.ContainsFunc(builtins, func(b catalog.Entry) bool { return b.Name == e.Name }) {
			entries = append(entries, e)
		}
	}

	return entries
}

// shadowNotes say which of the user's entries /name cannot reach, so a name
// that runs something else is not a surprise.
func (m *model) shadowNotes() []string {
	var notes []string
	for _, e := range m.opts.Catalog.Entries() {
		if slices.ContainsFunc(builtins, func(b catalog.Entry) bool { return b.Name == e.Name }) {
			kind := "command"
			if e.Kind == catalog.Skill {
				kind = "skill"
			}
			notes = append(notes, fmt.Sprintf("/%s: the built-in hides your %s of the same name", e.Name, kind))
		}
	}
	for _, name := range m.opts.Catalog.Hidden() {
		notes = append(notes, fmt.Sprintf("/%s: the command hides the skill of the same name", name))
	}

	return notes
}

// commandNames are every /name submit runs.
func (m *model) commandNames() []string {
	var names []string
	for _, e := range m.commandEntries() {
		names = append(names, "/"+e.Name)
	}

	return names
}

// firstWord splits text at its first space or line break.
func firstWord(text string) (word, rest string) {
	i := strings.IndexFunc(text, unicode.IsSpace)
	if i < 0 {
		return text, ""
	}

	return text[:i], strings.TrimSpace(text[i:])
}

// isCommand reports whether name looks like a mistyped one of commands: the
// start of one, like /ap, or one letter off, like /exti or /aply. Any other
// slash word, such as /tmp or /etc/hosts, opens a question.
func isCommand(name string, commands []string) bool {
	if len(name) < 2 || name[0] != '/' {
		return false
	}
	for _, c := range commands {
		if strings.HasPrefix(c, name) || oneEdit(name, c) {
			return true
		}
	}

	return false
}

// oneEdit reports whether a and b differ by at most one inserted, deleted,
// replaced or swapped neighbouring byte.
func oneEdit(a, b string) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	if len(b)-len(a) > 1 {
		return false
	}
	i := 0
	for i < len(a) && a[i] == b[i] {
		i++
	}
	if i == len(a) {
		return true
	}
	if len(a) < len(b) {
		return a[i:] == b[i+1:]
	}

	return a[i+1:] == b[i+1:] ||
		i+1 < len(a) && a[i] == b[i+1] && a[i+1] == b[i] && a[i+2:] == b[i+2:]
}

// quit leaves the prompt once everything queued for scrollback is printed.
func (m *model) quit() tea.Cmd {
	if m.opts.Changes != nil {
		if n := m.opts.Changes.Len(); n > 0 {
			m.print(noteLine(fmt.Sprintf("%d staged %s discarded", n, plural(n, "change", "changes"))))
		}
	}
	m.quitting = true
	m.run.interrupt()
	m.out.quit()

	return nil
}

// cycleThinking moves to the next thinking level, passes it to the agent and
// says so: nothing on screen shows the level otherwise.
func (m *model) cycleThinking() {
	next := thinkingLevels[0]
	for i, level := range thinkingLevels {
		if level == m.effort {
			next = thinkingLevels[(i+1)%len(thinkingLevels)]

			break
		}
	}
	m.effort = next
	m.agent.SetReasoningEffort(next)
	m.print(noteLine("thinking: " + next))
}

// View draws the live region under the scrollback: the form, the /apply panel,
// the status line, the answer as it streams, or the prompt, with a reminder
// under it while changes are staged.
func (m *model) View() tea.View {
	switch {
	case m.quitting:
		// Whatever is drawn last stays on screen, and the scrollback above it
		// already says everything.
		return tea.NewView("")
	case m.ask.open:
		return tea.NewView(m.ask.view())
	case m.review.open:
		return tea.NewView(m.reviewView())
	case m.run.busy():
		return tea.NewView(m.busyView())
	}

	if menu := m.menuView(); menu != "" {
		return tea.NewView(m.input.View() + "\n" + menu)
	}
	if line := m.stagedLine(); line != "" {
		return tea.NewView(m.input.View() + "\n" + line)
	}

	return tea.NewView(m.input.View())
}

// busyView is the status line, or the answer as it streams, over what waits
// on the run and the prompt that steers it.
func (m *model) busyView() string {
	rows := m.queuedLines()
	rows = append(rows, m.input.View())
	if menu := m.menuView(); menu != "" {
		rows = append(rows, menu)
	}
	bottom := strings.Join(rows, "\n")
	if m.answer.Len() > 0 {
		// A blank line keeps the answer apart from the prompt.
		height := max(1, m.height-2-strings.Count(bottom, "\n")-1)
		return m.live.tail(m.answer.String(), m.renderWidth(), height) + "\n\n" + bottom
	}
	line := styleSpinner.Render(spinnerFrames[m.spinner]) + " " + styleIndicator.Render(m.status)

	return ansi.Truncate(line, max(1, m.width), "…") + "\n" + bottom
}

// menuView is the @ or / menu open under the prompt, or empty.
func (m *model) menuView() string {
	if menu := m.mentionView(); menu != "" {
		return menu
	}

	return m.commandView()
}

// queuedLines list, one line each, the messages the model has yet to read and
// then the questions that wait for the run to end.
func (m *model) queuedLines() []string {
	var lines []string
	add := func(label, text string) {
		first, _, _ := strings.Cut(text, "\n")
		line := styleNoteMark.Render("↳ ") + styleIndicator.Render(label+": ") + styleNoteText.Render(first)
		lines = append(lines, ansi.Truncate(line, max(1, m.width), "…"))
	}
	for _, text := range m.steers {
		add("steering", text)
	}
	for _, text := range m.followUps {
		add("queued", text)
	}

	return lines
}

// renderWidth is the width the answer is laid out in.
func (m *model) renderWidth() int {
	if m.width <= 0 {
		return fallbackWidth
	}

	return m.width
}

// print queues lines for the scrollback.
func (m *model) print(lines ...string) {
	m.out.push(strings.Join(lines, "\n"))
}

// printQuestion echoes a question into the scrollback the way it was typed,
// followed by a blank line that separates it from the answer.
func (m *model) printQuestion(text string) {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		mark := "  "
		if i == 0 {
			mark = "› "
		}
		lines[i] = styleQuestionMark.Render(mark) + styleQuestion.Render(line)
	}
	m.print(append(lines, "")...)
}

// printAnswer renders Markdown into the scrollback, followed by a blank line
// that separates it from the next question.
func (m *model) printAnswer(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	m.closeCalls()
	m.print(append(renderMarkdown(text, m.renderWidth()), "")...)
}

// printCall records a tool call in the scrollback as it starts, so the steps
// behind an answer stay visible above it. Consecutive calls print as one block.
func (m *model) printCall(c agent.Call) {
	line := styleCallMark.Render("● ") + styleCallName.Render(c.Part.Name)
	if c.Summary != "" {
		line += " " + styleCallArgs.Render(c.Summary)
	}
	m.print(ansi.Truncate(line, m.renderWidth(), "…"))
	m.inCalls = true
}

// closeCalls ends a block of tool calls with a blank line.
func (m *model) closeCalls() {
	if m.inCalls {
		m.print("")
		m.inCalls = false
	}
}

// noteLine is a quiet line about the session, not part of an answer.
func noteLine(text string) string {
	return styleNoteMark.Render("· ") + styleNoteText.Render(text)
}

// errorLine reports a run that failed.
func errorLine(text string) string {
	return styleNoticeMark.Render("✗ ") + styleNoticeText.Render(text)
}

// lastExchange is the last question in a conversation and the answer the model
// gave it.
func lastExchange(history []openai.Message) (string, string) {
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Role != openai.RoleUser {
			continue
		}
		var answer strings.Builder
		for _, m := range history[i+1:] {
			if m.Role == openai.RoleAssistant && strings.TrimSpace(m.Text) != "" {
				answer.Reset()
				answer.WriteString(m.Text)
			}
		}

		return history[i].Text, answer.String()
	}

	return "", ""
}

func spinnerTick() tea.Cmd {
	return tea.Tick(spinnerInterval, func(time.Time) tea.Msg { return spinnerTickMsg{} })
}

// Run starts the prompt and returns when the user leaves it.
func Run(opts Options) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	m := newModel(ctx, opts)
	p := tea.NewProgram(m, tea.WithContext(ctx), tea.WithColorProfile(colorProfile(os.Environ())))
	m.agent = opts.NewAgent(m.events.push, asker(p), reviewer(p))

	done := make(chan struct{})
	defer close(done)
	go m.events.run(done, func(e agent.Event) { p.Send(eventMsg{event: e}) })
	go m.out.run(done, p.Println, p.Quit)

	_, err := p.Run()
	if errors.Is(err, tea.ErrProgramKilled) {
		return nil
	}

	return err
}

// colorProfile picks the profile the renderer downsamples to.
func colorProfile(env []string) colorprofile.Profile {
	p := colorprofile.Detect(os.Stdout, env)
	if p < colorprofile.ANSI {
		return p // no tty, or TERM=dumb: nothing to upgrade
	}
	for i := len(env) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(env[i], "COLORTERM="); ok {
			switch strings.ToLower(v) {
			case "truecolor", "24bit":
				return colorprofile.TrueColor
			}

			break
		}
	}

	return p
}
