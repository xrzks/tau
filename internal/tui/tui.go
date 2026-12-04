// Package tui is tau's full-screen front end: the conversation in a view that
// scrolls, over a status line while a run works and the prompt with the model
// and its thinking level at its end. It
// takes the alternate screen, so the terminal is left as it was when tau exits;
// the conversation lives on in the session, which -c and /resume continue.
package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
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
	"github.com/xrzks/tau/internal/catalog"
	"github.com/xrzks/tau/internal/change"
	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

// Options wires the front end to the agent factory.
type Options struct {
	// Input and Output are the terminal the prompt reads keys from and draws
	// on.
	Input    io.Reader
	Output   io.Writer
	NewAgent func(agent.Events, tool.Asker) *agent.Agent
	Model    string
	// ReasoningEffort is the thinking level ctrl+t cycles from.
	ReasoningEffort string
	// Notices are printed once, before the prompt: the sandbox state and a
	// resume.
	Notices []string
	// History is a resumed conversation, printed whole so the follow-up has
	// something to follow.
	History []openai.Message
	// First is a question to send as soon as the prompt is up.
	First string
	// Draft is text left in the prompt, unsent, as it comes up.
	Draft string
	// Changes are the files the model changed that the user has not kept or
	// reverted yet, or nil in a read-only session.
	Changes *change.Set
	// ContextWindow is the model's context window in tokens, which the meter
	// at the end of the prompt measures the conversation against, or zero for
	// no meter.
	ContextWindow int
	// Catalog is the user's commands and skills, run as /name.
	Catalog *catalog.Catalog
	// Pick opens the /resume picker as the prompt comes up, with First left
	// in the prompt to send once a session is chosen.
	Pick bool
	// Sessions lists the sessions /resume offers, the most recently used
	// first, and Resume switches to the one at path, closing the current one.
	// New starts a session of its own and closes the current one. Without
	// them, /resume and /new are refused.
	Sessions func() ([]agent.SessionInfo, error)
	Resume   func(path string) (Resumed, error)
	New      func() (Resumed, error)
}

// Resumed is the session /resume or /new switched to: the agent to run it, the
// conversation it continues and the changes it will collect.
type Resumed struct {
	// ID names the session, as the notice printing the switch says it.
	ID       string
	NewAgent func(agent.Events, tool.Asker) *agent.Agent
	History  []openai.Message
	Changes  *change.Set
}

// thinkingLevels are the effort levels ctrl+t cycles through, in increasing
// order.
var thinkingLevels = []string{"low", "high", "max"}

// spinnerFrames drive the prompt while a run works.

const spinnerInterval = 100 * time.Millisecond

// The prompt's placeholder says what typing does: ask, or steer the run.
const (
	idlePlaceholder = "ask anything · / commands · @ files"
	busyPlaceholder = "steer the run, or tab to queue"
)

// fallbackWidth is used before the terminal has reported its size.
const fallbackWidth = 80

// spinnerTickMsg advances the spinner of one run. Each run starts its own
// ticks, so ticks left from an earlier run carry its number and stop instead
// of doubling the pace.
type spinnerTickMsg struct{ run int }

// eventMsg carries one loop event.
type eventMsg struct{ event agent.Event }

// startMsg sends the question tau was started with.
type startMsg struct{ text string }

// stopMsg reports that Run's context was cancelled, as main does on an
// interrupt sent by another process (the terminal's ctrl+c is a key), a
// termination, or the terminal going away.
type stopMsg struct{}

// quitNowMsg ends the wait for an interrupted run to finish.
type quitNowMsg struct{}

// quitGrace bounds how long quitting waits for the run in flight to finish
// once it is cancelled: long enough for its commands to be killed and its
// turn recorded, short enough that a stuck one does not keep tau open.
const quitGrace = 5 * time.Second

