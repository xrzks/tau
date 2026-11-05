package tui

import (
	"context"
	"errors"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

// resumeModel returns a model whose /resume sees the given sessions.
func resumeModel(sessions []agent.SessionSummary) *model {
	m := newModel(context.Background(), "test")
	m.agent = agent.New(agent.Config{})
	m.spawn = func(agent.Events, tool.Asker) *agent.Agent { return agent.New(agent.Config{}) }
	m.sessions = func() ([]agent.SessionSummary, error) { return sessions, nil }
	m.resume = func(id string) (*agent.Replay, []string, error) {
		return &agent.Replay{
			Sid:    id,
			Effort: "max",
			History: []openai.Message{
				{Role: openai.RoleUser, Text: "earlier question"},
				{Role: openai.RoleAssistant, Text: "earlier answer"},
			},
		}, []string{"resumed session " + id}, nil
	}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})

	return m
}

func twoSessions() []agent.SessionSummary {
	return []agent.SessionSummary{
		{Sid: "20261029T120000.000-2", First: "newer question", Resumable: true},
		{Sid: "20261028T120000.000-1", First: "older question", Resumable: true},
	}
}

// Typing /resume offers the sessions of this directory instead of dumping them
// into the transcript as notices.
func TestResumeMenuListsSessions(t *testing.T) {
	m := resumeModel(twoSessions())

	m.composer.input.SetValue("/resume")
	got := m.completions()

	if len(m.transcript.blocks) != 0 {
		t.Fatalf("blocks = %+v, want nothing written to the transcript", m.transcript.blocks)
	}
	if len(got) != 2 {
		t.Fatalf("completions = %+v, want one row per session", got)
	}
	if got[0].kind != completionSession || got[0].name != "20261029T120000.000-2" || got[0].desc != "newer question" {
		t.Fatalf("first row = %+v, want the newest session", got[0])
	}
	if got[1].name != "20261028T120000.000-1" {
		t.Fatalf("second row = %+v, want the older session", got[1])
	}
}

// Enter on a highlighted row writes the id into the prompt, so choosing is an
// explicit act and never a session picked for the user.
func TestResumeMenuEnterFillsThePrompt(t *testing.T) {
	m := resumeModel(twoSessions())

	m.composer.input.SetValue("/resume")
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if got, want := m.composer.input.Value(), "/resume 20261028T120000.000-1"; got != want {
		t.Fatalf("input = %q, want %q", got, want)
	}
	if len(m.transcript.blocks) != 0 || m.busy() {
		t.Fatalf("blocks = %+v, busy = %v; want nothing resumed yet", m.transcript.blocks, m.busy())
	}
}

// A session id resumes it in place: the transcript on screen becomes the one
// that was loaded, drawn as it was recorded.
func TestResumeSwitchesToTheNamedSession(t *testing.T) {
	m := resumeModel(twoSessions())
	m.composer.input.SetValue("/resume 20261028T120000.000-1")

	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	blocks := m.transcript.blocks
	if len(blocks) != 3 {
		t.Fatalf("blocks = %+v, want the question, the answer and one notice", blocks)
	}
	if b := blocks[0]; b.kind != blockUserText || b.text != "earlier question" {
		t.Fatalf("first block = %+v", b)
	}
	if b := blocks[1]; b.kind != blockAssistantText || b.text != "earlier answer" {
		t.Fatalf("second block = %+v", b)
	}
	if b := blocks[2]; b.kind != blockNotice || b.text != "resumed session 20261028T120000.000-1" {
		t.Fatalf("last block = %+v, want the resume notice", b)
	}
	if m.thinking != "max" {
		t.Fatalf("thinking = %q, want the resumed effort", m.thinking)
	}
	if got := m.composer.input.Value(); got != "" {
		t.Fatalf("input = %q, want the command consumed", got)
	}
}

// A /resume that names no session explains how to name one, and an empty
// directory says so.
func TestResumeWithoutASession(t *testing.T) {
	m := resumeModel(twoSessions())
	m.composer.input.SetValue("/resume")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	// The menu row is accepted, so choosing stays a step of its own.
	if got, want := m.composer.input.Value(), "/resume 20261029T120000.000-2"; got != want {
		t.Fatalf("input = %q, want the highlighted id in the prompt", got)
	}

	empty := resumeModel(nil)
	empty.composer.input.SetValue("/resume")
	empty.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if len(empty.transcript.blocks) != 1 || empty.transcript.blocks[0].text != "no sessions in this directory" {
		t.Fatalf("blocks = %+v, want an empty-list notice", empty.transcript.blocks)
	}
}

