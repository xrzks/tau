package tui

import (
	"context"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/xrzks/tau/internal/agent"
)

// newSteerModel is a model mid-run, with an agent to queue messages on.
func newSteerModel(t *testing.T) *model {
	t.Helper()

	m := newTestModel(t)
	m.agent = agent.New(agent.Config{})
	m.startRun("first")
	t.Cleanup(m.run.interrupt)

	return m
}

func typeAndSend(m *model, text string) {
	m.Update(tea.PasteMsg{Content: text})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
}

func lastBlock(m *model) block {
	return m.transcript.blocks[len(m.transcript.blocks)-1]
}

// Enter during a run queues the prompt for the run instead of dropping it, and
// shows it above the input until the model reads it.
func TestEnterDuringARunQueuesTheMessage(t *testing.T) {
	m := newSteerModel(t)

	typeAndSend(m, "also the docs")

	if m.composer.value() != "" || !slices.Equal(m.queued, []string{"also the docs"}) {
		t.Fatalf("input = %q, queued = %q; want the message queued", m.composer.value(), m.queued)
	}
	if !m.busy() {
		t.Fatal("queuing a message ended the run")
	}
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "› also the docs · queued") {
		t.Fatalf("view does not show the queued message:\n%s", view)
	}

	m.Update(eventMsg{event: agent.Event{Kind: agent.EventSteer, Text: "also the docs"}})
	if len(m.queued) != 0 {
		t.Fatalf("queued = %q after the model read it", m.queued)
	}
	if b := lastBlock(m); b.kind != blockUserText || b.text != "also the docs" {
		t.Fatalf("last block = %+v, want the message in the transcript", b)
	}
}

// A run that ends before the model reads a queued message starts the next run
// with it, so nothing the user sent is left waiting.
func TestQueuedMessageStartsTheNextRun(t *testing.T) {
	m := newSteerModel(t)
	typeAndSend(m, "one")
	typeAndSend(m, "two")

	m.Update(eventMsg{event: agent.Event{Kind: agent.EventDone}})

	if !m.busy() {
		t.Fatal("unread messages did not start a run")
	}
	if b := lastBlock(m); b.kind != blockUserText || b.text != "one\n\ntwo" {
		t.Fatalf("last block = %+v, want both messages as the next prompt", b)
	}
	if len(m.queued) != 0 || m.agent.Unsteer() != nil {
		t.Fatal("messages stayed queued after they started a run")
	}
}

// An interrupted run hands unread messages back to the prompt, ahead of the
// draft, instead of sending them.
func TestInterruptHandsQueuedMessagesBack(t *testing.T) {
	m := newSteerModel(t)
	typeAndSend(m, "queued")
	m.Update(tea.PasteMsg{Content: "draft"})

	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m.Update(eventMsg{event: agent.Event{Kind: agent.EventDone, Err: context.Canceled}})

	if m.busy() {
		t.Fatal("interrupted run started another")
	}
	if got := m.composer.value(); got != "queued\n\ndraft" {
		t.Fatalf("input = %q, want the queued message and the draft", got)
	}
	if len(m.queued) != 0 || m.agent.Unsteer() != nil {
		t.Fatal("messages stayed queued after the run was interrupted")
	}
}

// A command typed during a run is not sent to the model as text; it stays in
// the prompt for when the run ends.
func TestCommandDuringARunWaits(t *testing.T) {
	m := newSteerModel(t)

	typeAndSend(m, "/new")

	if m.composer.value() != "/new" || len(m.queued) != 0 || m.agent.Unsteer() != nil {
		t.Fatalf("input = %q, queued = %q; want the command kept in the prompt", m.composer.value(), m.queued)
	}
	if b := lastBlock(m); b.kind != blockNote {
		t.Fatalf("last block = %+v, want a note that the command waits", b)
	}
}
