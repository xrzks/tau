package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

func TestTaskRunsASubagentAndReturnsOnlyItsReport(t *testing.T) {
	// One provider serves both agents, in the order their requests arrive.
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Call: call("t1", "task", `{"description":"find it","prompt":"where is X?"}`)}}},
		{chunks: []openai.Chunk{{Call: call("s1", "echo", `{"x":"evidence"}`)}}},
		{chunks: []openai.Chunk{{Text: "X is in x.go:3"}}},
		{chunks: []openai.Chunk{{Text: "done"}}},
	}}
	delegate := NewDelegate(Config{Provider: p, Tools: tool.Tools{echoTool()}, Model: "test"}, t.TempDir())
	a, events := newTestAgent(t, p, tool.Default(tool.Config{Delegate: delegate}), 5)

	if err := a.Run(context.Background(), "go"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	checkInvariants(t, a.messages)
	if got := lastResultFor(a.messages, "t1"); got != "X is in x.go:3" {
		t.Fatalf("task result = %q, want the subagent's final reply", got)
	}
	sub := p.reqs[1]
	if !strings.Contains(sub.System, "subagent") || len(sub.Messages) != 1 || sub.Messages[0].Text != "where is X?" {
		t.Fatalf("subagent request = %q / %+v, want its own prompt and context", sub.System, sub.Messages)
	}
	if len(sub.Tools) != 1 || sub.Tools[0].Name != "echo" {
		t.Fatalf("subagent tools = %+v, want only the ones it was given", sub.Tools)
	}
	for _, e := range *events {
		if e.Kind == EventCall && e.Call.Part.ID == "s1" {
			t.Fatal("the subagent's own call reached the parent's front end")
		}
	}
}

func TestSubagentWithoutAReportFails(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{{chunks: []openai.Chunk{{Usage: &openai.Usage{In: 1}}}}}}
	report, err := NewDelegate(Config{Provider: p, Model: "test"}, t.TempDir())(context.Background(), "q")
	if err == nil || report != "" {
		t.Fatalf("delegate = %q, %v; want an error", report, err)
	}
}

func TestSubagentStepLimitKeepsWhatItSaid(t *testing.T) {
	steps := make([]fakeStep, subagentMaxSteps)
	for i := range steps {
		steps[i] = fakeStep{chunks: []openai.Chunk{{Text: "still looking"}, {Call: call("", "echo", `{"x":"."}`)}}}
	}
	p := &fakeProvider{steps: steps}
	report, err := NewDelegate(Config{Provider: p, Tools: tool.Tools{echoTool()}, Model: "test"}, t.TempDir())(context.Background(), "q")
	if err == nil || report != "still looking" {
		t.Fatalf("delegate = %q, %v; want the step limit and the last text", report, err)
	}
}
