package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/xrzks/tau/internal/core"
	"github.com/xrzks/tau/internal/tool"
)

// history is a well-formed transcript: two exchanges, the first with a tool
// call, so there is something a compaction can cut away.
func history() []core.Message {
	return []core.Message{
		{Role: core.RoleUser, Text: "read the config"},
		{Role: core.RoleAssistant, Calls: []core.CallPart{{ID: "c1", Name: "read", Args: json.RawMessage(`{"path":"config.go"}`)}}},
		{Role: core.RoleTool, Results: []core.ResultPart{{CallID: "c1", Content: "package config"}}},
		{Role: core.RoleAssistant, Text: "the config is small"},
		{Role: core.RoleUser, Text: "now change it"},
		{Role: core.RoleAssistant, Text: "which value?"},
	}
}

func TestCutIndex(t *testing.T) {
	for _, tc := range []struct {
		name  string
		msgs  []core.Message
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
			name: "never cuts between a call and its result",
			msgs: []core.Message{
				{Role: core.RoleUser, Text: "read it"},
				{Role: core.RoleAssistant, Calls: []core.CallPart{{ID: "c1", Name: "read"}}},
				{Role: core.RoleUser, Text: "still going"},
				{Role: core.RoleTool, Results: []core.ResultPart{{CallID: "c1", Content: "ok"}}},
			},
			keep: 1,
		},
		{
			name: "takes the latest safe cut, not the first one",
			msgs: append(history(), core.Message{Role: core.RoleUser, Text: "and another"}),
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
	p := &fakeProvider{steps: []fakeStep{{chunks: []core.Chunk{{Text: "they read config.go"}}}}}
	a, events := newTestAgent(t, p, nil, 5)
	a.keepMessages = 2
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
	if a.messages[0].Role != core.RoleSystem || !strings.Contains(a.messages[0].Text, "they read config.go") {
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
	if len(req.Messages) != 1 || req.Messages[0].Role != core.RoleUser {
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
		if e.Kind == EventCompacted {
			compacted++
		}
	}
	if compacted != 1 {
		t.Fatalf("EventCompacted x%d, want exactly one", compacted)
	}
	last := (*events)[len(*events)-1]
	if last.Kind != EventDone || last.Err != nil {
		t.Fatalf("last event = %+v, want done without an error", last)
	}
}

func TestCompactKeepsTheTranscriptOnFailure(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{{streamErr: errors.New("boom")}}}
	a, _ := newTestAgent(t, p, nil, 5)
	a.keepMessages = 2
	a.messages = history()
	before := append([]core.Message(nil), a.messages...)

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
	p := &fakeProvider{steps: []fakeStep{{chunks: []core.Chunk{{Text: "unused"}}}}}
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
	a.keepMessages = 2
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
		{streamErr: core.ErrContext},
		{chunks: []core.Chunk{{Text: "they read config.go"}}},
		{chunks: []core.Chunk{{Text: "done", Usage: &core.Usage{In: 40, Out: 2}}}},
	}}
	a, events := newTestAgent(t, p, nil, 5)
	a.keepMessages = 2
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
	if retry[0].Role != core.RoleSystem || len(retry) != 4 {
		t.Fatalf("retry messages = %+v, want a summary plus the three kept messages", retry)
	}
	checkInvariants(t, a.messages)
	if a.promptTokens != 40 {
		t.Fatalf("promptTokens = %d, want the retry's report", a.promptTokens)
	}

	var compacted int
	for _, e := range *events {
		if e.Kind == EventCompacted {
			compacted++
		}
	}
	if compacted != 1 {
		t.Fatalf("EventCompacted x%d, want exactly one", compacted)
	}
}

func TestRunStopsAfterOneRetry(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{streamErr: core.ErrContext},
		{chunks: []core.Chunk{{Text: "they read config.go"}}},
		{streamErr: core.ErrContext},
	}}
	a, _ := newTestAgent(t, p, nil, 5)
	a.keepMessages = 2
	a.messages = history()

	err := a.Run(context.Background(), "go on")
	if !errors.Is(err, core.ErrContext) {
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
		chunks:  []core.Chunk{{Call: call("c2", "echo", `{"x":"hi"}`)}},
		failAt:  1,
		recvErr: core.ErrContext,
	}}}
	a, _ := newTestAgent(t, p, []tool.Tool{echoTool()}, 5)
	a.keepMessages = 2
	a.messages = history()

	err := a.Run(context.Background(), "go on")
	if !errors.Is(err, core.ErrContext) {
		t.Fatalf("Run = %v, want ErrContext", err)
	}
	if len(p.reqs) != 1 {
		t.Fatalf("requests = %d, want no retry over an open call set", len(p.reqs))
	}
	checkInvariants(t, a.messages)
}

func TestRunCompactsAtTheThreshold(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []core.Chunk{{Text: "they read config.go"}}},
		{chunks: []core.Chunk{{Text: "done", Usage: &core.Usage{In: 40}}}},
	}}
	a, events := newTestAgent(t, p, nil, 5)
	a.keepMessages = 2
	a.compactAtTokens = 100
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
	if p.reqs[1].Messages[0].Role != core.RoleSystem {
		t.Fatalf("step messages = %+v, want the summary first", p.reqs[1].Messages)
	}
	if a.promptTokens != 40 {
		t.Fatalf("promptTokens = %d, want the step's report", a.promptTokens)
	}

	var compacted int
	for _, e := range *events {
		if e.Kind == EventCompacted {
			compacted++
		}
	}
	if compacted != 1 {
		t.Fatalf("EventCompacted x%d, want one", compacted)
	}
}

// Below the threshold the transcript is untouched: no request and no event.
func TestRunLeavesASmallContextAlone(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{{chunks: []core.Chunk{{Text: "done", Usage: &core.Usage{In: 40}}}}}}
	a, events := newTestAgent(t, p, nil, 5)
	a.compactAtTokens = 100
	a.messages = history()
	a.promptTokens = 40

	if err := a.Run(context.Background(), "go on"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(p.reqs) != 1 || len(p.reqs[0].Messages) != 7 {
		t.Fatalf("requests = %d, want one untouched request", len(p.reqs))
	}
	for _, e := range *events {
		if e.Kind == EventCompacted {
			t.Fatal("EventCompacted below the threshold")
		}
	}
}

func TestSummaryWindowsRespectTheLimit(t *testing.T) {
	head := make([]core.Message, 0, 40)
	for i := 0; i < 40; i++ {
		head = append(head, core.Message{Role: core.RoleUser, Text: strings.Repeat("x", 1_000)})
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
