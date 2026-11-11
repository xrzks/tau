package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

// resumeModel returns a model whose /resume sees the given sessions and
// records the ids it resumes.
func resumeModel(sessions []agent.SessionSummary) (*model, *[]string) {
	m := newModel(context.Background(), "test")
	m.agent = agent.New(agent.Config{})
	m.spawn = func(agent.Events, tool.Asker) *agent.Agent { return agent.New(agent.Config{}) }
	m.sessions = func() ([]agent.SessionSummary, error) { return sessions, nil }
	var resumed []string
	m.resume = func(id string) (*agent.Replay, []string, error) {
		resumed = append(resumed, id)

		return &agent.Replay{
			Sid:    id,
			Effort: "max",
			History: []openai.Message{
				{Role: openai.RoleUser, Text: "earlier question"},
				{Role: openai.RoleAssistant, Text: "earlier answer"},
			},
		}, []string{"resumed session " + id}, nil
	}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})

	return m, &resumed
}

func twoSessions() []agent.SessionSummary {
	return []agent.SessionSummary{
		{Sid: "20261029T120000.000-2", First: "newer question", Prompts: 3, Resumable: true},
		{Sid: "20261028T120000.000-1", First: "older question", Prompts: 1, Resumable: true},
	}
}

// submit types a line into the prompt and presses enter.
func submit(m *model, line string) {
	m.composer.input.SetValue(line)
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
}