type model struct {
	ctx  context.Context
	opts Options

	agent *agent.Agent
	// asker is what the agent's ask tool puts its forms through, kept for the
	// agent /resume makes.
	asker  tool.Asker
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
	// live caches the rendered answer as it streams.
	live liveRender
	// log is the conversation on screen.
	log transcript
	// runStarted is when the run in flight began, and lastEvent when the
	// model last sent something. lastEvent is what tells a live stream from a
	// dead one: the spinner runs on a clock, the events run on the wire.
	runStarted time.Time
	lastEvent  time.Time
	// received counts the characters the model streamed in this run, so the
	// status line can show progress the clock cannot fake.
	received int
	// toolCalls counts the announced calls still running. The model is quiet
	// while a tool runs, so that quiet is not a stalled stream.
	toolCalls int
	// liveCalls are the call rows still running, oldest first, so the call
	// that ends first settles its own line.
	liveCalls []*callRow

	ask      askPane
	review   reviewPane
	mentions mentionMenu
	commands commandMenu
	picker   sessionPicker
	// report is what the user did with the last turn's changes, sent to the
	// model ahead of the next question.
	report string
	// contextUsed is how many tokens the conversation's latest step filled
	// the context with, or zero before one reported it.
	contextUsed int
	// compacting is set while /compact runs, so what is typed meanwhile waits
	// for it instead of steering it.
	compacting bool
	// steers are the messages sent to the run in flight that the model has not
	// read yet, and followUps the questions queued for after it, oldest first.
	steers    []string
	followUps []string

	// events carries the agent's events to the program from its own
	// goroutine, in order.
	events *eventPump

	started  bool
	quitting bool
	// stopped reports that Run's context ended tau.
	stopped bool
	spinner int
	// frame counts every tick of every run and never wraps, for the pulse,
	// which flows rather than loops.
	frame int
	// runs counts the runs started, so the spinner follows the latest only.
	runs int
}

func newModel(ctx context.Context, opts Options) *model {
	in := textarea.New()
	in.ShowLineNumbers = false
	in.DynamicHeight = true
	in.MinHeight = 1
	in.MaxHeight = 8
	in.MaxContentHeight = 10000
	in.SetStyles(inputStyles())
	in.Placeholder = idlePlaceholder
	in.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("shift+enter", "alt+enter", "ctrl+j"))
	in.Focus()

	m := &model{
		ctx:    ctx,
		opts:   opts,
		input:  in,
		effort: opts.ReasoningEffort,
		events: newEventPump(),
	}
	// The prompt keeps its > and takes two columns; the run's spinner lives on
	// the status row at the end of the transcript instead.
	m.input.SetPromptFunc(askWidth, func(info textarea.PromptInfo) string {
		if info.LineNumber != 0 {
			return strings.Repeat(" ", askWidth)
		}

		return askMark()
	})

	return m
}

func (m *model) Init() tea.Cmd { return nil }

