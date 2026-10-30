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
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/xrzks/tau/internal/agent"
	cmd "github.com/xrzks/tau/internal/command"
	"github.com/xrzks/tau/internal/core"
	"github.com/xrzks/tau/internal/tool"
)

// Options wires the TUI to the agent factory. The factory is called once the
// program exists, so the TUI can hand the agent a sink that posts to it and an
// asker that puts a question to the same screen.
type Options struct {
	NewAgent func(agent.Events, tool.Asker) *agent.Agent
	Model    string
	// ReasoningEffort is shown next to the model name.
	ReasoningEffort string
	// Skills are the user-level skills /skill can list and load.
	Skills []agent.Skill
	// Mode is the session's read-only switch, shared with the tool set so /ro
	// changes what the next call does. Nil means this host cannot enforce
	// read-only mode, and /ro refuses instead of pretending.
	Mode *tool.Mode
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
	// vp shows the transcript. Output follows the tail while the viewport is
	// at the bottom, and holds still once the user scrolls away.
	vp viewport.Model

	// usage is the last step's token accounting, if the provider reported it.
	usage *core.Usage

	// skills are the user-level skills /skill offers, loaded once at startup.
	skills []agent.Skill

	// mode is the session's write posture, shared with the tool set. Nil when
	// read-only mode cannot be enforced on this host.
	mode *tool.Mode

	// callAt stamps the running call, for the duration on its result row.
	callAt time.Time
	// out is the pane ctrl+o opens on a result.
	out outputPane

	// askForm is the question form the run is blocked on, askGroups are its
	// pages, and askReply is where the answer goes back. All are nil unless the
	// ask tool is waiting.
	askForm      *huh.Form
	askGroups    []*huh.Group
	ask          *askAnswers
	askQuestions []tool.Question
	askReply     chan askReply

	runPhase  runPhase
	cancelRun context.CancelFunc

	quitting bool

	spinner int

	ctrlC     int
	lastCtrlC time.Time
}

// eventMsg carries one loop event; runDoneMsg reports that the run goroutine
// returned. The run goroutine sends it through the program, so it is ordered
// after every event the same goroutine emitted.
type eventMsg struct{ event agent.Event }

type runDoneMsg struct{ err error }

type spinnerTickMsg struct{}

// spinnerFrames drive the busy indicator. Braille glyphs are plain text, so
// the indicator survives a no-color terminal.
var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

const spinnerInterval = 100 * time.Millisecond

// thinkingLevels are the effort levels --reasoning-effort accepts, in
// increasing order. ctrl+t walks them and wraps.
var thinkingLevels = []string{"low", "high", "max"}

// The transcript runs edge to edge: no blank rows above it or above the input
// rule. Blocks are separated by a blank line, except inside a run of tool
// calls, which stay tight so a burst of tools reads as one group.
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

// newViewport scrolls the transcript. Only the keys tau documents are bound:
// the default map also takes space, f, b, j, k, d and u, which the prompt
// needs for typing.
//
// The viewport scrolls vertically only. Its content is wrapped to the width, so
// a row never exceeds it, and a zero horizontal step means no input — not the
// arrow keys, not a tilted wheel, not the horizontal component of a trackpad
// gesture — can pan the view sideways and hide the left edge of a row.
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

// Update handles one message. The prompt is snapshotted before the message is
// applied, so the file picker refresh that follows an edit is batched once,
// with whatever command the message produced.
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	before := m.composer.value()
	_, wasMention := m.composer.mention()

	cmd, refresh := m.handle(msg, before)
	if !refresh {
		return m, cmd
	}

	return m, tea.Batch(cmd, m.refreshFileList(before, wasMention))
}

