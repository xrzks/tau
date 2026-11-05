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

// resultModel is a model showing tool results, sized for a readable transcript.
func resultModel(t *testing.T) *model {
	t.Helper()

	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 20})

	return m
}

func callStart(name, id, command string) agent.Event {
	return agent.Event{Kind: agent.EventCall, Call: agent.Call{
		Part:    core.CallPart{ID: id, Name: name, Args: []byte(`{"command":"` + command + `"}`)},
		Summary: command,
		Started: true,
	}}
}

func callEnd(name, id, text string, isErr bool) agent.Event {
	return agent.Event{Kind: agent.EventCall, Call: agent.Call{
		Part:    core.CallPart{ID: id, Name: name},
		Text:    text,
		IsError: isErr,
	}}
}

// transcriptText is the rendered transcript as the screen shows it.
func transcriptText(m *model) string {
	lines, _ := m.renderLines()

	return ansi.Strip(strings.Join(lines, "\n"))
}

// A failure keeps its call line and gains one hint row: the result itself is
// behind ctrl+o, where it costs no rows and stays whole.
func TestFailureShowsTheCallAndTheHint(t *testing.T) {
	m := resultModel(t)
	m.handleEvent(callStart("bash", "1", "go build ./..."))
	m.handleEvent(callEnd("bash", "1", "building\nexit code 1\n", true))

	got := transcriptText(m)
	want := failedMark + "bash go build ./...\n    … ctrl+o for the full output"
	if got != want {
		t.Fatalf("transcript = %q, want %q", got, want)
	}
}

// A failure with no output at all still shows the hint: its exit code is the
// only thing to reveal, and it is worth one row to point at it.
func TestFailureWithoutOutputStillPointsAtThePane(t *testing.T) {
	m := resultModel(t)
	m.handleEvent(callStart("bash", "1", "noop"))
	m.handleEvent(callEnd("bash", "1", "", true))

	if got, want := transcriptText(m), failedMark+"bash noop\n    … ctrl+o for the full output"; got != want {
		t.Fatalf("transcript = %q, want %q", got, want)
	}
}

// A success stays on its call line: there is nothing a reader cannot predict,
// and the output is a ctrl+o away.
func TestSuccessShowsOnlyTheCall(t *testing.T) {
	for _, text := range []string{"ok\n", "a\nb\nc\nd\n"} {
		m := resultModel(t)
		m.handleEvent(callStart("bash", "1", "go test ./..."))
		m.handleEvent(callEnd("bash", "1", text, false))

		if got, want := transcriptText(m), callMark+"bash go test ./..."; got != want {
			t.Fatalf("transcript = %q, want %q", got, want)
		}
	}
}

// A read echoes the file the call line already names, so its result adds
// nothing either.
func TestReadShowsOnlyTheCall(t *testing.T) {
	m := resultModel(t)
	m.handleEvent(agent.Event{Kind: agent.EventCall, Call: agent.Call{
		Part:    core.CallPart{Name: "read", ID: "1", Args: []byte(`{"path":"a.go"}`)},
		Summary: "a.go",
		Started: true,
	}})
	m.handleEvent(callEnd("read", "1", "package main\n", false))

	if got, want := transcriptText(m), callMark+"read a.go"; got != want {
		t.Fatalf("transcript = %q, want %q", got, want)
	}
}

// Results are paired by call id: closeCalls emits a start and an end for calls
// that never ran, so the transcript cannot pair them by position.
func TestResultsPairByID(t *testing.T) {
	m := resultModel(t)
	m.handleEvent(callStart("bash", "first", "echo one"))
	m.handleEvent(callStart("bash", "second", "echo two"))
	m.handleEvent(callEnd("bash", "first", "one\n", false))

	blocks := m.transcript.blocks
	if len(blocks) != 2 {
		t.Fatalf("blocks = %+v, want two calls", blocks)
	}
	if blocks[0].output == "" || blocks[1].output != "" {
		t.Fatalf("outputs = %q, %q; want the result on the first call", blocks[0].output, blocks[1].output)
	}
}

