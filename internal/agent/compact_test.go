package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

// history is a well-formed transcript: two exchanges, the first with a tool
// call, so there is something a compaction can cut away.
func history() []openai.Message {
	return []openai.Message{
		{Role: openai.RoleUser, Text: "read the config"},
		{Role: openai.RoleAssistant, Calls: []openai.CallPart{{ID: "c1", Name: "read", Args: json.RawMessage(`{"path":"config.go"}`)}}},
		{Role: openai.RoleTool, Results: []openai.ResultPart{{CallID: "c1", Content: "package config"}}},
		{Role: openai.RoleAssistant, Text: "the config is small"},
		{Role: openai.RoleUser, Text: "now change it"},
		{Role: openai.RoleAssistant, Text: "which value?"},
	}
}

func TestCutIndex(t *testing.T) {
	for _, tc := range []struct {
		name  string
		msgs  []openai.Message
		keep  int
		want  int
		wantK bool
	}{
		{
			name: "short transcript has nothing to cut",
			msgs: history()[:3],
			keep: 8,
		},
		{
			name: "cuts at the user message that keeps the tail",
			msgs: history(),
			keep: 2, want: 4, wantK: true,
		},
		{
			name: "never opens the kept tail with a result",
			msgs: []openai.Message{
				{Role: openai.RoleUser, Text: "read it"},
				{Role: openai.RoleAssistant, Calls: []openai.CallPart{{ID: "c1", Name: "read"}}},
				{Role: openai.RoleTool, Results: []openai.ResultPart{{CallID: "c1", Content: "ok"}}},
			},
			keep: 1, want: 1, wantK: true,
		},
		{
			// A long turn reaches this boundary over and over: everything the
			// assistant called has answered, and the next call has not started.
			name: "cuts inside a turn, between one batch of results and the next call",
			msgs: []openai.Message{
				{Role: openai.RoleUser, Text: "implement it"},
				{Role: openai.RoleAssistant, Calls: []openai.CallPart{{ID: "c1", Name: "read"}}},
				{Role: openai.RoleTool, Results: []openai.ResultPart{{CallID: "c1", Content: "a"}}},
				{Role: openai.RoleAssistant, Calls: []openai.CallPart{{ID: "c2", Name: "read"}}},
				{Role: openai.RoleTool, Results: []openai.ResultPart{{CallID: "c2", Content: "b"}}},
				{Role: openai.RoleAssistant, Calls: []openai.CallPart{{ID: "c3", Name: "read"}}},
				{Role: openai.RoleTool, Results: []openai.ResultPart{{CallID: "c3", Content: "c"}}},
			},
			keep: 2, want: 5, wantK: true,
		},
		{
			// The boundary at 2 sits between c1 and its result, and the one at 3
			// opens the tail with a result: both are refused.
			name: "refuses a boundary between a call and its result",
			msgs: []openai.Message{
				{Role: openai.RoleUser, Text: "read it"},
				{Role: openai.RoleAssistant, Calls: []openai.CallPart{{ID: "c1", Name: "read"}}},
				{Role: openai.RoleUser, Text: "still going"},
				{Role: openai.RoleTool, Results: []openai.ResultPart{{CallID: "c1", Content: "ok"}}},
			},
			keep: 1, want: 1, wantK: true,
		},
		{
			name: "takes the latest safe cut, not the first one",
			msgs: append(history(), openai.Message{Role: openai.RoleUser, Text: "and another"}),
			keep: 3, want: 4, wantK: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := cutIndex(tc.msgs, tc.keep)
			if ok != tc.wantK || got != tc.want {
				t.Fatalf("cutIndex = %d, %v; want %d, %v", got, ok, tc.want, tc.wantK)
			}
		})
	}
}

