package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/xrzks/tau/internal/agent"
	cmd "github.com/xrzks/tau/internal/command"
	"github.com/xrzks/tau/internal/core"
	"github.com/xrzks/tau/internal/tool"
)

// withCommands replaces the command table for one test.
func withCommands(t *testing.T, list []cmd.Spec) {
	t.Helper()

	old := cmd.List
	cmd.List = list
	t.Cleanup(func() { cmd.List = old })
}

func keyPress(code rune) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: code, Text: string(code)}
}

func tab() tea.Key { return tea.Key{Code: tea.KeyTab} }

func TestParseCommand(t *testing.T) {
	tests := []struct {
		input  string
		want   cmd.Command
		wantOK bool
	}{
		{"/new", cmd.Command{Name: "new"}, true},
		{"  /new  ", cmd.Command{Name: "new"}, true},
		{"/new extra", cmd.Command{Name: "new", Args: "extra"}, true},
		{"hello", cmd.Command{}, false},
		{"say /new", cmd.Command{}, false},
		{"", cmd.Command{}, false},
		// A leading slash in a multi-line prompt is text, not a command.
		{"/new\nthen explain", cmd.Command{}, false},
	}

	for _, tt := range tests {
		got, ok := cmd.Parse(tt.input)
		if ok != tt.wantOK || got != tt.want {
			t.Errorf("Parse(%q) = %+v, %v; want %+v, %v", tt.input, got, ok, tt.want, tt.wantOK)
		}
	}
}

func TestCommandPrefix(t *testing.T) {
	tests := []struct {
		input  string
		want   string
		wantOK bool
	}{
		{"/", "", true},
		{"/n", "n", true},
		{" /ne ", "ne", true},
		{"/new", "", false},       // an exact name runs instead
		{"/new extra", "", false}, // arguments
		{"/new\nmore", "", false}, // multi-line prompt
		{"hello", "", false},
		{"", "", false},
	}

	for _, tt := range tests {
		got, ok := cmd.Prefix(tt.input)
		if ok != tt.wantOK || got != tt.want {
			t.Errorf("cmd.Prefix(%q) = %q, %v; want %q, %v", tt.input, got, ok, tt.want, tt.wantOK)
		}
	}
}

func TestMatchCommandsFiltersByPrefix(t *testing.T) {
	list := []cmd.Spec{{Name: "new"}, {Name: "note"}, {Name: "help"}}

	got := cmd.Match("n", list)
	if len(got) != 2 || got[0].Name != "new" || got[1].Name != "note" {
		t.Fatalf("matches = %+v, want new and note", got)
	}
	if got := cmd.Match("x", list); len(got) != 0 {
		t.Fatalf("matches = %+v, want none", got)
	}
}

func TestCompletionMenuTracksTheName(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})

	for _, input := range []string{"/n"} {
		m.composer.input.SetValue(input)
		if got := m.completions(); len(got) != 1 || got[0].name != "new" {
			t.Errorf("%q: completions = %+v, want /new", input, got)
		}
	}
	m.composer.input.SetValue("/")
	if got := m.completions(); len(got) != len(cmd.List) || got[0].name != "new" || got[len(got)-1].name != "skill" {
		t.Errorf("/: completions = %+v, want every command", got)
	}

	for _, input := range []string{"", "hello", "/new", "/new extra", "/x"} {
		m.composer.input.SetValue(input)
		if got := m.completions(); len(got) != 0 {
			t.Errorf("%q: completions = %+v, want the menu closed", input, got)
		}
	}
}

func TestTabCompletesTheName(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	m.composer.input.SetValue("/ne")

	m.Update(tea.KeyPressMsg(tab()))

	if got := m.composer.input.Value(); got != "/new" {
		t.Fatalf("input = %q, want /new", got)
	}
	if got := m.completions(); len(got) != 0 {
		t.Fatalf("completions = %+v, want the menu closed on an exact name", got)
	}
	if m.busy() {
		t.Error("busy after tab, want completion only")
	}
}

