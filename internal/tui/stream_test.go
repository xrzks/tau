package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/openai"
)

// transcriptRebuilt reports whether the transcript changed since the last
// render, and marks the current content as rendered.
func transcriptRebuilt(m *model) bool {
	_, changed := m.renderLines()
	return changed
}

func sendText(m *model, text string) tea.Cmd {
	_, cmd := m.Update(eventMsg{event: agent.Event{Kind: agent.EventText, Text: text}})
	return cmd
}

func TestStreamCoalescesDeltasUntilTick(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.transcript.add(block{kind: blockAssistantText, text: "earlier"})
	m.View()

	if cmd := sendText(m, ""); cmd != nil || m.transcript.flushArmed {
		t.Fatal("empty delta armed a timer")
	}
	cmd := sendText(m, "\n\n**hel")
	if cmd == nil || !m.transcript.flushArmed {
		t.Fatal("first delta did not arm a flush")
	}
	if next := sendText(m, "lo**"); next != nil {
		t.Fatal("second delta armed another timer")
	}
	m.View()
	if transcriptRebuilt(m) || m.transcript.blocks[0].text != "earlier" {
		t.Fatal("unflushed text invalidated the rendered transcript")
	}
	if m.run.phase != runStreaming {
		t.Fatalf("phase = %v, want streaming", m.run.phase)
	}

	msg := cmd()
	if _, ok := msg.(textFlushMsg); !ok {
		t.Fatalf("timer returned %T, want textFlushMsg", msg)
	}
	m.Update(msg)
	if got := m.transcript.blocks[0].text; got != "earlier\n\n**hello**" {
		t.Fatalf("flushed text = %q", got)
	}
	if m.transcript.pending.Len() != 0 || m.transcript.flushArmed {
		t.Fatal("flush left pending text or an armed timer")
	}
	if !transcriptRebuilt(m) {
		t.Fatal("flush did not update the transcript")
	}
	if transcriptRebuilt(m) {
		t.Fatal("flush updated the transcript twice")
	}
	if sendText(m, " next") == nil {
		t.Fatal("new batch did not arm its own timer")
	}
}

func TestStreamFlushesBeforeNonTextEvents(t *testing.T) {
	for _, event := range []agent.Event{
		{Kind: agent.EventCall, Call: agent.Call{Part: openai.CallPart{Name: "read", Args: []byte(`{"path":"file.go"}`)}, Summary: "file.go", Started: true}},
		{Kind: agent.EventCall},
		{Kind: agent.EventUsage, Usage: &openai.Usage{Out: 12}},
		{Kind: agent.EventDone, Err: errors.New("failure")},
		{Kind: agent.EventNotice, Notice: agent.Notice{Kind: agent.NoticeRetry, Text: "retrying in 2s"}},
		{Kind: agent.EventNotice, Notice: agent.Notice{Text: "response truncated"}},
	} {
		t.Run(string(event.Kind), func(t *testing.T) {
			m := newModel(context.Background(), "test")
			sendText(m, "before")
			m.Update(eventMsg{event: event})
			if m.transcript.pending.Len() != 0 || len(m.transcript.blocks) == 0 || m.transcript.blocks[0].text != "before" {
				t.Fatalf("boundary did not flush preceding text: blocks=%+v", m.transcript.blocks)
			}
			if event.Kind == agent.EventCall && event.Call.Started && (len(m.transcript.blocks) != 2 || m.transcript.blocks[1].kind != blockToolCall || m.run.phase != runTool) {
				t.Fatalf("tool event lost its ordering or state: blocks=%+v phase=%v", m.transcript.blocks, m.run.phase)
			}
			if (event.Kind == agent.EventDone || event.Kind == agent.EventNotice) && (len(m.transcript.blocks) != 2 || m.transcript.blocks[1].kind != blockNotice) {
				t.Fatalf("notice event lost its ordering: blocks=%+v", m.transcript.blocks)
			}
		})
	}
}

