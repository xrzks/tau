package tui

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/openai"
)

func TestToolErrorMarksTheCall(t *testing.T) {
	var m model
	bash := openai.CallPart{Name: "bash", Args: []byte(`{"command":"exit 1"}`)}
	m.handleEvent(agent.Event{Kind: agent.EventCall, Call: agent.Call{Part: bash, Summary: "exit 1", Started: true}})
	m.handleEvent(agent.Event{Kind: agent.EventCall, Call: agent.Call{Part: bash, Text: "boom\nexit code 1\n", IsError: true}})

	if len(m.transcript.blocks) != 1 || m.transcript.blocks[0].kind != blockToolCall {
		t.Fatalf("blocks = %+v, want one tool call block", m.transcript.blocks)
	}
	if got, want := m.transcript.blocks[0].text, "exit 1"; got != want {
		t.Fatalf("block text = %q, want %q", got, want)
	}
	if !m.transcript.blocks[0].failed {
		t.Fatal("failed = false, want the call marked as failed")
	}

	lines := m.transcript.blocks[0].lines(80, false)
	got := ansi.Strip(strings.Join(lines, "|"))
	want := "✗ bash exit 1|    … ctrl+o for the full output"
	if got != want {
		t.Fatalf("lines = %q, want %q", got, want)
	}
	if out := m.transcript.blocks[0].output; !strings.Contains(out, "boom") {
		t.Fatalf("output = %q, want the whole result kept for ctrl+o", out)
	}

	m.handleEvent(agent.Event{Kind: agent.EventCall, Call: agent.Call{Text: "ok"}})
	if len(m.transcript.blocks) != 1 {
		t.Fatalf("blocks = %+v, want no output for a successful call", m.transcript.blocks)
	}
}

// A failure with no output of its own has only its exit code to show, and it
// shows it behind ctrl+o rather than in a row of its own.
func TestBareExitCodeIsBehindCtrlO(t *testing.T) {
	var m model
	call := openai.CallPart{Name: "bash", Args: []byte(`{"command":"false"}`)}
	m.handleEvent(agent.Event{Kind: agent.EventCall, Call: agent.Call{Part: call, Summary: "false", Started: true}})
	m.handleEvent(agent.Event{Kind: agent.EventCall, Call: agent.Call{Part: call, Text: "exit code 1", IsError: true}})

	lines := m.transcript.blocks[0].lines(80, false)
	if got, want := len(lines), 2; got != want {
		t.Fatalf("lines = %d, want %d", got, want)
	}
	if got, want := ansi.Strip(lines[0]), "✗ bash false"; got != want {
		t.Fatalf("line = %q, want %q", got, want)
	}
	if got, want := m.transcript.blocks[0].output, "exit 1"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

// Usage is a readout, not a block: it lands in the footer and never touches the
// transcript.
func TestUsageLandsInTheStatusLine(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 10})

	m.handleEvent(agent.Event{Kind: agent.EventUsage, Usage: &openai.Usage{In: 12_000, Out: 400, CacheRead: 9_000}})
	if len(m.transcript.blocks) != 0 {
		t.Fatalf("blocks = %+v, want the usage event to add no block", m.transcript.blocks)
	}

	got := ansi.Strip(m.statusLine())
	if !strings.HasPrefix(got, "tui  12.4k ctx") || !strings.HasSuffix(got, "test") {
		t.Fatalf("status line = %q, want the context size left of the gap and the model on the right", got)
	}
}

func TestThinkingLevelFollowsTheModel(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.thinking = "max"
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 10})

	got := ansi.Strip(m.statusLine())
	if !strings.HasSuffix(got, "test  max") {
		t.Fatalf("status line = %q, want the thinking level right of the model", got)
	}
}

func TestFormatTokens(t *testing.T) {
	tests := []struct {
		in   int
		want string
	}{
		{0, "0"},
		{987, "987"},
		{1_200, "1.2k"},
		{12_400, "12.4k"},
		{99_900, "99.9k"},
		{123_000, "123k"},
		{1_240_000, "1.2M"},
	}

	for _, tt := range tests {
		if got := formatTokens(tt.in); got != tt.want {
			t.Errorf("formatTokens(%d) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