func TestArrowsMoveTheHighlight(t *testing.T) {
	withCommands(t, []cmd.Spec{{Name: "new"}, {Name: "help"}})
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	m.composer.input.SetValue("/")

	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(tea.KeyPressMsg(tab()))
	if got := m.composer.input.Value(); got != "/help" {
		t.Fatalf("input = %q, want the second match", got)
	}

	m.composer.input.SetValue("/")
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.composer.comp != 1 {
		t.Fatalf("comp = %d, want up to wrap to the last match", m.composer.comp)
	}

	// Typing is an edit, so the highlight starts over at the first match.
	m.Update(keyPress('n'))
	if m.composer.comp != 0 {
		t.Fatalf("comp = %d, want the highlight reset after an edit", m.composer.comp)
	}
}

func TestMenuTakesRowsFromTheTranscript(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	m.composer.input.SetValue("/")

	lines := m.completionLines(80)
	if len(lines) != len(cmd.List) || !strings.Contains(ansi.Strip(lines[0]), "/new") || !strings.Contains(ansi.Strip(lines[len(lines)-1]), "/skill") {
		t.Fatalf("menu = %q, want one row per command", lines)
	}

	rows, _ := m.layout()
	if len(rows) != m.height {
		t.Fatalf("rows = %d, want %d", len(rows), m.height)
	}
}

func TestSlashNewClearsTheTranscript(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.agent = agent.New(agent.Config{})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	m.transcript.add(block{kind: blockUserText, text: "hello"})
	m.transcript.add(block{kind: blockAssistantText, text: "hi"})
	m.usage = &core.Usage{In: 10, Out: 5}

	m.composer.input.SetValue("/new")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if len(m.transcript.blocks) != 0 {
		t.Errorf("blocks = %d, want the transcript cleared", len(m.transcript.blocks))
	}
	if m.usage != nil {
		t.Errorf("usage = %+v, want the context readout cleared", m.usage)
	}
	if got := m.composer.input.Value(); got != "" {
		t.Errorf("input = %q, want the command consumed", got)
	}
	if m.busy() {
		t.Error("busy after /new, want no run started")
	}
}

// A prompt after /new runs in the fresh context.
func TestSlashNewSendsTheRemainingPrompt(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.agent = agent.New(agent.Config{})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	m.transcript.add(block{kind: blockUserText, text: "hello"})

	m.composer.input.SetValue("/new summarize the last commit")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if len(m.transcript.blocks) != 1 || m.transcript.blocks[0].kind != blockUserText {
		t.Fatalf("blocks = %+v, want the new context and one user turn", m.transcript.blocks)
	}
	if got, want := m.transcript.blocks[0].text, "summarize the last commit"; got != want {
		t.Fatalf("sent text = %q, want %q", got, want)
	}
	if !m.busy() {
		t.Fatal("idle after a command with a prompt, want a run started")
	}
}

func TestEnterSubmitsPartialCommandAsText(t *testing.T) {
	for _, input := range []string{"/", "/ne", "/r", "/sk"} {
		t.Run(input, func(t *testing.T) {
			m := newModel(context.Background(), "test")
			m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
			m.transcript.add(block{kind: blockAssistantText, text: "hi"})
			m.composer.input.SetValue(input)
			if _, ok := m.selectedCompletion(); !ok {
				t.Fatal("expected a selected command completion")
			}

			m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

			if len(m.transcript.blocks) != 2 || m.transcript.blocks[0].text != "hi" || m.transcript.blocks[1].kind != blockUserText || m.transcript.blocks[1].text != input {
				t.Fatalf("blocks = %+v, want existing transcript followed by %q", m.transcript.blocks, input)
			}
			if !m.busy() || m.composer.input.Value() != "" {
				t.Fatalf("busy=%v, input=%q; want the typed text submitted", m.busy(), m.composer.input.Value())
			}
		})
	}
}

// A slash line that names no command is ordinary text, so a path or a shell
// line still reaches the model.
func TestUnknownCommandIsSentAsText(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.agent = agent.New(agent.Config{})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})

	m.composer.input.SetValue("/bogus")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if n := len(m.transcript.blocks); n != 1 || m.transcript.blocks[0].kind != blockUserText {
		t.Fatalf("blocks = %+v, want one user block", m.transcript.blocks)
	}
	if got, want := m.transcript.blocks[0].text, "/bogus"; got != want {
		t.Fatalf("sent text = %q, want %q", got, want)
	}
	if !m.busy() {
		t.Error("idle after an unknown command, want a run started")
	}
}