func TestResumeRejectsArgumentsBeforeTheColon(t *testing.T) {
	m := resumeModel(twoSessions())
	m.composer.input.SetValue("/resume:20261028 ignore this")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if len(m.transcript.blocks) != 1 || m.transcript.blocks[0].text != "usage: /resume <id>" {
		t.Fatalf("blocks = %+v, want a usage notice", m.transcript.blocks)
	}
}

// A failed switch leaves the current conversation alone and says why.
func TestResumeFailureKeepsTheTranscript(t *testing.T) {
	m := resumeModel(twoSessions())
	m.resume = func(string) (*agent.Replay, []string, error) {
		return nil, nil, errors.New("no session matches \"nope\"")
	}
	m.composer.input.SetValue("/resume nope")

	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if len(m.transcript.blocks) != 1 || m.transcript.blocks[0].text != "resume: no session matches \"nope\"" {
		t.Fatalf("blocks = %+v, want an error notice", m.transcript.blocks)
	}
}

// Typing and rendering within one opening must not rescan the transcripts.
func TestResumeReadsTheListOncePerOpening(t *testing.T) {
	m := resumeModel(twoSessions())
	calls := 0
	m.sessions = func() ([]agent.SessionSummary, error) {
		calls++

		return twoSessions(), nil
	}

	for _, input := range []string{"/resume", "/resume 2", "/resume 2026", "/resume"} {
		m.composer.input.SetValue(input)
		m.completions()
		m.completions()
	}

	if calls != 1 {
		t.Fatalf("session list read %d times, want 1", calls)
	}
}

func TestResumeRefreshesWhenPickerReopens(t *testing.T) {
	for _, leave := range []string{"escape", "edit prefix", "submit"} {
		t.Run(leave, func(t *testing.T) {
			m := resumeModel(nil)
			var available []agent.SessionSummary
			calls := 0
			m.sessions = func() ([]agent.SessionSummary, error) {
				calls++
				return available, nil
			}
			m.composer.input.SetValue("/resume")
			if got := m.completions(); len(got) != 0 {
				t.Fatalf("initial rows = %+v, want none", got)
			}

			switch leave {
			case "escape":
				m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
			case "edit prefix":
				m.composer.input.SetValue("/resum")
				m.completions()
			case "submit":
				m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			}
			// A first message or another process can create sessions while the
			// picker is closed. Reopening must discover them without a restart.
			available = twoSessions()
			m.composer.input.SetValue("/resume")
			if got := m.completions(); len(got) != len(available) {
				t.Fatalf("reopened rows = %+v, want %d sessions", got, len(available))
			}
			if calls != 2 {
				t.Fatalf("session list read %d times, want 2", calls)
			}

			// Refresh replaces the cache rather than appending to it, and also
			// updates the prompt shown for an existing session after /new.
			m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
			available = []agent.SessionSummary{{Sid: available[0].Sid, First: "new context"}}
			m.composer.input.SetValue("/resume")
			if got := m.completions(); len(got) != 1 || got[0].desc != "new context" {
				t.Fatalf("refreshed rows = %+v, want only the updated session", got)
			}
		})
	}
}

func TestResumeReopeningClearsDiscoveryError(t *testing.T) {
	m := resumeModel(nil)
	calls := 0
	m.sessions = func() ([]agent.SessionSummary, error) {
		calls++
		if calls == 1 {
			return nil, errors.New("temporary failure")
		}
		return twoSessions(), nil
	}
	m.composer.input.SetValue("/resume")
	m.completions()
	if _, err := m.sessionRows(); err == nil {
		t.Fatal("missing discovery error")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m.composer.input.SetValue("/resume")
	m.completions()
	rows, err := m.sessionRows()
	if err != nil || len(rows) != 2 || calls != 2 {
		t.Fatalf("reopened rows=%+v, err=%v, reads=%d; want success on second read", rows, err, calls)
	}
}