// ctrl+o reveals the whole result, which is the only way to read what the
// preview folded away.
func TestCtrlORevealsTheFullResult(t *testing.T) {
	m := resultModel(t)
	m.handleEvent(callStart("bash", "1", "go test ./..."))
	m.handleEvent(callEnd("bash", "1", "a\nb\nc\nd\ne\n", false))

	if !press(m, tea.Key{Code: 'o', Mod: tea.ModCtrl}) {
		t.Fatal("ctrl+o was not handled")
	}
	if !m.out.open {
		t.Fatal("ctrl+o did not open the result pane")
	}

	rows, _ := m.layout()
	pane := ansi.Strip(strings.Join(rows, "\n"))
	for _, want := range []string{"bash go test ./...", "esc to close", "a", "e"} {
		if !strings.Contains(pane, want) {
			t.Errorf("pane = %q, want %q", pane, want)
		}
	}

	// esc closes the pane; it must not reach the prompt or cancel a run.
	if !press(m, tea.Key{Code: tea.KeyEsc}) {
		t.Fatal("esc was not handled while the pane was open")
	}
	if m.out.open {
		t.Fatal("esc did not close the result pane")
	}
}

// The transcript comes back when the pane closes, rather than staying replaced.
func TestClosingThePaneRestoresTheTranscript(t *testing.T) {
	m := resultModel(t)
	m.handleEvent(callStart("bash", "1", "echo ok"))
	m.handleEvent(callEnd("bash", "1", "ok\n", false))
	before := transcriptText(m)

	press(m, tea.Key{Code: 'o', Mod: tea.ModCtrl})
	press(m, tea.Key{Code: tea.KeyEsc})

	if got := transcriptText(m); got != before {
		t.Fatalf("transcript = %q, want %q", got, before)
	}
}

// A call that is still running has no result yet, so the reveal key finds the
// newest call that does.
func TestCtrlOWithNoResultDoesNothing(t *testing.T) {
	m := resultModel(t)
	m.handleEvent(callStart("bash", "1", "sleep 10"))

	m.handleKey(tea.KeyPressMsg(tea.Key{Code: 'o', Mod: tea.ModCtrl}))
	if m.out.open {
		t.Fatal("ctrl+o opened a pane with no result to show")
	}
}

// A long result row never reaches the transcript, so one minified JSON line
// cannot turn into twenty rows: the block is the call line and its hint however
// wide the output is.
func TestResultRowsNeverWidenTheBlock(t *testing.T) {
	m := resultModel(t)
	m.width = 40
	m.handleEvent(callStart("bash", "1", "go test"))
	m.handleEvent(callEnd("bash", "1", strings.Repeat("x", 200)+"\nexit code 1\n", true))

	lines, _ := m.renderLines()
	if len(lines) != 2 {
		t.Fatalf("rows = %d (%q), want the call and its hint", len(lines), lines)
	}
	for i, line := range lines {
		if got := ansi.StringWidth(line); got > 40 {
			t.Errorf("row %d width = %d, want at most 40", i, got)
		}
	}
}

// The result is part of the block's render key, so a call that gains one
// re-renders, and a settled call does not render again.
func TestResultRowsInvalidateTheRenderCache(t *testing.T) {
	m := model{width: 40}
	m.transcript.add(block{kind: blockToolCall, id: "1", name: "bash", text: "go test"})
	before, _ := m.renderLines()

	m.transcript.finishCall("1", false, tool.Result{Meta: "1 line", Lines: []string{"ok"}, Preview: []string{"ok"}})
	got, changed := m.renderLines()
	if !changed {
		t.Fatal("a finished call did not invalidate the transcript")
	}
	if plain := ansi.Strip(strings.Join(got, "\n")); plain != callMark+"bash go test" {
		t.Fatalf("transcript = %q", plain)
	}
	if _, changed := m.renderLines(); changed {
		t.Fatal("a settled result rendered again")
	}
	if len(before) != 1 {
		t.Fatalf("rows before = %d, want the call line alone", len(before))
	}
}

