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

func TestRunPhaseLifecycle(t *testing.T) {
	m := newModel(context.Background(), "test")
	if m.run.phase != runIdle || m.busy() {
		t.Fatal("new model is not idle")
	}
	if cmd := m.startRun("question"); cmd == nil || m.run.phase != runThinking || !m.busy() {
		t.Fatal("starting a run did not enter the thinking phase")
	}
	t.Cleanup(m.run.cancel)

	for _, step := range []struct {
		name  string
		event agent.Event
		phase runPhase
	}{
		{"tool start", agent.Event{Kind: agent.EventCall, Call: agent.Call{Part: openai.CallPart{Name: "read"}, Started: true}}, runTool},
		{"tool end", agent.Event{Kind: agent.EventCall}, runThinking},
		{"next tool", agent.Event{Kind: agent.EventCall, Call: agent.Call{Part: openai.CallPart{Name: "bash"}, Started: true}}, runTool},
		{"text", agent.Event{Kind: agent.EventText, Text: "answer"}, runStreaming},
	} {
		t.Run(step.name, func(t *testing.T) {
			m.Update(eventMsg{event: step.event})
			if m.run.phase != step.phase || !m.busy() {
				t.Fatalf("phase = %v, busy = %v, want phase %v and busy", m.run.phase, m.busy(), step.phase)
			}
			m.composer.reset()
			m.Update(tea.PasteMsg{Content: "draft"})
			if m.composer.input.Value() != "draft" {
				t.Fatal("active phase did not allow prompt editing")
			}
			if _, cmd := m.Update(spinnerTickMsg{}); cmd == nil {
				t.Fatal("active phase did not rearm the spinner")
			}
		})
	}

	m.Update(eventMsg{event: agent.Event{Kind: agent.EventDone}})
	if m.run.phase != runIdle || m.busy() || m.run.cancel != nil {
		t.Fatal("completion did not return to idle and release cancellation")
	}
	if _, cmd := m.Update(spinnerTickMsg{}); cmd != nil {
		t.Fatal("idle phase rearmed the spinner")
	}
	m.composer.reset()
	m.Update(tea.PasteMsg{Content: "next question"})
	if m.composer.input.Value() != "next question" {
		t.Fatal("idle phase did not allow prompt editing")
	}
}

func TestInterruptKeepsRunPhaseUntilCompletion(t *testing.T) {
	for _, phase := range []runPhase{runThinking, runStreaming, runTool} {
		m := newModel(context.Background(), "test")
		ctx, cancel := context.WithCancel(context.Background())
		m.run.phase = phase
		m.run.cancel = cancel
		t.Cleanup(cancel)

		m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
		if ctx.Err() != context.Canceled || m.run.phase != phase || !m.busy() {
			t.Fatalf("interrupt: canceled=%v phase=%v busy=%v", ctx.Err(), m.run.phase, m.busy())
		}
		m.Update(eventMsg{event: agent.Event{Kind: agent.EventDone, Err: context.Canceled}})
		if m.run.phase != runIdle || m.busy() || m.run.cancel != nil {
			t.Fatal("canceled run did not finish idle")
		}
	}
}

func TestIndicatorNamesPhase(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.transcript.add(block{kind: blockToolCall, name: "read", text: "file.go"})

	for _, tc := range []struct {
		phase runPhase
		want  string
	}{
		{runThinking, "Thinking"},
		{runStreaming, "Working"},
		{runTool, "Working · read"},
	} {
		m.run.phase = tc.phase
		got := ansi.Strip(m.indicatorLine())
		if !strings.Contains(got, tc.want) {
			t.Errorf("phase %v indicator = %q, want %q", tc.phase, got, tc.want)
		}
	}
}

func TestCancelFileListPhases(t *testing.T) {
	for _, phase := range []filePhase{filesUnloaded, filesLoading, filesLoaded} {
		ctx, cancel := context.WithCancel(context.Background())
		m := model{composer: composer{filesPhase: phase, filesRequest: 10, filesCancel: cancel}}
		m.composer.cancelFiles()
		wantPhase, wantRequest := phase, uint64(10)
		if phase == filesLoading {
			wantPhase, wantRequest = filesUnloaded, 11
		}
		if ctx.Err() != context.Canceled || m.composer.filesCancel != nil || m.composer.filesPhase != wantPhase || m.composer.filesRequest != wantRequest {
			t.Fatalf("cancel phase %v: phase=%v request=%d canceled=%v", phase, m.composer.filesPhase, m.composer.filesRequest, ctx.Err())
		}
		m.composer.cancelFiles()
		if m.composer.filesPhase != wantPhase || m.composer.filesRequest != wantRequest {
			t.Fatal("repeated cancellation changed phase or request identity")
		}
	}
}

func TestEmptyFileListIsLoaded(t *testing.T) {
	m := newModel(context.Background(), "test")
	if m.composer.filesPhase != filesUnloaded {
		t.Fatal("new model has a file snapshot")
	}
	m.composer.input.SetValue("@a")
	if cmd := m.refreshFileList("", false); cmd == nil || m.composer.filesPhase != filesLoading {
		t.Fatal("mention did not start discovery")
	}
	t.Cleanup(m.composer.filesCancel)
	request := m.composer.filesRequest
	m.Update(filesListedMsg{request: request})
	if m.composer.filesPhase != filesLoaded || m.composer.filesCancel != nil || m.composer.filesLoading() {
		t.Fatal("empty result did not finish discovery")
	}
	m.composer.input.InsertString("b")
	if cmd := m.refreshFileList("@a", true); cmd != nil || m.composer.filesRequest != request || m.composer.filesPhase != filesLoaded {
		t.Fatal("query edit discarded an empty loaded snapshot")
	}
	m.Update(filesListedMsg{request: request, files: []string{"duplicate.go"}})
	if len(m.composer.files) != 0 {
		t.Fatal("loaded phase accepted a duplicate result")
	}
}
