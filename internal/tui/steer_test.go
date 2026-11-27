package tui

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

// typeDuring is a model whose agent calls during once for every event before
// the model sees it, so a test can type while a run is in flight. The commands
// the model returns for events are kept in cmds.
func typeDuring(t *testing.T, p *scriptProvider, during func(m *model, e agent.Event)) (*model, *[]tea.Cmd) {
	t.Helper()
	var cmds []tea.Cmd
	m := newModel(t.Context(), Options{Model: "test-model", ReasoningEffort: "low"})
	m.agent = agent.New(agent.Config{
		Provider: p,
		Tools:    tool.Tools{echoTool{}},
		Model:    "test",
		Events: func(e agent.Event) {
			during(m, e)
			if cmd := m.handleEvent(e); cmd != nil {
				cmds = append(cmds, cmd)
			}
		},
	})
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 20})

	return m, &cmds
}

// typeOnce types text and presses key the first time an event of kind arrives.
func typeOnce(kind agent.EventKind, text, key string) func(*model, agent.Event) {
	done := false

	return func(m *model, e agent.Event) {
		if done || e.Kind != kind {
			return
		}
		done = true
		m.input.SetValue(text)
		m.handleKey(typeKey(key))
	}
}

func TestEnterDuringARunSteersIt(t *testing.T) {
	p := &scriptProvider{steps: [][]openai.Chunk{
		{{Call: &openai.CallPart{ID: "c1", Name: "bash", Args: []byte(`{}`)}}},
		{{Text: "done"}},
	}}
	m, _ := typeDuring(t, p, typeOnce(agent.EventCall, "and the kernel", "enter"))
	submitRun(t, m, "which os?")

	sent := p.sent[1].Messages
	if last := sent[len(sent)-1]; last.Role != openai.RoleUser || last.Text != "and the kernel" {
		t.Fatalf("second request ends with %+v, want the steered message", last)
	}
	got := strings.Join(printed(m), "|")
	want := "> which os?||[#] bash uname -a||> and the kernel||done|"
	if got != want {
		t.Fatalf("scrollback = %q, want %q", got, want)
	}
	if len(m.steers) != 0 || len(m.followUps) != 0 {
		t.Fatalf("steers = %q, follow-ups = %q, want both empty", m.steers, m.followUps)
	}
}

func TestSteeringIsShownUntilTheModelReadsIt(t *testing.T) {
	m := testModel(t)
	m.startRun("hi")
	m.input.SetValue("also this")
	m.handleKey(typeKey("enter"))

	if got := viewText(m); !strings.Contains(got, ">> steering: also this") {
		t.Fatalf("view = %q, want the pending steer", got)
	}
	if m.input.Value() != "" {
		t.Fatalf("prompt = %q, want it emptied", m.input.Value())
	}
	m.handleEvent(agent.Event{Kind: agent.EventSteer, Text: "also this"})
	if got := viewText(m); strings.Contains(got, "steering") {
		t.Fatalf("view = %q, want the steer gone once read", got)
	}
}

func TestTabDuringARunQueuesAFollowUp(t *testing.T) {
	p := &scriptProvider{steps: [][]openai.Chunk{{{Text: "one"}}, {{Text: "two"}}}}
	m, cmds := typeDuring(t, p, typeOnce(agent.EventText, "next", "tab"))
	m.input.SetValue("first")
	m.handleKey(typeKey("enter"))().(tea.BatchMsg)[1]()

	if len(p.sent) != 1 {
		t.Fatalf("requests = %d, want the follow-up kept out of the first run", len(p.sent))
	}
	if !m.run.busy() || len(*cmds) != 1 {
		t.Fatalf("busy = %v, commands = %d, want the follow-up started", m.run.busy(), len(*cmds))
	}
	batch := (*cmds)[0]().(tea.BatchMsg)
	batch[1]()

	got := strings.Join(printed(m), "|")
	want := "> first||one||> next||two|"
	if got != want {
		t.Fatalf("scrollback = %q, want %q", got, want)
	}
}

func TestSlashCommandDuringARunWaitsForTheEnd(t *testing.T) {
	m := testModel(t)
	m.startRun("hi")
	m.input.SetValue("/exit")
	m.handleKey(typeKey("enter"))

	if len(m.steers) != 0 || len(m.followUps) != 1 {
		t.Fatalf("steers = %q, follow-ups = %q, want the command queued", m.steers, m.followUps)
	}
	if got := m.agent.Unsteer(); got != nil {
		t.Fatalf("agent got %q, want nothing", got)
	}
}

func TestInterruptHandsQueuedTextBack(t *testing.T) {
	m := testModel(t)
	m.startRun("hi")
	for _, step := range []struct{ text, key string }{{"steer me", "enter"}, {"later", "tab"}, {"half typed", ""}} {
		m.input.SetValue(step.text)
		if step.key != "" {
			m.handleKey(typeKey(step.key))
		}
	}
	m.handleKey(typeKey("esc"))
	m.handleEvent(agent.Event{Kind: agent.EventDone, Err: context.Canceled})

	if m.run.busy() {
		t.Fatal("an interrupted run sent a follow-up")
	}
	if got, want := m.input.Value(), "steer me\n\nlater\n\nhalf typed"; got != want {
		t.Fatalf("prompt = %q, want %q", got, want)
	}
}

func TestCtrlCDuringARunClearsTheDraftFirst(t *testing.T) {
	m := testModel(t)
	m.startRun("hi")
	m.input.SetValue("draft")
	m.handleKey(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})

	if m.input.Value() != "" || !m.run.busy() {
		t.Fatalf("prompt = %q, busy = %v, want the draft cleared and the run going", m.input.Value(), m.run.busy())
	}
}
