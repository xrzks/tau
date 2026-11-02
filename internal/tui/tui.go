package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/xrzks/tau/internal/agent"
	cmd "github.com/xrzks/tau/internal/command"
	"github.com/xrzks/tau/internal/core"
	"github.com/xrzks/tau/internal/tool"
)

// Options wires the TUI to the agent factory.
type Options struct {
	NewAgent func(agent.Events, tool.Asker) *agent.Agent
	Model    string
	// ReasoningEffort is shown next to the model name.
	ReasoningEffort string
	// Skills are the user-level skills /skill can list and load.
	Skills []agent.Skill
	// Mode is the session's read-only switch, shared with the tool set so /ro changes
	// what the next call does.
	Mode *tool.Mode
	// Notice starts the transcript with a single notice, before any turn.
	Notice string
	// History is a resumed conversation to show before the first new turn.
	History []core.Message
	// Notices follow the restored history, so a resume note sits where the
	// conversation stopped.
	Notices []string
	// Usage is the last token accounting carried by the resumed session.
	Usage *core.Usage
	// Sessions lists the transcripts recorded in the working directory, newest
	// first, for /resume.
	Sessions func() ([]agent.SessionSummary, error)
	// Resume switches to another transcript and returns what to redraw from it,
	// plus the notices that describe the switch.
	Resume func(id string) (*agent.Replay, []string, error)
}

// runPhase is the run's activity; its zero value is idle.
type runPhase uint8

const (
	runIdle runPhase = iota
	// runThinking covers the wait between a request and its first output, which
	// is where a reasoning model spends its thinking tokens.
	runThinking
	runStreaming
	runTool
	// runAsking is a run blocked on the user: the ask tool's form owns the
	// input area until it is submitted or dismissed.
	runAsking
)

type model struct {
	ctx  context.Context
	prog *tea.Program

	agent *agent.Agent
	name  string
	// thinking is the provider's reasoning level, shown beside the model.
	thinking string
	dir      string

	width  int
	height int

	// composer owns the prompt, its completion menu, and the @picker.
	composer composer
	// transcript owns the conversation and the cache that renders it.
	transcript transcript
	// vp shows the transcript.
	vp viewport.Model

	// usage is the last step's token accounting, if the provider reported it.
	usage *core.Usage

	// skills are the user-level skills /skill offers, loaded once at startup.
	skills []agent.Skill

	// sessions lists the transcripts /resume offers, cached only while the
	// picker stays open so typing does not rescan every transcript.
	sessions       func() ([]agent.SessionSummary, error)
	sessionsLoaded bool
	sessionList    []completion
	sessionsErr    error
	// resume switches to another transcript; spawn builds the agent bound to it.
	resume func(id string) (*agent.Replay, []string, error)
	spawn  func(agent.Events, tool.Asker) *agent.Agent

	// mode is the session's write posture, shared with the tool set.
	mode *tool.Mode

	// out is the pane ctrl+o opens on a result.
	out outputPane

	// ask is the form the run is blocked on, shown in place of the prompt.
	ask askPane

	runPhase  runPhase
	cancelRun context.CancelFunc
	// afterCompact is the prompt /compact holds until the summary lands.
	afterCompact string

	quitting bool

	spinner int

	ctrlC     int
	lastCtrlC time.Time
}

// eventMsg carries one loop event.
type eventMsg struct{ event agent.Event }

type spinnerTickMsg struct{}

// spinnerFrames drive the busy indicator.
var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

const spinnerInterval = 100 * time.Millisecond

// thinkingLevels are the effort levels --reasoning-effort accepts, in increasing
// order.
var thinkingLevels = []string{"low", "high", "max"}

// The transcript runs edge to edge: no blank rows above it or above the input
// rule.
func spinnerTick() tea.Cmd {
	return tea.Tick(spinnerInterval, func(time.Time) tea.Msg { return spinnerTickMsg{} })
}

func newModel(ctx context.Context, name string) *model {
	return &model{
		ctx:      ctx,
		name:     name,
		dir:      workingDirName(),
		composer: newComposer(),
		vp:       newViewport(),
		out:      newOutputPane(),
	}
}