// typeText sends text one key at a time, as a user typing it would.
func typeText(m *model, text string) {
	for _, r := range text {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

// screen is the plain text of the frame the model would draw.
func screen(m *model) string {
	return ansi.Strip(m.View().Content)
}

// A bare /resume opens the picker over the whole screen instead of writing
// anything into the transcript.
func TestResumeOpensThePicker(t *testing.T) {
	m, resumed := resumeModel(twoSessions())

	submit(m, "/resume")

	if !m.picker.open {
		t.Fatal("picker closed, want it open")
	}
	if len(m.transcript.blocks) != 0 || len(*resumed) != 0 {
		t.Fatalf("blocks = %+v, resumed = %v; want nothing written or resumed", m.transcript.blocks, *resumed)
	}
	if got := m.composer.value(); got != "" {
		t.Fatalf("input = %q, want the command consumed", got)
	}
	view := screen(m)
	if rows := strings.Split(view, "\n"); len(rows) != 24 {
		t.Fatalf("picker drew %d rows, want the full height of 24", len(rows))
	}
	for _, want := range []string{"resume a session · 2 sessions", "/ to search", "newer question", "3 prompts · 20261029T120000.000-2", "older question", "1 prompt · 20261028T120000.000-1"} {
		if !strings.Contains(view, want) {
			t.Fatalf("picker is missing %q:\n%s", want, view)
		}
	}
	if strings.Index(view, "newer question") > strings.Index(view, "older question") {
		t.Fatalf("picker reordered the sessions:\n%s", view)
	}
	if strings.Contains(view, "enter") {
		t.Fatalf("picker draws a key help footer:\n%s", view)
	}
	if m.View().Cursor != nil {
		t.Fatal("cursor shown, want it only while searching")
	}
}

// Outside a search the letters navigate: j and k move, G and g jump to the
// ends, and none of them filter.
func TestResumePickerNavigatesWithJK(t *testing.T) {
	m, resumed := resumeModel(twoSessions())
	submit(m, "/resume")

	typeText(m, "jjk")
	if m.picker.sel != 0 || m.picker.filter != "" {
		t.Fatalf("sel = %d, filter = %q; want j/k to move and not search", m.picker.sel, m.picker.filter)
	}
	typeText(m, "G")
	if m.picker.sel != 1 {
		t.Fatalf("sel = %d, want G at the last session", m.picker.sel)
	}
	typeText(m, "g")
	typeText(m, "j")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if len(*resumed) != 1 || (*resumed)[0] != "20261028T120000.000-1" {
		t.Fatalf("resumed = %v, want the second session", *resumed)
	}
}

// Enter resumes the highlighted session and closes the picker.
func TestResumePickerEnterResumesTheHighlightedSession(t *testing.T) {
	m, resumed := resumeModel(twoSessions())
	submit(m, "/resume")

	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if m.picker.open {
		t.Fatal("picker still open after enter")
	}
	if len(*resumed) != 1 || (*resumed)[0] != "20261028T120000.000-1" {
		t.Fatalf("resumed = %v, want the second session", *resumed)
	}
	if blocks := m.transcript.blocks; len(blocks) != 3 || blocks[0].text != "earlier question" {
		t.Fatalf("blocks = %+v, want the resumed conversation", blocks)
	}
}

// / starts a search that narrows the list by prompt or id, every word must
// match, and editing the filter starts the highlight from the top again.
func TestResumePickerFilters(t *testing.T) {
	m, resumed := resumeModel(twoSessions())
	submit(m, "/resume")

	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	typeText(m, "/QUESTION old")
	if m.View().Cursor == nil {
		t.Fatal("cursor hidden, want it in the search")
	}
	if got := m.picker.matches(); len(got) != 1 || got[0].Sid != "20261028T120000.000-1" {
		t.Fatalf("matches = %+v, want only the older session", got)
	}
	if view := screen(m); strings.Contains(view, "newer question") || !strings.Contains(view, "· 1 of 2") {
		t.Fatalf("filtered picker:\n%s", view)
	}

	typeText(m, "zzz")
	if view := screen(m); !strings.Contains(view, "no session matches") {
		t.Fatalf("picker with no matches:\n%s", view)
	}
	for range 3 {
		m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	}

	// Enter ends the search and keeps the filter, so j and k move again
	// within what it matched, and a second enter resumes.
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.picker.searching || m.picker.filter != "QUESTION old" || len(*resumed) != 0 {
		t.Fatalf("searching = %v, filter = %q, resumed = %v; want the search done and the filter kept", m.picker.searching, m.picker.filter, *resumed)
	}
	typeText(m, "jk")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if len(*resumed) != 1 || (*resumed)[0] != "20261028T120000.000-1" {
		t.Fatalf("resumed = %v, want the session the filter left", *resumed)
	}
}

// Esc steps back one level: out of the search, then off the filter, then out
// of the picker.
func TestResumePickerEscapeStepsBack(t *testing.T) {
	m, _ := resumeModel(twoSessions())
	submit(m, "/resume")

	typeText(m, "/older")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.picker.searching || m.picker.filter != "" || !m.picker.open {
		t.Fatalf("picker = %+v, want esc in a search to drop it", m.picker)
	}

	typeText(m, "/older")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.picker.filter != "" || !m.picker.open {
		t.Fatalf("picker = %+v, want esc to clear a kept filter first", m.picker)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.picker.open {
		t.Fatal("picker still open after esc on an unfiltered list")
	}
}

// Esc leaves the picker without touching the conversation.
func TestResumePickerEscapeCloses(t *testing.T) {
	m, resumed := resumeModel(twoSessions())
	m.transcript.add(block{kind: blockUserText, text: "current work"})
	submit(m, "/resume")

	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

	if m.picker.open || len(*resumed) != 0 {
		t.Fatalf("open = %v, resumed = %v; want the picker closed and nothing resumed", m.picker.open, *resumed)
	}
	if len(m.transcript.blocks) != 1 || !strings.Contains(screen(m), "current work") {
		t.Fatalf("blocks = %+v, want the conversation untouched", m.transcript.blocks)
	}
}

// ctrl+c keeps quitting from inside the picker.
func TestResumePickerLetsCtrlCQuit(t *testing.T) {
	m, _ := resumeModel(twoSessions())
	submit(m, "/resume")

	m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	_, quit := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})

	if quit == nil || !m.quitting {
		t.Fatal("two ctrl+c in the picker did not quit")
	}
}

// The highlight stays on screen when it moves past the rows that fit.
func TestResumePickerScrolls(t *testing.T) {
	var many []agent.SessionSummary
	for i := range 20 {
		many = append(many, agent.SessionSummary{Sid: fmt.Sprintf("2026102%dT120000.000-%d", i%10, i), First: fmt.Sprintf("task %02d", i)})
	}
	m, resumed := resumeModel(many)
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 14})
	submit(m, "/resume")

	for range 7 {
		m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	view := screen(m)
	if !strings.Contains(view, "task 07") || strings.Contains(view, "task 00") {
		t.Fatalf("picker did not follow the highlight:\n%s", view)
	}
	if rows := strings.Split(view, "\n"); len(rows) != 14 {
		t.Fatalf("picker drew %d rows, want 14", len(rows))
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyEnd})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if len(*resumed) != 1 || (*resumed)[0] != many[19].Sid {
		t.Fatalf("resumed = %v, want the last session", *resumed)
	}
}