// /ro flips the session's mode, and the status line reports it: the mode has no
// other readout, since a successful command is not a notice.
func TestSlashReadOnlyTogglesTheMode(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.mode = tool.NewMode(true)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})

	if got := ansi.Strip(m.statusLine()); strings.Contains(got, "read-only") {
		t.Fatalf("status = %q, want a writable session at startup", got)
	}

	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"/ro", true},
		{"/ro", false},
		{"/ro:on", true},
		{"/ro:on", true},
		{"/ro:off", false},
		{"/ro:off", false},
	} {
		m.composer.input.SetValue(tc.in)
		m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

		got := ansi.Strip(m.statusLine())
		if on := strings.Contains(got, "read-only"); on != tc.want {
			t.Fatalf("%q: status = %q, want read-only=%v", tc.in, got, tc.want)
		}
		if m.busy() || len(m.transcript.blocks) != 0 {
			t.Fatalf("%q: busy=%v, blocks=%+v; want only a mode change", tc.in, m.busy(), m.transcript.blocks)
		}
		if got := m.composer.input.Value(); got != "" {
			t.Fatalf("input = %q, want the command consumed", got)
		}
	}
}

// The mode is named after a colon, so a task may start with any word.
func TestSlashReadOnlyRejectsTheSpaceForm(t *testing.T) {
	for _, input := range []string{"/ro on", "/ro off run the tests"} {
		t.Run(input, func(t *testing.T) {
			m := newModel(context.Background(), "test")
			m.agent = agent.New(agent.Config{})
			m.mode = tool.NewMode(true)
			m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})

			m.composer.input.SetValue(input)
			m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

			if m.readOnly() || m.busy() {
				t.Fatal("changed mode or started a run for the space form")
			}
			if len(m.transcript.blocks) != 1 || m.transcript.blocks[0].kind != blockNotice || !strings.Contains(m.transcript.blocks[0].text, "usage: /ro:") {
				t.Fatalf("blocks = %+v, want a usage notice naming the colon form", m.transcript.blocks)
			}
		})
	}
}

// A word that is neither a mode nor a task is a mistake about the mode, so it
// does not go to the model as a prompt.
func TestSlashReadOnlyRejectsAnUnknownSubCommand(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.agent = agent.New(agent.Config{})
	m.mode = tool.NewMode(true)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})

	m.composer.input.SetValue("/ro:sometimes review this")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if m.busy() || m.readOnly() {
		t.Fatal("started a run or changed the mode for an unknown sub-command")
	}
	if len(m.transcript.blocks) != 1 || !strings.Contains(m.transcript.blocks[0].text, "usage: /ro") {
		t.Fatalf("blocks = %+v, want a usage notice", m.transcript.blocks)
	}
}

// The menu offers the mode that is not current, so accepting the row always
// changes something.
func TestReadOnlyMenuOffersTheOppositeMode(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.agent = agent.New(agent.Config{})
	m.mode = tool.NewMode(true)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})

	for _, tc := range []struct {
		readOnly bool
		want     string
	}{
		{false, "ro:on"},
		{true, "ro:off"},
	} {
		m.mode.SetReadOnly(tc.readOnly)
		m.composer.input.SetValue("/ro:")
		if got := m.completions(); len(got) != 1 || got[0].name != tc.want {
			t.Fatalf("read-only=%v: completions = %+v, want %s", tc.readOnly, got, tc.want)
		}

		// The bare name offers it too, so the suggestion is reachable without
		// already knowing the colon.
		m.composer.input.SetValue("/ro")
		if got := m.completions(); len(got) != 1 || got[0].name != tc.want {
			t.Fatalf("/ro: completions = %+v, want %s", got, tc.want)
		}

		// The rest of the line is the prompt, so the menu closes.
		m.composer.input.SetValue("/ro:" + tc.want[3:] + " review this")
		if got := m.completions(); len(got) != 0 {
			t.Fatalf("completions = %+v, want the menu closed after a prompt", got)
		}
	}

	// Nothing to offer where the mode cannot be enforced.
	m.mode = tool.NewMode(false)
	m.composer.input.SetValue("/ro:")
	if got := m.completions(); len(got) != 0 {
		t.Fatalf("completions = %+v, want none without a sandbox", got)
	}
}