// newViewport scrolls the transcript.
func newViewport() viewport.Model {
	vp := viewport.New()
	vp.SoftWrap = false
	vp.SetHorizontalStep(0)
	vp.MouseWheelDelta = 1
	vp.KeyMap = viewport.KeyMap{
		PageUp:       key.NewBinding(key.WithKeys("pgup")),
		PageDown:     key.NewBinding(key.WithKeys("pgdown")),
		HalfPageUp:   key.NewBinding(key.WithKeys("ctrl+u")),
		HalfPageDown: key.NewBinding(key.WithKeys("ctrl+d")),
	}

	return vp
}

// workingDirName is the last element of the process working directory, which
// identifies the project without spending the status line's width on a path.
func workingDirName() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}

	return filepath.Base(dir)
}

func (m *model) busy() bool {
	return m.runPhase != runIdle
}

func (m *model) Init() tea.Cmd { return nil }

// Update handles one message.
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	before := m.composer.value()
	_, wasMention := m.composer.mention()

	run, refresh := m.handle(msg, before)
	if _, open := cmd.ResumePrefix(m.composer.value()); !open || m.busy() {
		m.resetSessions()
	}
	if !refresh {
		return m, run
	}

	return m, tea.Batch(run, m.refreshFileList(before, wasMention))
}

// handle applies one message and reports whether the prompt may have changed,
// which is what decides the file picker refresh.
func (m *model) handle(msg tea.Msg, before string) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.composer.setWidth(max(1, m.width))
		if m.ask.open {
			m.ask.resize(m.askWidth(), m.height)
		}
		return nil, false

	case askMsg:
		return m.startAsk(msg), false

	case eventMsg:
		if msg.event.Kind == agent.EventTextDelta {
			return m.queueText(msg.event.Text), false
		}
		if msg.event.Kind == agent.EventDone {
			return m.finishRun(msg.event.Err), false
		}
		m.handleEvent(msg.event)
		return nil, false

	case textFlushMsg:
		m.transcript.flushTick()
		return nil, false

	case filesListedMsg:
		if !m.quitting {
			m.composer.acceptFiles(msg)
		}
		return nil, false

	case spinnerTickMsg:
		// Ticks are re-armed from here, so dropping one after the run ends is
		// what stops the animation.
		if !m.busy() || m.quitting {
			return nil, false
		}
		m.spinner = (m.spinner + 1) % len(spinnerFrames)
		return spinnerTick(), false

	case tea.PasteMsg:
		// A pasted answer belongs to the question form when one is open.
		if m.ask.open {
			return m.updateAsk(msg), false
		}
		if m.busy() {
			return nil, false
		}
		m.composer.insert(msg.Content)
		return nil, true

	case tea.PasteStartMsg, tea.PasteEndMsg:
		return nil, false

	case tea.KeyPressMsg:
		if cmd, handled := m.handleKey(msg); handled {
			return cmd, true
		}
		if m.busy() {
			return nil, false
		}
		// Editing the name reopens the menu from the top.
		m.composer.resetHighlight()
		return m.composer.update(msg), true

	case tea.MouseWheelMsg:
		// The wheel drives whichever view is on screen.
		if m.out.open {
			m.out.vp, _ = m.out.vp.Update(msg)
			return nil, false
		}
		m.vp, _ = m.vp.Update(msg)
		return nil, false
	}

	// Everything the form dispatches to itself — cursor blinks, its own next
	// and submit steps — arrives as a message, not a key, and a form that never
	// sees one stalls.
	if m.ask.open {
		return m.updateAsk(msg), false
	}

	if m.busy() {
		return nil, false
	}

	cmd := m.composer.update(msg)
	// Textarea clipboard commands deliver their own messages, not PasteMsg.
	if m.composer.value() != before {
		m.composer.resetHighlight()
		return cmd, true
	}

	return cmd, false
}