// handle applies one message and reports whether the prompt may have changed,
// which is what decides the file picker refresh.
func (m *model) handle(msg tea.Msg, before string) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.composer.setWidth(max(1, m.width))
		if m.askForm != nil {
			m.askForm = m.askForm.WithWidth(m.askWidth())
			m.fitAsk()
		}
		return nil, false

	case askMsg:
		return m.startAsk(msg), false

	case eventMsg:
		if msg.event.Kind == agent.EventTextDelta {
			return m.queueText(msg.event.Text), false
		}
		m.handleEvent(msg.event)
		return nil, false

	case textFlushMsg:
		m.transcript.flushTick()
		return nil, false

	case runDoneMsg:
		m.completeRun(msg.err)
		if m.quitting {
			return tea.Quit, false
		}
		return nil, false

	case compactedMsg:
		// The run was completed first, so this starts on an idle model.
		if msg.ok && msg.input != "" && !m.quitting {
			return m.startRun(msg.input), false
		}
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
		if m.askForm != nil {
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
		// A form owns the input area while it is open: every key but ctrl+c
		// goes to it, because the form's own next and submit steps arrive as
		// messages, and a key it never sees leaves it one step short.
		if m.askForm != nil {
			return m.askKey(msg), false
		}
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
	if m.askForm != nil {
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

// refreshFileList schedules discovery for the picker. Discovery only matters
// while the prompt is editable, so a live run or a quit closes the picker
// instead of scanning.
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
		return nil
	}

	return m.composer.completions(m.skills, m.readOnlySuggestion())
}

// readOnlySuggestion is the /ro sub-command the menu offers: the mode that is
// not current, so accepting it always changes something. Without a sandbox
// there is nothing to offer, since /ro refuses either way.
func (m *model) readOnlySuggestion() completion {
	switch {
	case m.mode == nil:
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
		// These only scroll when the prompt cannot use them. macOS terminals
		// send ctrl+u for cmd+backspace, and with an empty prompt (or during a
		// run) the prompt's kill-to-line-start and delete-forward are no-ops,
		// so the half-page jump wins. Once there is text to edit, the keys
		// belong to the prompt.
		if !m.busy() && m.composer.value() != "" {
			return nil, false
		}
		m.vp, _ = m.vp.Update(msg)
		return nil, true

	case "enter":
		if m.busy() {
			return nil, true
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
		// The prompt does not use ctrl+r. The mode only flips while idle: a
		// live run keeps the sandbox its calls were spawned with, and the model
		// has already planned against the posture the run started in.
		m.setReadOnly(!m.readOnly())
		return nil, true

	case "ctrl+t":
		// The next request carries the new level; a live run keeps the one it
		// started with. shift+tab is left to the question form, which uses it
		// to step back a page.
		if m.busy() {
			return nil, true
		}
		m.cycleThinking()
		return nil, true

	case "tab":
		// Tab completes the highlighted row. Without a menu there is nothing
		// to complete, and the prompt has no use for the key either.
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
// The level is a session property like the mode: /new keeps it and a restart
// clears it.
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

// startRun sends input to the model. The transcript takes the same text, so
// what is on screen, in the session log and in the request stay identical.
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
	prog := m.prog

	return tea.Batch(spinnerTick(), func() tea.Msg {
		err := a.Run(runCtx, input)
		// Same goroutine as the event sink, so the done message cannot
		// overtake an event that the run already emitted.
		prog.Send(runDoneMsg{err: err})

		return nil
	})
}

// completeRun runs once the loop has returned; every event is already applied.
func (m *model) completeRun(err error) {
	m.transcript.complete()
	// A cancelled run ends the asker's wait without a submit, so the form is
	// dropped here rather than by finishAsk.
	m.clearAsk()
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

	if errors.Is(err, context.Canceled) {
		m.transcript.add(block{kind: blockNotice, text: agent.ErrorText(err)})
	}
}

// handleEvent applies one non-text event. Text deltas never reach it: Update
// queues them with queueText and flushText appends the batch, so any text still
// queued here is released first to keep provider ordering across tool, usage,
// and error events.
func (m *model) handleEvent(e agent.Event) {
	m.flushText()
	switch e.Kind {
	case agent.EventCallStart:
		if e.Call == nil {
			return
		}
		m.runPhase = runTool
		m.callAt = time.Now()
		m.transcript.add(block{
			kind: blockToolCall,
			id:   e.Call.ID,
			name: e.Call.Name,
			text: tool.Summary(e.Call.Name, e.Call.Args),
		})

	case agent.EventCallEnd:
		// The tool result goes back to the model, so the loop's next request
		// thinks again before it produces anything.
		m.runPhase = runThinking
		var (
			res tool.Result
			dur time.Duration
		)
		name := ""
		if e.Call != nil {
			name = e.Call.Name
		}
		res = tool.Summarise(name, e.Text, e.IsError)
		if !m.callAt.IsZero() {
			dur = time.Since(m.callAt)
		}
		id := ""
		if e.Call != nil {
			id = e.Call.ID
		}
		m.transcript.finishCall(id, e.IsError, res, dur)

	case agent.EventUsage:
		if e.Usage != nil {
			m.usage = e.Usage
		}

	case agent.EventCompacted:
		if e.Compaction != nil {
			m.transcript.add(block{kind: blockNotice, text: compactionText(*e.Compaction)})
		}

	case agent.EventError:
		if e.Err != nil {
			m.transcript.add(block{kind: blockNotice, text: agent.ErrorText(e.Err)})
		}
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
	// The terminal's own colours are the theme's base and text, so the
	// cells the app never paints — the alt-screen clear and everything the
	// terminal erases with the default background instead of the pen colour —
	// match the rows instead of showing the terminal's scheme. Both are reset
	// when the alt screen exits.
	v.BackgroundColor = colBase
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

// streaming reports whether the run is producing text. The reply it is writing
// is shown literally until the run ends.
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
	case m.askForm != nil:
		// A form open means the run is waiting, not working, so the rule names
		// the questions instead of carrying the busy indicator.
		topRule = ruleWithLabel(m.width, m.askLabel())
	case m.busy():
		// The indicator lives inside the rule that opens the input area.
		topRule = ruleWithLabel(m.width, m.indicatorLine())
	}
	rows = append(rows, padLine("", m.width))
	rows = append(rows, topRule)
	rows = append(rows, menu...)

	inputTop := len(rows)
	for _, line := range inputLines {
		rows = append(rows, padWith(strings.TrimRight(line, " "), m.width, styleBase))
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
	if m.askForm != nil {
		return strings.Split(m.askForm.View(), "\n")
	}

	return m.composer.lines()
}

// indicatorLine is the busy indicator: an animated frame plus what the run is
// currently doing, drawn into the rule above the input, so it never scrolls
// away and never touches the transcript. The label names the phase, which is
// what makes a reasoning model's silence legible: a run that has produced no
// output yet is thinking, one that is producing text is working.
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

	return padWith(joinStatus(m.width, strings.Join(left, styleStatusBar.Render("  ")), strings.Join(right, styleStatusBar.Render("  "))), m.width, styleStatusBar)
}

// formatTokens abbreviates a token count to at most six cells: exact below a
// thousand, then one decimal for the thousands and millions the status line
// actually sees. The ones digit of a large count is noise.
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

	return left + styleStatusBar.Render(strings.Repeat(" ", width-ansi.StringWidth(left)-rightW)) + right
}

// chromeRows is the rows layout spends outside the transcript and the prompt:
// the blank row above the rule, the two rules, and the status line.
const chromeRows = 4

// contentHFor is the number of transcript rows that fit on screen, given how
// many lines the prompt occupies.
func (m *model) contentHFor(inputLines int) int {
	return max(0, m.height-inputLines-chromeRows)
}

// ruleWithLabel draws a full-width rule with the label pinned to the left,
// one dash in from the edge. Labels that do not fit are truncated, never
// allowed to eat the rule.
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

	return lead + label + styleBase.Render(" ") + styleRule.Render(strings.Repeat("─", width-used))
}