// The pane opens on the tail, since the last line is what a failure is read for,
// and a resize cannot leave it scrolled past the end.
func TestPaneShowsTheTailAndClampsOnResize(t *testing.T) {
	m := resultModel(t)
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 8})

	text := strings.Repeat("line\n", 40) + "last\n"
	m.handleEvent(callStart("bash", "1", "go test"))
	m.handleEvent(callEnd("bash", "1", text, false))
	m.showOutput()
	m.layout()

	rows, _ := m.layout()
	if pane := ansi.Strip(strings.Join(rows, "\n")); !strings.Contains(pane, "last") {
		t.Fatalf("pane = %q, want the result's last line", pane)
	}

	// Growing the terminal shows more rows; shrinking again must not leave the
	// view scrolled past the result.
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 60})
	m.layout()
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 8})
	m.layout()
	if max := m.out.maxOffset(); m.out.vp.YOffset() > max {
		t.Fatalf("offset = %d, want at most %d", m.out.vp.YOffset(), max)
	}
}

// The pane scrolls on its own keys, and the transcript underneath keeps its
// place while it is open.
func TestPaneScrollsWithoutMovingTheTranscript(t *testing.T) {
	m := resultModel(t)
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 8})
	m.handleEvent(callStart("bash", "1", "go test"))
	m.handleEvent(callEnd("bash", "1", strings.Repeat("line\n", 40), false))

	m.showOutput()
	m.layout()
	if !press(m, pgUp()) {
		t.Fatal("pgup was not handled by the pane")
	}
	if m.out.vp.YOffset() == m.out.maxOffset() {
		t.Fatal("pgup did not scroll the pane")
	}
	if !press(m, tea.Key{Code: tea.KeyEsc}) || m.out.open {
		t.Fatal("esc did not close the pane")
	}
}

// A result row wider than the terminal is wrapped, not left for the viewport to
// pan to or for the screen to wrap: the pane shows the whole result, and no row
// exceeds the width.
func TestPaneWrapsWideRows(t *testing.T) {
	m := resultModel(t)
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	text := strings.Repeat("wide-", 40)
	m.handleEvent(callStart("bash", "1", "cat wide.txt"))
	m.handleEvent(callEnd("bash", "1", text+"\n", false))
	m.showOutput()
	m.layout()

	fits := func(width int) {
		t.Helper()
		for i, row := range m.out.lines {
			if got := ansi.StringWidth(row); got > width {
				t.Fatalf("width %d: pane row %d is %d cells: %q", width, i, got, row)
			}
		}
		if joined := strings.Join(m.out.lines, ""); !strings.Contains(joined, text) {
			t.Fatal("wrapping lost the row's text")
		}
	}
	fits(40)

	// A tilted wheel or a trackpad's horizontal component must not pan it.
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelRight})
	if got := m.out.vp.XOffset(); got != 0 {
		t.Fatalf("the pane panned to %d cells", got)
	}

	// Narrowing re-wraps, so the rows keep fitting the terminal.
	m.Update(tea.WindowSizeMsg{Width: 20, Height: 12})
	m.layout()
	fits(20)
}

// A tab has no cell width but the terminal expands it, so the pane draws the
// result's own rows, where a tab is already spaces, instead of the raw text.
func TestPaneDrawsTabsAsSpaces(t *testing.T) {
	m := resultModel(t)
	m.handleEvent(callStart("bash", "1", "ls"))
	m.handleEvent(callEnd("bash", "1", "one\ttwo\n", false))
	m.showOutput()

	rows, _ := m.layout()
	if got := strings.Join(rows, "\n"); strings.Contains(got, "\t") {
		t.Fatalf("pane = %q, want no tab", got)
	}
	if !strings.Contains(ansi.Strip(strings.Join(rows, "\n")), "one    two") {
		t.Fatalf("pane = %q, want the tab drawn as spaces", ansi.Strip(strings.Join(rows, "\n")))
	}
}
