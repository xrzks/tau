package agent

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

// compactedAgent is an agent that ran one question with a tool call, writing
// its transcript to a file, and whose next request is next.
func compactedAgent(t *testing.T, next ...fakeStep) (*Agent, *fakeProvider, *[]Event, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "s.jsonl")
	steps := append([]fakeStep{
		{chunks: []openai.Chunk{{Call: call("c1", "echo", `{"x":"main.go holds the server"}`)}, {Usage: &openai.Usage{In: 900, Out: 40}}}},
		{chunks: []openai.Chunk{{Text: "the server is in main.go"}, {Usage: &openai.Usage{In: 1000, Out: 50}}}},
	}, next...)
	p := &fakeProvider{steps: steps}
	a, events := newTestAgent(t, p, []tool.Tool{echoTool()}, 5)
	a.cfg.Session = NewSession(path, "m", "/work")
	t.Cleanup(func() { _ = a.cfg.Session.Close() })
	if err := a.Run(context.Background(), "where is the server?"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	return a, p, events, path
}

func TestCompactReplacesTheHistoryWithTheSummary(t *testing.T) {
	a, p, events, path := compactedAgent(t,
		fakeStep{chunks: []openai.Chunk{{Text: "  Goal: find the server. It is in main.go.  "}, {Usage: &openai.Usage{In: 1100, Out: 30}}}},
		fakeStep{chunks: []openai.Chunk{{Text: "port 8080"}}},
	)
	*events = nil

	if err := a.Compact(context.Background(), "the server"); err != nil {
		t.Fatalf("Compact: %v", err)
	}

	req := p.reqs[2]
	if len(req.Tools) != 0 {
		t.Fatalf("compaction offered %d tools, want none", len(req.Tools))
	}
	if len(req.Messages) != 5 {
		t.Fatalf("compaction sent %d messages, want the conversation and the request", len(req.Messages))
	}
	ask := req.Messages[len(req.Messages)-1]
	if ask.Role != openai.RoleUser || !strings.HasPrefix(ask.Text, compactPrompt) || !strings.HasSuffix(ask.Text, "focus on: the server") {
		t.Fatalf("request = %q, want the prompt with the focus", ask.Text)
	}
	if strings.Contains(ask.Text, "did not fit") {
		t.Fatalf("request = %q, want no note of a partial conversation", ask.Text)
	}
	want := compactedHistory("Goal: find the server. It is in main.go.")
	if fmt.Sprint(a.messages) != fmt.Sprint(want) {
		t.Fatalf("history = %+v, want %+v", a.messages, want)
	}
	// The summary streams to no one, and the run reports no usage: the
	// context it measured is the one just dropped.
	var kinds []EventKind
	for _, e := range *events {
		kinds = append(kinds, e.Kind)
	}
	if fmt.Sprint(kinds) != fmt.Sprint([]EventKind{EventDone}) {
		t.Fatalf("events = %v, want only Done", kinds)
	}

	// The next question continues from the summary.
	if err := a.Run(context.Background(), "which port?"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	next := p.reqs[3].Messages
	if len(next) != 3 || next[0].Text != CompactNote || next[1].Text != want[1].Text || next[2].Text != "which port?" {
		t.Fatalf("next request = %+v, want the summary and the question", next)
	}

	// The transcript records the boundary, with its cost, and a continued
	// session starts from it.
	_ = a.cfg.Session.Close()
	lines := readLines(t, path)
	boundary := `{"type":"compact","focus":"the server","text":"Goal: find the server. It is in main.go.","usage":{"in":1100,"out":30}}`
	if !strings.Contains(strings.Join(lines, "\n"), boundary) {
		t.Fatalf("transcript =\n%s\nwant the line %s", strings.Join(lines, "\n"), boundary)
	}
	_, history, err := OpenSession(path)
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	checkInvariants(t, history)
	if len(history) != 4 || history[0].Text != CompactNote || history[1].Text != want[1].Text || history[2].Text != "which port?" || history[3].Text != "port 8080" {
		t.Fatalf("continued history = %+v, want the summary and what followed", history)
	}

	// The picker still names the conversation by its first question.
	info, err := ReadSessionInfo(path)
	if err != nil {
		t.Fatalf("ReadSessionInfo: %v", err)
	}
	if info.First != "where is the server?" || info.Questions != 2 {
		t.Fatalf("info = %q, %d questions; want the first question of 2", info.First, info.Questions)
	}
}

func TestCompactWithoutAConversation(t *testing.T) {
	p := &fakeProvider{}
	a, events := newTestAgent(t, p, nil, 5)
	if a.HasConversation() {
		t.Fatal("a new agent has a conversation")
	}

	if err := a.Compact(context.Background(), ""); !errors.Is(err, ErrNothingToCompact) {
		t.Fatalf("Compact = %v, want ErrNothingToCompact", err)
	}
	if len(p.reqs) != 0 {
		t.Fatalf("Compact sent %d requests", len(p.reqs))
	}
	if n := len(*events); n != 1 || (*events)[0].Kind != EventDone {
		t.Fatalf("events = %+v, want one Done", *events)
	}
}

// A compaction that fails leaves the conversation as it was and records
// nothing.
func TestCompactFailureKeepsTheConversation(t *testing.T) {
	for _, tc := range []struct {
		name string
		step fakeStep
		want error
	}{
		{name: "provider error", step: fakeStep{streamErr: errors.New("unreachable")}},
		{name: "empty summary", step: fakeStep{chunks: []openai.Chunk{{Text: "  "}}}, want: errNoSummary},
		{name: "interrupted", step: fakeStep{chunks: []openai.Chunk{{Text: "Goal"}, {Text: "..."}}, failAt: 1, recvErr: context.Canceled}, want: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _, _, path := compactedAgent(t, tc.step)
			before := fmt.Sprint(a.messages)
			lines := len(readLines(t, path))

			err := a.Compact(context.Background(), "")
			if err == nil || tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("Compact = %v, want %v", err, tc.want)
			}
			if fmt.Sprint(a.messages) != before {
				t.Fatalf("history = %+v, want it unchanged", a.messages)
			}
			if n := len(readLines(t, path)); n != lines {
				t.Fatalf("transcript has %d lines, want %d", n, lines)
			}
		})
	}
}