func TestCompactRewritesTheTranscript(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{{chunks: []openai.Chunk{{Text: "they read config.go"}}}}}
	a, events := newTestAgent(t, p, nil, 5)
	tune(a, agentOpts{keepMessages: 2})
	a.messages = history()
	a.promptTokens = 90_000

	c, err := a.Compact(context.Background())
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if c.Removed != 4 || c.Kept != 2 || c.Before != 90_000 {
		t.Fatalf("compaction = %+v, want 4 removed, 2 kept, 90000 before", c)
	}

	if len(a.messages) != 3 {
		t.Fatalf("messages = %d, want the summary plus the kept tail", len(a.messages))
	}
	if a.messages[0].Role != openai.RoleSystem || !strings.Contains(a.messages[0].Text, "they read config.go") {
		t.Fatalf("summary = %+v, want a system message carrying the summary", a.messages[0])
	}
	if got, want := a.messages[2].Text, "which value?"; got != want {
		t.Fatalf("tail = %q, want the kept messages verbatim", got)
	}
	checkInvariants(t, a.messages)

	// The summarizer reads the head as one user turn, with no tools and no
	// thinking: it is not the model doing the task.
	if len(p.reqs) != 1 {
		t.Fatalf("requests = %d, want 1", len(p.reqs))
	}
	req := p.reqs[0]
	if len(req.Messages) != 1 || req.Messages[0].Role != openai.RoleUser {
		t.Fatalf("summarizer messages = %+v, want one user message", req.Messages)
	}
	if !strings.Contains(req.Messages[0].Text, "read the config") || !strings.Contains(req.Messages[0].Text, "package config") {
		t.Fatalf("summarizer input = %q, want the head rendered", req.Messages[0].Text)
	}
	if len(req.Tools) != 0 || req.ReasoningEffort != "low" {
		t.Fatalf("summarizer request = %+v, want no tools and low effort", req)
	}

	// The size the provider reported described the prompt that just went away.
	if a.promptTokens != 0 {
		t.Fatalf("promptTokens = %d, want unknown after a compaction", a.promptTokens)
	}

	var compacted int
	for _, e := range *events {
		if e.Kind == EventNotice && e.Notice.Kind == NoticeCompacted {
			compacted++
		}
	}
	if compacted != 1 {
		t.Fatalf("compaction notices x%d, want exactly one", compacted)
	}
	last := (*events)[len(*events)-1]
	if last.Kind != EventDone || last.Err != nil {
		t.Fatalf("last event = %+v, want done without an error", last)
	}
}

// keepProvider answers with the input it was given, so a fact reaches the next
// round unless the harness dropped it on the way in. A summarizer that forgets
// nothing is what makes a missing fact the harness's loss rather than the
// model's.
type keepProvider struct {
	reqs []openai.Request
}

func (p *keepProvider) Stream(_ context.Context, req openai.Request) (openai.Stream, error) {
	p.reqs = append(p.reqs, req)

	return &fakeStream{step: fakeStep{chunks: []openai.Chunk{{Text: req.Messages[0].Text}}}}, nil
}

// turn grows the transcript by four tool calls whose results are already in.
func turn(msgs []openai.Message, round int) []openai.Message {
	for i := 0; i < 4; i++ {
		id := fmt.Sprintf("c%d_%d", round, i)
		msgs = append(msgs,
			openai.Message{Role: openai.RoleAssistant, Calls: []openai.CallPart{{ID: id, Name: "read", Args: json.RawMessage(`{"path":"a.go"}`)}}},
			openai.Message{Role: openai.RoleTool, Results: []openai.ResultPart{{CallID: id, Content: "package parser"}}},
		)
	}

	return msgs
}

// A turn that never ends is the case the user message boundary could not serve:
// the cut lands between two call sets and the request that started the turn
// stays out of the summary, word for word.
func TestCompactCutsInsideATurn(t *testing.T) {
	const task = "implement the parser; keep the public API stable"
	p := &fakeProvider{steps: []fakeStep{{chunks: []openai.Chunk{{Text: "the parser is in place"}}}}}
	a, _ := newTestAgent(t, p, nil, 5)
	tune(a, agentOpts{keepMessages: 2})
	a.messages = turn([]openai.Message{{Role: openai.RoleUser, Text: task}}, 0)
	a.promptTokens = 90_000

	c, err := a.Compact(context.Background())
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	// The cut takes six of the seven messages before it; the seventh is the task.
	if c.Removed != 6 || c.Kept != 3 || c.Before != 90_000 {
		t.Fatalf("compaction = %+v, want 6 removed, 3 kept, 90000 before", c)
	}
	if len(a.messages) != 4 {
		t.Fatalf("messages = %d, want a summary, the task and the kept tail", len(a.messages))
	}
	if a.messages[0].Role != openai.RoleSystem || !strings.Contains(a.messages[0].Text, "the parser is in place") {
		t.Fatalf("messages[0] = %+v, want the summary", a.messages[0])
	}
	if a.messages[1].Role != openai.RoleUser || a.messages[1].Text != task {
		t.Fatalf("messages[1] = %+v, want the task verbatim", a.messages[1])
	}
	if !strings.Contains(a.messages[0].Text, "task in progress") {
		t.Fatalf("summary note = %q, want it to point at the kept task", a.messages[0].Text)
	}
	checkInvariants(t, a.messages)

	// The summarizer read the turn's work and never the task itself.
	summarised := p.reqs[0].Messages[0].Text
	if strings.Contains(summarised, task) {
		t.Fatalf("summarizer input = %q, want the task left out", summarised)
	}
	if !strings.Contains(summarised, "package parser") {
		t.Fatalf("summarizer input = %q, want the turn's results", summarised)
	}
}