// refreshFileList schedules discovery for the picker.
func (m *model) refreshFileList(previousValue string, wasMention bool) tea.Cmd {
	if m.busy() || m.quitting {
		m.composer.cancelFiles()
		return nil
	}

	return m.composer.refreshFiles(m.ctx, previousValue, wasMention)
}

// completions is the menu's contents, or nothing while a run owns the screen.
func (m *model) completions() []completion {
	if m.busy() {
		m.resetSessions()
		return nil
	}

	return m.composer.completions(m.skills, m.readOnlySuggestion(), m.sessionMenu())
}

// sessionMenu loads the /resume list once each time the picker opens.
func (m *model) sessionMenu() []completion {
	if _, ok := cmd.ResumePrefix(m.composer.value()); !ok {
		m.resetSessions()
		return nil
	}
	rows, _ := m.sessionRows()

	return rows
}

// resetSessions invalidates both rows and errors when the picker closes.
func (m *model) resetSessions() {
	m.sessionsLoaded = false
	m.sessionList = nil
	m.sessionsErr = nil
}

// sessionRows reads the session list once per opening and reports any error.
func (m *model) sessionRows() ([]completion, error) {
	if m.sessionsLoaded {
		return m.sessionList, m.sessionsErr
	}
	m.sessionsLoaded = true
	if m.sessions == nil {
		return nil, nil
	}
	list, err := m.sessions()
	if err != nil {
		// Keep the error for this opening; reopening retries the discovery.
		m.sessionsErr = err

		return nil, err
	}
	for _, s := range list {
		m.sessionList = append(m.sessionList, completion{name: s.Sid, desc: s.First, kind: completionSession})
	}

	return m.sessionList, nil
}

// readOnlySuggestion is the /ro sub-command the menu offers: the mode that is not
// current, so accepting it always changes something.
func (m *model) readOnlySuggestion() completion {
	switch {
	case !m.mode.Available():
		return completion{}
	case m.readOnly():
		return completion{name: "ro:off", desc: "turn read-only mode off", kind: completionCommand}
	default:
		return completion{name: "ro:on", desc: "turn read-only mode on", kind: completionCommand}
	}
}

func (m *model) selectedCompletion() (completion, bool) {
	return m.composer.selectedCompletion(m.completions())
}

func (m *model) acceptCompletion() bool {
	return m.composer.acceptCompletion(m.completions())
}

func (m *model) moveCompletion(delta int) bool {
	return m.composer.moveCompletion(delta, len(m.completions()))
}

// completionLines renders the menu; it is empty while a run is live, since
// completions closes it.
func (m *model) completionLines(width int) []string {
	return m.composer.menuLines(width, m.completions())
}

func (m *model) handleKey(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	// A form owns the input area while it is open: every key but ctrl+c goes to
	// it, because the form's own next and submit steps arrive as messages, and a
	// key it never sees leaves it one step short.
	if m.ask.open {
		return m.askKey(msg), true
	}
	// The result pane owns the keys that scroll and close it, and it sees them
	// first: esc must close the pane rather than cancel the run behind it.
	if m.out.open {
		if cmd, handled := m.outputKey(msg); handled {
			return cmd, true
		}
	}
	if msg.String() == "ctrl+o" {
		m.showOutput()

		return nil, true
	}

	switch msg.String() {
	case "ctrl+c":
		return m.ctrlCKey(), true

	case "esc":
		if m.busy() {
			m.interrupt()
			return nil, true
		}
		if m.composer.value() != "" {
			m.composer.reset()
		}
		return nil, true

	case "pgup", "pgdown":
		// Page keys work while a run is live, so they are handled before the
		// prompt sees them.
		m.vp, _ = m.vp.Update(msg)
		return nil, true

	case "ctrl+u", "ctrl+d":
		// These only scroll when the prompt cannot use them.
		if !m.busy() && m.composer.value() != "" {
			return nil, false
		}
		m.vp, _ = m.vp.Update(msg)
		return nil, true

	case "enter":
		if m.busy() {
			return nil, true
		}
		// A highlighted session is a choice, so enter writes its id into the
		// prompt rather than resuming whatever happened to be on top. A prompt
		// that already names a session resumes it below.
		if item, ok := m.selectedCompletion(); ok && item.kind == completionSession {
			if query, _ := cmd.ResumePrefix(m.composer.value()); query != item.name {
				return nil, m.acceptCompletion()
			}
		}
		value := m.composer.value()
		if strings.TrimSpace(value) == "" {
			return nil, true
		}
		if parsed, ok := cmd.Parse(value); ok {
			if run, handled := m.runCommand(parsed); handled {
				return run, true
			}
		}
		return m.startRun(value), true

	case "ctrl+r":
		m.setReadOnly(!m.readOnly())
		return nil, true

	case "ctrl+t":
		// The next request carries the new level; a live run keeps the one it started
		// with.
		if m.busy() {
			return nil, true
		}
		m.cycleThinking()
		return nil, true

	case "tab":
		// Tab completes the highlighted row.
		return nil, m.acceptCompletion()

	case "up", "down":
		// The menu owns the arrows while it is open, so the highlight cannot
		// be skipped by moving the caret through a one-line prompt.
		delta := 1
		if msg.String() == "up" {
			delta = -1
		}
		return nil, m.moveCompletion(delta)

	case "shift+enter", "alt+enter", "ctrl+j":
		if m.busy() {
			return nil, true
		}
		m.composer.insert("\n")
		return nil, true
	}

	return nil, false
}

