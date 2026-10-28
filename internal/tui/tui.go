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
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/core"
	"github.com/xrzks/tau/internal/pricing"
	"github.com/xrzks/tau/internal/tool"
)

// Options wires the TUI to the agent factory. The factory is called once the
// program exists, so the TUI can hand the agent a sink that posts to it.
type Options struct {
	NewAgent func(agent.Events) *agent.Agent
	Model    string
	// ReasoningEffort is shown next to the model name.
	ReasoningEffort string
	// Skills are the user-level skills /skill can list and load.
	Skills []agent.Skill
}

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

	input textarea.Model
	// vp shows the transcript. Output follows the tail while the viewport is
	// at the bottom, and holds still once the user scrolls away.
	vp viewport.Model

	blocks []block

	transcript      transcriptCache
	viewportVersion uint64
	pendingText     strings.Builder
	textFlushArmed  bool

	// usage is the last step's token accounting, if the provider reported it.
	usage *core.Usage

	pricingCalendar   pricing.Calendar
	pricingRefreshDay string

	// skills are the user-level skills /skill offers, loaded once at startup.
	skills []agent.Skill

	busy      bool
	state     string // idle, streaming, tool
	cancelRun context.CancelFunc

	// comp is the highlighted row of the completion menu.
	comp int

	// files is an asynchronously loaded snapshot for the current @mention.
	files        []string
	filesLoaded  bool
	filesLoading bool
	filesRequest uint64
	filesCancel  context.CancelFunc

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
// the indicator survives a no-color terminal (D11).
var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

const spinnerInterval = 100 * time.Millisecond

// The transcript runs edge to edge: no blank rows above it or above the input
// rule. Blocks are separated by a blank line, except inside a run of tool
// calls, which stay tight so a burst of tools reads as one group.
func spinnerTick() tea.Cmd {
	return tea.Tick(spinnerInterval, func(time.Time) tea.Msg { return spinnerTickMsg{} })
}

func newModel(ctx context.Context, name string) *model {
	in := textarea.New()
	in.Prompt = ""
	in.ShowLineNumbers = false
	in.DynamicHeight = true
	in.MinHeight = 1
	in.MaxHeight = 6
	in.MaxContentHeight = 10000
	in.SetVirtualCursor(false)
	in.SetStyles(inputStyles())
	in.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("shift+enter", "alt+enter", "ctrl+j"))
	in.Focus()

	return &model{
		ctx:             ctx,
		name:            name,
		dir:             workingDirName(),
		input:           in,
		vp:              newViewport(),
		state:           "idle",
		pricingCalendar: pricing.BuiltinCalendar(),
	}
}

// newViewport scrolls the transcript. Only the keys tau documents are bound:
// the default map also takes space, f, b, j, k, d and u, which the prompt
// needs for typing.
func newViewport() viewport.Model {
	vp := viewport.New()
	vp.SoftWrap = true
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

// Init keeps the pricing readout current even while idle; a run arms its own spinner.
func (m *model) Init() tea.Cmd {
	if !isDeepSeekModel(m.name) {
		return nil
	}
	return tea.Batch(pricingTick(), m.refreshPricing(time.Now()))
}

// Update handles one message.
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.input.SetWidth(max(1, m.width))
		return m, nil

	case eventMsg:
		if msg.event.Kind == agent.EventTextDelta {
			return m, m.queueText(msg.event.Text)
		}
		m.handleEvent(msg.event)
		return m, nil

	case textFlushMsg:
		m.textFlushArmed = false
		m.flushText()
		return m, nil

	case runDoneMsg:
		m.completeRun(msg.err)
		if m.quitting {
			return m, tea.Quit
		}
		return m, nil

	case filesListedMsg:
		if !m.quitting && m.filesLoading && msg.request == m.filesRequest {
			m.files = msg.files
			m.filesLoaded, m.filesLoading = true, false
			m.filesCancel = nil
			m.comp = 0
		}
		return m, nil

	case pricingTickMsg:
		if m.quitting || !isDeepSeekModel(m.name) {
			return m, nil
		}
		return m, tea.Batch(pricingTick(), m.refreshPricing(time.Now()))

	case pricingCalendarMsg:
		if !m.quitting && msg.day == m.pricingRefreshDay && msg.err == nil {
			m.pricingCalendar = msg.calendar
		}
		return m, nil

	case spinnerTickMsg:
		// Ticks are re-armed from here, so dropping one after the run ends is
		// what stops the animation.
		if !m.busy || m.quitting {
			return m, nil
		}
		m.spinner = (m.spinner + 1) % len(spinnerFrames)
		return m, spinnerTick()

	case tea.PasteMsg:
		if m.busy {
			return m, nil
		}
		old := m.input.Value()
		_, wasMention := m.mention()
		m.input.InsertString(msg.Content)
		m.comp = 0
		return m, m.refreshFileList(old, wasMention)

	case tea.PasteStartMsg, tea.PasteEndMsg:
		return m, nil

	case tea.KeyPressMsg:
		old := m.input.Value()
		_, wasMention := m.mention()
		if cmd, handled := m.handleKey(msg); handled {
			return m, tea.Batch(cmd, m.refreshFileList(old, wasMention))
		}
		if m.busy {
			return m, nil
		}
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		// Editing the name reopens the menu from the top.
		m.comp = 0
		return m, tea.Batch(cmd, m.refreshFileList(old, wasMention))

	case tea.MouseWheelMsg:
		m.vp, _ = m.vp.Update(msg)
		return m, nil
	}

	if m.busy {
		return m, nil
	}

	var cmd tea.Cmd
	old := m.input.Value()
	_, wasMention := m.mention()
	m.input, cmd = m.input.Update(msg)
	// Textarea clipboard commands deliver their own messages, not PasteMsg.
	if m.input.Value() != old {
		m.comp = 0
		cmd = tea.Batch(cmd, m.refreshFileList(old, wasMention))
	}

	return m, cmd
}

