package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/core"
)

func sendText(m *model, text string) tea.Cmd {
	_, cmd := m.Update(eventMsg{event: agent.Event{Kind: agent.EventTextDelta, Text: text}})
	return cmd
}

func TestStreamCoalescesDeltasUntilTick(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.addBlock(block{kind: blockAssistantText, text: "earlier"})
	m.View()
	version := m.transcript.version

	if cmd := sendText(m, ""); cmd != nil || m.textFlushArmed {
		t.Fatal("empty delta armed a timer")
	}
	cmd := sendText(m, "\n\n**hel")
	if cmd == nil || !m.textFlushArmed {
		t.Fatal("first delta did not arm a flush")
	}
	if next := sendText(m, "lo**"); next != nil {
		t.Fatal("second delta armed another timer")
	}
	m.View()
	if m.transcript.version != version || m.blocks[0].text != "earlier" {
		t.Fatal("unflushed text invalidated the rendered transcript")
	}
	if m.state != "streaming" {
		t.Fatalf("state = %q, want streaming", m.state)
	}

	msg := cmd()
	if _, ok := msg.(textFlushMsg); !ok {
		t.Fatalf("timer returned %T, want textFlushMsg", msg)
	}
	m.Update(msg)
	if got := m.blocks[0].text; got != "earlier\n\n**hello**" {
		t.Fatalf("flushed text = %q", got)
	}
	if m.pendingText.Len() != 0 || m.textFlushArmed {
		t.Fatal("flush left pending text or an armed timer")
	}
	m.View()
	if m.transcript.version != version+1 {
		t.Fatal("flush did not update the transcript exactly once")
	}
	if sendText(m, " next") == nil {
		t.Fatal("new batch did not arm its own timer")
	}
}

func TestStreamFlushesBeforeNonTextEvents(t *testing.T) {
	for _, event := range []agent.Event{
		{Kind: agent.EventCallStart, Call: &core.CallPart{Name: "read", Args: []byte(`{"path":"file.go"}`)}},
		{Kind: agent.EventCallEnd},
		{Kind: agent.EventUsage, Usage: &core.Usage{Out: 12}},
		{Kind: agent.EventError, Err: errors.New("failure")},
	} {
		t.Run(string(event.Kind), func(t *testing.T) {
			m := newModel(context.Background(), "test")
			sendText(m, "before")
			m.Update(eventMsg{event: event})
			if m.pendingText.Len() != 0 || len(m.blocks) == 0 || m.blocks[0].text != "before" {
				t.Fatalf("boundary did not flush preceding text: blocks=%+v", m.blocks)
			}
			if event.Kind == agent.EventCallStart && (len(m.blocks) != 2 || m.blocks[1].kind != blockToolCall || m.state != "tool") {
				t.Fatalf("tool event lost its ordering or state: blocks=%+v state=%s", m.blocks, m.state)
			}
			if event.Kind == agent.EventError && (len(m.blocks) != 2 || m.blocks[1].kind != blockNotice) {
				t.Fatalf("error event lost its ordering: blocks=%+v", m.blocks)
			}
		})
	}
}

func TestStreamKeepsTextOnEitherSideOfToolSeparate(t *testing.T) {
	m := newModel(context.Background(), "test")
	sendText(m, "before")
	m.Update(eventMsg{event: agent.Event{Kind: agent.EventCallStart, Call: &core.CallPart{Name: "read"}}})
	m.Update(eventMsg{event: agent.Event{Kind: agent.EventCallEnd}})
	if sendText(m, "after") != nil {
		t.Fatal("early flush armed a second timer while the first was outstanding")
	}
	m.Update(textFlushMsg{})
	if len(m.blocks) != 3 || m.blocks[0].text != "before" || m.blocks[1].kind != blockToolCall || m.blocks[2].text != "after" {
		t.Fatalf("blocks = %+v, want text, tool, text", m.blocks)
	}
}

func TestStreamCompletionFlushesFinalBatch(t *testing.T) {
	for _, err := range []error{nil, errors.New("failure"), context.Canceled} {
		name := "success"
		if err != nil {
			name = err.Error()
		}
		t.Run(name, func(t *testing.T) {
			m := newModel(context.Background(), "test")
			m.busy = true
			sendText(m, "final ")
			sendText(m, "text")
			m.Update(runDoneMsg{err: err})
			if m.busy || m.state != "idle" || m.pendingText.Len() != 0 {
				t.Fatal("completion left the stream active or text pending")
			}
			if len(m.blocks) == 0 || m.blocks[0].text != "final text" {
				t.Fatalf("completion lost final text: %+v", m.blocks)
			}
			if errors.Is(err, context.Canceled) && (len(m.blocks) != 2 || m.blocks[1].kind != blockNotice) {
				t.Fatal("cancellation notice did not follow the final text")
			}
			// A timer from the completed run may arrive while the next run
			// is active. It must release that run's text without duplication.
			m.addBlock(block{kind: blockUserText, text: "next question"})
			if sendText(m, "next answer") != nil {
				t.Fatal("completion forgot an outstanding timer")
			}
			m.Update(textFlushMsg{})
			if got := m.blocks[len(m.blocks)-1].text; got != "next answer" {
				t.Fatalf("late timer flushed %q, want next answer", got)
			}
			m.Update(textFlushMsg{})
			if got := m.blocks[len(m.blocks)-1].text; got != "next answer" {
				t.Fatalf("empty flush duplicated text: %q", got)
			}
		})
	}
}

func TestStreamQuitFlushesPendingText(t *testing.T) {
	m := newModel(context.Background(), "test")
	sendText(m, "pending")
	m.quit()
	if m.pendingText.Len() != 0 || len(m.blocks) != 1 || m.blocks[0].text != "pending" {
		t.Fatalf("quit discarded pending text: %+v", m.blocks)
	}
}

func TestStreamKeepsLargeIndividualReply(t *testing.T) {
	m := newModel(context.Background(), "test")
	chunk := strings.Repeat("long reply ", 400)
	for range 256 {
		sendText(m, chunk)
	}
	m.Update(runDoneMsg{})
	if len(m.blocks) != 1 || m.blocks[0].text != strings.Repeat(chunk, 256) {
		t.Fatal("large reply was split, truncated, or reordered")
	}
}

func TestStreamFlushPreservesScrollPosition(t *testing.T) {
	m := scrollModel(t, 100)
	m.layout()
	sendText(m, "\n"+strings.Repeat("new line\n", 10))
	m.Update(textFlushMsg{})
	m.layout()
	if !m.vp.AtBottom() {
		t.Fatal("flushed output did not follow the tail")
	}
	press(m, pgUp())
	offset := m.vp.YOffset()
	sendText(m, strings.Repeat("more\n", 10))
	m.layout()
	m.Update(textFlushMsg{})
	m.layout()
	if got := m.vp.YOffset(); got != offset {
		t.Fatalf("flush moved scrolled viewport from %d to %d", offset, got)
	}
}
