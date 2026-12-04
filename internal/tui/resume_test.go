package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

// resumeModel is a test model with two earlier sessions to resume, and the
// path of the one Resume was last asked for.
func resumeModel(t *testing.T) (*model, *string) {
	t.Helper()
	m := testModel(t)
	now := time.Now()
	m.opts.Sessions = func() ([]agent.SessionInfo, error) {
		return []agent.SessionInfo{
			{Path: "/s/b.jsonl", Modified: now.Add(-2 * time.Hour), First: "fix the parser", Questions: 3},
			{Path: "/s/a.jsonl", Modified: now.Add(-50 * time.Hour), First: "rename getUser", Questions: 1},
		}, nil
	}
	var resumed string
	m.opts.Resume = func(path string) (Resumed, error) {
		resumed = path
		history := []openai.Message{
			{Role: openai.RoleUser, Text: "rename getUser"},
			{Role: openai.RoleAssistant, Text: "renamed it"},
		}
		return Resumed{
			NewAgent: func(agent.Events, tool.Asker) *agent.Agent { return agent.New(agent.Config{Model: "test"}) },
			History:  history,
		}, nil
	}

	return m, &resumed
}

func TestResumeFiltersAndSwitchesSessions(t *testing.T) {
	m, resumed := resumeModel(t)
	before := m.agent
	m.submit("/resume")
	if !m.picker.open {
		t.Fatal("/resume opened no picker")
	}
	view := viewText(m)
	for _, want := range []string{"resume a session", "2h ago", "3 questions", "fix the parser", "rename getUser"} {
		if !strings.Contains(view, want) {
			t.Fatalf("view missing %q:\n%s", want, view)
		}
	}

	for _, r := range "getuser" {
		m.handleKey(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if view := viewText(m); strings.Contains(view, "fix the parser") || !strings.Contains(view, "rename getUser") {
		t.Fatalf("view = %q, want the filter to keep only the match", view)
	}
	m.handleKey(typeKey("enter"))

	if *resumed != "/s/a.jsonl" || m.picker.open || m.agent == before {
		t.Fatalf("resumed = %q, open = %v, want the filtered session and a new agent", *resumed, m.picker.open)
	}
	lines := printed(m)
	if !slices.Contains(lines, ":: resumed session a") || !slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, "renamed it") }) {
		t.Fatalf("transcript = %q, want the notice and the conversation", lines)
	}
}

func TestResumeArgumentFiltersAndEscCloses(t *testing.T) {
	m, resumed := resumeModel(t)
	m.submit("/resume parser")
	if got := m.pickerItems(); len(got) != 1 || got[0].First != "fix the parser" {
		t.Fatalf("items = %v, want the argument as the filter", got)
	}
	m.handleKey(typeKey("esc"))
	if m.picker.open || *resumed != "" || !m.input.Focused() {
		t.Fatalf("open = %v, resumed = %q; want the picker closed and nothing resumed", m.picker.open, *resumed)
	}
}

func TestResumeWithNothingToPick(t *testing.T) {
	m, _ := resumeModel(t)
	m.opts.Sessions = func() ([]agent.SessionInfo, error) { return nil, nil }
	m.submit("/resume")
	if m.picker.open || !slices.Contains(printed(m), ":: no other session to resume in this directory") {
		t.Fatalf("open = %v, transcript = %q", m.picker.open, printed(m))
	}
}

func TestAge(t *testing.T) {
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		ago  time.Duration
		want string
	}{
		{10 * time.Second, "just now"},
		{5 * time.Minute, "5m ago"},
		{3 * time.Hour, "3h ago"},
		{30 * time.Hour, "yesterday"},
		{4 * 24 * time.Hour, "4 days ago"},
		{30 * 24 * time.Hour, "Oct 18"},
	} {
		if got := age(now, now.Add(-tc.ago)); got != tc.want {
			t.Errorf("age(%v) = %q, want %q", tc.ago, got, tc.want)
		}
	}
}

// A session with changes still to review keeps them: /resume would drop the
// snapshots they revert to.
func TestResumeWaitsForPendingChanges(t *testing.T) {
	m, _ := editModel(t)
	m.submit("/resume")
	if m.picker.open || m.input.Value() != "/resume" {
		t.Fatalf("open = %v, prompt = %q; want /resume refused and kept", m.picker.open, m.input.Value())
	}
}