func padLine(s string, width int) string {
	// The viewport pads with unstyled spaces; drop them so padWith can paint
	// the base background behind the rest of the row.
	return padWith(strings.TrimRight(s, " "), width, styleBase)
}

func padWith(s string, width int, style lipgloss.Style) string {
	if width <= 0 {
		return s
	}
	row := ansi.Truncate(s, width, "")
	pad := width - ansi.StringWidth(row)
	if pad <= 0 {
		return row
	}

	return row + style.Render(strings.Repeat(" ", pad))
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

// colorProfile picks the profile the renderer downsamples to. Bubble Tea's own
// detection trusts terminfo, and under tmux shells out to `tmux info` for the
// Tc/RGB caps. Run behind a pty that is not the terminal the user is looking at
// — taububble's container, an ssh hop — neither answer describes the screen:
// the query goes unanswered and a truecolor theme silently drops to ANSI256,
// landing the Rose Pine values on unrelated palette entries. COLORTERM is the
// one bit the host terminal still states plainly, so it outranks the guess.
// NO_COLOR still wins: Detect caps at ASCII before the upgrade is considered.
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
	p := tea.NewProgram(m, tea.WithContext(ctx),
		tea.WithColorProfile(colorProfile(os.Environ())))
	m.prog = p
	m.agent = opts.NewAgent(func(e agent.Event) { p.Send(eventMsg{event: e}) }, asker(p))

	_, err := p.Run()

	return err
}
