package tui

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/core"
	"github.com/xrzks/tau/internal/tool"
)

// withCommands replaces the command table for one test.
func withCommands(t *testing.T, list []commandSpec) {
	t.Helper()

	old := commandList
	commandList = list
	t.Cleanup(func() { commandList = old })
}

func keyPress(code rune) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: code, Text: string(code)}
}

func tab() tea.Key { return tea.Key{Code: tea.KeyTab} }

func TestParseCommand(t *testing.T) {
	tests := []struct {
		input  string
		want   command
		wantOK bool
	}{
		{"/new", command{name: "new"}, true},
		{"  /new  ", command{name: "new"}, true},
		{"/new extra", command{name: "new", args: "extra"}, true},
		{"hello", command{}, false},
		{"say /new", command{}, false},
		{"", command{}, false},
		// A leading slash in a multi-line prompt is text, not a command.
		{"/new\nthen explain", command{}, false},
	}

	for _, tt := range tests {
		got, ok := parseCommand(tt.input)
		if ok != tt.wantOK || got != tt.want {
			t.Errorf("parseCommand(%q) = %+v, %v; want %+v, %v", tt.input, got, ok, tt.want, tt.wantOK)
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
		got, ok := commandPrefix(tt.input)
		if ok != tt.wantOK || got != tt.want {
			t.Errorf("commandPrefix(%q) = %q, %v; want %q, %v", tt.input, got, ok, tt.want, tt.wantOK)
		}
	}
}

func TestMatchCommandsFiltersByPrefix(t *testing.T) {
	list := []commandSpec{{name: "new"}, {name: "note"}, {name: "help"}}

	got := matchCommands("n", list)
	if len(got) != 2 || got[0].name != "new" || got[1].name != "note" {
		t.Fatalf("matches = %+v, want new and note", got)
	}
	if got := matchCommands("x", list); len(got) != 0 {
		t.Fatalf("matches = %+v, want none", got)
	}
}

func TestCompletionMenuTracksTheName(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})

	for _, input := range []string{"/n"} {
		m.input.SetValue(input)
		if got := m.completions(); len(got) != 1 || got[0].name != "new" {
			t.Errorf("%q: completions = %+v, want /new", input, got)
		}
	}
	m.input.SetValue("/")
	if got := m.completions(); len(got) != 3 || got[0].name != "new" || got[1].name != "ro" || got[2].name != "skill" {
		t.Errorf("/: completions = %+v, want every command", got)
	}

	for _, input := range []string{"", "hello", "/new", "/new extra", "/x"} {
		m.input.SetValue(input)
		if got := m.completions(); len(got) != 0 {
			t.Errorf("%q: completions = %+v, want the menu closed", input, got)
		}
	}
}

func TestTabCompletesTheName(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	m.input.SetValue("/ne")

	m.Update(tea.KeyPressMsg(tab()))

	if got := m.input.Value(); got != "/new" {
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
	withCommands(t, []commandSpec{{name: "new"}, {name: "help"}})
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	m.input.SetValue("/")

	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(tea.KeyPressMsg(tab()))
	if got := m.input.Value(); got != "/help" {
		t.Fatalf("input = %q, want the second match", got)
	}

	m.input.SetValue("/")
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.comp != 1 {
		t.Fatalf("comp = %d, want up to wrap to the last match", m.comp)
	}

	// Typing is an edit, so the highlight starts over at the first match.
	m.Update(keyPress('n'))
	if m.comp != 0 {
		t.Fatalf("comp = %d, want the highlight reset after an edit", m.comp)
	}
}

func TestMenuTakesRowsFromTheTranscript(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	m.input.SetValue("/")

	lines := m.completionLines(80)
	if len(lines) != 3 || !strings.Contains(ansi.Strip(lines[0]), "/new") || !strings.Contains(ansi.Strip(lines[2]), "/skill") {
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
	m.addBlock(block{kind: blockUserText, text: "hello"})
	m.addBlock(block{kind: blockAssistantText, text: "hi"})
	m.usage = &core.Usage{In: 10, Out: 5}

	m.input.SetValue("/new")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if len(m.blocks) != 0 {
		t.Errorf("blocks = %d, want the transcript cleared", len(m.blocks))
	}
	if m.usage != nil {
		t.Errorf("usage = %+v, want the context readout cleared", m.usage)
	}
	if got := m.input.Value(); got != "" {
		t.Errorf("input = %q, want the command consumed", got)
	}
	if m.busy() {
		t.Error("busy after /new, want no run started")
	}
}

// Enter on a partial name takes the highlighted completion rather than
// reporting an unknown command.
func TestEnterRunsTheCompletedName(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.agent = agent.New(agent.Config{})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	m.addBlock(block{kind: blockAssistantText, text: "hi"})

	m.input.SetValue("/ne")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if len(m.blocks) != 0 {
		t.Fatalf("blocks = %+v, want /new to have run", m.blocks)
	}
	if got := m.input.Value(); got != "" {
		t.Fatalf("input = %q, want the command consumed", got)
	}
}

// A slash line that names no command is ordinary text, so a path or a shell
// line still reaches the model.
func TestUnknownCommandIsSentAsText(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.agent = agent.New(agent.Config{})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})

	m.input.SetValue("/bogus")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if n := len(m.blocks); n != 1 || m.blocks[0].kind != blockUserText {
		t.Fatalf("blocks = %+v, want one user block", m.blocks)
	}
	if got, want := m.blocks[0].text, "/bogus"; got != want {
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
	m.mode = &tool.Mode{}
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
		{"/ro on", true},
		{"/ro off", false},
	} {
		m.input.SetValue(tc.in)
		m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

		got := ansi.Strip(m.statusLine())
		if on := strings.Contains(got, "read-only"); on != tc.want {
			t.Fatalf("%q: status = %q, want read-only=%v", tc.in, got, tc.want)
		}
	}
}

// Without a sandbox there is nothing to enforce read-only mode with, so /ro says
// so instead of switching.
func TestSlashReadOnlyRefusesWithoutASandbox(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})

	m.input.SetValue("/ro")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if n := len(m.blocks); n != 1 || m.blocks[0].kind != blockNotice || !strings.Contains(m.blocks[0].text, "bwrap") {
		t.Fatalf("blocks = %+v, want one notice naming bwrap", m.blocks)
	}
}

// The mode is a session property: a new context keeps it.
func TestSlashNewKeepsReadOnly(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.agent = agent.New(agent.Config{})
	m.mode = &tool.Mode{}
	m.mode.SetReadOnly(true)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})

	m.input.SetValue("/new")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if !m.readOnly() {
		t.Fatal("read-only dropped by /new")
	}
}
