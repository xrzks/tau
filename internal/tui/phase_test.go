package tui

import (
	"context"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/core"
)

func TestRunPhaseLifecycle(t *testing.T) {
	m := newModel(context.Background(), "test")
	if m.runPhase != runIdle || m.busy() {
		t.Fatal("new model is not idle")
	}
	if cmd := m.startRun("question"); cmd == nil || m.runPhase != runStreaming || !m.busy() {
		t.Fatal("starting a run did not enter the streaming phase")
	}
	t.Cleanup(m.cancelRun)

	for _, step := range []struct {
		name  string
		event agent.Event
		phase runPhase
	}{
		{"tool start", agent.Event{Kind: agent.EventCallStart, Call: &core.CallPart{Name: "read"}}, runTool},
		{"tool end", agent.Event{Kind: agent.EventCallEnd}, runStreaming},
		{"next tool", agent.Event{Kind: agent.EventCallStart, Call: &core.CallPart{Name: "bash"}}, runTool},
		{"text", agent.Event{Kind: agent.EventTextDelta, Text: "answer"}, runStreaming},
	} {
		t.Run(step.name, func(t *testing.T) {
			m.Update(eventMsg{event: step.event})
			if m.runPhase != step.phase || !m.busy() {
				t.Fatalf("phase = %v, busy = %v, want phase %v and busy", m.runPhase, m.busy(), step.phase)
			}
			m.Update(tea.PasteMsg{Content: "ignored"})
			if m.input.Value() != "" {
				t.Fatal("active phase allowed prompt editing")
			}
			if _, cmd := m.Update(spinnerTickMsg{}); cmd == nil {
				t.Fatal("active phase did not rearm the spinner")
			}
		})
	}

	m.Update(runDoneMsg{})
	if m.runPhase != runIdle || m.busy() || m.cancelRun != nil {
		t.Fatal("completion did not return to idle and release cancellation")
	}
	if _, cmd := m.Update(spinnerTickMsg{}); cmd != nil {
		t.Fatal("idle phase rearmed the spinner")
	}
	m.Update(tea.PasteMsg{Content: "next question"})
	if m.input.Value() != "next question" {
		t.Fatal("idle phase did not allow prompt editing")
	}
}

func TestInterruptKeepsRunPhaseUntilCompletion(t *testing.T) {
	for _, phase := range []runPhase{runStreaming, runTool} {
		m := newModel(context.Background(), "test")
		ctx, cancel := context.WithCancel(context.Background())
		m.runPhase = phase
		m.cancelRun = cancel
		t.Cleanup(cancel)

		m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
		if ctx.Err() != context.Canceled || m.runPhase != phase || !m.busy() {
			t.Fatalf("interrupt: canceled=%v phase=%v busy=%v", ctx.Err(), m.runPhase, m.busy())
		}
		m.Update(runDoneMsg{err: context.Canceled})
		if m.runPhase != runIdle || m.busy() || m.cancelRun != nil {
			t.Fatal("canceled run did not finish idle")
		}
	}
}

func TestCancelFileListPhases(t *testing.T) {
	for _, phase := range []filePhase{filesUnloaded, filesLoading, filesLoaded} {
		ctx, cancel := context.WithCancel(context.Background())
		m := model{filesPhase: phase, filesRequest: 10, filesCancel: cancel}
		m.cancelFileList()
		wantPhase, wantRequest := phase, uint64(10)
		if phase == filesLoading {
			wantPhase, wantRequest = filesUnloaded, 11
		}
		if ctx.Err() != context.Canceled || m.filesCancel != nil || m.filesPhase != wantPhase || m.filesRequest != wantRequest {
			t.Fatalf("cancel phase %v: phase=%v request=%d canceled=%v", phase, m.filesPhase, m.filesRequest, ctx.Err())
		}
		m.cancelFileList()
		if m.filesPhase != wantPhase || m.filesRequest != wantRequest {
			t.Fatal("repeated cancellation changed phase or request identity")
		}
	}
}

func TestEmptyFileListIsLoaded(t *testing.T) {
	m := newModel(context.Background(), "test")
	if m.filesPhase != filesUnloaded {
		t.Fatal("new model has a file snapshot")
	}
	m.input.SetValue("@a")
	if cmd := m.refreshFileList("", false); cmd == nil || m.filesPhase != filesLoading {
		t.Fatal("mention did not start discovery")
	}
	t.Cleanup(m.filesCancel)
	request := m.filesRequest
	m.Update(filesListedMsg{request: request})
	if m.filesPhase != filesLoaded || m.filesCancel != nil || m.filePickerLoading() {
		t.Fatal("empty result did not finish discovery")
	}
	m.input.InsertString("b")
	if cmd := m.refreshFileList("@a", true); cmd != nil || m.filesRequest != request || m.filesPhase != filesLoaded {
		t.Fatal("query edit discarded an empty loaded snapshot")
	}
	m.Update(filesListedMsg{request: request, files: []string{"duplicate.go"}})
	if len(m.files) != 0 {
		t.Fatal("loaded phase accepted a duplicate result")
	}
}