// Several compactions inside one long turn must not wear the task down: it is
// pinned rather than summarized, so no round can lose a byte of it.
func TestCompactKeepsTheActiveTaskAcrossRounds(t *testing.T) {
	const requirement = "CONSTRAINT: never edit generated files"
	task := "Implement the parser.\n" + strings.Repeat("context that does not matter. ", 200) + "\n" + requirement

	p := &keepProvider{}
	a := New(Config{Provider: p, Model: "test", System: "system"})
	tune(a, agentOpts{keepMessages: 4})
	a.messages = []openai.Message{{Role: openai.RoleUser, Text: task}}

	for round := 0; round < 6; round++ {
		a.messages = turn(a.messages, round)
		if _, err := a.Compact(context.Background()); err != nil {
			t.Fatalf("round %d: Compact: %v", round, err)
		}

		var users []string
		for _, m := range a.messages {
			if m.Role == openai.RoleUser {
				users = append(users, m.Text)
			}
		}
		if len(users) != 1 || users[0] != task {
			t.Fatalf("round %d: user messages = %d, want the task kept verbatim", round, len(users))
		}
		if !strings.Contains(users[0], requirement) {
			t.Fatalf("round %d: the task lost its constraint", round)
		}
		checkInvariants(t, a.messages)
	}

	if len(p.reqs) != 6 {
		t.Fatalf("summary requests = %d, want one per round", len(p.reqs))
	}
	for i, req := range p.reqs {
		if strings.Contains(req.Messages[0].Text, requirement) {
			t.Fatalf("round %d: the summarizer was given the task", i)
		}
	}
}

// An earlier summary is already condensed: clipping its tail throws away what a
// previous compaction paid to keep, and every round would throw away more.
func TestCompactKeepsTheTailOfAPriorSummary(t *testing.T) {
	const marker = "the CI command is just test"
	prior := "Earlier facts. " + strings.Repeat("x", 3_000) + " " + marker

	p := &keepProvider{}
	a := New(Config{Provider: p, Model: "test", System: "system"})
	tune(a, agentOpts{keepMessages: 2})
	a.messages = append([]openai.Message{{Role: openai.RoleSystem, Text: prior}},
		turn([]openai.Message{{Role: openai.RoleUser, Text: "read it"}}, 0)...)
	a.messages = append(a.messages, openai.Message{Role: openai.RoleUser, Text: "go on"})

	if _, err := a.Compact(context.Background()); err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if len(p.reqs) != 1 {
		t.Fatalf("requests = %d, want one", len(p.reqs))
	}
	if got := p.reqs[0].Messages[0].Text; !strings.Contains(got, marker) {
		t.Fatalf("summarizer input = %q, want the tail of the earlier summary", got)
	}
	if !strings.Contains(a.messages[0].Text, marker) {
		t.Fatalf("summary = %q, want the tail of the earlier summary", a.messages[0].Text)
	}
}

// A long request states its goal first and its constraints last, so a
// compaction drops its middle and keeps both ends.
func TestCompactKeepsBothEndsOfALongUserMessage(t *testing.T) {
	const constraint = "CONSTRAINT: keep the public API stable"
	request := "Implement the parser. " + strings.Repeat("detail. ", 500) + constraint

	p := &keepProvider{}
	a := New(Config{Provider: p, Model: "test", System: "system"})
	tune(a, agentOpts{keepMessages: 1})
	a.messages = turn([]openai.Message{{Role: openai.RoleUser, Text: request}}, 0)
	a.messages = append(a.messages, openai.Message{Role: openai.RoleUser, Text: "go on"})

	if _, err := a.Compact(context.Background()); err != nil {
		t.Fatalf("Compact: %v", err)
	}
	got := p.reqs[0].Messages[0].Text
	if !strings.Contains(got, "Implement the parser.") || !strings.Contains(got, constraint) {
		t.Fatalf("summarizer input = %q, want both ends of the request", got)
	}
}