// cycleThinking moves to the next thinking level and passes it to the agent.
func (m *model) cycleThinking() {
	next := thinkingLevels[0]
	for i, level := range thinkingLevels {
		if level == m.thinking {
			next = thinkingLevels[(i+1)%len(thinkingLevels)]

			break
		}
	}

	m.thinking = next
	if m.agent != nil {
		m.agent.SetReasoningEffort(next)
	}
}

func (m *model) ctrlCKey() tea.Cmd {
	now := time.Now()
	if now.Sub(m.lastCtrlC) > 2*time.Second {
		m.ctrlC = 0
	}
	m.ctrlC++
	m.lastCtrlC = now

	if m.busy() {
		m.interrupt()
	}
	if m.ctrlC >= 2 {
		return m.quit()
	}

	return nil
}

func (m *model) interrupt() {
	if m.cancelRun != nil {
		m.cancelRun()
	}
}

func (m *model) quit() tea.Cmd {
	if m.quitting {
		return nil
	}
	m.quitting = true
	m.flushText()
	m.hideOutput()

	if m.cancelRun != nil {
		m.cancelRun()
	}

	return tea.Quit
}

// startRun sends input to the model.
func (m *model) startRun(input string) tea.Cmd {
	m.transcript.add(block{kind: blockUserText, text: input})
	m.hideOutput()
	m.composer.reset()
	m.composer.blur()
	m.runPhase = runThinking
	m.spinner = 0

	runCtx, cancel := context.WithCancel(m.ctx)
	m.cancelRun = cancel

	a := m.agent

	return tea.Batch(spinnerTick(), func() tea.Msg {
		// The run's Done event is the completion: it travels through the same
		// sink as every other event, so it cannot overtake one.
		_ = a.Run(runCtx, input)

		return nil
	})
}

// finishRun completes the run and starts the prompt /compact held, which only
// runs when the compaction left a transcript worth running it against.
func (m *model) finishRun(err error) tea.Cmd {
	next := m.afterCompact
	m.afterCompact = ""

	m.completeRun(err)
	if m.quitting {
		return tea.Quit
	}
	if next != "" && (err == nil || errors.Is(err, agent.ErrNothingToCompact)) {
		return m.startRun(next)
	}

	return nil
}

// completeRun runs once the loop has returned; every event is already applied.
func (m *model) completeRun(err error) {
	m.transcript.complete()
	// A cancelled run ends the asker's wait without a submit, so the form is
	// dropped here rather than by finishAsk.
	m.ask.clear()
	if m.cancelRun != nil {
		m.cancelRun()
		m.cancelRun = nil
	}
	m.runPhase = runIdle
	if m.quitting {
		m.composer.blur()
	} else {
		m.composer.focus()
	}

	if err != nil {
		m.transcript.add(block{kind: blockNotice, text: agent.ErrorText(err)})
	}
}