// Update handles one message.
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.resizeInput()
		if m.ask.open {
			m.ask.resize(m.askWidth(), m.askHeight())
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

	case filesListedMsg:
		m.acceptFiles(msg)
		return m, nil

	case eventMsg:
		return m, m.handleEvent(msg.event)

	case spinnerTickMsg:
		if !m.run.busy() || msg.run != m.runs {
			return m, nil
		}
		// A stalled stream freezes the spinner: a glyph that keeps moving
		// while nothing arrives would claim progress that is not happening.
		// The tick still runs, so the wait time on the status line stays
		// current and the spinner resumes on the next event.
		if !m.stalled() {
			m.spinner = (m.spinner + 1) % len(spinnerFrames)
			m.frame++
		}
		return m, spinnerTick(msg.run)

	case stopMsg:
		m.stopped = true
		return m, m.quit()

	case quitNowMsg:
		return m, tea.Quit

	case tea.MouseWheelMsg:
		m.mouse(msg)
		return m, nil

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
	if m.picker.open {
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
	m.printHistory(m.opts.History)
	m.setContext(contextTokens(m.opts.History))
	if m.opts.Draft != "" {
		m.input.SetValue(m.opts.Draft)
	}
	if m.opts.Pick {
		if m.opts.First != "" {
			m.input.SetValue(m.opts.First)
		}
		return m.openPicker("")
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
	if m.picker.open {
		return m.pickerKey(msg)
	}
	if m.mentionKey(msg.String()) || m.commandKey(msg.String()) {
		return nil
	}

	switch msg.String() {
	case "pgup":
		m.scrollBy(-max(1, m.viewportHeight()-2))
		return nil

	case "pgdown":
		m.scrollBy(max(1, m.viewportHeight()-2))
		return nil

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
// waits for the run to end instead: it stands for a prompt of its own. So
// does anything sent while /compact runs, which has no turn to steer.
func (m *model) steer(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if name, _ := firstWord(text); m.compacting || isCommand(name, m.commandNames()) {
		m.queue(text)
		return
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
// a follow-up starts no run, such as a refused command, which waits in the
// prompt to be fixed. A follow-up that opens the /changes panel hands the rest
// back to the prompt.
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
	case (name == "/exit" || name == "/quit" || name == "/changes") && rest != "":
		return m.refuse(name+" takes no arguments", text)
	case name == "/exit" || name == "/quit":
		return m.quit()
	case name == "/changes":
		return m.openChanges()
	case name == "/resume":
		if m.opts.Changes != nil && m.opts.Changes.Len() > 0 {
			return m.refuse("keep or revert the changed files with /changes before resuming another session", text)
		}
		return m.openPicker(rest)
	case name == "/compact":
		return m.compact(rest, text)
	case name == "/new":
		if m.opts.Changes != nil && m.opts.Changes.Len() > 0 {
			return m.refuse("keep or revert the changed files with /changes before starting a new session", text)
		}
		return m.newSession(rest)
	}

	// The transcript shows what was typed; the model gets what /name stands
	// for.
	input := text
	if prompt, ok, err := m.opts.Catalog.Expand(text); ok {
		if err != nil {
			return m.refuse(err.Error(), text)
		}
		input = prompt
	} else if isCommand(name, m.commandNames()) {
		return m.refuse("unknown command "+name, text)
	}

	m.printQuestion(text)
	// What the user did with the last changes reaches the model with the
	// question, not on screen: the transcript already shows it.
	if m.report != "" {
		input = m.report + "\n\n" + input
		m.report = ""
	}

	return m.startRun(input)
}

// refuse reports why text was not sent and puts it back in the prompt, ahead
// of whatever is typed there: a near miss is usually a typo in front of a
// question worth keeping, so it is fixed rather than typed again.
func (m *model) refuse(reason, text string) tea.Cmd {
	m.print(errorLine(reason))
	if typed := strings.TrimSpace(m.input.Value()); typed != "" {
		text += "\n\n" + typed
	}
	m.input.SetValue(text)

	return nil
}

// builtins are the slash words submit handles itself, ahead of the catalog.
var builtins = []catalog.Entry{
	{Name: "changes", Description: "keep or revert tau's changes"},
	{Name: "compact", Description: "summarize the conversation and continue from the summary"},
	{Name: "exit", Description: "quit"},
	{Name: "new", Description: "start a new session, keeping this one for /resume"},
	{Name: "quit", Description: "quit"},
	{Name: "resume", Description: "continue an earlier session in this directory"},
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
	for _, e := range m.opts.Catalog.Overridden() {
		kind := "command"
		if e.Kind == catalog.Skill {
			kind = "skill"
		}
		notes = append(notes, fmt.Sprintf("/%s: the project's %s hides your %s of the same name", e.Name, kind, kind))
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

// quit leaves the screen. A run in flight is cancelled first and given
// quitGrace to finish: leaving at once would let its commands outlive tau and
// cut its transcript short. Its Done event, or the grace running out, quits.
func (m *model) quit() tea.Cmd {
	m.quitting = true
	if !m.run.busy() {
		return tea.Quit
	}
	m.run.interrupt()

	return tea.Tick(quitGrace, func(time.Time) tea.Msg { return quitNowMsg{} })
}

// cycleThinking moves to the next thinking level and passes it to the agent.
// The prompt shows the level.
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
	m.resizeInput()
}

// View draws the screen.
func (m *model) View() tea.View {
	content := ""
	if !m.quitting {
		content = m.screen()
	}
	v := tea.NewView(content)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.WindowTitle = "tau"

	return v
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
		line := strings.Repeat(" ", gutter) + styleNoteMark.Render(markQueued) + styleIndicator.Render(label+": ") + styleNoteText.Render(first)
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

// renderWidth is the width the transcript is laid out in, inside its gutters.
func (m *model) renderWidth() int {
	if m.width <= 0 {
		return fallbackWidth
	}

	return max(1, m.width-2*gutter)
}

// print adds lines to the transcript, wrapped to its width.
func (m *model) print(lines ...string) {
	lines = strings.Split(strings.Join(lines, "\n"), "\n")
	m.printFunc(func(width int) []string { return wrapLines(lines, width) })
}

// printQuestion echoes a question into the transcript the way it was typed,
// followed by a blank line that separates it from the answer.
func (m *model) printQuestion(text string) {
	lines := strings.Split(printable(text), "\n")
	for i, line := range lines {
		mark := strings.Repeat(" ", askWidth)
		if i == 0 {
			mark = askMark()
		}
		lines[i] = mark + styleQuestion.Render(line)
	}
	m.print(append(lines, "")...)
}

// printAnswer renders Markdown into the transcript, followed by a blank line
// that separates it from the next question.
func (m *model) printAnswer(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	m.closeCalls()
	m.printFunc(func(width int) []string { return append(renderMarkdown(text, width), "") })
}

// printCall records a tool call in the transcript as it starts, so the steps
// behind an answer stay visible above it. Consecutive calls print as one block.
// An announced call keeps spinning on its own line until it finishes.
func (m *model) printCall(c agent.Call) {
	// The name and summary are the model's words, so they are cleaned like its
	// answer.
	row := &callRow{call: c, started: time.Now(), running: c.Started}
	row.entry = m.log.addLive(func(width int) []string {
		return []string{m.callLine(row, width)}
	})
	if c.Started {
		m.liveCalls = append(m.liveCalls, row)
	}
	m.inCalls = true
}

// settleCall ends the oldest running call's line: its mark goes back to ● and
// it stops counting, leaving the step itself in the transcript.
func (m *model) settleCall() {
	if len(m.liveCalls) == 0 {
		return
	}
	row := m.liveCalls[0]
	m.liveCalls = m.liveCalls[1:]
	row.running = false
	row.entry.settle()
}

// settleCalls ends every running call, for a run that is over.
func (m *model) settleCalls() {
	for len(m.liveCalls) > 0 {
		m.settleCall()
	}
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
	return styleNoteMark.Render(markNote) + styleNoteText.Render(printable(text))
}

// errorLine reports a run that failed.
func errorLine(text string) string {
	return styleNoticeMark.Render(markError) + styleNoticeText.Render(printable(text))
}

// printHistory prints a resumed conversation the way it ran: every question,
// the steps behind each answer, and the answers. What tau sent with a question
// on the user's behalf, such as a review's verdicts, stays off the screen as it
// did when the question was asked. A compacted conversation starts with a note
// in place of the request and the summary as its answer, since the screen no
// longer holds what it summarizes.
func (m *model) printHistory(history []openai.Message) {
	for _, msg := range history {
		switch msg.Role {
		case openai.RoleUser:
			if msg.Text == agent.CompactNote {
				m.closeCalls()
				m.print(noteLine("conversation compacted: the model continues from this summary"), "")
				continue
			}
			if q := stripReview(msg.Text); q != "" {
				m.closeCalls()
				m.printQuestion(q)
			}
		case openai.RoleAssistant:
			m.printAnswer(msg.Text)
			for _, c := range msg.Calls {
				m.printPastCall(c)
			}
		}
	}
	m.closeCalls()
}

// printPastCall records a call from a resumed conversation: at rest, as a
// finished call's line is.
func (m *model) printPastCall(c openai.CallPart) {
	row := &callRow{call: agent.Call{Part: c}}
	if m.agent != nil {
		row.call.Summary = m.agent.CallSummary(c)
	}
	m.log.add(func(width int) []string { return []string{m.callLine(row, width)} })
	m.inCalls = true
}

func spinnerTick(run int) tea.Cmd {
	return tea.Tick(spinnerInterval, func(time.Time) tea.Msg { return spinnerTickMsg{run: run} })
}

// Run starts the prompt and returns when the user leaves it. Cancelling stop
// quits as an interrupt would, waiting a moment for the run in flight, and Run
// then returns stop's error.
func Run(stop context.Context, opts Options) error {
	// The program gets a context of its own: stop's cancellation is a request
	// to quit gracefully, not to kill the program at once.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	m := newModel(ctx, opts)
	// main handles the signals and cancels stop: bubbletea's handler would
	// leave at once, with the run and its commands still going.
	p := tea.NewProgram(m, tea.WithContext(ctx), tea.WithInput(opts.Input), tea.WithOutput(opts.Output),
		tea.WithColorProfile(colorProfile(opts.Output, os.Environ())), tea.WithoutSignalHandler())
	m.asker = asker(p)
	m.agent = opts.NewAgent(m.events.push, m.asker)

	done := make(chan struct{})
	defer close(done)
	go m.events.run(done, func(e agent.Event) { p.Send(eventMsg{event: e}) })
	go func() {
		select {
		case <-stop.Done():
			p.Send(stopMsg{})
		case <-done:
		}
	}()

	_, err := p.Run()
	// The model is only touched by the event loop, which has ended.
	if m.stopped {
		return stop.Err()
	}
	if errors.Is(err, tea.ErrProgramKilled) {
		return nil
	}

	return err
}

// colorProfile picks the profile the renderer downsamples to.
func colorProfile(output io.Writer, env []string) colorprofile.Profile {
	p := colorprofile.Detect(output, env)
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