func TestCompactKeepsTheTranscriptOnFailure(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{{streamErr: errors.New("boom")}}}
	a, _ := newTestAgent(t, p, nil, 5)
	tune(a, agentOpts{keepMessages: 2})
	a.messages = history()
	before := append([]openai.Message(nil), a.messages...)

	if _, err := a.Compact(context.Background()); err == nil {
		t.Fatal("Compact succeeded, want the provider error")
	}
	if len(a.messages) != len(before) {
		t.Fatalf("messages = %d, want %d: a failed summary must change nothing", len(a.messages), len(before))
	}
	for i := range before {
		if a.messages[i].Text != before[i].Text || len(a.messages[i].Calls) != len(before[i].Calls) {
			t.Fatalf("message %d changed", i)
		}
	}
}

func TestCompactReportsNothingToCompact(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{{chunks: []openai.Chunk{{Text: "unused"}}}}}
	a, events := newTestAgent(t, p, nil, 5)
	a.messages = history()[:2]

	_, err := a.Compact(context.Background())
	if !errors.Is(err, ErrNothingToCompact) {
		t.Fatalf("Compact = %v, want ErrNothingToCompact", err)
	}
	if len(p.reqs) != 0 {
		t.Fatalf("requests = %d, want none: there was nothing to summarize", len(p.reqs))
	}

	var reported bool
	for _, e := range *events {
		if e.Kind == EventDone && errors.Is(e.Err, ErrNothingToCompact) {
			reported = true
		}
	}
	if !reported {
		t.Fatal("no done event, want the command to hear why nothing happened")
	}
	if got := ErrorText(err); got != "nothing to compact yet" {
		t.Fatalf("ErrorText = %q", got)
	}
}

// A compaction ends with the same Done event a run does, so a front end has one
// completion path.
func TestCompactEndsWithDone(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{{streamErr: errors.New("boom")}}}
	a, events := newTestAgent(t, p, nil, 5)
	tune(a, agentOpts{keepMessages: 2})
	a.messages = history()

	if _, err := a.Compact(context.Background()); err == nil {
		t.Fatal("Compact succeeded, want the provider error")
	}

	last := (*events)[len(*events)-1]
	if last.Kind != EventDone || last.Err == nil {
		t.Fatalf("last event = %+v, want done with the error", last)
	}
}

// The provider's rejection is the safety net: the failed step left no fragment
// behind, so the same step runs again over a compacted history.
func TestRunRecoversFromAContextRejection(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{streamErr: openai.ErrContext},
		{chunks: []openai.Chunk{{Text: "they read config.go"}}},
		{chunks: []openai.Chunk{{Text: "done", Usage: &openai.Usage{In: 40, Out: 2}}}},
	}}
	a, events := newTestAgent(t, p, nil, 5)
	tune(a, agentOpts{keepMessages: 2})
	a.messages = history()

	if err := a.Run(context.Background(), "go on"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(p.reqs) != 3 {
		t.Fatalf("requests = %d, want the rejected step, a summary and a retry", len(p.reqs))
	}
	if got, want := len(p.reqs[0].Messages), 7; got != want {
		t.Fatalf("first request carried %d messages, want %d", got, want)
	}
	if len(p.reqs[1].Messages) != 1 {
		t.Fatalf("second request = %+v, want the summarizer", p.reqs[1].Messages)
	}
	retry := p.reqs[2].Messages
	if retry[0].Role != openai.RoleSystem || len(retry) != 3 {
		t.Fatalf("retry messages = %+v, want a summary plus the two kept messages", retry)
	}
	checkInvariants(t, a.messages)
	if a.promptTokens != 40 {
		t.Fatalf("promptTokens = %d, want the retry's report", a.promptTokens)
	}

	var compacted int
	for _, e := range *events {
		if e.Kind == EventNotice && e.Notice.Kind == NoticeCompacted {
			compacted++
		}
	}
	if compacted != 1 {
		t.Fatalf("compaction notices x%d, want exactly one", compacted)
	}
}