// A notice about a failure is the error item, and one about how the session
// runs is the quiet note beside it.
func TestNoticeKindsChooseTheTranscriptItem(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind agent.NoticeKind
		want blockKind
	}{
		{name: "retry", kind: agent.NoticeRetry, want: blockNotice},
		{name: "plain", want: blockNotice},
		{name: "info", kind: agent.NoticeInfo, want: blockNote},
		{name: "compacted", kind: agent.NoticeCompacted, want: blockNote},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newModel(context.Background(), "test")
			m.Update(eventMsg{event: agent.Event{Kind: agent.EventNotice, Notice: agent.Notice{Kind: tc.kind, Text: "note"}}})

			if len(m.transcript.blocks) != 1 || m.transcript.blocks[0].kind != tc.want {
				t.Fatalf("blocks = %+v, want one block of kind %d", m.transcript.blocks, tc.want)
			}
		})
	}
}

func TestStreamKeepsTextOnEitherSideOfToolSeparate(t *testing.T) {
	m := newModel(context.Background(), "test")
	sendText(m, "before")
	m.Update(eventMsg{event: agent.Event{Kind: agent.EventCall, Call: agent.Call{Part: openai.CallPart{Name: "read"}, Started: true}}})
	m.Update(eventMsg{event: agent.Event{Kind: agent.EventCall}})
	if sendText(m, "after") != nil {
		t.Fatal("early flush armed a second timer while the first was outstanding")
	}
	m.Update(textFlushMsg{})
	if len(m.transcript.blocks) != 3 || m.transcript.blocks[0].text != "before" || m.transcript.blocks[1].kind != blockToolCall || m.transcript.blocks[2].text != "after" {
		t.Fatalf("blocks = %+v, want text, tool, text", m.transcript.blocks)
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
			m.run.phase = runStreaming
			sendText(m, "final ")
			sendText(m, "text")
			m.Update(eventMsg{event: agent.Event{Kind: agent.EventDone, Err: err}})
			if m.run.phase != runIdle || m.transcript.pending.Len() != 0 {
				t.Fatal("completion left the stream active or text pending")
			}
			if len(m.transcript.blocks) == 0 || m.transcript.blocks[0].text != "final text" {
				t.Fatalf("completion lost final text: %+v", m.transcript.blocks)
			}
			if errors.Is(err, context.Canceled) && (len(m.transcript.blocks) != 2 || m.transcript.blocks[1].kind != blockNotice) {
				t.Fatal("cancellation notice did not follow the final text")
			}
			// A timer from the completed run may arrive while the next run is active.
			m.transcript.add(block{kind: blockUserText, text: "next question"})
			if sendText(m, "next answer") != nil {
				t.Fatal("completion forgot an outstanding timer")
			}
			m.Update(textFlushMsg{})
			if got := m.transcript.blocks[len(m.transcript.blocks)-1].text; got != "next answer" {
				t.Fatalf("late timer flushed %q, want next answer", got)
			}
			m.Update(textFlushMsg{})
			if got := m.transcript.blocks[len(m.transcript.blocks)-1].text; got != "next answer" {
				t.Fatalf("empty flush duplicated text: %q", got)
			}
		})
	}
}

func TestStreamQuitFlushesPendingText(t *testing.T) {
	m := newModel(context.Background(), "test")
	sendText(m, "pending")
	m.quit()
	if m.transcript.pending.Len() != 0 || len(m.transcript.blocks) != 1 || m.transcript.blocks[0].text != "pending" {
		t.Fatalf("quit discarded pending text: %+v", m.transcript.blocks)
	}
}

func TestStreamKeepsLargeIndividualReply(t *testing.T) {
	m := newModel(context.Background(), "test")
	chunk := strings.Repeat("long reply ", 400)
	for range 256 {
		sendText(m, chunk)
	}
	m.Update(eventMsg{event: agent.Event{Kind: agent.EventDone}})
	if len(m.transcript.blocks) != 1 || m.transcript.blocks[0].text != strings.Repeat(chunk, 256) {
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
