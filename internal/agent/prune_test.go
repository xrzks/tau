package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

// bigTool returns n bytes of output.
func bigTool(n int) *fakeTool {
	return &fakeTool{name: "big", run: func(context.Context, json.RawMessage) (openai.ToolOutput, error) {
		return openai.ToolOutput{Text: strings.Repeat("x", n)}, nil
	}}
}

// fullSteps is a turn that reads n bytes, then reports a prompt of in tokens
// from a second call, so the third step starts over the compaction threshold.
func fullSteps(in int) []fakeStep {
	return []fakeStep{
		{chunks: []openai.Chunk{{Call: call("c1", "big", `{}`)}, {Usage: &openai.Usage{In: 100}}}},
		{chunks: []openai.Chunk{{Call: call("c2", "echo", `{"x":"small"}`)}, {Usage: &openai.Usage{In: in}}}},
	}
}

func TestPruningStandsInForASummaryWhenItFreesEnough(t *testing.T) {
	p := &fakeProvider{steps: append(fullSteps(8000), fakeStep{chunks: []openai.Chunk{{Text: "done"}}})}
	a, events := newTestAgent(t, p, []tool.Tool{bigTool(20000), echoTool()}, 5)
	a.cfg.ContextBudget = 10000
	tune(a, agentOpts{keepMessages: 1})
	var buf bytes.Buffer
	s := newTestSession(&buf)
	_ = s.RecordMeta(Meta{})
	attachSession(a, s)

	if err := a.Run(context.Background(), "go"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if len(p.reqs) != 3 {
		t.Fatalf("requests = %d, want three steps and no summary", len(p.reqs))
	}
	checkInvariants(t, a.messages)
	results := map[string]string{}
	for _, m := range p.reqs[2].Messages {
		for _, r := range m.Results {
			results[r.CallID] = r.Content
		}
	}
	if !strings.HasPrefix(results["c1"], prunedPrefix) || !strings.Contains(results["c1"], "20000 bytes") {
		t.Fatalf("c1 = %.80q, want a stub", results["c1"])
	}
	if results["c2"] != "small" {
		t.Fatalf("c2 = %q, want the newest step's result kept", results["c2"])
	}

	var c *Compaction
	for _, e := range *events {
		if e.Kind == EventNotice && e.Notice.Kind == NoticeCompacted {
			c = &e.Notice.Compaction
		}
	}
	if c == nil || len(c.Stubs) != 1 || c.Before != 8000 || c.Saved < 4000 {
		t.Fatalf("compaction = %+v, want one stub saving about 5000 tokens", c)
	}

	// A resume rebuilds the same context the next request would carry.
	replay, err := LoadSession(&buf)
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if replay.Compactions != 1 {
		t.Fatalf("replayed compactions = %d, want 1", replay.Compactions)
	}
	if got := lastResultFor(replay.Messages, "c1"); got != results["c1"] {
		t.Fatalf("replayed c1 = %.80q, want the stub", got)
	}
	if got := lastResultFor(replay.History, "c1"); strings.HasPrefix(got, prunedPrefix) {
		t.Fatal("the replayed scrollback lost the result the user watched")
	}
}

func TestSummaryFollowsWhenPruningFreesTooLittle(t *testing.T) {
	p := &fakeProvider{steps: append(fullSteps(8000),
		fakeStep{chunks: []openai.Chunk{{Text: "the summary"}}},
		fakeStep{chunks: []openai.Chunk{{Text: "done"}}},
	)}
	a, events := newTestAgent(t, p, []tool.Tool{bigTool(4000), echoTool()}, 5)
	a.cfg.ContextBudget = 10000
	a.cfg.CompactModel = "cheap"
	tune(a, agentOpts{keepMessages: 1})

	if err := a.Run(context.Background(), "go"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if len(p.reqs) != 4 || p.reqs[2].System != summarySystem {
		t.Fatalf("requests = %d, want a summary before the third step", len(p.reqs))
	}
	if p.reqs[2].Model != "cheap" || p.reqs[3].Model != "test" {
		t.Fatalf("models = %q then %q, want the summary on the compaction model", p.reqs[2].Model, p.reqs[3].Model)
	}
	for _, e := range *events {
		if e.Kind == EventNotice && e.Notice.Kind == NoticeCompacted && len(e.Notice.Compaction.Stubs) > 0 {
			t.Fatal("a pruning that frees too little was applied anyway")
		}
	}
}

func TestPruningNeverTouchesTheStepInProgress(t *testing.T) {
	a, _ := newTestAgent(t, &fakeProvider{}, nil, 5)
	tune(a, agentOpts{keepMessages: 1})
	big := strings.Repeat("x", 4*pruneMinBytes)
	a.messages = []openai.Message{
		{Role: openai.RoleUser, Text: "go"},
		{Role: openai.RoleAssistant, Calls: []openai.CallPart{{ID: "c1", Name: "big"}, {ID: "c2", Name: "big"}}},
		{Role: openai.RoleTool, Results: []openai.ResultPart{{CallID: "c1", Content: big}}},
		{Role: openai.RoleTool, Results: []openai.ResultPart{{CallID: "c2", Content: big}}},
	}

	if p := a.planPrune(); len(p.stubs) != 0 {
		t.Fatalf("stubs = %+v, want none before the model has read the results", p.stubs)
	}
}

func TestPruningSkipsSmallResultsAndStubs(t *testing.T) {
	a, _ := newTestAgent(t, &fakeProvider{}, nil, 5)
	tune(a, agentOpts{keepMessages: 1})
	a.messages = []openai.Message{
		{Role: openai.RoleUser, Text: "go"},
		{Role: openai.RoleAssistant, Calls: []openai.CallPart{{ID: "c1"}, {ID: "c2"}, {ID: "c3"}}},
		{Role: openai.RoleTool, Results: []openai.ResultPart{
			{CallID: "c1", Content: "short"},
			{CallID: "c2", Content: prunedPrefix + strings.Repeat(".", 2*pruneMinBytes)},
			{CallID: "c3", Content: strings.Repeat("x", 2*pruneMinBytes)},
		}},
		{Role: openai.RoleAssistant, Text: "next"},
	}
	shared := a.messages[2].Results

	p := a.planPrune()
	if len(p.stubs) != 1 || p.stubs[0].CallID != "c3" {
		t.Fatalf("stubs = %+v, want only c3", p.stubs)
	}
	a.prune(p)
	if !strings.HasPrefix(a.messages[2].Results[2].Content, prunedPrefix) {
		t.Fatal("c3 was not stubbed")
	}
	if strings.HasPrefix(shared[2].Content, prunedPrefix) {
		t.Fatal("pruning rewrote a result slice the front end already holds")
	}
}

func TestReplayRejectsAStubWithoutAResult(t *testing.T) {
	var buf bytes.Buffer
	s := newTestSession(&buf)
	_ = s.RecordMeta(Meta{})
	_ = s.Record(openai.Message{Role: openai.RoleUser, Text: "hi"})
	_ = s.RecordPrune([]Stub{{CallID: "c9", Text: "gone"}})

	if _, err := LoadSession(&buf); err == nil || !strings.Contains(err.Error(), "c9") {
		t.Fatalf("LoadSession = %v, want the missing call named", err)
	}
}

// lastResultFor returns the content of the newest result answering id.
func lastResultFor(msgs []openai.Message, id string) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		for _, r := range msgs[i].Results {
			if r.CallID == id {
				return r.Content
			}
		}
	}

	return ""
}