func TestRunStopsAfterOneRetry(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{streamErr: openai.ErrContext},
		{chunks: []openai.Chunk{{Text: "they read config.go"}}},
		{streamErr: openai.ErrContext},
	}}
	a, _ := newTestAgent(t, p, nil, 5)
	tune(a, agentOpts{keepMessages: 2})
	a.messages = history()

	err := a.Run(context.Background(), "go on")
	if !errors.Is(err, openai.ErrContext) {
		t.Fatalf("Run = %v, want ErrContext", err)
	}
	if len(p.reqs) != 3 {
		t.Fatalf("requests = %d, want one retry and no more", len(p.reqs))
	}
	if !strings.Contains(err.Error(), "messages in history") {
		t.Fatalf("error = %q, want the history size", err)
	}
}

// A step that failed with calls assembled has to keep them so their results can
// close them, so it cannot be retried over a compacted history.
func TestRunDoesNotCompactWithOpenCalls(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{{
		chunks:  []openai.Chunk{{Call: call("c2", "echo", `{"x":"hi"}`)}},
		failAt:  1,
		recvErr: openai.ErrContext,
	}}}
	a, _ := newTestAgent(t, p, []tool.Tool{echoTool()}, 5)
	tune(a, agentOpts{keepMessages: 2})
	a.messages = history()

	err := a.Run(context.Background(), "go on")
	if !errors.Is(err, openai.ErrContext) {
		t.Fatalf("Run = %v, want ErrContext", err)
	}
	if len(p.reqs) != 1 {
		t.Fatalf("requests = %d, want no retry over an open call set", len(p.reqs))
	}
	checkInvariants(t, a.messages)
}

func TestRunCompactsAtTheThreshold(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Text: "they read config.go"}}},
		{chunks: []openai.Chunk{{Text: "done", Usage: &openai.Usage{In: 40}}}},
	}}
	a, events := newTestAgent(t, p, nil, 5)
	tune(a, agentOpts{keepMessages: 2, compactAtTokens: 100})
	a.messages = history()
	a.promptTokens = 150

	if err := a.Run(context.Background(), "go on"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(p.reqs) != 2 {
		t.Fatalf("requests = %d, want a summary and the step", len(p.reqs))
	}
	if len(p.reqs[0].Messages) != 1 {
		t.Fatalf("first request = %+v, want the summarizer before the step", p.reqs[0].Messages)
	}
	if p.reqs[1].Messages[0].Role != openai.RoleSystem {
		t.Fatalf("step messages = %+v, want the summary first", p.reqs[1].Messages)
	}
	if a.promptTokens != 40 {
		t.Fatalf("promptTokens = %d, want the step's report", a.promptTokens)
	}

	var compacted int
	for _, e := range *events {
		if e.Kind == EventNotice && e.Notice.Kind == NoticeCompacted {
			compacted++
		}
	}
	if compacted != 1 {
		t.Fatalf("compaction notices x%d, want one", compacted)
	}
}

// Below the threshold the transcript is untouched: no request and no event.
func TestRunLeavesASmallContextAlone(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{{chunks: []openai.Chunk{{Text: "done", Usage: &openai.Usage{In: 40}}}}}}
	a, events := newTestAgent(t, p, nil, 5)
	tune(a, agentOpts{compactAtTokens: 100})
	a.messages = history()
	a.promptTokens = 40

	if err := a.Run(context.Background(), "go on"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(p.reqs) != 1 || len(p.reqs[0].Messages) != 7 {
		t.Fatalf("requests = %d, want one untouched request", len(p.reqs))
	}
	for _, e := range *events {
		if e.Kind == EventNotice && e.Notice.Kind == NoticeCompacted {
			t.Fatal("compaction notice below the threshold")
		}
	}
}

func TestSummaryWindowsRespectTheLimit(t *testing.T) {
	head := make([]openai.Message, 0, 40)
	for i := 0; i < 40; i++ {
		head = append(head, openai.Message{Role: openai.RoleUser, Text: strings.Repeat("x", 1_000)})
	}

	windows := summaryWindows(head, 5_000)
	if len(windows) < 8 {
		t.Fatalf("windows = %d, want the head folded", len(windows))
	}
	for i, w := range windows {
		// One message overflows a window of its own; more means the grouping
		// stopped working.
		if len(w.text) > 5_000+len("user: \n") {
			t.Fatalf("window %d = %d bytes, want at most one message over the limit", i, len(w.text))
		}
	}
	all := make([]string, len(windows))
	for i, w := range windows {
		all[i] = w.text
	}
	if got := strings.Count(strings.Join(all, ""), "user: "); got != len(head) {
		t.Fatalf("rendered %d messages, want %d", got, len(head))
	}
}