// A conversation too long to summarize is offered again with its tool results
// cut, then from later questions on, and the request says something is left
// out.
func TestCompactShrinksAConversationThatDoesNotFit(t *testing.T) {
	full := fakeStep{streamErr: fmt.Errorf("provider: %w", openai.ErrContext)}
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Text: "one"}}},
		{chunks: []openai.Chunk{{Text: "two"}}},
		{chunks: []openai.Chunk{{Text: "three"}}},
		{chunks: []openai.Chunk{{Text: "four"}}},
		full, full, full,
		{chunks: []openai.Chunk{{Text: "summary"}}},
	}}
	a, _ := newTestAgent(t, p, nil, 5)
	for _, q := range []string{"q1", "q2", "q3", "q4"} {
		if err := a.Run(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}

	if err := a.Compact(context.Background(), ""); err != nil {
		t.Fatalf("Compact: %v", err)
	}

	var firsts []string
	for _, req := range p.reqs[4:] {
		firsts = append(firsts, fmt.Sprintf("%s/%d", req.Messages[0].Text, len(req.Messages)))
	}
	// whole, cut, the last two questions, the last one.
	if want := "q1/9 q1/9 q3/5 q4/3"; strings.Join(firsts, " ") != want {
		t.Fatalf("views = %s, want %s", strings.Join(firsts, " "), want)
	}
	if ask := p.reqs[7].Messages[2].Text; !strings.Contains(ask, "did not fit") {
		t.Fatalf("request = %q, want it to say the conversation is partial", ask)
	}
	if a.messages[1].Text != "summary" {
		t.Fatalf("history = %+v, want the summary", a.messages)
	}
}