// The suggested row is a completion like any other: Tab fills it in and Enter
// runs it.
func TestReadOnlySuggestionCompletesAndRuns(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.mode = tool.NewMode(true)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	m.composer.input.SetValue("/ro:")

	m.Update(tea.KeyPressMsg(tab()))
	if got := m.composer.input.Value(); got != "/ro:on" {
		t.Fatalf("input = %q, want the suggested mode", got)
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.readOnly() {
		t.Fatal("the completed suggestion did not switch the mode")
	}
}

// Without a sandbox the mode cannot be set, so the task that came with it is
// dropped too: running it writable is the opposite of the request.
func TestSlashReadOnlyDropsThePromptWithoutASandbox(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.agent = agent.New(agent.Config{})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})

	m.composer.input.SetValue("/ro:on review this")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if m.busy() {
		t.Fatal("started a run without the mode it asked for")
	}
	if len(m.transcript.blocks) != 1 || !strings.Contains(m.transcript.blocks[0].text, "bwrap") {
		t.Fatalf("blocks = %+v, want one notice naming bwrap", m.transcript.blocks)
	}
}

func TestSlashReadOnlySendsTheRemainingPrompt(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  bool
		task  string
	}{
		{"/ro explore the repo", true, "explore the repo"},
		{"/ro:on review this", true, "review this"},
		{"/ro:off review this", false, "review this"},
		{"/ro invalid", true, "invalid"},
	} {
		t.Run(tc.input, func(t *testing.T) {
			m := newModel(context.Background(), "test")
			m.agent = agent.New(agent.Config{})
			m.mode = tool.NewMode(true)
			m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})

			m.composer.input.SetValue(tc.input)
			m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

			if m.readOnly() != tc.want {
				t.Fatalf("read-only = %v, want %v", m.readOnly(), tc.want)
			}
			if len(m.transcript.blocks) != 1 || m.transcript.blocks[0].kind != blockUserText {
				t.Fatalf("blocks = %+v, want one user turn", m.transcript.blocks)
			}
			if got := m.transcript.blocks[0].text; got != tc.task {
				t.Fatalf("sent text = %q, want %q", got, tc.task)
			}
			if !m.busy() {
				t.Fatal("idle after a command with a prompt, want a run started")
			}
			if got := m.composer.input.Value(); got != "" {
				t.Fatalf("input = %q, want the command consumed", got)
			}
		})
	}
}

// A task sent separately runs in the mode /ro set.
func TestSlashReadOnlyTaskIsSentSeparately(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.agent = agent.New(agent.Config{})
	m.mode = tool.NewMode(true)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})

	m.composer.input.SetValue("/ro:on")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if !m.readOnly() {
		t.Fatal("read-only not switched on")
	}
	if m.busy() || len(m.transcript.blocks) != 0 {
		t.Fatalf("busy=%v, blocks=%+v; want only a mode change", m.busy(), m.transcript.blocks)
	}

	m.composer.input.SetValue("explore the repo")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if n := len(m.transcript.blocks); n != 1 || m.transcript.blocks[0].kind != blockUserText {
		t.Fatalf("blocks = %+v, want one user block", m.transcript.blocks)
	}
	if got, want := m.transcript.blocks[0].text, "explore the repo"; got != want {
		t.Fatalf("sent text = %q, want %q", got, want)
	}
	if got := m.composer.input.Value(); got != "" {
		t.Fatalf("input = %q, want the line consumed", got)
	}
	if !m.busy() {
		t.Fatal("idle after a separate task, want a run started")
	}
}