func (m *model) handleKey(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	switch msg.String() {
	case "ctrl+c":
		return m.ctrlCKey(), true

	case "esc":
		if m.busy {
			m.interrupt()
			return nil, true
		}
		if m.input.Value() != "" {
			m.input.Reset()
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
		if !m.busy && m.input.Value() != "" {
			return nil, false
		}
		m.vp, _ = m.vp.Update(msg)
		return nil, true

	case "enter":
		if m.busy || m.filePickerLoading() {
			return nil, true
		}
		value := m.input.Value()
		if strings.TrimSpace(value) == "" {
			return nil, true
		}
		// Enter takes the highlighted completion as what was meant, so a
		// partial name runs the command it names, and a skill name runs that
		// skill. A file mention stays in the prompt for the user to finish
		// writing around.
		if item, ok := m.acceptCompletion(); ok && item.kind == completionFile {
			return nil, true
		}
		value = m.input.Value()
		if cmd, ok := parseCommand(value); ok {
			return m.runCommand(cmd), true
		}
		return m.startRun(value), true

	case "tab":
		// Tab completes the highlighted row. Without a menu there is nothing
		// to complete, and the prompt has no use for the key either.
		_, ok := m.acceptCompletion()
		return nil, ok

	case "up", "down":
		// The menu owns the arrows while it is open, so the highlight cannot
		// be skipped by moving the caret through a one-line prompt.
		delta := 1
		if msg.String() == "up" {
			delta = -1
		}
		return nil, m.moveCompletion(delta)

	case "shift+enter", "alt+enter", "ctrl+j":
		if m.busy {
			return nil, true
		}
		m.input.InsertString("\n")
		return nil, true
	}

	return nil, false
}

func (m *model) ctrlCKey() tea.Cmd {
	now := time.Now()
	if now.Sub(m.lastCtrlC) > 2*time.Second {
		m.ctrlC = 0
	}
	m.ctrlC++
	m.lastCtrlC = now

	if m.busy {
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

	if m.cancelRun != nil {
		m.cancelRun()
	}

	return tea.Quit
}

// startRun sends input to the model. The transcript takes the same text, so
// what is on screen, in the session log and in the request stay identical.
func (m *model) startRun(input string) tea.Cmd {
	m.addBlock(block{kind: blockUserText, text: input})
	m.input.Reset()
	m.input.Blur()
	m.busy = true
	m.state = "streaming"
	m.input.Placeholder = ""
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
	m.flushText()
	if m.cancelRun != nil {
		m.cancelRun()
		m.cancelRun = nil
	}
	m.busy = false
	m.state = "idle"
	if m.quitting {
		m.input.Blur()
	} else {
		m.input.Focus()
	}

	if errors.Is(err, context.Canceled) {
		m.addBlock(block{kind: blockNotice, text: agent.ErrorText(err)})
	}
}

func (m *model) handleEvent(e agent.Event) {
	if e.Kind != agent.EventTextDelta {
		// Preserve provider ordering across tool, usage, and error events.
		m.flushText()
	}
	switch e.Kind {
	case agent.EventTextDelta:
		if e.Text == "" {
			return
		}
		n := len(m.blocks)
		if n > 0 && m.blocks[n-1].kind == blockAssistantText {
			m.blocks[n-1].text += e.Text
		} else {
			m.addBlock(block{kind: blockAssistantText, text: e.Text})
		}
		m.state = "streaming"

	case agent.EventCallStart:
		if e.Call == nil {
			return
		}
		m.state = "tool"
		m.addBlock(block{
			kind: blockToolCall,
			name: e.Call.Name,
			text: tool.Summary(e.Call.Name, e.Call.Args),
		})

	case agent.EventCallEnd:
		m.state = "streaming"
		if e.IsError {
			m.addToolError(strings.TrimRight(e.Text, "\n"))
		}

	case agent.EventUsage:
		if e.Usage != nil {
			m.usage = e.Usage
		}

	case agent.EventError:
		if e.Err != nil {
			m.addBlock(block{kind: blockNotice, text: agent.ErrorText(e.Err)})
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
	// The terminal's own colours are the theme's base and text (D11), so the
	// cells the app never paints — the alt-screen clear and everything the
	// terminal erases with the default background instead of the pen colour —
	// match the rows instead of showing the terminal's scheme. Both are reset
	// when the alt screen exits.
	v.BackgroundColor = colBase
	v.ForegroundColor = colText
	// Cell motion enables the wheel; the cost is native click-drag selection,
	// which most terminals keep on shift+drag.
	v.MouseMode = tea.MouseModeCellMotion

	if c := m.input.Cursor(); c != nil {
		c.X = clamp(c.X, 0, max(0, m.width-1))
		c.Y += inputTop
		if c.Y >= 0 && c.Y < m.height {
			v.Cursor = c
		}
	}

	return v
}

func (m *model) layout() ([]string, int) {
	inputLines := m.inputLines()
	menu := m.completionLines(max(1, m.width))
	contentH := m.contentHFor(len(inputLines) + len(menu))

	// Following the tail is a decision made before the content is replaced, so
	// streaming output scrolls and a user who scrolled away stays put.
	atBottom := m.vp.AtBottom()
	m.vp.SetWidth(max(1, m.width))
	m.vp.SetHeight(contentH)
	lines := m.renderLines()
	if m.viewportVersion != m.transcript.version {
		m.vp.SetContentLines(lines)
		m.viewportVersion = m.transcript.version
	}
	if atBottom || m.vp.PastBottom() {
		m.vp.GotoBottom()
	}

	rows := make([]string, 0, m.height)
	if contentH > 0 {
		for _, line := range strings.Split(m.vp.View(), "\n") {
			rows = append(rows, padLine(line, m.width))
		}
	}

	rule := styleRule.Render(strings.Repeat("─", max(0, m.width)))
	topRule := rule
	if m.busy {
		// The indicator lives inside the rule that opens the input area.
		topRule = ruleWithLabel(m.width, m.indicatorLine())
	}
	rows = append(rows, padLine("", m.width))
	rows = append(rows, topRule)
	rows = append(rows, menu...)

	inputTop := len(rows)
	for _, line := range inputLines {
		rows = append(rows, padLine(line, m.width))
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

// indicatorLine is the busy indicator: an animated frame plus what the run is
// currently doing, drawn into the rule above the input, so it never scrolls
// away and never touches the transcript.
func (m *model) indicatorLine() string {
	frame := spinnerFrames[m.spinner%len(spinnerFrames)]

	label := "Working"
	activity := ""
	if m.state == "tool" {
		for i := len(m.blocks) - 1; i >= 0; i-- {
			if m.blocks[i].kind == blockToolCall {
				activity = m.blocks[i].name
				break
			}
		}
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

// maxBlocks bounds the number of retained blocks, not their byte size. The
// alt screen has no scrollback, and the oldest blocks are the least likely to
// be read again, so they are dropped. Individual replies remain untruncated.
const maxBlocks = 500

// addToolError attaches a failed call's output to its call line instead of
// raising an alert notice: a command that exits nonzero is ordinary traffic.
// Only run-level failures get the alert mark. The failure itself is carried by
// the call marker, so bash's trailing exit-code note is dropped from display
// even though the model still receives it.
func (m *model) addToolError(text string) {
	text = tool.TrimExitNote(text)
	if n := len(m.blocks); n > 0 && m.blocks[n-1].kind == blockToolCall {
		m.blocks[n-1].failed = true
		if text != "" {
			m.blocks[n-1].text += "\n" + text
		}
		return
	}
	if text == "" {
		return
	}

	m.addBlock(block{kind: blockNotice, text: text})
}

// addBlock appends a block and bounds the transcript.
func (m *model) addBlock(b block) {
	m.blocks = append(m.blocks, b)
	if drop := len(m.blocks) - maxBlocks; drop > 0 {
		n := copy(m.blocks, m.blocks[drop:])
		clear(m.blocks[n:]) // Release discarded text and rendered lines.
		m.blocks = m.blocks[:n]
	}
}

// blockGap is the number of blank rows before block i. A run of tool calls
// stays tight so a burst of tools reads as one group, and every other
// boundary gets a single blank row.
func (m *model) blockGap(i int) int {
	if i == 0 {
		return 0
	}

	prev, next := m.blocks[i-1].kind, m.blocks[i].kind
	if prev == blockToolCall && next == blockToolCall {
		return 0
	}

	return 1
}

// inputLines is the prompt as it will be drawn, which is what layout spends
// rows on. The textarea's own Height() is not the same thing.
func (m *model) inputLines() []string {
	return strings.Split(m.input.View(), "\n")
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
	p := tea.NewProgram(m, tea.WithContext(ctx),
		tea.WithColorProfile(colorProfile(os.Environ())))
	m.prog = p
	m.agent = opts.NewAgent(func(e agent.Event) { p.Send(eventMsg{event: e}) })

	_, err := p.Run()

	return err
}