// handleEvent applies one non-text event.
func (m *model) handleEvent(e agent.Event) {
	m.flushText()
	switch e.Kind {
	case agent.EventCallStart:
		if e.Call == nil {
			return
		}
		m.runPhase = runTool
		m.transcript.add(block{
			kind: blockToolCall,
			id:   e.Call.ID,
			name: e.Call.Name,
			text: e.Summary,
		})

	case agent.EventCallEnd:
		// The tool result goes back to the model, so the loop's next request
		// thinks again before it produces anything.
		m.runPhase = runThinking
		var res tool.Result
		name := ""
		if e.Call != nil {
			name = e.Call.Name
		}
		res = tool.Summarise(name, e.Text, e.IsError)
		id := ""
		if e.Call != nil {
			id = e.Call.ID
		}
		m.transcript.finishCall(id, e.IsError, res)

	case agent.EventUsage:
		if e.Usage != nil {
			m.usage = e.Usage
		}

	case agent.EventNotice:
		m.transcript.add(block{kind: blockNotice, text: e.Text})

	case agent.EventCompacted:
		if e.Compaction != nil {
			m.transcript.add(block{kind: blockNotice, text: compactionText(*e.Compaction)})
		}

	case agent.EventRetry:
		m.transcript.add(block{kind: blockNotice, text: e.Text})
	}
}

// View renders the whole screen.
func (m *model) View() tea.View {
	if m.quitting {
		return tea.NewView("")
	}

	rows, inputTop := m.layout()
	v := tea.NewView(strings.Join(rows, "\n"))
	v.AltScreen = true
	// No background colour is set, so the terminal keeps its own and the cells
	// the app never paints stay transparent. The foreground is still the theme's
	// text, so whatever the terminal draws with the default pen is readable.
	v.ForegroundColor = colText
	// Cell motion enables the wheel; the cost is native click-drag selection,
	// which most terminals keep on shift+drag.
	v.MouseMode = tea.MouseModeCellMotion

	if c := m.composer.cursor(); c != nil {
		c.X = clamp(c.X, 0, max(0, m.width-1))
		c.Y += inputTop
		if c.Y >= 0 && c.Y < m.height {
			v.Cursor = c
		}
	}

	return v
}

// renderLines is the transcript at the current width and phase.
func (m *model) renderLines() ([]string, bool) {
	return m.transcript.lines(max(1, m.width), m.streaming())
}

// streaming reports whether the run is producing text.
func (m *model) streaming() bool {
	return m.runPhase == runStreaming
}

func (m *model) layout() ([]string, int) {
	inputLines := m.inputLines()
	menu := m.completionLines(max(1, m.width))
	contentH := m.contentHFor(len(inputLines) + len(menu))

	rows := make([]string, 0, m.height)
	if m.out.open {
		// The pane takes the transcript's rows rather than covering the prompt:
		// the prompt keeps its place, and the run keeps going behind it.
		rows = append(rows, m.outputRows(contentH)...)
	} else if contentH > 0 {
		// Following the tail is a decision made before the content is
		// replaced, so streaming output scrolls and a user who scrolled away
		// stays put.
		atBottom := m.vp.AtBottom()
		m.vp.SetWidth(max(1, m.width))
		m.vp.SetHeight(contentH)
		lines, changed := m.renderLines()
		if changed {
			m.vp.SetContentLines(lines)
		}
		if atBottom || m.vp.PastBottom() {
			m.vp.GotoBottom()
		}
		for _, line := range strings.Split(m.vp.View(), "\n") {
			rows = append(rows, padLine(line, m.width))
		}
	}

	rule := styleRule.Render(strings.Repeat("─", max(0, m.width)))
	topRule := rule
	switch {
	case m.ask.open:
		// A form open means the run is waiting, not working, so the rule names
		// the questions instead of carrying the busy indicator.
		topRule = ruleWithLabel(m.width, m.ask.label())
	case m.busy():
		// The indicator lives inside the rule that opens the input area.
		topRule = ruleWithLabel(m.width, m.indicatorLine())
	}
	rows = append(rows, padLine("", m.width))
	rows = append(rows, topRule)
	rows = append(rows, menu...)

	inputTop := len(rows)
	for _, line := range inputLines {
		rows = append(rows, pad(strings.TrimRight(line, " "), m.width))
	}

	rows = append(rows, rule)
	rows = append(rows, padLine(m.statusLine(), m.width))

	// A terminal too short for the prompt and the chrome is clipped at the
	// bottom instead of scrolling the alt screen.
	if len(rows) > m.height {
		rows = rows[:max(0, m.height)]
	}

	return rows, inputTop
}