// Each opening reads the list again, so sessions written since show up, and
// filtering within one opening never rescans.
func TestResumeReadsTheListOncePerOpening(t *testing.T) {
	m, _ := resumeModel(nil)
	calls := 0
	m.sessions = func() ([]agent.SessionSummary, error) {
		calls++

		return twoSessions(), nil
	}

	submit(m, "/resume")
	typeText(m, "/newer")
	screen(m)
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	typeText(m, "G")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	submit(m, "/resume")

	if calls != 2 {
		t.Fatalf("session list read %d times, want once per opening", calls)
	}
	if m.picker.filter != "" {
		t.Fatalf("filter = %q, want a fresh picker", m.picker.filter)
	}
}

// With nothing to offer, or no way to list, /resume says so instead of opening
// an empty screen.
func TestResumeWithoutSessions(t *testing.T) {
	empty, _ := resumeModel(nil)
	submit(empty, "/resume")
	if empty.picker.open || len(empty.transcript.blocks) != 1 || empty.transcript.blocks[0].text != "no other sessions in this directory" {
		t.Fatalf("open = %v, blocks = %+v; want an empty-list note", empty.picker.open, empty.transcript.blocks)
	}

	broken, _ := resumeModel(nil)
	broken.sessions = func() ([]agent.SessionSummary, error) { return nil, errors.New("disk on fire") }
	submit(broken, "/resume")
	if broken.picker.open || len(broken.transcript.blocks) != 1 || broken.transcript.blocks[0].text != "sessions: disk on fire" {
		t.Fatalf("open = %v, blocks = %+v; want the error", broken.picker.open, broken.transcript.blocks)
	}
}

// A session id resumes it in place: the transcript on screen becomes the one
// that was loaded, drawn as it was recorded.
func TestResumeSwitchesToTheNamedSession(t *testing.T) {
	m, _ := resumeModel(twoSessions())

	submit(m, "/resume 20261028T120000.000-1")

	if m.picker.open {
		t.Fatal("picker opened for a named session")
	}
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
	if b := blocks[2]; b.kind != blockNote || b.text != "resumed session 20261028T120000.000-1" {
		t.Fatalf("last block = %+v, want the resume notice", b)
	}
	if m.thinking != "max" {
		t.Fatalf("thinking = %q, want the resumed effort", m.thinking)
	}
	if got := m.composer.input.Value(); got != "" {
		t.Fatalf("input = %q, want the command consumed", got)
	}
}

func TestResumeRejectsArgumentsBeforeTheColon(t *testing.T) {
	m, _ := resumeModel(twoSessions())
	submit(m, "/resume:20261028 ignore this")

	if m.picker.open || len(m.transcript.blocks) != 1 || m.transcript.blocks[0].text != "usage: /resume [id]" {
		t.Fatalf("blocks = %+v, want a usage notice", m.transcript.blocks)
	}
}

// A failed switch leaves the current conversation alone and says why.
func TestResumeFailureKeepsTheTranscript(t *testing.T) {
	m, _ := resumeModel(twoSessions())
	m.resume = func(string) (*agent.Replay, []string, error) {
		return nil, nil, errors.New("no session matches \"nope\"")
	}

	submit(m, "/resume nope")

	if len(m.transcript.blocks) != 1 || m.transcript.blocks[0].text != "resume: no session matches \"nope\"" {
		t.Fatalf("blocks = %+v, want an error notice", m.transcript.blocks)
	}
}

func TestRelativeTime(t *testing.T) {
	now := time.Date(2026, 11, 11, 15, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		ago  time.Duration
		at   time.Time
		want string
	}{
		{ago: 20 * time.Second, want: "just now"},
		{ago: 5 * time.Minute, want: "5m ago"},
		{ago: 3 * time.Hour, want: "3h ago"},
		{ago: 30 * time.Hour, want: "yesterday"},
		{ago: 4 * 24 * time.Hour, want: "4d ago"},
		{at: time.Date(2026, 9, 3, 8, 0, 0, 0, time.UTC), want: "Sep 3"},
		{at: time.Date(2025, 12, 24, 8, 0, 0, 0, time.UTC), want: "Dec 24 2025"},
		{at: time.Time{}, want: ""},
	} {
		at := tc.at
		if tc.ago != 0 {
			at = now.Add(-tc.ago)
		}
		if got := relativeTime(at, now); got != tc.want {
			t.Errorf("relativeTime(%v) = %q, want %q", at, got, tc.want)
		}
	}
}