// Without a sandbox there is nothing to enforce read-only mode with, so /ro says
// so instead of switching.
func TestSlashReadOnlyRefusesWithoutASandbox(t *testing.T) {
	for _, input := range []string{"/ro", "/ro:on", "/ro:off"} {
		t.Run(input, func(t *testing.T) {
			m := newModel(context.Background(), "test")
			m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})

			m.composer.input.SetValue(input)
			m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

			if n := len(m.transcript.blocks); n != 1 || m.transcript.blocks[0].kind != blockNotice || !strings.Contains(m.transcript.blocks[0].text, "bwrap") {
				t.Fatalf("blocks = %+v, want one notice naming bwrap", m.transcript.blocks)
			}
			if m.readOnly() || m.busy() {
				t.Fatal("changed mode or started a run after /ro was refused")
			}
			if got := m.composer.input.Value(); got != "" {
				t.Fatalf("input = %q, want the command consumed", got)
			}
		})
	}
}

// The mode is a session property: a new context keeps it.
func TestSlashNewKeepsReadOnly(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.agent = agent.New(agent.Config{})
	m.mode = tool.NewMode(true)
	m.mode.SetReadOnly(true)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})

	m.composer.input.SetValue("/new")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if !m.readOnly() {
		t.Fatal("read-only dropped by /new")
	}
}

// /compact starts a summarization instead of a run, and holds the prompt until
// the transcript it would run against exists.
func TestSlashCompactStartsASummarization(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.agent = agent.New(agent.Config{})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	m.transcript.add(block{kind: blockAssistantText, text: "hi"})

	m.composer.input.SetValue("/compact")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if !m.busy() {
		t.Fatal("idle after /compact, want the summarization running")
	}
	if got := m.composer.input.Value(); got != "" {
		t.Fatalf("input = %q, want the command consumed", got)
	}
	if len(m.transcript.blocks) != 1 {
		t.Fatalf("blocks = %+v, want the transcript untouched", m.transcript.blocks)
	}
}

// The prompt behind /compact runs once the summary has landed, including when
// the transcript was already short enough to compact.
func TestCompactStartsTheWaitingPrompt(t *testing.T) {
	for _, done := range []error{nil, agent.ErrNothingToCompact} {
		name := "compacted"
		if done != nil {
			name = "nothing to compact"
		}
		t.Run(name, func(t *testing.T) {
			m := newModel(context.Background(), "test")
			m.agent = agent.New(agent.Config{})
			m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})

			m.afterCompact = "next task"
			m.Update(eventMsg{event: agent.Event{Kind: agent.EventDone, Err: done}})

			if !m.busy() {
				t.Fatal("idle, want the waiting prompt to run")
			}
			if m.afterCompact != "" {
				t.Fatal("the waiting prompt was not cleared")
			}
			last := m.transcript.blocks[len(m.transcript.blocks)-1]
			if last.kind != blockUserText || last.text != "next task" {
				t.Fatalf("blocks = %+v, want the prompt as the next turn", m.transcript.blocks)
			}
		})
	}
}

// A compaction that failed leaves the context the user wanted gone, so the
// prompt behind it is dropped rather than run against it.
func TestFailedCompactDropsTheWaitingPrompt(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.agent = agent.New(agent.Config{})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})

	m.afterCompact = "next task"
	m.Update(eventMsg{event: agent.Event{Kind: agent.EventDone, Err: errors.New("summarize: boom")}})

	if m.busy() {
		t.Fatal("busy, want the failed compaction to leave the model idle")
	}
	for _, b := range m.transcript.blocks {
		if b.kind == blockUserText {
			t.Fatalf("blocks = %+v, want the waiting prompt dropped", m.transcript.blocks)
		}
	}
}

// The scrollback is what the user watched, so a compaction leaves a notice and
// nothing else.
func TestCompactionLeavesANotice(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.transcript.add(block{kind: blockAssistantText, text: "hi"})

	m.handleEvent(agent.Event{Kind: agent.EventCompacted, Compaction: &agent.Compaction{Removed: 42, Kept: 8, Before: 91_000}})

	if len(m.transcript.blocks) != 2 {
		t.Fatalf("blocks = %+v, want a notice after the transcript", m.transcript.blocks)
	}
	notice := m.transcript.blocks[1]
	if notice.kind != blockNotice || !strings.Contains(notice.text, "42") || !strings.Contains(notice.text, "91.0k") {
		t.Fatalf("notice = %+v", notice)
	}
}
