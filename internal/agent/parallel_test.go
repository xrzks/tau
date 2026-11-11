package agent

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

// barrierTool is a parallel tool whose calls each wait until n of them are
// running, so a batch that ran them one at a time would time out.
func barrierTool(n int) *fakeTool {
	var arrived sync.WaitGroup
	arrived.Add(n)

	return &fakeTool{name: "look", parallel: true, run: func(ctx context.Context, args json.RawMessage) (openai.ToolOutput, error) {
		arrived.Done()
		done := make(chan struct{})
		go func() { arrived.Wait(); close(done) }()
		select {
		case <-done:
		case <-ctx.Done():
			return openai.ToolOutput{}, ctx.Err()
		}
		var a struct {
			X string `json:"x"`
		}
		_ = json.Unmarshal(args, &a)

		return openai.ToolOutput{Text: a.X}, nil
	}}
}

func TestParallelCallsRunTogetherAndCommitInOrder(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{
			{Call: call("c1", "look", `{"x":"one"}`)},
			{Call: call("c2", "look", `{"x":"two"}`)},
			{Call: call("c3", "look", `{"x":"three"}`)},
			{Call: call("c4", "echo", `{"x":"four"}`)},
		}},
		{chunks: []openai.Chunk{{Text: "done"}}},
	}}
	a, events := newTestAgent(t, p, []tool.Tool{barrierTool(3), echoTool()}, 5)

	if err := a.Run(context.Background(), "go"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	checkInvariants(t, a.messages)
	var got []string
	for _, m := range a.messages {
		for _, r := range m.Results {
			got = append(got, r.CallID+"="+r.Content)
		}
	}
	want := []string{"c1=one", "c2=two", "c3=three", "c4=four"}
	if len(got) != len(want) {
		t.Fatalf("results = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("results = %v, want %v", got, want)
		}
	}

	// The batch is announced whole before any of it reports, and the serial call
	// after it starts only once the batch is committed.
	var order []string
	for _, e := range *events {
		if e.Kind != EventCall {
			continue
		}
		mark := "end "
		if e.Call.Started {
			mark = "start "
		}
		order = append(order, mark+e.Call.Part.ID)
	}
	wantOrder := []string{"start c1", "start c2", "start c3", "end c1", "end c2", "end c3", "start c4", "end c4"}
	if len(order) != len(wantOrder) {
		t.Fatalf("call events = %v, want %v", order, wantOrder)
	}
	for i := range wantOrder {
		if order[i] != wantOrder[i] {
			t.Fatalf("call events = %v, want %v", order, wantOrder)
		}
	}
}

func TestSerialCallsDoNotOverlap(t *testing.T) {
	var running, overlaps atomic.Int32
	slow := &fakeTool{name: "slow", run: func(context.Context, json.RawMessage) (openai.ToolOutput, error) {
		if running.Add(1) > 1 {
			overlaps.Add(1)
		}
		time.Sleep(10 * time.Millisecond)
		running.Add(-1)

		return openai.ToolOutput{Text: "ok"}, nil
	}}
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{
			{Call: call("c1", "slow", `{}`)},
			{Call: call("c2", "slow", `{}`)},
		}},
		{chunks: []openai.Chunk{{Text: "done"}}},
	}}
	a, _ := newTestAgent(t, p, []tool.Tool{slow}, 5)

	if err := a.Run(context.Background(), "go"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if overlaps.Load() != 0 {
		t.Fatal("serial calls ran at the same time")
	}
}

func TestCancelMidParallelBatchClosesEveryCall(t *testing.T) {
	var started sync.WaitGroup
	started.Add(2)
	blocking := &fakeTool{name: "block", parallel: true, run: func(ctx context.Context, _ json.RawMessage) (openai.ToolOutput, error) {
		started.Done()
		<-ctx.Done()

		return openai.ToolOutput{}, ctx.Err()
	}}

	ctx, cancel := context.WithCancel(context.Background())
	p := &fakeProvider{steps: []fakeStep{{chunks: []openai.Chunk{
		{Call: call("c1", "block", `{}`)},
		{Call: call("c2", "block", `{}`)},
		{Call: call("c3", "echo", `{"x":"never"}`)},
	}}}}
	a, _ := newTestAgent(t, p, []tool.Tool{blocking, echoTool()}, 5)

	done := make(chan error, 1)
	go func() { done <- a.Run(ctx, "hello") }()
	started.Wait()
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after cancel")
	}

	checkInvariants(t, a.messages)
	if got := countResults(a.messages); got != 3 {
		t.Fatalf("results = %d, want 3", got)
	}
	for _, m := range a.messages {
		for _, r := range m.Results {
			if !r.IsError || !r.Interrupted || r.Content != "interrupted" {
				t.Fatalf("result = %+v, want interrupted", r)
			}
		}
	}
}