// --resume opens the picker as the prompt comes up and keeps the question it
// was given in the prompt, for the session chosen.
func TestPickOpensThePickerFirst(t *testing.T) {
	m, _ := resumeModel(t)
	m.opts.Pick, m.opts.First = true, "and the tests?"
	if cmd := m.start(); cmd != nil {
		t.Fatalf("start returned %T, want no question sent", cmd())
	}
	if !m.picker.open || m.input.Value() != "and the tests?" {
		t.Fatalf("open = %v, prompt = %q", m.picker.open, m.input.Value())
	}
}

// --draft leaves its text in the prompt, unsent.
func TestDraftFillsThePromptUnsent(t *testing.T) {
	m := testModel(t)
	m.opts.Draft = "From a.go line 3:\n\nfoo()\n"
	if cmd := m.start(); cmd != nil {
		t.Fatalf("start returned %T, want nothing sent", cmd())
	}
	if m.input.Value() != m.opts.Draft {
		t.Fatalf("prompt = %q, want the draft", m.input.Value())
	}
}

func TestResumePrintsWholeConversationWithoutReview(t *testing.T) {
	m := testModel(t)
	m.opts.History = []openai.Message{
		{Role: openai.RoleUser, Text: "first question"},
		{Role: openai.RoleAssistant, Text: "looking", Calls: []openai.CallPart{{ID: "1", Name: "echo", Args: []byte(`{"x":1}`)}}},
		{Role: openai.RoleTool, Results: []openai.ResultPart{{CallID: "1", Content: "tool output"}}},
		{Role: openai.RoleAssistant, Text: "first answer"},
		{Role: openai.RoleUser, Text: "[review]\n- a.go: reverted\n[/review]\n\nsecond question"},
		{Role: openai.RoleAssistant, Text: "second answer"},
		{Role: openai.RoleUser, Text: "[review]\n- b.go: sent back\n[/review]\n" + reviseAsk},
		{Role: openai.RoleAssistant, Text: "revised"},
	}
	m.start()

	text := strings.Join(printed(m), "\n")
	for _, want := range []string{"> first question", "looking", "[#] echo", "first answer", "> second question", "second answer", "revised"} {
		if !strings.Contains(text, want) {
			t.Fatalf("transcript missing %q:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{"[review]", "reverted", "sent back", reviseAsk, "tool output"} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("transcript shows %q:\n%s", unwanted, text)
		}
	}
	if strings.Index(text, "first answer") > strings.Index(text, "second question") {
		t.Fatalf("transcript out of order:\n%s", text)
	}
}

func TestStripReviewKeepsPlainQuestions(t *testing.T) {
	for in, want := range map[string]string{
		"plain":                               "plain",
		"[review] is a tag":                   "[review] is a tag",
		"[review]\nunclosed":                  "[review]\nunclosed",
		"[review]\n- x: kept\n[/review]\n\nq": "q",
	} {
		if got := stripReview(in); got != want {
			t.Errorf("stripReview(%q) = %q, want %q", in, got, want)
		}
	}
}

// /new closes the session for another one: the changes waiting for review
// stand in its way, as they do for /resume, since the snapshots behind them
// go with the session.
func TestNewWaitsForPendingChanges(t *testing.T) {
	m, _ := editModel(t)
	m.submit("/new")
	text := strings.Join(printed(m), " ")
	if m.input.Value() != "/new" || !strings.Contains(text, "!! keep or revert the changed files with /changes before starting a new session") {
		t.Fatalf("prompt = %q, transcript = %q; want /new refused and kept", m.input.Value(), text)
	}
}

// A front end without sessions to start keeps the one it has.
func TestNewWithoutSessionsIsRefused(t *testing.T) {
	m := testModel(t)
	before := m.agent
	m.opts.New = nil
	m.submit("/new")
	if m.agent != before || !slices.Contains(printed(m), "!! this tau cannot start a new session") {
		t.Fatalf("transcript = %q, want /new refused", printed(m))
	}
}

// A session that cannot be started leaves the current one as it was.
func TestNewFailureKeepsTheSession(t *testing.T) {
	m := testModel(t)
	before := m.agent
	m.opts.New = func() (Resumed, error) { return Resumed{}, errors.New("session x is open in another tau") }
	m.submit("/new")
	if m.agent != before || !slices.Contains(printed(m), "!! no new session: session x is open in another tau") {
		t.Fatalf("transcript = %q, want the failure reported", printed(m))
	}
}