func TestCompactViewsCutResultsWithoutTouchingTheHistory(t *testing.T) {
	long := strings.Repeat("x", 4*transcriptBytes)
	messages := []openai.Message{
		{Role: openai.RoleUser, Text: "q"},
		{Role: openai.RoleAssistant, Calls: []openai.CallPart{{ID: "c1", Name: "read"}}},
		{Role: openai.RoleTool, Results: []openai.ResultPart{{CallID: "c1", Content: long, Images: []openai.ImagePart{{MIME: "image/png"}}}}},
	}

	views := compactViews(messages)
	if len(views) != 2 || views[0].partial || !views[1].partial {
		t.Fatalf("views = %+v, want the whole and the cut conversation", views)
	}
	cut := views[1].messages[2].Results[0]
	if len(cut.Content) > 2*transcriptBytes || cut.Images != nil {
		t.Fatalf("cut result = %d bytes, %d images", len(cut.Content), len(cut.Images))
	}
	if messages[2].Results[0].Content != long || len(messages[2].Results[0].Images) != 1 {
		t.Fatal("compactViews changed the history")
	}
}

func TestRunReportsEachStepsUsage(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Call: call("c1", "echo", `{"x":"hi"}`)}, {Usage: &openai.Usage{In: 10, Out: 2}}}},
		{chunks: []openai.Chunk{{Text: "done"}}},
		{chunks: []openai.Chunk{{Text: "again"}, {Usage: &openai.Usage{In: 30, Out: 4, CacheRead: 20}}}},
	}}
	a, events := newTestAgent(t, p, []tool.Tool{echoTool()}, 5)
	for _, q := range []string{"one", "two"} {
		if err := a.Run(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}

	var usages []openai.Usage
	for _, e := range *events {
		if e.Kind == EventUsage {
			usages = append(usages, e.Usage)
		}
	}
	want := []openai.Usage{{In: 10, Out: 2}, {In: 30, Out: 4, CacheRead: 20}}
	if fmt.Sprint(usages) != fmt.Sprint(want) {
		t.Fatalf("usage events = %+v, want %+v", usages, want)
	}
}

// A conversation continued with results its transcript cut tells the model so
// in the system prompt, until a compaction drops them.
func TestClippedHistoryIsNamedInTheSystemPrompt(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Text: "ok"}}},
		{chunks: []openai.Chunk{{Text: "summary"}}},
		{chunks: []openai.Chunk{{Text: "ok"}}},
	}}
	a, _ := newTestAgent(t, p, nil, 5)
	a.Restore([]openai.Message{
		{Role: openai.RoleUser, Text: "q"},
		{Role: openai.RoleAssistant, Calls: []openai.CallPart{{ID: "c1", Name: "read"}}},
		{Role: openai.RoleTool, Results: []openai.ResultPart{{CallID: "c1", Content: "head [tau: transcript keeps 1024 of 9000 bytes] tail", Clipped: true}}},
		{Role: openai.RoleAssistant, Text: "a"},
	})

	if err := a.Run(context.Background(), "again"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(p.reqs[0].System, clippedNote) {
		t.Fatalf("system = %q, want the clipped note at its end", p.reqs[0].System)
	}
	if err := a.Compact(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.reqs[1].System, clippedNote) {
		t.Fatal("the compaction lost the clipped note")
	}
	if err := a.Run(context.Background(), "next"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(p.reqs[2].System, clippedNote) {
		t.Fatal("the note outlived the clipped results")
	}
}

func TestContextErrorSuggestsCompact(t *testing.T) {
	got := ErrorText(fmt.Errorf("provider: %w", openai.ErrContext))
	if !strings.Contains(got, "/compact") || !strings.Contains(got, "/new") {
		t.Fatalf("ErrorText = %q, want /compact and /new", got)
	}
}