// inputLines is what fills the input area: the prompt, or the question form
// while the ask tool is waiting on the user.
func (m *model) inputLines() []string {
	if m.ask.open {
		return m.ask.lines()
	}

	return m.composer.lines()
}

// indicatorLine is the busy indicator: an animated frame plus what the run is
// currently doing, drawn into the rule above the input, so it never scrolls away
// and never touches the transcript.
func (m *model) indicatorLine() string {
	frame := spinnerFrames[m.spinner%len(spinnerFrames)]

	label := "Working"
	activity := ""
	switch m.runPhase {
	case runThinking:
		label = "Thinking"
	case runTool:
		activity = m.transcript.lastToolName()
	}

	line := styleSpinner.Render(frame) + styleIndicator.Render(" "+label)
	if activity != "" {
		line += styleIndicator.Render(" · ") + styleIndicatorTool.Render(activity)
	}

	return line
}

func (m *model) statusLine() string {
	return m.statusLineAt(time.Now())
}

func (m *model) statusLineAt(now time.Time) string {
	var left []string
	if m.dir != "" {
		left = append(left, styleStatusName.Render(m.dir))
	}
	// Read-only is a session property that outlives /new, so it belongs with the
	// other facts about the session, not with the model readouts.
	if m.readOnly() {
		left = append(left, styleStatusPeak.Render("read-only"))
	}
	if m.usage != nil {
		left = append(left, styleStatusStat.Render(formatTokens(m.usage.In+m.usage.Out)+" ctx"))
	}

	// The right side carries the model readouts, and joinStatus clips the left
	// side first when the terminal is too narrow for both.
	var right []string
	if label := m.pricingLabel(now); label != "" {
		right = append(right, styleStatusPeak.Render(label))
	}
	if m.name != "" {
		right = append(right, styleStatusModel.Render(m.name))
	}
	if m.thinking != "" {
		right = append(right, styleStatusThinking.Render(m.thinking))
	}

	return pad(joinStatus(m.width, strings.Join(left, "  "), strings.Join(right, "  ")), m.width)
}

// formatTokens abbreviates a token count to at most six cells: exact below a
// thousand, then one decimal for the thousands and millions the status line
// actually sees.
func formatTokens(n int) string {
	switch {
	case n < 1000:
		return strconv.Itoa(n)
	case n < 100_000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	case n < 1_000_000:
		return strconv.Itoa(n/1000) + "k"
	default:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	}
}

// joinStatus pins right against the right edge of the line, truncating the
// left side when the two would otherwise collide.
func joinStatus(width int, left, right string) string {
	if right == "" {
		return left
	}

	rightW := ansi.StringWidth(right)
	if width <= rightW+1 {
		return right
	}
	if maxLeft := width - rightW - 1; ansi.StringWidth(left) > maxLeft {
		left = strings.TrimRight(ansi.Truncate(left, maxLeft, ""), " ")
	}

	return left + strings.Repeat(" ", width-ansi.StringWidth(left)-rightW) + right
}

// chromeRows is the rows layout spends outside the transcript and the prompt:
// the blank row above the rule, the two rules, and the status line.
const chromeRows = 4

// contentHFor is the number of transcript rows that fit on screen, given how
// many lines the prompt occupies.
func (m *model) contentHFor(inputLines int) int {
	return max(0, m.height-inputLines-chromeRows)
}

// ruleWithLabel draws a full-width rule with the label pinned to the left, one
// dash in from the edge.
func ruleWithLabel(width int, label string) string {
	if width <= 0 {
		return label
	}

	lead := styleRule.Render("─ ")
	used := ansi.StringWidth(lead) + ansi.StringWidth(label) + 1
	if used > width {
		label = strings.TrimRight(ansi.Truncate(label, width, ""), " ")
		return padLine(label, width)
	}

	return lead + label + " " + styleRule.Render(strings.Repeat("─", width-used))
}

func padLine(s string, width int) string {
	// The viewport pads with spaces; drop them so the row is padded once, from
	// the width of its text.
	return pad(strings.TrimRight(s, " "), width)
}

// pad cuts s to width cells and fills the rest of the row with plain spaces, so a
// new frame overwrites the one before it without painting a background.
func pad(s string, width int) string {
	if width <= 0 {
		return s
	}
	row := ansi.Truncate(s, width, "")
	gap := width - ansi.StringWidth(row)
	if gap <= 0 {
		return row
	}

	return row + strings.Repeat(" ", gap)
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}

	return v
}

// colorProfile picks the profile the renderer downsamples to.
func colorProfile(env []string) colorprofile.Profile {
	p := colorprofile.Detect(os.Stdout, env)
	if p < colorprofile.ANSI {
		return p // no tty, or TERM=dumb: nothing to upgrade
	}

	switch strings.ToLower(envValue(env, "COLORTERM")) {
	case "truecolor", "24bit":
		return colorprofile.TrueColor
	}

	return p
}

// envValue reads the last of key from a []string environment, as exec does.
func envValue(env []string, key string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(env[i], key+"="); ok {
			return v
		}
	}

	return ""
}

// Run starts the TUI and blocks until the program exits.
func Run(opts Options) error {
	if opts.NewAgent == nil {
		return errors.New("tui: NewAgent is required")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	m := newModel(ctx, opts.Model)
	m.thinking = opts.ReasoningEffort
	m.skills = opts.Skills
	m.mode = opts.Mode
	m.sessions = opts.Sessions
	m.resume = opts.Resume
	m.spawn = opts.NewAgent
	if opts.Notice != "" {
		m.transcript.add(block{kind: blockNotice, text: opts.Notice})
	}
	p := tea.NewProgram(m, tea.WithContext(ctx),
		tea.WithColorProfile(colorProfile(os.Environ())))
	m.prog = p
	m.agent = m.newAgent()
	m.restore(opts.History)
	m.usage = opts.Usage
	for _, notice := range opts.Notices {
		m.transcript.add(block{kind: blockNotice, text: notice})
	}
	m.vp.GotoBottom()

	_, err := p.Run()

	return err
}

// newAgent builds the agent bound to whichever transcript the model is on,
// which is what /resume changes.
func (m *model) newAgent() *agent.Agent {
	return m.spawn(func(e agent.Event) { m.prog.Send(eventMsg{event: e}) }, asker(m.prog))
}

// restore redraws a resumed conversation. Calls are joined to their results by
// id, and the tool names come from the call that issued them.
func (m *model) restore(history []core.Message) {
	names := make(map[string]string)
	for _, msg := range history {
		switch msg.Role {
		case core.RoleUser:
			if msg.Text != "" {
				m.transcript.add(block{kind: blockUserText, text: msg.Text})
			}

		case core.RoleAssistant:
			if msg.Text != "" {
				m.transcript.add(block{kind: blockAssistantText, text: msg.Text})
			}
			for _, call := range msg.Calls {
				names[call.ID] = call.Name
				m.transcript.add(block{
					kind: blockToolCall,
					id:   call.ID,
					name: call.Name,
					text: m.agent.CallSummary(call.Name, call.Args),
				})
			}

		case core.RoleTool:
			for _, result := range msg.Results {
				res := tool.Summarise(names[result.CallID], result.Content, result.IsError)
				m.transcript.finishCall(result.CallID, result.IsError, res)
			}
		}
	}
}
